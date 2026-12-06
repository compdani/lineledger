package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
)

const (
	appearancePath         = APIPrefix + "/settings/appearance"
	profileSettingsPath    = APIPrefix + "/settings/profile"
	navigationSettingsPath = APIPrefix + "/settings/navigation"
	legalSettingsPath      = APIPrefix + "/settings/legal"
	securitySettingsPath   = APIPrefix + "/settings/security"
	securityPasswordPath   = APIPrefix + "/settings/security/password"
	securitySessionsPath   = APIPrefix + "/settings/security/sessions"
	twoFactorStatusPath    = APIPrefix + "/auth/two-factor/status"
	twoFactorConfirmPath   = APIPrefix + "/auth/two-factor/confirm"
	twoFactorPasskeyPath   = APIPrefix + "/auth/two-factor/passkey"
)

// RegisterPersonalSettingsRoutes mounts the appearance, sidebar, legal and
// security screens, plus the native-Otp two-factor re-confirmation that gates
// the security page.
func RegisterPersonalSettingsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *companies.Service) {
	r.GET(appearancePath, func(e *core.RequestEvent) error {
		return serveAppearance(e, policy, service)
	})
	r.PUT(appearancePath, func(e *core.RequestEvent) error {
		return saveAppearance(e, policy, service)
	})
	r.GET(profileSettingsPath, func(e *core.RequestEvent) error {
		return serveProfileSettings(e, policy)
	})
	r.PUT(profileSettingsPath, func(e *core.RequestEvent) error {
		return saveProfileSettings(e, policy)
	})
	accountDeletionLimiter := newMinuteLimiter(passwordAttemptsPerMinute)
	r.DELETE(profileSettingsPath, func(e *core.RequestEvent) error {
		return deleteProfileAccount(e, policy, accountDeletionLimiter)
	})
	r.GET(navigationSettingsPath, func(e *core.RequestEvent) error {
		return serveNavigationSettings(e, policy)
	})
	r.PUT(navigationSettingsPath, func(e *core.RequestEvent) error {
		return saveNavigationSettings(e, policy)
	})
	r.GET(legalSettingsPath, func(e *core.RequestEvent) error {
		return serveLegalSettings(e, policy)
	})
	r.GET(securitySettingsPath, func(e *core.RequestEvent) error {
		return serveSecuritySettings(e, policy)
	})
	passwordLimiter := newMinuteLimiter(passwordAttemptsPerMinute)
	r.PUT(securityPasswordPath, func(e *core.RequestEvent) error {
		return changePassword(e, policy, passwordLimiter)
	})
	r.GET(securitySessionsPath, func(e *core.RequestEvent) error {
		return listStaffSessions(e, policy)
	})
	r.DELETE(securitySessionsPath+"/{id}", func(e *core.RequestEvent) error {
		return revokeStaffSession(e, policy)
	})
	r.GET(twoFactorStatusPath, func(e *core.RequestEvent) error {
		return serveTwoFactorStatus(e, policy)
	})

	r.POST(twoFactorConfirmPath, func(e *core.RequestEvent) error {
		return confirmTwoFactor(e, policy)
	})
	r.POST(twoFactorPasskeyPath, func(e *core.RequestEvent) error {
		return confirmTwoFactorWithPasskey(e, policy)
	})
}

func serveProfileSettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if actor.Kind != access.ActorStaff {
		return e.ForbiddenError("Only staff accounts can edit this profile.", nil)
	}
	user, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
	if err != nil {
		return e.UnauthorizedError("Authentication is required.", nil)
	}
	return e.JSON(http.StatusOK, profileResponse(user))
}

func saveProfileSettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if actor.Kind != access.ActorStaff {
		return e.ForbiddenError("Only staff accounts can edit this profile.", nil)
	}
	var body struct {
		Name   string `json:"name"`
		Locale string `json:"locale"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	fields := map[string][]string{}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}
	locale := strings.TrimSpace(body.Locale)
	if locale != "" && locale != "en" {
		fields["locale"] = []string{"The selected locale is invalid."}
	}
	if len(fields) > 0 {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  fields,
		})
	}
	var updated *core.Record
	err = e.App.RunInTransaction(func(txApp core.App) error {
		user, err := txApp.FindRecordById(auth.CollectionUsers, actor.ActorID)
		if err != nil {
			return err
		}
		user.Set("name", name)
		updated = user
		return txApp.Save(user)
	})
	if err != nil {
		return e.InternalServerError("Couldn't update the profile.", err)
	}
	return e.JSON(http.StatusOK, profileResponse(updated))
}

func deleteProfileAccount(e *core.RequestEvent, policy *access.Access, limiter *cspReportLimiter) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if actor.Kind != access.ActorStaff {
		return e.ForbiddenError("Only staff accounts can delete this profile.", nil)
	}
	if !limiter.allow(actor.ActorID, time.Now()) {
		e.Response.Header().Set("Retry-After", "60")
		return e.TooManyRequestsError("Too many password attempts. Try again in a minute.", nil)
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	err = auth.DeleteOwnStaffAccount(e, actor.ActorID, body.Password)
	var blocked *auth.DeleteAccountBlocked
	switch {
	case errors.Is(err, auth.ErrDeleteAccountPassword):
		return e.Error(http.StatusUnprocessableEntity, "The provided password is incorrect.", nil)
	case errors.Is(err, auth.ErrIneligibleAccount):
		return e.ForbiddenError("A verified staff account is required.", nil)
	case errors.As(err, &blocked):
		return e.Error(http.StatusConflict, err.Error(), nil)
	case err != nil:
		return e.InternalServerError("Couldn't delete the account.", err)
	default:
		return e.NoContent(http.StatusNoContent)
	}
}

func profileResponse(user *core.Record) map[string]any {
	return map[string]any{
		"name":                  user.GetString("name"),
		"email":                 user.Email(),
		"locale":                "en",
		"available_locales":     []string{"en"},
		"email_change_verified": true,
		"verified":              user.Verified(),
	}
}

func serveAppearance(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	appearance, err := service.GetAppearance(e.Request.Context(), actor)
	if err != nil {
		return personalSettingsError(e, err)
	}
	return e.JSON(http.StatusOK, appearance)
}

func saveAppearance(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	var input companies.AppearanceInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	appearance, err := service.UpdateAppearance(e.Request.Context(), actor, input)
	if err != nil {
		return personalSettingsError(e, err)
	}
	return e.JSON(http.StatusOK, appearance)
}

type navigationCompany struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type navigationSettingsResponse struct {
	Company *navigationCompany `json:"company"`
	Groups  []navigationGroup  `json:"groups"`
	Hidden  []string           `json:"hidden"`
}

func currentNavigationWorkspace(e *core.RequestEvent, policy *access.Access) (*workspaceAccess, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	company, err := companies.CurrentCompany(e.App, actor.ActorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, e.InternalServerError("Couldn't load the current company.", err)
	}
	tenant, err := policy.AuthorizeCompanyByID(e.App, actor, company.Id, access.CompanyAuthOptions{
		AllowedAudiences:     []access.ActorKind{access.ActorStaff},
		AllowIncompleteSetup: true,
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return &workspaceAccess{app: e.App, tenant: tenant, enabled: map[auth.Section]bool{}}, nil
}

func serveNavigationSettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	workspace, err := currentNavigationWorkspace(e, policy)
	if err != nil {
		return err
	}
	if workspace == nil {
		return e.JSON(http.StatusOK, navigationSettingsResponse{Groups: []navigationGroup{}, Hidden: []string{}})
	}
	groups := buildNavigation(workspace)
	hidden, err := companies.HiddenNavigation(e.App, workspace.tenant.Principal.ActorID, workspace.tenant.Company.Id)
	if err != nil {
		return e.InternalServerError("Couldn't load the sidebar preferences.", err)
	}
	company := workspace.tenant.Company
	return e.JSON(http.StatusOK, navigationSettingsResponse{
		Company: &navigationCompany{ID: company.Id, Name: company.GetString("name"), Slug: company.GetString("slug")},
		Groups:  groups,
		Hidden:  keysOf(hidden),
	})
}

func saveNavigationSettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	workspace, err := currentNavigationWorkspace(e, policy)
	if err != nil {
		return err
	}
	if workspace == nil {
		return e.BadRequestError("Select a company before customizing its sidebar.", nil)
	}
	var input struct {
		Hidden    []string `json:"hidden"`
		Reset     bool     `json:"reset"`
		CompanyID string   `json:"company_id"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	userID := workspace.tenant.Principal.ActorID
	companyID := workspace.tenant.Company.Id
	if input.CompanyID != "" && input.CompanyID != companyID {
		return e.Error(http.StatusConflict, "The selected company changed. Reload the sidebar settings.", nil)
	}
	if input.Reset {
		if err := companies.SaveHiddenNavigation(e.App, userID, companyID, nil); err != nil {
			return e.InternalServerError("Couldn't reset the sidebar.", err)
		}
		return serveNavigationSettings(e, policy)
	}
	catalog := map[string]bool{}
	for _, group := range buildNavigation(workspace) {
		catalog[group.Key] = true
		for _, item := range group.Items {
			catalog[item.Key] = true
		}
	}
	existing, err := companies.HiddenNavigation(e.App, userID, companyID)
	if err != nil {
		return e.InternalServerError("Couldn't load the sidebar preferences.", err)
	}
	next := make([]string, 0, len(existing)+len(input.Hidden))
	// Preferences for links that are hidden by a disabled feature survive, just
	// like Laravel leaves non-catalog keys untouched.
	for key := range existing {
		if !catalog[key] {
			next = append(next, key)
		}
	}
	seen := map[string]bool{}
	for _, key := range input.Hidden {
		key = strings.TrimSpace(key)
		if catalog[key] && !seen[key] {
			seen[key] = true
			next = append(next, key)
		}
	}
	if err := companies.SaveHiddenNavigation(e.App, userID, companyID, next); err != nil {
		return e.InternalServerError("Couldn't save the sidebar.", err)
	}
	return serveNavigationSettings(e, policy)
}

func keysOf(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for key, value := range values {
		if value {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

type legalSettingsDocument struct {
	Key                string `json:"key"`
	Title              string `json:"title"`
	Version            string `json:"version"`
	URL                string `json:"url"`
	RequiresAcceptance bool   `json:"requires_acceptance"`
	AcceptedAt         string `json:"accepted_at,omitempty"`
	AcceptedVersion    string `json:"accepted_version,omitempty"`
	Stale              bool   `json:"stale"`
}

func serveLegalSettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := policy.AuthorizeStaffOnboarding(e.App, actor); err != nil {
		return access.ToAPIError(e, err)
	}
	accepted, err := latestLegalAcceptances(e.App, actor.ActorID)
	if err != nil {
		return e.InternalServerError("Couldn't load your legal acceptances.", err)
	}
	documents := make([]legalSettingsDocument, 0, len(policy.Options().RequiredLegalDocs))
	for _, requirement := range policy.Options().RequiredLegalDocs {
		document := legalSettingsDocument{
			Key: requirement.Key, Title: legalTitle(requirement.Key), Version: requirement.Version,
			URL: legalURL(requirement.Key), RequiresAcceptance: true,
		}
		if latest, ok := accepted[requirement.Key]; ok {
			document.AcceptedAt = latest.AcceptedAt
			document.AcceptedVersion = latest.Version
			document.Stale = latest.Version != requirement.Version
		}
		documents = append(documents, document)
	}
	return e.JSON(http.StatusOK, map[string]any{"documents": documents})
}

type legalAcceptanceRow struct {
	Version    string
	AcceptedAt string
}

func latestLegalAcceptances(app core.App, userID string) (map[string]legalAcceptanceRow, error) {
	records, err := app.FindRecordsByFilter(
		auth.CollectionLegalAcceptances,
		"user = {:user}",
		"-accepted_at",
		0,
		0,
		dbx.Params{"user": userID},
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out := map[string]legalAcceptanceRow{}
	for _, record := range records {
		key := record.GetString("document_key")
		if key == "" {
			continue
		}
		if _, exists := out[key]; exists {
			continue
		}
		acceptedAt := ""
		if value := record.GetDateTime("accepted_at"); !value.IsZero() {
			acceptedAt = value.Time().UTC().Format(time.RFC3339)
		}
		out[key] = legalAcceptanceRow{Version: record.GetString("version"), AcceptedAt: acceptedAt}
	}
	return out, nil
}

func legalTitle(key string) string {
	switch key {
	case "terms":
		return "Terms of Service"
	case "privacy":
		return "Privacy Policy"
	case "dpa":
		return "Data Processing Addendum"
	case "security":
		return "Security"
	case "subprocessors":
		return "Sub-processors"
	default:
		return key
	}
}

func legalURL(key string) string {
	switch key {
	case "terms":
		return "/terms.html"
	case "privacy":
		return "/privacy.html"
	default:
		return "/" + key + ".html"
	}
}

func serveSecuritySettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, user, err := privilegedSecurityUser(e, policy)
	if err != nil {
		return err
	}
	_ = actor
	confirmedAt, err := auth.TwoFactorConfirmedAt(e.App, bearerToken(e), time.Now().UTC())
	if err != nil {
		return e.UnauthorizedError("Authentication is required.", nil)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"two_factor": map[string]any{
			"required":     true,
			"confirmed":    !confirmedAt.IsZero(),
			"confirmed_at": formatOptionalTime(confirmedAt),
		},
		"password_policy": auth.PasswordPolicyMessage,
		"email":           user.Email(),
	})
}

func listStaffSessions(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	_, user, err := privilegedSecurityUser(e, policy)
	if err != nil {
		return err
	}
	sessions, err := auth.ListStaffSessions(e.App, user.Id, bearerToken(e))
	if err != nil {
		return e.InternalServerError("Couldn't load the signed-in devices.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"sessions": sessions})
}

func revokeStaffSession(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	_, user, err := privilegedSecurityUser(e, policy)
	if err != nil {
		return err
	}
	err = auth.RevokeStaffSession(e.App, user.Id, strings.TrimSpace(e.Request.PathValue("id")), user.Id, bearerToken(e))
	switch {
	case err == nil:
		return e.NoContent(http.StatusNoContent)
	case errors.Is(err, auth.ErrSessionNotFound):
		return e.NotFoundError("The requested session wasn't found.", nil)
	case errors.Is(err, auth.ErrTokenInvalid):
		return e.BadRequestError("The session you are using can't be revoked here. Sign out instead.", nil)
	default:
		return e.InternalServerError("Couldn't revoke the session.", err)
	}
}

func privilegedSecurityUser(e *core.RequestEvent, policy *access.Access) (*access.Principal, *core.Record, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, nil, access.ToAPIError(e, err)
	}
	if _, err := policy.AuthorizeStaffOnboarding(e.App, actor); err != nil {
		return nil, nil, access.ToAPIError(e, err)
	}
	user, err := auth.RequireTwoFactorConfirmed(e.App, bearerToken(e), time.Now().UTC())
	if err != nil {
		if errors.Is(err, auth.ErrTwoFactorRequired) || errors.Is(err, auth.ErrRecentAuthRequired) {
			return nil, nil, e.JSON(http.StatusForbidden, map[string]any{
				"message": "Confirm your identity to continue.",
				"code":    "recent_auth_required",
			})
		}
		return nil, nil, access.ToAPIError(e, err)
	}
	return actor, user, nil
}

func changePassword(e *core.RequestEvent, policy *access.Access, limiter *cspReportLimiter) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	if _, _, err := privilegedSecurityUser(e, policy); err != nil {
		return err
	}
	twoFactorAt, err := auth.TwoFactorConfirmedAt(e.App, bearerToken(e), time.Now().UTC())
	if err != nil {
		return access.ToAPIError(e, err)
	}
	var body struct {
		CurrentPassword      string `json:"current_password"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if !limiter.allow(actor.ActorID, time.Now()) {
		e.Response.Header().Set("Retry-After", "60")
		return e.TooManyRequestsError("Too many password attempts. Try again in a minute.", nil)
	}
	user, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
	if err != nil {
		return e.UnauthorizedError("Authentication is required.", nil)
	}
	fields := map[string][]string{}
	if strings.TrimSpace(body.CurrentPassword) == "" {
		fields["current_password"] = []string{"The current password field is required."}
	} else if !user.ValidatePassword(body.CurrentPassword) {
		fields["current_password"] = []string{"The provided password is incorrect."}
	}
	if body.Password == "" {
		fields["password"] = []string{"The password field is required."}
	} else if body.Password != body.PasswordConfirmation {
		fields["password"] = []string{"The password field confirmation does not match."}
	} else if err := auth.ValidateNewStaffPassword(e.Request.Context(), body.Password); err != nil {
		if errors.Is(err, auth.ErrCompromisedPassword) {
			fields["password"] = []string{auth.CompromisedPasswordMessage}
		} else {
			fields["password"] = []string{auth.PasswordPolicyMessage}
		}
	}
	if len(fields) > 0 {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  fields,
		})
	}
	err = e.App.RunInTransaction(func(txApp core.App) error {
		live, err := txApp.FindRecordById(auth.CollectionUsers, actor.ActorID)
		if err != nil {
			return err
		}
		live.SetPassword(body.Password)
		if err := txApp.Save(live); err != nil {
			return err
		}
		return auth.RecordStaffPasswordChanged(txApp, live)
	})
	if err != nil {
		return e.InternalServerError("Couldn't update the password.", err)
	}
	fresh, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
	if err != nil {
		return e.InternalServerError("Couldn't reload the account.", err)
	}
	token, err := auth.NewStaffSessionToken(fresh)
	if err != nil {
		return e.InternalServerError("Couldn't refresh the session.", err)
	}
	// PocketBase rotates tokenKey on a password change, so the current session
	// gets a fresh token. Carry the completed OTP step-up onto it, like Laravel's
	// session stamp.
	if err := auth.RecordStaffTwoFactorConfirmed(e.App, fresh, token, twoFactorAt); err != nil {
		return e.InternalServerError("Couldn't confirm the continuing session.", err)
	}
	if err := auth.RotateStaffSessionToken(e.App, bearerToken(e), token); err != nil {
		return e.InternalServerError("Couldn't update the session registry.", err)
	}
	if err := auth.RevokeOtherStaffSessions(e.App, fresh.Id, token, fresh.Id); err != nil {
		return e.InternalServerError("Couldn't update the session registry.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"token": token})
}

func serveTwoFactorStatus(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := policy.AuthorizeStaffOnboarding(e.App, actor); err != nil {
		return access.ToAPIError(e, err)
	}
	confirmedAt, err := auth.TwoFactorConfirmedAt(e.App, bearerToken(e), time.Now().UTC())
	if err != nil {
		return access.ToAPIError(e, err)
	}
	expires := time.Time{}
	if !confirmedAt.IsZero() {
		expires = confirmedAt.Add(auth.TwoFactorConfirmWindow)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"required":     true,
		"confirmed":    !confirmedAt.IsZero(),
		"confirmed_at": formatOptionalTime(confirmedAt),
		"expires_at":   formatOptionalTime(expires),
	})
}

func confirmTwoFactor(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := policy.AuthorizeStaffOnboarding(e.App, actor); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := auth.LimitStaffTwoFactorConfirmation(e, actor.ActorID); err != nil {
		return err
	}
	var body struct {
		OTPID string `json:"otp_id"`
		Code  string `json:"code"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	user, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
	if err != nil {
		return e.UnauthorizedError("Authentication is required.", nil)
	}
	if err := auth.ConfirmStaffTwoFactor(e.App, user, body.OTPID, body.Code, bearerToken(e)); err != nil {
		if errors.Is(err, auth.ErrTwoFactorInvalid) {
			return e.JSON(http.StatusUnprocessableEntity, map[string]any{
				"message": "The given data was invalid.",
				"errors":  map[string][]string{"code": {"The provided two-factor authentication code was invalid."}},
			})
		}
		return access.ToAPIError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

// confirmTwoFactorWithPasskey takes the token of a passkey sign-in the browser
// made moments ago and counts it as this session's two-factor step-up.
func confirmTwoFactorWithPasskey(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := policy.AuthorizeStaffOnboarding(e.App, actor); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := auth.LimitStaffTwoFactorConfirmation(e, actor.ActorID); err != nil {
		return err
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	user, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
	if err != nil {
		return e.UnauthorizedError("Authentication is required.", nil)
	}
	if err := auth.ConfirmStaffTwoFactorWithPasskey(e.App, user, bearerToken(e), body.Token); err != nil {
		if errors.Is(err, auth.ErrTwoFactorInvalid) {
			return e.JSON(http.StatusUnprocessableEntity, map[string]any{
				"message": "The given data was invalid.",
				"errors":  map[string][]string{"passkey": {"The passkey could not confirm this session."}},
			})
		}
		return access.ToAPIError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func personalSettingsError(e *core.RequestEvent, err error) error {
	var validation *companies.ValidationError
	if errors.As(err, &validation) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	}
	return access.ToAPIError(e, err)
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
