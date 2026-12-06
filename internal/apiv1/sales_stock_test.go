package apiv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// Mirrors Laravel tests/Feature/Inventory/InvoicePostsCogsTest.php
// "throws InsufficientStockException and does not create a JE if stock is
// insufficient" and "posts COGS lines alongside the income/AR lines on a
// single balanced entry", exercised through REST v1.
func TestInvoiceV1TrackedStockDraftAndPost(t *testing.T) {
	a := newAPITest(t)
	a.company.Set("currency_code", "USD")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	setupInvoiceBooks(t, a)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	inventory := a.bankRecAccount(a.company.Id, 1400, "1400", "Inventory", "asset", "inventory", "debit", "")
	cogs := a.bankRecAccount(a.company.Id, 5000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", "")
	policy := access.New()
	actor, err := policy.ResolvePrincipal(a.app, a.owner)
	if err != nil {
		t.Fatal(err)
	}
	svc := ledger.NewService(a.app, policy)
	ctx := context.Background()
	item, err := svc.SaveItem(ctx, actor, a.company.Id, ledger.ItemInput{
		Name: "Sample widget", Type: "inventory", Active: true, TrackInventory: true,
		InventoryAssetAccountID: 1400, COGSAccountID: 5000, IncomeAccountID: 4000,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := fmt.Sprintf(`{"post":false,"contact_id":501,"invoice_date":"2026-11-05",
		"lines":[{"item_id":%d,"account_id":4000,"quantity":"2","unit_price_cents":2345}]}`, item.ID)
	draft := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", input, http.StatusCreated))
	if draft.Status != "draft" || draft.JournalEntryID != nil {
		t.Fatalf("draft = %+v", draft)
	}
	path := "/api/v1/invoices/" + itoa(draft.ID) + "/post"
	invalid := a.request(http.MethodPost, path, writer.Plaintext, "", "", http.StatusUnprocessableEntity)
	if !strings.Contains(invalid.Body.String(), "Insufficient stock to complete this transaction.") {
		t.Fatalf("shortage validation = %s", invalid.Body)
	}
	unitCost := int64(225)
	adjustment, err := svc.CreateStockAdjustment(ctx, actor, a.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-04", Reason: "recount",
		Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "2", UnitCostCents: &unitCost}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostStockAdjustment(ctx, actor, a.company.Id, adjustment.ID, 5000); err != nil {
		t.Fatal(err)
	}
	posted := readData[invoiceResource](t, a.request(http.MethodPost, path, writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil {
		t.Fatalf("posted invoice = %+v", posted)
	}
	legs := apiJournalSidesByAccount(journalLinesByPublicID(t, a, *posted.JournalEntryID))
	assertAPIJournalSides(t, legs, cogs.Id, 450, 0)
	assertAPIJournalSides(t, legs, inventory.Id, 0, 450)
}
