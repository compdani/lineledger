package postingtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestDraftInvoiceAuditCapturesRequestAndDirtyFields(t *testing.T) {
	env := newParityEnv(t)
	path := env.base(env.company.GetString("slug")) + "/invoices"
	body := fmt.Sprintf(`{"contact_id":%d,"invoice_date":"2026-11-15","due_date":"2026-11-15",
		"memo":"Original","lines":[{"account_id":%d,"description":"Service","quantity":"1","unit_price_cents":2555}]}`,
		env.id(env.customer), env.id(env.income))
	req := newJSONRequest(http.MethodPost, path, body)
	req.RemoteAddr = "192.0.2.24:1234"
	req.Header.Set("Authorization", "Bearer "+env.ownerTok)
	req.Header.Set("X-Forwarded-For", "203.0.113.88")
	req.Header.Set("User-Agent", strings.Repeat("a", 513))
	var invoice ledger.InvoiceResult
	decodeInto(t, serveJSON(env, req, http.StatusCreated).Body.Bytes(), &invoice)
	path = fmt.Sprintf("%s/%d", path, invoice.ID)
	find := func(action string) []*struct {
		IP      string `db:"actor_ip"`
		Agent   string `db:"actor_user_agent"`
		Payload string `db:"payload"`
	} {
		t.Helper()
		var rows []*struct {
			IP      string `db:"actor_ip"`
			Agent   string `db:"actor_user_agent"`
			Payload string `db:"payload"`
		}
		err := env.app.DB().NewQuery(`SELECT actor_ip, actor_user_agent, payload FROM ll_audit_rows
			WHERE company = {:company} AND action = {:action}`).
			Bind(dbx.Params{"company": env.company.Id, "action": action}).All(&rows)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := find("invoice.created")
	if len(rows) != 1 || rows[0].IP != "192.0.2.24" || rows[0].Agent != strings.Repeat("a", 512) {
		t.Fatalf("created audit request = %+v", rows)
	}
	var payload struct {
		Attributes map[string]any                    `json:"attributes"`
		Changes    map[string]struct{ From, To any } `json:"changes"`
	}
	decodeInto(t, []byte(rows[0].Payload), &payload)
	if payload.Attributes["total_cents"] != float64(2555) || payload.Attributes["contact_id"] != env.customer.Id ||
		payload.Attributes["updated"] != nil {
		t.Fatalf("created audit attributes = %+v", payload.Attributes)
	}
	env.do(http.MethodPut, path, body, env.ownerTok, http.StatusOK)
	if rows := find("invoice.updated"); len(rows) != 0 {
		t.Fatalf("unchanged save recorded %d update rows", len(rows))
	}
	env.do(http.MethodPut, path, strings.Replace(body, "Original", "Changed", 1), env.ownerTok, http.StatusOK)
	rows = find("invoice.updated")
	if len(rows) != 1 {
		t.Fatalf("updated audit rows = %d", len(rows))
	}
	decodeInto(t, []byte(rows[0].Payload), &payload)
	if diff := payload.Changes["memo"]; len(payload.Changes) != 1 || diff.From != "Original" || diff.To != "Changed" {
		t.Fatalf("updated audit changes = %+v", payload.Changes)
	}
	actor, err := env.policy.ResolvePrincipal(env.app, env.owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.service.DeleteDraftInvoice(context.Background(), actor, env.company.Id, invoice.ID); err != nil {
		t.Fatal(err)
	}
	if rows := find("invoice.deleted"); len(rows) != 1 {
		t.Fatalf("deleted audit rows = %d", len(rows))
	}
	chain, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !chain.OK {
		t.Fatalf("audit chain = %+v, %v", chain, err)
	}
}

func TestAssetSourcePrefillScopeAndPersistence(t *testing.T) {
	env := newParityEnv(t)
	fixed := env.account(1750, "1750", "Equipment", "asset", "fixed_asset", "debit")
	otherFixed := env.account(1751, "1750", "Equipment", "asset", "fixed_asset", "debit", env.other)
	line := func(company, account string, id int64) {
		entry := env.record("journal_entries", map[string]any{"company": company, "public_id": id,
			"entry_no": fmt.Sprintf("ASSET-%d", id), "entry_date": "2026-11-15", "revision": 1})
		env.record("journal_lines", map[string]any{"company": company, "public_id": id, "journal_entry": entry.Id,
			"account": account, "entry_date": "2026-11-15", "debit_cents": 123456, "memo": "Machine", "line_order": 0})
	}
	line(env.company.Id, fixed.Id, 8501)
	line(env.company.Id, env.expense.Id, 8502)
	line(env.other.Id, otherFixed.Id, 8503)
	base := env.base(env.company.GetString("slug")) + "/assets"
	var prefill ledger.AssetSourcePrefill
	env.json(http.MethodGet, base+"/source-prefill?source_type=journal_line&source_id=8501", "", env.ownerTok, http.StatusOK, &prefill)
	if prefill.SourceType != "journal_entry" || prefill.SourceID != 8501 || prefill.AssetAccountID != 1750 ||
		prefill.Name != "Machine" || prefill.AcquiredDate != "2026-11-15" || prefill.CostCents != 123456 {
		t.Fatalf("resolved source = %+v", prefill)
	}
	for _, id := range []int{8502, 8503} {
		env.do(http.MethodGet, fmt.Sprintf("%s/source-prefill?source_type=journal_line&source_id=%d", base, id), "", env.ownerTok, http.StatusNotFound)
	}
	body := `{"name":"Machine","asset_account_id":1750,"acquired_date":"2026-11-15","cost_cents":123456,
		"source_line_type":"journal_line","source_line_id":8501}`
	env.do(http.MethodPost, base, strings.Replace(body, "8501", "8503", 1), env.ownerTok, http.StatusNotFound)
	var created, loaded ledger.AssetResult
	env.json(http.MethodPost, base, body, env.ownerTok, http.StatusCreated, &created)
	env.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", env.ownerTok, http.StatusOK, &loaded)
	if loaded.SourceType != prefill.SourceType || loaded.SourceID != prefill.SourceID {
		t.Fatalf("persisted source = %q/%d", loaded.SourceType, loaded.SourceID)
	}
}

var errRollbackSectionTest = errors.New("rollback section cleanup test")

func TestAccountSectionPruningIsScopedAndAtomic(t *testing.T) {
	env := newParityEnv(t)
	account := env.account(1850, "1850", "Leasehold", "asset", "fixed_asset", "debit")
	const original = `[{"name":"Property","group_key":"fixed_asset","accounts":[1850,4]}]`
	local := env.record("report_sections", map[string]any{"company": env.company.Id, "statement": "balance-sheet", "settings": json.RawMessage(original)})
	foreign := env.record("report_sections", map[string]any{"company": env.other.Id, "statement": "balance-sheet", "settings": json.RawMessage(original)})
	operating := env.record("report_sections", map[string]any{"company": env.company.Id, "statement": "cash-flow", "settings": json.RawMessage(
		`[{"name":"Operations","group_key":"operating","accounts":[1850]}]`)})
	account.Set("cash_flow_activity", "operating")
	if err := env.app.Save(account); err != nil {
		t.Fatal(err)
	}
	err := env.app.RunInTransaction(func(tx core.App) error {
		account.Set("subtype", "other_asset")
		if err := tx.Save(account); err != nil {
			return err
		}
		var members string
		if err := tx.DB().NewQuery("SELECT settings -> '$[0].accounts' FROM report_sections WHERE id = {:id}").
			Bind(dbx.Params{"id": local.Id}).Row(&members); err != nil {
			return err
		}
		if members != "[4]" {
			return fmt.Errorf("members were not pruned within transaction: %s", members)
		}
		return errRollbackSectionTest
	})
	if !errors.Is(err, errRollbackSectionTest) {
		t.Fatalf("reclassification transaction: %v", err)
	}
	var rolledBack string
	if err := env.app.DB().NewQuery("SELECT settings -> '$[0].accounts' FROM report_sections WHERE id = {:id}").
		Bind(dbx.Params{"id": local.Id}).Row(&rolledBack); err != nil || rolledBack != "[1850,4]" {
		t.Fatalf("rolled back membership = %q, %v", rolledBack, err)
	}
	account.Set("subtype", "other_asset")
	if err := env.app.Save(account); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ id, accounts string }{{local.Id, "[4]"}, {foreign.Id, "[1850,4]"}, {operating.Id, "[1850]"}} {
		var got string
		err := env.app.DB().NewQuery("SELECT settings -> '$[0].accounts' FROM report_sections WHERE id = {:id}").
			Bind(dbx.Params{"id": want.id}).Row(&got)
		if err != nil || got != want.accounts {
			t.Fatalf("report section %s = %q, %v, want %q", want.id, got, err, want.accounts)
		}
	}
}

func addReportGroupTestCompany(t *testing.T, env reportTest) string {
	t.Helper()
	company := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Second report fixture", "slug": "second-report-fixture", "active": true,
		"address_country": "US", "currency_code": env.company.GetString("currency_code"),
		"fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": company.Id, "user": env.member.GetString("user"), "role": "owner", "active": true,
	})
	return company.Id
}

func TestCombinedReportPrunesRetypedLine(t *testing.T) {
	env := newReportTest(t)
	input := `{"name":"Cash flows","companies":[%q,%q],"settings":{"lines":[
	    {"name":"Equipment","type":"asset","subtype":"fixed_asset","accounts":[]},
	    {"name":"Real estate","type":"asset","subtype":"fixed_asset","accounts":[]}],
	    "sections":{"cash-flow":[{"name":"Investments","bucket":"investing","lines":[0,1]}]}}}`
	body := []byte(fmt.Sprintf(input, env.company.Id, addReportGroupTestCompany(t, env)))
	var payload map[string]any
	decodeInto(t, body, &payload)
	var group struct{ ID string }
	env.request(t, http.MethodPost, "/settings/report-groups", payload, http.StatusCreated, &group)

	lines := payload["settings"].(map[string]any)["lines"].([]any)
	lines[0].(map[string]any)["cash_flow_activity"] = "operating"
	var edited struct {
		Settings struct {
			Sections map[string][]struct{ Lines []int }
		}
	}
	env.request(t, http.MethodPut, "/settings/report-groups/"+group.ID+"/edit", payload, http.StatusOK, &edited)
	sections := edited.Settings.Sections["cash-flow"]
	if len(sections) != 1 || len(sections[0].Lines) != 1 || sections[0].Lines[0] != 1 {
		t.Fatalf("retyped combined line section = %+v", sections)
	}
}

func TestStaffDraftDocumentAuditLifecycle(t *testing.T) {
	env := newParityEnv(t)
	for _, test := range []struct {
		resource, path, fields, totalField string
		deleteDraft, post                  bool
	}{
		{"bill", "bills", `"contact_id":6002,"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1000}]`, "total_cents", false, true},
		{"bill_payment", "bill-payments", `"contact_id":6002,"payment_date":"2026-05-01","paid_from_account_id":1000,"amount_cents":1000`, "amount_cents", false, true},
		{"credit_memo", "credit-memos", `"contact_id":6001,"credit_memo_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}]`, "total_cents", true, true},
		{"customer_receipt", "customer-receipts", `"contact_id":6001,"receipt_date":"2026-05-01","deposit_to_account_id":1000,"amount_cents":1000`, "amount_cents", true, true},
		{"cheque", "cheques", `"payee_name":"Payee","cheque_no":"AUDIT-1","bank_account_id":1000,"cheque_date":"2026-05-01","lines":[{"account_id":5000,"amount_cents":1000}]`, "amount_cents", true, true},
		{"deposit", "deposits", `"bank_account_id":1000,"deposit_date":"2026-05-01","lines":[{"account_id":4000,"amount_cents":1000}]`, "amount_cents", true, true},
		{"sales_order", "sales-orders", `"contact_id":6001,"order_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}]`, "total_cents", true, false},
	} {
		t.Run(test.resource, func(t *testing.T) {
			env.t = t
			base := env.base("parity-co") + "/" + test.path
			send := func(method, path, body string, status int) []byte {
				req := newJSONRequest(method, path, body)
				req.RemoteAddr = "192.0.2.33:1234"
				req.Header.Set("Authorization", "Bearer "+env.ownerTok)
				req.Header.Set("User-Agent", "Staff audit test")
				return serveJSON(env, req, status).Body.Bytes()
			}
			read := func(action string, want int) []observedRouteAudit {
				rows := observedRouteAudits(t, env.app, env.company.Id, test.resource+"."+action)
				if len(rows) != want {
					t.Fatalf("%s %s rows = %d, want %d", test.resource, action, len(rows), want)
				}
				for _, row := range rows {
					if row.ActorID != env.owner.Id || row.ActorCollection != "users" ||
						row.IP != "192.0.2.33" || row.Agent != "Staff audit test" {
						t.Fatalf("%s attribution = %+v", action, row)
					}
				}
				return rows
			}
			original := `{"memo":"Original",` + test.fields + "}"
			changed := strings.Replace(original, "Original", "Changed", 1)
			var draft struct{ ID int64 }
			decodeInto(t, send(http.MethodPost, base, original, http.StatusCreated), &draft)
			path := fmt.Sprintf("%s/%d", base, draft.ID)
			payload := read("created", 1)[0].payload(t)
			if payload.Attributes["memo"] != "Original" || payload.Attributes[test.totalField] != float64(1000) {
				t.Fatalf("creation attributes = %+v", payload.Attributes)
			}

			send(http.MethodPut, path, original, http.StatusOK)
			read("updated", 0)
			send(http.MethodPut, path, changed, http.StatusOK)
			payload = read("updated", 1)[0].payload(t)
			if diff := payload.Changes["memo"]; len(payload.Changes) != 1 || diff.From != "Original" || diff.To != "Changed" {
				t.Fatalf("update changes = %+v", payload.Changes)
			}
			env.do(http.MethodPut, env.base("other-parity")+"/"+test.path+fmt.Sprintf("/%d", draft.ID),
				original, env.otherTok, http.StatusNotFound)
			if rows := observedRouteAudits(t, env.app, env.other.Id, test.resource+".updated"); len(rows) != 0 {
				t.Fatalf("foreign company audit rows = %+v", rows)
			}
			read("updated", 1)

			if test.post {
				send(http.MethodPost, path+"/actions/post", "", http.StatusOK)
				read("posted", 1)
				send(http.MethodPut, path, original, http.StatusOK)
				read("reposted", 1)
				send(http.MethodPost, path+"/actions/void", "", http.StatusOK)
				read("voided", 1)
				read("created", 1)
				read("updated", 1)
				read("deleted", 0)
			}
			if test.deleteDraft {
				if test.post {
					decodeInto(t, send(http.MethodPost, base, strings.Replace(changed, "AUDIT-1", "AUDIT-2", 1), http.StatusCreated), &draft)
					path = fmt.Sprintf("%s/%d", base, draft.ID)
				}
				send(http.MethodDelete, path, "", http.StatusNoContent)
				payload = read("deleted", 1)[0].payload(t)
				if payload.Attributes["memo"] != "Changed" || payload.Attributes["id"] != float64(draft.ID) {
					t.Fatalf("deletion attributes = %+v", payload.Attributes)
				}
			}
		})
	}
}

type observedRouteAudit struct {
	ActorID         string `db:"actor_id"`
	ActorCollection string `db:"actor_collection"`
	IP              string `db:"actor_ip"`
	Agent           string `db:"actor_user_agent"`
	JSON            string `db:"payload"`
}

type observedPayload struct {
	Attributes map[string]any                    `json:"attributes"`
	Changes    map[string]struct{ From, To any } `json:"changes"`
}

func (row observedRouteAudit) payload(t *testing.T) observedPayload {
	t.Helper()
	var payload observedPayload
	decodeInto(t, []byte(row.JSON), &payload)
	return payload
}

func observedRouteAudits(t *testing.T, app core.App, company, action string) []observedRouteAudit {
	t.Helper()
	var rows []observedRouteAudit
	err := app.DB().NewQuery(`SELECT actor_id, actor_collection, actor_ip, actor_user_agent, payload FROM ll_audit_rows
		WHERE company = {:company} AND action = {:action} ORDER BY sequence`).
		Bind(dbx.Params{"company": company, "action": action}).All(&rows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestStaffContactAndAccountObserverSave(t *testing.T) {
	env := newParityEnv(t)
	for _, tc := range []struct{ path, resource, field, other string }{
		{"accounts", "account", "name", `"code":"6700","subtype":"expense",`},
		{"contacts", "contact", "display_name", `"is_customer":true,`},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			env.t = t
			base := env.base("parity-co") + "/" + tc.path
			original := fmt.Sprintf("{%s%q:%q,\"active\":true}", tc.other, tc.field, "Original")
			var saved struct {
				ID      int64
				Updated string
			}
			env.json(http.MethodPost, base, original, env.ownerTok, http.StatusCreated, &saved)
			created := observedRouteAudits(t, env.app, env.company.Id, tc.resource+".created")
			if len(created) != 1 || created[0].payload(t).Attributes[tc.field] != "Original" {
				t.Fatalf("creation attributes = %+v", created)
			}
			path := fmt.Sprintf("%s/%d", base, saved.ID)
			original = strings.TrimSuffix(original, "}") + fmt.Sprintf(`,"expected_updated":%q}`, saved.Updated)
			env.do(http.MethodPut, path, original, env.ownerTok, http.StatusOK)
			env.do(http.MethodPut, path, strings.Replace(original, "Original", "Changed", 1), env.ownerTok, http.StatusOK)
			updated := observedRouteAudits(t, env.app, env.company.Id, tc.resource+".updated")
			if len(updated) != 1 {
				t.Fatalf("updates = %d, want 1", len(updated))
			}
			diff := updated[0].payload(t).Changes
			if change := diff[tc.field]; len(diff) != 1 || change.From != "Original" || change.To != "Changed" {
				t.Fatalf("update changes = %+v", diff)
			}
		})
	}
}

func TestCombinedReportKeepsMovedMembershipsAndRefusesRenamedRetype(t *testing.T) {
	env := newReportTest(t)
	payload := map[string]any{
		"name": "Balance sheet lines", "companies": []string{env.company.Id, addReportGroupTestCompany(t, env)},
	}
	removed := reporting.CombinedLine{Name: "Cash", Type: "asset", Subtype: "bank"}
	first := reporting.CombinedLine{Name: "Equipment", Type: "asset", Subtype: "fixed_asset"}
	second := reporting.CombinedLine{Name: "Building", Type: "asset", Subtype: "fixed_asset"}
	settings := func(lines []reporting.CombinedLine, positions []int) reporting.CombinedSettings {
		return reporting.CombinedSettings{Lines: lines, Sections: map[string][]reporting.CombinedSection{
			"balance-sheet": {{Name: "Property", Bucket: "fixed_asset", Lines: positions}},
		}}
	}
	payload["settings"] = settings([]reporting.CombinedLine{removed, first, second}, []int{1, 2})
	var out struct {
		ID       string
		Settings reporting.CombinedSettings
	}
	env.request(t, http.MethodPost, "/settings/report-groups", payload, http.StatusCreated, &out)
	path := "/settings/report-groups/" + out.ID + "/edit"
	payload["settings"] = settings([]reporting.CombinedLine{second, first}, []int{0, 1})
	env.request(t, http.MethodPut, path, payload, http.StatusOK, &out)
	if sections := out.Settings.Sections["balance-sheet"]; len(sections) != 1 || !slices.Equal(sections[0].Lines, []int{0, 1}) {
		t.Fatalf("moved line memberships = %+v", sections)
	}
	first.Name, first.Subtype = "Inventory items", "inventory"
	payload["settings"] = settings([]reporting.CombinedLine{second, first}, []int{0, 1})
	env.request(t, http.MethodPut, path, payload, http.StatusBadRequest, nil)
}

func TestJournalAuditTrailFindsEveryIndexedReferenceWithinCompany(t *testing.T) {
	env := newParityEnv(t)
	invoice := env.createInvoice(t, "INDEX-INV", "2026-05-01", 4000, 10000, 0)
	path := fmt.Sprintf("%s/invoices/%d/actions/post", env.base("parity-co"), invoice.ID)
	var posted ledger.InvoiceResult
	decodeInto(t, env.do(http.MethodPost, path, "", env.ownerTok, http.StatusOK).Body.Bytes(), &posted)
	entry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	add := func(company, action, kind, id string, payload map[string]any) {
		t.Helper()
		err := env.app.RunInTransaction(func(tx core.App) error {
			return audit.Append(tx, audit.Event{CompanyID: company, Action: action, ResourceType: kind, ResourceID: id, Payload: payload})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	source, err := env.app.FindFirstRecordByFilter(ledger.CollectionInvoices,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": invoice.ID})
	if err != nil {
		t.Fatal(err)
	}
	add(env.company.Id, "invoice.voided", "invoice", source.Id, map[string]any{})
	add(env.company.Id, "entry.key", "bill", "other", map[string]any{"journal_entry_id": entry.Id})
	add(env.company.Id, "entry.numeric", "bill", "other", map[string]any{"journal_entry_id": posted.JournalEntryID})
	add(env.company.Id, "entry.snapshot", "bill", "other", map[string]any{
		"journal_after": map[string]any{"entry": map[string]any{"record_id": entry.Id}},
	})
	add(env.company.Id, "entry.direct", "journal_entry", entry.Id, map[string]any{"journal_id": posted.JournalEntryID})
	add(env.other.Id, "entry.foreign", "bill", "other", map[string]any{"journal_id": posted.JournalEntryID})
	add(env.company.Id, "entry.unrelated", "bill", "other", map[string]any{"journal_id": posted.JournalEntryID + 1000})

	journalPath := fmt.Sprintf("%s/journal-entries/%d", env.base("parity-co"), posted.JournalEntryID)
	var detail struct {
		Trail []struct {
			Action string `json:"action"`
		} `json:"audit_trail"`
	}
	env.json(http.MethodGet, journalPath, "", env.ownerTok, http.StatusOK, &detail)
	var actual []string
	for _, row := range detail.Trail {
		actual = append(actual, row.Action)
	}
	want := []string{"entry.direct", "entry.snapshot", "entry.numeric", "entry.key", "invoice.voided", "invoice.posted", "journal_entry.posted"}
	if !slices.Equal(actual, want) {
		t.Fatalf("journal audit trail = %v, want %v", actual, want)
	}
	env.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/void", env.base("parity-co"), invoice.ID), "", env.ownerTok, http.StatusOK)
	env.json(http.MethodGet, journalPath, "", env.ownerTok, http.StatusOK, &detail)
	if len(detail.Trail) < 2 || detail.Trail[0].Action != "invoice.voided" || detail.Trail[1].Action != "journal_entry.voided" {
		t.Fatalf("void audit trail = %+v", detail.Trail)
	}
	original, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && id = {:record}",
		dbx.Params{"company": env.company.Id, "record": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	reversal, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && id = {:record}",
		dbx.Params{"company": env.company.Id, "record": original.GetString("reversed_by_entry")})
	if err != nil {
		t.Fatal(err)
	}
	env.json(http.MethodGet, fmt.Sprintf("%s/journal-entries/%d", env.base("parity-co"), reversal.GetInt64("public_id")), "", env.ownerTok, http.StatusOK, &detail)
	if len(detail.Trail) != 1 || detail.Trail[0].Action != "journal_entry.posted" {
		t.Fatalf("reversal audit trail = %+v", detail.Trail)
	}
}

func TestStaffJournalDraftObserverTracksHeaderChangesAndLineReplacement(t *testing.T) {
	env := newParityEnv(t)
	base := env.base("parity-co") + "/journal-entries"
	send := func(method, url, key, body string, want int) ledger.Result {
		req := newJSONRequest(method, url, body)
		req.Header.Set("Authorization", "Bearer "+env.ownerTok)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("User-Agent", "Journal observer")
		req.RemoteAddr = "192.0.2.44:1234"
		response := serveJSON(env, req, want)
		var result ledger.Result
		if response.Body.Len() != 0 && want < 300 {
			decodeInto(t, response.Body.Bytes(), &result)
		}
		return result
	}
	read := func(action string, count int) []observedRouteAudit {
		rows := observedRouteAudits(t, env.app, env.company.Id, action)
		if len(rows) != count {
			t.Fatalf("%s rows = %d, want %d", action, len(rows), count)
		}
		for _, row := range rows {
			if row.ActorID != env.owner.Id || row.IP != "192.0.2.44" || row.Agent != "Journal observer" {
				t.Fatalf("%s attribution = %+v", action, row)
			}
		}
		return rows
	}
	const fields = `"date":"2026-05-01","lines":[{"account_id":1000,"debit_cents":560},{"account_id":4000,"credit_cents":560}]`
	journal := send(http.MethodPost, base, "audit-create", `{"memo":"Original",`+fields+"}", http.StatusCreated)
	path := fmt.Sprintf("%s/%d", base, journal.EntryID)
	if read("journal_entry.created", 1)[0].payload(t).Attributes["memo"] != "Original" {
		t.Fatal("creation audit missed journal memo")
	}
	read("journal_line.created", 2)
	body := func(memo string, revision int64) string {
		return fmt.Sprintf(`{"revision":%d,"memo":%q,%s}`, revision, memo, fields)
	}
	journal = send(http.MethodPatch, path, "audit-same", body("Original", journal.Revision), http.StatusOK)
	read("journal_entry.updated", 0)
	read("journal_line.created", 4)
	read("journal_line.deleted", 0)
	send(http.MethodPatch, path, "audit-stale", body("Should not save", 1), http.StatusConflict)
	read("journal_entry.updated", 0)
	journal = send(http.MethodPatch, path, "audit-change", body("Changed", journal.Revision), http.StatusOK)
	changes := read("journal_entry.updated", 1)[0].payload(t).Changes
	if diff := changes["memo"]; len(changes) != 1 || diff.From != "Original" || diff.To != "Changed" {
		t.Fatalf("journal header changes = %+v", changes)
	}
	read("journal_line.created", 6)
	send(http.MethodDelete, fmt.Sprintf("%s?revision=%d", path, journal.Revision), "audit-delete", "", http.StatusNoContent)
	if read("journal_entry.deleted", 1)[0].payload(t).Attributes["memo"] != "Changed" {
		t.Fatal("deletion audit missed journal memo")
	}
	for _, row := range read("journal_line.deleted", 2) {
		if row.payload(t).Attributes["journal_entry_id"] == nil {
			t.Fatal("deletion audit missed line attributes")
		}
	}
}

func TestChequePayeeAddressWriteBackAuditsOnlyChangedFields(t *testing.T) {
	env := newParityEnv(t)
	base := env.base("parity-co") + "/cheques"
	payee := env.contact(6600, "Address vendor", map[string]any{
		"is_vendor": true, "billing_line1": "Old address", "billing_city": "Spokane",
	})
	body := func(number, address string, payeeID int64, confirm bool) string {
		return fmt.Sprintf(`{"bank_account_id":1000,"cheque_no":%q,"cheque_date":"2026-05-01","payee_contact_id":%d,
			"payee_address":{"line1":%q},"update_payee_address":%t,"lines":[{"account_id":5000,"amount_cents":1000}]}`,
			number, payeeID, address, confirm)
	}
	editor, _ := env.member(env.company, "Payee editor", "payee-editor@example.test", auth.RoleOwner, nil)
	locks := editlock.New(env.policy, nil)
	lock, err := locks.Acquire(env.app, editor.Id, env.company.Id, editlock.ResourceContacts, payee.Id, false)
	if err != nil || !lock.Acquired {
		t.Fatalf("claim payee lease: %+v, %v", lock, err)
	}
	env.do(http.MethodPost, base, body("LOCKED-ADDRESS", "Locked address", 6600, true), env.ownerTok, http.StatusCreated)
	if err := locks.Release(env.app, editor.Id, lock.Token); err != nil {
		t.Fatal(err)
	}
	env.do(http.MethodPost, base, body("DENIED-ADDRESS", "Banking only", 6600, true), env.bankingTok, http.StatusForbidden)
	env.do(http.MethodPost, base, body("CHEQUE-ONLY", "Cheque only", 6600, false), env.bankingTok, http.StatusCreated)
	if rows := observedRouteAudits(t, env.app, env.company.Id, "contact.updated"); len(rows) != 0 {
		t.Fatalf("contact updated without write-back authorization: %+v", rows)
	}
	env.do(http.MethodPost, base, body("UPDATE-ADDRESS", "New address", 6600, true), env.ownerTok, http.StatusCreated)
	env.do(http.MethodPost, base, body("SAME-ADDRESS", "New address", 6600, true), env.ownerTok, http.StatusCreated)
	rows := observedRouteAudits(t, env.app, env.company.Id, "contact.updated")
	if len(rows) != 1 || rows[0].ActorID != env.owner.Id {
		t.Fatalf("contact address observer rows = %+v", rows)
	}
	changes := rows[0].payload(t).Changes
	if diff := changes["billing_line1"]; len(changes) != 1 || diff.From != "Old address" || diff.To != "New address" {
		t.Fatalf("contact address observer changes = %+v", changes)
	}
	stored, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts, "company = {:company} && id = {:id}",
		dbx.Params{"company": env.company.Id, "id": payee.Id})
	if err != nil || stored.GetString("billing_city") != "Spokane" || stored.GetString("billing_line1") != "New address" {
		t.Fatalf("saved payee = %v, %v", stored, err)
	}
	env.do(http.MethodPost, base, body("FOREIGN-ADDRESS", "Foreign address", 6101, true), env.ownerTok, http.StatusUnprocessableEntity)
	if rows := observedRouteAudits(t, env.app, env.other.Id, "contact.updated"); len(rows) != 0 {
		t.Fatalf("foreign contact address observer rows = %+v", rows)
	}
}
