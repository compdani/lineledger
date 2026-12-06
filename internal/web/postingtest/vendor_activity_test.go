package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/reporting"
)

// TestVendorActivityVendorCreditRow proves a posted vendor credit is typed,
// numbered, memoed and linked as Laravel's VendorActivityBuilder does, and that
// voiding it keeps one row (the document) while leaving out the reversal pair.
func TestVendorActivityVendorCreditRow(t *testing.T) {
	e := newParityEnv(t)
	create := func(number, memo string) int64 {
		t.Helper()
		var out struct {
			ID int64 `json:"id"`
		}
		e.json(http.MethodPost, e.base("parity-co")+"/vendor-credits", fmt.Sprintf(`{
			"contact_id":6002,"vendor_credit_no":%q,"vendor_credit_date":"2026-09-01","memo":%q,
			"lines":[{"account_id":5000,"description":"Returned","quantity":"1","unit_price_cents":10000}]
		}`, number, memo), e.vendorsTok, http.StatusCreated, &out)
		e.do(http.MethodPost, fmt.Sprintf("%s/vendor-credits/%d/actions/post", e.base("parity-co"), out.ID), "", e.vendorsTok, http.StatusOK)
		return out.ID
	}
	var bill struct {
		ID int64 `json:"id"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/bills", `{
		"contact_id":6002,"bill_no":"BILL-ACT-1","bill_date":"2026-09-02","due_date":"2026-10-02",
		"lines":[{"account_id":5000,"description":"Paper","quantity":"1","unit_price_cents":5000}]
	}`, e.vendorsTok, http.StatusCreated, &bill)
	e.do(http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", e.base("parity-co"), bill.ID), "", e.vendorsTok, http.StatusOK)
	var payment struct {
		ID int64 `json:"id"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/bill-payments", fmt.Sprintf(`{"contact_id":6002,"payment_no":"PAY-ACT-1","payment_date":"2026-09-20",
		"paid_from_account_id":1000,"amount_cents":1000,"applications":[{"bill_id":%d,"amount_cents":1000}]}`, bill.ID), e.vendorsTok, http.StatusCreated, &payment)
	e.do(http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/post", e.base("parity-co"), payment.ID), "", e.vendorsTok, http.StatusOK)
	posted := create("VC-000007", "Returned goods")
	voided := create("VC-000008", "Voided goods")
	e.do(http.MethodPost, fmt.Sprintf("%s/vendor-credits/%d/actions/void", e.base("parity-co"), voided), "", e.vendorsTok, http.StatusOK)

	var result reporting.Result
	e.json(http.MethodGet, e.base("parity-co")+"/reports/vendor-activity?contact=6002&start=2026-09-01&end=2026-09-30",
		"", e.reportsTok, http.StatusOK, &result)
	if len(result.Tables) != 1 || len(result.Tables[0].Rows) != 4 {
		t.Fatalf("vendor activity rows = %+v", result.Tables)
	}
	rows := map[string]reporting.Row{}
	for _, row := range result.Tables[0].Rows {
		rows[row.Values["doc_no"].(string)] = row
	}
	live, ok := rows["VC-000007"]
	if !ok {
		t.Fatalf("posted vendor credit missing: %+v", result.Tables[0].Rows)
	}
	if live.Values["type"] != "Vendor Credit" || live.Values["memo"] != "Returned goods" ||
		live.Values["is_void"] != false || live.Values["amount"] != float64(10000) {
		t.Fatalf("posted vendor credit row = %+v", live.Values)
	}
	if billRow := rows["BILL-ACT-1"]; billRow.Values["type"] != "Bill" || billRow.Values["amount"] != float64(5000) {
		t.Fatalf("bill row amount/type = %+v", billRow.Values)
	}
	path := live.Drills["doc_no"].Path
	if path != fmt.Sprintf("/api/lineledger/companies/parity-co/vendor-credits/%d", posted) {
		t.Fatalf("vendor credit drill = %q", path)
	}
	gone, ok := rows["VC-000008"]
	if !ok || gone.Values["is_void"] != true || gone.Values["memo"] != "Voided goods" {
		t.Fatalf("voided vendor credit row = %+v", rows)
	}

	// Laravel's contact statement is narrower than the vendor activity report:
	// a vendor credit stays a journal row there, while a bill is a Bill.
	e.json(http.MethodGet, e.base("parity-co")+"/reports/contact-statement/6002?kind=ap&start=2026-09-01&end=2026-09-30",
		"", e.reportsTok, http.StatusOK, &result)
	var sawCredit, sawJournal bool
	for _, row := range result.Tables[0].Rows {
		if row.Values["type"] == "Vendor Credit" {
			sawCredit = true
		}
		if row.Values["type"] == "Journal" && row.Values["doc_no"] != "" {
			sawJournal = true
		}
	}
	if sawCredit || !sawJournal {
		t.Fatalf("contact statement types = %+v (credit=%v journal=%v)", result.Tables[0].Rows, sawCredit, sawJournal)
	}
	links := map[string]string{}
	for _, row := range result.Tables[0].Rows {
		for _, drill := range row.Drills {
			links[row.Values["type"].(string)] += drill.Path + " "
		}
	}
	for kind, path := range map[string]string{
		"Bill":    fmt.Sprintf("/companies/parity-co/bills/%d ", bill.ID),
		"Payment": fmt.Sprintf("/companies/parity-co/bill-payments/%d ", payment.ID),
		"Journal": "/companies/parity-co/journal-entries/",
	} {
		if !strings.Contains(links[kind], path) {
			t.Fatalf("contact statement %s links = %q, want %s", kind, links[kind], path)
		}
	}
}
