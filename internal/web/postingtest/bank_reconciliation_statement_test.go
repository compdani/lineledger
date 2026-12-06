package postingtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func bankRecMultipart(t *testing.T, env *bankRecTestEnv, path, token, payload string, filename string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if payload != "" {
		if err := writer.WriteField("payload", payload); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	return rec
}

func TestBankReconciliationStatementMetadataAndAtomicAttach(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9103, "6010", "Bank Fees", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 9104, "4900", "Interest Income", "income", "other_income", "credit", "")
	base := web.APIPrefix + "/companies/juniper-co/bank-reconciliations"

	ofx, err := os.ReadFile(filepath.Join("..", "..", "bankstatement", "testdata", "bank_sgml.ofx"))
	if err != nil {
		t.Fatal(err)
	}
	var startedID int64

	t.Run("metadata", func(t *testing.T) {
		rec := bankRecMultipart(t, env, base+"/statement-metadata", env.ownerTok, "", "statement.ofx", ofx)
		if rec.Code != http.StatusOK {
			t.Fatalf("metadata status = %d body=%s", rec.Code, rec.Body.String())
		}
		var meta struct {
			Filename           string `json:"filename"`
			Read               bool   `json:"read"`
			EndingBalanceCents *int64 `json:"ending_balance_cents"`
			StatementDate      string `json:"statement_date"`
			BeginDate          string `json:"begin_date"`
			Currency           string `json:"currency"`
		}
		if err := jsonUnmarshal(rec.Body.Bytes(), &meta); err != nil {
			t.Fatal(err)
		}
		if !meta.Read || meta.Filename != "statement.ofx" || meta.EndingBalanceCents == nil ||
			*meta.EndingBalanceCents != 187550 || meta.StatementDate != "2026-01-31" ||
			meta.BeginDate != "2026-01-01" || meta.Currency != "CAD" {
			t.Fatalf("metadata = %+v", meta)
		}

		// An unreadable (text-free) PDF degrades to manual entry, like Laravel.
		rec = bankRecMultipart(t, env, base+"/statement-metadata", env.ownerTok, "",
			"scan.pdf", []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"))
		if rec.Code != http.StatusOK {
			t.Fatalf("unreadable metadata status = %d body=%s", rec.Code, rec.Body.String())
		}
		var unreadable struct {
			Read               bool   `json:"read"`
			EndingBalanceCents *int64 `json:"ending_balance_cents"`
			StatementDate      string `json:"statement_date"`
		}
		if err := jsonUnmarshal(rec.Body.Bytes(), &unreadable); err != nil {
			t.Fatal(err)
		}
		if unreadable.Read || unreadable.EndingBalanceCents != nil || unreadable.StatementDate != "" {
			t.Fatalf("unreadable metadata = %+v", unreadable)
		}

		// A tabular statement is not self-describing; Laravel warns instead of
		// silently parsing it without a mapping.
		rec = bankRecMultipart(t, env, base+"/statement-metadata", env.ownerTok, "",
			"statement.csv", []byte("Date,Amount\n2026-01-01,1.00\n"))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("csv metadata status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("begin attaches the statement in the same transaction", func(t *testing.T) {
		payload := `{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":187550}`
		rec := bankRecMultipart(t, env, base, env.ownerTok, payload, "statement.ofx", ofx)
		if rec.Code != http.StatusCreated {
			t.Fatalf("begin status = %d body=%s", rec.Code, rec.Body.String())
		}
		var session struct {
			ID                 int64 `json:"id"`
			EndingBalanceCents int64 `json:"ending_balance_cents"`
		}
		if err := jsonUnmarshal(rec.Body.Bytes(), &session); err != nil {
			t.Fatal(err)
		}
		if session.ID == 0 || session.EndingBalanceCents != 187550 {
			t.Fatalf("session = %+v", session)
		}
		startedID = session.ID
		assertBankRecAttachmentCount(t, env, session.ID, 1)
		assertFileExists(t, env, session.ID)
	})

	t.Run("invalid begin leaves no reconciliation or file", func(t *testing.T) {
		before := countBankRecs(t, env)
		beforeAttachments := countBankRecAttachments(t, env)
		payload := `{"account_id":999999,"statement_date":"2026-01-31","ending_balance_cents":100}`
		rec := bankRecMultipart(t, env, base, env.ownerTok, payload, "statement.ofx", ofx)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid begin status = %d body=%s", rec.Code, rec.Body.String())
		}
		if got := countBankRecs(t, env); got != before {
			t.Fatalf("reconciliations after failed begin = %d, want %d", got, before)
		}
		if got := countBankRecAttachments(t, env); got != beforeAttachments {
			t.Fatalf("attachments after failed begin = %d, want %d", got, beforeAttachments)
		}
	})

	t.Run("in-progress attachment", func(t *testing.T) {
		if startedID == 0 {
			t.Fatal("no in-progress reconciliation from the begin subtest")
		}
		attachmentURL := fmt.Sprintf("%s/companies/juniper-co/attachments?document_type=bank_reconciliation&document_id=%d",
			web.APIPrefix, startedID)
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("files", "working.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte("%PDF-1.7\nworking\n")); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, attachmentURL, &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+env.ownerTok)
		upload := httptest.NewRecorder()
		env.mux.ServeHTTP(upload, req)
		if upload.Code != http.StatusCreated {
			t.Fatalf("attachment status = %d body=%s", upload.Code, upload.Body.String())
		}
		assertBankRecAttachmentCount(t, env, startedID, 2)
	})

	t.Run("section and audience", func(t *testing.T) {
		_, accountingTok := env.createStaffMember(env.company, "Accounting Only", "accounting-only@example.test",
			auth.RoleCustom, []string{string(auth.SectionAccounting)})
		payload := `{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":1}`
		rec := bankRecMultipart(t, env, base, accountingTok, payload, "statement.ofx", ofx)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("accounting begin status = %d body=%s", rec.Code, rec.Body.String())
		}
		rec = bankRecMultipart(t, env, base+"/statement-metadata", accountingTok, "", "statement.ofx", ofx)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("accounting metadata status = %d body=%s", rec.Code, rec.Body.String())
		}

		// A member of another company gets the uniform not-found, never the
		// statement read or a reconciliation in this tenant.
		other := env.saveRecord("companies", map[string]any{
			"name": "Other Co", "slug": "other-co", "active": true,
			"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
			"setup_completed_at": time.Now().UTC(),
		})
		_, otherTok := env.createStaffMember(other, "Other Owner", "other-statement@example.test", auth.RoleOwner, nil)
		rec = bankRecMultipart(t, env, base+"/statement-metadata", otherTok, "", "statement.ofx", ofx)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-company metadata status = %d body=%s", rec.Code, rec.Body.String())
		}
		rec = bankRecMultipart(t, env, base, otherTok, `{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":1}`, "statement.ofx", ofx)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-company begin status = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestBankReconciliationCancelAndUndoPurgeAttachments(t *testing.T) {
	for _, action := range []string{"cancel", "undo"} {
		t.Run(action, func(t *testing.T) {
			env := newBankRecTestEnv(t)
			env.insertAccount(env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
			base := web.APIPrefix + "/companies/juniper-co/bank-reconciliations"
			start := bankRecMultipart(t, env, base, env.ownerTok,
				`{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":0}`,
				"statement.pdf", []byte("%PDF-1.7\nstatement\n"))
			if start.Code != http.StatusCreated {
				t.Fatalf("begin = %d: %s", start.Code, start.Body)
			}
			session := decodeJSON[ledger.BankReconciliationResult](t, start.Body.Bytes())
			assertFileExists(t, env, session.ID)
			record, err := env.app.FindFirstRecordByFilter("attachments",
				"company = {:company} && attachable_type = 'bank_reconciliation' && attachable_id = {:id}",
				dbx.Params{"company": env.company.Id, "id": session.ID})
			if err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("%s/%d/actions/", base, session.ID)
			if action == "undo" {
				env.doJSON(http.MethodPost, path+"complete", "", env.ownerTok, http.StatusOK)
			}
			failDelete := true
			env.app.OnRecordDeleteExecute(ledger.CollectionBankReconciliations).BindFunc(func(e *core.RecordEvent) error {
				if failDelete {
					return errors.New("test rollback")
				}
				return e.Next()
			})
			env.doJSON(http.MethodPost, path+action, "", env.ownerTok, http.StatusInternalServerError)
			assertBankRecAttachmentCount(t, env, session.ID, 1)
			assertFileExists(t, env, session.ID)

			failDelete = false
			env.doJSON(http.MethodPost, path+action, "", env.ownerTok, http.StatusOK)
			assertBankRecAttachmentCount(t, env, session.ID, 0)
			fsys, err := env.app.NewFilesystem()
			if err != nil {
				t.Fatal(err)
			}
			defer fsys.Close()
			if reader, err := fsys.GetReader(record.BaseFilesPath() + "/" + record.GetString("file")); err == nil {
				reader.Close()
				t.Fatal("attachment file survived the reconciliation deletion")
			}
		})
	}
}

func jsonUnmarshal(data []byte, out any) error {
	return json.Unmarshal(data, out)
}

func assertBankRecAttachmentCount(t *testing.T, env *bankRecTestEnv, reconciliationID int64, want int) {
	t.Helper()
	records, err := env.app.FindRecordsByFilter("attachments",
		"company = {:company} && attachable_type = 'bank_reconciliation' && attachable_id = {:id}",
		"", 0, 0, dbx.Params{"company": env.company.Id, "id": reconciliationID})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != want {
		t.Fatalf("attachments for reconciliation %d = %d, want %d", reconciliationID, len(records), want)
	}
}

func countBankRecs(t *testing.T, env *bankRecTestEnv) int {
	t.Helper()
	records, err := env.app.FindRecordsByFilter("bank_reconciliations",
		"company = {:company}", "", 0, 0, dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return len(records)
}

func countBankRecAttachments(t *testing.T, env *bankRecTestEnv) int {
	t.Helper()
	records, err := env.app.FindRecordsByFilter("attachments",
		"company = {:company} && attachable_type = 'bank_reconciliation'",
		"", 0, 0, dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return len(records)
}

func assertFileExists(t *testing.T, env *bankRecTestEnv, reconciliationID int64) {
	t.Helper()
	records, err := env.app.FindRecordsByFilter("attachments",
		"company = {:company} && attachable_type = 'bank_reconciliation' && attachable_id = {:id}",
		"", 0, 0, dbx.Params{"company": env.company.Id, "id": reconciliationID})
	if err != nil || len(records) != 1 {
		t.Fatalf("find uploaded attachment: %v (%d rows)", err, len(records))
	}
	fsys, err := env.app.NewFilesystem()
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(records[0].BaseFilesPath() + "/" + records[0].GetString("file"))
	if err != nil {
		t.Fatalf("stored attachment file missing: %v", err)
	}
	_ = reader.Close()
}
