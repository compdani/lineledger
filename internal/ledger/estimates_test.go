package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// estimateTestEnv is one company with an income account, a customer, and
// optional sales tax codes. Estimates never post, so no system accounts are
// required beyond the tax agency's payable account.
type estimateTestEnv struct {
	*accountEnv
	svc      *ledger.Service
	income   int64
	customer ledger.ContactResult
	gst      ledger.TaxCodeResult
	pst      ledger.TaxCodeResult
}

func newEstimateTestEnv(t *testing.T) *estimateTestEnv {
	t.Helper()
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	income := env.insertAccount(t, env.company, 9840010, "4000", "Sales", "income", "income", "credit", false)
	taxPay := env.insertAccount(t, env.company, 9840020, "2200", "Sales Tax Payable", "liability", "tax_payable", "credit", false)
	agency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "State Revenue", LiabilityAccountID: accountPublicID(taxPay), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "GST", Name: "GST 5%", Rate: "5", IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "PST", Name: "PST 7%", Rate: "7", IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Acme Corp", IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &estimateTestEnv{accountEnv: env, svc: svc, income: accountPublicID(income), customer: customer, gst: gst, pst: pst}
}

func (e *estimateTestEnv) input(lines []ledger.EstimateLineInput) ledger.EstimateInput {
	return ledger.EstimateInput{
		ContactID:    e.customer.ID,
		EstimateDate: "2026-05-01",
		Lines:        lines,
	}
}

func (e *estimateTestEnv) journalCount(t *testing.T) int {
	t.Helper()
	rows, err := e.app.FindRecordsByFilter(
		ledger.CollectionJournalEntries,
		"company = {:company}",
		"", 0, 0,
		dbx.Params{"company": e.company.Id},
	)
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// TestEstimateSaveNumberTotalsAndStatus mirrors tests/Feature/Sales/EstimateTest.php
// "creates an estimate with an auto number and correct totals",
// "rolls tax into the estimate totals", "updates an estimate in place without
// changing its status", and "never posts to the general ledger".
func TestEstimateSaveNumberTotalsAndStatus(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	before := e.journalCount(t)

	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Consulting", Quantity: "2", UnitPriceCents: 5000,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if estimate.EstimateNo != "EST-000001" || estimate.Status != ledger.EstimateStatusPending {
		t.Fatalf("estimate = %+v", estimate)
	}
	if estimate.SubtotalCents != 10000 || estimate.TaxCents != 0 || estimate.TotalCents != 10000 || len(estimate.Lines) != 1 {
		t.Fatalf("totals = %+v", estimate)
	}

	taxed, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Service", Quantity: "1", UnitPriceCents: 10000, TaxCodeID: e.gst.ID,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if taxed.SubtotalCents != 10000 || taxed.TaxCents != 500 || taxed.TotalCents != 10500 {
		t.Fatalf("taxed totals = %+v", taxed)
	}

	accepted, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Status != ledger.EstimateStatusAccepted {
		t.Fatalf("accept = %+v", accepted)
	}
	updated, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ID:           estimate.ID,
		ContactID:    e.customer.ID,
		EstimateNo:   estimate.EstimateNo,
		EstimateDate: "2026-05-02",
		Memo:         "Revised",
		Lines: []ledger.EstimateLineInput{{
			AccountID: e.income, Description: "Revised line", Quantity: "3", UnitPriceCents: 5000,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != estimate.ID || updated.Status != ledger.EstimateStatusAccepted ||
		updated.Memo != "Revised" || updated.TotalCents != 15000 || len(updated.Lines) != 1 {
		t.Fatalf("updated = %+v", updated)
	}
	if got := e.journalCount(t); got != before {
		t.Fatalf("estimate save posted journals: before=%d after=%d", before, got)
	}
}

// TestEstimateLineDiscountAndTruncation mirrors TaxCalculator::line: the line
// gross truncates toward zero and the percentage discount is taken off that
// base before tax.
func TestEstimateLineDiscountAndTruncation(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Fractional", Quantity: "1.005", UnitPriceCents: 100, LineDiscountPct: "10",
	}}))
	if err != nil {
		t.Fatal(err)
	}
	line := estimate.Lines[0]
	// 1.005 * 100 = 100.5 cents; TaxCalculator's intdiv truncates to 100, and
	// the stored subtotal is net of the 10% discount.
	if line.LineSubtotalCents != 90 || line.LineDiscountCents != 10 || line.LineTaxCents != 0 || line.LineTotalCents != 90 {
		t.Fatalf("discounted line = %+v", line)
	}
	if estimate.SubtotalCents != 90 || estimate.TaxCents != 0 || estimate.TotalCents != 90 {
		t.Fatalf("discounted totals = %+v", estimate)
	}

	fixed, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Fixed discount", Quantity: "1", UnitPriceCents: 10000,
		LineDiscountCents: 2500, TaxCodeID: e.gst.ID,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	// 10,000 - 2,500 = 7,500; 5% tax on the discounted subtotal.
	if fixed.SubtotalCents != 7500 || fixed.TaxCents != 375 || fixed.TotalCents != 7875 {
		t.Fatalf("fixed discount totals = %+v", fixed)
	}
	// A discounted quote converts without overstating the customer's document:
	// the stored computed discount and percentage carry onto the invoice line.
	invoice, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, fixed.ID)
	if err != nil {
		t.Fatalf("discounted invoice conversion: %v", err)
	}
	if invoice.SubtotalCents != 7500 || invoice.TaxCents != 375 || invoice.TotalCents != 7875 {
		t.Fatalf("converted invoice totals = %+v", invoice)
	}
	if len(invoice.Lines) != 1 || invoice.Lines[0].LineSubtotalCents != 7500 ||
		invoice.Lines[0].LineDiscountCents != 2500 || invoice.Lines[0].LineDiscountPct != "" {
		t.Fatalf("converted invoice line = %+v", invoice.Lines)
	}

	orderEstimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Fixed discount order", Quantity: "1", UnitPriceCents: 10000,
		LineDiscountCents: 2500, TaxCodeID: e.gst.ID,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	order, err := e.svc.ConvertEstimateToSalesOrder(ctx, e.actor, e.company.Id, orderEstimate.ID)
	if err != nil {
		t.Fatalf("discounted order conversion: %v", err)
	}
	if order.SubtotalCents != 7500 || order.TaxCents != 375 || order.TotalCents != 7875 {
		t.Fatalf("converted sales order totals = %+v", order)
	}
	if len(order.Lines) != 1 || order.Lines[0].LineSubtotal != 7500 {
		t.Fatalf("converted sales order line = %+v", order.Lines)
	}
}

// TestEstimateExpiryAndEditLock mirrors EstimateTest "derives Expired for a
// pending estimate past its expiry date", "does not expire an accepted
// estimate past its date", and "blocks editing a converted estimate".
func TestEstimateExpiryAndEditLock(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	today, err := time.Parse(time.DateOnly, string(ledger.CompanyToday(e.company)))
	if err != nil {
		t.Fatal(err)
	}
	yesterday := today.AddDate(0, 0, -1).Format(time.DateOnly)
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ContactID: e.customer.ID, EstimateDate: "2026-05-01", ExpiresOn: yesterday,
		Lines: []ledger.EstimateLineInput{{AccountID: e.income, Description: "Quote", Quantity: "1", UnitPriceCents: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if estimate.EffectiveStatus != ledger.EstimateStatusExpired || estimate.Status != ledger.EstimateStatusPending {
		t.Fatalf("expired estimate = %+v", estimate)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("expired conversion err = %v, want conflict", err)
	}
	expiredList, err := e.svc.ListEstimates(ctx, e.actor, e.company.Id, ledger.EstimateListFilter{Status: ledger.EstimateStatusExpired})
	if err != nil || len(expiredList) != 1 || expiredList[0].ID != estimate.ID {
		t.Fatalf("expired list = %+v err=%v", expiredList, err)
	}

	accepted, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.EffectiveStatus != ledger.EstimateStatusAccepted {
		t.Fatalf("accepted past expiry = %+v", accepted)
	}

	// A converted estimate refuses a save and a delete.
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ID: estimate.ID, ContactID: e.customer.ID, EstimateDate: "2026-05-02",
		Lines: []ledger.EstimateLineInput{{AccountID: e.income, Description: "Edit", Quantity: "1", UnitPriceCents: 1}},
	})
	if !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("edit converted err = %v, want conflict", err)
	}
	if err := e.svc.DeleteEstimate(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("delete converted err = %v, want conflict", err)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("convert twice err = %v, want conflict", err)
	}
}

// TestEstimateStatusTransitionsAndSoftDelete mirrors the show-page accept and
// reject actions and Laravel's SoftDeletes model.
func TestEstimateStatusTransitionsAndSoftDelete(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Quote", Quantity: "1", UnitPriceCents: 1000,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil || accepted.Status != ledger.EstimateStatusAccepted {
		t.Fatalf("accept = %+v err=%v", accepted, err)
	}
	rejected, err := e.svc.RejectEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil || rejected.Status != ledger.EstimateStatusRejected {
		t.Fatalf("reject = %+v err=%v", rejected, err)
	}
	// Accept and reject are no-ops on terminal or ineligible states, matching
	// the Laravel show actions.
	again, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil || again.Status != ledger.EstimateStatusRejected {
		t.Fatalf("accept rejected = %+v err=%v", again, err)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("convert rejected err = %v, want conflict", err)
	}

	other, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Delete me", Quantity: "1", UnitPriceCents: 500,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteEstimate(ctx, e.actor, e.company.Id, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetEstimate(ctx, e.actor, e.company.Id, other.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("get deleted err = %v, want not found", err)
	}
	items, err := e.svc.ListEstimates(ctx, e.actor, e.company.Id, ledger.EstimateListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == other.ID {
			t.Fatalf("deleted estimate %d still listed", other.ID)
		}
	}
}

// TestEstimateConversionToInvoice mirrors tests/Feature/Sales/EstimateConversionTest.php
// "converts an estimate into a matching draft invoice with no GL entry",
// "carries line detail through to the invoice", "blocks converting an already
// converted estimate", and "converts an accepted estimate".
func TestEstimateConversionToInvoice(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	before := e.journalCount(t)
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ContactID: e.customer.ID, EstimateDate: "2026-05-01",
		Memo: "Quote memo", CustomerMessage: "Thanks!", CustomerPO: "PO-100",
		Lines: []ledger.EstimateLineInput{
			{AccountID: e.income, Description: "Service A", Quantity: "1", UnitPriceCents: 10000, TaxCodeID: e.gst.ID},
			{AccountID: e.income, Description: "Service B", Quantity: "2", UnitPriceCents: 2500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	invoice, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if invoice.Status != "draft" || invoice.JournalEntryID != 0 {
		t.Fatalf("invoice = %+v", invoice)
	}
	if len(invoice.Lines) != 2 || invoice.SubtotalCents != estimate.SubtotalCents ||
		invoice.TaxCents != estimate.TaxCents || invoice.TotalCents != estimate.TotalCents {
		t.Fatalf("invoice totals = %+v estimate = %+v", invoice, estimate)
	}
	if invoice.CustomerPO != "PO-100" || invoice.ContactID != e.customer.ID {
		t.Fatalf("invoice header = %+v", invoice)
	}
	for i, line := range estimate.Lines {
		got := invoice.Lines[i]
		if got.AccountID != line.AccountID || got.UnitPriceCents != line.UnitPriceCents ||
			got.TaxCodeID != line.TaxCodeID || got.Quantity != line.Quantity {
			t.Fatalf("invoice line %d = %+v, estimate line = %+v", i, got, line)
		}
	}
	if got := e.journalCount(t); got != before {
		t.Fatalf("conversion posted journals: before=%d after=%d", before, got)
	}
	reloaded, err := e.svc.GetEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != ledger.EstimateStatusConverted || reloaded.ConvertedInvoiceID != invoice.ID ||
		reloaded.ConvertedSalesOrderID != 0 {
		t.Fatalf("converted estimate = %+v", reloaded)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("convert twice err = %v, want conflict", err)
	}

	accepted, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Accepted", Quantity: "1", UnitPriceCents: 5000,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, accepted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, accepted.ID); err != nil {
		t.Fatalf("convert accepted: %v", err)
	}
}

// TestEstimateConversionCarriesBothTaxes mirrors EstimateConversionTest
// "carries both taxes when converting a dual-tax estimate to an invoice".
func TestEstimateConversionCarriesBothTaxes(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Dual-taxed service", Quantity: "1", UnitPriceCents: 10000,
		TaxCodeID: e.gst.ID, SecondaryTaxCodeID: e.pst.ID,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if estimate.TaxCents != 1200 {
		t.Fatalf("dual tax = %+v", estimate)
	}
	invoice, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	line := invoice.Lines[0]
	if line.TaxCodeID != e.gst.ID || line.SecondaryTaxCodeID != e.pst.ID ||
		invoice.TaxCents != 1200 || invoice.TotalCents != 11200 {
		t.Fatalf("dual-tax invoice line = %+v invoice = %+v", line, invoice)
	}
}

// TestEstimateConversionToSalesOrder mirrors
// tests/Feature/Sales/ConvertEstimateToSalesOrderTest.php "converts an estimate
// into a matching open sales order with no GL entry", "carries line detail
// through to the sales order", "blocks converting an already converted
// estimate", and "carries both taxes when converting a dual-tax estimate".
func TestEstimateConversionToSalesOrder(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	before := e.journalCount(t)
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ContactID: e.customer.ID, EstimateDate: "2026-05-01", Memo: "Quote memo", CustomerMessage: "Thanks!",
		Lines: []ledger.EstimateLineInput{
			{AccountID: e.income, Description: "Service A", Quantity: "4", UnitPriceCents: 10000, TaxCodeID: e.gst.ID},
			{AccountID: e.income, Description: "Service B", Quantity: "2", UnitPriceCents: 2500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	order, err := e.svc.ConvertEstimateToSalesOrder(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != "open" || len(order.Lines) != 2 ||
		order.SubtotalCents != estimate.SubtotalCents || order.TaxCents != estimate.TaxCents ||
		order.TotalCents != estimate.TotalCents {
		t.Fatalf("order = %+v estimate = %+v", order, estimate)
	}
	for i, line := range estimate.Lines {
		got := order.Lines[i]
		if got.AccountID != line.AccountID || got.UnitPriceCents != line.UnitPriceCents || got.Quantity != line.Quantity {
			t.Fatalf("order line %d = %+v estimate line = %+v", i, got, line)
		}
	}
	if got := e.journalCount(t); got != before {
		t.Fatalf("conversion posted journals: before=%d after=%d", before, got)
	}
	reloaded, err := e.svc.GetEstimate(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != ledger.EstimateStatusConverted || reloaded.ConvertedSalesOrderID != order.ID ||
		reloaded.ConvertedInvoiceID != 0 {
		t.Fatalf("converted estimate = %+v", reloaded)
	}
	if _, err := e.svc.ConvertEstimateToSalesOrder(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("convert twice err = %v, want conflict", err)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("convert to invoice after order err = %v, want conflict", err)
	}

	dual, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Dual-taxed service", Quantity: "1", UnitPriceCents: 10000,
		TaxCodeID: e.gst.ID, SecondaryTaxCodeID: e.pst.ID,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	dualOrder, err := e.svc.ConvertEstimateToSalesOrder(ctx, e.actor, e.company.Id, dual.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dualOrder.TaxCents != dual.TaxCents || dualOrder.TotalCents != dual.TotalCents {
		t.Fatalf("dual-tax order = %+v estimate = %+v", dualOrder, dual)
	}
}

// TestEstimateListSearchAndStatus mirrors the index screen's status filter and
// search over the estimate number and customer name.
func TestEstimateListSearchAndStatus(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	first, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "One", Quantity: "1", UnitPriceCents: 1000,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Two", Quantity: "1", UnitPriceCents: 2000,
	}})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AcceptEstimate(ctx, e.actor, e.company.Id, first.ID); err != nil {
		t.Fatal(err)
	}

	byNumber, err := e.svc.ListEstimates(ctx, e.actor, e.company.Id, ledger.EstimateListFilter{Search: first.EstimateNo})
	if err != nil || len(byNumber) != 1 || byNumber[0].ID != first.ID {
		t.Fatalf("search by number = %+v err=%v", byNumber, err)
	}
	byCustomer, err := e.svc.ListEstimates(ctx, e.actor, e.company.Id, ledger.EstimateListFilter{Search: "acme"})
	if err != nil || len(byCustomer) != 2 {
		t.Fatalf("search by customer = %+v err=%v", byCustomer, err)
	}
	accepted, err := e.svc.ListEstimates(ctx, e.actor, e.company.Id, ledger.EstimateListFilter{Status: ledger.EstimateStatusAccepted})
	if err != nil || len(accepted) != 1 || accepted[0].ID != first.ID {
		t.Fatalf("status filter = %+v err=%v", accepted, err)
	}
}

// TestEstimateConversionKeepsTermsAndRejectsZeroQuantity documents two
// deliberate boundaries of the shared invoice/sales-order save paths: terms
// carry, but a zero-quantity estimate line cannot be converted because the
// invoice service refuses a non-positive total.
func TestEstimateConversionKeepsTermsAndRejectsZeroQuantity(t *testing.T) {
	e := newEstimateTestEnv(t)
	ctx := context.Background()
	term := core.NewRecord(e.collection("payment_terms"))
	term.Set("public_id", int64(880001))
	term.Set("company", e.company.Id)
	term.Set("name", "Net 30")
	term.Set("days", 30)
	term.Set("is_active", true)
	e.save(term, "payment term")
	termID := int64(term.GetFloat("public_id"))
	estimate, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, ledger.EstimateInput{
		ContactID: e.customer.ID, EstimateDate: "2026-05-01", TermsID: termID,
		Lines: []ledger.EstimateLineInput{{AccountID: e.income, Description: "Net 30", Quantity: "1", UnitPriceCents: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	invoice, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, estimate.ID)
	if err != nil {
		t.Fatal(err)
	}
	invRec, err := e.app.FindFirstRecordByFilter(
		ledger.CollectionInvoices, "public_id = {:id}", dbx.Params{"id": invoice.ID},
	)
	if err != nil {
		t.Fatal(err)
	}
	if invRec.GetString("terms") != term.Id {
		t.Fatalf("invoice terms = %q, want %q", invRec.GetString("terms"), term.Id)
	}

	zero, err := e.svc.SaveEstimate(ctx, e.actor, e.company.Id, e.input([]ledger.EstimateLineInput{{
		AccountID: e.income, Description: "Zero quantity", Quantity: "0", UnitPriceCents: 0,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if zero.TotalCents != 0 {
		t.Fatalf("zero estimate = %+v", zero)
	}
	if _, err := e.svc.ConvertEstimateToInvoice(ctx, e.actor, e.company.Id, zero.ID); !errors.Is(err, ledger.ErrInvoiceTotal) {
		t.Fatalf("zero-quantity conversion err = %v, want invoice total refusal", err)
	}
}
