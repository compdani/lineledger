package ledger

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

// TimeEntryHistoryItem is one audit row rendered by the edit panel.
type TimeEntryHistoryItem struct {
	Sequence int64          `json:"sequence"`
	Action   string         `json:"action"`
	Label    string         `json:"label"`
	Actor    string         `json:"actor"`
	Recorded string         `json:"recorded_at"`
	Payload  map[string]any `json:"payload"`
}

// ListTimeEntryHistory returns the newest 20 audit rows for one time entry in
// the caller's company, mirroring the Laravel edit modal's history panel.
func (s *Service) ListTimeEntryHistory(ctx context.Context, actor *access.Principal, companyID string, entryPublicID int64) ([]TimeEntryHistoryItem, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	var out []TimeEntryHistoryItem
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		entry, err := findCompanyRecordByPublicID(txApp, CollectionTimeEntries, tenant.Company.Id, entryPublicID)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(audit.CollectionAuditRows,
			"company = {:company} && resource_type = 'time_entry' && resource_id = {:entry}",
			"-sequence", 20, 0,
			dbx.Params{"company": tenant.Company.Id, "entry": entry.Id})
		if err != nil {
			return err
		}
		out = make([]TimeEntryHistoryItem, 0, len(records))
		for _, record := range records {
			payload := map[string]any{}
			if raw := strings.TrimSpace(record.GetString("payload")); raw != "" {
				_ = json.Unmarshal([]byte(raw), &payload)
			}
			item := TimeEntryHistoryItem{
				Sequence: record.GetInt64("sequence"),
				Action:   record.GetString("action"),
				Label:    timeEntryHistoryLabel(record.GetString("action")),
				Actor:    timeEntryHistoryActor(txApp, record.GetString("actor_collection"), record.GetString("actor_id"), payload),
				Recorded: formatAuditTime(record.GetDateTime("occurred_at").Time(), tenant.Company),
				Payload:  payload,
			}
			out = append(out, item)
		}
		return nil
	})
	return out, err
}

func timeEntryHistoryLabel(action string) string {
	switch action {
	case "time_entry.created":
		return "Created"
	case "time_entry.updated":
		return "Updated"
	case "time_entry.deleted":
		return "Deleted"
	case "time_entry.approved":
		return "Approved"
	case "time_entry.rejected":
		return "Rejected"
	default:
		return strings.TrimPrefix(action, "time_entry.")
	}
}

func timeEntryHistoryActor(txApp core.App, collection, id string, payload map[string]any) string {
	switch collection {
	case auth.CollectionUsers:
		if user, err := txApp.FindRecordById(auth.CollectionUsers, id); err == nil {
			if name := strings.TrimSpace(user.GetString("name")); name != "" {
				return name
			}
			if email := strings.TrimSpace(user.Email()); email != "" {
				return email
			}
		}
	case access.CollectionContacts:
		if contact, err := txApp.FindRecordById(access.CollectionContacts, id); err == nil {
			if name := strings.TrimSpace(contact.GetString("display_name")); name != "" {
				return name
			}
		}
	}
	if actor, ok := payload["actor"].(map[string]any); ok {
		if name, ok := actor["name"].(string); ok && strings.TrimSpace(name) != "" {
			return name
		}
	}
	return "System"
}

func formatAuditTime(at time.Time, company *core.Record) string {
	loc := time.UTC
	if company != nil {
		if tz := strings.TrimSpace(company.GetString("timezone")); tz != "" {
			if loaded, err := time.LoadLocation(tz); err == nil {
				loc = loaded
			}
		}
	}
	if at.IsZero() {
		return ""
	}
	return at.In(loc).Format("2006-01-02 15:04")
}
