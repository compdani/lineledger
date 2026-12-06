package ledger

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	_ "github.com/compdani/lineledger/migrations"
)

func TestTaxForRatePercentAndSplitInclusiveTaxRates(t *testing.T) {
	t.Run("exact single-rounding avoids double rounding error", func(t *testing.T) {
		// 10 cents at 4.99% = 0.499 cents -> rounds to 0 (double-rounding would give 1).
		got, err := TaxForRatePercent(10, "4.99")
		if err != nil {
			t.Fatalf("TaxForRatePercent(10, 4.99): %v", err)
		}
		if got != 0 {
			t.Fatalf("TaxForRatePercent(10, 4.99) = %d, want 0", got)
		}

		// QST 9.975% on 10000 cents = 997.5 -> half-away-from-zero = 998.
		qst, err := TaxForRatePercent(10000, "9.975")
		if err != nil {
			t.Fatalf("TaxForRatePercent(10000, 9.975): %v", err)
		}
		if qst != 998 {
			t.Fatalf("TaxForRatePercent(10000, 9.975) = %d, want 998", qst)
		}

		// Signed negative amount preserves symmetric half-away-from-zero rounding.
		neg, err := TaxForRatePercent(-10000, "9.975")
		if err != nil {
			t.Fatalf("TaxForRatePercent(-10000, 9.975): %v", err)
		}
		if neg != -998 {
			t.Fatalf("TaxForRatePercent(-10000, 9.975) = %d, want -998", neg)
		}

		if _, err := TaxForRatePercent(1000, "-5"); !errors.Is(err, ErrInvalidDecimal) {
			t.Fatalf("negative rate err = %v, want ErrInvalidDecimal", err)
		}
	})

	cases := []struct {
		name          string
		gross         Cents
		primary       string
		secondary     string
		wantNet       Cents
		wantTax       Cents
		wantSecondary Cents
	}{
		{
			name:          "GST 5% exact",
			gross:         10500,
			primary:       "5",
			wantNet:       10000,
			wantTax:       500,
			wantSecondary: 0,
		},
		{
			name:          "Quebec GST 5% + QST 9.975% exact",
			gross:         11498,
			primary:       "5",
			secondary:     "9.975",
			wantNet:       10000,
			wantTax:       500,
			wantSecondary: 998,
		},
		{
			name:          "Mixed GST 5% + PST 7% exact",
			gross:         11200,
			primary:       "5",
			secondary:     "7",
			wantNet:       10000,
			wantTax:       500,
			wantSecondary: 700,
		},
		{
			name:          "HST 13% odd-cent $1.00 gross preserves net+tax==gross",
			gross:         100,
			primary:       "13",
			wantNet:       89,
			wantTax:       11,
			wantSecondary: 0,
		},
		{
			name:          "Single cent gross with 5% GST",
			gross:         1,
			primary:       "5",
			wantNet:       1,
			wantTax:       0,
			wantSecondary: 0,
		},
		{
			name:          "Zero-rated tax code",
			gross:         4250,
			primary:       "0",
			wantNet:       4250,
			wantTax:       0,
			wantSecondary: 0,
		},
		{
			name:          "Zero gross amount",
			gross:         0,
			primary:       "13",
			wantNet:       0,
			wantTax:       0,
			wantSecondary: 0,
		},
		{
			name:          "Three-decimal basis point rate 9.97125%",
			gross:         10997,
			primary:       "9.97125",
			wantNet:       10000,
			wantTax:       997,
			wantSecondary: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SplitInclusiveTaxRates(tc.gross, tc.primary, tc.secondary)
			if err != nil {
				t.Fatalf("SplitInclusiveTaxRates: %v", err)
			}
			if got.NetCents != tc.wantNet || got.TaxCents != tc.wantTax || got.SecondaryTaxCents != tc.wantSecondary {
				t.Fatalf("got %+v, want {Net:%d Tax:%d Secondary:%d}", got, tc.wantNet, tc.wantTax, tc.wantSecondary)
			}
			if got.NetCents+got.TaxCents+got.SecondaryTaxCents != tc.gross {
				t.Fatalf("invariant violated: %d + %d + %d != %d", got.NetCents, got.TaxCents, got.SecondaryTaxCents, tc.gross)
			}
		})
	}

	// Negative gross is refused (matching InclusiveTaxSplit::split).
	if _, err := SplitInclusiveTaxRates(-100, "5", ""); !errors.Is(err, ErrInvalidDocument) {
		t.Fatalf("negative gross err = %v, want ErrInvalidDocument", err)
	}
	if _, err := SplitInclusiveTaxRates(100, "-5", ""); !errors.Is(err, ErrInvalidDecimal) {
		t.Fatalf("negative primary rate err = %v, want ErrInvalidDecimal", err)
	}
	if _, err := SplitInclusiveTaxRates(100, "5", "-7"); !errors.Is(err, ErrInvalidDecimal) {
		t.Fatalf("negative secondary rate err = %v, want ErrInvalidDecimal", err)
	}
}

func TestExpenseMemoAndDescriptionHelpers(t *testing.T) {
	if got := joinLineDescriptions([]string{"Coffee", "  ", "Muffins", "Coffee", " Tea "}); got != "Coffee; Muffins; Tea" {
		t.Fatalf("joinLineDescriptions = %q, want %q", got, "Coffee; Muffins; Tea")
	}
	if got := joinLineDescriptions([]string{"", "   "}); got != "" {
		t.Fatalf("joinLineDescriptions blank = %q, want empty", got)
	}
	if got := composeBankLineMemo("Expense", ""); got != "Expense" {
		t.Fatalf("composeBankLineMemo empty = %q", got)
	}
	if got := composeBankLineMemo("Expense REF-9", "  Line 1\n\tLine 2  "); got != "Expense REF-9: Line 1 Line 2" {
		t.Fatalf("composeBankLineMemo flattened = %q", got)
	}
	longDetail := strings.Repeat("a", 210)
	gotLong := composeBankLineMemo("Expense", longDetail)
	wantLong := "Expense: " + strings.Repeat("a", 200) + "\u2026"
	if gotLong != wantLong {
		t.Fatalf("composeBankLineMemo clipped len=%d want len=%d", len(gotLong), len(wantLong))
	}
}

func TestSaveAndPostExpensePrimitivesMultiLineOverridesAndGuards(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap app: %v", err)
	}
	app.Settings().Logs.MaxDays = 0
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	runner := core.NewMigrationsRunner(app, core.AppMigrations)
	if _, err := runner.Up(); err != nil {
		t.Fatalf("migrations up: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}

	compCol, _ := app.FindCollectionByNameOrId(auth.CollectionCompanies)
	company := core.NewRecord(compCol)
	company.Set("name", "Expense Primitive Co")
	company.Set("slug", "expense-primitive-co")
	company.Set("currency_code", "CAD")
	company.Set("locale", "en")
	company.Set("organization_type", "business")
	company.Set("fiscal_year_start_month", 1)
	company.Set("active", true)
	company.Set("setup_completed_at", time.Now().UTC())
	if err := app.Save(company); err != nil {
		t.Fatalf("save company: %v", err)
	}

	accCol, _ := app.FindCollectionByNameOrId(CollectionAccounts)
	makeAcc := func(pubID int64, code, name, typ, sub, normal, curr string, useForExp bool) *core.Record {
		r := core.NewRecord(accCol)
		r.Set("public_id", pubID)
		r.Set("company", company.Id)
		r.Set("code", code)
		r.Set("name", name)
		r.Set("type", typ)
		r.Set("subtype", sub)
		r.Set("normal_balance", normal)
		r.Set("currency_code", curr)
		r.Set("use_for_expenses", useForExp)
		r.Set("is_active", true)
		if err := app.Save(r); err != nil {
			t.Fatalf("save account %s: %v", code, err)
		}
		return r
	}
	bank := makeAcc(101, "1000", "Chequing", "asset", "bank", "debit", "", false)
	usdBank := makeAcc(102, "1015", "USD Chequing", "asset", "bank", "debit", "USD", false)
	loan := makeAcc(103, "2780", "Shareholder Loan", "liability", "current_liability", "credit", "", true)
	nonPayAcc := makeAcc(104, "1300", "Prepaid", "asset", "current_asset", "debit", "", false)
	expAcc := makeAcc(105, "6010", "Meals", "expense", "expense", "debit", "", false)
	gstPay := makeAcc(106, "2200", "GST Payable", "liability", "tax_payable", "credit", "", false)
	_ = bank
	_ = nonPayAcc

	agCol, _ := app.FindCollectionByNameOrId(CollectionTaxAgencies)
	stateAgency := core.NewRecord(agCol)
	stateAgency.Set("public_id", int64(201))
	stateAgency.Set("company", company.Id)
	stateAgency.Set("name", "State Revenue")
	stateAgency.Set("liability_account", gstPay.Id)
	stateAgency.Set("is_active", true)
	if err := app.Save(stateAgency); err != nil {
		t.Fatalf("save agency: %v", err)
	}

	tcCol, _ := app.FindCollectionByNameOrId(CollectionTaxCodes)
	gst := core.NewRecord(tcCol)
	gst.Set("public_id", int64(301))
	gst.Set("company", company.Id)
	gst.Set("tax_agency", stateAgency.Id)
	gst.Set("code", "GST")
	gst.Set("name", "GST 5%")
	gst.Set("rate", "5")
	gst.Set("applies_to", "both")
	gst.Set("is_recoverable", true)
	gst.Set("is_active", true)
	if err := app.Save(gst); err != nil {
		t.Fatalf("save gst: %v", err)
	}

	tenant := &access.AuthorizedTenant{
		Company: company,
		Principal: &access.Principal{
			Kind:    access.ActorWorker,
			ActorID: "worker-expense-test",
		},
	}

	// 1. Explicit override wins under amount_includes_tax; tax > amount is refused;
	//    non-payment-source account is refused.
	if err := app.RunInTransaction(func(txApp core.App) error {
		gstID := int64(301)
		ovr := Cents(400)
		expRec, lines, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
			PaymentAccountID: 103, // opted-in shareholder loan
			ExpenseDate:      "2026-06-15",
			PayeeName:        "Cafe",
			Lines: []expenseLineSaveInput{
				{
					AccountID:         105,
					Description:       "Coffee",
					AmountCents:       10500,
					TaxCodeID:         &gstID,
					TaxOverrideCents:  &ovr,
					AmountIncludesTax: true,
				},
				{
					AccountID:   105,
					Description: "  ",
					AmountCents: 500,
				},
				{
					AccountID:   105,
					Description: "Muffins",
					AmountCents: 500,
				},
				{
					AccountID:   105,
					Description: "Coffee",
					AmountCents: 500,
				},
			},
		}, nil)
		if err != nil {
			t.Fatalf("saveExpenseInTx multi-line: %v", err)
		}
		if len(lines) != 4 || lines[0].GetInt64("amount_cents") != 10100 || lines[0].GetInt64("tax_cents") != 400 ||
			!lines[0].GetBool("has_tax_override") || lines[0].GetInt64("tax_override_cents") != 400 ||
			expRec.GetInt64("amount_cents") != 12000 {
			t.Fatalf("unexpected saved multi-line expense: total=%d line0=(%d,%d)",
				expRec.GetInt64("amount_cents"), lines[0].GetInt64("amount_cents"), lines[0].GetInt64("tax_cents"))
		}

		posted, err := postExpenseInTx(context.Background(), txApp, tenant, expRec, expensePostOptions{
			nowUTC:             time.Now().UTC(),
			writeJournalOutbox: true,
		})
		if err != nil {
			t.Fatalf("postExpenseInTx: %v", err)
		}
		if posted.TotalCents != 12000 {
			t.Fatalf("posted total = %d, want 12000", posted.TotalCents)
		}

		// Grouped expense leg joins distinct descriptions: "Coffee; Muffins" and sums 10100+500+500+500 = 11600.
		jLines, err := txApp.FindRecordsByFilter(CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": company.Id, "je": posted.JournalEntryRec.Id})
		if err != nil || len(jLines) != 3 {
			t.Fatalf("expected 3 grouped JE lines, got %d err=%v", len(jLines), err)
		}
		if jLines[0].GetString("account") != expAcc.Id || jLines[0].GetInt64("debit_cents") != 11600 || jLines[0].GetString("memo") != "Coffee; Muffins" {
			t.Fatalf("unexpected grouped expense leg: dr=%d memo=%q", jLines[0].GetInt64("debit_cents"), jLines[0].GetString("memo"))
		}
		if jLines[1].GetString("account") != gstPay.Id || jLines[1].GetInt64("debit_cents") != 400 || jLines[1].GetString("memo") != "Input tax credit" {
			t.Fatalf("unexpected ITC leg: dr=%d memo=%q", jLines[1].GetInt64("debit_cents"), jLines[1].GetString("memo"))
		}
		if jLines[2].GetString("account") != loan.Id || jLines[2].GetInt64("credit_cents") != 12000 || jLines[2].GetString("memo") != "Expense" {
			t.Fatalf("unexpected shareholder loan leg: cr=%d memo=%q", jLines[2].GetInt64("credit_cents"), jLines[2].GetString("memo"))
		}

		// Double posting returns ErrDocumentConflict.
		if _, err := postExpenseInTx(context.Background(), txApp, tenant, expRec, expensePostOptions{}); !errors.Is(err, ErrDocumentConflict) {
			t.Fatalf("double post err = %v, want ErrDocumentConflict", err)
		}

		// Tax > gross under amount_includes_tax is refused.
		tooBig := Cents(5)
		if _, _, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
			PaymentAccountID: 101,
			ExpenseDate:      "2026-06-15",
			PayeeName:        "Tiny",
			Lines: []expenseLineSaveInput{{
				AccountID:         105,
				AmountCents:       1,
				TaxCodeID:         &gstID,
				TaxOverrideCents:  &tooBig,
				AmountIncludesTax: true,
			}},
		}, nil); !errors.Is(err, ErrInvalidDocument) {
			t.Fatalf("tax > gross err = %v, want ErrInvalidDocument", err)
		}

		// Account without use_for_expenses opt-in is refused as payment source.
		if _, _, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
			PaymentAccountID: 104,
			ExpenseDate:      "2026-06-15",
			PayeeName:        "Invalid Source",
			Lines:            []expenseLineSaveInput{{AccountID: 105, AmountCents: 1000}},
		}, nil); !errors.Is(err, ErrInvalidDocument) {
			t.Fatalf("non-payment-source err = %v, want ErrInvalidDocument", err)
		}

		// Foreign payment account without a stored rate fails closed with
		// ErrMissingExchangeRate and leaves the draft unposted.
		fxExp, _, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
			PaymentAccountID: 102,
			ExpenseDate:      "2026-06-15",
			PayeeName:        "USD Vendor",
			Lines:            []expenseLineSaveInput{{AccountID: 105, AmountCents: 1000}},
		}, nil)
		if err != nil {
			t.Fatalf("save foreign draft expense: %v", err)
		}
		if fxExp.GetString("currency_code") != "USD" || fxExp.GetString("fx_rate") != "" || fxExp.GetBool("has_home_amount_cents") {
			t.Fatalf("unexpected foreign draft FX fields: curr=%q rate=%q hasHome=%v",
				fxExp.GetString("currency_code"), fxExp.GetString("fx_rate"), fxExp.GetBool("has_home_amount_cents"))
		}
		if _, err := postExpenseInTx(context.Background(), txApp, tenant, fxExp, expensePostOptions{}); !errors.Is(err, ErrMissingExchangeRate) {
			t.Fatalf("post foreign expense without rate err = %v, want ErrMissingExchangeRate", err)
		}

		// Once a stored rate exists, posting locks the rate, converts to home cents,
		// stamps foreign memos on every journal line, and persists home_amount_cents.
		if _, err := UpsertExchangeRate(txApp, ExchangeRateWriteInput{
			CompanyID: company.Id,
			BaseCode:  "USD",
			QuoteCode: "CAD",
			Rate:      "1.3500",
			RateDate:  "2026-06-15",
			Source:    ExchangeRateSourceManual,
		}); err != nil {
			t.Fatalf("seed USD->CAD rate: %v", err)
		}
		fxPosted, err := postExpenseInTx(context.Background(), txApp, tenant, fxExp, expensePostOptions{
			nowUTC:             time.Now().UTC(),
			writeJournalOutbox: true,
		})
		if err != nil {
			t.Fatalf("post foreign expense with rate: %v", err)
		}
		if fxPosted.TotalCents != 1000 || fxPosted.HomeAmountCents != 1350 || fxPosted.CurrencyCode != "USD" || fxPosted.FXRate != "1.35" {
			t.Fatalf("unexpected foreign posted result: %+v", fxPosted)
		}
		if fxExp.GetString("currency_code") != "USD" || fxExp.GetString("fx_rate") != "1.35" ||
			!fxExp.GetBool("has_home_amount_cents") || fxExp.GetInt64("home_amount_cents") != 1350 {
			t.Fatalf("unexpected persisted foreign expense FX fields: curr=%q rate=%q hasHome=%v home=%d",
				fxExp.GetString("currency_code"), fxExp.GetString("fx_rate"),
				fxExp.GetBool("has_home_amount_cents"), fxExp.GetInt64("home_amount_cents"))
		}
		fxJLines, err := loadJournalLines(txApp, company.Id, fxPosted.JournalEntryRec.Id)
		if err != nil || len(fxJLines) != 2 {
			t.Fatalf("load foreign expense JE lines: len=%d err=%v", len(fxJLines), err)
		}
		if fxJLines[0].GetInt64("debit_cents") != 1350 || fxJLines[0].GetString("currency_code") != "USD" ||
			fxJLines[0].GetString("fx_rate") != "1.35" || fxJLines[0].GetInt64("foreign_debit_cents") != 1000 ||
			fxJLines[0].GetInt64("foreign_credit_cents") != 0 {
			t.Fatalf("unexpected foreign expense debit leg: %+v", fxJLines[0].PublicExport())
		}
		if fxJLines[1].GetString("account") != usdBank.Id || fxJLines[1].GetInt64("credit_cents") != 1350 ||
			fxJLines[1].GetString("currency_code") != "USD" || fxJLines[1].GetString("fx_rate") != "1.35" ||
			fxJLines[1].GetInt64("foreign_debit_cents") != 0 || fxJLines[1].GetInt64("foreign_credit_cents") != 1000 {
			t.Fatalf("unexpected foreign payment credit leg: %+v", fxJLines[1].PublicExport())
		}
		return nil
	}); err != nil {
		t.Fatalf("tx failed: %v", err)
	}
}
