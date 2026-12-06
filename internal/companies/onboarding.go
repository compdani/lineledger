package companies

import (
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// RestartOnboarding resets the tip progress while retaining the other settings.
func (s *Service) RestartOnboarding(actor *access.Principal, slug, expected string, lease LeaseHook) (string, error) {
	var version string
	err := s.app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(tx, actor, slug, companySettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		if expected == "" || strings.TrimSpace(expected) != company.GetString("updated") {
			return ErrCompanyChanged
		}
		finish, err := lease(tx, tenant, company)
		if err != nil {
			return err
		}
		settings := companySettings(company)
		settings["onboarding"] = map[string]any{"enabled": true, "completed": []string{}, "dismissed": false}
		company.Set("settings", settings)
		if err := tx.Save(company); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		version = company.GetString("updated")
		return nil
	})
	return version, err
}
