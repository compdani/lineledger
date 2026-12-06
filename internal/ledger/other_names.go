package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// otherNameAuthOptions mirrors Laravel's Settings -> Lists -> Other names page:
// the Lists section opens it, and Settings may too. The directory sections are
// not required because an Other name holds no directory role.
var otherNameAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AnySection: []auth.Section{auth.SectionLists, auth.SectionSettings},
}

// OtherNameInput creates or updates one one-time payee.
type OtherNameInput struct {
	ID              int64  `json:"id"`
	ExpectedUpdated string `json:"expected_updated,omitempty"`
	DisplayName     string `json:"display_name"`
	Notes           string `json:"notes"`
	Active          *bool  `json:"active,omitempty"`
}

// OtherNameResult is the Other names list projection.
type OtherNameResult struct {
	ID                   int64  `json:"id"`
	RecordID             string `json:"record_id"`
	DisplayName          string `json:"display_name"`
	Notes                string `json:"notes"`
	Active               bool   `json:"active"`
	DuplicateNameWarning bool   `json:"duplicate_name_warning"`
	Updated              string `json:"updated"`
	Created              string `json:"created"`
}

// ListOtherNames returns the company's one-time payees by name.
func (s *Service) ListOtherNames(ctx context.Context, actor *access.Principal, companyID string) ([]OtherNameResult, error) {
	var out []OtherNameResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		if _, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, otherNameAuthOptions); err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(CollectionContacts,
			"company = {:company} && is_other_name = true && deleted_at = ''",
			"display_name,public_id",
			0, 0,
			dbx.Params{"company": companyID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out = make([]OtherNameResult, 0, len(records))
		for _, rec := range records {
			out = append(out, otherNameResult(rec))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SaveOtherName creates or renames an Other name. A create allocates the shared
// contacts.public_id sequence. An update never touches any other contact
// column, so a converted contact's profile cannot be wiped through this list.
func (s *Service) SaveOtherName(ctx context.Context, actor *access.Principal, companyID string, input OtherNameInput) (OtherNameResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return OtherNameResult{}, access.ErrInvalidActor
	}
	name := strings.TrimSpace(input.DisplayName)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return OtherNameResult{}, fmt.Errorf("%w: display name is required", ErrInvalidContact)
	}
	notes := strings.TrimSpace(input.Notes)
	if utf8.RuneCountInString(notes) > 5000 {
		return OtherNameResult{}, fmt.Errorf("%w: notes are too long", ErrInvalidContact)
	}

	var out OtherNameResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		if _, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, otherNameAuthOptions); err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		var rec *core.Record
		if input.ID == 0 {
			publicID, err := NextSequence(txApp, contactPublicIDScope)
			if err != nil {
				return err
			}
			col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", companyID)
			rec.Set("display_name", name)
			rec.Set("notes", notes)
			rec.Set("is_other_name", true)
			rec.Set("is_active", true)
			if input.Active != nil {
				rec.Set("is_active", *input.Active)
			}
			if err := txApp.Save(rec); err != nil {
				return fmt.Errorf("create other name: %w", err)
			}
			if err := writeContactAuditRow(txApp, companyID, actor, nowUTC, auditActionContactCreated, rec.Id, map[string]any{
				"contact": snapshotContact(rec), "attributes": AuditModelAttributes(rec),
			}); err != nil {
				return err
			}
		} else {
			existing, err := findCompanyContact(txApp, companyID, input.ID, false)
			if err != nil {
				return err
			}
			if existing == nil || !existing.GetBool("is_other_name") {
				return fmt.Errorf("%w: only an other name can be edited here", ErrContactNotFound)
			}
			if strings.TrimSpace(input.ExpectedUpdated) != "" && !accountUpdatedMatches(existing, input.ExpectedUpdated) {
				return fmt.Errorf("%w: stale other name update", ErrContactConflict)
			}
			before := snapshotContact(existing)
			attributes := AuditModelAttributes(existing)
			existing.Set("display_name", name)
			existing.Set("notes", notes)
			if input.Active != nil {
				existing.Set("is_active", *input.Active)
			}
			if err := txApp.Save(existing); err != nil {
				return fmt.Errorf("update other name: %w", err)
			}
			changes := AuditModelChanges(attributes, AuditModelAttributes(existing))
			if len(changes) != 0 {
				if err := writeContactAuditRow(txApp, companyID, actor, nowUTC, auditActionContactUpdated, existing.Id, map[string]any{
					"before": before, "after": snapshotContact(existing), "changes": changes,
				}); err != nil {
					return err
				}
			}
			rec = existing
		}
		out = otherNameResult(rec)
		if duplicate, err := otherNameDuplicate(txApp, companyID, name, rec.Id); err != nil {
			return err
		} else {
			out.DuplicateNameWarning = duplicate
		}
		return nil
	})
	if err != nil {
		return OtherNameResult{}, err
	}
	return out, nil
}

// ConvertOtherName promotes an Other name to one directory role, one way, and
// requires the caller to hold the destination section, as Laravel's menu does.
func (s *Service) ConvertOtherName(ctx context.Context, actor *access.Principal, companyID string, publicID int64, role string) (OtherNameResult, error) {
	var section auth.Section
	switch role {
	case "is_vendor":
		section = auth.SectionVendors
	case "is_customer":
		section = auth.SectionCustomers
	case "is_employee":
		section = auth.SectionEmployees
	default:
		return OtherNameResult{}, fmt.Errorf("%w: choose vendor, customer or employee", ErrInvalidContact)
	}
	var out OtherNameResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, otherNameAuthOptions)
		if err != nil {
			return err
		}
		if _, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{
				access.ActorStaff,
				access.ActorAPIKey,
				access.ActorIntegration,
				access.ActorWorker,
			},
			AllSections: []auth.Section{section},
		}); err != nil {
			return err
		}
		rec, err := findCompanyContact(txApp, companyID, publicID, false)
		if err != nil {
			return err
		}
		if rec == nil || !rec.GetBool("is_other_name") {
			return fmt.Errorf("%w: only an other name can be converted", ErrContactNotFound)
		}
		before := snapshotContact(rec)
		attributes := AuditModelAttributes(rec)
		rec.Set(role, true)
		rec.Set("is_other_name", false)
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("convert other name: %w", err)
		}
		if err := writeContactAuditRow(txApp, companyID, actor, time.Now().UTC(), auditActionContactUpdated, rec.Id, map[string]any{
			"before":         before,
			"after":          snapshotContact(rec),
			"converted_role": role,
			"changes":        AuditModelChanges(attributes, AuditModelAttributes(rec)),
			"company":        tenant.Company.Id,
		}); err != nil {
			return err
		}
		out = otherNameResult(rec)
		return nil
	})
	if err != nil {
		return OtherNameResult{}, err
	}
	return out, nil
}

func otherNameResult(rec *core.Record) OtherNameResult {
	return OtherNameResult{
		ID:          int64(rec.GetFloat("public_id")),
		RecordID:    rec.Id,
		DisplayName: rec.GetString("display_name"),
		Notes:       rec.GetString("notes"),
		Active:      rec.GetBool("is_active"),
		Updated:     rec.GetDateTime("updated").String(),
		Created:     rec.GetDateTime("created").String(),
	}
}

func otherNameDuplicate(app core.App, companyID, name, exceptID string) (bool, error) {
	var count int
	err := app.DB().NewQuery(`
		SELECT COUNT(*) FROM contacts
		WHERE company = {:company} AND is_active = 1 AND deleted_at = ''
		  AND LOWER(display_name) = LOWER({:name}) AND id != {:id}
	`).Bind(dbx.Params{"company": companyID, "name": name, "id": exceptID}).Row(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}
