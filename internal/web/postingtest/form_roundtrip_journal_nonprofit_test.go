package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func centsText(cents int64) string {
	return fmt.Sprintf("%d.%02d", cents/100, absInt(cents%100))
}

func absInt(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

// TestJournalAndTemplateRoundTrip covers the manual journal and journal-entry
// template forms, including the tax code, contact, dimensions and foreign
// amounts the Go journal service now stores.
func TestJournalAndTemplateRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	journalBody := map[string]any{
		"date": "2026-06-01", "memo": "Journal memo", "entry_no": "JE-RT-1",
		"lines": []any{
			map[string]any{
				"account_id": f.expense, "debit_cents": 10000, "credit_cents": 0, "memo": "Debit",
				"contact_id": f.vendor, "tax_code_id": f.taxCode, "class_id": f.class,
				"location_id": f.location, "fund_id": f.fund,
				"currency_code": "USD", "fx_rate": "1.25",
				"foreign_debit_cents": 12500, "foreign_credit_cents": 0,
			},
			map[string]any{
				"account_id": f.bank, "debit_cents": 0, "credit_cents": 10000, "memo": "Credit",
				"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
			},
		},
	}
	journalResp := f.env.doJSONHeaders(http.MethodPost, f.path("/journal-entries"), roundTripJSON(t, journalBody), f.env.ownerTok,
		map[string]string{"Idempotency-Key": "rt-journal-1"}, http.StatusCreated)
	var created struct {
		EntryID int64 `json:"entry_id"`
	}
	if err := json.Unmarshal(journalResp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	detailResp := f.env.doJSON(http.MethodGet, f.path(f.idPath("/journal-entries", created.EntryID)), "", f.env.ownerTok, http.StatusOK)
	var detail struct {
		ID       int64  `json:"id"`
		Revision int64  `json:"revision"`
		Date     string `json:"date"`
		Memo     string `json:"memo"`
		EntryNo  string `json:"entry_no"`
		Lines    []struct {
			AccountID          int64  `json:"account_id"`
			ContactID          int64  `json:"contact_id"`
			TaxCodeID          int64  `json:"tax_code_id"`
			DebitCents         int64  `json:"debit_cents"`
			CreditCents        int64  `json:"credit_cents"`
			Memo               string `json:"memo"`
			ClassID            int64  `json:"class_id"`
			LocationID         int64  `json:"location_id"`
			FundID             int64  `json:"fund_id"`
			CurrencyCode       string `json:"currency_code"`
			FXRate             string `json:"fx_rate"`
			ForeignDebitCents  int64  `json:"foreign_debit_cents"`
			ForeignCreditCents int64  `json:"foreign_credit_cents"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(detailResp.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Lines) != 2 || detail.Lines[0].TaxCodeID != f.taxCode ||
		detail.Lines[0].ContactID != f.vendor || detail.Lines[0].CurrencyCode != "USD" ||
		detail.Lines[0].ForeignDebitCents != 12500 {
		t.Fatalf("journal detail lost fields: %s", detailResp.Body)
	}
	before := snapshotHeader(t, f, ledger.CollectionJournalEntries, created.EntryID)
	beforeLines := snapshotRows(t, f.env.app, ledger.CollectionJournalLines, "journal_entry = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionJournalEntries, created.EntryID)})
	updateLines := make([]any, 0, len(detail.Lines))
	for _, line := range detail.Lines {
		updateLines = append(updateLines, map[string]any{
			"account_id": line.AccountID, "debit_cents": line.DebitCents, "credit_cents": line.CreditCents,
			"memo": line.Memo, "contact_id": line.ContactID, "tax_code_id": line.TaxCodeID,
			"class_id": line.ClassID, "location_id": line.LocationID, "fund_id": line.FundID,
			"currency_code": line.CurrencyCode, "fx_rate": line.FXRate,
			"foreign_debit_cents": line.ForeignDebitCents, "foreign_credit_cents": line.ForeignCreditCents,
		})
	}
	f.env.doJSONHeaders(http.MethodPatch, f.path(f.idPath("/journal-entries", created.EntryID)), roundTripJSON(t, map[string]any{
		"revision": detail.Revision, "date": detail.Date, "memo": detail.Memo, "entry_no": detail.EntryNo,
		"lines": updateLines,
	}), f.env.ownerTok, map[string]string{"Idempotency-Key": "rt-journal-update-1"}, http.StatusOK)
	after := snapshotHeader(t, f, ledger.CollectionJournalEntries, created.EntryID)
	afterLines := snapshotRows(t, f.env.app, ledger.CollectionJournalLines, "journal_entry = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionJournalEntries, created.EntryID)})
	for _, row := range append(before, after...) {
		delete(row, "revision")
	}
	assertDocumentUnchanged(t, "journal entry", before, after)
	assertDocumentUnchanged(t, "journal lines", beforeLines, afterLines)

	// A foreign line without a positive rate is refused before writing.
	f.env.doJSONHeaders(http.MethodPost, f.path("/journal-entries"), roundTripJSON(t, map[string]any{
		"date": "2026-06-02", "memo": "Bad foreign",
		"lines": []any{
			map[string]any{"account_id": f.expense, "debit_cents": 100, "credit_cents": 0, "memo": "Debit",
				"currency_code": "USD", "foreign_debit_cents": 125, "foreign_credit_cents": 0},
			map[string]any{"account_id": f.bank, "debit_cents": 0, "credit_cents": 100, "memo": "Credit"},
		},
	}), f.env.ownerTok, map[string]string{"Idempotency-Key": "rt-journal-bad-1"}, http.StatusBadRequest)

	// A line on a foreign account is in that account's currency and agrees with
	// its home amount at the rate; a home account takes only a complete memo.
	usd := f.env.insertAccount(f.env.company, 979801, "1990", "USD bank", "asset", "bank", "debit", "USD").GetInt64("public_id")
	for i, test := range []struct {
		want int
		line map[string]any
	}{
		{http.StatusCreated, map[string]any{"account_id": usd, "debit_cents": 12500, "currency_code": "USD", "fx_rate": "1.25", "foreign_debit_cents": 10000}},
		{http.StatusBadRequest, map[string]any{"account_id": usd, "debit_cents": 12500, "currency_code": "EUR", "fx_rate": "1.25", "foreign_debit_cents": 10000}},
		{http.StatusBadRequest, map[string]any{"account_id": usd, "debit_cents": 12500, "currency_code": "USD", "fx_rate": "1.25", "foreign_debit_cents": 99}},
		{http.StatusBadRequest, map[string]any{"account_id": usd, "debit_cents": 12500, "currency_code": "USD", "fx_rate": "1.25", "foreign_credit_cents": 10000}},
		{http.StatusBadRequest, map[string]any{"account_id": usd, "debit_cents": 12500, "currency_code": "USD", "fx_rate": "0", "foreign_debit_cents": 10000}},
		{http.StatusBadRequest, map[string]any{"account_id": f.expense, "debit_cents": 12500, "fx_rate": "1.25", "foreign_debit_cents": 10000}},
	} {
		test.line["credit_cents"], test.line["memo"] = 0, "Debit"
		f.env.doJSONHeaders(http.MethodPost, f.path("/journal-entries"), roundTripJSON(t, map[string]any{
			"date": "2026-06-03", "memo": "Currency rule",
			"lines": []any{test.line, map[string]any{"account_id": f.bank, "debit_cents": 0, "credit_cents": 12500, "memo": "Credit"}},
		}), f.env.ownerTok, map[string]string{"Idempotency-Key": fmt.Sprintf("rt-journal-fx-%d", i)}, test.want)
	}

	// Journal-entry template.
	templateBody := map[string]any{
		"name": "RT Template", "is_active": true,
		"lines": []any{
			map[string]any{"account_id": f.expense, "debit": "100.00", "credit": "", "memo": "Debit",
				"class_id": f.class, "location_id": f.location, "fund_id": f.fund},
			map[string]any{"account_id": f.bank, "debit": "", "credit": "100.00", "memo": "Credit",
				"class_id": f.class, "location_id": f.location, "fund_id": f.fund},
		},
	}
	resp := f.post(t, "/journal-entry-templates", templateBody, http.StatusCreated)
	var template struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
		Name     string `json:"name"`
		IsActive bool   `json:"is_active"`
		Lines    []struct {
			AccountID   int64  `json:"account_id"`
			DebitCents  int64  `json:"debit_cents"`
			CreditCents int64  `json:"credit_cents"`
			Memo        string `json:"memo"`
			ClassID     int64  `json:"class_id"`
			LocationID  int64  `json:"location_id"`
			FundID      int64  `json:"fund_id"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(*resp, &template); err != nil {
		t.Fatal(err)
	}
	if template.Name != "RT Template" || !template.IsActive || len(template.Lines) != 2 ||
		template.Lines[0].DebitCents != 10000 || template.Lines[0].ClassID != f.class ||
		template.Lines[0].LocationID != f.location || template.Lines[0].FundID != f.fund {
		t.Fatalf("journal template lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, "journal_entry_templates", template.ID)
	beforeLines = snapshotRows(t, f.env.app, "journal_entry_template_lines", "template = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, "journal_entry_templates", template.ID)})
	templateLines := make([]any, 0, len(template.Lines))
	for _, line := range template.Lines {
		templateLines = append(templateLines, map[string]any{
			"account_id": line.AccountID, "debit": centsText(line.DebitCents), "credit": centsText(line.CreditCents),
			"memo": line.Memo, "class_id": line.ClassID, "location_id": line.LocationID, "fund_id": line.FundID,
		})
	}
	f.put(t, f.idPath("/journal-entry-templates", template.ID), map[string]any{
		"name": template.Name, "is_active": template.IsActive, "lines": templateLines,
	})
	after = snapshotHeader(t, f, "journal_entry_templates", template.ID)
	afterLines = snapshotRows(t, f.env.app, "journal_entry_template_lines", "template = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, "journal_entry_templates", template.ID)})
	assertDocumentUnchanged(t, "journal template", before, after)
	assertDocumentUnchanged(t, "journal template lines", beforeLines, afterLines)
}

// TestRecurringDocumentAndJournalRoundTrip covers both recurring editors and
// their schedule columns.
func TestRecurringDocumentAndJournalRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	documentBody := map[string]any{
		"contact_id": f.vendor, "memo": "Recurring bill", "bill_type": "vendor", "vendor_reference": "RB-1",
		"name": "Monthly bill", "frequency": "monthly", "day_anchor": "day_of_month", "day_of_month": 10,
		"start_date": "2026-06-10", "end_type": "never", "max_occurrences": 0,
		"automation_mode": "draft", "terms_id": f.terms,
		"lines": []any{map[string]any{
			"account_id": f.expense, "item_id": f.item, "description": "Widget", "quantity": "2",
			"unit_price_cents": 2500, "tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
		}},
	}
	resp := f.post(t, "/recurring-documents/bill", documentBody, http.StatusCreated)
	var document struct {
		ID              string `json:"id"`
		RecordID        string `json:"record_id"`
		Name            string `json:"name"`
		Memo            string `json:"memo"`
		VendorReference string `json:"vendor_reference"`
		ContactID       int64  `json:"contact_id"`
		TermsID         int64  `json:"terms_id"`
		Mode            string `json:"automation_mode"`
		Frequency       string `json:"frequency"`
		DayAnchor       string `json:"day_anchor"`
		DayOfMonth      int    `json:"day_of_month"`
		StartDate       string `json:"start_date"`
		EndType         string `json:"end_type"`
		EndDate         string `json:"end_date"`
		MaxOccurrences  int64  `json:"max_occurrences"`
		Updated         string `json:"updated"`
		Lines           []struct {
			AccountID          int64  `json:"account_id"`
			ItemID             int64  `json:"item_id"`
			Description        string `json:"description"`
			Quantity           string `json:"quantity"`
			UnitPriceCents     int64  `json:"unit_price_cents"`
			TaxCodeID          int64  `json:"tax_code_id"`
			SecondaryTaxCodeID int64  `json:"secondary_tax_code_id"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(*resp, &document); err != nil {
		t.Fatal(err)
	}
	if document.ID == "" || len(document.Lines) != 1 || document.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		document.VendorReference != "RB-1" || document.TermsID != f.terms || document.Name != "Monthly bill" {
		t.Fatalf("recurring document = %s", resp)
	}
	before := snapshotRows(t, f.env.app, "recurring_documents", "id = {:id}", map[string]any{"id": document.ID})
	f.put(t, "/recurring-documents/bill/"+document.ID, map[string]any{
		"contact_id": document.ContactID, "memo": document.Memo, "bill_type": "vendor",
		"vendor_reference": document.VendorReference, "name": document.Name, "frequency": document.Frequency,
		"day_anchor": document.DayAnchor, "day_of_month": document.DayOfMonth, "start_date": document.StartDate,
		"end_type": document.EndType, "end_date": document.EndDate, "max_occurrences": document.MaxOccurrences,
		"automation_mode": document.Mode, "terms_id": document.TermsID,
		"lines": []any{map[string]any{
			"account_id": document.Lines[0].AccountID, "item_id": document.Lines[0].ItemID,
			"description": document.Lines[0].Description, "quantity": document.Lines[0].Quantity,
			"unit_price_cents": document.Lines[0].UnitPriceCents, "tax_code_id": document.Lines[0].TaxCodeID,
			"secondary_tax_code_id": document.Lines[0].SecondaryTaxCodeID,
		}},
	})
	after := snapshotRows(t, f.env.app, "recurring_documents", "id = {:id}", map[string]any{"id": document.ID})
	assertDocumentUnchanged(t, "recurring document", before, after)

	// Recurring journal.
	journalBody := map[string]any{
		"memo": "Recurring journal", "name": "Monthly journal",
		"frequency": "monthly", "day_anchor": "day_of_month", "day_of_month": 5,
		"start_date": "2026-06-05", "end_type": "never", "max_occurrences": 0,
		"lines": []any{
			map[string]any{"account_id": f.expense, "debit_cents": 5000, "credit_cents": 0, "memo": "Debit",
				"class_id": f.class, "location_id": f.location, "fund_id": f.fund},
			map[string]any{"account_id": f.bank, "debit_cents": 0, "credit_cents": 5000, "memo": "Credit"},
		},
	}
	resp = f.post(t, "/recurring-journal-entries", journalBody, http.StatusCreated)
	var journal struct {
		ID             string `json:"id"`
		Memo           string `json:"memo"`
		Name           string `json:"name"`
		Frequency      string `json:"frequency"`
		DayAnchor      string `json:"day_anchor"`
		DayOfMonth     int    `json:"day_of_month"`
		StartDate      string `json:"start_date"`
		EndType        string `json:"end_type"`
		EndDate        string `json:"end_date"`
		MaxOccurrences int64  `json:"max_occurrences"`
		Updated        string `json:"updated"`
		Lines          []struct {
			AccountID   int64  `json:"account_id"`
			DebitCents  int64  `json:"debit_cents"`
			CreditCents int64  `json:"credit_cents"`
			Memo        string `json:"memo"`
			ClassID     int64  `json:"class_id"`
			LocationID  int64  `json:"location_id"`
			FundID      int64  `json:"fund_id"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(*resp, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.ID == "" || len(journal.Lines) != 2 || journal.Lines[0].ClassID != f.class ||
		journal.Lines[0].LocationID != f.location || journal.Lines[0].FundID != f.fund {
		t.Fatalf("recurring journal = %s", resp)
	}
	before = snapshotRows(t, f.env.app, "recurring_journal_entries", "id = {:id}", map[string]any{"id": journal.ID})
	journalLines := make([]any, 0, len(journal.Lines))
	for _, line := range journal.Lines {
		journalLines = append(journalLines, map[string]any{
			"account_id": line.AccountID, "debit_cents": line.DebitCents, "credit_cents": line.CreditCents,
			"memo": line.Memo, "class_id": line.ClassID, "location_id": line.LocationID, "fund_id": line.FundID,
		})
	}
	f.put(t, "/recurring-journal-entries/"+journal.ID, map[string]any{
		"memo": journal.Memo, "name": journal.Name, "frequency": journal.Frequency,
		"day_anchor": journal.DayAnchor, "day_of_month": journal.DayOfMonth, "start_date": journal.StartDate,
		"end_type": journal.EndType, "end_date": journal.EndDate, "max_occurrences": journal.MaxOccurrences,
		"lines": journalLines,
	})
	after = snapshotRows(t, f.env.app, "recurring_journal_entries", "id = {:id}", map[string]any{"id": journal.ID})
	assertDocumentUnchanged(t, "recurring journal", before, after)
}

// TestAssetBudgetDonationGrantMemberRoundTrip covers the remaining document
// and membership editors.
func TestAssetBudgetDonationGrantMemberRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	company, err := f.env.app.FindRecordById("companies", f.env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("features_fundraising", true)
	company.Set("features_membership", true)
	company.Set("features_funds", true)
	company.Set("contribution_method", "restricted_fund")
	if err := f.env.app.Save(company); err != nil {
		t.Fatal(err)
	}

	// Asset category and asset.
	fixedAsset := f.env.insertAccount(f.env.company, 9701500, "1500", "Fixed Assets", "asset", "fixed_asset", "debit", "")
	categoryBody := map[string]any{
		"name": "Vehicles", "asset_account_id": int64(fixedAsset.GetFloat("public_id")), "accum_depreciation_account_id": f.expense,
		"depreciation_expense_account_id": f.expense, "default_useful_life_months": 60,
	}
	resp := f.post(t, "/asset-categories", categoryBody, http.StatusCreated)
	var category ledger.AssetCategoryResult
	if err := json.Unmarshal(*resp, &category); err != nil {
		t.Fatal(err)
	}
	assetBody := map[string]any{
		"asset_category_id": category.ID, "asset_no": "RT-AST-1", "name": "Truck",
		"description": "Delivery truck", "serial_number": "SN-1", "location": "Yard",
		"asset_account_id": int64(fixedAsset.GetFloat("public_id")), "accum_depreciation_account_id": f.expense,
		"depreciation_expense_account_id": f.expense, "acquired_date": "2026-01-01",
		"in_service_date": "2026-01-02", "cost_cents": 100000, "salvage_value_cents": 10000,
		"useful_life_months": 60, "auto_depreciate": true, "status": "active",
		"notes": "Asset notes", "is_active": true,
	}
	resp = f.post(t, "/assets", assetBody, http.StatusCreated)
	var asset ledger.AssetResult
	if err := json.Unmarshal(*resp, &asset); err != nil {
		t.Fatal(err)
	}
	if asset.Description != "Delivery truck" || asset.SerialNumber != "SN-1" || asset.Location != "Yard" ||
		asset.InServiceDate != "2026-01-02" || asset.SalvageValueCents != 10000 ||
		asset.UsefulLifeMonths != 60 || !asset.AutoDepreciate || asset.Notes != "Asset notes" {
		t.Fatalf("asset lost fields on create: %s", resp)
	}
	before := snapshotHeader(t, f, ledger.CollectionAssets, asset.ID)
	f.put(t, f.idPath("/assets", asset.ID), map[string]any{
		"asset_category_id": asset.AssetCategoryID, "asset_no": asset.AssetNo, "name": asset.Name,
		"description": asset.Description, "serial_number": asset.SerialNumber, "location": asset.Location,
		"asset_account_id":                asset.AssetAccountID,
		"accum_depreciation_account_id":   asset.AccumDepreciationAccountID,
		"depreciation_expense_account_id": asset.DepreciationExpenseAccountID,
		"acquired_date":                   asset.AcquiredDate, "in_service_date": asset.InServiceDate,
		"cost_cents": asset.CostCents, "salvage_value_cents": asset.SalvageValueCents,
		"useful_life_months": asset.UsefulLifeMonths, "auto_depreciate": asset.AutoDepreciate,
		"status": asset.Status, "notes": asset.Notes, "is_active": asset.IsActive,
	})
	after := snapshotHeader(t, f, ledger.CollectionAssets, asset.ID)
	assertDocumentUnchanged(t, "asset", before, after)

	// Budget.
	months := make([]int64, 12)
	for i := range months {
		months[i] = int64(i+1) * 100
	}
	budgetBody := map[string]any{
		"name": "RT Budget", "fiscal_year": 2026, "class_id": f.class, "location_id": f.location,
		"notes": "Budget notes", "lines": []any{map[string]any{"account": f.expense, "months": months}},
	}
	resp = f.post(t, "/budgets", budgetBody, http.StatusCreated)
	var budget struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		FiscalYear int    `json:"fiscal_year"`
		ClassID    int64  `json:"class_id"`
		LocationID int64  `json:"location_id"`
		Notes      string `json:"notes"`
		Lines      []struct {
			Account int64   `json:"account"`
			Months  []int64 `json:"months"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(*resp, &budget); err != nil {
		t.Fatal(err)
	}
	if budget.ClassID != f.class || budget.LocationID != f.location || budget.Notes != "Budget notes" ||
		len(budget.Lines) != 1 || budget.Lines[0].Months[11] != 1200 {
		t.Fatalf("budget lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, "budgets", budget.ID)
	beforeLines := snapshotRows(t, f.env.app, "budget_lines", "budget = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, "budgets", budget.ID)})
	f.put(t, f.idPath("/budgets", budget.ID), map[string]any{
		"name": budget.Name, "fiscal_year": budget.FiscalYear, "class_id": budget.ClassID,
		"location_id": budget.LocationID, "notes": budget.Notes,
		"lines": []any{map[string]any{"account": budget.Lines[0].Account, "months": budget.Lines[0].Months}},
	})
	after = snapshotHeader(t, f, "budgets", budget.ID)
	afterLines := snapshotRows(t, f.env.app, "budget_lines", "budget = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, "budgets", budget.ID)})
	assertDocumentUnchanged(t, "budget", before, after)
	assertDocumentUnchanged(t, "budget lines", beforeLines, afterLines)

	// Donation.
	donationBody := map[string]any{
		"contact_id": f.customer, "gift_type": "cash", "donation_date": "2026-07-01",
		"amount_cents": 5000, "is_restricted": true, "fund_id": f.fund,
		"restriction_note": "Restricted", "deposit_to_account_id": f.bank,
		"revenue_account_id": f.income, "deferred_account_id": f.taxPay, "notes": "Donation notes",
	}
	resp = f.post(t, "/donations", donationBody, http.StatusCreated)
	var donation ledger.DonationResult
	if err := json.Unmarshal(*resp, &donation); err != nil {
		t.Fatal(err)
	}
	if !donation.IsRestricted || donation.FundID != f.fund || donation.RestrictionNote != "Restricted" ||
		donation.DepositToAccountID != f.bank || donation.RevenueAccountID != f.income ||
		donation.DeferredAccountID != f.taxPay || donation.Notes != "Donation notes" {
		t.Fatalf("donation lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, "donations", donation.ID)
	f.put(t, f.idPath("/donations", donation.ID), map[string]any{
		"contact_id": donation.ContactID, "gift_type": donation.GiftType, "donation_date": donation.DonationDate,
		"amount_cents": donation.AmountCents, "is_restricted": donation.IsRestricted, "fund_id": donation.FundID,
		"restriction_note": donation.RestrictionNote, "deposit_to_account_id": donation.DepositToAccountID,
		"revenue_account_id": donation.RevenueAccountID, "deferred_account_id": donation.DeferredAccountID,
		"notes": donation.Notes,
	})
	after = snapshotHeader(t, f, "donations", donation.ID)
	assertDocumentUnchanged(t, "donation", before, after)

	// Grant.
	grantBody := map[string]any{
		"funder_contact_id": f.customer, "name": "RT Grant", "award_amount_cents": 20000,
		"is_restricted": true, "fund_id": f.fund, "period_start": "2026-07-01", "period_end": "2026-12-31",
		"receivable_on_award": true, "deposit_to_account_id": f.bank,
		"deferred_account_id": f.taxPay, "revenue_account_id": f.income,
		"recognition_method": "manual", "notes": "Grant notes",
	}
	resp = f.post(t, "/grants", grantBody, http.StatusCreated)
	var grant ledger.GrantResult
	if err := json.Unmarshal(*resp, &grant); err != nil {
		t.Fatal(err)
	}
	if !grant.IsRestricted || grant.FundID != f.fund || grant.PeriodStart != "2026-07-01" ||
		grant.PeriodEnd != "2026-12-31" || !grant.ReceivableOnAward ||
		grant.DepositToAccountID != f.bank || grant.DeferredAccountID != f.taxPay ||
		grant.RevenueAccountID != f.income || grant.RecognitionMethod != "manual" || grant.Notes != "Grant notes" {
		t.Fatalf("grant lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, "grants", grant.ID)
	f.put(t, f.idPath("/grants", grant.ID), map[string]any{
		"funder_contact_id": grant.FunderContactID, "name": grant.Name, "award_amount_cents": grant.AwardAmountCents,
		"is_restricted": grant.IsRestricted, "fund_id": grant.FundID, "period_start": grant.PeriodStart,
		"period_end": grant.PeriodEnd, "receivable_on_award": grant.ReceivableOnAward,
		"deposit_to_account_id": grant.DepositToAccountID, "deferred_account_id": grant.DeferredAccountID,
		"revenue_account_id": grant.RevenueAccountID, "recognition_method": grant.RecognitionMethod,
		"notes": grant.Notes,
	})
	after = snapshotHeader(t, f, "grants", grant.ID)
	assertDocumentUnchanged(t, "grant", before, after)

	// Member.
	level := f.env.saveRecord("membership_levels", map[string]any{
		"public_id": 970952, "company": f.env.company.Id, "name": "Standard",
		"default_dues_cents": 1500, "billing_frequency": "monthly", "is_active": true,
	})
	memberBody := map[string]any{
		"contact_id": f.customer, "membership_level_id": level.GetInt("public_id"),
		"joined_on": "2026-01-01", "started_on": "2026-01-01", "expires_on": "2027-01-01",
		"dues_cents": 1500, "auto_renew": true, "notes": "Member notes", "is_active": true,
	}
	resp = f.post(t, "/membership-members", memberBody, http.StatusCreated)
	var member ledger.MemberResult
	if err := json.Unmarshal(*resp, &member); err != nil {
		t.Fatal(err)
	}
	if member.JoinedOn != "2026-01-01" || member.StartedOn != "2026-01-01" ||
		member.ExpiresOn != "2027-01-01" || !member.AutoRenew || member.Notes != "Member notes" ||
		member.DuesCents == nil || *member.DuesCents != 1500 {
		t.Fatalf("member lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, "members", member.ID)
	dues := int64(0)
	if member.DuesCents != nil {
		dues = int64(*member.DuesCents)
	}
	f.put(t, f.idPath("/membership-members", member.ID), map[string]any{
		"contact_id": member.ContactID, "membership_level_id": member.MembershipLevelID,
		"joined_on": member.JoinedOn, "started_on": member.StartedOn, "expires_on": member.ExpiresOn,
		"dues_cents": dues, "auto_renew": member.AutoRenew, "notes": member.Notes, "is_active": member.IsActive,
	})
	after = snapshotHeader(t, f, "members", member.ID)
	assertDocumentUnchanged(t, "member", before, after)
}

// TestTimeEntryRoundTrip saves the time-entry form with every field the Vue
// editor sends and reloads through an edit, proving no column changes.
func TestTimeEntryRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	company, err := f.env.app.FindRecordById("companies", f.env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("features_payroll", true)
	if err := f.env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	entryBody := map[string]any{
		"contact_id": f.employee, "date_worked": "2026-09-01", "hours": "7.5",
		"pay_code": "regular", "description": "Shop time", "billable": true,
		"customer_id": f.customer, "item_id": f.item, "billable_rate_cents": 12500,
		"class_id": f.class, "location_id": f.location,
	}
	resp := f.post(t, "/payroll/time-entries", entryBody, http.StatusCreated)
	var entry ledger.TimeEntryResult
	if err := json.Unmarshal(*resp, &entry); err != nil {
		t.Fatal(err)
	}
	before := snapshotRows(t, f.env.app, ledger.CollectionTimeEntries, "public_id = {:id}", map[string]any{"id": entry.ID})
	f.env.doJSON(http.MethodPost, f.path("/payroll/time-entries"), roundTripJSON(t, map[string]any{
		"id": entry.ID, "contact_id": entry.ContactID, "date_worked": entry.DateWorked,
		"hours": entry.Hours, "pay_code": entry.PayCode, "description": entry.Description,
		"billable": entry.Billable, "customer_id": entry.CustomerID, "item_id": entry.ItemID,
		"billable_rate_cents": entry.BillableRateCents, "class_id": entry.ClassID,
		"location_id": entry.LocationID,
	}), f.env.ownerTok, http.StatusOK)
	after := snapshotRows(t, f.env.app, ledger.CollectionTimeEntries, "public_id = {:id}", map[string]any{"id": entry.ID})
	assertDocumentUnchanged(t, "time entry", before, after)
}
