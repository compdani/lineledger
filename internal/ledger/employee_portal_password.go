package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// ErrPortalPasswordCredentials is the single refusal for every failed password
// sign-in: unknown address, no password set, wrong password, inactive employee
// or company, and another company's employee all look identical.
var ErrPortalPasswordCredentials = errors.New("portal password credentials do not match")

// PortalPasswordThrottledError refuses a password attempt while the fifteen
// minute budget is exhausted.
type PortalPasswordThrottledError struct {
	RetryAfter time.Duration
}

func (e *PortalPasswordThrottledError) Error() string {
	return "too many employee portal password attempts"
}

// PortalPasswordValidationError carries Laravel-style field errors for the
// signed-in password change form.
type PortalPasswordValidationError struct {
	Fields map[string][]string
}

func (e *PortalPasswordValidationError) Error() string {
	return "employee portal password validation failed"
}

// EmployeePortalPasswordInput is the change form. The current password is only
// required after a password exists; password_confirmation must match.
type EmployeePortalPasswordInput struct {
	CurrentPassword      string `json:"current_password"`
	Password             string `json:"password"`
	PasswordConfirmation string `json:"password_confirmation"`
}

// EmployeePortalPasswordResult is a successful change: whether the enrollment
// now has a password plus a fresh session for this company.
type EmployeePortalPasswordResult struct {
	Token       string `json:"token"`
	HasPassword bool   `json:"has_password"`
}

// EmployeePortalPasswordSignIn verifies an email and password against the
// active employee enrollment of one company and returns a session bound to that
// company. Every credential refusal records the same failure and hashes at the
// same cost.
func (s *Service) EmployeePortalPasswordSignIn(ctx context.Context, companySlug, email, password, ip, userAgent string) (string, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return "", access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	email = auth.NormalizeEmail(email)
	companyKey := strings.ToLower(strings.TrimSpace(companySlug))
	allowed, retry := auth.TakePortalPasswordSignInAttempt(
		fmt.Sprintf("%p", s.app), "slug:"+companyKey, email, ip, time.Now().UTC())
	if !allowed {
		return "", &PortalPasswordThrottledError{RetryAfter: retry}
	}

	// The password is compared before the write transaction: bcrypt is slow by
	// design, and anyone can reach this route.
	company, contact, link, account, err := employeePortalPasswordIdentity(s.app, companySlug, email)
	if err != nil {
		return "", err
	}
	hash := ""
	if link != nil {
		hash = link.GetString(auth.PortalPasswordHashField)
	}
	matched := auth.CheckPortalPassword(hash, password)
	refuse := func() (string, error) {
		companyID, accountID := "", ""
		if company != nil {
			companyID = company.Id
		}
		if account != nil {
			accountID = account.Id
		}
		if err := auth.RecordEmployeePortalPasswordLogin(
			s.app, companyID, accountID, email, false, "invalid_credentials", ip, userAgent); err != nil {
			return "", err
		}
		return "", ErrPortalPasswordCredentials
	}
	if contact == nil || !matched {
		return refuse()
	}

	var token string
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		// Access or the password may have changed since it was compared.
		_, _, liveLink, liveAccount, err := employeePortalPasswordIdentity(txApp, companySlug, email)
		if err != nil {
			return err
		}
		if liveLink == nil || liveLink.Id != link.Id || liveLink.GetString(auth.PortalPasswordHashField) != hash {
			return ErrPortalPasswordCredentials
		}
		token, err = auth.NewPortalPasswordSessionToken(txApp, liveAccount, company.Id, time.Now().UTC())
		if err != nil {
			return err
		}
		return auth.RecordEmployeePortalPasswordLogin(
			txApp, company.Id, liveAccount.Id, email, true, "", ip, userAgent)
	})
	if errors.Is(txErr, ErrPortalPasswordCredentials) {
		return refuse()
	}
	if txErr != nil {
		return "", txErr
	}

	auth.ClearPortalPasswordSignInAttempts(
		fmt.Sprintf("%p", s.app), "slug:"+companyKey, email, ip)
	return token, nil
}

func employeePortalPasswordIdentity(app core.App, companySlug, email string) (company, contact, link, account *core.Record, err error) {
	if company, err = findPortalCompanyBySlug(app, companySlug); err != nil || company == nil {
		return company, nil, nil, nil, err
	}
	contact, link, account, err = employeePortalPasswordAccount(app, company, email)
	return company, contact, link, account, err
}

// findPortalCompanyBySlug returns an active company or nil. An absent or
// inactive company is an indistinguishable credential refusal.
func findPortalCompanyBySlug(txApp core.App, slug string) (*core.Record, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, nil
	}
	company, err := txApp.FindFirstRecordByFilter(
		auth.CollectionCompanies,
		"slug = {:slug}",
		dbx.Params{"slug": slug},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if company == nil || !auth.IsCompanyActive(company) {
		return nil, nil
	}
	return company, nil
}

// employeePortalPasswordAccount resolves the live contact, its active employee
// portal link for this company, and the portal account. It applies the same
// contact, payroll-profile and mailbox checks employeePortalIdentity makes.
func employeePortalPasswordAccount(txApp core.App, company *core.Record, normalizedEmail string) (*core.Record, *core.Record, *core.Record, error) {
	if company == nil || normalizedEmail == "" {
		return nil, nil, nil, nil
	}

	contacts, err := txApp.FindRecordsByFilter(
		access.CollectionContacts,
		"company = {:company} && is_employee = true && is_active = true && deleted_at = ''",
		"public_id", 0, 0,
		dbx.Params{"company": company.Id},
	)
	if err != nil {
		return nil, nil, nil, err
	}

	for _, contact := range contacts {
		if auth.NormalizeEmail(contact.GetString("email")) != normalizedEmail {
			continue
		}
		profile, err := txApp.FindFirstRecordByFilter(
			access.CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": company.Id, "contact": contact.Id},
		)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if profile == nil || !profile.GetBool("is_active") {
			continue
		}

		publicRef := strconv.FormatInt(int64(contact.GetFloat("public_id")), 10)
		links, err := txApp.FindRecordsByFilter(
			auth.CollectionPortalContactLinks,
			"audience = {:audience} && company = {:company} && status = {:status} && (contact_ref = {:publicRef} || contact_ref = {:recordRef})",
			"", 0, 0,
			dbx.Params{
				"audience":  string(auth.AudienceEmployee),
				"company":   company.Id,
				"status":    auth.PortalLinkActive,
				"publicRef": publicRef,
				"recordRef": contact.Id,
			},
		)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, link := range links {
			accountID := strings.TrimSpace(link.GetString("account_id"))
			if accountID == "" {
				continue
			}
			account, err := txApp.FindRecordById(auth.CollectionEmployeePortal, accountID)
			if err != nil || account == nil {
				continue
			}
			if link.GetString(auth.AudienceEmployee.LinkAccountField()) != account.Id {
				continue
			}
			if !account.Verified() || !account.GetBool("active") || !account.GetBool("has_active_link") {
				continue
			}
			if auth.NormalizeEmail(account.Email()) != normalizedEmail {
				continue
			}
			eligible, err := auth.IsPortalAccountEligible(txApp, auth.AudienceEmployee, account)
			if err != nil {
				return nil, nil, nil, err
			}
			if !eligible {
				continue
			}
			return contact, link, account, nil
		}
	}

	return nil, nil, nil, nil
}

// SetOwnPortalPassword sets a first password without a current one, and
// requires the current password for every later change. A successful change
// signs out the account's other sessions and returns a fresh company-bound
// password session. Wrong input changes nothing.
func (s *Service) SetOwnPortalPassword(ctx context.Context, actor *access.Principal, companyID string, input EmployeePortalPasswordInput, ip, userAgent string) (EmployeePortalPasswordResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return EmployeePortalPasswordResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EmployeePortalPasswordResult{}, err
		}
	}

	var (
		result       EmployeePortalPasswordResult
		limiterEmail string
	)
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		link := tenant.PortalLink
		if link == nil {
			return access.ErrAccessDenied
		}
		account, err := txApp.FindRecordById(auth.CollectionEmployeePortal, actor.ActorID)
		if err != nil {
			return access.ErrAccessDenied
		}

		// The live mailbox is authoritative; never trust a cached display value.
		email := auth.NormalizeEmail(contact.GetString("email"))
		if email == "" {
			return access.ErrAccessDenied
		}
		limiterEmail = email

		allowed, retry := auth.TakePortalPasswordChangeAttempt(
			fmt.Sprintf("%p", s.app), companyID, email, ip, time.Now().UTC())
		if !allowed {
			return &PortalPasswordThrottledError{RetryAfter: retry}
		}

		storedHash := link.GetString(auth.PortalPasswordHashField)
		firstTime := strings.TrimSpace(storedHash) == ""
		fields := map[string][]string{}

		if !firstTime {
			switch {
			case strings.TrimSpace(input.CurrentPassword) == "":
				fields["current_password"] = []string{"The current password field is required."}
			case !auth.CheckPortalPassword(storedHash, input.CurrentPassword):
				fields["current_password"] = []string{"The provided password does not match your current password."}
			}
		}

		switch {
		case input.Password == "":
			fields["password"] = []string{"The password field is required."}
		case input.Password != input.PasswordConfirmation:
			fields["password"] = []string{"The password field confirmation does not match."}
		case len([]byte(input.Password)) > auth.PortalPasswordMaxBytes:
			fields["password"] = []string{"The password field must be at most 72 bytes."}
		default:
			if err := auth.ValidateStaffPassword(input.Password); err != nil {
				fields["password"] = []string{auth.PasswordPolicyMessage}
			}
		}

		if len(fields) > 0 {
			return &PortalPasswordValidationError{Fields: fields}
		}

		hashed, err := auth.HashPortalPassword(input.Password)
		if err != nil {
			return &PortalPasswordValidationError{Fields: map[string][]string{
				"password": {"The password field must be at most 72 bytes."},
			}}
		}
		link.Set(auth.PortalPasswordHashField, hashed)
		if err := txApp.Save(link); err != nil {
			return err
		}

		// Stricter than Laravel: changing the password ends every other portal
		// session for this account by rotating the token key.
		rotated, err := auth.RotateAuthRecordTokensTx(
			txApp, auth.CollectionEmployeePortal, account.Id, "portal_password_changed")
		if err != nil {
			return err
		}
		if err := auth.DeletePortalPasswordSessionsForAccount(txApp, account.Id); err != nil {
			return err
		}

		if err := auth.RecordEmployeePortalPasswordChanged(
			txApp, tenant.Company.Id, account.Id, email, employeePortalContactRef(contact),
			firstTime, ip, userAgent); err != nil {
			return err
		}

		result.Token, err = auth.NewPortalPasswordSessionToken(
			txApp, rotated, tenant.Company.Id, time.Now().UTC())
		if err != nil {
			return err
		}
		result.HasPassword = true
		return nil
	})
	if txErr != nil {
		return EmployeePortalPasswordResult{}, txErr
	}

	auth.ClearPortalPasswordChangeAttempts(
		fmt.Sprintf("%p", s.app), companyID, limiterEmail, ip)
	return result, nil
}

func employeePortalContactRef(contact *core.Record) string {
	if contact == nil {
		return ""
	}
	return strconv.FormatInt(int64(contact.GetFloat("public_id")), 10)
}
