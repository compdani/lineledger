package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/mcp"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type reportTest struct {
	app     core.App
	handler http.Handler
	company *core.Record
	member  *core.Record
	token   string
}

func newReportTest(t *testing.T) reportTest {
	t.Helper()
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
	app.Settings().Meta.AppURL = "https://books.test"
	web.RegisterReportingRoutes(router, policy)
	mcp.RegisterRoutes(router, policy)
	web.RegisterInventoryRoutes(router, policy, ledger.NewService(app, policy))
	web.RegisterContactRoutes(router, policy, ledger.NewService(app, policy))
	handler, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Report fixture", "slug": "report-fixture", "active": true, "address_country": "US",
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
		"features_employees": true, "features_inventory": true, "features_fixed_assets": true,
		"features_estimates": true, "features_sales_orders": true, "features_purchase_orders": true,
		"features_recurring_invoices": true, "features_recurring_bills": true,
		"features_classes": true, "features_locations": true, "features_budgets": true,
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Report Owner", "email": "report-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env := reportTest{app: app, handler: handler, company: company, member: member, token: token}
	t.Cleanup(func() { env.checkMCPNeighbour(t) })
	return env
}

func (env reportTest) get(t *testing.T, path string, want int) []byte {
	t.Helper()
	return env.getCompany(t, "/reports"+path, want)
}

func (env reportTest) getCompany(t *testing.T, path string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/companies/report-fixture"+path, nil)
	if env.token != "" {
		req.Header.Set("Authorization", "Bearer "+env.token)
	}
	res := httptest.NewRecorder()
	env.handler.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s: got %d want %d: %s", path, res.Code, want, res.Body)
	}
	if want == http.StatusOK && env.token != "" {
		// Another company's books in the same database must not change any answer.
		addNeighbour(t, env.app, env.company)
		again := httptest.NewRecorder()
		env.handler.ServeHTTP(again, req)
		if again.Code != want || !sameJSON(res.Body.Bytes(), again.Body.Bytes()) {
			t.Errorf("%s changed when another company was added\nbefore %.900s\nafter  %.900s", path, res.Body, again.Body)
		}
	}
	return res.Body.Bytes()
}

func readReportOracle(t *testing.T, name string, target any) {
	t.Helper()
	content, err := os.ReadFile("../../../migration/oracles/golden/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, target); err != nil {
		t.Fatal(err)
	}
}

func replayReportJournal(t *testing.T, env reportTest) map[string]int64 {
	t.Helper()
	var fixture struct {
		Evidence struct {
			Accounts []struct {
				Code    string `json:"code"`
				Name    string `json:"name"`
				Type    string `json:"type"`
				Subtype string `json:"subtype"`
				Normal  string `json:"normal_balance"`
				Active  bool   `json:"is_active"`
			} `json:"accounts"`
			Contacts []struct {
				Name     string `json:"display_name"`
				Customer bool   `json:"is_customer"`
				Vendor   bool   `json:"is_vendor"`
				Employee bool   `json:"is_employee"`
				Active   bool   `json:"is_active"`
			} `json:"contacts"`
			Journal struct {
				Entries []struct {
					Date   string `json:"entry_date"`
					Number string `json:"entry_no"`
					Memo   string `json:"memo"`
					Source string `json:"source_type"`
					Posted bool   `json:"is_posted"`
					Lines  []struct {
						Code    string `json:"account_code"`
						Contact string `json:"contact"`
						Memo    string `json:"memo"`
						Debit   int64  `json:"debit_cents"`
						Credit  int64  `json:"credit_cents"`
						Order   int    `json:"line_order"`
					} `json:"lines"`
				} `json:"entries"`
			} `json:"journal"`
		} `json:"evidence"`
	}
	readReportOracle(t, "representative-ledger", &fixture)
	accounts, accountIDs, contacts := make(map[string]string), make(map[string]int64), make(map[string]string)
	for i, account := range fixture.Evidence.Accounts {
		subtype := account.Subtype
		if subtype == "owners_equity" {
			subtype = "owner_equity"
		}
		id := int64(i + 1)
		record := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
			"company": env.company.Id, "public_id": id, "code": account.Code, "name": account.Name,
			"type": account.Type, "subtype": subtype, "normal_balance": account.Normal, "is_active": account.Active,
		})
		accounts[account.Code], accountIDs[account.Code] = record.Id, id
	}
	for i, contact := range fixture.Evidence.Contacts {
		record := saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "display_name": contact.Name, "is_active": contact.Active,
			"is_customer": contact.Customer, "is_vendor": contact.Vendor, "is_employee": contact.Employee,
			"company_name": contact.Name + " Co.", "phone": "555-0100",
			"email": strings.ReplaceAll(strings.ToLower(contact.Name), " ", "-") + "@example.test",
		})
		contacts[contact.Name] = record.Id
	}
	insert := func(publicID int, number, date, memo, source string, posted bool) *core.Record {
		return saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
			"company": env.company.Id, "public_id": publicID, "entry_no": number, "entry_date": date,
			"memo": memo, "source_kind": source, "is_posted": posted, "revision": 1,
		})
	}
	sourceKinds := map[string]string{
		"Invoice": "invoice", "Bill": "bill", "CustomerReceipt": "customer_receipt", "BillPayment": "bill_payment",
	}
	lineID := 0
	for i, entry := range fixture.Evidence.Journal.Entries {
		parts := strings.Split(entry.Source, "\\")
		record := insert(i+1, entry.Number, entry.Date, entry.Memo, sourceKinds[parts[len(parts)-1]], entry.Posted)
		for _, line := range entry.Lines {
			lineID++
			saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
				"company": env.company.Id, "public_id": lineID, "journal_entry": record.Id, "account": accounts[line.Code],
				"contact": contacts[line.Contact], "line_order": line.Order, "entry_date": entry.Date,
				"debit_cents": line.Debit, "credit_cents": line.Credit, "memo": line.Memo, "is_posted": entry.Posted,
			})
		}
	}
	draft := insert(500, "DRAFT", "2025-02-01", "Draft should be invisible", "", false)
	saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
		"company": env.company.Id, "public_id": 500, "journal_entry": draft.Id, "account": accounts["4000"],
		"entry_date": "2025-02-01", "credit_cents": 98765, "is_posted": false,
	})
	return accountIDs
}

func TestStaffReportCatalogAccess(t *testing.T) {
	env := newReportTest(t)
	anonymous := env
	anonymous.token = ""
	anonymous.get(t, "", http.StatusUnauthorized)
	body := env.get(t, "", http.StatusOK)
	if !strings.Contains(string(body), "reports.audit-log") || !strings.Contains(string(body), "reports.form-1099") {
		t.Fatalf("unexpected owner catalog: %s", body)
	}
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	body = env.get(t, "", http.StatusOK)
	if strings.Contains(string(body), "reports.audit-log") || !strings.Contains(string(body), "reports.form-1099") {
		t.Fatalf("unexpected US staff catalog: %s", body)
	}
	env.member.Set("active", false)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.get(t, "", http.StatusNotFound)
}

func TestStaffJournalReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	accountIDs := replayReportJournal(t, env)
	var expected struct {
		Evidence struct {
			Period       reporting.Period `json:"range"`
			AccountCode  string           `json:"account_code"`
			General      map[string]any   `json:"general_ledger"`
			Single       map[string]any   `json:"single_account"`
			Transactions []map[string]any `json:"transactions"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &expected)
	golden := expected.Evidence
	query := url.Values{"start": {golden.Period.Start}, "end": {golden.Period.End}}
	fetch := func(path string) reporting.Result {
		t.Helper()
		var got reporting.Result
		content := env.get(t, path+"?"+query.Encode(), http.StatusOK)
		if err := json.Unmarshal(content, &got); err != nil {
			t.Fatal(err)
		}
		if got.Tables[0].Rows[0].Drills["entry_no"].Path == "" {
			t.Fatalf("missing journal entry drill: %s", content)
		}
		return got
	}

	general := fetch("/general-ledger").Tables
	entries := make([]map[string]any, 0, len(general[0].Rows))
	for _, entry := range general[0].Rows {
		lines := make([]any, 0)
		for _, line := range general[1].Rows {
			if line.Values["entry_no"] != entry.Values["entry_no"] {
				continue
			}
			delete(line.Values, "entry_no")
			lines = append(lines, line.Values)
		}
		entry.Values["lines"] = lines
		entries = append(entries, entry.Values)
	}
	general[0].Totals["entries"] = entries
	assertReportOracle(t, "all accounts", golden.General, general[0].Totals)

	query.Set("account", strconv.FormatInt(accountIDs[golden.AccountCode], 10))
	single := fetch("/general-ledger").Tables[0]
	single.Totals["lines"] = reportRowValues(single.Rows)
	delete(single.Totals, "line_count")
	assertReportOracle(t, "single account", golden.Single, single.Totals)

	query.Del("account")
	query.Set("group", "month")
	txs := fetch("/transactions").Tables[0]
	assertReportOracle(t, "transactions", golden.Transactions, reportRowValues(txs.Rows))
	env.get(t, fmt.Sprintf("/general-ledger?start=%s&end=2025-99-01", golden.Period.Start), http.StatusBadRequest)
}

func reportRowValues(rows []reporting.Row) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.Values)
	}
	return result
}

func assertReportOracle(t *testing.T, label string, want, got any) {
	t.Helper()
	normalize := func(value any) any {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var normalized any
		if err := json.Unmarshal(data, &normalized); err != nil {
			t.Fatal(err)
		}
		return normalized
	}
	if !reflect.DeepEqual(normalize(want), normalize(got)) {
		t.Fatalf("%s differs from Laravel:\nwant %+v\n got %+v", label, want, got)
	}
}

func replayReportDocuments(t *testing.T, env reportTest, repName, repInvoice string) int64 {
	t.Helper()
	type line struct {
		Account  string `json:"account_code"`
		Memo     string `json:"description"`
		Quantity string `json:"quantity"`
		Price    int64  `json:"unit_price_cents"`
		Subtotal int64  `json:"line_subtotal_cents"`
		Tax      int64  `json:"line_tax_cents"`
		Total    int64  `json:"line_total_cents"`
	}
	type document struct {
		InvoiceNo   string `json:"invoice_no"`
		BillNo      string `json:"bill_no"`
		InvoiceDate string `json:"invoice_date"`
		BillDate    string `json:"bill_date"`
		DueDate     string `json:"due_date"`
		Contact     string `json:"contact"`
		Status      string `json:"status"`
		Subtotal    int64  `json:"subtotal_cents"`
		Tax         int64  `json:"tax_cents"`
		Total       int64  `json:"total_cents"`
		Paid        int64  `json:"amount_paid_cents"`
		Lines       []line `json:"lines"`
	}
	type payment struct {
		ReceiptNo   string `json:"receipt_no"`
		PaymentNo   string `json:"payment_no"`
		ReceiptDate string `json:"receipt_date"`
		PaymentDate string `json:"payment_date"`
		BankIn      string `json:"deposit_to_account"`
		BankOut     string `json:"paid_from_account"`
		Contact     string `json:"contact"`
		Status      string `json:"status"`
		Amount      int64  `json:"amount_cents"`
	}
	type application struct {
		ReceiptNo string `json:"receipt_no"`
		PaymentNo string `json:"payment_no"`
		InvoiceNo string `json:"invoice_no"`
		BillNo    string `json:"bill_no"`
		Amount    int64  `json:"amount_cents"`
	}
	var fixture struct {
		Evidence struct {
			Documents struct {
				Invoices []document `json:"invoices"`
				Bills    []document `json:"bills"`
				Receipts []payment  `json:"customer_receipts"`
				Payments []payment  `json:"bill_payments"`
			} `json:"documents"`
			Applications struct {
				Receipts []application `json:"receipt_applications"`
				Payments []application `json:"bill_payment_applications"`
			} `json:"applications"`
		} `json:"evidence"`
	}
	readReportOracle(t, "representative-ledger", &fixture)
	load := func(collection, field string) map[string]*core.Record {
		t.Helper()
		all, err := env.app.FindRecordsByFilter(collection, "company = {:company}", "", 0, 0, map[string]any{"company": env.company.Id})
		if err != nil {
			t.Fatal(err)
		}
		result := make(map[string]*core.Record)
		for _, rec := range all {
			result[rec.GetString(field)] = rec
		}
		return result
	}
	contacts := load(ledger.CollectionContacts, "display_name")
	accounts := load(ledger.CollectionAccounts, "code")
	journals := load(ledger.CollectionJournalEntries, "memo")
	rep := contacts[repName]
	documents := fixture.Evidence.Documents
	docIDs := make(map[string]string)
	for _, resource := range []struct {
		table, foreignKey, date, number, sourceLabel string
		documents                                    []document
	}{
		{"invoices", "invoice", "invoice_date", "invoice_no", "Invoice", documents.Invoices},
		{"bills", "bill", "bill_date", "bill_no", "Bill", documents.Bills},
	} {
		lineID := 0
		insert := func(id int, doc document, deleted bool) {
			number, date := doc.InvoiceNo, doc.InvoiceDate
			if resource.table == "bills" {
				number, date = doc.BillNo, doc.BillDate
			}
			fields := map[string]any{
				"company": env.company.Id, "public_id": id, "contact": contacts[doc.Contact].Id,
				resource.date: date, resource.number: number, "due_date": doc.DueDate, "bill_type": "vendor",
				"status": doc.Status, "subtotal_cents": doc.Subtotal, "tax_cents": doc.Tax, "total_cents": doc.Total,
				"amount_paid_cents": doc.Paid,
			}
			if journal := journals[resource.sourceLabel+" "+number+" — "+doc.Contact]; journal != nil {
				fields["journal_entry"] = journal.Id
			}
			if number == repInvoice {
				fields["sales_rep"] = rep.Id
			}
			if deleted {
				fields["deleted_at"] = time.Now().UTC()
			}
			parent := saveJournalRouteRecord(t, env.app, resource.table, fields)
			docIDs[number] = parent.Id
			for i, line := range doc.Lines {
				lineID++
				saveJournalRouteRecord(t, env.app, resource.foreignKey+"_lines", map[string]any{
					"company": env.company.Id, "public_id": lineID, resource.foreignKey: parent.Id, "account": accounts[line.Account].Id,
					"description": line.Memo, "quantity": line.Quantity, "unit_price_cents": line.Price, "line_order": i,
					"line_subtotal_cents": line.Subtotal, "line_tax_cents": line.Tax, "line_total_cents": line.Total,
				})
			}
		}
		for i, doc := range resource.documents {
			insert(i+1, doc, false)
		}
		draft := resource.documents[0]
		draft.InvoiceNo, draft.BillNo, draft.InvoiceDate, draft.BillDate = "DRAFT", "DRAFT", "2025-02-01", "2025-02-01"
		draft.Status = "draft"
		insert(500, draft, true)
	}
	for _, resource := range []struct {
		table, foreignKey, date, number, bank, application, doc string
		payments                                                []payment
		applications                                            []application
	}{
		{"customer_receipts", "customer_receipt", "receipt_date", "receipt_no", "deposit_to_account", "receipt_applications", "invoice", documents.Receipts, fixture.Evidence.Applications.Receipts},
		{"bill_payments", "bill_payment", "payment_date", "payment_no", "paid_from_account", "bill_payment_applications", "bill", documents.Payments, fixture.Evidence.Applications.Payments},
	} {
		paymentIDs := make(map[string]string)
		for i, payment := range resource.payments {
			number, date, bank := payment.ReceiptNo, payment.ReceiptDate, payment.BankIn
			if resource.doc == "bill" {
				number, date, bank = payment.PaymentNo, payment.PaymentDate, payment.BankOut
			}
			rec := saveJournalRouteRecord(t, env.app, resource.table, map[string]any{
				"company": env.company.Id, "public_id": i + 1, "contact": contacts[payment.Contact].Id,
				resource.number: number, resource.date: date, resource.bank: accounts[bank].Id,
				"payment_type": "vendor", "status": payment.Status, "amount_cents": payment.Amount,
			})
			paymentIDs[number] = rec.Id
		}
		for i, application := range resource.applications {
			payment, document := application.ReceiptNo, application.InvoiceNo
			if resource.doc == "bill" {
				payment, document = application.PaymentNo, application.BillNo
			}
			saveJournalRouteRecord(t, env.app, resource.application, map[string]any{
				"company": env.company.Id, "public_id": i + 1, "amount_cents": application.Amount,
				resource.foreignKey: paymentIDs[payment], resource.doc: docIDs[document],
			})
		}
	}
	return rep.GetInt64("public_id")
}

func TestStaffSalesAndPurchasesReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	var snapshot struct {
		Evidence map[string]json.RawMessage `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	evidence := snapshot.Evidence
	var period reporting.Period
	var fixture struct {
		Name    string `json:"name"`
		Invoice string `json:"invoice"`
	}
	if err := json.Unmarshal(evidence["range"], &period); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(evidence["sales_rep_fixture"], &fixture); err != nil {
		t.Fatal(err)
	}
	rep := replayReportDocuments(t, env, fixture.Name, fixture.Invoice)
	query := url.Values{"start": {period.Start}, "end": {period.End}}
	for _, report := range []struct {
		path, oracle, localID string
	}{
		{"/sales-by-customer", "sales_by_customer", "key"},
		{"/sales-by-item", "sales_by_item", "key"},
		{"/sales-by-rep", "sales_by_rep", "key"},
		{"/sales-by-customer-detail", "sales_by_customer_detail", "contact_id"},
		{"/sales-by-rep/" + strconv.FormatInt(rep, 10), "sales_by_rep_detail", ""},
		{"/purchases-by-vendor", "purchases_by_vendor", "key"},
		{"/purchases-by-item", "purchases_by_item", "key"},
	} {
		t.Run(report.oracle, func(t *testing.T) {
			var want []map[string]any
			if err := json.Unmarshal(evidence[report.oracle], &want); err != nil {
				t.Fatal(err)
			}
			var result reporting.Result
			if err := json.Unmarshal(env.get(t, report.path+"?"+query.Encode(), http.StatusOK), &result); err != nil {
				t.Fatal(err)
			}
			rows := reportRowValues(result.Tables[0].Rows)
			for _, row := range rows {
				delete(row, report.localID)
			}
			assertReportOracle(t, report.oracle, want, rows)
		})
	}
}

func TestStaffFinancialReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	replayReportDocuments(t, env, "Customer 1", "")
	var snapshot struct {
		Evidence map[string]json.RawMessage `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	evidence := snapshot.Evidence
	var period reporting.Period
	if err := json.Unmarshal(evidence["range"], &period); err != nil {
		t.Fatal(err)
	}
	query := url.Values{"start": {period.Start}, "end": {period.End}, "compare": {"prior_year"}}
	for _, report := range []struct {
		path, oracle, basis string
	}{
		{"/income-statement", "income_accrual", "accrual"},
		{"/income-statement", "income_cash", "cash"},
		{"/cash-flow", "cash_flow", ""},
	} {
		t.Run(report.oracle, func(t *testing.T) {
			query.Set("basis", report.basis)
			var result reporting.Result
			if err := json.Unmarshal(env.get(t, report.path+"?"+query.Encode(), http.StatusOK), &result); err != nil {
				t.Fatal(err)
			}
			got := make(map[string]any)
			for _, table := range result.Tables {
				if table.Key == "summary" {
					for _, row := range table.Rows {
						metric := row.Values["metric"].(string)
						got[metric], got["prior_"+metric] = row.Values["current"], row.Values["prior"]
					}
					for key, value := range table.Totals {
						got[key] = value
					}
					continue
				}
				for _, row := range table.Rows {
					delete(row.Values, "change")
				}
				got[table.Key] = reportRowValues(table.Rows)
			}
			var want map[string]any
			if err := json.Unmarshal(evidence[report.oracle], &want); err != nil {
				t.Fatal(err)
			}
			assertReportOracle(t, report.oracle, want, got)
		})
	}
	t.Run("cash_on_hand", func(t *testing.T) {
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, "/cash-on-hand?as_of="+period.End, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		var want []map[string]any
		if err := json.Unmarshal(evidence["cash_on_hand"], &want); err != nil {
			t.Fatal(err)
		}
		assertReportOracle(t, "cash_on_hand", want, reportRowValues(result.Tables[0].Rows))
	})
	t.Run("profit_insights", func(t *testing.T) {
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, "/profit-insights?"+query.Encode(), http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{"prior_start": result.Parameters.Prior.Start, "prior_end": result.Parameters.Prior.End}
		for _, table := range result.Tables {
			if table.Key == "summary" {
				for _, row := range table.Rows {
					key := row.Values["metric"].(string)
					labels := map[string]string{"income": "Income", "expense": "Expense", "profit": "Profit"}
					if row.Values["label"] != labels[key] {
						t.Fatalf("profit insights metric %q label = %v", key, row.Values["label"])
					}
					delete(row.Values, "label")
					delete(row.Values, "metric")
					got[key] = row.Values
				}
			} else {
				got[table.Key] = reportRowValues(table.Rows)
			}
		}
		var expected any
		if err := json.Unmarshal(evidence["profit_insights"], &expected); err != nil {
			t.Fatal(err)
		}
		assertReportOracle(t, "profit insights", expected, got)
	})
	t.Run("cash_forecast", func(t *testing.T) {
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, "/cash-flow-forecast?as_of=2025-02-01&floor=12000", http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		var want map[string]any
		if err := json.Unmarshal(evidence["cash_forecast"], &want); err != nil {
			t.Fatal(err)
		}
		for key := range result.Tables[0].Totals {
			assertReportOracle(t, key, want[key], result.Tables[0].Totals[key])
		}
		expectedPeriods := want["periods"].([]any)
		if len(result.Tables[0].Rows) != len(expectedPeriods) {
			t.Fatalf("got %d forecast periods, want %d", len(result.Tables[0].Rows), len(expectedPeriods))
		}
		expectedItems := make([]map[string]any, 0)
		for i, row := range result.Tables[0].Rows {
			period := expectedPeriods[i].(map[string]any)
			for _, direction := range []string{"items_in", "items_out"} {
				for _, entry := range period[direction].([]any) {
					item := entry.(map[string]any)
					item["period"], item["inflow"] = float64(i), direction == "items_in"
					expectedItems = append(expectedItems, item)
				}
			}
			delete(period, "items_in")
			delete(period, "items_out")
			assertReportOracle(t, "forecast period", period, row.Values)
		}
		assertReportOracle(t, "forecast items", expectedItems, reportRowValues(result.Tables[1].Rows))
		assertReportOracle(t, "doubtful receivables", want["doubtful_receivables"], reportRowValues(result.Tables[2].Rows))
		assertReportOracle(t, "cash position", want["cash_position"], result.Tables[3].Rows[0].Values)
	})
	t.Run("nonprofit_statements", func(t *testing.T) {
		env.get(t, "/statement-of-operations?"+query.Encode(), http.StatusForbidden)
		env.company.Set("organization_type", "non_profit")
		if err := env.app.Save(env.company); err != nil {
			t.Fatal(err)
		}
		var nonprofit struct {
			Operations map[string]any    `json:"operations"`
			Position   map[string]any    `json:"position"`
			Labels     map[string]string `json:"labels"`
		}
		if err := json.Unmarshal(evidence["nonprofit_statements"], &nonprofit); err != nil {
			t.Fatal(err)
		}
		query.Del("basis")
		var operations, position reporting.Result
		if err := json.Unmarshal(env.get(t, "/statement-of-operations?"+query.Encode(), http.StatusOK), &operations); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(env.get(t, "/statement-of-financial-position?as_of="+period.End, http.StatusOK), &position); err != nil {
			t.Fatal(err)
		}
		if operations.Tables[0].Label != "Revenue" {
			t.Errorf("statement of operations reads %q, want Revenue", operations.Tables[0].Label)
		}
		actualOperations := map[string]any{}
		labels := map[string]string{}
		for _, table := range operations.Tables {
			if table.Key == "summary" {
				for _, row := range table.Rows {
					metric := row.Values["metric"].(string)
					actualOperations[metric], actualOperations["prior_"+metric] = row.Values["current"], row.Values["prior"]
					if metric == "net_income" {
						labels[metric] = row.Values["label"].(string)
					}
					if metric == "gross_profit" && row.Values["label"] != "Gross Profit" {
						t.Errorf("statement of operations reads %q, want Gross Profit", row.Values["label"])
					}
				}
				continue
			}
			rows := reportRowValues(table.Rows)
			for _, row := range rows {
				delete(row, "change")
			}
			actualOperations[table.Key] = rows
		}
		assertReportOracle(t, "statement of operations", nonprofit.Operations, actualOperations)
		actualPosition := map[string]any{}
		for _, table := range position.Tables {
			if table.Key == "summary" {
				for _, row := range table.Rows {
					label := row.Values["metric"].(string)
					switch label {
					case nonprofit.Labels["net_income"]:
						actualPosition["net_income_ytd"] = row.Values["value_cents"]
					default:
						labels["total_le"] = label
						actualPosition["total_le"] = row.Values["value_cents"]
					}
				}
				continue
			}
			if table.Key == "equity" {
				labels["equity"] = table.Label
			}
			rows := reportRowValues(table.Rows)
			for _, row := range rows {
				row["balance"] = row["balance_cents"]
				delete(row, "balance_cents")
			}
			slices.SortFunc(rows, func(a, b map[string]any) int { return strings.Compare(a["code"].(string), b["code"].(string)) })
			actualPosition[table.Key] = rows
			actualPosition["total_"+table.Key] = table.Totals["balance_cents"]
		}
		assertReportOracle(t, "nonprofit presentation", nonprofit.Labels, labels)
		assertReportOracle(t, "statement of financial position", nonprofit.Position, actualPosition)
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, "/statement-of-changes-in-net-assets?start="+period.Start+"&end="+period.End, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		table := result.Tables[0]
		classes := map[string]any{}
		for _, row := range table.Rows {
			key := row.Values["class"].(string)
			delete(row.Values, "class")
			classes[key] = row.Values
		}
		reconciles := table.Totals["reconciles"]
		delete(table.Totals, "reconciles")
		var expected any
		if err := json.Unmarshal(evidence["net_asset_roll_forward"], &expected); err != nil {
			t.Fatal(err)
		}
		assertReportOracle(t, "net asset roll forward", expected, map[string]any{
			"classes": classes, "total": table.Totals, "reconciles": reconciles,
		})
	})
}

func TestStaffAgingAndOpenDocumentsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	replayReportDocuments(t, env, "Customer 1", "")
	var snapshot struct {
		Evidence struct {
			Period reporting.Period `json:"range"`
			Open   map[string]any   `json:"open_documents"`
			Aging  map[string]struct {
				Summary any `json:"summary"`
				Detail  any `json:"detail"`
			} `json:"aging"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	filter := "?as_of=" + snapshot.Evidence.Period.End
	fetch := func(t *testing.T, path string) []reporting.Table {
		t.Helper()
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		for _, table := range result.Tables {
			for _, row := range table.Rows {
				delete(row.Values, "contact_id")
				delete(row.Values, "id")
				delete(row.Values, "doc_id")
			}
		}
		return result.Tables
	}
	for key, oracle := range snapshot.Evidence.Open {
		t.Run(key, func(t *testing.T) {
			table := fetch(t, "/"+key+filter)[0]
			assertReportOracle(t, key, oracle, map[string]any{"rows": reportRowValues(table.Rows), "totals": table.Totals})
		})
	}
	for kind, oracle := range snapshot.Evidence.Aging {
		t.Run(kind, func(t *testing.T) {
			path := "/" + kind + "-aging" + filter + "&open_only=0"
			summary := fetch(t, path)[0]
			assertReportOracle(t, "aging summary", oracle.Summary, map[string]any{"rows": reportRowValues(summary.Rows), "totals": summary.Totals})

			detail := fetch(t, path+"&view=detail")
			adjustments := detail[len(detail)-1]
			buckets := make(map[string]any)
			for _, table := range detail[:len(detail)-1] {
				buckets[table.Key] = map[string]any{"label": table.Label, "rows": reportRowValues(table.Rows), "subtotal": table.Totals["subtotal"]}
			}
			assertReportOracle(t, "aging detail", oracle.Detail, map[string]any{
				"buckets": buckets, "adjustments": reportRowValues(adjustments.Rows),
				"adjustments_total": adjustments.Totals["subtotal"], "grand_total": adjustments.Totals["grand_total"],
			})
		})
	}
}

func TestStaffInventoryReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	var snapshot struct {
		Evidence struct {
			Period    reporting.Period `json:"range"`
			Inventory struct {
				Stock     any `json:"stock"`
				Valuation any `json:"valuation"`
				Movements any `json:"movements"`
			} `json:"inventory_reports"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	date := snapshot.Evidence.Period.End
	item := saveJournalRouteRecord(t, env.app, ledger.CollectionItems, map[string]any{
		"company": env.company.Id, "public_id": 1, "name": "Oracle Widget", "sku": "WIDGET",
		"type": "inventory", "track_inventory": true, "is_active": true,
		"qty_on_hand": "6", "reorder_point": "10", "avg_cost_cents": 267,
	})
	for i, values := range [][2]int{{4, 250}, {2, 300}} {
		qty, cost := values[0], values[1]
		layer := saveJournalRouteRecord(t, env.app, ledger.CollectionStockLayers, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "item": item.Id, "layer_date": date,
			"source_kind": "stock_adjustment", "source_id": "fixture", "qty_initial": strconv.Itoa(qty),
			"qty_remaining": strconv.Itoa(qty), "unit_cost_cents": cost, "sequence_order": i + 1,
		})
		saveJournalRouteRecord(t, env.app, ledger.CollectionStockMovements, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "item": item.Id, "stock_layer": layer.Id, "movement_date": date,
			"movement_type": "adjustment", "source_kind": "stock_adjustment", "source_id": "fixture",
			"qty_change": strconv.Itoa(qty), "unit_cost_cents": cost, "value_cents": qty * cost, "sequence_order": i + 1,
		})
	}

	var stock reporting.Result
	if err := json.Unmarshal(env.get(t, "/inventory-stock-status", http.StatusOK), &stock); err != nil {
		t.Fatal(err)
	}
	for _, row := range stock.Tables[0].Rows {
		delete(row.Values, "item_id")
	}
	assertReportOracle(t, "stock", snapshot.Evidence.Inventory.Stock, reportRowValues(stock.Tables[0].Rows))

	var valuation ledger.InventoryValuationReport
	if err := json.Unmarshal(env.get(t, "/inventory-valuation?as_of="+date, http.StatusOK), &valuation); err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]any, 0, len(valuation.Items))
	for _, item := range valuation.Items {
		qty, err := strconv.ParseFloat(item.QtyOnHand, 64)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, map[string]any{"name": item.Name, "sku": item.SKU, "qty": qty,
			"avg_cost_cents": item.AvgCostCents, "value_cents": item.TotalValueCents})
	}
	assertReportOracle(t, "valuation", snapshot.Evidence.Inventory.Valuation,
		map[string]any{"rows": rows, "total_value_cents": valuation.TotalValuationCents})

	var history struct {
		Movements []ledger.StockMovementView `json:"items"`
	}
	if err := json.Unmarshal(env.getCompany(t, "/inventory/items/1/stock-history?through="+date, http.StatusOK), &history); err != nil {
		t.Fatal(err)
	}
	movements := make([]map[string]any, 0, len(history.Movements))
	for _, movement := range history.Movements {
		movements = append(movements, map[string]any{"movement_date": movement.Date, "qty_change": movement.Quantity,
			"unit_cost_cents": movement.UnitCost, "value_cents": movement.Value})
	}
	assertReportOracle(t, "movements", snapshot.Evidence.Inventory.Movements, movements)
	var itemHistory reporting.Result
	if err := json.Unmarshal(env.getCompany(t, "/inventory/items/1?through="+date, http.StatusOK), &itemHistory); err != nil {
		t.Fatal(err)
	}
	tabularMovements := make([]map[string]any, 0, len(movements))
	for _, row := range itemHistory.Tables[0].Rows {
		tabularMovements = append(tabularMovements, map[string]any{
			"movement_date": row.Values["date"], "qty_change": row.Values["qty"],
			"unit_cost_cents": row.Values["unit_cost"], "value_cents": row.Values["value"],
		})
	}
	assertReportOracle(t, "item history", snapshot.Evidence.Inventory.Movements, tabularMovements)
}

func TestStaffBudgetReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	accounts := replayReportJournal(t, env)
	var snapshot struct {
		Evidence struct {
			Period reporting.Period `json:"range"`
			Budget struct {
				Lines   map[string]map[string]int64 `json:"lines"`
				Outputs map[string]any              `json:"outputs"`
			} `json:"budgets"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	lines := make([]map[string]any, 0, 2)
	for _, code := range []string{"4000", "6000"} {
		months := make([]int64, 12)
		for i := range months {
			months[i] = snapshot.Evidence.Budget.Lines[code][fmt.Sprintf("month_%d_cents", i+1)]
		}
		lines = append(lines, map[string]any{"account": accounts[code], "months": months})
	}
	const budgetPath = "/companies/report-fixture/budgets"
	var budget struct{ ID int64 }
	env.request(t, http.MethodPost, budgetPath, map[string]any{"name": "Oracle 2025", "fiscal_year": 2025, "lines": lines}, http.StatusCreated, &budget)
	itemPath := fmt.Sprintf("%s/%d", budgetPath, budget.ID)
	env.request(t, http.MethodGet, itemPath, nil, http.StatusOK, nil)
	for _, name := range []string{"budget-vs-actual", "budget-overview", "budget-vs-actual-by-month"} {
		t.Run(name, func(t *testing.T) {
			var result reporting.Result
			p := snapshot.Evidence.Period
			if err := json.Unmarshal(env.get(t, "/"+name+"?start="+p.Start+"&end="+p.End, http.StatusOK), &result); err != nil {
				t.Fatal(err)
			}
			want := snapshot.Evidence.Budget.Outputs[name]
			if name == "budget-overview" {
				table := result.Tables[0]
				rows := reportRowValues(table.Rows)
				for _, row := range rows {
					row["months"] = extractBudgetMonths(row)
				}
				assertReportOracle(t, name, want, map[string]any{"rows": rows, "column_totals": extractBudgetMonths(table.Totals),
					"grand_total": table.Totals["total"]})
				return
			}
			groups := map[string]any{}
			got := map[string]any{}
			for _, table := range result.Tables {
				if table.Key == "summary" {
					got["has_budget"] = table.Totals["has_budget"]
					for _, row := range table.Rows {
						key := row.Values["metric"].(string)
						delete(row.Values, "metric")
						got[key] = row.Values
					}
					continue
				}
				rows := reportRowValues(table.Rows)
				group := map[string]any{"rows": rows, "label": table.Label}
				if name == "budget-vs-actual" {
					group["actual"], group["budget"] = table.Totals["actual"], table.Totals["budget"]
				} else {
					for _, row := range rows {
						row["cells"] = extractBudgetMonths(row)
					}
				}
				groups[table.Key] = group
			}
			if name == "budget-vs-actual" {
				got["groups"] = groups
				assertReportOracle(t, name, want, got)
			} else {
				assertReportOracle(t, name, want, groups)
			}
		})
	}
	env.request(t, http.MethodDelete, itemPath, nil, http.StatusNoContent, nil)
	env.request(t, http.MethodGet, itemPath, nil, http.StatusNotFound, nil)
	if body := env.get(t, "/budget-vs-actual", http.StatusOK); !strings.Contains(string(body), `"has_budget":false`) {
		t.Fatalf("deleted budget included: %s", body)
	}
}

func extractBudgetMonths(row map[string]any) map[string]any {
	months := make(map[string]any, 12)
	for i := 1; i <= 12; i++ {
		index := strconv.Itoa(i)
		key := "month_" + index
		months[index] = row[key]
		delete(row, key)
	}
	return months
}

func TestStaffPayrollRegister(t *testing.T) {
	env := newReportTest(t)
	var snapshot struct {
		Evidence struct {
			Register any `json:"payroll_register"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	employee := saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
		"company": env.company.Id, "public_id": 1, "display_name": "Oracle Employee", "is_active": true, "is_employee": true,
	})
	for i, status := range []string{"posted", "paid", "draft"} {
		run := saveJournalRouteRecord(t, env.app, ledger.CollectionPayRuns, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "pay_run_no": fmt.Sprintf("ORACLE-%d", i+1), "status": status,
			"period_start": "2025-06-01", "period_end": "2025-06-14", "pay_frequency": "biweekly",
			"pay_date": fmt.Sprintf("2025-06-%d", 20+i),
		})
		saveJournalRouteRecord(t, env.app, ledger.CollectionPayRunItems, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "pay_run": run.Id, "contact": employee.Id,
			"gross_cents": 123456, "net_pay_cents": 123333,
			"employee_deductions_cents": 123,
			"recurring_deductions":      []ledger.PayrollRecurringAmount{{Code: "union", Name: "Union", AmountCents: 123}},
		})
	}
	path := "/payroll/reports/register?from=2025-01-01&to=2025-12-31"
	var result reporting.Result
	if err := json.Unmarshal(env.getCompany(t, path, http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	table := result.Tables[0]
	assertReportOracle(t, "payroll register", snapshot.Evidence.Register, map[string]any{
		"rows": reportRowValues(table.Rows), "totals": table.Totals,
	})

	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.getCompany(t, path, http.StatusForbidden)
}

func TestStaffSalesTaxMatchesLaravel(t *testing.T) {
	env := newReportTest(t)
	var snapshot struct {
		Evidence struct {
			Period   reporting.Period `json:"range"`
			SalesTax struct {
				Summary map[string]any `json:"summary"`
				Drill   any            `json:"drill"`
			} `json:"sales_tax"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	fixture := snapshot.Evidence
	accountLabel := fixture.SalesTax.Summary["payable_account"].(string)
	code, name, _ := strings.Cut(accountLabel, " — ")
	accounts := make([]*core.Record, 0, 4)
	for i, account := range []struct{ code, name, kind, subtype, normal string }{
		{code, name, "liability", "tax_payable", "credit"},
		{"4000", "Sales", "income", "income", "credit"},
		{"6000", "Advertising", "expense", "expense", "debit"},
		{"1000", "Chequing", "asset", "bank", "debit"},
	} {
		accounts = append(accounts, saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "code": account.code, "name": account.name,
			"type": account.kind, "subtype": account.subtype, "normal_balance": account.normal, "is_active": true,
		}))
	}
	saveJournalRouteRecord(t, env.app, ledger.CollectionTaxAgencies, map[string]any{
		"company": env.company.Id, "public_id": 1, "name": "Oracle GST", "liability_account": accounts[0].Id, "is_active": true,
	})
	for i, amount := range []int{1203, -401, -202, 999} {
		posted := i < 3
		entry := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "entry_no": fmt.Sprintf("TAX-%d", i+1),
			"entry_date": fixture.Period.End, "is_posted": posted, "revision": 1,
		})
		for j, leg := range []struct {
			account int
			amount  int
		}{{0, amount}, {i%3 + 1, -amount}} {
			saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
				"company": env.company.Id, "public_id": i*2 + j + 1, "journal_entry": entry.Id,
				"account": accounts[leg.account].Id, "line_order": j, "entry_date": fixture.Period.End,
				"debit_cents": max(0, -leg.amount), "credit_cents": max(0, leg.amount), "is_posted": posted,
			})
		}
	}
	query := url.Values{"start": {fixture.Period.Start}, "end": {fixture.Period.End}, "agency": {"1"}, "bucket": {"collected"}}
	var result reporting.Result
	if err := json.Unmarshal(env.get(t, "/sales-tax?"+query.Encode(), http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	agency := result.Tables[0].Rows[0].Values
	delete(agency, "agency_id")
	assertReportOracle(t, "sales tax summary", fixture.SalesTax.Summary, agency)
	assertReportOracle(t, "sales tax drill", fixture.SalesTax.Drill, reportRowValues(result.Tables[1].Rows))
}

func TestStaffListReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	var snapshot struct {
		Evidence struct {
			Period reporting.Period `json:"range"`
			Lists  map[string]any   `json:"lists"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	for _, report := range []string{"account-list", "customer-contact-list", "vendor-contact-list"} {
		t.Run(report, func(t *testing.T) {
			path := "/" + report
			if report == "account-list" {
				path += "?as_of=" + snapshot.Evidence.Period.End
			}
			var result reporting.Result
			if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
				t.Fatal(err)
			}
			rows := reportRowValues(result.Tables[0].Rows)
			for _, row := range rows {
				delete(row, "id")
			}
			assertReportOracle(t, report, snapshot.Evidence.Lists[report], rows)
		})
	}
}

func TestStaffSupportingReportsMatchLaravel(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	var snapshot struct {
		Evidence struct {
			Period     reporting.Period `json:"range"`
			Supporting struct {
				Entries []struct {
					Number string
					Date   string
					Posted bool
					Lines  []struct {
						Account string
						Party   string
						Debit   int64
						Credit  int64
					}
				}
				Statements   map[string]any `json:"contact_statements"`
				Vendors      any            `json:"vendor_activity"`
				Unattributed any            `json:"unattributed_ar"`
			} `json:"supporting_reports"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	contacts := map[string]*core.Record{
		"vendor": saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
			"company": env.company.Id, "public_id": 701, "display_name": "Oracle statement vendor", "is_vendor": true,
		}),
		"customer": saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
			"company": env.company.Id, "public_id": 702, "display_name": "Oracle statement customer", "is_customer": true,
		}),
	}
	fixture := snapshot.Evidence.Supporting
	for i, entry := range fixture.Entries {
		record := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
			"company": env.company.Id, "public_id": 700 + i, "entry_no": entry.Number, "entry_date": entry.Date,
			"memo": entry.Number, "is_posted": entry.Posted, "revision": 1,
		})
		for j, line := range entry.Lines {
			account, err := env.app.FindFirstRecordByData(ledger.CollectionAccounts, "code", line.Account)
			if err != nil {
				t.Fatal(err)
			}
			values := map[string]any{
				"company": env.company.Id, "public_id": 700 + i*10 + j, "journal_entry": record.Id, "account": account.Id,
				"line_order": j, "entry_date": entry.Date, "debit_cents": line.Debit, "credit_cents": line.Credit, "is_posted": entry.Posted,
			}
			if contact := contacts[line.Party]; contact != nil {
				values["contact"] = contact.Id
			}
			saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, values)
		}
	}
	period := snapshot.Evidence.Period
	dates := "start=" + period.Start + "&end=" + period.End
	table := func(path string) reporting.Table {
		t.Helper()
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		return result.Tables[0]
	}
	for kind, id := range map[string]string{"ar": "702", "ap": "701"} {
		result := table("/contact-statement/" + id + "?kind=" + kind + "&" + dates)
		delete(result.Totals, "kind")
		result.Totals["lines"] = reportRowValues(result.Rows)
		assertReportOracle(t, kind+" statement", fixture.Statements[kind], result.Totals)
	}
	activity := table("/vendor-activity?contact=701&" + dates)
	for _, row := range activity.Rows {
		delete(row.Values, "contact_id")
		delete(row.Values, "entry_id")
	}
	assertReportOracle(t, "vendor activity", fixture.Vendors, reportRowValues(activity.Rows))
	ar := table("/unattributed-ar?q=ORACLE-AR")
	for _, row := range ar.Rows {
		delete(row.Values, "id")
	}
	assertReportOracle(t, "unattributed AR", fixture.Unattributed, map[string]any{"lines": reportRowValues(ar.Rows), "net": ar.Totals["net"]})
}
