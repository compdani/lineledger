package editlock_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

func (e *env) saveDocument(collection string, publicID int, fields map[string]any) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(collection)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", e.company.Id)
	for name, value := range fields {
		rec.Set(name, value)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("%s: %v", collection, err)
	}
	return rec
}

func TestDepositChequeAndItemLeasesFollowWebSections(t *testing.T) {
	e := newEnv(t)
	bankingUser := e.createStaff("Blair Banking", "blair-banking@example.com")
	accountingUser := e.createStaff("Avery Accounting", "avery-accounting@example.com")
	listsUser := e.createStaff("Lena Lists", "lena-lists@example.com")
	inventoryUser := e.createStaff("Ivan Inventory", "ivan-inventory@example.com")
	for _, member := range []struct {
		user     *core.Record
		sections []string
	}{
		{bankingUser, []string{string(auth.SectionBanking)}},
		{accountingUser, []string{string(auth.SectionAccounting)}},
		{listsUser, []string{string(auth.SectionLists)}},
		{inventoryUser, []string{string(auth.SectionInventory)}},
	} {
		row := e.member(e.company.Id, member.user.Id, auth.RoleCustom)
		row.Set("sections", member.sections)
		if err := e.app.Save(row); err != nil {
			t.Fatal(err)
		}
	}

	deposit := e.saveDocument(editlock.ResourceDeposits, 41, map[string]any{
		"bank_account": e.account.Id,
		"deposit_no":   "DEP-41",
		"deposit_date": "2026-05-20",
		"amount_cents": 100,
		"status":       "draft",
	})
	cheque := e.saveDocument(editlock.ResourceCheques, 42, map[string]any{
		"bank_account": e.account.Id,
		"cheque_no":    "10042",
		"cheque_date":  "2026-05-20",
		"amount_cents": 100,
		"status":       "draft",
		"payee_name":   "Utility",
	})
	item := e.saveDocument(editlock.ResourceItems, 43, map[string]any{
		"name":      "Consulting",
		"type":      "service",
		"is_active": true,
	})

	if _, ok := editlock.RequiredStaffSection(editlock.ResourceDeposits); ok {
		t.Fatal("deposits are not one staff section")
	}
	if _, ok := editlock.RequiredStaffSection(editlock.ResourceCheques); ok {
		t.Fatal("cheques are not one staff section")
	}
	section, ok := editlock.RequiredStaffSection(editlock.ResourceItems)
	if !ok || section != auth.SectionLists {
		t.Fatalf("item staff section = %q ok=%v", section, ok)
	}
	for _, resource := range []struct {
		name, scope, noun string
	}{
		{editlock.ResourceDeposits, "deposits:write", "deposit"},
		{editlock.ResourceCheques, "cheques:write", "cheque"},
		{editlock.ResourceItems, "items:write", "item"},
	} {
		scope, scopeOK := editlock.RequiredWriteScope(resource.name)
		if !scopeOK || scope != resource.scope || editlock.Noun(resource.name) != resource.noun || !editlock.Supports(resource.name) {
			t.Fatalf("%s scope=%q ok=%v noun=%q", resource.name, scope, scopeOK, editlock.Noun(resource.name))
		}
	}

	if _, err := e.mgr.Acquire(e.app, listsUser.Id, e.company.Id, editlock.ResourceDeposits, deposit.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("lists deposit acquire = %v", err)
	}
	if _, err := e.mgr.Acquire(e.app, listsUser.Id, e.company.Id, editlock.ResourceCheques, cheque.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("lists cheque acquire = %v", err)
	}
	if _, err := e.mgr.Acquire(e.app, inventoryUser.Id, e.company.Id, editlock.ResourceItems, item.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("inventory item acquire = %v", err)
	}

	bankingLease, err := e.mgr.Acquire(e.app, bankingUser.Id, e.company.Id, editlock.ResourceDeposits, deposit.Id, false)
	if err != nil || !bankingLease.Acquired || bankingLease.Noun != "deposit" {
		t.Fatalf("banking deposit lease = %+v err=%v", bankingLease, err)
	}
	if _, err := e.mgr.Acquire(e.app, bankingUser.Id, e.company.Id, editlock.ResourceCheques, cheque.Id, false); err != nil {
		t.Fatalf("banking cheque acquire: %v", err)
	}
	if err := e.mgr.Release(e.app, bankingUser.Id, bankingLease.Token); err != nil {
		t.Fatal(err)
	}
	accountingLease, err := e.mgr.Acquire(e.app, accountingUser.Id, e.company.Id, editlock.ResourceDeposits, deposit.Id, false)
	if err != nil || !accountingLease.Acquired || accountingLease.Noun != "deposit" {
		t.Fatalf("accounting deposit lease = %+v err=%v", accountingLease, err)
	}
	if err := e.mgr.Release(e.app, accountingUser.Id, accountingLease.Token); err != nil {
		t.Fatal(err)
	}
	itemLease, err := e.mgr.Acquire(e.app, listsUser.Id, e.company.Id, editlock.ResourceItems, item.Id, false)
	if err != nil || !itemLease.Acquired || itemLease.Noun != "item" {
		t.Fatalf("lists item lease = %+v err=%v", itemLease, err)
	}

	bankingToken := e.token(bankingUser)
	acquired := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", bankingToken,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceDeposits, deposit.Id))
	if acquired.status != http.StatusOK {
		t.Fatalf("banking HTTP acquire = %d %s", acquired.status, acquired.body)
	}
	body := e.jsonBody(acquired)
	if body["acquired"] != true || body["noun"] != "deposit" || body["token"] == "" {
		t.Fatalf("banking acquire payload = %#v", body)
	}
	token, _ := body["token"].(string)
	held := e.do(http.MethodPost, editlock.HeartbeatPath, bankingToken, fmt.Sprintf(`{"token":%q,"active":true}`, token))
	if held.status != http.StatusOK || e.jsonBody(held)["status"] != editlock.StatusHeld {
		t.Fatalf("banking heartbeat = %d %s", held.status, held.body)
	}

	listsToken := e.token(listsUser)
	denied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", listsToken,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceCheques, cheque.Id))
	if denied.status != http.StatusForbidden {
		t.Fatalf("lists cheque HTTP acquire = %d %s", denied.status, denied.body)
	}
	itemHTTP := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", listsToken,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceItems, item.Id))
	if itemHTTP.status != http.StatusOK || e.jsonBody(itemHTTP)["noun"] != "item" {
		t.Fatalf("lists item HTTP acquire = %d %s", itemHTTP.status, itemHTTP.body)
	}
}
