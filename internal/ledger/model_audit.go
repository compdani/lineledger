package ledger

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// AuditModelAttributes is the accounting observer's snapshot of the stored
// model. Public identifiers name resources and PocketBase relation IDs name
// foreign records. Changes are compared before persistence advances timestamps.
func AuditModelAttributes(record *core.Record) map[string]any {
	attributes := map[string]any{"id": record.GetInt64("public_id")}
	for _, field := range record.Collection().Fields {
		name := field.GetName()
		if field.GetHidden() {
			continue
		}
		switch name {
		case "id", "public_id", "created", "updated", "updated_at", "created_at",
			"balance_cents", "ar_balance_cents", "ap_balance_cents", "remember_token", "portal_password",
			"stripe_payment_intent_id", "revision", "source_id", "source_public_id", "source_external_id", "has_source_public_id":
			continue
		}
		switch field.(type) {
		case *core.RelationField:
			var value any
			if id := record.GetString(name); id != "" {
				value = id
			}
			attributes[name+"_id"] = value
		case *core.NumberField:
			attributes[name] = record.GetInt64(name)
		case *core.DateField:
			var value any
			if date := record.GetDateTime(name); !date.IsZero() {
				value = date.String()
			}
			attributes[name] = value
		case *core.JSONField:
			raw := record.GetString(name)
			if raw != "" {
				attributes[name] = json.RawMessage(raw)
			}
		default:
			attributes[name] = record.Get(name)
		}
	}
	return attributes
}

func AuditModelChanges(before, after map[string]any) map[string]any {
	changes := make(map[string]any)
	for key, value := range after {
		if !reflect.DeepEqual(before[key], value) {
			changes[key] = map[string]any{"from": before[key], "to": value}
		}
	}
	return changes
}

func saveObservedDraft(app core.App, tenant *access.AuthorizedTenant, record *core.Record, resource string) error {
	before := record.Original()
	created := record.IsNew()
	if err := app.Save(record); err != nil {
		return err
	}
	return writeObservedSave(app, tenant, record, before, resource, created)
}

func saveObservedDocument(app core.App, tenant *access.AuthorizedTenant, record *core.Record, resource string) error {
	if record.GetString("journal_entry") != "" {
		return app.Save(record)
	}
	return saveObservedDraft(app, tenant, record, resource)
}

// SaveObservedModelUpdate saves a related model's changes inside the
// caller's transaction, using the company and actor that authorized it.
func SaveObservedModelUpdate(app core.App, tenant *access.AuthorizedTenant, record *core.Record, resource string) error {
	if tenant == nil || tenant.Company == nil || tenant.Principal == nil ||
		record.IsNew() || record.GetString("company") != tenant.Company.Id {
		return fmt.Errorf("accounting audit update company mismatch or missing record")
	}
	return saveObservedDraft(app, tenant, record, resource)
}

func writeObservedSave(app core.App, tenant *access.AuthorizedTenant, record, before *core.Record, resource string, created bool) error {
	if record.GetString("company") != tenant.Company.Id {
		return fmt.Errorf("accounting audit company mismatch")
	}
	attributes := AuditModelAttributes(record)
	if created {
		return writeDocumentAuditRow(app, tenant, time.Now().UTC(), resource+".created", resource, record.Id,
			map[string]any{"attributes": attributes})
	}
	changes := AuditModelChanges(AuditModelAttributes(before), attributes)
	if len(changes) == 0 {
		return nil
	}
	return writeDocumentAuditRow(app, tenant, time.Now().UTC(), resource+".updated", resource, record.Id,
		map[string]any{"changes": changes})
}

// Imported journals persist posted state in one write. Their imports create
// the draft and its lines before posting in Laravel, so retain those audit
// snapshots before recording the posted state.
func writeImportedJournalDraftObservers(app core.App, tenant *access.AuthorizedTenant, entry *core.Record, lines []*core.Record) error {
	draft := entry.Clone()
	draft.Set("is_posted", false)
	draft.Set("posted_at", "")
	draft.Set("posted_by_user", "")
	if err := writeObservedSave(app, tenant, draft, nil, "journal_entry", true); err != nil {
		return err
	}
	for _, line := range lines {
		draftLine := line.Clone()
		draftLine.Set("is_posted", false)
		if err := writeObservedSave(app, tenant, draftLine, nil, "journal_line", true); err != nil {
			return err
		}
	}
	return nil
}

func WriteObservedDeletion(app core.App, tenant *access.AuthorizedTenant, record *core.Record, resource string) error {
	if record.GetString("company") != tenant.Company.Id {
		return fmt.Errorf("accounting audit company mismatch")
	}
	return writeDocumentAuditRow(app, tenant, time.Now().UTC(), resource+".deleted", resource, record.Id,
		map[string]any{"attributes": AuditModelAttributes(record)})
}
