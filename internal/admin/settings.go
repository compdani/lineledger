package admin

import (
	"database/sql"
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

type dashboardStats struct {
	Users             int      `json:"users"`
	SiteAdmins        int      `json:"site_admins"`
	Companies         int      `json:"companies"`
	DeletedCompanies  int      `json:"deleted_companies"`
	RegistrationsOpen bool     `json:"registrations_enabled"`
	MaintenanceMode   bool     `json:"maintenance_mode"`
	DisabledSections  []string `json:"disabled_sections"`
	MailConfigured    bool     `json:"mail_configured"`
	SupportEnabled    bool     `json:"support_enabled"`
}

func (s *Service) handleDashboard(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	settings, err := s.siteSettings()
	if err != nil {
		return e.InternalServerError("Couldn't read site settings.", err)
	}
	var stats dashboardStats
	queries := []struct {
		query string
		dest  *int
	}{
		{`SELECT COUNT(*) FROM users`, &stats.Users},
		{`SELECT COUNT(*) FROM users WHERE site_admin = 1`, &stats.SiteAdmins},
		{`SELECT COUNT(*) FROM companies WHERE deleted_at = ''`, &stats.Companies},
		{`SELECT COUNT(*) FROM companies WHERE deleted_at != ''`, &stats.DeletedCompanies},
	}
	for _, q := range queries {
		if err := s.app.DB().NewQuery(q.query).Row(q.dest); err != nil {
			return e.InternalServerError("Couldn't count platform data.", err)
		}
	}
	stats.RegistrationsOpen = settings.RegistrationsEnabled
	stats.MaintenanceMode = settings.MaintenanceMode
	stats.DisabledSections = make([]string, 0, len(settings.DisabledSections))
	for _, raw := range settings.DisabledSections {
		stats.DisabledSections = append(stats.DisabledSections, sectionLabel(auth.Section(raw)))
	}
	stats.MailConfigured = s.mailConfigured()
	stats.SupportEnabled = s.supportEnabled()
	return e.JSON(http.StatusOK, stats)
}

func (s *Service) handleGetSettings(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	settings, err := s.siteSettings()
	if err != nil {
		return e.InternalServerError("Couldn't read site settings.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"registrations_enabled": settings.RegistrationsEnabled,
		"maintenance_mode":      settings.MaintenanceMode,
		"disabled_sections":     settings.DisabledSections,
		"sections":              sectionOptions(),
	})
}

func sectionOptions() []map[string]string {
	out := make([]map[string]string, 0, len(auth.AllSections())-1)
	for _, section := range auth.AllSections() {
		if section == auth.SectionSettings {
			continue
		}
		out = append(out, map[string]string{"value": string(section), "label": sectionLabel(section)})
	}
	return out
}

func sectionLabel(section auth.Section) string {
	switch section {
	case auth.SectionCustomers:
		return "Customers"
	case auth.SectionVendors:
		return "Vendors"
	case auth.SectionEmployees:
		return "Employees"
	case auth.SectionPayroll:
		return "Payroll"
	case auth.SectionInventory:
		return "Inventory"
	case auth.SectionAccounting:
		return "Accounting"
	case auth.SectionBanking:
		return "Banking"
	case auth.SectionInbox:
		return "Inbox"
	case auth.SectionFundraising:
		return "Fundraising"
	case auth.SectionReports:
		return "Reports"
	case auth.SectionLists:
		return "Lists"
	case auth.SectionDocuments:
		return "Documents"
	default:
		return string(section)
	}
}

func (s *Service) handleSaveSettings(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	var body siteSetting
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	saved, err := s.saveSiteSettings(body)
	if err != nil {
		return e.InternalServerError("Couldn't save site settings.", err)
	}
	if err := s.recordAdminEvent(e, "site_settings_updated", "", "", call.user.Email(), map[string]any{
		"actor":                 call.user.Email(),
		"registrations_enabled": saved.RegistrationsEnabled,
		"maintenance_mode":      saved.MaintenanceMode,
		"disabled_sections":     saved.DisabledSections,
	}); err != nil {
		return e.InternalServerError("Settings were saved but the audit event could not be written.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"registrations_enabled": saved.RegistrationsEnabled,
		"maintenance_mode":      saved.MaintenanceMode,
		"disabled_sections":     saved.DisabledSections,
	})
}

// SiteSettingRow is exposed for tests and CLI inspection of the stored values.
func (s *Service) SiteSettingRow(key string) (*core.Record, error) {
	rec, err := s.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = {:key}", dbx.Params{"key": key})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}
