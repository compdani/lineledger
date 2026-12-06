package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	bankReconciliationsURL = "/api/v1/bank-reconciliations"
)

func (a *apiTest) bankRecAccount(companyID string, pubID int64, code, name, typ, subtype, normal, currency string) *core.Record {
	a.t.Helper()
	fields := map[string]any{
		"public_id":      pubID,
		"company":        companyID,
		"code":           code,
		"name":           name,
		"type":           typ,
		"subtype":        subtype,
		"normal_balance": normal,
		"is_active":      true,
		"balance_cents":  int64(0),
	}
	if currency != "" {
		fields["currency_code"] = currency
	}
	return a.save(ledger.CollectionAccounts, fields)
}

func bankRecHasIndex(col *core.Collection, needle string) bool {
	for _, idx := range col.Indexes {
		if strings.Contains(idx, needle) {
			return true
		}
	}
	return false
}

func TestBankReconciliationsBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	col, err := app.FindCollectionByNameOrId(ledger.CollectionBankReconciliations)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("bank_reconciliations must keep every native API rule nil")
	}
	companyField, ok := col.Fields.GetByName("company").(*core.RelationField)
	if !ok || !companyField.Required || !companyField.CascadeDelete || companyField.MaxSelect != 1 {
		t.Fatalf("company field = %#v", col.Fields.GetByName("company"))
	}
	for _, idx := range []string{
		"idx_bank_reconciliations_public_id",
		"idx_bank_reconciliations_company_public_id",
		"idx_bank_reconciliations_company_account_status",
		"idx_bank_reconciliations_company_account_in_progress",
		"idx_bank_reconciliations_company_account_statement_date",
		"idx_bank_reconciliations_company_statement_date",
	} {
		if !bankRecHasIndex(col, idx) {
			t.Fatalf("missing index %s in %#v", idx, col.Indexes)
		}
	}

	jlCol, err := app.FindCollectionByNameOrId(ledger.CollectionJournalLines)
	if err != nil {
		t.Fatal(err)
	}
	brRel, ok := jlCol.Fields.GetByName("bank_reconciliation").(*core.RelationField)
	if !ok || brRel.Required || brRel.CascadeDelete || brRel.CollectionId != col.Id || brRel.MaxSelect != 1 {
		t.Fatalf("journal_lines.bank_reconciliation = %#v", jlCol.Fields.GetByName("bank_reconciliation"))
	}
	for _, idx := range []string{
		"idx_journal_lines_company_account_bank_reconciliation",
		"idx_journal_lines_company_bank_reconciliation",
	} {
		if !bankRecHasIndex(jlCol, idx) {
			t.Fatalf("missing journal_lines index %s in %#v", idx, jlCol.Indexes)
		}
	}
}

func TestBankReconciliationsV1LifecycleAndParity(t *testing.T) {
	a := newAPITest(t)

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())

	bankingWrite := a.issue(a.path, a.token, `["banking:write","journal-entries:write"]`)
	bankingRead := a.issue(a.path, a.token, `["banking:read"]`)
	resourceWrite := a.issue(a.path, a.token, `["bank-reconciliations:write"]`)
	accountsOnly := a.issue(a.path, a.token, `["accounts:write"]`)
	otherWrite := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["banking:write","journal-entries:write"]`)

	a.bankRecAccount(a.company.Id, 201, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 202, "1010", "Savings", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 203, "2100", "Visa", "liability", "credit_card", "credit", "")
	a.bankRecAccount(a.company.Id, 204, "4000", "Sales", "income", "income", "credit", "")
	a.bankRecAccount(a.company.Id, 205, "6010", "Bank Charges", "expense", "expense", "debit", "")
	a.bankRecAccount(a.company.Id, 206, "4900", "Interest Income", "income", "other_income", "credit", "")

	a.bankRecAccount(other.Id, 301, "1000", "Other Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(other.Id, 302, "4000", "Other Sales", "income", "income", "credit", "")

	// Native collection endpoints must remain locked (403).
	a.request(http.MethodGet, "/api/collections/"+ledger.CollectionBankReconciliations+"/records", a.token, "", "", http.StatusForbidden)

	// Scope checks: banking:read allows GET, forbids POST; accounts:write forbids GET and POST.
	a.request(http.MethodGet, bankReconciliationsURL, bankingRead.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, bankReconciliationsURL, bankingRead.Plaintext, "", `{"account_id":201,"statement_date":"2026-05-31","ending_balance_cents":0}`, http.StatusForbidden)
	a.request(http.MethodGet, bankReconciliationsURL, accountsOnly.Plaintext, "", "", http.StatusForbidden)
	a.request(http.MethodPost, bankReconciliationsURL, accountsOnly.Plaintext, "", `{"account_id":201,"statement_date":"2026-05-31","ending_balance_cents":0}`, http.StatusForbidden)

	// Validation checks on store.
	a.request(http.MethodPost, bankReconciliationsURL, bankingWrite.Plaintext, "", `{"account_id":204,"statement_date":"2026-05-31","ending_balance_cents":0}`, http.StatusUnprocessableEntity)
	a.request(http.MethodPost, bankReconciliationsURL, bankingWrite.Plaintext, "", `{"account_id":301,"statement_date":"2026-05-31","ending_balance_cents":0}`, http.StatusUnprocessableEntity)
	a.request(http.MethodPost, bankReconciliationsURL, bankingWrite.Plaintext, "", `{"account_id":201,"statement_date":"2026-05-31","ending_balance_cents":12.5}`, http.StatusUnprocessableEntity)
	a.request(http.MethodPost, bankReconciliationsURL, bankingWrite.Plaintext, "", `{"account_id":201,"statement_date":"bad-date","ending_balance_cents":0}`, http.StatusUnprocessableEntity)

	// Post a deposit on Chequing (201), one on Savings (202), and one in Other Company (301).
	dep := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, bankingWrite.Plaintext, "",
		`{"entry_date":"2026-05-15","memo":"Deposit","lines":[{"account_id":201,"debit_cents":12345,"credit_cents":0},{"account_id":204,"debit_cents":0,"credit_cents":12345}]}`, http.StatusCreated))
	var depBankLineID int64
	for _, ln := range dep.Lines {
		if ln.AccountID == 201 {
			depBankLineID = ln.ID
		}
	}
	if depBankLineID == 0 {
		t.Fatal("missing bank line id on deposit entry")
	}

	savDep := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, bankingWrite.Plaintext, "",
		`{"entry_date":"2026-05-15","memo":"Savings deposit","lines":[{"account_id":202,"debit_cents":5000,"credit_cents":0},{"account_id":204,"debit_cents":0,"credit_cents":5000}]}`, http.StatusCreated))
	var savBankLineID int64
	for _, ln := range savDep.Lines {
		if ln.AccountID == 202 {
			savBankLineID = ln.ID
		}
	}

	otherDep := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, otherWrite.Plaintext, "",
		`{"entry_date":"2026-05-15","memo":"Other deposit","lines":[{"account_id":301,"debit_cents":9000,"credit_cents":0},{"account_id":302,"debit_cents":0,"credit_cents":9000}]}`, http.StatusCreated))
	var otherBankLineID int64
	for _, ln := range otherDep.Lines {
		if ln.AccountID == 301 {
			otherBankLineID = ln.ID
		}
	}

	// Begin reconciliation on Chequing (201) with service_charge (345) and interest_earned (100):
	// balanced ending = 12345 - 345 + 100 = 12100.
	beginBody := `{
		"account_id": 201,
		"statement_date": "2026-05-31",
		"ending_balance_cents": 12100,
		"service_charge": {"cents": 345, "account_id": 205},
		"interest_earned": {"cents": 100, "date": "2026-05-30", "account_id": 206}
	}`
	rec := readData[bankReconciliationResource](t, a.request(http.MethodPost, bankReconciliationsURL, resourceWrite.Plaintext, "", beginBody, http.StatusCreated))
	if rec.ID <= 0 || rec.AccountID != 201 || rec.Status != "in_progress" || rec.BeginningBalanceCents != 0 || rec.EndingBalanceCents != 12100 ||
		rec.ServiceChargeCents != 345 || rec.ServiceChargeDate == nil || *rec.ServiceChargeDate != "2026-05-31" ||
		rec.ServiceChargeAccountID == nil || *rec.ServiceChargeAccountID != 205 || rec.ServiceChargeEntryID == nil ||
		rec.InterestEarnedCents != 100 || rec.InterestEarnedDate == nil || *rec.InterestEarnedDate != "2026-05-30" ||
		rec.InterestEarnedAccountID == nil || *rec.InterestEarnedAccountID != 206 || rec.InterestEarnedEntryID == nil ||
		len(rec.MarkedLineIDs) != 2 || rec.CompletedAt != nil || rec.CompletedByUserID != nil {
		t.Fatalf("unexpected begin resource: %+v", rec)
	}

	recPath := fmt.Sprintf("%s/%d", bankReconciliationsURL, rec.ID)

	// Second in-progress on same account returns 422 without leaking internal IDs.
	dupRes := a.request(http.MethodPost, bankReconciliationsURL, bankingWrite.Plaintext, "",
		`{"account_id":201,"statement_date":"2026-06-30","ending_balance_cents":12100}`, http.StatusUnprocessableEntity)
	if strings.Contains(dupRes.Body.String(), "1000") || strings.Contains(dupRes.Body.String(), fmt.Sprintf("#%d", rec.ID)) {
		t.Fatalf("duplicate in-progress leaked internal account/rec detail: %s", dupRes.Body.String())
	}

	// Cross-tenant show/patch/complete/delete return 404.
	a.request(http.MethodGet, recPath, otherWrite.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodPatch, recPath, otherWrite.Plaintext, "", `{"marked_line_ids":[]}`, http.StatusNotFound)
	a.request(http.MethodPost, recPath+"/complete", otherWrite.Plaintext, "", `{}`, http.StatusNotFound)
	a.request(http.MethodDelete, recPath, otherWrite.Plaintext, "", "", http.StatusNotFound)

	// Show returns the same resource.
	shown := readData[bankReconciliationResource](t, a.request(http.MethodGet, recPath, bankingRead.Plaintext, "", "", http.StatusOK))
	if shown.ID != rec.ID || shown.Status != "in_progress" {
		t.Fatalf("unexpected show response: %+v", shown)
	}

	// Out-of-balance complete returns 422 with exact Laravel client-safe message and NO cents leak!
	oobRes := a.request(http.MethodPost, recPath+"/complete", bankingWrite.Plaintext, "", `{}`, http.StatusUnprocessableEntity)
	var oobBody struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(oobRes.Body.Bytes(), &oobBody); err != nil {
		t.Fatal(err)
	}
	const wantOOB = "The reconciliation is out of balance; adjust marked items until the difference is zero."
	if oobBody.Message != wantOOB || strings.Contains(oobBody.Message, "12345") || strings.Contains(oobBody.Message, "123.45") {
		t.Fatalf("oob message = %q, want %q", oobBody.Message, wantOOB)
	}

	// Update validation: missing field, wrong-account line, cross-tenant line all return 422.
	a.request(http.MethodPatch, recPath, bankingWrite.Plaintext, "", `{}`, http.StatusUnprocessableEntity)
	a.request(http.MethodPatch, recPath, bankingWrite.Plaintext, "", fmt.Sprintf(`{"marked_line_ids":[%d]}`, savBankLineID), http.StatusUnprocessableEntity)
	a.request(http.MethodPatch, recPath, bankingWrite.Plaintext, "", fmt.Sprintf(`{"marked_line_ids":[%d]}`, otherBankLineID), http.StatusUnprocessableEntity)

	// Replace marked_line_ids with the two auto-marked lines + deposit bank line (with duplicate to verify dedupe).
	patchBody := fmt.Sprintf(`{"marked_line_ids":[%d,%d,%d,%d]}`, rec.MarkedLineIDs[0], rec.MarkedLineIDs[1], depBankLineID, depBankLineID)
	patched := readData[bankReconciliationResource](t, a.request(http.MethodPatch, recPath, bankingWrite.Plaintext, "", patchBody, http.StatusOK))
	if len(patched.MarkedLineIDs) != 3 {
		t.Fatalf("expected 3 deduped marked lines, got %v", patched.MarkedLineIDs)
	}

	// Complete succeeds with 200.
	completed := readData[bankReconciliationResource](t, a.request(http.MethodPost, recPath+"/complete", bankingWrite.Plaintext, "", `{}`, http.StatusOK))
	if completed.Status != "completed" || completed.CompletedAt == nil || completed.CompletedByUserID != nil {
		t.Fatalf("unexpected completed response: %+v", completed)
	}

	// Updating or re-completing a completed reconciliation returns 409.
	a.request(http.MethodPatch, recPath, bankingWrite.Plaintext, "", `{"marked_line_ids":[]}`, http.StatusConflict)
	a.request(http.MethodPost, recPath+"/complete", bankingWrite.Plaintext, "", `{}`, http.StatusConflict)

	// Reconciled deposit journal entry is now locked against PATCH and DELETE (422) via REST v1!
	depPath := fmt.Sprintf("%s/%d", journalEntriesURL, dep.ID)
	lockRes := a.request(http.MethodPatch, depPath, bankingWrite.Plaintext, "",
		`{"entry_date":"2026-05-15","memo":"Try edit","lines":[{"account_id":201,"debit_cents":12345,"credit_cents":0},{"account_id":204,"debit_cents":0,"credit_cents":12345}]}`, http.StatusUnprocessableEntity)
	if !strings.Contains(lockRes.Body.String(), "reconciled bank line") {
		t.Fatalf("expected reconciled lock message, got %s", lockRes.Body.String())
	}
	a.request(http.MethodDelete, depPath, bankingWrite.Plaintext, "", "", http.StatusUnprocessableEntity)

	// Open & complete a second reconciliation on Chequing (201) and an in-progress one on Visa (203).
	rec2Raw := a.request(http.MethodPost, bankReconciliationsURL, resourceWrite.Plaintext, "",
		`{"account_id":201,"statement_date":"2026-06-30","ending_balance_cents":12100}`, http.StatusCreated)
	if !strings.Contains(rec2Raw.Body.String(), `"marked_line_ids":[]`) {
		t.Fatalf("empty marked_line_ids must serialize as [], got %s", rec2Raw.Body.String())
	}
	rec2 := readData[bankReconciliationResource](t, rec2Raw)
	if rec2.BeginningBalanceCents != 12100 || len(rec2.MarkedLineIDs) != 0 {
		t.Fatalf("unexpected rec2: %+v", rec2)
	}
	rec2Path := fmt.Sprintf("%s/%d", bankReconciliationsURL, rec2.ID)
	a.request(http.MethodPut, rec2Path, bankingWrite.Plaintext, "", `{"marked_line_ids":[]}`, http.StatusOK)
	a.request(http.MethodPost, rec2Path+"/complete", bankingWrite.Plaintext, "", `{}`, http.StatusOK)

	visaRec := readData[bankReconciliationResource](t, a.request(http.MethodPost, bankReconciliationsURL, resourceWrite.Plaintext, "",
		`{"account_id":203,"statement_date":"2026-05-15","ending_balance_cents":0}`, http.StatusCreated))
	visaPath := fmt.Sprintf("%s/%d", bankReconciliationsURL, visaRec.ID)

	// List filtering, sorting, and pagination meta/links.
	var listResp struct {
		Data  []bankReconciliationResource `json:"data"`
		Links pageLinks                    `json:"links"`
		Meta  pageMeta                     `json:"meta"`
	}
	res := a.request(http.MethodGet, bankReconciliationsURL+"?account_id=201&status=completed&from=2026-05-01&to=2026-06-30&per_page=1&sort=statement_date&direction=desc", bankingRead.Plaintext, "", "", http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Meta.Total != 2 || len(listResp.Data) != 1 || listResp.Data[0].ID != rec2.ID || listResp.Links.Next == nil || !strings.Contains(*listResp.Links.Next, "account_id=201") {
		t.Fatalf("unexpected filtered list: %+v", listResp)
	}
	// Verify ascending id sort returns rec before rec2.
	ascRes := a.request(http.MethodGet, bankReconciliationsURL+"?account_id=201&sort=id&direction=asc", bankingRead.Plaintext, "", "", http.StatusOK)
	if err := json.Unmarshal(ascRes.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Data) != 2 || listResp.Data[0].ID != rec.ID || listResp.Data[1].ID != rec2.ID {
		t.Fatalf("unexpected asc id sort: %+v", listResp.Data)
	}
	a.request(http.MethodGet, bankReconciliationsURL+"?from=not-a-date", bankingRead.Plaintext, "", "", http.StatusUnprocessableEntity)

	// Deleting an older completed reconciliation returns 409 Conflict.
	a.request(http.MethodDelete, recPath, bankingWrite.Plaintext, "", "", http.StatusConflict)

	// Cancel in-progress visaRec -> 204, then undo rec2 -> 204, then undo rec1 -> 204.
	a.request(http.MethodDelete, visaPath, bankingWrite.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, visaPath, bankingRead.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, rec2Path, bankingWrite.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodDelete, recPath, bankingWrite.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, recPath, bankingRead.Plaintext, "", "", http.StatusNotFound)

	// After undoing rec1, the deposit journal entry can be voided via REST v1!
	a.request(http.MethodDelete, depPath, bankingWrite.Plaintext, "", "", http.StatusOK)

	// Verify audit rows exist without leaking API key material, and audit chain verifies cleanly.
	assertAudit(t, a.app, a.company.Id, "bank_reconciliation.started", resourceWrite.ID, "key", resourceWrite.Plaintext, digest(resourceWrite.Plaintext))
	assertAudit(t, a.app, a.company.Id, "bank_reconciliation.updated", bankingWrite.ID, "key", bankingWrite.Plaintext, digest(bankingWrite.Plaintext))
	assertAudit(t, a.app, a.company.Id, "bank_reconciliation.completed", bankingWrite.ID, "key", bankingWrite.Plaintext, digest(bankingWrite.Plaintext))
	assertAudit(t, a.app, a.company.Id, "bank_reconciliation.cancelled", bankingWrite.ID, "key", bankingWrite.Plaintext, digest(bankingWrite.Plaintext))
	assertAudit(t, a.app, a.company.Id, "bank_reconciliation.undone", bankingWrite.ID, "key", bankingWrite.Plaintext, digest(bankingWrite.Plaintext))

	auditRep, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit verify failed: ok=%v err=%v", auditRep.OK, err)
	}
}

func TestBankReconciliationsV1PeriodLockAndDisabledSection(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["banking:write"]`)
	reader := a.issue(a.path, a.token, `["banking:read"]`)

	a.bankRecAccount(a.company.Id, 401, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 402, "6010", "Bank Fees", "expense", "expense", "debit", "")

	// Lock period through 2026-04-30: service charge dated 2026-04-30 fails with 422 and rolls back rec creation.
	a.company.Set("lock_date", "2026-04-30")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	res := a.request(http.MethodPost, bankReconciliationsURL, writer.Plaintext, "",
		`{"account_id":401,"statement_date":"2026-04-30","ending_balance_cents":-500,"service_charge":{"cents":500,"account_id":402}}`, http.StatusUnprocessableEntity)
	if !strings.Contains(res.Body.String(), "accounting period for this date is locked") {
		t.Fatalf("unexpected lock error: %s", res.Body.String())
	}
	if recs, err := a.app.FindRecordsByFilter(ledger.CollectionBankReconciliations, "company = {:c}", "", 0, 0, dbx.Params{"c": a.company.Id}); err != nil || len(recs) != 0 {
		t.Fatalf("locked period left %d recs behind (err=%v)", len(recs), err)
	}

	// Clear lock_date, then disable banking section platform-wide -> 404 for both read and write!
	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	disabled := a.save("site_settings", map[string]any{
		"key":     access.SiteSettingDisabledSections,
		"enabled": true,
		"value":   []string{string(auth.SectionAccounting)},
	})
	a.request(http.MethodGet, bankReconciliationsURL, reader.Plaintext, "", "", http.StatusOK)
	disabled.Set("value", []string{string(auth.SectionBanking)})
	if err := a.app.Save(disabled); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodGet, bankReconciliationsURL, reader.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodPost, bankReconciliationsURL, writer.Plaintext, "",
		`{"account_id":401,"statement_date":"2026-05-31","ending_balance_cents":0}`, http.StatusNotFound)
}
