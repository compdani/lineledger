package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// newSalesTemplateRouteEnv mounts invoice documents, the staff form/template
// routes, the sales pickers and the PDF printer on one mux.
func newSalesTemplateRouteEnv(t *testing.T) *bankRecTestEnv {
	t.Helper()
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(router, env.policy, env.service)
	web.RegisterSalesDocumentOptionsRoutes(router, env.policy)
	web.RegisterSalesTemplateRoutes(router, env.policy, env.service)
	env.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestStaffFormStylesInvoiceFieldsAndPDF(t *testing.T) {
	env := newSalesTemplateRouteEnv(t)
	ar := env.insertAccount(env.company, 9901200, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 9904000, "4000", "Services", "income", "income", "credit", "")
	contact := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 990601, "company": env.company.Id, "display_name": "Styled Customer",
		"is_customer": true, "is_active": true, "email": "styled@example.test",
		"billing_line1": "15 Market Street", "billing_city": "Austin", "billing_region": "TX",
		"shipping_line1": "99 Dock Road", "shipping_city": "Laval", "shipping_region": "TX",
	})
	_, listsTok := env.createStaffMember(env.company, "Lena Lists", "lists-style@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})
	_, customersTok := env.createStaffMember(env.company, "Cara Customers", "customers-style@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	_, accountingTok := env.createStaffMember(env.company, "Abe Accounting", "accounting-style@example.test", auth.RoleCustom, []string{string(auth.SectionAccounting)})

	const base = web.APIPrefix + "/companies/juniper-co"
	// Lists gates the settings list exactly as Laravel's lists.form-styles does.
	env.doJSON(http.MethodGet, base+"/form-styles", "", customersTok, http.StatusForbidden)
	env.doJSON(http.MethodGet, base+"/form-styles", "", accountingTok, http.StatusForbidden)
	env.doJSON(http.MethodPost, base+"/form-styles", `{"name":"Modern Blue","accent_color":"blue"}`, listsTok, http.StatusUnprocessableEntity)
	style := readJSON[ledger.FormStyleResult](t, env.doJSON(http.MethodPost, base+"/form-styles",
		`{"name":"Modern Blue","layout":"airy","show_logo":false,"accent_color":"#aa12bc","footer_message":"Style footer wins","is_default":true,"is_active":true}`,
		listsTok, http.StatusCreated))
	if style.ID == 0 || style.Layout != "airy" || style.ShowLogo || !style.IsDefault || !style.IsActive {
		t.Fatalf("created style = %+v", style)
	}
	otherStyle := readJSON[ledger.FormStyleResult](t, env.doJSON(http.MethodPost, base+"/form-styles",
		`{"name":"Plain","layout":"classic"}`, listsTok, http.StatusCreated))
	if otherStyle.IsDefault || !otherStyle.ShowLogo || otherStyle.Layout != "classic" {
		t.Fatalf("second style should stay non-default with defaults: %+v", otherStyle)
	}
	// Editing needs the edit lease once another member holds it.
	holder, _ := env.createStaffMember(env.company, "Hank Holder", "holder-style@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})
	styleRecord, err := env.app.FindFirstRecordByFilter(ledger.CollectionFormStyles, "company = {:company} && public_id = {:id}",
		map[string]any{"company": env.company.Id, "id": style.ID})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := editlock.New(nil, nil).Acquire(env.app, holder.Id, env.company.Id, ledger.CollectionFormStyles, styleRecord.Id, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire style lease = %+v err=%v", lease, err)
	}
	env.doJSON(http.MethodPut, base+"/form-styles/"+strconv.FormatInt(style.ID, 10),
		`{"name":"Renamed"}`, listsTok, http.StatusLocked)
	if err := editlock.New(nil, nil).Release(env.app, holder.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	updated := readJSON[ledger.FormStyleResult](t, env.doJSON(http.MethodPut, base+"/form-styles/"+strconv.FormatInt(style.ID, 10),
		`{"name":"Modern Blue","layout":"classic","show_logo":false,"accent_color":"#aa12bc","footer_message":"Style footer wins","is_default":true,"is_active":true}`,
		listsTok, http.StatusOK))
	if updated.Name != "Modern Blue" || updated.Layout != "classic" {
		t.Fatalf("updated style = %+v", updated)
	}

	invoice := readJSON[ledger.InvoiceResult](t, env.doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":990601,"invoice_no":"INV-STYLE-1","invoice_date":"2026-06-09","due_date":"2026-07-09",`+
			`"form_style_id":`+strconv.FormatInt(style.ID, 10)+`,"ship_date":"2026-06-10","ship_via":"Purolator","fob":"Origin",`+
			`"tracking_no":"TRK-55821","customer_message":"Thanks for your business.",`+
			`"lines":[{"account_id":9904000,"description":"Styled services","quantity":"1","unit_price_cents":10000}]}`,
		env.ownerTok, http.StatusCreated))
	if invoice.FormStyleID != style.ID || invoice.ShipDate != "2026-06-10" || invoice.ShipVia != "Purolator" ||
		invoice.FOB != "Origin" || invoice.TrackingNo != "TRK-55821" || invoice.CustomerMessage != "Thanks for your business." {
		t.Fatalf("invoice fields = %+v", invoice)
	}
	detail := readJSON[struct {
		ledger.InvoiceResult
		ContactName string `json:"contact_name"`
	}](t, env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", customersTok, http.StatusOK))
	if detail.ContactName != contact.GetString("display_name") || detail.CustomerMessage != invoice.CustomerMessage {
		t.Fatalf("detail = %+v", detail)
	}
	pdf := env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10)+"/print", "", customersTok, http.StatusOK)
	assertPrintedText(t, pdf.Body.Bytes(), "INV-STYLE-1", "Style footer wins", "Thanks for your business.",
		"Purolator", "Origin", "TRK-55821", "99 Dock Road")

	// A staff edit that omits the message must not erase a message set through
	// MCP; the form always sends it, so an empty string still clears.
	env.doJSON(http.MethodPut, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10),
		`{"contact_id":990601,"invoice_no":"INV-STYLE-1","invoice_date":"2026-06-09","due_date":"2026-07-09",`+
			`"form_style_id":`+strconv.FormatInt(style.ID, 10)+`,"ship_date":"2026-06-10","ship_via":"Purolator","fob":"Origin",`+
			`"tracking_no":"TRK-55821","lines":[{"account_id":9904000,"description":"Styled services","quantity":"1","unit_price_cents":10000}]}`,
		env.ownerTok, http.StatusOK)
	preserved := readJSON[ledger.InvoiceResult](t, env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", env.ownerTok, http.StatusOK))
	if preserved.CustomerMessage != "Thanks for your business." {
		t.Fatalf("message erased by an edit that omitted it: %+v", preserved)
	}
	env.doJSON(http.MethodPut, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10),
		`{"contact_id":990601,"invoice_no":"INV-STYLE-1","invoice_date":"2026-06-09","due_date":"2026-07-09",`+
			`"form_style_id":`+strconv.FormatInt(style.ID, 10)+`,"customer_message":"",`+
			`"lines":[{"account_id":9904000,"description":"Styled services","quantity":"1","unit_price_cents":10000}]}`,
		env.ownerTok, http.StatusOK)
	cleared := readJSON[ledger.InvoiceResult](t, env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", env.ownerTok, http.StatusOK))
	if cleared.CustomerMessage != "" {
		t.Fatalf("explicit empty customer_message did not clear: %+v", cleared)
	}

	// A style from another company is refused on the invoice field, not stored.
	other := env.saveRecord("companies", map[string]any{
		"name": "Other LLC", "slug": "other-style", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	foreign := env.saveRecord(ledger.CollectionFormStyles, map[string]any{
		"public_id": 77, "company": other.Id, "name": "Foreign", "is_active": true,
	})
	refused := env.doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":990601,"invoice_date":"2026-06-09","form_style_id":`+strconv.FormatInt(foreign.GetInt64("public_id"), 10)+`,"lines":[{"account_id":9904000,"quantity":"1","unit_price_cents":100}]}`,
		env.ownerTok, http.StatusUnprocessableEntity)
	if !strings.Contains(refused.Body.String(), "form_style_id") {
		t.Fatalf("foreign style refusal = %s", refused.Body.String())
	}
}

func TestStaffInvoiceTemplatesCRUDLeaseAndAccess(t *testing.T) {
	env := newSalesTemplateRouteEnv(t)
	ar := env.insertAccount(env.company, 9911200, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 9914000, "4000", "Services", "income", "income", "credit", "")
	contact := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 991601, "company": env.company.Id, "display_name": "Template Customer",
		"is_customer": true, "is_active": true,
	})
	_, customersTok := env.createStaffMember(env.company, "Cara Customers", "customers-template@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	_, listsTok := env.createStaffMember(env.company, "Lena Lists", "lists-template@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})

	const base = web.APIPrefix + "/companies/juniper-co"
	env.doJSON(http.MethodGet, base+"/invoice-templates", "", listsTok, http.StatusForbidden)
	template := readJSON[ledger.InvoiceTemplateResult](t, env.doJSON(http.MethodPost, base+"/invoice-templates",
		`{"name":"Standard package","is_active":true,"lines":[`+
			`{"account_id":9914000,"description":"Consulting","quantity":"10","unit_price_cents":10000},`+
			`{"account_id":9914000,"description":"Placeholder","quantity":"0","unit_price_cents":2500}]}`,
		customersTok, http.StatusCreated))
	if template.ID == 0 || len(template.Lines) != 2 || template.Lines[0].LineOrder != 0 || template.Lines[1].Quantity != "0.0000" {
		t.Fatalf("created template = %+v", template)
	}
	list := readJSON[struct {
		Items []ledger.InvoiceTemplateResult `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/invoice-templates", "", customersTok, http.StatusOK))
	if len(list.Items) != 1 || list.Items[0].Name != "Standard package" {
		t.Fatalf("template list = %+v", list)
	}
	// Applying a template is just the invoice write: line account, price and
	// quantity survive and the line set can be posted.
	invoice := readJSON[ledger.InvoiceResult](t, env.doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":991601,"invoice_no":"INV-TPL-1","invoice_date":"2026-06-01","due_date":"2026-07-01",`+
			`"lines":[{"account_id":9914000,"description":"Consulting","quantity":"10","unit_price_cents":10000}]}`,
		customersTok, http.StatusCreated))
	env.doJSON(http.MethodPost, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10)+"/actions/post", "", customersTok, http.StatusOK)

	updated := readJSON[ledger.InvoiceTemplateResult](t, env.doJSON(http.MethodPut, base+"/invoice-templates/"+strconv.FormatInt(template.ID, 10),
		`{"name":"Renamed","is_active":true,"lines":[{"account_id":9914000,"description":"Only line","quantity":"3","unit_price_cents":5000}]}`,
		customersTok, http.StatusOK))
	if updated.Name != "Renamed" || len(updated.Lines) != 1 || updated.Lines[0].Description != "Only line" {
		t.Fatalf("updated template = %+v", updated)
	}

	templateRecord, err := env.app.FindFirstRecordByFilter(ledger.CollectionInvoiceTemplates, "company = {:company} && public_id = {:id}",
		map[string]any{"company": env.company.Id, "id": template.ID})
	if err != nil {
		t.Fatal(err)
	}
	holder, _ := env.createStaffMember(env.company, "Hank Holder", "holder-template@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	lease, err := editlock.New(nil, nil).Acquire(env.app, holder.Id, env.company.Id, ledger.CollectionInvoiceTemplates, templateRecord.Id, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire template lease = %+v err=%v", lease, err)
	}
	env.doJSON(http.MethodPut, base+"/invoice-templates/"+strconv.FormatInt(template.ID, 10),
		`{"name":"Blocked","lines":[{"quantity":"1","unit_price_cents":1}]}`, customersTok, http.StatusLocked)
	env.doJSON(http.MethodDelete, base+"/invoice-templates/"+strconv.FormatInt(template.ID, 10), "", customersTok, http.StatusLocked)
	if err := editlock.New(nil, nil).Release(env.app, holder.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodDelete, base+"/invoice-templates/"+strconv.FormatInt(template.ID, 10), "", customersTok, http.StatusNoContent)
	deleted := readJSON[struct {
		Items []ledger.InvoiceTemplateResult `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/invoice-templates", "", customersTok, http.StatusOK))
	if len(deleted.Items) != 0 {
		t.Fatalf("soft-deleted template is still listed: %+v", deleted)
	}
	env.doJSON(http.MethodGet, base+"/invoice-templates/"+strconv.FormatInt(template.ID, 10), "", customersTok, http.StatusNotFound)

	// Inactive templates remain manageable, but never appear in the invoice picker.
	readJSON[ledger.InvoiceTemplateResult](t, env.doJSON(http.MethodPost, base+"/invoice-templates",
		`{"name":"Inactive package","is_active":false,"lines":[{"account_id":9914000,"quantity":"1","unit_price_cents":1}]}`,
		customersTok, http.StatusCreated))
	// The options payload the invoice screen reads carries the picker data.
	options := env.doJSON(http.MethodGet, base+"/invoices/options", "", env.ownerTok, http.StatusOK)
	if !strings.Contains(options.Body.String(), `"show_template":true`) ||
		!strings.Contains(options.Body.String(), `"invoice_templates":[]`) {
		t.Fatalf("invoice options = %s", options.Body.String())
	}
	_ = contact
}

func readJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	return value
}
