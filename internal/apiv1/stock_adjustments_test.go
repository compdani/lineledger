package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestStockAdjustmentsV1CostingAndVoiding(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["stock-adjustments:write","stock-adjustments:read"]`)
	reader := a.issue(a.path, a.token, `["stock-adjustments:read"]`)
	asset := a.bankRecAccount(a.company.Id, 1400, "1400", "Inventory", "asset", "inventory", "debit", "")
	cogs := a.bankRecAccount(a.company.Id, 5000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", "")
	a.save(ledger.CollectionItems, map[string]any{
		"company": a.company.Id, "public_id": 7, "name": "Copper wire", "type": "inventory", "track_inventory": true,
		"is_active": true, "inventory_asset_account": asset.Id, "cogs_account": cogs.Id,
	})
	path := "/api/v1/stock-adjustments"
	body := func(date, qty string, post bool) string {
		return fmt.Sprintf(`{"post":%t,"adjustment_date":%q,"reason":"recount",
			"lines":[{"item_id":7,"qty_change":%s,"unit_cost_cents":125,"notes":"counted"}]}`, post, date, qty)
	}
	a.request(http.MethodPost, path, reader.Plaintext, "", body("2026-01-01", "10", false), http.StatusForbidden)
	draft := readData[stockAdjustmentResource](t, a.request(http.MethodPost, path, writer.Plaintext, "", body("2026-01-01", "10", false), http.StatusCreated))
	if draft.JournalEntryID != nil || draft.Lines[0].QtyChange != "10.0000" || draft.Lines[0].Notes == nil {
		t.Fatalf("draft = %+v", draft)
	}
	draftPath := path + "/" + itoa(draft.ID)
	a.request(http.MethodPatch, draftPath, writer.Plaintext, "", body("2026-01-02", `"12"`, false), http.StatusOK)
	posted := readData[stockAdjustmentResource](t, a.request(http.MethodPost, draftPath+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.JournalEntryID == nil || posted.Lines[0].QtyChange != "12.0000" {
		t.Fatalf("posted = %+v", posted)
	}
	checkStock := func(quantity string) {
		t.Helper()
		item := bankingRecord(t, a, ledger.CollectionItems, 7)
		if got := item.GetString("qty_on_hand"); got != quantity {
			t.Fatalf("quantity = %s, want %s", got, quantity)
		}
	}
	checkStock("12")
	a.request(http.MethodPatch, draftPath, writer.Plaintext, "", body("2026-01-02", "12", false), http.StatusConflict)
	issue := readData[stockAdjustmentResource](t, a.request(http.MethodPost, path, writer.Plaintext, "", body("2026-01-03", "-3", true), http.StatusCreated))
	checkStock("9")
	filtered := a.request(http.MethodGet, path+"?from=2026-01-03&to=2026-01-03", reader.Plaintext, "", "", http.StatusOK)
	if !strings.Contains(filtered.Body.String(), issue.AdjustmentNo) || strings.Contains(filtered.Body.String(), draft.AdjustmentNo) {
		t.Fatalf("filtered results: %s", filtered.Body)
	}
	var listed struct {
		Items []stockAdjustmentResource `json:"data"`
	}
	if err := json.Unmarshal(filtered.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || len(listed.Items[0].Lines) != 1 || listed.Items[0].Lines[0].QtyChange != "-3.0000" {
		t.Fatalf("list eager-loads lines: %+v", listed.Items)
	}
	a.request(http.MethodGet, draftPath, reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodDelete, path+"/"+itoa(issue.ID), writer.Plaintext, "", "", http.StatusOK)
	checkStock("12")
	a.request(http.MethodDelete, draftPath, writer.Plaintext, "", "", http.StatusOK)
	checkStock("0")
	unposted := readData[stockAdjustmentResource](t, a.request(http.MethodPost, path, writer.Plaintext, "", body("2026-01-04", "2", false), http.StatusCreated))
	a.request(http.MethodDelete, path+"/"+itoa(unposted.ID), writer.Plaintext, "", "", http.StatusNoContent)

	// Laravel's enum has recount and write_off; the old Go-only value is refused.
	writeOff := readData[stockAdjustmentResource](t, a.request(http.MethodPost, path, writer.Plaintext, "",
		`{"post":false,"adjustment_date":"2026-01-05","reason":"write_off","lines":[{"item_id":7,"qty_change":"-1","unit_cost_cents":0}]}`,
		http.StatusCreated))
	if writeOff.Reason != "write_off" {
		t.Fatalf("write_off draft = %+v", writeOff)
	}
	a.request(http.MethodDelete, path+"/"+itoa(writeOff.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodPost, path, writer.Plaintext, "",
		`{"post":false,"adjustment_date":"2026-01-05","reason":"count_correction","lines":[{"item_id":7,"qty_change":"1","unit_cost_cents":0}]}`,
		http.StatusUnprocessableEntity)
}
