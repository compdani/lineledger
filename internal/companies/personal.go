package companies

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	navHiddenPreferenceKey = "navigation.hidden"
	calculatorStandard     = "standard"
	calculatorAdding       = "adding_machine"
)

// Appearance is the personal settings saved from Laravel's appearance screen.
type Appearance struct {
	CalculatorMode string `json:"calculator_mode"`
	EscapeGoesBack bool   `json:"escape_goes_back"`
}

// GetAppearance reads the live user's appearance preferences.
func (s *Service) GetAppearance(ctx context.Context, actor *access.Principal) (Appearance, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Appearance{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Appearance{}, err
		}
	}
	principal, err := s.authorizer.AuthorizeStaffOnboarding(s.app, actor)
	if err != nil {
		return Appearance{}, err
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, principal.ActorID)
	if err != nil {
		return Appearance{}, err
	}
	return appearanceFromUser(user), nil
}

// UpdateAppearance saves the two per-user preferences. Laravel validates the
// calculator mode against its enum and treats any boolean for escape.
func (s *Service) UpdateAppearance(ctx context.Context, actor *access.Principal, input AppearanceInput) (Appearance, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Appearance{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Appearance{}, err
		}
	}
	validation := &ValidationError{Fields: map[string][]string{}}
	mode := ""
	if input.CalculatorMode != nil {
		mode = strings.TrimSpace(strings.ToLower(*input.CalculatorMode))
	}
	if input.CalculatorMode != nil && mode != calculatorStandard && mode != calculatorAdding {
		validation.add("calculator_mode", "Choose a listed calculator mode.")
	}
	if len(validation.Fields) > 0 {
		return Appearance{}, validation
	}
	var saved Appearance
	err := s.app.RunInTransaction(func(txApp core.App) error {
		principal, err := s.authorizer.AuthorizeStaffOnboarding(txApp, actor)
		if err != nil {
			return err
		}
		user, err := txApp.FindRecordById(auth.CollectionUsers, principal.ActorID)
		if err != nil {
			return err
		}
		if input.CalculatorMode != nil {
			user.Set("calculator_mode", mode)
		}
		if input.EscapeGoesBack != nil {
			if *input.EscapeGoesBack {
				user.Set("escape_goes_back", "true")
			} else {
				user.Set("escape_goes_back", "false")
			}
		}
		if err := txApp.Save(user); err != nil {
			return err
		}
		saved = appearanceFromUser(user)
		return nil
	})
	return saved, err
}

// AppearanceInput permits partial saves like Laravel's two separate actions.
type AppearanceInput struct {
	CalculatorMode *string `json:"calculator_mode"`
	EscapeGoesBack *bool   `json:"escape_goes_back"`
}

func appearanceFromUser(user *core.Record) Appearance {
	mode := strings.TrimSpace(user.GetString("calculator_mode"))
	if mode != calculatorAdding {
		mode = calculatorStandard
	}
	// Laravel's column default is true and an unset select keeps that default.
	escape := user.GetString("escape_goes_back") != "false"
	return Appearance{CalculatorMode: mode, EscapeGoesBack: escape}
}

// MembershipView is one row on Laravel's Organizations settings screen.
type MembershipView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Slug        string `json:"slug"`
	Role        string `json:"role"`
	RoleLabel   string `json:"role_label"`
	IsCurrent   bool   `json:"is_current"`
	IsPersonal  bool   `json:"is_personal"`
	CanEdit     bool   `json:"can_edit"`
	CanDelete   bool   `json:"can_delete"`
}

// ListMemberships returns every live organization the actor belongs to.
func (s *Service) ListMemberships(ctx context.Context, actor *access.Principal) ([]MembershipView, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	principal, err := s.authorizer.AuthorizeStaffOnboarding(s.app, actor)
	if err != nil {
		return nil, err
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, principal.ActorID)
	if err != nil {
		return nil, err
	}
	currentID := user.GetString("current_company")
	var rows []struct {
		ID        string `db:"id"`
		Name      string `db:"name"`
		BrandName string `db:"brand_name"`
		Slug      string `db:"slug"`
		Role      string `db:"role"`
	}
	err = s.app.DB().NewQuery(`
		SELECT c.id, c.name, c.brand_name, c.slug, m.role
		FROM company_members m
		INNER JOIN companies c ON c.id = m.company
		WHERE m.user = {:user}
		  AND m.active = 1
		  AND m.revoked_at = ''
		  AND c.active = 1
		  AND c.deleted_at = ''
		ORDER BY LOWER(COALESCE(NULLIF(c.brand_name, ''), c.name)) ASC, c.slug ASC, c.id ASC
	`).Bind(dbx.Params{"user": principal.ActorID}).All(&rows)
	if err != nil {
		return nil, err
	}
	out := make([]MembershipView, 0, len(rows))
	for _, row := range rows {
		role := auth.CompanyRole(row.Role)
		if !role.IsValid() {
			continue
		}
		display := strings.TrimSpace(row.BrandName)
		if display == "" {
			display = row.Name
		}
		out = append(out, MembershipView{
			ID: row.ID, Name: row.Name, DisplayName: display, Slug: row.Slug,
			Role: row.Role, RoleLabel: roleLabel(role),
			IsCurrent: row.ID == currentID, IsPersonal: false,
			CanEdit:   role == auth.RoleOwner || role == auth.RoleAdmin,
			CanDelete: role == auth.RoleOwner,
		})
	}
	return out, nil
}

func roleLabel(role auth.CompanyRole) string {
	switch role {
	case auth.RoleOwner:
		return "Owner"
	case auth.RoleAdmin:
		return "Admin"
	case auth.RoleAccountant:
		return "Accountant"
	case auth.RoleCustom:
		return "Custom"
	default:
		return string(role)
	}
}

// SwitchResult is the destination of Laravel's company switcher.
type SwitchResult struct {
	Next string `json:"next"`
}

// SwitchCompany records the chosen company as the user's current one. The
// optional from slug is trusted only when the actor still belongs to it.
func (s *Service) SwitchCompany(ctx context.Context, actor *access.Principal, slug, fromSlug string) (SwitchResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return SwitchResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SwitchResult{}, err
		}
	}
	var result SwitchResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, access.CompanyAuthOptions{
			AllowedAudiences:     []access.ActorKind{access.ActorStaff},
			AllowIncompleteSetup: true,
		})
		if err != nil {
			return err
		}
		principal, err := s.authorizer.AuthorizeStaffOnboarding(txApp, actor)
		if err != nil {
			return err
		}
		user, err := txApp.FindRecordById(auth.CollectionUsers, principal.ActorID)
		if err != nil {
			return err
		}
		from := fromCompanySlug(txApp, principal.ActorID, user.GetString("current_company"), fromSlug)
		toSlug := tenant.Company.GetString("slug")
		user.Set("current_company", tenant.Company.Id)
		if err := txApp.Save(user); err != nil {
			return err
		}
		if from != toSlug {
			if err := auth.RecordCompanySwitched(txApp, user, from, toSlug); err != nil {
				return err
			}
		}
		result.Next = "/" + toSlug + "/dashboard"
		return nil
	})
	return result, err
}

func fromCompanySlug(app core.App, userID, currentID, fromSlug string) string {
	fromSlug = strings.TrimSpace(fromSlug)
	if fromSlug != "" {
		if record, err := app.FindFirstRecordByFilter(
			auth.CollectionCompanies,
			"slug = {:slug} && active = true && deleted_at = ''",
			dbx.Params{"slug": fromSlug},
		); err == nil && record != nil && sourceAllowed(app, userID, record.Id) {
			return fromSlug
		}
	}
	if currentID != "" {
		if record, err := app.FindRecordById(auth.CollectionCompanies, currentID); err == nil && record.GetBool("active") && record.GetDateTime("deleted_at").IsZero() {
			return record.GetString("slug")
		}
	}
	return ""
}

// DeleteCompany soft-deletes the company after Laravel's owner and exact-name
// checks. Membership and invitation rows stay intact, so Restore can rebuild it
// and a soft-deleted company is unreachable through the live-company checks.
func (s *Service) DeleteCompany(ctx context.Context, actor *access.Principal, slug, confirmName string) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorStaff},
			MinRole:          auth.RoleOwner,
		})
		if err != nil {
			return err
		}
		company := tenant.Company
		if strings.TrimSpace(confirmName) == "" {
			return &ValidationError{Fields: map[string][]string{"name": {"The name field is required."}}}
		}
		if confirmName != company.GetString("name") {
			return &ValidationError{Fields: map[string][]string{"name": {"The company name does not match."}}}
		}

		principal, err := s.authorizer.AuthorizeStaffOnboarding(txApp, actor)
		if err != nil {
			return err
		}
		fallback := fallbackCompanyID(txApp, principal.ActorID, company.Id)

		// Every other user pointing at the deleted company loses that pointer.
		// Laravel moves them to their personal company; the port has no personal
		// companies, so the equivalent is an empty pointer.
		users, err := txApp.FindRecordsByFilter(
			auth.CollectionUsers,
			"current_company = {:company} && id != {:actor}",
			"",
			0,
			0,
			dbx.Params{"company": company.Id, "actor": principal.ActorID},
		)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, user := range users {
			user.Set("current_company", "")
			if err := txApp.Save(user); err != nil {
				return err
			}
		}

		company.Set("deleted_at", time.Now().UTC())
		if err := txApp.Save(company); err != nil {
			return err
		}

		actorUser, err := txApp.FindRecordById(auth.CollectionUsers, principal.ActorID)
		if err != nil {
			return err
		}
		if actorUser.GetString("current_company") == company.Id {
			if fallback != "" {
				actorUser.Set("current_company", fallback)
			} else {
				actorUser.Set("current_company", "")
			}
			if err := txApp.Save(actorUser); err != nil {
				return err
			}
		}
		return nil
	})
}

func fallbackCompanyID(app core.App, userID, excludingID string) string {
	var row struct {
		ID string `db:"id"`
	}
	err := app.DB().NewQuery(`
		SELECT c.id
		FROM company_members m
		INNER JOIN companies c ON c.id = m.company
		WHERE m.user = {:user}
		  AND m.company != {:excluding}
		  AND m.active = 1
		  AND m.revoked_at = ''
		  AND c.active = 1
		  AND c.deleted_at = ''
		ORDER BY LOWER(c.name) ASC, c.id ASC
		LIMIT 1
	`).Bind(dbx.Params{"user": userID, "excluding": excludingID}).One(&row)
	if err != nil {
		return ""
	}
	return row.ID
}

// HiddenNavigation returns the user's hidden navigation keys for the company.
func HiddenNavigation(app core.App, userID, companyID string) (map[string]bool, error) {
	hidden := map[string]bool{}
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(companyID) == "" {
		return hidden, nil
	}
	record, err := app.FindFirstRecordByFilter(
		auth.CollectionUserPreferences,
		"user = {:user} && company = {:company} && pref_key = {:key}",
		dbx.Params{"user": userID, "company": companyID, "key": navHiddenPreferenceKey},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return hidden, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	if err := record.UnmarshalJSONField("value", &keys); err != nil {
		return hidden, nil
	}
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key != "" {
			hidden[key] = true
		}
	}
	return hidden, nil
}

// SaveHiddenNavigation replaces the user's hidden keys for the company. An
// empty list deletes the preference, matching Laravel's reset.
func SaveHiddenNavigation(app core.App, userID, companyID string, hidden []string) error {
	cleaned := make([]string, 0, len(hidden))
	seen := map[string]bool{}
	for _, key := range hidden {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, key)
	}
	record, err := app.FindFirstRecordByFilter(
		auth.CollectionUserPreferences,
		"user = {:user} && company = {:company} && pref_key = {:key}",
		dbx.Params{"user": userID, "company": companyID, "key": navHiddenPreferenceKey},
	)
	if errors.Is(err, sql.ErrNoRows) {
		if len(cleaned) == 0 {
			return nil
		}
		collection, err := app.FindCachedCollectionByNameOrId(auth.CollectionUserPreferences)
		if err != nil {
			return err
		}
		record = core.NewRecord(collection)
		record.Set("user", userID)
		record.Set("company", companyID)
		record.Set("pref_key", navHiddenPreferenceKey)
	} else if err != nil {
		return err
	} else if len(cleaned) == 0 {
		return app.Delete(record)
	}
	record.Set("value", cleaned)
	return app.Save(record)
}

// CurrentCompany resolves the user's remembered company ID, checking that it is
// still live and that the user is still a member.
func CurrentCompany(app core.App, userID string) (*core.Record, error) {
	user, err := app.FindRecordById(auth.CollectionUsers, userID)
	if err != nil {
		return nil, err
	}
	companyID := user.GetString("current_company")
	if companyID == "" {
		return nil, sql.ErrNoRows
	}
	if !sourceAllowed(app, userID, companyID) {
		return nil, sql.ErrNoRows
	}
	return app.FindRecordById(auth.CollectionCompanies, companyID)
}
