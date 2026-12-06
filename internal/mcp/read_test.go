package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/apiv1"
)

func (f *testMCP) call(path, key, name string, args map[string]any) toolResult {
	f.t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	w := f.request(http.MethodPost, path, key, string(payload), nil, http.StatusOK)
	var reply struct{ Result toolResult }
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Result.Content) != 1 ||
		reply.Result.Content[0].Type != "text" {
		f.t.Fatalf("unexpected tool response: %s", w.Body.String())
	}
	return reply.Result
}

func TestReadToolCatalogScopeAndTenantIsolation(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	limited := f.credential(2, []string{"banking:read"}, time.Time{}, time.Time{})
	foreign := f.save("companies", map[string]any{
		"name": "Foreign Secret Books", "slug": "foreign", "active": true,
		"setup_completed_at": time.Now().UTC(), "currency_code": "USD", "fiscal_year_start_month": 1,
	})
	for _, seed := range []struct {
		company, label string
		id             int
		deleted        time.Time
	}{
		{f.company.Id, "Local Reference", 3001, time.Time{}},
		{f.company.Id, "Deleted Local", 3002, time.Now()},
		{foreign.Id, "Foreign Secret", 3003, time.Time{}},
	} {
		f.save("accounts", map[string]any{
			"company": seed.company, "public_id": seed.id, "name": seed.label + " Bank", "code": "100" + string(rune('0'+seed.id-3000)),
			"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true, "deleted_at": seed.deleted,
		})
		f.save("contacts", map[string]any{
			"company": seed.company, "public_id": seed.id, "display_name": seed.label + " Contact",
			"is_vendor": true, "is_customer": true, "is_active": true, "deleted_at": seed.deleted,
		})
		f.save("items", map[string]any{
			"company": seed.company, "public_id": seed.id, "name": seed.label + " Item", "type": "inventory",
			"track_inventory": true, "is_active": true, "qty_on_hand": "7", "deleted_at": seed.deleted,
		})
	}
	foreignRevenue := f.save("accounts", map[string]any{
		"company": foreign.Id, "public_id": 3004, "name": "Foreign Secret Revenue", "code": "4000",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	bank, err := f.app.FindFirstRecordByData("accounts", "public_id", 3003)
	if err != nil {
		t.Fatal(err)
	}
	date := companyToday(f.company).Format(time.DateOnly)
	journal := f.save("journal_entries", map[string]any{
		"company": foreign.Id, "public_id": 3001, "entry_no": "Foreign Secret Journal",
		"entry_date": date, "is_posted": true, "revision": 1,
	})
	f.save("journal_lines", map[string]any{
		"company": foreign.Id, "public_id": 3001, "journal_entry": journal.Id, "account": bank.Id,
		"is_posted": true, "entry_date": date, "debit_cents": 123456789,
	})
	f.save("journal_lines", map[string]any{
		"company": foreign.Id, "public_id": 3002, "journal_entry": journal.Id, "account": foreignRevenue.Id,
		"is_posted": true, "entry_date": date, "credit_cents": 123456789,
	})
	f.save("payment_methods", map[string]any{
		"company": f.company.Id, "public_id": 3001, "name": "Local Reference Payment", "is_active": true,
	})
	f.save("payment_methods", map[string]any{
		"company": foreign.Id, "public_id": 3003, "name": "Foreign Secret Payment", "is_active": true,
	})
	tests := map[string]struct {
		args map[string]any
		want string
	}{
		"financial-summary-tool":   {nil, "Financial summary for First Company"},
		"profit-and-loss-tool":     {nil, "Net profit: $0.00"},
		"balance-sheet-tool":       {nil, "Total Assets: $0.00"},
		"cash-flow-tool":           {nil, "Statement of Cash Flows for First Company"},
		"trial-balance-tool":       {nil, "The trial balance is in balance"},
		"accounts-receivable-tool": {nil, "No customers currently owe First Company"},
		"accounts-payable-tool":    {nil, "First Company doesn't owe any vendors"},
		"account-balance-tool":     {map[string]any{"account": "Local Reference"}, "Account: 1001 — Local Reference Bank"},
		"sales-report-tool":        {nil, "No sales were recorded"},
		"inventory-status-tool":    {nil, "Local Reference Item"},
		"find-contact-tool":        {map[string]any{"name": "Local Reference"}, "Local Reference Contact (Customer & Vendor)"},
		"list-invoices-tool":       {nil, "No invoices matched"},
		"sales-tax-tool":           {nil, "No tax agencies are configured for First Company"},
		"form1099-tool":            {nil, "No vendors are flagged"},
		"company-profile-tool":     {nil, "Company profile for First Company"},
		"chart-of-accounts-tool":   {nil, "API id 3001"},
		"items-catalog-tool":       {nil, "API id 3001"},
		"tax-codes-tool":           {nil, "No tax agencies or sales tax codes"},
		"contacts-directory-tool":  {nil, "API id 3001"},
		"payment-methods-tool":     {nil, "Local Reference Payment (API id 3001)"},
	}
	w := f.request(http.MethodPost, QAPath, key, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil, http.StatusOK)
	var catalog struct{ Result struct{ Tools []tool } }
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || len(catalog.Result.Tools) != 20 || len(catalog.Result.Tools) != len(tests) {
		t.Fatalf("unexpected tool catalog: %s", w.Body.String())
	}
	for _, spec := range catalog.Result.Tools {
		t.Run(spec.Name, func(t *testing.T) {
			f.t = t
			defer func() { f.t = t }()
			row, ok := tests[spec.Name]
			if !ok || spec.InputSchema == nil {
				t.Fatalf("unexpected tool: %+v", spec)
			}
			denied := f.call(QAPath, limited, spec.Name, row.args)
			if !denied.IsError || !strings.Contains(denied.Content[0].Text, "does not have permission") {
				t.Fatalf("unexpected ability response: %+v", denied)
			}
			out := f.call(QAPath, key, spec.Name, row.args)
			if out.IsError {
				tenant, err := access.New().AuthorizeCompanyByID(f.app, mustPrincipal(t, f, key), f.company.Id,
					access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorAPIKey}})
				if err != nil {
					t.Fatal(err)
				}
				for _, actual := range readServer(access.New()).tools {
					if actual.Name == spec.Name {
						args := make(arguments, len(row.args))
						for k, v := range row.args {
							args[k], _ = json.Marshal(v)
						}
						_, err := actual.run(t.Context(), f.app, tenant, args)
						t.Logf("handler failure: %v", err)
					}
				}
			}
			body := out.Content[0].Text
			if out.IsError || !strings.Contains(body, row.want) || strings.Contains(body, "Foreign Secret") || strings.Contains(body, "Deleted Local") || strings.Contains(body, "$1,234,567.89") {
				t.Fatalf("unexpected result: %+v", out)
			}
		})
	}
	f.t = t
	for _, name := range []string{"Foreign Secret", "Deleted Local"} {
		found := f.call(QAPath, key, "find-contact-tool", map[string]any{"name": name})
		if found.IsError || !strings.HasPrefix(found.Content[0].Text, "No customer or vendor matched") {
			t.Fatalf("visible out-of-scope contact: %+v", found)
		}
	}
}

func mustPrincipal(t *testing.T, fixture *testMCP, key string) *access.Principal {
	t.Helper()
	policy := access.New()
	principal, err := apiv1.NewKeys(policy).AuthenticateAPIKey(t.Context(), fixture.app, key)
	if err != nil {
		t.Fatal(err)
	}
	return principal
}
