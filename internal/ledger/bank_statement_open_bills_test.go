package ledger_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestListBankStatementLineOpenBillsEligibilityAndBalances(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9201, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9202, "6000", "Operating Expenses", "expense", "expense", "debit", "")
	insertSystemControlAccount(t, env.app, env.company, 9203, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	insertSystemControlAccount(t, env.app, env.company, 9204, "2300", "Employee Reimbursements Payable", "liability", "current_liability", "credit")

	insertBillTestContact(t, env.app, companyID, 9211, "Both Vendor", true, true)
	insertBillTestContact(t, env.app, companyID, 9212, "Other Vendor", true, false)
	insertBillTestContact(t, env.app, companyID, 9213, "Employee Only", false, true)
	insertBillTestContact(t, env.app, companyID, 9214, "No Role", false, false)

	// Open bills in due-date order for the explicit payee, including a partially
	// paid vendor bill and an employee reimbursement for the same contact.
	openBill := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9202, "OPEN-100", "2026-07-01", 10000)
	partialBill := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9202, "PART-200", "2026-07-02", 20000)
	reimbursementBill := createAndPostBill(t, svc, env.actor, companyID, 9211, "employee_reimbursement", 9202, "REIMB-75", "2026-07-03", 7500)

	// Fully paid and draft bills are not open; another payee's bill is out of scope.
	paidBill := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9202, "PAID-40", "2026-07-04", 4000)
	draftBill, err := svc.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
		ContactID: 9211, BillType: "vendor", BillNo: "DRAFT-30", BillDate: "2026-07-05", DueDate: "2026-07-05",
		Lines: []ledger.DocumentLineInput{{AccountID: 9202, Quantity: "1", UnitPriceCents: 3000}},
	})
	if err != nil {
		t.Fatalf("SaveBill draft: %v", err)
	}
	otherBill := createAndPostBill(t, svc, env.actor, companyID, 9212, "vendor", 9202, "OTHER-50", "2026-07-06", 5000)
	employeeBill := createAndPostBill(t, svc, env.actor, companyID, 9213, "employee_reimbursement", 9202, "EMP-25", "2026-07-07", 2500)
	deletedBill := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9202, "DELETED-10", "2026-07-08", 1000)
	deletedRec := findBillRecordByPubID(t, env.app, companyID, deletedBill.ID)
	deletedRec.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedRec); err != nil {
		t.Fatalf("soft-delete bill: %v", err)
	}

	postPartialPayment := func(bill ledger.BillResult, amount ledger.Cents, date string) {
		t.Helper()
		draft, err := svc.SaveBillPayment(ctx, env.actor, companyID, ledger.BillPaymentInput{
			ContactID:         bill.ContactID,
			PaymentType:       bill.BillType,
			PaymentDate:       date,
			PaidFromAccountID: 9201,
			AmountCents:       amount,
			Applications:      []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: amount}},
		})
		if err != nil {
			t.Fatalf("SaveBillPayment %s: %v", bill.BillNo, err)
		}
		if _, err := svc.PostBillPayment(ctx, env.actor, companyID, draft.ID); err != nil {
			t.Fatalf("PostBillPayment %s: %v", bill.BillNo, err)
		}
	}
	postPartialPayment(partialBill, 5000, "2026-07-08")
	postPartialPayment(paidBill, 4000, "2026-07-09")

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9201, "open-bills.csv",
		"Date,Description,Amount\n"+
			"2026-07-10,PAY BOTH VENDOR,-100.00\n"+
			"2026-07-11,CUSTOMER PAYMENT,50.00\n",
		true,
	)
	if len(commitRes.Import.Lines) != 2 {
		t.Fatalf("expected two committed lines, got %+v", commitRes.Import.Lines)
	}
	var outflowLine, inflowLine ledger.BankStatementLineResult
	for _, line := range commitRes.Import.Lines {
		if line.AmountCents < 0 {
			outflowLine = line
		} else {
			inflowLine = line
		}
	}
	if outflowLine.ID == 0 || inflowLine.ID == 0 {
		t.Fatalf("missing committed outflow/inflow lines: %+v", commitRes.Import.Lines)
	}

	// The list must not touch bills, payments, journals, or outbox rows.
	journalBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	journalLineBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID)
	paymentsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID)
	applicationsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPaymentApplications, companyID)
	outboxBefore := countCompanyOutbox(t, env.app, companyID)

	assertIDs := func(label string, got []ledger.BankStatementOpenBillResult, want ...int64) {
		t.Helper()
		ids := make([]int64, len(got))
		for i, bill := range got {
			ids[i] = bill.ID
		}
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("%s ids = %v, want %v (rows=%+v)", label, ids, want, got)
		}
	}

	vendorBills, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 9211)
	if err != nil {
		t.Fatalf("list vendor bills: %v", err)
	}
	assertIDs("both vendor", vendorBills, openBill.ID, partialBill.ID, reimbursementBill.ID)
	if vendorBills[0] != (ledger.BankStatementOpenBillResult{
		ID: openBill.ID, BillNo: "OPEN-100", BillType: "vendor", DueDate: "2026-07-01", OpenBalanceCents: 10000,
	}) {
		t.Fatalf("unexpected open bill row: %+v", vendorBills[0])
	}
	if vendorBills[1].OpenBalanceCents != 15000 || vendorBills[1].BillType != "vendor" {
		t.Fatalf("partial bill should expose live 150.00 open balance: %+v", vendorBills[1])
	}
	if vendorBills[2].BillType != "employee_reimbursement" || vendorBills[2].OpenBalanceCents != 7500 {
		t.Fatalf("unexpected reimbursement row: %+v", vendorBills[2])
	}
	for _, bill := range vendorBills {
		if bill.ID == paidBill.ID || bill.ID == draftBill.ID || bill.ID == otherBill.ID || bill.ID == employeeBill.ID || bill.ID == deletedBill.ID {
			t.Fatalf("ineligible bill leaked into payee list: %+v", bill)
		}
	}

	employeeBills, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 9213)
	if err != nil {
		t.Fatalf("list employee bills: %v", err)
	}
	assertIDs("employee only", employeeBills, employeeBill.ID)

	otherVendorBills, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 9212)
	if err != nil {
		t.Fatalf("list other vendor bills: %v", err)
	}
	assertIDs("other vendor", otherVendorBills, otherBill.ID)

	noRoleBills, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 9214)
	if err != nil {
		t.Fatalf("list no-role contact: %v", err)
	}
	if len(noRoleBills) != 0 {
		t.Fatalf("no-role contact should have no eligible bills: %+v", noRoleBills)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 0); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("missing payee error = %v, want ErrInvalidBankStatementImport", err)
	}

	// A non-outflow line cannot settle bills.
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, inflowLine.ID, 9211); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("inflow line error = %v, want ErrInvalidBankStatementImport", err)
	}

	// Staged imports remain zero-posting and have no bill selector.
	staged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9201, "staged-open-bills.csv",
		"Date,Description,Amount\n2026-07-20,NOT COMMITTED,-10.00\n")
	if len(staged.Lines) != 1 {
		t.Fatalf("staged import lines = %+v", staged.Lines)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, staged.Lines[0].ID, 9211); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("staged line error = %v, want ErrBankStatementImportConflict", err)
	}

	// Live Banking reads are allowed; other sections are not.
	bankingStaff := env.createStaff("open-bills-banking@example.test")
	env.acceptLegal(bankingStaff)
	env.addMembership(env.company, bankingStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingPrincipal := env.principal(bankingStaff, env.company)
	if _, err := svc.ListBankStatementLineOpenBills(ctx, bankingPrincipal, companyID, outflowLine.ID, 9211); err != nil {
		t.Fatalf("banking-only staff list: %v", err)
	}

	vendorsStaff := env.createStaff("open-bills-vendors@example.test")
	env.acceptLegal(vendorsStaff)
	env.addMembership(env.company, vendorsStaff, auth.RoleCustom, []auth.Section{auth.SectionVendors})
	vendorsPrincipal := env.principal(vendorsStaff, env.company)
	if _, err := svc.ListBankStatementLineOpenBills(ctx, vendorsPrincipal, companyID, outflowLine.ID, 9211); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("vendors-only staff error = %v, want ErrSectionForbidden", err)
	}

	bankingReadKey, err := access.NewAPIKeyPrincipal(env.app, "open-bills-banking-read", companyID, []string{"banking:read"})
	if err != nil {
		t.Fatalf("create banking:read key: %v", err)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, bankingReadKey, companyID, outflowLine.ID, 9211); err != nil {
		t.Fatalf("banking:read key list: %v", err)
	}
	billsReadKey, err := access.NewAPIKeyPrincipal(env.app, "open-bills-bills-read", companyID, []string{"bills:read"})
	if err != nil {
		t.Fatalf("create bills:read key: %v", err)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, billsReadKey, companyID, outflowLine.ID, 9211); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("bills:read key error = %v, want ErrPermissionDenied", err)
	}

	// Cross-tenant statement lines, contacts, and calls by a foreign principal
	// stay isolated.
	insertBankRecTestAccount(t, env, env.other, 9291, "1000", "Other Bank", "asset", "bank", "debit", "")
	otherCommit := stageMatchAndCommitCSV(t, svc, env.otherActor, env.other.Id, 9291, "other-open-bills.csv",
		"Date,Description,Amount\n2026-07-10,OTHER COMPANY,-10.00\n", true)
	if len(otherCommit.Import.Lines) != 1 {
		t.Fatalf("other company lines = %+v", otherCommit.Import.Lines)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, otherCommit.Import.Lines[0].ID, 9211); !errors.Is(err, ledger.ErrBankStatementLineNotFound) {
		t.Fatalf("cross-tenant line error = %v, want ErrBankStatementLineNotFound", err)
	}
	insertBillTestContact(t, env.app, env.other.Id, 9299, "Other Contact", true, false)
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.actor, companyID, outflowLine.ID, 9299); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("cross-tenant contact error = %v, want ErrInvalidBankStatementImport", err)
	}
	if _, err := svc.ListBankStatementLineOpenBills(ctx, env.otherActor, companyID, outflowLine.ID, 9211); err == nil {
		t.Fatal("foreign principal must not list another tenant's statement bills")
	}

	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID); got != journalBefore {
		t.Fatalf("journal entries changed by read-only list: %d -> %d", journalBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID); got != journalLineBefore {
		t.Fatalf("journal lines changed by read-only list: %d -> %d", journalLineBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID); got != paymentsBefore {
		t.Fatalf("bill payments changed by read-only list: %d -> %d", paymentsBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPaymentApplications, companyID); got != applicationsBefore {
		t.Fatalf("bill payment applications changed by read-only list: %d -> %d", applicationsBefore, got)
	}
	if got := countCompanyOutbox(t, env.app, companyID); got != outboxBefore {
		t.Fatalf("outbox changed by read-only list: %d -> %d", outboxBefore, got)
	}
}
