package editlock_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

func (e *env) createExpense(companyID, accountID string, publicID int) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId("expenses")
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("payment_account", accountID)
	rec.Set("expense_date", "2026-11-27")
	rec.Set("payee_name", "Cafe")
	rec.Set("amount_cents", 100)
	rec.Set("home_amount_cents", 0)
	rec.Set("status", "draft")
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("expense: %v", err)
	}
	return rec
}

func TestExpenseLeaseUsesPurchasingSection(t *testing.T) {
	if _, ok := editlock.RequiredWriteScope(editlock.ResourceExpenses); ok {
		t.Fatal("expenses have no v1 write scope")
	}
	section, ok := editlock.RequiredStaffSection(editlock.ResourceExpenses)
	if !ok || section != auth.SectionVendors || editlock.Noun(editlock.ResourceExpenses) != "expense" || !editlock.Supports(editlock.ResourceExpenses) {
		t.Fatalf("expense lease metadata section=%q ok=%v", section, ok)
	}
	supported := editlock.SupportedResources()
	expenseAt := -1
	for i, name := range supported {
		if name == editlock.ResourceExpenses {
			expenseAt = i
			break
		}
	}
	if expenseAt < 1 || supported[expenseAt-1] != editlock.ResourceAssets {
		t.Fatalf("expenses must follow assets in the allowlist: %v", supported)
	}

	e := newEnv(t)
	expense := e.createExpense(e.company.Id, e.account.Id, 41)
	foreign := e.createExpense(e.other.Id, e.foreign.Id, 42)
	deleted := e.createExpense(e.company.Id, e.account.Id, 43)
	deleted.Set("deleted_at", "2026-11-27 12:00:00.000Z")
	if err := e.app.Save(deleted); err != nil {
		t.Fatal(err)
	}

	purchasing := e.createStaff("Pat Purchasing", "pat@example.com")
	accounting := e.createStaff("Andy Accounting", "andy-expense@example.com")
	purchasingMember := e.member(e.company.Id, purchasing.Id, auth.RoleCustom)
	accountingMember := e.member(e.company.Id, accounting.Id, auth.RoleCustom)
	purchasingMember.Set("sections", []string{string(auth.SectionVendors)})
	accountingMember.Set("sections", []string{string(auth.SectionAccounting)})
	if err := e.app.Save(purchasingMember); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Save(accountingMember); err != nil {
		t.Fatal(err)
	}

	if _, err := e.mgr.Acquire(e.app, accounting.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("accounting-only acquire = %v, want section forbidden", err)
	}
	if _, err := e.mgr.Acquire(e.app, purchasing.Id, e.company.Id, editlock.ResourceExpenses, foreign.Id, false); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("foreign expense acquire = %v, want cross-tenant", err)
	}
	if _, err := e.mgr.Acquire(e.app, purchasing.Id, e.company.Id, editlock.ResourceExpenses, deleted.Id, false); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("deleted expense acquire = %v, want cross-tenant", err)
	}

	body := fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceExpenses, expense.Id)
	denied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.token(accounting), body)
	if denied.status != http.StatusForbidden {
		t.Fatalf("accounting HTTP acquire = %d %s", denied.status, denied.body)
	}
	missing := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.token(purchasing),
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceExpenses, foreign.Id))
	if missing.status != http.StatusNotFound {
		t.Fatalf("foreign HTTP acquire = %d %s", missing.status, missing.body)
	}

	acquired := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.token(purchasing), body)
	if acquired.status != http.StatusOK || e.jsonBody(acquired)["acquired"] != true {
		t.Fatalf("purchasing acquire = %d %s", acquired.status, acquired.body)
	}
	token, _ := e.jsonBody(acquired)["token"].(string)
	version, _ := e.jsonBody(acquired)["version"].(string)
	if len(token) != 40 || version == "" {
		t.Fatalf("lease payload = %s", acquired.body)
	}

	blocked := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok, body)
	blockedBody := e.jsonBody(blocked)
	if blocked.status != http.StatusOK || blockedBody["acquired"] != false || !strings.Contains(fmt.Sprint(blockedBody["message"]), "Pat Purchasing") {
		t.Fatalf("held expense acquire = %d %s", blocked.status, blocked.body)
	}
	takeoverDenied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q,"take_over":true}`, editlock.ResourceExpenses, expense.Id))
	if takeoverDenied.status != http.StatusForbidden {
		t.Fatalf("accountant takeover = %d %s", takeoverDenied.status, takeoverDenied.body)
	}
	adminTakeover := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.adminTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q,"take_over":true}`, editlock.ResourceExpenses, expense.Id))
	if adminTakeover.status != http.StatusOK || e.jsonBody(adminTakeover)["acquired"] != true {
		t.Fatalf("admin takeover = %d %s", adminTakeover.status, adminTakeover.body)
	}
	adminToken, _ := e.jsonBody(adminTakeover)["token"].(string)
	released := e.do(http.MethodPost, "/api/lineledger/edit-locks/release", e.adminTok, fmt.Sprintf(`{"token":%q}`, adminToken))
	if released.status != http.StatusNoContent {
		t.Fatalf("release = %d %s", released.status, released.body)
	}
	again := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok, body)
	if again.status != http.StatusOK || e.jsonBody(again)["acquired"] != true {
		t.Fatalf("acquire after release = %d %s", again.status, again.body)
	}
	janeToken, _ := e.jsonBody(again)["token"].(string)
	held := e.do(http.MethodPost, "/api/lineledger/edit-locks/heartbeat", e.janeTok, fmt.Sprintf(`{"token":%q,"active":true}`, janeToken))
	if held.status != http.StatusOK || e.jsonBody(held)["status"] != editlock.StatusHeld {
		t.Fatalf("heartbeat = %d %s", held.status, held.body)
	}
}

func TestExpenseStaffWriteGuard(t *testing.T) {
	e := newEnv(t)
	expense := e.createExpense(e.company.Id, e.account.Id, 51)
	lease, err := e.mgr.Acquire(e.app, e.jane.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire = %+v err=%v", lease, err)
	}

	if _, err := e.mgr.BeginStaffWrite(e.app, e.bob.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, "", ""); !editlock.IsLocked(err) {
		t.Fatalf("other staff write = %v, want locked", err)
	}
	if _, err := e.mgr.BeginStaffWrite(e.app, e.bob.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, lease.Token, ""); !errors.As(err, new(*editlock.Lost)) {
		t.Fatalf("partial token = %v, want lost", err)
	}
	finish, err := e.mgr.BeginStaffWrite(e.app, e.jane.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, lease.Token, lease.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(e.app); err != nil {
		t.Fatal(err)
	}
	if got := e.lockRow(expense.Id).GetString("version"); got != lease.Version {
		t.Fatalf("holder finish changed version to %q", got)
	}

	if err := e.mgr.Touch(e.app, e.company.Id, editlock.ResourceExpenses, expense.Id); err != nil {
		t.Fatal(err)
	}
	_, err = e.mgr.BeginStaffWrite(e.app, e.jane.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, lease.Token, lease.Version)
	var lost *editlock.Lost
	if !errors.As(err, &lost) || lost.State != editlock.StateChanged {
		t.Fatalf("stale version = %v", err)
	}

	if err := e.mgr.Release(e.app, e.jane.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	showFinish, err := e.mgr.BeginStaffWrite(e.app, e.bob.Id, e.company.Id, editlock.ResourceExpenses, expense.Id, "", "")
	if err != nil {
		t.Fatalf("show action after release = %v", err)
	}
	if err := showFinish(e.app); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.BeginStaffWrite(e.app, e.jane.Id, e.other.Id, editlock.ResourceExpenses, expense.Id, "", ""); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("other company guard = %v", err)
	}
}
