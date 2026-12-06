package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

const paymentTermsURL = "/api/v1/payment-terms"

func TestPaymentTermsBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	col, err := app.FindCollectionByNameOrId(collectionPaymentTerms)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("payment_terms must keep every native API rule nil")
	}
	name, ok := col.Fields.GetByName("name").(*core.TextField)
	if !ok || !name.Required || name.Max != 255 {
		t.Fatalf("name field = %#v", col.Fields.GetByName("name"))
	}
	days, ok := col.Fields.GetByName("days").(*core.NumberField)
	if !ok || days.Required || !days.OnlyInt || days.Min == nil || *days.Min != 0 || days.Max == nil || *days.Max != 365 {
		t.Fatalf("days field = %#v", col.Fields.GetByName("days"))
	}
	active, ok := col.Fields.GetByName("is_active").(*core.BoolField)
	if !ok || active.Required {
		t.Fatalf("is_active field = %#v", col.Fields.GetByName("is_active"))
	}
	company, ok := col.Fields.GetByName("company").(*core.RelationField)
	if !ok || !company.Required || !company.CascadeDelete || company.MaxSelect != 1 {
		t.Fatalf("company field = %#v", col.Fields.GetByName("company"))
	}
	for _, index := range []string{"idx_payment_terms_public_id", "idx_payment_terms_company_active"} {
		found := false
		for _, raw := range col.Indexes {
			if strings.Contains(raw, index) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing index %s in %#v", index, col.Indexes)
		}
	}
}

func TestPaymentTermsCRUDMatchesV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-terms:write"]`)
	reader := a.issue(a.path, a.token, `["settings:read"]`)

	createRes := a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":" Net 45 ","days":"45"}`, 201)
	created := readData[paymentTermResource](t, createRes)
	if created.ID != 1 || created.Name != "Net 45" || created.Days != 45 || !created.IsActive || created.CreatedAt == nil {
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
	for _, key := range []string{"id", "name", "days", "is_active", "created_at"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	if _, ok := data["updated_at"]; ok {
		t.Fatal("response included updated_at")
	}
	if days, ok := data["days"].(float64); !ok || days != 45 {
		t.Fatalf("days JSON = %#v", data["days"])
	}

	shown := readData[paymentTermResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", paymentTermsURL, created.ID), reader.Plaintext, "", "", 200))
	if shown.ID != created.ID || shown.Name != "Net 45" || shown.Days != 45 {
		t.Fatalf("unexpected show: %+v", shown)
	}

	listRes := a.request(http.MethodGet, paymentTermsURL+"?search=Net&per_page=10&sort=days&direction=asc",
		reader.Plaintext, "", "", 200)
	var list struct {
		Data  []paymentTermResource `json:"data"`
		Links pageLinks             `json:"links"`
		Meta  pageMeta              `json:"meta"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != created.ID || list.Meta.Total != 1 ||
		list.Links.First == nil || list.Links.Last == nil {
		t.Fatalf("unexpected list: %+v", list)
	}

	path := fmt.Sprintf("%s/%d", paymentTermsURL, created.ID)
	updated := readData[paymentTermResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Net 60","days":60}`, 200))
	if updated.Name != "Net 60" || updated.Days != 60 || !updated.IsActive {
		t.Fatalf("update dropped is_active: %+v", updated)
	}
	inactive := readData[paymentTermResource](t, a.request(http.MethodPut, path, writer.Plaintext, "",
		`{"name":"Net 60","days":"60","is_active":"0"}`, 200))
	if inactive.IsActive || inactive.Days != 60 {
		t.Fatalf("unexpected full update: %+v", inactive)
	}
	kept := readData[paymentTermResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Net 60","days":60}`, 200))
	if kept.IsActive {
		t.Fatal("omitted is_active reactivated the term")
	}

	a.request(http.MethodPost, paymentTermsURL, reader.Plaintext, "", `{"name":"Blocked","days":10}`, 403)
	a.request(http.MethodGet, paymentTermsURL, reader.Plaintext, "", "", 200)
	a.request(http.MethodGet, "/api/collections/"+collectionPaymentTerms+"/records", a.token, "", "", 403)

	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, reader.Plaintext, "", "", 404)
	recreated := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Due on receipt","days":0,"is_active":false}`, 201))
	if recreated.ID == created.ID || recreated.Days != 0 || recreated.IsActive {
		t.Fatalf("hard delete reused an id or ignored days 0: %+v", recreated)
	}
	duplicate := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Due on receipt","days":0}`, 201))
	if duplicate.ID == recreated.ID || !duplicate.IsActive {
		t.Fatalf("duplicate name was rejected or defaulted inactive: %+v", duplicate)
	}

	assertAudit(t, a.app, a.company.Id, auditActionPaymentTermCreated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionPaymentTermUpdated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionPaymentTermDeleted, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
}

func TestPaymentTermsValidationTenantAndSort(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["settings:write"]`)
	reader := a.issue(a.path, a.token, `["payment-terms:read"]`)

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["payment-terms:write"]`)

	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"days":15}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("missing name was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Net 15"}`, 422)); len(errors["days"]) == 0 {
		t.Fatal("missing days was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Net","days":null}`, 422)); len(errors["days"]) == 0 || !strings.Contains(errors["days"][0], "required") {
		t.Fatal("null days was not required")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Net","days":-1}`, 422)); len(errors["days"]) == 0 || !strings.Contains(errors["days"][0], "at least 0") {
		t.Fatal("negative days used the wrong message")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Net","days":366}`, 422)); len(errors["days"]) == 0 || !strings.Contains(errors["days"][0], "greater than 365") {
		t.Fatal("overflow days used the wrong message")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Net","days":15.5}`, 422)); len(errors["days"]) == 0 || !strings.Contains(errors["days"][0], "integer") {
		t.Fatal("fractional days was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"   ","days":1}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("blank name was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":%q,"days":1}`, strings.Repeat("n", 256)), 422)); len(errors["name"]) == 0 {
		t.Fatal("over-length name was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":1,"days":1}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("numeric name was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Bad","days":1,"is_active":"nope"}`, 422)); len(errors["is_active"]) == 0 {
		t.Fatal("invalid is_active was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", `{"name":"Bad","days":1,"is_active":null}`, 422)); len(errors["is_active"]) == 0 {
		t.Fatal("null is_active was accepted")
	}

	create := func(name string, days int) paymentTermResource {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"days":%d}`, name, days)
		return readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "", body, 201))
	}
	zero := create("Due on receipt", 0)
	net := create("Net 30", 30)
	long := create("Net 60", 60)
	create("Alpha", 30)

	var page struct {
		Data []paymentTermResource `json:"data"`
		Meta pageMeta              `json:"meta"`
	}
	decode := func(res *httptest.ResponseRecorder) {
		t.Helper()
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
	}
	decode(a.request(http.MethodGet, paymentTermsURL, reader.Plaintext, "", "", 200))
	if page.Meta.Total != 4 || len(page.Data) != 4 || page.Data[0].ID != zero.ID || page.Data[len(page.Data)-1].ID != long.ID {
		t.Fatalf("default days asc failed: %+v", page.Data)
	}
	decode(a.request(http.MethodGet, paymentTermsURL+"?sort=name", reader.Plaintext, "", "", 200))
	if page.Data[0].Name != "Net 60" || page.Data[len(page.Data)-1].Name != "Alpha" {
		t.Fatalf("name desc failed: %+v", page.Data)
	}
	decode(a.request(http.MethodGet, paymentTermsURL+"?sort=days&direction=desc", reader.Plaintext, "", "", 200))
	if page.Data[0].ID != long.ID || page.Data[len(page.Data)-1].ID != zero.ID {
		t.Fatalf("days desc failed: %+v", page.Data)
	}
	decode(a.request(http.MethodGet, paymentTermsURL+"?sort=id&direction=asc&per_page=2", reader.Plaintext, "", "", 200))
	if page.Meta.LastPage != 2 || len(page.Data) != 2 || page.Data[0].ID != zero.ID || page.Data[1].ID != net.ID {
		t.Fatalf("id page failed: %+v meta=%+v", page.Data, page.Meta)
	}

	foreign := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, otherWriter.Plaintext, "",
		`{"name":"Other","days":10}`, 201))
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", paymentTermsURL, foreign.ID), reader.Plaintext, "", "", 404)
	decode(a.request(http.MethodGet, paymentTermsURL+"?search=Other", reader.Plaintext, "", "", 200))
	if page.Meta.Total != 0 {
		t.Fatal("search returned another company's term")
	}
	a.request(http.MethodPatch, fmt.Sprintf("%s/%d", paymentTermsURL, foreign.ID), writer.Plaintext, "",
		`{"name":"Stolen","days":1}`, 404)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentTermsURL, foreign.ID), writer.Plaintext, "", "", 404)
}

func TestPaymentTermDeleteClearsOptionalReferencesAndBlocksRequiredOnes(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-terms:write"]`)
	optionalTerm := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Optional","days":10}`, 201))
	requiredTerm := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Required","days":20}`, 201))

	optionalRec := paymentTermRow(t, a, optionalTerm.ID)
	requiredRec := paymentTermRow(t, a, requiredTerm.ID)
	optionalConsumer := addPaymentTermPointer(t, a, "pt_optional_consumer", false, optionalRec.Id)
	requiredConsumer := addPaymentTermPointer(t, a, "pt_required_consumer", true, requiredRec.Id)

	// An inconsistent stored pointer from another company must not turn a
	// tenant API delete into an update of that company's record.
	other := a.createCompany("second")
	foreign := a.save("pt_optional_consumer", map[string]any{"company": other.Id, "terms": optionalRec.Id})
	optionalPath := fmt.Sprintf("%s/%d", paymentTermsURL, optionalTerm.ID)
	a.request(http.MethodDelete, optionalPath, writer.Plaintext, "", "", http.StatusConflict)
	if got, err := a.app.FindRecordById("pt_optional_consumer", foreign.Id); err != nil || got.GetString("terms") != optionalRec.Id {
		t.Fatalf("cross-company pointer changed: %v", err)
	}
	if err := a.app.Delete(foreign); err != nil {
		t.Fatal(err)
	}

	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentTermsURL, requiredTerm.ID), writer.Plaintext, "", "", 409)
	if _, err := a.app.FindRecordById(collectionPaymentTerms, requiredRec.Id); err != nil {
		t.Fatal("required reference deleted the term")
	}
	still, err := a.app.FindRecordById("pt_required_consumer", requiredConsumer.Id)
	if err != nil || still.GetString("terms") != requiredRec.Id {
		t.Fatalf("required pointer changed: %v %q", err, still.GetString("terms"))
	}

	a.request(http.MethodDelete, optionalPath, writer.Plaintext, "", "", 204)
	cleared, err := a.app.FindRecordById("pt_optional_consumer", optionalConsumer.Id)
	if err != nil || cleared.GetString("terms") != "" {
		t.Fatalf("optional pointer was not cleared: %v %q", err, cleared.GetString("terms"))
	}
	a.request(http.MethodGet, optionalPath, writer.Plaintext, "", "", 404)
}

func paymentTermRow(t *testing.T, a *apiTest, publicID int64) *core.Record {
	t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(collectionPaymentTerms, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func addPaymentTermPointer(t *testing.T, a *apiTest, collection string, required bool, termID string) *core.Record {
	t.Helper()
	terms, err := a.app.FindCollectionByNameOrId(collectionPaymentTerms)
	if err != nil {
		t.Fatal(err)
	}
	companies, err := a.app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection(collection)
	col.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.RelationField{Name: "terms", CollectionId: terms.Id, Required: required, MaxSelect: 1},
	)
	if err := a.app.Save(col); err != nil {
		t.Fatal(err)
	}
	return a.save(collection, map[string]any{"company": a.company.Id, "terms": termID})
}

// leaseStaffRecord takes a staff lease through the production staff route and
// checks the resource noun the acquire payload reports.
func leaseStaffRecord(t *testing.T, a *apiTest, resource, recordID, noun string) string {
	t.Helper()
	res := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, resource, recordID), 200)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
		Noun     string `json:"noun"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &lease); err != nil {
		t.Fatal(err)
	}
	if !lease.Acquired || lease.Token == "" || lease.Noun != noun {
		t.Fatalf("staff lease for %s = %s", resource, res.Body.String())
	}
	return lease.Token
}

// assertMachineLocked checks the v1 423 contract: Retry-After is set, the body
// names the record kind without the holder, and the write is refused.
func assertMachineLocked(t *testing.T, a *apiTest, method, path, key, body, message, leaseToken string) {
	t.Helper()
	locked := a.request(method, path, key, "", body, http.StatusLocked)
	if locked.Header().Get("Retry-After") == "" {
		t.Fatalf("%s %s lock response omitted Retry-After", method, path)
	}
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(locked.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Message != message {
		t.Fatalf("%s %s lock message = %q, want %q", method, path, payload.Message, message)
	}
	if strings.Contains(locked.Body.String(), leaseToken) ||
		strings.Contains(locked.Body.String(), a.owner.GetString("name")) {
		t.Fatalf("%s %s lock response disclosed staff details: %s", method, path, locked.Body.String())
	}
}

func TestPaymentTermsMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-terms:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["payment-terms:write"]`)

	created := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Net 30","days":30}`, 201))
	row := paymentTermRow(t, a, created.ID)
	path := fmt.Sprintf("%s/%d", paymentTermsURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourcePaymentTerms, row.Id, "payment term")

	const renamed = `{"name":"Net 45","days":45}`
	const message = "This payment term is being edited by someone else in LineLedger. Try again shortly."
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"name":"Net 30","days":"nope"}`, message, token)

	current := readData[paymentTermResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != "Net 30" || current.Days != 30 {
		t.Fatal("a refused machine request changed the payment term")
	}
	extra := readData[paymentTermResource](t, a.request(http.MethodPost, paymentTermsURL, writer.Plaintext, "",
		`{"name":"Net 60","days":60}`, 201))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the payment term lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, token), 204)
	updated := readData[paymentTermResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if updated.Name != "Net 45" || updated.Days != 45 {
		t.Fatal("machine update did not succeed after lease release")
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}
