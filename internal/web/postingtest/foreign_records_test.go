package postingtest

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

// Public ids are unique across companies, so a caller can name another
// company's record. No report may resolve it, and no report of an empty
// company may read the other company's rows.
func TestStaffReportsIgnoreAnotherCompanysRecords(t *testing.T) {
	env := newReportTest(t)
	ctx := context.Background()
	user, err := env.app.FindRecordById("users", env.member.GetString("user"))
	if err != nil {
		t.Fatal(err)
	}
	empty := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Empty", "slug": "empty-books", "active": true, "address_country": "US", "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(), "features_classes": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": empty.Id, "user": user.Id, "role": "owner", "active": true,
	})
	policy := access.New()
	principal, err := policy.ResolvePrincipal(env.app, user)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := policy.AuthorizeCompanyByID(env.app, principal, empty.Id, access.CompanyAuthOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	day := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }
	period := reporting.Period{Start: day(-400), End: day(90), AsOf: day(0)}
	type report = reporting.Builder
	answer := func(run report) string {
		t.Helper()
		tables, err := run(ctx, env.app, tenant, reporting.Parameters{Period: period})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(tables)
		return string(raw)
	}
	whole := map[string]report{"cash forecast": reporting.CashFlowForecast, "open purchase orders": reporting.OpenPurchaseOrders}
	// An invoice of the empty company gives the forecast a due date to shift.
	own := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": empty.Id, "public_id": 900, "display_name": "Own customer", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "invoices", map[string]any{
		"company": empty.Id, "public_id": 900, "contact": own.Id, "invoice_no": "OWN", "invoice_date": day(-5), "due_date": day(5),
		"status": "posted", "subtotal_cents": 100, "total_cents": 100,
	})
	before := map[string]string{}
	for name, run := range whole {
		before[name] = answer(run)
	}

	accounts := replayReportJournal(t, env)
	c := env.company.Id
	account := func(code string) *core.Record {
		rec, err := env.app.FindFirstRecordByData("accounts", "public_id", accounts[code])
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	customer, err := env.app.FindFirstRecordByFilter("contacts", "company = {:c} && is_customer = true", map[string]any{"c": c})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		invoice := saveJournalRouteRecord(t, env.app, "invoices", map[string]any{
			"company": c, "public_id": 700 + i, "contact": customer.Id, "invoice_no": "P" + strconv.Itoa(i),
			"invoice_date": day(-90), "due_date": day(-60), "status": "paid", "subtotal_cents": 100, "total_cents": 100, "amount_paid_cents": 100,
		})
		bank, err := env.app.FindFirstRecordByFilter("accounts", "company = {:c} && subtype = 'bank'", map[string]any{"c": c})
		if err != nil {
			t.Fatal(err)
		}
		receipt := saveJournalRouteRecord(t, env.app, "customer_receipts", map[string]any{
			"company": c, "public_id": 700 + i, "contact": customer.Id, "receipt_no": "R" + strconv.Itoa(i), "receipt_date": day(-40),
			"amount_cents": 100, "status": "posted", "deposit_to_account": bank.Id,
		})
		saveJournalRouteRecord(t, env.app, "receipt_applications", map[string]any{
			"company": c, "public_id": 700 + i, "customer_receipt": receipt.Id, "invoice": invoice.Id, "amount_cents": 100,
		})
		if i == 0 {
			if _, err := env.app.NonconcurrentDB().NewQuery("UPDATE journal_lines SET cleared_at = {:at} WHERE company = {:c} AND account = {:a}").
				Bind(map[string]any{"at": now.Format(time.DateTime), "c": c, "a": bank.Id}).Execute(); err != nil {
				t.Fatal(err)
			}
		}
	}
	saveJournalRouteRecord(t, env.app, "purchase_orders", map[string]any{
		"company": c, "public_id": 700, "contact": customer.Id, "po_no": "PO-1", "po_date": day(-1), "status": "open",
		"subtotal_cents": 100, "total_cents": 100,
	})
	saveJournalRouteRecord(t, env.app, "report_sections", map[string]any{
		"company": c, "statement": "balance-sheet", "settings": []map[string]any{{"name": "Theirs", "group_key": "current_asset", "accounts": []int{1}}},
	})
	saveJournalRouteRecord(t, env.app, "classifications", map[string]any{
		"company": c, "public_id": 700, "name": "Their class", "is_active": true,
	})

	for name, run := range whole {
		if after := answer(run); after != before[name] {
			t.Errorf("%s read another company's rows\nbefore %s\nafter  %s", name, before[name], after)
		}
	}
	if sections, err := reporting.StatementSections(env.app, empty.Id, "balance-sheet"); err != nil || len(sections) != 0 {
		t.Errorf("sections = %v, %v", sections, err)
	}
	contact := int64(customer.GetInt("public_id"))
	for name, try := range map[string]struct {
		run report
		p   reporting.Parameters
	}{
		"contact statement": {reporting.ContactStatement, reporting.Parameters{Contact: contact, Kind: "customer"}},
		"account ledger":    {reporting.GeneralLedger, reporting.Parameters{Account: int64(account("1000").GetInt("public_id"))}},
		"sales rep":         {reporting.SalesRepDetail, reporting.Parameters{Rep: contact}},
		"class filter":      {reporting.SalesSummary("item"), reporting.Parameters{Class: 700}},
	} {
		try.p.Period = period
		tables, err := try.run(ctx, env.app, tenant, try.p)
		if err == nil {
			raw, _ := json.Marshal(tables)
			t.Errorf("%s resolved another company's record: %s", name, raw)
		} else if name != "class filter" && !strings.Contains(err.Error(), ledger.ErrDocumentNotFound.Error()) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
