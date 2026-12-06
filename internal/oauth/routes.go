package oauth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/ory/fosite"
)

const (
	authorizePath  = "/oauth/authorize"
	tokenPath      = "/oauth/token"
	registerPath   = "/oauth/register"
	revokePath     = "/oauth/revoke"
	consentAPI     = "/api/lineledger/oauth/consent"
	appsAPI        = "/api/lineledger/oauth/apps"
	oauthBodyLimit = 16 << 10
)

// Methods lists the methods mounted explicitly on MCP and OAuth paths. GET also
// serves HEAD.
var Methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}

const (
	rootMetadataPath            = "/.well-known/oauth-authorization-server"
	mcpRootMetadataMiddlewareID = "lineledgerMCPAuthorizationMetadata"
)

func (s *Service) RegisterRoutes(r *router.Router[*core.RequestEvent]) {
	group := r.Group("")
	group.Unbind(apis.DefaultLoadAuthTokenMiddlewareId, apis.DefaultRejectUnknownTokenMiddlewareId,
		apis.DefaultActivityLoggerMiddlewareId, apis.DefaultWWWRedirectMiddlewareId)
	// The PocketBase fork always registers GET /.well-known/oauth-authorization-server
	// for its own sign-in server's root discovery, which stays off for every
	// collection here. MCP clients look for this server's metadata at that exact
	// path, so it is answered before the fork's handler runs.
	r.Bind(&hook.Handler[*core.RequestEvent]{
		Id: mcpRootMetadataMiddlewareID,
		// After the activity logger and panic recovery, before the token is
		// loaded: the route group this replaced unbound token loading as well.
		Priority: apis.DefaultPanicRecoverMiddlewarePriority + 1,
		Func: func(e *core.RequestEvent) error {
			if e.Request.Method != http.MethodGet || e.Request.URL.Path != rootMetadataPath {
				return e.Next()
			}
			return s.endpoint(s.authorizationMetadata)(e)
		},
	})
	group.GET("/.well-known/oauth-protected-resource", s.endpoint(s.resourceMetadata))
	for _, path := range []string{QAPath, ActionsPath} {
		group.GET(MetadataPath(path)+"/{company}", s.endpoint(s.resourceMetadata))
	}
	group.GET(authorizePath, s.endpoint(s.authorize))
	group.POST(tokenPath, s.endpoint(s.token))
	group.POST(registerPath, s.endpoint(s.register))
	group.POST(revokePath, s.endpoint(s.revoke))
	for path, method := range map[string]string{authorizePath: http.MethodGet, tokenPath: http.MethodPost,
		registerPath: http.MethodPost, revokePath: http.MethodPost} {
		for _, other := range Methods {
			if other == method {
				continue
			}
			group.Route(other, path, s.endpoint(func(e *core.RequestEvent) error {
				e.Response.Header().Set("Allow", method)
				return e.NoContent(http.StatusMethodNotAllowed)
			}))
		}
	}
	group.POST(consentAPI, s.endpoint(s.consent))
	group.GET(appsAPI, s.endpoint(s.authorizedApps))
	group.DELETE(appsAPI+"/{client}", s.endpoint(s.revokeApp))
}

func (s *Service) endpoint(next func(*core.RequestEvent) error) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		e.Response.Header().Set("Referrer-Policy", "no-referrer")
		if !ValidRequestSite(e.Request, e.App) {
			return oauthError(e, http.StatusForbidden, "invalid_request")
		}
		if e.Request.Method != http.MethodGet && e.Request.URL.RawQuery != "" {
			return oauthError(e, http.StatusBadRequest, "invalid_request")
		}
		if e.Request.ContentLength > oauthBodyLimit {
			return oauthError(e, http.StatusRequestEntityTooLarge, "invalid_request")
		}
		e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, oauthBodyLimit)
		return next(e)
	}
}

func oauthError(e *core.RequestEvent, status int, code string) error {
	return e.JSON(status, map[string]string{"error": code})
}

func parseRequest(e *core.RequestEvent, kind string) ([]byte, int) {
	media, _, err := mime.ParseMediaType(e.Request.Header.Get("Content-Type"))
	if err != nil || media != kind {
		return nil, http.StatusUnsupportedMediaType
	}
	payload, err := io.ReadAll(e.Request.Body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	return payload, http.StatusOK
}

func parseForm(e *core.RequestEvent) (url.Values, int) {
	raw, status := parseRequest(e, "application/x-www-form-urlencoded")
	if status != http.StatusOK {
		return nil, status
	}
	input, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, http.StatusBadRequest
	}
	for _, v := range input {
		if len(v) != 1 {
			return nil, http.StatusBadRequest
		}
	}
	if input.Has("client_secret") || input.Has("client_assertion") || input.Has("client_assertion_type") ||
		e.Request.Header.Get("Authorization") != "" || input.Get("client_id") == "" {
		return nil, http.StatusBadRequest
	}
	e.Request.PostForm = input
	e.Request.Form = input
	return input, http.StatusOK
}

func (s *Service) authorizationMetadata(e *core.RequestEvent) error {
	base := issuer(e.App)
	return e.JSON(http.StatusOK, map[string]any{
		"issuer":                 base,
		"authorization_endpoint": base + authorizePath, "token_endpoint": base + tokenPath,
		"registration_endpoint": base + registerPath, "revocation_endpoint": base + revokePath,
		"grant_types_supported":    []string{"authorization_code", "refresh_token"},
		"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		"code_challenge_methods_supported":           []string{"S256"}, "scopes_supported": []string{readScope, writeScope},
	})
}

func (s *Service) resourceMetadata(e *core.RequestEvent) error {
	base := issuer(e.App)
	path := strings.TrimPrefix(e.Request.URL.Path, "/.well-known/oauth-protected-resource")
	scopes := []string{readScope, writeScope}
	if path != "" {
		_, scope := resourceScope(base+path, base)
		if scope == "" {
			return oauthError(e, http.StatusNotFound, "invalid_target")
		}
		scopes = []string{scope}
	}
	return e.JSON(http.StatusOK, map[string]any{
		"resource": base + path, "authorization_servers": []string{base},
		"scopes_supported": scopes, "bearer_methods_supported": []string{"header"},
	})
}

func (s *Service) authorize(e *core.RequestEvent) error {
	if len(e.Request.URL.RawQuery) > 8192 {
		return oauthError(e, http.StatusBadRequest, "invalid_request")
	}
	query, err := url.ParseQuery(e.Request.URL.RawQuery)
	if err != nil {
		return oauthError(e, http.StatusBadRequest, "invalid_request")
	}
	_, req, _, err := s.authorizeRequest(e.Request.Context(), e.App, query)
	if err != nil {
		return oauthError(e, http.StatusBadRequest, "invalid_request")
	}
	next := &url.URL{Path: "/oauth/consent", Fragment: base64.RawURLEncoding.EncodeToString([]byte(req.GetRequestForm().Encode()))}
	return e.Redirect(http.StatusSeeOther, next.String())
}

type consentInput struct {
	Request      string `json:"request"`
	Decision     string `json:"decision"`
	ConsentToken string `json:"consent_token"`
}

func (s *Service) consent(e *core.RequestEvent) error {
	payload, status := parseRequest(e, "application/json")
	if status != http.StatusOK {
		return oauthError(e, status, "invalid_request")
	}
	var input consentInput
	if json.Unmarshal(payload, &input) != nil || len(input.Request) > 8192 ||
		(input.Decision != "" && input.Decision != "allow" && input.Decision != "deny") {
		return oauthError(e, http.StatusBadRequest, "invalid_request")
	}
	query, err := url.ParseQuery(input.Request)
	if err != nil {
		return oauthError(e, http.StatusBadRequest, "invalid_request")
	}
	ctx := e.Request.Context()
	var response any
	status = http.StatusInternalServerError
	code := "invalid_request"
	err = e.App.RunInTransaction(func(tx core.App) error {
		user, actor, err := s.staff(tx, e.Request)
		if err != nil {
			status = http.StatusUnauthorized
			return err
		}
		provider, req, slug, err := s.authorizeRequest(ctx, tx, query)
		if err != nil {
			status = http.StatusBadRequest
			return err
		}
		tenant, err := s.policy.AuthorizeCompanyBySlug(tx, actor, slug, access.CompanyAuthOptions{})
		if err != nil {
			status = http.StatusForbidden
			return err
		}
		client, err := tx.FindRecordById(clients, req.GetClient().GetID())
		if err != nil {
			return err
		}
		scope := req.GetRequestedScopes()[0]
		if scope == writeScope && !actorCanAuthorizeWrites(tx, s.policy, tenant) {
			status = http.StatusForbidden
			return access.ErrPermissionDenied
		}
		if input.Decision == "" {
			nonce := randomOpaque()
			col, err := tx.FindCollectionByNameOrId(consents)
			if err != nil {
				return err
			}
			consent := core.NewRecord(col)
			consent.Set("nonce_hash", hash(nonce))
			consent.Set("request_hash", consentHash(req, user, tenant))
			consent.Set("user_id", actor.ActorID)
			consent.Set("expires_at", time.Now().UTC().Add(10*time.Minute))
			if err := tx.Save(consent); err != nil {
				return err
			}
			response = map[string]any{
				"client": client.GetString("name"), "company": tenant.Company.GetString("name"),
				"scopes": []string{scope}, "redirect_uri": req.GetRedirectURI().String(), "consent_token": nonce,
			}
			return nil
		}
		// An approved app keeps access until it is revoked, so approving needs the
		// same password confirmation, bound to this token, as issuing an API key.
		// Denying doesn't. The consent isn't spent, so the caller can retry.
		if input.Decision == "allow" {
			if _, err := auth.RequirePrivilegedStaff(tx, bearer(e.Request), time.Now().UTC()); err != nil {
				status = http.StatusForbidden
				if errors.Is(err, auth.ErrRecentAuthRequired) {
					code = "password_required"
				}
				return err
			}
		}
		if len(input.ConsentToken) != 43 {
			status = http.StatusBadRequest
			return fosite.ErrInvalidRequest
		}
		consent, err := tx.FindFirstRecordByFilter(consents,
			"nonce_hash = {:nonce} && request_hash = {:request} && user_id = {:user}",
			dbx.Params{"nonce": hash(input.ConsentToken), "request": consentHash(req, user, tenant), "user": actor.ActorID})
		if err != nil || !consent.GetDateTime("expires_at").Time().After(time.Now()) {
			status = http.StatusBadRequest
			return fosite.ErrInvalidRequest
		}
		if err := tx.Delete(consent); err != nil {
			return err
		}
		if input.Decision == "deny" {
			response = map[string]string{"redirect": redirectWith(req, url.Values{"error": {"access_denied"}, "state": {req.GetState()}})}
			return nil
		}
		req.GrantScope(scope)
		grant := &session{
			DefaultSession: fosite.DefaultSession{Subject: user.Id},
			Company:        tenant.Company.Id, Membership: tenant.Membership.Id, Role: string(tenant.Principal.Role),
			TokenKeyHash: hash(user.TokenKey()), Resource: query.Get("resource"),
		}
		res, err := provider.NewAuthorizeResponse(ctx, req, grant)
		if err != nil {
			return err
		}
		response = map[string]string{"redirect": redirectWith(req, res.GetParameters())}
		return audit.Append(tx, audit.Event{
			RequestDetails: actor.AuditRequest,
			CompanyID:      tenant.Company.Id, ActorCollection: actor.Collection, ActorID: actor.ActorID,
			ResourceType: "oauth_client", ResourceID: client.Id, Action: "mcp.oauth_authorized", OccurredAt: time.Now().UTC(),
			Payload: map[string]any{"scopes": []string{scope}},
		})
	})
	if err != nil {
		return oauthError(e, status, code)
	}
	return e.JSON(http.StatusOK, response)
}

func consentHash(req fosite.AuthorizeRequester, user *core.Record, tenant *access.AuthorizedTenant) string {
	return hash(req.GetRequestForm().Encode() + "\n" + user.Id + "\n" + hash(user.TokenKey()) + "\n" + tenant.Membership.Id + "\n" + string(tenant.Principal.Role))
}

func redirectWith(req fosite.AuthorizeRequester, params url.Values) string {
	redirect := *req.GetRedirectURI()
	values := redirect.Query()
	for key, value := range params {
		values[key] = value
	}
	redirect.RawQuery = values.Encode()
	return redirect.String()
}

func actorCanAuthorizeWrites(app core.App, policy *access.Access, tenant *access.AuthorizedTenant) bool {
	_, err := policy.AuthorizeCompanyByID(app, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
		AnySection: []auth.Section{auth.SectionAccounting, auth.SectionCustomers, auth.SectionVendors},
	})
	return err == nil
}
