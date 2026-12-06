package admin

import (
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/mails"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/auth"
)

const usersPerPage = 25

type adminUser struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Email          string `json:"email"`
	SiteAdmin      bool   `json:"site_admin"`
	Verified       bool   `json:"verified"`
	Active         bool   `json:"active"`
	DisabledAt     string `json:"disabled_at,omitempty"`
	DisabledBy     string `json:"disabled_by,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`
	TwoFactor      bool   `json:"two_factor"`
	Companies      int    `json:"companies"`
	Created        string `json:"created"`
}

type adminUserList struct {
	Users   []adminUser `json:"users"`
	Total   int         `json:"total"`
	Page    int         `json:"page"`
	PerPage int         `json:"per_page"`
}

func (s *Service) handleListUsers(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	q := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	status := strings.TrimSpace(e.Request.URL.Query().Get("status"))
	page, _ := strconv.Atoi(e.Request.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	filter := "id != ''"
	params := dbx.Params{}
	switch status {
	case "active":
		filter += " && disabled_at = ''"
	case "disabled":
		filter += " && disabled_at != ''"
	}
	if q != "" {
		filter += " && (name ~ {:q} || email ~ {:q})"
		params["q"] = q
	}
	records, err := s.app.FindRecordsByFilter(auth.CollectionUsers, filter, "name,email", 0, 0, params)
	if err != nil {
		return e.InternalServerError("Couldn't load users.", err)
	}
	start := min((page-1)*usersPerPage, len(records))
	end := min(start+usersPerPage, len(records))
	out := adminUserList{Users: make([]adminUser, 0, end-start), Total: len(records), Page: page, PerPage: usersPerPage}
	for _, rec := range records[start:end] {
		out.Users = append(out.Users, s.adminUserRow(rec))
	}
	return e.JSON(http.StatusOK, out)
}

func (s *Service) adminUserRow(rec *core.Record) adminUser {
	var companies int
	_ = s.app.DB().NewQuery(`
		SELECT COUNT(*) FROM company_members
		WHERE user = {:user} AND active = 1 AND revoked_at = ''
	`).Bind(dbx.Params{"user": rec.Id}).Row(&companies)
	return adminUser{
		ID:             rec.Id,
		Name:           rec.GetString("name"),
		Email:          rec.Email(),
		SiteAdmin:      rec.GetBool("site_admin"),
		Verified:       rec.Verified(),
		Active:         rec.GetBool("active"),
		DisabledAt:     dateText(rec.GetDateTime("disabled_at")),
		DisabledBy:     rec.GetString("disabled_by"),
		DisabledReason: rec.GetString("disabled_reason"),
		TwoFactor:      true, // native staff MFA is mandatory at every sign-in
		Companies:      companies,
		Created:        dateText(rec.GetDateTime("created")),
	}
}

func dateText(value interface {
	IsZero() bool
	Time() time.Time
}) string {
	if value.IsZero() {
		return ""
	}
	return value.Time().UTC().Format(time.RFC3339)
}

func (s *Service) targetUser(id string) (*core.Record, error) {
	return s.app.FindRecordById(auth.CollectionUsers, strings.TrimSpace(id))
}

func (s *Service) handleUpdateUser(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	var body struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	name, ok := textField(body.Name, 255, true)
	fields := map[string][]string{}
	if !ok || hasControl(name) {
		fields["name"] = []string{"The name field is required and may not contain control characters."}
	}
	email := auth.NormalizeEmail(body.Email)
	if email == "" {
		fields["email"] = []string{"The email field is required."}
	} else if parsed, err := mail.ParseAddress(email); err != nil || !strings.EqualFold(parsed.Address, email) {
		fields["email"] = []string{"The email field must be a valid email address."}
	} else if existing, err := s.app.FindFirstRecordByFilter(auth.CollectionUsers, "email = {:email} && id != {:id}",
		dbx.Params{"email": email, "id": target.Id}); err == nil && existing != nil {
		fields["email"] = []string{"The email has already been taken."}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return e.InternalServerError("Couldn't check the email address.", err)
	}
	if len(fields) != 0 {
		return validationError(e, fields)
	}

	changedEmail := !strings.EqualFold(target.Email(), email)
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		live.Set("name", name)
		live.SetEmail(email)
		if changedEmail {
			if live.GetBool("site_admin") {
				// A new address must be verified again, which would leave nobody
				// able to open the console.
				if err := requireOtherSiteAdmin(tx, live.Id, ErrLastSiteAdmin); err != nil {
					return err
				}
			}
			live.SetVerified(false)
		}
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, auth.EventUserUpdatedByAdmin, "", live.Id, live.Email(), map[string]any{
			"action": "profile_updated",
			"actor":  call.user.Email(),
		})
	})
	if errors.Is(err, ErrLastSiteAdmin) || errors.Is(err, ErrLastTwoFactor) {
		return validationError(e, map[string][]string{"email": {err.Error()}})
	}
	if err != nil {
		return e.InternalServerError("Couldn't update the user.", err)
	}
	updated, err := s.targetUser(target.Id)
	if err != nil {
		return e.InternalServerError("Couldn't reload the user.", err)
	}
	return e.JSON(http.StatusOK, s.adminUserRow(updated))
}

func (s *Service) handleToggleSiteAdmin(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	var body struct {
		SiteAdmin *bool `json:"site_admin"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	if body.SiteAdmin == nil {
		return validationError(e, map[string][]string{"site_admin": {"The site admin field is required."}})
	}
	next := *body.SiteAdmin
	if target.GetBool("site_admin") == next {
		return e.JSON(http.StatusOK, s.adminUserRow(target))
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		if !next && live.GetBool("site_admin") {
			if err := requireOtherSiteAdmin(tx, live.Id, ErrLastSiteAdmin); err != nil {
				return err
			}
		}
		live.Set("site_admin", next)
		if err := tx.Save(live); err != nil {
			return err
		}
		event := "site_admin_granted"
		if !next {
			event = "site_admin_revoked"
		}
		return s.recordAdminEventOn(tx, e, event, "", live.Id, live.Email(), map[string]any{"actor": call.user.Email()})
	})
	if errors.Is(err, ErrLastSiteAdmin) || errors.Is(err, ErrLastTwoFactor) {
		return validationError(e, map[string][]string{"site_admin": {err.Error()}})
	}
	if err != nil {
		return e.InternalServerError("Couldn't change the site admin role.", err)
	}
	updated, err := s.targetUser(target.Id)
	if err != nil {
		return e.InternalServerError("Couldn't reload the user.", err)
	}
	return e.JSON(http.StatusOK, s.adminUserRow(updated))
}

// requireOtherSiteAdmin runs in the transaction that takes a site admin away, so
// two admins cannot remove each other at the same time.
func requireOtherSiteAdmin(tx core.App, userID string, refusal error) error {
	var others int
	if err := tx.DB().NewQuery(`
		SELECT COUNT(*) FROM users
		WHERE site_admin = 1 AND active = 1 AND disabled_at = '' AND verified = 1 AND id != {:id}
	`).Bind(dbx.Params{"id": userID}).Row(&others); err != nil {
		return err
	}
	if others == 0 {
		return refusal
	}
	return nil
}

func (s *Service) handleVerifyEmail(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	if target.Verified() {
		return e.JSON(http.StatusOK, s.adminUserRow(target))
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		live.SetVerified(true)
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, auth.EventUserUpdatedByAdmin, "", live.Id, live.Email(), map[string]any{
			"action": "email_marked_verified",
			"actor":  call.user.Email(),
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't mark the email verified.", err)
	}
	updated, _ := s.targetUser(target.Id)
	return e.JSON(http.StatusOK, s.adminUserRow(updated))
}

func (s *Service) handleResendVerification(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	if target.Verified() {
		return e.JSON(http.StatusOK, map[string]any{"sent": false, "reason": "already_verified"})
	}
	if !s.mailConfigured() {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "Email isn't set up yet, so the verification email cannot be delivered.",
			"code":    "mail_unconfigured",
		})
	}
	if err := mails.SendRecordVerification(s.app, target); err != nil {
		return e.InternalServerError("Couldn't send the verification email.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"sent": true})
}

func (s *Service) handleSendPasswordReset(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	if !s.mailConfigured() {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "Email isn't set up yet, so the password reset cannot be delivered.",
			"code":    "mail_unconfigured",
		})
	}
	if err := mails.SendRecordPasswordReset(s.app, target); err != nil {
		return e.InternalServerError("Couldn't send the password reset email.", err)
	}
	if err := s.recordAdminEvent(e, auth.EventUserUpdatedByAdmin, "", target.Id, target.Email(), map[string]any{
		"action": "password_reset_sent",
		"actor":  call.user.Email(),
	}); err != nil {
		return e.InternalServerError("Couldn't record the password reset.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"sent": true})
}

func (s *Service) handleResetTwoFactor(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		if live.GetBool("site_admin") {
			if err := requireOtherSiteAdmin(tx, live.Id, ErrLastTwoFactor); err != nil {
				return err
			}
		}
		if err := tx.DeleteAllMFAsByRecord(live); err != nil {
			return err
		}
		if err := tx.DeleteAllOTPsByRecord(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, auth.EventUserUpdatedByAdmin, "", live.Id, live.Email(), map[string]any{
			"action": "two_factor_reset",
			"actor":  call.user.Email(),
		})
	})
	if errors.Is(err, ErrLastSiteAdmin) || errors.Is(err, ErrLastTwoFactor) {
		return validationError(e, map[string][]string{"two_factor": {err.Error()}})
	}
	if err != nil {
		return e.InternalServerError("Couldn't reset two-factor authentication.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"reset": true})
}

func (s *Service) handleDisableUser(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if e.Request.ContentLength != 0 {
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
	}
	reason, ok := textField(body.Reason, 500, false)
	if !ok || hasControl(reason) {
		return validationError(e, map[string][]string{"reason": {"The reason must not contain control characters."}})
	}
	if target.Id == call.user.Id {
		return validationError(e, map[string][]string{"user": {"You cannot disable your own account."}})
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		if live.GetBool("site_admin") {
			if err := requireOtherSiteAdmin(tx, live.Id, ErrLastSiteAdmin); err != nil {
				return err
			}
		}
		live.Set("active", false)
		live.Set("disabled_at", s.opts.Now().UTC())
		live.Set("disabled_by", call.user.Email())
		live.Set("disabled_reason", reason)
		live.RefreshTokenKey()
		if err := tx.Save(live); err != nil {
			return err
		}
		if err := tx.DeleteAllMFAsByRecord(live); err != nil {
			return err
		}
		if err := tx.DeleteAllOTPsByRecord(live); err != nil {
			return err
		}
		if err := revokeUserCredentials(tx, live.Id, s.opts.Now()); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, auth.EventUserDisabled, "", live.Id, live.Email(), map[string]any{
			"actor":  call.user.Email(),
			"reason": reason,
		})
	})
	if errors.Is(err, ErrLastSiteAdmin) || errors.Is(err, ErrLastTwoFactor) {
		return validationError(e, map[string][]string{"user": {err.Error()}})
	}
	if err != nil {
		return e.InternalServerError("Couldn't disable the account.", err)
	}
	updated, _ := s.targetUser(target.Id)
	return e.JSON(http.StatusOK, s.adminUserRow(updated))
}

func (s *Service) handleEnableUser(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	target, err := s.targetUser(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested user wasn't found.", nil)
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionUsers, target.Id)
		if err != nil {
			return err
		}
		live.Set("active", true)
		live.Set("disabled_at", "")
		live.Set("disabled_by", "")
		live.Set("disabled_reason", "")
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, auth.EventUserEnabled, "", live.Id, live.Email(), map[string]any{
			"actor": call.user.Email(),
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't enable the account.", err)
	}
	updated, _ := s.targetUser(target.Id)
	return e.JSON(http.StatusOK, s.adminUserRow(updated))
}

// revokeUserCredentials mirrors Laravel's AccessRevoker::revokeForAccountDisabled:
// rotate the auth secret (caller does), revoke every API key the user minted in
// any company, inactivate their OAuth/MCP grants, and pause their scheduled
// report emails. Re-enabling never restores these.
func revokeUserCredentials(tx core.App, userID string, now time.Time) error {
	if _, err := tx.DB().NewQuery(`
		UPDATE company_api_keys SET revoked_at = {:now}
		WHERE created_by = {:user} AND revoked_at = ''
	`).Bind(dbx.Params{"now": now.UTC().Format(types.DefaultDateLayout), "user": userID}).Execute(); err != nil {
		return err
	}
	for _, collection := range []string{"ll_oauth_access_tokens", "ll_oauth_refresh_tokens"} {
		if _, err := tx.DB().NewQuery("UPDATE " + collection + " SET inactive = 1 WHERE user_id = {:user} AND inactive = 0").
			Bind(dbx.Params{"user": userID}).Execute(); err != nil {
			return err
		}
	}
	_, err := tx.DB().NewQuery(`
		UPDATE report_email_schedules
		SET is_active = 0, paused_reason = 'The schedule''s owner''s account is disabled.'
		WHERE user = {:user} AND is_active = 1
	`).Bind(dbx.Params{"user": userID}).Execute()
	return err
}
