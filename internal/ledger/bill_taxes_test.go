package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestForeignBillLineTaxesStayAttributedToTheirAgency(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	actor, company, svc := f.env.actor, f.company.Id, f.svc
	makeAgency := func(name string) ledger.TaxAgencyResult {
		t.Helper()
		agency, err := svc.SaveTaxAgency(ctx, actor, company, ledger.TaxAgencyInput{
			Name: name, LiabilityAccountID: f.taxPayable.GetInt64("public_id"), IsActive: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return agency
	}
	a, b := makeAgency("Agency A"), makeAgency("Agency B")
	makeCode := func(agency ledger.TaxAgencyResult, name, rate string, recoverable bool) int64 {
		t.Helper()
		code, err := svc.SaveTaxCode(ctx, actor, company, ledger.TaxCodeInput{
			TaxAgencyID: agency.ID, Code: name, Name: name, Rate: rate, IsRecoverable: recoverable, IsActive: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return code.ID
	}
	codeA := makeCode(a, "A5", "5", true)
	codeB := makeCode(b, "B8", "8", true)
	nonrecoverable := makeCode(b, "B7", "7", false)
	input := ledger.BillInput{
		ContactID: f.vendorUSD.GetInt64("public_id"), BillDate: "2026-05-10", CurrencyCode: "USD", FXRate: "1.4",
		Lines: []ledger.DocumentLineInput{
			{AccountID: 7106, Quantity: "1", UnitPriceCents: 10000, TaxCodeID: codeA, SecondaryTaxCodeID: codeB},
			{AccountID: 7106, Quantity: "1", UnitPriceCents: 10000, TaxCodeID: nonrecoverable},
		},
	}
	bill, err := svc.SaveBill(ctx, actor, company, input)
	if err != nil || bill.TaxCents != 2000 || bill.TotalCents != 22000 ||
		bill.Lines[0].TaxCodeID != codeA || bill.Lines[0].SecondaryTaxCodeID != codeB {
		t.Fatalf("draft bill = %+v, err=%v", bill, err)
	}
	bill, err = svc.PostBill(ctx, actor, company, bill.ID)
	if err != nil || bill.TotalCents != 22000 || bill.HomeTotalCents == nil || *bill.HomeTotalCents != 30800 {
		t.Fatalf("posted bill = %+v, err=%v", bill, err)
	}
	if got := f.postedAccountNet(f.expense1.Id, false); got != 28980 {
		t.Fatalf("expense including nonrecoverable tax = %d, want 28980", got)
	}
	if got := f.postedAccountNet(f.taxPayable.Id, false); got != 1820 {
		t.Fatalf("recoverable tax journal = %d, want 1820", got)
	}
	prepare := func(agencyID, want int64) ledger.TaxReturnResult {
		t.Helper()
		result, err := svc.PrepareTaxReturn(ctx, actor, company, ledger.TaxReturnInput{
			TaxAgencyID: agencyID, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31",
		})
		if err != nil || result.InputTaxCents != want {
			t.Fatalf("prepared return = %+v, want %d, err=%v", result, want, err)
		}
		return result
	}
	r := prepare(a.ID, 700)
	prepare(b.ID, 1120)
	if _, err := svc.FileTaxReturn(ctx, actor, company, r.ID, f.bankCAD.GetInt64("public_id")); err != nil {
		t.Fatal(err)
	}
	input.ID = bill.ID
	input.Lines[0].TaxCodeID = 0
	if _, err := svc.SaveBill(ctx, actor, company, input); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("removed tax code in filed period, err=%v", err)
	}
	if _, err := svc.VoidBill(ctx, actor, company, bill.ID); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("void bill in filed tax period, err=%v", err)
	}
	if _, err := svc.VoidTaxReturn(ctx, actor, company, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidBill(ctx, actor, company, bill.ID); err != nil {
		t.Fatal(err)
	}
	// The reversal is dated on the company's current date (Laravel's
	// JournalPoster::void), so May keeps the original input tax.
	prepare(a.ID, 700)
	prepare(b.ID, 1120)
	f.assertIntegrityAndAudit()
}
