package maintenance

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	DepreciationKind        = "depreciation.generate"
	DepreciationCompanyKind = "depreciation.generate-for-company"
)

func (s *Service) fanOutDepreciation(ctx context.Context, lease *jobs.Lease) error {
	return fanOutCompanies(ctx, lease, DepreciationCompanyKind, `
		SELECT DISTINCT c.id FROM companies c JOIN assets a ON a.company = c.id
		WHERE c.active = 1 AND c.deleted_at = ''
		  AND a.auto_depreciate = 1 AND a.is_active = 1 AND a.deleted_at = ''
		ORDER BY c.id
	`)
}

func fanOutCompanies(ctx context.Context, lease *jobs.Lease, kind, companyQuery string) error {
	work := lease.Work()
	window, err := work.Window()
	if err != nil {
		return err
	}
	return lease.Transaction(func(tx core.App) error {
		var ids []string
		if err := tx.DB().NewQuery(companyQuery).WithContext(ctx).Column(&ids); err != nil {
			return err
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
				CompanyID: id, Kind: kind, DedupeKey: work.DedupeKey + ":" + id, Payload: window,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) depreciationForCompany(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	err = lease.TransactionAsWorker(func(tx core.App, actor *access.Principal) error {
		return ledger.NewService(tx, nil).GenerateDepreciationDrafts(ctx, actor, actor.CompanyID, window.Start)
	})
	if errors.Is(err, access.ErrAccessDenied) {
		// The company may have been archived after the global job dispatched it.
		return nil
	}
	return err
}
