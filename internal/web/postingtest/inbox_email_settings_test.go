package postingtest

import (
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

func TestInboxEmailSettingsOwnerOnlyRotationAuditAndOcrToggle(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	accountant, accountantTok := env.createStaff(env.company, "Ada Accountant", "ada-accountant@example.test", auth.RoleAccountant, nil)
	accountant.Set("current_company", env.company.Id)
	if err := env.app.Save(accountant); err != nil {
		t.Fatal(err)
	}

	env.doJSON(http.MethodGet, "/api/lineledger/settings/inbox-email", "", accountantTok, http.StatusForbidden)

	view := readJSONBody[struct {
		Company struct {
			Slug string `json:"slug"`
		} `json:"company"`
		InboundEnabled          bool   `json:"inbound_enabled"`
		ForwardingAddress       string `json:"forwarding_address"`
		InboundDomainConfigured bool   `json:"inbound_domain_configured"`
		OcrEnabled              bool   `json:"ocr_enabled"`
		OperatorOcrAvailable    bool   `json:"operator_ocr_available"`
	}](t, env.doJSON(http.MethodGet, "/api/lineledger/settings/inbox-email", "", env.ownerTok, http.StatusOK))
	if view.Company.Slug != "juniper-us" || view.InboundEnabled || view.ForwardingAddress != "" ||
		!view.InboundDomainConfigured || view.OperatorOcrAvailable {
		t.Fatalf("initial settings = %+v", view)
	}

	enabled := readJSONBody[map[string]any](t, env.doJSON(http.MethodPut,
		"/api/lineledger/settings/inbox-email/inbound", `{"enabled":true}`, env.ownerTok, http.StatusOK))
	address, _ := enabled["forwarding_address"].(string)
	if enabled["inbound_enabled"] != true || !strings.HasPrefix(address, "inbox+") || !strings.HasSuffix(address, "@inbox.example.test") {
		t.Fatalf("enabled settings = %+v", enabled)
	}
	company, _ := env.app.FindRecordById("companies", env.company.Id)
	token := company.GetString("inbound_email_token")
	if len(token) != 40 {
		t.Fatalf("minted token length = %d", len(token))
	}
	events, err := env.app.CountRecords(auth.CollectionSecurityEvents,
		dbx.HashExp{"company": env.company.Id, "event": auth.EventInboundEmailSettingChanged})
	if err != nil || events != 1 {
		t.Fatalf("setting events = %d, %v", events, err)
	}

	// Saving again keeps the existing address.
	again := readJSONBody[map[string]any](t, env.doJSON(http.MethodPut,
		"/api/lineledger/settings/inbox-email/inbound", `{"enabled":true}`, env.ownerTok, http.StatusOK))
	if again["forwarding_address"] != address {
		t.Fatalf("address changed on a save: %v -> %v", address, again["forwarding_address"])
	}

	rotated := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost,
		"/api/lineledger/settings/inbox-email/rotate", ``, env.ownerTok, http.StatusOK))
	rotatedAddress, _ := rotated["forwarding_address"].(string)
	if rotatedAddress == address || rotatedAddress == "" {
		t.Fatalf("rotation did not change the address: %v", rotated)
	}
	events, err = env.app.CountRecords(auth.CollectionSecurityEvents,
		dbx.HashExp{"company": env.company.Id, "event": auth.EventInboundEmailTokenRotated})
	if err != nil || events != 1 {
		t.Fatalf("rotation events = %d, %v", events, err)
	}

	ocr := readJSONBody[map[string]any](t, env.doJSON(http.MethodPut,
		"/api/lineledger/settings/inbox-email/ocr", `{"enabled":true}`, env.ownerTok, http.StatusOK))
	company, _ = env.app.FindRecordById("companies", env.company.Id)
	if ocr["ocr_enabled"] != true || !documents.CompanyOcrEnabled(company) {
		t.Fatalf("ocr toggle = %v flag=%v", ocr, documents.CompanyOcrEnabled(company))
	}

	// With no remembered company the page still loads with a null company.
	owner, _ := env.app.FindRecordById("users", env.owner.Id)
	owner.Set("current_company", "")
	if err := env.app.Save(owner); err != nil {
		t.Fatal(err)
	}
	empty := readJSONBody[map[string]any](t, env.doJSON(http.MethodGet,
		"/api/lineledger/settings/inbox-email", "", env.ownerTok, http.StatusOK))
	if empty["company"] != nil {
		t.Fatalf("settings without a current company = %+v", empty)
	}
	env.doJSON(http.MethodPut, "/api/lineledger/settings/inbox-email/inbound", `{"enabled":false}`, env.ownerTok, http.StatusBadRequest)
}
