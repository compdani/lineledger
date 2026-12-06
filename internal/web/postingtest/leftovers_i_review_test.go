package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

func (p *pagesEnv) createAndRun(t *testing.T, path, body string, actions ...string) int64 {
	t.Helper()
	_, data := p.do(t, http.MethodPost, p.base+path, body, p.ownerTok, http.StatusCreated)
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.ID == 0 {
		t.Fatalf("create %s = %s (%v)", path, data, err)
	}
	for _, action := range actions {
		p.do(t, http.MethodPost, fmt.Sprintf("%s%s/%d/actions/%s", p.base, path, out.ID, action), "", p.ownerTok, http.StatusOK)
	}
	return out.ID
}

// TestAutoApplySkipsCreditsThatAreNotAvailable checks which receipts Laravel's
// autoApplyCustomerCredits uses: the invoice customer's own, dated by the
// invoice date, oldest first, less what was refunded.
func TestAutoApplySkipsCreditsThatAreNotAvailable(t *testing.T) {
	env := newPagesEnv(t)
	env.company.Set("auto_apply_customer_credits", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	other := env.saveRecord("contacts", map[string]any{
		"company": env.company.Id, "public_id": 9401, "display_name": "Other customer", "is_customer": true, "is_active": true,
	})
	receipt := func(id int, contact, date, status string, cents int, extra map[string]any) string {
		row := map[string]any{"company": env.company.Id, "public_id": id, "contact": contact,
			"receipt_no": fmt.Sprintf("R-%d", id), "receipt_date": date, "status": status,
			"amount_cents": cents, "deposit_to_account": env.bankAccount.Id}
		for k, v := range extra {
			row[k] = v
		}
		return env.saveRecord("customer_receipts", row).Id
	}
	mine := env.customer.Id
	receipt(9410, other.Id, "2026-01-01", "posted", 5000, nil)
	receipt(9411, mine, "2026-06-02", "posted", 5000, nil)
	receipt(9412, mine, "2026-01-02", "draft", 5000, nil)
	newer := receipt(9413, mine, "2026-03-01", "posted", 5000, nil)
	older := receipt(9414, mine, "2026-02-01", "posted", 1000, nil)
	receipt(9415, mine, "2026-02-02", "posted", -400, map[string]any{"refunded_receipt": older})

	applications := func(number string) map[string]int64 {
		id := env.createAndRun(t, "/invoices", fmt.Sprintf(`{"contact_id":7104,"invoice_no":%q,"invoice_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":4000,"line_tax_cents":0}]}`, number), "post")
		var rows []struct {
			Receipt string `db:"customer_receipt"`
			Cents   int64  `db:"amount_cents"`
		}
		if err := env.app.DB().NewQuery(`SELECT a.customer_receipt, a.amount_cents FROM receipt_applications a JOIN invoices i ON i.id = a.invoice WHERE i.public_id = {:id} AND i.company = {:company}`).
			Bind(dbx.Params{"id": id, "company": env.company.Id}).All(&rows); err != nil {
			t.Fatal(err)
		}
		got := map[string]int64{}
		for _, row := range rows {
			got[row.Receipt] = row.Cents
		}
		return got
	}
	// 600 is left of the older receipt after its refund, then 3400 of the newer.
	if got := applications("INV-SKIP-1"); len(got) != 2 || got[older] != 600 || got[newer] != 3400 {
		t.Fatalf("first invoice applications = %v", got)
	}
	// Only 1600 is left; the receipt dated after the invoice isn't used.
	if got := applications("INV-SKIP-2"); len(got) != 1 || got[newer] != 1600 {
		t.Fatalf("second invoice applications = %v", got)
	}
}

// TestEveryDocumentVoidIsStamped checks voided_at and voided_by_user on the
// documents TestDocumentVoidStamps leaves out.
func TestEveryDocumentVoidIsStamped(t *testing.T) {
	env := newPagesEnv(t)
	for _, doc := range []struct{ path, collection, body string }{
		{"/credit-memos", "credit_memos", `{"contact_id":7104,"credit_memo_no":"CM-V","credit_memo_date":"2026-06-01","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":1000,"line_tax_cents":0}]}`},
		{"/customer-receipts", "customer_receipts", `{"contact_id":7104,"receipt_no":"R-V","receipt_date":"2026-06-01","deposit_to_account_id":7001,"amount_cents":1000}`},
		{"/transfers", "transfers", `{"transfer_date":"2026-06-01","from_account_id":7001,"to_account_id":7010,"from_amount_cents":1000,"to_amount_cents":1000}`},
		{"/deposits", "deposits", `{"deposit_date":"2026-06-01","bank_account_id":7001,"lines":[{"account_id":7008,"amount_cents":1000,"description":"Cash"}]}`},
		{"/cheques", "cheques", `{"cheque_no":"9001","cheque_date":"2026-06-01","bank_account_id":7001,"payee_name":"Pat","lines":[{"account_id":7003,"amount_cents":1000,"description":"Paper"}]}`},
	} {
		id := env.createAndRun(t, doc.path, doc.body, "post", "void")
		rec, err := env.app.FindFirstRecordByFilter(doc.collection, "company = {:company} && public_id = {:id}",
			dbx.Params{"company": env.company.Id, "id": id})
		if err != nil {
			t.Fatal(err)
		}
		if rec.GetDateTime("voided_at").IsZero() || rec.GetString("voided_by_user") != env.owner.Id {
			t.Errorf("%s void stamp = %q/%q", doc.collection, rec.GetString("voided_at"), rec.GetString("voided_by_user"))
		}
	}
}
