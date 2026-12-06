package access

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/project"
)

// Site setting key for platform-wide disabled sections (mirrors app/Support/SiteSettings.php).
const SiteSettingDisabledSections = "disabled_sections"

// Current versions of the fork’s own legal documents.
const (
	DefaultLegalTermsVersion   = project.TermsVersion
	DefaultLegalPrivacyVersion = project.PrivacyVersion
)

// LegalDocumentRequirement identifies one legal document version that every
// staff user must accept before accessing tenant business surfaces.
type LegalDocumentRequirement struct {
	Key     string
	Version string
}

// Options configures policy gates enforced by Access.
type Options struct {
	// RequiredLegalDocs lists every legal document version that staff users must
	// have accepted in legal_acceptances before using staff workspace endpoints.
	// Defaults to the fork’s current terms and privacy versions.
	RequiredLegalDocs []LegalDocumentRequirement

	// EnforceMaintenance blocks non-site-admin access when site_settings
	// maintenance_mode is enabled. Defaults to true.
	EnforceMaintenance bool
}

// DefaultOptions returns the fail-closed Phase 1 authorization defaults.
func DefaultOptions() Options {
	return Options{
		RequiredLegalDocs: []LegalDocumentRequirement{
			{Key: "terms", Version: DefaultLegalTermsVersion},
			{Key: "privacy", Version: DefaultLegalPrivacyVersion},
		},
		EnforceMaintenance: true,
	}
}

func normalizeOptions(opts ...Options) Options {
	if len(opts) == 0 {
		return DefaultOptions()
	}
	return opts[0]
}

// MaintenanceModeEnabled reports whether site_settings maintenance_mode is on.
// Fails closed on DB error; defaults to false when the row is absent.
func MaintenanceModeEnabled(app core.App) (bool, error) {
	if app == nil {
		return true, ErrInvalidActor
	}
	rec, err := app.FindFirstRecordByFilter(
		auth.CollectionSiteSettings,
		"key = {:key}",
		dbx.Params{"key": auth.SiteSettingMaintenanceMode},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	return rec.GetBool("enabled"), nil
}

// DisabledSections returns the platform-wide disabled application sections
// configured in site_settings (key = "disabled_sections").
func DisabledSections(app core.App) ([]auth.Section, error) {
	if app == nil {
		return nil, ErrInvalidActor
	}
	rec, err := app.FindFirstRecordByFilter(
		auth.CollectionSiteSettings,
		"key = {:key}",
		dbx.Params{"key": SiteSettingDisabledSections},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	raw := rec.GetString("value")
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		// Fail closed on corrupted kill-switch JSON rather than silently enabling sections.
		return nil, err
	}

	out := make([]auth.Section, 0, len(values))
	for _, v := range values {
		s := auth.Section(strings.TrimSpace(v))
		if s.IsValid() && s != auth.SectionSettings && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// SectionEnabled reports whether section is enabled platform-wide (and for
// company once Phase 2/3 per-company override columns are added). Settings can
// never be switched off, matching app/Support/SiteSettings.php::sectionEnabled().
func SectionEnabled(app core.App, company *core.Record, section auth.Section) (bool, error) {
	if !section.IsValid() {
		return false, nil
	}
	if section == auth.SectionSettings {
		return true, nil
	}

	disabled, err := DisabledSections(app)
	if err != nil {
		return false, err
	}
	return sectionEnabled(company, section, disabled), nil
}

func sectionEnabled(company *core.Record, section auth.Section, disabled []auth.Section) bool {
	if section != auth.SectionPayroll || company == nil || company.Collection() == nil {
		return !slices.Contains(disabled, section)
	}
	fields := company.Collection().Fields
	if fields.GetByName("payroll_admin_enabled_at") != nil && !company.GetDateTime("payroll_admin_enabled_at").IsZero() {
		return true
	}
	// The US port carries Laravel's per-company payroll switch.
	if fields.GetByName("features_payroll") != nil && !company.GetBool("features_payroll") {
		return false
	}
	return !slices.Contains(disabled, section)
}

// OutstandingLegalDocuments returns the required legal documents that staff
// user userID has not yet accepted at their current required version.
func OutstandingLegalDocuments(app core.App, userID string, required []LegalDocumentRequirement) ([]LegalDocumentRequirement, error) {
	if app == nil || strings.TrimSpace(userID) == "" {
		return nil, ErrInvalidActor
	}
	if len(required) == 0 {
		return nil, nil
	}

	records, err := app.FindRecordsByFilter(
		auth.CollectionLegalAcceptances,
		"user = {:user}",
		"",
		0,
		0,
		dbx.Params{"user": userID},
	)
	if err != nil {
		return nil, err
	}

	accepted := make(map[string]struct{}, len(records))
	for _, rec := range records {
		key := rec.GetString("document_key")
		ver := rec.GetString("version")
		if key != "" && ver != "" {
			accepted[key+"@"+ver] = struct{}{}
		}
	}

	var missing []LegalDocumentRequirement
	for _, req := range required {
		if strings.TrimSpace(req.Key) == "" || strings.TrimSpace(req.Version) == "" {
			continue
		}
		if _, ok := accepted[req.Key+"@"+req.Version]; !ok {
			missing = append(missing, req)
		}
	}
	return missing, nil
}

// HasCurrentLegalAcceptance reports whether staff user userID has accepted
// every required legal document version.
func HasCurrentLegalAcceptance(app core.App, userID string, required []LegalDocumentRequirement) (bool, error) {
	missing, err := OutstandingLegalDocuments(app, userID, required)
	if err != nil {
		return false, err
	}
	return len(missing) == 0, nil
}

// RouteSections maps a canonical LineLedger route name to the application
// section(s) that gate it, mirroring app/Enums/Section.php::forRouteName().
// Returning nil/empty indicates an ungated route (e.g., dashboard or insights).
func RouteSections(routeName string) []auth.Section {
	routeName = strings.TrimSpace(routeName)
	if routeName == "" {
		return nil
	}

	segment, _, _ := strings.Cut(routeName, ".")
	switch segment {
	case "customers", "estimates", "sales-orders", "invoices", "invoice-templates",
		"credit-memos", "receipts", "sales-receipts", "members", "reminders":
		return []auth.Section{auth.SectionCustomers}
	case "vendors", "bills", "bill-payments", "purchase-orders", "vendor-credits", "expenses":
		return []auth.Section{auth.SectionVendors}
	case "donations", "donation-receipts", "grants":
		return []auth.Section{auth.SectionFundraising}
	case "recurring":
		return []auth.Section{auth.SectionCustomers, auth.SectionVendors}
	case "employees", "reimbursements":
		return []auth.Section{auth.SectionEmployees}
	case "payroll", "pay-runs", "payroll-schedules", "payroll-cheques",
		"time-entries", "time-off-policies", "time-off-requests":
		return []auth.Section{auth.SectionPayroll}
	case "inventory":
		return []auth.Section{auth.SectionInventory}
	case "accounts", "journal", "journal-entry-templates", "recurring-journal",
		"assets", "opening-balances":
		return []auth.Section{auth.SectionAccounting}
	case "banking", "cheques", "deposits", "transfers":
		return []auth.Section{auth.SectionBanking}
	case "inbox":
		return []auth.Section{auth.SectionInbox}
	case "reports", "tax-returns", "budgets":
		return []auth.Section{auth.SectionReports}
	case "insights":
		return nil
	case "lists":
		return []auth.Section{auth.SectionLists}
	case "documents":
		return []auth.Section{auth.SectionDocuments}
	case "settings", "migration":
		return []auth.Section{auth.SectionSettings}
	default:
		return nil
	}
}
