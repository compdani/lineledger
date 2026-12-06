package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	customersURL = "/api/v1/customers"
	vendorsURL   = "/api/v1/vendors"
	employeesURL = "/api/v1/employees"
)

func TestContactDefaultsBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	col, err := app.FindCollectionByNameOrId(ledger.CollectionContacts)
	if err != nil {
		t.Fatal(err)
	}
	assertContactDefaults(t, app, col)
}

func assertContactDefaults(t *testing.T, app core.App, col *core.Collection) {
	t.Helper()
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("contacts must keep every native API rule nil")
	}
	for _, name := range []string{"first_name", "last_name", "phone", "tax_number", "billing_city", "billing_region", "billing_postal_code", "shipping_city", "shipping_region", "shipping_postal_code"} {
		field, ok := col.Fields.GetByName(name).(*core.TextField)
		if !ok || field.Max != 255 {
			t.Fatalf("%s max = %#v", name, col.Fields.GetByName(name))
		}
	}
	country, ok := col.Fields.GetByName("billing_country").(*core.TextField)
	if !ok || country.Max != 8 {
		t.Fatalf("billing_country = %#v", col.Fields.GetByName("billing_country"))
	}
	accountNo, ok := col.Fields.GetByName("account_no").(*core.TextField)
	if !ok || accountNo.Required || accountNo.Max != 100 {
		t.Fatalf("account_no = %#v", col.Fields.GetByName("account_no"))
	}
	for _, name := range []string{"invoice_emails_enabled", "reminder_emails_enabled"} {
		field, ok := col.Fields.GetByName(name).(*core.BoolField)
		if !ok || field.Required {
			t.Fatalf("%s = %#v", name, col.Fields.GetByName(name))
		}
	}
	termsCol, err := app.FindCollectionByNameOrId("payment_terms")
	if err != nil {
		t.Fatal(err)
	}
	taxCol, err := app.FindCollectionByNameOrId("tax_codes")
	if err != nil {
		t.Fatal(err)
	}
	accountsCol, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatal(err)
	}
	assertContactRelation(t, col, "default_terms", termsCol.Id, "idx_contacts_company_default_terms")
	assertContactRelation(t, col, "default_tax_code", taxCol.Id, "idx_contacts_company_default_tax_code")
	assertContactRelation(t, col, "default_income_account", accountsCol.Id, "idx_contacts_company_default_income_account")
	assertContactRelation(t, col, "default_expense_account", accountsCol.Id, "idx_contacts_company_default_expense_account")
}

func assertContactRelation(t *testing.T, col *core.Collection, name, collectionID, index string) {
	t.Helper()
	field, ok := col.Fields.GetByName(name).(*core.RelationField)
	if !ok || field.Required || field.CascadeDelete || field.MaxSelect != 1 || field.CollectionId != collectionID {
		t.Fatalf("%s = %#v", name, col.Fields.GetByName(name))
	}
	if !contactHasIndex(col, index) {
		t.Fatalf("missing index %s in %#v", index, col.Indexes)
	}
}

func contactHasIndex(col *core.Collection, name string) bool {
	for _, raw := range col.Indexes {
		if strings.Contains(raw, name) {
			return true
		}
	}
	return false
}

func TestContactsCRUDMatchesV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["purchases:write","sales:read"]`)
	reader := a.issue(a.path, a.token, `["purchases:read"]`)
	sales := a.issue(a.path, a.token, `["sales:write"]`)

	createRes := a.request(http.MethodPost, vendorsURL, writer.Plaintext, "",
		`{"display_name":" Acme Supply ","company_name":"Acme","email":"ap@acme.test","invoice_emails_enabled":"1"}`, 201)
	created := readData[contactResource](t, createRes)
	if created.ID != 1 || created.DisplayName != "Acme Supply" || created.CompanyName == nil || *created.CompanyName != "Acme" ||
		!created.IsVendor || created.IsCustomer || created.IsEmployee || !created.InvoiceEmailsEnabled || created.ReminderEmailsEnabled ||
		created.Email == nil || *created.Email != "ap@acme.test" || created.CreatedAt == nil ||
		created.DefaultTermsID != nil || created.BillingAddress.Line1 != nil {
		t.Fatalf("unexpected create: %+v", created)
	}
	if _, err := time.Parse(time.RFC3339, *created.CreatedAt); err != nil {
		t.Fatalf("created_at is not ISO-8601: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(createRes.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data := raw["data"].(map[string]any)
	for _, key := range []string{
		"id", "display_name", "company_name", "first_name", "last_name", "email", "phone", "tax_number",
		"is_customer", "is_vendor", "is_employee", "invoice_emails_enabled", "reminder_emails_enabled",
		"billing_address", "shipping_address", "default_terms_id", "default_tax_code_id",
		"default_income_account_id", "notes", "created_at",
	} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	for _, key := range []string{"updated_at", "account_no", "is_active", "default_expense_account_id"} {
		if _, ok := data[key]; ok {
			t.Fatalf("response included %s", key)
		}
	}

	stored, err := a.app.FindFirstRecordByFilter(ledger.CollectionContacts, "public_id = 1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.GetBool("is_active") || stored.GetString("account_no") != "" {
		t.Fatalf("create defaults = active %v account %q", stored.GetBool("is_active"), stored.GetString("account_no"))
	}

	shown := readData[contactResource](t, a.request(http.MethodGet, vendorsURL+"/1", reader.Plaintext, "", "", 200))
	if shown.DisplayName != "Acme Supply" || !shown.IsVendor {
		t.Fatalf("unexpected show: %+v", shown)
	}
	listRes := a.request(http.MethodGet, vendorsURL+"?search=acme&per_page=10&sort=display_name&direction=asc", reader.Plaintext, "", "", 200)
	var list struct {
		Data  []contactResource `json:"data"`
		Links pageLinks         `json:"links"`
		Meta  pageMeta          `json:"meta"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != 1 || list.Meta.Total != 1 || list.Links.First == nil {
		t.Fatalf("unexpected list: %+v", list)
	}
	a.request(http.MethodGet, customersURL+"/1", sales.Plaintext, "", "", 404)
	a.request(http.MethodGet, customersURL, sales.Plaintext, "", "", 200)

	updated := readData[contactResource](t, a.request(http.MethodPatch, vendorsURL+"/1", writer.Plaintext, "",
		`{"display_name":"Acme Supplies Inc","is_customer":false}`, 200))
	if updated.DisplayName != "Acme Supplies Inc" || updated.CompanyName != nil || updated.Email != nil ||
		!updated.IsVendor || updated.IsCustomer || !updated.InvoiceEmailsEnabled {
		t.Fatalf("update cleared a preserved flag or a supplied role: %+v", updated)
	}

	a.request(http.MethodPost, vendorsURL, reader.Plaintext, "", `{"display_name":"Blocked"}`, 403)
	a.request(http.MethodPost, vendorsURL, sales.Plaintext, "", `{"display_name":"Blocked"}`, 403)
	a.request(http.MethodGet, "/api/collections/"+ledger.CollectionContacts+"/records", a.token, "", "", 403)

	a.request(http.MethodDelete, vendorsURL+"/1", writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, vendorsURL+"/1", reader.Plaintext, "", "", 404)
	var deletedAt string
	if err := a.app.DB().NewQuery("SELECT deleted_at FROM contacts WHERE public_id = 1").Row(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if deletedAt == "" {
		t.Fatal("delete removed the row or left deleted_at empty")
	}
	recreated := readData[contactResource](t, a.request(http.MethodPost, vendorsURL, writer.Plaintext, "",
		`{"display_name":"Replacement"}`, 201))
	if recreated.ID == 1 || !recreated.IsVendor || recreated.InvoiceEmailsEnabled {
		t.Fatalf("soft delete reused an id or ignored defaults: %+v", recreated)
	}

	var createdAudit int
	if err := a.app.DB().NewQuery(
		"SELECT COUNT(*) FROM " + audit.CollectionAuditRows + " WHERE action = {:action} AND resource_id = {:id}",
	).Bind(dbx.Params{"action": "contact.created", "id": stored.Id}).Row(&createdAudit); err != nil {
		t.Fatal(err)
	}
	if createdAudit != 1 {
		t.Fatalf("contact.created audit rows = %d", createdAudit)
	}
}

func TestContactRolesStayIndependent(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales:write","purchases:write"]`)
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 88001, "company": a.company.Id, "display_name": "Both Roles",
		"is_customer": true, "is_vendor": true, "is_employee": false, "is_active": true,
	})
	employee := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 88002, "company": a.company.Id, "display_name": "Payroll",
		"is_customer": false, "is_vendor": false, "is_employee": true, "is_active": true,
	})
	quickBooks := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 88003, "company": a.company.Id, "display_name": "QB Customer",
		"company_name": "Imported", "email": "qb@example.test",
		"is_customer": true, "is_active": true,
	})

	customer := readData[contactResource](t, a.request(http.MethodGet, customersURL+"/88001", writer.Plaintext, "", "", 200))
	vendor := readData[contactResource](t, a.request(http.MethodGet, vendorsURL+"/88001", writer.Plaintext, "", "", 200))
	if !customer.IsCustomer || !customer.IsVendor || !vendor.IsCustomer || !vendor.IsVendor {
		t.Fatalf("shared contact lost a role: customer %+v vendor %+v", customer, vendor)
	}
	a.request(http.MethodGet, employeesURL+"/88001", writer.Plaintext, "", "", 404)
	listed := readData[[]contactResource](t, a.request(http.MethodGet, customersURL+"?search=qb@example.test", writer.Plaintext, "", "", 200))
	if len(listed) != 1 || listed[0].ID != quickBooks.GetInt64("public_id") || listed[0].CompanyName == nil {
		t.Fatalf("quickbooks customer missing from search: %+v", listed)
	}

	renamed := readData[contactResource](t, a.request(http.MethodPatch, vendorsURL+"/88001", writer.Plaintext, "",
		`{"display_name":"Both Roles Ltd","is_customer":false,"is_employee":true}`, 200))
	if renamed.DisplayName != "Both Roles Ltd" || !renamed.IsCustomer || !renamed.IsVendor || renamed.IsEmployee {
		t.Fatalf("role update changed the other flags: %+v", renamed)
	}
	a.request(http.MethodPatch, customersURL+"/88002", writer.Plaintext, "", `{"display_name":"Renamed"}`, 404)
	fresh, err := a.app.FindRecordById(ledger.CollectionContacts, employee.Id)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.GetString("display_name") != "Payroll" || fresh.GetBool("is_customer") {
		t.Fatalf("wrong-role update changed the employee: %s customer=%v", fresh.GetString("display_name"), fresh.GetBool("is_customer"))
	}

	a.request(http.MethodDelete, customersURL+"/88001", writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, vendorsURL+"/88001", writer.Plaintext, "", "", 404)
	a.request(http.MethodGet, employeesURL+"/88002", writer.Plaintext, "", "", 200)
}

func TestContactDefaultsAndValidation(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales:write","purchases:write"]`)
	other := a.createCompany("other-co")
	income := a.contactAccount(a.company.Id, 701, "4000", "Sales", "income", "income", "credit", true)
	expense := a.contactAccount(a.company.Id, 702, "6000", "Supplies", "expense", "expense", "debit", true)
	inactiveIncome := a.contactAccount(a.company.Id, 703, "4100", "Old Sales", "income", "income", "credit", false)
	asset := a.contactAccount(a.company.Id, 704, "1000", "Bank", "asset", "bank", "debit", true)
	foreign := a.contactAccount(other.Id, 705, "4000", "Foreign Sales", "income", "income", "credit", true)
	terms := a.save("payment_terms", map[string]any{
		"public_id": int64(31), "company": a.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	inactiveTerms := a.save("payment_terms", map[string]any{
		"public_id": int64(32), "company": a.company.Id, "name": "Retired", "days": 0, "is_active": false,
	})
	tax := a.save("tax_codes", map[string]any{
		"public_id": int64(41), "company": a.company.Id, "code": "HST", "name": "HST",
		"rate": "13", "is_active": true, "applies_to": "both",
	})

	body := fmt.Sprintf(`{
		"display_name":"Buyer",
		"account_no":"C-100",
		"is_active":false,
		"billing_address":{"line1":"1 Main","country":"CA"},
		"default_terms_id":31,
		"default_tax_code_id":41,
		"default_income_account_id":%d,
		"default_expense_account_id":%d
	}`, income.GetInt64("public_id"), expense.GetInt64("public_id"))
	created := readData[contactResource](t, a.request(http.MethodPost, customersURL, writer.Plaintext, "", body, 201))
	if created.DefaultTermsID == nil || *created.DefaultTermsID != terms.GetInt64("public_id") ||
		created.DefaultTaxCodeID == nil || *created.DefaultTaxCodeID != tax.GetInt64("public_id") ||
		created.DefaultIncomeAccount == nil || *created.DefaultIncomeAccount != income.GetInt64("public_id") ||
		created.BillingAddress.Country == nil || *created.BillingAddress.Country != "CA" ||
		created.BillingAddress.Line1 == nil || *created.BillingAddress.Line1 != "1 Main" {
		t.Fatalf("defaults not projected: %+v", created)
	}
	stored, err := a.app.FindFirstRecordByFilter(ledger.CollectionContacts, "public_id = {:id}", dbx.Params{"id": created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetBool("is_active") || stored.GetString("account_no") != "C-100" || stored.GetString("default_expense_account") != expense.Id {
		t.Fatalf("write-only fields = active %v account %q expense %q", stored.GetBool("is_active"), stored.GetString("account_no"), stored.GetString("default_expense_account"))
	}

	kept := readData[contactResource](t, a.request(http.MethodPatch, customersURL+"/"+fmt.Sprint(created.ID), writer.Plaintext, "",
		`{"display_name":"Buyer"}`, 200))
	if kept.DefaultTermsID != nil || kept.BillingAddress.Line1 != nil || kept.IsCustomer != true {
		t.Fatalf("omitted fields were kept: %+v", kept)
	}
	reloaded, err := a.app.FindRecordById(ledger.CollectionContacts, stored.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetBool("is_active") || reloaded.GetString("account_no") != "" || reloaded.GetString("default_expense_account") != "" {
		t.Fatalf("omitted write-only fields were kept: active %v account %q expense %q", reloaded.GetBool("is_active"), reloaded.GetString("account_no"), reloaded.GetString("default_expense_account"))
	}

	invalid := a.request(http.MethodPost, customersURL, writer.Plaintext, "", fmt.Sprintf(`{
		"display_name":" ",
		"email":"not-an-email",
		"billing_address":{"country":"CAN"},
		"default_terms_id":%d,
		"default_income_account_id":%d,
		"default_expense_account_id":%d
	}`, inactiveTerms.GetInt64("public_id"), inactiveIncome.GetInt64("public_id"), asset.GetInt64("public_id")), 422)
	var payload struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(invalid.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(payload.Message, " (and 5 more errors)") ||
		len(payload.Errors["display_name"]) == 0 || len(payload.Errors["email"]) == 0 ||
		len(payload.Errors["billing_address.country"]) == 0 || len(payload.Errors["default_terms_id"]) == 0 ||
		len(payload.Errors["default_income_account_id"]) == 0 || len(payload.Errors["default_expense_account_id"]) == 0 {
		t.Fatalf("unexpected validation: %+v", payload)
	}
	a.request(http.MethodPost, customersURL, writer.Plaintext, "", fmt.Sprintf(
		`{"display_name":"Foreign","default_income_account_id":%d}`, foreign.GetInt64("public_id")), 422)
	a.request(http.MethodGet, customersURL+"/"+fmt.Sprint(foreign.GetInt64("public_id")), writer.Plaintext, "", "", 404)

	longName := strings.Repeat("N", 200)
	long := readData[contactResource](t, a.request(http.MethodPost, employeesURL, writer.Plaintext, "",
		`{"display_name":"Employee","first_name":"`+longName+`"}`, 201))
	if long.FirstName == nil || *long.FirstName != longName || !long.IsEmployee {
		t.Fatalf("rest-length first name rejected: %+v", long)
	}
}

func (a *apiTest) contactAccount(companyID string, publicID int64, code, name, typ, subtype, normal string, active bool) *core.Record {
	a.t.Helper()
	return a.save(ledger.CollectionAccounts, map[string]any{
		"public_id": publicID, "company": companyID, "code": code, "name": name,
		"type": typ, "subtype": subtype, "normal_balance": normal,
		"is_active": active, "balance_cents": int64(0),
	})
}

func TestContactRoutesUseTheirOwnSections(t *testing.T) {
	a := newAPITest(t)
	reader := a.issue(a.path, a.token, `["sales:read","purchases:read"]`)
	a.save("site_settings", map[string]any{
		"key": access.SiteSettingDisabledSections, "enabled": true,
		"value": []string{string(auth.SectionAccounting), string(auth.SectionVendors)},
	})
	a.request(http.MethodGet, customersURL, reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodGet, vendorsURL, reader.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodGet, employeesURL, reader.Plaintext, "", "", http.StatusOK)
}

func TestContactMachineWritesRespectSharedLease(t *testing.T) {
	a := newAPITest(t)
	customers := a.issue(a.path, a.token, `["customers:write"]`)
	vendors := a.issue(a.path, a.token, `["vendors:write"]`)
	employees := a.issue(a.path, a.token, `["employees:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreignKey := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["customers:write","vendors:write","employees:write"]`)

	shared := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(88101), "company": a.company.Id, "display_name": "All Roles",
		"is_customer": true, "is_vendor": true, "is_employee": true, "is_active": true,
	})
	employeeOnly := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(88102), "company": a.company.Id, "display_name": "Payroll Only",
		"is_customer": false, "is_vendor": false, "is_employee": true, "is_active": true,
	})
	vendorOnly := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(88103), "company": a.company.Id, "display_name": "Supplier Only",
		"is_customer": false, "is_vendor": true, "is_employee": false, "is_active": true,
	})
	foreign := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(88104), "company": other.Id, "display_name": "Foreign",
		"is_customer": true, "is_vendor": true, "is_employee": true, "is_active": true,
	})

	sharedPath := func(base string) string { return fmt.Sprintf("%s/%d", base, shared.GetInt64("public_id")) }
	employeePath := fmt.Sprintf("%s/%d", employeesURL, employeeOnly.GetInt64("public_id"))
	vendorPath := fmt.Sprintf("%s/%d", vendorsURL, vendorOnly.GetInt64("public_id"))
	renamed := `{"display_name":"Renamed"}`
	employeeMessage := "This employee is being edited by someone else in LineLedger. Try again shortly."
	vendorMessage := "This vendor is being edited by someone else in LineLedger. Try again shortly."

	sharedToken := leaseStaffRecord(t, a, editlock.ResourceContacts, shared.Id, "employee")
	employeeToken := leaseStaffRecord(t, a, editlock.ResourceContacts, employeeOnly.Id, "employee")
	vendorToken := leaseStaffRecord(t, a, editlock.ResourceContacts, vendorOnly.Id, "vendor")
	sharedVersion := contactLeaseVersion(t, a, shared.Id)
	employeeVersion := contactLeaseVersion(t, a, employeeOnly.Id)

	for _, path := range []string{sharedPath(customersURL), sharedPath(vendorsURL), sharedPath(employeesURL)} {
		for _, method := range []string{http.MethodPut, http.MethodPatch} {
			key := customers.Plaintext
			switch path {
			case sharedPath(vendorsURL):
				key = vendors.Plaintext
			case sharedPath(employeesURL):
				key = employees.Plaintext
			}
			assertMachineLocked(t, a, method, path, key, renamed, employeeMessage, sharedToken)
		}
	}
	assertMachineLocked(t, a, http.MethodDelete, sharedPath(customersURL), customers.Plaintext, "", employeeMessage, sharedToken)
	assertMachineLocked(t, a, http.MethodDelete, sharedPath(vendorsURL), vendors.Plaintext, "", employeeMessage, sharedToken)
	assertMachineLocked(t, a, http.MethodDelete, sharedPath(employeesURL), employees.Plaintext, "", employeeMessage, sharedToken)
	assertMachineLocked(t, a, http.MethodPatch, sharedPath(customersURL), customers.Plaintext, `{"display_name":""}`, employeeMessage, sharedToken)

	a.request(http.MethodPatch, sharedPath(vendorsURL), customers.Plaintext, "", renamed, http.StatusForbidden)
	a.request(http.MethodPatch, sharedPath(employeesURL), vendors.Plaintext, "", renamed, http.StatusForbidden)
	a.request(http.MethodPatch, sharedPath(customersURL), employees.Plaintext, "", renamed, http.StatusForbidden)
	for _, path := range []string{sharedPath(customersURL), sharedPath(vendorsURL), sharedPath(employeesURL)} {
		a.request(http.MethodPatch, path, foreignKey.Plaintext, "", renamed, http.StatusNotFound)
		a.request(http.MethodDelete, path, foreignKey.Plaintext, "", "", http.StatusNotFound)
	}
	a.request(http.MethodPatch, customersURL+"/"+fmt.Sprint(foreign.GetInt64("public_id")), customers.Plaintext, "", renamed, http.StatusNotFound)

	a.request(http.MethodPatch, customersURL+"/"+fmt.Sprint(employeeOnly.GetInt64("public_id")), customers.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodPatch, vendorsURL+"/"+fmt.Sprint(employeeOnly.GetInt64("public_id")), vendors.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodPatch, customersURL+"/"+fmt.Sprint(vendorOnly.GetInt64("public_id")), customers.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodDelete, customersURL+"/"+fmt.Sprint(employeeOnly.GetInt64("public_id")), customers.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, employeePath, employees.Plaintext, renamed, employeeMessage, employeeToken)
	assertMachineLocked(t, a, http.MethodPatch, vendorPath, vendors.Plaintext, renamed, vendorMessage, vendorToken)
	if contactLeaseVersion(t, a, shared.Id) != sharedVersion || contactLeaseVersion(t, a, employeeOnly.Id) != employeeVersion {
		t.Fatal("a refused or wrong-role request bumped the contact lease")
	}
	for _, id := range []string{shared.Id, employeeOnly.Id, vendorOnly.Id} {
		row, err := a.app.FindRecordById(ledger.CollectionContacts, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("display_name") == "Renamed" || row.GetString("deleted_at") != "" {
			t.Fatalf("locked contact changed: %s deleted=%q", row.GetString("display_name"), row.GetString("deleted_at"))
		}
	}

	created := readData[contactResource](t, a.request(http.MethodPost, customersURL, customers.Plaintext, "",
		`{"display_name":"Brand New"}`, 201))
	if created.ID == shared.GetInt64("public_id") || !created.IsCustomer {
		t.Fatalf("create was guarded by the contact lease: %+v", created)
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, sharedToken), 204)
	updated := readData[contactResource](t, a.request(http.MethodPatch, sharedPath(customersURL), customers.Plaintext, "", renamed, 200))
	if updated.DisplayName != "Renamed" || !updated.IsCustomer || !updated.IsVendor || !updated.IsEmployee {
		t.Fatalf("update after release = %+v", updated)
	}
	a.request(http.MethodDelete, sharedPath(vendorsURL), vendors.Plaintext, "", "", 204)
	a.request(http.MethodGet, sharedPath(employeesURL), employees.Plaintext, "", "", 404)
	a.request(http.MethodGet, employeePath, employees.Plaintext, "", "", 200)
}

// TestContactCurrencyStaysOutOfV1Shape pins the Laravel v1 contract: the
// Store/UpdateContactRequest and ContactResource do not expose
// contacts.currency_code, so v1 responses keep their previous keys while
// writes leave a staff-assigned currency untouched.
func TestContactCurrencyStaysOutOfV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales:write","purchases:write"]`)
	a.save(ledger.CollectionCompanyCurrencies, map[string]any{
		"company": a.company.Id, "currency_code": "USD", "is_home": false, "is_active": true,
	})

	assertNoCurrencyKey := func(body []byte) {
		t.Helper()
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		data, ok := raw["data"].(map[string]any)
		if !ok {
			t.Fatalf("response data = %#v", raw["data"])
		}
		if _, exists := data["currency_code"]; exists {
			t.Fatalf("v1 contact response exposed currency_code: %s", body)
		}
	}

	vendor := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(88201), "company": a.company.Id, "display_name": "Staff USD Vendor",
		"currency_code": "USD", "is_vendor": true, "is_active": true,
	})
	path := fmt.Sprintf("%s/%d", vendorsURL, vendor.GetInt64("public_id"))
	showRes := a.request(http.MethodGet, path, writer.Plaintext, "", "", 200)
	assertNoCurrencyKey(showRes.Body.Bytes())

	createdRes := a.request(http.MethodPost, vendorsURL, writer.Plaintext, "",
		`{"display_name":"API Created","currency_code":"EUR"}`, 201)
	assertNoCurrencyKey(createdRes.Body.Bytes())
	created := readData[contactResource](t, createdRes)
	createdRec, err := a.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if createdRec.GetString("currency_code") != "" {
		t.Fatalf("v1 create stored unsolicited currency %q", createdRec.GetString("currency_code"))
	}

	updatedRes := a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"display_name":"Staff Vendor Renamed","currency_code":"EUR"}`, 200)
	assertNoCurrencyKey(updatedRes.Body.Bytes())
	reloaded, err := a.app.FindRecordById(ledger.CollectionContacts, vendor.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetString("display_name") != "Staff Vendor Renamed" || reloaded.GetString("currency_code") != "USD" {
		t.Fatalf("v1 update name=%q currency=%q", reloaded.GetString("display_name"), reloaded.GetString("currency_code"))
	}

	// The currency is locked once transactions exist; the role API still edits
	// names and keeps the stored vendor default available to SaveBill.
	a.save(ledger.CollectionInvoices, map[string]any{
		"public_id": int64(88202), "company": a.company.Id, "contact": vendor.Id,
		"invoice_no": "INV-V1-CURRENCY", "invoice_date": "2026-03-01", "due_date": "2026-03-31",
		"status": "draft", "subtotal_cents": int64(100), "tax_cents": int64(0), "total_cents": int64(100),
	})
	lockedRes := a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"display_name":"Locked Vendor","currency_code":""}`, 200)
	assertNoCurrencyKey(lockedRes.Body.Bytes())
	locked, err := a.app.FindRecordById(ledger.CollectionContacts, vendor.Id)
	if err != nil {
		t.Fatal(err)
	}
	if locked.GetString("display_name") != "Locked Vendor" || locked.GetString("currency_code") != "USD" {
		t.Fatalf("locked v1 update name=%q currency=%q", locked.GetString("display_name"), locked.GetString("currency_code"))
	}
}

func contactLeaseVersion(t *testing.T, a *apiTest, recordID string) string {
	t.Helper()
	row, err := a.app.FindFirstRecordByFilter("edit_locks", "record_id = {:id}", dbx.Params{"id": recordID})
	if err != nil {
		t.Fatal(err)
	}
	return row.GetString("version")
}
