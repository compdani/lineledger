package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// Laravel's HandlesPeriodLockOverride: warn mode asks for a confirmation, block
// mode asks an owner or admin for the password, and both are audited.
func TestPeriodOverrideNeedsThePasswordAndIsAudited(t *testing.T) {
	p := newPagesEnv(t)
	override := p.base + "/period-override"
	const password = "Password!12345"
	setLock := func(date, mode string) {
		t.Helper()
		company, err := p.app.FindRecordById("companies", p.company.Id)
		if err != nil {
			t.Fatal(err)
		}
		company.Set("lock_date", date)
		company.Set("lock_mode", mode)
		if err := p.app.Save(company); err != nil {
			t.Fatal(err)
		}
	}
	grant := func(token, secret string, want int) string {
		t.Helper()
		_, data := p.do(t, http.MethodPost, override, fmt.Sprintf(`{"password":%q}`, secret), token, want)
		if want != http.StatusOK {
			return ""
		}
		return decodeJSON[map[string]string](t, data)["token"]
	}
	audits := func() int64 {
		t.Helper()
		n, err := p.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": p.company.Id, "action": "period.lock_overridden"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	with := func(token string) map[string]string { return map[string]string{"X-Period-Override": token} }

	admin, adminTok := p.createStaffMember(p.company, "Second Admin", "override-admin@example.test", auth.RoleAdmin, nil)
	_, memberTok := p.createStaffMember(p.company, "Clerk", "override-clerk@example.test", auth.RoleCustom,
		[]string{string(auth.SectionVendors), string(auth.SectionBanking)})

	bills := make([]int64, 4)
	for i := range bills {
		bills[i] = p.createBill(t, p.vendorA.GetInt64("public_id"), fmt.Sprintf("LOCK-%d", i), "2026-05-01", 1000, false).ID
	}
	_, data := p.do(t, http.MethodPost, p.base+"/transfers", `{"transfer_no":"LOCK-TR","transfer_date":"2026-05-02",
		"from_account_id":7001,"to_account_id":7010,"from_amount_cents":100,"to_amount_cents":100}`, p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	post := func(i int) string { return fmt.Sprintf("%s/bills/%d/actions/post", p.base, bills[i]) }

	grant(p.ownerTok, password, http.StatusBadRequest) // the books are open
	setLock("2026-06-30", "block")

	_, _, header := p.doHeaders(t, http.MethodPost, post(0), "", p.ownerTok, nil, http.StatusLocked)
	if header.Get("X-Period-Locked") != "block" {
		t.Fatalf("locked header = %q", header.Get("X-Period-Locked"))
	}
	_, _, header = p.doHeaders(t, http.MethodPost, post(0), "", memberTok, nil, http.StatusLocked)
	if header.Get("X-Period-Locked") != "" {
		t.Fatal("a member was offered a block-mode override")
	}
	grant(memberTok, password, http.StatusForbidden)
	grant(p.ownerTok, "wrong", http.StatusUnprocessableEntity)
	grant(p.ownerTok, "", http.StatusUnprocessableEntity)
	if err := auth.RecordStaffPasswordConfirmed(p.app, admin, adminTok); err != nil {
		t.Fatal(err)
	}
	grant(adminTok, "", http.StatusUnprocessableEntity) // an earlier confirmation is not the password

	token := grant(p.ownerTok, password, http.StatusOK)
	p.doHeaders(t, http.MethodPost, post(0), "", adminTok, with(token), http.StatusLocked) // someone else's, and now spent
	p.doHeaders(t, http.MethodPost, post(0), "", p.ownerTok, with(token), http.StatusLocked)
	if audits() != 0 {
		t.Fatal("a refused override was recorded")
	}
	token = grant(p.ownerTok, password, http.StatusOK)
	p.doHeaders(t, http.MethodPost, post(0), "", p.ownerTok, with(token), http.StatusOK)
	if audits() != 1 {
		t.Fatalf("override audits = %d", audits())
	}
	row, err := p.app.FindFirstRecordByFilter("ll_audit_rows", "action = 'period.lock_overridden'")
	if err != nil || !strings.Contains(row.GetString("payload"), `"dates":["2026-05-01"]`) ||
		!strings.Contains(row.GetString("payload"), `"mode":"block"`) {
		t.Fatalf("audit payload = %v %v", row, err)
	}
	p.doHeaders(t, http.MethodPost, post(1), "", p.ownerTok, with(token), http.StatusLocked) // one use

	// A grant belongs to the lock it was confirmed for.
	token = grant(p.ownerTok, password, http.StatusOK)
	setLock("2026-07-31", "block")
	p.doHeaders(t, http.MethodPost, post(1), "", p.ownerTok, with(token), http.StatusLocked)
	// Void is not one of Laravel's override actions.
	token = grant(p.ownerTok, password, http.StatusTooManyRequests)

	setLock("2026-12-31", "warn")
	_, _, header = p.doHeaders(t, http.MethodPost, post(1), "", memberTok, nil, http.StatusLocked)
	if header.Get("X-Period-Locked") != "warn" {
		t.Fatalf("warn header = %q", header.Get("X-Period-Locked"))
	}
	token = grant(memberTok, "", http.StatusOK)
	p.doHeaders(t, http.MethodPost, post(1), "", memberTok, with(token), http.StatusOK)
	token = grant(p.ownerTok, "", http.StatusOK)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/transfers/%d/actions/post", p.base, transfer.ID), "", p.ownerTok, with(token), http.StatusOK)
	if audits() != 3 {
		t.Fatalf("override audits = %d, want 3", audits())
	}
	token = grant(p.ownerTok, "", http.StatusOK)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/void", p.base, bills[0]), "", p.ownerTok, with(token), http.StatusLocked)

	// Another company's grant does not open this one, and a warn-mode grant
	// does not survive a switch to block mode.
	token = grant(p.ownerTok, "", http.StatusOK)
	setLock("2026-12-31", "block")
	p.doHeaders(t, http.MethodPost, post(2), "", p.ownerTok, with(token), http.StatusLocked)
	// The role is read again when the posting runs.
	token = grant(adminTok, password, http.StatusOK)
	member, err := p.app.FindFirstRecordByFilter("company_members", "company = {:c} && user = {:u}",
		dbx.Params{"c": p.company.Id, "u": admin.Id})
	if err != nil {
		t.Fatal(err)
	}
	member.Set("role", string(auth.RoleCustom))
	member.Set("sections", []string{string(auth.SectionVendors)})
	if err := p.app.Save(member); err != nil {
		t.Fatal(err)
	}
	p.doHeaders(t, http.MethodPost, post(2), "", adminTok, with(token), http.StatusLocked)
	// A grant for one company opens only that company.
	other := p.saveRecord("companies", map[string]any{"name": "Other", "slug": "override-other", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": "2026-01-01 00:00:00.000Z",
		"lock_date": "2026-12-31", "lock_mode": "warn"})
	p.saveRecord("company_members", map[string]any{"company": other.Id, "user": p.actor.ActorID, "role": "owner", "active": true})
	_, data = p.do(t, http.MethodPost, "/api/lineledger/companies/override-other/period-override", `{"password":""}`, p.ownerTok, http.StatusOK)
	setLock("2026-12-31", "warn")
	p.doHeaders(t, http.MethodPost, post(2), "", p.ownerTok, with(decodeJSON[map[string]string](t, data)["token"]), http.StatusLocked)
	// A service call without the form, as the REST API, AI apps and jobs make,
	// always meets the lock, in warn mode too.
	setLock("2026-12-31", "warn")
	if _, err := p.service.PostBill(t.Context(), p.actor, p.company.Id, bills[3]); err == nil {
		t.Fatal("a non-interactive posting entered the closed period")
	}
}
