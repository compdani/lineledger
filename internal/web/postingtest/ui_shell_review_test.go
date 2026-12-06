package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// Reimbursements belong to Employees and vendor bills to Vendors.
func TestDashboardRecentBillsFollowTheirSection(t *testing.T) {
	e := newParityEnv(t)
	today := time.Now().UTC().Format(time.DateOnly)
	for i, kind := range []string{"vendor", "employee_reimbursement"} {
		contact := e.vendor
		if i == 1 {
			contact = e.employee
		}
		e.record(ledger.CollectionBills, map[string]any{"company": e.company.Id, "public_id": 99100 + i, "contact": contact.Id, "bill_no": kind,
			"bill_type": kind, "bill_date": today, "due_date": today, "status": "posted", "total_cents": 500})
		e.record(ledger.CollectionBills, map[string]any{"company": e.other.Id, "public_id": 99110 + i, "contact": e.contact(int64(99120+i), "Theirs", map[string]any{"is_vendor": true, "is_employee": true}, e.other).Id,
			"bill_no": "theirs-" + kind, "bill_type": kind, "bill_date": today, "due_date": today, "status": "posted", "total_cents": 500})
	}
	paths := map[string]string{"vendor": "/parity-co/purchases/bills/99100", "employee_reimbursement": "/parity-co/reimbursements/99101"}
	for token, want := range map[string][2]bool{e.vendorsTok: {true, false}, e.employeesTok: {false, true}, e.ownerTok: {true, true}, e.customersTok: {false, false}} {
		body := e.do(http.MethodGet, e.base("parity-co")+"/dashboard", "", token, http.StatusOK).Body.String()
		if got := [2]bool{strings.Contains(body, paths["vendor"]), strings.Contains(body, paths["employee_reimbursement"])}; got != want || strings.Contains(body, "theirs") {
			t.Errorf("recent bills = %v, want %v: %s", got, want, body)
		}
	}
}

// The menu is SidebarNavCatalog's, in its order.
func TestNavigationMatchesLaravelCatalog(t *testing.T) {
	e := newParityEnv(t)
	for _, feature := range []string{"features_fundraising", "features_membership"} {
		e.company.Set(feature, true)
	}
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	type item struct{ Key, Label, Icon, Path string }
	type navigation struct {
		Groups []struct {
			Key   string
			Items []item
		}
		HasHidden bool `json:"has_hidden"`
	}
	load := func(query string) (navigation, string) {
		var nav navigation
		e.json(http.MethodGet, e.base("parity-co")+"/navigation"+query, "", e.ownerTok, http.StatusOK, &nav)
		var out []string
		for _, group := range nav.Groups {
			for _, entry := range group.Items {
				out = append(out, group.Key+":"+entry.Label)
				if entry.Key == "inventory.adjustments" && (entry.Icon != "adjustments-horizontal" || entry.Path != "/parity-co/inventory/adjustments") {
					t.Errorf("adjustments navigation = %+v", entry)
				}
				if entry.Icon == "" {
					t.Errorf("%s has no icon", entry.Key)
				}
			}
		}
		return nav, strings.Join(out, "\n")
	}
	want := strings.Join([]string{
		"banking:Bank register", "banking:Checks", "banking:Deposits", "banking:Transfers",
		"fundraising:Donations", "fundraising:Grants",
		"customers:Customers", "customers:Members", "customers:Estimates", "customers:Sales orders", "customers:Invoices", "customers:Invoice templates",
		"customers:Sales receipts", "customers:Credit memos", "customers:Recurring", "customers:Receipts",
		"vendors:Vendors", "vendors:Purchase orders", "vendors:Bills", "vendors:Vendor credits", "vendors:Bill payments", "vendors:Expenses", "vendors:Recurring",
		"inventory:Stock on hand", "inventory:Adjustments", "employees:Employees", "employees:Reimbursements",
		"payroll:Overview", "payroll:Employee setup", "payroll:Staff calendar", "payroll:Pay runs", "payroll:Payroll register",
		"accounting:Chart of Accounts", "accounting:Journal", "accounting:Journal templates", "accounting:Recurring entries", "accounting:Fixed assets", "accounting:Opening balances",
		"reports:All Reports", "reports:Budgets", "documents:Repository", "documents:Attachment index", "inbox:Review queue",
	}, "\n")
	nav, got := load("")
	if got != want || nav.HasHidden {
		t.Fatalf("menu (hidden %t) =\n%s\nwant\n%s", nav.HasHidden, got, want)
	}
	e.record(auth.CollectionUserPreferences, map[string]any{"company": e.company.Id, "user": e.owner.Id, "pref_key": "navigation.hidden", "value": []string{"banking", "sales.estimates"}})
	nav, got = load("")
	if strings.Contains(got, "banking:") || strings.Contains(got, "Estimates") || !nav.HasHidden {
		t.Fatalf("hidden menu (hidden %t) =\n%s", nav.HasHidden, got)
	}
	if nav, got = load("?all=1"); got != want || !nav.HasHidden {
		t.Fatalf("show all =\n%s", got)
	}
	// Showing everything never shows another section.
	_, reader := e.member(e.company, "Reader", "nav-reader@example.test", auth.RoleCustom, []string{"customers"})
	if body := e.do(http.MethodGet, e.base("parity-co")+"/navigation?all=1", "", reader, http.StatusOK).Body.String(); strings.Contains(body, "banking.register") || strings.Contains(body, "inventory.adjustments") || !strings.Contains(body, "sales.customers") {
		t.Fatal(fmt.Sprint("customers-only menu: ", body))
	}
}

func TestDashboardMoneyLeavesOutWhatLaravelLeavesOut(t *testing.T) {
	e := newParityEnv(t)
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	// The fiscal year starts two months ago.
	e.company.Set("fiscal_year_start_month", int(month.AddDate(0, -2, 0).Month()))
	e.company.Set("organization_type", "non_profit")
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	card := e.account(99301, "2500", "Card", "liability", "credit_card", "credit")
	oldBank := e.account(99302, "1099", "Old bank", "asset", "bank", "debit")
	oldIncome := e.account(99303, "4099", "Old income", "income", "income", "credit")
	id := 99400
	post := func(date time.Time, debit, credit string, cents int) {
		id += 10
		day := date.Format(time.DateOnly)
		entry := e.record("journal_entries", map[string]any{"company": e.company.Id, "public_id": id, "entry_no": fmt.Sprint(id), "entry_date": day, "revision": 1, "is_posted": true})
		for i, account := range []string{debit, credit} {
			fields := map[string]any{"company": e.company.Id, "journal_entry": entry.Id, "account": account, "public_id": id + i, "entry_date": day, "is_posted": true, "line_order": i}
			fields[[]string{"debit_cents", "credit_cents"}[i]] = cents
			e.record("journal_lines", fields)
		}
	}
	post(month.AddDate(0, -3, 0), e.bank.Id, e.income.Id, 100)
	post(month.AddDate(0, -2, 0), e.bank.Id, e.income.Id, 2000)
	post(month, e.bank.Id, e.income.Id, 30000)
	post(month, e.expense.Id, card.Id, 400)
	post(month, oldBank.Id, oldIncome.Id, 500000)
	post(month.AddDate(0, 1, 0), e.bank.Id, e.income.Id, 7000000)
	for _, account := range []string{"public_id = 99302", "public_id = 99303"} {
		record, err := e.app.FindFirstRecordByFilter("accounts", account)
		if err != nil {
			t.Fatal(err)
		}
		record.Set("deleted_at", "2026-01-01 00:00:00.000Z")
		if err := e.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	var board struct {
		CashFlow []struct {
			In  int64 `json:"inflow_cents"`
			Out int64 `json:"outflow_cents"`
		} `json:"cash_flow"`
		Profit struct {
			Mtd     int64 `json:"mtd_income_cents"`
			Expense int64 `json:"mtd_expense_cents"`
			Ytd     int64 `json:"ytd_income_cents"`
		}
		Onboarding struct {
			Tips []struct{ Key, Link string }
		}
	}
	path := e.base("parity-co") + "/dashboard"
	e.json(http.MethodGet, path, "", e.ownerTok, http.StatusOK, &board)
	var got []int64
	for _, row := range board.CashFlow {
		got = append(got, row.In, -row.Out)
	}
	if fmt.Sprint(got) != "[0 0 0 0 100 0 2000 0 0 0 30000 0]" {
		t.Errorf("cash movement = %v", got)
	}
	if board.Profit.Mtd != 30000 || board.Profit.Expense != 400 || board.Profit.Ytd != 32000 {
		t.Errorf("profit = %+v", board.Profit)
	}
	if body := e.do(http.MethodGet, e.base("parity-co")+"/navigation", "", e.ownerTok, http.StatusOK).Body.String(); !strings.Contains(body, `"label":"Revenues"`) || strings.Contains(body, `"label":"Sales"`) {
		t.Errorf("non-profit menu = %s", body)
	}
}

func TestPayrollFavoriteNeedsPayroll(t *testing.T) {
	e := newParityEnv(t)
	for name, sections := range map[string][]string{"both": {"reports", "payroll"}, "reports": {"reports"}} {
		user, token := e.member(e.company, name, name+"-favorite@example.test", auth.RoleCustom, sections)
		e.record("report_favorites", map[string]any{"company": e.company.Id, "user": user.Id, "report_key": "payroll.reports.register"})
		body := e.do(http.MethodGet, e.base("parity-co")+"/navigation", "", token, http.StatusOK).Body.String()
		if got := strings.Contains(body, "favorite.payroll.reports.register"); got != (name == "both") {
			t.Errorf("%s sees the payroll register favorite = %t", name, got)
		}
	}
}
