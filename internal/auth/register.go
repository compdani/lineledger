package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/project"
)

// Options configures optional signup boundary checks for RegisterWithOptions.
type Options struct {
	// Turnstile, when active, verifies the "turnstileToken" or
	// "cf-turnstile-response" field on signup, login and password-reset
	// requests. A nil policy is inert.
	Turnstile *TurnstilePolicy

	// RequireLegalAcceptance rejects public staff signups unless the request
	// body includes "terms": true.
	RequireLegalAcceptance bool

	// LegalTermsVersion and LegalPrivacyVersion are recorded in
	// legal_acceptances on public staff signup when "terms" is accepted.
	LegalTermsVersion   string
	LegalPrivacyVersion string
}

// Register binds all LineLedger native PocketBase authentication hooks and
// scheduled reservation cleanup to app with default options.
func Register(app core.App) {
	RegisterWithOptions(app, Options{
		RequireLegalAcceptance: true,
		LegalTermsVersion:      project.TermsVersion,
		LegalPrivacyVersion:    project.PrivacyVersion,
	})
}

// RegisterWithOptions binds all LineLedger native PocketBase authentication
// hooks and scheduled reservation cleanup to app.
//
// Superuser authentication (_superusers) is kept separate and unaffected.
func RegisterWithOptions(app core.App, opts Options) {
	SetPasswordScreener(PasswordScreenerFromEnv())
	registerEmailNormalizationHooks(app)
	registerPasswordAuthHooks(app, opts)
	registerOTPRequestHooks(app)
	registerOTPAuthHooks(app)
	registerAuthRefreshHooks(app)
	registerStaffSessionHooks(app)
	registerPasskeyHooks(app)
	registerSignupHooks(app, opts)
	registerAccountLifecycleHooks(app)
	registerDeactivationHook(app)
	registerCollectionLifetimeRotationHook(app)
	registerNewDeviceSecurityEvent(app)
	registerReservationCleanupCron(app)
	if opts.Turnstile.Active() {
		app.OnServe().BindFunc(func(e *core.ServeEvent) error {
			e.Router.BindFunc(opts.Turnstile.FormMiddleware)
			return e.Next()
		})
	}
}

// PocketBase emits this hook only when a staff sign-in would send a
// new-device notification. Record it before attempting delivery.
func registerNewDeviceSecurityEvent(app core.App) {
	app.OnMailerRecordAuthAlertSend(CollectionUsers).BindFunc(func(e *core.MailerRecordEvent) error {
		info, _ := e.Meta["info"].(string)
		_, origin, _ := strings.Cut(html.UnescapeString(info), " - ")
		ip, agent, _ := strings.Cut(origin, " ")
		metadata := map[string]any{}
		if _, err := netip.ParseAddr(ip); err == nil {
			metadata["ip"] = ip
		} else {
			ip = ""
		}
		recordSecurityEvent(e.App, nil, securityEventInput{
			Event: EventLoginFromNewDevice, ActorCollection: CollectionUsers,
			ActorID: e.Record.Id, UserID: e.Record.Id, CompanyID: e.Record.GetString("current_company"),
			IPAddress: ip, UserAgent: strings.ToValidUTF8(agent, "\uFFFD"), Metadata: metadata,
		})
		return e.Next()
	})
}

func registerEmailNormalizationHooks(app core.App) {
	app.OnRecordValidate(
		CollectionUsers,
		CollectionCustomerPortal,
		CollectionEmployeePortal,
	).BindFunc(func(e *core.RecordEvent) error {
		if email := e.Record.Email(); email != "" {
			if normalized := NormalizeEmail(email); normalized != email {
				e.Record.SetEmail(normalized)
			}
		}
		return e.Next()
	})
}

func registerPasswordAuthHooks(app core.App, opts Options) {
	// Staff password authentication is strictly the first MFA factor.
	// Superusers are intentionally excluded.
	app.OnRecordAuthWithPasswordRequest(CollectionUsers).BindFunc(func(e *core.RecordAuthWithPasswordRequestEvent) error {
		// The OAuth2 server's hosted page has no challenge widget; it is held to
		// the same durable per-address limits instead (limitHostedStaffSignIn).
		if err := checkLoginTurnstile(opts.Turnstile, e.RequestEvent); err != nil {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventLoginFailed,
				ActorCollection: CollectionUsers,
				ActorID:         recordID(e.Record),
				UserID:          recordID(e.Record),
				AttemptedEmail:  NormalizeEmail(e.Identity),
				Metadata:        map[string]any{"reason": "turnstile_failed"},
			})
			return e.BadRequestError("Verification challenge failed.", err)
		}
		mfaID, mismatch := extractMFAID(e.RequestEvent)
		if mismatch || mfaID != "" {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventLoginFailed,
				ActorCollection: CollectionUsers,
				ActorID:         recordID(e.Record),
				UserID:          recordID(e.Record),
				AttemptedEmail:  NormalizeEmail(e.Identity),
				Metadata:        map[string]any{"reason": "password_must_be_first_factor"},
			})
			return e.BadRequestError("Password authentication must start a fresh sign-in.", nil)
		}

		var err error
		if IsStaffActiveNotDisabled(e.Record) && !e.Record.Verified() {
			if e.Record.ValidatePassword(e.Password) {
				return staffVerificationRequired(e)
			}
			err = e.BadRequestError("Failed to authenticate.", nil)
		} else {
			err = e.Next()
		}
		if errors.Is(err, apis.ErrMFA) {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventTwoFactorChallenged,
				ActorCollection: CollectionUsers,
				ActorID:         recordID(e.Record),
				UserID:          recordID(e.Record),
				AttemptedEmail:  NormalizeEmail(e.Identity),
			})
			return err
		}

		if err != nil {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventLoginFailed,
				ActorCollection: CollectionUsers,
				ActorID:         recordID(e.Record),
				UserID:          recordID(e.Record),
				AttemptedEmail:  NormalizeEmail(e.Identity),
			})
		}

		return err
	})
}

// isHostedSignIn reports a sign-in made on the OAuth2 server's hosted page.
func isHostedSignIn(e *core.RequestEvent) bool {
	return e != nil && e.Request != nil && strings.HasSuffix(e.Request.URL.Path, "/oauth2-server/authorize")
}

func checkLoginTurnstile(turnstile *TurnstilePolicy, e *core.RequestEvent) error {
	if isHostedSignIn(e) {
		return nil
	}
	return turnstile.Check(e.Request.Context(), TurnstileLogin, e)
}

func registerOTPRequestHooks(app core.App) {
	app.OnRecordRequestOTPRequest(
		CollectionUsers,
		CollectionCustomerPortal,
		CollectionEmployeePortal,
	).BindFunc(func(e *core.RecordCreateOTPRequestEvent) error {
		if e.Collection.Name != CollectionUsers {
			// Laravel throttles portal link requests to five per email and client
			// address per fifteen minutes. The submitted address is counted whether
			// or not an account has it: a limit that only known addresses reach
			// would tell a caller which addresses exist.
			var form struct {
				Email string `json:"email" form:"email"`
			}
			if err := e.BindBody(&form); err != nil {
				return e.BadRequestError("Invalid sign-in request.", err)
			}
			allowed, retry := portalOTPRequests.allow(
				portalOTPRateKey(fmt.Sprintf("%p|%s", app, e.Collection.Name), form.Email, e.RealIP()), time.Now())
			if !allowed {
				e.Response.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
				return e.TooManyRequestsError("Too many sign-in attempts. Try again later.", nil)
			}
		}
		if e.Record == nil {
			return e.Next()
		}

		switch e.Collection.Name {
		case CollectionUsers:
			if !IsStaffEligible(e.Record) {
				// Return PocketBase's identical dummy 200 response with zero mail sent.
				e.Record = nil
			}
		case CollectionCustomerPortal, CollectionEmployeePortal:
			audience, _ := PortalAudienceForCollection(e.Collection.Name)
			eligible, err := IsPortalAccountEligible(e.App, audience, e.Record)
			if err != nil {
				return e.InternalServerError("Failed to evaluate portal eligibility.", err)
			}
			if !eligible {
				// Unknown and ineligible portal emails return the same dummy response
				// and never send mail or auto-create identities (plan item 12).
				e.Record = nil
			}
		}

		return e.Next()
	})
}

func registerOTPAuthHooks(app core.App) {
	app.OnRecordAuthWithOTPRequest(
		CollectionUsers,
		CollectionCustomerPortal,
		CollectionEmployeePortal,
	).BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
		switch e.Collection.Name {
		case CollectionUsers:
			return handleStaffOTPAuth(e)
		case CollectionCustomerPortal, CollectionEmployeePortal:
			return handlePortalOTPAuth(e)
		default:
			return e.Next()
		}
	})
}

func handleStaffOTPAuth(e *core.RecordAuthWithOTPRequestEvent) error {
	mfaID, mismatch := extractMFAID(e.RequestEvent)
	if mismatch || mfaID == "" {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventTwoFactorFailed,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
			Metadata:        map[string]any{"reason": "missing_or_mismatched_mfa_id"},
		})
		return e.BadRequestError("A password-first MFA challenge is required.", nil)
	}

	var (
		liveUser *core.Record
		denyErr  error
	)

	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		user, err := txApp.FindRecordById(CollectionUsers, e.Record.Id)
		if err != nil {
			denyErr = e.BadRequestError("Invalid or expired OTP.", err)
			return denyErr
		}
		if !IsStaffEligible(user) {
			denyErr = e.ForbiddenError("The account is not eligible to authenticate.", nil)
			return denyErr
		}

		otp, err := txApp.FindOTPById(e.OTP.Id)
		if err != nil ||
			otp.CollectionRef() != e.Collection.Id ||
			otp.RecordRef() != user.Id ||
			otp.HasExpired(e.Collection.OTP.DurationTime()) {
			denyErr = e.BadRequestError("Invalid or expired OTP.", err)
			return denyErr
		}

		mfa, err := txApp.FindMFAById(mfaID)
		if err != nil ||
			mfa.CollectionRef() != e.Collection.Id ||
			mfa.RecordRef() != user.Id ||
			mfa.Method() != core.MFAMethodPassword ||
			mfa.HasExpired(e.Collection.MFA.DurationTime()) {
			denyErr = e.BadRequestError("Invalid or expired MFA challenge.", err)
			return denyErr
		}

		expiresAt := challengeReservationExpiry(
			otp.Created().Time().Add(e.Collection.OTP.DurationTime()),
			mfa.Created().Time().Add(e.Collection.MFA.DurationTime()),
		)

		if err := reserveChallengeTx(txApp, CollectionUsers, user.Id, otp.Id, mfa.Id, expiresAt); err != nil {
			denyErr = e.BadRequestError("Invalid or expired OTP or MFA challenge.", err)
			return denyErr
		}

		liveUser = user
		return nil
	})
	if txErr != nil {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventTwoFactorFailed,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
			Metadata:        map[string]any{"otp_id": e.OTP.Id, "mfa_id": mfaID},
		})
		if denyErr != nil {
			return denyErr
		}
		return e.BadRequestError("Invalid or expired OTP or MFA challenge.", txErr)
	}

	// Use the freshly loaded eligible staff record for native token issuance.
	// Because the reservation transaction already committed, any downstream
	// failure forces the caller to restart with a fresh challenge.
	e.Record = liveUser

	err := e.Next()
	if err != nil {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventTwoFactorFailed,
			ActorCollection: CollectionUsers,
			ActorID:         liveUser.Id,
			UserID:          liveUser.Id,
			AttemptedEmail:  liveUser.Email(),
			Metadata:        map[string]any{"reason": "native_completion_failed"},
		})
		return err
	}

	recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
		Event:           EventTwoFactorPassed,
		ActorCollection: CollectionUsers,
		ActorID:         liveUser.Id,
		UserID:          liveUser.Id,
		AttemptedEmail:  liveUser.Email(),
	})
	recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
		Event:           EventLoginSucceeded,
		ActorCollection: CollectionUsers,
		ActorID:         liveUser.Id,
		UserID:          liveUser.Id,
		AttemptedEmail:  liveUser.Email(),
	})

	return nil
}

func handlePortalOTPAuth(e *core.RecordAuthWithOTPRequestEvent) error {
	audience, ok := PortalAudienceForCollection(e.Collection.Name)
	if !ok {
		return e.ForbiddenError("Unsupported portal collection.", nil)
	}

	var (
		liveAccount *core.Record
		denyErr     error
	)

	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		account, err := txApp.FindRecordById(e.Collection.Id, e.Record.Id)
		if err != nil {
			denyErr = e.BadRequestError("Invalid or expired OTP.", err)
			return denyErr
		}

		eligible, err := IsPortalAccountEligible(txApp, audience, account)
		if err != nil {
			denyErr = e.InternalServerError("Failed to evaluate portal eligibility.", err)
			return denyErr
		}
		if !eligible {
			denyErr = e.ForbiddenError("Portal account is not eligible to authenticate.", nil)
			return denyErr
		}

		otp, err := txApp.FindOTPById(e.OTP.Id)
		if err != nil ||
			otp.CollectionRef() != e.Collection.Id ||
			otp.RecordRef() != account.Id ||
			otp.HasExpired(e.Collection.OTP.DurationTime()) {
			denyErr = e.BadRequestError("Invalid or expired OTP.", err)
			return denyErr
		}

		expiresAt := challengeReservationExpiry(
			otp.Created().Time().Add(e.Collection.OTP.DurationTime()),
			time.Time{},
		)

		if err := reserveChallengeTx(txApp, e.Collection.Name, account.Id, otp.Id, "", expiresAt); err != nil {
			denyErr = e.BadRequestError("Invalid or expired OTP.", err)
			return denyErr
		}

		liveAccount = account
		return nil
	})
	if txErr != nil {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventPortalLoginDenied,
			ActorCollection: e.Collection.Name,
			ActorID:         e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
			Metadata:        map[string]any{"audience": string(audience), "otp_id": e.OTP.Id},
		})
		if denyErr != nil {
			return denyErr
		}
		return e.BadRequestError("Invalid or expired OTP.", txErr)
	}

	e.Record = liveAccount

	// PocketBase verifies the mailbox and deletes the OTP during completion.
	// Use one writer transaction for those writes and its follow-up AuthRule
	// read. The earlier reservation survives if native completion fails.
	app := e.App
	err := app.RunInTransaction(func(txApp core.App) error {
		e.App = txApp
		defer func() { e.App = app }()
		account, err := txApp.FindRecordById(e.Collection.Id, liveAccount.Id)
		if err != nil {
			return err
		}
		eligible, err := IsPortalAccountEligible(txApp, audience, account)
		if err != nil {
			return err
		}
		if !eligible || account.Email() != e.OTP.SentTo() {
			return e.ForbiddenError("Portal account is not eligible to authenticate.", nil)
		}
		e.Record = account
		return e.Next()
	})
	if err != nil {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventPortalLoginDenied,
			ActorCollection: e.Collection.Name,
			ActorID:         liveAccount.Id,
			AttemptedEmail:  liveAccount.Email(),
			Metadata:        map[string]any{"audience": string(audience), "reason": "native_completion_failed"},
		})
		return err
	}

	recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
		Event:           EventPortalLoginSucceeded,
		ActorCollection: e.Collection.Name,
		ActorID:         liveAccount.Id,
		AttemptedEmail:  liveAccount.Email(),
		Metadata:        map[string]any{"audience": string(audience)},
	})

	return nil
}

func registerAuthRefreshHooks(app core.App) {
	// Disable app-user token refresh so token lifetimes stay bounded (8h staff, 1h portal).
	// Superusers remain separate and keep native auth-refresh.
	app.OnRecordAuthRefreshRequest().BindFunc(func(e *core.RecordAuthRefreshRequestEvent) error {
		if e.Record != nil && e.Record.IsSuperuser() {
			return e.Next()
		}

		actorCollection := ""
		actorID := ""
		userID := ""
		email := ""
		if e.Record != nil {
			actorCollection = e.Record.Collection().Name
			actorID = e.Record.Id
			email = e.Record.Email()
			if actorCollection == CollectionUsers {
				userID = e.Record.Id
			}
		}

		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventAuthRefreshBlocked,
			ActorCollection: actorCollection,
			ActorID:         actorID,
			UserID:          userID,
			AttemptedEmail:  email,
		})

		return e.ForbiddenError("App-user token refresh is disabled.", nil)
	})
}

var forbiddenSignupBodyFields = []string{
	"site_admin",
	"active",
	"verified",
	"disabled_at",
	"disabled_reason",
	"tokenKey",
	"emailVisibility",
	"avatar",
}

func registerSignupHooks(app core.App, opts Options) {
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.BindFunc(func(req *core.RequestEvent) error {
			return staffAuthLimits(req, opts.Turnstile)
		})
		return e.Next()
	})

	app.OnRecordCreateRequest(CollectionUsers).BindFunc(func(e *core.RecordRequestEvent) error {
		if e.HasSuperuserAuth() {
			if err := validateStaffPasswordValue(e.RequestEvent, e.Record.GetString(core.FieldNamePassword)); err != nil {
				return err
			}
			e.Record.SetEmail(NormalizeEmail(e.Record.Email()))
			return e.Next()
		}

		enabled, err := RegistrationsEnabled(e.App)
		if err != nil {
			return e.InternalServerError("Failed to read registration setting.", err)
		}
		if !enabled {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventSignupBlocked,
				ActorCollection: CollectionUsers,
				AttemptedEmail:  NormalizeEmail(e.Record.Email()),
				Metadata:        map[string]any{"reason": "registrations_closed"},
			})
			return e.ForbiddenError("Registration is currently closed.", nil)
		}

		info, err := e.RequestInfo()
		if err != nil {
			return e.BadRequestError("Failed to read signup payload.", err)
		}

		for _, forbidden := range forbiddenSignupBodyFields {
			if _, exists := info.Body[forbidden]; exists {
				return e.BadRequestError("Field "+forbidden+" is server-controlled.", nil)
			}
		}

		if err := opts.Turnstile.Check(e.Request.Context(), TurnstileRegister, e.RequestEvent); err != nil {
			recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
				Event:           EventSignupBlocked,
				ActorCollection: CollectionUsers,
				AttemptedEmail:  NormalizeEmail(e.Record.Email()),
				Metadata:        map[string]any{"reason": "turnstile_failed"},
			})
			return e.BadRequestError("Verification challenge failed.", err)
		}

		termsAccepted := isTruthyBool(info.Body["terms"])
		if opts.RequireLegalAcceptance && !termsAccepted {
			return e.BadRequestError("You must accept the Terms of Service and Privacy Policy.", nil)
		}
		if opts.RequireLegalAcceptance && (strings.TrimSpace(opts.LegalTermsVersion) == "" || strings.TrimSpace(opts.LegalPrivacyVersion) == "") {
			return e.InternalServerError("Registration policy is unavailable.", nil)
		}
		if err := validateStaffPassword(e.RequestEvent); err != nil {
			return err
		}

		// Normalize email and enforce server-controlled initial fields.
		e.Record.SetEmail(NormalizeEmail(e.Record.Email()))
		e.Record.Set("active", true)
		e.Record.Set("site_admin", false)
		e.Record.SetVerified(false)
		e.Record.Set("disabled_at", "")
		e.Record.Set("disabled_reason", "")

		app := e.App
		err = app.RunInTransaction(func(txApp core.App) error {
			e.App = txApp
			defer func() { e.App = app }()
			if err := e.Next(); err != nil {
				return err
			}
			if termsAccepted {
				if err := recordSignupLegalAcceptances(txApp, e.RequestEvent, e.Record.Id, opts); err != nil {
					return e.InternalServerError("Failed to record legal acceptance.", err)
				}
			}
			return saveSecurityEvent(txApp, e.RequestEvent, securityEventInput{
				Event: EventSignupCompleted, ActorCollection: CollectionUsers,
				ActorID: e.Record.Id, UserID: e.Record.Id, AttemptedEmail: e.Record.Email(),
			})
		})
		if err == nil {
			sendStaffVerification(app, e.Record.Fresh())
		}
		return err
	})
}

func validateStaffPassword(e *core.RequestEvent) error {
	info, err := e.RequestInfo()
	if err != nil {
		return e.BadRequestError("Failed to read password.", err)
	}
	password, _ := info.Body["password"].(string)
	return validateStaffPasswordValue(e, password)
}

func validateStaffPasswordValue(e *core.RequestEvent, password string) error {
	if err := ValidateNewStaffPassword(e.Request.Context(), password); err != nil {
		if errors.Is(err, ErrCompromisedPassword) {
			return e.BadRequestError(CompromisedPasswordMessage, nil)
		}
		return e.BadRequestError(PasswordPolicyMessage, nil)
	}
	return nil
}

// ValidateStaffPassword enforces the Fortify passwordRules() policy used by
// public staff registration, invitation-link registration and password resets.
func ValidateStaffPassword(password string) error {
	if utf8.RuneCountInString(password) < 12 ||
		!strings.ContainsFunc(password, unicode.IsLower) ||
		!strings.ContainsFunc(password, unicode.IsUpper) ||
		!strings.ContainsFunc(password, unicode.IsDigit) ||
		!strings.ContainsFunc(password, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }) {
		return ErrWeakPassword
	}
	return nil
}

func registerAccountLifecycleHooks(app core.App) {
	app.OnRecordUpdateRequest(CollectionUsers).BindFunc(func(e *core.RecordRequestEvent) error {
		if password := e.Record.GetString(core.FieldNamePassword); password != "" {
			if err := validateStaffPasswordValue(e.RequestEvent, password); err != nil {
				return err
			}
		}
		return e.Next()
	})

	app.OnRecordRequestVerificationRequest(CollectionUsers).BindFunc(func(e *core.RecordRequestVerificationRequestEvent) error {
		if !IsStaffActiveNotDisabled(e.Record) {
			// Enumeration-safe no-op matching PocketBase's unknown-email response.
			return e.NoContent(http.StatusNoContent)
		}
		return e.Next()
	})

	app.OnRecordConfirmVerificationRequest(CollectionUsers).BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error {
		if !IsStaffActiveNotDisabled(e.Record) {
			return e.ForbiddenError("Account is disabled.", nil)
		}
		if err := e.Next(); err != nil {
			return err
		}
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventEmailVerified,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
		})
		return nil
	})

	app.OnRecordRequestPasswordResetRequest(CollectionUsers).BindFunc(func(e *core.RecordRequestPasswordResetRequestEvent) error {
		if !IsStaffActiveNotDisabled(e.Record) {
			return e.NoContent(http.StatusNoContent)
		}
		if err := e.Next(); err != nil {
			return err
		}
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventPasswordResetRequested,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
		})
		return nil
	})

	app.OnRecordConfirmPasswordResetRequest(CollectionUsers).BindFunc(func(e *core.RecordConfirmPasswordResetRequestEvent) error {
		if !IsStaffActiveNotDisabled(e.Record) {
			return e.ForbiddenError("Account is disabled.", nil)
		}
		if err := validateStaffPassword(e.RequestEvent); err != nil {
			return err
		}
		if err := e.Next(); err != nil {
			return err
		}
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventPasswordReset,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.Record.Email(),
		})
		return nil
	})

	app.OnRecordRequestEmailChangeRequest(CollectionUsers).BindFunc(func(e *core.RecordRequestEmailChangeRequestEvent) error {
		if !IsStaffEligible(e.Record) {
			return e.ForbiddenError("Account is not eligible to change email.", nil)
		}
		e.NewEmail = NormalizeEmail(e.NewEmail)
		if e.NewEmail == NormalizeEmail(e.Record.Email()) {
			return e.BadRequestError("Enter a different email address.", nil)
		}
		if err := e.Next(); err != nil {
			return err
		}
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventEmailChangeRequested,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.NewEmail,
			Metadata:        map[string]any{"previous_email": e.Record.Email()},
		})
		return nil
	})

	app.OnRecordConfirmEmailChangeRequest(CollectionUsers).BindFunc(func(e *core.RecordConfirmEmailChangeRequestEvent) error {
		if !IsStaffEligible(e.Record) {
			return e.ForbiddenError("Account is not eligible to change email.", nil)
		}
		previousEmail := e.Record.Email()
		e.NewEmail = NormalizeEmail(e.NewEmail)
		if err := e.Next(); err != nil {
			return err
		}
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event:           EventEmailChangeConfirmed,
			ActorCollection: CollectionUsers,
			ActorID:         e.Record.Id,
			UserID:          e.Record.Id,
			AttemptedEmail:  e.NewEmail,
			Metadata:        map[string]any{"previous_email": previousEmail},
		})
		return nil
	})

	// Portal email addresses are owned by organization contact enrollment; block self-service changes.
	app.OnRecordRequestVerificationRequest(CollectionCustomerPortal, CollectionEmployeePortal).BindFunc(func(e *core.RecordRequestVerificationRequestEvent) error {
		return e.NoContent(http.StatusNoContent)
	})
	app.OnRecordConfirmVerificationRequest(CollectionCustomerPortal, CollectionEmployeePortal).BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error {
		return e.ForbiddenError("Verify your mailbox by signing in with a portal code.", nil)
	})
	app.OnRecordRequestEmailChangeRequest(CollectionCustomerPortal, CollectionEmployeePortal).BindFunc(func(e *core.RecordRequestEmailChangeRequestEvent) error {
		return e.ForbiddenError("Portal email addresses are managed by the organization.", nil)
	})
	app.OnRecordConfirmEmailChangeRequest(CollectionCustomerPortal, CollectionEmployeePortal).BindFunc(func(e *core.RecordConfirmEmailChangeRequestEvent) error {
		return e.ForbiddenError("Portal email addresses are managed by the organization.", nil)
	})
}

func registerDeactivationHook(app core.App) {
	app.OnRecordUpdateExecute(CollectionUsers, CollectionCustomerPortal, CollectionEmployeePortal).BindFunc(func(e *core.RecordEvent) error {
		previous, err := e.App.FindRecordById(e.Record.Collection(), e.Record.Id)
		if err != nil {
			return err
		}
		staff := e.Record.Collection().Name == CollectionUsers
		disabled := previous.GetBool("active") && !e.Record.GetBool("active")
		if staff {
			disabled = disabled || (previous.GetDateTime("disabled_at").IsZero() && !e.Record.GetDateTime("disabled_at").IsZero())
		} else {
			disabled = disabled || (previous.GetBool("has_active_link") && !e.Record.GetBool("has_active_link"))
		}
		if disabled && e.Record.TokenKey() == previous.TokenKey() {
			e.Record.RefreshTokenKey()
			if err := e.App.DeleteAllMFAsByRecord(e.Record); err != nil {
				return err
			}
			if err := e.App.DeleteAllOTPsByRecord(e.Record); err != nil {
				return err
			}
		}
		return e.Next()
	})
}

func registerCollectionLifetimeRotationHook(app core.App) {
	// Plan item 12.4: rotate collection auth secrets whenever an app auth
	// collection's token lifetime changes so derived issue times stay valid.
	app.OnCollectionUpdate().BindFunc(func(e *core.CollectionEvent) error {
		switch e.Collection.Name {
		case CollectionUsers, CollectionCustomerPortal, CollectionEmployeePortal:
			oldCol, err := e.App.FindCachedCollectionByNameOrId(e.Collection.Id)
			if err == nil && oldCol != nil && oldCol.AuthToken.Duration != e.Collection.AuthToken.Duration {
				e.Collection.AuthToken.Secret = security.RandomString(50)
			}
		}
		return e.Next()
	})
}

func registerReservationCleanupCron(app core.App) {
	app.Cron().Add("ll_staff_auth_limit_cleanup", "* * * * *", func() {
		if err := pruneStaffAuthLimits(app, time.Now()); err != nil {
			app.Logger().Warn("Failed to prune expired staff rate limits", "error", err)
		}
	})
	app.Cron().Add("ll_auth_reservation_cleanup", "*/15 * * * *", func() {
		if _, err := PruneExpiredReservations(app, time.Now().UTC()); err != nil {
			app.Logger().Warn("Failed to prune expired auth challenge reservations", "error", err)
		}
	})
}

// PruneExpiredReservations deletes challenge reservation rows whose expires_at
// timestamp is strictly in the past (after the underlying OTP/MFA challenges
// have already expired).
func PruneExpiredReservations(app core.App, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	dt, err := types.ParseDateTime(now.UTC())
	if err != nil {
		return 0, err
	}

	res, err := app.NonconcurrentDB().Delete(
		CollectionChallengeReservations,
		dbx.NewExp("[[expires_at]] <= {:now}", dbx.Params{"now": dt.String()}),
	).Execute()
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

func reserveChallengeTx(txApp core.App, collectionName, recordID, otpID, mfaID string, expiresAt time.Time) error {
	col, err := txApp.FindCachedCollectionByNameOrId(CollectionChallengeReservations)
	if err != nil {
		return err
	}

	rec := core.NewRecord(col)
	rec.Set("collection_name", collectionName)
	rec.Set("record_id", recordID)
	rec.Set("otp_id", otpID)
	rec.Set("mfa_id", mfaID)
	rec.Set("expires_at", expiresAt.UTC())

	return txApp.Save(rec)
}

func challengeReservationExpiry(otpExp, mfaExp time.Time) time.Time {
	latest := otpExp
	if mfaExp.After(latest) {
		latest = mfaExp
	}
	if latest.IsZero() {
		latest = time.Now().UTC().Add(OTPDuration)
	}
	return latest.Add(ReservationExpiryBuffer)
}

func extractMFAID(e *core.RequestEvent) (mfaID string, mismatch bool) {
	queryMFA := strings.TrimSpace(e.Request.URL.Query().Get("mfaId"))

	var bodyMFA string
	if info, err := e.RequestInfo(); err == nil && info != nil {
		if raw, ok := info.Body["mfaId"].(string); ok {
			bodyMFA = strings.TrimSpace(raw)
		}
	}

	if queryMFA != "" && bodyMFA != "" && queryMFA != bodyMFA {
		return "", true
	}
	if queryMFA != "" {
		return queryMFA, false
	}
	return bodyMFA, false
}

func recordID(rec *core.Record) string {
	if rec == nil {
		return ""
	}
	return rec.Id
}

func isTruthyBool(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case string:
		lower := strings.ToLower(strings.TrimSpace(val))
		return lower == "true" || lower == "1" || lower == "yes" || lower == "on"
	default:
		return false
	}
}

func recordSignupLegalAcceptances(app core.App, re *core.RequestEvent, userID string, opts Options) error {
	ip := ""
	ua := ""
	if re != nil {
		ip = re.RealIP()
		if re.Request != nil {
			ua = truncateString(re.Request.UserAgent(), 512)
		}
	}
	return recordLegalAcceptances(app, userID, ip, ua, opts.LegalTermsVersion, opts.LegalPrivacyVersion)
}

func recordLegalAcceptances(app core.App, userID, ip, ua, termsVersion, privacyVersion string) error {
	col, err := app.FindCachedCollectionByNameOrId(CollectionLegalAcceptances)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	docs := []struct {
		key     string
		version string
	}{
		{key: "terms", version: termsVersion},
		{key: "privacy", version: privacyVersion},
	}

	for _, d := range docs {
		if strings.TrimSpace(d.version) == "" {
			continue
		}
		rec := core.NewRecord(col)
		rec.Set("user", userID)
		rec.Set("document_key", d.key)
		rec.Set("version", d.version)
		rec.Set("accepted_at", now)
		rec.Set("ip_address", ip)
		rec.Set("user_agent", ua)
		if err := app.Save(rec); err != nil {
			return err
		}
	}

	return nil
}

type securityEventInput struct {
	Event           string
	ActorCollection string
	ActorID         string
	UserID          string
	CompanyID       string
	AttemptedEmail  string
	Metadata        map[string]any
	RecordedAt      time.Time
	IPAddress       string
	UserAgent       string
}

func recordSecurityEvent(app core.App, re *core.RequestEvent, in securityEventInput) {
	if err := saveSecurityEvent(app, re, in); err != nil && !errors.Is(err, sql.ErrNoRows) {
		app.Logger().Warn("Failed to record security event", "event", in.Event, "error", err)
	}
}

func saveSecurityEvent(app core.App, re *core.RequestEvent, in securityEventInput) error {
	col, err := app.FindCachedCollectionByNameOrId(CollectionSecurityEvents)
	if err != nil {
		return err
	}

	rec := core.NewRecord(col)
	recordedAt := in.RecordedAt
	if recordedAt.IsZero() {
		recordedAt = time.Now()
	}
	rec.Set("recorded_at", recordedAt.UTC())
	rec.Set("event", in.Event)
	rec.Set("actor_collection", in.ActorCollection)
	rec.Set("actor_id", in.ActorID)
	if in.UserID != "" {
		rec.Set("user", in.UserID)
	}
	if in.CompanyID != "" {
		rec.Set("company", in.CompanyID)
	}
	rec.Set("attempted_email", in.AttemptedEmail)
	if re != nil {
		rec.Set("ip_address", truncateString(re.RealIP(), 64))
		if re.Request != nil {
			rec.Set("user_agent", truncateString(re.Request.UserAgent(), 512))
		}
	} else {
		if in.IPAddress != "" {
			rec.Set("ip_address", truncateString(in.IPAddress, 64))
		}
		if in.UserAgent != "" {
			rec.Set("user_agent", truncateString(in.UserAgent, 512))
		}
	}
	if len(in.Metadata) > 0 {
		rec.Set("metadata", in.Metadata)
	}

	return app.Save(rec)
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
