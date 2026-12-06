package ledger_test

import (
	"context"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// TestInvoiceLineUsesConfiguredDefaultSalesAccount mirrors the invoice form's
// configuredSalesAccountId fallback: a line with no account is coded to the
// company's live default sales account, while an inactive account is ignored.
func TestInvoiceLineUsesConfiguredDefaultSalesAccount(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.insertAccount(t, env.company, 9831100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	income := env.insertAccount(t, env.company, 9834000, "4000", "Sales", "income", "income", "credit", false)
	inactive := env.insertAccount(t, env.company, 9834100, "4100", "Old Sales", "income", "income", "credit", false)
	inactive.Set("is_active", false)
	if err := env.app.Save(inactive); err != nil {
		t.Fatal(err)
	}

	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Default Sales Co", IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	setDefault := func(id int64) {
		env.company.Set("settings", map[string]any{
			"accounting_basis": "accrual",
			"invoice_settings": map[string]any{"default_sales_account_id": id},
		})
		if err := env.app.Save(env.company); err != nil {
			t.Fatal(err)
		}
	}

	setDefault(income.GetInt64("public_id"))
	invoice, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: customer.ID, InvoiceDate: "2026-05-01",
		Lines: []ledger.DocumentLineInput{{Description: "No account", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("save invoice with default sales account: %v", err)
	}
	if len(invoice.Lines) != 1 || invoice.Lines[0].AccountID != income.GetInt64("public_id") {
		t.Fatalf("line account = %#v, want %d", invoice.Lines, income.GetInt64("public_id"))
	}

	// An inactive default must not be used: with no other account the line is
	// rejected rather than silently posted to a retired account.
	setDefault(inactive.GetInt64("public_id"))
	if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: customer.ID, InvoiceDate: "2026-05-02",
		Lines: []ledger.DocumentLineInput{{Description: "No account", Quantity: "1", UnitPriceCents: 10000}},
	}); err == nil {
		t.Fatal("inactive default sales account was used")
	}
}
