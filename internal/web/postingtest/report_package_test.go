package postingtest

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestStaffInventoryItemHistoryUsesItemAndMovements(t *testing.T) {
	env := newReportTest(t)
	item := saveJournalRouteRecord(t, env.app, "items", map[string]any{
		"company": env.company.Id, "public_id": 700, "sku": "WIDGET-7", "name": "Blue widget",
		"type": "inventory", "track_inventory": true, "is_active": true,
		"qty_on_hand": "12.0000", "avg_cost_cents": 725,
	})
	saveJournalRouteRecord(t, env.app, "stock_movements", map[string]any{
		"company": env.company.Id, "public_id": 1, "item": item.Id, "movement_date": "2026-02-01",
		"movement_type": "in", "source_kind": "purchase_receipt", "source_id": "1",
		"qty_change": "12.0000", "unit_cost_cents": 725, "value_cents": 8700, "sequence_order": 0,
	})
	var result reporting.Result
	if err := json.Unmarshal(env.getCompany(t, "/inventory/items/700", http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	table := result.Tables[0]
	if len(table.Rows) != 1 || table.Rows[0].Values["qty"] != "12.0000" ||
		table.Rows[0].Values["value"] != float64(8700) || table.Rows[0].Values["unit_cost"] != float64(725) ||
		table.Rows[0].Values["kind"] != "in" {
		t.Fatalf("item history = %+v", table)
	}
	env.getCompany(t, "/inventory/items/999999", http.StatusNotFound)
	otherCompany := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other item company", "slug": "other-item", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, env.app, "items", map[string]any{
		"company": otherCompany.Id, "public_id": 9701, "sku": "THEIRS", "name": "Their widget",
		"type": "inventory", "track_inventory": true, "is_active": true, "qty_on_hand": "1.0000", "avg_cost_cents": 100,
	})
	saveJournalRouteRecord(t, env.app, "stock_movements", map[string]any{
		"company": otherCompany.Id, "public_id": 9702, "item": other.Id, "movement_date": "2026-02-01",
		"movement_type": "in", "source_kind": "purchase_receipt", "source_id": "1",
		"qty_change": "1.0000", "unit_cost_cents": 100, "value_cents": 100, "sequence_order": 0,
	})
	env.getCompany(t, "/inventory/items/9701", http.StatusNotFound)
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.getCompany(t, "/inventory/items/700", http.StatusForbidden)
	env.member.Set("sections", []string{string(auth.SectionInventory)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.getCompany(t, "/inventory/items/700", http.StatusOK)
}

func TestStaffManagementPackagePdfUsesEveryReportAndRechecksAccess(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	const base = "/companies/report-fixture/reports"
	var pkg struct{ ID string }
	env.request(t, http.MethodPost, base+"/management", map[string]any{
		"name": "Bad preset",
		"settings": map[string]any{
			"period_preset": "custom",
			"items":         []map[string]any{{"report_key": "reports.income-statement"}},
		},
	}, http.StatusBadRequest, nil)
	env.request(t, http.MethodPost, base+"/management", map[string]any{
		"name": "Bad comparison",
		"settings": map[string]any{
			"period_preset": "last_month", "comparison_basis": "sometime",
			"items": []map[string]any{{"report_key": "reports.income-statement"}},
		},
	}, http.StatusBadRequest, nil)
	env.request(t, http.MethodPost, base+"/management", map[string]any{
		"name": "Owner pack",
		"settings": map[string]any{
			"title": "Board pack", "subtitle": "Quarterly review", "period_preset": "last_month",
			"comparison_basis": "prior_year", "show_cover": true, "show_logo": false, "show_toc": true,
			"preliminary_text": "Prepared for the board.", "end_notes": "Questions to the treasurer.",
			"items": []map[string]any{
				{"report_key": "reports.income-statement"},
				{"report_key": "reports.balance-sheet"},
				{"report_key": "payroll.reports.register"},
			},
		},
	}, http.StatusCreated, &pkg)
	if pkg.ID == "" {
		t.Fatal("package was not created")
	}
	pdf := env.request(t, http.MethodGet, base+"/management/"+pkg.ID+"/export/pdf", nil, http.StatusOK, nil)
	if !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("package download is not a PDF: %.40q", pdf)
	}
	// Cover, preliminary notes, table of contents, income statement and balance
	// sheet each need at least one page; the non-PDF payroll report is skipped.
	if pages := bytes.Count(pdf, []byte("/Type /Page")) - bytes.Count(pdf, []byte("/Type /Pages")); pages < 5 {
		t.Fatalf("package has %d pages, want at least 5", pages)
	}
	// The package carries the income statement's hand-checked March 2025 sales
	// subtotal (4000 Sales: 50,000 + 52,500 + 55,000 + 57,500 cents = 215,000).
	run := env.get(t, "/income-statement?start=2025-01-01&end=2025-12-31", http.StatusOK)
	var result reporting.Result
	if err := json.Unmarshal(run, &result); err != nil {
		t.Fatal(err)
	}
	var income int64
	for _, table := range result.Tables {
		for _, row := range table.Rows {
			if amount, ok := row.Values["current"].(float64); ok && table.Key == "income" {
				income += int64(amount)
			}
		}
	}
	if income != 215000 {
		t.Fatalf("income statement subtotal = %d cents, want 215000", income)
	}
	env.get(t, "/management/"+pkg.ID+"/export/csv", http.StatusOK)
	env.get(t, "/management/"+pkg.ID+"/export/xlsx", http.StatusOK)
	other := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other pack company", "slug": "other-pack", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	foreign := saveJournalRouteRecord(t, env.app, "report_packages", map[string]any{
		"company": other.Id, "user": env.member.GetString("user"), "name": "Foreign pack",
		"settings": map[string]any{"period_preset": "last_month", "items": []map[string]any{{"report_key": "reports.income-statement"}}},
	})
	env.request(t, http.MethodGet, base+"/management/"+foreign.Id+"/export/pdf", nil, http.StatusNotFound, nil)
	if body := env.request(t, http.MethodGet, base+"/management", nil, http.StatusOK, nil); strings.Contains(string(body), foreign.Id) {
		t.Fatalf("another company's package leaked into the list: %s", body)
	}

	// Access is re-checked at download. Reports alone no longer reach the
	// package's payroll item, so the whole download is refused.
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/management/"+pkg.ID+"/export/pdf", nil, http.StatusForbidden, nil)
	env.member.Set("active", false)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/management/"+pkg.ID+"/export/pdf", nil, http.StatusNotFound, nil)
}

func TestStaffMemorizedGroupZipBundlesRenderableReports(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	const base = "/companies/report-fixture/reports"
	create := func(path string, input any) string {
		t.Helper()
		var item struct{ ID string }
		env.request(t, http.MethodPost, base+path, input, http.StatusCreated, &item)
		return item.ID
	}
	group := create("/memorized-groups", map[string]any{"name": "Board pack"})
	for _, name := range []string{"Monthly profit", "Month end position"} {
		key := "reports.income-statement"
		if name == "Month end position" {
			key = "reports.balance-sheet"
		}
		create("/memorized", map[string]any{
			"name": name, "group": group, "report_key": key,
			"settings": map[string][]string{"start": {"2025-01-01"}, "end": {"2025-12-31"}},
		})
	}
	create("/memorized", map[string]any{
		"name": "Full ledger", "group": group, "report_key": "reports.general-ledger",
		"settings": map[string][]string{"start": {"2025-01-01"}, "end": {"2025-12-31"}},
	})
	bundle := env.request(t, http.MethodGet, base+"/memorized-groups/"+group+"/export/zip", nil, http.StatusOK, nil)
	archive, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatalf("group download is not a ZIP: %v", err)
	}
	if len(archive.File) != 2 {
		t.Fatalf("ZIP holds %d files, want the two PDF reports: %v", len(archive.File), archive.File)
	}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.HasPrefix(content, []byte("%PDF")) || !strings.HasSuffix(file.Name, ".pdf") {
			t.Fatalf("%s is not a rendered PDF: %v", file.Name, err)
		}
	}
	env.getCompany(t, "/reports/memorized-groups/"+group+"/export/csv", http.StatusOK)
	otherCompany := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other group company", "slug": "other-group", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	foreignGroup := saveJournalRouteRecord(t, env.app, "memorized_report_groups", map[string]any{
		"company": otherCompany.Id, "user": env.member.GetString("user"), "name": "Foreign board pack",
	})
	env.request(t, http.MethodGet, base+"/memorized-groups/"+foreignGroup.Id+"/export/zip", nil, http.StatusNotFound, nil)
	if body := env.request(t, http.MethodGet, base+"/memorized-groups", nil, http.StatusOK, nil); strings.Contains(string(body), foreignGroup.Id) {
		t.Fatalf("another company's group leaked into the list: %s", body)
	}
	var empty struct{ ID string }
	env.request(t, http.MethodPost, base+"/memorized-groups", map[string]any{"name": "Empty"}, http.StatusCreated, &empty)
	env.request(t, http.MethodGet, base+"/memorized-groups/"+empty.ID+"/export/zip", nil, http.StatusBadRequest, nil)
	env.member.Set("active", false)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/memorized-groups/"+group+"/export/zip", nil, http.StatusNotFound, nil)
}

func TestStaffOpenPurchaseOrdersUseEffectiveStatusAndTotals(t *testing.T) {
	env := newReportTest(t)
	account := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
		"company": env.company.Id, "public_id": 9806000, "code": "6000", "name": "Supplies",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	vendor := saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
		"company": env.company.Id, "public_id": 900, "display_name": "Acme Supply", "is_vendor": true, "is_active": true,
	})
	order := saveJournalRouteRecord(t, env.app, "purchase_orders", map[string]any{
		"company": env.company.Id, "public_id": 901, "contact": vendor.Id, "po_no": "PO-901",
		"po_date": "2026-01-05", "expected_date": "2026-01-20", "status": "open",
		"subtotal_cents": 100000, "tax_cents": 8000, "total_cents": 108000,
	})
	var result reporting.Result
	if err := json.Unmarshal(env.get(t, "/open-purchase-orders", http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	table := result.Tables[0]
	if len(table.Rows) != 1 || table.Rows[0].Values["total"] != float64(108000) ||
		table.Rows[0].Values["vendor"] != "Acme Supply" || table.Rows[0].Values["status"] != "open" {
		t.Fatalf("open purchase order report = %+v", table)
	}
	body := env.get(t, "/open-purchase-orders/export/csv", http.StatusOK)
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || strings.Join(rows[0], ",") != "PO #,Vendor,Date,Expected,Status,Total" ||
		strings.Join(rows[1], ",") != "PO-901,Acme Supply,2026-01-05,2026-01-20,open,1080.00" {
		t.Fatalf("open purchase order CSV = %q", rows)
	}
	env.get(t, "/open-purchase-orders/export/xlsx", http.StatusOK)

	// A fully received order derives the closed status and leaves the report.
	line := saveJournalRouteRecord(t, env.app, "purchase_order_lines", map[string]any{
		"company": env.company.Id, "public_id": 1, "purchase_order": order.Id, "account": account.Id,
		"quantity": "2.0000", "unit_price_cents": 50000, "line_total_cents": 100000, "line_order": 0,
	})
	bill := saveJournalRouteRecord(t, env.app, "bills", map[string]any{
		"company": env.company.Id, "public_id": 950, "contact": vendor.Id, "bill_no": "B-950", "bill_date": "2026-01-06",
		"due_date": "2026-02-05", "bill_type": "vendor", "status": "posted", "subtotal_cents": 100000, "total_cents": 100000,
	})
	saveJournalRouteRecord(t, env.app, "bill_lines", map[string]any{
		"company": env.company.Id, "public_id": 1, "bill": bill.Id, "purchase_order_line": line.Id,
		"account": account.Id, "quantity": "2.0000", "unit_price_cents": 50000, "line_total_cents": 100000,
	})
	if err := json.Unmarshal(env.get(t, "/open-purchase-orders", http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tables[0].Rows) != 0 {
		t.Fatalf("closed purchase order still listed: %+v", result.Tables[0])
	}
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	// Reports access alone still reads the report.
	env.get(t, "/open-purchase-orders", http.StatusOK)
	env.member.Set("sections", []string{})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.get(t, "/open-purchase-orders", http.StatusForbidden)
}
