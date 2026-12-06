package postingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/documents"
)

func enableCompanyInboxOcr(t *testing.T, env *documentsInboxEnv) {
	t.Helper()
	company := env.company
	company.Set("settings", map[string]any{"inbox": map[string]any{"ocr_enabled": true}})
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	env.company = company
	loaded, _ := env.app.FindRecordById("companies", company.Id)
	if !documents.CompanyOcrEnabled(loaded) {
		raw := loaded.GetString("settings")
		t.Fatalf("company OCR flag did not persist: raw=%q", raw)
	}
}

func insertSalesTax(t *testing.T, env *documentsInboxEnv) *core.Record {
	t.Helper()
	payable := env.insertAccount(2100, "2100", "Sales Tax Payable", "liability", "current_liability")
	agency := env.saveRecord("tax_agencies", map[string]any{
		"public_id": 300, "company": env.company.Id, "name": "State Revenue",
		"liability_account": payable.Id, "is_active": true,
	})
	return env.saveRecord("tax_codes", map[string]any{
		"public_id": 301, "company": env.company.Id, "tax_agency": agency.Id,
		"code": "SALES", "name": "Sales tax", "rate": "5", "is_recoverable": true,
		"is_active": true, "applies_to": "purchase_only",
	})
}

func TestInboxOcrFakeServerExtractionTaxMappingAndSuggestions(t *testing.T) {
	var calls atomic.Int32
	var classifyCalls atomic.Int32
	var toolMu sync.Mutex
	var toolNames []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "test-key" {
			t.Errorf("unexpected OCR request %s headers=%v", r.URL.Path, r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode OCR request: %v", err)
		}
		if body["model"] != "claude-test" {
			t.Errorf("model = %v", body["model"])
		}
		toolChoice, _ := body["tool_choice"].(map[string]any)
		toolMu.Lock()
		toolNames = append(toolNames, fmt.Sprint(toolChoice["name"]))
		toolMu.Unlock()
		if toolChoice["name"] == "classify_transactions" {
			classifyCalls.Add(1)
			writeJSON(t, w, map[string]any{"content": []any{map[string]any{
				"type": "tool_use", "name": "classify_transactions",
				"input": map[string]any{"classifications": []any{map[string]any{"index": 0, "account_code": "6000"}}},
			}}})
			return
		}
		writeJSON(t, w, map[string]any{"content": []any{map[string]any{
			"type": "tool_use", "name": "provide_receipt", "input": map[string]any{
				"vendor": "Staples", "subtotal": 100.00, "total": 105.00, "currency": "usd",
				"date":       "2026-06-20",
				"taxes":      []any{map[string]any{"label": "SALES", "rate": 5, "amount": 5.00}},
				"line_items": []any{map[string]any{"description": "Paper", "amount": 100.00}},
			},
		}}})
	}))
	defer server.Close()

	env := newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions: []string{"pdf", "png", "jpg", "jpeg", "webp", "gif"},
		MaxBytes:          10 * 1024 * 1024,
		InboundSecret:     "test-inbound-secret",
		InboundDomain:     "inbox.example.test",
		OCR: documents.OCRConfig{
			Enabled: true, Driver: "http", APIKey: "test-key", BaseURL: server.URL,
			Model: "claude-test", Timeout: 5 * time.Second,
		},
	})
	enableCompanyInboxOcr(t, env)
	if !env.docs.OperatorOCRAvailable() {
		t.Fatal("operator OCR gate is closed")
	}
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	env.insertContact(500, "Staples", true, false)
	tax := insertSalesTax(t, env)

	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items, err := env.app.FindRecordsByFilter("inbox_items", "", "", 0, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %v, %v", items, err)
	}
	if err := env.docs.RunProcessInboxItem(context.Background(), items[0].Id); err != nil {
		t.Fatal(err)
	}
	// One receipt read, then one AI category fallback because the vendor has no
	// filing history yet; both ride the same operator gate.
	if calls.Load() != 2 || classifyCalls.Load() != 1 {
		toolMu.Lock()
		t.Fatalf("OCR calls = %d classify = %d tools=%v", calls.Load(), classifyCalls.Load(), toolNames)
	}
	item, err := env.app.FindRecordById("inbox_items", items[0].Id)
	if err != nil {
		t.Fatal(err)
	}
	if item.GetString("status") != "needs_review" || item.GetString("ocr_error") != "" {
		t.Fatalf("item after OCR = status %q error %q", item.GetString("status"), item.GetString("ocr_error"))
	}
	var extracted struct {
		Vendor             string `json:"vendor"`
		SubtotalCents      int64  `json:"subtotal_cents"`
		AmountCents        int64  `json:"amount_cents"`
		Currency           string `json:"currency"`
		Date               string `json:"date"`
		SuggestedAccountID int64  `json:"suggested_account_id"`
		Taxes              []struct {
			Label     string `json:"label"`
			TaxCodeID int64  `json:"tax_code_id"`
		} `json:"taxes"`
		LineItems []struct {
			Description string `json:"description"`
			AmountCents int64  `json:"amount_cents"`
		} `json:"line_items"`
	}
	if err := item.UnmarshalJSONField("extracted", &extracted); err != nil {
		t.Fatal(err)
	}
	if extracted.Vendor != "Staples" || extracted.SubtotalCents != 10000 || extracted.AmountCents != 10500 ||
		extracted.Currency != "USD" || extracted.Date != "2026-06-20" {
		t.Fatalf("extracted = %+v", extracted)
	}
	if len(extracted.Taxes) != 1 || extracted.Taxes[0].TaxCodeID != int64(tax.GetInt("public_id")) {
		t.Fatalf("mapped taxes = %+v", extracted.Taxes)
	}
	if extracted.SuggestedAccountID != 6000 || len(extracted.LineItems) != 1 || extracted.LineItems[0].AmountCents != 10000 {
		t.Fatalf("suggestions = %+v raw=%s", extracted, item.GetString("extracted"))
	}
	contactID := item.GetString("suggested_contact")
	if contactID == "" {
		t.Fatal("vendor suggestion missing")
	}
	contact, _ := env.app.FindRecordById("contacts", contactID)
	if contact == nil || contact.GetString("display_name") != "Staples" {
		t.Fatalf("suggested contact = %v", contact)
	}

	// The review default breaks the mapped sales tax out as a tax-aware line.
	detail := env.doJSON(http.MethodGet, base+"/inbox/"+itoaInt(int64(item.GetInt("public_id"))), "", env.ownerTok, http.StatusOK)
	var review struct {
		Defaults struct {
			Lines []struct {
				AmountCents      int64  `json:"amount_cents"`
				TaxCodeID        *int64 `json:"tax_code_id"`
				TaxOverrideCents *int64 `json:"tax_override_cents"`
			} `json:"lines"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	if len(review.Defaults.Lines) != 1 || review.Defaults.Lines[0].AmountCents != 10000 ||
		review.Defaults.Lines[0].TaxCodeID == nil || *review.Defaults.Lines[0].TaxCodeID != int64(tax.GetInt("public_id")) ||
		review.Defaults.Lines[0].TaxOverrideCents == nil || *review.Defaults.Lines[0].TaxOverrideCents != 500 {
		t.Fatalf("review defaults = %+v", review.Defaults.Lines)
	}
}

func TestInboxOcrFailureAndTimeoutStayReviewable(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{"http error", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "no", http.StatusInternalServerError)
		}, "http_500"},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(150 * time.Millisecond)
			writeJSON(t, w, map[string]any{"content": []any{}})
		}, "request_failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewServer(scenario.handler)
			defer server.Close()
			env := newDocumentsInboxEnvWithConfig(t, documents.Config{
				AllowedExtensions: []string{"pdf"},
				MaxBytes:          1024 * 1024,
				OCR: documents.OCRConfig{
					Enabled: true, Driver: "http", APIKey: "test-key", BaseURL: server.URL,
					Model: "claude-test", Timeout: 50 * time.Millisecond,
				},
			})
			enableCompanyInboxOcr(t, env)
			env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
			base := "/api/lineledger/companies/juniper-us"
			env.uploadFiles(base+"/inbox", "files", env.ownerTok,
				map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
			items, _ := env.app.FindRecordsByFilter("inbox_items", "", "", 0, 0)
			if err := env.docs.RunProcessInboxItem(context.Background(), items[0].Id); err != nil {
				t.Fatal(err)
			}
			item, _ := env.app.FindRecordById("inbox_items", items[0].Id)
			if item.GetString("status") != "needs_review" || item.GetString("ocr_error") != scenario.wantErr {
				t.Fatalf("status=%q error=%q want %q", item.GetString("status"), item.GetString("ocr_error"), scenario.wantErr)
			}
			var extracted map[string]any
			_ = item.UnmarshalJSONField("extracted", &extracted)
			if len(extracted) != 0 {
				t.Fatalf("extracted on failure = %+v", extracted)
			}
		})
	}
}

func TestInboxOcrCompanyToggleKeepsDocumentsHome(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(t, w, map[string]any{"content": []any{}})
	}))
	defer server.Close()
	env := newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions: []string{"pdf"}, MaxBytes: 1024 * 1024,
		OCR: documents.OCRConfig{
			Enabled: true, Driver: "http", APIKey: "test-key", BaseURL: server.URL,
			Model: "claude-test", Timeout: 2 * time.Second,
		},
	})
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items, _ := env.app.FindRecordsByFilter("inbox_items", "", "", 0, 0)
	if err := env.docs.RunProcessInboxItem(context.Background(), items[0].Id); err != nil {
		t.Fatal(err)
	}
	item, _ := env.app.FindRecordById("inbox_items", items[0].Id)
	if item.GetString("status") != "needs_review" || item.GetString("ocr_error") != "" {
		t.Fatalf("item = status %q error %q", item.GetString("status"), item.GetString("ocr_error"))
	}
	if calls.Load() != 0 {
		t.Fatalf("company-off OCR made %d calls", calls.Load())
	}
}

func TestInboxOcrOffWhenUnconfiguredNeverCallsOut(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(t, w, map[string]any{"content": []any{}})
	}))
	defer server.Close()
	env := newDocumentsInboxEnv(t)
	enableCompanyInboxOcr(t, env)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items, _ := env.app.FindRecordsByFilter("inbox_items", "", "", 0, 0)
	if err := env.docs.RunProcessInboxItem(context.Background(), items[0].Id); err != nil {
		t.Fatal(err)
	}
	item, _ := env.app.FindRecordById("inbox_items", items[0].Id)
	if item.GetString("status") != "needs_review" || item.GetString("ocr_error") != "" {
		t.Fatalf("item = status %q error %q", item.GetString("status"), item.GetString("ocr_error"))
	}
	if calls.Load() != 0 {
		t.Fatalf("unconfigured OCR made %d calls", calls.Load())
	}
}

func itoaInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

func writeJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Errorf("encode response: %v", err)
	}
}
