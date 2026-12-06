package ledger

import (
	"context"
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

func (s *Service) DeleteDraftJournal(ctx context.Context, actor *access.Principal, companyID string, id, revision int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.runV1Tx(ctx, func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		entry, err := findJournalEntryByPublicID(tx, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		if entry.GetBool("is_posted") || isSourceLinked(entry) {
			return fmt.Errorf("%w: only a manual journal draft can be deleted", ErrJournalConflict)
		}
		if revision > 0 {
			if _, err := checkRevision(entry, revision); err != nil {
				return err
			}
		}
		_, err = s.v1DeleteOrVoidInTx(tx, actor, companyID, V1JournalActionInput{EntryID: id})
		return err
	})
}
