package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

var (
	ErrInvalidApp       = errors.New("ledger integrity check requires a PocketBase app")
	ErrInvalidCompanyID = errors.New("ledger integrity check requires a company id")
	ErrCompanyNotFound  = errors.New("ledger integrity check company was not found")
)

// IssueCode classifies one posted-ledger integrity defect.
type IssueCode string

const (
	IssuePostedEntryMissingLines  IssueCode = "posted_entry_missing_lines"
	IssuePostedEntryImbalance     IssueCode = "posted_entry_imbalance"
	IssuePostedEntryTotalOverflow IssueCode = "posted_entry_total_overflow"
	IssuePostedLineAmountInvalid  IssueCode = "posted_line_amount_invalid"
	IssuePostedLineAmountShape    IssueCode = "posted_line_amount_shape"
	IssueLineEntryDateMismatch    IssueCode = "line_entry_date_mismatch"
	IssueLinePostedStateMismatch  IssueCode = "line_posted_state_mismatch"
	IssueJournalEntryMissing      IssueCode = "journal_entry_missing"
	IssueJournalEntryCrossTenant  IssueCode = "journal_entry_cross_tenant"
	IssueAccountMissing           IssueCode = "account_missing"
	IssueAccountCrossTenant       IssueCode = "account_cross_tenant"
	IssueAccountParentMissing     IssueCode = "account_parent_missing"
	IssueAccountParentCrossTenant IssueCode = "account_parent_cross_tenant"
	IssueNormalBalanceInvalid     IssueCode = "normal_balance_invalid"
	IssueBalanceCacheInvalid      IssueCode = "balance_cache_invalid"
	IssueBalanceCacheMismatch     IssueCode = "balance_cache_mismatch"
	IssueBalanceCacheUnchecked    IssueCode = "balance_cache_unchecked"
	IssueBalanceSumOverflow       IssueCode = "balance_sum_overflow"
	IssueReversalLink             IssueCode = "reversal_link_invalid"
	IssueReversalForeignBalance   IssueCode = "reversal_foreign_balance"
)

// RecordRef identifies one record that belongs to the company being checked.
type RecordRef struct {
	Collection  string `json:"collection"`
	ID          string `json:"id"`
	PublicID    int64  `json:"public_id,omitempty"`
	Field       string `json:"field,omitempty"`
	ReferenceID string `json:"reference_id,omitempty"`
}

// IntegrityIssue is one defect found in the snapshot.
//
// Cent fields are set only when the value fits the safe integer range.
type IntegrityIssue struct {
	Code          IssueCode   `json:"code"`
	Message       string      `json:"message"`
	Records       []RecordRef `json:"records"`
	DebitCents    *int64      `json:"debit_cents,omitempty"`
	CreditCents   *int64      `json:"credit_cents,omitempty"`
	ExpectedCents *int64      `json:"expected_cents,omitempty"`
	ActualCents   *int64      `json:"actual_cents,omitempty"`
}

// IntegrityReport is the JSON body of one finished integrity check.
type IntegrityReport struct {
	CompanyID       string           `json:"company_id"`
	OK              bool             `json:"ok"`
	CheckedEntries  int64            `json:"checked_entries"`
	CheckedAccounts int64            `json:"checked_accounts"`
	Issues          []IntegrityIssue `json:"issues"`
}

var (
	canonicalInteger       = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	canonicalSignedInteger = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
)

type integrityEntry struct {
	id         string
	publicID   int64
	date       string
	posted     bool
	reverses   string
	reversedBy string
}

type integrityAccount struct {
	id            string
	publicID      int64
	parentID      string
	normalBalance string
	balanceText   string
	balance       *big.Int
	balanceOK     bool
}

type integrityLine struct {
	id                string
	publicID          int64
	entryID           string
	accountID         string
	date              string
	posted            bool
	debitText         string
	creditText        string
	currency          string
	foreignDebitText  string
	foreignCreditText string
}

type centAccum struct {
	debit  *big.Int
	credit *big.Int
	lines  int
	bad    bool
}

// CheckIntegrity is the operator read of one company's posted ledger. It does
// not authenticate a tenant actor and it does not write or repair. Operator
// commands must enforce operator access before calling it.
//
// The check holds one read-only SQLite transaction so every row is from the
// same snapshot. Amounts are read as individual integer cents and added with
// math/big. The SQL does not use SUM.
//
// A finished check returns a report and a nil error. OK is true only when
// Issues is empty. A non-nil error means the check did not finish: invalid
// arguments, an unknown company, a canceled context, or a database failure.
// The report is zero on error.
//
// Supported checks, for this company's rows only:
//   - a posted journal has at least two lines, and its debit and credit totals
//     are equal and within the safe cent range
//   - each line's entry_date and is_posted match its same-company header
//   - each line's journal entry and account, and each account parent, exists
//     and belongs to this company
//   - posted reversal links are reciprocal, and paired foreign units cancel
//     by account and currency
//   - application parties and amounts, and durable work lease linkage
//   - balance_cents equals the account's natural posted balance (debits minus
//     credits, negated for a credit-normal account)
//
// Cross-tenant findings name only this company's records and the foreign key
// stored on them. They do not read the other company's business columns.
//
// Not checked here: audit.Verify (kept as the separate operator chain walk;
// it does not share this snapshot), draft balance or draft line shape, account
// parent cycles, fiscal-year close, foreign-currency balance on unpaired
// entries, and every subsystem that is not part of the posting kernel
// (payment cache reconciliation, inventory, bank reconciliation).
func CheckIntegrity(ctx context.Context, app core.App, companyID string) (IntegrityReport, error) {
	if app == nil || app.DB() == nil {
		return IntegrityReport{}, ErrInvalidApp
	}
	companyID = strings.TrimSpace(companyID)
	if companyID == "" {
		return IntegrityReport{}, ErrInvalidCompanyID
	}
	if err := contextErr(ctx); err != nil {
		return IntegrityReport{}, err
	}

	var report IntegrityReport
	err := app.RunInTransaction(func(txApp core.App) error {
		var txErr error
		report, txErr = checkIntegrityTx(ctx, txApp, companyID)
		return txErr
	})
	if err != nil {
		return IntegrityReport{}, err
	}
	return report, nil
}

func checkIntegrityTx(ctx context.Context, txApp core.App, companyID string) (IntegrityReport, error) {
	if _, err := txApp.DB().NewQuery("PRAGMA query_only = ON").Execute(); err != nil {
		return IntegrityReport{}, fmt.Errorf("start read-only integrity snapshot: %w", err)
	}
	defer func() {
		_, _ = txApp.DB().NewQuery("PRAGMA query_only = OFF").Execute()
	}()

	if err := contextErr(ctx); err != nil {
		return IntegrityReport{}, err
	}
	found, err := companyExists(ctx, txApp, companyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	if !found {
		return IntegrityReport{}, fmt.Errorf("check ledger integrity: %w", ErrCompanyNotFound)
	}

	accounts, err := loadIntegrityAccounts(ctx, txApp, companyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	entries, err := loadIntegrityEntries(ctx, txApp, companyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	lines, err := loadIntegrityLines(ctx, txApp, companyID)
	if err != nil {
		return IntegrityReport{}, err
	}

	entryProbe := make([]string, 0)
	accountProbe := make([]string, 0)
	for _, line := range lines {
		if _, ok := entries[line.entryID]; !ok {
			entryProbe = append(entryProbe, line.entryID)
		}
		if _, ok := accounts[line.accountID]; !ok {
			accountProbe = append(accountProbe, line.accountID)
		}
	}
	for _, account := range accounts {
		if account.parentID != "" {
			if _, ok := accounts[account.parentID]; !ok {
				accountProbe = append(accountProbe, account.parentID)
			}
		}
	}
	existingEntries, err := existingIDs(ctx, txApp, CollectionJournalEntries, entryProbe)
	if err != nil {
		return IntegrityReport{}, err
	}
	existingAccounts, err := existingIDs(ctx, txApp, CollectionAccounts, accountProbe)
	if err != nil {
		return IntegrityReport{}, err
	}

	report := IntegrityReport{
		CompanyID:       companyID,
		CheckedEntries:  int64(len(entries)),
		CheckedAccounts: int64(len(accounts)),
		Issues:          make([]IntegrityIssue, 0),
	}

	for _, account := range sortedAccounts(accounts) {
		if account.parentID == "" {
			continue
		}
		if _, ok := accounts[account.parentID]; ok {
			continue
		}
		code := IssueAccountParentMissing
		if _, ok := existingAccounts[account.parentID]; ok {
			code = IssueAccountParentCrossTenant
		}
		message := fmt.Sprintf("account %d parent reference is missing", account.publicID)
		if code == IssueAccountParentCrossTenant {
			message = fmt.Sprintf("account %d parent reference belongs to another company", account.publicID)
		}
		report.Issues = append(report.Issues, IntegrityIssue{
			Code:    code,
			Message: message,
			Records: []RecordRef{accountRef(account, "parent", account.parentID)},
		})
	}

	entryTotals := make(map[string]*centAccum, len(entries))
	for id, entry := range entries {
		if entry.posted {
			entryTotals[id] = newCentAccum()
		}
	}
	accountTotals := make(map[string]*centAccum, len(accounts))
	badAccount := make(map[string]bool, len(accounts))
	for id := range accounts {
		accountTotals[id] = newCentAccum()
	}

	for _, line := range lines {
		entry, entryOwned := entries[line.entryID]
		if !entryOwned {
			code := IssueJournalEntryMissing
			message := fmt.Sprintf("journal line %d journal entry reference is missing", line.publicID)
			if line.entryID != "" {
				if _, ok := existingEntries[line.entryID]; ok {
					code = IssueJournalEntryCrossTenant
					message = fmt.Sprintf("journal line %d journal entry reference belongs to another company", line.publicID)
				}
			}
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    code,
				Message: message,
				Records: []RecordRef{lineRef(line, "journal_entry", line.entryID)},
			})
		} else {
			if line.posted != entry.posted {
				report.Issues = append(report.Issues, IntegrityIssue{
					Code:    IssueLinePostedStateMismatch,
					Message: fmt.Sprintf("journal line %d is_posted does not match its journal entry", line.publicID),
					Records: []RecordRef{
						lineRef(line, "is_posted", ""),
						entryRef(entry, "is_posted"),
					},
				})
			}
			if line.date != entry.date {
				report.Issues = append(report.Issues, IntegrityIssue{
					Code:    IssueLineEntryDateMismatch,
					Message: fmt.Sprintf("journal line %d entry_date does not match its journal entry", line.publicID),
					Records: []RecordRef{
						lineRef(line, "entry_date", ""),
						entryRef(entry, "entry_date"),
					},
				})
			}
		}

		if _, ok := accounts[line.accountID]; !ok {
			code := IssueAccountMissing
			message := fmt.Sprintf("journal line %d account reference is missing", line.publicID)
			if line.accountID != "" {
				if _, ok := existingAccounts[line.accountID]; ok {
					code = IssueAccountCrossTenant
					message = fmt.Sprintf("journal line %d account reference belongs to another company", line.publicID)
				}
			}
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    code,
				Message: message,
				Records: []RecordRef{lineRef(line, "account", line.accountID)},
			})
		}

		debit, debitOK := parseCanonicalCents(line.debitText, false)
		credit, creditOK := parseCanonicalCents(line.creditText, false)
		postedEntry := entryOwned && entry.posted
		countsInCache := postedEntry && line.posted && accounts[line.accountID].id != ""
		if !debitOK || !creditOK {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssuePostedLineAmountInvalid,
				Message: fmt.Sprintf("journal line %d has a non-integer or out-of-range amount", line.publicID),
				Records: []RecordRef{lineRef(line, "debit_cents", "")},
			})
			if postedEntry {
				entryTotals[entry.id].lines++
				entryTotals[entry.id].bad = true
			}
			if countsInCache {
				badAccount[line.accountID] = true
			}
			continue
		}

		if postedEntry {
			totals := entryTotals[entry.id]
			totals.lines++
			totals.debit.Add(totals.debit, debit)
			totals.credit.Add(totals.credit, credit)
			if (debit.Sign() > 0 && credit.Sign() > 0) || (debit.Sign() == 0 && credit.Sign() == 0) {
				report.Issues = append(report.Issues, IntegrityIssue{
					Code:    IssuePostedLineAmountShape,
					Message: fmt.Sprintf("journal line %d must have a positive amount on exactly one side", line.publicID),
					Records: []RecordRef{lineRef(line, "debit_cents", "")},
				})
			}
		}
		if countsInCache {
			totals := accountTotals[line.accountID]
			totals.debit.Add(totals.debit, debit)
			totals.credit.Add(totals.credit, credit)
		}
	}

	entryIDs := make([]string, 0, len(entryTotals))
	for id := range entryTotals {
		entryIDs = append(entryIDs, id)
	}
	slices.SortFunc(entryIDs, func(a, b string) int {
		if entries[a].publicID != entries[b].publicID {
			return cmpInt64(entries[a].publicID, entries[b].publicID)
		}
		return strings.Compare(a, b)
	})
	for _, id := range entryIDs {
		totals := entryTotals[id]
		entry := entries[id]
		if totals.lines < 2 {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssuePostedEntryMissingLines,
				Message: fmt.Sprintf("posted journal %d has %d lines", entry.publicID, totals.lines),
				Records: []RecordRef{entryRef(entry, "")},
			})
		}
		if totals.bad {
			continue
		}
		debitOver := !withinSafeSigned(totals.debit)
		creditOver := !withinSafeSigned(totals.credit)
		if debitOver || creditOver {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssuePostedEntryTotalOverflow,
				Message: fmt.Sprintf("posted journal %d debit or credit total exceeds the safe cent range", entry.publicID),
				Records: []RecordRef{entryRef(entry, "")},
			})
		}
		if totals.debit.Cmp(totals.credit) != 0 {
			issue := IntegrityIssue{
				Code:    IssuePostedEntryImbalance,
				Message: fmt.Sprintf("posted journal %d debits and credits differ", entry.publicID),
				Records: []RecordRef{entryRef(entry, "")},
			}
			if !debitOver {
				issue.DebitCents = int64Ptr(totals.debit.Int64())
			}
			if !creditOver {
				issue.CreditCents = int64Ptr(totals.credit.Int64())
			}
			report.Issues = append(report.Issues, issue)
		}
	}

	for _, account := range sortedAccounts(accounts) {
		normal := strings.TrimSpace(account.normalBalance)
		normalOK := normal == normalBalanceDebit || normal == normalBalanceCredit
		if !normalOK {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssueNormalBalanceInvalid,
				Message: fmt.Sprintf("account %d has an unsupported normal balance", account.publicID),
				Records: []RecordRef{accountRef(account, "normal_balance", "")},
			})
		}
		if !account.balanceOK {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssueBalanceCacheInvalid,
				Message: fmt.Sprintf("account %d balance cache is not a safe integer number of cents", account.publicID),
				Records: []RecordRef{accountRef(account, "balance_cents", "")},
			})
		}
		if badAccount[account.id] {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssueBalanceCacheUnchecked,
				Message: fmt.Sprintf("account %d posted balance was not compared because a posted line amount is invalid", account.publicID),
				Records: []RecordRef{accountRef(account, "balance_cents", "")},
			})
		}
		if !normalOK || !account.balanceOK || badAccount[account.id] {
			continue
		}

		totals := accountTotals[account.id]
		expected := new(big.Int).Sub(totals.debit, totals.credit)
		if normal == normalBalanceCredit {
			expected.Neg(expected)
		}
		if !withinSafeSigned(expected) {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:    IssueBalanceSumOverflow,
				Message: fmt.Sprintf("account %d posted natural balance exceeds the safe cent range", account.publicID),
				Records: []RecordRef{accountRef(account, "balance_cents", "")},
			})
			continue
		}
		if expected.Cmp(account.balance) != 0 {
			report.Issues = append(report.Issues, IntegrityIssue{
				Code:          IssueBalanceCacheMismatch,
				Message:       fmt.Sprintf("account %d balance cache does not equal its posted natural balance", account.publicID),
				Records:       []RecordRef{accountRef(account, "balance_cents", "")},
				ExpectedCents: int64Ptr(expected.Int64()),
				ActualCents:   int64Ptr(account.balance.Int64()),
			})
		}
	}

	report.Issues = append(report.Issues, reversalIntegrityIssues(entries, lines)...)
	subledgerIssues, err := subledgerIntegrityIssues(ctx, txApp, companyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	report.Issues = append(report.Issues, subledgerIssues...)
	slices.SortFunc(report.Issues, func(a, b IntegrityIssue) int {
		if a.Code != b.Code {
			return strings.Compare(string(a.Code), string(b.Code))
		}
		return strings.Compare(issueKey(a), issueKey(b))
	})
	report.OK = len(report.Issues) == 0
	return report, nil
}

func companyExists(ctx context.Context, txApp core.App, companyID string) (bool, error) {
	var id string
	err := queryOne(ctx, txApp, `
		SELECT `+"`id`"+`
		FROM `+"`"+auth.CollectionCompanies+"`"+`
		WHERE `+"`id`"+` = {:id}
		LIMIT 1
	`, dbx.Params{"id": companyID}, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load company for integrity check: %w", err)
	}
	return true, nil
}

func loadIntegrityAccounts(ctx context.Context, txApp core.App, companyID string) (map[string]integrityAccount, error) {
	out := make(map[string]integrityAccount)
	err := queryRows(ctx, txApp, `
		SELECT
			`+"`id`"+`,
			CAST(`+"`public_id`"+` AS INTEGER),
			COALESCE(`+"`parent`"+`, ''),
			COALESCE(`+"`normal_balance`"+`, ''),
			`+normalizedCentsExpr("balance_cents", true)+`
		FROM `+"`"+CollectionAccounts+"`"+`
		WHERE `+"`company`"+` = {:company}
		ORDER BY CAST(`+"`public_id`"+` AS INTEGER) ASC, `+"`id`"+` ASC
	`, dbx.Params{"company": companyID, "max_safe": MaxSafeCents}, func(rows *sql.Rows) error {
		var account integrityAccount
		if err := rows.Scan(&account.id, &account.publicID, &account.parentID, &account.normalBalance, &account.balanceText); err != nil {
			return err
		}
		account.normalBalance = strings.TrimSpace(account.normalBalance)
		if balance, ok := parseCanonicalCents(account.balanceText, true); ok {
			account.balance = balance
			account.balanceOK = true
		}
		out[account.id] = account
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load accounts for integrity check: %w", err)
	}
	return out, nil
}

func loadIntegrityEntries(ctx context.Context, txApp core.App, companyID string) (map[string]integrityEntry, error) {
	out := make(map[string]integrityEntry)
	err := queryRows(ctx, txApp, `
		SELECT
			`+"`id`"+`,
			CAST(`+"`public_id`"+` AS INTEGER),
			COALESCE(`+"`entry_date`"+`, ''),
			COALESCE(CAST(is_posted AS INTEGER), 0),
			COALESCE(reverses_entry, ''),
			COALESCE(reversed_by_entry, '')
		FROM `+"`"+CollectionJournalEntries+"`"+`
		WHERE `+"`company`"+` = {:company}
		ORDER BY CAST(`+"`public_id`"+` AS INTEGER) ASC, `+"`id`"+` ASC
	`, dbx.Params{"company": companyID}, func(rows *sql.Rows) error {
		var entry integrityEntry
		var posted int64
		if err := rows.Scan(&entry.id, &entry.publicID, &entry.date, &posted, &entry.reverses, &entry.reversedBy); err != nil {
			return err
		}
		entry.posted = posted != 0
		out[entry.id] = entry
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load journal entries for integrity check: %w", err)
	}
	return out, nil
}

func loadIntegrityLines(ctx context.Context, txApp core.App, companyID string) ([]integrityLine, error) {
	out := make([]integrityLine, 0)
	err := queryRows(ctx, txApp, `
		SELECT
			`+"`id`"+`,
			CAST(`+"`public_id`"+` AS INTEGER),
			COALESCE(`+"`journal_entry`"+`, ''),
			COALESCE(`+"`account`"+`, ''),
			COALESCE(`+"`entry_date`"+`, ''),
			COALESCE(CAST(`+"`is_posted`"+` AS INTEGER), 0),
			`+normalizedCentsExpr("debit_cents", false)+`,
			`+normalizedCentsExpr("credit_cents", false)+`,
			COALESCE(currency_code, ''),
			`+normalizedCentsExpr("foreign_debit_cents", false)+`,
			`+normalizedCentsExpr("foreign_credit_cents", false)+`
		FROM `+"`"+CollectionJournalLines+"`"+`
		WHERE `+"`company`"+` = {:company}
		ORDER BY CAST(`+"`public_id`"+` AS INTEGER) ASC, `+"`id`"+` ASC
	`, dbx.Params{"company": companyID, "max_safe": MaxSafeCents}, func(rows *sql.Rows) error {
		var line integrityLine
		var posted int64
		if err := rows.Scan(
			&line.id,
			&line.publicID,
			&line.entryID,
			&line.accountID,
			&line.date,
			&posted,
			&line.debitText,
			&line.creditText,
			&line.currency,
			&line.foreignDebitText,
			&line.foreignCreditText,
		); err != nil {
			return err
		}
		line.posted = posted != 0
		out = append(out, line)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load journal lines for integrity check: %w", err)
	}
	return out, nil
}

func existingIDs(ctx context.Context, txApp core.App, table string, ids []string) (map[string]struct{}, error) {
	found := make(map[string]struct{})
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	slices.Sort(unique)
	if len(unique) == 0 {
		return found, nil
	}
	if strings.Contains(table, "`") {
		return nil, fmt.Errorf("invalid integrity lookup table %q", table)
	}

	const chunk = 200
	for start := 0; start < len(unique); start += chunk {
		end := start + chunk
		if end > len(unique) {
			end = len(unique)
		}
		part := unique[start:end]
		params := dbx.Params{}
		placeholders := make([]string, len(part))
		for i, id := range part {
			key := fmt.Sprintf("id%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}
		query := fmt.Sprintf(
			"SELECT `id` FROM `%s` WHERE `id` IN (%s)",
			table,
			strings.Join(placeholders, ", "),
		)
		err := queryRows(ctx, txApp, query, params, func(rows *sql.Rows) error {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			found[id] = struct{}{}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("classify %s references: %w", table, err)
		}
	}
	return found, nil
}

func normalizedCentsExpr(column string, allowNegative bool) string {
	if strings.ContainsAny(column, "` \t") {
		panic("invalid cents column")
	}
	col := "`" + column + "`"
	lower := "0"
	if allowNegative {
		lower = "({:max_safe} * -1)"
	}
	return fmt.Sprintf(`CASE
		WHEN typeof(%[1]s) = 'integer' THEN CAST(%[1]s AS TEXT)
		WHEN typeof(%[1]s) = 'real'
			AND %[1]s = CAST(%[1]s AS INTEGER)
			AND CAST(%[1]s AS INTEGER) >= %[2]s
			AND CAST(%[1]s AS INTEGER) <= {:max_safe}
			THEN CAST(CAST(%[1]s AS INTEGER) AS TEXT)
		ELSE ''
	END`, col, lower)
}

func queryRows(ctx context.Context, txApp core.App, query string, params dbx.Params, scan func(*sql.Rows) error) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	q := txApp.DB().NewQuery(query).Bind(params)
	if ctx != nil {
		q = q.WithContext(ctx)
	}
	rows, err := q.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := contextErr(ctx); err != nil {
			return err
		}
		if err := scan(rows.Rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func queryOne(ctx context.Context, txApp core.App, query string, params dbx.Params, dest ...any) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	q := txApp.DB().NewQuery(query).Bind(params)
	if ctx != nil {
		q = q.WithContext(ctx)
	}
	return q.Row(dest...)
}

func parseCanonicalCents(text string, allowNegative bool) (*big.Int, bool) {
	text = strings.TrimSpace(text)
	re := canonicalInteger
	if allowNegative {
		re = canonicalSignedInteger
	}
	if !re.MatchString(text) {
		return nil, false
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok || !withinSafeSigned(n) {
		return nil, false
	}
	return n, true
}

func withinSafeSigned(n *big.Int) bool {
	if n == nil || !n.IsInt64() {
		return false
	}
	v := n.Int64()
	return v >= -MaxSafeCents && v <= MaxSafeCents
}

func newCentAccum() *centAccum {
	return &centAccum{debit: new(big.Int), credit: new(big.Int)}
}

func sortedAccounts(accounts map[string]integrityAccount) []integrityAccount {
	out := make([]integrityAccount, 0, len(accounts))
	for _, account := range accounts {
		out = append(out, account)
	}
	slices.SortFunc(out, func(a, b integrityAccount) int {
		if a.publicID != b.publicID {
			return cmpInt64(a.publicID, b.publicID)
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func cmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func int64Ptr(v int64) *int64 {
	p := v
	return &p
}

func accountRef(account integrityAccount, field, referenceID string) RecordRef {
	return RecordRef{
		Collection:  CollectionAccounts,
		ID:          account.id,
		PublicID:    account.publicID,
		Field:       field,
		ReferenceID: referenceID,
	}
}

func entryRef(entry integrityEntry, field string) RecordRef {
	return RecordRef{
		Collection: CollectionJournalEntries,
		ID:         entry.id,
		PublicID:   entry.publicID,
		Field:      field,
	}
}

func lineRef(line integrityLine, field, referenceID string) RecordRef {
	return RecordRef{
		Collection:  CollectionJournalLines,
		ID:          line.id,
		PublicID:    line.publicID,
		Field:       field,
		ReferenceID: referenceID,
	}
}

func issueKey(issue IntegrityIssue) string {
	var b strings.Builder
	for _, ref := range issue.Records {
		fmt.Fprintf(&b, "%s|%020d|%s|%s|%s;", ref.Collection, ref.PublicID, ref.ID, ref.Field, ref.ReferenceID)
	}
	if issue.DebitCents != nil {
		fmt.Fprintf(&b, "d%d", *issue.DebitCents)
	}
	if issue.CreditCents != nil {
		fmt.Fprintf(&b, "c%d", *issue.CreditCents)
	}
	if issue.ExpectedCents != nil {
		fmt.Fprintf(&b, "e%d", *issue.ExpectedCents)
	}
	if issue.ActualCents != nil {
		fmt.Fprintf(&b, "a%d", *issue.ActualCents)
	}
	return b.String()
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
