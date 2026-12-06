package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
)

// TestInvoicePaymentRequestsMilestones covers the deposit/installment schedule
// over the single AR balance: saving, validation, derived status and
// cross-company refusal.
func TestInvoicePaymentRequestsMilestones(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base

	discountBody := fmt.Sprintf(`{"contact_id":7104,"invoice_no":"INV-MILESTONE","invoice_date":"2026-06-01","due_date":"2026-06-30","document_discount_pct":"10","lines":[{"account_id":7008,"description":"Design","quantity":"1","unit_price_cents":10000,"line_tax_cents":0}]}`)
	status, data := env.do(t, http.MethodPost, base+"/invoices", discountBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create invoice = %d %s", status, data)
	}
	var created struct {
		ID                    int64  `json:"id"`
		SubtotalCents         int64  `json:"subtotal_cents"`
		TaxCents              int64  `json:"tax_cents"`
		TotalCents            int64  `json:"total_cents"`
		DocumentDiscountCents int64  `json:"document_discount_cents"`
		DocumentDiscountPct   string `json:"document_discount_pct"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	if created.SubtotalCents != 10000 || created.TaxCents != 0 || created.DocumentDiscountCents != 1000 ||
		created.TotalCents != 9000 || created.DocumentDiscountPct != "10" {
		t.Fatalf("discounted invoice = %+v", created)
	}

	if status, _ := env.do(t, http.MethodPost, base+"/invoices",
		`{"contact_id":7104,"invoice_date":"2026-06-01","due_date":"2026-06-30","document_discount_pct":"101","lines":[{"account_id":7008,"description":"x","quantity":"1","unit_price_cents":100,"line_tax_cents":0}]}`,
		env.ownerTok, http.StatusBadRequest); status != http.StatusBadRequest {
		t.Fatalf("over-100 discount = %d", status)
	}

	schedulePath := fmt.Sprintf("%s/invoices/%d/payment-schedule", base, created.ID)
	body := `[{"label":"Deposit","type":"percent","percent":"50","due_date":"2026-06-15"},{"label":"Balance","type":"fixed","amount_cents":4500}]`
	status, data = env.do(t, http.MethodPut, schedulePath, body, env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("save schedule = %d %s", status, data)
	}
	var schedule struct {
		Requests []struct {
			Label       string `json:"label"`
			Status      string `json:"status"`
			AmountCents int64  `json:"amount_cents"`
		} `json:"requests"`
		NextDueAmountCents *int64 `json:"next_due_amount_cents"`
	}
	if err := json.Unmarshal(data, &schedule); err != nil {
		t.Fatal(err)
	}
	if len(schedule.Requests) != 2 || schedule.Requests[0].AmountCents != 4500 || schedule.Requests[1].AmountCents != 4500 ||
		schedule.Requests[0].Status != "requested" || schedule.NextDueAmountCents == nil || *schedule.NextDueAmountCents != 4500 {
		t.Fatalf("schedule = %+v", schedule)
	}

	// Rounding remainder folds into the last percentage milestone.
	status, data = env.do(t, http.MethodPut, schedulePath,
		`[{"label":"Half","type":"percent","percent":"50"},{"label":"Half","type":"percent","percent":"50"}]`, env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("rounding schedule = %d %s", status, data)
	}
	if err := json.Unmarshal(data, &schedule); err != nil {
		t.Fatal(err)
	}
	if schedule.Requests[0].AmountCents+schedule.Requests[1].AmountCents != 9000 || schedule.Requests[0].AmountCents != 4500 {
		t.Fatalf("rounding schedule = %+v", schedule)
	}

	for name, body := range map[string]string{
		"over 100 percent": `[{"label":"A","type":"percent","percent":"101"}]`,
		"negative amount":  `[{"label":"A","type":"fixed","amount_cents":-1}]`,
		"over total":       `[{"label":"A","type":"fixed","amount_cents":9001}]`,
		"bad type":         `[{"label":"A","type":"rate","amount_cents":1}]`,
		"bad due date":     `[{"label":"A","type":"fixed","amount_cents":1,"due_date":"soon"}]`,
	} {
		if status, _ := env.do(t, http.MethodPut, schedulePath, body, env.ownerTok, http.StatusBadRequest); status != http.StatusBadRequest {
			t.Fatalf("%s = %d", name, status)
		}
	}

	status, data = env.do(t, http.MethodPut, schedulePath,
		`[{"label":"A","type":"percent","percent":"101"}]`, env.ownerTok, http.StatusBadRequest)
	if status != http.StatusBadRequest || !strings.Contains(string(data), "between 0 and 100") {
		t.Fatalf("percentage range refusal = %d %s", status, data)
	}

	// Post the invoice, then a posted receipt covering the first milestone
	// derives Paid and advances the next outstanding amount.
	if status, data = env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", base, created.ID), "", env.ownerTok, http.StatusOK); status != http.StatusOK {
		t.Fatalf("post invoice = %d %s", status, data)
	}
	receiptBody := fmt.Sprintf(`{"contact_id":7104,"receipt_no":"RCPT-MILESTONE","receipt_date":"2026-06-10","deposit_to_account_id":7001,"amount_cents":4500,"applications":[{"invoice_id":%d,"amount_cents":4500}]}`, created.ID)
	status, data = env.do(t, http.MethodPost, base+"/customer-receipts", receiptBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create receipt = %d %s", status, data)
	}
	var receipt struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	if status, data = env.do(t, http.MethodPost, fmt.Sprintf("%s/customer-receipts/%d/actions/post", base, receipt.ID), "", env.ownerTok, http.StatusOK); status != http.StatusOK {
		t.Fatalf("post receipt = %d %s", status, data)
	}

	status, data = env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, created.ID), "", env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("read invoice = %d %s", status, data)
	}
	var detail struct {
		PaymentSchedule struct {
			Requests []struct {
				Status string `json:"status"`
			} `json:"requests"`
			NextDueAmountCents *int64 `json:"next_due_amount_cents"`
		} `json:"payment_schedule"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.PaymentSchedule.Requests) != 2 || detail.PaymentSchedule.Requests[0].Status != "paid" ||
		detail.PaymentSchedule.Requests[1].Status != "requested" ||
		detail.PaymentSchedule.NextDueAmountCents == nil || *detail.PaymentSchedule.NextDueAmountCents != 4500 {
		t.Fatalf("paid schedule = %+v", detail.PaymentSchedule)
	}

	// Another company's invoice id is uniformly not found.
	otherCompany := env.saveRecord("companies", map[string]any{
		"name": "Other Milestones", "slug": "other-milestones", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	otherContact := env.saveRecord("contacts", map[string]any{
		"company": otherCompany.Id, "public_id": 9002, "display_name": "Other Customer",
		"is_customer": true, "is_active": true,
	})
	otherInvoice := env.saveRecord("invoices", map[string]any{
		"company": otherCompany.Id, "contact": otherContact.Id, "invoice_no": "OTHER-1",
		"invoice_date": "2026-06-01", "due_date": "2026-06-30",
		"status": "draft", "public_id": 9001, "total_cents": 1000,
	})
	env.do(t, http.MethodPut, fmt.Sprintf("%s/invoices/%d/payment-schedule", base, otherInvoice.GetInt64("public_id")),
		`[{"label":"x","type":"fixed","amount_cents":1}]`, env.ownerTok, http.StatusNotFound)
	env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, otherInvoice.GetInt64("public_id")), "", env.ownerTok, http.StatusNotFound)

	// A custom member without the customers section cannot read or write.
	_, limitedToken := env.createStaffMember(env.company, "Limited Milestones", "limited-milestones@example.test", auth.RoleCustom, []string{string(auth.SectionAccounting)})
	env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, created.ID), "", limitedToken, http.StatusForbidden)

	// The platform customer kill switch refuses the whole section.
	env.saveRecord("site_settings", map[string]any{"key": "disabled_sections", "value": []string{"customers"}, "enabled": true})
	env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, created.ID), "", env.ownerTok, http.StatusNotFound)
}

// TestAutoApplyCustomerCreditsOnInvoicePost proves the opt-in company rule
// consumes the oldest unapplied receipt and leaves the remainder as credit.
func TestAutoApplyCustomerCreditsOnInvoicePost(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base
	env.company.Set("auto_apply_customer_credits", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	receiptBody := `{"contact_id":7104,"receipt_no":"RCPT-CREDIT","receipt_date":"2026-05-01","deposit_to_account_id":7001,"amount_cents":10000}`
	status, data := env.do(t, http.MethodPost, base+"/customer-receipts", receiptBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create receipt = %d %s", status, data)
	}
	var receipt struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	if status, data = env.do(t, http.MethodPost, fmt.Sprintf("%s/customer-receipts/%d/actions/post", base, receipt.ID), "", env.ownerTok, http.StatusOK); status != http.StatusOK {
		t.Fatalf("post receipt = %d %s", status, data)
	}

	invoiceBody := `{"contact_id":7104,"invoice_no":"INV-CREDIT","invoice_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":9000,"line_tax_cents":0}]}`
	status, data = env.do(t, http.MethodPost, base+"/invoices", invoiceBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create invoice = %d %s", status, data)
	}
	var invoice struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &invoice); err != nil {
		t.Fatal(err)
	}
	if status, data = env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", base, invoice.ID), "", env.ownerTok, http.StatusOK); status != http.StatusOK {
		t.Fatalf("post invoice = %d %s", status, data)
	}
	if !strings.Contains(string(data), `"amount_paid_cents":9000`) || !strings.Contains(string(data), `"status":"paid"`) {
		t.Fatalf("post response did not reflect auto-applied credit: %s", data)
	}
	status, data = env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, invoice.ID), "", env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("read invoice = %d %s", status, data)
	}
	var detail struct {
		Status          string `json:"status"`
		AmountPaidCents int64  `json:"amount_paid_cents"`
		BalanceCents    int64  `json:"balance_cents"`
		Payments        []struct {
			AmountCents int64 `json:"amount_cents"`
		} `json:"payments"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Status != "paid" || detail.AmountPaidCents != 9000 || detail.BalanceCents != 0 ||
		len(detail.Payments) != 1 || detail.Payments[0].AmountCents != 9000 {
		t.Fatalf("auto-applied invoice = %+v", detail)
	}
	var unapplied int64
	if err := env.app.DB().NewQuery(`SELECT amount_cents - (SELECT COALESCE(SUM(amount_cents),0) FROM receipt_applications WHERE customer_receipt = customer_receipts.id) FROM customer_receipts WHERE company = {:company} AND public_id = {:id}`).
		Bind(dbx.Params{"company": env.company.Id, "id": receipt.ID}).Row(&unapplied); err != nil {
		t.Fatal(err)
	}
	if unapplied != 1000 {
		t.Fatalf("unapplied credit = %d, want 1000", unapplied)
	}

	// The switch off leaves the receipt unapplied.
	env.company.Set("auto_apply_customer_credits", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	invoiceBody = `{"contact_id":7104,"invoice_no":"INV-CREDIT-OFF","invoice_date":"2026-07-01","due_date":"2026-07-31","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":500,"line_tax_cents":0}]}`
	status, data = env.do(t, http.MethodPost, base+"/invoices", invoiceBody, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create off invoice = %d %s", status, data)
	}
	if err := json.Unmarshal(data, &invoice); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", base, invoice.ID), "", env.ownerTok, http.StatusOK)
	status, data = env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d", base, invoice.ID), "", env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("read off invoice = %d %s", status, data)
	}
	detail = struct {
		Status          string `json:"status"`
		AmountPaidCents int64  `json:"amount_paid_cents"`
		BalanceCents    int64  `json:"balance_cents"`
		Payments        []struct {
			AmountCents int64 `json:"amount_cents"`
		} `json:"payments"`
	}{}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.AmountPaidCents != 0 || detail.BalanceCents != 500 || len(detail.Payments) != 0 {
		t.Fatalf("switch-off invoice = %+v", detail)
	}
}

// TestInvoiceDocumentDiscountPostsToSalesDiscounts proves the discount leg.
func TestInvoiceDocumentDiscountPostsToSalesDiscounts(t *testing.T) {
	env := newPagesEnv(t)
	base := env.base
	body := `{"contact_id":7104,"invoice_no":"INV-DISCOUNT","invoice_date":"2026-06-01","due_date":"2026-06-30","document_discount_pct":"5","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":20000,"line_tax_cents":0}]}`
	status, data := env.do(t, http.MethodPost, base+"/invoices", body, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, data)
	}
	var invoice struct {
		ID             int64 `json:"id"`
		JournalEntryID int64 `json:"journal_entry_id"`
	}
	if err := json.Unmarshal(data, &invoice); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", base, invoice.ID), "", env.ownerTok, http.StatusOK)

	var discountDebit int64
	if err := env.app.DB().NewQuery(`
		SELECT COALESCE(SUM(line.debit_cents), 0) FROM journal_lines line
		JOIN accounts account ON account.id = line.account
		JOIN journal_entries entry ON entry.id = line.journal_entry
		JOIN invoices invoice ON invoice.journal_entry = entry.id
		WHERE entry.company = {:company} AND account.company = {:company}
		  AND account.name = 'Sales Discounts' AND invoice.public_id = {:source}
	`).Bind(dbx.Params{"company": env.company.Id, "source": invoice.ID}).Row(&discountDebit); err != nil {
		t.Fatal(err)
	}
	if discountDebit != 1000 {
		t.Fatalf("sales discount debit = %d, want 1000", discountDebit)
	}
}
