package postingtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/reporting"
)

// The details that invoice settings show or hide must be stored and printed.
func TestCompanyDetailsSaveAndPrint(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{"name":"Detail Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	base := "/api/lineledger/companies/" + created["slug"].(string)
	updated := created["updated"].(string)
	for _, bad := range []string{`"website":"javascript:alert(1)"`, `"website":"ftp://detail.test"`, `"email":"not an email"`, `"organization_type":"charity"`} {
		env.doJSON(t, http.MethodPut, base+"/settings", `{`+bad+`,"expected_updated":"`+updated+`"}`, http.StatusUnprocessableEntity)
	}
	want := map[string]string{"legal_name": "Detail Holdings LLC", "phone": "555-0142", "email": "hello@detail.test",
		"website": "https://detail.test", "address_line1": "12 Quay Street", "address_city": "Tacoma"}
	body, _ := json.Marshal(want)
	env.doJSON(t, http.MethodPut, base+"/settings", strings.TrimSuffix(string(body), "}")+`,"expected_updated":"`+updated+`"}`, http.StatusOK)
	got := env.doJSON(t, http.MethodGet, base+"/settings", "", http.StatusOK)
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %s", key, got[key], value)
		}
	}
	env.doJSON(t, http.MethodPut, base+"/invoice-settings", `{"tax_number":"91-1234567","show_legal_name":true,"show_company_email":true,"show_company_website":true}`, http.StatusOK)
	if got := env.doJSON(t, http.MethodGet, base+"/invoice-settings", "", http.StatusOK); got["tax_number"] != "91-1234567" {
		t.Errorf("tax number = %v", got["tax_number"])
	}
	want["tax_number"] = "Tax No. 91-1234567"
	render := func() string {
		company, err := env.app.FindRecordById("companies", created["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		var pdf bytes.Buffer
		if err := reporting.PrintDocumentPDF(&pdf, reporting.NewDocumentPDF(company, "Invoice", "1")); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(strings.Join(pdfStreams(pdf.Bytes()), ""), "\x00", "")
	}
	shown := render()
	for _, value := range want {
		if !strings.Contains(shown, value) {
			t.Errorf("document misses %q", value)
		}
	}
	env.doJSON(t, http.MethodPut, base+"/invoice-settings", `{"show_legal_name":false,"show_company_address":false,"show_company_phone":false,"show_company_email":false,"show_company_website":false,"show_tax_number":false}`, http.StatusOK)
	hidden := render()
	for _, value := range want {
		if strings.Contains(hidden, value) {
			t.Errorf("document still shows %q", value)
		}
	}
}
