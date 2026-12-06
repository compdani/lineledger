package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// taxPaymentJournalLines maps an account's public id to its debit and credit in
// cents for one posted tax payment entry.
func taxPaymentJournalLines(t *testing.T, app core.App, entryPublicID int64) map[int64][2]int64 {
	t.Helper()
	entry, err := app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"public_id = {:id}", dbx.Params{"id": entryPublicID})
	if err != nil {
		t.Fatalf("tax payment journal entry %d: %v", entryPublicID, err)
	}
	lines, err := app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"journal_entry = {:entry}", "public_id", 20, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[int64][2]int64, len(lines))
	for _, line := range lines {
		account, err := app.FindRecordById(ledger.CollectionAccounts, line.GetString("account"))
		if err != nil {
			t.Fatal(err)
		}
		out[account.GetInt64("public_id")] = [2]int64{
			line.GetInt64("debit_cents"),
			line.GetInt64("credit_cents"),
		}
	}
	return out
}

func assertTaxPaymentLines(t *testing.T, got map[int64][2]int64, want map[int64][2]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("tax payment journal lines = %v, want %v", got, want)
	}
	for account, amounts := range want {
		if got[account] != amounts {
			t.Fatalf("account %d debit/credit = %v, want %v (all lines %v)", account, got[account], amounts, got)
		}
	}
}

// TestWebTaxPaymentJournalLines proves an outgoing payment and an incoming
// refund post the exact cents Laravel's TaxReturnPaymentPoster posts, including
// penalty, interest and commission.
func TestWebTaxPaymentJournalLines(t *testing.T) {
	p := newPagesEnv(t)
	// Distinct component accounts prove each line lands where the form says.
	p.insertAccount(p.company, 7012, "5010", "Penalties", "expense", "expense", "debit", "")
	p.insertAccount(p.company, 7013, "5020", "Filing fees", "expense", "expense", "debit", "")
	// Laravel's invoice-side return for this page: a filed return with nothing
	// collected. The payment's own amounts carry the journal.
	path := p.base + "/tax-returns/"
	outgoing := p.filedTaxReturn(t, "TR-LINES-OUT")
	_, data := p.do(t, http.MethodPost, fmt.Sprintf("%s%d/payments", path, outgoing.ID), `{
		"payment_date": "2026-05-15", "direction": "outgoing", "bank_account_id": 7001,
		"net_amount_cents": 500, "penalty_cents": 100, "penalty_account_id": 7003,
		"interest_cents": 50, "interest_account_id": 7012,
		"commission_cents": 25, "commission_account_id": 7013
	}`, p.ownerTok, http.StatusCreated)
	payment := decodeJSON[ledger.TaxPayment](t, data)
	if payment.JournalEntryID == nil || payment.Total != 675 {
		t.Fatalf("outgoing payment = %+v", payment)
	}
	assertTaxPaymentLines(t, taxPaymentJournalLines(t, p.app, *payment.JournalEntryID), map[int64][2]int64{
		// DR Tax payable 5.00, DR Penalty 1.00, DR Interest 0.50, DR Commission 0.25, CR Bank 6.75.
		7007: {500, 0},
		7003: {100, 0},
		7012: {50, 0},
		7013: {25, 0},
		7001: {0, 675},
	})

	body := fmt.Sprintf(`{"tax_agency_id":%d,"period_start":"2026-05-01","period_end":"2026-05-31"}`, outgoing.TaxAgencyID)
	_, previewBody := p.do(t, http.MethodPost, p.base+"/tax-returns/preview", body, p.ownerTok, http.StatusOK)
	preview := decodeJSON[ledger.TaxFiling](t, previewBody)
	if len(preview.LedgerOnlyLines) != 1 || (preview.Lines != nil && len(*preview.Lines) != 0) ||
		preview.LedgerOnlyLines[0].EntryID != *payment.JournalEntryID || preview.LedgerOnlyLines[0].LineID == 0 ||
		preview.LedgerOnlyLines[0].Bucket != "payment" || preview.LedgerOnlyLines[0].AmountCents != -500 {
		t.Fatalf("preview did not separate the payment from return lines: %+v", preview)
	}

	refund := p.filedTaxReturn(t, "TR-LINES-IN")
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s%d/payments", path, refund.ID), `{
		"payment_date": "2026-05-15", "direction": "incoming", "bank_account_id": 7001,
		"net_amount_cents": 250, "interest_cents": 50, "interest_account_id": 7008
	}`, p.ownerTok, http.StatusCreated)
	refundPayment := decodeJSON[ledger.TaxPayment](t, data)
	if refundPayment.JournalEntryID == nil || refundPayment.Total != 300 {
		t.Fatalf("refund payment = %+v", refundPayment)
	}
	assertTaxPaymentLines(t, taxPaymentJournalLines(t, p.app, *refundPayment.JournalEntryID), map[int64][2]int64{
		// DR Bank 3.00, CR Tax payable 2.50, CR Interest income 0.50.
		7001: {300, 0},
		7007: {0, 250},
		7008: {0, 50},
	})

	// Laravel refuses penalty and commission on a refund, and a non-bank bank
	// account. The page must refuse the same things.
	for name, body := range map[string]string{
		"incoming penalty": fmt.Sprintf(`{"payment_date":"2026-05-15","direction":"incoming","bank_account_id":7001,
			"net_amount_cents":250,"penalty_cents":100,"penalty_account_id":7003,"post":false}`),
		"non-bank bank account": fmt.Sprintf(`{"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7003,
			"net_amount_cents":250,"post":false}`),
		"penalty without account": fmt.Sprintf(`{"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,
			"net_amount_cents":250,"penalty_cents":100}`),
	} {
		t.Run(name, func(t *testing.T) {
			p.do(t, http.MethodPost, fmt.Sprintf("%s%d/payments", path, refund.ID), body, p.ownerTok, http.StatusBadRequest)
		})
	}
}
