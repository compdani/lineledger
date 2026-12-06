package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestInvoicesV1CustomerPOLifecycleAndAbilityGate(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)
	reader := a.issue(a.path, a.token, `["invoices:read"]`)
	sales := a.issue(a.path, a.token, `["sales:read"]`)
	accounting := a.issue(a.path, a.token, `["accounts:read"]`)

	ar := a.bankRecAccount(a.company.Id, 1100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := a.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(a.company.Id, 4000, "4000", "Sales", "income", "income", "credit", "")
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": a.company.Id, "display_name": "North Customer",
		"is_customer": true, "is_active": true,
	})

	a.request(http.MethodGet, "/api/v1/invoices", reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, "/api/v1/invoices", reader.Plaintext, "", invoiceBody("INV-API", customer.GetInt("public_id"), false), http.StatusForbidden)
	a.request(http.MethodGet, "/api/v1/invoices", accounting.Plaintext, "", "", http.StatusForbidden)

	created := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-API", customer.GetInt("public_id"), false), http.StatusCreated))
	if created.Status != "draft" || created.CustomerPO == nil || *created.CustomerPO != "PO-100" || created.TotalCents != 25000 || created.BalanceCents != 25000 || created.JournalEntryID != nil {
		t.Fatalf("draft = %+v", created)
	}
	if created.Lines[0].AccountID != 4000 || created.Lines[0].Quantity != "1.0000" {
		t.Fatalf("line = %+v", created.Lines[0])
	}

	shown := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(created.ID), sales.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.CustomerPO == nil || *shown.CustomerPO != "PO-100" {
		t.Fatalf("show = %+v", shown)
	}

	updated := readData[invoiceResource](t, a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "",
		`{"contact_id":501,"invoice_date":"2026-05-02","due_date":"2026-06-01","customer_po":"PO-200","memo":"Updated","lines":[{"account_id":4000,"description":"Work","quantity":"2","unit_price_cents":10000}]}`,
		http.StatusOK))
	if updated.Status != "draft" || updated.CustomerPO == nil || *updated.CustomerPO != "PO-200" || updated.TotalCents != 20000 {
		t.Fatalf("updated = %+v", updated)
	}

	posted := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices/"+itoa(created.ID)+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil || posted.PostedAt == nil || posted.CustomerPO == nil || *posted.CustomerPO != "PO-200" {
		t.Fatalf("posted = %+v", posted)
	}
	// Mirrors tests/Feature/Api/V1/InvoiceLifecycleTest.php "reposts a posted invoice in place via update".
	reposted := readData[invoiceResource](t, a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", invoiceBody("INV-API", customer.GetInt("public_id"), false), http.StatusOK))
	if reposted.Status != "posted" || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *posted.JournalEntryID || reposted.TotalCents != 25000 {
		t.Fatalf("repost = %+v, journal %v", reposted, posted.JournalEntryID)
	}
	// Like InvoicePoster::repost, the audit row records the journal before and
	// after the in-place rewrite (20000 before, 25000 after).
	repostAudit, err := a.app.FindFirstRecordByFilter("ll_audit_rows", "company = {:company} && action = 'invoice.reposted'", dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatalf("invoice.reposted audit row: %v", err)
	}
	var auditPayload struct {
		Before struct {
			Lines []struct {
				Debit int64 `json:"debit_cents"`
			} `json:"lines"`
		} `json:"journal_before"`
		After struct {
			Lines []struct {
				Debit int64 `json:"debit_cents"`
			} `json:"lines"`
		} `json:"journal_after"`
	}
	if err := json.Unmarshal([]byte(repostAudit.GetString("payload")), &auditPayload); err != nil {
		t.Fatalf("repost audit payload %s: %v", repostAudit.GetString("payload"), err)
	}
	sumDebit := func(lines []struct {
		Debit int64 `json:"debit_cents"`
	}) (total int64) {
		for _, line := range lines {
			total += line.Debit
		}
		return total
	}
	if sumDebit(auditPayload.Before.Lines) != 20000 || sumDebit(auditPayload.After.Lines) != 25000 {
		t.Fatalf("repost audit before/after = %+v", auditPayload)
	}

	direct := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-POST", customer.GetInt("public_id"), true), http.StatusCreated))
	if direct.Status != "posted" || direct.JournalEntryID == nil {
		t.Fatalf("direct post = %+v", direct)
	}

	voided := readData[invoiceResource](t, a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(direct.ID), writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(direct.ID), writer.Plaintext, "", "", http.StatusConflict)
	a.request(http.MethodPost, "/api/v1/invoices/"+itoa(direct.ID)+"/post", writer.Plaintext, "", "", http.StatusConflict)

	draft := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-DRAFT", customer.GetInt("public_id"), false), http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(draft.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, "/api/v1/invoices/"+itoa(draft.ID), reader.Plaintext, "", "", http.StatusNotFound)

	longPO := strings.Repeat("P", 101)
	invalid := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "",
		`{"post":false,"contact_id":501,"invoice_date":"2026-05-01","customer_po":"`+longPO+`","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(invalid.Body.String(), "customer_po") {
		t.Fatalf("validation body = %s", invalid.Body.String())
	}

	// The shared accounting section is no longer a machine-route gate.
	disabled := a.save(auth.CollectionSiteSettings, map[string]any{
		"key": access.SiteSettingDisabledSections, "enabled": true,
		"value": []string{string(auth.SectionAccounting)},
	})
	a.request(http.MethodGet, "/api/v1/accounts", accounting.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodGet, "/api/v1/invoices", reader.Plaintext, "", "", http.StatusOK)
	_ = disabled

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["invoices:read"]`)
	a.request(http.MethodGet, "/api/v1/invoices/"+itoa(created.ID), foreign.Plaintext, "", "", http.StatusNotFound)
}

func invoiceBody(number string, contactID int, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	return `{"post":` + flag + `,"contact_id":` + itoa(int64(contactID)) + `,"invoice_no":"` + number + `","invoice_date":"2026-05-01","due_date":"2026-05-31","customer_po":"PO-100","memo":"May","lines":[{"account_id":4000,"description":"Work","quantity":"1","unit_price_cents":25000}]}`
}
