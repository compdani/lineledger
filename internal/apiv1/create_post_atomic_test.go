package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

// Mirrors ApiController::posting in Laravel: create-then-post runs in one
// transaction, so a post refused for a locked period leaves no draft behind
// and a retry after unlocking doesn't produce a duplicate.
func TestCreateAndPostRollsBackTheDraftWhenPostingFails(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)

	count := func() int {
		t.Helper()
		recs, err := a.app.FindRecordsByFilter(ledger.CollectionInvoices, "company = {:company}", "", 0, 0, dbx.Params{"company": a.company.Id})
		if err != nil {
			t.Fatal(err)
		}
		return len(recs)
	}

	a.company.Set("lock_date", "2026-05-31")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	before := count()
	a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-ATOMIC", customer.GetInt("public_id"), true), http.StatusUnprocessableEntity)
	if after := count(); after != before {
		t.Fatalf("refused create-and-post left %d invoice(s) behind", after-before)
	}

	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	posted := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-ATOMIC", customer.GetInt("public_id"), true), http.StatusCreated))
	if posted.Status != "posted" || count() != before+1 {
		t.Fatalf("retry after unlock = %+v, invoices %d", posted, count()-before)
	}
}

// Laravel paginates with withQueryString(), so the page links of a filtered
// list keep the filters (AppliesApiListFilters).
func TestListPageLinksKeepFilters(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	for _, no := range []string{"INV-P1", "INV-P2"} {
		a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody(no, customer.GetInt("public_id"), true), http.StatusCreated)
	}
	res := a.request(http.MethodGet, "/api/v1/invoices?status=posted&from=2026-01-01&to=2026-12-31&per_page=1&token=secret", writer.Plaintext, "", "", http.StatusOK)
	var page struct {
		Links struct {
			Next *string `json:"next"`
		} `json:"links"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || page.Links.Next == nil {
		t.Fatalf("page = %s, err=%v", res.Body.String(), err)
	}
	next := *page.Links.Next
	for _, want := range []string{"status=posted", "from=2026-01-01", "to=2026-12-31", "per_page=1", "page=2"} {
		if !strings.Contains(next, want) {
			t.Fatalf("next link %q lost %q", next, want)
		}
	}
	if strings.Contains(next, "secret") {
		t.Fatalf("next link echoed an unrelated parameter: %q", next)
	}
}

// TaxCalculator::line truncates quantity × unit price toward zero (intdiv):
// 0.3333 × 333 cents is 110.9889, stored as 110.
func TestInvoiceLineSubtotalTruncatesLikeLaravel(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	created := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "",
		`{"post":false,"contact_id":`+itoa(int64(customer.GetInt("public_id")))+`,"invoice_no":"INV-TRUNC","invoice_date":"2026-05-01","due_date":"2026-05-31","lines":[{"account_id":4000,"description":"Partial","quantity":"0.3333","unit_price_cents":333}]}`,
		http.StatusCreated))
	if created.TotalCents != 110 || created.Lines[0].LineSubtotalCents != 110 {
		t.Fatalf("truncated line = %+v", created)
	}
}
