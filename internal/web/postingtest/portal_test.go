package postingtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	pbtests "ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type portalTestEnv struct {
	app    core.App
	mux    http.Handler
	staff  *core.Record
	token  string
	mailer *pbtests.TestMailer
}

func newPortalTestEnv(t *testing.T) *portalTestEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	app.Settings().Meta.AppName = "LineLedger"
	app.Settings().Meta.AppURL = "https://books.test"
	app.Settings().Meta.SenderName = "LineLedger"
	app.Settings().Meta.SenderAddress = "no-reply@books.test"
	app.Settings().SMTP.Enabled = true
	if err := app.Save(app.Settings()); err != nil {
		t.Fatal(err)
	}
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	mailer := &pbtests.TestMailer{}
	app.OnMailerSend().Bind(&hook.Handler[*core.MailerEvent]{
		Func: func(e *core.MailerEvent) error {
			e.Mailer = mailer
			return e.Next()
		},
		Priority: -99999,
	})

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterPayrollRoutes(router, policy, service)
	web.RegisterTaxAndPortalRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Portal Owner", "email": "portal-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mailer.Reset)
	return &portalTestEnv{app: app, mux: mux, staff: staff, token: token, mailer: mailer}
}

func (env *portalTestEnv) request(t *testing.T, method, path, body, token string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
	}
	return res
}

func (env *portalTestEnv) jsonRequest(t *testing.T, method, path, body, token string, want int) map[string]any {
	t.Helper()
	res := env.request(t, method, path, body, token, want)
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

// Covers tests/Feature/Portal/PortalAccessTest.php,
// tests/Feature/Portal/PortalTenantIsolationTest.php and
// tests/Feature/Portal/PortalAuthTest.php: the customer portal only exposes the
// signed-in contact's live invoices, their PDFs and the AR statement; drafts,
// voids, other contacts and other companies stay hidden.
func TestPortalCustomerDataPDFsAndIsolation(t *testing.T) {
	env := newPortalTestEnv(t)
	company := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Portal Co", "slug": "portal-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
		"settings": map[string]any{
			"invoice_settings": map[string]any{"payment_instructions": "Pay by e-transfer to billing@portal.test."},
		},
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": company.Id, "user": env.staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	otherCompany := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	contactA := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 501, "display_name": "Customer A",
		"email": "cust.a@example.test", "is_customer": true, "is_active": true,
		"billing_line1": "10 Main Street", "billing_city": "Austin", "billing_region": "TX",
	})
	contactB := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 502, "display_name": "Customer B",
		"email": "cust.b@example.test", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": otherCompany.Id, "public_id": 503, "display_name": "Other Customer",
		"email": "cust.other@example.test", "is_customer": true, "is_active": true,
	})
	ar := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": company.Id, "public_id": 1200, "code": "1200", "name": "Accounts Receivable",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit",
		"is_active": true, "is_system": true, "balance_cents": 7500,
	})
	income := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": company.Id, "public_id": 4000, "code": "4000", "name": "Services",
		"type": "income", "subtype": "income", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 10000,
	})

	for _, invoice := range []map[string]any{
		{"public_id": 7101, "invoice_no": "INV-OPEN", "contact": contactA.Id, "status": "posted",
			"invoice_date": "2026-01-15", "due_date": "2026-02-15", "subtotal_cents": 9000,
			"tax_cents": 1000, "total_cents": 10000, "amount_paid_cents": 2000, "reconciled_cents": 1000,
			"memo": "January services", "customer_po": "PO-9"},
		{"public_id": 7102, "invoice_no": "INV-PAID", "contact": contactA.Id, "status": "paid",
			"invoice_date": "2025-12-01", "due_date": "2025-12-31", "subtotal_cents": 5000,
			"tax_cents": 0, "total_cents": 5000, "amount_paid_cents": 5000, "reconciled_cents": 0},
		{"public_id": 7103, "invoice_no": "INV-DRAFT", "contact": contactA.Id, "status": "draft",
			"invoice_date": "2026-03-01", "due_date": "2026-03-31", "subtotal_cents": 4000,
			"tax_cents": 0, "total_cents": 4000},
		{"public_id": 7104, "invoice_no": "INV-VOID", "contact": contactA.Id, "status": "voided",
			"invoice_date": "2026-03-01", "due_date": "2026-03-31", "subtotal_cents": 4000,
			"tax_cents": 0, "total_cents": 4000},
		{"public_id": 7105, "invoice_no": "INV-THEIRS", "contact": contactB.Id, "status": "posted",
			"invoice_date": "2026-01-20", "due_date": "2026-02-20", "subtotal_cents": 8000,
			"tax_cents": 0, "total_cents": 8000},
	} {
		invoice["company"] = company.Id
		saveJournalRouteRecord(t, env.app, "invoices", invoice)
	}
	saveJournalRouteRecord(t, env.app, "invoice_lines", map[string]any{
		"company": company.Id, "invoice": invoiceRecordID(t, env.app, company.Id, 7101), "public_id": 7201,
		"description": "Install panel", "quantity": "1.0000", "unit_price_cents": 6000,
		"line_subtotal_cents": 6000, "line_tax_cents": 0, "line_total_cents": 6000, "line_order": 0,
		"account": income.Id,
	})
	saveJournalRouteRecord(t, env.app, "invoice_lines", map[string]any{
		"company": company.Id, "invoice": invoiceRecordID(t, env.app, company.Id, 7101), "public_id": 7202,
		"description": "Service visit", "quantity": "2.0000", "unit_price_cents": 1500,
		"line_subtotal_cents": 3000, "line_tax_cents": 1000, "line_total_cents": 4000, "line_order": 1,
		"account": income.Id,
	})
	saveJournalRouteRecord(t, env.app, "invoice_lines", map[string]any{
		"company": company.Id, "invoice": invoiceRecordID(t, env.app, company.Id, 7105), "public_id": 7203,
		"description": "Someone else's work", "quantity": "1.0000", "unit_price_cents": 8000,
		"line_subtotal_cents": 8000, "line_tax_cents": 0, "line_total_cents": 8000, "line_order": 0,
		"account": income.Id,
	})

	saveJournalRouteRecord(t, env.app, "credit_memos", map[string]any{
		"company": company.Id, "public_id": 7301, "contact": contactA.Id,
		"credit_memo_no": "CM-1", "credit_memo_date": "2026-01-20", "status": "posted",
		"subtotal_cents": 500, "tax_cents": 0, "total_cents": 500,
	})
	saveJournalRouteRecord(t, env.app, "customer_receipts", map[string]any{
		"company": company.Id, "public_id": 7401, "contact": contactA.Id,
		"receipt_no": "REC-1", "receipt_date": "2026-02-01", "deposit_to_account": ar.Id,
		"amount_cents": 3000, "status": "posted",
	})

	// AR activity: a 2025 opening balance, the open invoice, a credit memo and a
	// receipt. Each source document maps to the statement type and number Laravel
	// shows (Invoice, Credit Memo, Receipt).
	for i, entry := range []struct {
		publicID int64
		number   string
		date     string
		debit    int64
		credit   int64
		memo     string
		source   string
		sourceID int64
	}{
		{6001, "JE-OPENING", "2025-12-31", 500, 0, "Opening balance", "", 0},
		{6002, "JE-INVOICE", "2026-01-15", 10000, 0, "Invoice INV-OPEN", "invoice", 7101},
		{6003, "JE-CREDIT", "2026-01-20", 0, 500, "Credit memo CM-1", "credit_memo", 7301},
		{6004, "JE-RECEIPT", "2026-02-01", 0, 3000, "Receipt REC-1", "customer_receipt", 7401},
	} {
		record := saveJournalRouteRecord(t, env.app, "journal_entries", map[string]any{
			"company": company.Id, "public_id": entry.publicID, "entry_no": entry.number,
			"entry_date": entry.date, "revision": 1, "is_posted": true, "posted_at": time.Now().UTC(),
			"source_kind": entry.source, "source_public_id": entry.sourceID,
			"has_source_public_id": entry.sourceID > 0,
		})
		saveJournalRouteRecord(t, env.app, "journal_lines", map[string]any{
			"company": company.Id, "journal_entry": record.Id, "account": ar.Id,
			"public_id": entry.publicID + 100, "entry_date": entry.date, "is_posted": true,
			"contact": contactA.Id, "debit_cents": entry.debit, "credit_cents": entry.credit,
			"memo": entry.memo, "line_order": i,
		})
	}

	customerToken := enrollPortalToken(t, env.app, auth.AudienceCustomer, company.Id, "501", "cust.a@example.test", "Customer A", env.staff.Id)
	otherContactToken := enrollPortalToken(t, env.app, auth.AudienceCustomer, company.Id, "502", "cust.b@example.test", "Customer B", env.staff.Id)
	otherCompanyToken := enrollPortalToken(t, env.app, auth.AudienceCustomer, otherCompany.Id, "503", "cust.other@example.test", "Other Customer", env.staff.Id)

	const base = web.APIPrefix + "/portal/customer/portal-co"
	const otherBase = web.APIPrefix + "/portal/customer/other-co"

	env.request(t, http.MethodGet, base+"/invoices", "", "", http.StatusUnauthorized)
	env.request(t, http.MethodGet, base+"/invoices", "", env.token, http.StatusForbidden)
	env.request(t, http.MethodGet, base+"/invoices", "", otherContactToken, http.StatusOK)
	env.request(t, http.MethodGet, otherBase+"/invoices", "", customerToken, http.StatusNotFound)
	env.request(t, http.MethodGet, base+"/invoices", "", otherCompanyToken, http.StatusNotFound)

	invoices := env.jsonRequest(t, http.MethodGet, base+"/invoices", "", customerToken, http.StatusOK)
	if invoices["payments_enabled"] != false {
		t.Fatalf("payments_enabled = %v, want false until a payment integration exists", invoices["payments_enabled"])
	}
	if int64(invoices["total_due_cents"].(float64)) != 7000 {
		t.Fatalf("total_due_cents = %v, want 7000", invoices["total_due_cents"])
	}
	items := invoices["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %#v, want the open and paid invoices only", items)
	}
	var open, paid map[string]any
	for _, item := range items {
		row := item.(map[string]any)
		switch row["invoice_no"] {
		case "INV-OPEN":
			open = row
		case "INV-PAID":
			paid = row
		}
	}
	if open == nil || int64(open["balance_cents"].(float64)) != 7000 ||
		int64(open["reconciled_cents"].(float64)) != 1000 || open["open"] != true {
		t.Fatalf("open invoice = %#v", open)
	}
	if paid == nil || int64(paid["balance_cents"].(float64)) != 0 || paid["open"] != false {
		t.Fatalf("paid invoice = %#v", paid)
	}
	// The memo is an internal note and never reaches the customer.
	for _, path := range []string{"/invoices", "/invoices/7101"} {
		if body := env.request(t, http.MethodGet, base+path, "", customerToken, http.StatusOK).Body.String(); strings.Contains(body, "January services") {
			t.Fatalf("%s shows the memo: %s", path, body)
		}
	}
	if strings.Contains(env.request(t, http.MethodGet, base+"/invoices", "", customerToken, http.StatusOK).Body.String(), "INV-THEIRS") {
		t.Fatal("customer A saw customer B's invoice")
	}

	detail := env.jsonRequest(t, http.MethodGet, base+"/invoices/7101", "", customerToken, http.StatusOK)
	if int64(detail["balance_cents"].(float64)) != 7000 || detail["payment_instructions"] != "Pay by e-transfer to billing@portal.test." {
		t.Fatalf("detail = %#v", detail)
	}
	lines := detail["lines"].([]any)
	if len(lines) != 2 || lines[0].(map[string]any)["description"] != "Install panel" {
		t.Fatalf("detail lines = %#v", lines)
	}
	openInvoice, err := env.app.FindFirstRecordByFilter("invoices", "company = {:company} && public_id = 7101", dbx.Params{"company": company.Id})
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, env.app, "invoice_payment_requests", map[string]any{
		"company": company.Id, "invoice": openInvoice.Id, "public_id": 7190, "label": "Deposit",
		"request_type": "fixed", "amount_cents": 4000, "status": "requested",
	})
	detail = env.jsonRequest(t, http.MethodGet, base+"/invoices/7101", "", customerToken, http.StatusOK)
	schedule := detail["payment_schedule"].([]any)
	if len(schedule) != 1 || schedule[0].(map[string]any)["status"] != "requested" {
		t.Fatalf("payment schedule = %#v", schedule)
	}
	shown := company.GetString("settings")
	var hidden map[string]any
	if err := json.Unmarshal([]byte(shown), &hidden); err != nil {
		t.Fatal(err)
	}
	hidden["invoice_settings"].(map[string]any)["show_payment_schedule"] = false
	company.Set("settings", hidden)
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	if detail = env.jsonRequest(t, http.MethodGet, base+"/invoices/7101", "", customerToken, http.StatusOK); len(detail["payment_schedule"].([]any)) != 0 {
		t.Fatalf("hidden payment schedule = %#v", detail["payment_schedule"])
	}
	company.Set("settings", shown)
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/invoices/7105", "", customerToken, http.StatusNotFound)
	env.request(t, http.MethodGet, base+"/invoices/9999", "", customerToken, http.StatusNotFound)
	env.request(t, http.MethodGet, otherBase+"/invoices/7101", "", customerToken, http.StatusNotFound)

	invoicePDF := env.request(t, http.MethodGet, base+"/invoices/7101/pdf", "", customerToken, http.StatusOK)
	if !strings.Contains(invoicePDF.Header().Get("Content-Type"), "application/pdf") ||
		!strings.Contains(invoicePDF.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("invoice PDF headers = %#v", invoicePDF.Header())
	}
	assertPrintedText(t, invoicePDF.Body.Bytes(), "INV-OPEN", "Customer A", "70.00", "Install panel", "Service visit")
	env.request(t, http.MethodGet, base+"/invoices/7105/pdf", "", customerToken, http.StatusNotFound)
	env.request(t, http.MethodGet, otherBase+"/invoices/7101/pdf", "", customerToken, http.StatusNotFound)

	statement := env.jsonRequest(t, http.MethodGet, base+"/statement?start=2026-01-01&end=2026-12-31", "", customerToken, http.StatusOK)
	if int64(statement["opening_cents"].(float64)) != 500 ||
		int64(statement["period_debit_cents"].(float64)) != 10000 ||
		int64(statement["period_credit_cents"].(float64)) != 3500 ||
		int64(statement["closing_cents"].(float64)) != 7000 {
		t.Fatalf("statement totals = %#v", statement)
	}
	rows := statement["lines"].([]any)
	if len(rows) != 3 {
		t.Fatalf("statement rows = %#v", rows)
	}
	first := rows[0].(map[string]any)
	if first["type"] != "Invoice" || first["doc_no"] != "INV-OPEN" || int64(first["running_cents"].(float64)) != 10500 {
		t.Fatalf("first statement row = %#v", first)
	}
	second := rows[1].(map[string]any)
	if second["type"] != "Credit Memo" || second["doc_no"] != "CM-1" || int64(second["running_cents"].(float64)) != 10000 {
		t.Fatalf("second statement row = %#v", second)
	}
	third := rows[2].(map[string]any)
	if third["type"] != "Receipt" || third["doc_no"] != "REC-1" || int64(third["running_cents"].(float64)) != 7000 {
		t.Fatalf("third statement row = %#v", third)
	}
	now := time.Now().UTC()
	defaults := env.jsonRequest(t, http.MethodGet, base+"/statement", "", customerToken, http.StatusOK)
	if defaults["start"] != now.Format("2006")+"-01-01" || defaults["end"] != now.Format(time.DateOnly) {
		t.Fatalf("default statement range = %#v", defaults)
	}
	env.request(t, http.MethodGet, base+"/statement?start=2026-12-31&end=2026-01-01", "", customerToken, http.StatusBadRequest)
	env.request(t, http.MethodGet, base+"/statement?start=nope", "", customerToken, http.StatusBadRequest)

	statementPDF := env.request(t, http.MethodGet, base+"/statement/pdf?start=2026-01-01&end=2026-12-31", "", customerToken, http.StatusOK)
	if !strings.Contains(statementPDF.Header().Get("Content-Type"), "application/pdf") ||
		!strings.Contains(statementPDF.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(statementPDF.Header().Get("Content-Disposition"), "statement-2026-01-01-to-2026-12-31.pdf") {
		t.Fatalf("statement PDF headers = %#v", statementPDF.Header())
	}
	assertPrintedText(t, statementPDF.Body.Bytes(), "Customer A", "Opening Balance", "Closing Balance", "CM-1", "REC-1")

	// A deactivated contact loses portal access on the next request even while
	// its link and session token remain live.
	contactA.Set("is_active", false)
	if err := env.app.Save(contactA); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/invoices", "", customerToken, http.StatusNotFound)
	env.request(t, http.MethodGet, base+"/invoices/7101/pdf", "", customerToken, http.StatusNotFound)
	contactA.Set("is_active", true)
	if err := env.app.Save(contactA); err != nil {
		t.Fatal(err)
	}
	env.jsonRequest(t, http.MethodGet, base+"/invoices", "", customerToken, http.StatusOK)

	// Revoking the last live link rotates the portal token, so the very next
	// request is unauthenticated.
	if err := auth.RevokePortalContactLink(env.app, auth.AudienceCustomer, company.Id, "502", env.staff.Id, "offboarded"); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/invoices", "", otherContactToken, http.StatusUnauthorized)

}

// Covers the staff side of tests/Feature/Portal/PortalAuthTest.php and
// tests/Feature/Portal/InvoiceSendTest.php: enrollment, invitation mail,
// revocation and the invoice/statement emails that carry a portal link.
func TestPortalStaffEnrollmentInvitationAndDocumentEmail(t *testing.T) {
	env := newPortalTestEnv(t)
	company := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Portal Co", "slug": "portal-co", "active": true,
		"brand_name": "Portal Books", "currency_code": "USD", "timezone": "UTC",
		"fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"settings": map[string]any{
			"invoice_settings": map[string]any{"email_from_address": "billing@portal.test"},
		},
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": company.Id, "user": env.staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	contact := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 601, "display_name": "Northwind Traders",
		"email": "buyer@northwind.test", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 602, "display_name": "Former Customer",
		"email": "former@northwind.test", "is_customer": true, "is_active": false,
	})
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 603, "display_name": "No Email", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 604, "display_name": "Vendor Only",
		"email": "vendor@northwind.test", "is_customer": false, "is_vendor": true, "is_active": true,
	})
	autoEnrolled := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 605, "display_name": "Auto Enrolled",
		"email": "auto@northwind.test", "is_customer": true, "is_active": true,
	})
	income := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": company.Id, "public_id": 4000, "code": "4000", "name": "Services",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	invoiceRecord := saveJournalRouteRecord(t, env.app, "invoices", map[string]any{
		"company": company.Id, "public_id": 8101, "contact": contact.Id, "invoice_no": "INV-8101",
		"invoice_date": "2026-04-01", "due_date": "2026-04-30", "status": "posted",
		"subtotal_cents": 5000, "tax_cents": 0, "total_cents": 5000, "amount_paid_cents": 0,
		"reconciled_cents": 0, "memo": "April services", "customer_po": "PO-COLUMNS",
	})
	saveJournalRouteRecord(t, env.app, "invoice_lines", map[string]any{
		"company": company.Id, "invoice": invoiceRecord.Id, "public_id": 8102,
		"description": "Consulting", "quantity": "1.0000", "unit_price_cents": 5000,
		"line_subtotal_cents": 5000, "line_tax_cents": 0, "line_total_cents": 5000,
		"line_order": 0, "account": income.Id,
	})
	autoInvoice := saveJournalRouteRecord(t, env.app, "invoices", map[string]any{
		"company": company.Id, "public_id": 8111, "contact": autoEnrolled.Id, "invoice_no": "INV-8111",
		"invoice_date": "2026-04-02", "due_date": "2026-05-02", "status": "posted",
		"subtotal_cents": 1000, "tax_cents": 0, "total_cents": 1000, "amount_paid_cents": 0,
		"reconciled_cents": 0,
	})
	saveJournalRouteRecord(t, env.app, "invoice_lines", map[string]any{
		"company": company.Id, "invoice": autoInvoice.Id, "public_id": 8112,
		"description": "Support", "quantity": "1.0000", "unit_price_cents": 1000,
		"line_subtotal_cents": 1000, "line_tax_cents": 0, "line_total_cents": 1000,
		"line_order": 0, "account": income.Id,
	})

	const base = web.APIPrefix + "/companies/portal-co"
	status := env.jsonRequest(t, http.MethodGet, base+"/contacts/601/portal", "", env.token, http.StatusOK)
	if status["status"] != "none" || status["eligible"] != true || status["payments_enabled"] != false {
		t.Fatalf("initial portal status = %#v", status)
	}
	env.request(t, http.MethodPost, base+"/contacts/602/portal/invite", `{}`, env.token, http.StatusBadRequest)
	env.request(t, http.MethodPost, base+"/contacts/603/portal/invite", `{}`, env.token, http.StatusBadRequest)
	env.request(t, http.MethodPost, base+"/contacts/604/portal/invite", `{}`, env.token, http.StatusNotFound)
	env.request(t, http.MethodGet, web.APIPrefix+"/companies/other-co/contacts/601/portal", "", env.token, http.StatusNotFound)

	env.mailer.Reset()
	invited := env.jsonRequest(t, http.MethodPost, base+"/contacts/601/portal/invite", `{}`, env.token, http.StatusOK)
	if invited["status"] != "active" || invited["sent"] != true {
		t.Fatalf("invite = %#v", invited)
	}
	if env.mailer.TotalSend() != 1 {
		t.Fatalf("invitation mail count = %d, want 1", env.mailer.TotalSend())
	}
	message := env.mailer.LastMessage()
	if !strings.Contains(message.Subject, "Portal Books") || !strings.Contains(message.Text, "https://books.test/pay/portal-co") ||
		!strings.Contains(message.Text, "one-time sign-in code") {
		t.Fatalf("invitation message = %#v", message)
	}
	if len(message.To) != 1 || message.To[0].Address != "buyer@northwind.test" {
		t.Fatalf("invitation recipients = %#v", message.To)
	}
	status = env.jsonRequest(t, http.MethodGet, base+"/contacts/601/portal", "", env.token, http.StatusOK)
	if status["status"] != "active" || status["email"] != "buyer@northwind.test" {
		t.Fatalf("enrolled status = %#v", status)
	}

	account, err := env.app.FindFirstRecordByFilter(auth.CollectionCustomerPortal, "email = {:email}", map[string]any{"email": "buyer@northwind.test"})
	if err != nil {
		t.Fatal(err)
	}
	// Staff enrollment creates the identity; the customer still completes the
	// email OTP before PocketBase marks it verified. The test simulates that
	// completed sign-in before minting the portal session token.
	account.SetVerified(true)
	if err := env.app.Save(account); err != nil {
		t.Fatal(err)
	}
	portalToken, err := account.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env.jsonRequest(t, http.MethodGet, web.APIPrefix+"/portal/customer/portal-co/invoices", "", portalToken, http.StatusOK)

	// The invoice email defaults to the customer's address, deep-links the
	// invoice, carries a PDF, and sets Reply-To from the invoice settings.
	env.mailer.Reset()
	sent := env.jsonRequest(t, http.MethodPost, base+"/invoices/8101/actions/send-portal", `{"message":"Thanks for your business."}`, env.token, http.StatusOK)
	if sent["sent"] != true || env.mailer.TotalSend() != 1 {
		t.Fatalf("invoice send = %#v mail=%d", sent, env.mailer.TotalSend())
	}
	message = env.mailer.LastMessage()
	if !strings.Contains(message.Subject, "INV-8101") || !strings.Contains(message.Text, "Thanks for your business.") ||
		!strings.Contains(message.Text, "https://books.test/pay/portal-co/invoices/8101") {
		t.Fatalf("invoice message = %#v", message)
	}
	if !strings.Contains(message.Headers["Reply-To"], "billing@portal.test") {
		t.Fatalf("invoice Reply-To = %q", message.Headers["Reply-To"])
	}
	if _, ok := message.Attachments["invoice-INV-8101.pdf"]; !ok {
		t.Fatalf("invoice attachments = %#v", message.Attachments)
	}
	env.request(t, http.MethodPost, base+"/invoices/8101/actions/send-portal", `{"to":"not-an-email"}`, env.token, http.StatusBadRequest)
	env.request(t, http.MethodPost, base+"/invoices/8101/actions/send-portal", `{"to":"a@client.test, b@client.test"}`, env.token, http.StatusOK)

	// Emailing a document to an eligible customer prepares the portal identity,
	// because the emailed link uses the native OTP sign-in rather than a
	// Laravel-style magic token.
	env.mailer.Reset()
	env.jsonRequest(t, http.MethodPost, base+"/invoices/8111/actions/send-portal", `{}`, env.token, http.StatusOK)
	autoStatus := env.jsonRequest(t, http.MethodGet, base+"/contacts/605/portal", "", env.token, http.StatusOK)
	if autoStatus["status"] != "active" || autoStatus["email"] != "auto@northwind.test" {
		t.Fatalf("auto-enrolled portal status = %#v", autoStatus)
	}

	// The statement email attaches the PDF and links the live portal statement.
	env.mailer.Reset()
	sent = env.jsonRequest(t, http.MethodPost, base+"/customers/601/statement/email",
		`{"start":"2026-01-01","end":"2026-12-31","type":"open","message":"Your statement is attached.","cc_self":true,"cols":"po"}`, env.token, http.StatusOK)
	if sent["sent"] != true || env.mailer.TotalSend() != 1 {
		t.Fatalf("statement send = %#v mail=%d", sent, env.mailer.TotalSend())
	}
	message = env.mailer.LastMessage()
	if !strings.Contains(message.Subject, "Statement from Portal Books") ||
		!strings.Contains(message.Text, "https://books.test/pay/portal-co/statement?start=2026-01-01&end=2026-12-31") ||
		!strings.Contains(message.Text, "balance 50.00 USD") {
		t.Fatalf("statement message = %#v", message)
	}
	if len(message.Cc) != 1 || message.Cc[0].Address != "portal-owner@example.test" {
		t.Fatalf("statement CC = %+v", message.Cc)
	}
	if _, ok := message.Attachments["statement-northwind-traders-2026-12-31.pdf"]; !ok {
		t.Fatalf("statement attachments = %#v", message.Attachments)
	}
	statementPDF, err := io.ReadAll(message.Attachments["statement-northwind-traders-2026-12-31.pdf"])
	if err != nil {
		t.Fatal(err)
	}
	// The emailed PDF uses the columns the staff screen sent, not the saved default.
	assertPrintedText(t, statementPDF, "PO-COLUMNS")
	env.request(t, http.MethodPost, base+"/customers/601/statement/email", `{"start":"2026-12-31","end":"2026-01-01"}`, env.token, http.StatusBadRequest)

	// Revocation is immediate for the enrolled session.
	revoked := env.jsonRequest(t, http.MethodDelete, base+"/contacts/601/portal", "", env.token, http.StatusOK)
	if revoked["status"] != auth.PortalLinkRevoked {
		t.Fatalf("revoke = %#v", revoked)
	}
	status = env.jsonRequest(t, http.MethodGet, base+"/contacts/601/portal", "", env.token, http.StatusOK)
	if status["status"] != "revoked" {
		t.Fatalf("revoked status = %#v", status)
	}
	env.request(t, http.MethodGet, web.APIPrefix+"/portal/customer/portal-co/invoices", "", portalToken, http.StatusUnauthorized)

}

func invoiceRecordID(t *testing.T, app core.App, companyID string, publicID int64) string {
	t.Helper()
	record, err := app.FindFirstRecordByFilter("invoices", "company = {:company} && public_id = {:id}",
		map[string]any{"company": companyID, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return record.Id
}
