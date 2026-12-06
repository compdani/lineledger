package postingtest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

func inboundPDFMessage(from, name string, data []byte) []byte {
	msg := map[string]any{
		"From": from, "Subject": "Receipt",
		"Attachments": []any{map[string]any{
			"Name": name, "ContentType": "application/pdf",
			"Content": base64.StdEncoding.EncodeToString(data),
		}},
	}
	raw, _ := json.Marshal(msg)
	return raw
}

func signedInbound(t *testing.T, env *documentsInboxEnv, token string, body []byte, signature, remoteAddr string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/inbound-email/"+token, strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	if signature == "" {
		mac := hmac.New(sha256.New, []byte(env.docs.InboundSecret()))
		mac.Write(body)
		signature = hex.EncodeToString(mac.Sum(nil))
	}
	request.Header.Set("X-Inbound-Signature", signature)
	if remoteAddr != "" {
		request.RemoteAddr = remoteAddr
	}
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, request)
	return rec
}

func enableInboundCompany(t *testing.T, env *documentsInboxEnv, token string) {
	t.Helper()
	env.company.Set("inbound_email_token", token)
	env.company.Set("inbound_email_enabled", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
}

func TestInboundEmailSignedIngestReplayAndLimits(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	enableInboundCompany(t, env, "token-abc-123")
	body := inboundPDFMessage("Alice Owner <ALICE-OWNER@example.test>", "../../receipt.pdf", []byte("%PDF-1.4 receipt"))

	first := signedInbound(t, env, "token-abc-123", body, "", "192.0.2.10:1000")
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"staged":1`) {
		t.Fatalf("first inbound = %d %s", first.Code, first.Body.String())
	}
	items, err := env.app.FindRecordsByFilter("inbox_items", "company = {:company}", "", 0, 0,
		dbx.Params{"company": env.company.Id})
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %v, %v", items, err)
	}
	item := items[0]
	if item.GetString("source") != "email" || item.GetString("sender_email") != "alice-owner@example.test" ||
		item.GetString("created_by_user") != env.owner.Id || item.GetString("attachment") == "" ||
		item.GetString("original_filename") != "receipt.pdf" {
		t.Fatalf("email item = %+v", item)
	}
	receipts, err := env.app.CountRecords(documents.CollectionInboundReceipts, dbx.HashExp{"company": env.company.Id})
	if err != nil || receipts != 1 {
		t.Fatalf("receipts = %d, %v", receipts, err)
	}
	jobs, err := env.app.CountRecords("ll_jobs", dbx.HashExp{"kind": documents.ProcessInboxKind})
	if err != nil || jobs != 1 {
		t.Fatalf("jobs = %d, %v", jobs, err)
	}

	// A byte-identical replay is acknowledged but stages nothing and changes no
	// job or receipt.
	replay := signedInbound(t, env, "token-abc-123", body, "", "192.0.2.10:1000")
	if replay.Code != http.StatusOK || !strings.Contains(replay.Body.String(), `"staged":0`) {
		t.Fatalf("replay = %d %s", replay.Code, replay.Body.String())
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 1 {
		t.Fatalf("replay staged another item: %d", count)
	}
	if count, _ := env.app.CountRecords("ll_jobs", dbx.HashExp{"kind": documents.ProcessInboxKind}); count != 1 {
		t.Fatalf("replay queued another job: %d", count)
	}

	// A forged signature changes nothing.
	forged := signedInbound(t, env, "token-abc-123", inboundPDFMessage("alice-owner@example.test", "forged.pdf", []byte("%PDF-1.4 forged")), "deadbeef", "192.0.2.11:1000")
	if forged.Code != http.StatusForbidden {
		t.Fatalf("forged status = %d", forged.Code)
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 1 {
		t.Fatalf("forged staged an item: %d", count)
	}

	// Unknown and disabled routing tokens are flat 404s; no signature is needed.
	unknown := signedInbound(t, env, "no-such-token", inboundPDFMessage("alice-owner@example.test", "x.pdf", []byte("%PDF-")), "", "192.0.2.12:1000")
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown token status = %d", unknown.Code)
	}
	env.company.Set("inbound_email_enabled", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	disabled := signedInbound(t, env, "token-abc-123", inboundPDFMessage("alice-owner@example.test", "x.pdf", []byte("%PDF-")), "", "192.0.2.13:1000")
	if disabled.Code != http.StatusNotFound {
		t.Fatalf("disabled token status = %d", disabled.Code)
	}
	env.company.Set("inbound_email_enabled", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	// An oversized decoded attachment is refused before anything is written.
	big := make([]byte, env.docs.Config().MaxBytes+1)
	copy(big, "%PDF-1.4 ")
	oversized := signedInbound(t, env, "token-abc-123", inboundPDFMessage("alice-owner@example.test", "big.pdf", big), "", "192.0.2.14:1000")
	if oversized.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized attachment status = %d %s", oversized.Code, oversized.Body.String())
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 1 {
		t.Fatalf("oversized attachment staged an item: %d", count)
	}

	// A renamed HTML file never becomes a stored document.
	html := []byte("<html><script>alert(1)</script></html>")
	mismatch := signedInbound(t, env, "token-abc-123", inboundPDFMessage("alice-owner@example.test", "notreally.pdf", html), "", "192.0.2.15:1000")
	if mismatch.Code != http.StatusOK || !strings.Contains(mismatch.Body.String(), `"staged":0`) {
		t.Fatalf("markup attachment = %d %s", mismatch.Code, mismatch.Body.String())
	}
}

func TestInboundEmailWrongCompanySenderAndMissingSecret(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	enableInboundCompany(t, env, "token-a")
	other := env.saveRecord("companies", map[string]any{
		"name": "Other US", "slug": "other-inbound", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(), "inbound_email_token": "token-b", "inbound_email_enabled": true,
	})
	_, otherTok := env.createStaff(other, "Olive Other", "olive-other@example.test", auth.RoleOwner, nil)
	_ = otherTok

	// A member of another tenant cannot inject into this tenant's books.
	wrong := signedInbound(t, env, "token-a", inboundPDFMessage("olive-other@example.test", "x.pdf", []byte("%PDF-1.4 x")), "", "192.0.2.20:1000")
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("wrong-company sender status = %d %s", wrong.Code, wrong.Body.String())
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 0 {
		t.Fatalf("wrong-company sender staged %d items", count)
	}
	// The member of this company also cannot inject into the other tenant.
	wrong = signedInbound(t, env, "token-b", inboundPDFMessage("alice-owner@example.test", "x.pdf", []byte("%PDF-1.4 x")), "", "192.0.2.21:1000")
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant sender status = %d", wrong.Code)
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": other.Id}); count != 0 {
		t.Fatalf("cross-tenant sender staged %d items", count)
	}

	// With no signing secret configured the endpoint does not exist at all.
	noSecret := newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions: []string{"pdf"}, MaxBytes: 1024 * 1024,
		InboundDomain: "inbox.example.test", InboundSecret: "",
	})
	enableInboundCompany(t, noSecret, "token-c")
	body := inboundPDFMessage("alice-owner@example.test", "x.pdf", []byte("%PDF-1.4 x"))
	request := httptest.NewRequest(http.MethodPost, "/inbound-email/token-c", strings.NewReader(string(body)))
	request.Header.Set("X-Inbound-Signature", "anything")
	rec := httptest.NewRecorder()
	noSecret.mux.ServeHTTP(rec, request)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unconfigured secret status = %d", rec.Code)
	}
}

func TestInboundEmailBodyLimitAndRateLimit(t *testing.T) {
	env := newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions: []string{"pdf"}, MaxBytes: 1024 * 1024,
		InboundDomain: "inbox.example.test", InboundSecret: "test-inbound-secret",
		InboundMaxBytes: 2048, InboundAttachments: 2, InboundPerMinute: 2,
	})
	enableInboundCompany(t, env, "token-rate")

	big := inboundPDFMessage("alice-owner@example.test", "big.pdf", make([]byte, 4096))
	oversized := signedInbound(t, env, "token-rate", big, "", "192.0.2.30:1000")
	if oversized.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d", oversized.Code)
	}
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 0 {
		t.Fatalf("oversized body staged %d items", count)
	}

	tooMany := map[string]any{
		"From": "alice-owner@example.test",
		"Attachments": []any{
			map[string]any{"Name": "a.pdf", "Content": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 a"))},
			map[string]any{"Name": "b.pdf", "Content": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 b"))},
			map[string]any{"Name": "c.pdf", "Content": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 c"))},
		},
	}
	tooManyRaw, _ := json.Marshal(tooMany)
	overCount := signedInbound(t, env, "token-rate", tooManyRaw, "", "192.0.2.33:1000")
	if overCount.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("attachment count status = %d", overCount.Code)
	}

	for index := 0; index < 2; index++ {
		body := inboundPDFMessage("alice-owner@example.test", "ok.pdf", []byte("%PDF-1.4 ok"))
		rec := signedInbound(t, env, "token-rate", body, "", "192.0.2.31:1000")
		if rec.Code != http.StatusOK {
			t.Fatalf("rate-limit allowance request %d = %d %s", index, rec.Code, rec.Body.String())
		}
	}
	third := signedInbound(t, env, "token-rate", inboundPDFMessage("alice-owner@example.test", "ok.pdf", []byte("%PDF-1.4 ok")), "", "192.0.2.31:1000")
	if third.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit status = %d", third.Code)
	}
	// A different source address has its own bucket.
	other := signedInbound(t, env, "token-rate", inboundPDFMessage("alice-owner@example.test", "ok.pdf", []byte("%PDF-1.4 ok")), "", "192.0.2.32:1000")
	if other.Code != http.StatusOK {
		t.Fatalf("other IP status = %d", other.Code)
	}
}
