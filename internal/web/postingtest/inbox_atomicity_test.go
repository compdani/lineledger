package postingtest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

const inboxPages = "/api/lineledger/companies/juniper-us"

func (env *documentsInboxEnv) stagedItem(t *testing.T) *core.Record {
	t.Helper()
	env.uploadFiles(inboxPages+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	return env.markAllInboxNeedsReview()[0]
}

func (env *documentsInboxEnv) count(t *testing.T, table string) int64 {
	t.Helper()
	n, err := env.app.CountRecords(table, dbx.HashExp{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Two reviewers choosing different document types get one document between them.
func TestInboxConcurrentPromotionToDifferentTypes(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(1000, "1000", "Checking", "asset", "bank")
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	env.insertContact(500, "Acme Supplies", true, false)
	item := env.stagedItem(t)
	path := fmt.Sprintf("%s/inbox/%d/promote", inboxPages, item.GetInt("public_id"))
	lines := `"date":"2026-06-15","lines":[{"account_id":6000,"description":"Widgets","amount_cents":5000}]}`
	bodies := []string{`{"document_type":"bill","contact_id":500,` + lines, `{"document_type":"expense","payment_account_id":1000,` + lines}
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(bodies[i%2]))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer "+env.ownerTok)
			rec := httptest.NewRecorder()
			env.mux.ServeHTTP(rec, request)
			codes[i] = rec.Code
		})
	}
	wg.Wait()
	if n := env.count(t, "bills") + env.count(t, "expenses"); n != 1 {
		t.Fatalf("created %d documents, statuses %v", n, codes)
	}
}

// Nothing of a promotion survives when its last step fails, and the item can
// then be promoted by anyone.
func TestInboxPromotionRollsBackAsAWhole(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	env.insertContact(500, "Acme Supplies", true, false)
	_, otherTok := env.createStaff(env.company, "Ivan Inbox", "ivan-second@example.test", auth.RoleCustom, []string{"inbox"})
	item := env.stagedItem(t)
	path := fmt.Sprintf("%s/inbox/%d/promote", inboxPages, item.GetInt("public_id"))
	body := `{"document_type":"bill","date":"2026-06-15","contact_id":500,"lines":[{"account_id":6000,"description":"Widgets","amount_cents":5000},{"account_id":6000,"description":"Empty","amount_cents":0}]}`
	if _, err := env.app.DB().NewQuery("CREATE TRIGGER stop BEFORE UPDATE ON attachments BEGIN SELECT RAISE(ABORT, 'stop'); END").Execute(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+env.ownerTok)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, request)
	if rec.Code < 400 || env.count(t, "bills") != 0 || inboxItemRecord(t, env, item.GetInt64("public_id")).GetString("status") != "needs_review" {
		t.Fatalf("failed promotion = %d, %d bills", rec.Code, env.count(t, "bills"))
	}
	if _, err := env.app.DB().NewQuery("DROP TRIGGER stop").Execute(); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, path, body, otherTok, http.StatusCreated)
	if env.count(t, "bills") != 1 || env.count(t, "bill_lines") != 1 {
		t.Fatalf("%d bills, %d lines", env.count(t, "bills"), env.count(t, "bill_lines"))
	}
}

// A reviewer may act while the document is being read. The answer must not
// reopen the item, for a success or a failure of the read.
func TestInboxReadingDoesNotUndoAReview(t *testing.T) {
	for name, status := range map[string]string{"promoted": "promoted", "dismissed": "dismissed"} {
		t.Run(name, func(t *testing.T) {
			var act func()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				act()
				writeJSON(t, w, map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": "provide_receipt", "input": map[string]any{"vendor": "Late"}}}})
			}))
			defer server.Close()
			env := newDocumentsInboxEnvWithConfig(t, documents.Config{
				AllowedExtensions: []string{"pdf"}, MaxBytes: 1 << 20,
				OCR: documents.OCRConfig{Enabled: true, Driver: "http", APIKey: "k", BaseURL: server.URL, Model: "m", Timeout: 5 * time.Second},
			})
			enableCompanyInboxOcr(t, env)
			env.uploadFiles(inboxPages+"/inbox", "files", env.ownerTok, map[string][]byte{"r.pdf": []byte("%PDF-1.4")}, http.StatusCreated)
			item, err := env.app.FindFirstRecordByFilter("inbox_items", "company = {:c}", dbx.Params{"c": env.company.Id})
			if err != nil {
				t.Fatal(err)
			}
			acted := false
			act = func() {
				acted = true
				row, err := env.app.FindRecordById("inbox_items", item.Id)
				if err != nil {
					t.Error(err)
					return
				}
				row.Set("status", status)
				if err := env.app.Save(row); err != nil {
					t.Error(err)
				}
			}
			if err := env.docs.RunProcessInboxItem(context.Background(), item.Id); err != nil {
				t.Fatal(err)
			}
			row, err := env.app.FindRecordById("inbox_items", item.Id)
			if err != nil || !acted || row.GetString("status") != status || strings.Contains(row.GetString("extracted"), "Late") {
				t.Fatalf("after the read: %v %v", row, err)
			}
		})
	}
}

// Only a payment can be matched. A deposit of the same size is refused.
func TestInboxBankMatchRefusesDeposits(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	bank := env.insertAccount(1000, "1000", "Checking", "asset", "bank")
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	statement := env.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 900, "company": env.company.Id, "account": bank.Id, "source_format": "csv", "status": "committed", "line_count": 1,
	})
	env.saveRecord("bank_statement_lines", map[string]any{
		"public_id": 901, "company": env.company.Id, "bank_statement_import": statement.Id, "account": bank.Id,
		"txn_date": "2026-06-12", "amount_cents": 10500, "description": "DEPOSIT", "fingerprint": "fp-deposit", "match_status": "unmatched",
	})
	item := env.stagedItem(t)
	env.doJSON(http.MethodPost, fmt.Sprintf("%s/inbox/%d/promote", inboxPages, item.GetInt("public_id")),
		`{"document_type":"bank","vendor":"A","bank_line_id":901,"lines":[{"account_id":6000,"description":"S","amount_cents":10500}]}`,
		env.ownerTok, http.StatusUnprocessableEntity)
	if env.count(t, "expenses") != 0 {
		t.Fatal("a deposit became an expense")
	}
}

// Mail for a suspended company, and mail from a disabled user, change nothing.
func TestInboundEmailStopsForInactiveCompanyAndUser(t *testing.T) {
	body := inboundPDFMessage("alice-owner@example.test", "receipt.pdf", []byte("%PDF-1.4 receipt"))
	for name, tc := range map[string]struct {
		want  int
		apply func(*documentsInboxEnv) *core.Record
	}{
		"company suspended": {http.StatusNotFound, func(env *documentsInboxEnv) *core.Record { env.company.Set("active", false); return env.company }},
		"company deleted": {http.StatusNotFound, func(env *documentsInboxEnv) *core.Record {
			env.company.Set("deleted_at", time.Now().UTC())
			return env.company
		}},
		"user disabled":   {http.StatusForbidden, func(env *documentsInboxEnv) *core.Record { env.owner.Set("active", false); return env.owner }},
		"user unverified": {http.StatusForbidden, func(env *documentsInboxEnv) *core.Record { env.owner.Set("verified", false); return env.owner }},
	} {
		t.Run(name, func(t *testing.T) {
			env := newDocumentsInboxEnv(t)
			enableInboundCompany(t, env, "token-abc-123")
			if err := env.app.Save(tc.apply(env)); err != nil {
				t.Fatal(err)
			}
			if rec := signedInbound(t, env, "token-abc-123", body, "", "192.0.2.1:1"); rec.Code != tc.want || env.count(t, "inbox_items") != 0 {
				t.Fatalf("status = %d, %d items", rec.Code, env.count(t, "inbox_items"))
			}
		})
	}
}

// A folder's creator who loses the Documents section loses its files as well.
func TestFolderCreatorNeedsDocumentsSection(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	user, token := env.createStaff(env.company, "Dora", "dora@example.test", auth.RoleCustom, []string{"documents"})
	folder := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, inboxPages+"/documents/folders", `{"name":"Mine"}`, token, http.StatusCreated))
	path := env.attachmentPath("document_folder", int64(folder["id"].(float64)))
	env.uploadFiles(path, "files", token, map[string][]byte{"a.pdf": []byte("%PDF-1.4")}, http.StatusCreated)
	env.doJSON(http.MethodGet, path, "", token, http.StatusOK)
	member, err := env.app.FindFirstRecordByFilter("company_members", "user = {:u}", dbx.Params{"u": user.Id})
	if err != nil {
		t.Fatal(err)
	}
	member.Set("sections", []string{"customers"})
	if err := env.app.Save(member); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodGet, path, "", token, http.StatusForbidden)
	env.uploadFiles(path, "files", token, map[string][]byte{"b.pdf": []byte("%PDF-1.4")}, http.StatusForbidden)
}

// Saving the inbox switches keeps the other company settings.
func TestInboxEmailSettingsKeepOtherSettings(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.company.Set("settings", map[string]any{"accounting_basis": "cash", "inbox": map[string]any{"other": true}})
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	const page = "/api/lineledger/settings/inbox-email"
	env.doJSON(http.MethodPut, page+"/ocr", `{"enabled":true}`, env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPut, page+"/inbound", `{"enabled":true}`, env.ownerTok, http.StatusOK)
	row, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := row.UnmarshalJSONField("settings", &settings); err != nil {
		t.Fatal(err)
	}
	inbox, _ := settings["inbox"].(map[string]any)
	if settings["accounting_basis"] != "cash" || inbox["other"] != true || inbox["ocr_enabled"] != true || !row.GetBool("inbound_email_enabled") {
		t.Fatalf("settings = %v", settings)
	}
}
