package postingtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type bankRuleOptionsBody struct {
	Accounts []struct {
		ID   int64  `json:"id"`
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"accounts"`
	Contacts []struct {
		ID               int64  `json:"id"`
		DisplayName      string `json:"display_name"`
		IsVendor         bool   `json:"is_vendor"`
		Active           bool   `json:"active"`
		DefaultTaxCodeID *int64 `json:"default_tax_code_id"`
	} `json:"contacts"`
	PurchaseTaxCodes []struct {
		ID            int64  `json:"id"`
		Code          string `json:"code"`
		Name          string `json:"name"`
		Rate          string `json:"rate"`
		IsRecoverable bool   `json:"is_recoverable"`
	} `json:"purchase_tax_codes"`
}

func TestBankRuleOptionsRequireBankingSection(t *testing.T) {
	env := newBankRecTestEnv(t)
	const path = "/api/lineledger/companies/juniper-co/bank-rules/options"

	env.doJSON(http.MethodGet, path, "", "", http.StatusUnauthorized)

	_, salesToken := env.createStaffMember(
		env.company, "Sales Staff", "options-sales@example.test",
		auth.RoleCustom, []string{string(auth.SectionCustomers)},
	)
	env.doJSON(http.MethodGet, path, "", salesToken, http.StatusForbidden)

	_, bankingToken := env.createStaffMember(
		env.company, "Banking Staff", "options-banking@example.test",
		auth.RoleCustom, []string{string(auth.SectionBanking)},
	)
	rec := env.doJSON(http.MethodGet, path, "", bankingToken, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	var body bankRuleOptionsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode options: %v", err)
	}
	if body.Accounts == nil || body.Contacts == nil || body.PurchaseTaxCodes == nil {
		t.Fatalf("options arrays must be present, got %s", rec.Body.String())
	}
}

func TestBankRuleOptionsFilterPurchaseTaxCodesAndPayeeDefaults(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")

	taxCode := func(companyID string, pubID int64, code, name, rate, appliesTo string, recoverable, active bool) *core.Record {
		return env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
			"public_id":      pubID,
			"company":        companyID,
			"code":           code,
			"name":           name,
			"rate":           rate,
			"applies_to":     appliesTo,
			"is_recoverable": recoverable,
			"is_active":      active,
		})
	}

	// Insert out of code order so the response ordering is meaningful.
	pst := taxCode(env.company.Id, 702, "PST", "PST 7%", "7", "purchase_only", false, true)
	gst := taxCode(env.company.Id, 701, "GST", "GST 5%", "5", "both", true, true)
	saleOnly := taxCode(env.company.Id, 703, "SALE", "Sale Only", "5", "sale_only", true, true)
	inactive := taxCode(env.company.Id, 704, "OLD", "Inactive Code", "5", "both", true, false)

	other := env.saveRecord("companies", map[string]any{
		"name":                    "Other Co",
		"slug":                    "other-co",
		"active":                  true,
		"currency_code":           "CAD",
		"timezone":                "UTC",
		"fiscal_year_start_month": 1,
		"setup_completed_at":      time.Now().UTC(),
	})
	foreign := taxCode(other.Id, 801, "FGN", "Foreign Code", "5", "both", true, true)

	contact := func(pubID int64, name, defaultTaxCode string, extra map[string]any) {
		fields := map[string]any{
			"public_id":    pubID,
			"company":      env.company.Id,
			"display_name": name,
			"is_vendor":    true,
			"is_active":    true,
		}
		if defaultTaxCode != "" {
			fields["default_tax_code"] = defaultTaxCode
		}
		for key, value := range extra {
			fields[key] = value
		}
		env.saveRecord(ledger.CollectionContacts, fields)
	}
	contact(501, "Alpha Vendor", pst.Id, nil)
	contact(502, "Beta Vendor", saleOnly.Id, nil)
	contact(503, "Delta Vendor", "", nil)
	contact(504, "Epsilon Vendor", inactive.Id, nil)
	contact(505, "Gamma Vendor", foreign.Id, nil)
	contact(506, "Zed Vendor", gst.Id, map[string]any{
		"email":         "private@example.test",
		"billing_line1": "Private address",
	})

	rec := env.doJSON(http.MethodGet, "/api/lineledger/companies/juniper-co/bank-rules/options", "", env.ownerTok, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	raw := rec.Body.String()

	var body bankRuleOptionsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode options: %v", err)
	}

	if len(body.PurchaseTaxCodes) != 2 {
		t.Fatalf("purchase tax codes = %+v, want only the active purchase codes", body.PurchaseTaxCodes)
	}
	if got := body.PurchaseTaxCodes[0]; got.ID != 701 || got.Code != "GST" || got.Name != "GST 5%" || got.Rate != "5" || !got.IsRecoverable {
		t.Fatalf("first purchase tax code = %+v", got)
	}
	if got := body.PurchaseTaxCodes[1]; got.ID != 702 || got.Code != "PST" || got.Name != "PST 7%" || got.Rate != "7" || got.IsRecoverable {
		t.Fatalf("second purchase tax code = %+v", got)
	}

	defaults := make(map[string]*int64, len(body.Contacts))
	for _, c := range body.Contacts {
		defaults[c.DisplayName] = c.DefaultTaxCodeID
	}
	if len(body.Contacts) != 6 {
		t.Fatalf("contacts = %+v, want all six payees", body.Contacts)
	}
	for name, want := range map[string]int64{"Alpha Vendor": 702, "Zed Vendor": 701} {
		got := defaults[name]
		if got == nil || *got != want {
			t.Fatalf("%s default_tax_code_id = %v, want %d", name, got, want)
		}
	}
	for _, name := range []string{"Beta Vendor", "Delta Vendor", "Epsilon Vendor", "Gamma Vendor"} {
		if got := defaults[name]; got != nil {
			t.Fatalf("%s ineligible default_tax_code_id = %d, want null", name, *got)
		}
	}

	for _, unexpected := range []string{"SALE", "OLD", "FGN", "Foreign Code", "Sale Only", "Inactive Code", "private@example.test", "Private address", "sale_only"} {
		if strings.Contains(raw, unexpected) {
			t.Fatalf("options exposed %q: %s", unexpected, raw)
		}
	}
	if !strings.Contains(raw, "Chequing") {
		t.Fatalf("options lost the account picker: %s", raw)
	}
}
