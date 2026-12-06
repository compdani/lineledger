package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestCreditMemosV1LifecycleAbilityAndEditLock(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["credit-memos:write"]`)
	reader := a.issue(a.path, a.token, `["credit-memos:read"]`)
	sales := a.issue(a.path, a.token, `["sales:read"]`)
	invoicesOnly := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)

	a.request(http.MethodGet, "/api/v1/credit-memos", reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, "/api/v1/credit-memos", reader.Plaintext, "", creditMemoBody("CM-API", customer.GetInt("public_id"), false), http.StatusForbidden)
	a.request(http.MethodGet, "/api/v1/credit-memos", invoicesOnly.Plaintext, "", "", http.StatusForbidden)

	created := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", creditMemoBody("CM-API", customer.GetInt("public_id"), false), http.StatusCreated))
	if created.Status != "draft" || created.CreditMemoNo != "CM-API" || created.TotalCents != 25000 || created.JournalEntryID != nil || created.SalesRepID != nil {
		t.Fatalf("draft = %+v", created)
	}
	if created.Memo == nil || *created.Memo != "May" || created.Lines[0].AccountID != 4000 || created.Lines[0].Quantity != "1.0000" {
		t.Fatalf("draft detail = %+v", created)
	}

	shown := readData[creditMemoResource](t, a.request(http.MethodGet, "/api/v1/credit-memos/"+itoa(created.ID), sales.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.CreditMemoDate != "2026-05-01" {
		t.Fatalf("show = %+v", shown)
	}

	row := bankingRecord(t, a, ledger.CollectionCreditMemos, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceCreditMemos, row.Id, "credit memo")
	const message = "This credit memo is being edited by someone else in LineLedger. Try again shortly."
	renamed := `{"contact_id":501,"credit_memo_date":"2026-05-02","memo":"Updated","lines":[{"account_id":4000,"description":"Work","quantity":"2","unit_price_cents":10000}]}`
	assertMachineLocked(t, a, http.MethodPatch, "/api/v1/credit-memos/"+itoa(created.ID), writer.Plaintext, renamed, message, token)
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/credit-memos/"+itoa(created.ID)+"/post", writer.Plaintext, "", message, token)
	assertMachineLocked(t, a, http.MethodDelete, "/api/v1/credit-memos/"+itoa(created.ID), writer.Plaintext, "", message, token)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, token), 204)

	updated := readData[creditMemoResource](t, a.request(http.MethodPatch, "/api/v1/credit-memos/"+itoa(created.ID), writer.Plaintext, "", renamed, http.StatusOK))
	if updated.Status != "draft" || updated.TotalCents != 20000 || updated.Memo == nil || *updated.Memo != "Updated" {
		t.Fatalf("updated = %+v", updated)
	}

	posted := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos/"+itoa(created.ID)+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil || posted.PostedAt == nil {
		t.Fatalf("posted = %+v", posted)
	}
	// Mirrors CreditMemoPoster::repost keeping the journal identity.
	reposted := readData[creditMemoResource](t, a.request(http.MethodPatch, "/api/v1/credit-memos/"+itoa(created.ID), writer.Plaintext, "", renamed, http.StatusOK))
	if reposted.Status != "posted" || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *posted.JournalEntryID {
		t.Fatalf("credit memo repost = %+v", reposted)
	}

	direct := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", creditMemoBody("CM-POST", customer.GetInt("public_id"), true), http.StatusCreated))
	if direct.Status != "posted" || direct.JournalEntryID == nil {
		t.Fatalf("direct post = %+v", direct)
	}
	voided := readData[creditMemoResource](t, a.request(http.MethodDelete, "/api/v1/credit-memos/"+itoa(direct.ID), writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	a.request(http.MethodDelete, "/api/v1/credit-memos/"+itoa(direct.ID), writer.Plaintext, "", "", http.StatusConflict)
	a.request(http.MethodPost, "/api/v1/credit-memos/"+itoa(direct.ID)+"/post", writer.Plaintext, "", "", http.StatusConflict)

	draft := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", creditMemoBody("CM-DRAFT", customer.GetInt("public_id"), false), http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/credit-memos/"+itoa(draft.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, "/api/v1/credit-memos/"+itoa(draft.ID), reader.Plaintext, "", "", http.StatusNotFound)

	listed := a.request(http.MethodGet, "/api/v1/credit-memos?search=CM-API&status=posted&sort=credit_memo_no&direction=asc", reader.Plaintext, "", "", http.StatusOK)
	if !strings.Contains(listed.Body.String(), `"credit_memo_no":"CM-API"`) || strings.Contains(listed.Body.String(), `"credit_memo_no":"CM-POST"`) {
		t.Fatalf("filtered list = %s", listed.Body.String())
	}

	longNo := strings.Repeat("C", 51)
	invalid := a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "",
		`{"post":false,"contact_id":501,"credit_memo_no":"`+longNo+`","credit_memo_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(invalid.Body.String(), "credit_memo_no") {
		t.Fatalf("validation body = %s", invalid.Body.String())
	}

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["credit-memos:read"]`)
	a.request(http.MethodGet, "/api/v1/credit-memos/"+itoa(created.ID), foreign.Plaintext, "", "", http.StatusNotFound)

	if scope, ok := editlock.RequiredWriteScope(editlock.ResourceCreditMemos); !ok || scope != "credit-memos:write" {
		t.Fatalf("credit memo scope = %q ok=%v", scope, ok)
	}
}

func TestCreditMemoV1NegativeQuantities(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["credit-memos:write"]`)
	customer := setupInvoiceBooks(t, a)
	standard := a.bankRecAccount(a.company.Id, 4100, "4100", "Standard", "income", "income", "credit", "")
	gst := a.bankRecAccount(a.company.Id, 2200, "2200", "GST", "liability", "tax_payable", "credit", "")
	fee := a.bankRecAccount(a.company.Id, 4900, "4900", "Card fees", "income", "income", "credit", "")
	sales, err := a.app.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && public_id = 4000", dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	contactID := customer.GetInt("public_id")

	body := `{"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-20","lines":[` +
		`{"description":"Premium service","quantity":"1","unit_price_cents":99500,"account_id":4000},` +
		`{"description":"Standard service","quantity":"-1","unit_price_cents":19500,"account_id":4100},` +
		`{"description":"GST","quantity":"1","unit_price_cents":4000,"account_id":2200},` +
		`{"description":"Card processing fee","quantity":"1","unit_price_cents":2016,"account_id":4900}]}`
	created := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", body, http.StatusCreated))
	if created.Status != "posted" || created.TotalCents != 86016 {
		t.Fatalf("posted negative quantity = %+v", created)
	}
	var standardLine creditMemoLineResource
	for _, line := range created.Lines {
		if line.Description != nil && *line.Description == "Standard service" {
			standardLine = line
		}
	}
	if standardLine.Quantity != "-1.0000" || standardLine.LineSubtotalCents != -19500 {
		t.Fatalf("standard line = %+v", standardLine)
	}
	entry, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": a.company.Id, "id": *created.JournalEntryID,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "line_order", 0, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	assertAPIJournalLeg(t, lines, sales.Id, 99500, 0)
	assertAPIJournalLeg(t, lines, standard.Id, 0, 19500)
	assertAPIJournalLeg(t, lines, gst.Id, 4000, 0)
	assertAPIJournalLeg(t, lines, fee.Id, 2016, 0)
	var debit, credit int64
	for _, line := range lines {
		debit += int64(line.GetInt("debit_cents"))
		credit += int64(line.GetInt("credit_cents"))
	}
	if debit != credit {
		t.Fatalf("unbalanced journal %d/%d", debit, credit)
	}

	before := apiCreditMemoCount(t, a)
	for _, quantity := range []string{`0`, `"0"`, `"0.00"`, `"-0.0"`, `"0.00004"`} {
		payload := `{"post":false,"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-20","lines":[` +
			`{"quantity":"1","unit_price_cents":3000,"account_id":4000},` +
			`{"quantity":` + quantity + `,"unit_price_cents":1000,"account_id":4000}]}`
		res := a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", payload, http.StatusUnprocessableEntity)
		var parsed validationBody
		if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		if len(parsed.Errors["lines.1.quantity"]) == 0 || parsed.Errors["lines"] != nil {
			t.Fatalf("quantity %s errors = %+v body=%s", quantity, parsed.Errors, res.Body)
		}
	}
	for _, spec := range []struct {
		lines string
		post  bool
	}{
		{`[{"quantity":"1","unit_price_cents":1000,"account_id":4000},{"quantity":"-1.5","unit_price_cents":1000,"account_id":4000}]`, true},
		{`[{"quantity":"2","unit_price_cents":1000,"account_id":4000},{"quantity":"-2","unit_price_cents":1000,"account_id":4000}]`, true},
		{`[{"quantity":"-1","unit_price_cents":1000,"account_id":4000}]`, true},
		{`[{"quantity":"1","unit_price_cents":1000,"account_id":4000},{"quantity":"-3","unit_price_cents":1000,"account_id":4000}]`, false},
	} {
		flag := "true"
		if !spec.post {
			flag = "false"
		}
		payload := `{"post":` + flag + `,"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-20","lines":` + spec.lines + `}`
		res := a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", payload, http.StatusUnprocessableEntity)
		var parsed validationBody
		if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		if len(parsed.Errors["lines"]) != 1 || parsed.Errors["lines"][0] != "The credit memo total must be greater than zero." {
			t.Fatalf("net lines errors = %+v", parsed.Errors)
		}
	}
	zeroPrice := `{"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-20","lines":[{"quantity":"1","unit_price_cents":0,"account_id":4000}]}`
	res := a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", zeroPrice, http.StatusUnprocessableEntity)
	if !strings.Contains(res.Body.String(), `"lines"`) {
		t.Fatalf("zero price body = %s", res.Body)
	}
	if apiCreditMemoCount(t, a) != before {
		t.Fatalf("rejected credit memos were saved: %d -> %d", before, apiCreditMemoCount(t, a))
	}

	// A draft update that nets to zero or uses a zero quantity leaves the memo unchanged.
	draft := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", writer.Plaintext, "", creditMemoBody("CM-KEEP", contactID, false), http.StatusCreated))
	netUpdate := `{"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-01","lines":[{"quantity":"1","unit_price_cents":1000,"account_id":4000},{"quantity":"-1","unit_price_cents":1500,"account_id":4000}]}`
	res = a.request(http.MethodPatch, "/api/v1/credit-memos/"+itoa(draft.ID), writer.Plaintext, "", netUpdate, http.StatusUnprocessableEntity)
	if !strings.Contains(res.Body.String(), "The credit memo total must be greater than zero.") {
		t.Fatalf("update net-zero body = %s", res.Body)
	}
	zeroUpdate := `{"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_date":"2026-05-01","lines":[{"quantity":"0.00","unit_price_cents":1000,"account_id":4000}]}`
	res = a.request(http.MethodPatch, "/api/v1/credit-memos/"+itoa(draft.ID), writer.Plaintext, "", zeroUpdate, http.StatusUnprocessableEntity)
	var zeroParsed validationBody
	if err := json.Unmarshal(res.Body.Bytes(), &zeroParsed); err != nil || len(zeroParsed.Errors["lines.0.quantity"]) == 0 {
		t.Fatalf("update zero quantity = %s", res.Body)
	}
	shown := readData[creditMemoResource](t, a.request(http.MethodGet, "/api/v1/credit-memos/"+itoa(draft.ID), writer.Plaintext, "", "", http.StatusOK))
	if shown.TotalCents != 25000 || shown.Lines[0].Quantity != "1.0000" {
		t.Fatalf("draft changed after rejected update: %+v", shown)
	}
}

type validationBody struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

func apiCreditMemoCount(t *testing.T, a *apiTest) int {
	t.Helper()
	recs, err := a.app.FindRecordsByFilter(ledger.CollectionCreditMemos, "company = {:company}", "", 0, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

func assertAPIJournalLeg(t *testing.T, lines []*core.Record, accountID string, debit, credit int) {
	t.Helper()
	for _, line := range lines {
		if line.GetString("account") != accountID {
			continue
		}
		if line.GetInt("debit_cents") != debit || line.GetInt("credit_cents") != credit {
			t.Fatalf("account %s debit=%d credit=%d, want %d/%d", accountID, line.GetInt("debit_cents"), line.GetInt("credit_cents"), debit, credit)
		}
		return
	}
	t.Fatalf("no journal line for account %s", accountID)
}

func creditMemoBody(number string, contactID int, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	return `{"post":` + flag + `,"contact_id":` + itoa(int64(contactID)) + `,"credit_memo_no":"` + number + `","credit_memo_date":"2026-05-01","memo":"May","lines":[{"account_id":4000,"description":"Work","quantity":"1","unit_price_cents":25000}]}`
}
