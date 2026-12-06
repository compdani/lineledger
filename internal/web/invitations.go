package web

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const invitationTokenPath = APIPrefix + "/invitations/{token}"

// RegisterInvitationRoutes mounts the public invitation acceptance screen's
// API: token preview, staff acceptance and invitation-link registration.
//
//	GET  /api/lineledger/invitations/{token}
//	POST /api/lineledger/invitations/{token}/accept
//	POST /api/lineledger/invitations/{token}/register
func RegisterInvitationRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(invitationTokenPath, previewInvitation)
	r.POST(invitationTokenPath+"/accept", func(e *core.RequestEvent) error {
		return acceptInvitation(e, policy)
	})
	r.POST(invitationTokenPath+"/register", registerInvitation)
}

func previewInvitation(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	preview, err := auth.PreviewInvitation(e.App, e.Request.PathValue("token"))
	if err != nil {
		return invitationError(e, err)
	}
	return e.JSON(http.StatusOK, preview)
}

func acceptInvitation(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if actor.Kind != access.ActorStaff {
		return e.ForbiddenError("Only staff accounts can accept a company invitation.", nil)
	}
	membership, err := auth.RedeemInvitation(e.App, actor.ActorID, e.Request.PathValue("token"))
	if err != nil {
		return invitationError(e, err)
	}
	company, err := e.App.FindRecordById(auth.CollectionCompanies, membership.GetString("company"))
	if err != nil {
		return e.InternalServerError("Couldn't load the invited company.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"company_id":   company.Id,
		"company_slug": company.GetString("slug"),
		"company_name": company.GetString("name"),
		"role":         membership.GetString("role"),
		"next":         "/" + company.GetString("slug") + "/dashboard",
	})
}

func registerInvitation(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	var input struct {
		Name            string `json:"name"`
		Email           string `json:"email"`
		Password        string `json:"password"`
		PasswordConfirm string `json:"password_confirm"`
		Terms           bool   `json:"terms"`
		// Read by the Turnstile middleware before this handler.
		TurnstileToken string `json:"turnstileToken"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := auth.RegisterInvitationUserContext(e.Request.Context(), e.App, e.Request.PathValue("token"), auth.InvitationRegistrationInput{
		Name:            input.Name,
		Email:           input.Email,
		Password:        input.Password,
		PasswordConfirm: input.PasswordConfirm,
		Terms:           input.Terms,
		IPAddress:       e.RealIP(),
		UserAgent:       requestUserAgent(e),
	})
	if err != nil {
		return invitationError(e, err)
	}
	return e.JSON(http.StatusCreated, map[string]any{
		"company_id":   result.Company.Id,
		"company_slug": result.Company.GetString("slug"),
		"company_name": result.Company.GetString("name"),
		"email":        result.User.Email(),
		"next":         "/login",
	})
}

func requestUserAgent(e *core.RequestEvent) string {
	if e == nil || e.Request == nil {
		return ""
	}
	return strings.TrimSpace(e.Request.UserAgent())
}

func invitationError(e *core.RequestEvent, err error) error {
	if errors.Is(err, auth.ErrInvitationInvalid) {
		return e.NotFoundError("The requested invitation wasn't found.", nil)
	}
	if message := auth.InvitationErrorMessage(err); message != "" {
		return validationError(e, "invitation", message)
	}
	return memberAdminError(e, err)
}
