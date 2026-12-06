package ledger

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	accountTypeIncome              = "income"
	accountTypeExpense             = "expense"
	accountSubtypeRetainedEarnings = "retained_earnings"
)

type trialBalanceMode uint8

const (
	trialBalanceCumulative trialBalanceMode = iota + 1
	trialBalanceFiscal
)

// trialBalanceAuthOptions mirrors the Laravel trial-balance grants:
//   - the staff page route reports.trial-balance is behind Section::Reports
//     (app/Enums/Section.php::forRouteName);
//   - the MCP TrialBalanceTool requires Section::Reports and the
//     accounting:read ability.
//
// Staff section checks are live; API-key/integration callers must also hold
// the accounting:read scope. Workers are admitted like other reporting jobs.
var trialBalanceAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionReports},
	RequiredScopes: []string{"accounting:read"},
}

// TrialBalance is a read-only trial balance as of an inclusive calendar date.
//
// The report is computed from posted journal lines only. Amounts are exact
// home-currency cents in each account's presentation column: a net debit sits
// in the debit column and a net credit sits in the credit column. Zero-net
// accounts are omitted, matching ReportCalculator::trialBalance() in Laravel.
//
// Service.TrialBalance reports each account's cumulative posted net through
// asOf (used by the cumulative /ledger/trial-balance diagnostic).
// Service.FiscalTrialBalance applies fiscal-year scoping for income/expense
// accounts and rolls prior-fiscal-year net income into retained earnings,
// matching Laravel's ReportCalculator::trialBalance().
type TrialBalance struct {
	AsOf             string                `json:"as_of"`
	Accounts         []TrialBalanceAccount `json:"accounts"`
	TotalDebitCents  Cents                 `json:"total_debit_cents"`
	TotalCreditCents Cents                 `json:"total_credit_cents"`
}

// TrialBalanceAccount is one non-zero trial-balance row.
type TrialBalanceAccount struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	DebitCents  Cents  `json:"debit_cents"`
	CreditCents Cents  `json:"credit_cents"`
}

// trialBalanceAccountMeta identifies one account row needed for deterministic
// retained-earnings selection and normal-balance projection.
type trialBalanceAccountMeta struct {
	AccountID     int64
	Code          string
	Name          string
	Type          string
	NormalBalance string
}

// trialBalanceRow is one posted journal line joined to its tenant-scoped
// account metadata. Rows are ordered by account code, account public ID, and
// line public ID so aggregation is deterministic and contiguous per account.
type trialBalanceRow struct {
	AccountID     int64
	Code          string
	Name          string
	Type          string
	NormalBalance string
	EntryDate     string
	DebitCents    int64
	CreditCents   int64
}

type trialBalanceAggregate struct {
	account       TrialBalanceAccount
	normalBalance string
	debit         *big.Int
	credit        *big.Int
}

// TrialBalance returns every account whose cumulative posted activity through
// asOf has a non-zero net balance, with exact debit/credit presentation
// columns and report totals.
//
// Unlike FiscalTrialBalance, this method does not reset income/expense
// accounts at fiscal-year start or roll prior-year P&L into retained earnings.
//
// The query runs in one read transaction after a live tenant and reporting
// authorization check. Header, line, and account rows are all scoped to the
// authorized company inside the same SQL statement so a mismatched or foreign
// relation can never leak another tenant's balances. Only lines whose header
// and line are posted, with a non-empty line entry_date on or before asOf, are
// considered. asOf is required and must be a canonical YYYY-MM-DD date; this
// service does not default it to the company's current date.
func (s *Service) TrialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	asOf string,
) (TrialBalance, error) {
	return s.trialBalance(ctx, actor, companyID, asOf, trialBalanceCumulative, false)
}

// FiscalTrialBalance returns the fiscal-year-scoped trial balance as of an
// inclusive calendar date, matching Laravel's ReportCalculator::trialBalance():
//   - balance-sheet accounts (asset, liability, equity) carry cumulative posted
//     balances through asOf;
//   - profit-and-loss accounts (income, expense) carry posted activity within
//     the fiscal year containing asOf ([fiscalYearStart, asOf]);
//   - prior-fiscal-year net income (income minus expense on posted lines
//     strictly before fiscalYearStart, summed in each account's normal_balance
//     direction) is added to the first retained_earnings account ordered by
//     code ASC, public_id ASC (including soft-deleted accounts), even when that
//     account has no direct posted lines;
//   - when the company has no retained_earnings account, no synthetic row is
//     fabricated and prior-year P&L is not rolled into any other account;
//   - accounts whose resulting balance is zero are omitted; non-zero natural
//     balances are projected into debit_cents or credit_cents according to each
//     account's normal_balance convention.
//
// Like TrialBalance, authorization runs live inside a single read transaction,
// all SQL reads are tenant-scoped, arithmetic uses math/big with MaxSafeCents
// bounds checks, and asOf must be a canonical YYYY-MM-DD calendar date.
func (s *Service) FiscalTrialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	asOf string,
) (TrialBalance, error) {
	return s.trialBalance(ctx, actor, companyID, asOf, trialBalanceFiscal, false)
}

func (s *Service) MCPTrialBalance(ctx context.Context, actor *access.Principal, companyID, asOf string) (TrialBalance, error) {
	return s.trialBalance(ctx, actor, companyID, asOf, trialBalanceFiscal, true)
}

func statementAuthOptions(actor *access.Principal, mcp bool) access.CompanyAuthOptions {
	options := trialBalanceAuthOptions
	if mcp && actor != nil && actor.Kind == access.ActorAPIKey {
		options.AllSections = nil
	}
	return options
}

func (s *Service) trialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	asOf string,
	mode trialBalanceMode,
	mcp bool,
) (TrialBalance, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TrialBalance{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return TrialBalance{}, err
		}
	}

	date, err := ParseDateOnly(strings.TrimSpace(asOf))
	if err != nil {
		return TrialBalance{}, fmt.Errorf("trial balance as_of: %w", err)
	}

	report := TrialBalance{
		AsOf:     string(date),
		Accounts: make([]TrialBalanceAccount, 0),
	}

	err = s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, statementAuthOptions(actor, mcp))
		if err != nil {
			return err
		}

		var (
			fyStart         string
			retainedAccount *trialBalanceAccountMeta
		)
		if mode == trialBalanceFiscal {
			startMonth, err := companyFiscalYearStartMonth(tenant.Company)
			if err != nil {
				return err
			}
			fyStart = string(fiscalYearStartDate(date, startMonth))
			retainedAccount, err = loadRetainedEarningsAccount(ctx, txApp, tenant.Company.Id, mcp)
			if err != nil {
				return err
			}
		}

		// Read individual line amounts and aggregate in Go with math/big. SQL
		// SUM over SQLite NUMERIC values can return a rounded REAL or fail on
		// int64 overflow, neither of which is acceptable for exact cents.
		query := txApp.DB().NewQuery(`
			SELECT
				account.public_id AS account_id,
				account.code AS code,
				account.name AS name,
				account.type AS type,
				account.normal_balance AS normal_balance,
				line.entry_date AS entry_date,
				line.debit_cents AS debit_cents,
				line.credit_cents AS credit_cents
			FROM journal_lines AS line
			INNER JOIN journal_entries AS entry
				ON entry.id = line.journal_entry
				AND entry.company = line.company
			INNER JOIN accounts AS account
				ON account.id = line.account
				AND account.company = line.company
				AND (NOT {:mcp} OR account.deleted_at = '')
			WHERE line.company = {:company}
				AND line.is_posted = 1
				AND entry.is_posted = 1
				AND line.entry_date != ''
				AND line.entry_date <= {:as_of}
			ORDER BY account.code ASC, account.public_id ASC, line.public_id ASC
		`).Bind(dbx.Params{
			"company": tenant.Company.Id,
			"as_of":   string(date),
			"mcp":     mcp,
		})
		if ctx != nil {
			query = query.WithContext(ctx)
		}
		rows, err := query.Rows()
		if err != nil {
			return fmt.Errorf("load trial balance lines: %w", err)
		}
		defer rows.Close()

		aggregates := make([]*trialBalanceAggregate, 0)
		byAccount := make(map[int64]*trialBalanceAggregate)
		priorIncome := new(big.Int)
		priorExpense := new(big.Int)

		for rows.Next() {
			var row trialBalanceRow
			if err := rows.Scan(
				&row.AccountID,
				&row.Code,
				&row.Name,
				&row.Type,
				&row.NormalBalance,
				&row.EntryDate,
				&row.DebitCents,
				&row.CreditCents,
			); err != nil {
				return fmt.Errorf("scan trial balance line: %w", err)
			}
			debit, credit, err := validateTrialBalanceLineAmounts(row.AccountID, row.DebitCents, row.CreditCents)
			if err != nil {
				return err
			}

			if mode == trialBalanceFiscal {
				if err := validateTrialBalanceNormalBalance(row.AccountID, row.NormalBalance); err != nil {
					return err
				}
				if isProfitAndLossAccountType(row.Type) && row.EntryDate < fyStart {
					// Prior-fiscal-year P&L rolls into retained earnings using
					// each account's normal_balance direction, matching
					// ReportCalculator::sumNaturalForType().
					natural := signedToNaturalInt64(row.NormalBalance, int64(debit)-int64(credit))
					if row.Type == accountTypeIncome {
						priorIncome.Add(priorIncome, big.NewInt(natural))
					} else {
						priorExpense.Add(priorExpense, big.NewInt(natural))
					}
					continue
				}
			}

			agg, ok := byAccount[row.AccountID]
			if !ok {
				agg = &trialBalanceAggregate{
					account: TrialBalanceAccount{
						ID:   row.AccountID,
						Code: row.Code,
						Name: row.Name,
						Type: row.Type,
					},
					normalBalance: row.NormalBalance,
					debit:         new(big.Int),
					credit:        new(big.Int),
				}
				byAccount[row.AccountID] = agg
				aggregates = append(aggregates, agg)
			}
			agg.debit.Add(agg.debit, big.NewInt(int64(debit)))
			agg.credit.Add(agg.credit, big.NewInt(int64(credit)))
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read trial balance lines: %w", err)
		}

		priorEarnings := new(big.Int).Sub(priorIncome, priorExpense)
		if mode == trialBalanceFiscal && retainedAccount != nil && priorEarnings.Sign() != 0 {
			if _, ok := byAccount[retainedAccount.AccountID]; !ok {
				retainedAgg := &trialBalanceAggregate{
					account: TrialBalanceAccount{
						ID:   retainedAccount.AccountID,
						Code: retainedAccount.Code,
						Name: retainedAccount.Name,
						Type: retainedAccount.Type,
					},
					normalBalance: retainedAccount.NormalBalance,
					debit:         new(big.Int),
					credit:        new(big.Int),
				}
				byAccount[retainedAccount.AccountID] = retainedAgg
				aggregates = insertTrialBalanceAggregate(aggregates, retainedAgg)
			}
		}

		totalDebit := new(big.Int)
		totalCredit := new(big.Int)

		for _, agg := range aggregates {
			raw := new(big.Int).Sub(agg.debit, agg.credit)

			var debit, credit Cents
			if mode == trialBalanceFiscal {
				natural := signedToNaturalBig(agg.normalBalance, raw)
				if retainedAccount != nil && agg.account.ID == retainedAccount.AccountID {
					natural.Add(natural, priorEarnings)
				}
				if natural.Sign() == 0 {
					continue
				}
				naturalCents, err := bigIntToCents(agg.account.ID, natural)
				if err != nil {
					return err
				}
				debit, credit = projectNaturalToColumns(agg.normalBalance, naturalCents)
			} else {
				if raw.Sign() == 0 {
					continue
				}
				netCents, err := bigIntToCents(agg.account.ID, raw)
				if err != nil {
					return err
				}
				if netCents > 0 {
					debit = netCents
				} else {
					credit = -netCents
				}
			}

			totalDebit.Add(totalDebit, big.NewInt(int64(debit)))
			totalCredit.Add(totalCredit, big.NewInt(int64(credit)))
			report.Accounts = append(report.Accounts, TrialBalanceAccount{
				ID:          agg.account.ID,
				Code:        agg.account.Code,
				Name:        agg.account.Name,
				Type:        agg.account.Type,
				DebitCents:  debit,
				CreditCents: credit,
			})
		}

		return finalizeTrialBalanceTotals(&report, totalDebit, totalCredit)
	})
	if err != nil {
		return TrialBalance{}, err
	}

	return report, nil
}

func validateTrialBalanceLineAmounts(accountID, debitRaw, creditRaw int64) (Cents, Cents, error) {
	debit, err := NewCents(debitRaw)
	if err != nil {
		return 0, 0, fmt.Errorf("trial balance line debit for account %d: %w", accountID, err)
	}
	if debit < 0 {
		return 0, 0, fmt.Errorf("trial balance line debit for account %d: %w", accountID, ErrInvalidAmount)
	}
	credit, err := NewCents(creditRaw)
	if err != nil {
		return 0, 0, fmt.Errorf("trial balance line credit for account %d: %w", accountID, err)
	}
	if credit < 0 {
		return 0, 0, fmt.Errorf("trial balance line credit for account %d: %w", accountID, ErrInvalidAmount)
	}
	return debit, credit, nil
}

func validateTrialBalanceNormalBalance(accountID int64, normalBalance string) error {
	if normalBalance != normalBalanceDebit && normalBalance != normalBalanceCredit {
		return fmt.Errorf("trial balance account %d has unsupported normal_balance %q", accountID, normalBalance)
	}
	return nil
}

func bigIntToCents(accountID int64, amount *big.Int) (Cents, error) {
	if !amount.IsInt64() {
		return 0, fmt.Errorf("trial balance account %d net overflow: %w", accountID, ErrAmountRange)
	}
	cents, err := NewCents(amount.Int64())
	if err != nil {
		return 0, fmt.Errorf("trial balance account %d net overflow: %w", accountID, err)
	}
	return cents, nil
}

func finalizeTrialBalanceTotals(report *TrialBalance, totalDebit, totalCredit *big.Int) error {
	if !totalDebit.IsInt64() || !totalCredit.IsInt64() {
		return fmt.Errorf("trial balance totals overflow: %w", ErrAmountRange)
	}
	totalDebitCents, err := NewCents(totalDebit.Int64())
	if err != nil {
		return fmt.Errorf("trial balance total debits overflow: %w", err)
	}
	totalCreditCents, err := NewCents(totalCredit.Int64())
	if err != nil {
		return fmt.Errorf("trial balance total credits overflow: %w", err)
	}
	report.TotalDebitCents = totalDebitCents
	report.TotalCreditCents = totalCreditCents
	return nil
}

func companyFiscalYearStartMonth(company *core.Record) (int, error) {
	if company == nil {
		return 1, nil
	}
	raw := company.GetFloat("fiscal_year_start_month")
	if raw == 0 {
		return 1, nil
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || math.Trunc(raw) != raw || raw < 1 || raw > 12 {
		return 0, fmt.Errorf("trial balance invalid company fiscal_year_start_month %v", raw)
	}
	return int(raw), nil
}

// fiscalYearStartDate returns the YYYY-MM-DD start date of the fiscal year
// containing asOf for a company whose fiscal year begins on the first day of
// startMonth (1..12), matching ReportCalculator::fiscalYearStart().
func fiscalYearStartDate(asOf DateOnly, startMonth int) DateOnly {
	parsed, _ := time.Parse(time.DateOnly, string(asOf))
	year := parsed.Year()
	if int(parsed.Month()) < startMonth {
		year--
	}
	return DateOnly(fmt.Sprintf("%04d-%02d-01", year, startMonth))
}

func loadRetainedEarningsAccount(ctx context.Context, txApp core.App, companyID string, mcp bool) (*trialBalanceAccountMeta, error) {
	// Include soft-deleted and inactive accounts and order by code ASC,
	// public_id ASC so selection matches Laravel's
	// Account::withoutGlobalScopes()->where('company_id', ...)->orderBy('code')->get()->first(subtype === retained_earnings).
	query := txApp.DB().NewQuery(`
		SELECT
			public_id AS account_id,
			code AS code,
			name AS name,
			type AS type,
			normal_balance AS normal_balance
		FROM accounts
		WHERE company = {:company}
			AND subtype = {:subtype} AND (NOT {:mcp} OR deleted_at = '')
		ORDER BY code ASC, public_id ASC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"subtype": accountSubtypeRetainedEarnings,
		"mcp":     mcp,
	})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	rows, err := query.Rows()
	if err != nil {
		return nil, fmt.Errorf("load retained earnings account: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read retained earnings account: %w", err)
		}
		return nil, nil
	}

	var meta trialBalanceAccountMeta
	if err := rows.Scan(&meta.AccountID, &meta.Code, &meta.Name, &meta.Type, &meta.NormalBalance); err != nil {
		return nil, fmt.Errorf("scan retained earnings account: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read retained earnings account: %w", err)
	}
	if err := validateTrialBalanceNormalBalance(meta.AccountID, meta.NormalBalance); err != nil {
		return nil, err
	}
	return &meta, nil
}

func isProfitAndLossAccountType(accountType string) bool {
	return accountType == accountTypeIncome || accountType == accountTypeExpense
}

func signedToNaturalInt64(normalBalance string, raw int64) int64 {
	if normalBalance == normalBalanceDebit {
		return raw
	}
	return -raw
}

func signedToNaturalBig(normalBalance string, raw *big.Int) *big.Int {
	if normalBalance == normalBalanceDebit {
		return new(big.Int).Set(raw)
	}
	return new(big.Int).Neg(raw)
}

func projectNaturalToColumns(normalBalance string, natural Cents) (debit, credit Cents) {
	if normalBalance == normalBalanceDebit {
		if natural > 0 {
			return natural, 0
		}
		return 0, -natural
	}
	if natural > 0 {
		return 0, natural
	}
	return -natural, 0
}

func insertTrialBalanceAggregate(aggregates []*trialBalanceAggregate, agg *trialBalanceAggregate) []*trialBalanceAggregate {
	idx, _ := slices.BinarySearchFunc(aggregates, agg, func(a, b *trialBalanceAggregate) int {
		if a.account.Code != b.account.Code {
			return strings.Compare(a.account.Code, b.account.Code)
		}
		return cmp.Compare(a.account.ID, b.account.ID)
	})
	return slices.Insert(aggregates, idx, agg)
}
