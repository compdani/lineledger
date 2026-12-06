package postingtest

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestPayRunPostsAndVoidsTheCalculatedWageSnapshot(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	company := env.company.Id
	oldWages := env.account(40, "6200", "Original wages", "expense", "expense", "debit")
	newWages := env.account(41, "6201", "New wages", "expense", "expense", "debit")
	bonus := env.account(42, "6202", "Bonus", "expense", "expense", "debit")
	clearing := env.account(43, "2440", "Net pay", "liability", "current_liability", "credit")
	class := env.record(ledger.CollectionClassifications, map[string]any{"company": company, "public_id": 51, "name": "Shop", "is_active": true})
	location := env.record(ledger.CollectionLocations, map[string]any{"company": company, "public_id": 52, "name": "East", "is_active": true})
	policy := env.record("time_off_policies", map[string]any{
		"company": company, "public_id": 53, "name": "Sick", "code": "sick", "category": "sick",
		"unit": "hours", "accrual_method": "per_hour_worked", "rate_hundredths": 100, "is_active": true,
	})
	profile := ledger.EmployeePayrollProfileInput{
		ContactID: env.employee.GetInt64("public_id"), PayType: "hourly", PayFrequency: "biweekly", RateCents: 2001,
		Active: true, ClassID: class.GetInt64("public_id"), LocationID: location.GetInt64("public_id"),
		WageExpenseAccountID: oldWages.GetInt64("public_id"),
		TimeOffPolicies: &[]ledger.TimeOffPolicyAssignmentInput{{
			TimeOffPolicyID: policy.GetInt64("public_id"), OpeningBalance: "0", RateOverride: "1000",
		}},
	}
	if _, err := env.service.SaveEmployeePayrollProfile(t.Context(), actor, company, profile); err != nil {
		t.Fatal(err)
	}
	if err := env.service.SetPayrollRecurringItems(t.Context(), actor, company, profile.ContactID, []ledger.PayrollRecurringItem{{
		Kind: "earning", Code: "recurring_bonus", Name: "Recurring bonus", AmountCents: 107, Active: true,
	}}); err != nil {
		t.Fatal(err)
	}
	run, err := env.service.CreateAndCalculatePayRun(t.Context(), actor, company, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-20",
		Items: []ledger.PayRunLineInput{{
			ContactID: profile.ContactID, Hours: "10.25", ManualEarnings: []ledger.PayrollManualEarningInput{
				{Code: "bonus", AmountCents: 123},
				{Code: "bonus", AmountCents: 101, ExpenseAccountID: bonus.GetInt64("public_id")},
				{Code: "commission", AmountCents: 202, ExpenseAccountID: bonus.GetInt64("public_id")},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRunItems, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": run.Items[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	accrual, err := env.app.FindFirstRecordByFilter("pay_run_line_accruals", "company = {:company} && pay_run_item = {:item}",
		dbx.Params{"company": company, "item": item.Id})
	if err != nil || accrual.GetInt64("hours_hundredths") != 103 {
		t.Fatalf("employee's override accrual = %v, %v", accrual, err)
	}

	profile.WageExpenseAccountID = newWages.GetInt64("public_id")
	profile.ClassID, profile.LocationID = 0, 0
	if _, err := env.service.SaveEmployeePayrollProfile(t.Context(), actor, company, profile); err != nil {
		t.Fatal(err)
	}
	posted, err := env.service.PostPayRun(t.Context(), actor, company, run.ID, ledger.PayRunPostingAccounts{
		WagesExpenseAccountID: newWages.GetInt64("public_id"), NetPayClearingAccountID: clearing.GetInt64("public_id"),
	})
	if err != nil {
		t.Fatal(err)
	}

	type ledgerLeg struct {
		account, employee, class, location string
	}
	legs := func(reversed bool) map[ledgerLeg]int64 {
		t.Helper()
		journal, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}",
			dbx.Params{"company": company, "id": posted.JournalEntryID})
		if err != nil {
			t.Fatal(err)
		}
		if reversed {
			journal, err = env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && id = {:id}",
				dbx.Params{"company": company, "id": journal.GetString("reversed_by_entry")})
			if err != nil {
				t.Fatal(err)
			}
		}
		rows, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:company} && journal_entry = {:entry}", "", 0, 0,
			dbx.Params{"company": company, "entry": journal.Id})
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[ledgerLeg]int64, len(rows))
		var net int64
		for _, row := range rows {
			key := ledgerLeg{row.GetString("account"), row.GetString("contact"), row.GetString("class"), row.GetString("location")}
			if _, present := out[key]; present {
				t.Fatalf("journal did not group matching wage legs: %+v", key)
			}
			amount := row.GetInt64("debit_cents") - row.GetInt64("credit_cents")
			net += amount
			out[key] = amount
		}
		if net != 0 {
			t.Fatalf("journal is unbalanced by %d cents", net)
		}
		return out
	}
	expected := map[ledgerLeg]int64{
		{oldWages.Id, env.employee.Id, class.Id, location.Id}: 20740,
		{bonus.Id, env.employee.Id, class.Id, location.Id}:    303,
		{clearing.Id, env.employee.Id, "", ""}:                -21043,
	}
	if got := legs(false); !reflect.DeepEqual(got, expected) {
		t.Fatalf("posted wage legs = %#v, want %#v", got, expected)
	}
	if _, err := env.service.VoidPayRun(t.Context(), actor, company, run.ID); err != nil {
		t.Fatal(err)
	}
	for key, amount := range expected {
		expected[key] = -amount
	}
	if got := legs(true); !reflect.DeepEqual(got, expected) {
		t.Fatalf("reversing wage legs = %#v, want %#v", got, expected)
	}
}

func TestPayRunListAndDetailReportGrossWithoutReimbursements(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	env.account(60, "6200", "Wages", "expense", "expense", "debit")
	env.account(61, "2440", "Net pay clearing", "liability", "current_liability", "credit")
	reimbursement := env.account(62, "6250", "Reimbursed expenses", "expense", "expense", "debit")
	profile := ledger.EmployeePayrollProfileInput{
		ContactID: env.employee.GetInt64("public_id"), PayType: "salary", PayFrequency: "biweekly",
		RateCents: 2600000, Active: true,
	}
	if _, err := env.service.SaveEmployeePayrollProfile(t.Context(), actor, env.company.Id, profile); err != nil {
		t.Fatal(err)
	}
	netOnly := true
	if err := env.service.SetPayrollRecurringItems(t.Context(), actor, env.company.Id, profile.ContactID, []ledger.PayrollRecurringItem{{
		Kind: "earning", Code: "reimbursement", Name: "Reimbursement", AmountCents: 15000,
		ExpenseAccountID: reimbursement.GetInt64("public_id"), NetPayOnly: &netOnly, Active: true,
	}}); err != nil {
		t.Fatal(err)
	}
	run, err := env.service.CreateAndCalculatePayRun(t.Context(), actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: profile.ContactID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.GrossCents != 100000 || run.NetCents != 115000 {
		t.Fatalf("calculated gross/net = %d/%d", run.GrossCents, run.NetCents)
	}
	listRes := env.do(http.MethodGet, web.APIPrefix+"/companies/parity-co/payroll/pay-runs", "", env.payrollTok, http.StatusOK)
	var list struct {
		Items []struct {
			ID         int64 `json:"id"`
			GrossCents int64 `json:"gross_cents"`
		} `json:"items"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != run.ID || list.Items[0].GrossCents != 100000 {
		t.Fatalf("pay run list = %+v", list.Items)
	}
	detailRes := env.do(http.MethodGet, web.APIPrefix+"/companies/parity-co/payroll/pay-runs/"+strconv.FormatInt(run.ID, 10), "", env.payrollTok, http.StatusOK)
	var detail ledger.PayRunResult
	if err := json.Unmarshal(detailRes.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.GrossCents != 100000 || detail.NetCents != 115000 || detail.Items[0].GrossCents != 100000 {
		t.Fatalf("pay run detail = %+v", detail)
	}
}
