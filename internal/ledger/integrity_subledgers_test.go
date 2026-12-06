package ledger_test

import (
	"context"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestIntegrityFindsCrossContactApplicationAndBrokenWorkLease(t *testing.T) {
	f := newBillFXTestFixture(t, false)
	ctx := context.Background()
	actor, company, svc := f.env.actor, f.company.Id, f.svc
	customer := f.createContact("Customer", false, false, "CAD")
	other := f.createContact("Another customer", false, false, "CAD")
	for _, contact := range []struct {
		id   string
		name string
	}{{customer.Id, "customer"}, {other.Id, "other customer"}} {
		record, err := f.env.app.FindRecordById(ledger.CollectionContacts, contact.id)
		if err != nil {
			t.Fatal(err)
		}
		record.Set("is_customer", true)
		f.env.save(record, contact.name)
	}
	invoice, err := svc.SaveInvoice(ctx, actor, company, ledger.InvoiceInput{
		ContactID: customer.GetInt64("public_id"), InvoiceDate: "2026-05-01",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 300}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostInvoice(ctx, actor, company, invoice.ID); err != nil {
		t.Fatal(err)
	}
	receipt, err := svc.SaveCustomerReceipt(ctx, actor, company, ledger.CustomerReceiptInput{
		ContactID: customer.GetInt64("public_id"), ReceiptDate: "2026-05-02",
		DepositToAccountID: f.bankCAD.GetInt64("public_id"), AmountCents: 200,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: invoice.ID, AmountCents: 200}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostCustomerReceipt(ctx, actor, company, receipt.ID); err != nil {
		t.Fatal(err)
	}
	work, err := jobs.Enqueue(f.env.app, jobs.Job, jobs.Intent{CompanyID: company, Kind: "test", DedupeKey: "corrupt-test"})
	if err != nil {
		t.Fatal(err)
	}
	f.assertIntegrityAndAudit()
	if _, err := f.env.app.DB().NewQuery("UPDATE customer_receipts SET contact = {:contact} WHERE company = {:company} AND public_id = {:id}").
		Bind(dbx.Params{"contact": other.Id, "company": company, "id": receipt.ID}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.env.app.DB().NewQuery("UPDATE ll_jobs SET status = 'running' WHERE id = {:id}").
		Bind(dbx.Params{"id": work.ID}).Execute(); err != nil {
		t.Fatal(err)
	}

	report, err := ledger.CheckIntegrity(ctx, f.env.app, company)
	if err != nil || report.OK {
		t.Fatalf("integrity = %+v, err=%v", report, err)
	}
	for _, want := range []ledger.IssueCode{ledger.IssueApplicationInvalid, ledger.IssueWorkLeaseInvalid} {
		if !slices.ContainsFunc(report.Issues, func(issue ledger.IntegrityIssue) bool { return issue.Code == want }) {
			t.Fatalf("integrity missing %s: %+v", want, report.Issues)
		}
	}
}
