package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

func (s *Service) CompareProfitAndLoss(ctx context.Context, actor *access.Principal, company, from, to, basis, preset string) (ProfitAndLossReport, error) {
	if basis == "" || basis == "off" {
		return s.ProfitAndLoss(ctx, actor, company, from, to)
	}
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return ProfitAndLossReport{}, ErrInvalidDate
	}
	end, err := time.Parse(time.DateOnly, to)
	if err != nil || end.Before(start) {
		return ProfitAndLossReport{}, ErrInvalidDate
	}
	var priorStart, priorEnd time.Time
	switch basis {
	case "prior_year":
		priorStart, priorEnd = start.AddDate(-1, 0, 0), end.AddDate(-1, 0, 0)
	case "prior_period":
		priorEnd = start.AddDate(0, 0, -1)
		switch {
		case strings.Contains(preset, "quarter"):
			priorStart = shiftMonthClamped(start, -3)
		case strings.Contains(preset, "month"):
			priorStart = shiftMonthClamped(start, -1)
		case strings.Contains(preset, "year"):
			priorStart = shiftMonthClamped(start, -12)
		default:
			days := end.Unix()/86400 - start.Unix()/86400
			priorStart = priorEnd.AddDate(0, 0, -int(days))
		}
	default:
		return ProfitAndLossReport{}, fmt.Errorf("%w: unknown report comparison", ErrInvalidCommand)
	}

	var report ProfitAndLossReport
	err = s.app.RunInTransaction(func(tx core.App) error {
		service := NewService(tx, s.authorizer)
		current, err := service.ProfitAndLoss(ctx, actor, company, from, to)
		if err != nil {
			return err
		}
		prior, err := service.ProfitAndLoss(ctx, actor, company, priorStart.Format(time.DateOnly), priorEnd.Format(time.DateOnly))
		if err != nil {
			return err
		}
		current.Comparison = &prior
		report = current
		return nil
	})
	return report, err
}

func (s *Service) CompareBalanceSheet(ctx context.Context, actor *access.Principal, company, asOf, basis, periodStart string) (BalanceSheetReport, error) {
	if basis == "" || basis == "off" {
		return s.BalanceSheet(ctx, actor, company, asOf)
	}
	date, err := time.Parse(time.DateOnly, asOf)
	if err != nil {
		return BalanceSheetReport{}, ErrInvalidDate
	}
	var priorAsOf time.Time
	switch basis {
	case "prior_year":
		priorAsOf = date.AddDate(-1, 0, 0)
	case "prior_period":
		priorAsOf = shiftMonthClamped(date, -1)
		if periodStart != "" {
			start, err := time.Parse(time.DateOnly, periodStart)
			if err != nil || start.After(date) {
				return BalanceSheetReport{}, ErrInvalidDate
			}
			priorAsOf = start.AddDate(0, 0, -1)
		}
	default:
		return BalanceSheetReport{}, fmt.Errorf("%w: unknown report comparison", ErrInvalidCommand)
	}

	var report BalanceSheetReport
	err = s.app.RunInTransaction(func(tx core.App) error {
		service := NewService(tx, s.authorizer)
		current, err := service.BalanceSheet(ctx, actor, company, asOf)
		if err != nil {
			return err
		}
		prior, err := service.BalanceSheet(ctx, actor, company, priorAsOf.Format(time.DateOnly))
		if err != nil {
			return err
		}
		current.Comparison = &prior
		report = current
		return nil
	})
	return report, err
}

func shiftMonthClamped(date time.Time, months int) time.Time {
	base := time.Date(date.Year(), date.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := base.AddDate(0, 1, -1).Day()
	return base.AddDate(0, 0, min(last, date.Day())-1)
}
