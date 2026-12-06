package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// StatementLine is one non-zero account row on a Profit & Loss or Balance Sheet.
type StatementLine struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Subtype      string `json:"subtype"`
	BalanceCents Cents  `json:"balance_cents"`
}

// ProfitAndLossReport is an accrual Profit & Loss statement over [From, To].
type ProfitAndLossReport struct {
	Comparison         *ProfitAndLossReport `json:"comparison,omitempty"`
	From               string               `json:"from"`
	To                 string               `json:"to"`
	Income             []StatementLine      `json:"income"`
	CostOfGoodsSold    []StatementLine      `json:"cost_of_goods_sold"`
	Expenses           []StatementLine      `json:"expenses"`
	TotalIncomeCents   Cents                `json:"total_income_cents"`
	TotalCOGSCents     Cents                `json:"total_cogs_cents"`
	GrossProfitCents   Cents                `json:"gross_profit_cents"`
	TotalExpensesCents Cents                `json:"total_expenses_cents"`
	NetIncomeCents     Cents                `json:"net_income_cents"`
}

// BalanceSheetReport is an accrual Balance Sheet as of an inclusive date.
type BalanceSheetReport struct {
	Comparison                 *BalanceSheetReport `json:"comparison,omitempty"`
	AsOf                       string              `json:"as_of"`
	Assets                     []StatementLine     `json:"assets"`
	Liabilities                []StatementLine     `json:"liabilities"`
	Equity                     []StatementLine     `json:"equity"`
	PostedEquityCents          Cents               `json:"-"`
	PriorRetainedEarningsCents Cents               `json:"-"`
	CurrentNetIncomeCents      Cents               `json:"current_net_income_cents"`
	TotalAssetsCents           Cents               `json:"total_assets_cents"`
	TotalLiabilitiesCents      Cents               `json:"total_liabilities_cents"`
	TotalEquityCents           Cents               `json:"total_equity_cents"`
	Balanced                   bool                `json:"balanced"`
}

// ProfitAndLoss computes exact cent revenue, COGS, expenses, gross profit, and
// net income from posted journal lines in [fromDate, toDate].
func (s *Service) ProfitAndLoss(ctx context.Context, actor *access.Principal, companyID, fromDate, toDate string) (ProfitAndLossReport, error) {
	return s.profitAndLoss(ctx, actor, companyID, fromDate, toDate, false)
}

func (s *Service) MCPProfitAndLoss(ctx context.Context, actor *access.Principal, companyID, fromDate, toDate string) (ProfitAndLossReport, error) {
	return s.profitAndLoss(ctx, actor, companyID, fromDate, toDate, true)
}

func (s *Service) profitAndLoss(ctx context.Context, actor *access.Principal, companyID, fromDate, toDate string, mcp bool) (ProfitAndLossReport, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ProfitAndLossReport{}, access.ErrInvalidActor
	}
	from, err := ParseDateOnly(strings.TrimSpace(fromDate))
	if err != nil {
		return ProfitAndLossReport{}, err
	}
	to, err := ParseDateOnly(strings.TrimSpace(toDate))
	if err != nil {
		return ProfitAndLossReport{}, err
	}
	if string(to) < string(from) {
		return ProfitAndLossReport{}, fmt.Errorf("%w: to date must be on or after from date", ErrInvalidDate)
	}

	var out ProfitAndLossReport
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, statementAuthOptions(actor, mcp))
		if err != nil {
			return err
		}
		var rows []struct {
			ID      int64  `db:"id"`
			Code    string `db:"code"`
			Name    string `db:"name"`
			Type    string `db:"type"`
			Subtype string `db:"subtype"`
			Debits  int64  `db:"debits"`
			Credits int64  `db:"credits"`
		}
		if err := txApp.DB().NewQuery(`
			SELECT a.public_id AS id, a.code, a.name, a.type, a.subtype,
			       COALESCE(SUM(jl.debit_cents), 0) AS debits,
			       COALESCE(SUM(jl.credit_cents), 0) AS credits
			FROM ` + CollectionJournalLines + ` jl
			INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
			INNER JOIN ` + CollectionAccounts + ` a ON a.id = jl.account AND a.company = jl.company
			WHERE jl.company = {:company}
			  AND jl.is_posted = true AND je.is_posted = true
			  AND jl.entry_date >= {:from}
			  AND jl.entry_date <= {:to}
			  AND a.type IN ('income', 'expense')
			  AND (NOT {:mcp} OR a.deleted_at = '')
			GROUP BY a.id
			ORDER BY a.code ASC, a.public_id ASC
		`).Bind(dbx.Params{
			"company": tenant.Company.Id,
			"from":    string(from),
			"to":      string(to),
			"mcp":     mcp,
		}).WithContext(ctx).All(&rows); err != nil {
			return err
		}

		report := ProfitAndLossReport{
			From:            string(from),
			To:              string(to),
			Income:          []StatementLine{},
			CostOfGoodsSold: []StatementLine{},
			Expenses:        []StatementLine{},
		}
		for _, r := range rows {
			if r.Type == accountTypeIncome {
				bal := r.Credits - r.Debits
				if bal == 0 {
					continue
				}
				report.Income = append(report.Income, StatementLine{ID: r.ID, Code: r.Code, Name: r.Name, Type: r.Type, Subtype: r.Subtype, BalanceCents: Cents(bal)})
				report.TotalIncomeCents += Cents(bal)
			} else {
				bal := r.Debits - r.Credits
				if bal == 0 {
					continue
				}
				line := StatementLine{ID: r.ID, Code: r.Code, Name: r.Name, Type: r.Type, Subtype: r.Subtype, BalanceCents: Cents(bal)}
				if r.Subtype == "cost_of_goods_sold" {
					report.CostOfGoodsSold = append(report.CostOfGoodsSold, line)
					report.TotalCOGSCents += Cents(bal)
				} else {
					report.Expenses = append(report.Expenses, line)
					report.TotalExpensesCents += Cents(bal)
				}
			}
		}
		report.GrossProfitCents = report.TotalIncomeCents - report.TotalCOGSCents
		report.NetIncomeCents = report.GrossProfitCents - report.TotalExpensesCents
		out = report
		return nil
	})
	if txErr != nil {
		return ProfitAndLossReport{}, txErr
	}
	return out, nil
}

// BalanceSheet computes an exact cent Balance Sheet as of asOf, rolling prior
// fiscal-year earnings into Retained Earnings and surfacing Current-Year Net
// Income in Equity so TotalAssetsCents == TotalLiabilitiesCents + TotalEquityCents.
func (s *Service) BalanceSheet(ctx context.Context, actor *access.Principal, companyID, asOf string) (BalanceSheetReport, error) {
	return s.balanceSheet(ctx, actor, companyID, asOf, false)
}

func (s *Service) MCPBalanceSheet(ctx context.Context, actor *access.Principal, companyID, asOf string) (BalanceSheetReport, error) {
	return s.balanceSheet(ctx, actor, companyID, asOf, true)
}

func (s *Service) balanceSheet(ctx context.Context, actor *access.Principal, companyID, asOf string, mcp bool) (BalanceSheetReport, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BalanceSheetReport{}, access.ErrInvalidActor
	}
	cutoff, err := ParseDateOnly(strings.TrimSpace(asOf))
	if err != nil {
		return BalanceSheetReport{}, err
	}

	var out BalanceSheetReport
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, statementAuthOptions(actor, mcp))
		if err != nil {
			return err
		}

		// Determine current fiscal year start date from company.fiscal_year_start_month.
		fyMonth := tenant.Company.GetInt("fiscal_year_start_month")
		if fyMonth < 1 || fyMonth > 12 {
			fyMonth = 1
		}
		cutoffTime, _ := time.Parse("2006-01-02", string(cutoff))
		fyYear := cutoffTime.Year()
		if int(cutoffTime.Month()) < fyMonth {
			fyYear--
		}
		fyStart := fmt.Sprintf("%04d-%02d-01", fyYear, fyMonth)

		var rows []struct {
			ID            int64  `db:"id"`
			Code          string `db:"code"`
			Name          string `db:"name"`
			Type          string `db:"type"`
			Subtype       string `db:"subtype"`
			NormalBalance string `db:"normal_balance"`
			Debits        int64  `db:"debits"`
			Credits       int64  `db:"credits"`
		}
		if err := txApp.DB().NewQuery(`
			SELECT a.public_id AS id, a.code, a.name, a.type, a.subtype, a.normal_balance,
			       COALESCE(activity.debits, 0) AS debits, COALESCE(activity.credits, 0) AS credits
			FROM ` + CollectionAccounts + ` a
			LEFT JOIN (
				SELECT jl.account, SUM(jl.debit_cents) AS debits, SUM(jl.credit_cents) AS credits
				FROM ` + CollectionJournalLines + ` jl
				JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
				WHERE jl.company = {:company} AND jl.is_posted = true AND je.is_posted = true AND jl.entry_date <= {:as_of}
				GROUP BY jl.account
			) activity ON activity.account = a.id
			WHERE a.company = {:company} AND a.type IN ('asset', 'liability', 'equity')
			    AND (NOT {:mcp} OR a.deleted_at = '')
			ORDER BY a.code ASC, a.public_id ASC
		`).Bind(dbx.Params{"company": tenant.Company.Id, "as_of": string(cutoff), "mcp": mcp}).WithContext(ctx).All(&rows); err != nil {
			return err
		}

		// Compute prior-year earnings (< fyStart) and current-year earnings ([fyStart, cutoff]).
		var priorPL, currentPL struct {
			NetCredit int64 `db:"net_credit"`
		}
		if err := txApp.DB().NewQuery(`
			SELECT COALESCE(SUM(jl.credit_cents - jl.debit_cents), 0) AS net_credit
			FROM ` + CollectionJournalLines + ` jl
			INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
			INNER JOIN ` + CollectionAccounts + ` a ON a.id = jl.account AND a.company = jl.company
			WHERE jl.company = {:company} AND jl.is_posted = true AND je.is_posted = true
			  AND jl.entry_date < {:fy_start} AND a.type IN ('income', 'expense') AND (NOT {:mcp} OR a.deleted_at = '')
		`).Bind(dbx.Params{"company": tenant.Company.Id, "fy_start": fyStart, "mcp": mcp}).WithContext(ctx).One(&priorPL); err != nil {
			return err
		}
		if err := txApp.DB().NewQuery(`
			SELECT COALESCE(SUM(jl.credit_cents - jl.debit_cents), 0) AS net_credit
			FROM ` + CollectionJournalLines + ` jl
			INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
			INNER JOIN ` + CollectionAccounts + ` a ON a.id = jl.account AND a.company = jl.company
			WHERE jl.company = {:company} AND jl.is_posted = true AND je.is_posted = true
			  AND jl.entry_date >= {:fy_start} AND jl.entry_date <= {:as_of} AND a.type IN ('income', 'expense') AND (NOT {:mcp} OR a.deleted_at = '')
		`).Bind(dbx.Params{"company": tenant.Company.Id, "fy_start": fyStart, "as_of": string(cutoff), "mcp": mcp}).WithContext(ctx).One(&currentPL); err != nil {
			return err
		}

		report := BalanceSheetReport{
			AsOf:                       string(cutoff),
			Assets:                     []StatementLine{},
			Liabilities:                []StatementLine{},
			Equity:                     []StatementLine{},
			CurrentNetIncomeCents:      Cents(currentPL.NetCredit),
			PriorRetainedEarningsCents: Cents(priorPL.NetCredit),
		}

		priorApplied := false
		for _, r := range rows {
			switch r.Type {
			case "asset":
				bal := r.Debits - r.Credits
				if bal == 0 {
					continue
				}
				report.Assets = append(report.Assets, StatementLine{ID: r.ID, Code: r.Code, Name: r.Name, Type: r.Type, Subtype: r.Subtype, BalanceCents: Cents(bal)})
				report.TotalAssetsCents += Cents(bal)
			case "liability":
				bal := r.Credits - r.Debits
				if bal == 0 {
					continue
				}
				report.Liabilities = append(report.Liabilities, StatementLine{ID: r.ID, Code: r.Code, Name: r.Name, Type: r.Type, Subtype: r.Subtype, BalanceCents: Cents(bal)})
				report.TotalLiabilitiesCents += Cents(bal)
			case "equity":
				bal := r.Credits - r.Debits
				report.PostedEquityCents += Cents(bal)
				if r.Subtype == accountSubtypeRetainedEarnings && !priorApplied {
					bal += priorPL.NetCredit
					priorApplied = true
				}
				if bal == 0 {
					continue
				}
				report.Equity = append(report.Equity, StatementLine{ID: r.ID, Code: r.Code, Name: r.Name, Type: r.Type, Subtype: r.Subtype, BalanceCents: Cents(bal)})
				report.TotalEquityCents += Cents(bal)
			}
		}
		if priorPL.NetCredit != 0 && !priorApplied {
			report.Equity = append(report.Equity, StatementLine{
				Code:         "RE",
				Name:         "Retained Earnings (Prior Periods)",
				Type:         "equity",
				Subtype:      accountSubtypeRetainedEarnings,
				BalanceCents: Cents(priorPL.NetCredit),
			})
			report.TotalEquityCents += Cents(priorPL.NetCredit)
		}
		report.TotalEquityCents += report.CurrentNetIncomeCents
		report.Balanced = report.TotalAssetsCents == (report.TotalLiabilitiesCents + report.TotalEquityCents)
		out = report
		return nil
	})
	if txErr != nil {
		return BalanceSheetReport{}, txErr
	}
	return out, nil
}
