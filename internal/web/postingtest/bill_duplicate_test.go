package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestBillDuplicateReferenceWarning(t *testing.T) {
	p := newPagesEnv(t)
	vendor := p.vendorA.GetInt64("public_id")
	_, data := p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{"contact_id":%d,"bill_type":"vendor","bill_no":"B-1","vendor_reference":"INV 7",
		"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":7003,"quantity":"1","unit_price_cents":100}]}`, vendor), p.ownerTok, http.StatusCreated)
	bill := decodeJSON[ledger.BillResult](t, data)
	ask := func(contact int64, reference string, except int64) bool {
		t.Helper()
		_, data := p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/duplicate?contact_id=%d&vendor_reference=%s&except=%d", p.base, contact, reference, except), "", p.ownerTok, http.StatusOK)
		return decodeJSON[map[string]bool](t, data)["duplicate"]
	}
	set := func(value bool) {
		t.Helper()
		company, err := p.app.FindRecordById("companies", p.company.Id)
		if err != nil {
			t.Fatal(err)
		}
		company.Set("warn_duplicate_bill_no", value)
		if err := p.app.Save(company); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if !ask(vendor, "INV%207", 0) || ask(vendor, "INV%207", bill.ID) || ask(vendor, "INV%208", 0) ||
		ask(vendor, "", 0) || ask(p.vendorB.GetInt64("public_id"), "INV%207", 0) {
		t.Fatal("duplicate reference rule differs from Laravel")
	}
	set(false)
	if ask(vendor, "INV%207", 0) {
		t.Fatal("the warning is off")
	}
	set(true)
	other := p.saveRecord("companies", map[string]any{"name": "Other", "slug": "dup-other", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": "2026-01-01 00:00:00.000Z", "warn_duplicate_bill_no": true})
	_, otherTok := p.createStaffMember(other, "Other", "dup-other@example.test", auth.RoleOwner, nil)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("/api/lineledger/companies/dup-other/bills/duplicate?contact_id=%d&vendor_reference=INV%%207", vendor), "", otherTok, http.StatusOK)
	if decodeJSON[map[string]bool](t, data)["duplicate"] {
		t.Fatal("another company's bill was found")
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/void", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	if ask(vendor, "INV%207", 0) {
		t.Fatal("a void bill is not a duplicate")
	}
	_, clerk := p.createStaffMember(p.company, "Clerk", "dup-clerk@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/duplicate?contact_id=%d&vendor_reference=x", p.base, vendor), "", clerk, http.StatusForbidden)
}
