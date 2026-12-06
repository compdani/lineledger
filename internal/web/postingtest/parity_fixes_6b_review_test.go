package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestItemHistoryNamesEachSource(t *testing.T) {
	e := newParityEnv(t)
	mux, err := e.router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	item := e.record(ledger.CollectionItems, map[string]any{"public_id": 41, "company": e.company.Id, "name": "Bolt", "type": "inventory", "track_inventory": true, "is_active": true})
	bill := func(id int64, kind string) *core.Record {
		return e.record(ledger.CollectionBills, map[string]any{
			"public_id": id, "company": e.company.Id, "contact": e.vendor.Id, "bill_no": fmt.Sprint(id), "bill_type": kind, "bill_date": "2026-05-01", "due_date": "2026-05-31", "status": "draft",
		})
	}
	journal := func(id int64, company *core.Record) *core.Record {
		return e.record("journal_entries", map[string]any{"public_id": id, "company": company.Id, "entry_no": fmt.Sprint(id), "entry_date": "2026-05-01", "revision": 1})
	}
	own, foreign := journal(71, e.company), journal(72, e.other)
	for i, row := range []map[string]any{
		{"source_kind": "bill", "source_id": bill(51, "vendor").Id, "journal_entry": own.Id},
		{"source_kind": "bill", "source_id": bill(52, "employee_reimbursement").Id, "journal_entry": own.Id},
		{"source_kind": "manual", "source_id": item.Id, "journal_entry": foreign.Id},
	} {
		row["public_id"], row["company"], row["item"], row["movement_date"] = 61+i, e.company.Id, item.Id, "2026-05-01"
		row["qty_change"], row["movement_type"] = "1.0000", "adjustment"
		e.record("stock_movements", row)
	}
	req := httptest.NewRequest(http.MethodGet, e.base("parity-co")+"/inventory/items/41/history", nil)
	req.Header.Set("Authorization", "Bearer "+e.ownerTok)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	var page struct {
		Items []struct {
			Source  string `json:"source"`
			ID      int64  `json:"source_id"`
			Journal int64  `json:"journal_entry_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK {
		t.Fatalf("%d %s %v", res.Code, res.Body, err)
	}
	// Newest first; another company's journal entry is never linked.
	if got := fmt.Sprint(page.Items); got != "[{manual 0 0} {Reimbursement 52 71} {Bill 51 71}]" {
		t.Fatalf("item history = %s", got)
	}
}

func TestParityFixes6BRefusalsAndScopes(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co")
	e.account(1500, "1500", "Equipment", "asset", "fixed_asset", "debit")
	asset := `{"asset_no":"D1","name":"Dated","asset_account_id":1500,"acquired_date":"2026-01-01","in_service_date":%q,"cost_cents":2000}`
	e.do(http.MethodPost, base+"/assets", fmt.Sprintf(asset, "not-a-date"), e.accountingTok, http.StatusBadRequest)
	e.do(http.MethodPost, base+"/assets", fmt.Sprintf(asset, "2026-01-02"), e.accountingTok, http.StatusCreated)

	for id, deleted := range map[int64]any{91: "", 92: time.Now().UTC()} {
		e.record(ledger.CollectionTransfers, map[string]any{
			"public_id": id, "company": e.company.Id, "transfer_no": fmt.Sprintf("TR-%d", id), "from_account": e.bank.Id, "to_account": e.savings.Id,
			"transfer_date": "2026-05-01", "from_amount_cents": 100, "to_amount_cents": 100, "status": "draft", "deleted_at": deleted,
		})
	}
	var list struct {
		Items []struct {
			No string `json:"transfer_no"`
		} `json:"items"`
		Meta struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	e.json(http.MethodGet, base+"/transfers", "", e.bankingTok, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].No != "TR-91" || list.Meta.Total != 1 {
		t.Fatalf("transfers = %+v", list)
	}

	// An older bookmark kept the balance mode in "type".
	e.company.Set("fiscal_year_start_month", 7)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	actor, err := e.policy.ResolvePrincipal(e.app, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2025-03-01", "2026-02-01"} {
		if _, err := e.service.V1CreateJournalEntry(t.Context(), actor, e.company.Id, ledger.V1JournalSaveInput{
			Post: true, EntryDate: date, Memo: "Sale", Lines: []ledger.V1JournalLineInput{{AccountID: 1000, DebitCents: 100}, {AccountID: 4000, CreditCents: 100}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	sales := func(query string) float64 {
		t.Helper()
		var report reporting.Result
		e.json(http.MethodGet, base+"/reports/view/reports.trial-balance?as_of=2026-03-31&"+query, "", e.reportsTok, http.StatusOK, &report)
		for _, row := range report.Tables[0].Rows {
			if start := row.Drills["code"].Query.Get("start"); start != "2025-07-01" {
				t.Fatalf("general ledger link starts %s, want the fiscal year", start)
			}
			if row.Values["code"] == "4000" {
				return row.Values["credit_cents"].(float64)
			}
		}
		return 0
	}
	if fiscal, cumulative := sales("balance_type=fiscal"), sales("balance_type=cumulative"); fiscal == cumulative ||
		sales("type=fiscal") != fiscal || sales("type=cumulative") != cumulative {
		t.Fatalf("fiscal %v, cumulative %v, type=fiscal %v, type=cumulative %v", fiscal, cumulative, sales("type=fiscal"), sales("type=cumulative"))
	}
}
