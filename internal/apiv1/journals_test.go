package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const journalEntriesURL = "/api/v1/journal-entries"

func TestJournalCreateAndPostRollsBackOnOutboxFailure(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["journal-entries:read","journal-entries:write"]`)
	bank := a.journalAccount(a.company.Id, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	a.journalAccount(a.company.Id, 102, "4000", "Sales", "income", "income", "credit", "")
	before, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !before.OK {
		t.Fatalf("initial audit report: %+v, %v", before, err)
	}

	hook := a.app.OnRecordCreate(ledger.CollectionOutbox)
	injected := false
	hookID := hook.BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("kind") == "journal_entry.posted" {
			injected = true
			return errors.New("synthetic posted outbox failure")
		}
		return e.Next()
	})
	t.Cleanup(func() { hook.Unbind(hookID) })
	body := journalBody("2026-05-20", "Atomic post", 101, 102, 5000, "")
	headers := map[string]string{"Idempotency-Key": "atomic-post-test"}
	a.requestWithHeaders(http.MethodPost, journalEntriesURL, key.Plaintext, headers, body, http.StatusInternalServerError)
	hook.Unbind(hookID)
	if !injected {
		t.Fatal("posting did not reach the injected failure")
	}

	var list struct {
		Data []journalEntryResource `json:"data"`
	}
	response := a.request(http.MethodGet, journalEntriesURL, key.Plaintext, "", "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || len(list.Data) != 0 {
		t.Fatalf("journal persisted after failed post: %s", response.Body.String())
	}
	reloaded, err := a.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if err != nil || reloaded.GetInt64("balance_cents") != 0 {
		t.Fatalf("account balance did not roll back: %v", err)
	}
	after, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !after.OK || after.CheckedRows != before.CheckedRows {
		t.Fatalf("audit rows did not roll back: %+v, %v", after, err)
	}
	created := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodPost, journalEntriesURL,
		key.Plaintext, headers, body, http.StatusCreated))
	if !created.IsPosted {
		t.Fatal("retry did not create a posted journal")
	}
}

func (a *apiTest) journalAccount(companyID string, publicID int64, code, name, accountType, subtype, normalBalance, currency string) *core.Record {
	a.t.Helper()
	fields := map[string]any{
		"company":        companyID,
		"public_id":      publicID,
		"code":           code,
		"name":           name,
		"type":           accountType,
		"subtype":        subtype,
		"normal_balance": normalBalance,
		"is_active":      true,
		"balance_cents":  0,
	}
	if currency != "" {
		fields["currency_code"] = currency
	}
	return a.save(ledger.CollectionAccounts, fields)
}

func (a *apiTest) journalContact(companyID string, publicID int64, name string, isCustomer, isVendor bool) *core.Record {
	a.t.Helper()
	return a.save(ledger.CollectionContacts, map[string]any{
		"company":      companyID,
		"public_id":    publicID,
		"display_name": name,
		"is_customer":  isCustomer,
		"is_vendor":    isVendor,
		"is_active":    true,
	})
}

func (a *apiTest) journalTaxAgency(companyID string, publicID int64, name, liabilityAccountID string) *core.Record {
	a.t.Helper()
	return a.save(ledger.CollectionTaxAgencies, map[string]any{
		"company":           companyID,
		"public_id":         publicID,
		"name":              name,
		"liability_account": liabilityAccountID,
		"is_active":         true,
	})
}

func (a *apiTest) journalTaxCode(companyID, agencyID string, publicID int64, code, name, rate string, isActive bool) *core.Record {
	a.t.Helper()
	return a.save(ledger.CollectionTaxCodes, map[string]any{
		"company":        companyID,
		"tax_agency":     agencyID,
		"public_id":      publicID,
		"code":           code,
		"name":           name,
		"rate":           rate,
		"applies_to":     "both",
		"is_recoverable": true,
		"is_active":      isActive,
	})
}

func (a *apiTest) requestWithHeaders(method, path, bearer string, headers map[string]string, body string, want int) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res := httptest.NewRecorder()
	a.router.ServeHTTP(res, req)
	if res.Code != want {
		a.t.Fatalf("%s %s returned status %d, want %d; body=%s", method, path, res.Code, want, res.Body.String())
	}
	return res
}

func journalBody(date, memo string, debitAcct, creditAcct, cents int64, extra string) string {
	extraPart := ""
	if extra != "" {
		extraPart = "," + extra
	}
	return fmt.Sprintf(`{"entry_date":%q,"memo":%q%s,"lines":[
		{"account_id":%d,"debit_cents":%d,"credit_cents":0,"memo":"debit leg"},
		{"account_id":%d,"debit_cents":0,"credit_cents":%d,"memo":"credit leg"}
	]}`, date, memo, extraPart, debitAcct, cents, creditAcct, cents)
}

func TestJournalEntriesLifecycleAndShape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:write"]`)
	reader := a.issue(a.path, a.token, `["accounting:read"]`)

	expense := a.journalAccount(a.company.Id, 101, "5100", "Office Supplies", "expense", "expense", "debit", "")
	bank := a.journalAccount(a.company.Id, 102, "1000", "Chequing", "asset", "bank", "debit", "")

	// Default POST creates and posts atomically with auto-generated JE-xxxxxx.
	res := a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Test entry", 101, 102, 5000, ""), 201)
	created := readData[journalEntryResource](t, res)

	if created.ID <= 0 || !strings.HasPrefix(created.EntryNo, "JE-") || created.EntryDate != "2026-05-20" ||
		created.Memo == nil || *created.Memo != "Test entry" || !created.IsPosted || created.Status != "posted" ||
		created.TotalDebitsCents != 5000 || created.TotalCreditsCents != 5000 ||
		created.PostedAt == nil || created.VoidedAt != nil ||
		created.ReversedByEntryID != nil || created.ReversesEntryID != nil || len(created.Lines) != 2 {
		t.Fatalf("unexpected posted journal entry: %+v", created)
	}
	if _, err := time.Parse(time.RFC3339, *created.PostedAt); err != nil {
		t.Fatalf("posted_at is not RFC3339: %v", err)
	}

	// Verify exact JSON keys match JournalEntryResource.php.
	var raw map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data := raw["data"].(map[string]any)
	for _, key := range []string{
		"id", "entry_no", "entry_date", "memo", "is_posted", "status",
		"total_debits_cents", "total_credits_cents", "posted_at", "voided_at",
		"reversed_by_entry_id", "reverses_entry_id", "lines",
	} {
		if _, ok := data[key]; !ok {
			t.Fatalf("missing header key %q", key)
		}
	}
	firstLine := data["lines"].([]any)[0].(map[string]any)
	for _, key := range []string{
		"id", "account_id", "contact_id", "tax_code_id", "debit_cents", "credit_cents",
		"memo", "currency_code", "fx_rate", "foreign_debit_cents", "foreign_credit_cents",
	} {
		if _, ok := firstLine[key]; !ok {
			t.Fatalf("missing line key %q", key)
		}
	}

	// Account balance caches updated atomically on post.
	reloadedExp, _ := a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	reloadedBank, _ := a.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 5000 || int64(reloadedBank.GetFloat("balance_cents")) != -5000 {
		t.Fatalf("unexpected balances after post: exp=%v bank=%v",
			reloadedExp.GetFloat("balance_cents"), reloadedBank.GetFloat("balance_cents"))
	}

	// Show returns the same entry for a read-only accounting key.
	entryPath := fmt.Sprintf("%s/%d", journalEntriesURL, created.ID)
	shown := readData[journalEntryResource](t, a.request(http.MethodGet, entryPath, reader.Plaintext, "", "", 200))
	if shown.ID != created.ID || shown.Status != "posted" || len(shown.Lines) != 2 {
		t.Fatalf("unexpected show: %+v", shown)
	}

	// Unbalanced default POST returns 422 and rolls back completely.
	unbalanced := `{"entry_date":"2026-05-21","memo":"Bad","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0},
		{"account_id":102,"debit_cents":0,"credit_cents":4000}
	]}`
	a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", unbalanced, 422)
	allEntries, err := a.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:c}", "", 0, 0, dbx.Params{"c": a.company.Id})
	if err != nil || len(allEntries) != 1 {
		t.Fatalf("unbalanced store was not rolled back: count=%d err=%v", len(allEntries), err)
	}

	// Overwrite posted entry in place via PATCH and verify balances recompute.
	updated := readData[journalEntryResource](t, a.request(http.MethodPatch, entryPath, writer.Plaintext, "",
		journalBody("2026-05-22", "Adjusted posted", 101, 102, 12300, ""), 200))
	if updated.TotalDebitsCents != 12300 || updated.Status != "posted" || updated.EntryNo != created.EntryNo ||
		updated.Memo == nil || *updated.Memo != "Adjusted posted" {
		t.Fatalf("unexpected posted update: %+v", updated)
	}
	reloadedExp, _ = a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	reloadedBank, _ = a.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 12300 || int64(reloadedBank.GetFloat("balance_cents")) != -12300 {
		t.Fatalf("unexpected balances after posted update: exp=%v bank=%v",
			reloadedExp.GetFloat("balance_cents"), reloadedBank.GetFloat("balance_cents"))
	}

	// Reject overwriting posted entry into unbalanced state with 422.
	a.request(http.MethodPatch, entryPath, writer.Plaintext, "", unbalanced, 422)

	// Reject posting an already-posted entry with 409.
	a.request(http.MethodPost, entryPath+"/post", writer.Plaintext, "", "", 409)

	// Draft lifecycle: create with post=false (can be unbalanced), edit, post, then void via DELETE.
	unbalancedDraft := `{"post":false,"entry_date":"2026-05-25","memo":"Work in progress","lines":[
		{"account_id":101,"debit_cents":7000,"credit_cents":0},
		{"account_id":102,"debit_cents":0,"credit_cents":5000}
	]}`
	draft := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", unbalancedDraft, 201))
	if draft.IsPosted || draft.Status != "draft" || draft.PostedAt != nil || draft.TotalDebitsCents != 7000 || draft.TotalCreditsCents != 5000 {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	draftPath := fmt.Sprintf("%s/%d", journalEntriesURL, draft.ID)

	// Cannot post unbalanced draft.
	a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "{}", 422)

	// Fix draft via PUT, then post via /post.
	draft = readData[journalEntryResource](t, a.request(http.MethodPut, draftPath, writer.Plaintext, "",
		journalBody("2026-05-25", "Ready to post", 101, 102, 9900, ""), 200))
	if draft.Status != "draft" || draft.TotalDebitsCents != 9900 {
		t.Fatalf("unexpected draft update: %+v", draft)
	}
	postedDraft := readData[journalEntryResource](t, a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "{}", 200))
	if !postedDraft.IsPosted || postedDraft.Status != "posted" || postedDraft.PostedAt == nil {
		t.Fatalf("unexpected posted draft: %+v", postedDraft)
	}

	// DELETE on posted entry voids it (200) and writes a posted reversing entry.
	voided := readData[journalEntryResource](t, a.request(http.MethodDelete, draftPath, writer.Plaintext, "", "", 200))
	if voided.Status != "void" || voided.VoidedAt == nil || voided.ReversedByEntryID == nil {
		t.Fatalf("unexpected void response: %+v", voided)
	}
	reversal := readData[journalEntryResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", journalEntriesURL, *voided.ReversedByEntryID), reader.Plaintext, "", "", 200))
	if !reversal.IsPosted || reversal.Status != "posted" || reversal.ReversesEntryID == nil || *reversal.ReversesEntryID != draft.ID {
		t.Fatalf("unexpected reversal entry: %+v", reversal)
	}
	// Balances return to 12300 / -12300 (only the first entry remains net active).
	reloadedExp, _ = a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 12300 {
		t.Fatalf("expected expense balance 12300 after void, got %v", reloadedExp.GetFloat("balance_cents"))
	}

	// Voided entry cannot be edited, posted, or voided again (all 409).
	a.request(http.MethodPatch, draftPath, writer.Plaintext, "", journalBody("2026-05-25", "Nope", 101, 102, 100, ""), 409)
	a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "", 409)
	a.request(http.MethodDelete, draftPath, writer.Plaintext, "", "", 409)

	// DELETE on a draft entry permanently deletes the header and its lines (204).
	disposable := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-26", "Throwaway draft", 101, 102, 3000, `"post":false`), 201))
	dispPath := fmt.Sprintf("%s/%d", journalEntriesURL, disposable.ID)
	a.request(http.MethodDelete, dispPath, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, dispPath, reader.Plaintext, "", "", 404)

	// Audit chain must be valid and contain machine actor records without secrets.
	assertAudit(t, a.app, a.company.Id, "journal_entry.created", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "journal_entry.updated", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "journal_entry.posted", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "journal_entry.voided", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "journal_entry.deleted", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "journal_line.deleted", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	auditReport, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit chain broken after v1 journal lifecycle: report=%+v err=%v", auditReport, err)
	}
	integrityReport, err := ledger.CheckIntegrity(context.Background(), a.app, a.company.Id)
	if err != nil || !integrityReport.OK {
		t.Fatalf("ledger integrity broken after v1 journal lifecycle: report=%+v err=%v", integrityReport, err)
	}
}

func TestJournalEntriesListFilteringSortingPaginationAndScoping(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounting:write"]`)
	reader := a.issue(a.path, a.token, `["journal-entries:read"]`)
	acctOnly := a.issue(a.path, a.token, `["accounts:write"]`)

	a.journalAccount(a.company.Id, 101, "5100", "Expense", "expense", "expense", "debit", "")
	a.journalAccount(a.company.Id, 102, "1000", "Bank", "asset", "bank", "debit", "")

	// Scope checks.
	a.request(http.MethodGet, journalEntriesURL, "", "", "", 401)
	a.request(http.MethodGet, journalEntriesURL, acctOnly.Plaintext, "", "", 403)
	a.request(http.MethodPost, journalEntriesURL, reader.Plaintext, "",
		journalBody("2026-05-01", "Denied", 101, 102, 100, ""), 403)

	// Create 3 entries across dates and entry_nos.
	e1 := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-01", "Alpha rent", 101, 102, 1000, `"entry_no":"JE-A"`), 201))
	e2 := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-15", "Beta utilities", 101, 102, 2000, `"entry_no":"JE-C"`), 201))
	e3 := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-10", "Gamma supplies", 101, 102, 3000, `"entry_no":"JE-B"`), 201))

	// Duplicate entry_no in same company -> 422 on entry_no.
	errs := readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Dup", 101, 102, 500, `"entry_no":"JE-A"`), 422))
	if len(errs["entry_no"]) == 0 {
		t.Fatalf("expected entry_no validation error, got %+v", errs)
	}

	// Default sort is entry_date desc: e2 (May 15), e3 (May 10), e1 (May 01).
	var list struct {
		Data  []journalEntryResource `json:"data"`
		Links pageLinks              `json:"links"`
		Meta  pageMeta               `json:"meta"`
	}
	res := a.request(http.MethodGet, journalEntriesURL+"?per_page=2", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 3 || list.Meta.LastPage != 2 || len(list.Data) != 2 ||
		list.Data[0].ID != e2.ID || list.Data[1].ID != e3.ID || len(list.Data[0].Lines) != 2 {
		t.Fatalf("unexpected default list: %+v", list)
	}

	// Date range filter (?from & ?to) preserves params in pagination links.
	res = a.request(http.MethodGet, journalEntriesURL+"?from=2026-05-05&to=2026-05-15&per_page=1&sort=entry_no&direction=asc",
		reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 2 || len(list.Data) != 1 || list.Data[0].ID != e3.ID ||
		list.Links.Next == nil || !strings.Contains(*list.Links.Next, "from=2026-05-05") || !strings.Contains(*list.Links.Next, "to=2026-05-15") {
		t.Fatalf("unexpected filtered list: %+v", list)
	}

	// Invalid date filter returns 422.
	a.request(http.MethodGet, journalEntriesURL+"?from=not-a-date", reader.Plaintext, "", "", 422)

	// Search matches entry_no or memo.
	res = a.request(http.MethodGet, journalEntriesURL+"?search=utilities", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 1 || len(list.Data) != 1 || list.Data[0].ID != e2.ID {
		t.Fatalf("unexpected search list: %+v", list)
	}

	// Cross-tenant isolation: second company cannot see or mutate first company's entries.
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["journal-entries:write"]`)
	a.journalAccount(other.Id, 201, "5100", "Other Exp", "expense", "expense", "debit", "")
	a.journalAccount(other.Id, 202, "1000", "Other Bank", "asset", "bank", "debit", "")

	e1Path := fmt.Sprintf("%s/%d", journalEntriesURL, e1.ID)
	a.request(http.MethodGet, e1Path, foreign.Plaintext, "", "", 404)
	a.request(http.MethodPatch, e1Path, foreign.Plaintext, "", journalBody("2026-05-01", "Hack", 201, 202, 100, ""), 404)
	a.request(http.MethodPost, e1Path+"/post", foreign.Plaintext, "", "", 404)
	a.request(http.MethodDelete, e1Path, foreign.Plaintext, "", "", 404)
	// Foreign account_id on create -> 422.
	a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", journalBody("2026-05-01", "Cross acct", 201, 102, 100, ""), 422)

	// Revoked key fails immediately with 401.
	a.request(http.MethodDelete, a.path+"/"+reader.ID, a.token, "", "", 204)
	a.request(http.MethodGet, journalEntriesURL, reader.Plaintext, "", "", 401)
}

func TestJournalEntriesSourceLockPeriodLockAndClearedLineGuards(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:write"]`)
	a.journalAccount(a.company.Id, 101, "5100", "Expense", "expense", "expense", "debit", "")
	a.journalAccount(a.company.Id, 102, "1000", "Bank", "asset", "bank", "debit", "")

	// 1. Source-linked posted entry: update -> 409, delete -> 409.
	posted := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Linked posted", 101, 102, 5000, ""), 201))
	rec, err := journalEntryRecord(a.app, a.company.Id, posted.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("source_kind", "deposit")
	rec.Set("source_public_id", 1)
	rec.Set("has_source_public_id", true)
	if err := a.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	postedPath := fmt.Sprintf("%s/%d", journalEntriesURL, posted.ID)
	a.request(http.MethodPatch, postedPath, writer.Plaintext, "", journalBody("2026-05-20", "Tamper", 101, 102, 6000, ""), 409)
	a.request(http.MethodDelete, postedPath, writer.Plaintext, "", "", 409)

	// 2. Source-linked draft entry: delete -> 422 (matching JournalEntryLifecycleTest), post -> 409.
	draft := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Linked draft", 101, 102, 5000, `"post":false`), 201))
	draftRec, err := journalEntryRecord(a.app, a.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	draftRec.Set("source_kind", "deposit")
	draftRec.Set("source_public_id", 2)
	draftRec.Set("has_source_public_id", true)
	if err := a.app.Save(draftRec); err != nil {
		t.Fatal(err)
	}
	draftPath := fmt.Sprintf("%s/%d", journalEntriesURL, draft.ID)
	a.request(http.MethodDelete, draftPath, writer.Plaintext, "", "", 422)
	a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "", 409)
	a.request(http.MethodGet, draftPath, writer.Plaintext, "", "", 200)

	// 3. Cleared/reconciled line blocks overwriting and voiding a posted entry with 422.
	clearedEntry := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Reconciled entry", 101, 102, 5000, ""), 201))
	clearedRec, _ := journalEntryRecord(a.app, a.company.Id, clearedEntry.ID)
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:e}", "", 0, 0, dbx.Params{"e": clearedRec.Id})
	if err != nil || len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d err=%v", len(lines), err)
	}
	lines[1].Set("cleared_at", time.Now().UTC())
	if err := a.app.Save(lines[1]); err != nil {
		t.Fatal(err)
	}
	clearedPath := fmt.Sprintf("%s/%d", journalEntriesURL, clearedEntry.ID)
	res := a.request(http.MethodPatch, clearedPath, writer.Plaintext, "",
		journalBody("2026-05-20", "Try change", 101, 102, 12300, ""), 422)
	if !strings.Contains(res.Body.String(), "reconciled bank line") {
		t.Fatalf("expected reconciled bank line message, got %s", res.Body.String())
	}
	a.request(http.MethodDelete, clearedPath, writer.Plaintext, "", "", 422)
	unchanged := readData[journalEntryResource](t, a.request(http.MethodGet, clearedPath, writer.Plaintext, "", "", 200))
	if unchanged.TotalDebitsCents != 5000 {
		t.Fatalf("reconciled entry was mutated: %+v", unchanged)
	}

	// 4. Period lock blocks posting and posted edits across lock_date, while warn_date does not block v1.
	a.company.Set("lock_date", "2026-04-30")
	a.company.Set("warn_date", "2026-12-31")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	// Warn-only date succeeds for v1.
	warnEntry := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-06-01", "Warn date allowed", 101, 102, 1000, ""), 201))
	// Moving a posted entry into a locked period is refused with 422.
	a.request(http.MethodPatch, fmt.Sprintf("%s/%d", journalEntriesURL, warnEntry.ID), writer.Plaintext, "",
		journalBody("2026-04-15", "Move into locked", 101, 102, 1000, ""), 422)
	// Locked date fails on store+post with 422.
	a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-04-15", "Locked post", 101, 102, 1000, ""), 422)
	// Draft in locked period can be saved, then fails on /post with 422.
	lockedDraft := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-04-15", "Locked draft", 101, 102, 1000, `"post":false`), 201))
	a.request(http.MethodPost, fmt.Sprintf("%s/%d/post", journalEntriesURL, lockedDraft.ID), writer.Plaintext, "", "", 422)
}

func TestJournalMachineWritesRespectStaffEditLock(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:read","journal-entries:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["journal-entries:write"]`)

	a.journalAccount(a.company.Id, 101, "5100", "Expense", "expense", "expense", "debit", "")
	a.journalAccount(a.company.Id, 102, "1000", "Bank", "asset", "bank", "debit", "")

	draft := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-20", "Locked draft", 101, 102, 5000, `"post":false`), 201))
	rec, err := journalEntryRecord(a.app, a.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", journalEntriesURL, draft.ID)

	// Staff acquires lease on native PocketBase record ID.
	leaseRes := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":"journal_entries","record_id":%q}`, rec.Id), 200)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
	}
	if err := json.Unmarshal(leaseRes.Body.Bytes(), &lease); err != nil || !lease.Acquired || lease.Token == "" {
		t.Fatalf("staff could not acquire journal edit lock: %s", leaseRes.Body.String())
	}

	updateBody := journalBody("2026-05-20", "Mutated while locked", 101, 102, 8000, "")
	for _, tc := range []struct {
		method string
		url    string
		body   string
	}{
		{http.MethodPut, path, updateBody},
		{http.MethodPatch, path, updateBody},
		{http.MethodPost, path + "/post", "{}"},
		{http.MethodDelete, path, ""},
	} {
		locked := a.request(tc.method, tc.url, writer.Plaintext, "", tc.body, http.StatusLocked)
		if locked.Header().Get("Retry-After") == "" ||
			strings.Contains(locked.Body.String(), lease.Token) ||
			strings.Contains(locked.Body.String(), a.owner.GetString("name")) {
			t.Fatalf("bad 423 response for %s %s: headers=%v body=%s", tc.method, tc.url, locked.Header(), locked.Body.String())
		}
		// Cross-tenant caller must still see 404, never 423.
		a.request(tc.method, tc.url, foreign.Plaintext, "", tc.body, http.StatusNotFound)
	}

	// Record must remain unchanged.
	still := readData[journalEntryResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if still.Status != "draft" || still.TotalDebitsCents != 5000 {
		t.Fatalf("rejected machine request mutated locked entry: %+v", still)
	}

	// Release staff lease -> machine writes succeed.
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, lease.Token), 204)
	updated := readData[journalEntryResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", updateBody, 200))
	if updated.TotalDebitsCents != 8000 {
		t.Fatalf("update failed after lease release: %+v", updated)
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
}

func TestJournalEntriesControlContactsForeignCurrencyTaxValidationAndIdempotency(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:write"]`)

	a.journalAccount(a.company.Id, 101, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	a.journalAccount(a.company.Id, 102, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	a.journalAccount(a.company.Id, 103, "1000", "CAD Bank", "asset", "bank", "debit", "")
	a.journalAccount(a.company.Id, 104, "1015", "USD Bank", "asset", "bank", "debit", "USD")
	a.journalAccount(a.company.Id, 105, "2105", "USD Card", "liability", "credit_card", "credit", "USD")
	a.journalAccount(a.company.Id, 106, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")

	a.journalContact(a.company.Id, 501, "Acme Customer", true, false)
	a.journalContact(a.company.Id, 502, "Best Vendor", false, true)

	// 1. ControlAccountLineRules: AR requires customer; AP requires vendor.
	arMissingContact := `{"entry_date":"2026-05-20","lines":[
		{"account_id":101,"debit_cents":10000,"credit_cents":0},
		{"account_id":103,"debit_cents":0,"credit_cents":10000}
	]}`
	errs := readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", arMissingContact, 422))
	if len(errs["lines.0.contact_id"]) == 0 {
		t.Fatalf("expected lines.0.contact_id error, got %+v", errs)
	}

	arWithVendor := `{"entry_date":"2026-05-20","lines":[
		{"account_id":101,"contact_id":502,"debit_cents":10000,"credit_cents":0},
		{"account_id":103,"debit_cents":0,"credit_cents":10000}
	]}`
	errs = readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", arWithVendor, 422))
	if len(errs["lines.0.contact_id"]) == 0 {
		t.Fatalf("expected vendor rejected on AR line, got %+v", errs)
	}

	arWithCustomer := `{"entry_date":"2026-05-20","lines":[
		{"account_id":101,"contact_id":501,"debit_cents":10000,"credit_cents":0},
		{"account_id":102,"contact_id":502,"debit_cents":0,"credit_cents":10000}
	]}`
	arEntry := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", arWithCustomer, 201))
	if arEntry.Lines[0].ContactID == nil || *arEntry.Lines[0].ContactID != 501 ||
		arEntry.Lines[1].ContactID == nil || *arEntry.Lines[1].ContactID != 502 {
		t.Fatalf("control-account contacts not persisted: %+v", arEntry.Lines)
	}

	// 2. Unknown tax_code_id is rejected with 422 on lines.0.tax_code_id.
	withUnknownTaxCode := `{"entry_date":"2026-05-20","lines":[
		{"account_id":103,"debit_cents":1000,"credit_cents":0,"tax_code_id":1},
		{"account_id":106,"debit_cents":0,"credit_cents":1000}
	]}`
	errs = readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", withUnknownTaxCode, 422))
	if len(errs["lines.0.tax_code_id"]) == 0 || errs["lines.0.tax_code_id"][0] != "The selected tax code id is invalid." {
		t.Fatalf("expected lines.0.tax_code_id invalid error, got %+v", errs)
	}

	// 3. Foreign-currency lines: implied rate, derived home + rounding plug, and void swap.
	impliedBody := `{"entry_date":"2026-03-01","lines":[
		{"account_id":104,"debit_cents":1351234,"credit_cents":0,"foreign_debit_cents":1000000},
		{"account_id":106,"debit_cents":0,"credit_cents":1351234}
	]}`
	fxImplied := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", impliedBody, 201))
	if fxImplied.Lines[0].CurrencyCode == nil || *fxImplied.Lines[0].CurrencyCode != "USD" ||
		fxImplied.Lines[0].FXRate == nil || *fxImplied.Lines[0].FXRate != "1.351234" ||
		fxImplied.Lines[0].ForeignDebitCents != 1000000 || fxImplied.Lines[1].CurrencyCode != nil {
		t.Fatalf("unexpected implied FX entry: %+v", fxImplied.Lines)
	}

	// Rounding plug: 0.01 + 0.01 USD debits vs 0.02 USD credit @ 1.5 -> debits [2,2,0], credit [0,0,4].
	plugBody := `{"entry_date":"2026-03-01","lines":[
		{"account_id":104,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":1,"fx_rate":"1.5"},
		{"account_id":104,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":1,"fx_rate":"1.5"},
		{"account_id":105,"debit_cents":0,"credit_cents":0,"foreign_credit_cents":2,"fx_rate":"1.5"}
	]}`
	fxPlug := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", plugBody, 201))
	if fxPlug.Lines[0].DebitCents != 2 || fxPlug.Lines[1].DebitCents != 2 || fxPlug.Lines[2].CreditCents != 4 {
		t.Fatalf("rounding plug did not balance derived foreign lines: %+v", fxPlug.Lines)
	}

	// Voiding a foreign entry swaps foreign debit/credit on the reversal.
	voidedFX := readData[journalEntryResource](t, a.request(http.MethodDelete, fmt.Sprintf("%s/%d", journalEntriesURL, fxImplied.ID),
		writer.Plaintext, "", "", 200))
	revFX := readData[journalEntryResource](t, a.request(http.MethodGet, fmt.Sprintf("%s/%d", journalEntriesURL, *voidedFX.ReversedByEntryID),
		writer.Plaintext, "", "", 200))
	if revFX.Lines[0].CurrencyCode == nil || *revFX.Lines[0].CurrencyCode != "USD" ||
		revFX.Lines[0].ForeignCreditCents != 1000000 || revFX.Lines[0].ForeignDebitCents != 0 {
		t.Fatalf("void reversal did not swap foreign memo: %+v", revFX.Lines[0])
	}

	// Missing rate on a foreign-only line returns 422 on lines.0.fx_rate.
	missingRate := `{"entry_date":"2026-03-01","lines":[
		{"account_id":104,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":100000},
		{"account_id":106,"debit_cents":0,"credit_cents":135000}
	]}`
	errs = readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", missingRate, 422))
	if len(errs["lines.0.fx_rate"]) == 0 {
		t.Fatalf("expected lines.0.fx_rate error when rate missing, got %+v", errs)
	}

	// Complete foreign memo on home-currency line is preserved; partial memo is refused with 422.
	completeHomeMemo := `{"entry_date":"2026-03-01","lines":[
		{"account_id":104,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":100000,"fx_rate":"1.35"},
		{"account_id":106,"debit_cents":0,"credit_cents":135000,"currency_code":"USD","fx_rate":"1.35","foreign_credit_cents":100000}
	]}`
	homeMemoEntry := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", completeHomeMemo, 201))
	if homeMemoEntry.Lines[1].CurrencyCode == nil || *homeMemoEntry.Lines[1].CurrencyCode != "USD" ||
		homeMemoEntry.Lines[1].ForeignCreditCents != 100000 {
		t.Fatalf("complete foreign memo on home line not preserved: %+v", homeMemoEntry.Lines[1])
	}
	partialHomeMemo := `{"entry_date":"2026-03-01","lines":[
		{"account_id":104,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":100000,"fx_rate":"1.35"},
		{"account_id":106,"debit_cents":0,"credit_cents":135000,"fx_rate":"1.35"}
	]}`
	errs = readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", partialHomeMemo, 422))
	if len(errs["lines.1.fx_rate"]) == 0 {
		t.Fatalf("expected lines.1.fx_rate error on partial home memo, got %+v", errs)
	}

	// Foreign validation rejections: currency mismatch, opposite sides, >8 decimals, home != foreign*rate.
	for _, tc := range []struct {
		name  string
		line  string
		field string
	}{
		{"currency mismatch", `{"account_id":104,"debit_cents":135000,"credit_cents":0,"currency_code":"EUR","fx_rate":"1.35"}`, "lines.0.currency_code"},
		{"opposite sides", `{"account_id":104,"debit_cents":135000,"credit_cents":0,"foreign_credit_cents":100000}`, "lines.0.foreign_debit_cents"},
		{"too many decimals", `{"account_id":104,"debit_cents":135000,"credit_cents":0,"fx_rate":"1.350000001"}`, "lines.0.fx_rate"},
		{"mismatched amount", `{"account_id":104,"debit_cents":1350000,"credit_cents":0,"foreign_debit_cents":100000,"fx_rate":"1.35"}`, "lines.0.foreign_debit_cents"},
	} {
		body := fmt.Sprintf(`{"entry_date":"2026-03-01","lines":[%s,{"account_id":106,"debit_cents":0,"credit_cents":135000}]}`, tc.line)
		e := readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", body, 422))
		if len(e[tc.field]) == 0 {
			t.Fatalf("%s: expected error on %s, got %+v", tc.name, tc.field, e)
		}
	}

	// 4. Optional Idempotency-Key: create replay, payload clash (409), draft-delete replay (204), and posted-void replay (200).
	idemBody := journalBody("2026-05-28", "Idempotent draft", 103, 106, 4200, `"post":false`)
	first := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext,
		map[string]string{"Idempotency-Key": "create-1"}, idemBody, 201))
	second := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext,
		map[string]string{"Idempotency-Key": "create-1"}, idemBody, 201))
	if first.ID != second.ID {
		t.Fatalf("idempotent create returned different IDs: %d vs %d", first.ID, second.ID)
	}
	a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext,
		map[string]string{"Idempotency-Key": "create-1"},
		journalBody("2026-05-28", "Different payload", 103, 106, 4200, `"post":false`), 409)

	idemPath := fmt.Sprintf("%s/%d", journalEntriesURL, first.ID)
	a.requestWithHeaders(http.MethodDelete, idemPath, writer.Plaintext, map[string]string{"Idempotency-Key": "del-1"}, "", 204)
	a.requestWithHeaders(http.MethodDelete, idemPath, writer.Plaintext, map[string]string{"Idempotency-Key": "del-1"}, "", 204)

	postedForIdem := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "",
		journalBody("2026-05-28", "Idempotent posted", 103, 106, 1500, ""), 201))
	postedIdemPath := fmt.Sprintf("%s/%d", journalEntriesURL, postedForIdem.ID)
	void1 := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodDelete, postedIdemPath, writer.Plaintext,
		map[string]string{"Idempotency-Key": "void-1"}, "", 200))
	void2 := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodDelete, postedIdemPath, writer.Plaintext,
		map[string]string{"Idempotency-Key": "void-1"}, "", 200))
	if void1.Status != "void" || void2.Status != "void" || *void1.ReversedByEntryID != *void2.ReversedByEntryID {
		t.Fatalf("idempotent void replay mismatch: %+v vs %+v", void1, void2)
	}
}

func TestJournalEntriesResolveStoredExchangeRatesAsOfPostingDate(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["journal-entries:write"]`)
	a.journalAccount(a.company.Id, 101, "1010", "USD Bank", "asset", "bank", "debit", "USD")
	a.journalAccount(a.company.Id, 102, "3000", "Equity", "equity", "equity", "credit", "")
	other := a.createCompany("other-company")
	for _, rate := range []ledger.ExchangeRateWriteInput{
		{RateDate: "2026-05-08", Rate: "1.25", Source: ledger.ExchangeRateSourceAPI},
		{CompanyID: a.company.Id, RateDate: "2026-05-10", Rate: "1.35", Source: ledger.ExchangeRateSourceManual},
		{CompanyID: a.company.Id, RateDate: "2026-06-01", Rate: "2", Source: ledger.ExchangeRateSourceManual},
		{CompanyID: other.Id, RateDate: "2026-05-09", Rate: "3", Source: ledger.ExchangeRateSourceManual},
	} {
		rate.BaseCode, rate.QuoteCode = "USD", "CAD"
		if _, err := ledger.UpsertExchangeRate(a.app, rate); err != nil {
			t.Fatal(err)
		}
	}
	body := func(date string, homeCents int64) string {
		return fmt.Sprintf(`{"entry_date":%q,"lines":[
			{"account_id":101,"debit_cents":0,"credit_cents":0,"foreign_debit_cents":10000},
			{"account_id":102,"debit_cents":0,"credit_cents":%d}
		]}`, date, homeCents)
	}
	missing := readValidation(t, a.request(http.MethodPost, journalEntriesURL, key.Plaintext, "",
		body("2026-05-07", 12500), http.StatusUnprocessableEntity))
	if len(missing["lines.0.fx_rate"]) == 0 {
		t.Fatalf("future rate unexpectedly available: %v", missing)
	}
	created := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, key.Plaintext, "",
		body("2026-05-09", 12500), http.StatusCreated))
	if created.Lines[0].FXRate == nil || *created.Lines[0].FXRate != "1.25" || created.TotalDebitsCents != 12500 {
		t.Fatalf("shared historical rate did not apply: %+v", created.Lines)
	}
	path := fmt.Sprintf("%s/%d", journalEntriesURL, created.ID)
	updated := readData[journalEntryResource](t, a.request(http.MethodPatch, path, key.Plaintext, "",
		body("2026-05-11", 13500), http.StatusOK))
	if updated.Lines[0].FXRate == nil || *updated.Lines[0].FXRate != "1.35" || updated.TotalDebitsCents != 13500 {
		t.Fatalf("tenant override did not apply: %+v", updated.Lines)
	}
}

func TestJournalEntriesTaxCodeRoundTripNullDeleteAndReversal(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:read","journal-entries:write"]`)
	reader := a.issue(a.path, a.token, `["accounting:read"]`)

	expense := a.journalAccount(a.company.Id, 101, "5100", "Office Supplies", "expense", "expense", "debit", "")
	bank := a.journalAccount(a.company.Id, 102, "1000", "Chequing", "asset", "bank", "debit", "")
	taxPayable := a.journalAccount(a.company.Id, 103, "2200", "GST/HST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", taxPayable.Id)
	gst := a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	hst := a.journalTaxCode(a.company.Id, agency.Id, 702, "HST", "HST 13%", "13", true)
	inactiveCode := a.journalTaxCode(a.company.Id, agency.Id, 703, "OLD", "Inactive Tax", "7", false)
	a.journalTaxCode(a.company.Id, agency.Id, 704, "TMP", "Temporary Tax", "5", true)

	// 1. POST posted entry with tax_code_id reporting tag: amounts and balances must NOT change.
	createBody := `{"entry_date":"2026-05-20","memo":"Tagged posted","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0,"tax_code_id":701,"memo":"debit tagged"},
		{"account_id":102,"debit_cents":0,"credit_cents":5000,"tax_code_id":null,"memo":"credit untagged"}
	]}`
	created := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", createBody, http.StatusCreated))
	if !created.IsPosted || created.TotalDebitsCents != 5000 || created.TotalCreditsCents != 5000 || len(created.Lines) != 2 {
		t.Fatalf("unexpected posted entry with tax code: %+v", created)
	}
	if created.Lines[0].TaxCodeID == nil || *created.Lines[0].TaxCodeID != 701 || created.Lines[1].TaxCodeID != nil {
		t.Fatalf("unexpected tax_code_id on created lines: %+v", created.Lines)
	}
	if created.Lines[0].DebitCents != 5000 || created.Lines[1].CreditCents != 5000 {
		t.Fatalf("tax_code_id altered posting amounts: %+v", created.Lines)
	}

	reloadedExp, _ := a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	reloadedBank, _ := a.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 5000 || int64(reloadedBank.GetFloat("balance_cents")) != -5000 {
		t.Fatalf("tax_code_id altered account balances: exp=%v bank=%v",
			reloadedExp.GetFloat("balance_cents"), reloadedBank.GetFloat("balance_cents"))
	}

	// Verify native relation stores the tax_codes PocketBase record ID, and empty string when null.
	entryRec, err := journalEntryRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	storedLines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:e}", "+line_order", 0, 0, dbx.Params{"e": entryRec.Id})
	if err != nil || len(storedLines) != 2 {
		t.Fatalf("expected 2 stored lines, got %d err=%v", len(storedLines), err)
	}
	if storedLines[0].GetString("tax_code") != gst.Id || storedLines[1].GetString("tax_code") != "" {
		t.Fatalf("unexpected native journal_lines.tax_code relations: line0=%q line1=%q (want %q, %q)",
			storedLines[0].GetString("tax_code"), storedLines[1].GetString("tax_code"), gst.Id, "")
	}

	// Verify GET show and GET list both project tax_code_id as public_id or JSON null.
	entryPath := fmt.Sprintf("%s/%d", journalEntriesURL, created.ID)
	shown := readData[journalEntryResource](t, a.request(http.MethodGet, entryPath, reader.Plaintext, "", "", http.StatusOK))
	if shown.Lines[0].TaxCodeID == nil || *shown.Lines[0].TaxCodeID != 701 || shown.Lines[1].TaxCodeID != nil {
		t.Fatalf("show did not project tax_code_id: %+v", shown.Lines)
	}
	var list struct {
		Data []journalEntryResource `json:"data"`
	}
	listRes := a.request(http.MethodGet, journalEntriesURL, reader.Plaintext, "", "", http.StatusOK)
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil || len(list.Data) != 1 {
		t.Fatalf("list failed: %v body=%s", err, listRes.Body.String())
	}
	if list.Data[0].Lines[0].TaxCodeID == nil || *list.Data[0].Lines[0].TaxCodeID != 701 || list.Data[0].Lines[1].TaxCodeID != nil {
		t.Fatalf("list did not project tax_code_id: %+v", list.Data[0].Lines)
	}

	// 2. PUT/PATCH update on posted entry: swap tax_code_id, accept string ID & inactive code, clear with null/empty/omitted.
	putBody := `{"entry_date":"2026-05-20","memo":"Retagged via PUT","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0,"tax_code_id":"702"},
		{"account_id":102,"debit_cents":0,"credit_cents":5000,"tax_code_id":703}
	]}`
	retagged := readData[journalEntryResource](t, a.request(http.MethodPut, entryPath, writer.Plaintext, "", putBody, http.StatusOK))
	if retagged.Lines[0].TaxCodeID == nil || *retagged.Lines[0].TaxCodeID != 702 ||
		retagged.Lines[1].TaxCodeID == nil || *retagged.Lines[1].TaxCodeID != 703 {
		t.Fatalf("PUT did not update tax_code_id (including inactive code %q): %+v", inactiveCode.Id, retagged.Lines)
	}
	storedLines, _ = a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:e}", "+line_order", 0, 0, dbx.Params{"e": entryRec.Id})
	if storedLines[0].GetString("tax_code") != hst.Id || storedLines[1].GetString("tax_code") != inactiveCode.Id {
		t.Fatalf("native tax_code not updated on PUT: %q / %q", storedLines[0].GetString("tax_code"), storedLines[1].GetString("tax_code"))
	}

	// Clear tax_code_id via PATCH (empty string on line 0, omitted on line 1).
	clearBody := `{"entry_date":"2026-05-20","memo":"Cleared tags","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0,"tax_code_id":""},
		{"account_id":102,"debit_cents":0,"credit_cents":5000}
	]}`
	cleared := readData[journalEntryResource](t, a.request(http.MethodPatch, entryPath, writer.Plaintext, "", clearBody, http.StatusOK))
	if cleared.Lines[0].TaxCodeID != nil || cleared.Lines[1].TaxCodeID != nil || cleared.TotalDebitsCents != 5000 {
		t.Fatalf("PATCH did not clear tax_code_id to null: %+v", cleared.Lines)
	}

	// Re-apply GST on line 0 before testing accrual reversal and void reversal.
	reapplyBody := `{"entry_date":"2026-05-20","memo":"Ready for reversal","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0,"tax_code_id":701},
		{"account_id":102,"debit_cents":0,"credit_cents":5000}
	]}`
	a.request(http.MethodPatch, entryPath, writer.Plaintext, "", reapplyBody, http.StatusOK)

	// 3. Accrual reversal (ledger.ActionReverse) preserves tax_code_id on draft reversing lines.
	latestRec, err := journalEntryRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := access.NewAPIKeyPrincipal(a.app, writer.ID, a.company.Id, []string{"journal-entries:write"})
	if err != nil {
		t.Fatalf("build api key principal: %v", err)
	}
	accrualRev, err := ledger.NewService(a.app, access.New()).Execute(context.Background(), principal, a.company.Id, ledger.Command{
		Action:   ledger.ActionReverse,
		EntryID:  created.ID,
		Revision: latestRec.GetInt64("revision"),
		Date:     "2026-06-01",
	})
	if err != nil {
		t.Fatalf("accrual reverse failed: %v", err)
	}
	accrualRevEntry := readData[journalEntryResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", journalEntriesURL, accrualRev.EntryID), reader.Plaintext, "", "", http.StatusOK))
	if accrualRevEntry.IsPosted || accrualRevEntry.Lines[0].CreditCents != 5000 ||
		accrualRevEntry.Lines[0].TaxCodeID == nil || *accrualRevEntry.Lines[0].TaxCodeID != 701 ||
		accrualRevEntry.Lines[1].DebitCents != 5000 || accrualRevEntry.Lines[1].TaxCodeID != nil {
		t.Fatalf("accrual reversal did not preserve tax_code_id: %+v", accrualRevEntry.Lines)
	}
	// Clean up draft accrual reversal via HTTP DELETE (204) and confirm GST tax code still exists.
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", journalEntriesURL, accrualRev.EntryID), writer.Plaintext, "", "", http.StatusNoContent)
	if _, err := a.app.FindRecordById(ledger.CollectionTaxCodes, gst.Id); err != nil {
		t.Fatalf("deleting draft journal entry deleted referenced tax code: %v", err)
	}

	// 4. Voiding a posted entry via HTTP DELETE (200) creates a posted reversing entry that preserves tax_code_id.
	voided := readData[journalEntryResource](t, a.request(http.MethodDelete, entryPath, writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" || voided.ReversedByEntryID == nil {
		t.Fatalf("expected voided entry with reversal id, got %+v", voided)
	}
	voidRev := readData[journalEntryResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", journalEntriesURL, *voided.ReversedByEntryID), reader.Plaintext, "", "", http.StatusOK))
	if !voidRev.IsPosted || voidRev.Lines[0].DebitCents != 0 || voidRev.Lines[0].CreditCents != 5000 ||
		voidRev.Lines[0].TaxCodeID == nil || *voidRev.Lines[0].TaxCodeID != 701 ||
		voidRev.Lines[1].DebitCents != 5000 || voidRev.Lines[1].CreditCents != 0 || voidRev.Lines[1].TaxCodeID != nil {
		t.Fatalf("void reversal did not preserve tax_code_id and swapped amounts: %+v", voidRev.Lines)
	}

	// 5. Draft -> /post retains tax_code_id, and deleting the referenced tax_code record natively clears
	//    journal_lines.tax_code to '' (nullOnDelete semantics) without deleting the journal line.
	draftWithRemovable := `{"post":false,"entry_date":"2026-05-22","memo":"Draft with removable tax","lines":[
		{"account_id":101,"debit_cents":2500,"credit_cents":0,"tax_code_id":704},
		{"account_id":102,"debit_cents":0,"credit_cents":2500}
	]}`
	draft := readData[journalEntryResource](t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", draftWithRemovable, http.StatusCreated))
	if draft.IsPosted || draft.Lines[0].TaxCodeID == nil || *draft.Lines[0].TaxCodeID != 704 {
		t.Fatalf("draft did not retain tax_code_id: %+v", draft)
	}
	draftPath := fmt.Sprintf("%s/%d", journalEntriesURL, draft.ID)
	postedDraft := readData[journalEntryResource](t, a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "{}", http.StatusOK))
	if !postedDraft.IsPosted || postedDraft.Lines[0].TaxCodeID == nil || *postedDraft.Lines[0].TaxCodeID != 704 || postedDraft.TotalDebitsCents != 2500 {
		t.Fatalf("posting draft did not preserve tax_code_id: %+v", postedDraft)
	}

	taxWriter := a.issue(a.path, a.token, `["tax-codes:write"]`)
	a.request(http.MethodDelete, taxCodesURL+"/704", taxWriter.Plaintext, "", "", http.StatusNoContent)
	afterTaxDelete := readData[journalEntryResource](t, a.request(http.MethodGet, draftPath, reader.Plaintext, "", "", http.StatusOK))
	if len(afterTaxDelete.Lines) != 2 || afterTaxDelete.Lines[0].TaxCodeID != nil ||
		afterTaxDelete.Lines[0].DebitCents != 2500 || afterTaxDelete.Lines[1].CreditCents != 2500 {
		t.Fatalf("deleting tax_code broke or cascaded journal line: %+v", afterTaxDelete)
	}

	auditReport, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit chain broken after tax_code journal lifecycle: report=%+v err=%v", auditReport, err)
	}
	integrityReport, err := ledger.CheckIntegrity(context.Background(), a.app, a.company.Id)
	if err != nil || !integrityReport.OK {
		t.Fatalf("ledger integrity broken after tax_code journal lifecycle: report=%+v err=%v", integrityReport, err)
	}
}

func TestJournalEntriesTaxCodeValidationCrossTenantAndRollback(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["journal-entries:read","journal-entries:write"]`)

	expense := a.journalAccount(a.company.Id, 101, "5100", "Office Supplies", "expense", "expense", "debit", "")
	a.journalAccount(a.company.Id, 102, "1000", "Chequing", "asset", "bank", "debit", "")
	taxPayable := a.journalAccount(a.company.Id, 103, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", taxPayable.Id)
	ownTax := a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	ownTax2 := a.journalTaxCode(a.company.Id, agency.Id, 702, "HST", "HST 13%", "13", true)

	// Second tenant with its own tax code.
	other := a.createCompany("second")
	otherTaxPayable := a.journalAccount(other.Id, 203, "2200", "Other Tax Payable", "liability", "tax_payable", "credit", "")
	otherAgency := a.journalTaxAgency(other.Id, 602, "Other State Revenue", otherTaxPayable.Id)
	foreignTax := a.journalTaxCode(other.Id, otherAgency.Id, 801, "GST", "Foreign GST 5%", "5", true)

	// 1. Cross-tenant tax_code_id on POST -> 422, nothing persisted.
	foreignPost := `{"entry_date":"2026-05-20","memo":"Cross tenant","lines":[
		{"account_id":101,"debit_cents":5000,"credit_cents":0,"tax_code_id":801},
		{"account_id":102,"debit_cents":0,"credit_cents":5000}
	]}`
	errs := readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", foreignPost, http.StatusUnprocessableEntity))
	if len(errs["lines.0.tax_code_id"]) == 0 {
		t.Fatalf("expected lines.0.tax_code_id error for foreign tax code, got %+v", errs)
	}
	if entries, err := a.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:c}", "", 0, 0, dbx.Params{"c": a.company.Id}); err != nil || len(entries) != 0 {
		t.Fatalf("cross-tenant tax_code POST persisted entry: count=%d err=%v", len(entries), err)
	}

	// 2. Invalid tax_code_id formats (including native PocketBase record IDs) -> 422.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"unknown public id", "999999"},
		{"zero", "0"},
		{"negative", "-5"},
		{"float", "1.5"},
		{"boolean", "true"},
		{"non-numeric string", `"abc"`},
		{"own native record id", fmt.Sprintf("%q", ownTax.Id)},
		{"foreign native record id", fmt.Sprintf("%q", foreignTax.Id)},
	} {
		body := fmt.Sprintf(`{"entry_date":"2026-05-20","lines":[
			{"account_id":101,"debit_cents":1000,"credit_cents":0,"tax_code_id":%s},
			{"account_id":102,"debit_cents":0,"credit_cents":1000}
		]}`, tc.raw)
		e := readValidation(t, a.request(http.MethodPost, journalEntriesURL, writer.Plaintext, "", body, http.StatusUnprocessableEntity))
		if len(e["lines.0.tax_code_id"]) == 0 {
			t.Fatalf("%s: expected lines.0.tax_code_id 422 error, got %+v", tc.name, e)
		}
	}

	// 3. Atomic rollback on POST when posting fails mid-transaction with a valid tax_code_id.
	beforeAudit, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !beforeAudit.OK {
		t.Fatalf("initial audit report: %+v, %v", beforeAudit, err)
	}
	postHook := a.app.OnRecordCreate(ledger.CollectionOutbox)
	postInjected := false
	postHookID := postHook.BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("kind") == "journal_entry.posted" {
			postInjected = true
			return errors.New("synthetic posted outbox failure with tax code")
		}
		return e.Next()
	})
	t.Cleanup(func() { postHook.Unbind(postHookID) })

	validTaxBody := `{"entry_date":"2026-05-20","memo":"Atomic tax post","lines":[
		{"account_id":101,"debit_cents":4000,"credit_cents":0,"tax_code_id":701},
		{"account_id":102,"debit_cents":0,"credit_cents":4000}
	]}`
	idemHeaders := map[string]string{"Idempotency-Key": "tax-post-atomic"}
	a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext, idemHeaders, validTaxBody, http.StatusInternalServerError)
	postHook.Unbind(postHookID)
	if !postInjected {
		t.Fatal("POST did not reach injected outbox failure")
	}
	if lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c}", "", 0, 0, dbx.Params{"c": a.company.Id}); err != nil || len(lines) != 0 {
		t.Fatalf("journal lines persisted after failed POST rollback: count=%d err=%v", len(lines), err)
	}
	reloadedExp, _ := a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 0 {
		t.Fatalf("account balance did not roll back: %v", reloadedExp.GetFloat("balance_cents"))
	}
	afterRollbackAudit, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !afterRollbackAudit.OK || afterRollbackAudit.CheckedRows != beforeAudit.CheckedRows {
		t.Fatalf("audit rows did not roll back on POST: %+v, %v", afterRollbackAudit, err)
	}

	// Retry with same Idempotency-Key succeeds; reusing key with different tax_code_id returns 409.
	created := readData[journalEntryResource](t, a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext, idemHeaders, validTaxBody, http.StatusCreated))
	if created.Lines[0].TaxCodeID == nil || *created.Lines[0].TaxCodeID != 701 {
		t.Fatalf("retry did not persist tax_code_id: %+v", created.Lines)
	}
	differentTaxBody := `{"entry_date":"2026-05-20","memo":"Atomic tax post","lines":[
		{"account_id":101,"debit_cents":4000,"credit_cents":0,"tax_code_id":702},
		{"account_id":102,"debit_cents":0,"credit_cents":4000}
	]}`
	a.requestWithHeaders(http.MethodPost, journalEntriesURL, writer.Plaintext, idemHeaders, differentTaxBody, http.StatusConflict)

	// 4. Cross-tenant tax_code_id on PUT and PATCH -> 422 and original tax_code_id untouched.
	entryPath := fmt.Sprintf("%s/%d", journalEntriesURL, created.ID)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		e := readValidation(t, a.request(method, entryPath, writer.Plaintext, "", foreignPost, http.StatusUnprocessableEntity))
		if len(e["lines.0.tax_code_id"]) == 0 {
			t.Fatalf("%s with foreign tax code: expected lines.0.tax_code_id error, got %+v", method, e)
		}
	}
	still := readData[journalEntryResource](t, a.request(http.MethodGet, entryPath, writer.Plaintext, "", "", http.StatusOK))
	if still.Lines[0].TaxCodeID == nil || *still.Lines[0].TaxCodeID != 701 || still.TotalDebitsCents != 4000 {
		t.Fatalf("rejected cross-tenant update mutated entry: %+v", still)
	}

	// 5. Atomic rollback on PATCH updating tax_code_id when update outbox fails mid-transaction.
	updateHook := a.app.OnRecordCreate(ledger.CollectionOutbox)
	updateInjected := false
	updateHookID := updateHook.BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("kind") == "journal_entry.updated" {
			updateInjected = true
			return errors.New("synthetic updated outbox failure")
		}
		return e.Next()
	})
	t.Cleanup(func() { updateHook.Unbind(updateHookID) })

	retagBody := fmt.Sprintf(`{"entry_date":"2026-05-20","memo":"Failed retag","lines":[
		{"account_id":101,"debit_cents":9000,"credit_cents":0,"tax_code_id":%d},
		{"account_id":102,"debit_cents":0,"credit_cents":9000}
	]}`, ownTax2.GetInt64("public_id"))
	a.request(http.MethodPatch, entryPath, writer.Plaintext, "", retagBody, http.StatusInternalServerError)
	updateHook.Unbind(updateHookID)
	if !updateInjected {
		t.Fatal("PATCH did not reach injected outbox failure")
	}

	unchanged := readData[journalEntryResource](t, a.request(http.MethodGet, entryPath, writer.Plaintext, "", "", http.StatusOK))
	if unchanged.Lines[0].TaxCodeID == nil || *unchanged.Lines[0].TaxCodeID != 701 || unchanged.TotalDebitsCents != 4000 {
		t.Fatalf("failed PATCH did not roll back tax_code_id/amounts: %+v", unchanged)
	}
	reloadedExp, _ = a.app.FindRecordById(ledger.CollectionAccounts, expense.Id)
	if int64(reloadedExp.GetFloat("balance_cents")) != 4000 {
		t.Fatalf("account balance did not roll back on failed PATCH: %v", reloadedExp.GetFloat("balance_cents"))
	}
}

func TestJournalLineTaxCodeBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	lines, err := app.FindCollectionByNameOrId(ledger.CollectionJournalLines)
	if err != nil {
		t.Fatal(err)
	}
	taxCodes, err := app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatal(err)
	}
	field := lines.Fields.GetByName("tax_code")
	hasIndex := false
	for _, idx := range lines.Indexes {
		if strings.Contains(idx, "idx_journal_lines_company_tax_code") {
			hasIndex = true
			break
		}
	}
	rel, ok := field.(*core.RelationField)
	if !ok || rel.CollectionId != taxCodes.Id || rel.Required || rel.CascadeDelete || rel.MaxSelect != 1 {
		t.Fatalf("unexpected journal_lines.tax_code relation: %#v", field)
	}
	if !hasIndex {
		t.Fatalf("missing idx_journal_lines_company_tax_code index: %v", lines.Indexes)
	}
}
