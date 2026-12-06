package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestRepresentativeLedgerMatchesGoldenOracle(t *testing.T) {
	goldenPath := filepath.Join("..", "..", "migration", "oracles", "golden", "representative-ledger.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden snapshot: %v", err)
	}

	var golden struct {
		Evidence struct {
			Accounts []struct {
				Code               string `json:"code"`
				Name               string `json:"name"`
				Type               string `json:"type"`
				Subtype            string `json:"subtype"`
				NormalBalance      string `json:"normal_balance"`
				IsSystem           bool   `json:"is_system"`
				StoredBalanceCents int64  `json:"stored_balance_cents"`
			} `json:"accounts"`
			Contacts []struct {
				DisplayName string `json:"display_name"`
				IsCustomer  bool   `json:"is_customer"`
				IsVendor    bool   `json:"is_vendor"`
				IsEmployee  bool   `json:"is_employee"`
			} `json:"contacts"`
			Documents struct {
				Invoices []struct {
					Contact     string `json:"contact"`
					InvoiceNo   string `json:"invoice_no"`
					InvoiceDate string `json:"invoice_date"`
					DueDate     string `json:"due_date"`
					Lines       []struct {
						AccountCode    string `json:"account_code"`
						Description    string `json:"description"`
						Quantity       string `json:"quantity"`
						UnitPriceCents int64  `json:"unit_price_cents"`
						LineTaxCents   int64  `json:"line_tax_cents"`
					} `json:"lines"`
				} `json:"invoices"`
				CustomerReceipts []struct {
					Contact          string `json:"contact"`
					ReceiptNo        string `json:"receipt_no"`
					ReceiptDate      string `json:"receipt_date"`
					DepositToAccount string `json:"deposit_to_account"`
					AmountCents      int64  `json:"amount_cents"`
				} `json:"customer_receipts"`
				Bills []struct {
					Contact  string `json:"contact"`
					BillNo   string `json:"bill_no"`
					BillDate string `json:"bill_date"`
					DueDate  string `json:"due_date"`
					Lines    []struct {
						AccountCode    string `json:"account_code"`
						Description    string `json:"description"`
						Quantity       string `json:"quantity"`
						UnitPriceCents int64  `json:"unit_price_cents"`
						LineTaxCents   int64  `json:"line_tax_cents"`
					} `json:"lines"`
				} `json:"bills"`
				BillPayments []struct {
					Contact         string `json:"contact"`
					PaymentNo       string `json:"payment_no"`
					PaymentDate     string `json:"payment_date"`
					PaidFromAccount string `json:"paid_from_account"`
					AmountCents     int64  `json:"amount_cents"`
				} `json:"bill_payments"`
			} `json:"documents"`
			Applications struct {
				ReceiptApplications []struct {
					ReceiptNo   string `json:"receipt_no"`
					InvoiceNo   string `json:"invoice_no"`
					AmountCents int64  `json:"amount_cents"`
				} `json:"receipt_applications"`
				BillPaymentApplications []struct {
					PaymentNo   string `json:"payment_no"`
					BillNo      string `json:"bill_no"`
					AmountCents int64  `json:"amount_cents"`
				} `json:"bill_payment_applications"`
			} `json:"applications"`
			Journal struct {
				Entries []struct {
					EntryNo    string  `json:"entry_no"`
					EntryDate  string  `json:"entry_date"`
					Memo       string  `json:"memo"`
					SourceType *string `json:"source_type"`
					Lines      []struct {
						AccountCode string `json:"account_code"`
						DebitCents  int64  `json:"debit_cents"`
						CreditCents int64  `json:"credit_cents"`
						Memo        string `json:"memo"`
					} `json:"lines"`
				} `json:"entries"`
			} `json:"journal"`
			TrialBalance map[string]struct {
				AsOf string `json:"as_of"`
				Rows []struct {
					AccountCode  string `json:"account_code"`
					BalanceCents int64  `json:"balance_cents"`
				} `json:"rows"`
			} `json:"trial_balance"`
			Aging struct {
				AsOf       string `json:"as_of"`
				Receivable struct {
					Rows []struct {
						Name         string `json:"name"`
						CurrentCents int64  `json:"current_cents"`
						B1_30Cents   int64  `json:"b1_30_cents"`
						B31_60Cents  int64  `json:"b31_60_cents"`
						B61_90Cents  int64  `json:"b61_90_cents"`
						B90PlusCents int64  `json:"b90_plus_cents"`
						TotalCents   int64  `json:"total_cents"`
					} `json:"rows"`
					Totals struct {
						Total int64 `json:"total"`
					} `json:"totals"`
				} `json:"receivable"`
				Payable struct {
					Rows []struct {
						Name         string `json:"name"`
						CurrentCents int64  `json:"current_cents"`
						B1_30Cents   int64  `json:"b1_30_cents"`
						B31_60Cents  int64  `json:"b31_60_cents"`
						B61_90Cents  int64  `json:"b61_90_cents"`
						B90PlusCents int64  `json:"b90_plus_cents"`
						TotalCents   int64  `json:"total_cents"`
					} `json:"rows"`
					Totals struct {
						Total int64 `json:"total"`
					} `json:"totals"`
				} `json:"payable"`
			} `json:"aging"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("unmarshal representative-ledger.json: %v", err)
	}

	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// 1. Seed accounts from the golden chart.
	accPubIDByCode := make(map[string]int64, len(golden.Evidence.Accounts))
	for i, a := range golden.Evidence.Accounts {
		pubID := int64(9400 + i)
		env.insertAccount(t, env.company, pubID, a.Code, a.Name, a.Type, a.Subtype, a.NormalBalance, a.IsSystem)
		accPubIDByCode[a.Code] = pubID
	}

	// 2. Create contacts via SaveContact.
	contactIDByName := make(map[string]int64, len(golden.Evidence.Contacts))
	for _, c := range golden.Evidence.Contacts {
		saved, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
			DisplayName: c.DisplayName,
			IsCustomer:  c.IsCustomer,
			IsVendor:    c.IsVendor,
			IsEmployee:  c.IsEmployee,
			Active:      true,
		})
		if err != nil {
			t.Fatalf("save contact %s: %v", c.DisplayName, err)
		}
		contactIDByName[c.DisplayName] = saved.ID
	}

	// 3. Post manual journal entries (source_type == nil).
	for i, je := range golden.Evidence.Journal.Entries {
		if je.SourceType != nil && *je.SourceType != "" {
			continue
		}
		lines := make([]ledger.LineInput, 0, len(je.Lines))
		for _, ln := range je.Lines {
			lines = append(lines, ledger.LineInput{
				AccountID:   accPubIDByCode[ln.AccountCode],
				DebitCents:  ledger.Cents(ln.DebitCents),
				CreditCents: ledger.Cents(ln.CreditCents),
				Memo:        ln.Memo,
			})
		}
		draft, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
			Action:         ledger.ActionCreateDraft,
			IdempotencyKey: fmt.Sprintf("rep-je-create-%d", i),
			Date:           je.EntryDate,
			Memo:           je.Memo,
			Lines:          lines,
		})
		if err != nil {
			t.Fatalf("create manual je %s: %v", je.EntryNo, err)
		}
		if _, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
			Action:          ledger.ActionPost,
			EntryID:         draft.EntryID,
			Revision:        draft.Revision,
			IdempotencyKey:  fmt.Sprintf("rep-je-post-%d", i),
			ConfirmWarnings: true,
		}); err != nil {
			t.Fatalf("post manual je %s: %v", je.EntryNo, err)
		}
	}

	// 4. Save + Post all 12 invoices.
	invIDByNo := make(map[string]int64, len(golden.Evidence.Documents.Invoices))
	for _, inv := range golden.Evidence.Documents.Invoices {
		lines := make([]ledger.DocumentLineInput, 0, len(inv.Lines))
		for _, ln := range inv.Lines {
			lines = append(lines, ledger.DocumentLineInput{
				AccountID:      accPubIDByCode[ln.AccountCode],
				Description:    ln.Description,
				Quantity:       ln.Quantity,
				UnitPriceCents: ledger.Cents(ln.UnitPriceCents),
				LineTaxCents:   ledger.Cents(ln.LineTaxCents),
			})
		}
		saved, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
			ContactID:   contactIDByName[inv.Contact],
			InvoiceNo:   inv.InvoiceNo,
			InvoiceDate: inv.InvoiceDate,
			DueDate:     inv.DueDate,
			Lines:       lines,
		})
		if err != nil {
			t.Fatalf("save invoice %s: %v", inv.InvoiceNo, err)
		}
		posted, err := svc.PostInvoice(ctx, env.actor, env.company.Id, saved.ID)
		if err != nil {
			t.Fatalf("post invoice %s: %v", inv.InvoiceNo, err)
		}
		invIDByNo[inv.InvoiceNo] = posted.ID
	}

	// 5. Save + Post all 6 customer receipts with exact golden applications.
	receiptAppsByNo := make(map[string][]ledger.ReceiptApplicationInput)
	for _, ra := range golden.Evidence.Applications.ReceiptApplications {
		receiptAppsByNo[ra.ReceiptNo] = append(receiptAppsByNo[ra.ReceiptNo], ledger.ReceiptApplicationInput{
			InvoiceID:   invIDByNo[ra.InvoiceNo],
			AmountCents: ledger.Cents(ra.AmountCents),
		})
	}
	for _, cr := range golden.Evidence.Documents.CustomerReceipts {
		saved, err := svc.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
			ContactID:          contactIDByName[cr.Contact],
			ReceiptNo:          cr.ReceiptNo,
			ReceiptDate:        cr.ReceiptDate,
			DepositToAccountID: accPubIDByCode[cr.DepositToAccount],
			AmountCents:        ledger.Cents(cr.AmountCents),
			Applications:       receiptAppsByNo[cr.ReceiptNo],
		})
		if err != nil {
			t.Fatalf("save receipt %s: %v", cr.ReceiptNo, err)
		}
		if _, err := svc.PostCustomerReceipt(ctx, env.actor, env.company.Id, saved.ID); err != nil {
			t.Fatalf("post receipt %s: %v", cr.ReceiptNo, err)
		}
	}

	// 6. Save + Post all 6 bills.
	billIDByNo := make(map[string]int64, len(golden.Evidence.Documents.Bills))
	for _, b := range golden.Evidence.Documents.Bills {
		lines := make([]ledger.DocumentLineInput, 0, len(b.Lines))
		for _, ln := range b.Lines {
			lines = append(lines, ledger.DocumentLineInput{
				AccountID:      accPubIDByCode[ln.AccountCode],
				Description:    ln.Description,
				Quantity:       ln.Quantity,
				UnitPriceCents: ledger.Cents(ln.UnitPriceCents),
				LineTaxCents:   ledger.Cents(ln.LineTaxCents),
			})
		}
		saved, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
			ContactID: contactIDByName[b.Contact],
			BillNo:    b.BillNo,
			BillDate:  b.BillDate,
			DueDate:   b.DueDate,
			Lines:     lines,
		})
		if err != nil {
			t.Fatalf("save bill %s: %v", b.BillNo, err)
		}
		posted, err := svc.PostBill(ctx, env.actor, env.company.Id, saved.ID)
		if err != nil {
			t.Fatalf("post bill %s: %v", b.BillNo, err)
		}
		billIDByNo[b.BillNo] = posted.ID
	}

	// 7. Save + Post all 3 bill payments with exact golden applications.
	billAppsByNo := make(map[string][]ledger.BillPaymentApplicationInput)
	for _, bpa := range golden.Evidence.Applications.BillPaymentApplications {
		billAppsByNo[bpa.PaymentNo] = append(billAppsByNo[bpa.PaymentNo], ledger.BillPaymentApplicationInput{
			BillID:      billIDByNo[bpa.BillNo],
			AmountCents: ledger.Cents(bpa.AmountCents),
		})
	}
	for _, bp := range golden.Evidence.Documents.BillPayments {
		saved, err := svc.SaveBillPayment(ctx, env.actor, env.company.Id, ledger.BillPaymentInput{
			ContactID:         contactIDByName[bp.Contact],
			PaymentNo:         bp.PaymentNo,
			PaymentDate:       bp.PaymentDate,
			PaidFromAccountID: accPubIDByCode[bp.PaidFromAccount],
			AmountCents:       ledger.Cents(bp.AmountCents),
			Applications:      billAppsByNo[bp.PaymentNo],
		})
		if err != nil {
			t.Fatalf("save bill payment %s: %v", bp.PaymentNo, err)
		}
		if _, err := svc.PostBillPayment(ctx, env.actor, env.company.Id, saved.ID); err != nil {
			t.Fatalf("post bill payment %s: %v", bp.PaymentNo, err)
		}
	}

	// 8. Verify every non-zero account balance matches representative-ledger.json to the cent.
	for _, want := range golden.Evidence.Accounts {
		if want.StoredBalanceCents == 0 {
			continue
		}
		acc := accountByCode(t, env.app, env.company.Id, want.Code)
		if got := int64(acc.GetFloat("balance_cents")); got != want.StoredBalanceCents {
			t.Fatalf("account %s balance_cents = %d, want %d", want.Code, got, want.StoredBalanceCents)
		}
	}

	// 9. Verify all 3 multi-year fiscal trial balances (2023-12-31, 2024-12-31, 2025-12-31) to the cent.
	for asOf, wantTB := range golden.Evidence.TrialBalance {
		gotTB, err := svc.FiscalTrialBalance(ctx, env.actor, env.company.Id, asOf)
		if err != nil {
			t.Fatalf("fiscal trial balance %s: %v", asOf, err)
		}
		if gotTB.TotalDebitCents != gotTB.TotalCreditCents {
			t.Fatalf("trial balance %s unbalanced: debit=%d credit=%d", asOf, gotTB.TotalDebitCents, gotTB.TotalCreditCents)
		}
		gotByCode := make(map[string]int64, len(gotTB.Accounts))
		for _, r := range gotTB.Accounts {
			if r.DebitCents > 0 {
				gotByCode[r.Code] = int64(r.DebitCents)
			} else {
				gotByCode[r.Code] = int64(r.CreditCents)
			}
		}
		if len(gotByCode) != len(wantTB.Rows) {
			t.Fatalf("trial balance %s row count = %d, want %d", asOf, len(gotByCode), len(wantTB.Rows))
		}
		for _, wantRow := range wantTB.Rows {
			if got := gotByCode[wantRow.AccountCode]; got != wantRow.BalanceCents {
				t.Fatalf("trial balance %s account %s = %d, want %d", asOf, wantRow.AccountCode, got, wantRow.BalanceCents)
			}
		}
	}

	// 10. Verify AR & AP aging as of 2025-12-31 matches representative-ledger.json to the cent.
	arAging, err := svc.AgingReport(ctx, env.actor, env.company.Id, golden.Evidence.Aging.AsOf, ledger.AgingReceivable)
	if err != nil {
		t.Fatalf("AR aging: %v", err)
	}
	if int64(arAging.Totals.Total) != golden.Evidence.Aging.Receivable.Totals.Total || len(arAging.Rows) != len(golden.Evidence.Aging.Receivable.Rows) {
		t.Fatalf("AR aging = %+v, want total=%d rows=%d", arAging, golden.Evidence.Aging.Receivable.Totals.Total, len(golden.Evidence.Aging.Receivable.Rows))
	}
	for i, want := range golden.Evidence.Aging.Receivable.Rows {
		got := arAging.Rows[i]
		if got.Name != want.Name || int64(got.B90PlusCents) != want.B90PlusCents || int64(got.TotalCents) != want.TotalCents {
			t.Fatalf("AR aging row %d = %+v, want %+v", i, got, want)
		}
	}

	apAging, err := svc.AgingReport(ctx, env.actor, env.company.Id, golden.Evidence.Aging.AsOf, ledger.AgingPayable)
	if err != nil {
		t.Fatalf("AP aging: %v", err)
	}
	if int64(apAging.Totals.Total) != golden.Evidence.Aging.Payable.Totals.Total || len(apAging.Rows) != len(golden.Evidence.Aging.Payable.Rows) {
		t.Fatalf("AP aging = %+v, want total=%d rows=%d", apAging, golden.Evidence.Aging.Payable.Totals.Total, len(golden.Evidence.Aging.Payable.Rows))
	}
	for i, want := range golden.Evidence.Aging.Payable.Rows {
		got := apAging.Rows[i]
		if got.Name != want.Name || int64(got.B90PlusCents) != want.B90PlusCents || int64(got.TotalCents) != want.TotalCents {
			t.Fatalf("AP aging row %d = %+v, want %+v", i, got, want)
		}
	}

	// 11. Verify full ledger integrity (31 entries) and audit chain.
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 31 {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}

func TestSalesARAndPurchasingAPVoidGuardsAndCreditMemos(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.insertAccount(t, env.company, 9501, "1000", "Chequing", "asset", "bank", "debit", false)
	env.insertAccount(t, env.company, 9502, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 9503, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	env.insertAccount(t, env.company, 9504, "2200", "GST/HST Payable", "liability", "tax_payable", "credit", true)
	env.insertAccount(t, env.company, 9505, "4000", "Sales", "income", "income", "credit", false)
	env.insertAccount(t, env.company, 9506, "6000", "Supplies", "expense", "expense", "debit", false)

	cust, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Acme Corp", IsCustomer: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	vend, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Office Depot", IsVendor: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}

	// Invoice with tax -> post -> partial receipt -> void invoice blocked -> void receipt -> void invoice succeeds!
	inv, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-01-10", DueDate: "2026-02-09",
		Lines: []ledger.DocumentLineInput{{AccountID: 9505, Description: "Consulting", Quantity: "2.0000", UnitPriceCents: 10000, LineTaxCents: 1000}},
	})
	if err != nil || inv.TotalCents != 21000 {
		t.Fatalf("save invoice = %+v, err=%v", inv, err)
	}
	inv, err = svc.PostInvoice(ctx, env.actor, env.company.Id, inv.ID)
	if err != nil || inv.Status != "posted" {
		t.Fatalf("post invoice = %+v, err=%v", inv, err)
	}

	rec, err := svc.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
		ContactID: cust.ID, ReceiptDate: "2026-01-15", DepositToAccountID: 9501, AmountCents: 10000,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: inv.ID, AmountCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err = svc.PostCustomerReceipt(ctx, env.actor, env.company.Id, rec.ID)
	if err != nil || rec.Status != "posted" {
		t.Fatalf("post receipt = %+v, err=%v", rec, err)
	}

	// Voiding a partially paid invoice must fail with ErrDocumentConflict.
	if _, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, inv.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("expected ErrDocumentConflict voiding paid invoice, got %v", err)
	}

	// Voiding the receipt restores the invoice to posted/0 paid, then voiding the invoice succeeds.
	if _, err := svc.VoidCustomerReceipt(ctx, env.actor, env.company.Id, rec.ID); err != nil {
		t.Fatalf("void receipt: %v", err)
	}
	if _, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, inv.ID); err != nil {
		t.Fatalf("void invoice after receipt void: %v", err)
	}

	// Credit memo create -> post -> void.
	cm, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoDate: "2026-01-20",
		Lines: []ledger.DocumentLineInput{{AccountID: 9505, Description: "Return", Quantity: "1", UnitPriceCents: 5000, LineTaxCents: 250}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostCreditMemo(ctx, env.actor, env.company.Id, cm.ID); err != nil {
		t.Fatalf("post credit memo: %v", err)
	}
	if _, err := svc.VoidCreditMemo(ctx, env.actor, env.company.Id, cm.ID); err != nil {
		t.Fatalf("void credit memo: %v", err)
	}

	// Bill -> post -> payment -> void bill blocked -> void payment -> void bill succeeds.
	bill, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: vend.ID, BillDate: "2026-01-12", DueDate: "2026-02-11",
		Lines: []ledger.DocumentLineInput{{AccountID: 9506, Description: "Paper", Quantity: "1", UnitPriceCents: 8000, LineTaxCents: 400}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bill, err = svc.PostBill(ctx, env.actor, env.company.Id, bill.ID)
	if err != nil {
		t.Fatal(err)
	}
	pay, err := svc.SaveBillPayment(ctx, env.actor, env.company.Id, ledger.BillPaymentInput{
		ContactID: vend.ID, PaymentDate: "2026-01-25", PaidFromAccountID: 9501, AmountCents: 8400,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 8400}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBillPayment(ctx, env.actor, env.company.Id, pay.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidBill(ctx, env.actor, env.company.Id, bill.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("expected ErrDocumentConflict voiding paid bill, got %v", err)
	}
	if _, err := svc.VoidBillPayment(ctx, env.actor, env.company.Id, pay.ID); err != nil {
		t.Fatalf("void bill payment: %v", err)
	}
	if _, err := svc.VoidBill(ctx, env.actor, env.company.Id, bill.ID); err != nil {
		t.Fatalf("void bill after payment void: %v", err)
	}

	// Every account nets back to 0 after voiding every document!
	for _, code := range []string{"1000", "1100", "2000", "2200", "4000", "6000"} {
		if got := int64(accountByCode(t, env.app, env.company.Id, code).GetFloat("balance_cents")); got != 0 {
			t.Fatalf("account %s balance = %d, want 0 after voiding all docs", code, got)
		}
	}
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}
