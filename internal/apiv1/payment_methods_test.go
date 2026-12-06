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
)

const (
	paymentMethodsURL = "/api/v1/payment-methods"
)

func TestPaymentMethodsBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	col, err := app.FindCollectionByNameOrId(collectionPaymentMethods)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("payment_methods must keep every native API rule nil")
	}
	name, ok := col.Fields.GetByName("name").(*core.TextField)
	if !ok || !name.Required || name.Max != 255 {
		t.Fatalf("name field = %#v", col.Fields.GetByName("name"))
	}
	for _, flag := range []string{"is_cheque", "is_card", "is_active"} {
		field, ok := col.Fields.GetByName(flag).(*core.BoolField)
		if !ok || field.Required {
			t.Fatalf("%s field = %#v", flag, col.Fields.GetByName(flag))
		}
	}
	company, ok := col.Fields.GetByName("company").(*core.RelationField)
	if !ok || !company.Required || !company.CascadeDelete || company.MaxSelect != 1 {
		t.Fatalf("company field = %#v", col.Fields.GetByName("company"))
	}
	for _, index := range []string{"idx_payment_methods_public_id", "idx_payment_methods_company_active"} {
		if !paymentMethodHasIndex(col, index) {
			t.Fatalf("missing index %s in %#v", index, col.Indexes)
		}
	}
	assertPaymentMethodConsumers(t, app, col.Id)
}

func assertPaymentMethodConsumers(t *testing.T, app core.App, methodsID string) {
	t.Helper()
	for _, name := range []string{"bill_payments", "customer_receipts"} {
		consumer, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		field, ok := consumer.Fields.GetByName("payment_method").(*core.RelationField)
		if !ok || field.Required || field.CascadeDelete || field.MaxSelect != 1 || field.CollectionId != methodsID {
			t.Fatalf("%s.payment_method = %#v", name, consumer.Fields.GetByName("payment_method"))
		}
		if !paymentMethodHasIndex(consumer, "idx_"+name+"_company_payment_method") {
			t.Fatalf("%s is missing its company/payment_method index", name)
		}
	}
}

func paymentMethodHasIndex(col *core.Collection, name string) bool {
	for _, raw := range col.Indexes {
		if strings.Contains(raw, name) {
			return true
		}
	}
	return false
}

func TestPaymentMethodsCRUDMatchesV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-methods:write"]`)
	reader := a.issue(a.path, a.token, `["settings:read"]`)

	createRes := a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":" Cheque ","is_cheque":true}`, 201)
	created := readData[paymentMethodResource](t, createRes)
	if created.ID != 1 || created.Name != "Cheque" || !created.IsCheque || created.IsCard ||
		!created.IsActive || created.CreatedAt == nil {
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
	for _, key := range []string{"id", "name", "is_cheque", "is_card", "is_active", "created_at"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	if _, ok := data["updated_at"]; ok {
		t.Fatal("response included updated_at")
	}

	shown := readData[paymentMethodResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", paymentMethodsURL, created.ID), reader.Plaintext, "", "", 200))
	if shown.ID != created.ID || shown.Name != "Cheque" || !shown.IsCheque {
		t.Fatalf("unexpected show: %+v", shown)
	}

	listRes := a.request(http.MethodGet, paymentMethodsURL+"?search=Cheq&per_page=10&sort=name&direction=asc",
		reader.Plaintext, "", "", 200)
	var list struct {
		Data  []paymentMethodResource `json:"data"`
		Links pageLinks               `json:"links"`
		Meta  pageMeta                `json:"meta"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != created.ID || list.Meta.Total != 1 ||
		list.Links.First == nil || list.Links.Last == nil {
		t.Fatalf("unexpected list: %+v", list)
	}

	path := fmt.Sprintf("%s/%d", paymentMethodsURL, created.ID)
	updated := readData[paymentMethodResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":" Cheque ","is_cheque":false}`, 200))
	if updated.Name != "Cheque" || updated.IsCheque || updated.IsCard || !updated.IsActive {
		t.Fatalf("unexpected update: %+v", updated)
	}
	card := readData[paymentMethodResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Cheque","is_card":true}`, 200))
	if card.IsCheque || !card.IsCard || !card.IsActive {
		t.Fatalf("omitted flags were not preserved: %+v", card)
	}
	wire := readData[paymentMethodResource](t, a.request(http.MethodPut, path, writer.Plaintext, "",
		`{"name":"Wire"}`, 200))
	if wire.IsCheque || !wire.IsCard || !wire.IsActive {
		t.Fatalf("full update dropped omitted flags: %+v", wire)
	}
	inactive := readData[paymentMethodResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Wire","is_active":"0"}`, 200))
	if inactive.IsActive {
		t.Fatalf("unexpected inactive update: %+v", inactive)
	}
	kept := readData[paymentMethodResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"name":"Wire"}`, 200))
	if kept.IsActive {
		t.Fatal("omitted is_active reactivated the method")
	}

	a.request(http.MethodPost, paymentMethodsURL, reader.Plaintext, "",
		`{"name":"Blocked"}`, 403)
	a.request(http.MethodGet, paymentMethodsURL, reader.Plaintext, "", "", 200)
	a.request(http.MethodGet, "/api/collections/"+collectionPaymentMethods+"/records", a.token, "", "", 403)

	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, reader.Plaintext, "", "", 404)
	recreated := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Cash"}`, 201))
	if recreated.ID == created.ID || recreated.IsCheque || recreated.IsCard || !recreated.IsActive {
		t.Fatalf("hard delete reused an id or ignored defaults: %+v", recreated)
	}
	duplicate := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Cash","is_card":true}`, 201))
	if duplicate.ID == recreated.ID || !duplicate.IsCard {
		t.Fatalf("duplicate name was rejected or the card flag was lost: %+v", duplicate)
	}

	assertAudit(t, a.app, a.company.Id, auditActionPaymentMethodCreated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionPaymentMethodUpdated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionPaymentMethodDeleted, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
}

func TestPaymentMethodsValidation(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["settings:write"]`)

	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", `{}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("missing name was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", `{"name":null}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("null name was not rejected")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", `{"name":"   "}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("blank name was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":%q}`, strings.Repeat("n", 256)), 422)); len(errors["name"]) == 0 {
		t.Fatal("over-length name was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", `{"name":1}`, 422)); len(errors["name"]) == 0 {
		t.Fatal("numeric name was accepted")
	}
	for _, body := range []string{
		`{"name":"Bad","is_cheque":"nope"}`,
		`{"name":"Bad","is_cheque":"true"}`,
		`{"name":"Bad","is_cheque":null}`,
	} {
		if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", body, 422)); len(errors["is_cheque"]) == 0 {
			t.Fatalf("invalid is_cheque was accepted: %s", body)
		}
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Bad","is_card":[]}`, 422)); len(errors["is_card"]) == 0 {
		t.Fatal("invalid is_card was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Bad","is_active":"nope"}`, 422)); len(errors["is_active"]) == 0 {
		t.Fatal("invalid is_active was accepted")
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"is_cheque":"maybe","is_card":"maybe","is_active":"maybe"}`, 422)); len(errors["name"]) == 0 ||
		len(errors["is_cheque"]) == 0 || len(errors["is_card"]) == 0 || len(errors["is_active"]) == 0 {
		t.Fatalf("validation did not report every invalid field: %v", errors)
	}
	if errors := readValidation(t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`["not an object"]`, 422)); len(errors["body"]) == 0 {
		t.Fatal("non-object body was accepted")
	}
	ignored := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Ignored","unknown":"field"}`, 201))
	if ignored.Name != "Ignored" || ignored.IsCheque || ignored.IsCard || !ignored.IsActive {
		t.Fatalf("defaults or unknown-field handling changed: %+v", ignored)
	}
	for _, body := range []string{
		`{"name":"Bool true","is_cheque":true}`,
		`{"name":"Bool one","is_cheque":1}`,
		`{"name":"Bool string one","is_cheque":"1"}`,
		`{"name":"Bool padded one","is_cheque":" 1 "}`,
	} {
		if created := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", body, 201)); !created.IsCheque {
			t.Fatalf("boolean value was not accepted: %s", body)
		}
	}
	for _, body := range []string{
		`{"name":"Bool false","is_cheque":false}`,
		`{"name":"Bool zero","is_cheque":0}`,
		`{"name":"Bool string zero","is_cheque":"0"}`,
		`{"name":"Bool padded zero","is_cheque":" 0 "}`,
	} {
		if created := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "", body, 201)); created.IsCheque {
			t.Fatalf("boolean value was not accepted: %s", body)
		}
	}
	if created := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":%q}`, strings.Repeat("n", 255)), 201)); created.ID == 0 {
		t.Fatal("255-character name was rejected")
	}
}

func TestPaymentMethodsListFiltersTenantAndSort(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-methods:write"]`)
	reader := a.issue(a.path, a.token, `["payment-methods:read"]`)

	create := func(name string) paymentMethodResource {
		t.Helper()
		return readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
			fmt.Sprintf(`{"name":%q}`, name), 201))
	}
	alpha := create("Alpha")
	beta := create("Beta")
	gamma := create("Gamma")

	list := func(query string) ([]paymentMethodResource, pageMeta) {
		t.Helper()
		var body struct {
			Data []paymentMethodResource `json:"data"`
			Meta pageMeta                `json:"meta"`
		}
		res := a.request(http.MethodGet, paymentMethodsURL+query, reader.Plaintext, "", "", 200)
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Data, body.Meta
	}

	got, meta := list("")
	if meta.Total != 3 || len(got) != 3 || got[0].ID != alpha.ID || got[2].ID != gamma.ID {
		t.Fatalf("default name asc failed: %+v meta=%+v", got, meta)
	}
	got, _ = list("?sort=name")
	if got[0].ID != gamma.ID || got[2].ID != alpha.ID {
		t.Fatalf("name desc failed: %+v", got)
	}
	got, _ = list("?sort=name&direction=asc")
	if got[0].ID != alpha.ID || got[2].ID != gamma.ID {
		t.Fatalf("name asc failed: %+v", got)
	}
	got, meta = list("?sort=id&direction=asc&per_page=2")
	if meta.LastPage != 2 || len(got) != 2 || got[0].ID != alpha.ID || got[1].ID != beta.ID {
		t.Fatalf("id page failed: %+v meta=%+v", got, meta)
	}
	got, _ = list("?sort=id")
	if got[0].ID != gamma.ID || got[2].ID != alpha.ID {
		t.Fatalf("id desc failed: %+v", got)
	}
	got, meta = list("?search=Beta&status=inactive")
	if meta.Total != 1 || len(got) != 1 || got[0].ID != beta.ID {
		t.Fatalf("search/status filter failed: %+v meta=%+v", got, meta)
	}
	got, meta = list("?status=inactive")
	if meta.Total != 3 || len(got) != 3 {
		t.Fatalf("status_column null should ignore status: %+v meta=%+v", got, meta)
	}

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-writer", auth.RoleAdmin, access.New())
	otherWriter := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["payment-methods:write"]`)
	foreign := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, otherWriter.Plaintext, "",
		`{"name":"Zulu"}`, 201))
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", paymentMethodsURL, foreign.ID), reader.Plaintext, "", "", 404)
	a.request(http.MethodPatch, fmt.Sprintf("%s/%d", paymentMethodsURL, foreign.ID), writer.Plaintext, "",
		`{"name":"Stolen"}`, 404)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, foreign.ID), writer.Plaintext, "", "", 404)
	foreignAfter := readData[paymentMethodResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", paymentMethodsURL, foreign.ID), otherWriter.Plaintext, "", "", 200))
	if foreignAfter.Name != "Zulu" {
		t.Fatalf("another tenant's method was mutated: %+v", foreignAfter)
	}
	got, meta = list("?search=Zulu")
	if meta.Total != 0 || len(got) != 0 {
		t.Fatalf("search returned another company's method: %+v", got)
	}
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", paymentMethodsURL, alpha.ID), otherWriter.Plaintext, "", "", 404)
	for _, id := range []string{"abc", "0", "1.5", "9007199254740993"} {
		a.request(http.MethodGet, paymentMethodsURL+"/"+id, reader.Plaintext, "", "", 404)
	}
}

func TestPaymentMethodDeleteClearsNullableRelationsAndRefusesRequiredOrForeignOnes(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-methods:write"]`)

	billMethod := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Bill payments","is_cheque":true}`, 201))
	receiptMethod := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Customer receipts"}`, 201))
	requiredMethod := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Required consumer"}`, 201))

	contact := a.save("contacts", map[string]any{
		"company": a.company.Id, "public_id": 7001, "display_name": "Payment method consumer",
	})
	account := a.save("accounts", map[string]any{
		"company": a.company.Id, "public_id": 7002, "code": "1000", "name": "Bank",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	billMethodRow := paymentMethodRow(t, a, billMethod.ID)
	receiptMethodRow := paymentMethodRow(t, a, receiptMethod.ID)
	requiredMethodRow := paymentMethodRow(t, a, requiredMethod.ID)

	billPayment := a.save("bill_payments", map[string]any{
		"company": a.company.Id, "public_id": 7003, "contact": contact.Id,
		"payment_type": "vendor", "payment_no": "BP-1", "payment_date": "2026-01-01",
		"paid_from_account": account.Id, "status": "draft", "payment_method": billMethodRow.Id, "amount_cents": 4567,
	})
	receipt := a.save("customer_receipts", map[string]any{
		"company": a.company.Id, "public_id": 7004, "contact": contact.Id,
		"receipt_no": "CR-1", "receipt_date": "2026-01-01",
		"deposit_to_account": account.Id, "status": "draft", "payment_method": receiptMethodRow.Id, "amount_cents": 7890,
	})

	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, billMethod.ID), writer.Plaintext, "", "", 204)
	reloadedBill, err := a.app.FindRecordById("bill_payments", billPayment.Id)
	if err != nil || reloadedBill.GetString("payment_method") != "" || reloadedBill.GetString("payment_no") != "BP-1" ||
		reloadedBill.GetInt64("amount_cents") != 4567 {
		t.Fatalf("optional bill payment relation was not cleared: %v %q", err, reloadedBill.GetString("payment_method"))
	}

	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, receiptMethod.ID), writer.Plaintext, "", "", 204)
	reloadedReceipt, err := a.app.FindRecordById("customer_receipts", receipt.Id)
	if err != nil || reloadedReceipt.GetString("payment_method") != "" || reloadedReceipt.GetString("receipt_no") != "CR-1" ||
		reloadedReceipt.GetInt64("amount_cents") != 7890 {
		t.Fatalf("optional customer receipt relation was not cleared: %v %q", err, reloadedReceipt.GetString("payment_method"))
	}

	requiredCol := addPaymentMethodConsumer(t, a, "pm_required_consumer", true)
	requiredConsumer := a.save(requiredCol.Name, map[string]any{
		"company": a.company.Id, "payment_method": requiredMethodRow.Id,
	})
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, requiredMethod.ID), writer.Plaintext, "", "", 409)
	if _, err := a.app.FindRecordById(collectionPaymentMethods, requiredMethodRow.Id); err != nil {
		t.Fatal("required reference deleted the method")
	}
	still, err := a.app.FindRecordById(requiredCol.Name, requiredConsumer.Id)
	if err != nil || still.GetString("payment_method") != requiredMethodRow.Id {
		t.Fatalf("required pointer changed: %v %q", err, still.GetString("payment_method"))
	}

	other := a.createCompany("second")
	foreignCol := addPaymentMethodConsumer(t, a, "pm_foreign_consumer", false)
	foreign := a.save(foreignCol.Name, map[string]any{
		"company": other.Id, "payment_method": requiredMethodRow.Id,
	})
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, requiredMethod.ID), writer.Plaintext, "", "", 409)
	untouched, err := a.app.FindRecordById(foreignCol.Name, foreign.Id)
	if err != nil || untouched.GetString("payment_method") != requiredMethodRow.Id {
		t.Fatalf("another tenant's pointer was mutated: %v %q", err, untouched.GetString("payment_method"))
	}
	if _, err := a.app.FindRecordById(collectionPaymentMethods, requiredMethodRow.Id); err != nil {
		t.Fatal("foreign reference deleted the method")
	}

	if err := a.app.Delete(foreign); err != nil {
		t.Fatal(err)
	}
	if err := a.app.Delete(requiredConsumer); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", paymentMethodsURL, requiredMethod.ID), writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", paymentMethodsURL, requiredMethod.ID), writer.Plaintext, "", "", 404)
}

func paymentMethodRow(t *testing.T, a *apiTest, publicID int64) *core.Record {
	t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(collectionPaymentMethods,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func addPaymentMethodConsumer(t *testing.T, a *apiTest, collection string, required bool) *core.Collection {
	t.Helper()
	companies, err := a.app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	methods, err := a.app.FindCollectionByNameOrId(collectionPaymentMethods)
	if err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection(collection)
	col.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.RelationField{Name: "payment_method", CollectionId: methods.Id, Required: required, MaxSelect: 1},
	)
	if err := a.app.Save(col); err != nil {
		t.Fatal(err)
	}
	return col
}

func TestPaymentMethodsMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["payment-methods:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["payment-methods:write"]`)

	created := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Cheque","is_cheque":true}`, 201))
	row, err := paymentMethodRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", paymentMethodsURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourcePaymentMethods, row.Id, "payment method")

	const renamed = `{"name":"Bank transfer","is_cheque":false}`
	const message = "This payment method is being edited by someone else in LineLedger. Try again shortly."
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"name":"Cheque","is_cheque":"nope"}`, message, token)

	current := readData[paymentMethodResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != "Cheque" || !current.IsCheque {
		t.Fatal("a refused machine request changed the payment method")
	}
	extra := readData[paymentMethodResource](t, a.request(http.MethodPost, paymentMethodsURL, writer.Plaintext, "",
		`{"name":"Cash"}`, 201))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the payment method lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, token), 204)
	updated := readData[paymentMethodResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if updated.Name != "Bank transfer" || updated.IsCheque {
		t.Fatal("machine update did not succeed after lease release")
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
}
