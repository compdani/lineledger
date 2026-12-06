package maintenance

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/payroll"
)

const (
	TimeOffKind        = "payroll.accrue-time-off"
	TimeOffCompanyKind = "payroll.accrue-time-off-for-company"
)

func (s *Service) fanOutTimeOff(ctx context.Context, lease *jobs.Lease) error {
	return fanOutCompanies(ctx, lease, TimeOffCompanyKind, `
		SELECT DISTINCT c.id FROM companies c JOIN employee_time_off_policies a ON a.company = c.id
		WHERE c.active = 1 AND c.deleted_at = '' AND a.is_active = 1 ORDER BY c.id
	`)
}

func (s *Service) timeOffForCompany(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	err = lease.TransactionAsWorker(func(tx core.App, actor *access.Principal) error {
		company, err := tx.FindRecordById("companies", actor.CompanyID)
		if err != nil {
			return err
		}
		_, err = payroll.AdvanceTimeOff(ctx, tx, company, window.Start)
		return err
	})
	if errors.Is(err, access.ErrAccessDenied) {
		return nil
	}
	return err
}
