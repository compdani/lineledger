package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestStaffBankStatementImportThroughReconciliation(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 102, "4000", "Sales", "income", "income", "credit", "")
	_, lineIDs := env.postEntry(env.company, "2026-05-20", 101, 102, 12500, "Daily sales")

	const path = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	const source = "Booked,Label,Total,Closing\n2026-05-20,Daily sales,125.00,125.00\n"
	const mapping = `{"mapping":{"amountMode":"single","dateColumn":"Booked","descriptionColumns":["Label"],"amountColumn":"Total","balanceColumn":"Closing","dateFormat":"Y-m-d","decimalSeparator":"."}}`
	env.doJSON(http.MethodPost, path, "", "", http.StatusUnauthorized)
	_, salesToken := env.createStaffMember(env.company, "Sales Staff", "statement-sales@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	env.doJSON(http.MethodPost, path, "", salesToken, http.StatusForbidden)

	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost, path, source, `{"account_id":101}`, "bank-stage-1", http.StatusCreated))
	if staged.Status != ledger.BankStatementImportStatusNeedsMapping || staged.LineCount != 0 {
		t.Fatalf("initial stage = %+v", staged)
	}
	detailPath := fmt.Sprintf("%s/%d", path, staged.ID)
	replay := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost, path, source, `{"account_id":101}`, "bank-stage-1", http.StatusOK))
	if !replay.Replayed || replay.ID != staged.ID {
		t.Fatalf("staged replay = %+v", replay)
	}
	env.doJSON(http.MethodGet, detailPath+"/matches", "", env.ownerTok, http.StatusConflict)
	uploadBankStatement(t, env, http.MethodPut, detailPath+"/mapping", source+"\n", mapping, "", http.StatusConflict)
	mapped := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPut, detailPath+"/mapping", source, mapping, "", http.StatusOK))
	if mapped.Status != ledger.BankStatementImportStatusParsed || mapped.LineCount != 1 || mapped.Lines[0].AmountCents != 12500 {
		t.Fatalf("mapped statement = %+v", mapped)
	}

	previewResp := env.doJSON(http.MethodGet, detailPath+"/matches", "", env.ownerTok, http.StatusOK)
	preview := decodeBankStatementResponse[ledger.BankStatementMatchResult](t, previewResp)
	if previewResp.Header().Get("Cache-Control") != "no-store" || preview.Persisted || preview.Summary.Matched != 1 ||
		len(preview.Lines) != 1 || preview.Lines[0].Candidate == nil || preview.Lines[0].Candidate.JournalLineID != lineIDs[101] {
		t.Fatalf("matching preview = %+v", preview)
	}
	detail := decodeBankStatementResponse[ledger.BankStatementImportResult](t, env.doJSON(http.MethodGet, detailPath, "", env.ownerTok, http.StatusOK))
	if detail.Status != ledger.BankStatementImportStatusParsed || detail.Lines[0].MatchedJournalLineID != nil {
		t.Fatalf("dry run changed stage = %+v", detail)
	}

	match := decodeBankStatementResponse[ledger.BankStatementMatchResult](t, env.doJSON(http.MethodPost, detailPath+"/matches", `{}`, env.ownerTok, http.StatusOK))
	if !match.Persisted || match.Status != ledger.BankStatementImportStatusReady || match.Summary.Matched != 1 {
		t.Fatalf("persisted match = %+v", match)
	}
	list := decodeBankStatementResponse[[]ledger.BankStatementImportSummary](t, env.doJSON(http.MethodGet, path+"?account_id=101", "", env.ownerTok, http.StatusOK))
	if len(list) != 1 || list[0].ID != staged.ID || list[0].MatchedCount != 1 {
		t.Fatalf("staged imports = %+v", list)
	}

	other := env.saveRecord("companies", map[string]any{"name": "Other", "slug": "other", "active": true, "currency_code": "CAD", "timezone": "UTC", "setup_completed_at": time.Now().UTC(), "fiscal_year_start_month": 1})
	_, otherToken := env.createStaffMember(other, "Other Staff", "statement-other@example.test", auth.RoleOwner, nil)
	otherPath := strings.Replace(detailPath, "/juniper-co/", "/other/", 1)
	env.doJSON(http.MethodGet, otherPath, "", otherToken, http.StatusNotFound)
	env.doJSON(http.MethodPost, otherPath+"/matches", `{}`, otherToken, http.StatusNotFound)
	env.doJSON(http.MethodPost, otherPath+"/commit", `{}`, otherToken, http.StatusNotFound)

	suggestions := decodeBankStatementResponse[map[string]int](t, env.doJSON(http.MethodGet, detailPath+"/unconfirmed-suggestions", "", env.ownerTok, http.StatusOK))
	if count, ok := suggestions["unconfirmed_suggestion_count"]; !ok || count != 0 {
		t.Fatalf("unconfirmed suggestions = %+v", suggestions)
	}
	selection := fmt.Sprintf(`{"selections":[{"statement_line_id":%d}]}`, mapped.Lines[0].ID)
	confirmed := decodeBankStatementResponse[ledger.BankStatementConfirmMatchesResult](t, env.doJSON(http.MethodPost, detailPath+"/matches/confirm", selection, env.ownerTok, http.StatusOK))
	if confirmed.ConfirmedCount != 1 || confirmed.Import.Status != ledger.BankStatementImportStatusReady {
		t.Fatalf("confirmation = %+v", confirmed)
	}

	env.company.Set("warn_date", "2026-05-20")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	warning := env.doJSON(http.MethodPost, detailPath+"/commit", `{}`, env.ownerTok, http.StatusConflict)
	if !strings.Contains(warning.Body.String(), `"confirmation_required":true`) {
		t.Fatalf("warning did not request confirmation: %s", warning.Body)
	}
	commit := func(body string, status int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, detailPath+"/commit", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+env.ownerTok)
		req.Header.Set("Idempotency-Key", "bank-statement-commit-1")
		res := httptest.NewRecorder()
		env.mux.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("commit response = %d, want %d: %s", res.Code, status, res.Body)
		}
		return res
	}
	const confirmWarning = `{"confirm_warnings":true}`
	committed := decodeBankStatementResponse[ledger.BankStatementCommitResult](t, commit(confirmWarning, http.StatusOK))
	if committed.Import.Status != ledger.BankStatementImportStatusCommitted ||
		committed.Reconciliation.Status != ledger.BankReconciliationStatusInProgress ||
		committed.Reconciliation.DifferenceCents != 0 || len(committed.MarkedJournalLineIDs) != 1 ||
		committed.MarkedJournalLineIDs[0] != lineIDs[101] || committed.CreatedCount != 0 {
		t.Fatalf("commit = %+v", committed)
	}
	replayed := decodeBankStatementResponse[ledger.BankStatementCommitResult](t, commit(confirmWarning, http.StatusOK))
	if !replayed.Replayed || replayed.Reconciliation.ID != committed.Reconciliation.ID {
		t.Fatalf("replayed commit = %+v", replayed)
	}
	commit(`{"confirm_warnings":true,"leave_unconfirmed":true}`, http.StatusConflict)

	recPath := fmt.Sprintf("/api/lineledger/companies/juniper-co/bank-reconciliations/%d/actions/complete", committed.Reconciliation.ID)
	completed := decodeBankStatementResponse[struct {
		Status string `json:"status"`
	}](t, env.doJSON(http.MethodPost, recPath, "", env.ownerTok, http.StatusOK))
	if completed.Status != ledger.BankReconciliationStatusCompleted {
		t.Fatalf("reconciliation completion = %+v", completed)
	}
	entries, err := env.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil || len(entries) != 1 {
		t.Fatalf("journal entry count = %d, err = %v", len(entries), err)
	}
}

func TestStaffCanStageAndRemapXLSXBankStatement(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	book, err := os.ReadFile("../../bankstatement/testdata/single_signed.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	const base = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	const filename = "Bank.XLSX"
	const options = `{"account_id":101}`
	bad := uploadNamedBankStatement(t, env, http.MethodPost, base, filename, "Date,Amount\n2026-01-03,1.00\n", options, "", http.StatusUnprocessableEntity)
	if !strings.Contains(bad.Body.String(), "could not be read as an Excel workbook") {
		t.Fatalf("unexpected malformed workbook response: %s", bad.Body)
	}
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadNamedBankStatement(t, env, http.MethodPost,
		base, filename, string(book), options, "", http.StatusCreated))
	if staged.SourceFormat != "xlsx" || staged.Status != ledger.BankStatementImportStatusParsed || len(staged.Lines) != 3 ||
		staged.Lines[0].TxnDate != "2026-01-03" || staged.Lines[0].AmountCents != -450 ||
		staged.StatementEndBalanceCents == nil || *staged.StatementEndBalanceCents != 287550 {
		t.Fatalf("staged workbook = %+v", staged)
	}
	mapping := `{"mapping":{"amountMode":"single","dateColumn":"Date","descriptionColumns":["Description"],"amountColumn":"Amount","balanceColumn":"Balance","dateFormat":"Y-m-d","decimalSeparator":"."}}`
	mapped := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadNamedBankStatement(t, env, http.MethodPut,
		fmt.Sprintf("%s/%d/mapping", base, staged.ID), filename, string(book), mapping, "", http.StatusOK))
	if mapped.ID != staged.ID || mapped.SourceSHA256 != staged.SourceSHA256 || mapped.LineCount != 3 ||
		mapped.Lines[0].AmountCents != -450 {
		t.Fatalf("remapped workbook = %+v", mapped)
	}
}

func uploadBankStatement(t *testing.T, env *bankRecTestEnv, method, path, content, options, key string, want int) *httptest.ResponseRecorder {
	t.Helper()
	return uploadNamedBankStatement(t, env, method, path, "bank.csv", content, options, key, want)
}

func uploadNamedBankStatement(t *testing.T, env *bankRecTestEnv, method, path, filename, content, options, key string, want int) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	multi := multipart.NewWriter(&body)
	part, err := multi.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := multi.WriteField("options", options); err != nil {
		t.Fatal(err)
	}
	if err := multi.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Content-Type", multi.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+env.ownerTok)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func decodeBankStatementResponse[T any](t *testing.T, resp *httptest.ResponseRecorder) T {
	t.Helper()
	var data T
	if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode bank statement response: %v", err)
	}
	return data
}

func TestStaffLegacyXLSAndOriginalFileDownload(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	book, err := os.ReadFile("../../bankstatement/testdata/legacy_single_signed.xls")
	if err != nil {
		t.Fatal(err)
	}
	const base = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadNamedBankStatement(t, env, http.MethodPost,
		base, "january.xls", string(book), `{"account_id":101}`, "", http.StatusCreated))
	if staged.SourceFormat != "xlsx" || staged.Status != ledger.BankStatementImportStatusParsed || staged.LineCount != 3 ||
		staged.Lines[0].TxnDate != "2026-01-03" || staged.Lines[0].AmountCents != -450 {
		t.Fatalf("staged legacy workbook = %+v", staged)
	}
	if !staged.OriginalFile {
		t.Fatal("expected the original legacy upload to be retained")
	}

	download := env.doJSON(http.MethodGet, fmt.Sprintf("%s/%d/original", base, staged.ID), "", env.ownerTok, http.StatusOK)
	if !bytes.Equal(download.Body.Bytes(), book) {
		t.Fatalf("downloaded original = %d bytes, want %d exact upload bytes", download.Body.Len(), len(book))
	}
	if disposition := download.Header().Get("Content-Disposition"); !strings.Contains(disposition, "january.xls") {
		t.Fatalf("content disposition = %q", disposition)
	}
	if cache := download.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("cache-control = %q", cache)
	}

	other := env.saveRecord("companies", map[string]any{"name": "Other", "slug": "other", "active": true, "currency_code": "CAD", "timezone": "UTC", "setup_completed_at": time.Now().UTC(), "fiscal_year_start_month": 1})
	_, otherToken := env.createStaffMember(other, "Other Staff", "statement-original-other@example.test", auth.RoleOwner, nil)
	otherPath := strings.Replace(fmt.Sprintf("%s/%d/original", base, staged.ID), "/juniper-co/", "/other/", 1)
	env.doJSON(http.MethodGet, otherPath, "", otherToken, http.StatusNotFound)
}

func TestStaffBankStatementPasswordOptionRejected(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	const base = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	resp := uploadNamedBankStatement(t, env, http.MethodPost, base, "statement.xlsx",
		"not a workbook", `{"account_id":101,"password":"hunter2-do-not-store"}`, "", http.StatusBadRequest)
	if strings.Contains(resp.Body.String(), "hunter2") {
		t.Fatalf("password value leaked into the error response: %s", resp.Body)
	}
}

func TestStaffPDFStatementDependencyOrLayoutError(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	const base = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	if (bankstatement.PdftotextExtractor{}).Available() {
		uploadNamedBankStatement(t, env, http.MethodPost, base, "statement.pdf",
			"%PDF-1.7\nsynthetic malformed body\n", `{"account_id":101}`, "", http.StatusUnprocessableEntity)
		return
	}
	resp := uploadNamedBankStatement(t, env, http.MethodPost, base, "statement.pdf",
		"%PDF-1.7\nsynthetic body\n", `{"account_id":101}`, "", http.StatusServiceUnavailable)
	if !strings.Contains(resp.Body.String(), "poppler") || !strings.Contains(resp.Body.String(), "pdftotext") {
		t.Fatalf("missing extractor response did not explain the dependency: %s", resp.Body)
	}
}
