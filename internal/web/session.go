package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	logoutAllPath       = APIPrefix + "/auth/logout-all"
	confirmPasswordPath = APIPrefix + "/auth/confirm-password"
)

// RegisterSessionRoutes mounts staff logout-all and password confirmation.
// Logout-all matches Laravel's "log out other devices": the password is
// checked, every other session is invalidated, and the response token is the
// caller's continuing session. Password confirmation records the event that
// privileged commands accept when the token is older than the step-up window.
func RegisterSessionRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	// Fortify throttles password confirmation to five attempts a minute;
	// logout-all takes the same password, so it shares the budget.
	limiter := newMinuteLimiter(passwordAttemptsPerMinute)
	r.POST(logoutAllPath, func(e *core.RequestEvent) error {
		return logoutAll(e, policy, limiter)
	})
	r.POST(confirmPasswordPath, func(e *core.RequestEvent) error {
		return confirmPassword(e, policy, limiter)
	})
}

const passwordAttemptsPerMinute = 5

func logoutAll(e *core.RequestEvent, policy *access.Access, limiter *cspReportLimiter) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	oldToken := bearerToken(e)
	user, password, err := staffPasswordChallenge(e, policy, limiter)
	if err != nil {
		return err
	}
	if err := auth.ConfirmStaffPassword(e.App, user, password, oldToken); err != nil {
		return passwordChallengeError(e, err)
	}
	twoFactorAt, _ := auth.TwoFactorConfirmedAt(e.App, oldToken, time.Now().UTC())
	token, err := auth.LogoutOtherSessions(e.App, auth.CollectionUsers, user.Id, "user_requested")
	if err != nil {
		return e.InternalServerError("Couldn't sign out every other session.", err)
	}
	// The tokenKey rotation invalidates the old token; the same password entry
	// keeps the continuing session inside the step-up window, and a completed
	// OTP step-up carries across the rotation like Laravel's session stamp.
	if fresh, findErr := e.App.FindRecordById(auth.CollectionUsers, user.Id); findErr == nil {
		if confirmErr := auth.RecordStaffPasswordConfirmed(e.App, fresh, token); confirmErr != nil {
			return e.InternalServerError("Couldn't confirm the continuing session.", confirmErr)
		}
		if !twoFactorAt.IsZero() {
			if confirmErr := auth.RecordStaffTwoFactorConfirmed(e.App, fresh, token, twoFactorAt); confirmErr != nil {
				return e.InternalServerError("Couldn't carry the two-factor confirmation.", confirmErr)
			}
		}
	}
	if err := auth.RotateStaffSessionToken(e.App, oldToken, token); err != nil {
		return e.InternalServerError("Couldn't update the session registry.", err)
	}
	if err := auth.RevokeOtherStaffSessions(e.App, user.Id, token, user.Id); err != nil {
		return e.InternalServerError("Couldn't sign out every other session.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"token": token})
}

func confirmPassword(e *core.RequestEvent, policy *access.Access, limiter *cspReportLimiter) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, password, err := staffPasswordChallenge(e, policy, limiter)
	if err != nil {
		return err
	}
	if err := auth.ConfirmStaffPassword(e.App, user, password, bearerToken(e)); err != nil {
		return passwordChallengeError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func staffPasswordChallenge(e *core.RequestEvent, policy *access.Access, limiter *cspReportLimiter) (*core.Record, string, error) {
	principal, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, "", access.ToAPIError(e, err)
	}
	if principal.Kind != access.ActorStaff {
		return nil, "", e.ForbiddenError("Only staff accounts can confirm a password.", nil)
	}
	if limiter != nil && !limiter.allow(principal.ActorID, time.Now()) {
		e.Response.Header().Set("Retry-After", "60")
		return nil, "", e.TooManyRequestsError("Too many password attempts. Try again in a minute.", nil)
	}
	var body struct {
		Password string `json:"password"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<16)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		return nil, "", e.BadRequestError("Submit a JSON object with a password.", nil)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, "", e.BadRequestError("Submit a JSON object with a password.", nil)
	}
	user, err := e.App.FindRecordById(auth.CollectionUsers, principal.ActorID)
	if err != nil {
		return nil, "", e.UnauthorizedError("Authentication is required.", nil)
	}
	return user, body.Password, nil
}

func passwordChallengeError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, auth.ErrPasswordIncorrect):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors": map[string][]string{
				"password": {"The provided password is incorrect."},
			},
		})
	case errors.Is(err, auth.ErrIneligibleAccount):
		return e.ForbiddenError("You are not authorized to perform this action.", nil)
	default:
		return e.InternalServerError("Couldn't confirm the password.", err)
	}
}

// bearerToken returns the raw staff token the request authenticated with.
func bearerToken(e *core.RequestEvent) string {
	value := strings.TrimSpace(e.Request.Header.Get("Authorization"))
	if scheme, rest, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(rest)
	}
	return value
}
