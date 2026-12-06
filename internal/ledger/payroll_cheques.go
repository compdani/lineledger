package ledger

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const CollectionPayrollCheques = "payroll_cheques"

type IssuePayrollChequesInput struct {
	StartingChequeNumber int64 `json:"starting_cheque_number"`
	BankAccountID        int64 `json:"bank_account_id"`
}

type PayrollChequeResult struct {
	ID             int64  `json:"id"`
	ChequeNumber   string `json:"cheque_no"`
	ChequeDate     string `json:"cheque_date"`
	PayeeName      string `json:"payee_name"`
	AmountCents    Cents  `json:"amount_cents"`
	JournalEntryID int64  `json:"journal_entry_id"`
	Status         string `json:"status"`
}

func (s *Service) IssuePayrollCheques(ctx context.Context, actor *access.Principal, companyID string, runID int64, input IssuePayrollChequesInput) ([]PayrollChequeResult, error) {
	if input.StartingChequeNumber <= 0 {
		return nil, fmt.Errorf("%w: specify a positive starting cheque number", ErrInvalidDocument)
	}
	results := []PayrollChequeResult{}
	err := s.app.RunInTransaction(func(app core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(app, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		run, err := findCompanyRecordByPublicID(app, CollectionPayRuns, companyID, runID)
		if err != nil {
			return err
		}
		status := run.GetString("status")
		if status != "posted" && status != "paid" {
			return fmt.Errorf("%w: post the pay run before issuing cheques", ErrDocumentConflict)
		}
		existing, err := app.FindRecordsByFilter(CollectionPayrollCheques, "company = {:company} && pay_run = {:run}", "", 0, 0,
			dbx.Params{"company": companyID, "run": run.Id})
		if err != nil {
			return err
		}
		issued := make(map[string]bool, len(existing))
		var paid int
		for _, cheque := range existing {
			issued[cheque.GetString("pay_run_item")] = true
			if cheque.GetString("status") == "posted" {
				paid++
			}
		}
		items, err := payrollRunItems(app, run)
		if err != nil {
			return err
		}
		var owed int
		var pending []*core.Record
		for _, item := range items {
			if item.GetInt64("net_pay_cents") > 0 {
				owed++
				if !issued[item.Id] {
					pending = append(pending, item)
				}
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if input.StartingChequeNumber > math.MaxInt64-int64(len(pending)-1) {
			return fmt.Errorf("%w: cheque numbering exceeds its supported range", ErrInvalidDocument)
		}
		bankID := input.BankAccountID
		if bankID == 0 {
			bankID = lookupRecordPublicID(app, CollectionAccounts, run.GetString("bank_account"))
		}
		bank, err := payrollBankAccount(app, companyID, bankID)
		if err != nil {
			return err
		}
		clearingID := lookupRecordPublicID(app, CollectionAccounts, run.GetString("net_pay_clearing_account"))
		clearing, err := payrollAccountInTx(app, companyID, clearingID, "2440")
		if err != nil {
			return err
		}
		payDate, err := ParseDateOnly(run.GetString("pay_date"))
		if err != nil {
			return err
		}
		if err := enforceCompanyLockDate(tenant.Company, payDate); err != nil {
			return err
		}
		col, err := app.FindCollectionByNameOrId(CollectionPayrollCheques)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		for index, item := range pending {
			number := strconv.FormatInt(input.StartingChequeNumber+int64(index), 10)
			contact, err := app.FindFirstRecordByFilter(CollectionContacts, "company = {:company} && id = {:id}",
				dbx.Params{"company": companyID, "id": item.GetString("contact")})
			if err != nil {
				return err
			}
			amount := item.GetInt64("net_pay_cents")
			id, err := NextSequence(app, CollectionPayrollCheques+".public_id")
			if err != nil {
				return err
			}
			cheque := core.NewRecord(col)
			for key, value := range map[string]any{
				"public_id": id, "company": companyID, "pay_run": run.Id, "pay_run_item": item.Id, "payee_contact": contact.Id,
				"payee_name": contact.GetString("display_name"), "cheque_no": number, "cheque_date": string(payDate),
				"bank_account": bank.Id, "amount_cents": amount, "status": "posted", "posted_at": now,
			} {
				cheque.Set(key, value)
			}
			if tenant.Principal.Kind == access.ActorStaff {
				cheque.Set("posted_by_user", tenant.Principal.ActorID)
			}
			if err := app.Save(cheque); err != nil {
				if isUniqueConstraintError(err) {
					return fmt.Errorf("%w: a payroll cheque number or employee payment is already in use", ErrDocumentConflict)
				}
				return err
			}
			bankMemo := "Payroll cheque " + number
			memo := bankMemo + " — " + contact.GetString("display_name")
			journal, publicID, err := postSubledgerJournalInTx(app, tenant, payDate, memo, "payroll_cheque", cheque.Id,
				[]subledgerJournalLine{
					{account: clearing, debit: amount, memo: "Net pay", contact: contact.Id},
					{account: bank, credit: amount, memo: bankMemo, contact: contact.Id},
				}, now)
			if err != nil {
				return err
			}
			cheque.Set("journal_entry", journal.Id)
			if err := app.Save(cheque); err != nil {
				return err
			}
			if err := writeSubledgerJournalPosted(app, tenant, now, journal); err != nil {
				return err
			}
			if err := writeDocumentAuditRow(app, tenant, now, "payroll_cheque.posted", "payroll_cheque", cheque.Id, map[string]any{
				"cheque_no": number, "amount_cents": amount, "bank_account_id": bankID, "journal_id": publicID,
			}); err != nil {
				return err
			}
			results = append(results, PayrollChequeResult{ID: id, ChequeNumber: number, ChequeDate: string(payDate),
				PayeeName: contact.GetString("display_name"), AmountCents: Cents(amount), JournalEntryID: publicID, Status: "posted"})
		}
		if owed > 0 && paid+len(results) == owed {
			run.Set("status", "paid")
			return app.Save(run)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (s *Service) VoidPayrollCheque(ctx context.Context, actor *access.Principal, companyID string, id int64) error {
	return s.app.RunInTransaction(func(app core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(app, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		cheque, err := findCompanyRecordByPublicID(app, CollectionPayrollCheques, companyID, id)
		if err != nil {
			return err
		}
		if cheque.GetString("status") != "posted" || cheque.GetString("journal_entry") == "" {
			return fmt.Errorf("%w: payroll cheque must be posted before voiding", ErrDocumentConflict)
		}
		run, err := app.FindFirstRecordByFilter(CollectionPayRuns, "company = {:company} && id = {:run}",
			dbx.Params{"company": companyID, "run": cheque.GetString("pay_run")})
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		reversal, err := voidSubledgerJournalInTx(app, tenant, cheque.GetString("journal_entry"), "Void of payroll cheque "+cheque.GetString("cheque_no"), now)
		if err != nil {
			return err
		}
		cheque.Set("status", "voided")
		stampDocumentVoid(cheque, tenant, now)
		if err := app.Save(cheque); err != nil {
			return err
		}
		if run.GetString("status") == "paid" {
			run.Set("status", "posted")
			if err := app.Save(run); err != nil {
				return err
			}
		}
		return writeDocumentAuditRow(app, tenant, now, "payroll_cheque.voided", "payroll_cheque", cheque.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(app, CollectionJournalEntries, cheque.GetString("journal_entry")),
			"cheque_no":        cheque.GetString("cheque_no"), "reversal_id": reversal.GetInt64("public_id"),
		})
	})
}
