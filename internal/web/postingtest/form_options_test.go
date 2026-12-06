package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/web"
)

func TestFormOptionsSectionAndCompany(t *testing.T) {
	f := newTemplateRouteFixture(t, true)
	base := web.APIPrefix + "/companies/template-fixture"
	company, err := f.app.FindFirstRecordByData("companies", "slug", "template-fixture")
	if err != nil {
		t.Fatal(err)
	}
	newMember := func(section auth.Section) string {
		staff := saveJournalRouteRecord(t, f.app, "users", map[string]any{
			"name": string(section), "email": string(section) + "@form-options.example.test",
			"password": "Example!12345", "active": true, "verified": true,
		})
		saveJournalRouteRecord(t, f.app, "company_members", map[string]any{
			"company": company.Id, "user": staff.Id, "role": string(auth.RoleCustom),
			"sections": []string{string(section)}, "active": true,
		})
		for _, doc := range access.New().Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, f.app, "legal_acceptances", map[string]any{
				"user": staff.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now(),
			})
		}
		token, err := staff.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		recordCompanyStepUp(t, f.app, token)
		return token
	}

	company.Set("features_payroll", true)
	company.Set("features_fundraising", true)
	company.Set("features_membership", true)
	if err := f.app.Save(company); err != nil {
		t.Fatal(err)
	}

	saveAccount := func(tenant, id, code, name, typ, subtype string, active bool) {
		saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
			"company": tenant, "public_id": id, "code": code, "name": name, "type": typ,
			"subtype": subtype, "is_active": active, "normal_balance": "credit",
			"description": "account description", "balance_cents": 390099,
		})
	}
	saveAccount(company.Id, "61", "1500", "Archived equipment", "asset", "fixed_asset", false)
	saveAccount(company.Id, "62", "2301", "City tax", "liability", "tax_payable", true)
	saveAccount(company.Id, "63", "2302", "Former tax", "liability", "tax_payable", false)
	saveAccount(company.Id, "64", "2000", "Vendor payables", "liability", "accounts_payable", true)
	saveAccount(f.otherCompany.Id, "99", "2300", "Other company marker", "liability", "tax_payable", true)
	bankToken := newMember(auth.SectionBanking)
	listsToken := newMember(auth.SectionLists)
	vendorsToken := newMember(auth.SectionVendors)
	customersToken := newMember(auth.SectionCustomers)
	accountingToken := newMember(auth.SectionAccounting)
	reportsToken := newMember(auth.SectionReports)
	settingsToken := newMember(auth.SectionSettings)
	inventoryToken := newMember(auth.SectionInventory)
	payrollToken := newMember(auth.SectionPayroll)
	employeesToken := newMember(auth.SectionEmployees)
	fundraisingToken := newMember(auth.SectionFundraising)
	inboxToken := newMember(auth.SectionInbox)
	documentsToken := newMember(auth.SectionDocuments)
	for _, row := range []struct {
		id         int
		code, side string
	}{
		{71, "SALE", "sale_only"}, {72, "BUY", "purchase_only"}, {73, "BOTH", "both"},
	} {
		saveJournalRouteRecord(t, f.app, "tax_codes", map[string]any{
			"company": company.Id, "public_id": row.id, "code": row.code,
			"name": row.code, "rate": "5", "is_active": true, "applies_to": row.side,
		})
	}
	for _, row := range []struct {
		tenant, name string
		id           int
	}{
		{company.Id, "Local vendor", 81}, {f.otherCompany.Id, "Other company marker", 82},
	} {
		saveJournalRouteRecord(t, f.app, "contacts", map[string]any{
			"company": row.tenant, "public_id": row.id, "display_name": row.name,
			"is_vendor": true, "is_active": true, "billing_line1": "Billing default", "notes": "Private notes",
		})
	}

	for _, tc := range []struct {
		purpose, token, denied, options string
	}{
		{"bills", vendorsToken, customersToken, "contacts accounts items tax-codes payment-terms classifications locations"},
		{"purchase-orders", vendorsToken, customersToken, "contacts accounts items tax-codes payment-terms classifications locations"},
		{"vendor-credits", vendorsToken, customersToken, "contacts accounts items tax-codes classifications locations"},
		{"estimates", customersToken, vendorsToken, "contacts accounts items tax-codes payment-terms classifications locations"},
		{"sales-orders", customersToken, vendorsToken, "contacts accounts items tax-codes payment-terms classifications locations"},
		{"cheques", bankToken, accountingToken, "contacts accounts tax-codes classifications locations"},
		{"deposits", bankToken, accountingToken, "contacts accounts classifications locations"},
		{"transfers", bankToken, accountingToken, "accounts"},
		{"banking", bankToken, accountingToken, "accounts"},
		{"pay-runs", payrollToken, accountingToken, "accounts contacts"},
		{"payroll-employees", payrollToken, accountingToken, "contacts"},
		{"chart-of-accounts", accountingToken, listsToken, "tax-codes"},
		{"budgets", reportsToken, accountingToken, "accounts classifications locations"},
		{"inventory-settings", settingsToken, accountingToken, "accounts"},
		{"inventory", inventoryToken, accountingToken, "accounts classifications locations"},
		{"journal", accountingToken, listsToken, "contacts tax-codes classifications locations funds"},
		{"expenses", vendorsToken, listsToken, "classifications locations"},
		{"customers", customersToken, listsToken, "payment-terms payment-methods tax-codes currencies"},
		{"vendors", vendorsToken, listsToken, "accounts payment-terms tax-codes currencies"},
	} {
		t.Run(tc.purpose, func(t *testing.T) {
			for _, kind := range strings.Fields(tc.options) {
				path := base + "/form-options/" + tc.purpose + "/" + kind
				switch tc.purpose {
				case "bills", "budgets", "expenses":
					path = base + "/" + tc.purpose + "/options?picker=" + kind
				case "inventory-settings":
					path = base + "/settings/inventory?picker=" + kind
				}
				res := f.doAs(t, tc.token, http.MethodGet, path, "", nil, http.StatusOK)
				if strings.Contains(res.Body.String(), "Other company marker") {
					t.Fatalf("cross-company option in %s: %s", path, res.Body)
				}
				var response struct {
					Items []map[string]any
				}
				if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || response.Items == nil {
					t.Fatalf("invalid response for %s: %s (%v)", path, res.Body, err)
				}
				for _, item := range response.Items {
					for _, forbidden := range []string{"balance_cents", "has_activity", "description", "billing_line1", "tax_number", "notes"} {
						if _, present := item[forbidden]; present && !(kind == "items" && forbidden == "description") {
							t.Fatalf("unexpected field %q in %s: %s", forbidden, path, res.Body)
						}
					}
				}
				f.doAs(t, tc.denied, http.MethodGet, path, "", nil, http.StatusForbidden)
			}
		})
	}

	for _, statement := range []string{"income-statement", "balance-sheet", "cash-flow"} {
		path := base + "/reports/" + statement + "/sections?picker=accounts"
		f.doAs(t, reportsToken, http.MethodGet, path, "", nil, http.StatusOK)
		f.doAs(t, accountingToken, http.MethodGet, path, "", nil, http.StatusForbidden)
	}
	t.Run("page-loads", func(t *testing.T) {
		for _, tc := range []struct {
			member, denied, paths string
		}{
			{vendorsToken, customersToken, "/expenses /expenses/options /bills /bills/options"},
			{employeesToken, vendorsToken, "/reimbursements /reimbursements/options"},
			{customersToken, employeesToken, "/invoices /invoices/options /credit-memos /credit-memos/options /customer-receipts /customer-receipts/options /membership-members /membership-members/options"},
			{fundraisingToken, customersToken, "/donations /donations/options /grants /grants/options"},
			{listsToken, customersToken, "/membership-levels /membership-levels/options"},
			{payrollToken, employeesToken, "/payroll/pay-runs /payroll/cheques /payroll/profiles /payroll/profile-options /payroll/time-entries /payroll/time-entry-options /payroll/time-off-policies"},
			{reportsToken, accountingToken, "/reports /reports/memorized /reports/memorized-groups /reports/favorites /reports/email-schedules /budgets /budgets/options /tax-returns /tax-returns/options"},
			{inboxToken, documentsToken, "/inbox"},
			{documentsToken, inboxToken, "/documents /documents/attached"},
			{settingsToken, listsToken, "/settings/inventory /invoice-settings /payroll-settings /currencies"},
		} {
			for _, path := range strings.Fields(tc.paths) {
				f.doAs(t, tc.member, http.MethodGet, base+path, "", nil, http.StatusOK)
				f.doAs(t, tc.denied, http.MethodGet, base+path, "", nil, http.StatusForbidden)
			}
		}
		for _, path := range []string{"/dashboard", "/navigation", "/features", "/search?q=Local"} {
			f.doAs(t, vendorsToken, http.MethodGet, base+path, "", nil, http.StatusOK)
			f.doAs(t, vendorsToken, http.MethodGet, web.APIPrefix+"/companies/other-fixture"+path, "", nil, http.StatusNotFound)
		}
	})

	t.Run("tax-side", func(t *testing.T) {
		cases := []struct{ path, token, want, omit string }{
			{"/bills/options?picker=tax-codes", vendorsToken, "BUY", "SALE"},
			{"/form-options/estimates/tax-codes", customersToken, "SALE", "BUY"},
			{"/recurring-documents/options?kind=bill", customersToken, "BUY", "SALE"},
			{"/recurring-documents/options?kind=invoice", vendorsToken, "SALE", "BUY"},
		}
		for _, tc := range cases {
			got := f.doAs(t, tc.token, http.MethodGet, base+tc.path, "", nil, http.StatusOK)
			if !strings.Contains(got.Body.String(), `"code":"`+tc.want+`"`) ||
				strings.Contains(got.Body.String(), `"code":"`+tc.omit+`"`) {
				t.Fatalf("%s: incorrect tax choices %s", tc.path, got.Body)
			}
		}
	})
	t.Run("saved-document", func(t *testing.T) {
		local, err := f.app.FindFirstRecordByData("contacts", "public_id", 81)
		if err != nil {
			t.Fatal(err)
		}
		foreign, err := f.app.FindFirstRecordByData("contacts", "public_id", 82)
		if err != nil {
			t.Fatal(err)
		}
		inactive, err := f.app.FindFirstRecordByData("accounts", "code", "1500")
		if err != nil {
			t.Fatal(err)
		}
		baseBill := func(id int, company, contact, billType string) string {
			t.Helper()
			return saveJournalRouteRecord(t, f.app, "bills", map[string]any{
				"company": company, "public_id": id, "contact": contact, "bill_type": billType, "bill_no": fmt.Sprintf("BILL-%d", id),
				"bill_date": "2026-05-01", "due_date": "2026-05-30", "status": "draft",
			}).Id
		}
		bill := baseBill(201, company.Id, local.Id, "vendor")
		baseBill(202, f.otherCompany.Id, foreign.Id, "vendor")
		baseBill(203, company.Id, local.Id, "employee_reimbursement")
		saveJournalRouteRecord(t, f.app, "bill_lines", map[string]any{
			"company": company.Id, "public_id": 301, "bill": bill, "account": inactive.Id,
			"description": "Saved amount", "quantity": "1.0000", "unit_price_cents": 1000, "line_total_cents": 1000,
		})
		path := base + "/bills/options?picker=accounts"
		create := f.doAs(t, vendorsToken, http.MethodGet, path, "", nil, http.StatusOK)
		edit := f.doAs(t, vendorsToken, http.MethodGet, path+"&editing_id=201", "", nil, http.StatusOK)
		if strings.Contains(create.Body.String(), "Archived equipment") || !strings.Contains(edit.Body.String(), "Archived equipment") ||
			!strings.Contains(edit.Body.String(), "City tax") || strings.Contains(edit.Body.String(), "Former tax") {
			t.Fatalf("new = %s; saved = %s", create.Body, edit.Body)
		}
		f.doAs(t, vendorsToken, http.MethodGet, path+"&editing_id=202", "", nil, http.StatusNotFound)
		f.doAs(t, vendorsToken, http.MethodGet, path+"&editing_id=203", "", nil, http.StatusNotFound)
	})

	t.Run("selected-payee", func(t *testing.T) {
		path := base + "/cheques/payee-defaults?payee_id="
		valid := f.doAs(t, bankToken, http.MethodGet, path+"81", "", nil, http.StatusOK)
		if !strings.Contains(valid.Body.String(), "Billing default") || strings.Contains(valid.Body.String(), "Private notes") {
			t.Fatalf("selected cheque payee defaults = %s", valid.Body)
		}
		f.doAs(t, accountingToken, http.MethodGet, path+"81", "", nil, http.StatusForbidden)
		f.doAs(t, bankToken, http.MethodGet, path+"82", "", nil, http.StatusNotFound)
	})

	t.Run("lists", func(t *testing.T) {
		taxAccountPath := base + "/settings/lists/tax-agencies/account-options"
		f.doAs(t, accountingToken, http.MethodGet, taxAccountPath, "", nil, http.StatusForbidden)
		active := f.doAs(t, listsToken, http.MethodGet, taxAccountPath, "", nil, http.StatusOK)
		if !strings.Contains(active.Body.String(), "City tax") || strings.Contains(active.Body.String(), "Former tax") ||
			strings.Contains(active.Body.String(), "Vendor payables") || strings.Contains(active.Body.String(), "Other company marker") {
			t.Fatalf("tax payable choices: %s", active.Body)
		}
		former, err := f.app.FindFirstRecordByData("accounts", "code", "2302")
		if err != nil {
			t.Fatal(err)
		}
		saveJournalRouteRecord(t, f.app, "tax_agencies", map[string]any{
			"company": company.Id, "public_id": 14, "name": "Old agency", "liability_account": former.Id,
		})
		other, err := f.app.FindFirstRecordByData("accounts", "code", "2300")
		if err != nil {
			t.Fatal(err)
		}
		saveJournalRouteRecord(t, f.app, "tax_agencies", map[string]any{
			"company": f.otherCompany.Id, "public_id": 15, "name": "Foreign agency", "liability_account": other.Id,
		})
		edit := f.doAs(t, listsToken, http.MethodGet, taxAccountPath+"?editing_id=14", "", nil, http.StatusOK)
		if !strings.Contains(edit.Body.String(), "Former tax") || !strings.Contains(edit.Body.String(), "City tax") {
			t.Fatalf("expected saved and active payable choices: %s", edit.Body)
		}
		f.doAs(t, listsToken, http.MethodGet, taxAccountPath+"?editing_id=15", "", nil, http.StatusNotFound)
		saved := f.doAs(t, listsToken, http.MethodPost, base+"/reference-lists/tax-agencies",
			`{"name":"Auto agency","is_active":true}`, nil, http.StatusCreated)
		if strings.Contains(saved.Body.String(), `"payable_account_id":62`) || strings.Contains(saved.Body.String(), `"payable_account_id":64`) ||
			strings.Contains(saved.Body.String(), `"payable_account_id":0`) {
			t.Fatalf("blank payable choice reused an existing account: %s", saved.Body)
		}
		equipment, err := f.app.FindFirstRecordByData("accounts", "code", "1500")
		if err != nil {
			t.Fatal(err)
		}
		saveJournalRouteRecord(t, f.app, "asset_categories", map[string]any{
			"company": company.Id, "public_id": 110, "name": "Retired fleet", "asset_account": equipment.Id,
		})
		saveJournalRouteRecord(t, f.app, "items", map[string]any{
			"company": company.Id, "public_id": 111, "name": "Labour", "type": "service", "is_active": true, "expense_account": equipment.Id,
		})
		for path, id := range map[string]string{"asset-categories": "110", "items": "111"} {
			path = base + "/settings/lists/" + path + "/account-options"
			new := f.doAs(t, listsToken, http.MethodGet, path, "", nil, http.StatusOK)
			edit := f.doAs(t, listsToken, http.MethodGet, path+"?editing_id="+id, "", nil, http.StatusOK)
			if strings.Contains(new.Body.String(), "Archived equipment") || !strings.Contains(edit.Body.String(), "Archived equipment") {
				t.Fatalf("%s: edit = %s, create = %s", path, edit.Body, new.Body)
			}
		}

		for _, kind := range []string{"payment-terms", "payment-methods", "tax-agencies", "tax-codes", "classifications", "locations", "funds", "tax-authorities", "items", "asset-categories", "item-categories"} {
			path := base + "/reference-lists/" + kind
			f.doAs(t, listsToken, http.MethodGet, path, "", nil, http.StatusOK)
			for _, token := range []string{accountingToken, settingsToken, inventoryToken, vendorsToken, customersToken} {
				f.doAs(t, token, http.MethodGet, path, "", nil, http.StatusForbidden)
			}
		}
	})
	t.Run("feature-availability", func(t *testing.T) {
		company.Set("features_payroll", false)
		if err := f.app.Save(company); err != nil {
			t.Fatal(err)
		}
		f.doAs(t, payrollToken, http.MethodGet, base+"/form-options/pay-runs/accounts", "", nil, http.StatusNotFound)
		saveJournalRouteRecord(t, f.app, "site_settings", map[string]any{
			"key": access.SiteSettingDisabledSections, "value": []string{"banking"},
		})
		f.doAs(t, bankToken, http.MethodGet, base+"/form-options/cheques/accounts", "", nil, http.StatusNotFound)
	})
}
