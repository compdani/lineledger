package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func budgetAccount(t *testing.T, env reportTest, publicID int64, code, name, kind string) string {
	t.Helper()
	accountType, subtype, normal := kind, kind, "credit"
	switch kind {
	case "expense":
		normal = "debit"
	case "bank":
		accountType, subtype, normal = "asset", "bank", "debit"
	}
	record := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
		"company": env.company.Id, "public_id": publicID, "code": code, "name": name,
		"type": accountType, "subtype": subtype, "normal_balance": normal, "is_active": true,
	})
	return record.Id
}

func budgetScope(t *testing.T, env reportTest, collection string, publicID int64, name string) string {
	t.Helper()
	record := saveJournalRouteRecord(t, env.app, collection, map[string]any{
		"company": env.company.Id, "public_id": publicID, "name": name, "is_active": true,
	})
	return record.Id
}

func budgetMonths(values ...int64) []int64 {
	months := make([]int64, 12)
	copy(months, values)
	return months
}

func TestStaffBudgetsCRUDScopeAndValidation(t *testing.T) {
	env := newReportTest(t)
	const base = "/companies/report-fixture/budgets"
	budgetAccount(t, env, 1, "4000", "Sales", "income")
	budgetAccount(t, env, 2, "6000", "Rent", "expense")
	class := budgetScope(t, env, "classifications", 1, "Dept A")
	location := budgetScope(t, env, "locations", 1, "Head office")

	var created struct {
		ID         int64  `json:"id"`
		RecordID   string `json:"record_id"`
		Name       string `json:"name"`
		FiscalYear int    `json:"fiscal_year"`
		ClassID    int64  `json:"class_id"`
		LocationID int64  `json:"location_id"`
		Notes      string `json:"notes"`
		Lines      []struct {
			Account int64   `json:"account"`
			Months  []int64 `json:"months"`
		} `json:"lines"`
	}
	env.request(t, http.MethodPost, base, map[string]any{
		"name": "FY2026 plan", "fiscal_year": 2026, "class_id": 1, "location_id": 1, "notes": "Draft plan",
		"lines": []map[string]any{
			{"account": 1, "months": budgetMonths(100000, 50000)},
			{"account": 2, "months": budgetMonths(0, 25000)},
		},
	}, http.StatusCreated, &created)
	if created.ID == 0 || created.RecordID == "" || created.ClassID != 1 || created.LocationID != 1 ||
		created.Notes != "Draft plan" || len(created.Lines) != 2 {
		t.Fatalf("created budget = %+v", created)
	}
	if created.Lines[0].Account != 1 || created.Lines[0].Months[0] != 100000 || created.Lines[0].Months[1] != 50000 {
		t.Fatalf("created lines = %+v", created.Lines)
	}

	var list struct {
		Items []struct {
			ID         int64 `json:"id"`
			ClassID    int64 `json:"class_id"`
			LocationID int64 `json:"location_id"`
			LinesCount int   `json:"lines_count"`
		} `json:"items"`
	}
	env.request(t, http.MethodGet, base, nil, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID || list.Items[0].LinesCount != 2 ||
		list.Items[0].ClassID != 1 || list.Items[0].LocationID != 1 {
		t.Fatalf("budget list = %+v", list.Items)
	}

	var fetched struct {
		Name  string `json:"name"`
		Lines []struct {
			Account int64   `json:"account"`
			Months  []int64 `json:"months"`
		} `json:"lines"`
	}
	env.request(t, http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), nil, http.StatusOK, &fetched)
	if fetched.Name != "FY2026 plan" || len(fetched.Lines) != 2 {
		t.Fatalf("fetched budget = %+v", fetched)
	}

	// An all-zero row is dropped, like Laravel's SaveBudget.
	// The scope is stored as a native relation, not the public id.
	record, err := env.app.FindRecordById("budgets", created.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	if record.GetString("class") != class || record.GetString("location") != location {
		t.Fatalf("stored scope = class %q location %q", record.GetString("class"), record.GetString("location"))
	}

	var updated struct {
		ID         int64 `json:"id"`
		ClassID    int64 `json:"class_id"`
		LocationID int64 `json:"location_id"`
		Lines      []struct {
			Account int64 `json:"account"`
		} `json:"lines"`
	}
	env.request(t, http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), map[string]any{
		"name": "FY2026 revised", "fiscal_year": 2026, "class_id": 1,
		"lines": []map[string]any{
			{"account": 1, "months": budgetMonths(120000)},
			{"account": 2, "months": budgetMonths()},
		},
	}, http.StatusOK, &updated)
	if updated.ClassID != 1 || updated.LocationID != 0 || len(updated.Lines) != 1 || updated.Lines[0].Account != 1 {
		t.Fatalf("updated budget = %+v", updated)
	}

	for _, test := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"fiscal year", map[string]any{"name": "B", "fiscal_year": 1999, "lines": []map[string]any{{"account": 1, "months": budgetMonths(1)}}}, "fiscal_year"},
		{"missing name", map[string]any{"name": "  ", "fiscal_year": 2026, "lines": []map[string]any{{"account": 1, "months": budgetMonths(1)}}}, "name"},
		{"duplicate account", map[string]any{"name": "B", "fiscal_year": 2026, "lines": []map[string]any{
			{"account": 1, "months": budgetMonths(1)}, {"account": 1, "months": budgetMonths(2)},
		}}, "rows"},
		{"short months", map[string]any{"name": "B", "fiscal_year": 2026, "lines": []map[string]any{{"account": 1, "months": []int64{1}}}}, "rows"},
		{"foreign class", map[string]any{"name": "B", "fiscal_year": 2026, "class_id": 99,
			"lines": []map[string]any{{"account": 1, "months": budgetMonths(1)}}}, "class_id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			env.request(t, http.MethodPost, base, test.body, http.StatusUnprocessableEntity, nil)
		})
	}

	var duplicate struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Lines []struct {
			Account int64   `json:"account"`
			Months  []int64 `json:"months"`
		} `json:"lines"`
	}
	env.request(t, http.MethodPost, fmt.Sprintf("%s/%d/duplicate", base, created.ID), nil, http.StatusCreated, &duplicate)
	if duplicate.ID == created.ID || duplicate.Name != "FY2026 revised (copy)" || len(duplicate.Lines) != 1 ||
		duplicate.Lines[0].Months[0] != 120000 {
		t.Fatalf("duplicated budget = %+v", duplicate)
	}

	env.request(t, http.MethodDelete, fmt.Sprintf("%s/%d", base, created.ID), nil, http.StatusNoContent, nil)
	env.request(t, http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), nil, http.StatusNotFound, nil)

	// Budgets sit behind the reports section.
	env.member.Set("role", string(auth.RoleCustom))
	env.member.Set("sections", []string{string(auth.SectionCustomers)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base, nil, http.StatusForbidden, nil)
}

func TestStaffBudgetSeedFromPriorYearActuals(t *testing.T) {
	env := newReportTest(t)
	income := budgetAccount(t, env, 1, "4000", "Sales", "income")
	bank := budgetAccount(t, env, 2, "1000", "Bank", "bank")
	entry := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
		"company": env.company.Id, "public_id": 1, "entry_no": "JE-SEED", "entry_date": "2025-02-10",
		"is_posted": true, "revision": 1,
	})
	saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
		"company": env.company.Id, "public_id": 1, "journal_entry": entry.Id, "account": income,
		"entry_date": "2025-02-10", "credit_cents": 60000, "is_posted": true, "line_order": 0,
	})
	saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
		"company": env.company.Id, "public_id": 2, "journal_entry": entry.Id, "account": bank,
		"entry_date": "2025-02-10", "debit_cents": 60000, "is_posted": true, "line_order": 1,
	})
	var seeded struct {
		Items []struct {
			Account int64   `json:"account"`
			Months  []int64 `json:"months"`
		} `json:"items"`
	}
	env.request(t, http.MethodGet, "/companies/report-fixture/budgets/seed?fiscal_year=2026", nil, http.StatusOK, &seeded)
	var sales *struct {
		Account int64   `json:"account"`
		Months  []int64 `json:"months"`
	}
	for i := range seeded.Items {
		if seeded.Items[i].Account == 1 {
			sales = &seeded.Items[i]
		}
	}
	if sales == nil || len(sales.Months) != 12 || sales.Months[1] != 60000 || sales.Months[0] != 0 {
		t.Fatalf("seeded actuals = %+v", seeded.Items)
	}
	env.request(t, http.MethodGet, "/companies/report-fixture/budgets/seed?fiscal_year=1999", nil, http.StatusUnprocessableEntity, nil)
}

func TestStaffBudgetVsActualAppliesScopeAndEditLease(t *testing.T) {
	env := newReportTest(t)
	income := budgetAccount(t, env, 1, "4000", "Sales", "income")
	bank := budgetAccount(t, env, 2, "1000", "Bank", "bank")
	classA := budgetScope(t, env, "classifications", 1, "Dept A")
	classB := budgetScope(t, env, "classifications", 2, "Dept B")
	post := func(publicID int64, class string, cents int64) {
		entry := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
			"company": env.company.Id, "public_id": publicID, "entry_no": fmt.Sprintf("JE-%d", publicID),
			"entry_date": "2026-03-01", "is_posted": true, "revision": 1,
		})
		saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
			"company": env.company.Id, "public_id": publicID, "journal_entry": entry.Id, "account": income,
			"entry_date": "2026-03-01", "credit_cents": cents, "is_posted": true, "line_order": 0, "class": class,
		})
		saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
			"company": env.company.Id, "public_id": publicID + 100, "journal_entry": entry.Id, "account": bank,
			"entry_date": "2026-03-01", "debit_cents": cents, "is_posted": true, "line_order": 1, "class": class,
		})
	}
	post(1, classA, 30000)
	post(2, classB, 90000)

	var budget struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
	}
	env.request(t, http.MethodPost, "/companies/report-fixture/budgets", map[string]any{
		"name": "Dept A plan", "fiscal_year": 2026, "class_id": 1,
		"lines": []map[string]any{{"account": 1, "months": budgetMonths(0, 0, 25000)}},
	}, http.StatusCreated, &budget)

	query := url.Values{"start": {"2026-01-01"}, "end": {"2026-12-31"}, "budget": {fmt.Sprint(budget.ID)}}
	body := env.get(t, "/budget-vs-actual?"+query.Encode(), http.StatusOK)
	var result struct {
		Tables []struct {
			Key  string `json:"key"`
			Rows []struct {
				Values map[string]any `json:"values"`
			} `json:"rows"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, table := range result.Tables {
		if table.Key != "income" {
			continue
		}
		for _, row := range table.Rows {
			if row.Values["code"] == "4000" {
				found = true
				if row.Values["actual"] != float64(30000) || row.Values["budget"] != float64(25000) {
					t.Fatalf("scoped budget row = %+v", row.Values)
				}
			}
		}
	}
	if !found {
		t.Fatalf("income row missing: %s", body)
	}

	// Another member's live lease refuses the edit and delete with 423.
	other := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Other Reports Owner", "email": "other-budgets@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": env.company.Id, "user": other.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range access.New().Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": other.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	lease, err := editlock.New(nil, nil).Acquire(env.app, other.Id, env.company.Id, editlock.ResourceBudgets, budget.RecordID, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire budget lease: %+v %v", lease, err)
	}
	env.request(t, http.MethodPut, fmt.Sprintf("/companies/report-fixture/budgets/%d", budget.ID), map[string]any{
		"name": "Blocked", "fiscal_year": 2026,
		"lines": []map[string]any{{"account": 1, "months": budgetMonths(1)}},
	}, http.StatusLocked, nil)
	env.request(t, http.MethodDelete, fmt.Sprintf("/companies/report-fixture/budgets/%d", budget.ID), nil, http.StatusLocked, nil)

}

// TestBudgetsOptionsUseCompanyFiscalAnchor proves the form's month anchor and
// default fiscal year come from the company record, not the browser: the start
// month is fiscal_year_start_month and the default year rolls back before that
// month, exactly like Laravel's currentFiscalYear().
func TestBudgetsOptionsUseCompanyFiscalAnchor(t *testing.T) {
	env := newReportTest(t)
	company, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("fiscal_year_start_month", 7)
	company.Set("timezone", "America/Chicago")
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	var options struct {
		StartMonth        int    `json:"fiscal_year_start_month"`
		Today             string `json:"today"`
		DefaultFiscalYear int    `json:"default_fiscal_year"`
	}
	env.request(t, http.MethodGet, "/companies/report-fixture/budgets/options", nil, http.StatusOK, &options)
	today := string(ledger.CompanyToday(company))
	if options.StartMonth != 7 || options.Today != today {
		t.Fatalf("budget options = %+v, company today %s", options, today)
	}
	parsed, err := time.Parse(time.DateOnly, today)
	if err != nil {
		t.Fatalf("company today %q: %v", today, err)
	}
	wantYear := parsed.Year()
	if int(parsed.Month()) < 7 {
		wantYear--
	}
	if options.DefaultFiscalYear != wantYear {
		t.Fatalf("default fiscal year = %d, want %d for %s with a July start", options.DefaultFiscalYear, wantYear, today)
	}
	// The printed/exported grid uses the same July anchor: month_1 is July.
	budgetAccount(t, env, 1, "4000", "Sales", "income")
	var created struct {
		ID int64 `json:"id"`
	}
	env.request(t, http.MethodPost, "/companies/report-fixture/budgets", map[string]any{
		"name": "FY2025 plan", "fiscal_year": 2025,
		"lines": []map[string]any{{"account": 1, "months": budgetMonths(100000)}},
	}, http.StatusCreated, &created)
	var report reporting.Result
	if err := json.Unmarshal(env.get(t, fmt.Sprintf(
		"/budget-overview?start=2025-07-01&end=2026-06-30&budget=%d", created.ID), http.StatusOK), &report); err != nil {
		t.Fatal(err)
	}
	labels := make([]string, 0, 12)
	for _, column := range report.Tables[0].Columns {
		if strings.HasPrefix(column.Key, "month_") {
			labels = append(labels, column.Label)
		}
	}
	if strings.Join(labels, ",") != "Jul,Aug,Sep,Oct,Nov,Dec,Jan,Feb,Mar,Apr,May,Jun" {
		t.Fatalf("budget report month labels = %v", labels)
	}
	// Another company's budget options are not reachable through this member.
	saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other Parity", "slug": "other-parity", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	env.request(t, http.MethodGet, "/companies/other-parity/budgets/options", nil, http.StatusNotFound, nil)
	// Budgets belong to Reports.
	e := newParityEnv(t)
	e.do(http.MethodGet, e.base("parity-co")+"/budgets/options", "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, e.base("parity-co")+"/budgets/options", "", e.reportsTok, http.StatusOK)
}
