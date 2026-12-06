package apiv1

import (
	"net/http"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

// Mirrors Laravel's JournalPoster::void, which every document poster calls: the
// reversal is dated on the company's current date and only that date is
// checked against the lock date. A posted document from a closed period can
// therefore be voided in the open one, and a void is refused only when today
// itself is locked.
func TestDocumentVoidDatesReversalTodayAndChecksTodaysLock(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	ar := a.bankRecAccount(a.company.Id, 1100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := a.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(a.company.Id, 4000, "4000", "Sales", "income", "income", "credit", "")
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": a.company.Id, "display_name": "North Customer",
		"is_customer": true, "is_active": true,
	})

	setLock := func(date string) {
		t.Helper()
		a.company.Set("lock_date", date)
		if err := a.app.Save(a.company); err != nil {
			t.Fatal(err)
		}
	}

	// Posted on 2026-05-01, then the period is closed.
	first := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-LOCK-1", customer.GetInt("public_id"), true), http.StatusCreated))
	second := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-LOCK-2", customer.GetInt("public_id"), true), http.StatusCreated))
	if first.JournalEntryID == nil || second.JournalEntryID == nil {
		t.Fatalf("posted invoices = %+v / %+v", first, second)
	}

	// Today is locked too: the void is refused and nothing changes.
	setLock(time.Now().AddDate(0, 0, 2).Format(time.DateOnly))
	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(first.ID), writer.Plaintext, "", "", http.StatusUnprocessableEntity)
	stillPosted := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(first.ID), writer.Plaintext, "", "", http.StatusOK))
	if stillPosted.Status != "posted" {
		t.Fatalf("void with today locked changed status to %q", stillPosted.Status)
	}

	// Only May is locked: the void succeeds and the reversal lands today.
	setLock("2026-05-31")
	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(first.ID), writer.Plaintext, "", "", http.StatusOK)

	original, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "public_id = {:id}", dbx.Params{"id": *first.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	if original.GetString("entry_date") != "2026-05-01" {
		t.Fatalf("original entry moved to %q", original.GetString("entry_date"))
	}
	reversal, err := a.app.FindRecordById(ledger.CollectionJournalEntries, original.GetString("reversed_by_entry"))
	if err != nil {
		t.Fatalf("load reversal: %v", err)
	}
	got := reversal.GetString("entry_date")
	// The company date may differ from the UTC date by a day either way.
	allowed := map[string]bool{
		time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly): true,
		time.Now().UTC().Format(time.DateOnly):                   true,
		time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly):  true,
	}
	if !allowed[got] {
		t.Fatalf("reversal dated %q, want the company's current date", got)
	}
}
