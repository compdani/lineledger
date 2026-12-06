package postingtest

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// TestTaxReturnDraftObserverRows checks the create, changed and unchanged save
// of a staff tax return draft.
func TestTaxReturnDraftObserverRows(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7400, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	body := func(notes string) string {
		return fmt.Sprintf(`{"tax_agency_id": %d, "tax_return_no": "TR-OBS", "period_start": "2026-01-01", "period_end": "2026-03-31", "notes": %q}`,
			agency.GetInt64("public_id"), notes)
	}
	_, data := p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", body("First"), p.ownerTok, http.StatusCreated)
	draft := decodeJSON[struct {
		ID int64 `json:"id"`
	}](t, data)
	if rows := observedRouteAudits(t, p.app, p.company.Id, "tax_return.created"); len(rows) != 1 || rows[0].ActorID != p.owner.Id {
		t.Fatalf("created rows = %+v", rows)
	}
	before := len(observedRouteAudits(t, p.app, p.company.Id, "tax_return.updated"))
	path := fmt.Sprintf("%s/tax-returns/%d", p.base, draft.ID)
	p.do(t, http.MethodPut, path, body("Second"), p.ownerTok, http.StatusOK)
	rows := observedRouteAudits(t, p.app, p.company.Id, "tax_return.updated")
	if len(rows) != before+1 {
		t.Fatalf("updated rows = %+v", rows)
	}
	if diff := rows[len(rows)-1].payload(t).Changes["notes"]; diff.From != "First" || diff.To != "Second" {
		t.Fatalf("changes = %+v", rows[len(rows)-1].payload(t).Changes)
	}
	p.do(t, http.MethodPut, path, body("Second"), p.ownerTok, http.StatusOK)
	if rows := observedRouteAudits(t, p.app, p.company.Id, "tax_return.updated"); len(rows) != before+1 {
		t.Fatalf("unchanged save wrote a row: %+v", rows)
	}
}

// TestPayeeAddressWriteBackNeedsAStaffSession checks the service itself: the
// API decoder never sets the option, but a key must not be able to use it.
func TestPayeeAddressWriteBackNeedsAStaffSession(t *testing.T) {
	env := newParityEnv(t)
	payee := env.contact(6601, "Key payee", map[string]any{"is_vendor": true, "billing_line1": "Old"})
	key, err := access.NewAPIKeyPrincipal(env.app, "cheque-key", env.company.Id, []string{"cheques:write", "contacts:write", "vendors:write"})
	if err != nil {
		t.Fatal(err)
	}
	input := ledger.V1ChequeSaveInput{
		BankAccountID: env.bank.GetInt64("public_id"), ChequeNo: "KEY-1", ChequeDate: "2026-05-01", PayeeContactID: 6601,
		Lines: []ledger.V1ChequeLineInput{{AccountID: env.expense.GetInt64("public_id"), AmountCents: 1000}},
	}
	if _, err := env.service.V1CreateCheque(t.Context(), key, env.company.Id, input); err != nil {
		t.Fatalf("the key must otherwise be able to write cheques: %v", err)
	}
	input.ChequeNo, input.PayeeAddressWriteBack = "KEY-2", map[string]string{"line1": "New"}
	if _, err := env.service.V1CreateCheque(t.Context(), key, env.company.Id, input); !errors.Is(err, access.ErrAudienceForbidden) {
		t.Fatalf("write-back by an API key = %v, want forbidden", err)
	}
	stored, err := env.app.FindRecordById(ledger.CollectionContacts, payee.Id)
	if err != nil || stored.GetString("billing_line1") != "Old" {
		t.Fatalf("payee = %v, %v", stored, err)
	}
}
