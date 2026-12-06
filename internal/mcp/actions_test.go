package mcp

import (
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

func setCompanyWrites(t *testing.T, f *testMCP, enabled bool) {
	t.Helper()
	f.company.Set("settings", map[string]any{"mcp": map[string]bool{"agentic_writes": enabled}})
	if err := f.app.Save(f.company); err != nil {
		t.Fatal(err)
	}
}

func actionAccounts(f *testMCP, company string, id int) {
	for offset, a := range []struct{ code, name, kind, subtype, normal string }{
		{"1000", "Checking", "asset", "bank", "debit"},
		{"4000", "Product Sales", "income", "income", "credit"},
		{"5000", "Office Expense", "expense", "expense", "debit"},
		{"1200", "Receivables", "asset", "accounts_receivable", "debit"},
		{"2000", "Payables", "liability", "accounts_payable", "credit"},
	} {
		f.save("accounts", map[string]any{
			"company": company, "public_id": id + offset, "code": a.code, "name": a.name,
			"type": a.kind, "subtype": a.subtype, "normal_balance": a.normal, "is_active": true, "is_system": offset > 2,
		})
	}
}

func actionCount(t *testing.T, f *testMCP, name string) int64 {
	t.Helper()
	n, err := f.app.CountRecords(name, dbx.HashExp{"company": f.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func proposedToken(t *testing.T, value toolResult) string {
	t.Helper()
	if value.IsError {
		t.Fatalf("proposal failed: %s", value.Content[0].Text)
	}
	_, tail, ok := strings.Cut(value.Content[0].Text, "with token: ")
	token, _, _ := strings.Cut(tail, "\n")
	if !ok || len(token) != 43 {
		t.Fatalf("missing proposal token in preview")
	}
	return token
}

func assertActionError(t *testing.T, value toolResult, expected string) {
	t.Helper()
	if !value.IsError || !strings.Contains(value.Content[0].Text, expected) {
		t.Fatalf("unexpected action response: %s", value.Content[0].Text)
	}
}

func TestProposalsGateCredentialAndReplay(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	otherKey := f.credential(2, []string{"*"}, time.Time{}, time.Time{})
	limited := f.credential(3, []string{"accounting:read"}, time.Time{}, time.Time{})
	actionAccounts(f, f.company.Id, 3001)
	date := companyToday(f.company).Format(time.DateOnly)
	journal := map[string]any{"entry_date": date, "lines": []map[string]any{
		{"account": "Checking", "debit": "12.34"}, {"account_id": 3002, "credit_cents": 1234},
	}}
	propose := func(k string) toolResult { return f.call(ActionsPath, k, "propose-journal-entry-tool", journal) }
	confirm := func(k, token string) toolResult {
		return f.call(ActionsPath, k, "confirm-proposal-tool", map[string]any{"token": token})
	}
	t.Setenv("MCP_WRITE_ENABLED", "false")
	setCompanyWrites(t, f, true)
	assertActionError(t, propose(key), "disabled on this server")
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, false)
	assertActionError(t, propose(key), "organization has not enabled")
	setCompanyWrites(t, f, true)
	assertActionError(t, propose(limited), "does not have permission")
	token := proposedToken(t, propose(key))
	if actionCount(t, f, "journal_entries") != 0 || actionCount(t, f, proposalsCollection) != 1 {
		t.Fatal("propose changed ledger state")
	}
	stored, err := f.app.FindFirstRecordByData(proposalsCollection, "token_hash", digest(token))
	if err != nil || strings.Contains(stored.GetString("preview"), token) || strings.Contains(stored.GetString("payload"), token) {
		t.Fatal("proposal token was not stored as a digest")
	}
	assertActionError(t, confirm(otherKey, token), "No proposal was found")
	assertActionError(t, confirm(limited, token), "No proposal was found")
	t.Setenv("MCP_WRITE_ENABLED", "false")
	assertActionError(t, confirm(key, token), "disabled on this server")
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, false)
	assertActionError(t, confirm(key, token), "organization has not enabled")
	setCompanyWrites(t, f, true)
	first := confirm(key, token)
	if first.IsError || !strings.Contains(first.Content[0].Text, "Posted to the ledger as journal entry") {
		t.Fatalf("confirmation failed: %+v", first)
	}
	second := confirm(key, token)
	if second.IsError || second.Content[0].Text != first.Content[0].Text || actionCount(t, f, "journal_entries") != 1 {
		t.Fatalf("replayed proposal changed state or result: %+v", second)
	}
	// A confirmed token stays a clean no-op after the write flags are turned off.
	t.Setenv("MCP_WRITE_ENABLED", "false")
	setCompanyWrites(t, f, false)
	replay := confirm(key, token)
	if replay.IsError || replay.Content[0].Text != first.Content[0].Text || actionCount(t, f, "journal_entries") != 1 {
		t.Fatalf("replay after opt-out was not a no-op: %+v", replay)
	}
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, true)
	for _, event := range []string{"mcp.proposal_created", "mcp.proposal_confirmed"} {
		rows, err := f.app.FindRecordsByFilter("ll_audit_rows", "action = {:event} && resource_id = {:id}", "", 0, 0,
			dbx.Params{"event": event, "id": stored.Id})
		if err != nil || len(rows) != 1 || strings.Contains(rows[0].GetString("hash_input"), token) {
			t.Fatalf("missing or unsafe audit entry for %s: %v", event, err)
		}
	}

	expired := proposedToken(t, propose(key))
	expiredRow, err := f.app.FindFirstRecordByData(proposalsCollection, "token_hash", digest(expired))
	if err != nil {
		t.Fatal(err)
	}
	expiredRow.Set("expires_at", time.Now().Add(-time.Hour))
	if err := f.app.Save(expiredRow); err != nil {
		t.Fatal(err)
	}
	assertActionError(t, confirm(key, expired), "has expired")
	if actionCount(t, f, "journal_entries") != 1 {
		t.Fatal("expired proposal wrote to the ledger")
	}
}

func TestWriteToolsUseScopedAccountsAndPostingLocks(t *testing.T) {
	f := newTestMCP(t)
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, true)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	local := f.save("contacts", map[string]any{
		"company": f.company.Id, "public_id": 3001, "display_name": "Local Company", "is_customer": true,
		"is_vendor": true, "is_active": true,
	})
	actionAccounts(f, f.company.Id, 3001)
	other := f.save("companies", map[string]any{
		"name": "Foreign", "slug": "foreign", "active": true, "setup_completed_at": time.Now(),
		"currency_code": "USD", "fiscal_year_start_month": 1,
	})
	actionAccounts(f, other.Id, 4001)
	f.save("contacts", map[string]any{
		"company": other.Id, "public_id": 4001, "display_name": "Foreign Contact", "is_customer": true,
		"is_vendor": true, "is_active": true,
	})
	date := companyToday(f.company).Format(time.DateOnly)
	confirm := func(token string) toolResult {
		return f.call(ActionsPath, key, "confirm-proposal-tool", map[string]any{"token": token})
	}
	for _, test := range []struct {
		name, collection string
		args, foreign    map[string]any
	}{
		{"propose-invoice-tool", "invoices", map[string]any{"contact_id": publicID(local), "invoice_date": date, "customer_message": "Please retain this message.", "post": false,
			"lines": []map[string]any{{"account_id": 3002, "unit_price": 35.50}}}, map[string]any{"contact_id": 4001}},
		{"propose-bill-tool", "bills", map[string]any{"contact_id": publicID(local), "bill_date": date, "post": false,
			"lines": []map[string]any{{"account_id": 3003, "unit_price_cents": 100}}}, map[string]any{"contact_id": 4001}},
		{"propose-expense-tool", "journal_entries", map[string]any{"date": date, "expense_account_id": 3003, "paid_from_account_id": 3001, "amount": "4.50"},
			map[string]any{"paid_from_account_id": 4001}},
		{"propose-journal-entry-tool", "journal_entries", map[string]any{"entry_date": date, "lines": []map[string]any{
			{"account_id": 3001, "debit": 1}, {"account_id": 3002, "credit": 1}}},
			map[string]any{"lines": []map[string]any{{"account_id": 4001, "debit": 1}, {"account_id": 3002, "credit": 1}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := actionCount(t, f, test.collection)
			args := make(map[string]any)
			for k, v := range test.args {
				args[k] = v
			}
			for k, v := range test.foreign {
				args[k] = v
			}
			denied := f.call(ActionsPath, key, test.name, args)
			if !denied.IsError || actionCount(t, f, test.collection) != before {
				t.Fatal("foreign references were accepted")
			}
			token := proposedToken(t, f.call(ActionsPath, key, test.name, test.args))
			f.company.Set("lock_date", date)
			if err := f.app.Save(f.company); err != nil {
				t.Fatal(err)
			}
			assertActionError(t, confirm(token), "books are locked")
			if actionCount(t, f, test.collection) != before {
				t.Fatal("a locked proposal changed the ledger")
			}
			f.company.Set("lock_date", "")
			if err := f.app.Save(f.company); err != nil {
				t.Fatal(err)
			}
			out := confirm(token)
			if out.IsError || actionCount(t, f, test.collection) != before+1 {
				t.Fatalf("confirm did not create exactly one record: %+v", out)
			}
			if test.collection == "invoices" {
				record, err := f.app.FindFirstRecordByData("invoices", "contact", local.Id)
				if err != nil || record.GetString("customer_message") != "Please retain this message." {
					t.Fatal("invoice message was not saved")
				}
			}
		})
	}
	taxAccount := f.save("accounts", map[string]any{"company": f.company.Id, "public_id": 3010, "code": "2400", "name": "Sales tax",
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit", "is_active": true})
	agency := f.save("tax_agencies", map[string]any{"company": f.company.Id, "public_id": 3001, "name": "State Tax", "liability_account": taxAccount.Id, "is_active": true})
	proposal := f.call(ActionsPath, key, "propose-journal-entry-tool", map[string]any{"entry_date": date, "lines": []map[string]any{
		{"account_id": 3001, "debit": 1}, {"account_id": 3010, "credit": 1},
	}})
	token := proposedToken(t, proposal)
	f.save("tax_returns", map[string]any{"company": f.company.Id, "public_id": 3001, "tax_agency": agency.Id, "period_start": date,
		"period_end": date, "status": "filed", "filed_at": time.Now()})
	assertActionError(t, confirm(token), "filed sales-tax return")
}

func TestInvoiceProposalAcceptsDiscountLines(t *testing.T) {
	f := newTestMCP(t)
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, true)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	actionAccounts(f, f.company.Id, 3001)
	f.save("contacts", map[string]any{
		"company": f.company.Id, "public_id": 3001, "display_name": "Buyer",
		"is_customer": true, "is_vendor": true, "is_active": true,
	})
	input := map[string]any{
		"contact_id": 3001, "invoice_date": "2026-07-01", "post": true, "customer_message": "Thanks for the visit",
		"lines": []map[string]any{
			{"account_id": 3002, "unit_price": "100.00"},
			{"account_id": 3002, "unit_price": "-10.00"},
		},
	}
	preview := f.call(ActionsPath, key, "propose-invoice-tool", input)
	token := proposedToken(t, preview)
	if text := preview.Content[0].Text; !strings.Contains(text, "$90.00") || !strings.Contains(text, "-$10.00") {
		t.Fatalf("preview does not show the discount and total: %s", text)
	}
	if result := f.call(ActionsPath, key, "confirm-proposal-tool", map[string]any{"token": token}); result.IsError {
		t.Fatal(result.Content[0].Text)
	}
	rows, err := f.app.FindAllRecords("invoices")
	if err != nil || len(rows) != 1 || rows[0].GetInt64("total_cents") != 9000 || rows[0].GetString("status") != "posted" || rows[0].GetString("customer_message") != "Thanks for the visit" {
		t.Fatalf("posted invoice differs from the preview: %v, %v", rows, err)
	}
	input["lines"] = []map[string]any{{"account_id": 3002, "unit_price": "-10.00"}}
	invalid := f.call(ActionsPath, key, "propose-invoice-tool", input)
	if !invalid.IsError {
		t.Fatal("the tool accepted a net credit as an invoice")
	}
	bill := f.call(ActionsPath, key, "propose-bill-tool", map[string]any{
		"contact_id": 3001, "bill_date": "2026-07-01", "lines": []map[string]any{
			{"account_id": 3003, "unit_price": "100.00"}, {"account_id": 3003, "unit_price": "-10.00"}},
	})
	if !bill.IsError || !strings.Contains(bill.Content[0].Text, "Line 2: invalid") {
		t.Fatalf("negative bill line: %+v", bill)
	}
}
