package postingtest

import (
	"errors"
	"fmt"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func payrollReviewStaff(t *testing.T, env *parityEnv) *access.Principal {
	t.Helper()
	actor, err := env.policy.ResolvePrincipal(env.app, env.owner)
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func countDocumentContacts(t *testing.T, env *parityEnv, name string) int64 {
	t.Helper()
	count, err := env.app.CountRecords(ledger.CollectionContacts, dbx.HashExp{"company": env.company.Id, "display_name": name})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestTypedDocumentContactsRequireAStaffSession(t *testing.T) {
	env := newParityEnv(t)
	constructors := map[string]func() (*access.Principal, error){
		"API key": func() (*access.Principal, error) {
			return access.NewAPIKeyPrincipal(env.app, "document-key", env.company.Id, []string{"purchases:write"})
		},
		"AI app": func() (*access.Principal, error) {
			return access.NewIntegrationPrincipal(env.app, "document-app", env.company.Id, []string{"purchases:write"})
		},
	}
	for name, principal := range constructors {
		t.Run(name, func(t *testing.T) {
			actor, err := principal()
			if err != nil {
				t.Fatal(err)
			}
			input := ledger.ExpenseInput{
				ExpenseDate: "2026-05-01", PaymentAccountID: env.bank.GetInt64("public_id"),
				PayeeName: "Permitted free-text payee",
				Lines:     []ledger.ExpenseLineInput{{AccountID: env.expense.GetInt64("public_id"), AmountCents: 1000}},
			}
			if _, err := env.service.SaveExpense(t.Context(), actor, env.company.Id, input); err != nil {
				t.Fatalf("machine principal must otherwise be authorized for expenses: %v", err)
			}
			input.NewPayeeName = name + " forbidden payee"
			if _, err := env.service.SaveExpense(t.Context(), actor, env.company.Id, input); !errors.Is(err, access.ErrAudienceForbidden) {
				t.Fatalf("inline payee returned %v, want forbidden audience", err)
			}
			if countDocumentContacts(t, env, input.NewPayeeName) != 0 {
				t.Fatal("machine save left an inline contact")
			}
		})
	}
}

func TestPayeeQuickAddUsesAnExactUncappedCompanyNameMatch(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	for i := range 25 {
		env.contact(int64(20100+i), fmt.Sprintf("Literal AA%d", i), map[string]any{"is_vendor": true})
	}
	roles := map[string]any{"is_vendor": true, "account_no": "V-34"}
	env.contact(20125, "Literal %_Ä", roles, env.other)
	inactive := env.contact(20126, "Literal %_Ä", roles)
	inactive.Set("is_active", false)
	if err := env.app.Save(inactive); err != nil {
		t.Fatal(err)
	}
	matching := env.contact(20127, "Literal %_Ä", roles)
	input := ledger.ExpenseInput{
		ExpenseDate: "2026-05-01", PaymentAccountID: env.bank.GetInt64("public_id"),
		NewPayeeName: "literal %_ä",
		Lines:        []ledger.ExpenseLineInput{{AccountID: env.expense.GetInt64("public_id"), AmountCents: 1000}},
	}
	result, err := env.service.SaveExpense(t.Context(), actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionExpenses, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": result.ID})
	if err != nil || record.GetString("payee_contact") != matching.Id || record.GetString("memo") != "V-34" {
		t.Fatalf("expense did not select the exact active payee and memo: %v, %v", record, err)
	}
	if countDocumentContacts(t, env, input.NewPayeeName) != 0 {
		t.Fatal("quick add duplicated the payable name")
	}
}

func TestTypedDocumentContactReplayHashesTheOriginalName(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	const name = "First Replay Contact"
	check := func(label, name string, save func(string) (int64, error)) {
		t.Run(label, func(t *testing.T) {
			before := countDocumentContacts(t, env, name)
			id, err := save(name)
			if err != nil {
				t.Fatal(err)
			}
			replayed, err := save(name)
			if err != nil || replayed != id {
				t.Fatalf("replay = (%d, %v), want original %d", replayed, err, id)
			}
			if _, err := save(name + " "); err == nil {
				t.Fatal("a different typed name reused the same key")
			}
			if count := countDocumentContacts(t, env, name); count != before+1 {
				t.Fatalf("first save and replays added %d contacts, want 1", count-before)
			}
		})
	}
	check("journal command", name, func(name string) (int64, error) {
		result, err := env.service.Execute(t.Context(), actor, env.company.Id, ledger.Command{
			Action: ledger.ActionCreateDraft, Date: "2026-05-01", IdempotencyKey: "review-journal-command",
			Lines: []ledger.LineInput{
				{AccountID: env.ar.GetInt64("public_id"), DebitCents: 1000, NewContactName: name},
				{AccountID: env.income.GetInt64("public_id"), CreditCents: 1000},
			},
		})
		return result.EntryID, err
	})
	check("V1 journal", name, func(name string) (int64, error) {
		result, err := env.service.V1CreateJournalEntry(t.Context(), actor, env.company.Id, ledger.V1JournalSaveInput{
			EntryDate: "2026-05-01", IdempotencyKey: "review-v1-journal",
			Lines: []ledger.V1JournalLineInput{
				{AccountID: env.ar.GetInt64("public_id"), DebitCents: 1000, NewContactName: name},
				{AccountID: env.income.GetInt64("public_id"), CreditCents: 1000},
			},
		})
		return result.EntryID, err
	})
	check("sales order", name, func(name string) (int64, error) {
		result, err := env.service.SaveSalesOrder(t.Context(), actor, env.company.Id, ledger.SalesOrderInput{
			OrderDate: "2026-05-01", IdempotencyKey: "review-sales-order", NewContactName: name,
			Lines: []ledger.SalesOrderLineInput{{AccountID: env.income.GetInt64("public_id"), Quantity: "1", UnitPriceCents: 1000}},
		})
		return result.ID, err
	})

	check("bill", name, func(name string) (int64, error) {
		result, err := env.service.SaveBill(t.Context(), actor, env.company.Id, ledger.BillInput{
			BillDate: "2026-05-01", DueDate: "2026-05-01", IdempotencyKey: "review-bill", NewContactName: name,
			Lines: []ledger.DocumentLineInput{{AccountID: env.expense.GetInt64("public_id"), Quantity: "1", UnitPriceCents: 1000}},
		})
		return result.ID, err
	})
	check("purchase order", name, func(name string) (int64, error) {
		result, err := env.service.SavePurchaseOrder(t.Context(), actor, env.company.Id, ledger.PurchaseOrderInput{
			PODate: "2026-05-01", IdempotencyKey: "review-purchase-order", NewContactName: name,
			Lines: []ledger.PurchaseOrderLineInput{{AccountID: env.expense.GetInt64("public_id"), Quantity: "1", UnitPriceCents: 1000}},
		})
		return result.ID, err
	})
	check("vendor credit", name, func(name string) (int64, error) {
		result, err := env.service.SaveVendorCredit(t.Context(), actor, env.company.Id, ledger.VendorCreditInput{
			CreditDate: "2026-05-01", IdempotencyKey: "review-vendor-credit", NewContactName: name,
			Lines: []ledger.VendorCreditLineInput{{AccountID: env.expense.GetInt64("public_id"), Quantity: "1", UnitPriceCents: 1000}},
		})
		return result.ID, err
	})
	check("customer receipt", name, func(name string) (int64, error) {
		result, err := env.service.SaveCustomerReceipt(t.Context(), actor, env.company.Id, ledger.CustomerReceiptInput{
			ReceiptDate: "2026-05-01", IdempotencyKey: "review-customer-receipt", NewContactName: name,
			AmountCents: 1000, DepositToAccountID: env.bank.GetInt64("public_id"),
		})
		return result.ID, err
	})

	// Payee quick-add shares the first result while hashing the user's input,
	// even though a new request with the second name would reuse the payee.
	check("expense", "Expense "+name, func(name string) (int64, error) {
		result, err := env.service.SaveExpense(t.Context(), actor, env.company.Id, ledger.ExpenseInput{
			ExpenseDate: "2026-05-01", IdempotencyKey: "review-expense", NewPayeeName: name,
			PaymentAccountID: env.bank.GetInt64("public_id"),
			Lines:            []ledger.ExpenseLineInput{{AccountID: env.expense.GetInt64("public_id"), AmountCents: 1000}},
		})
		return result.ID, err
	})
}

func TestDocumentPickerRejectsBothSelectedAndTyped(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	const name = "Refused duplicate selection"
	payeeID := env.vendor.GetInt64("public_id")
	_, err := env.service.SaveExpense(t.Context(), actor, env.company.Id, ledger.ExpenseInput{
		ExpenseDate: "2026-05-01", PaymentAccountID: env.bank.GetInt64("public_id"),
		PayeeContactID: &payeeID, NewPayeeName: name,
		Lines: []ledger.ExpenseLineInput{{AccountID: env.expense.GetInt64("public_id"), AmountCents: 1000}},
	})
	if !errors.Is(err, ledger.ErrInvalidDocument) || countDocumentContacts(t, env, name) != 0 {
		t.Fatalf("selected and typed payee = %v", err)
	}
}

func TestStaleJournalEditLeavesNoTypedContact(t *testing.T) {
	env := newParityEnv(t)
	actor := payrollReviewStaff(t, env)
	command := ledger.Command{
		Action: ledger.ActionCreateDraft, Date: "2026-05-01",
		Lines: []ledger.LineInput{
			{AccountID: env.ar.GetInt64("public_id"), DebitCents: 1000, ContactID: env.customer.GetInt64("public_id")},
			{AccountID: env.income.GetInt64("public_id"), CreditCents: 1000},
		},
	}
	result, err := env.service.Execute(t.Context(), actor, env.company.Id, command)
	if err != nil {
		t.Fatal(err)
	}
	command.Action, command.EntryID, command.Revision = ledger.ActionUpdate, result.EntryID, result.Revision
	if _, err := env.service.Execute(t.Context(), actor, env.company.Id, command); err != nil {
		t.Fatal(err)
	}
	const name = "Stale journal contact"
	command.Lines[0].ContactID = 0
	command.Lines[0].NewContactName = name
	if _, err := env.service.Execute(t.Context(), actor, env.company.Id, command); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("stale journal edit = %v", err)
	}
	if countDocumentContacts(t, env, name) != 0 {
		t.Fatal("stale edit left a typed contact")
	}
}

func TestStaffTimeOffRequestEditRequiresPayrollStaff(t *testing.T) {
	env := newParityEnv(t)
	staff := payrollReviewStaff(t, env)
	policy := env.record("time_off_policies", map[string]any{
		"company": env.company.Id, "public_id": 75, "name": "Sick", "code": "sick", "category": "sick",
		"unit": "hours", "accrual_method": "manual", "is_active": true,
	})
	input := ledger.TimeOffRequestInput{
		ContactID: env.employee.GetInt64("public_id"), TimeOffPolicyID: policy.GetInt64("public_id"),
		StartDate: "2026-05-04", EndDate: "2026-05-04", HoursPerDay: "8",
	}
	result, err := env.service.SaveTimeOffRequest(t.Context(), staff, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	input.ID, input.Note = result.ID, "must never be saved"
	key, err := access.NewAPIKeyPrincipal(env.app, "payroll-key", env.company.Id, []string{"payroll:write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.SaveTimeOffRequest(t.Context(), key, env.company.Id, input); !errors.Is(err, access.ErrAudienceForbidden) {
		t.Fatalf("API key edited a staff time-off request: %v", err)
	}
	reports, err := env.policy.ResolvePrincipal(env.app, env.reports)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.SaveTimeOffRequest(t.Context(), reports, env.company.Id, input); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("Reports staff edited a payroll request: %v", err)
	}
}
