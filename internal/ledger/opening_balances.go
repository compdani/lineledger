package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const openingBalanceMemo = "Opening balances — draft trial balance"

var openingBalanceAccess = access.CompanyAuthOptions{
	MinRole:     auth.RoleOwner,
	AllSections: []auth.Section{auth.SectionAccounting},
}

type OpeningBalanceAccount struct {
	ID       int64  `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Subtype  string `json:"subtype"`
	Currency string `json:"currency"`
	Target   bool   `json:"target"`
	Debit    int64  `json:"debit_cents"`
	Credit   int64  `json:"credit_cents"`
	Actual   int64  `json:"actual_cents"`
	Cheques  int64  `json:"cheques_cents"`
	Deposits int64  `json:"deposits_cents"`
}

type OpeningPayrollStatus struct {
	Total       int `json:"total"`
	WithOpening int `json:"with_opening"`
}

type OpeningBalanceView struct {
	Payroll           *OpeningPayrollStatus   `json:"payroll,omitempty"`
	HomeCurrency      string                  `json:"home_currency"`
	AsOf              string                  `json:"as_of_date"`
	Finalized         bool                    `json:"finalized"`
	ApplyError        string                  `json:"apply_error"`
	Dirty             bool                    `json:"dirty"`
	JournalID         int64                   `json:"journal_id"`
	Accounts          []OpeningBalanceAccount `json:"accounts"`
	Contacts          []OpeningBalanceContact `json:"contacts"`
	Items             []OpeningBalanceItem    `json:"items"`
	ReceivablesDetail int64                   `json:"receivables_detail_cents"`
	PayablesDetail    int64                   `json:"payables_detail_cents"`
}

type OpeningBalanceCommand struct {
	Action string `json:"action"`
	AsOf   string `json:"as_of_date"`
	ID     int64  `json:"id"`
	Debit  int64  `json:"debit_cents"`
	Credit int64  `json:"credit_cents"`
	Amount int64  `json:"amount_cents"`
	Number string `json:"number"`
	Date   string `json:"date"`
	BankID int64  `json:"bank_id"`
	Name   string `json:"name"`
	Memo   string `json:"memo"`
}

func (s *Service) openingBalanceTx(ctx context.Context, actor *access.Principal, companyID string, fn func(core.App, *access.AuthorizedTenant, *core.Record) error) error {
	if err := requireService(s, ctx); err != nil {
		return err
	}
	return s.runV1Tx(ctx, func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, openingBalanceAccess)
		if err != nil {
			return err
		}
		state, err := openingBalanceState(tx, tenant.Company.Id)
		if errors.Is(err, sql.ErrNoRows) {
			col, err := tx.FindCollectionByNameOrId(access.CollectionOpeningBalanceStates)
			if err != nil {
				return err
			}
			today, err := dateToTime(CompanyToday(tenant.Company))
			if err != nil {
				return err
			}
			month := tenant.Company.GetInt("fiscal_year_start_month")
			if month < 1 || month > 12 {
				month = 1
			}
			start := time.Date(today.Year(), time.Month(month), 1, 0, 0, 0, 0, time.UTC)
			if start.After(today) {
				start = start.AddDate(-1, 0, 0)
			}
			state = core.NewRecord(col)
			state.Set("company", tenant.Company.Id)
			state.Set("as_of_date", start.AddDate(0, 0, -1).Format(time.DateOnly))
			state.Set("created_by_user", staffUserID(tenant.Principal))
			state.Set("status", "active")
			if err := tx.Save(state); err != nil {
				if isUniqueConstraintError(err) {
					return fmt.Errorf("%w: %v", errRetryableTxRace, err)
				}
				return err
			}
		} else if err != nil {
			return err
		}
		return fn(tx, tenant, state)
	})
}

func dateToTime(date DateOnly) (time.Time, error) {
	return time.Parse(time.DateOnly, string(date))
}

func openingBalanceState(tx core.App, company string) (*core.Record, error) {
	return tx.FindFirstRecordByFilter(access.CollectionOpeningBalanceStates, "company = {:company}", dbx.Params{"company": company})
}

func (s *Service) GetOpeningBalances(ctx context.Context, actor *access.Principal, companyID string) (OpeningBalanceView, error) {
	var view OpeningBalanceView
	err := s.openingBalanceTx(ctx, actor, companyID, func(tx core.App, tenant *access.AuthorizedTenant, state *core.Record) error {
		var err error
		view, err = buildOpeningBalanceView(ctx, tx, tenant, state)
		return err
	})
	return view, err
}

func (s *Service) SaveOpeningBalance(ctx context.Context, actor *access.Principal, companyID, step string, command OpeningBalanceCommand) error {
	return s.openingBalanceTx(ctx, actor, companyID, func(tx core.App, tenant *access.AuthorizedTenant, state *core.Record) error {
		if step == "" && (command.Action == "finalize" || command.Action == "reopen") {
			return setOpeningBalanceFinalized(tx, tenant, state, command.Action == "finalize")
		}
		if state.GetString("status") == "finalized" {
			return fmt.Errorf("%w: opening balances are finalized", ErrDocumentConflict)
		}
		if err := saveOpeningBalanceCommand(ctx, tx, tenant, state, step, command); err != nil {
			return err
		}
		return applyOpeningBalanceQuietly(ctx, tx, tenant, state)
	})
}

func saveOpeningBalanceCommand(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, step string, cmd OpeningBalanceCommand) error {
	switch step {
	case "":
		switch cmd.Action {
		case "retry":
			return nil
		case "save":
			date, err := ParseDateOnly(cmd.AsOf)
			if err != nil {
				return fmt.Errorf("%w: enter a valid as-of date", ErrInvalidDocument)
			}
			state.Set("as_of_date", string(date))
			return tx.Save(state)
		}
	case "trial-balance":
		return saveOpeningBalanceTarget(tx, tenant, state, cmd)
	case "receivables", "payables":
		if cmd.Action == "save" {
			return saveOpeningBalanceContact(ctx, tx, tenant, state, step == "receivables", cmd)
		}
	case "cheques", "deposits":
		return saveOpeningBalanceItem(ctx, tx, tenant, step == "cheques", cmd)
	}
	return fmt.Errorf("%w: unknown opening balance command", ErrInvalidDocument)
}

func setOpeningBalanceFinalized(tx core.App, tenant *access.AuthorizedTenant, state *core.Record, finalized bool) error {
	if finalized == (state.GetString("status") == "finalized") {
		return nil
	}
	company := tenant.Company
	oldLock := company.GetString("lock_date")
	newLock, reason := oldLock, "opening_balances_unfinalized"
	state.Set("status", "active")
	if finalized {
		// Laravel writes the as-of date even over a later lock, which reopens
		// closed books. The lock only moves forward here.
		newLock, reason = max(oldLock, state.GetString("as_of_date")), "opening_balances_finalized"
		state.Set("status", "finalized")
	} else if oldLock == state.GetString("as_of_date") {
		newLock = ""
	}
	if err := tx.Save(state); err != nil {
		return err
	}
	if newLock == oldLock {
		return nil
	}
	company.Set("lock_date", newLock)
	if err := tx.Save(company); err != nil {
		return err
	}
	return writeDocumentAuditRow(tx, tenant, time.Now().UTC(), "period.lock_changed", "company", company.Id, map[string]any{
		"from": oldLock, "to": newLock, "reason": reason,
	})
}

func openingBalanceTargets(tx core.App, state *core.Record) ([]*core.Record, error) {
	return tx.FindRecordsByFilter(access.CollectionOpeningBalanceRows,
		"company = {:company} && opening_balance_state = {:state}", "", 0, 0,
		dbx.Params{"company": state.GetString("company"), "state": state.Id})
}

func saveOpeningBalanceTarget(tx core.App, tenant *access.AuthorizedTenant, state *core.Record, cmd OpeningBalanceCommand) error {
	company := tenant.Company.Id
	acc, err := findCompanyAccount(tx, company, cmd.ID)
	if err != nil || acc == nil {
		return fmt.Errorf("%w: account not found", ErrInvalidDocument)
	}
	row, err := tx.FindFirstRecordByFilter(access.CollectionOpeningBalanceRows,
		"company = {:company} && opening_balance_state = {:state} && account = {:account}",
		dbx.Params{"company": company, "state": state.Id, "account": acc.Id})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	switch cmd.Action {
	case "remove":
		if row == nil {
			return nil
		}
		return tx.Delete(row)
	case "save":
		if cmd.Debit < 0 || cmd.Credit < 0 || (cmd.Debit != 0 && cmd.Credit != 0) {
			return fmt.Errorf("%w: enter a positive amount on one side only", ErrInvalidDocument)
		}
		if cmd.Debit > MaxSafeCents || cmd.Credit > MaxSafeCents {
			return ErrAmountRange
		}
	default:
		return fmt.Errorf("%w: unknown trial balance command", ErrInvalidDocument)
	}
	if row == nil {
		col, err := tx.FindCollectionByNameOrId(access.CollectionOpeningBalanceRows)
		if err != nil {
			return err
		}
		row = core.NewRecord(col)
		row.Set("company", company)
		row.Set("opening_balance_state", state.Id)
		row.Set("account", acc.Id)
	}
	row.Set("debit_cents", cmd.Debit)
	row.Set("credit_cents", cmd.Credit)
	row.Set("updated_by_user", staffUserID(tenant.Principal))
	return tx.Save(row)
}

func openingPostedByAccount(tx core.App, company, asOf, skipID string) (map[string]int64, error) {
	var rows []struct {
		Account string `db:"account"`
		Signed  int64  `db:"signed"`
	}
	err := tx.DB().NewQuery(`
		SELECT account, SUM(debit_cents - credit_cents) AS signed
		FROM journal_lines
		WHERE company = {:company} AND is_posted = 1 AND entry_date <= {:date}
		  AND journal_entry != {:skip}
		GROUP BY account
	`).Bind(dbx.Params{"company": company, "date": asOf, "skip": skipID}).All(&rows)
	if err != nil {
		return nil, err
	}
	balances := make(map[string]int64, len(rows))
	for _, row := range rows {
		balances[row.Account] = row.Signed
	}
	return balances, nil
}

type openingJournalPlan struct {
	entry   *core.Record
	current []*core.Record
	lines   []subledgerJournalLine
	dirty   bool
}

func planOpeningJournal(ctx context.Context, tx core.App, company, state *core.Record) (openingJournalPlan, error) {
	var plan openingJournalPlan
	asOf := state.GetString("as_of_date")
	entryID := state.GetString("journal_entry")
	if entryID != "" {
		entry, err := tx.FindFirstRecordByFilter(CollectionJournalEntries,
			"id = {:id} && company = {:company} && source_kind = {:kind} && opening_balance_state = {:state}",
			dbx.Params{"id": entryID, "company": company.Id, "kind": openingTrialBalanceSourceKind, "state": state.Id})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return plan, err
		}
		if entry != nil && entry.GetString("voided_at") == "" {
			plan.entry = entry
			plan.current, err = loadJournalLines(tx, company.Id, entryID)
			if err != nil {
				return plan, err
			}
		} else {
			entryID = ""
		}
	}
	targets, err := openingBalanceTargets(tx, state)
	if err != nil {
		return plan, err
	}
	if len(targets) == 0 {
		plan.dirty = plan.entry != nil
		return plan, nil
	}
	posted, err := openingPostedByAccount(tx, company.Id, asOf, entryID)
	if err != nil {
		return plan, err
	}
	obe, err := findOpeningBalanceEquityAccount(tx, company.Id)
	if err != nil {
		return plan, err
	}
	targetByAccount := make(map[string]int64, len(targets))
	for _, row := range targets {
		targetByAccount[row.GetString("account")] = row.GetInt64("debit_cents") - row.GetInt64("credit_cents")
	}
	accounts, err := tx.FindRecordsByFilter(CollectionAccounts, "company = {:company} && deleted_at = ''", "code,public_id", 0, 0, dbx.Params{"company": company.Id})
	if err != nil {
		return plan, err
	}
	laterImports, err := laterQuickBooksOpeningAccounts(tx, company.Id, asOf)
	if err != nil {
		return plan, err
	}
	var net int64
	expected := make(map[string]int64)
	for _, acc := range accounts {
		target, present := targetByAccount[acc.Id]
		_, control := trialBalanceBlockedSubtypeLabel(acc.GetString("subtype"))
		if !present || control || (obe != nil && acc.Id == obe.Id) ||
			effectiveAccountCurrency(company, acc) != normalizedCompanyHomeCurrency(company) {
			continue
		}
		if laterImports[acc.Id] {
			return plan, fmt.Errorf("%w: the QuickBooks opening balance for %s is dated after this as-of date", ErrDocumentConflict, acc.GetString("code"))
		}
		signed, err := subInt64Checked(target, posted[acc.Id])
		if err != nil || signed > MaxSafeCents || signed < -MaxSafeCents {
			return plan, ErrAmountRange
		}
		if signed == 0 {
			continue
		}
		net, err = addInt64Checked(net, signed)
		if err != nil {
			return plan, err
		}
		expected[acc.Id] = signed
		plan.lines = append(plan.lines, openingSignedLine(acc, signed, "Opening balance target: "+acc.GetString("code")+" — "+acc.GetString("name")))
	}
	if len(plan.lines) > 0 && obe == nil {
		return plan, fmt.Errorf("%w: missing Opening Balance Equity account", ErrInvalidDocument)
	}
	if net != 0 {
		if net > MaxSafeCents || net < -MaxSafeCents {
			return plan, ErrAmountRange
		}
		expected[obe.Id] = -net
		plan.lines = append(plan.lines, openingSignedLine(obe, -net, "Opening Balance Equity (plug to balance)"))
	}
	current := make(map[string]int64)
	for _, line := range plan.current {
		current[line.GetString("account")] += line.GetInt64("debit_cents") - line.GetInt64("credit_cents")
	}
	maps.DeleteFunc(current, func(_ string, signed int64) bool { return signed == 0 })
	if plan.entry == nil {
		plan.dirty = len(plan.lines) != 0
	} else {
		plan.dirty = len(plan.lines) == 0 || plan.entry.GetString("entry_date") != asOf || !maps.Equal(current, expected)
	}
	return plan, nil
}

// An earlier manual target cannot net a later imported opening posting. It
// would add the same balance again when the imported posting comes into range.
func laterQuickBooksOpeningAccounts(tx core.App, company, asOf string) (map[string]bool, error) {
	var rows []struct {
		Account string `db:"account"`
	}
	err := tx.DB().NewQuery(`
		SELECT DISTINCT line.account FROM journal_lines line
		JOIN journal_entries entry ON entry.id = line.journal_entry AND entry.company = line.company
		WHERE line.company = {:company} AND line.is_posted = 1 AND entry.entry_date > {:date}
		  AND entry.source_kind = {:kind} AND entry.memo = {:memo}
		  AND entry.opening_balance_state = '' AND entry.voided_at = '' AND entry.reverses_entry = ''
	`).Bind(dbx.Params{"company": company, "date": asOf, "kind": openingTrialBalanceSourceKind, "memo": openingTrialBalanceEntryMemo}).All(&rows)
	if err != nil {
		return nil, err
	}
	accounts := make(map[string]bool, len(rows))
	for _, row := range rows {
		accounts[row.Account] = true
	}
	return accounts, nil
}

func openingSignedLine(acc *core.Record, amount int64, memo string) subledgerJournalLine {
	return subledgerJournalLine{account: acc, debit: max(amount, 0), credit: max(-amount, 0), memo: truncateReplayText(memo, maxLongTextBytes)}
}

func applyOpeningBalanceQuietly(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record) error {
	plan, err := planOpeningJournal(ctx, tx, tenant.Company, state)
	if err != nil {
		return err
	}
	asOf := DateOnly(state.GetString("as_of_date"))
	voidDate := openingReversalDate(tenant.Company, asOf)
	if err := checkOpeningJournalLocks(tx, tenant.Company, asOf, voidDate, plan); err != nil {
		if !errors.Is(err, ErrPeriodLocked) && !errors.Is(err, ErrJournalConflict) {
			return err
		}
		state.Set("apply_error", err.Error())
		return tx.Save(state)
	}
	entry := plan.entry
	var before map[string]any
	if entry != nil && plan.dirty {
		before, err = journalAuditSnapshot(tx, tenant.Company.Id, entry.Id)
		if err != nil {
			return err
		}
	}
	if plan.dirty {
		switch {
		case len(plan.lines) == 0:
			if _, err := voidSubledgerJournalAtInTx(tx, tenant, entry.Id, "Opening balances cleared", time.Now().UTC(), voidDate); err != nil {
				return err
			}
			entry = nil
		case entry == nil:
			lines, accounts, err := subledgerToValidated(plan.lines)
			if err != nil {
				return err
			}
			entry, err = postOpeningTrialBalanceInTx(tx, tenant, asOf, openingBalanceMemo, state.Id, lines, accounts)
			if err != nil {
				return err
			}
		default:
			if err := rebuildSubledgerJournalInTx(tx, tenant, entry.Id, asOf, openingBalanceMemo, plan.lines); err != nil {
				return err
			}
		}
	}
	state.Set("journal_entry", "")
	var after map[string]any
	if entry != nil {
		if err := stampOpeningBankLines(tx, tenant.Company.Id, entry.Id, asOf); err != nil {
			return err
		}
		state.Set("journal_entry", entry.Id)
		if plan.dirty {
			after, err = journalAuditSnapshot(tx, tenant.Company.Id, entry.Id)
			if err != nil {
				return err
			}
		}
	}
	if plan.dirty {
		if err := writeDocumentAuditRow(tx, tenant, time.Now().UTC(), "opening_balance.applied", "opening_balance_state", state.Id, map[string]any{
			"as_of_date": asOf, "journal_before": before, "journal_after": after,
		}); err != nil {
			return err
		}
	}
	state.Set("apply_error", "")
	state.Set("applied_at", time.Now().UTC())
	return tx.Save(state)
}

func checkOpeningJournalLocks(tx core.App, company *core.Record, asOf, voidDate DateOnly, plan openingJournalPlan) error {
	if !plan.dirty {
		return nil
	}
	if plan.entry != nil {
		if err := ensureLinesNotReconciled(tx, company.Id, plan.current); err != nil {
			return err
		}
		if len(plan.lines) == 0 {
			return enforceCompanyLockDate(company, voidDate)
		}
		if err := enforceCompanyLockDate(company, DateOnly(plan.entry.GetString("entry_date"))); err != nil {
			return err
		}
	}
	return enforceCompanyLockDate(company, asOf)
}

func openingReversalDate(company *core.Record, date DateOnly) DateOnly {
	if enforceCompanyLockDate(company, date) != nil {
		return CompanyToday(company)
	}
	return date
}

func stampOpeningBankLines(tx core.App, companyID, journalID string, asOf DateOnly) error {
	lines, err := loadJournalLines(tx, companyID, journalID)
	if err != nil {
		return err
	}
	date, err := dateToTime(asOf)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if line.GetString("bank_reconciliation") != "" || line.GetDateTime("cleared_at").Time().Equal(date) {
			continue
		}
		acc, err := tx.FindFirstRecordByFilter(CollectionAccounts, "id = {:id} && company = {:company}", dbx.Params{"id": line.GetString("account"), "company": companyID})
		if err != nil {
			return err
		}
		switch acc.GetString("subtype") {
		case "bank", "credit_card":
			line.Set("cleared_at", date)
			if err := tx.Save(line); err != nil {
				return err
			}
		}
	}
	return nil
}
