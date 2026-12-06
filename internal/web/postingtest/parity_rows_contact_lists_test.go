package postingtest

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
)

// TestParityRowsContactLists calls exactly what the Customers, Vendors and
// Employees pages call: the shared contact directory restricted to a role, the
// name/open-balance sort, the active switch, the 25-row window and the search
// columns Laravel uses on those pages.
func TestParityRowsContactLists(t *testing.T) {
	e := newParityEnv(t)
	contacts := e.base("parity-co") + "/contacts"
	create := func(body string) int64 {
		t.Helper()
		var out struct {
			ID int64 `json:"id"`
		}
		e.json(http.MethodPost, contacts, body, e.ownerTok, http.StatusCreated, &out)
		if out.ID == 0 {
			t.Fatalf("contact was not created: %s", body)
		}
		return out.ID
	}
	create(`{"display_name":"Zeta Customer","company_name":"Zeta Co","email":"zeta@example.test","is_customer":true,"active":true}`)
	alphaID := create(`{"display_name":"Alpha Customer","company_name":"Alpha Co","email":"alpha@example.test","phone":"555-0100","is_customer":true,"active":true}`)
	create(`{"display_name":"Retired Customer","company_name":"Old Co","email":"old@example.test","is_customer":true,"active":false}`)
	create(`{"display_name":"Paper Vendor","company_name":"Paper Co","email":"paper@example.test","is_vendor":true,"active":true}`)
	create(`{"display_name":"Pat Employee","email":"pat@example.test","is_employee":true,"active":true}`)
	other := e.contact(6301, "Other Customer", map[string]any{"is_customer": true}, e.other)
	if other == nil {
		t.Fatal("other-company customer")
	}

	// A posted invoice gives Alpha Customer an AR balance to sort by.
	var inv struct {
		ID int64 `json:"id"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/invoices", fmt.Sprintf(`{"contact_id":%d,"invoice_no":"CONTACT-STMT",
		"invoice_date":"2026-09-01","due_date":"2026-09-01",
		"lines":[{"account_id":4000,"description":"Work","quantity":"1","unit_price_cents":5000}]}`, alphaID),
		e.ownerTok, http.StatusCreated, &inv)
	e.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", e.base("parity-co"), inv.ID), "", e.customersTok, http.StatusOK)

	type contactRow struct {
		ID             int64  `json:"id"`
		DisplayName    string `json:"display_name"`
		CompanyName    string `json:"company_name"`
		Email          string `json:"email"`
		Active         bool   `json:"active"`
		ARBalanceCents int64  `json:"ar_balance_cents"`
		APBalanceCents int64  `json:"ap_balance_cents"`
	}
	type contactPage struct {
		Items     []contactRow `json:"items"`
		NextAfter *int64       `json:"next_after"`
		Meta      struct {
			Page       int   `json:"page"`
			PerPage    int   `json:"per_page"`
			Total      int64 `json:"total"`
			TotalPages int   `json:"total_pages"`
		} `json:"meta"`
	}

	t.Run("web.customers.index", func(t *testing.T) {
		e.t = t
		var page contactPage
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&sort=name&dir=asc&active=true", "",
			e.customersTok, http.StatusOK, &page)
		if page.NextAfter != nil || page.Meta.PerPage != 25 || page.Meta.Total != 3 || len(page.Items) != 3 {
			t.Fatalf("customer page = %+v", page)
		}
		if page.Items[0].DisplayName != "Acme Customer" || page.Items[1].DisplayName != "Alpha Customer" ||
			page.Items[2].DisplayName != "Zeta Customer" {
			t.Fatalf("customer name order = %+v", page.Items)
		}
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&sort=name&dir=desc&active=true", "",
			e.customersTok, http.StatusOK, &page)
		if page.Items[0].DisplayName != "Zeta Customer" || page.Items[2].DisplayName != "Acme Customer" {
			t.Fatalf("customer name desc = %+v", page.Items)
		}
		if page.Items[1].ARBalanceCents != 5000 || page.Items[2].ARBalanceCents != 0 {
			t.Fatalf("customer balances = %+v", page.Items)
		}
		// The page hides inactive rows by default and shows them when asked.
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&active=false", "", e.customersTok, http.StatusOK, &page)
		if page.Meta.Total != 1 || page.Items[0].DisplayName != "Retired Customer" || page.Items[0].Active {
			t.Fatalf("inactive customers = %+v", page)
		}
		// Search reaches display name, company name and email, never the phone.
		for query, want := range map[string]string{
			"Alpha": "Alpha Customer", "Zeta Co": "Zeta Customer", "alpha@example.test": "Alpha Customer",
		} {
			e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&q="+url.QueryEscape(query), "", e.customersTok, http.StatusOK, &page)
			if page.Meta.Total != 1 || page.Items[0].DisplayName != want {
				t.Fatalf("customer search %q = %+v", query, page.Items)
			}
		}
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&q=555-0100", "", e.customersTok, http.StatusOK, &page)
		if page.Meta.Total != 0 {
			t.Fatalf("customer phone search = %+v", page.Items)
		}
		// Open balance, both ways.
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&sort=open_balance&dir=desc", "", e.customersTok, http.StatusOK, &page)
		if page.Items[0].DisplayName != "Alpha Customer" {
			t.Fatalf("customer balance desc = %+v", page.Items)
		}
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&sort=open_balance&dir=asc", "", e.customersTok, http.StatusOK, &page)
		if page.Items[0].DisplayName != "Acme Customer" {
			t.Fatalf("customer balance asc = %+v", page.Items)
		}
		// Page 2 and past the end.
		e.json(http.MethodGet, contacts+"?role=customer&page=2&per_page=1&active=true", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].DisplayName != "Alpha Customer" || page.Meta.Page != 2 || page.Meta.TotalPages != 3 {
			t.Fatalf("customer page 2 = %+v", page)
		}
		e.json(http.MethodGet, contacts+"?role=customer&page=99&per_page=1&active=true", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 0 || page.Meta.Total != 3 {
			t.Fatalf("customer page past end = %+v", page)
		}
		// A member of every contact section still gets only customers from the
		// customer page; the role filter does not depend on visibility alone.
		e.json(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&active=true", "", e.ownerTok, http.StatusOK, &page)
		if page.Meta.Total != 3 || len(page.Items) != 3 {
			t.Fatalf("owner customer page = %+v", page)
		}
		// Another company's rows never appear, and a non-customer section is refused.
		e.do(http.MethodGet, contacts+"?role=customer&page=1&per_page=25&active=true", "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, contacts+"?role=vendor", "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, contacts+"?role=employee", "", e.customersTok, http.StatusForbidden)
	})

	t.Run("web.vendors.index", func(t *testing.T) {
		e.t = t
		var page contactPage
		e.json(http.MethodGet, contacts+"?role=vendor&page=1&per_page=25&sort=name&dir=asc&active=true", "",
			e.vendorsTok, http.StatusOK, &page)
		if page.Meta.Total != 2 || page.Items[0].DisplayName != "Paper Vendor" {
			t.Fatalf("vendor page = %+v", page)
		}
		// The vendor open balance is the AP side, not the AR side.
		if page.Items[0].APBalanceCents != 0 || page.Items[0].ARBalanceCents != 0 {
			t.Fatalf("vendor balances = %+v", page.Items[0])
		}
		e.do(http.MethodGet, contacts+"?role=customer", "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, contacts+"?role=employee", "", e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.employees.index", func(t *testing.T) {
		e.t = t
		var page contactPage
		e.json(http.MethodGet, contacts+"?role=employee&page=1&per_page=25&sort=name&dir=asc&active=true", "",
			e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total != 2 || page.Items[0].DisplayName != "Pat Employee" {
			t.Fatalf("employee page = %+v", page)
		}
		e.do(http.MethodGet, contacts+"?role=customer", "", e.employeesTok, http.StatusForbidden)
		e.do(http.MethodGet, contacts+"?role=vendor", "", e.employeesTok, http.StatusForbidden)
	})

	t.Run("web.lists.tax-codes", func(t *testing.T) {
		e.t = t
		_, listsTok := e.member(e.company, "Parity Lists", "parity-lists@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})
		taxPath := e.base("parity-co") + "/reference-lists/tax-codes"
		// Names sort opposite to codes so name ordering cannot pass by accident.
		e.do(http.MethodPost, taxPath, `{"code":"AAA1","name":"Zulu tax","rate":"5","rate_basis_points":500,
			"applies_to":"both","is_recoverable":true,"is_active":true}`, listsTok, http.StatusCreated)
		e.do(http.MethodPost, taxPath, `{"code":"ZZZ1","name":"Alpha tax","rate":"7","rate_basis_points":700,
			"applies_to":"both","is_recoverable":true,"is_active":true}`, listsTok, http.StatusCreated)
		var list struct {
			Items []struct {
				ID   int64  `json:"id"`
				Code string `json:"code"`
				Name string `json:"name"`
			} `json:"items"`
		}
		e.json(http.MethodGet, taxPath, "", listsTok, http.StatusOK, &list)
		if len(list.Items) < 3 {
			t.Fatalf("tax codes = %+v", list.Items)
		}
		codes := make([]string, len(list.Items))
		for i, item := range list.Items {
			codes[i] = item.Code
		}
		for i := 1; i < len(codes); i++ {
			if codes[i-1] > codes[i] {
				t.Fatalf("tax codes not code ordered: %v", codes)
			}
		}
		// The page is Lists; Customers alone cannot read it.
		e.do(http.MethodGet, taxPath, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/reference-lists/tax-codes", "", e.ownerTok, http.StatusNotFound)
	})
}
