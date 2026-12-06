package reporting

import (
	"context"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
)

// AuditLog is Laravel's owner-only audit page: the immutable accounting chain
// or the security event log, bounded by company-local dates, optionally
// filtered by action/event and a free-text search, newest first, 50 per page.
func AuditLog(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	collection, date, kind, order, search := audit.CollectionAuditRows, "occurred_at", "action", "log.sequence DESC",
		"(log.action LIKE {:search} OR log.resource_type LIKE {:search} OR log.actor_ip LIKE {:search} OR log.hash_input LIKE {:search})"
	security := p.View == "security"
	if security {
		collection, date, kind, order, search = "security_events", "recorded_at", "event", "log.recorded_at DESC, log.id DESC",
			"(log.event LIKE {:search} OR log.ip_address LIKE {:search} OR log.attempted_email LIKE {:search})"
	}
	local, err := time.LoadLocation(tenant.Company.GetString("timezone"))
	if err != nil {
		local = time.UTC
	}
	start, _ := time.ParseInLocation(time.DateOnly, p.Start, local)
	end, _ := time.ParseInLocation(time.DateOnly, p.End, local)
	const storageDate = types.DefaultDateLayout
	bind := dbx.Params{"company": tenant.Company.Id, "start": start.UTC().Format(storageDate), "end": end.AddDate(0, 0, 1).UTC().Format(storageDate)}
	where := "log.company = {:company} AND log." + date + " >= {:start} AND log." + date + " < {:end}"
	if p.Source != "" {
		where += " AND log." + kind + " = {:source}"
		bind["source"] = p.Source
	}
	if p.Search != "" {
		where += " AND " + search
		bind["search"] = "%" + p.Search + "%"
	}
	var total int
	err = app.DB().NewQuery("SELECT COUNT(*) FROM " + collection + " log WHERE " + where).Bind(bind).WithContext(ctx).Row(&total)
	if err != nil {
		return nil, err
	}
	fields := "log.occurred_at AS recorded_at, log.action AS event, CAST(log.sequence AS INTEGER) AS sequence, " +
		"log.resource_type, log.resource_id, log.actor_collection, log.actor_id, " +
		"COALESCE(NULLIF(actor_user.name, ''), '') AS actor_name, " +
		"COALESCE(NULLIF(actor_key.label, ''), '') AS key_label, COALESCE(NULLIF(actor_key.last_four, ''), '') AS key_last_four, " +
		"log.actor_ip AS ip_address, log.payload"
	join := " FROM " + collection + " log" +
		" LEFT JOIN users actor_user ON actor_user.id = log.actor_id AND log.actor_collection = 'users'" +
		" LEFT JOIN company_api_keys actor_key ON actor_key.id = COALESCE(NULLIF(log.api_key_id, ''), CASE WHEN log.actor_collection = 'company_api_keys' THEN log.actor_id END) AND actor_key.company = log.company"
	if security {
		fields = "log.recorded_at, log.event, 0 AS sequence, '' AS resource_type, '' AS resource_id, " +
			"log.actor_collection, log.actor_id, COALESCE(NULLIF(actor_user.name, ''), '') AS actor_name, " +
			"'' AS key_label, '' AS key_last_four, log.ip_address, log.attempted_email, log.user_agent, " +
			"COALESCE(log.metadata, '') AS payload"
		join = " FROM " + collection + " log" +
			" LEFT JOIN users actor_user ON actor_user.id = log.actor_id AND log.actor_collection = 'users'"
	}
	query := "SELECT " + fields + join + " WHERE " + where + " ORDER BY " + order
	if p.PerPage > 0 {
		start, end := pageBounds(total, p)
		query += " LIMIT {:limit} OFFSET {:offset}"
		bind["limit"], bind["offset"] = end-start, start
	}
	var rows []struct {
		Date            string `db:"recorded_at"`
		Kind            string `db:"event"`
		Seq             int64  `db:"sequence"`
		Type            string `db:"resource_type"`
		ID              string `db:"resource_id"`
		Actor           string `db:"actor_id"`
		ActorCollection string `db:"actor_collection"`
		ActorName       string `db:"actor_name"`
		KeyLabel        string `db:"key_label"`
		KeyLastFour     string `db:"key_last_four"`
		Data            string `db:"payload"`
		IP              string `db:"ip_address"`
		Email           string `db:"attempted_email"`
		UserAgent       string `db:"user_agent"`
	}
	if err := app.DB().NewQuery(query).Bind(bind).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	table := newTable("accounting",
		Column{"sequence", "#", Integer}, Column{"recorded_at", "Recorded", Text},
		Column{"event", "Action", Text}, Column{"target", "Target", Text},
		Column{"actor", "Actor", Text}, Column{"ip", "IP", Text}, Column{"payload", "Payload", Text})
	if security {
		table = newTable("security",
			Column{"recorded_at", "Recorded", Text}, Column{"event", "Event", Text},
			Column{"user", "User", Text}, Column{"ip", "IP", Text},
			Column{"user_agent", "User agent", Text}, Column{"payload", "Metadata", Text})
	}
	for _, row := range rows {
		actor := row.ActorName
		if row.KeyLabel != "" {
			actor = row.KeyLabel + " (" + row.Actor + ")"
			if row.KeyLastFour != "" {
				actor += " …" + row.KeyLastFour
			}
		}
		if actor == "" {
			actor = row.Actor
		}
		if security {
			user := row.ActorName
			if user == "" && row.Email != "" {
				user = row.Email + " (unknown)"
			}
			if user == "" {
				user = row.Actor
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"recorded_at": row.Date, "event": row.Kind, "user": user,
				"ip": row.IP, "user_agent": row.UserAgent, "payload": row.Data,
			}})
			continue
		}
		target := row.Type
		if row.ID != "" {
			target += " #" + row.ID
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"sequence": row.Seq, "recorded_at": row.Date, "event": row.Kind,
			"target": target, "actor": actor, "ip": row.IP, "payload": row.Data,
		}})
	}
	table.Totals = map[string]any{"count": total}
	return []Table{table}, nil
}
