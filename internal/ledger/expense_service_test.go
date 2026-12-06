package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func insertExpenseTestPaymentMethod(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	name string,
	isCard bool,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(access.CollectionPaymentMethods)
	if err != nil {
		t.Fatalf("find payment_methods: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("is_card", isCard)
	rec.Set("is_active", true)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save payment method %s: %v", name, err)
	}
	return rec
}

func centsPtr(v ledger.Cents) *ledger.Cents {
	return &v
}

func assertExpenseFeatureLimitErr(t *testing.T, err error, wantFeature string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ExpenseUnsupportedFeatureError(%q), got nil", wantFeature)
	}
	if !errors.Is(err, ledger.ErrExpenseFeatureUnsupported) || !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("err = %v, want ErrExpenseFeatureUnsupported and ErrInvalidDocument", err)
	}
	var featErr *ledger.ExpenseUnsupportedFeatureError
	if !errors.As(err, &featErr) || featErr.Feature != wantFeature {
		t.Fatalf("err = %v, want Feature=%q", err, wantFeature)
	}
}

// TestExpenseServicePermissionsAndTenantIsolation verifies live Purchasing
// authorization (SectionVendors + purchases:read / purchases:write) across all
// expense endpoints, cross-tenant isolation, and preservation of the Banking-only
// bank-statement expense recording path.
func TestExpenseServicePermissionsAndTenantIsolation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 8101, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8102, "6010", "Hosting", "expense", "expense", "debit", "")
	insertBillTestContact(t, env.app, companyID, 8111, "Cloud Vendor", true, false)

	// Purchasing-only staff (SectionVendors, no SectionBanking).
	purchasingStaff := env.createStaff("purchasing-only-exp@example.com")
	env.acceptLegal(purchasingStaff)
	env.addMembership(env.company, purchasingStaff, auth.RoleCustom, []auth.Section{auth.SectionVendors})
	purchasingPrincipal := env.principal(purchasingStaff, env.company)

	// Banking-only staff (SectionBanking, no SectionVendors).
	bankingStaff := env.createStaff("banking-only-standalone-exp@example.com")
	env.acceptLegal(bankingStaff)
	env.addMembership(env.company, bankingStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingPrincipal := env.principal(bankingStaff, env.company)

	// Scoped API keys.
	purchasesReadKey, err := access.NewAPIKeyPrincipal(env.app, "key-purchases-read", companyID, []string{"purchases:read"})
	if err != nil {
		t.Fatalf("purchases:read key: %v", err)
	}
	purchasesWriteKey, err := access.NewAPIKeyPrincipal(env.app, "key-purchases-write", companyID, []string{"purchases:write"})
	if err != nil {
		t.Fatalf("purchases:write key: %v", err)
	}
	bankingWriteKey, err := access.NewAPIKeyPrincipal(env.app, "key-banking-write", companyID, []string{"banking:write"})
	if err != nil {
		t.Fatalf("banking:write key: %v", err)
	}
	billsWriteKey, err := access.NewAPIKeyPrincipal(env.app, "key-bills-write", companyID, []string{"bills:write"})
	if err != nil {
		t.Fatalf("bills:write key: %v", err)
	}

	sampleIn := ledger.ExpenseInput{
		PaymentAccountID: 8101,
		ExpenseDate:      "2026-06-10",
		PayeeContactID:   int64Ptr(8111),
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 8102, Description: "Monthly hosting", AmountCents: 5000},
		},
	}

	// Nil / unverified actors fail closed.
	if _, err := svc.SaveExpense(ctx, nil, companyID, sampleIn); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor SaveExpense err = %v, want ErrInvalidActor", err)
	}

	// Banking-only staff is forbidden on standalone Purchasing Expense endpoints.
	if _, err := svc.SaveExpense(ctx, bankingPrincipal, companyID, sampleIn); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only SaveExpense err = %v, want ErrSectionForbidden", err)
	}
	if _, err := svc.ListExpenses(ctx, bankingPrincipal, companyID, ledger.ExpenseListFilter{}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only ListExpenses err = %v, want ErrSectionForbidden", err)
	}

	// banking:write, bills:write, and purchases:read keys are refused on write.
	for name, key := range map[string]*access.Principal{
		"banking:write":  bankingWriteKey,
		"bills:write":    billsWriteKey,
		"purchases:read": purchasesReadKey,
	} {
		if _, err := svc.SaveExpense(ctx, key, companyID, sampleIn); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("%s SaveExpense err = %v, want ErrPermissionDenied", name, err)
		}
	}
	if _, err := svc.ListExpenses(ctx, bankingWriteKey, companyID, ledger.ExpenseListFilter{}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("banking:write ListExpenses err = %v, want ErrPermissionDenied", err)
	}

	// Purchasing-only staff creates, reads, lists, posts, and voids cleanly.
	draft, err := svc.SaveExpense(ctx, purchasingPrincipal, companyID, sampleIn)
	if err != nil {
		t.Fatalf("purchasing staff SaveExpense: %v", err)
	}
	if draft.Status != ledger.ExpenseStatusDraft || draft.AmountCents != 5000 || draft.PayeeName != "Cloud Vendor" {
		t.Fatalf("unexpected draft: %+v", draft)
	}

	// Banking-only staff cannot Get, Post, Delete, or Void the expense.
	if _, err := svc.GetExpense(ctx, bankingPrincipal, companyID, draft.ID); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only GetExpense err = %v, want ErrSectionForbidden", err)
	}
	if _, err := svc.PostExpense(ctx, bankingPrincipal, companyID, ledger.PostExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only PostExpense err = %v, want ErrSectionForbidden", err)
	}
	if _, err := svc.DeleteExpense(ctx, bankingPrincipal, companyID, ledger.DeleteExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only DeleteExpense err = %v, want ErrSectionForbidden", err)
	}

	// purchases:read key can read & list, but cannot post, delete, or void.
	got, err := svc.GetExpense(ctx, purchasesReadKey, companyID, draft.ID)
	if err != nil || got.ID != draft.ID {
		t.Fatalf("purchases:read GetExpense: got=%+v err=%v", got, err)
	}
	listed, err := svc.ListExpenses(ctx, purchasesReadKey, companyID, ledger.ExpenseListFilter{})
	if err != nil || len(listed) != 1 || listed[0].ID != draft.ID {
		t.Fatalf("purchases:read ListExpenses: len=%d err=%v", len(listed), err)
	}
	if _, err := svc.PostExpense(ctx, purchasesReadKey, companyID, ledger.PostExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("purchases:read PostExpense err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.DeleteExpense(ctx, purchasesReadKey, companyID, ledger.DeleteExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("purchases:read DeleteExpense err = %v, want ErrPermissionDenied", err)
	}

	// purchases:write key posts and voids cleanly.
	posted, err := svc.PostExpense(ctx, purchasesWriteKey, companyID, ledger.PostExpenseInput{ExpenseID: draft.ID})
	if err != nil || posted.Status != ledger.ExpenseStatusPosted {
		t.Fatalf("purchases:write PostExpense: res=%+v err=%v", posted, err)
	}
	if _, err := svc.VoidExpense(ctx, purchasesReadKey, companyID, ledger.VoidExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("purchases:read VoidExpense err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.VoidExpense(ctx, bankingPrincipal, companyID, ledger.VoidExpenseInput{ExpenseID: draft.ID}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only VoidExpense err = %v, want ErrSectionForbidden", err)
	}
	voided, err := svc.VoidExpense(ctx, purchasesWriteKey, companyID, ledger.VoidExpenseInput{
		ExpenseID: draft.ID,
		VoidDate:  "2026-06-12",
	})
	if err != nil || voided.Status != ledger.ExpenseStatusVoid {
		t.Fatalf("purchases:write VoidExpense: res=%+v err=%v", voided, err)
	}

	// Preserve Banking-only bank-statement expense path: bankingPrincipal can still
	// record a vendor outflow statement line as a posted expense without SectionVendors.
	commitRes := stageMatchAndCommitCSV(t, svc, bankingPrincipal, companyID, 8101, "banking-exp-preserved.csv",
		"Date,Description,Amount\n2026-06-15,CLOUD VENDOR CHARGE,-75.00\n",
		true,
	)
	stmtRec, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[0].ID,
		AccountID:       8102,
		ContactID:       int64Ptr(8111),
	})
	if err != nil {
		t.Fatalf("Banking-only RecordBankStatementLine expense path regressed: %v", err)
	}
	if stmtRec.ExpenseID == nil || *stmtRec.ExpenseID <= 0 {
		t.Fatalf("expected ExpenseID on Banking-only statement record, got %+v", stmtRec)
	}

	// Cross-tenant isolation: Company B cannot read, edit, post, delete, or void Company A's expense,
	// nor reference Company A's accounts/contacts.
	otherCompany := env.createCompany("Other Expense Co", "other-expense-co", true)
	otherStaff := env.createStaff("other-co-exp@example.com")
	env.acceptLegal(otherStaff)
	env.addMembership(otherCompany, otherStaff, auth.RoleOwner, nil)
	otherPrincipal := env.principal(otherStaff, otherCompany)
	insertBankRecTestAccount(t, env, otherCompany, 8191, "1000", "Other Bank", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, otherCompany, 8192, "6010", "Other Exp", "expense", "expense", "debit", "")

	if _, err := svc.GetExpense(ctx, otherPrincipal, otherCompany.Id, *stmtRec.ExpenseID); !errors.Is(err, ledger.ErrExpenseNotFound) {
		t.Fatalf("cross-tenant GetExpense err = %v, want ErrExpenseNotFound", err)
	}
	if _, err := svc.SaveExpense(ctx, otherPrincipal, otherCompany.Id, ledger.ExpenseInput{
		ID:               *stmtRec.ExpenseID,
		PaymentAccountID: 8191,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Cross-tenant edit",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8192, AmountCents: 100}},
	}); !errors.Is(err, ledger.ErrExpenseNotFound) {
		t.Fatalf("cross-tenant edit err = %v, want ErrExpenseNotFound", err)
	}
	if _, err := svc.SaveExpense(ctx, otherPrincipal, otherCompany.Id, ledger.ExpenseInput{
		PaymentAccountID: 8101, // belongs to company A
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Cross-tenant payAcc",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8192, AmountCents: 100}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("cross-tenant payment account err = %v, want ErrInvalidDocument", err)
	}

	// Live membership revocation immediately blocks the previously authorized staff principal.
	membership, err := env.app.FindFirstRecordByFilter(
		auth.CollectionCompanyMembers,
		"company = {:c} && user = {:u}",
		dbx.Params{"c": companyID, "u": purchasingStaff.Id},
	)
	if err != nil {
		t.Fatalf("find purchasing membership: %v", err)
	}
	membership.Set("active", false)
	membership.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(membership); err != nil {
		t.Fatalf("revoke purchasing membership: %v", err)
	}
	if _, err := svc.ListExpenses(ctx, purchasingPrincipal, companyID, ledger.ExpenseListFilter{}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("revoked staff ListExpenses err = %v, want ErrAccessDenied", err)
	}
}

// TestExpenseServiceDraftCreateEditDeleteAndList verifies draft creation,
// payment-source eligibility (including kept draft accounts after toggle-off),
// multi-line taxes/overrides/tax-inclusive splits, draft edits, draft removal,
// and ListExpenses filtering & ordering.
func TestExpenseServiceDraftCreateEditDeleteAndList(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8201, "1000", "Chequing", "asset", "bank", "debit", "")
	card := insertBankRecTestAccount(t, env, env.company, 8202, "2100", "Visa", "liability", "credit_card", "credit", "")
	loan := insertBankRecTestAccount(t, env, env.company, 8203, "2780", "Shareholder Loan", "liability", "current_liability", "credit", "")
	loan.Set("use_for_expenses", true)
	if err := env.app.Save(loan); err != nil {
		t.Fatalf("enable use_for_expenses on loan: %v", err)
	}
	nonPay := insertBankRecTestAccount(t, env, env.company, 8204, "1300", "Prepaid", "asset", "current_asset", "debit", "")
	expA := insertBankRecTestAccount(t, env, env.company, 8205, "6010", "Meals", "expense", "expense", "debit", "")
	expB := insertBankRecTestAccount(t, env, env.company, 8206, "6020", "Supplies", "expense", "expense", "debit", "")
	gstPay := insertBankRecTestAccount(t, env, env.company, 8207, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	qstPay := insertBankRecTestAccount(t, env, env.company, 8208, "2210", "QST Payable", "liability", "tax_payable", "credit", "")
	_ = bank
	_ = nonPay

	visa := insertExpenseTestPaymentMethod(t, env.app, companyID, 8221, "Visa", true)
	interac := insertExpenseTestPaymentMethod(t, env.app, companyID, 8222, "Interac", false)
	_ = visa
	_ = interac

	vendor := insertBillTestContact(t, env.app, companyID, 8211, "Quebec Cafe", true, false)
	otherName := insertBillTestContact(t, env.app, companyID, 8212, "Walk-In Payee", false, false)
	otherName.Set("is_other_name", true)
	if err := env.app.Save(otherName); err != nil {
		t.Fatalf("mark other_name: %v", err)
	}
	_ = vendor

	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 8231, "State Revenue", gstPay.Id)
	rq := insertExpenseTestTaxAgency(t, env.app, companyID, 8232, "City Revenue", qstPay.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 8241, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 8242, rq.Id, "QST", "QST 9.975%", "9.975", "purchase_only", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 8243, stateAgency.Id, "SALEONLY", "Sale Only", "5", "sale_only", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 8244, stateAgency.Id, "INACTIVE", "Inactive Tax", "5", "both", true, false)

	// 1. Reject ineligible payment source, sale-only tax, inactive tax, duplicate tax codes, negative inclusive override.
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8204,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Bad Source",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8205, AmountCents: 1000}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("non-payment-source err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8201,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Sale Tax",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8205, AmountCents: 1000, TaxCodeID: int64Ptr(8243)}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("sale_only tax code err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8201,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Inactive Tax",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8205, AmountCents: 1000, TaxCodeID: int64Ptr(8244)}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("inactive tax code err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8201,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Dup Tax",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8205, AmountCents: 1000, TaxCodeID: int64Ptr(8241), SecondaryTaxCodeID: int64Ptr(8241)}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("duplicate tax code err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8201,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Neg Override",
		Lines: []ledger.ExpenseLineInput{{
			AccountID:         8205,
			AmountCents:       10500,
			TaxCodeID:         int64Ptr(8241),
			TaxOverrideCents:  centsPtr(-100),
			AmountIncludesTax: true,
		}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("negative inclusive tax override err = %v, want ErrInvalidDocument", err)
	}

	// 2. Create draft with tax-inclusive dual tax (GST+QST), explicit zero override, and shareholder loan payment account.
	draft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8203, // Shareholder Loan (use_for_expenses=true)
		PaymentMethodID:  int64Ptr(8221),
		Reference:        "REF-100%_A",
		ExpenseDate:      "2026-06-15",
		PayeeContactID:   int64Ptr(8211), // payee_name resolved from contact
		Memo:             "Client dinner",
		Lines: []ledger.ExpenseLineInput{
			{
				AccountID:          8205,
				Description:        "Dinner gross",
				AmountCents:        11498, // 10000 net + 500 GST + 998 QST
				TaxCodeID:          int64Ptr(8241),
				SecondaryTaxCodeID: int64Ptr(8242),
				AmountIncludesTax:  true,
			},
			{
				AccountID:        8206,
				Description:      "Zero-override supplies",
				AmountCents:      2500,
				TaxCodeID:        int64Ptr(8241),
				TaxOverrideCents: centsPtr(0), // explicit zero override must be preserved!
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveExpense draft: %v", err)
	}
	if draft.Status != ledger.ExpenseStatusDraft ||
		draft.PayeeName != "Quebec Cafe" ||
		draft.SubtotalCents != 12500 ||
		draft.TaxCents != 500 ||
		draft.SecondaryTaxCents != 998 ||
		draft.AmountCents != 13998 ||
		len(draft.Lines) != 2 {
		t.Fatalf("unexpected draft totals/header: %+v", draft)
	}
	if draft.Lines[0].AmountCents != 10000 || draft.Lines[0].TaxCents != 500 || draft.Lines[0].SecondaryTaxCents != 998 ||
		draft.Lines[0].TaxOverrideCents == nil || *draft.Lines[0].TaxOverrideCents != 500 ||
		draft.Lines[0].SecondaryTaxOverrideCents == nil || *draft.Lines[0].SecondaryTaxOverrideCents != 998 {
		t.Fatalf("unexpected inclusive split line 0: %+v", draft.Lines[0])
	}
	if draft.Lines[1].TaxCents != 0 || draft.Lines[1].TaxOverrideCents == nil || *draft.Lines[1].TaxOverrideCents != 0 {
		t.Fatalf("explicit zero tax override not preserved on line 1: %+v", draft.Lines[1])
	}
	if countAuditActions(t, env.app, companyID, "expense.created") != 1 {
		t.Fatalf("expected 1 expense.created audit row")
	}

	// 3. Turn off use_for_expenses on shareholder loan and deactivate expB;
	//    editing the existing draft keeping those accounts must STILL succeed
	//    (matching ExpenseFormTest & ExpenseLineAccountOptionsTest).
	loan.Set("use_for_expenses", false)
	if err := env.app.Save(loan); err != nil {
		t.Fatalf("disable use_for_expenses on loan: %v", err)
	}
	expB.Set("is_active", false)
	if err := env.app.Save(expB); err != nil {
		t.Fatalf("deactivate expB: %v", err)
	}

	// Re-saving the stored net + explicit overrides (without AmountIncludesTax) reproduces identical cents.
	edited, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		ID:               draft.ID,
		PaymentAccountID: 8203, // kept even though use_for_expenses is now false
		PaymentMethodID:  int64Ptr(8221),
		Reference:        "REF-100%_A",
		ExpenseDate:      "2026-06-15",
		PayeeContactID:   int64Ptr(8211),
		Memo:             "Client dinner updated",
		Lines: []ledger.ExpenseLineInput{
			{
				AccountID:                 8205,
				Description:               "Dinner gross",
				AmountCents:               draft.Lines[0].AmountCents,
				TaxCodeID:                 int64Ptr(8241),
				TaxOverrideCents:          draft.Lines[0].TaxOverrideCents,
				SecondaryTaxCodeID:        int64Ptr(8242),
				SecondaryTaxOverrideCents: draft.Lines[0].SecondaryTaxOverrideCents,
			},
			{
				AccountID:        8206, // kept even though inactive
				Description:      "Zero-override supplies",
				AmountCents:      2500,
				TaxCodeID:        int64Ptr(8241),
				TaxOverrideCents: centsPtr(0),
			},
		},
	})
	if err != nil {
		t.Fatalf("edit draft keeping toggled-off accounts: %v", err)
	}
	if edited.AmountCents != 13998 || edited.Memo != "Client dinner updated" {
		t.Fatalf("unexpected edited draft: %+v", edited)
	}
	if countAuditActions(t, env.app, companyID, "expense.updated") != 1 {
		t.Fatalf("expected 1 expense.updated audit row")
	}

	// 4. Create a second draft on card + Interac, then verify ListExpenses filters and ordering.
	draft2, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8202, // card
		PaymentMethodID:  int64Ptr(8222),
		Reference:        "INV-200",
		ExpenseDate:      "2026-06-20",
		PayeeContactID:   int64Ptr(8212), // other_name
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8205, AmountCents: 3000}},
	})
	if err != nil {
		t.Fatalf("SaveExpense draft2: %v", err)
	}
	_ = card

	allList, err := svc.ListExpenses(ctx, env.actor, companyID, ledger.ExpenseListFilter{})
	if err != nil || len(allList) != 2 || allList[0].ID != draft2.ID || allList[1].ID != draft.ID {
		t.Fatalf("ListExpenses newest-first order failed: got %+v err=%v", allList, err)
	}
	byMethod, err := svc.ListExpenses(ctx, env.actor, companyID, ledger.ExpenseListFilter{PaymentMethodID: int64Ptr(8222)})
	if err != nil || len(byMethod) != 1 || byMethod[0].ID != draft2.ID {
		t.Fatalf("ListExpenses by payment_method failed: got %+v err=%v", byMethod, err)
	}
	// Literal % and _ in search must NOT act as SQL wildcards.
	byEscapedSearch, err := svc.ListExpenses(ctx, env.actor, companyID, ledger.ExpenseListFilter{Search: "100%_"})
	if err != nil || len(byEscapedSearch) != 1 || byEscapedSearch[0].ID != draft.ID {
		t.Fatalf("ListExpenses escaped search failed: got %+v err=%v", byEscapedSearch, err)
	}
	byDateRange, err := svc.ListExpenses(ctx, env.actor, companyID, ledger.ExpenseListFilter{FromDate: "2026-06-18", ToDate: "2026-06-30"})
	if err != nil || len(byDateRange) != 1 || byDateRange[0].ID != draft2.ID {
		t.Fatalf("ListExpenses date range failed: got %+v err=%v", byDateRange, err)
	}

	// 5. Draft removal deletes header + lines atomically, audits expense.deleted, and leaves 0 GL/outbox rows.
	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	delRes, err := svc.DeleteExpense(ctx, env.actor, companyID, ledger.DeleteExpenseInput{ExpenseID: draft.ID})
	if err != nil || !delRes.Deleted || delRes.ID != draft.ID {
		t.Fatalf("DeleteExpense draft: res=%+v err=%v", delRes, err)
	}
	if _, err := svc.GetExpense(ctx, env.actor, companyID, draft.ID); !errors.Is(err, ledger.ErrExpenseNotFound) {
		t.Fatalf("GetExpense after delete err = %v, want ErrExpenseNotFound", err)
	}
	if remLines := findExpenseLineRecords(t, env.app, companyID, draft.RecordID); len(remLines) != 0 {
		t.Fatalf("expected 0 remaining lines after draft delete, got %d", len(remLines))
	}
	if countAuditActions(t, env.app, companyID, "expense.deleted") != 1 || countCompanyOutbox(t, env.app, companyID) != outboxBefore {
		t.Fatalf("unexpected audit/outbox counts after draft delete")
	}
	_ = expA
}

// TestExpenseServicePostLifecycleAndGuards verifies standalone PostExpense
// posting semantics (grouped expense legs, recoverable ITC vs non-recoverable
// gross-up, BankLineMemo, contact tagging, credit-card/loan/revenue legs),
// period lock/warning guards, filed tax period lock, and immutability of posted
// expenses.
func TestExpenseServicePostLifecycleAndGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	card := insertBankRecTestAccount(t, env, env.company, 8301, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	expMeals := insertBankRecTestAccount(t, env, env.company, 8302, "6010", "Meals", "expense", "expense", "debit", "")
	revAcc := insertBankRecTestAccount(t, env, env.company, 8303, "4000", "Sales Returns", "income", "income", "credit", "")
	gstPay := insertBankRecTestAccount(t, env, env.company, 8304, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	pstPay := insertBankRecTestAccount(t, env, env.company, 8305, "2210", "PST Payable", "liability", "tax_payable", "credit", "")

	vendor := insertBillTestContact(t, env.app, companyID, 8311, "Travel Co", true, false)
	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 8321, "State Revenue", gstPay.Id)
	bc := insertExpenseTestTaxAgency(t, env.app, companyID, 8322, "BC Finance", pstPay.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 8331, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 8332, bc.Id, "PST-BC", "BC PST 7%", "7", "purchase_only", false, true)

	// Set lock_date = 2026-05-31, warn_date = 2026-06-15, and file BC PST return for 2026-06-01..2026-06-30.
	env.company.Set("lock_date", "2026-05-31")
	env.company.Set("warn_date", "2026-06-15")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set company dates: %v", err)
	}
	insertExpenseTestTaxReturn(t, env.app, companyID, 8341, bc.Id, "2026-06-01", "2026-06-30", "filed")

	// 1. Draft in locked period -> PostExpense returns ErrPeriodLocked.
	lockedDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8301,
		ExpenseDate:      "2026-05-20",
		PayeeName:        "Old Expense",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8302, AmountCents: 1000}},
	})
	if err != nil {
		t.Fatalf("save locked draft: %v", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: lockedDraft.ID}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("locked period post err = %v, want ErrPeriodLocked", err)
	}

	// 2. Draft in warn period -> ErrWarningConfirmation unless ConfirmWarnings=true;
	//    also blocked by filed BC PST return on secondary non-recoverable tax code!
	warnFiledDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8301,
		ExpenseDate:      "2026-06-10",
		PayeeContactID:   int64Ptr(8311),
		Lines: []ledger.ExpenseLineInput{{
			AccountID:          8302,
			Description:        "Hotel",
			AmountCents:        10000,
			TaxCodeID:          int64Ptr(8331), // GST (open)
			SecondaryTaxCodeID: int64Ptr(8332), // BC PST (filed June!)
		}},
	})
	if err != nil {
		t.Fatalf("save warn/filed draft: %v", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: warnFiledDraft.ID}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("warn period post err = %v, want ErrWarningConfirmation", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{
		ExpenseID:       warnFiledDraft.ID,
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("filed secondary tax period post err = %v, want ErrTaxPeriodFiled", err)
	}

	// 3. Edit date into open July (past warn_date & past filed BC return), add revenue line & duplicate description, then post!
	readyDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		ID:               warnFiledDraft.ID,
		PaymentAccountID: 8301,
		Reference:        "TRIP-7",
		ExpenseDate:      "2026-07-05",
		PayeeContactID:   int64Ptr(8311),
		Memo:             "Vancouver trip",
		Lines: []ledger.ExpenseLineInput{
			{
				AccountID:          8302,
				Description:        "Hotel",
				AmountCents:        10000,
				TaxCodeID:          int64Ptr(8331), // +500 recoverable GST
				SecondaryTaxCodeID: int64Ptr(8332), // +700 non-recoverable PST -> grossed up into Meals
			},
			{
				AccountID:   8302,
				Description: "Breakfast",
				AmountCents: 2000,
			},
			{
				AccountID:   8302,
				Description: "Hotel", // duplicate description -> joined once as "Hotel; Breakfast"
				AmountCents: 1000,
			},
			{
				AccountID:   8303, // revenue account line allowed on expense
				Description: "Customer refund",
				AmountCents: 500,
			},
		},
	})
	if err != nil {
		t.Fatalf("update draft for post: %v", err)
	}

	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	posted, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: readyDraft.ID})
	if err != nil {
		t.Fatalf("PostExpense: %v", err)
	}
	if posted.Status != ledger.ExpenseStatusPosted ||
		posted.AmountCents != 14700 ||
		posted.JournalEntryID == nil || *posted.JournalEntryID <= 0 ||
		posted.JournalEntryNo == "" ||
		posted.PostedAt == "" {
		t.Fatalf("unexpected posted expense: %+v", posted)
	}

	// Verify GL legs:
	//   DR Meals (8302): 10000 + 700 (non-recoverable PST) + 2000 + 1000 = 13700, memo "Hotel; Breakfast"
	//   DR Sales Returns (8303): 500, memo "Customer refund"
	//   DR GST Payable (8304): 500, memo "Input tax credit"
	//   CR Corporate Visa (8301): 14700, memo "Expense TRIP-7: Vancouver trip"
	expRec := findExpenseRecordByPubID(t, env.app, companyID, posted.ID)
	jeRec, err := env.app.FindRecordById(ledger.CollectionJournalEntries, expRec.GetString("journal_entry"))
	if err != nil {
		t.Fatalf("load JE: %v", err)
	}
	if jeRec.GetString("source_kind") != ledger.ExpenseSourceKind ||
		int64(jeRec.GetFloat("source_public_id")) != posted.ID ||
		jeRec.GetString("memo") != "Expense TRIP-7 \u2014 Travel Co" {
		t.Fatalf("unexpected JE header: source=%q pub=%v memo=%q", jeRec.GetString("source_kind"), jeRec.GetFloat("source_public_id"), jeRec.GetString("memo"))
	}
	jLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": jeRec.Id})
	if err != nil || len(jLines) != 4 {
		t.Fatalf("expected 4 JE lines, got %d err=%v", len(jLines), err)
	}
	for i, jl := range jLines {
		if jl.GetString("contact") != vendor.Id {
			t.Fatalf("line %d missing payee contact: got %q want %q", i, jl.GetString("contact"), vendor.Id)
		}
	}
	if jLines[0].GetString("account") != expMeals.Id || jLines[0].GetInt64("debit_cents") != 13700 || jLines[0].GetString("memo") != "Hotel; Breakfast" {
		t.Fatalf("unexpected Meals leg: acc=%q dr=%d memo=%q", jLines[0].GetString("account"), jLines[0].GetInt64("debit_cents"), jLines[0].GetString("memo"))
	}
	if jLines[1].GetString("account") != revAcc.Id || jLines[1].GetInt64("debit_cents") != 500 || jLines[1].GetString("memo") != "Customer refund" {
		t.Fatalf("unexpected revenue leg: acc=%q dr=%d memo=%q", jLines[1].GetString("account"), jLines[1].GetInt64("debit_cents"), jLines[1].GetString("memo"))
	}
	if jLines[2].GetString("account") != gstPay.Id || jLines[2].GetInt64("debit_cents") != 500 || jLines[2].GetString("memo") != "Input tax credit" {
		t.Fatalf("unexpected ITC leg: acc=%q dr=%d memo=%q", jLines[2].GetString("account"), jLines[2].GetInt64("debit_cents"), jLines[2].GetString("memo"))
	}
	if jLines[3].GetString("account") != card.Id || jLines[3].GetInt64("credit_cents") != 14700 || jLines[3].GetString("memo") != "Expense TRIP-7: Vancouver trip" {
		t.Fatalf("unexpected card leg: acc=%q cr=%d memo=%q", jLines[3].GetString("account"), jLines[3].GetInt64("credit_cents"), jLines[3].GetString("memo"))
	}

	// Verify natural balances: credit card (credit-normal) = +14700, Meals (debit-normal) = +13700,
	// Sales Returns (credit-normal) = -500, GST Payable (credit-normal) = -500, PST Payable = 0.
	assertBal := func(acc *core.Record, want int64) {
		t.Helper()
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, acc.Id)
		if r.GetInt64("balance_cents") != want {
			t.Fatalf("account %s balance = %d, want %d", acc.GetString("code"), r.GetInt64("balance_cents"), want)
		}
	}
	assertBal(card, 14700)
	assertBal(expMeals, 13700)
	assertBal(revAcc, -500)
	assertBal(gstPay, -500)
	assertBal(pstPay, 0)

	// Audit + outbox written atomically.
	if countAuditActions(t, env.app, companyID, "expense.posted") != 1 ||
		countAuditActions(t, env.app, companyID, "journal_entry.posted") != 1 ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore+1 {
		t.Fatalf("expected expense.posted + journal_entry.posted audits and 1 outbox row")
	}

	// Posted expense cannot be edited, re-posted, or deleted (must be voided).
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		ID:               posted.ID,
		PaymentAccountID: 8301,
		ExpenseDate:      "2026-07-05",
		PayeeName:        "Try Edit Posted",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8302, AmountCents: 100}},
	}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("edit posted expense err = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: posted.ID}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("double post err = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.DeleteExpense(ctx, env.actor, companyID, ledger.DeleteExpenseInput{ExpenseID: posted.ID}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("delete posted expense err = %v, want ErrDocumentConflict", err)
	}

	// 4. Warn-confirmed post in warn period records warning audit metadata.
	warnOKDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8301,
		ExpenseDate:      "2026-06-12",
		PayeeName:        "Warn Confirmed",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8302, AmountCents: 1000}},
	})
	if err != nil {
		t.Fatalf("save warn draft: %v", err)
	}
	warnPosted, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{
		ExpenseID:       warnOKDraft.ID,
		ConfirmWarnings: true,
	})
	if err != nil || warnPosted.Status != ledger.ExpenseStatusPosted {
		t.Fatalf("warn-confirmed post failed: res=%+v err=%v", warnPosted, err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if rep, err := audit.Verify(env.app, companyID); err != nil || !rep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", rep, err)
	}
}

// TestExpenseServiceVoidReconciliationLocksTaxAndPeriodGuards verifies posted
// expense voiding with exact reversals, reconciliation lock blocking and undo
// unblocking, period lock/warn guards on void date, filed tax period guard on
// void date, and audit/outbox emission.
func TestExpenseServiceVoidReconciliationLocksTaxAndPeriodGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8401, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 8402, "6010", "Utilities", "expense", "expense", "debit", "")
	income := insertBankRecTestAccount(t, env, env.company, 8403, "4000", "Sales", "income", "income", "credit", "")
	gstPay := insertBankRecTestAccount(t, env, env.company, 8404, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	_ = income

	vendor := insertBillTestContact(t, env.app, companyID, 8411, "Hydro Co", true, false)
	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 8421, "State Revenue", gstPay.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 8431, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)

	// Opening deposit so bank has funds to reconcile.
	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-01", 8401, 8403, 100000, "Opening")
	depBankLineID := depLines[8401]

	// Draft expense cannot be voided.
	draftOnly, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8401,
		ExpenseDate:      "2026-06-05",
		PayeeName:        "Draft Only",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8402, AmountCents: 1000}},
	})
	if err != nil {
		t.Fatalf("save draftOnly: %v", err)
	}
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{ExpenseID: draftOnly.ID}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("void draft err = %v, want ErrDocumentConflict", err)
	}

	// Post two June expenses: exp1 will be reconciled; exp2 stays uncleared inside the reconciled period.
	createAndPost := func(ref, date string, net ledger.Cents) ledger.ExpenseResult {
		t.Helper()
		d, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
			PaymentAccountID: 8401,
			Reference:        ref,
			ExpenseDate:      date,
			PayeeContactID:   int64Ptr(8411),
			Lines: []ledger.ExpenseLineInput{{
				AccountID:   8402,
				Description: "Power bill " + ref,
				AmountCents: net,
				TaxCodeID:   int64Ptr(8431), // 5% GST
			}},
		})
		if err != nil {
			t.Fatalf("save %s: %v", ref, err)
		}
		p, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: d.ID})
		if err != nil {
			t.Fatalf("post %s: %v", ref, err)
		}
		return p
	}
	exp1 := createAndPost("HYD-1", "2026-06-10", 10000) // gross 10500
	exp2 := createAndPost("HYD-2", "2026-06-12", 20000) // gross 21000

	exp1BankLineID := findBankLinePublicIDForEntry(t, env.app, companyID, *exp1.JournalEntryID, bank.Id)

	// Reconcile deposit (+100000) and exp1 (-10500) => ending balance 89500.
	rec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          8401,
		StatementDate:      "2026-06-30",
		EndingBalanceCents: 89500,
	})
	if err != nil {
		t.Fatalf("BeginBankReconciliation: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, rec.ID, []int64{depBankLineID, exp1BankLineID}); err != nil {
		t.Fatalf("MarkBankReconciliationLines: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, rec.ID); err != nil {
		t.Fatalf("CompleteBankReconciliation: %v", err)
	}

	// 1. Reconciled exp1 is BLOCKED from voiding with ErrJournalConflict.
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: exp1.ID,
		VoidDate:  "2026-07-05",
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("void reconciled expense err = %v, want ErrJournalConflict", err)
	}

	// 2. Period lock, warning guard, and filed tax period guard on VoidDate (tested on uncleared exp2).
	env.company.Set("lock_date", "2026-06-30")
	env.company.Set("warn_date", "2026-07-15")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set company lock/warn dates: %v", err)
	}
	// File State Revenue GST return covering June AND July 1..July 10.
	insertExpenseTestTaxReturn(t, env.app, companyID, 8441, stateAgency.Id, "2026-06-01", "2026-06-30", "filed")
	insertExpenseTestTaxReturn(t, env.app, companyID, 8442, stateAgency.Id, "2026-07-01", "2026-07-10", "filed")

	// VoidDate <= lock_date -> ErrPeriodLocked.
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: exp2.ID,
		VoidDate:  "2026-06-25",
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("void in locked period err = %v, want ErrPeriodLocked", err)
	}
	// VoidDate <= warn_date without confirmation -> ErrWarningConfirmation.
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: exp2.ID,
		VoidDate:  "2026-07-05",
	}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("void in warn period without confirm err = %v, want ErrWarningConfirmation", err)
	}
	// VoidDate inside filed tax period (even with ConfirmWarnings=true) -> ErrTaxPeriodFiled.
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID:       exp2.ID,
		VoidDate:        "2026-07-05",
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("void in filed tax period err = %v, want ErrTaxPeriodFiled", err)
	}

	// 3. Uncleared exp2 CAN be voided on 2026-07-12 (open tax period, past lock_date, with ConfirmWarnings=true)!
	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	voided2, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID:       exp2.ID,
		VoidDate:        "2026-07-12",
		ConfirmWarnings: true,
	})
	if err != nil {
		t.Fatalf("void uncleared exp2 in open period: %v", err)
	}
	if voided2.Status != ledger.ExpenseStatusVoid ||
		voided2.VoidedAt == "" ||
		voided2.ReversalJournalEntryID == nil || *voided2.ReversalJournalEntryID <= 0 ||
		voided2.ReversalJournalEntryNo == "" {
		t.Fatalf("unexpected voided2 result: %+v", voided2)
	}

	// Inspect exact reversal journal entry and lines.
	orig2JE, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": companyID, "id": *exp2.JournalEntryID})
	if err != nil {
		t.Fatalf("load orig2 JE: %v", err)
	}
	rev2JE, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": companyID, "id": *voided2.ReversalJournalEntryID})
	if err != nil {
		t.Fatalf("load rev2 JE: %v", err)
	}
	if orig2JE.GetString("voided_at") == "" || orig2JE.GetString("reversed_by_entry") != rev2JE.Id || orig2JE.GetInt("revision") != 2 {
		t.Fatalf("orig2 JE not stamped properly: voided=%q revBy=%q rev=%d", orig2JE.GetString("voided_at"), orig2JE.GetString("reversed_by_entry"), orig2JE.GetInt("revision"))
	}
	if rev2JE.GetString("reverses_entry") != orig2JE.Id ||
		rev2JE.GetString("entry_date") != "2026-07-12" ||
		rev2JE.GetString("memo") != "Void of expense HYD-2" ||
		rev2JE.GetString("source_kind") != ledger.ExpenseSourceKind ||
		int64(rev2JE.GetFloat("source_public_id")) != exp2.ID {
		t.Fatalf("unexpected rev2 JE header: reverses=%q date=%q memo=%q source=%q pub=%v",
			rev2JE.GetString("reverses_entry"), rev2JE.GetString("entry_date"), rev2JE.GetString("memo"),
			rev2JE.GetString("source_kind"), rev2JE.GetFloat("source_public_id"))
	}
	rev2Lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": rev2JE.Id})
	if err != nil || len(rev2Lines) != 3 {
		t.Fatalf("expected 3 reversing lines, got %d err=%v", len(rev2Lines), err)
	}
	// Swapped debits/credits with contact & memo preserved:
	//   CR Utilities 20000, CR GST Payable 1000, DR Chequing 21000.
	if rev2Lines[0].GetString("account") != expAcc.Id || rev2Lines[0].GetInt64("credit_cents") != 20000 || rev2Lines[0].GetString("contact") != vendor.Id || rev2Lines[0].GetString("memo") != "Power bill HYD-2" {
		t.Fatalf("unexpected rev line 0: %+v", rev2Lines[0].PublicExport())
	}
	if rev2Lines[1].GetString("account") != gstPay.Id || rev2Lines[1].GetInt64("credit_cents") != 1000 || rev2Lines[1].GetString("memo") != "Input tax credit" {
		t.Fatalf("unexpected rev line 1: %+v", rev2Lines[1].PublicExport())
	}
	if rev2Lines[2].GetString("account") != bank.Id || rev2Lines[2].GetInt64("debit_cents") != 21000 || rev2Lines[2].GetString("contact") != vendor.Id {
		t.Fatalf("unexpected rev line 2: %+v", rev2Lines[2].PublicExport())
	}
	if countAuditActions(t, env.app, companyID, "expense.voided") != 1 ||
		countAuditActions(t, env.app, companyID, "journal_entry.voided") != 1 ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore+1 {
		t.Fatalf("expected expense.voided + journal_entry.voided audit and 1 outbox row")
	}

	// Double void, posting voided, and deleting voided are all refused with ErrDocumentConflict.
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{ExpenseID: exp2.ID, VoidDate: "2026-07-20"}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("double void err = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: exp2.ID}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("post voided err = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.DeleteExpense(ctx, env.actor, companyID, ledger.DeleteExpenseInput{ExpenseID: exp2.ID}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("delete voided err = %v, want ErrDocumentConflict", err)
	}

	// 4. Undo the June 30 bank reconciliation -> exp1 is unlocked and can now be voided cleanly!
	if _, err := svc.UndoBankReconciliation(ctx, env.actor, companyID, rec.ID); err != nil {
		t.Fatalf("UndoBankReconciliation: %v", err)
	}
	voided1, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: exp1.ID,
		VoidDate:  "2026-07-20",
		Memo:      "Duplicate entry reversed",
	})
	if err != nil || voided1.Status != ledger.ExpenseStatusVoid {
		t.Fatalf("void exp1 after reconciliation undo failed: res=%+v err=%v", voided1, err)
	}

	// Both expenses are voided: Utilities and GST Payable return to exact 0, Chequing returns to opening 100000.
	for _, tc := range []struct {
		acc  *core.Record
		want int64
	}{
		{bank, 100000},
		{expAcc, 0},
		{gstPay, 0},
	} {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, tc.acc.Id)
		if r.GetInt64("balance_cents") != tc.want {
			t.Fatalf("account %s balance after voiding all expenses = %d, want %d", tc.acc.GetString("code"), r.GetInt64("balance_cents"), tc.want)
		}
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if rep, err := audit.Verify(env.app, companyID); err != nil || !rep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", rep, err)
	}
}

// TestExpenseServiceExplicitFeatureLimits verifies that Laravel Expense
// capabilities not yet ready (attachments) are advertised via
// ExpenseFeatureLimits and rejected fail-closed with typed
// ExpenseUnsupportedFeatureError without mutating state. Line dimensions are
// now stored and posted.
func TestExpenseServiceExplicitFeatureLimits(t *testing.T) {
	limits := ledger.ExpenseFeatureLimits()
	if len(limits) != 1 {
		t.Fatalf("ExpenseFeatureLimits len = %d, want 1", len(limits))
	}
	seen := map[string]bool{}
	for _, l := range limits {
		if strings.TrimSpace(l.Reason) == "" {
			t.Fatalf("feature limit %q has empty reason", l.Feature)
		}
		seen[l.Feature] = true
	}
	for _, want := range []string{
		ledger.ExpenseFeatureAttachments,
	} {
		if !seen[want] {
			t.Fatalf("ExpenseFeatureLimits missing %q", want)
		}
	}

	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 8501, "1000", "CAD Bank", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8502, "1015", "USD Bank", "asset", "bank", "debit", "USD")
	insertBankRecTestAccount(t, env, env.company, 8503, "6010", "Software", "expense", "expense", "debit", "")

	// 1. Dimensions: class, location and fund are stored on the expense line.
	dimensionIDs := map[string]int64{}
	for index, spec := range []struct{ collection, name string }{
		{"classifications", "Field Ops"},
		{"locations", "Downtown"},
		{"funds", "General Fund"},
	} {
		col, err := env.app.FindCollectionByNameOrId(spec.collection)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", int64(9001+index))
		rec.Set("company", env.company.Id)
		rec.Set("name", spec.name)
		rec.Set("is_active", true)
		if spec.collection == "funds" {
			rec.Set("fund_type", "general")
		}
		if err := env.app.Save(rec); err != nil {
			t.Fatalf("save %s: %v", spec.collection, err)
		}
		dimensionIDs[spec.collection] = int64(9001 + index)
	}
	savedExpense, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8501,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Dimension Vendor",
		Lines: []ledger.ExpenseLineInput{{
			AccountID: 8503, AmountCents: 1000,
			ClassID:    int64Ptr(dimensionIDs["classifications"]),
			LocationID: int64Ptr(dimensionIDs["locations"]),
			FundID:     int64Ptr(dimensionIDs["funds"]),
		}},
	})
	if err != nil {
		t.Fatalf("dimensioned expense: %v", err)
	}
	if len(savedExpense.Lines) != 1 || savedExpense.Lines[0].ClassID != dimensionIDs["classifications"] ||
		savedExpense.Lines[0].LocationID != dimensionIDs["locations"] || savedExpense.Lines[0].FundID != dimensionIDs["funds"] {
		t.Fatalf("dimensioned expense line = %+v", savedExpense.Lines)
	}
	if rec, err := env.app.FindRecordById(ledger.CollectionExpenses, savedExpense.RecordID); err != nil {
		t.Fatal(err)
	} else if err := env.app.Delete(rec); err != nil {
		t.Fatal(err)
	}

	// 2. Attachments fail closed.
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8501,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Receipt Vendor",
		AttachmentIDs:    []int64{42},
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8503, AmountCents: 1000}},
	}); err == nil {
		t.Fatal("expected attachments to stay refused")
	} else {
		assertExpenseFeatureLimitErr(t, err, ledger.ExpenseFeatureAttachments)
	}

	// 3. Mismatched CurrencyCode or FXRate on a home-currency payment account fail validation.
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8501,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "FX Currency Mismatch",
		CurrencyCode:     "USD",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8503, AmountCents: 1000}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("mismatched currency_code err = %v, want ErrInvalidDocument", err)
	}

	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8501,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Home FX Rate Vendor",
		FXRate:           "1.3500",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8503, AmountCents: 1000}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("home fx_rate err = %v, want ErrInvalidDocument", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 {
		t.Fatalf("rejected invalid drafts leaked expense records")
	}
}

// TestExpenseServiceForeignCurrencyPostingRoundingAndReversal verifies full
// foreign-currency expense parity: currency derivation from tenant payment
// account, category currency validation, stored rate precedence & locking at
// post (no network), exact half-away-from-zero conversion & rounding plug
// across multi-line and recoverable/non-recoverable tax legs, missing-rate &
// mid-tx rollback, foreign memos on all legs, persisted home total/rate, and
// exact atomic void reversal (including reconciliation lock protection).
func TestExpenseServiceForeignCurrencyPostingRoundingAndReversal(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	cadBank := insertBankRecTestAccount(t, env, env.company, 8701, "1000", "CAD Chequing", "asset", "bank", "debit", "")
	usdBank := insertBankRecTestAccount(t, env, env.company, 8702, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	usdCard := insertBankRecTestAccount(t, env, env.company, 8703, "2105", "USD Visa", "liability", "credit_card", "credit", "USD")
	eurCard := insertBankRecTestAccount(t, env, env.company, 8704, "2110", "EUR Visa", "liability", "credit_card", "credit", "EUR")
	expA := insertBankRecTestAccount(t, env, env.company, 8705, "6010", "Cloud Hosting", "expense", "expense", "debit", "")
	expB := insertBankRecTestAccount(t, env, env.company, 8706, "6020", "Software Tools", "expense", "expense", "debit", "")
	gstPay := insertBankRecTestAccount(t, env, env.company, 8707, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	pstPay := insertBankRecTestAccount(t, env, env.company, 8708, "2210", "PST Payable", "liability", "tax_payable", "credit", "")
	_ = cadBank
	_ = eurCard

	vendor := insertBillTestContact(t, env.app, companyID, 8711, "US Cloud Corp", true, false)
	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 8721, "State Revenue", gstPay.Id)
	bc := insertExpenseTestTaxAgency(t, env.app, companyID, 8722, "BC Finance", pstPay.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 8731, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 8732, bc.Id, "PST", "PST 7% Non-Rec", "7", "purchase_only", false, true)

	// 1. Category currency validation rules (grounded in StatementLineCurrencyGuard):
	//    - third-currency EUR account on USD payment account -> refused
	//    - USD account on CAD payment account -> refused
	//    - invalid FXRate -> refused with both ErrInvalidDocument and ErrInvalidExchangeRate
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702, // USD
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Cross Currency",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8704, AmountCents: 1000}}, // EUR
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("third-currency line account err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8701, // CAD
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Home To Foreign",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8703, AmountCents: 1000}}, // USD
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("foreign line account on home payment err = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Bad Rate",
		FXRate:           "-1.35",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8705, AmountCents: 1000}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) || !errors.Is(err, ledger.ErrInvalidExchangeRate) {
		t.Fatalf("negative fx_rate err = %v, want ErrInvalidDocument+ErrInvalidExchangeRate", err)
	}

	// 2. Missing rate fails closed on PostExpense with full rollback (only a future rate exists).
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.4000", "2026-06-20", "test-provider", time.Now().UTC()); err != nil {
		t.Fatalf("seed future shared rate: %v", err)
	}
	draft1, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702, // USD Chequing -> derives USD automatically
		Reference:        "US-100",
		ExpenseDate:      "2026-06-15",
		PayeeContactID:   int64Ptr(8711),
		Memo:             "June cloud + tools",
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 8705, Description: "API usage", AmountCents: 100, TaxCodeID: int64Ptr(8731)}, // 100 + 5 GST
			{AccountID: 8706, Description: "Seats", AmountCents: 300, TaxCodeID: int64Ptr(8731)},     // 300 + 15 GST
		},
	})
	if err != nil {
		t.Fatalf("save foreign draft1: %v", err)
	}
	if draft1.CurrencyCode != "USD" || draft1.FXRate != "" || draft1.HomeAmountCents != nil || draft1.AmountCents != 420 {
		t.Fatalf("unexpected foreign draft1: %+v", draft1)
	}

	var missingRateErr *ledger.MissingExchangeRateError
	_, err = svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: draft1.ID})
	if !errors.Is(err, ledger.ErrMissingExchangeRate) || !errors.As(err, &missingRateErr) ||
		missingRateErr.BaseCode != "USD" || missingRateErr.QuoteCode != "CAD" || missingRateErr.AsOf != "2026-06-15" {
		t.Fatalf("missing rate err = %v, want MissingExchangeRateError(USD->CAD on 2026-06-15)", err)
	}
	// Verify zero side effects from missing-rate failure.
	afterMissing, err := svc.GetExpense(ctx, env.actor, companyID, draft1.ID)
	if err != nil || afterMissing.Status != ledger.ExpenseStatusDraft || afterMissing.FXRate != "" || afterMissing.HomeAmountCents != nil || afterMissing.JournalEntryID != nil {
		t.Fatalf("missing rate mutated draft1: %+v err=%v", afterMissing, err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != 0 ||
		countAuditActions(t, env.app, companyID, "expense.posted") != 0 ||
		countCompanyOutbox(t, env.app, companyID) != 0 {
		t.Fatalf("missing rate leaked JE/audit/outbox rows")
	}

	// 3. Seed shared API rate (1.30) AND tenant manual override (1.335) on 2026-06-15.
	//    Tenant manual rate MUST win over shared API rate.
	//    Exact math at 1.335:
	//      - Total foreign = 420 USD -> payHome = round(420 * 1.335 = 560.7) = 561 CAD
	//      - Leg 0 (expA): 100 USD -> round(133.5) = 134 CAD
	//      - Leg 1 (expB): 300 USD -> round(400.5) = 401 CAD
	//      - Leg 2 (gstPay): 20 USD -> round(26.7) = 27 CAD
	//      - Raw leg sum = 134 + 401 + 27 = 562 -> plug = 561 - 562 = -1 on largest leg (expB: 401 -> 400)!
	//      - Final debits: 134 + 400 + 27 = 561 == CR usdBank 561.
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.3000", "2026-06-15", "test-provider", time.Now().UTC()); err != nil {
		t.Fatalf("seed shared rate: %v", err)
	}
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, companyID, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.33500000",
		RateDate:        "2026-06-15",
	}); err != nil {
		t.Fatalf("set tenant manual rate: %v", err)
	}

	// Verify atomic rollback on mid-tx outbox failure during foreign PostExpense.
	failOutbox := true
	env.app.OnRecordCreate(ledger.CollectionOutbox).BindFunc(func(e *core.RecordEvent) error {
		if failOutbox {
			return errors.New("injected foreign post outbox failure")
		}
		return e.Next()
	})
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{
		ExpenseID:      draft1.ID,
		IdempotencyKey: "fx-post-1",
	}); err == nil {
		t.Fatalf("expected foreign PostExpense to fail on injected outbox error")
	}
	failOutbox = false
	if cur, _ := svc.GetExpense(ctx, env.actor, companyID, draft1.ID); cur.Status != ledger.ExpenseStatusDraft || cur.FXRate != "" || cur.HomeAmountCents != nil {
		t.Fatalf("outbox rollback leaked foreign expense state: %+v", cur)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != 0 {
		t.Fatalf("outbox rollback leaked JE rows")
	}

	// Post succeeds and locks rate + home total + exact rounding plug!
	posted1, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{
		ExpenseID:      draft1.ID,
		IdempotencyKey: "fx-post-1",
	})
	if err != nil {
		t.Fatalf("PostExpense foreign draft1: %v", err)
	}
	if posted1.Status != ledger.ExpenseStatusPosted ||
		posted1.CurrencyCode != "USD" ||
		posted1.FXRate != "1.335" ||
		posted1.AmountCents != 420 ||
		posted1.HomeAmountCents == nil || *posted1.HomeAmountCents != 561 ||
		posted1.JournalEntryID == nil {
		t.Fatalf("unexpected posted1 FX result: %+v", posted1)
	}

	// Idempotent replay preserves exact FX fields.
	replayed1, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{
		ExpenseID:      draft1.ID,
		IdempotencyKey: "fx-post-1",
	})
	if err != nil || !replayed1.Replayed || replayed1.FXRate != "1.335" ||
		replayed1.HomeAmountCents == nil || *replayed1.HomeAmountCents != 561 {
		t.Fatalf("unexpected replayed1 FX result: %+v err=%v", replayed1, err)
	}

	exp1Rec := findExpenseRecordByPubID(t, env.app, companyID, posted1.ID)
	jLines1, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp1Rec.GetString("journal_entry")})
	if err != nil || len(jLines1) != 4 {
		t.Fatalf("expected 4 foreign JE lines, got %d err=%v", len(jLines1), err)
	}
	wantLines1 := []struct {
		acc      string
		dr, cr   int64
		fdr, fcr int64
		memo     string
	}{
		{expA.Id, 134, 0, 100, 0, "API usage"},
		{expB.Id, 400, 0, 300, 0, "Seats"},
		{gstPay.Id, 27, 0, 20, 0, "Input tax credit"},
		{usdBank.Id, 0, 561, 0, 420, "Expense US-100: June cloud + tools"},
	}
	for i, w := range wantLines1 {
		jl := jLines1[i]
		if jl.GetString("account") != w.acc ||
			jl.GetInt64("debit_cents") != w.dr ||
			jl.GetInt64("credit_cents") != w.cr ||
			jl.GetString("currency_code") != "USD" ||
			jl.GetString("fx_rate") != "1.335" ||
			jl.GetInt64("foreign_debit_cents") != w.fdr ||
			jl.GetInt64("foreign_credit_cents") != w.fcr ||
			jl.GetString("contact") != vendor.Id ||
			jl.GetString("memo") != w.memo {
			t.Fatalf("line %d mismatch: got acc=%q dr=%d cr=%d curr=%q rate=%q fdr=%d fcr=%d contact=%q memo=%q",
				i, jl.GetString("account"), jl.GetInt64("debit_cents"), jl.GetInt64("credit_cents"),
				jl.GetString("currency_code"), jl.GetString("fx_rate"),
				jl.GetInt64("foreign_debit_cents"), jl.GetInt64("foreign_credit_cents"),
				jl.GetString("contact"), jl.GetString("memo"))
		}
	}

	// 4. Tie-break +1 cent rounding plug with explicit draft FXRate override (1.334)
	//    + non-recoverable PST gross-up + same-currency USD Visa payment category:
	//    - Line 0 (expA): 100 USD, GST 5% = 5 USD -> 100 * 1.334 = 133.4 -> 133 CAD
	//    - Line 1 (expB): 100 USD, GST 5% = 5 USD -> 100 * 1.334 = 133.4 -> 133 CAD
	//    - Tax (gstPay): 10 USD -> 10 * 1.334 = 13.34 -> 13 CAD
	//    - Total foreign = 210 USD -> payHome = 210 * 1.334 = 280.14 -> 280 CAD
	//    - Raw sum = 133 + 133 + 13 = 279 -> +1 plug breaks tie in favor of earliest leg (expA -> 134)!
	tieDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Tie Plug Vendor",
		CurrencyCode:     "usd",      // lowercase matching payment account currency accepted
		FXRate:           "1.334000", // explicit draft override beats stored 1.335 rate
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 8705, Description: "First", AmountCents: 100, TaxCodeID: int64Ptr(8731)},
			{AccountID: 8706, Description: "Second", AmountCents: 100, TaxCodeID: int64Ptr(8731)},
		},
	})
	if err != nil {
		t.Fatalf("save tieDraft: %v", err)
	}
	if tieDraft.FXRate != "1.334" {
		t.Fatalf("tieDraft normalized FXRate = %q, want 1.334", tieDraft.FXRate)
	}
	tiePosted, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: tieDraft.ID})
	if err != nil {
		t.Fatalf("post tieDraft: %v", err)
	}
	if tiePosted.FXRate != "1.334" || tiePosted.HomeAmountCents == nil || *tiePosted.HomeAmountCents != 280 {
		t.Fatalf("unexpected tiePosted: %+v", tiePosted)
	}
	tieRec := findExpenseRecordByPubID(t, env.app, companyID, tiePosted.ID)
	tieJLines, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": tieRec.GetString("journal_entry")})
	if len(tieJLines) != 4 ||
		tieJLines[0].GetInt64("debit_cents") != 134 ||
		tieJLines[1].GetInt64("debit_cents") != 133 ||
		tieJLines[2].GetInt64("debit_cents") != 13 ||
		tieJLines[3].GetInt64("credit_cents") != 280 {
		t.Fatalf("tie-break plug failed: dr=(%d,%d,%d) cr=%d",
			tieJLines[0].GetInt64("debit_cents"), tieJLines[1].GetInt64("debit_cents"),
			tieJLines[2].GetInt64("debit_cents"), tieJLines[3].GetInt64("credit_cents"))
	}

	// 5. Same-currency category (paying USD Visa from USD Chequing) + non-recoverable PST gross-up.
	cardPayDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702, // USD Chequing
		ExpenseDate:      "2026-06-15",
		PayeeName:        "USD Card Paydown",
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 8703, Description: "Pay USD Visa", AmountCents: 1000, TaxCodeID: int64Ptr(8732)}, // +70 non-rec PST -> 1070 USD grossed up
		},
	})
	if err != nil {
		t.Fatalf("save same-currency category draft: %v", err)
	}
	cardPayPosted, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: cardPayDraft.ID})
	if err != nil {
		t.Fatalf("post same-currency category draft: %v", err)
	}
	// 1070 * 1.335 = 1428.45 -> 1428 CAD
	if cardPayPosted.HomeAmountCents == nil || *cardPayPosted.HomeAmountCents != 1428 {
		t.Fatalf("unexpected cardPayPosted: %+v", cardPayPosted)
	}
	cardPayRec := findExpenseRecordByPubID(t, env.app, companyID, cardPayPosted.ID)
	cardPayLines, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": cardPayRec.GetString("journal_entry")})
	if len(cardPayLines) != 2 ||
		cardPayLines[0].GetString("account") != usdCard.Id || cardPayLines[0].GetInt64("debit_cents") != 1428 || cardPayLines[0].GetInt64("foreign_debit_cents") != 1070 ||
		cardPayLines[1].GetString("account") != usdBank.Id || cardPayLines[1].GetInt64("credit_cents") != 1428 || cardPayLines[1].GetInt64("foreign_credit_cents") != 1070 {
		t.Fatalf("unexpected same-currency category JE lines: len=%d", len(cardPayLines))
	}

	// 6. Foreign line rounding to zero home cents fails closed without posting.
	zeroHomeDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8702,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Tiny Rate Vendor",
		FXRate:           "0.1",
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 8705, AmountCents: 1000}, // 100 home cents
			{AccountID: 8706, AmountCents: 1},    // 0.1 -> 0 home cents!
		},
	})
	if err != nil {
		t.Fatalf("save zeroHomeDraft: %v", err)
	}
	if _, err := svc.PostExpense(ctx, env.actor, companyID, ledger.PostExpenseInput{ExpenseID: zeroHomeDraft.ID}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("zero-home-cent leg err = %v, want ErrInvalidDocument", err)
	}

	// 7. Mutate the stored USD->CAD rate to 1.99 AFTER posting, then void posted1 on
	//    2026-06-18 (still using 2026-06-15's locked 1.335 rate, NOT 1.99!).
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, companyID, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.99",
		RateDate:        "2026-06-18",
	}); err != nil {
		t.Fatalf("update rate to 1.99: %v", err)
	}

	// Test atomic rollback on VoidExpense outbox failure first.
	failOutbox = true
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: posted1.ID,
		VoidDate:  "2026-06-18",
	}); err == nil {
		t.Fatalf("expected foreign VoidExpense to fail on injected outbox error")
	}
	failOutbox = false
	if cur, _ := svc.GetExpense(ctx, env.actor, companyID, posted1.ID); cur.Status != ledger.ExpenseStatusPosted || cur.ReversalJournalEntryID != nil {
		t.Fatalf("void rollback mutated posted1: %+v", cur)
	}

	voided1, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: posted1.ID,
		VoidDate:  "2026-06-18",
	})
	if err != nil {
		t.Fatalf("VoidExpense foreign posted1: %v", err)
	}
	if voided1.Status != ledger.ExpenseStatusVoid ||
		voided1.FXRate != "1.335" ||
		voided1.HomeAmountCents == nil || *voided1.HomeAmountCents != 561 ||
		voided1.ReversalJournalEntryID == nil {
		t.Fatalf("unexpected voided1 FX result: %+v", voided1)
	}

	rev1JE, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": companyID, "id": *voided1.ReversalJournalEntryID})
	if err != nil {
		t.Fatalf("load rev1 JE: %v", err)
	}
	rev1Lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": rev1JE.Id})
	if err != nil || len(rev1Lines) != 4 {
		t.Fatalf("load rev1 lines: len=%d err=%v", len(rev1Lines), err)
	}
	// Every reversing line MUST swap debit<->credit AND foreign_debit<->foreign_credit
	// while keeping the exact locked fx_rate "1.335" (including the plugged 400 leg!).
	for i, w := range wantLines1 {
		rl := rev1Lines[i]
		if rl.GetString("account") != w.acc ||
			rl.GetInt64("debit_cents") != w.cr ||
			rl.GetInt64("credit_cents") != w.dr ||
			rl.GetString("currency_code") != "USD" ||
			rl.GetString("fx_rate") != "1.335" ||
			rl.GetInt64("foreign_debit_cents") != w.fcr ||
			rl.GetInt64("foreign_credit_cents") != w.fdr ||
			rl.GetString("contact") != vendor.Id ||
			rl.GetString("memo") != w.memo {
			t.Fatalf("reversal line %d mismatch: got acc=%q dr=%d cr=%d curr=%q rate=%q fdr=%d fcr=%d",
				i, rl.GetString("account"), rl.GetInt64("debit_cents"), rl.GetInt64("credit_cents"),
				rl.GetString("currency_code"), rl.GetString("fx_rate"),
				rl.GetInt64("foreign_debit_cents"), rl.GetInt64("foreign_credit_cents"))
		}
	}

	// Void the other two posted foreign expenses as well -> every account's home
	// balance AND net foreign balance must return to exact 0!
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{ExpenseID: tiePosted.ID, VoidDate: "2026-06-18"}); err != nil {
		t.Fatalf("void tiePosted: %v", err)
	}
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{ExpenseID: cardPayPosted.ID, VoidDate: "2026-06-18"}); err != nil {
		t.Fatalf("void cardPayPosted: %v", err)
	}
	for _, acc := range []*core.Record{usdBank, usdCard, expA, expB, gstPay, pstPay} {
		reloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, acc.Id)
		if reloaded.GetInt64("balance_cents") != 0 {
			t.Fatalf("account %s home balance after voiding all foreign expenses = %d, want 0", acc.GetString("code"), reloaded.GetInt64("balance_cents"))
		}
		var netForeign int64
		if err := env.app.DB().NewQuery(`
			SELECT COALESCE(SUM(foreign_debit_cents - foreign_credit_cents), 0)
			FROM journal_lines
			WHERE company = {:c} AND account = {:a} AND is_posted = 1
		`).Bind(dbx.Params{"c": companyID, "a": acc.Id}).Row(&netForeign); err != nil {
			t.Fatalf("sum foreign balance for %s: %v", acc.GetString("code"), err)
		}
		if netForeign != 0 {
			t.Fatalf("account %s net foreign balance after voiding all foreign expenses = %d, want 0", acc.GetString("code"), netForeign)
		}
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if rep, err := audit.Verify(env.app, companyID); err != nil || !rep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", rep, err)
	}
}

// TestExpenseServiceIdempotencyAndAtomicRollback verifies idempotent replay and
// payload-clash rejection across Save/Post/Delete/Void plus full all-or-nothing
// rollback when mid-transaction audit or outbox writes fail.
func TestExpenseServiceIdempotencyAndAtomicRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8601, "1000", "Chequing", "asset", "bank", "debit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 8602, "6010", "Software", "expense", "expense", "debit", "")

	// 1. SaveExpense idempotency (replay + clash) and rollback on audit failure.
	saveIn := ledger.ExpenseInput{
		PaymentAccountID: 8601,
		ExpenseDate:      "2026-06-15",
		PayeeName:        "Idem Vendor",
		Reference:        "IDEM-1",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8602, Description: "License", AmountCents: 4200}},
		IdempotencyKey:   "exp-save-key-1",
	}

	failOutbox := false
	failAuditAction := ""
	env.app.OnRecordCreate(ledger.CollectionOutbox).BindFunc(func(e *core.RecordEvent) error {
		if failOutbox {
			return errors.New("injected expense outbox failure")
		}
		return e.Next()
	})
	env.app.OnRecordCreate(audit.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAuditAction != "" && e.Record.GetString("action") == failAuditAction {
			return errors.New("injected expense audit failure: " + failAuditAction)
		}
		return e.Next()
	})

	// Rollback on SaveExpense audit failure leaves zero expenses, lines, audits, or idempotency keys.
	failAuditAction = "expense.created"
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, saveIn); err == nil {
		t.Fatalf("expected SaveExpense to fail on injected audit error")
	}
	failAuditAction = ""
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenseLines, companyID) != 0 ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionCommandResults, companyID) != 0 {
		t.Fatalf("SaveExpense rollback leaked records")
	}

	// Now SaveExpense succeeds and replays idempotently.
	saved, err := svc.SaveExpense(ctx, env.actor, companyID, saveIn)
	if err != nil || saved.Replayed {
		t.Fatalf("SaveExpense first call: res=%+v err=%v", saved, err)
	}
	savedReplay, err := svc.SaveExpense(ctx, env.actor, companyID, saveIn)
	if err != nil || !savedReplay.Replayed || savedReplay.ID != saved.ID {
		t.Fatalf("SaveExpense replay: res=%+v err=%v", savedReplay, err)
	}
	clashSave := saveIn
	clashSave.Reference = "IDEM-DIFFERENT"
	if _, err := svc.SaveExpense(ctx, env.actor, companyID, clashSave); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("SaveExpense clash err = %v, want ErrV1IdempotencyClash", err)
	}

	// 2. PostExpense atomic rollback on outbox failure, then idempotent commit/replay/clash.
	postIn := ledger.PostExpenseInput{
		ExpenseID:      saved.ID,
		IdempotencyKey: "exp-post-key-1",
	}
	failOutbox = true
	if _, err := svc.PostExpense(ctx, env.actor, companyID, postIn); err == nil {
		t.Fatalf("expected PostExpense to fail on injected outbox error")
	}
	failOutbox = false
	if cur, _ := svc.GetExpense(ctx, env.actor, companyID, saved.ID); cur.Status != ledger.ExpenseStatusDraft || cur.JournalEntryID != nil {
		t.Fatalf("PostExpense rollback mutated expense: %+v", cur)
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id); r.GetInt64("balance_cents") != 0 {
		t.Fatalf("PostExpense rollback leaked bank balance: %d", r.GetInt64("balance_cents"))
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != 0 ||
		countAuditActions(t, env.app, companyID, "expense.posted") != 0 {
		t.Fatalf("PostExpense rollback leaked JE or audit rows")
	}

	posted, err := svc.PostExpense(ctx, env.actor, companyID, postIn)
	if err != nil || posted.Replayed || posted.Status != ledger.ExpenseStatusPosted {
		t.Fatalf("PostExpense commit: res=%+v err=%v", posted, err)
	}
	postedReplay, err := svc.PostExpense(ctx, env.actor, companyID, postIn)
	if err != nil || !postedReplay.Replayed || *postedReplay.JournalEntryID != *posted.JournalEntryID {
		t.Fatalf("PostExpense replay: res=%+v err=%v", postedReplay, err)
	}
	clashPost := postIn
	clashPost.ConfirmWarnings = true
	if _, err := svc.PostExpense(ctx, env.actor, companyID, clashPost); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("PostExpense clash err = %v, want ErrV1IdempotencyClash", err)
	}

	// 3. VoidExpense atomic rollback on outbox failure, then idempotent commit/replay/clash.
	voidIn := ledger.VoidExpenseInput{
		ExpenseID:      saved.ID,
		VoidDate:       "2026-06-20",
		IdempotencyKey: "exp-void-key-1",
	}
	failOutbox = true
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, voidIn); err == nil {
		t.Fatalf("expected VoidExpense to fail on injected outbox error")
	}
	failOutbox = false
	if cur, _ := svc.GetExpense(ctx, env.actor, companyID, saved.ID); cur.Status != ledger.ExpenseStatusPosted || cur.ReversalJournalEntryID != nil {
		t.Fatalf("VoidExpense rollback mutated expense: %+v", cur)
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, expAcc.Id); r.GetInt64("balance_cents") != 4200 {
		t.Fatalf("VoidExpense rollback leaked expense balance: %d", r.GetInt64("balance_cents"))
	}

	voided, err := svc.VoidExpense(ctx, env.actor, companyID, voidIn)
	if err != nil || voided.Replayed || voided.Status != ledger.ExpenseStatusVoid {
		t.Fatalf("VoidExpense commit: res=%+v err=%v", voided, err)
	}
	voidedReplay, err := svc.VoidExpense(ctx, env.actor, companyID, voidIn)
	if err != nil || !voidedReplay.Replayed || *voidedReplay.ReversalJournalEntryID != *voided.ReversalJournalEntryID {
		t.Fatalf("VoidExpense replay: res=%+v err=%v", voidedReplay, err)
	}
	clashVoid := voidIn
	clashVoid.VoidDate = "2026-06-21"
	if _, err := svc.VoidExpense(ctx, env.actor, companyID, clashVoid); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("VoidExpense clash err = %v, want ErrV1IdempotencyClash", err)
	}

	// 4. DeleteExpense atomic rollback on audit failure, then idempotent delete/replay/clash.
	d2, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 8601,
		ExpenseDate:      "2026-06-22",
		PayeeName:        "Draft To Delete",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 8602, AmountCents: 1500}},
	})
	if err != nil {
		t.Fatalf("save draft to delete: %v", err)
	}
	delIn := ledger.DeleteExpenseInput{
		ExpenseID:      d2.ID,
		IdempotencyKey: "exp-del-key-1",
	}
	failAuditAction = "expense.deleted"
	if _, err := svc.DeleteExpense(ctx, env.actor, companyID, delIn); err == nil {
		t.Fatalf("expected DeleteExpense to fail on injected audit error")
	}
	failAuditAction = ""
	if cur, err := svc.GetExpense(ctx, env.actor, companyID, d2.ID); err != nil || cur.ID != d2.ID {
		t.Fatalf("DeleteExpense rollback lost draft: %+v err=%v", cur, err)
	}

	delRes, err := svc.DeleteExpense(ctx, env.actor, companyID, delIn)
	if err != nil || delRes.Replayed || !delRes.Deleted {
		t.Fatalf("DeleteExpense commit: res=%+v err=%v", delRes, err)
	}
	// Replay succeeds cleanly even though the draft row is now gone!
	delReplay, err := svc.DeleteExpense(ctx, env.actor, companyID, delIn)
	if err != nil || !delReplay.Replayed || !delReplay.Deleted || delReplay.ID != d2.ID {
		t.Fatalf("DeleteExpense replay: res=%+v err=%v", delReplay, err)
	}
	clashDel := delIn
	clashDel.ExpenseID = saved.ID
	if _, err := svc.DeleteExpense(ctx, env.actor, companyID, clashDel); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("DeleteExpense clash err = %v, want ErrV1IdempotencyClash", err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if rep, err := audit.Verify(env.app, companyID); err != nil || !rep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", rep, err)
	}
}

func findBankLinePublicIDForEntry(t *testing.T, app core.App, companyID string, entryPubID int64, bankAccountRecID string) int64 {
	t.Helper()
	je, err := app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": entryPubID},
	)
	if err != nil {
		t.Fatalf("find JE %d: %v", entryPubID, err)
	}
	jl, err := app.FindFirstRecordByFilter(
		ledger.CollectionJournalLines,
		"company = {:c} && journal_entry = {:je} && account = {:acc}",
		dbx.Params{"c": companyID, "je": je.Id, "acc": bankAccountRecID},
	)
	if err != nil {
		t.Fatalf("find bank JL for JE %d: %v", entryPubID, err)
	}
	return int64(jl.GetFloat("public_id"))
}
