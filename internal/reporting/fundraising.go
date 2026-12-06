package reporting

import (
	"context"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// DonationsByDonor mirrors FundraisingReportCalculator::donationsByDonor.
func DonationsByDonor(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	if !tenant.Company.GetBool("features_fundraising") {
		return nil, access.ErrSectionForbidden
	}
	var rows []struct {
		Donor   string `db:"donor"`
		Count   int64  `db:"gift_count"`
		Total   int64  `db:"total_cents"`
		FirstID int64  `db:"first_id"`
	}
	err := app.DB().NewQuery(`
		SELECT COALESCE(NULLIF(c.display_name, ''), 'Anonymous') AS donor,
		       COUNT(*) AS gift_count, COALESCE(SUM(d.amount_cents), 0) AS total_cents,
		       MIN(d.public_id) AS first_id
		FROM ` + access.CollectionDonations + ` d
		LEFT JOIN ` + access.CollectionContacts + ` c ON c.id = d.contact AND c.company = d.company AND c.deleted_at = ''
		WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
		  AND d.donation_date BETWEEN {:start} AND {:end}
		GROUP BY donor
		ORDER BY total_cents DESC, first_id ASC`).
		Bind(dbx.Params{"company": tenant.Company.Id, "start": p.Start, "end": p.End}).
		WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	table := newTable("donations_by_donor",
		Column{"donor", "Donor", Text},
		Column{"count", "Gifts", Integer},
		Column{"total_cents", "Total", Cents})
	var total, count int64
	for _, row := range rows {
		total += row.Total
		count += row.Count
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"donor": row.Donor, "count": row.Count, "total_cents": ledger.Cents(row.Total),
		}})
	}
	table.Totals = map[string]any{"count": count, "total_cents": ledger.Cents(total)}
	return []Table{table}, nil
}

// DonationsByFund mirrors FundraisingReportCalculator::donationsByFund.
func DonationsByFund(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	if !tenant.Company.GetBool("features_fundraising") || !tracksFunds(tenant.Company) {
		return nil, access.ErrSectionForbidden
	}
	var rows []struct {
		Fund    string `db:"fund"`
		Total   int64  `db:"total_cents"`
		FirstID int64  `db:"first_id"`
	}
	err := app.DB().NewQuery(`
		SELECT COALESCE(NULLIF(f.name, ''), 'Unassigned') AS fund,
		       COALESCE(SUM(d.amount_cents), 0) AS total_cents, MIN(d.public_id) AS first_id
		FROM ` + access.CollectionDonations + ` d
		LEFT JOIN ` + access.CollectionFunds + ` f ON f.id = d.fund AND f.company = d.company
		WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
		  AND d.fund != ''
		  AND d.donation_date BETWEEN {:start} AND {:end}
		GROUP BY fund
		ORDER BY total_cents DESC, first_id ASC`).
		Bind(dbx.Params{"company": tenant.Company.Id, "start": p.Start, "end": p.End}).
		WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	table := newTable("donations_by_fund",
		Column{"fund", "Fund", Text},
		Column{"total_cents", "Total", Cents})
	var total int64
	for _, row := range rows {
		total += row.Total
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"fund": row.Fund, "total_cents": ledger.Cents(row.Total),
		}})
	}
	table.Totals = map[string]any{"total_cents": ledger.Cents(total)}
	return []Table{table}, nil
}

// GrantsSummary mirrors FundraisingReportCalculator::grantsSummary.
func GrantsSummary(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	if !tenant.Company.GetBool("features_fundraising") {
		return nil, access.ErrSectionForbidden
	}
	var rows []struct {
		GrantNo    string `db:"grant_no"`
		Name       string `db:"name"`
		Funder     string `db:"funder"`
		Award      int64  `db:"award_cents"`
		Recognized int64  `db:"recognized_cents"`
		Status     string `db:"status"`
		PublicID   int64  `db:"public_id"`
	}
	err := app.DB().NewQuery(`
		SELECT g.public_id, g.grant_no, g.name, COALESCE(NULLIF(c.display_name, ''), '—') AS funder,
		       g.award_amount_cents AS award_cents, g.recognized_to_date_cents AS recognized_cents, g.status
		FROM ` + access.CollectionGrants + ` g
		LEFT JOIN ` + access.CollectionContacts + ` c ON c.id = g.funder_contact AND c.company = g.company AND c.deleted_at = ''
		WHERE g.company = {:company} AND g.deleted_at = '' AND g.status != 'void'
		ORDER BY g.public_id DESC`).
		Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	table := newTable("grants",
		Column{"grant_no", "Grant #", Text},
		Column{"name", "Name", Text},
		Column{"funder", "Funder", Text},
		Column{"award_cents", "Award", Cents},
		Column{"recognized_cents", "Recognized", Cents},
		Column{"deferred_cents", "Deferred", Cents},
		Column{"status", "Status", Text})
	var award, recognized, deferred int64
	for _, row := range rows {
		rest := row.Award - row.Recognized
		if rest < 0 {
			rest = 0
		}
		award += row.Award
		recognized += row.Recognized
		deferred += rest
		table.Rows = append(table.Rows, Row{
			Values: map[string]any{
				"grant_no": row.GrantNo, "name": row.Name, "funder": row.Funder,
				"award_cents":      ledger.Cents(row.Award),
				"recognized_cents": ledger.Cents(row.Recognized),
				"deferred_cents":   ledger.Cents(rest),
				"status":           grantStatusLabel(row.Status),
			},
			Drills: map[string]Drill{"grant_no": companyDrill(tenant.Company.GetString("slug"),
				"/grants/"+strconv.FormatInt(row.PublicID, 10), nil)},
		})
	}
	table.Totals = map[string]any{
		"award_cents": ledger.Cents(award), "recognized_cents": ledger.Cents(recognized),
		"deferred_cents": ledger.Cents(deferred),
	}
	return []Table{table}, nil
}

func grantStatusLabel(status string) string {
	switch status {
	case "draft":
		return "Draft"
	case "active":
		return "Active"
	case "completed":
		return "Completed"
	case "void":
		return "Void"
	default:
		return status
	}
}

// MembershipRoster mirrors the membership-roster page: one row per member with
// derived status and open dues across posted and partial invoices.
func MembershipRoster(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	if !tenant.Company.GetBool("features_membership") {
		return nil, access.ErrSectionForbidden
	}
	rows, err := MembershipRosterRows(ctx, app, tenant, p.ActiveOnly)
	if err != nil {
		return nil, err
	}
	table := newTable("members",
		Column{"member_no", "Member #", Text},
		Column{"name", "Name", Text},
		Column{"level", "Level", Text},
		Column{"status", "Status", Text},
		Column{"joined", "Joined", Date},
		Column{"expires", "Expires", Date},
		Column{"open_dues", "Open dues", Cents})
	var total ledger.Cents
	for _, row := range rows {
		var err error
		total, err = total.Add(row.OpenDues)
		if err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, Row{
			Values: map[string]any{
				"member_no": row.MemberNo, "name": row.Name, "level": row.Level,
				"status": row.Status, "joined": row.Joined, "expires": row.Expires,
				"open_dues": row.OpenDues,
			},
			Drills: map[string]Drill{"name": companyDrill(tenant.Company.GetString("slug"),
				"/members/"+strconv.FormatInt(row.PublicID, 10), nil)},
		})
	}
	table.Totals = map[string]any{"open_dues": total}
	return []Table{table}, nil
}

// MembershipRosterRow is one roster member, shared by the report, its exports
// and the Laravel golden comparison.
type MembershipRosterRow struct {
	PublicID int64
	MemberNo string
	Name     string
	Level    string
	Status   string
	Joined   string
	Expires  string
	OpenDues ledger.Cents
}

// MembershipRosterRows is the query behind the roster report.
func MembershipRosterRows(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, activeOnly bool) ([]MembershipRosterRow, error) {
	filter := "m.company = {:company} AND m.deleted_at = ''"
	if activeOnly {
		filter += " AND m.is_active = TRUE"
	}
	var raw []struct {
		PublicID    int64  `db:"public_id"`
		MemberNo    string `db:"member_no"`
		Name        string `db:"display_name"`
		Level       string `db:"level_name"`
		Joined      string `db:"joined_on"`
		Expires     string `db:"expires_on"`
		CancelledAt string `db:"cancelled_at"`
		OpenDues    int64  `db:"open_dues"`
	}
	err := app.DB().NewQuery(`
		SELECT m.public_id, m.member_no, COALESCE(c.display_name, '') AS display_name,
		       COALESCE(l.name, '') AS level_name, m.joined_on, m.expires_on, m.cancelled_at,
		       COALESCE((
		         SELECT SUM(i.total_cents - i.amount_paid_cents - i.reconciled_cents)
		         FROM invoices i
		         WHERE i.company = m.company AND i.member = m.id AND i.deleted_at = ''
		           AND i.status IN ('posted', 'partial')
		           AND i.total_cents - i.amount_paid_cents - i.reconciled_cents > 0
		       ), 0) AS open_dues
		FROM members m
		LEFT JOIN contacts c ON c.id = m.contact AND c.company = m.company AND c.deleted_at = ''
		LEFT JOIN membership_levels l ON l.id = m.membership_level AND l.company = m.company
		WHERE ` + filter + `
		ORDER BY m.member_no, m.public_id`).
		Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(ctx).All(&raw)
	if err != nil {
		return nil, err
	}
	today := reportCompanyToday(tenant.Company)
	out := make([]MembershipRosterRow, 0, len(raw))
	for _, row := range raw {
		out = append(out, MembershipRosterRow{
			PublicID: row.PublicID,
			MemberNo: row.MemberNo,
			Name:     row.Name,
			Level:    row.Level,
			Status:   ledger.MemberStatusLabel(ledger.MemberEffectiveStatus(row.Expires, row.CancelledAt, ledger.DateOnly(today))),
			Joined:   row.Joined,
			Expires:  row.Expires,
			OpenDues: ledger.Cents(row.OpenDues),
		})
	}
	return out, nil
}

// MembershipRevenueByLevel mirrors the Dues Revenue by Level page: posted dues
// invoices grouped by the member's current level name.
func MembershipRevenueByLevel(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	if !tenant.Company.GetBool("features_membership") {
		return nil, access.ErrSectionForbidden
	}
	var rows []struct {
		Level   string `db:"level"`
		Count   int64  `db:"invoice_count"`
		Total   int64  `db:"total_cents"`
		FirstID int64  `db:"first_id"`
	}
	err := app.DB().NewQuery(`
		SELECT COALESCE(NULLIF(l.name, ''), 'No level') AS level,
		       COUNT(*) AS invoice_count, COALESCE(SUM(i.total_cents), 0) AS total_cents,
		       MIN(i.public_id) AS first_id
		FROM invoices i
		LEFT JOIN members m ON m.id = i.member AND m.company = i.company AND m.deleted_at = ''
		LEFT JOIN membership_levels l ON l.id = m.membership_level AND l.company = i.company
		WHERE i.company = {:company} AND i.deleted_at = '' AND i.member != ''
		  AND i.status IN ('posted', 'partial', 'paid')
		  AND i.invoice_date BETWEEN {:start} AND {:end}
		GROUP BY level
		ORDER BY total_cents DESC, first_id ASC`).
		Bind(dbx.Params{"company": tenant.Company.Id, "start": p.Start, "end": p.End}).
		WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	table := newTable("levels",
		Column{"level", "Level", Text},
		Column{"count", "Invoices", Integer},
		Column{"total_cents", "Revenue", Cents})
	var count, total int64
	for _, row := range rows {
		count += row.Count
		total += row.Total
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"level": row.Level, "count": row.Count, "total_cents": ledger.Cents(row.Total),
		}})
	}
	table.Totals = map[string]any{"count": count, "total_cents": ledger.Cents(total)}
	return []Table{table}, nil
}

func reportCompanyToday(company *core.Record) string {
	loc := time.UTC
	if zone := company.GetString("timezone"); zone != "" {
		if loaded, err := time.LoadLocation(zone); err == nil {
			loc = loaded
		}
	}
	return time.Now().In(loc).Format(time.DateOnly)
}
