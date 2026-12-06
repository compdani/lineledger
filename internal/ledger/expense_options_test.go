package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestExpenseOptionsFiltersRetentionAndIsolation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	// Active selectable records.
	insertBankRecTestAccount(t, env, env.company, 9001, "1000", "Chequing", "asset", "bank", "debit", "")
	loan := insertBankRecTestAccount(t, env, env.company, 9003, "2780", "Shareholder Loan", "liability", "current_liability", "credit", "")
	loan.Set("use_for_expenses", true)
	env.save(loan, "loan")
	insertBankRecTestAccount(t, env, env.company, 9004, "1310", "Prepaid Insurance", "asset", "current_asset", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9006, "6020", "Supplies", "expense", "expense", "debit", "")
	insertExpenseTestPaymentMethod(t, env.app, companyID, 9101, "Amex", true)
	insertBillTestContact(t, env.app, companyID, 9201, "Acme Supplies", true, false)
	insertBillTestContact(t, env.app, companyID, 9203, "Zoe Employee", false, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 9301, "", "GST", "GST 5%", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 9302, "", "LEG", "Low-rate tax", "0.0500", "both", true, true)

	// Records on the draft that are deactivated/re-flagged after it is saved.
	oldBank := insertBankRecTestAccount(t, env, env.company, 9002, "1010", "Old Bank", "asset", "bank", "debit", "")
	oldExpenseAccount := insertBankRecTestAccount(t, env, env.company, 9005, "6010", "Old Supplies", "expense", "expense", "debit", "")
	oldMethod := insertExpenseTestPaymentMethod(t, env.app, companyID, 9102, "Visa Old", true)
	oldVendor := insertBillTestContact(t, env.app, companyID, 9202, "Old Vendor", true, false)
	retainedTax := insertExpenseTestTaxCode(t, env.app, companyID, 9303, "", "QST", "QST 9.975%", "9.975", "purchase_only", true, true)
	saleOnlyTax := insertExpenseTestTaxCode(t, env.app, companyID, 9304, "", "PST", "PST 7%", "7", "both", false, true)

	// Inactive, non-retained records and another tenant's records must not leak.
	inactiveBank := insertBankRecTestAccount(t, env, env.company, 9007, "1090", "Dormant Bank", "asset", "bank", "debit", "")
	inactiveExpenseAccount := insertBankRecTestAccount(t, env, env.company, 9008, "6030", "Dormant Supplies", "expense", "expense", "debit", "")
	inactiveMethod := insertExpenseTestPaymentMethod(t, env.app, companyID, 9103, "Dormant Card", true)
	inactiveVendor := insertBillTestContact(t, env.app, companyID, 9204, "Dormant Vendor", true, false)
	inactiveTax := insertExpenseTestTaxCode(t, env.app, companyID, 9305, "", "OLD", "Dormant Tax", "5", "both", true, true)
	insertBankRecTestAccount(t, env, env.other, 9901, "1000", "Other Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.other, 9905, "6010", "Other Supplies", "expense", "expense", "debit", "")
	insertBillTestContact(t, env.app, env.other.Id, 9903, "Other Vendor", true, false)
	insertExpenseTestTaxCode(t, env.app, env.other.Id, 9904, "", "OGST", "Other GST", "5", "both", true, true)

	draft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 9002,
		PaymentMethodID:  int64Ptr(9102),
		ExpenseDate:      "2026-06-10",
		PayeeContactID:   int64Ptr(9202),
		Lines: []ledger.ExpenseLineInput{
			{
				AccountID:          9005,
				AmountCents:        5000,
				TaxCodeID:          int64Ptr(9303),
				SecondaryTaxCodeID: int64Ptr(9304),
			},
		},
	})
	if err != nil {
		t.Fatalf("save draft for retention: %v", err)
	}

	// Deactivate/re-flag everything the draft already carries, mirroring edits
	// made after a draft was saved.
	oldBank.Set("is_active", false)
	env.save(oldBank, "old bank")
	oldExpenseAccount.Set("is_active", false)
	env.save(oldExpenseAccount, "old expense account")
	oldMethod.Set("is_active", false)
	env.save(oldMethod, "old method")
	oldVendor.Set("is_active", false)
	env.save(oldVendor, "old vendor")
	retainedTax.Set("is_active", false)
	env.save(retainedTax, "retained tax")
	saleOnlyTax.Set("applies_to", "sale_only")
	env.save(saleOnlyTax, "sale-only tax")

	inactiveBank.Set("is_active", false)
	env.save(inactiveBank, "inactive bank")
	inactiveExpenseAccount.Set("is_active", false)
	env.save(inactiveExpenseAccount, "inactive expense account")
	inactiveMethod.Set("is_active", false)
	env.save(inactiveMethod, "inactive method")
	inactiveVendor.Set("is_active", false)
	env.save(inactiveVendor, "inactive vendor")
	inactiveTax.Set("is_active", false)
	env.save(inactiveTax, "inactive tax")

	options, err := svc.GetExpenseOptions(ctx, env.actor, companyID, draft.ID)
	if err != nil {
		t.Fatalf("GetExpenseOptions with draft: %v", err)
	}
	if options.CurrencyCode != "CAD" {
		t.Fatalf("currency_code = %q, want CAD", options.CurrencyCode)
	}
	if _, err := time.Parse(time.DateOnly, options.Today); err != nil {
		t.Fatalf("today = %q is not a date: %v", options.Today, err)
	}
	assertExpenseOptionIDs(t, "payment accounts", expenseOptionAccountIDs(options.PaymentAccounts), []int64{9001, 9002, 9003})
	assertExpenseOptionIDs(t, "line accounts", expenseOptionAccountIDs(options.LineAccounts), []int64{9001, 9004, 9003, 9005, 9006})
	assertExpenseOptionIDs(t, "payment methods", expenseOptionPaymentMethodIDs(options.PaymentMethods), []int64{9101, 9102})
	assertExpenseOptionIDs(t, "payees", expenseOptionPayeeIDs(options.Payees), []int64{9201, 9202, 9203})
	assertExpenseOptionIDs(t, "tax codes", expenseOptionTaxCodeIDs(options.TaxCodes), []int64{9301, 9302, 9304, 9303})

	if options.PaymentAccounts[1].Active {
		t.Fatalf("retained inactive payment account reported active: %+v", options.PaymentAccounts[1])
	}
	if options.LineAccounts[3].Active {
		t.Fatalf("retained inactive line account reported active: %+v", options.LineAccounts[3])
	}
	if options.PaymentMethods[1].Active {
		t.Fatalf("retained inactive payment method reported active: %+v", options.PaymentMethods[1])
	}
	if options.Payees[1].Active {
		t.Fatalf("retained inactive payee reported active: %+v", options.Payees[1])
	}
	if rate := expenseOptionTaxRate(options.TaxCodes, 9302); rate != "0.05" {
		t.Fatalf("rate_percent = %q, want 0.05", rate)
	}
	if missingRate := expenseOptionTaxRate(options.TaxCodes, 9303); missingRate != "9.975" {
		t.Fatalf("retained rate_percent = %q, want 9.975", missingRate)
	}
	if saleOnly := expenseOptionTaxCodeByID(options.TaxCodes, 9304); saleOnly == nil || saleOnly.Active != true || saleOnly.IsRecoverable {
		t.Fatalf("retained sale-only tax = %+v", saleOnly)
	}
	if retained := expenseOptionTaxCodeByID(options.TaxCodes, 9303); retained == nil || retained.Active {
		t.Fatalf("retained inactive tax = %+v", retained)
	}

	// Cross-tenant records and all inactive non-retained records stay out.
	for _, leaked := range []int64{9007, 9008, 9901, 9905} {
		if containsExpenseOptionID(expenseOptionAccountIDs(options.PaymentAccounts), leaked) ||
			containsExpenseOptionID(expenseOptionAccountIDs(options.LineAccounts), leaked) {
			t.Fatalf("account %d leaked into options", leaked)
		}
	}
	for _, leaked := range []int64{9103} {
		if containsExpenseOptionID(expenseOptionPaymentMethodIDs(options.PaymentMethods), leaked) {
			t.Fatalf("payment method %d leaked into options", leaked)
		}
	}
	for _, leaked := range []int64{9204, 9903} {
		if containsExpenseOptionID(expenseOptionPayeeIDs(options.Payees), leaked) {
			t.Fatalf("payee %d leaked into options", leaked)
		}
	}
	for _, leaked := range []int64{9305, 9904} {
		if containsExpenseOptionID(expenseOptionTaxCodeIDs(options.TaxCodes), leaked) {
			t.Fatalf("tax code %d leaked into options", leaked)
		}
	}

	activeOnly, err := svc.GetExpenseOptions(ctx, env.actor, companyID, 0)
	if err != nil {
		t.Fatalf("GetExpenseOptions without draft: %v", err)
	}
	assertExpenseOptionIDs(t, "active payment accounts", expenseOptionAccountIDs(activeOnly.PaymentAccounts), []int64{9001, 9003})
	assertExpenseOptionIDs(t, "active line accounts", expenseOptionAccountIDs(activeOnly.LineAccounts), []int64{9001, 9004, 9003, 9006})
	assertExpenseOptionIDs(t, "active payment methods", expenseOptionPaymentMethodIDs(activeOnly.PaymentMethods), []int64{9101})
	assertExpenseOptionIDs(t, "active payees", expenseOptionPayeeIDs(activeOnly.Payees), []int64{9201, 9203})
	assertExpenseOptionIDs(t, "active tax codes", expenseOptionTaxCodeIDs(activeOnly.TaxCodes), []int64{9301, 9302})
	if activeOnly.CurrencyCode != "CAD" || activeOnly.Today == "" {
		t.Fatalf("active-only metadata = %+v", activeOnly)
	}

	// Missing, malformed, foreign, and soft-deleted ids all fail uniformly.
	foreignDraft, err := svc.SaveExpense(ctx, env.otherActor, env.other.Id, ledger.ExpenseInput{
		PaymentAccountID: 9901,
		ExpenseDate:      "2026-06-10",
		PayeeName:        "Other Vendor",
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 9905, AmountCents: 1000},
		},
	})
	if err != nil {
		t.Fatalf("save other-tenant draft: %v", err)
	}
	deletedDraft, err := svc.SaveExpense(ctx, env.actor, companyID, ledger.ExpenseInput{
		PaymentAccountID: 9001,
		ExpenseDate:      "2026-06-11",
		PayeeName:        "Soon Deleted",
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 9006, AmountCents: 1000},
		},
	})
	if err != nil {
		t.Fatalf("save deleted draft: %v", err)
	}
	deletedRec, err := env.app.FindRecordById(ledger.CollectionExpenses, deletedDraft.RecordID)
	if err != nil {
		t.Fatalf("find deleted draft: %v", err)
	}
	deletedRec.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedRec); err != nil {
		t.Fatalf("soft-delete draft: %v", err)
	}

	for name, id := range map[string]int64{
		"missing":      999999,
		"foreign":      foreignDraft.ID,
		"soft-deleted": deletedDraft.ID,
		"negative":     -1,
		"overflow":     ledger.MaxSafeCents + 1,
	} {
		if _, err := svc.GetExpenseOptions(ctx, env.actor, companyID, id); !errors.Is(err, ledger.ErrExpenseNotFound) {
			t.Fatalf("%s expense id err = %v, want ErrExpenseNotFound", name, err)
		}
	}

	// Uniform authorization: same options require live Purchasing read access.
	if _, err := svc.GetExpenseOptions(ctx, nil, companyID, 0); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor err = %v, want ErrInvalidActor", err)
	}
	bankingStaff := env.createStaff("options.banking@example.test")
	env.acceptLegal(bankingStaff)
	env.addMembership(env.company, bankingStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingPrincipal := env.principal(bankingStaff, env.company)
	if _, err := svc.GetExpenseOptions(ctx, bankingPrincipal, companyID, 0); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only err = %v, want ErrSectionForbidden", err)
	}
	purchasesRead, err := access.NewAPIKeyPrincipal(env.app, "key-options-read", companyID, []string{"purchases:read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetExpenseOptions(ctx, purchasesRead, companyID, 0); err != nil {
		t.Fatalf("purchases:read read options: %v", err)
	}
	purchasesWrite, err := access.NewAPIKeyPrincipal(env.app, "key-options-write", companyID, []string{"purchases:write"})
	if err != nil {
		t.Fatal(err)
	}
	// Write scopes imply the matching read scope.
	if _, err := svc.GetExpenseOptions(ctx, purchasesWrite, companyID, 0); err != nil {
		t.Fatalf("purchases:write read options: %v", err)
	}
	bankingWrite, err := access.NewAPIKeyPrincipal(env.app, "key-options-banking", companyID, []string{"banking:write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetExpenseOptions(ctx, bankingWrite, companyID, 0); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("banking:write read options err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.GetExpenseOptions(ctx, env.actor, env.other.Id, 0); err == nil {
		t.Fatal("owner of another tenant unexpectedly read options")
	}
}

func expenseOptionAccountIDs(items []ledger.ExpenseOptionAccount) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func expenseOptionPaymentMethodIDs(items []ledger.ExpenseOptionPaymentMethod) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func expenseOptionPayeeIDs(items []ledger.ExpenseOptionPayee) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func expenseOptionTaxCodeIDs(items []ledger.ExpenseOptionTaxCode) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func expenseOptionTaxCodeByID(items []ledger.ExpenseOptionTaxCode, id int64) *ledger.ExpenseOptionTaxCode {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func expenseOptionTaxRate(items []ledger.ExpenseOptionTaxCode, id int64) string {
	if item := expenseOptionTaxCodeByID(items, id); item != nil {
		return item.RatePercent
	}
	return ""
}

func containsExpenseOptionID(items []int64, id int64) bool {
	for _, item := range items {
		if item == id {
			return true
		}
	}
	return false
}

func assertExpenseOptionIDs(t *testing.T, label string, got, want []int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s ids = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s ids = %v, want %v", label, got, want)
		}
	}
}
