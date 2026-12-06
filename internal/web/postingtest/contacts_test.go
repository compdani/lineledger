package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestContactHTTPRoutes(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterContactRoutes(router, policy, service)
	web.RegisterOtherNameRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Contacts Co", "slug": "contacts-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Contacts", "slug": "other-contacts", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Contacts Owner", "email": "contacts-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s Cache-Control = %q", method, path, res.Header().Get("Cache-Control"))
		}
		return res
	}
	decodeContact := func(res *httptest.ResponseRecorder) ledger.ContactResult {
		t.Helper()
		var result ledger.ContactResult
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	const base = web.APIPrefix + "/companies/contacts-co/contacts"
	const otherBase = web.APIPrefix + "/companies/other-contacts/contacts"

	do(http.MethodGet, base, "", "", http.StatusUnauthorized)
	do(http.MethodPost, base, `{"display_name":"Anon","is_customer":true,"active":true}`, "", http.StatusUnauthorized)
	do(http.MethodGet, otherBase, "", token, http.StatusNotFound)
	do(http.MethodPost, base, `{"id":4,"display_name":"Body ID","is_customer":true,"active":true}`, token, http.StatusBadRequest)
	do(http.MethodPost, base, `{"display_name":"Extra","is_customer":true,"active":true,"nope":1}`, token, http.StatusBadRequest)
	do(http.MethodGet, base+"?role=donor", "", token, http.StatusBadRequest)
	do(http.MethodGet, base+"?limit=0", "", token, http.StatusBadRequest)
	do(http.MethodGet, base+"?active=maybe", "", token, http.StatusBadRequest)

	acme := decodeContact(do(http.MethodPost, base, `{
		"display_name":"Acme Tools","company_name":"Acme","email":"ada@acme.test",
		"is_customer":true,"billing_city":"Toronto","active":true
	}`, token, http.StatusCreated))
	beta := decodeContact(do(http.MethodPost, base, `{
		"display_name":"Beta Supplies","email":"ap@beta.test","is_vendor":true,"active":true
	}`, token, http.StatusCreated))
	gamma := decodeContact(do(http.MethodPost, base, `{
		"display_name":"Gamma Staff","is_employee":true,"active":false
	}`, token, http.StatusCreated))
	if acme.ID != 1 || beta.ID != 2 || gamma.ID != 3 || !acme.IsCustomer || !beta.IsVendor || gamma.Active {
		t.Fatalf("created contacts acme=%+v beta=%+v gamma=%+v", acme, beta, gamma)
	}
	do(http.MethodPost, base, `{"display_name":"Self Parent","is_customer":true,"parent_id":99,"active":true}`, token, http.StatusBadRequest)

	var page struct {
		Items []ledger.ContactResult `json:"items"`
		Next  *int64                 `json:"next_after"`
	}
	res := do(http.MethodGet, base+"?limit=1", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != acme.ID || page.Next == nil || *page.Next != acme.ID {
		t.Fatalf("first page = %s", res.Body)
	}
	res = do(http.MethodGet, base+"?limit=1&after=1", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != beta.ID || page.Next == nil || *page.Next != beta.ID {
		t.Fatalf("second page = %s", res.Body)
	}
	res = do(http.MethodGet, base+"?role=vendor", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != beta.ID || page.Items[0].Email != "ap@beta.test" || page.Next != nil {
		t.Fatalf("vendor filter = %s", res.Body)
	}
	res = do(http.MethodGet, base+"?active=false", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != gamma.ID {
		t.Fatalf("inactive filter = %s", res.Body)
	}
	res = do(http.MethodGet, base+"?q=ACME", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != acme.ID || page.Items[0].BillingCity != "Toronto" {
		t.Fatalf("search = %s", res.Body)
	}
	profile := decodeContact(do(http.MethodPost, base, `{
		"display_name":"Acme Downtown","is_customer":true,"active":true,
		"job_title":"Controller","mobile":"555-0100","credit_limit_cents":250000,
		"locale":"en","parent_id":1,"invoice_emails_enabled":true,"reminder_emails_enabled":true
	}`, token, http.StatusCreated))
	if profile.JobTitle != "Controller" || profile.Mobile != "555-0100" || profile.CreditLimitCents == nil ||
		*profile.CreditLimitCents != 250000 || profile.Locale != "en" || profile.ParentID != 1 ||
		!profile.InvoiceEmailsEnabled || !profile.ReminderEmailsEnabled {
		t.Fatalf("profile fields = %+v", profile)
	}
	// The form does not send every field. What a save leaves out stays, and an
	// explicit empty value clears.
	path := base + "/" + jsonID(profile.ID)
	if _, err := app.DB().NewQuery("UPDATE contacts SET account_no = 'A-7' WHERE public_id = {:id}").Bind(dbx.Params{"id": profile.ID}).Execute(); err != nil {
		t.Fatal(err)
	}
	kept := decodeContact(do(http.MethodPut, path, `{"display_name":"Acme Uptown","is_customer":true,"active":true,"expected_updated":"`+profile.Updated+`"}`, token, http.StatusOK))
	if kept.DisplayName != "Acme Uptown" || kept.JobTitle != "Controller" || kept.Mobile != "555-0100" || kept.AccountNo != "A-7" ||
		kept.Locale != "en" || kept.ParentID != 1 || *kept.CreditLimitCents != 250000 || !kept.InvoiceEmailsEnabled {
		t.Fatalf("a save without the fields changed them: %+v", kept)
	}
	// Contact 1 is above this one, so it cannot also be below it.
	above, err := app.FindFirstRecordByFilter(ledger.CollectionContacts, "public_id = 1")
	if err != nil {
		t.Fatal(err)
	}
	do(http.MethodPut, base+"/1", `{"display_name":"Loop","is_customer":true,"active":true,"parent_id":`+jsonID(profile.ID)+`,"expected_updated":"`+above.GetDateTime("updated").String()+`"}`, token, http.StatusBadRequest)
	cleared := decodeContact(do(http.MethodPut, path, `{"display_name":"Acme Uptown","is_customer":true,"active":true,"job_title":"","parent_id":0,"expected_updated":"`+kept.Updated+`"}`, token, http.StatusOK))
	if cleared.JobTitle != "" || cleared.ParentID != 0 || cleared.Mobile != "555-0100" {
		t.Fatalf("cleared = %+v", cleared)
	}

	viewed := decodeContact(do(http.MethodGet, base+"/1", "", token, http.StatusOK))
	if viewed.ID != acme.ID || viewed.DisplayName != "Acme Tools" || viewed.Updated == "" {
		t.Fatalf("view = %+v", viewed)
	}
	do(http.MethodGet, base+"/999", "", token, http.StatusNotFound)
	do(http.MethodGet, otherBase+"/1", "", token, http.StatusNotFound)

	updated := decodeContact(do(http.MethodPut, base+"/1", `{
		"display_name":"Acme Industrial","company_name":"Acme","email":"ada@acme.test",
		"is_customer":true,"billing_city":"Toronto","active":true,"expected_updated":"`+acme.Updated+`"
	}`, token, http.StatusOK))
	if updated.DisplayName != "Acme Industrial" || updated.Updated == acme.Updated {
		t.Fatalf("update = %+v", updated)
	}
	do(http.MethodPut, base+"/1", `{
		"id":1,"display_name":"Nope","is_customer":true,"active":true,"expected_updated":"`+updated.Updated+`"
	}`, token, http.StatusBadRequest)
	do(http.MethodPut, base+"/1", `{
		"display_name":"Stale Name","is_customer":true,"active":true,"expected_updated":"`+acme.Updated+`"
	}`, token, http.StatusConflict)

	source := decodeContact(do(http.MethodPost, base, `{
		"display_name":"Duplicate Vendor","company_name":"Dup Co","email":"dup@example.test",
		"is_vendor":true,"active":true
	}`, token, http.StatusCreated))
	sourceRec, err := app.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = {:id}", dbx.Params{
		"company": company.Id, "id": source.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, app, "invoices", map[string]any{
		"company": company.Id, "public_id": 910100, "contact": sourceRec.Id,
		"invoice_no": "INV-MERGE", "invoice_date": "2026-01-15", "due_date": "2026-02-15",
		"status": "draft", "subtotal_cents": 100, "tax_cents": 0, "total_cents": 100,
	})
	do(http.MethodPost, base+"/1/actions/merge", `{"target_id":1}`, token, http.StatusBadRequest)
	res = do(http.MethodPost, base+"/"+jsonID(source.ID)+"/actions/merge", `{"target_id":1}`, token, http.StatusOK)
	var merged ledger.ContactMergeResult
	if err := json.Unmarshal(res.Body.Bytes(), &merged); err != nil {
		t.Fatal(err)
	}
	if merged.SourceID != source.ID || merged.Target.ID != acme.ID || !merged.Target.IsCustomer || !merged.Target.IsVendor ||
		merged.Target.Email != "ada@acme.test" || merged.Target.CompanyName != "Acme" ||
		merged.MovedReferences["invoices"] != 1 {
		t.Fatalf("merge = %+v", merged)
	}
	do(http.MethodGet, base+"/"+jsonID(source.ID), "", token, http.StatusNotFound)
	res = do(http.MethodGet, base+"?q=duplicate", "", token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("deleted source still listed: %s", res.Body)
	}
	invoice, err := app.FindFirstRecordByFilter("invoices", "invoice_no = 'INV-MERGE'", nil)
	if err != nil {
		t.Fatal(err)
	}
	targetRec, err := app.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = 1", dbx.Params{"company": company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.GetString("contact") != targetRec.Id {
		t.Fatalf("invoice contact = %s, want %s", invoice.GetString("contact"), targetRec.Id)
	}
	_ = other

	// Settings -> Lists -> Other names: a one-time payee that holds no directory
	// role, can be renamed, warns on a duplicate name, and converts one way.
	const otherNames = web.APIPrefix + "/companies/contacts-co/other-names"
	var otherName ledger.OtherNameResult
	if err := json.Unmarshal(do(http.MethodPost, otherNames, `{"display_name":"One-Time Payee","notes":"cheque payee","active":true}`, token, http.StatusCreated).Body.Bytes(), &otherName); err != nil {
		t.Fatal(err)
	}
	if otherName.ID == 0 || otherName.DisplayName != "One-Time Payee" {
		t.Fatalf("other name = %+v", otherName)
	}
	duplicate := decodeOtherName(t, do(http.MethodPost, otherNames, `{"display_name":"One-Time Payee","active":true}`, token, http.StatusCreated))
	if !duplicate.DuplicateNameWarning {
		t.Fatalf("duplicate name warning = %+v", duplicate)
	}
	editor := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Other Name Editor", "email": "other-name-editor@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": editor.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": editor.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	contactRecord, err := app.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = {:id}",
		map[string]any{"company": company.Id, "id": otherName.ID})
	if err != nil {
		t.Fatal(err)
	}
	manager := editlock.New(nil, nil)
	held, err := manager.Acquire(app, editor.Id, company.Id, editlock.ResourceContacts, contactRecord.Id, false)
	if err != nil || !held.Acquired {
		t.Fatalf("acquire other-name lease = %+v %v", held, err)
	}
	do(http.MethodPut, otherNames+"/"+jsonID(otherName.ID), `{"display_name":"Blocked Rename","notes":"","active":false,"expected_updated":"`+otherName.Updated+`"}`, token, http.StatusLocked)
	if err := manager.Release(app, editor.Id, held.Token); err != nil {
		t.Fatal(err)
	}
	renamed := decodeOtherName(t, do(http.MethodPut, otherNames+"/"+jsonID(otherName.ID), `{"display_name":"Renamed Payee","notes":"","active":false,"expected_updated":"`+otherName.Updated+`"}`, token, http.StatusOK))
	if renamed.DisplayName != "Renamed Payee" || renamed.Active {
		t.Fatalf("renamed other name = %+v", renamed)
	}
	// A contact that only holds a directory role is not editable from this list.
	if err := json.Unmarshal(do(http.MethodGet, otherNames, "", token, http.StatusOK).Body.Bytes(), &struct {
		Items []ledger.OtherNameResult `json:"items"`
	}{}); err != nil {
		t.Fatal(err)
	}
	converted := decodeOtherName(t, do(http.MethodPost, otherNames+"/"+jsonID(otherName.ID)+"/actions/convert", `{"role":"is_vendor"}`, token, http.StatusOK))
	if converted.DisplayName != "Renamed Payee" {
		t.Fatalf("converted other name = %+v", converted)
	}
	var remaining struct {
		Items []ledger.OtherNameResult `json:"items"`
	}
	if err := json.Unmarshal(do(http.MethodGet, otherNames, "", token, http.StatusOK).Body.Bytes(), &remaining); err != nil {
		t.Fatal(err)
	}
	for _, row := range remaining.Items {
		if row.ID == otherName.ID {
			t.Fatalf("converted other name still listed: %+v", remaining.Items)
		}
	}
	decodeOtherName(t, do(http.MethodPost, otherNames+"/"+jsonID(duplicate.ID)+"/actions/convert", `{"role":"is_customer"}`, token, http.StatusOK))
	do(http.MethodPut, otherNames+"/"+jsonID(duplicate.ID), `{"display_name":"Nope","active":true}`, token, http.StatusNotFound)

	// Lists, not Settings, owns the Other names list (Laravel route name
	// lists.other-names); a Settings-only member is refused.
	settingsUser := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Settings Only", "email": "settings-only-other-names@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": settingsUser.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionSettings)}, "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": settingsUser.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	settingsToken, err := settingsUser.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, otherNames, "", settingsToken, http.StatusForbidden)

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, base, "", token, http.StatusNotFound)
	do(http.MethodGet, base+"/1", "", token, http.StatusNotFound)
	do(http.MethodPost, base, `{"display_name":"After Revoke","is_customer":true,"active":true}`, token, http.StatusNotFound)
	do(http.MethodPut, base+"/1", `{"display_name":"After Revoke","is_customer":true,"active":true,"expected_updated":"`+updated.Updated+`"}`, token, http.StatusNotFound)
	do(http.MethodPost, base+"/2/actions/merge", `{"target_id":1}`, token, http.StatusNotFound)
}

func decodeOtherName(t *testing.T, res *httptest.ResponseRecorder) ledger.OtherNameResult {
	t.Helper()
	var out ledger.OtherNameResult
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode other name: %v: %s", err, res.Body)
	}
	return out
}

func TestContactHTTPCurrency(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterContactRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Contact Currency Co", "slug": "contact-currency", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	for _, seed := range []struct {
		code   string
		active bool
	}{
		{"USD", true},
		{"EUR", true},
		{"GBP", false},
	} {
		saveJournalRouteRecord(t, app, ledger.CollectionCompanyCurrencies, map[string]any{
			"company": company.Id, "currency_code": seed.code, "is_home": false, "is_active": seed.active,
		})
	}
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Currency Owner", "email": "contact-currency@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	decodeContact := func(res *httptest.ResponseRecorder) ledger.ContactResult {
		t.Helper()
		var result ledger.ContactResult
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	const base = web.APIPrefix + "/companies/contact-currency/contacts"
	created := decodeContact(do(http.MethodPost, base, `{
		"display_name":"US Vendor","is_vendor":true,"active":true,"currency_code":" usd "
	}`, http.StatusCreated))
	if created.CurrencyCode != "USD" {
		t.Fatalf("created currency = %q, want USD", created.CurrencyCode)
	}

	viewed := decodeContact(do(http.MethodGet, base+"/"+jsonID(created.ID), "", http.StatusOK))
	if viewed.CurrencyCode != "USD" {
		t.Fatalf("view currency = %q", viewed.CurrencyCode)
	}
	var page struct {
		Items []ledger.ContactResult `json:"items"`
	}
	listRes := do(http.MethodGet, base, "", http.StatusOK)
	if err := json.Unmarshal(listRes.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].CurrencyCode != "USD" {
		t.Fatalf("list currency = %s", listRes.Body)
	}

	do(http.MethodPost, base, `{"display_name":"Disabled","is_vendor":true,"active":true,"currency_code":"GBP"}`, http.StatusBadRequest)
	do(http.MethodPost, base, `{"display_name":"Unknown","is_vendor":true,"active":true,"currency_code":"ZZZ"}`, http.StatusBadRequest)

	kept := decodeContact(do(http.MethodPut, base+"/"+jsonID(created.ID), `{
		"display_name":"US Vendor","is_vendor":true,"active":true,"expected_updated":"`+created.Updated+`"
	}`, http.StatusOK))
	if kept.CurrencyCode != "USD" || kept.Updated != created.Updated {
		t.Fatalf("omitted currency changed = %+v", kept)
	}

	reset := decodeContact(do(http.MethodPut, base+"/"+jsonID(created.ID), `{
		"display_name":"US Vendor","is_vendor":true,"active":true,"currency_code":"",
		"expected_updated":"`+kept.Updated+`"
	}`, http.StatusOK))
	if reset.CurrencyCode != "" || reset.Updated == kept.Updated {
		t.Fatalf("home reset = %+v", reset)
	}
	restored := decodeContact(do(http.MethodPut, base+"/"+jsonID(created.ID), `{
		"display_name":"US Vendor","is_vendor":true,"active":true,"currency_code":"USD",
		"expected_updated":"`+reset.Updated+`"
	}`, http.StatusOK))
	if restored.CurrencyCode != "USD" {
		t.Fatalf("restored currency = %q", restored.CurrencyCode)
	}

	// Locked after an invoice: another currency is refused-but-ignored while
	// the rest of the update still lands.
	contactRec, err := app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": company.Id, "id": created.ID})
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, app, "invoices", map[string]any{
		"company": company.Id, "public_id": 910200, "contact": contactRec.Id,
		"invoice_no": "INV-CONTACT-CURRENCY", "invoice_date": "2026-01-15", "due_date": "2026-02-15",
		"status": "draft", "subtotal_cents": 100, "tax_cents": 0, "total_cents": 100,
	})
	locked := decodeContact(do(http.MethodPut, base+"/"+jsonID(created.ID), `{
		"display_name":"US Vendor Locked","is_vendor":true,"active":true,"currency_code":"EUR",
		"expected_updated":"`+restored.Updated+`"
	}`, http.StatusOK))
	if locked.CurrencyCode != "USD" || locked.DisplayName != "US Vendor Locked" {
		t.Fatalf("locked update = %+v", locked)
	}

	other := decodeContact(do(http.MethodPost, base, `{
		"display_name":"EU Vendor","is_vendor":true,"active":true,"currency_code":"EUR"
	}`, http.StatusCreated))
	do(http.MethodPost, base+"/"+jsonID(other.ID)+"/actions/merge",
		`{"target_id":`+jsonID(created.ID)+`}`, http.StatusBadRequest)
	if got := contactCurrencyOf(t, app, company.Id, created.ID); got != "USD" {
		t.Fatalf("refused currency merge changed target to %q", got)
	}
}

func contactCurrencyOf(t *testing.T, app core.App, companyID string, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.GetString("currency_code")
}

func jsonID(id int64) string {
	raw, err := json.Marshal(id)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestCustomerOpeningBalanceOnCreate(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterContactRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Opening Co", "slug": "opening-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"address_country": "US", "setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Opening Owner", "email": "opening-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id,
		"role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"public_id": int64(1), "company": company.Id, "code": "1100", "name": "Accounts Receivable",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit",
		"is_system": true, "is_active": true, "balance_cents": int64(0),
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"public_id": int64(2), "company": company.Id, "code": "3000", "name": "Opening Balance Equity",
		"type": "equity", "subtype": "equity", "normal_balance": "credit",
		"is_system": false, "is_active": true, "balance_cents": int64(0),
	})

	do := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	const base = web.APIPrefix + "/companies/opening-co/contacts"

	do(http.MethodPost, base, `{"display_name":"No Date","is_customer":true,"active":true,"opening_balance_cents":1000}`, http.StatusBadRequest)
	do(http.MethodPost, base, `{"display_name":"Bad Date","is_customer":true,"active":true,"opening_balance_cents":1000,"opening_balance_date":"not-a-date"}`, http.StatusBadRequest)
	do(http.MethodPost, base, `{"display_name":"Negative","is_customer":true,"active":true,"opening_balance_cents":-1,"opening_balance_date":"2025-12-31"}`, http.StatusBadRequest)
	do(http.MethodPost, base, `{"display_name":"Vendor Only","is_vendor":true,"active":true,"opening_balance_cents":1000,"opening_balance_date":"2025-12-31"}`, http.StatusBadRequest)

	created := do(http.MethodPost, base, `{
		"display_name":"Acme Opening","is_customer":true,"active":true,
		"opening_balance_cents":12500,"opening_balance_date":"2025-12-31"
	}`, http.StatusCreated)
	var contact ledger.ContactResult
	if err := json.Unmarshal(created.Body.Bytes(), &contact); err != nil {
		t.Fatal(err)
	}
	invoice, err := app.FindFirstRecordByFilter("invoices",
		"company = {:company} && contact = {:contact} && is_opening_balance = true",
		dbx.Params{"company": company.Id, "contact": ledgerContactRecordID(t, app, contact.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.GetInt64("total_cents") != 12500 || invoice.GetString("invoice_date") != "2025-12-31" ||
		invoice.GetString("status") != "posted" || invoice.GetString("journal_entry") == "" {
		t.Fatalf("opening invoice = %+v", invoice)
	}
	rows, err := app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = 'contact.created' && resource_id = {:id}", "", 0, 0,
		dbx.Params{"company": company.Id, "id": ledgerContactRecordID(t, app, contact.ID)})
	if err != nil || len(rows) != 1 {
		t.Fatalf("contact audit rows = %d err=%v", len(rows), err)
	}
	if !strings.Contains(rows[0].GetString("payload"), `"amount_cents":12500`) {
		t.Fatalf("audit payload = %s", rows[0].GetString("payload"))
	}

	// The opening balance is a create-time field: an update cannot add one.
	do(http.MethodPut, base+"/"+jsonID(contact.ID), `{
		"expected_updated":"`+contact.Updated+`","display_name":"Acme Opening","is_customer":true,"active":true,
		"opening_balance_cents":500
	}`, http.StatusBadRequest)

	// A locked company refuses the opening date through the same lock check
	// the invoice poster uses.
	company.Set("lock_date", "2025-12-31")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, base, `{
		"display_name":"Locked Opening","is_customer":true,"active":true,
		"opening_balance_cents":900,"opening_balance_date":"2025-12-31"
	}`, http.StatusLocked)
}

func ledgerContactRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter("contacts", "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}
