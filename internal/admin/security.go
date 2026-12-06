package admin

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/maintenance"
)

const securityPerPage = 50

type securityRow struct {
	ID        string `json:"id"`
	Recorded  string `json:"recorded_at"`
	Event     string `json:"event"`
	Who       string `json:"who"`
	Company   string `json:"company"`
	CompanyID string `json:"company_id,omitempty"`
	IP        string `json:"ip_address"`
}

type securityDashboard struct {
	Tiles     map[string]int      `json:"tiles"`
	Trend     map[string]int      `json:"trend"`
	Anomalies []string            `json:"anomalies"`
	Logs      []securityRow       `json:"logs"`
	Total     int                 `json:"total"`
	Page      int                 `json:"page"`
	PerPage   int                 `json:"per_page"`
	Events    []string            `json:"events"`
	Companies []map[string]string `json:"companies"`
}

func (s *Service) handleSecurity(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	now := s.opts.Now().UTC()
	day := now.Add(-24 * time.Hour)
	week := now.Add(-7 * 24 * time.Hour)
	out := securityDashboard{
		Tiles:     map[string]int{},
		Trend:     map[string]int{},
		Anomalies: []string{},
		Logs:      []securityRow{},
		Events:    []string{},
		Companies: []map[string]string{},
	}
	var failedLogins int
	if err := s.app.DB().NewQuery(`SELECT COUNT(*) FROM security_events WHERE event = 'login_failed' AND recorded_at >= {:since}`).
		Bind(dbx.Params{"since": day.UTC().Format(types.DefaultDateLayout)}).Row(&failedLogins); err != nil {
		return e.InternalServerError("Couldn't count failed logins.", err)
	}
	out.Tiles["failed_logins_24h"] = failedLogins
	for key, query := range map[string]string{
		"lockouts_7d":       `SELECT COUNT(*) FROM security_events WHERE event = 'login_lockout' AND recorded_at >= {:since}`,
		"role_changes_7d":   `SELECT COUNT(*) FROM security_events WHERE event = 'company_member_role_changed' AND recorded_at >= {:since}`,
		"api_key_events_7d": `SELECT COUNT(*) FROM ll_audit_rows WHERE action IN ('api_key.created', 'api_key.rotated', 'api_key.revoked') AND occurred_at >= {:since}`,
	} {
		var count int
		if err := s.app.DB().NewQuery(query).Bind(dbx.Params{"since": week.UTC().Format(types.DefaultDateLayout)}).Row(&count); err != nil {
			return e.InternalServerError("Couldn't count security events.", err)
		}
		out.Tiles[key] = count
	}

	start := now.AddDate(0, 0, -13).Truncate(24 * time.Hour)
	for i := 13; i >= 0; i-- {
		out.Trend[now.AddDate(0, 0, -i).Format("2006-01-02")] = 0
	}
	var trendRows []struct {
		Recorded string `db:"recorded_at"`
	}
	if err := s.app.DB().NewQuery(`SELECT recorded_at FROM security_events WHERE event = 'login_failed' AND recorded_at >= {:since}`).
		Bind(dbx.Params{"since": start.UTC().Format(types.DefaultDateLayout)}).All(&trendRows); err != nil {
		return e.InternalServerError("Couldn't load the failed-login trend.", err)
	}
	for _, row := range trendRows {
		if len(row.Recorded) >= 10 {
			dayKey := row.Recorded[:10]
			if _, ok := out.Trend[dayKey]; ok {
				out.Trend[dayKey]++
			}
		}
	}
	anomalies, err := maintenance.ScanSecurityAnomalies(e.Request.Context(), s.app, day, now.Add(time.Millisecond),
		s.opts.SecurityFailedLogins, s.opts.SecurityKeyRevocations)
	if err != nil {
		return e.InternalServerError("Couldn't scan security anomalies.", err)
	}
	out.Anomalies = anomalies.Messages

	q := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	event := strings.TrimSpace(e.Request.URL.Query().Get("event"))
	companyID := strings.TrimSpace(e.Request.URL.Query().Get("company"))
	page, _ := strconv.Atoi(e.Request.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	where := "1 = 1"
	params := dbx.Params{}
	if event != "" {
		where += " AND s.event = {:event}"
		params["event"] = event
	}
	if companyID != "" {
		where += " AND s.company = {:company}"
		params["company"] = companyID
	}
	if q != "" {
		where += " AND (s.ip_address LIKE {:like} OR s.attempted_email LIKE {:like})"
		params["like"] = "%" + q + "%"
	}
	if err := s.app.DB().NewQuery(`
		SELECT COUNT(*) FROM (` + securityLogRows + `) s
		WHERE ` + where).Bind(params).Row(&out.Total); err != nil {
		return e.InternalServerError("Couldn't count the security log.", err)
	}
	var rows []struct {
		ID        string `db:"id"`
		Recorded  string `db:"recorded_at"`
		Event     string `db:"event"`
		UserEmail string `db:"user_email"`
		Attempted string `db:"attempted_email"`
		Company   string `db:"company_name"`
		CompanyID string `db:"company_id"`
		IP        string `db:"ip_address"`
	}
	offset := (page - 1) * securityPerPage
	params["limit"] = securityPerPage
	params["offset"] = offset
	if err := s.app.DB().NewQuery(`
		SELECT s.id AS id, s.recorded_at AS recorded_at, s.event AS event,
		       COALESCE(u.email, '') AS user_email, s.attempted_email AS attempted_email,
		       COALESCE(c.name, '') AS company_name, COALESCE(s.company, '') AS company_id,
		       COALESCE(s.ip_address, '') AS ip_address
		FROM (` + securityLogRows + `) s
		LEFT JOIN users u ON u.id = s.user
		LEFT JOIN companies c ON c.id = s.company
		WHERE ` + where + `
		ORDER BY s.recorded_at DESC, s.id DESC
		LIMIT {:limit} OFFSET {:offset}`).Bind(params).All(&rows); err != nil {
		return e.InternalServerError("Couldn't load the security log.", err)
	}
	for _, row := range rows {
		who := row.UserEmail
		if who == "" {
			who = row.Attempted
		}
		out.Logs = append(out.Logs, securityRow{
			ID: row.ID, Recorded: row.Recorded, Event: row.Event, Who: who,
			Company: row.Company, CompanyID: row.CompanyID, IP: row.IP,
		})
	}
	out.Page, out.PerPage = page, securityPerPage

	var events []struct {
		Event string `db:"event"`
	}
	if err := s.app.DB().NewQuery(`SELECT DISTINCT event FROM security_events ORDER BY event`).All(&events); err != nil {
		return e.InternalServerError("Couldn't load security event types.", err)
	}
	out.Events = append(out.Events, securityEventOptions...)
	for _, item := range events {
		if !slices.Contains(out.Events, item.Event) {
			out.Events = append(out.Events, item.Event)
		}
	}
	var companies []struct {
		ID   string `db:"id"`
		Name string `db:"name"`
	}
	if err := s.app.DB().NewQuery(`SELECT id, name FROM companies ORDER BY name`).All(&companies); err != nil {
		return e.InternalServerError("Couldn't load companies.", err)
	}
	for _, company := range companies {
		out.Companies = append(out.Companies, map[string]string{"id": company.ID, "name": company.Name})
	}
	return e.JSON(http.StatusOK, out)
}

// API keys already have immutable accounting audit rows. Project those rows
// into this view without logging the same operation a second time.
const securityLogRows = `
	SELECT id, recorded_at, event, user, attempted_email, company, ip_address FROM security_events
	UNION ALL
	SELECT id, occurred_at, replace(action, '.', '_'),
		CASE WHEN actor_collection = 'users' THEN actor_id ELSE '' END, '', company, actor_ip
	FROM ll_audit_rows WHERE action IN ('api_key.created', 'api_key.rotated', 'api_key.updated', 'api_key.revoked')
`

// The Laravel enum supplies the filter choices even on an empty installation.
var securityEventOptions = []string{
	"login_succeeded", "login_failed", "login_lockout", "login_from_new_device",
	"logged_out", "other_device_logged_out", "session_revoked",
	"password_changed", "password_reset_requested", "password_reset", "email_verified",
	"two_factor_enabled", "two_factor_disabled", "two_factor_challenged", "two_factor_passed", "two_factor_failed",
	"recovery_code_used", "company_switched", "company_member_invited", "company_invitation_cancelled",
	"company_member_joined", "company_member_role_changed", "company_member_removed",
	"api_key_created", "api_key_updated", "api_key_rotated", "api_key_revoked",
	"inbound_email_setting_changed", "inbound_email_token_rotated", "mcp_connection_revoked",
	"employee_portal_info_updated", "employee_portal_password_changed",
	"user_disabled", "user_enabled", "user_updated_by_admin", "company_deleted", "company_restored", "company_purged",
}
