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
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const taxAgenciesURL = "/api/v1/tax-agencies"

func (a *apiTest) taxAgencyAccount(companyID string, publicID int64, code, name string) *core.Record {
	a.t.Helper()
	return a.save("accounts", map[string]any{
		"company": companyID, "public_id": publicID, "code": code, "name": name,
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit", "is_active": true,
	})
}

func (a *apiTest) taxAgencyRecord(publicID int64) *core.Record {
	a.t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(ledger.CollectionTaxAgencies,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": publicID})
	if err != nil {
		a.t.Fatal(err)
	}
	return rec
}

func TestTaxAgenciesCRUDMatchesV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	reader := a.issue(a.path, a.token, `["tax:read"]`)
	a.taxAgencyAccount(a.company.Id, 2200, "2200", "GST/HST Payable")

	body := fmt.Sprintf(`{"name":" Canada Revenue Agency ","registration_number":" 123456789RT0001 ","payable_account_id":%d}`, int64(2200))
	createRes := a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "", body, 201)
	created := readData[taxAgencyResource](t, createRes)
	if created.ID != 1 || created.Name != "Canada Revenue Agency" ||
		created.RegistrationNumber == nil || *created.RegistrationNumber != "123456789RT0001" ||
		created.PayableAccountID != 2200 || !created.IsActive || created.CreatedAt == nil {
		t.Fatalf("unexpected legacy shape: %+v", created)
	}
	if _, err := time.Parse(time.RFC3339, *created.CreatedAt); err != nil {
		t.Fatalf("created_at is not ISO-8601: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(createRes.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data := raw["data"].(map[string]any)
	for _, key := range []string{"id", "name", "registration_number", "payable_account_id", "is_active", "created_at"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	if _, ok := data["liability_account_id"]; ok {
		t.Fatal("response leaked the native relation name instead of the legacy key")
	}

	shown := readData[taxAgencyResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", taxAgenciesURL, created.ID), reader.Plaintext, "", "", 200))
	if shown.ID != created.ID || shown.Name != created.Name || shown.PayableAccountID != 2200 {
		t.Fatalf("unexpected show: %+v", shown)
	}

	listRes := a.request(http.MethodGet,
		taxAgenciesURL+"?search=123456789&per_page=10&sort=name&direction=asc",
		reader.Plaintext, "", "", 200)
	var list struct {
		Data  []taxAgencyResource `json:"data"`
		Links pageLinks           `json:"links"`
		Meta  pageMeta            `json:"meta"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != created.ID || list.Meta.Total != 1 ||
		list.Meta.CurrentPage != 1 || list.Meta.LastPage != 1 || list.Links.First == nil || list.Links.Last == nil {
		t.Fatalf("unexpected registration search list: %+v", list)
	}

	path := fmt.Sprintf("%s/%d", taxAgenciesURL, created.ID)
	updated := readData[taxAgencyResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Canada Revenue Agency","payable_account_id":"2200","is_active":"0"}`, 200))
	// Laravel's save action always rewrites registration_number, so omitting it
	// clears the value, and is_active is preserved when supplied.
	if updated.RegistrationNumber != nil || updated.IsActive || updated.PayableAccountID != 2200 {
		t.Fatalf("unexpected update: %+v", updated)
	}

	full := readData[taxAgencyResource](t, a.request(http.MethodPut, path, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"State Revenue","registration_number":null,"payable_account_id":%d,"is_active":true}`, int64(2200)), 200))
	if full.Name != "State Revenue" || full.RegistrationNumber != nil || !full.IsActive {
		t.Fatalf("unexpected full update: %+v", full)
	}

	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, reader.Plaintext, "", "", 404)

	recreated := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"State Revenue","payable_account_id":%d}`, int64(2200)), 201))
	if recreated.ID == created.ID {
		t.Fatal("hard delete reused the public-id sequence")
	}
	if recreated.RegistrationNumber != nil || !recreated.IsActive {
		t.Fatalf("minimal create did not use legacy defaults: %+v", recreated)
	}

	assertAudit(t, a.app, a.company.Id, auditActionTaxAgencyCreated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionTaxAgencyUpdated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionTaxAgencyDeleted, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
}

func TestTaxAgenciesValidationMatchesLegacyRequests(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	a.taxAgencyAccount(a.company.Id, 2200, "2200", "GST/HST Payable")

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-agencies:write"]`)
	a.taxAgencyAccount(other.Id, 9001, "2299", "Foreign Tax Payable")

	created := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"State Revenue","payable_account_id":%d}`, int64(2200)), 201))
	path := fmt.Sprintf("%s/%d", taxAgenciesURL, created.ID)

	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"payable_account_id":%d}`, int64(2200)), 422)); len(errors["name"]) == 0 {
		t.Fatal("missing name was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		`{"name":"No account"}`, 422)); len(errors["payable_account_id"]) == 0 {
		t.Fatal("missing payable account was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		`{"name":"Null account","payable_account_id":null}`, 422)); len(errors["payable_account_id"]) == 0 {
		t.Fatal("null payable account was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		`{"name":"Missing account","payable_account_id":9999}`, 422)); len(errors["payable_account_id"]) == 0 {
		t.Fatal("unknown payable account was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		`{"name":"Foreign account","payable_account_id":9001}`, 422)); len(errors["payable_account_id"]) == 0 {
		t.Fatal("cross-tenant payable account was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Numeric registration","payable_account_id":%d,"registration_number":123}`, int64(2200)), 422)); len(errors["registration_number"]) == 0 {
		t.Fatal("numeric registration_number was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Long registration","payable_account_id":%d,"registration_number":%q}`, int64(2200), strings.Repeat("x", 51)), 422)); len(errors["registration_number"]) == 0 {
		t.Fatal("over-length registration_number was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Bad active","payable_account_id":%d,"is_active":"nope"}`, int64(2200)), 422)); len(errors["is_active"]) == 0 {
		t.Fatal("invalid is_active was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"State Revenue","payable_account_id":%d}`, int64(2200)), 422)); len(errors["name"]) == 0 {
		t.Fatal("duplicate name was not rejected before the native unique index")
	}
	if errors := readValidation(t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"State Revenue","payable_account_id":null}`, 422)); len(errors["payable_account_id"]) == 0 {
		t.Fatal("update accepted a null payable account")
	}

	if _, err := a.app.FindFirstRecordByFilter(ledger.CollectionTaxAgencies,
		"company = {:company} && name = {:name}", dbx.Params{"company": other.Id, "name": "State Revenue"}); err == nil {
		t.Fatal("a rejected cross-tenant write created another company's record")
	}
	a.request(http.MethodGet, taxAgenciesURL, otherWriter.Plaintext, "", "", 200)
}

func TestTaxAgenciesListIsTenantScopedLiveAndPaginated(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	reader := a.issue(a.path, a.token, `["tax-agencies:read"]`)
	a.taxAgencyAccount(a.company.Id, 2200, "2200", "GST/HST Payable")

	create := func(name, registration string) taxAgencyResource {
		a.t.Helper()
		body := fmt.Sprintf(`{"name":%q,"registration_number":%q,"payable_account_id":%d}`, name, registration, int64(2200))
		return readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "", body, 201))
	}
	create("Zebra", "Z-1")
	create("Alpha", "A-1")
	create("Mango", "M-1")

	var page struct {
		Data  []taxAgencyResource `json:"data"`
		Links pageLinks           `json:"links"`
		Meta  pageMeta            `json:"meta"`
	}
	pageOne := a.request(http.MethodGet, taxAgenciesURL+"?per_page=2", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(pageOne.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 3 || page.Meta.LastPage != 2 || len(page.Data) != 2 ||
		page.Data[0].Name != "Alpha" || page.Data[1].Name != "Mango" ||
		page.Links.Next == nil || page.Links.Prev != nil {
		t.Fatalf("unexpected first page: %+v", page)
	}

	second := a.request(http.MethodGet, taxAgenciesURL+"?per_page=2&page=2", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(second.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Name != "Zebra" || page.Meta.CurrentPage != 2 ||
		page.Links.Prev == nil || page.Links.Next != nil {
		t.Fatalf("unexpected second page: %+v", page)
	}

	search := a.request(http.MethodGet, taxAgenciesURL+"?search=Z-1", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(search.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 1 || len(page.Data) != 1 || page.Data[0].Name != "Zebra" {
		t.Fatalf("registration_number search failed: %+v", page)
	}

	sorted := a.request(http.MethodGet, taxAgenciesURL+"?sort=name", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(sorted.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 3 || page.Data[0].Name != "Zebra" || page.Data[2].Name != "Alpha" {
		t.Fatalf("explicit sort without direction must descend: %+v", page.Data)
	}
	sorted = a.request(http.MethodGet, taxAgenciesURL+"?sort=name&direction=asc", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(sorted.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 3 || page.Data[0].Name != "Alpha" || page.Data[2].Name != "Zebra" {
		t.Fatalf("direction=asc must ascend: %+v", page.Data)
	}

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-agencies:write"]`)
	a.taxAgencyAccount(other.Id, 9001, "2299", "Foreign Tax Payable")
	foreign := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, otherWriter.Plaintext, "",
		fmt.Sprintf(`{"name":"IRS","payable_account_id":%d}`, int64(9001)), 201))

	foreignList := a.request(http.MethodGet, taxAgenciesURL, otherWriter.Plaintext, "", "", 200)
	if err := json.Unmarshal(foreignList.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 1 || len(page.Data) != 1 || page.Data[0].Name != "IRS" {
		t.Fatalf("tenant list leaked or missed rows: %+v", page)
	}
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", taxAgenciesURL, foreign.ID), reader.Plaintext, "", "", 404)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", taxAgenciesURL, foreign.ID), writer.Plaintext, "", "", 404)

	wrongScope := a.issue(a.path, a.token, `["tax-codes:read"]`)
	a.request(http.MethodGet, taxAgenciesURL, wrongScope.Plaintext, "", "", 403)
	a.request(http.MethodGet, taxAgenciesURL, "", "", "", 401)

	revoked := a.issue(a.path, a.token, `["tax-agencies:read"]`)
	a.request(http.MethodDelete, a.path+"/"+revoked.ID, a.token, "", "", 204)
	a.request(http.MethodGet, taxAgenciesURL, revoked.Plaintext, "", "", 401)
}

func TestTaxAgencyDeleteRefusesReferencedAgencies(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	a.taxAgencyAccount(a.company.Id, 2200, "2200", "GST/HST Payable")
	agency := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"State Revenue","payable_account_id":%d}`, int64(2200)), 201))
	record := a.taxAgencyRecord(agency.ID)
	path := fmt.Sprintf("%s/%d", taxAgenciesURL, agency.ID)

	code := a.save("tax_codes", map[string]any{
		"company": a.company.Id, "public_id": 1, "tax_agency": record.Id,
		"code": "HST", "name": "Harmonized Sales Tax", "rate": "13.0000", "applies_to": "both",
		"is_recoverable": true, "is_active": true,
	})
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 409)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 200)
	if err := a.app.Delete(code); err != nil {
		t.Fatal(err)
	}

	ret := a.save("tax_returns", map[string]any{
		"company": a.company.Id, "public_id": 1, "tax_agency": record.Id,
		"period_start": "2026-01-01", "period_end": "2026-03-31", "status": "prepared",
		"sales_tax_cents": 0, "input_tax_cents": 0, "adjustments_cents": 0, "net_tax_cents": 0,
	})
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 409)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 200)

	// Soft deletion does not release the native relation, matching the Laravel
	// restrictOnDelete foreign key. Removing the return is required.
	ret.Set("deleted_at", time.Now().UTC())
	if err := a.app.Save(ret); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 409)
	if err := a.app.Delete(ret); err != nil {
		t.Fatal(err)
	}
	other := a.createCompany("foreign-agency-reference")
	foreign := a.save("tax_codes", map[string]any{
		"company": other.Id, "public_id": 2, "tax_agency": record.Id,
		"code": "GST", "name": "Foreign GST code", "rate": "5", "applies_to": "both",
	})
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 409)
	unchanged, err := a.app.FindRecordById("tax_codes", foreign.Id)
	if err != nil || unchanged.GetString("tax_agency") != record.Id {
		t.Fatalf("deleting the agency changed a foreign tax code: %v", err)
	}
	if err := a.app.Delete(foreign); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}

func TestTaxAgenciesMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-agencies:write"]`)
	a.taxAgencyAccount(a.company.Id, 2200, "2200", "GST/HST Payable")

	created := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Canada Revenue Agency","payable_account_id":%d}`, int64(2200)), 201))
	row := a.taxAgencyRecord(created.ID)
	path := fmt.Sprintf("%s/%d", taxAgenciesURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceTaxAgencies, row.Id, "tax agency")

	renamed := fmt.Sprintf(`{"name":"State Revenue","payable_account_id":%d}`, int64(2200))
	const message = "This tax agency is being edited by someone else in LineLedger. Try again shortly."
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"name":"","payable_account_id":2200}`, message, token)

	current := readData[taxAgencyResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != "Canada Revenue Agency" {
		t.Fatal("a refused machine request changed the tax agency")
	}
	extra := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"City Revenue","payable_account_id":%d}`, int64(2200)), 201))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the tax agency lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, token), 204)
	updated := readData[taxAgencyResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if updated.Name != "State Revenue" || updated.PayableAccountID != 2200 {
		t.Fatal("machine update did not succeed after lease release")
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}
