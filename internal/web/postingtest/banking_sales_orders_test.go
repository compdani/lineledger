package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

// TestStaffBankingAndSalesOrderDocuments covers the Vue editors' staff API:
// cheque and deposit list/show/create/update/delete, a deposit batched from an
// Undeposited Funds sales receipt, and sales-order create/update/fulfil/cancel.
func TestStaffBankingAndSalesOrderDocuments(t *testing.T) {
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
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterBankingAssetsReportsRoutes(router, policy, service)
	web.RegisterSalesOrderRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Editor Co", "slug": "editor-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Editor Owner", "email": "editor@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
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

	bank := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9701, "company": company.Id, "code": "1000", "name": "Chequing",
		"type": "asset", "subtype": "bank", "normal_balance": "debit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	undeposited := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9702, "company": company.Id, "code": "1200", "name": "Undeposited Funds",
		"type": "asset", "subtype": "undeposited_funds", "normal_balance": "debit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	income := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9703, "company": company.Id, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	expense := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9704, "company": company.Id, "code": "6000", "name": "Utilities",
		"type": "expense", "subtype": "expense", "normal_balance": "debit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	customer := saveJournalRouteRecord(t, app, ledger.CollectionContacts, map[string]any{
		"public_id": 9705, "company": company.Id, "display_name": "Acme Corp",
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	saveJournalRouteRecord(t, app, ledger.CollectionSalesReceipts, map[string]any{
		"public_id": 9706, "company": company.Id, "sales_receipt_no": "SR-000001",
		"receipt_date": "2026-05-01", "status": "posted", "total_cents": 15000,
		"home_total_cents": 15000, "deposit_to_account": undeposited.Id,
		"contact": customer.Id, "deleted_at": "",
	})
	_ = income
	_ = bank
	_ = expense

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
	const base = web.APIPrefix + "/companies/editor-co"

	// Cheque lifecycle.
	chequeBody := `{"bank_account_id":9701,"cheque_no":"500","cheque_date":"2026-05-02","payee_name":"Hydro One",` +
		`"memo":"Utilities","lines":[{"account_id":9704,"description":"May power","amount_cents":10000}]}`
	chequeRes := doJSON(http.MethodPost, base+"/cheques", chequeBody, token, http.StatusCreated)
	var cheque struct {
		ID          int64  `json:"id"`
		RecordID    string `json:"record_id"`
		ChequeNo    string `json:"cheque_no"`
		AmountCents int64  `json:"amount_cents"`
		Status      string `json:"status"`
		Lines       []struct {
			AccountID   int64 `json:"account_id"`
			AmountCents int64 `json:"amount_cents"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(chequeRes.Body.Bytes(), &cheque); err != nil {
		t.Fatal(err)
	}
	if cheque.ID == 0 || cheque.RecordID == "" || cheque.ChequeNo != "500" || cheque.AmountCents != 10000 ||
		cheque.Status != "draft" || len(cheque.Lines) != 1 || cheque.Lines[0].AccountID != 9704 {
		t.Fatalf("created cheque = %+v", cheque)
	}
	list := doJSON(http.MethodGet, base+"/cheques?search=hydro", "", token, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"cheque_no":"500"`) {
		t.Fatalf("cheque list = %s", list.Body)
	}
	shown := doJSON(http.MethodGet, base+"/cheques/"+strconv.FormatInt(cheque.ID, 10), "", token, http.StatusOK)
	if !strings.Contains(shown.Body.String(), `"amount_cents":10000`) {
		t.Fatalf("cheque show = %s", shown.Body)
	}
	updatedCheque := `{"bank_account_id":9701,"cheque_no":"500","cheque_date":"2026-05-02","payee_name":"Hydro One",` +
		`"memo":"Revised","lines":[{"account_id":9704,"description":"May power","amount_cents":12000}]}`
	edit := doJSON(http.MethodPut, base+"/cheques/"+strconv.FormatInt(cheque.ID, 10), updatedCheque, token, http.StatusOK)
	if !strings.Contains(edit.Body.String(), `"amount_cents":12000`) {
		t.Fatalf("cheque update = %s", edit.Body)
	}
	doJSON(http.MethodDelete, base+"/cheques/"+strconv.FormatInt(cheque.ID, 10), "", token, http.StatusNoContent)
	doJSON(http.MethodGet, base+"/cheques/"+strconv.FormatInt(cheque.ID, 10), "", token, http.StatusNotFound)

	// The original Banking tab sends a manual tax amount and lets the server
	// generate a blank cheque number; that payload keeps its old behaviour.
	legacyRes := doJSON(http.MethodPost, base+"/cheques",
		`{"bank_account_id":9701,"payee_name":"Hydro One","cheque_date":"2026-05-02","lines":[{"account_id":9704,"description":"Legacy tax","amount_cents":1000,"tax_cents":50}]}`,
		token, http.StatusCreated)
	var legacy struct {
		ID          int64  `json:"id"`
		ChequeNo    string `json:"cheque_no"`
		AmountCents int64  `json:"amount_cents"`
	}
	if err := json.Unmarshal(legacyRes.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.ChequeNo == "" || legacy.AmountCents != 1050 {
		t.Fatalf("legacy cheque = %+v", legacy)
	}
	rows := observedRouteAudits(t, app, company.Id, "cheque.created")
	if len(rows) != 2 || rows[1].payload(t).Attributes["amount_cents"] != float64(1050) {
		t.Fatalf("legacy cheque creation audit = %+v", rows)
	}
	doJSON(http.MethodDelete, base+"/cheques/"+strconv.FormatInt(legacy.ID, 10), "", token, http.StatusNoContent)

	// Deposit from an Undeposited Funds sales receipt, then edit and delete it.
	depositRes := doJSON(http.MethodPost, base+"/deposits",
		`{"bank_account_id":9701,"deposit_date":"2026-05-03","lines":[{"sales_receipt_id":9706}]}`,
		token, http.StatusCreated)
	var deposit struct {
		ID          int64  `json:"id"`
		DepositNo   string `json:"deposit_no"`
		AmountCents int64  `json:"amount_cents"`
		Status      string `json:"status"`
		Lines       []struct {
			SalesReceiptID int64  `json:"sales_receipt_id"`
			SalesReceiptNo string `json:"sales_receipt_no"`
			AmountCents    int64  `json:"amount_cents"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(depositRes.Body.Bytes(), &deposit); err != nil {
		t.Fatal(err)
	}
	if deposit.ID == 0 || deposit.AmountCents != 15000 || deposit.Status != "draft" ||
		len(deposit.Lines) != 1 || deposit.Lines[0].SalesReceiptID != 9706 ||
		deposit.Lines[0].SalesReceiptNo != "SR-000001" {
		t.Fatalf("created deposit = %+v", deposit)
	}
	doJSON(http.MethodGet, base+"/deposits/undeposited-sales-receipts", "", token, http.StatusOK)
	depositEdit := doJSON(http.MethodPut, base+"/deposits/"+strconv.FormatInt(deposit.ID, 10),
		`{"bank_account_id":9701,"deposit_no":"`+deposit.DepositNo+`","deposit_date":"2026-05-03","memo":"Revised","lines":[{"sales_receipt_id":9706}]}`,
		token, http.StatusOK)
	if !strings.Contains(depositEdit.Body.String(), `"memo":"Revised"`) {
		t.Fatalf("deposit update = %s", depositEdit.Body)
	}
	doJSON(http.MethodPost, base+"/deposits/"+strconv.FormatInt(deposit.ID, 10)+"/actions/post", "", token, http.StatusOK)
	doJSON(http.MethodDelete, base+"/deposits/"+strconv.FormatInt(deposit.ID, 10), "", token, http.StatusNoContent)

	// Sales order lifecycle: create, edit, fulfil a partial quantity, cancel.
	orderBody := `{"contact_id":9705,"order_no":"SO-100","order_date":"2026-05-04","expected_date":"2026-05-20",` +
		`"memo":"Order","customer_message":"Thanks","lines":[{"account_id":9703,"description":"Consulting",` +
		`"quantity":"2","unit_price_cents":5000}]}`
	orderRes := doJSON(http.MethodPost, base+"/sales-orders", orderBody, token, http.StatusCreated)
	var order struct {
		ID          int64  `json:"id"`
		OrderNo     string `json:"order_no"`
		Status      string `json:"status"`
		ContactName string `json:"contact_name"`
		TotalCents  int64  `json:"total_cents"`
		Lines       []struct {
			ID             int64  `json:"id"`
			QtyInvoiced    string `json:"qty_invoiced"`
			QtyBackordered string `json:"qty_backordered"`
		} `json:"lines"`
		Invoices []struct {
			InvoiceNo string `json:"invoice_no"`
		} `json:"invoices"`
	}
	if err := json.Unmarshal(orderRes.Body.Bytes(), &order); err != nil {
		t.Fatal(err)
	}
	if order.ID == 0 || order.OrderNo != "SO-100" || order.Status != "open" ||
		order.ContactName != "Acme Corp" || order.TotalCents != 10000 || len(order.Lines) != 1 {
		t.Fatalf("created order = %+v", order)
	}
	doJSON(http.MethodGet, base+"/sales-orders?search=SO-100", "", token, http.StatusOK)
	doJSON(http.MethodPut, base+"/sales-orders/"+strconv.FormatInt(order.ID, 10),
		`{"contact_id":9705,"order_no":"SO-100","order_date":"2026-05-04","memo":"Revised",`+
			`"lines":[{"account_id":9703,"description":"Consulting","quantity":"2","unit_price_cents":5000}]}`,
		token, http.StatusOK)
	// The edit rewrites the lines, so reload the order before fulfilling it.
	latest := doJSON(http.MethodGet, base+"/sales-orders/"+strconv.FormatInt(order.ID, 10), "", token, http.StatusOK)
	if err := json.Unmarshal(latest.Body.Bytes(), &order); err != nil {
		t.Fatal(err)
	}
	fulfilled := doJSON(http.MethodPost, base+"/sales-orders/"+strconv.FormatInt(order.ID, 10)+"/fulfill",
		`{"lines":[{"line_id":`+strconv.FormatInt(order.Lines[0].ID, 10)+`,"quantity":"1"}]}`,
		token, http.StatusOK)
	if !strings.Contains(fulfilled.Body.String(), `"status":"partial"`) ||
		!strings.Contains(fulfilled.Body.String(), `"invoice_no":"INV-000001"`) {
		t.Fatalf("fulfilled order = %s", fulfilled.Body)
	}
	createdInvoices := observedRouteAudits(t, app, company.Id, "invoice.created")
	if len(createdInvoices) != 1 || createdInvoices[0].payload(t).Attributes["total_cents"] != float64(5000) ||
		createdInvoices[0].payload(t).Attributes["sales_order_id"] == nil {
		t.Fatalf("fulfilment invoice observer = %+v", createdInvoices)
	}
	cancelled := doJSON(http.MethodPost, base+"/sales-orders/"+strconv.FormatInt(order.ID, 10)+"/cancel", "", token, http.StatusOK)
	if !strings.Contains(cancelled.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancelled order = %s", cancelled.Body)
	}
	orderChanges := observedRouteAudits(t, app, company.Id, "sales_order.updated")
	if len(orderChanges) != 2 {
		t.Fatalf("sales-order updates = %d, want 2", len(orderChanges))
	}
	if diff := orderChanges[1].payload(t).Changes["status"]; diff.From != "open" || diff.To != "cancelled" {
		t.Fatalf("cancelled sales-order changes = %+v", diff)
	}
}
