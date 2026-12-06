package mcp

import (
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestDocumentProposalsUseContactCurrencyAndPostingRate(t *testing.T) {
	for _, tc := range []struct {
		kind, collection string
		account          int
	}{
		{"invoice", "invoices", 3002},
		{"bill", "bills", 3003},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			f := newTestMCP(t)
			t.Setenv("MCP_WRITE_ENABLED", "true")
			setCompanyWrites(t, f, true)
			key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
			actionAccounts(f, f.company.Id, 3001)
			contact := f.save("contacts", map[string]any{
				"company": f.company.Id, "public_id": 3001, "display_name": "Customer Vendor",
				"is_customer": true, "is_vendor": true, "is_active": true, "currency_code": "EUR",
			})
			other := f.save("companies", map[string]any{
				"name": "Other", "slug": "other", "active": true, "currency_code": "USD", "fiscal_year_start_month": 1,
			})
			const date = "2026-07-01"
			propose := func(post bool) toolResult {
				return f.call(ActionsPath, key, "propose-"+tc.kind+"-tool", map[string]any{
					"contact_id": 3001, tc.kind + "_date": date, "post": post,
					"lines": []map[string]any{{"account_id": tc.account, "unit_price_cents": 2500}},
				})
			}
			confirm := func(token string) toolResult {
				return f.call(ActionsPath, key, "confirm-proposal-tool", map[string]any{"token": token})
			}
			account := func(id int, subtype, code, kind, normal string) string {
				return f.save("accounts", map[string]any{
					"company": f.company.Id, "public_id": id, "code": code, "name": code,
					"type": kind, "subtype": subtype, "normal_balance": normal,
					"is_active": true, "is_system": true, "currency_code": "EUR",
				}).Id
			}
			f.save("company_currencies", map[string]any{
				"company": f.company.Id, "currency_code": "EUR", "is_active": true,
				"ar_account": account(3040, "accounts_receivable", "1200-EUR", "asset", "debit"),
				"ap_account": account(3041, "accounts_payable", "2000-EUR", "liability", "credit"),
			})
			addRate := func(company, rate string) *core.Record {
				return f.save("exchange_rates", map[string]any{
					"company": company, "base_code": "EUR", "quote_code": "USD",
					"rate": rate, "rate_date": date, "source": "manual",
				})
			}
			addRate(other.Id, "9")
			missing := propose(true)
			missingToken := proposedToken(t, missing)
			if !strings.Contains(missing.Content[0].Text, "Exchange rate (USD per EUR): unavailable") {
				t.Fatalf("foreign rate leaked into preview: %s", missing.Content[0].Text)
			}
			assertActionError(t, confirm(missingToken), "No exchange rate")
			if actionCount(t, f, tc.collection) != 0 || actionCount(t, f, "journal_entries") != 0 {
				t.Fatal("failed posting left a document or journal")
			}

			draft := propose(false)
			draftToken := proposedToken(t, draft)
			if !strings.Contains(draft.Content[0].Text, "Currency: EUR") ||
				strings.Contains(draft.Content[0].Text, "Exchange rate") {
				t.Fatalf("wrong draft preview: %s", draft.Content[0].Text)
			}
			contact.Set("currency_code", "")
			if err := f.app.Save(contact); err != nil {
				t.Fatal(err)
			}
			assertActionError(t, confirm(draftToken), "books changed")
			contact.Set("currency_code", "EUR")
			if err := f.app.Save(contact); err != nil {
				t.Fatal(err)
			}
			if out := confirm(draftToken); out.IsError {
				t.Fatal(out.Content[0].Text)
			}
			rateRecord := addRate(f.company.Id, "1.2")
			assertActionError(t, confirm(missingToken), "books changed")
			posted := propose(true)
			postedToken := proposedToken(t, posted)
			if !strings.Contains(posted.Content[0].Text, "Exchange rate (USD per EUR): 1.2") ||
				!strings.Contains(posted.Content[0].Text, "Home total: $30.00") {
				t.Fatalf("wrong posting preview: %s", posted.Content[0].Text)
			}
			rateRecord.Set("rate", "1.3")
			if err := f.app.Save(rateRecord); err != nil {
				t.Fatal(err)
			}
			assertActionError(t, confirm(postedToken), "books changed")
			rateRecord.Set("rate", "1.2")
			if err := f.app.Save(rateRecord); err != nil {
				t.Fatal(err)
			}
			if out := confirm(postedToken); out.IsError {
				t.Fatal(out.Content[0].Text)
			}
			for _, status := range []string{"draft", "posted"} {
				doc, err := f.app.FindFirstRecordByFilter(tc.collection, "company = {:company} && status = {:status}",
					dbx.Params{"company": f.company.Id, "status": status})
				if err != nil {
					t.Fatal(err)
				}
				if doc.GetString("currency_code") != "EUR" || doc.GetInt64("total_cents") != 2500 {
					t.Fatalf("%s document differs from preview: %s %d", status, doc.GetString("currency_code"), doc.GetInt64("total_cents"))
				}
				rate, home := "", int64(0)
				if status == "posted" {
					rate, home = "1.2", 3000
				}
				if doc.GetString("fx_rate") != rate || doc.GetInt64("home_total_cents") != home {
					t.Fatalf("%s FX differs from preview: %s %d", status, doc.GetString("fx_rate"), doc.GetInt64("home_total_cents"))
				}
			}
		})
	}
}
