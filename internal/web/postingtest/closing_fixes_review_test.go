package postingtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// Cancelling a reconciliation deletes its own attachments and no others.
func TestReconciliationCancelKeepsOtherAttachments(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	base := web.APIPrefix + "/companies/juniper-co/bank-reconciliations"
	start := bankRecMultipart(t, env, base, env.ownerTok, `{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":0}`,
		"statement.pdf", []byte("%PDF-1.7\nstatement\n"))
	session := decodeJSON[ledger.BankReconciliationResult](t, start.Body.Bytes())
	other := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Elsewhere", "slug": "elsewhere", "active": true, "currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
	})
	attach := func(company, kind string, id int64) *core.Record {
		file, err := filesystem.NewFileFromBytes([]byte("%PDF-1.7\n"), "keep.pdf")
		if err != nil {
			t.Fatal(err)
		}
		return saveJournalRouteRecord(t, env.app, "attachments", map[string]any{
			"company": company, "attachable_type": kind, "attachable_id": id, "disk": "local", "file": file,
			"path": "keep.pdf", "filename": "keep.pdf", "original_filename": "keep.pdf", "mime_type": "application/pdf", "size_bytes": 9,
		})
	}
	kept := []*core.Record{
		attach(env.company.Id, "bank_reconciliation", session.ID+1), attach(env.company.Id, "bill", session.ID), attach(other.Id, "bank_reconciliation", session.ID),
	}
	env.doJSON(http.MethodPost, fmt.Sprintf("%s/%d/actions/cancel", base, session.ID), "", env.ownerTok, http.StatusOK)
	assertBankRecAttachmentCount(t, env, session.ID, 0)
	for i, record := range kept {
		if _, err := env.app.FindRecordById("attachments", record.Id); err != nil {
			t.Errorf("unrelated attachment %d was deleted: %v", i, err)
		}
	}
}

func TestTrackedStockPageRules(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co")
	_, lists := e.member(e.company, "Lists", "stock-lists@example.test", auth.RoleCustom, []string{"lists"})
	_, stock := e.member(e.company, "Stock", "stock-inv@example.test", auth.RoleCustom, []string{"inventory"})
	for i, row := range []map[string]any{
		{"name": "alpha", "qty_on_hand": "9", "reorder_point": "10"},
		{"name": "Beta", "qty_on_hand": "-2", "reorder_point": ""},
		{"name": "Zeta", "qty_on_hand": "10", "reorder_point": "9"},
		{"name": "Gone", "qty_on_hand": "1", "reorder_point": "5", "deleted_at": "2026-01-01 00:00:00.000Z"},
	} {
		row["company"], row["public_id"], row["type"], row["track_inventory"], row["is_active"] = e.company.Id, 88000+i, "inventory", true, true
		e.record(ledger.CollectionItems, row)
	}
	names := func(query string) string {
		var page struct {
			Items []struct{ Name string }
			Meta  struct {
				PerPage int `json:"per_page"`
			}
		}
		e.json(http.MethodGet, base+"/items?"+query, "", stock, http.StatusOK, &page)
		out := make([]string, len(page.Items))
		for i, item := range page.Items {
			out[i] = item.Name
		}
		return fmt.Sprint(strings.Join(out, ","), " ", page.Meta.PerPage)
	}
	for query, want := range map[string]string{
		"page=1": "alpha,Beta,Zeta 25", "page=1&per_page=1": "alpha,Beta,Zeta 25", "page=1&low=1": "alpha 25", "page=1&q=" + url.QueryEscape(" beta "): "Beta 25",
	} {
		if got := names(query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	// Both pages show costs or stock movements, which Lists alone does not see.
	for _, path := range []string{"/items?page=1", "/items?q=a", "/items?low=1", "/stock-adjustments?page=1", "/stock-adjustments?q=a"} {
		e.do(http.MethodGet, base+path, "", lists, http.StatusForbidden)
		e.do(http.MethodGet, base+path, "", stock, http.StatusOK)
	}
	for i, company := range []*core.Record{e.company, e.other} {
		e.record("stock_adjustments", map[string]any{
			"company": company.Id, "public_id": 88100 + i, "adjustment_no": fmt.Sprintf("ADJ-%d", i), "adjustment_date": "2026-05-01", "reason": "recount", "status": "draft",
		})
	}
	if body := e.do(http.MethodGet, base+"/stock-adjustments?page=1", "", stock, http.StatusOK).Body.String(); !strings.Contains(body, "ADJ-0") || strings.Contains(body, "ADJ-1") {
		t.Errorf("adjustments = %s", body)
	}
}

// A contact's name finds its documents, but not through another company's or
// a deleted contact.
func TestDocumentSearchByContactName(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co")
	gone := e.contact(88201, "Vanished Person", map[string]any{"is_vendor": true, "is_customer": true})
	live := e.contact(88202, "Findable Person", map[string]any{"is_vendor": true, "is_customer": true})
	theirs := e.contact(88203, "Foreign Person", map[string]any{"is_vendor": true, "is_customer": true}, e.other)
	for i, contact := range []*core.Record{live, gone, theirs} {
		id := 88300 + i
		e.record(ledger.CollectionBills, map[string]any{"company": e.company.Id, "public_id": id, "contact": contact.Id, "bill_no": fmt.Sprint("B", i), "bill_type": "vendor", "bill_date": "2026-05-01", "due_date": "2026-05-30", "status": "draft"})
		e.record(ledger.CollectionInvoices, map[string]any{"company": e.company.Id, "public_id": id, "contact": contact.Id, "invoice_no": fmt.Sprint("I", i), "invoice_date": "2026-05-01", "due_date": "2026-05-30", "status": "draft"})
		e.record(ledger.CollectionCustomerReceipts, map[string]any{"company": e.company.Id, "public_id": id, "contact": contact.Id, "receipt_no": fmt.Sprint("R", i), "receipt_date": "2026-05-01", "amount_cents": 100, "deposit_to_account": e.bank.Id, "status": "draft"})
		e.record(ledger.CollectionBillPayments, map[string]any{"company": e.company.Id, "public_id": id, "contact": contact.Id, "payment_no": fmt.Sprint("P", i), "payment_date": "2026-05-01", "amount_cents": 100, "paid_from_account": e.bank.Id, "payment_type": "vendor", "status": "draft"})
	}
	gone.Set("deleted_at", "2026-01-01 00:00:00.000Z")
	if err := e.app.Save(gone); err != nil {
		t.Fatal(err)
	}
	for path, token := range map[string]string{"/bills": e.vendorsTok, "/invoices": e.customersTok, "/customer-receipts": e.customersTok, "/bill-payments": e.vendorsTok} {
		for query, want := range map[string]int64{"Findable": 1, "Vanished": 0, "Foreign": 0} {
			var page struct {
				Items []any
				Meta  struct{ Total int64 }
			}
			e.json(http.MethodGet, base+path+"?q="+query, "", token, http.StatusOK, &page)
			if int64(len(page.Items)) != want || page.Meta.Total != want {
				t.Errorf("%s %s = %d rows, total %d, want %d", path, query, len(page.Items), page.Meta.Total, want)
			}
		}
	}
	var returns struct{ Items []any }
	e.record("tax_returns", map[string]any{"company": e.company.Id, "public_id": 88400, "tax_agency": e.agency.Id, "tax_return_no": "TR-1", "period_start": "2026-01-01", "period_end": "2026-03-31", "status": "prepared"})
	e.json(http.MethodGet, base+"/tax-returns?q=Revenue", "", e.reportsTok, http.StatusOK, &returns)
	if len(returns.Items) != 1 {
		t.Errorf("tax returns by agency = %d", len(returns.Items))
	}
}

func TestFormOptionFieldsAndScope(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co")
	term := e.record("payment_terms", map[string]any{"company": e.company.Id, "public_id": 88500, "name": "Net 9", "days": 9, "is_active": true})
	theirTerm := e.record("payment_terms", map[string]any{"company": e.other.Id, "public_id": 88501, "name": "Theirs", "days": 9, "is_active": true})
	theirTax := e.record("tax_codes", map[string]any{
		"public_id": 88502, "company": e.other.Id, "code": "THEIRS", "name": "Theirs", "rate": "5", "applies_to": "both", "is_active": true,
		"tax_agency": e.record("tax_agencies", map[string]any{"public_id": 88503, "company": e.other.Id, "name": "Theirs", "is_active": true,
			"liability_account": e.account(88504, "2199", "Their tax", "liability", "tax_payable", "credit", e.other).Id}).Id,
	})
	roles := map[string]any{"is_customer": true, "is_vendor": true, "default_terms": term.Id, "default_tax_code": e.tax5.Id, "account_no": "ACC-77", "notes": "private", "email": "private@example.test"}
	e.contact(88510, "Defaulted", roles)
	crossed := map[string]any{"is_customer": true, "is_vendor": true, "default_terms": theirTerm.Id, "default_tax_code": theirTax.Id}
	e.contact(88511, "Crossed", crossed)
	e.contact(88512, "Sleeping", map[string]any{"is_customer": true, "is_vendor": true, "is_employee": true, "is_active": false})
	rows := func(path, token string) []map[string]any {
		t.Helper()
		var page struct{ Items []map[string]any }
		e.json(http.MethodGet, base+path, "", token, http.StatusOK, &page)
		return page.Items
	}
	pick := func(list []map[string]any, id float64) map[string]any {
		for _, row := range list {
			if row["id"] == id {
				return row
			}
		}
		return nil
	}
	for path, want := range map[string]struct {
		token, extra string
		terms        bool
	}{
		"/form-options/estimates/contacts":       {e.customersTok, "", true},
		"/form-options/sales-orders/contacts":    {e.customersTok, "active is_customer is_employee", true},
		"/bills/options?picker=contacts":         {e.vendorsTok, "account_no", true},
		"/form-options/purchase-orders/contacts": {e.vendorsTok, "", true},
		"/form-options/vendor-credits/contacts":  {e.vendorsTok, "", false},
	} {
		list := rows(path, want.token)
		contact, cross := pick(list, 88510), pick(list, 88511)
		fields := append(strings.Fields("id display_name default_tax_code_id "+want.extra), map[bool][]string{true: {"default_terms_id"}}[want.terms]...)
		var got []string
		for field := range contact {
			got = append(got, field)
		}
		slices.Sort(fields)
		slices.Sort(got)
		if !slices.Equal(fields, got) {
			t.Errorf("%s fields = %v, want %v", path, got, fields)
		}
		if contact["default_tax_code_id"] != float64(301) || want.terms && contact["default_terms_id"] != float64(88500) {
			t.Errorf("%s defaults = %v", path, contact)
		}
		if cross["default_tax_code_id"] != float64(0) || want.terms && cross["default_terms_id"] != float64(0) {
			t.Errorf("%s gives another company's defaults: %v", path, cross)
		}
		if pick(list, 88512) != nil {
			t.Errorf("%s lists an inactive contact", path)
		}
	}
	// Which accounts each form offers.
	e.account(88520, "1900", "Extra undeposited", "asset", "undeposited_funds", "debit")
	e.account(88521, "1950", "Till", "asset", "other_asset", "debit").Set("use_in_transfers", true)
	till, _ := e.app.FindFirstRecordByFilter("accounts", "public_id = 88521")
	till.Set("use_in_transfers", true)
	closed := e.account(88522, "1960", "Closed bank", "asset", "bank", "debit")
	closed.Set("is_active", false)
	for _, record := range []*core.Record{till, closed} {
		if err := e.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	e.account(88523, "1400", "Stock", "asset", "inventory", "debit")
	e.account(88524, "5100", "Cost of sales", "expense", "cost_of_goods_sold", "debit")
	e.account(88525, "3000", "Equity", "equity", "equity", "credit")
	_, settings := e.member(e.company, "Settings", "fields-settings@example.test", auth.RoleCustom, []string{"settings"})
	recordCompanyStepUp(t, e.app, settings)
	_, stock := e.member(e.company, "Stock", "fields-stock@example.test", auth.RoleCustom, []string{"inventory"})
	codes := func(path, token string) string {
		var out []string
		for _, row := range rows(path, token) {
			out = append(out, fmt.Sprint(row["code"]))
		}
		return strings.Join(out, " ")
	}
	all := "1000 1010 1100 1400 1900 1950 2000 2100 3000 4000 5000 5100"
	for path, want := range map[string][2]string{
		"/bills/options?picker=accounts":                     {e.vendorsTok, "1000 1010 1100 1400 1900 1950 2000 2100 5000 5100"},
		"/form-options/estimates/accounts":                   {e.customersTok, "1000 1010 1400 1950 2100 4000 5000 5100"},
		"/form-options/cheques/accounts":                     {e.bankingTok, all},
		"/form-options/deposits/accounts":                    {e.bankingTok, all},
		"/form-options/transfers/accounts":                   {e.bankingTok, "1000 1010 1950"},
		"/form-options/banking/accounts":                     {e.bankingTok, "1000 1010"},
		"/form-options/pay-runs/accounts":                    {e.payrollTok, "1000 1010"},
		"/budgets/options?picker=accounts":                   {e.reportsTok, "4000 5000 5100"},
		"/settings/inventory?picker=accounts":                {settings, "1400 5000 5100"},
		"/form-options/inventory/accounts":                   {stock, "5000 5100"},
		"/form-options/vendors/accounts":                     {e.vendorsTok, "5000 5100"},
		"/reports/income-statement/sections?picker=accounts": {e.reportsTok, "4000 5000 5100"},
		"/reports/balance-sheet/sections?picker=accounts":    {e.reportsTok, "1000 1010 1100 1400 1900 1950 1960 2000 2100 3000"},
		"/reports/cash-flow/sections?picker=accounts":        {e.reportsTok, "1100 1400 1900 1950 2000 2100 3000"},
	} {
		if got := codes(path, want[0]); got != want[1] {
			t.Errorf("%s = %s, want %s", path, got, want[1])
		}
	}
	// An edited document keeps its own retired choices, and only its own company's.
	transfer := func(company *core.Record, id int, from string) {
		e.record("transfers", map[string]any{"company": company.Id, "public_id": id, "transfer_no": fmt.Sprint("T", id), "transfer_date": "2026-05-01", "from_account": from, "to_account": e.savings.Id, "amount_cents": 100, "status": "draft"})
	}
	transfer(e.company, 88600, closed.Id)
	transfer(e.other, 88601, closed.Id)
	if got := codes("/form-options/transfers/accounts?editing_id=88600", e.bankingTok); got != "1000 1010 1950 1960" {
		t.Errorf("edited transfer accounts = %s", got)
	}
	for _, id := range []string{"88601", "0", "x"} {
		e.do(http.MethodGet, base+"/form-options/transfers/accounts?editing_id="+id, "", e.bankingTok, http.StatusNotFound)
	}
	for _, path := range []string{"/form-options/bills/accounts", "/form-options/budgets/accounts", "/form-options/nothing/accounts", "/form-options/transfers/contacts", "/bills/options?picker=funds"} {
		e.do(http.MethodGet, base+path, "", e.ownerTok, http.StatusNotFound)
	}
	// Payees: a check's selected payee only, active and in this company.
	payee := func(id int, want int) *httptest.ResponseRecorder {
		return e.do(http.MethodGet, fmt.Sprintf("%s/cheques/payee-defaults?payee_id=%d", base, id), "", e.bankingTok, want)
	}
	if body := payee(88510, http.StatusOK).Body.String(); !strings.Contains(body, "ACC-77") || strings.Contains(body, "private") {
		t.Errorf("payee defaults = %s", body)
	}
	payee(88512, http.StatusNotFound)
	payee(6101, http.StatusNotFound)
	// A pay run keeps the name of an employee who has left.
	run := e.record("pay_runs", map[string]any{"company": e.company.Id, "public_id": 88700, "pay_run_no": "PR-1", "pay_frequency": "biweekly", "period_start": "2026-03-01", "period_end": "2026-03-14", "pay_date": "2026-03-15", "status": "draft"})
	left, _ := e.app.FindFirstRecordByFilter("contacts", "public_id = 88512")
	e.record("pay_run_items", map[string]any{"company": e.company.Id, "public_id": 88701, "pay_run": run.Id, "contact": left.Id})
	if list := rows("/form-options/pay-runs/contacts", e.payrollTok); pick(list, 88512) != nil || pick(list, 6003) == nil {
		t.Errorf("pay run employees = %v", list)
	}
	if row := pick(rows("/form-options/pay-runs/contacts?editing_id=88700", e.payrollTok), 88512); row == nil || row["active"] != false {
		t.Errorf("employee of the edited run = %v", row)
	}
}

func TestPayRunPostsToThePayrollAccounts(t *testing.T) {
	t.Setenv("LINELEDGER_PAYROLL_TAX_ID_KEY", "0123456789abcdef0123456789abcdef")
	e := newParityEnv(t)
	e.enrollEmployee(t, 6003, 520000)
	base := e.base("parity-co") + "/payroll"
	wages := e.account(88801, "6200", "Wages", "expense", "expense", "debit")
	clearing := e.account(88802, "2440", "Net pay clearing", "liability", "current_liability", "credit")
	var run ledger.PayRunResult
	e.json(http.MethodPost, base+"/pay-runs", `{"pay_frequency":"biweekly","period_start":"2026-03-01","period_end":"2026-03-14","pay_date":"2026-03-15","items":[{"contact_id":6003}]}`,
		e.payrollTok, http.StatusCreated, &run)
	e.json(http.MethodPost, fmt.Sprintf("%s/pay-runs/%d/actions/post", base, run.ID), `{"wages_expense_account_id":0,"net_pay_clearing_account_id":0}`, e.payrollTok, http.StatusOK, &run)
	entry, err := e.app.FindFirstRecordByFilter("journal_entries", "company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": run.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	for account, side := range map[*core.Record]string{wages: "debit_cents", clearing: "credit_cents"} {
		line, err := e.app.FindFirstRecordByFilter("journal_lines", "journal_entry = {:entry} && account = {:account}", dbx.Params{"entry": entry.Id, "account": account.Id})
		if err != nil || ledger.Cents(line.GetInt64(side)) != run.GrossCents || run.GrossCents == 0 {
			t.Fatalf("%s line = %v, %v; gross %d", account.GetString("name"), line, err, run.GrossCents)
		}
	}
}

func TestRecurringListNamesARetiredContact(t *testing.T) {
	e := newParityEnv(t)
	retired := e.contact(88901, "Retired Client", map[string]any{"is_customer": true})
	e.json(http.MethodPost, e.base("parity-co")+"/recurring-documents/invoice", `{"name":"Monthly","contact_id":88901,"frequency":"monthly","start_date":"2026-12-01","day_of_month":1,"day_anchor":"day_of_month","end_type":"never","automation_mode":"draft","lines":[{"account_id":4000,"description":"Work","quantity":"1","unit_price_cents":100}]}`,
		e.customersTok, http.StatusCreated, nil)
	retired.Set("is_active", false)
	if err := e.app.Save(retired); err != nil {
		t.Fatal(err)
	}
	if body := e.do(http.MethodGet, e.base("parity-co")+"/recurring-documents", "", e.customersTok, http.StatusOK).Body.String(); !strings.Contains(body, `"contact_name":"Retired Client"`) {
		t.Fatalf("recurring list = %s", body)
	}
}

func TestSavedFormChoicesStayWithinTheirDocument(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co")
	body := func(path, token string) string {
		t.Helper()
		return e.do(http.MethodGet, base+path, "", token, http.StatusOK).Body.String()
	}
	retire := func(record *core.Record, field string, value any) {
		t.Helper()
		record.Set(field, value)
		if err := e.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	first := e.account(89001, "5901", "First retired", "expense", "expense", "debit")
	second := e.account(89002, "5902", "Second retired", "expense", "expense", "debit")
	removed := e.account(89003, "5903", "Merged away", "expense", "expense", "debit")
	for i, accounts := range [][]*core.Record{{first, removed}, {second}} {
		bill := e.record(ledger.CollectionBills, map[string]any{"company": e.company.Id, "public_id": 89010 + i, "contact": e.vendor.Id, "bill_no": fmt.Sprint("SB", i), "bill_type": "vendor", "bill_date": "2026-05-01", "due_date": "2026-05-30", "status": "draft"})
		for j, account := range accounts {
			e.record(ledger.CollectionBillLines, map[string]any{"company": e.company.Id, "public_id": 89020 + 10*i + j, "bill": bill.Id, "account": account.Id, "description": "Line", "quantity": "1", "unit_price_cents": 100, "line_total_cents": 100})
		}
	}
	retire(first, "is_active", false)
	retire(second, "is_active", false)
	retire(removed, "deleted_at", "2026-01-01 00:00:00.000Z")
	got := body("/bills/options?picker=accounts&editing_id=89010", e.vendorsTok)
	if !strings.Contains(got, "First retired") || strings.Contains(got, "Second retired") || strings.Contains(got, "Merged away") {
		t.Errorf("accounts of the first bill = %s", got)
	}
	e.record("tax_codes", map[string]any{"public_id": 89040, "company": e.company.Id, "tax_agency": e.agency.Id, "code": "OLD", "name": "Old tax", "rate": "5", "applies_to": "both", "is_active": false})
	for path, token := range map[string]string{"/bills/options?picker=tax-codes": e.vendorsTok, "/form-options/estimates/tax-codes": e.customersTok} {
		if got := body(path, token); strings.Contains(got, "OLD") || !strings.Contains(got, "SALES5") {
			t.Errorf("%s = %s", path, got)
		}
	}

	// Recurring schedules.
	theirTerm := e.record("payment_terms", map[string]any{"company": e.other.Id, "public_id": 89050, "name": "Theirs", "days": 9, "is_active": true})
	theirTax := e.record("tax_codes", map[string]any{
		"public_id": 89051, "company": e.other.Id, "code": "THEIRS", "name": "Theirs", "rate": "5", "applies_to": "both", "is_active": true,
		"tax_agency": e.record("tax_agencies", map[string]any{"public_id": 89052, "company": e.other.Id, "name": "Theirs", "is_active": true,
			"liability_account": e.account(89053, "2199", "Their tax", "liability", "tax_payable", "credit", e.other).Id}).Id,
	})
	client := e.contact(89060, "Leaving client", map[string]any{"is_customer": true, "default_terms": theirTerm.Id, "default_tax_code": theirTax.Id})
	income := e.account(89061, "4901", "Leaving income", "income", "income", "credit")
	var schedule struct{ ID string }
	e.json(http.MethodPost, base+"/recurring-documents/invoice", `{"name":"Monthly","contact_id":89060,"frequency":"monthly","start_date":"2026-12-01","day_of_month":1,"day_anchor":"day_of_month","end_type":"never","automation_mode":"draft","lines":[{"account_id":89061,"description":"Work","quantity":"1","unit_price_cents":100}]}`,
		e.customersTok, http.StatusCreated, &schedule)
	path := "/recurring-documents/options?kind=invoice"
	if got := body(path, e.customersTok); strings.Contains(got, "89050") || strings.Contains(got, "89051") {
		t.Errorf("recurring options give another company's defaults: %s", got)
	}
	retire(client, "is_active", false)
	retire(income, "is_active", false)
	fresh, edit := body(path, e.customersTok), body(path+"&editing_id="+schedule.ID, e.customersTok)
	for _, name := range []string{"Leaving client", "Leaving income"} {
		if strings.Contains(fresh, name) || !strings.Contains(edit, name) {
			t.Errorf("%s: new form %t, its own schedule %t", name, strings.Contains(fresh, name), strings.Contains(edit, name))
		}
	}
}
