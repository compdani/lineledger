package postingtest

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
)

// Either section can open the editor, not only the save route.
func TestRecurringDocumentLeaseFollowsEitherSection(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-documents/"
	locks := editlock.New(e.policy, nil)
	for kind, body := range map[string]string{
		"invoice": `"contact_id":6001,"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]`,
		"bill":    `"contact_id":6002,"bill_type":"vendor","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]`,
	} {
		var created struct {
			ID string `json:"id"`
		}
		e.json(http.MethodPost, base+kind, `{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02","end_type":"never","automation_mode":"draft",`+body+`}`,
			e.ownerTok, http.StatusCreated, &created)
		for _, user := range []*core.Record{e.customers, e.vendors} {
			got, err := locks.Acquire(e.app, user.Id, e.company.Id, editlock.ResourceRecurringDocuments, created.ID, false)
			if err != nil || !got.Acquired {
				t.Fatalf("%s lease for %s = %+v, %v", kind, user.GetString("name"), got, err)
			}
			beat, err := locks.Heartbeat(e.app, user.Id, got.Token, true)
			if err != nil || beat.Status != editlock.StatusHeld {
				t.Fatalf("%s heartbeat for %s = %+v, %v", kind, user.GetString("name"), beat, err)
			}
			if err := locks.Release(e.app, user.Id, got.Token); err != nil {
				t.Fatal(err)
			}
		}
		for _, user := range []*core.Record{e.accounting, e.banking} {
			if got, err := locks.Acquire(e.app, user.Id, e.company.Id, editlock.ResourceRecurringDocuments, created.ID, false); err == nil {
				t.Fatalf("%s lease for %s = %+v", kind, user.GetString("name"), got)
			}
		}
		// Another company's owner cannot reach it through their own company.
		if got, err := locks.Acquire(e.app, e.multi.Id, e.other.Id, editlock.ResourceRecurringDocuments, created.ID, false); err == nil {
			t.Fatalf("foreign lease = %+v", got)
		}
		// A lease ends when the member loses both sections.
		got, err := locks.Acquire(e.app, e.vendors.Id, e.company.Id, editlock.ResourceRecurringDocuments, created.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		member, err := e.app.FindFirstRecordByFilter("company_members", "company = {:c} && user = {:u}", dbx.Params{"c": e.company.Id, "u": e.vendors.Id})
		if err != nil {
			t.Fatal(err)
		}
		setSections := func(section auth.Section) {
			member.Set("sections", []string{string(section)})
			if err := e.app.Save(member); err != nil {
				t.Fatal(err)
			}
		}
		setSections(auth.SectionBanking)
		if beat, err := locks.Heartbeat(e.app, e.vendors.Id, got.Token, true); err == nil && beat.Status == editlock.StatusHeld {
			t.Fatalf("lease survived losing both sections: %+v", beat)
		}
		setSections(auth.SectionVendors)
	}
	// With either section switched off, the lease is refused like the page.
	row, err := e.app.FindFirstRecordByFilter("recurring_documents", "company = {:c} && document_kind = 'bill'", dbx.Params{"c": e.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	e.record("site_settings", map[string]any{"key": "disabled_sections", "value": []string{"customers"}, "enabled": true})
	if got, err := locks.Acquire(e.app, e.vendors.Id, e.company.Id, editlock.ResourceRecurringDocuments, row.Id, false); err == nil {
		t.Fatalf("lease with Customers off = %+v", got)
	}
}

func TestRecurringDocumentOptionsAreCompleteAndCompanyScoped(t *testing.T) {
	e := newParityEnv(t)
	for i := range int64(520) {
		e.contact(20000+i, fmt.Sprintf("Bulk %03d", i), map[string]any{"is_customer": true})
	}
	term := e.record("payment_terms", map[string]any{"company": e.company.Id, "public_id": 910, "name": "Net 45", "days": 45, "is_active": true})
	e.contact(21001, "Recurring vendor", map[string]any{"is_vendor": true, "default_terms": term.Id, "default_tax_code": e.tax5.Id})
	e.contact(21000, "Archived", map[string]any{"is_customer": true, "is_active": false})
	e.record("classifications", map[string]any{"public_id": 910, "company": e.other.Id, "name": "Other class", "is_active": true})
	var options struct {
		Contacts []struct {
			ID      int64 `json:"id"`
			TermsID int64 `json:"default_terms_id"`
			TaxID   int64 `json:"default_tax_code_id"`
		} `json:"contacts"`
		Accounts []struct {
			ID int64 `json:"id"`
		} `json:"accounts"`
		Classes []any `json:"classifications"`
		Items   []any `json:"items"`
	}
	e.json(http.MethodGet, e.base("parity-co")+"/recurring-documents/options?kind=bill", "", e.vendorsTok, http.StatusOK, &options)
	if len(options.Contacts) != 2 {
		t.Fatalf("bill contacts = %+v, want the two active vendors", options.Contacts)
	}
	for _, contact := range options.Contacts {
		if contact.ID != 6002 && contact.ID != 21001 {
			t.Fatalf("bill options list contact %d", contact.ID)
		}
		if contact.ID == 21001 && (contact.TermsID != 910 || contact.TaxID != 301) {
			t.Fatalf("recurring vendor options = %+v", contact)
		}
	}
	e.json(http.MethodGet, e.base("parity-co")+"/recurring-documents/options?kind=invoice", "", e.vendorsTok, http.StatusOK, &options)
	if len(options.Contacts) != 521 {
		t.Fatalf("invoice contacts = %d, want 521", len(options.Contacts))
	}
	for _, contact := range options.Contacts {
		if contact.ID == 21000 || contact.ID == 6101 || contact.ID == 6002 || contact.ID == 6003 {
			t.Fatalf("invoice options list contact %d", contact.ID)
		}
	}
	for _, account := range options.Accounts {
		if account.ID == 6001 {
			t.Fatal("another company's account is listed")
		}
	}
	if options.Classes != nil || options.Items == nil {
		t.Fatalf("class and item lists = %v, %v", options.Classes, options.Items)
	}
}

func TestRecurringDocumentAppliesDefaultsFromInlineContact(t *testing.T) {
	e := newParityEnv(t)
	term := e.record("payment_terms", map[string]any{"company": e.company.Id, "public_id": 910, "name": "Net 45", "days": 45, "is_active": true})
	chosenTax := e.record("tax_codes", map[string]any{
		"company": e.company.Id, "public_id": 302, "tax_agency": e.agency.Id,
		"code": "OTHER", "name": "Other Sales Tax", "rate": "2", "applies_to": "sale_only", "is_active": true,
	})
	// Simulate creation with defaults. Normal name-only creation leaves both blank.
	e.app.OnRecordCreate("contacts").BindFunc(func(event *core.RecordEvent) error {
		event.Record.Set("default_terms", term.Id)
		event.Record.Set("default_tax_code", e.tax5.Id)
		return event.Next()
	})
	body := fmt.Sprintf(`{
		"contact_id":0,"new_contact_name":"Inline defaults","name":"Monthly",
		"automation_mode":"draft","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,
		"start_date":"2026-05-01","end_type":"never",
		"lines":[
			{"account_id":%d,"description":"Blank","quantity":"1","unit_price_cents":1000},
			{"account_id":%d,"description":"Chosen","quantity":"1","unit_price_cents":1000,"tax_code_id":%d}
		]
	}`, e.income.GetInt64("public_id"), e.income.GetInt64("public_id"), chosenTax.GetInt64("public_id"))
	var result struct {
		TermsID int64 `json:"terms_id"`
		Lines   []struct {
			TaxID int64 `json:"tax_code_id"`
		} `json:"lines"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/recurring-documents/invoice",
		body, e.customersTok, http.StatusCreated, &result)
	if result.TermsID != 910 || len(result.Lines) != 2 || result.Lines[0].TaxID != 301 || result.Lines[1].TaxID != 302 {
		t.Fatalf("inline contact defaults = %+v", result)
	}
}

// Every company settings route for every kind of member. Each sign-in has
// passed the two-factor check, so a 403 comes from the permission rule.
func TestCompanySettingsPermissionTable(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Cedar Ridge Trading","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID, base := created["id"].(string), "/api/lineledger/companies/"+created["slug"].(string)
	target, _ := env.addCompanyStaff(t, companyID, "Target", "target@example.test", auth.RoleAccountant, nil)
	const missing = "aaaaaaaaaaaaaaa"
	type route struct{ method, path, body string }
	read := []route{{"GET", "/settings", ""}, {"GET", "/branding", ""}, {"GET", "/members", ""}, {"GET", "/invitations", ""}}
	write := []route{
		{"PUT", "/settings", `{}`}, {"PUT", "/branding", `{}`}, {"POST", "/branding/logo/logo", ""}, {"DELETE", "/branding/logo/logo", ""},
		{"POST", "/invitations", `{"email":"bad","role":"accountant"}`},
		{"POST", "/invitations/" + missing + "/resend", ""}, {"DELETE", "/invitations/" + missing, ""},
	}
	owner := []route{
		{"PUT", "/members/" + target.Id, `{"role":"nonsense"}`}, {"DELETE", "/members/" + missing, ""}, {"DELETE", "", `{"name":"wrong"}`},
	}
	check := func(who, token string, routes []route, allowed bool) {
		t.Helper()
		for _, r := range routes {
			req := httptest.NewRequest(r.method, base+r.path, strings.NewReader(r.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			env.mux.ServeHTTP(res, req)
			if (res.Code != http.StatusForbidden) != allowed || res.Code == http.StatusUnauthorized || res.Code >= 500 {
				t.Errorf("%s %s %s = %d, allowed %t: %s", who, r.method, r.path, res.Code, allowed, res.Body)
			}
		}
	}
	for _, who := range []struct {
		name               string
		role               auth.CompanyRole
		sections           []string
		read, write, owner bool
	}{
		{"owner", auth.RoleOwner, nil, true, true, true},
		{"admin", auth.RoleAdmin, nil, true, true, false},
		{"settings", auth.RoleCustom, []string{string(auth.SectionSettings)}, true, false, false},
		{"lists", auth.RoleCustom, []string{string(auth.SectionLists)}, false, false, false},
		{"accountant", auth.RoleAccountant, nil, false, false, false},
	} {
		_, token := env.addCompanyStaff(t, companyID, who.name, "table-"+who.name+"@example.test", who.role, who.sections)
		recordCompanyStepUp(t, env.app, token)
		check(who.name, token, read, who.read)
		check(who.name, token, write, who.write)
		check(who.name, token, owner, who.owner)
	}
	// The services refuse a read-only member without the route's help.
	member, _ := env.addCompanyStaff(t, companyID, "Reader", "reader@example.test", auth.RoleCustom, []string{string(auth.SectionSettings)})
	actor, err := env.policy.ResolvePrincipal(env.app, member)
	if err != nil {
		t.Fatal(err)
	}
	slug := created["slug"].(string)
	_, brandErr := env.service.UpdateBranding(t.Context(), actor, slug, companies.UpdateBrandingInput{}, nil)
	_, deleteErr := env.service.DeleteBrandingLogo(t.Context(), actor, slug, companies.BrandingLogo, nil)
	for name, err := range map[string]error{"branding": brandErr, "logo delete": deleteErr} {
		if !errors.Is(err, access.ErrPermissionDenied) {
			t.Errorf("%s service = %v", name, err)
		}
	}
}

func TestBankReconciliationStatementAuditAndType(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9101, "1000", "Operating", "asset", "bank", "debit", "")
	base := "/api/lineledger/companies/juniper-co/bank-reconciliations"
	payload := `{"account_id":9101,"statement_date":"2026-01-31","ending_balance_cents":1}`
	pdf := []byte("%PDF-1.7\n")
	// A type the import accepts elsewhere is still refused as an attachment.
	if res := bankRecMultipart(t, env, base, env.ownerTok, payload, "statement.csv", []byte("Date,Amount\n")); res.Code != http.StatusBadRequest {
		t.Fatalf("csv attachment = %d: %s", res.Code, res.Body)
	}
	if res := bankRecMultipart(t, env, base, env.ownerTok, payload, "statement.pdf", pdf); res.Code != http.StatusCreated {
		t.Fatalf("pdf attachment = %d: %s", res.Code, res.Body)
	}
	row, err := env.app.FindFirstRecordByFilter("ll_audit_rows", "company = {:c} && action = 'attachment.uploaded'", dbx.Params{"c": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	// httptest requests come from 192.0.2.1.
	if raw := fmt.Sprint(row.PublicExport(), row.GetString("request_details"), row.GetString("actor_ip")); !strings.Contains(raw, "192.0.2.1") {
		t.Fatalf("statement audit row has no request details: %s", raw)
	}
}
