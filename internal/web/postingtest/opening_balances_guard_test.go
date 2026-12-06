package postingtest

import (
	"context"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// Finalizing locks through the as-of date but never reopens books that are
// already closed later.
func TestOpeningBalancesFinalizeNeverMovesTheLockBack(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2025-12-31"}`, env.ownerTok, 204)
	for _, step := range []struct{ before, finalized, reopened string }{
		{"2026-06-30", "2026-06-30", "2026-06-30"}, {"2025-06-30", "2025-12-31", ""}, {"", "2025-12-31", ""},
	} {
		lock := func() string {
			fresh, err := env.app.FindRecordById("companies", env.company.Id)
			if err != nil {
				t.Fatal(err)
			}
			return fresh.GetString("lock_date")
		}
		company, err := env.app.FindRecordById("companies", env.company.Id)
		if err != nil {
			t.Fatal(err)
		}
		company.Set("lock_date", step.before)
		if err := env.app.Save(company); err != nil {
			t.Fatal(err)
		}
		env.doJSON(http.MethodPost, openingPath, `{"action":"finalize"}`, env.ownerTok, 204)
		if got := lock(); got != step.finalized {
			t.Errorf("finalize from %q = %q, want %q", step.before, got, step.finalized)
		}
		env.doJSON(http.MethodPost, openingPath, `{"action":"reopen"}`, env.ownerTok, 204)
		if got := lock(); got != step.reopened {
			t.Errorf("reopen from %q = %q, want %q", step.before, got, step.reopened)
		}
	}
}

// Renaming the equity account shows a message on the page that can fix it.
func TestOpeningBalancesOpenWithoutTheEquityAccount(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	env.insertAccount(env.company, 9200, "1000", "Checking", "asset", "bank", "debit", "")
	obe := env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":500}`, env.ownerTok, 204)
	obe.Set("name", "Renamed")
	if err := env.app.Save(obe); err != nil {
		t.Fatal(err)
	}
	if view := openingView(t, env, "/trial-balance"); view.ApplyError == "" || len(view.Accounts) != 2 {
		t.Fatalf("workspace = %+v", view)
	}
}

// Each balance may come from the workspace or from QuickBooks, never both.
func TestOpeningBalancesAndQuickBooksRefuseEachOther(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	ctx := context.Background()
	for _, control := range []struct {
		id               int64
		code, name, kind string
		subtype, normal  string
	}{{9100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit"}, {9101, "2000", "Accounts Payable", "liability", "accounts_payable", "credit"}} {
		account := env.insertAccount(env.company, control.id, control.code, control.name, control.kind, control.subtype, control.normal, "")
		account.Set("is_system", true)
		if err := env.app.Save(account); err != nil {
			t.Fatal(err)
		}
	}
	env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	inventory := env.insertAccount(env.company, 9202, "1400", "Inventory Asset", "asset", "inventory", "debit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{"company": env.company.Id, "public_id": 9401, "display_name": "Both", "is_customer": true, "is_vendor": true, "is_active": true})
	env.saveRecord(ledger.CollectionItems, map[string]any{"company": env.company.Id, "public_id": 9500, "sku": "PART-1", "name": "Part", "type": "inventory",
		"track_inventory": true, "inventory_asset_account": inventory.Id, "qty_on_hand": "0", "is_active": true})
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	for _, step := range []string{"/receivables", "/payables"} {
		env.doJSON(http.MethodPost, openingPath+step, `{"action":"save","id":9401,"amount_cents":1000}`, env.ownerTok, 204)
	}
	count := func(collection string) int {
		records, err := env.app.FindRecordsByFilter(collection, "company = {:c}", "", 0, 0, map[string]any{"c": env.company.Id})
		if err != nil {
			t.Fatal(err)
		}
		return len(records)
	}
	invoices, err := env.service.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-06-30", false,
		quickbooks.OpenInvoicesFile{Rows: []quickbooks.OpenInvoiceRow{{Row: 2, CustomerDisplayName: "Both", InvoiceNo: "QB-1", InvoiceDate: "2026-06-01", DueDate: "2026-06-30", BalanceRemainingCents: 1000, HasBalance: true, RawBalance: "10"}}})
	if err == nil || count(ledger.CollectionInvoices) != 1 {
		t.Errorf("QuickBooks invoices over a manual balance: %+v, %v", invoices, err)
	}
	bills, err := env.service.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-06-30", false,
		quickbooks.OpenBillsFile{Rows: []quickbooks.OpenBillRow{{Row: 2, VendorDisplayName: "Both", BillNo: "QB-2", BillDate: "2026-06-01", DueDate: "2026-06-30", BalanceRemainingCents: 1000, HasBalance: true, RawBalance: "10"}}})
	if err == nil || count(ledger.CollectionBills) != 1 {
		t.Errorf("QuickBooks bills over a manual balance: %+v, %v", bills, err)
	}
	if res, err := env.service.CommitQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-06-30",
		quickbooks.InventoryOpeningFile{Rows: []quickbooks.InventoryOpeningRow{{SKU: "PART-1", QtyOnHand: "3", UnitCostCents: 200, HasUnitCost: true}}}); err != nil || len(res.Errors) != 0 {
		t.Fatalf("QuickBooks stock: %+v, %v", res, err)
	}
	manual := openingImport(t, env, openingPath+"/import/inventory/commit", env.ownerTok, "sku,qty_on_hand,unit_cost\nPART-1,3,2.00\n", 200)
	if len(manual.Errors) != 1 || count(ledger.CollectionStockAdjustments) != 1 {
		t.Errorf("manual stock over a QuickBooks import: %+v", manual)
	}
}

// Moving the as-of date out of a locked period must not rewrite the entry that
// sits inside it.
func TestOpeningBalancesKeepAnEntryInALockedPeriod(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	env.insertAccount(env.company, 9200, "1000", "Checking", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2025-12-31"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":500}`, env.ownerTok, 204)
	company, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("lock_date", "2026-01-31")
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	view := openingView(t, env, "")
	entry, err := env.app.FindFirstRecordByData(ledger.CollectionJournalEntries, "public_id", view.JournalID)
	if err != nil || entry.GetString("entry_date") != "2025-12-31" || view.ApplyError == "" {
		t.Fatalf("entry = %v, view = %+v, %v", entry, view, err)
	}
}
