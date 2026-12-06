package apiv1

import (
	"context"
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
	_ "github.com/compdani/lineledger/migrations"
)

const taxCodesURL = "/api/v1/tax-codes"

func (a *apiTest) taxCodePayableAccount(companyID string, publicID int64, code, name string) *core.Record {
	a.t.Helper()
	return a.save("accounts", map[string]any{
		"company": companyID, "public_id": publicID, "code": code, "name": name,
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit", "is_active": true,
	})
}

func (a *apiTest) taxCodeAgency(accountPublicID int64, name string) taxAgencyResource {
	a.t.Helper()
	writer := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	return readData[taxAgencyResource](a.t, a.request(http.MethodPost, taxAgenciesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":%q,"payable_account_id":%d}`, name, accountPublicID), 201))
}

func (a *apiTest) taxCodeCreate(key, body string) taxCodeResource {
	a.t.Helper()
	return readData[taxCodeResource](a.t, a.request(http.MethodPost, taxCodesURL, key, "", body, 201))
}

func TestTaxCodesCRUDMatchesV1ShapeAndAudits(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	reader := a.issue(a.path, a.token, `["tax:read"]`)
	a.taxCodePayableAccount(a.company.Id, 2200, "2200", "GST/HST Payable")
	agency := a.taxCodeAgency(2200, "Canada Revenue Agency")

	body := fmt.Sprintf(`{"code":" HST ","name":" Harmonized Sales Tax ","rate_basis_points":1300,"agency_id":%d,"applies_to":"both","is_recoverable":false,"is_active":false}`, agency.ID)
	res := a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "", body, 201)
	created := readData[taxCodeResource](t, res)
	if created.ID != 1 || created.Code != "HST" || created.Name != "Harmonized Sales Tax" ||
		created.RateBasisPoints.milli != 1300*1000 || created.AgencyID == nil || *created.AgencyID != agency.ID ||
		created.AppliesTo != "both" || created.IsRecoverable || created.IsActive || created.CreatedAt == nil {
		t.Fatalf("unexpected legacy shape: %+v", created)
	}
	if _, err := time.Parse(time.RFC3339, *created.CreatedAt); err != nil {
		t.Fatalf("created_at is not ISO-8601: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data := raw["data"].(map[string]any)
	for _, key := range []string{"id", "code", "name", "rate_basis_points", "agency_id", "applies_to", "is_recoverable", "is_active", "created_at"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	if _, ok := data["tax_agency"]; ok {
		t.Fatal("response leaked the native relation name")
	}
	if _, ok := data["rate"]; ok {
		t.Fatal("response leaked the native rate text")
	}
	if rate, ok := data["rate_basis_points"].(float64); !ok || rate != 1300 {
		t.Fatalf("whole rate did not stay a JSON number: %#v", data["rate_basis_points"])
	}

	shown := readData[taxCodeResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", taxCodesURL, created.ID), reader.Plaintext, "", "", 200))
	if shown.ID != created.ID || shown.Code != created.Code || shown.AgencyID == nil || *shown.AgencyID != agency.ID {
		t.Fatalf("unexpected show: %+v", shown)
	}

	path := fmt.Sprintf("%s/%d", taxCodesURL, created.ID)
	// SaveTaxCode always writes agency_id and applies_to; absent agency_id is
	// null, while omitted boolean flags keep their stored values.
	updated := readData[taxCodeResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"HST","name":"HST 13%","rate_basis_points":1300,"applies_to":"sale_only"}`, 200))
	if updated.Name != "HST 13%" || updated.AgencyID != nil || updated.AppliesTo != "sale_only" ||
		updated.IsRecoverable || updated.IsActive {
		t.Fatalf("unexpected update: %+v", updated)
	}

	full := readData[taxCodeResource](t, a.request(http.MethodPut, path, writer.Plaintext, "",
		fmt.Sprintf(`{"code":"HST","name":"Harmonized","rate_basis_points":"997.5","agency_id":%d,"applies_to":"purchase_only","is_recoverable":true,"is_active":true}`, agency.ID), 200))
	if full.Name != "Harmonized" || full.RateBasisPoints.milli != 997500 || full.AgencyID == nil ||
		*full.AgencyID != agency.ID || full.AppliesTo != "purchase_only" || !full.IsRecoverable || !full.IsActive {
		t.Fatalf("unexpected full update: %+v", full)
	}
	fullRes := a.request(http.MethodGet, path, reader.Plaintext, "", "", 200)
	if !strings.Contains(fullRes.Body.String(), `"rate_basis_points":997.5`) {
		t.Fatalf("fractional rate lost its exact representation: %s", fullRes.Body.String())
	}

	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, reader.Plaintext, "", "", 404)

	recreated := a.taxCodeCreate(writer.Plaintext,
		fmt.Sprintf(`{"code":"HST","name":"Recreated","rate_basis_points":0,"applies_to":"both"}`))
	if recreated.ID == created.ID {
		t.Fatal("hard delete reused the public-id sequence")
	}
	if recreated.AgencyID != nil || !recreated.IsRecoverable || !recreated.IsActive || recreated.AppliesTo != "both" {
		t.Fatalf("minimal create did not use legacy defaults: %+v", recreated)
	}

	assertAudit(t, a.app, a.company.Id, auditActionTaxCodeCreated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionTaxCodeUpdated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionTaxCodeDeleted, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
}

func TestTaxCodesValidationMatchesLegacyRequests(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	a.taxCodePayableAccount(a.company.Id, 2200, "2200", "GST/HST Payable")
	agency := a.taxCodeAgency(2200, "Canada Revenue Agency")

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-codes:write","tax-agencies:write"]`)
	a.taxCodePayableAccount(other.Id, 9001, "2299", "Foreign Tax Payable")
	foreignAgency := readData[taxAgencyResource](t, a.request(http.MethodPost, taxAgenciesURL, otherWriter.Plaintext, "",
		`{"name":"IRS","payable_account_id":9001}`, 201))
	foreign := readData[taxCodeResource](t, a.request(http.MethodPost, taxCodesURL, otherWriter.Plaintext, "",
		fmt.Sprintf(`{"code":"FOREIGN","name":"Foreign","rate_basis_points":100,"agency_id":%d,"applies_to":"both"}`, foreignAgency.ID), 201))

	created := a.taxCodeCreate(writer.Plaintext,
		fmt.Sprintf(`{"code":"HST","name":"Harmonized","rate_basis_points":1300,"agency_id":%d,"applies_to":"both"}`, agency.ID))
	path := fmt.Sprintf("%s/%d", taxCodesURL, created.ID)

	cases := []struct {
		name string
		body string
		key  string
	}{
		{"missing code", fmt.Sprintf(`{"name":"No code","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, agency.ID), "code"},
		{"blank code", fmt.Sprintf(`{"code":"  ","name":"Blank","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, agency.ID), "code"},
		{"long code", fmt.Sprintf(`{"code":%q,"name":"Long","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, strings.Repeat("X", 21), agency.ID), "code"},
		{"missing name", fmt.Sprintf(`{"code":"NONAME","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, agency.ID), "name"},
		{"long name", fmt.Sprintf(`{"code":"LONGNAME","name":%q,"rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, strings.Repeat("x", 256), agency.ID), "name"},
		{"missing rate", fmt.Sprintf(`{"code":"NORATE","name":"No rate","applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"null rate", fmt.Sprintf(`{"code":"NULLRATE","name":"Null rate","rate_basis_points":null,"applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"negative rate", fmt.Sprintf(`{"code":"NEG","name":"Negative","rate_basis_points":-0.001,"applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"over max rate", fmt.Sprintf(`{"code":"MAX","name":"Too much","rate_basis_points":100000.001,"applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"huge rate exponent", fmt.Sprintf(`{"code":"HUGE","name":"Huge","rate_basis_points":1e999999,"applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"non numeric rate", fmt.Sprintf(`{"code":"TEXT","name":"Text","rate_basis_points":"nope","applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"boolean rate", fmt.Sprintf(`{"code":"BOOL","name":"Bool","rate_basis_points":true,"applies_to":"both","agency_id":%d}`, agency.ID), "rate_basis_points"},
		{"missing applies_to", fmt.Sprintf(`{"code":"NOAPPLY","name":"No apply","rate_basis_points":1300,"agency_id":%d}`, agency.ID), "applies_to"},
		{"invalid applies_to", fmt.Sprintf(`{"code":"BADAPPLY","name":"Bad apply","rate_basis_points":1300,"applies_to":"sales","agency_id":%d}`, agency.ID), "applies_to"},
		{"unknown agency", `{"code":"NOAGENCY","name":"No agency","rate_basis_points":1300,"applies_to":"both","agency_id":9999}`, "agency_id"},
		{"non integer agency", fmt.Sprintf(`{"code":"FLOATAGENCY","name":"Float agency","rate_basis_points":1300,"applies_to":"both","agency_id":1.5}`), "agency_id"},
		{"invalid recoverable", fmt.Sprintf(`{"code":"BADREC","name":"Bad recoverable","rate_basis_points":1300,"applies_to":"both","is_recoverable":"nope","agency_id":%d}`, agency.ID), "is_recoverable"},
		{"invalid active", fmt.Sprintf(`{"code":"BADACTIVE","name":"Bad active","rate_basis_points":1300,"applies_to":"both","is_active":"nope","agency_id":%d}`, agency.ID), "is_active"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errors := readValidation(t, a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "", tc.body, 422))
			if len(errors[tc.key]) == 0 {
				t.Fatalf("%s was not rejected: %+v", tc.name, errors)
			}
		})
	}

	// A null or omitted agency is allowed, like Laravel's nullable agency_id.
	nullable := a.taxCodeCreate(writer.Plaintext,
		`{"code":"NOAGENCY","name":"No agency","rate_basis_points":1300,"applies_to":"both","agency_id":null}`)
	if nullable.AgencyID != nil {
		t.Fatalf("null agency did not stay null: %+v", nullable)
	}
	emptyAgency := a.taxCodeCreate(writer.Plaintext,
		`{"code":"EMPTYAGENCY","name":"Empty agency","rate_basis_points":"1300","applies_to":"both","agency_id":""}`)
	if emptyAgency.AgencyID != nil || emptyAgency.RateBasisPoints.milli != 1300000 {
		t.Fatalf("empty agency or numeric string rate was mishandled: %+v", emptyAgency)
	}

	// Duplicate codes are rejected per company, case-insensitively.
	if errors := readValidation(t, a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"code":"HST","name":"Duplicate","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, agency.ID), 422)); len(errors["code"]) == 0 {
		t.Fatal("duplicate code was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"code":"hst","name":"Duplicate case","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, agency.ID), 422)); len(errors["code"]) == 0 {
		t.Fatal("case-variant duplicate code was not rejected")
	}
	second := a.taxCodeCreate(writer.Plaintext,
		fmt.Sprintf(`{"code":"PST","name":"PST","rate_basis_points":700,"applies_to":"both","agency_id":%d}`, agency.ID))
	if errors := readValidation(t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", taxCodesURL, second.ID), writer.Plaintext, "",
		`{"code":"HST","name":"PST","rate_basis_points":700,"applies_to":"both"}`, 422)); len(errors["code"]) == 0 {
		t.Fatal("update accepted another code's code")
	}
	if errors := readValidation(t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		fmt.Sprintf(`{"code":"HST","name":"Cross tenant","rate_basis_points":1300,"applies_to":"both","agency_id":%d}`, foreignAgency.ID), 422)); len(errors["agency_id"]) == 0 {
		t.Fatal("cross-tenant agency was not rejected")
	}

	// Tenant boundaries: another company's code is absent, never editable.
	foreignPath := fmt.Sprintf("%s/%d", taxCodesURL, foreign.ID)
	a.request(http.MethodGet, foreignPath, writer.Plaintext, "", "", 404)
	a.request(http.MethodPut, foreignPath, writer.Plaintext, "",
		`{"code":"STOLEN","name":"Stolen","rate_basis_points":100,"applies_to":"both"}`, 404)
	a.request(http.MethodDelete, foreignPath, writer.Plaintext, "", "", 404)
	a.request(http.MethodGet, taxCodesURL, otherWriter.Plaintext, "", "", 200)

	wrongScope := a.issue(a.path, a.token, `["tax-agencies:read"]`)
	a.request(http.MethodGet, taxCodesURL, wrongScope.Plaintext, "", "", 403)
	a.request(http.MethodPost, taxCodesURL, wrongScope.Plaintext, "",
		`{"code":"SCOPE","name":"Scope","rate_basis_points":100,"applies_to":"both"}`, 403)
	a.request(http.MethodGet, taxCodesURL, "", "", "", 401)
}

func TestTaxCodesRatesAreExact(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	reader := a.issue(a.path, a.token, `["tax-codes:read"]`)

	values := []struct {
		code  string
		input string
		want  int64 // thousandths of a basis point
		json  string
	}{
		{"ZERO", "0", 0, `"rate_basis_points":0`},
		{"GST", "500", 500000, `"rate_basis_points":500`},
		{"HST", "1300", 1300000, `"rate_basis_points":1300`},
		{"QST", "997.5", 997500, `"rate_basis_points":997.5`},
		{"QST3", "997.125", 997125, `"rate_basis_points":997.125`},
		{"ROUND", "997.1236", 997124, `"rate_basis_points":997.124`},
		{"STRING", `"997.5"`, 997500, `"rate_basis_points":997.5`},
		{"EXPONENT", "1e3", 1000000, `"rate_basis_points":1000`},
		{"TINY", "1e-999999", 0, `"rate_basis_points":0`},
		{"MAX", "100000", 100000000, `"rate_basis_points":100000`},
	}
	for _, value := range values {
		t.Run(value.code, func(t *testing.T) {
			res := a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "",
				fmt.Sprintf(`{"code":%q,"name":"Rate fixture","rate_basis_points":%s,"applies_to":"both"}`, value.code, value.input), 201)
			created := readData[taxCodeResource](t, res)
			if created.RateBasisPoints.milli != value.want {
				t.Fatalf("rate %s = %d milli-bp, want %d", value.input, created.RateBasisPoints.milli, value.want)
			}
			if !strings.Contains(res.Body.String(), value.json) {
				t.Fatalf("rate %s serialized inexactly: %s", value.input, res.Body.String())
			}
			shown := readData[taxCodeResource](t, a.request(http.MethodGet,
				fmt.Sprintf("%s/%d", taxCodesURL, created.ID), reader.Plaintext, "", "", 200))
			if shown.RateBasisPoints.milli != value.want {
				t.Fatalf("stored rate %s = %d milli-bp, want %d", value.input, shown.RateBasisPoints.milli, value.want)
			}
			stored, err := taxCodeRecord(a.app, a.company.Id, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.GetString("rate") != created.RateBasisPoints.percentString() {
				t.Fatalf("stored percentage %q, want %q", stored.GetString("rate"), created.RateBasisPoints.percentString())
			}
			if value.code == "QST3" && stored.GetString("rate") != "9.97125" {
				t.Fatalf("three-decimal basis points stored as %q, want 9.97125", stored.GetString("rate"))
			}
		})
	}
}

func TestTaxCodesListFiltersOrScopesAndPagination(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	reader := a.issue(a.path, a.token, `["tax-codes:read"]`)

	a.taxCodeCreate(writer.Plaintext, `{"code":"ZEBRA","name":"Zebra Tax","rate_basis_points":1300,"applies_to":"both"}`)
	a.taxCodeCreate(writer.Plaintext, `{"code":"ALPHA","name":"Alpha Tax","rate_basis_points":500,"applies_to":"both"}`)
	a.taxCodeCreate(writer.Plaintext, `{"code":"MANGO","name":"Mango Tax","rate_basis_points":997.5,"applies_to":"both"}`)

	type page struct {
		Data  []taxCodeResource `json:"data"`
		Links pageLinks         `json:"links"`
		Meta  pageMeta          `json:"meta"`
	}
	readPage := func(query string) page {
		t.Helper()
		res := a.request(http.MethodGet, taxCodesURL+query, reader.Plaintext, "", "", 200)
		var result page
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	first := readPage("?per_page=2")
	if first.Meta.Total != 3 || first.Meta.LastPage != 2 || len(first.Data) != 2 ||
		first.Data[0].Code != "ALPHA" || first.Data[1].Code != "MANGO" ||
		first.Links.Next == nil || first.Links.Prev != nil {
		t.Fatalf("unexpected first page: %+v", first)
	}
	second := readPage("?per_page=2&page=2")
	if len(second.Data) != 1 || second.Data[0].Code != "ZEBRA" || second.Meta.CurrentPage != 2 ||
		second.Links.Prev == nil || second.Links.Next != nil {
		t.Fatalf("unexpected second page: %+v", second)
	}

	search := readPage("?search=Zebra")
	if search.Meta.Total != 1 || len(search.Data) != 1 || search.Data[0].Code != "ZEBRA" {
		t.Fatalf("name search failed: %+v", search)
	}
	search = readPage("?search=MAN")
	if search.Meta.Total != 1 || len(search.Data) != 1 || search.Data[0].Name != "Mango Tax" {
		t.Fatalf("code search failed: %+v", search)
	}

	byCode := readPage("?sort=code&direction=asc")
	if len(byCode.Data) != 3 || byCode.Data[0].Code != "ALPHA" || byCode.Data[2].Code != "ZEBRA" {
		t.Fatalf("code sort asc failed: %+v", byCode.Data)
	}
	byCode = readPage("?sort=code")
	if len(byCode.Data) != 3 || byCode.Data[0].Code != "ZEBRA" || byCode.Data[2].Code != "ALPHA" {
		t.Fatalf("explicit sort without direction must descend: %+v", byCode.Data)
	}
	byName := readPage("?sort=name&direction=asc")
	if len(byName.Data) != 3 || byName.Data[0].Name != "Alpha Tax" || byName.Data[2].Name != "Zebra Tax" {
		t.Fatalf("name sort failed: %+v", byName.Data)
	}
	// Numeric rate ordering, not lexical text ordering (500 < 997.5 < 1300).
	byRate := readPage("?sort=rate_basis_points&direction=asc")
	if len(byRate.Data) != 3 || byRate.Data[0].Code != "ALPHA" || byRate.Data[1].Code != "MANGO" || byRate.Data[2].Code != "ZEBRA" {
		t.Fatalf("rate sort asc failed: %+v", byRate.Data)
	}
	byRate = readPage("?sort=rate_basis_points")
	if len(byRate.Data) != 3 || byRate.Data[0].Code != "ZEBRA" || byRate.Data[2].Code != "ALPHA" {
		t.Fatalf("rate sort desc failed: %+v", byRate.Data)
	}
	byID := readPage("?sort=id&direction=asc")
	if len(byID.Data) != 3 || byID.Data[0].ID != 1 || byID.Data[2].ID != 3 {
		t.Fatalf("id sort failed: %+v", byID.Data)
	}
	// status is not a tax-code filter; it must not hide rows.
	ignored := readPage("?status=bogus")
	if ignored.Meta.Total != 3 {
		t.Fatalf("status unexpectedly filtered tax codes: %+v", ignored.Meta)
	}

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-codes:write"]`)
	foreign := a.taxCodeCreate(otherWriter.Plaintext, `{"code":"IRS","name":"IRS tax","rate_basis_points":100,"applies_to":"both"}`)
	foreignPage := readPage("")
	if foreignPage.Meta.Total != 3 {
		t.Fatalf("tenant list leaked rows: %+v", foreignPage.Meta)
	}
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", taxCodesURL, foreign.ID), reader.Plaintext, "", "", 404)
}

func TestTaxCodesShareSequenceAndTaxAgencyRelation(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	a.taxCodePayableAccount(a.company.Id, 2200, "2200", "GST/HST Payable")
	agency := a.taxCodeAgency(2200, "Canada Revenue Agency")

	keys := NewKeys(access.New())
	principal, err := keys.AuthenticateAPIKey(context.Background(), a.app, writer.Plaintext)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(a.app, access.New())
	ledgerCode, err := service.SaveTaxCode(context.Background(), principal, a.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "GST", Name: "GST", Rate: "5.0000", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("ledger save: %v", err)
	}
	if ledgerCode.ID != 1 {
		t.Fatalf("ledger code id = %d, want 1", ledgerCode.ID)
	}

	apiCode := a.taxCodeCreate(writer.Plaintext,
		fmt.Sprintf(`{"code":"QST","name":"QST","rate_basis_points":997.5,"agency_id":%d,"applies_to":"both"}`, agency.ID))
	if apiCode.ID != 2 {
		t.Fatalf("v1 code id = %d, want 2 from the shared sequence", apiCode.ID)
	}
	if apiCode.AgencyID == nil || *apiCode.AgencyID != agency.ID {
		t.Fatalf("agency public id was not projected: %+v", apiCode)
	}

	// The ledger rate convention in this service is a percentage, so "5.0000"
	// projects as 500 basis points through the v1 contract.
	shown := readData[taxCodeResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", taxCodesURL, ledgerCode.ID), writer.Plaintext, "", "", 200))
	if shown.RateBasisPoints.milli != 500000 || shown.Code != "GST" || shown.AppliesTo != "both" {
		t.Fatalf("ledger-created code projected incorrectly: %+v", shown)
	}

	again, err := service.SaveTaxCode(context.Background(), principal, a.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "PST", Name: "PST", Rate: "7.0000", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("second ledger save: %v", err)
	}
	if again.ID != 3 {
		t.Fatalf("second ledger code id = %d, want 3", again.ID)
	}

	// The current tax-agencies resource must see v1 codes and refuse deletion.
	agencyWriter := a.issue(a.path, a.token, `["tax-agencies:write"]`)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", taxAgenciesURL, agency.ID), agencyWriter.Plaintext, "", "", 409)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", taxCodesURL, apiCode.ID), writer.Plaintext, "", "", 204)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", taxAgenciesURL, agency.ID), agencyWriter.Plaintext, "", "", 409)
}

func TestTaxCodeDeleteRefusesRequiredReferences(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	code := a.taxCodeCreate(writer.Plaintext,
		`{"code":"HST","name":"HST","rate_basis_points":1300,"applies_to":"both"}`)
	record, err := taxCodeRecord(a.app, a.company.Id, code.ID)
	if err != nil {
		t.Fatal(err)
	}

	companies, err := a.app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	codes, err := a.app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatal(err)
	}
	refs := core.NewBaseCollection("tax_code_refs")
	refs.Fields.Add(&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1})
	refs.Fields.Add(&core.RelationField{Name: "tax_code", CollectionId: codes.Id, Required: true, MaxSelect: 1})
	if err := a.app.Save(refs); err != nil {
		t.Fatal(err)
	}
	ref := core.NewRecord(refs)
	ref.Set("company", a.company.Id)
	ref.Set("tax_code", record.Id)
	if err := a.app.Save(ref); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("%s/%d", taxCodesURL, code.ID)
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 409)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 200)

	if err := a.app.Delete(ref); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}

func TestTaxCodeAppliesToPersistsAndRejectedWritesDoNotAudit(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)

	created := a.taxCodeCreate(writer.Plaintext,
		`{"code":"HST","name":"HST","rate_basis_points":1300,"applies_to":"sale_only"}`)
	if created.AppliesTo != "sale_only" {
		t.Fatalf("applies_to = %q", created.AppliesTo)
	}
	stored, err := taxCodeRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("applies_to") != "sale_only" {
		t.Fatalf("stored applies_to = %q", stored.GetString("applies_to"))
	}
	purchase := a.taxCodeCreate(writer.Plaintext,
		`{"code":"PST","name":"PST","rate_basis_points":700,"applies_to":"purchase_only"}`)
	if purchase.AppliesTo != "purchase_only" {
		t.Fatalf("purchase applies_to = %q", purchase.AppliesTo)
	}

	before, err := a.app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = {:action}", "", 0, 0,
		dbx.Params{"company": a.company.Id, "action": auditActionTaxCodeCreated})
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 {
		t.Fatalf("tax-code audit rows before rejected write = %d, want 2", len(before))
	}
	if errors := readValidation(t, a.request(http.MethodPost, taxCodesURL, writer.Plaintext, "",
		`{"code":"HST","name":"HST","rate_basis_points":700,"applies_to":"both"}`, 422)); len(errors["code"]) == 0 {
		t.Fatal("duplicate during rejected write was not detected")
	}
	after, err := a.app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = {:action}", "", 0, 0,
		dbx.Params{"company": a.company.Id, "action": auditActionTaxCodeCreated})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatal("a rejected write appended an audit row")
	}
}

func TestTaxCodesMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["tax-codes:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["tax-codes:write"]`)
	a.taxCodePayableAccount(a.company.Id, 2200, "2200", "GST/HST Payable")
	agency := a.taxCodeAgency(2200, "Canada Revenue Agency")

	created := a.taxCodeCreate(writer.Plaintext,
		fmt.Sprintf(`{"code":"HST","name":"Harmonized Sales Tax","rate_basis_points":1300,"agency_id":%d,"applies_to":"both"}`, agency.ID))
	row, err := a.app.FindFirstRecordByFilter(ledger.CollectionTaxCodes,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": created.ID})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", taxCodesURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceTaxCodes, row.Id, "tax code")

	const renamed = `{"code":"HST","name":"HST 13%","rate_basis_points":1300,"applies_to":"sale_only"}`
	const message = "This tax code is being edited by someone else in LineLedger. Try again shortly."
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext,
		`{"code":"HST","name":"HST","rate_basis_points":"nope","applies_to":"both"}`, message, token)

	current := readData[taxCodeResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != "Harmonized Sales Tax" || current.AppliesTo != "both" {
		t.Fatal("a refused machine request changed the tax code")
	}
	extra := a.taxCodeCreate(writer.Plaintext, `{"code":"GST","name":"GST","rate_basis_points":500,"applies_to":"both"}`)
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the tax code lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, token), 204)
	updated := readData[taxCodeResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if updated.Name != "HST 13%" || updated.AppliesTo != "sale_only" || updated.AgencyID != nil {
		t.Fatal("machine update did not succeed after lease release")
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}
