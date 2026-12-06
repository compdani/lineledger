package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

// TestPeriodOverrideJournalSaveChanges covers Laravel's journal "save changes"
// action, a PATCH of a posted entry rather than a POST/PUT. It is the one form
// whose save path is not a POST or PUT and must still be able to override.
func TestPeriodOverrideJournalSaveChanges(t *testing.T) {
	p := newPagesEnv(t)
	headers := map[string]string{"Idempotency-Key": "journal-save-draft"}
	_, data, _ := p.doHeaders(t, http.MethodPost, p.base+"/journal-entries", `{
		"date":"2026-05-14","memo":"Before","lines":[
			{"account_id":7003,"debit_cents":100},{"account_id":7008,"credit_cents":100}]}`,
		p.ownerTok, headers, http.StatusCreated)
	draft := decodeJSON[struct {
		EntryID  int64 `json:"entry_id"`
		Revision int64 `json:"revision"`
	}](t, data)
	headers["Idempotency-Key"] = "journal-save-post"
	_, data, _ = p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/journal-entries/%d/actions/post", p.base, draft.EntryID),
		fmt.Sprintf(`{"revision":%d}`, draft.Revision), p.ownerTok, headers, http.StatusOK)
	posted := decodeJSON[struct {
		Revision int64 `json:"revision"`
	}](t, data)

	p.company.Set("lock_date", "2026-06-30")
	p.company.Set("lock_mode", "warn")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}

	update := fmt.Sprintf(`{"revision":%d,"date":"2026-05-14","memo":"After","lines":[
		{"account_id":7003,"debit_cents":100},{"account_id":7008,"credit_cents":100}]}`, posted.Revision)
	path := fmt.Sprintf("%s/journal-entries/%d", p.base, draft.EntryID)
	headers["Idempotency-Key"] = "journal-save-update"
	p.doHeaders(t, http.MethodPatch, path, update, p.ownerTok, headers, http.StatusLocked)

	_, data = p.do(t, http.MethodPost, p.base+"/period-override", `{"password":""}`, p.ownerTok, http.StatusOK)
	headers["X-Period-Override"] = decodeJSON[map[string]string](t, data)["token"]
	p.doHeaders(t, http.MethodPatch, path, update, p.ownerTok, headers, http.StatusOK)

	rows, err := p.app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = 'period.lock_overridden'", "", 0, 0,
		dbx.Params{"company": p.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("override audits = %d, want 1", len(rows))
	}
	payload := rows[0].GetString("payload")
	if !strings.Contains(payload, `"form":"`+path+`"`) || !strings.Contains(payload, `"action":"PATCH"`) ||
		!strings.Contains(payload, `"dates":["2026-05-14"]`) {
		t.Fatalf("audit payload = %s", payload)
	}
}

// TestPeriodOverrideSaveActions covers the forms whose Laravel save button
// also posts: saving a payment, deposit or cheque into the closed period asks
// for the same override as its separate post action.
func TestPeriodOverrideSaveActions(t *testing.T) {
	p := newPagesEnv(t)
	sourceBill := p.createBill(t, p.vendorA.GetInt64("public_id"), "OVERRIDE-SAVE-SOURCE", "2026-04-01", 5000, true)
	p.company.Set("lock_date", "2026-06-30")
	p.company.Set("lock_mode", "warn")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}

	type saveCase struct {
		name, path, body string
		status           int
	}
	cases := []saveCase{
		{name: "bill-payments", path: "/bill-payments", status: http.StatusOK, body: fmt.Sprintf(`{
			"contact_id":%d,"payment_type":"vendor","payment_date":"2026-05-05","paid_from_account_id":7001,
			"amount_cents":100,"post":true,"applications":[{"bill_id":%d,"amount_cents":100}]}`,
			p.vendorA.GetInt64("public_id"), sourceBill.ID)},
		{name: "deposits", path: "/deposits", status: http.StatusCreated, body: `{
			"bank_account_id":7001,"deposit_date":"2026-05-06","post":true,
			"lines":[{"account_id":7008,"description":"Cash sale","amount_cents":100}]}`},
		{name: "cheques", path: "/cheques", status: http.StatusCreated, body: `{
			"bank_account_id":7001,"cheque_no":"OVERRIDE-SAVE-CHQ","cheque_date":"2026-05-07","payee_name":"Paper Co",
			"post":true,"lines":[{"account_id":7003,"description":"Supplies","amount_cents":100}]}`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			p.doHeaders(t, http.MethodPost, p.base+tc.path, tc.body, p.ownerTok, nil, http.StatusLocked)
			_, data := p.do(t, http.MethodPost, p.base+"/period-override", `{"password":""}`, p.ownerTok, http.StatusOK)
			p.doHeaders(t, http.MethodPost, p.base+tc.path, tc.body, p.ownerTok,
				map[string]string{"X-Period-Override": decodeJSON[map[string]string](t, data)["token"]}, tc.status)
		})
	}
	rows, err := p.app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = 'period.lock_overridden'", "", 0, 0,
		dbx.Params{"company": p.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(cases) {
		t.Fatalf("save override audits = %d, want %d", len(rows), len(cases))
	}
}

// TestPeriodOverrideSavesAndPostsEveryLaravelForm proves each of the thirteen
// forms Laravel's HandlesPeriodLockOverride wraps: the posting is refused while
// the books are closed, the same request is accepted with the one-use override,
// and the crossed date is written to the audit trail with the form's path. Void
// and refund actions are deliberately not in the pattern and stay refused.
func TestPeriodOverrideSavesAndPostsEveryLaravelForm(t *testing.T) {
	p := newPagesEnv(t)
	audits := func() int64 {
		t.Helper()
		n, err := p.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": p.company.Id, "action": "period.lock_overridden"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	type created struct{ id int64 }
	create := func(path, body string, headers map[string]string) created {
		t.Helper()
		_, data, _ := p.doHeaders(t, http.MethodPost, p.base+path, body, p.ownerTok, headers, http.StatusCreated)
		return created{id: decodeJSON[struct {
			ID int64 `json:"id"`
		}](t, data).ID}
	}

	// The bill payment needs a posted bill to apply against. It is posted while
	// the books are open, before the lock is set.
	sourceBill := p.createBill(t, p.vendorA.GetInt64("public_id"), "OVERRIDE-SOURCE", "2026-04-01", 10000, true)
	voidBill := p.createBill(t, p.vendorA.GetInt64("public_id"), "OVERRIDE-VOID", "2026-05-20", 500, true)

	type form struct {
		name, date, path, body string
		headers                map[string]string
	}
	forms := []form{
		{name: "bills", date: "2026-05-01"},
		{name: "invoices", date: "2026-05-02"},
		{name: "credit-memos", date: "2026-05-03"},
		{name: "customer-receipts", date: "2026-05-04"},
		{name: "bill-payments", date: "2026-05-05"},
		{name: "deposits", date: "2026-05-06"},
		{name: "cheques", date: "2026-05-07"},
		{name: "expenses", date: "2026-05-08"},
		{name: "journal-entries", date: "2026-05-09"},
		{name: "reimbursements", date: "2026-05-10"},
		{name: "sales-receipts", date: "2026-05-11"},
		{name: "transfers", date: "2026-05-12"},
		{name: "vendor-credits", date: "2026-05-13"},
	}
	for i := range forms {
		f := &forms[i]
		switch f.name {
		case "bills":
			f.path = fmt.Sprintf("/bills/%d/actions/post", p.createBill(t, p.vendorA.GetInt64("public_id"), "OVERRIDE-BILL", f.date, 1000, false).ID)
		case "invoices":
			f.path = fmt.Sprintf("/invoices/%d/actions/post", create("/invoices", fmt.Sprintf(`{
				"contact_id":%d,"invoice_no":"OVERRIDE-INV","invoice_date":%q,"due_date":%q,
				"lines":[{"account_id":7008,"quantity":"1","unit_price_cents":1000}]}`,
				p.customer.GetInt64("public_id"), f.date, f.date), nil).id)
		case "credit-memos":
			f.path = fmt.Sprintf("/credit-memos/%d/actions/post", create("/credit-memos", fmt.Sprintf(`{
				"contact_id":%d,"credit_memo_no":"OVERRIDE-CM","credit_memo_date":%q,
				"lines":[{"account_id":7008,"quantity":"1","unit_price_cents":1000}]}`,
				p.customer.GetInt64("public_id"), f.date), nil).id)
		case "customer-receipts":
			f.path = fmt.Sprintf("/customer-receipts/%d/actions/post", create("/customer-receipts", fmt.Sprintf(`{
				"contact_id":%d,"receipt_date":%q,"deposit_to_account_id":7001,"amount_cents":100}`,
				p.customer.GetInt64("public_id"), f.date), nil).id)
		case "bill-payments":
			f.path = fmt.Sprintf("/bill-payments/%d/actions/post", create("/bill-payments", fmt.Sprintf(`{
				"contact_id":%d,"payment_type":"vendor","payment_date":%q,"paid_from_account_id":7001,
				"amount_cents":100,"applications":[{"bill_id":%d,"amount_cents":100}]}`,
				p.vendorA.GetInt64("public_id"), f.date, sourceBill.ID), nil).id)
		case "deposits":
			f.path = fmt.Sprintf("/deposits/%d/actions/post", create("/deposits", fmt.Sprintf(`{
				"bank_account_id":7001,"deposit_date":%q,
				"lines":[{"account_id":7008,"description":"Cash sale","amount_cents":100}]}`, f.date), nil).id)
		case "cheques":
			f.path = fmt.Sprintf("/cheques/%d/actions/post", create("/cheques", fmt.Sprintf(`{
				"bank_account_id":7001,"cheque_no":"OVERRIDE-CHQ","cheque_date":%q,"payee_name":"Paper Co",
				"lines":[{"account_id":7003,"description":"Supplies","amount_cents":100}]}`, f.date), nil).id)
		case "expenses":
			f.path = fmt.Sprintf("/expenses/%d/actions/post", create("/expenses", fmt.Sprintf(`{
				"payment_account_id":7001,"expense_date":%q,"payee_name":"Paper Co",
				"lines":[{"account_id":7003,"description":"Supplies","amount_cents":100}]}`, f.date), nil).id)
			f.body = "{}"
		case "journal-entries":
			f.headers = map[string]string{"Idempotency-Key": "override-journal-draft"}
			_, data, _ := p.doHeaders(t, http.MethodPost, p.base+"/journal-entries", fmt.Sprintf(`{
				"date":%q,"memo":"Override","lines":[
					{"account_id":7003,"debit_cents":100},{"account_id":7008,"credit_cents":100}]}`, f.date), p.ownerTok, f.headers, http.StatusCreated)
			draft := decodeJSON[struct {
				EntryID int64 `json:"entry_id"`
			}](t, data)
			f.path = fmt.Sprintf("/journal-entries/%d/actions/post", draft.EntryID)
			f.body = `{"revision":1}`
			f.headers = map[string]string{"Idempotency-Key": "override-journal-post"}
		case "reimbursements":
			f.path = fmt.Sprintf("/reimbursements/%d/actions/post", create("/reimbursements", fmt.Sprintf(`{
				"contact_id":%d,"bill_no":"OVERRIDE-REIM","bill_date":%q,"due_date":%q,
				"lines":[{"account_id":7003,"quantity":"1","unit_price_cents":100}]}`,
				p.employee.GetInt64("public_id"), f.date, f.date), nil).id)
		case "sales-receipts":
			f.path = fmt.Sprintf("/sales-receipts/%d/actions/post", create("/sales-receipts", fmt.Sprintf(`{
				"receipt_date":%q,"deposit_to_account_id":7001,
				"lines":[{"account_id":7008,"quantity":"1","unit_price_cents":100}]}`, f.date), nil).id)
		case "transfers":
			f.path = fmt.Sprintf("/transfers/%d/actions/post", create("/transfers", fmt.Sprintf(`{
				"transfer_no":"OVERRIDE-TR","transfer_date":%q,"from_account_id":7001,"to_account_id":7010,
				"from_amount_cents":100,"to_amount_cents":100}`, f.date), nil).id)
		case "vendor-credits":
			f.path = fmt.Sprintf("/vendor-credits/%d/actions/post", create("/vendor-credits", fmt.Sprintf(`{
				"contact_id":%d,"vendor_credit_no":"OVERRIDE-VC","vendor_credit_date":%q,
				"lines":[{"account_id":7003,"quantity":"1","unit_price_cents":100}]}`,
				p.vendorA.GetInt64("public_id"), f.date), nil).id)
		}
	}

	if got := audits(); got != 0 {
		t.Fatalf("override audits before locking = %d", got)
	}
	p.company.Set("lock_date", "2026-06-30")
	p.company.Set("lock_mode", "warn")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}

	for _, f := range forms {
		f := f
		t.Run(f.name, func(t *testing.T) {
			_, _, header := p.doHeaders(t, http.MethodPost, p.base+f.path, f.body, p.ownerTok, f.headers, http.StatusLocked)
			if header.Get("X-Period-Locked") != "warn" {
				t.Fatalf("locked header = %q", header.Get("X-Period-Locked"))
			}
			_, data := p.do(t, http.MethodPost, p.base+"/period-override", `{"password":""}`, p.ownerTok, http.StatusOK)
			with := map[string]string{"X-Period-Override": decodeJSON[map[string]string](t, data)["token"]}
			for key, value := range f.headers {
				with[key] = value
			}
			p.doHeaders(t, http.MethodPost, p.base+f.path, f.body, p.ownerTok, with, http.StatusOK)
			rows, err := p.app.FindRecordsByFilter("ll_audit_rows",
				"company = {:company} && action = 'period.lock_overridden'",
				"", 0, 0, dbx.Params{"company": p.company.Id})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, audit := range rows {
				payload := audit.GetString("payload")
				if strings.Contains(payload, `"form":"`+p.base+f.path+`"`) &&
					strings.Contains(payload, `"dates":["`+f.date+`"]`) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no audit row for %s on %s: %v", f.path, f.date, rows)
			}
		})
	}
	if got := audits(); got != int64(len(forms)) {
		t.Fatalf("override audits = %d, want %d", got, len(forms))
	}

	// The pattern is only for saving and posting: a void stays locked.
	p.company.Set("lock_date", "9999-12-31")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/void", p.base, voidBill.ID), "", p.ownerTok, nil, http.StatusLocked)
}
