// Package admin implements the site-administration console and the platform
// support desk: live site-admin authorization, tenant lifecycle, user
// lifecycle, the cross-tenant security log, site settings, outbound mail
// settings, support tickets, and the operator alerts for failed jobs and the
// security monitor.
//
// Site admin is a separate privilege. It is granted only by the first-user
// provisioning command or by an authenticated site admin in this console. No
// API, MCP, invitation, profile update, backup bundle, or native PocketBase
// collection rule can set it: the users API rules pin site_admin server-side
// and every admin route re-checks the live flag plus a recent password
// confirmation before doing anything.
package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

const (
	CollectionSupportTickets  = "support_tickets"
	CollectionSupportMessages = "support_ticket_messages"

	settingRegistrations = "registrations_enabled"
	settingMaintenance   = "maintenance_mode"
	settingSections      = "disabled_sections"

	// Support notification outbox kinds. Both are durable, deduplicated and
	// re-checked at send time.
	SupportAdminMailKind = "support.admin-notify"
	SupportOwnerMailKind = "support.owner-reply"

	defaultSupportEnabled = true
)

var (
	ErrSupportDisabled = errors.New("support desk is disabled")
	ErrLastSiteAdmin   = errors.New("at least one usable site admin is required")
	ErrLastTwoFactor   = errors.New("at least one site admin must keep two-factor authentication")
	ErrValidation      = errors.New("invalid admin input")
)

type Settings struct {
	// SupportEnabled mirrors Laravel's config('support.enabled'). The admin
	// console always shows existing tickets, but the staff desk closes.
	SupportEnabled *bool
	// Mailer sends durable operator messages through the SMTP transport.
	Mailer Mailer
	// Now is overridable in tests.
	Now                    func() time.Time
	SecurityFailedLogins   int
	SecurityKeyRevocations int
}

// Mailer is implemented by the maintenance service so both operator alerts and
// support notifications use the same SMTP path and outbox delivery receipt.
type Mailer interface {
	SendAlertMail(ctx context.Context, lease *jobs.Lease, alert maintenance.Alert) error
}

type Service struct {
	app    core.App
	policy *access.Access
	opts   Settings
}

func New(app core.App, policy *access.Access, opts Settings) *Service {
	if policy == nil {
		policy = access.New()
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.SupportEnabled == nil {
		enabled := defaultSupportEnabled
		opts.SupportEnabled = &enabled
	}
	return &Service{app: app, policy: policy, opts: opts}
}

func (s *Service) supportEnabled() bool {
	return s.opts.SupportEnabled != nil && *s.opts.SupportEnabled
}

func (s *Service) Hooks() []jobs.Handler {
	if s.opts.Mailer == nil {
		return nil
	}
	return []jobs.Handler{
		{Queue: jobs.Outbox, Kind: SupportAdminMailKind, Run: s.sendSupportMail},
		{Queue: jobs.Outbox, Kind: SupportOwnerMailKind, Run: s.sendSupportMail},
	}
}

// RegisteredAdminRoutes returns the exact admin route table. The access test
// compares it to a literal list so a new route fails until it is covered.
func RegisteredAdminRoutes() []RouteSpec {
	out := make([]RouteSpec, len(adminRoutes))
	copy(out, adminRoutes)
	return out
}

type RouteSpec struct {
	Method string
	Path   string
}

/* -------------------------------------------------------------------------
 * Request authorization
 * ---------------------------------------------------------------------- */

type adminCall struct {
	principal *access.Principal
	user      *core.Record
}

func bearerToken(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	if scheme, rest, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(rest)
	}
	return value
}

func recentAuthError(e *core.RequestEvent) error {
	return e.ForbiddenError("Confirm your identity with your password to continue.", nil)
}

// authorize enforces Laravel's admin route stack: authenticated + verified
// staff, live site_admin, and a recent password confirmation. A non-admin gets the
// same uniform 404 as Laravel's EnsureSiteAdmin, so the portal stays
// undiscoverable. An admin who has not stepped up gets a 403 the SPA turns into
// the password confirmation screen.
func (s *Service) authorize(e *core.RequestEvent) (*adminCall, error) {
	principal, err := s.policy.AuthenticateRequest(s.app, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	adminPrincipal, err := s.policy.AuthorizeSiteAdmin(s.app, principal)
	if err != nil {
		if errors.Is(err, access.ErrPermissionDenied) || errors.Is(err, access.ErrAudienceForbidden) {
			return nil, e.NotFoundError("The requested resource wasn't found.", nil)
		}
		return nil, access.ToAPIError(e, err)
	}
	// Laravel's admin group asks for the password (password.confirm). An emailed
	// code does not stand in for it.
	if _, err := auth.RequirePrivilegedStaff(s.app, bearerToken(e.Request), s.opts.Now()); err != nil {
		switch {
		case errors.Is(err, auth.ErrRecentAuthRequired):
			return nil, recentAuthError(e)
		default:
			return nil, e.UnauthorizedError("Authentication is required.", nil)
		}
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, adminPrincipal.ActorID)
	if err != nil {
		return nil, e.UnauthorizedError("Authentication is required.", nil)
	}
	return &adminCall{principal: adminPrincipal, user: user}, nil
}

/* -------------------------------------------------------------------------
 * Site settings
 * ---------------------------------------------------------------------- */

type siteSetting struct {
	RegistrationsEnabled bool     `json:"registrations_enabled"`
	MaintenanceMode      bool     `json:"maintenance_mode"`
	DisabledSections     []string `json:"disabled_sections"`
}

func (s *Service) readSiteSetting(key string) (*core.Record, error) {
	rec, err := s.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = {:key}", dbx.Params{"key": key})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func (s *Service) siteSettings() (siteSetting, error) {
	out := siteSetting{DisabledSections: []string{}}
	defaults := map[string]bool{
		settingRegistrations: false,
		settingMaintenance:   false,
	}
	for key, fallback := range defaults {
		rec, err := s.readSiteSetting(key)
		if err != nil {
			return out, err
		}
		value := fallback
		if rec != nil {
			value = rec.GetBool("enabled")
		}
		if key == settingRegistrations {
			out.RegistrationsEnabled = value
		} else {
			out.MaintenanceMode = value
		}
	}
	rec, err := s.readSiteSetting(settingSections)
	if err != nil {
		return out, err
	}
	if rec != nil {
		raw := strings.TrimSpace(rec.GetString("value"))
		if raw != "" {
			var values []string
			if err := json.Unmarshal([]byte(raw), &values); err != nil {
				return out, fmt.Errorf("read disabled sections: %w", err)
			}
			for _, value := range values {
				section := auth.Section(strings.TrimSpace(value))
				if section.IsValid() && section != auth.SectionSettings {
					out.DisabledSections = append(out.DisabledSections, string(section))
				}
			}
		}
	}
	return out, nil
}

func (s *Service) saveSiteSettings(in siteSetting) (siteSetting, error) {
	// Settings can never be disabled platform-wide: it would lock every tenant
	// out of its own configuration, exactly as Laravel refuses.
	sections := make([]string, 0, len(in.DisabledSections))
	seen := map[string]bool{}
	for _, raw := range in.DisabledSections {
		section := auth.Section(strings.TrimSpace(raw))
		if !section.IsValid() || section == auth.SectionSettings || seen[string(section)] {
			continue
		}
		seen[string(section)] = true
		sections = append(sections, string(section))
	}
	encoded, err := json.Marshal(sections)
	if err != nil {
		return siteSetting{}, err
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		if err := saveSiteSetting(tx, settingRegistrations, in.RegistrationsEnabled, in.RegistrationsEnabled); err != nil {
			return err
		}
		if err := saveSiteSetting(tx, settingMaintenance, in.MaintenanceMode, in.MaintenanceMode); err != nil {
			return err
		}
		rec, err := tx.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = {:key}", dbx.Params{"key": settingSections})
		if errors.Is(err, sql.ErrNoRows) {
			col, cerr := tx.FindCollectionByNameOrId(auth.CollectionSiteSettings)
			if cerr != nil {
				return cerr
			}
			rec = core.NewRecord(col)
			rec.Set("key", settingSections)
			rec.Set("enabled", true)
		} else if err != nil {
			return err
		}
		rec.Set("value", string(encoded))
		return tx.Save(rec)
	})
	if err != nil {
		return siteSetting{}, err
	}
	return s.siteSettings()
}

func saveSiteSetting(tx core.App, key string, enabled, value bool) error {
	rec, err := tx.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = {:key}", dbx.Params{"key": key})
	if errors.Is(err, sql.ErrNoRows) {
		col, cerr := tx.FindCollectionByNameOrId(auth.CollectionSiteSettings)
		if cerr != nil {
			return cerr
		}
		rec = core.NewRecord(col)
		rec.Set("key", key)
	} else if err != nil {
		return err
	}
	rec.Set("enabled", enabled)
	rec.Set("value", value)
	return tx.Save(rec)
}

/* -------------------------------------------------------------------------
 * Security events (admin audit trail)
 * ---------------------------------------------------------------------- */

func (s *Service) recordAdminEvent(e *core.RequestEvent, event, companyID, userID, email string, metadata map[string]any) error {
	return s.recordAdminEventOn(s.app, e, event, companyID, userID, email, metadata)
}

func (s *Service) recordAdminEventOn(app core.App, e *core.RequestEvent, event, companyID, userID, email string, metadata map[string]any) error {
	if metadata == nil {
		metadata = map[string]any{}
	}
	col, err := app.FindCachedCollectionByNameOrId(auth.CollectionSecurityEvents)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("recorded_at", s.opts.Now().UTC())
	rec.Set("event", event)
	rec.Set("actor_collection", auth.CollectionUsers)
	rec.Set("actor_id", "")
	if e != nil && e.Auth != nil {
		rec.Set("actor_id", e.Auth.Id)
	}
	if companyID != "" {
		rec.Set("company", companyID)
	}
	if userID != "" {
		rec.Set("user", userID)
	}
	rec.Set("attempted_email", truncate(email, 255))
	if e != nil && e.Request != nil {
		rec.Set("ip_address", truncate(e.RealIP(), 64))
		rec.Set("user_agent", truncate(e.Request.UserAgent(), 512))
	}
	rec.Set("metadata", metadata)
	return app.Save(rec)
}

func truncate(value string, maxLen int) string {
	if len(value) <= maxLen {
		return value
	}
	return value[:maxLen]
}

/* -------------------------------------------------------------------------
 * JSON helpers
 * ---------------------------------------------------------------------- */

func decodeStrictJSON(e *core.RequestEvent, target any) error {
	dec := json.NewDecoder(http.MaxBytesReader(e.Response, e.Request.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return e.BadRequestError("Invalid request body.", err)
	}
	return nil
}

func validationError(e *core.RequestEvent, fields map[string][]string) error {
	return e.JSON(http.StatusUnprocessableEntity, map[string]any{
		"message": "The given data was invalid.",
		"errors":  fields,
	})
}

func textField(value string, maxRunes int, required bool) (string, bool) {
	value = strings.TrimSpace(value)
	if required && value == "" {
		return "", false
	}
	if len([]rune(value)) > maxRunes {
		return "", false
	}
	return value, true
}

func hasControl(value string) bool {
	for _, r := range value {
		if r < 32 && r != '\n' && r != '\t' {
			return true
		}
		if r == 127 {
			return true
		}
	}
	return false
}

func headerSafe(value string) bool {
	return !strings.ContainsAny(value, "\r\n") && !hasControl(value)
}

func nowDate(app core.App, t time.Time) types.DateTime {
	out, _ := types.ParseDateTime(t.UTC().Truncate(time.Millisecond))
	return out
}

func (s *Service) routes() []RouteSpec { return adminRoutes }
