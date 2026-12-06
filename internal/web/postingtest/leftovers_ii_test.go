package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
)

// TestCompanyRequiresTwoFactorForPrivilegedStaff is Laravel's EnforceTwoFactor
// rule: owners and admins need a native MFA session; lower roles are exempt.
func TestCompanyRequiresTwoFactorForPrivilegedStaff(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base
	env.company.Set("require_two_factor", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	status, data := env.do(t, http.MethodGet, base+"/invoices", "", env.ownerTok, http.StatusForbidden)
	if status != http.StatusForbidden {
		t.Fatalf("missing MFA session = %d %s", status, data)
	}
	if !strings.Contains(string(data), "two-factor authentication") {
		t.Fatalf("two-factor refusal = %s", data)
	}

	// The password-then-OTP completion mints a session token and records it;
	// that token then passes for the privileged owner.
	sessionToken, err := auth.NewStaffSessionToken(env.owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffSession(env.app, env.owner.Id, sessionToken, "", ""); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, base+"/invoices", "", sessionToken, http.StatusOK)

	// Accountants are below admin and exempt.
	_, accountantToken := env.createStaffMember(env.company, "Payroll Accountant", "accountant-mfa@example.test", auth.RoleAccountant, []string{string(auth.SectionCustomers)})
	env.do(t, http.MethodGet, base+"/invoices", "", accountantToken, http.StatusOK)

	// Turning the company rule off restores anonymous (non-MFA) sessions.
	env.company.Set("require_two_factor", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	_, ownerTwo := env.createStaffMember(env.company, "Second Owner", "second-owner-mfa@example.test", auth.RoleOwner, nil)
	env.do(t, http.MethodGet, base+"/invoices", "", ownerTwo, http.StatusOK)
}

// TestDuplicateBillReferenceWarning proves the company's soft duplicate guard
// refuses until acknowledged and that the switch disables it.
func TestDocumentVoidStamps(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base

	billBody := `{"contact_id":7101,"bill_type":"vendor","bill_no":"BILL-VOID-1","vendor_reference":"VOID-1","bill_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7003,"description":"Paper","quantity":"1","unit_price_cents":1000,"line_tax_cents":0}]}`
	_, data := env.do(t, http.MethodPost, base+"/bills", billBody, env.ownerTok, http.StatusCreated)
	var bill struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &bill); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", base, bill.ID), "", env.ownerTok, http.StatusOK)
	env.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/void", base, bill.ID), "", env.ownerTok, http.StatusOK)
	billRec, err := env.app.FindFirstRecordByFilter("bills", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": bill.ID})
	if err != nil {
		t.Fatal(err)
	}
	if billRec.GetDateTime("voided_at").IsZero() || billRec.GetString("voided_by_user") != env.owner.Id {
		t.Fatalf("bill void stamp = %q/%q", billRec.GetString("voided_at"), billRec.GetString("voided_by_user"))
	}

	invoiceBody := `{"contact_id":7104,"invoice_no":"INV-VOID-1","invoice_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":1000,"line_tax_cents":0}]}`
	_, data = env.do(t, http.MethodPost, base+"/invoices", invoiceBody, env.ownerTok, http.StatusCreated)
	var invoice struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &invoice); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", base, invoice.ID), "", env.ownerTok, http.StatusOK)
	env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/void", base, invoice.ID), "", env.ownerTok, http.StatusOK)
	invRec, err := env.app.FindFirstRecordByFilter("invoices", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": invoice.ID})
	if err != nil {
		t.Fatal(err)
	}
	if invRec.GetDateTime("voided_at").IsZero() || invRec.GetString("voided_by_user") != env.owner.Id {
		t.Fatalf("invoice void stamp = %q/%q", invRec.GetString("voided_at"), invRec.GetString("voided_by_user"))
	}

	// A different company's id is not found in every id position.
	otherCompany := env.saveRecord("companies", map[string]any{
		"name": "Other Void", "slug": "other-void", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	otherContact := env.saveRecord("contacts", map[string]any{
		"company": otherCompany.Id, "public_id": 9301, "display_name": "Other",
		"is_vendor": true, "is_customer": true, "is_active": true,
	})
	otherBill := env.saveRecord("bills", map[string]any{
		"company": otherCompany.Id, "contact": otherContact.Id, "public_id": 9302,
		"bill_no": "OTHER-VOID", "bill_type": "vendor", "status": "posted",
		"bill_date": "2026-06-01", "due_date": "2026-06-30", "total_cents": 100,
	})
	env.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/void", base, otherBill.GetInt64("public_id")), "", env.ownerTok, http.StatusNotFound)
}

// TestSalesOrderAndCreditMemoHeaderFields proves the newly stored sales-order
// shipping fields and the credit-memo customer message round-trip.
func TestSalesOrderAndCreditMemoHeaderFields(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base
	orderBody := `{"contact_id":7104,"order_no":"SO-HEADER","order_date":"2026-06-01","expected_date":"2026-06-15","customer_message":"Thanks","customer_po":"PO-42","ship_date":"2026-06-02","ship_via":"UPS Ground","fob":"Origin","tracking_no":"1Z999","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":1000}]}`
	status, data := env.do(t, http.MethodPost, base+"/sales-orders", orderBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create order = %d %s", status, data)
	}
	var order struct {
		ID         int64  `json:"id"`
		CustomerPO string `json:"customer_po"`
		ShipDate   string `json:"ship_date"`
		ShipVia    string `json:"ship_via"`
		FOB        string `json:"fob"`
		TrackingNo string `json:"tracking_no"`
	}
	if err := json.Unmarshal(data, &order); err != nil {
		t.Fatal(err)
	}
	if order.CustomerPO != "PO-42" || order.ShipDate != "2026-06-02" || order.ShipVia != "UPS Ground" || order.FOB != "Origin" || order.TrackingNo != "1Z999" {
		t.Fatalf("order header = %+v", order)
	}
	env.do(t, http.MethodGet, fmt.Sprintf("%s/sales-orders/%d", base, order.ID), "", env.ownerTok, http.StatusOK)

	cmBody := `{"contact_id":7104,"credit_memo_no":"CM-HEADER","credit_memo_date":"2026-06-01","customer_message":"Credit note message","lines":[{"account_id":7008,"description":"Return","quantity":"1","unit_price_cents":500,"line_tax_cents":0}]}`
	status, data = env.do(t, http.MethodPost, base+"/credit-memos", cmBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create credit memo = %d %s", status, data)
	}
	var memo struct {
		ID              int64  `json:"id"`
		CustomerMessage string `json:"customer_message"`
	}
	if err := json.Unmarshal(data, &memo); err != nil {
		t.Fatal(err)
	}
	if memo.CustomerMessage != "Credit note message" {
		t.Fatalf("credit memo message = %+v", memo)
	}
	env.do(t, http.MethodGet, fmt.Sprintf("%s/credit-memos/%d", base, memo.ID), "", env.ownerTok, http.StatusOK)
}

// TestPayrollProfileGenericFields proves class, location, schedule, wage
// account, termination date and time-off assignment overrides persist.
func TestPayrollProfileGenericFields(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base
	class := env.saveRecord("classifications", map[string]any{
		"company": env.company.Id, "public_id": 9401, "name": "Field", "is_active": true,
	})
	location := env.saveRecord("locations", map[string]any{
		"company": env.company.Id, "public_id": 9402, "name": "Yard", "is_active": true,
	})
	schedule := env.saveRecord("payroll_schedules", map[string]any{
		"company": env.company.Id, "public_id": 9403, "name": "Biweekly", "frequency": "biweekly",
		"periods_per_year": 26, "anchor_period_end_date": "2026-01-02", "default_pay_offset_days": 5, "is_active": true,
	})
	body := fmt.Sprintf(`{"contact_id":7103,"pay_frequency":"biweekly","pay_type":"salary","rate_cents":5200000,"vacation_rate_bps":400,"active":true,"hire_date":"2026-01-01","termination_date":"2026-12-31","class_id":%d,"location_id":%d,"payroll_schedule_id":%d,"wage_expense_account_id":7003}`, class.GetInt64("public_id"), location.GetInt64("public_id"), schedule.GetInt64("public_id"))
	status, data := env.do(t, http.MethodPost, base+"/payroll/profiles", body, env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("save profile = %d %s", status, data)
	}
	var profile struct {
		ID                   int64  `json:"id"`
		TerminationDate      string `json:"termination_date"`
		ClassID              int64  `json:"class_id"`
		LocationID           int64  `json:"location_id"`
		PayrollScheduleID    int64  `json:"payroll_schedule_id"`
		WageExpenseAccountID int64  `json:"wage_expense_account_id"`
	}
	if err := json.Unmarshal(data, &profile); err != nil {
		t.Fatal(err)
	}
	if profile.TerminationDate != "2026-12-31" || profile.ClassID != 9401 || profile.LocationID != 9402 ||
		profile.PayrollScheduleID != 9403 || profile.WageExpenseAccountID != 7003 {
		t.Fatalf("profile fields = %+v", profile)
	}

	policyBody := `{"name":"Vacation","code":"vacation_override","category":"vacation","unit":"hours","accrual_method":"manual","rate_hours":"0","paid":true,"is_active":true}`
	status, data = env.do(t, http.MethodPost, base+"/payroll/time-off-policies", policyBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create policy = %d %s", status, data)
	}
	var policy struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &policy); err != nil {
		t.Fatal(err)
	}
	body = fmt.Sprintf(`{"contact_id":7103,"pay_frequency":"biweekly","pay_type":"salary","rate_cents":5200000,"vacation_rate_bps":400,"active":true,"time_off_policies":[{"time_off_policy_id":%d,"opening_balance":"2","rate_override":"3.5","effective_date":"2026-02-01"}]}`, policy.ID)
	status, data = env.do(t, http.MethodPost, base+"/payroll/profiles", body, env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("save assignment = %d %s", status, data)
	}
	status, data = env.do(t, http.MethodGet, base+"/payroll/profiles/7103", "", env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("read profile = %d %s", status, data)
	}
	var read struct {
		TimeOffPolicies []struct {
			RateOverride  string `json:"rate_override"`
			EffectiveDate string `json:"effective_date"`
		} `json:"time_off_policies"`
	}
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	if len(read.TimeOffPolicies) != 1 || read.TimeOffPolicies[0].RateOverride != "3.5" || read.TimeOffPolicies[0].EffectiveDate != "2026-02-01" {
		t.Fatalf("assignment overrides = %+v", read.TimeOffPolicies)
	}

	// A foreign company's contact id is not found.
	otherCompany := env.saveRecord("companies", map[string]any{
		"name": "Other Payroll", "slug": "other-payroll", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"features_payroll": true,
	})
	otherContact := env.saveRecord("contacts", map[string]any{
		"company": otherCompany.Id, "public_id": 9404, "display_name": "Other Employee",
		"is_employee": true, "is_active": true,
	})
	env.do(t, http.MethodGet, fmt.Sprintf("%s/payroll/profiles/%d", base, otherContact.GetInt64("public_id")), "", env.ownerTok, http.StatusNotFound)

	// Turning the payroll module off hides the profile routes.
	env.company.Set("features_payroll", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, base+"/payroll/profiles/7103", "", env.ownerTok, http.StatusNotFound)
}

// TestBillLineTaxOverrideStoresAndPosts proves an explicit bill-line override
// is persisted and used instead of the tax code's calculated amount.
func TestBillLineTaxOverrideStoresAndPosts(t *testing.T) {
	env := newPagesEnv(t)
	agency := env.saveRecord("tax_agencies", map[string]any{
		"company": env.company.Id, "public_id": 9501, "name": "State", "liability_account": env.taxPayable.Id, "is_active": true,
	})
	code := env.saveRecord("tax_codes", map[string]any{
		"company": env.company.Id, "public_id": 9502, "tax_agency": agency.Id, "code": "ST",
		"name": "State tax", "rate": "8.25", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	body := fmt.Sprintf(`{"contact_id":7101,"bill_type":"vendor","bill_no":"BILL-OVERRIDE","vendor_reference":"OVR-1","bill_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7003,"description":"Paper","quantity":"1","unit_price_cents":1000,"tax_code_id":%d,"tax_override_cents":12}]}`, code.GetInt64("public_id"))
	status, data := env.do(t, http.MethodPost, env.base+"/bills", body, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create bill = %d %s", status, data)
	}
	var bill struct {
		ID       int64 `json:"id"`
		TaxCents int64 `json:"tax_cents"`
		Lines    []struct {
			TaxOverrideCents int64 `json:"tax_override_cents"`
			LineTaxCents     int64 `json:"line_tax_cents"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(data, &bill); err != nil {
		t.Fatal(err)
	}
	if bill.TaxCents != 12 || len(bill.Lines) != 1 ||
		bill.Lines[0].TaxOverrideCents != 12 || bill.Lines[0].LineTaxCents != 12 {
		t.Fatalf("bill override = %+v", bill)
	}
	env.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", env.base, bill.ID), "", env.ownerTok, http.StatusOK)
	var debit int64
	if err := env.app.DB().NewQuery(`
		SELECT COALESCE(SUM(line.debit_cents), 0) FROM journal_lines line
		JOIN journal_entries entry ON entry.id = line.journal_entry
		JOIN bills bill ON bill.journal_entry = entry.id
		WHERE entry.company = {:company} AND bill.public_id = {:id} AND line.account = {:tax}
	`).Bind(dbx.Params{"company": env.company.Id, "id": bill.ID, "tax": env.taxPayable.Id}).Row(&debit); err != nil {
		t.Fatal(err)
	}
	if debit != 12 {
		t.Fatalf("tax payable debit = %d, want 12", debit)
	}
}

// TestCreditMemoCustomerMessageLength proves the 4000-character bound.
func TestCreditMemoCustomerMessageLength(t *testing.T) {
	env := newPagesEnv(t)
	message := strings.Repeat("x", 4001)
	body := fmt.Sprintf(`{"contact_id":7104,"credit_memo_no":"CM-LONG","credit_memo_date":"2026-06-01","customer_message":%q,"lines":[{"account_id":7008,"description":"Return","quantity":"1","unit_price_cents":500}]}`, message)
	env.do(t, http.MethodPost, env.base+"/credit-memos", body, env.ownerTok, http.StatusBadRequest)
}
