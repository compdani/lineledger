package maintenance

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/auth"
)

type SecurityAnomalies struct {
	Messages    []string
	IPSpikes    int `db:"ip_spikes"`
	EmailSpikes int `db:"email_spikes"`
	Lockouts    int `db:"lockouts"`
	Revocations int `db:"revocations"`
	Escalations int `db:"escalations"`
}

func (f SecurityAnomalies) total() int {
	return f.IPSpikes + f.EmailSpikes + f.Lockouts + f.Escalations
}

// ScanSecurityAnomalies backs both the dashboard and scheduled monitor.
func ScanSecurityAnomalies(ctx context.Context, app core.App, from, until time.Time, failureThreshold, revocationThreshold int) (SecurityAnomalies, error) {
	if failureThreshold < 1 {
		failureThreshold = 10
	}
	if revocationThreshold < 1 {
		revocationThreshold = 5
	}
	params := dbx.Params{
		"from":      from.UTC().Format(types.DefaultDateLayout),
		"until":     until.UTC().Format(types.DefaultDateLayout),
		"threshold": failureThreshold,
	}
	result := SecurityAnomalies{Messages: []string{}}
	var spikes []struct {
		Kind   string `db:"kind"`
		Target string `db:"target"`
		Hits   int    `db:"hits"`
		IPs    int    `db:"ips"`
	}
	if err := app.DB().NewQuery(`
		WITH failures AS (
			SELECT ip_address, lower(attempted_email) AS email FROM security_events
			WHERE event = 'login_failed' AND recorded_at >= {:from} AND recorded_at < {:until}
		)
		SELECT 'ip' AS kind, ip_address AS target, COUNT(*) AS hits, 0 AS ips FROM failures
		WHERE ip_address != '' GROUP BY ip_address HAVING COUNT(*) >= {:threshold}
		UNION ALL
		SELECT 'email', email, COUNT(*), COUNT(DISTINCT NULLIF(ip_address, '')) FROM failures
		WHERE email != '' GROUP BY email HAVING COUNT(*) >= {:threshold}
		ORDER BY kind DESC, target
	`).WithContext(ctx).Bind(params).All(&spikes); err != nil {
		return result, err
	}
	for _, spike := range spikes {
		if spike.Kind == "ip" {
			result.IPSpikes++
			result.Messages = append(result.Messages, fmt.Sprintf("Failed-login spike from %s: %d attempts in window.", spike.Target, spike.Hits))
			continue
		}
		result.EmailSpikes++
		address := "addresses"
		if spike.IPs == 1 {
			address = "address"
		}
		result.Messages = append(result.Messages, fmt.Sprintf("Failed-login spike for %s: %d attempts from %d IP %s in window.",
			displaySecurityEmail(spike.Target), spike.Hits, spike.IPs, address))
	}
	var lockouts []struct {
		Email string `db:"attempted_email"`
		IP    string `db:"ip_address"`
		User  string `db:"user"`
	}
	if err := app.DB().NewQuery(`
		SELECT attempted_email, ip_address, user FROM security_events
		WHERE event = 'login_lockout' AND recorded_at >= {:from} AND recorded_at < {:until}
		ORDER BY recorded_at, id
	`).WithContext(ctx).Bind(params).All(&lockouts); err != nil {
		return result, err
	}
	result.Lockouts = len(lockouts)
	for _, row := range lockouts {
		who := "user " + securityIdentifier(row.User)
		if row.Email != "" {
			who = displaySecurityEmail(row.Email)
		}
		source := ""
		if row.IP != "" {
			source = " from " + row.IP
		}
		result.Messages = append(result.Messages, "Account lockout for "+who+source+".")
	}
	if err := app.DB().NewQuery(`
		SELECT COUNT(*) FROM ll_audit_rows WHERE action = 'api_key.revoked'
			AND occurred_at >= {:from} AND occurred_at < {:until}
	`).WithContext(ctx).Bind(params).Row(&result.Revocations); err != nil {
		return result, err
	}
	if result.Revocations >= revocationThreshold {
		result.Messages = append(result.Messages, fmt.Sprintf("Mass API-key revocation: %d keys revoked in window.", result.Revocations))
	}

	var changes []struct {
		From    auth.CompanyRole `db:"from_role"`
		To      auth.CompanyRole `db:"to_role"`
		User    string           `db:"target_user"`
		Company string           `db:"company"`
	}
	if err := app.DB().NewQuery(`
		SELECT COALESCE(json_extract(metadata, '$.from_role'), '') AS from_role,
			COALESCE(json_extract(metadata, '$.to_role'), '') AS to_role,
			COALESCE(json_extract(metadata, '$.target_user_id'), '') AS target_user,
			COALESCE(json_extract(metadata, '$.company_id'), '') AS company
		FROM security_events
		WHERE event = 'company_member_role_changed' AND recorded_at >= {:from} AND recorded_at < {:until}
		ORDER BY recorded_at, id
	`).WithContext(ctx).Bind(params).All(&changes); err != nil {
		return result, err
	}
	for _, row := range changes {
		if row.From.IsValid() && row.To.IsValid() && row.To.Level() > row.From.Level() {
			result.Escalations++
			result.Messages = append(result.Messages, fmt.Sprintf("Privilege escalation: user %s %s → %s (company %s).",
				securityIdentifier(row.User), row.From, row.To, securityIdentifier(row.Company)))
		}
	}
	return result, nil
}

var unsafeSecurityEmail = regexp.MustCompile(`[^A-Za-z0-9.@+_\-]`)

func displaySecurityEmail(email string) string {
	email = unsafeSecurityEmail.ReplaceAllString(email, "?")
	if len(email) > 120 {
		return strings.TrimRight(email[:120], " ") + "..."
	}
	return email
}

func securityIdentifier(id string) string {
	if id == "" {
		return "?"
	}
	return id
}
