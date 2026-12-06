package postingtest

import (
	"fmt"
	"net/http"
	"testing"
)

// TestRecurringDocumentEitherSectionMatchesLaravel proves Laravel's shared
// recurring page for both one-section users: Section::forRouteName maps
// recurring.* to Customers and Vendors, EnsureSectionAccess grants either, and
// the form/save/generate actions accept an invoice or a bill from that user.
// Every recurring route is exercised, including the option lists the Livewire
// component queries directly.
func TestRecurringDocumentEitherSectionMatchesLaravel(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-documents"

	invoiceInput := func(contact int64) string {
		return fmt.Sprintf(`{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02",
			"end_type":"never","automation_mode":"draft","contact_id":%d,"memo":"Shared invoice",
			"lines":[{"account_id":4000,"description":"Service","quantity":"1","unit_price_cents":250}]}`, contact)
	}
	billInput := func(contact int64) string {
		return fmt.Sprintf(`{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02",
			"end_type":"never","automation_mode":"draft","contact_id":%d,"bill_type":"vendor",
			"memo":"Shared bill","lines":[{"account_id":5000,"description":"Supplies","quantity":"1","unit_price_cents":300}]}`, contact)
	}

	type choice struct {
		name    string
		token   string
		kind    string
		contact int64
		body    string
	}
	choices := []choice{
		{"vendors-create-invoice", e.vendorsTok, "invoice", 6001, invoiceInput(6001)},
		{"customers-create-bill", e.customersTok, "bill", 6002, billInput(6002)},
	}
	for _, c := range choices {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			var created struct {
				ID           string `json:"id"`
				DocumentType string `json:"document_type"`
				ContactID    int64  `json:"contact_id"`
			}
			e.json(http.MethodPost, base+"/"+c.kind, c.body, c.token, http.StatusCreated, &created)
			if created.ID == "" || created.DocumentType != c.kind || created.ContactID != c.contact {
				t.Fatalf("created recurring %s = %+v", c.kind, created)
			}

			// The merged list and the per-kind list both open.
			e.do(http.MethodGet, base, "", c.token, http.StatusOK)
			e.do(http.MethodGet, base+"/"+c.kind, "", c.token, http.StatusOK)

			// The option lists Laravel's Livewire component queries itself:
			// both contact roles, every account, item, tax code and term.
			var options struct {
				Kind     string `json:"kind"`
				Contacts []struct {
					ID          int64  `json:"id"`
					DisplayName string `json:"display_name"`
					IsCustomer  bool   `json:"is_customer"`
					IsVendor    bool   `json:"is_vendor"`
				} `json:"contacts"`
				Accounts []struct {
					ID   int64  `json:"id"`
					Code string `json:"code"`
				} `json:"accounts"`
				Items       []map[string]any `json:"items"`
				TaxCodes    []map[string]any `json:"tax_codes"`
				PaymentTerm []map[string]any `json:"payment_terms"`
			}
			e.json(http.MethodGet, base+"/options?kind="+c.kind, "", c.token, http.StatusOK, &options)
			if options.Kind != c.kind {
				t.Fatalf("options kind = %q", options.Kind)
			}
			seenContact := false
			for _, contact := range options.Contacts {
				if contact.ID == c.contact {
					seenContact = true
				}
			}
			if !seenContact {
				t.Fatalf("options for %s did not list role contact %d: %+v", c.kind, c.contact, options.Contacts)
			}
			wantAccount := int64(4000)
			if c.kind == "bill" {
				wantAccount = 5000
			}
			seenAccount := false
			for _, account := range options.Accounts {
				if account.ID == wantAccount {
					seenAccount = true
				}
			}
			if !seenAccount {
				t.Fatalf("options for %s did not list account %d", c.kind, wantAccount)
			}

			// Detail, generated history, update, generate, pause and resume.
			e.do(http.MethodGet, fmt.Sprintf("%s/%s/%s", base, c.kind, created.ID), "", c.token, http.StatusOK)
			e.do(http.MethodGet, fmt.Sprintf("%s/%s/%s/generated", base, c.kind, created.ID), "", c.token, http.StatusOK)

			updatedBody := c.body
			var updated map[string]any
			e.json(http.MethodPut, fmt.Sprintf("%s/%s/%s", base, c.kind, created.ID),
				updatedBody, c.token, http.StatusOK, &updated)
			if updated["id"] != created.ID {
				t.Fatalf("updated recurring %s = %+v", c.kind, updated)
			}

			var generated struct {
				Generated struct {
					ID     int64 `json:"id"`
					Posted bool  `json:"posted"`
				} `json:"generated"`
				Schedule struct {
					Generated int64 `json:"occurrences_generated"`
				} `json:"schedule"`
			}
			e.json(http.MethodPost, fmt.Sprintf("%s/%s/%s/generate", base, c.kind, created.ID),
				"", c.token, http.StatusOK, &generated)
			if generated.Generated.ID == 0 || generated.Generated.Posted || generated.Schedule.Generated != 1 {
				t.Fatalf("generated recurring %s = %+v", c.kind, generated)
			}

			var paused map[string]any
			e.json(http.MethodPost, fmt.Sprintf("%s/%s/%s/pause", base, c.kind, created.ID),
				"", c.token, http.StatusOK, &paused)
			if paused["is_active"] != false {
				t.Fatalf("paused recurring %s = %+v", c.kind, paused)
			}
			var resumed map[string]any
			e.json(http.MethodPost, fmt.Sprintf("%s/%s/%s/resume", base, c.kind, created.ID),
				"", c.token, http.StatusOK, &resumed)
			if resumed["is_active"] != true {
				t.Fatalf("resumed recurring %s = %+v", c.kind, resumed)
			}

			e.do(http.MethodDelete, fmt.Sprintf("%s/%s/%s", base, c.kind, created.ID),
				"", c.token, http.StatusNoContent)
		})
	}
}

// TestRecurringDocumentRequiresEveryMappedSectionEnabled mirrors
// EnsureSectionEnabled: recurring.* maps to both sections, and Laravel 404s
// the whole family when either is switched off, even for a member of the other.
func TestRecurringDocumentRequiresEveryMappedSectionEnabled(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-documents"
	settings := e.record("site_settings", map[string]any{
		"key": "disabled_sections", "value": []string{"customers"}, "enabled": true,
	})
	t.Cleanup(func() { _ = e.app.Delete(settings) })

	e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusNotFound)
	e.do(http.MethodGet, base+"/options?kind=bill", "", e.vendorsTok, http.StatusNotFound)

	settings.Set("value", []string{})
	if err := e.app.Save(settings); err != nil {
		t.Fatal(err)
	}
	e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusOK)
}

// TestRecurringDocumentSectionMismatchStillRefused keeps the section gate:
// none of the new either-section access reaches a member with no recurring
// section, and a foreign company's schedule stays a 404.
func TestRecurringDocumentSectionMismatchStillRefused(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-documents"
	var created struct {
		ID string `json:"id"`
	}
	e.json(http.MethodPost, base+"/invoice", `{"frequency":"monthly","day_anchor":"last_day",
		"start_date":"2026-09-02","end_type":"never","automation_mode":"draft","contact_id":6001,
		"lines":[{"account_id":4000,"description":"Service","quantity":"1","unit_price_cents":100}]}`,
		e.vendorsTok, http.StatusCreated, &created)

	e.do(http.MethodGet, base, "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, base+"/invoice", "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, base+"/options?kind=invoice", "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, fmt.Sprintf("%s/invoice/%s", base, created.ID), "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, fmt.Sprintf("%s/invoice/%s", base, created.ID), "", e.otherTok, http.StatusNotFound)
}
