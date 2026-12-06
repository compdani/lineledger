package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestSubledgerDocumentRoutesARAPAgingAndAuth(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	if err := access.ValidateSchema(app); err != nil {
		t.Fatalf("ValidateSchema: %v", err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterContactRoutes(router, policy, service)
	web.RegisterSubledgerDocumentRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "ARAP Co", "slug": "arap-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	otherCo := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other ARAP Co", "slug": "other-arap", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	_ = otherCo
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "ARAP Owner", "email": "arap@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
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

	for _, a := range []struct {
		pubID                            int64
		code, name, typ, subtype, normal string
		sys                              bool
	}{
		{9601, "1000", "Chequing", "asset", "bank", "debit", false},
		{9602, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true},
		{9603, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true},
		{9604, "4000", "Sales", "income", "income", "credit", false},
		{9605, "6000", "Supplies", "expense", "expense", "debit", false},
	} {
		saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
			"public_id": a.pubID, "company": company.Id, "code": a.code, "name": a.name,
			"type": a.typ, "subtype": a.subtype, "normal_balance": a.normal,
			"is_active": true, "is_system": a.sys, "balance_cents": 0,
		})
	}

	doJSON := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}

	const base = web.APIPrefix + "/companies/arap-co"
	const otherBase = web.APIPrefix + "/companies/other-arap"

	// Anonymous & cross-tenant rejected.
	doJSON(http.MethodGet, base+"/invoices", "", "", http.StatusUnauthorized)
	doJSON(http.MethodGet, otherBase+"/invoices", "", token, http.StatusNotFound)

	// Create customer and vendor.
	custRes := doJSON(http.MethodPost, base+"/contacts", `{"display_name":"Northwind","is_customer":true,"active":true}`, token, http.StatusCreated)
	var cust ledger.ContactResult
	if err := json.Unmarshal(custRes.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}
	vendRes := doJSON(http.MethodPost, base+"/contacts", `{"display_name":"Paper Mill","is_vendor":true,"active":true}`, token, http.StatusCreated)
	var vend ledger.ContactResult
	if err := json.Unmarshal(vendRes.Body.Bytes(), &vend); err != nil {
		t.Fatal(err)
	}

	// Create & post invoice for 25,000 cents, then apply 10,000 cent receipt -> 15,000 open AR.
	invRes := doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"invoice_date":"2026-01-01","due_date":"2026-01-31","lines":[{"account_id":9604,"description":"Work","quantity":"1","unit_price_cents":25000}]}`,
		token, http.StatusCreated)
	var inv ledger.InvoiceResult
	if err := json.Unmarshal(invRes.Body.Bytes(), &inv); err != nil || inv.TotalCents != 25000 {
		t.Fatalf("invoice = %+v, err=%v", inv, err)
	}
	// GuardsEditLockedForm: while another staff member holds the invoice's
	// lease, a staff save or post is refused with 423.
	colleague := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "ARAP Colleague", "email": "colleague@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": colleague.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": colleague.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	invRecord, err := app.FindFirstRecordByFilter(ledger.CollectionInvoices, "public_id = {:id}", dbx.Params{"id": inv.ID})
	if err != nil {
		t.Fatal(err)
	}
	held, err := editlock.New(nil, nil).Acquire(app, colleague.Id, company.Id, editlock.ResourceInvoices, invRecord.Id, false)
	if err != nil || !held.Acquired {
		t.Fatalf("colleague lease = %+v, err=%v", held, err)
	}
	invPath := base + "/invoices/" + strconv.FormatInt(inv.ID, 10)
	lockedPost := doJSON(http.MethodPost, invPath+"/actions/post", "", token, http.StatusLocked)
	if lockedPost.Header().Get("Retry-After") == "" {
		t.Fatal("locked invoice post omitted Retry-After")
	}
	doJSON(http.MethodPut, invPath,
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"invoice_date":"2026-01-01","due_date":"2026-01-31","lines":[{"account_id":9604,"description":"Changed","quantity":"1","unit_price_cents":25000}]}`,
		token, http.StatusLocked)
	if err := editlock.New(nil, nil).Release(app, colleague.Id, held.Token); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, invPath+"/actions/post", "", token, http.StatusOK)

	recRes := doJSON(http.MethodPost, base+"/customer-receipts",
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"receipt_date":"2026-02-05","deposit_to_account_id":9601,"amount_cents":10000,"applications":[{"invoice_id":`+strconv.FormatInt(inv.ID, 10)+`,"amount_cents":10000}]}`,
		token, http.StatusCreated)
	var rec ledger.CustomerReceiptResult
	if err := json.Unmarshal(recRes.Body.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, base+"/customer-receipts/"+strconv.FormatInt(rec.ID, 10)+"/actions/post", "", token, http.StatusOK)

	// Create & post bill for 12,000 cents -> 12,000 open AP.
	billRes := doJSON(http.MethodPost, base+"/bills",
		`{"contact_id":`+strconv.FormatInt(vend.ID, 10)+`,"bill_date":"2026-01-10","due_date":"2026-02-09","lines":[{"account_id":9605,"description":"Paper","quantity":"1","unit_price_cents":12000}]}`,
		token, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(billRes.Body.Bytes(), &bill); err != nil || bill.TotalCents != 12000 {
		t.Fatalf("bill = %+v, err=%v", bill, err)
	}
	doJSON(http.MethodPost, base+"/bills/"+strconv.FormatInt(bill.ID, 10)+"/actions/post", "", token, http.StatusOK)

	// AR aging as of 2026-03-15 -> 15,000 in 31-60 bucket (43 days past 2026-01-31).
	arRes := doJSON(http.MethodGet, base+"/reports/aging?kind=receivable&as_of=2026-03-15", "", token, http.StatusOK)
	var arAging ledger.AgingReportResult
	if err := json.Unmarshal(arRes.Body.Bytes(), &arAging); err != nil || arAging.Totals.B31_60 != 15000 || arAging.Totals.Total != 15000 {
		t.Fatalf("AR aging = %+v, err=%v", arAging, err)
	}

	// AP aging as of 2026-03-15 -> 12,000 in 31-60 bucket (34 days past 2026-02-09).
	apRes := doJSON(http.MethodGet, base+"/reports/aging?kind=payable&as_of=2026-03-15", "", token, http.StatusOK)
	var apAging ledger.AgingReportResult
	if err := json.Unmarshal(apRes.Body.Bytes(), &apAging); err != nil || apAging.Totals.B31_60 != 12000 || apAging.Totals.Total != 12000 {
		t.Fatalf("AP aging = %+v, err=%v", apAging, err)
	}

	// Staff credit memos accept a zero quantity on a line and a negative quantity,
	// and refuse a tax-inclusive total of zero or less before anything is saved.
	zeroQty := doJSON(http.MethodPost, base+"/credit-memos",
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"credit_memo_date":"2026-01-20","lines":[{"account_id":9604,"description":"Placeholder","quantity":"0","unit_price_cents":10000},{"account_id":9604,"description":"Keep","quantity":"1","unit_price_cents":5000}]}`,
		token, http.StatusCreated)
	var zeroMemo ledger.CreditMemoResult
	if err := json.Unmarshal(zeroQty.Body.Bytes(), &zeroMemo); err != nil || zeroMemo.TotalCents != 5000 || len(zeroMemo.Lines) != 2 || zeroMemo.Lines[0].Quantity != "0.0000" {
		t.Fatalf("staff zero-quantity line = %s, err=%v", zeroQty.Body, err)
	}
	netZero := doJSON(http.MethodPost, base+"/credit-memos",
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"credit_memo_date":"2026-01-20","lines":[{"account_id":9604,"description":"Plus","quantity":"1","unit_price_cents":10000},{"account_id":9604,"description":"Minus","quantity":"-1","unit_price_cents":10000}]}`,
		token, http.StatusUnprocessableEntity)
	if !strings.Contains(netZero.Body.String(), "The credit memo total must be greater than zero.") || !strings.Contains(netZero.Body.String(), `"lines"`) {
		t.Fatalf("staff net-zero body = %s", netZero.Body)
	}
	taxBelow := doJSON(http.MethodPost, base+"/credit-memos",
		`{"contact_id":`+strconv.FormatInt(cust.ID, 10)+`,"credit_memo_date":"2026-01-20","lines":[{"account_id":9604,"description":"Plus","quantity":"1","unit_price_cents":10000,"line_tax_cents":0},{"account_id":9604,"description":"Minus","quantity":"-1","unit_price_cents":9500,"line_tax_cents":-1140}]}`,
		token, http.StatusUnprocessableEntity)
	if !strings.Contains(taxBelow.Body.String(), "The credit memo total must be greater than zero.") {
		t.Fatalf("staff tax-included body = %s", taxBelow.Body)
	}

	// Verify ledger integrity and audit chain.
	integrity, err := ledger.CheckIntegrity(context.Background(), app, company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(app, company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}

	// Live membership revocation blocks further requests.
	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodGet, base+"/invoices", "", token, http.StatusNotFound)
}

func TestSubledgerForeignBillRoutesAndHomeAging(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 971001, "6000", "Supplies", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 971006, "1000", "Chequing", "asset", "bank", "debit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 971002, "company": env.company.Id, "display_name": "Office Store", "is_vendor": true,
		"is_active": true, "currency_code": "USD",
	})
	payable := env.insertAccount(env.company, 971003, "2100", "Agency Payable", "liability", "tax_payable", "credit", "")
	systemPayable := env.insertAccount(env.company, 971004, "2200", "System Tax Payable", "liability", "tax_payable", "credit", "")
	systemPayable.Set("is_system", true)
	if err := env.app.Save(systemPayable); err != nil {
		t.Fatal(err)
	}
	env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 971005, "company": env.company.Id, "name": "Tax Agency", "liability_account": payable.Id, "is_active": true,
	})

	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(r, env.policy, env.service)
	env.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/juniper-co"
	const currencyBody = `{"currency_code":"USD"}`
	_, purchasing := env.createStaffMember(env.company, "Purchasing", "foreign-bill@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	env.doJSON(http.MethodPost, base+"/currencies", currencyBody, purchasing, http.StatusForbidden)
	env.doJSON(http.MethodPost, base+"/currencies", currencyBody, env.ownerTok, http.StatusOK)

	resp := env.doJSON(http.MethodPost, base+"/bills",
		`{"contact_id":971002,"bill_date":"2026-02-01","due_date":"2026-02-10","lines":[{"account_id":971001,"description":"Supplies","quantity":"1","unit_price_cents":10000,"line_tax_cents":500}]}`,
		purchasing, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(resp.Body.Bytes(), &bill); err != nil {
		t.Fatal(err)
	}
	if bill.CurrencyCode != "USD" || bill.TotalCents != 10500 {
		t.Fatalf("unexpected foreign draft: %s", resp.Body)
	}
	postPath := base + "/bills/" + strconv.FormatInt(bill.ID, 10) + "/actions/post"
	env.doJSON(http.MethodPost, postPath, "", purchasing, http.StatusUnprocessableEntity)
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.35", "2026-02-01", "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, postPath, "", purchasing, http.StatusOK)
	resp = env.doJSON(http.MethodGet, base+"/bills", "", purchasing, http.StatusOK)
	if !strings.Contains(resp.Body.String(), `"home_total_cents":14175`) ||
		!strings.Contains(resp.Body.String(), `"currency_code":"USD"`) {
		t.Fatalf("list omitted foreign bill currency or home total: %s", resp.Body)
	}
	resp = env.doJSON(http.MethodGet, base+"/reports/aging?kind=payable&as_of=2026-02-15", "", env.ownerTok, http.StatusOK)
	var aging ledger.AgingReportResult
	if err := json.Unmarshal(resp.Body.Bytes(), &aging); err != nil {
		t.Fatal(err)
	}
	if aging.Totals.Total != 14175 || aging.Totals.B1_30 != 14175 {
		t.Fatalf("expected 14175 home cents in AP aging, got %s", resp.Body)
	}
	tax, err := env.service.PrepareTaxReturn(context.Background(), env.actor, env.company.Id, ledger.TaxReturnInput{
		TaxAgencyID: 971005, PeriodStart: "2026-02-01", PeriodEnd: "2026-02-28",
	})
	if err != nil || tax.InputTaxCents != 0 {
		t.Fatalf("uncoded foreign bill tax was attributed to agency: %+v, %v", tax, err)
	}

	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.40", "2026-02-15", "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	const paymentsPath = base + "/bill-payments"
	payBody := `{"contact_id":971002,"payment_date":"2026-02-15","paid_from_account_id":971006,"currency_code":"USD","amount_cents":10500,"applications":[{"bill_id":` +
		strconv.FormatInt(bill.ID, 10) + `,"amount_cents":10500}]}`
	key := map[string]string{"Idempotency-Key": "settle-foreign-bill"}
	resp = env.doJSONHeaders(http.MethodPost, paymentsPath, payBody, purchasing, key, http.StatusCreated)
	var payment ledger.BillPaymentResult
	if err := json.Unmarshal(resp.Body.Bytes(), &payment); err != nil {
		t.Fatal(err)
	}
	replayed := env.doJSONHeaders(http.MethodPost, paymentsPath, payBody, purchasing, key, http.StatusCreated)
	if !strings.Contains(replayed.Body.String(), `"replayed":true`) {
		t.Fatalf("payment draft was not replayed: %s", replayed.Body)
	}
	paymentPath := paymentsPath + "/" + strconv.FormatInt(payment.ID, 10)
	resp = env.doJSON(http.MethodPost, paymentPath+"/actions/post", "", purchasing, http.StatusOK)
	if err := json.Unmarshal(resp.Body.Bytes(), &payment); err != nil {
		t.Fatal(err)
	}
	if payment.HomeAmountCents == nil || *payment.HomeAmountCents != 14700 || payment.FXRate != "1.4" {
		t.Fatalf("unexpected posted payment: %s", resp.Body)
	}
	env.doJSON(http.MethodPost, paymentPath+"/actions/void", "", purchasing, http.StatusOK)
	result, err := env.service.AgingReport(context.Background(), env.actor, env.company.Id, "2026-02-15", ledger.AgingPayable)
	if err != nil || result.Totals.Total != 14175 {
		t.Fatalf("void did not restore the foreign bill carrying value: %+v, %v", result, err)
	}
}
