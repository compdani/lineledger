package apiv1

import (
	"encoding/json"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func mustAPIRecordID(t *testing.T, a *apiTest, collection string, publicID int64) string {
	t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": publicID})
	if err != nil {
		t.Fatalf("%s %d: %v", collection, publicID, err)
	}
	return rec.Id
}

type apiJournalSides struct {
	debit  int64
	credit int64
}

func apiJournalSidesByAccount(lines []*core.Record) map[string]apiJournalSides {
	sides := make(map[string]apiJournalSides, len(lines))
	for _, line := range lines {
		account := line.GetString("account")
		current := sides[account]
		current.debit += line.GetInt64("debit_cents")
		current.credit += line.GetInt64("credit_cents")
		sides[account] = current
	}
	return sides
}

func assertAPIJournalSides(t *testing.T, sides map[string]apiJournalSides, accountID string, wantDebit, wantCredit int64) {
	t.Helper()
	got := sides[accountID]
	if got.debit != wantDebit || got.credit != wantCredit {
		t.Fatalf("account %s journal sides = %d/%d, want %d/%d", accountID, got.debit, got.credit, wantDebit, wantCredit)
	}
}

// TestInvoiceV1NegativeLinePostsRepostsAndVoids mirrors
// tests/Feature/Api/V1/CreateInvoiceTest.php "accepts a negative line and posts
// it as a debit to its account" and
// tests/Feature/Api/V1/InvoiceLifecycleTest.php "reposts a negative line added
// via update as a debit to its account". It also checks that a void reverses
// every signed leg exactly.
func TestInvoiceV1NegativeLinePostsRepostsAndVoids(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	discounts := a.bankRecAccount(a.company.Id, 4100, "4100", "Discounts", "income", "income", "credit", "")
	payable := a.bankRecAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", payable.Id)
	a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	contactID := int64(customer.GetInt("public_id"))

	body := `{"post":true,"contact_id":` + itoa(contactID) + `,"invoice_no":"INV-NEG","invoice_date":"2026-09-04","lines":[` +
		`{"account_id":4000,"description":"Simple Cremation","quantity":"1","unit_price_cents":10000,"tax_code_id":701},` +
		`{"account_id":4100,"description":"Member discount","quantity":"1","unit_price_cents":-1500,"tax_code_id":701}]}`
	created := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", body, http.StatusCreated))
	if created.Status != "posted" || created.SubtotalCents != 8500 || created.TaxCents != 425 || created.TotalCents != 8925 {
		t.Fatalf("posted invoice = %+v", created)
	}
	if len(created.Lines) != 2 || created.Lines[1].UnitPriceCents != -1500 ||
		created.Lines[1].LineSubtotalCents != -1500 || created.Lines[1].LineTaxCents != -75 ||
		created.Lines[1].LineTotalCents != -1575 {
		t.Fatalf("discount line = %+v", created.Lines)
	}
	if created.JournalEntryID == nil {
		t.Fatal("posted invoice has no journal")
	}
	original := journalLinesByPublicID(t, a, *created.JournalEntryID)
	sides := apiJournalSidesByAccount(original)
	assertAPIJournalSides(t, sides, mustAPIRecordID(t, a, ledger.CollectionAccounts, 1100), 8925, 0)
	assertAPIJournalSides(t, sides, mustAPIRecordID(t, a, ledger.CollectionAccounts, 4000), 0, 10000)
	assertAPIJournalSides(t, sides, discounts.Id, 1500, 0)
	assertAPIJournalSides(t, sides, payable.Id, 0, 425)

	// A posted invoice edit rewrites the same journal with the new signed legs.
	repostBody := `{"contact_id":` + itoa(contactID) + `,"invoice_no":"INV-NEG","invoice_date":"2026-09-04","lines":[` +
		`{"account_id":4000,"description":"Simple Cremation","quantity":"1","unit_price_cents":20000,"tax_code_id":701},` +
		`{"account_id":4100,"description":"Member discount","quantity":"1","unit_price_cents":-2000,"tax_code_id":701}]}`
	reposted := readData[invoiceResource](t, a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", repostBody, http.StatusOK))
	if reposted.Status != "posted" || reposted.TotalCents != 18900 || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *created.JournalEntryID {
		t.Fatalf("reposted invoice = %+v", reposted)
	}
	rebuilt := journalLinesByPublicID(t, a, *reposted.JournalEntryID)
	rebuiltSides := apiJournalSidesByAccount(rebuilt)
	assertAPIJournalSides(t, rebuiltSides, mustAPIRecordID(t, a, ledger.CollectionAccounts, 1100), 18900, 0)
	assertAPIJournalSides(t, rebuiltSides, mustAPIRecordID(t, a, ledger.CollectionAccounts, 4000), 0, 20000)
	assertAPIJournalSides(t, rebuiltSides, discounts.Id, 2000, 0)
	assertAPIJournalSides(t, rebuiltSides, payable.Id, 0, 900)

	voided := readData[invoiceResource](t, a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	reversal := apiJournalSidesByAccount(reversalLines(t, a, *created.JournalEntryID))
	for account, side := range rebuiltSides {
		if got := reversal[account]; got.debit != side.credit || got.credit != side.debit {
			t.Fatalf("reversal for account %s = %d/%d, want %d/%d", account, got.debit, got.credit, side.credit, side.debit)
		}
	}
}

// TestInvoiceV1NetCreditAndUnitPriceBounds mirrors InvoiceLineRules and the
// StoreInvoiceRequest numeric bounds (min -999,999,999,999).
func TestInvoiceV1NetCreditAndUnitPriceBounds(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	contactID := int64(customer.GetInt("public_id"))

	netCredit := `{"post":true,"contact_id":` + itoa(contactID) + `,"invoice_date":"2026-09-04","lines":[` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":1000},` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":-1500}]}`
	res := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", netCredit, http.StatusUnprocessableEntity)
	var payload struct {
		Errors map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode %s: %v", res.Body, err)
	}
	if got := payload.Errors["lines"]; len(got) != 1 || got[0] != "The invoice total must be greater than zero. Use a credit memo for a net credit." {
		t.Fatalf("lines error = %v", got)
	}

	belowMin := `{"post":false,"contact_id":` + itoa(contactID) + `,"invoice_date":"2026-09-04","lines":[` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":-1000000000000}]}`
	tooSmall := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", belowMin, http.StatusUnprocessableEntity)
	assertFieldError(t, tooSmall.Body.Bytes(), "lines.0.unit_price_cents")

	aboveMax := `{"post":false,"contact_id":` + itoa(contactID) + `,"invoice_date":"2026-09-04","lines":[` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":1000000000000}]}`
	tooLarge := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", aboveMax, http.StatusUnprocessableEntity)
	assertFieldError(t, tooLarge.Body.Bytes(), "lines.0.unit_price_cents")

	// The refused requests wrote nothing.
	var count int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionInvoices + " WHERE company = {:company}").
		Bind(map[string]any{"company": a.company.Id}).Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("refused invoices left %d rows", count)
	}
}

// TestBillsAndSalesOrdersV1KeepZeroUnitPriceFloor mirrors
// StoreBillRequest / StoreSalesOrderRequest, which keep
// `lines.*.unit_price_cents` at min:0 even though the save actions and
// TaxCalculator are signed. Only invoices gained the negative bound.
func TestBillsAndSalesOrdersV1KeepZeroUnitPriceFloor(t *testing.T) {
	a := newAPITest(t)
	bills := a.issue(a.path, a.token, `["bills:write"]`)
	orders := a.issue(a.path, a.token, `["sales-orders:write"]`)
	customer := setupInvoiceBooks(t, a)
	vendor := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(701), "company": a.company.Id, "display_name": "Paper Mill",
		"is_vendor": true, "is_active": true,
	})

	bill := `{"post":false,"contact_id":` + itoa(vendor.GetInt64("public_id")) + `,"bill_date":"2026-05-01","lines":[` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":-1}]}`
	assertFieldError(t, a.request(http.MethodPost, "/api/v1/bills", bills.Plaintext, "", bill, http.StatusUnprocessableEntity).Body.Bytes(), "lines.0.unit_price_cents")

	order := `{"contact_id":` + itoa(int64(customer.GetInt("public_id"))) + `,"order_date":"2026-05-01","lines":[` +
		`{"account_id":4000,"quantity":"1","unit_price_cents":-1}]}`
	assertFieldError(t, a.request(http.MethodPost, "/api/v1/sales-orders", orders.Plaintext, "", order, http.StatusUnprocessableEntity).Body.Bytes(), "lines.0.unit_price_cents")
}
