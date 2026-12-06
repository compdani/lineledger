package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestV1DraftObserverLifecycle(t *testing.T) {
	a := newAPITest(t)
	setupInvoiceBooks(t, a)
	payable := a.bankRecAccount(a.company.Id, 2000, "2000", "Accounts payable", "liability", "accounts_payable", "credit", "")
	payable.Set("is_system", true)
	if err := a.app.Save(payable); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(a.company.Id, 1000, "1000", "Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{"public_id": 701, "company": a.company.Id, "display_name": "Vendor", "is_vendor": true, "is_active": true})

	abilities := `["invoices:write","bills:write","bill-payments:write","credit-memos:write","receipts:write","cheques:write","deposits:write","sales-orders:write","accounts:write","customers:write","journal-entries:write"]`
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "outside-audit", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, abilities)

	for _, tc := range []struct {
		resource, path, field, fields string
		post                          bool
	}{
		{"invoice", "invoices", "memo", `"contact_id":501,"invoice_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}],`, true},
		{"sales_order", "sales-orders", "memo", `"contact_id":501,"order_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}],`, false},
		{"bill", "bills", "memo", `"contact_id":701,"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":1000}],`, true},
		{"bill_payment", "bill-payments", "memo", `"contact_id":701,"payment_date":"2026-05-01","paid_from_account_id":1000,"amount_cents":1000,`, true},
		{"credit_memo", "credit-memos", "memo", `"contact_id":501,"credit_memo_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}],`, true},
		{"customer_receipt", "receipts", "memo", `"contact_id":501,"receipt_date":"2026-05-01","deposit_to_account_id":1000,"amount_cents":1000,`, true},
		{"cheque", "cheques", "memo", `"payee_name":"Payee","bank_account_id":1000,"cheque_date":"2026-05-01","cheque_no":"AUDIT-1","lines":[{"account_id":6000,"amount_cents":1000}],`, true},
		{"deposit", "deposits", "memo", `"bank_account_id":1000,"deposit_date":"2026-05-01","lines":[{"account_id":4000,"amount_cents":1000}],`, true},
		{"account", "accounts", "name", `"code":"6500","subtype":"expense",`, false},
		{"contact", "customers", "display_name", "", false},
		{"journal_entry", "journal-entries", "memo", `"post":false,"entry_date":"2026-05-01","lines":[{"account_id":1000,"debit_cents":1000,"credit_cents":0},{"account_id":4000,"debit_cents":0,"credit_cents":1000}],`, false},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			key := a.issue(a.path, a.token, abilities)
			send := func(method, path, credential, body string, status int) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+credential)
				req.Header.Set("User-Agent", "API draft observer")
				req.RemoteAddr = "192.0.2.34:1234"
				res := httptest.NewRecorder()
				a.router.ServeHTTP(res, req)
				if res.Code != status {
					t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, status, res.Body)
				}
				return res
			}
			read := func(action string, count int) []*core.Record {
				t.Helper()
				rows, err := a.app.FindRecordsByFilter("ll_audit_rows", "company = {:company} && action = {:action}",
					"sequence", 0, 0, dbx.Params{"company": a.company.Id, "action": tc.resource + "." + action})
				if err != nil || len(rows) != count {
					t.Fatalf("%s audit rows = %d, want %d: %v", action, len(rows), count, err)
				}
				for _, row := range rows {
					if row.GetString("api_key_id") != key.ID || row.GetString("actor_id") != key.ID ||
						row.GetString("actor_ip") != "192.0.2.34" || row.GetString("actor_user_agent") != "API draft observer" {
						t.Fatalf("wrong API audit attribution for %s", action)
					}
				}
				return rows
			}
			assertPayload := func(row *core.Record, field, value string) {
				t.Helper()
				var payload struct {
					Attributes map[string]any
					Changes    map[string]struct{ From, To any }
				}
				if err := json.Unmarshal([]byte(row.GetString("payload")), &payload); err != nil {
					t.Fatal(err)
				}
				if field == "changes" {
					if diff := payload.Changes[tc.field]; len(payload.Changes) != 1 || diff.From != "Original" || diff.To != value {
						t.Fatalf("unexpected %s changes = %+v", tc.field, payload.Changes)
					}
					return
				}
				if payload.Attributes[tc.field] != value || payload.Attributes["company_id"] != a.company.Id {
					t.Fatalf("unexpected attributes = %+v", payload.Attributes)
				}
			}
			body := func(value string, draft bool) string {
				post := ""
				if draft {
					post = `"post":false,`
				}
				return fmt.Sprintf("{%s%s%q:%q}", post, tc.fields, tc.field, value)
			}
			base := "/api/v1/" + tc.path
			original := body("Original", tc.post)
			draft := readData[struct{ ID int64 }](t, send(http.MethodPost, base, key.Plaintext, original, http.StatusCreated))
			path := fmt.Sprintf("%s/%d", base, draft.ID)
			assertPayload(read("created", 1)[0], "attributes", "Original")
			send(http.MethodPatch, path, key.Plaintext, body("Original", false), http.StatusOK)
			send(http.MethodPatch, path, key.Plaintext, "{", http.StatusUnprocessableEntity)
			read("updated", 0)
			send(http.MethodPatch, path, key.Plaintext, body("Changed", false), http.StatusOK)
			assertPayload(read("updated", 1)[0], "changes", "Changed")
			send(http.MethodPatch, path, foreign.Plaintext, body("Other", false), http.StatusNotFound)
			foreignRows, err := a.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": other.Id, "action": tc.resource + ".updated"})
			if err != nil || foreignRows != 0 {
				t.Fatalf("foreign audit rows = %d: %v", foreignRows, err)
			}
			if tc.post {
				send(http.MethodPost, path+"/post", key.Plaintext, "", http.StatusOK)
				send(http.MethodPatch, path, key.Plaintext, body("Posted", false), http.StatusOK)
				send(http.MethodDelete, path, key.Plaintext, "", http.StatusOK)
				read("updated", 1)
				read("deleted", 0)
				read("posted", 1)
				read("reposted", 1)
				read("voided", 1)
				second := strings.Replace(body("Changed", true), "AUDIT-1", "AUDIT-2", 1)
				draft = readData[struct{ ID int64 }](t, send(http.MethodPost, base, key.Plaintext, second, http.StatusCreated))
				path = fmt.Sprintf("%s/%d", base, draft.ID)
			}

			if tc.resource == "contact" {
				collection, err := a.app.FindCollectionByNameOrId(ledger.CollectionContacts)
				if err != nil {
					t.Fatal(err)
				}
				collection.Fields.Add(&core.TextField{Name: "private_audit_fixture", Hidden: true})
				if err := a.app.Save(collection); err != nil {
					t.Fatal(err)
				}
				record := bankingRecord(t, a, ledger.CollectionContacts, draft.ID)
				record.Set("private_audit_fixture", "must stay private")
				if err := a.app.Save(record); err != nil {
					t.Fatal(err)
				}
			}
			send(http.MethodDelete, path, key.Plaintext, "", http.StatusNoContent)
			deleted := read("deleted", 1)[0]
			assertPayload(deleted, "attributes", "Changed")
			if tc.resource == "contact" && strings.Contains(deleted.GetString("payload"), "private_audit_fixture") {
				t.Fatal("hidden contact field appeared in the audit snapshot")
			}
			if tc.resource == "journal_entry" {
				for action, count := range map[string]int{"journal_line.created": 6, "journal_line.deleted": 2} {
					rows, err := a.app.FindRecordsByFilter("ll_audit_rows", "company = {:company} && action = {:action}", "", 0, 0,
						dbx.Params{"company": a.company.Id, "action": action})
					if err != nil || len(rows) != count {
						t.Fatalf("%s rows = %d, want %d: %v", action, len(rows), count, err)
					}
					for _, row := range rows {
						if !strings.Contains(row.GetString("payload"), `"attributes":{"`) ||
							!strings.Contains(row.GetString("payload"), `"journal_entry_id":`) {
							t.Fatalf("%s row is missing line attributes", action)
						}
					}
				}
			}
		})
	}
}
