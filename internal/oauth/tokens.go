package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/ory/fosite"
	"github.com/ory/fosite/handler/oauth2"
)

func (s *Service) token(e *core.RequestEvent) error {
	form, status := parseForm(e)
	if status != http.StatusOK {
		return oauthError(e, status, "invalid_request")
	}
	grant := form.Get("grant_type")
	var token string
	switch grant {
	case "authorization_code":
		token = form.Get("code")
		if !validVerifier(form.Get("code_verifier")) || form.Get("redirect_uri") == "" {
			return oauthError(e, http.StatusBadRequest, "invalid_grant")
		}
	case "refresh_token":
		token = form.Get("refresh_token")
	default:
		return oauthError(e, http.StatusBadRequest, "unsupported_grant_type")
	}
	if !validToken(token) {
		return oauthError(e, http.StatusBadRequest, "invalid_grant")
	}

	ctx := e.Request.Context()
	var provider fosite.OAuth2Provider
	var request fosite.AccessRequester
	var response fosite.AccessResponder
	replayed := false
	err := e.App.RunInTransaction(func(tx core.App) error {
		var strategy oauth2.CoreStrategy
		var err error
		provider, strategy, err = s.provider(tx)
		if err != nil {
			return err
		}
		st := storage{tx}
		var original fosite.Requester
		if grant == "authorization_code" {
			original, err = st.GetAuthorizeCodeSession(ctx, strategy.AuthorizeCodeSignature(ctx, token), nil)
		} else {
			original, err = st.GetRefreshTokenSession(ctx, strategy.RefreshTokenSignature(ctx, token), nil)
		}
		inactive := errors.Is(err, fosite.ErrInactiveToken) || errors.Is(err, fosite.ErrInvalidatedAuthorizeCode)
		if err != nil && !inactive {
			return err
		}
		if original.GetClient().GetID() != form.Get("client_id") {
			return fosite.ErrInvalidGrant
		}
		bound, ok := original.GetSession().(*session)
		if !ok || (form.Has("resource") && form.Get("resource") != bound.Resource) {
			return fosite.ErrInvalidGrant
		}
		if grant == "authorization_code" {
			if original.GetRequestForm().Get("redirect_uri") != form.Get("redirect_uri") || strategy.ValidateAuthorizeCode(ctx, original, token) != nil {
				return fosite.ErrInvalidGrant
			}
			// Code replay must fail. With the matching verifier it is proof the
			// code leaked, so the grant issued from it ends too (RFC 6749 4.1.2).
			// Without it, a stolen code cannot revoke someone else's grant.
			if inactive {
				challenge := sha256.Sum256([]byte(form.Get("code_verifier")))
				want := st.spentChallenge(ctx, strategy.AuthorizeCodeSignature(ctx, token))
				if want == "" || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(challenge[:])), []byte(want)) != 1 {
					return fosite.ErrInvalidGrant
				}
			}
		} else if strategy.ValidateRefreshToken(ctx, original, token) != nil {
			return fosite.ErrInvalidGrant
		}
		if inactive {
			replayed = true
			return st.revokeFamily(ctx, original.GetID())
		}
		if _, err := s.liveTenant(tx, bound, bound.Resource); err != nil {
			return fosite.ErrInvalidGrant
		}
		if form.Has("scope") && !slices.Equal(original.GetGrantedScopes(), []string{form.Get("scope")}) {
			return fosite.ErrInvalidScope
		}
		request, err = provider.NewAccessRequest(ctx, e.Request, &session{})
		if err != nil {
			return err
		}
		response, err = provider.NewAccessResponse(ctx, request)
		return err
	})
	if replayed && err == nil {
		return oauthError(e, http.StatusBadRequest, "invalid_grant")
	}
	if err != nil {
		if errors.Is(err, fosite.ErrInvalidScope) {
			return oauthError(e, http.StatusBadRequest, "invalid_scope")
		}
		if isInvalidGrant(err) || errors.Is(err, fosite.ErrInvalidRequest) || errors.Is(err, fosite.ErrTokenExpired) {
			return oauthError(e, http.StatusBadRequest, "invalid_grant")
		}
		return oauthError(e, http.StatusInternalServerError, "server_error")
	}
	provider.WriteAccessResponse(ctx, e.Response, request, response)
	return nil
}

func validVerifier(value string) bool {
	if len(value) < 43 || len(value) > 128 {
		return false
	}
	for _, c := range value {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~') {
			return false
		}
	}
	return true
}

func (s *Service) revoke(e *core.RequestEvent) error {
	form, status := parseForm(e)
	if status != http.StatusOK {
		return oauthError(e, status, "invalid_request")
	}
	ctx := e.Request.Context()
	if _, err := (storage{e.App}).GetClient(ctx, form.Get("client_id")); err != nil {
		return oauthError(e, http.StatusUnauthorized, "invalid_client")
	}
	token := form.Get("token")
	if !validToken(token) {
		return e.NoContent(http.StatusOK)
	}
	err := e.App.RunInTransaction(func(tx core.App) error {
		_, strategy, err := s.provider(tx)
		if err != nil {
			return err
		}
		st := storage{tx}
		req, err := st.GetRefreshTokenSession(ctx, strategy.RefreshTokenSignature(ctx, token), nil)
		if err == nil || errors.Is(err, fosite.ErrInactiveToken) {
			if req.GetClient().GetID() == form.Get("client_id") && strategy.ValidateRefreshToken(ctx, req, token) == nil {
				return st.revokeFamily(ctx, req.GetID())
			}
			return nil
		}
		if !errors.Is(err, fosite.ErrNotFound) {
			return err
		}
		req, err = st.GetAccessTokenSession(ctx, strategy.AccessTokenSignature(ctx, token), nil)
		if errors.Is(err, fosite.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if req.GetClient().GetID() == form.Get("client_id") && strategy.ValidateAccessToken(ctx, req, token) == nil {
			return st.revokeFamily(ctx, req.GetID())
		}
		return nil
	})
	if err != nil {
		return oauthError(e, http.StatusInternalServerError, "server_error")
	}
	return e.NoContent(http.StatusOK)
}

type authorizedApp struct {
	ClientID  string   `json:"client_id"`
	Name      string   `json:"name"`
	Companies []string `json:"companies"`
	Scopes    []string `json:"scopes"`
	Sessions  int      `json:"sessions"`
}

func (s *Service) authorizedApps(e *core.RequestEvent) error {
	_, principal, err := s.staff(e.App, e.Request)
	if err != nil {
		return oauthError(e, http.StatusUnauthorized, "invalid_token")
	}
	records, err := e.App.FindRecordsByFilter(refreshes, "user_id = {:user} && inactive = false && expires_at > {:now}", "-created", 0, 0,
		dbx.Params{"user": principal.ActorID, "now": time.Now().UTC()})
	if err != nil {
		return oauthError(e, http.StatusInternalServerError, "server_error")
	}
	ctx := e.Request.Context()
	st := storage{e.App}
	results := []authorizedApp{}
	index := make(map[string]int)
	for _, rec := range records {
		req, err := st.hydrate(ctx, rec)
		if err != nil {
			return oauthError(e, http.StatusInternalServerError, "server_error")
		}
		bound := req.GetSession().(*session)
		tenant, err := s.liveTenant(e.App, bound, bound.Resource)
		if err != nil {
			continue
		}
		id := req.GetClient().GetID()
		i, exists := index[id]
		if !exists {
			client, err := e.App.FindRecordById(clients, id)
			if err != nil {
				return oauthError(e, http.StatusInternalServerError, "server_error")
			}
			i = len(results)
			index[id] = i
			results = append(results, authorizedApp{ClientID: id, Name: client.GetString("name")})
		}
		entry := &results[i]
		entry.Sessions++
		name := tenant.Company.GetString("name")
		if !slices.Contains(entry.Companies, name) {
			entry.Companies = append(entry.Companies, name)
		}
		for _, scope := range req.GetGrantedScopes() {
			if !slices.Contains(entry.Scopes, scope) {
				entry.Scopes = append(entry.Scopes, scope)
			}
		}
	}
	return e.JSON(http.StatusOK, map[string]any{"apps": results})
}

func (s *Service) revokeApp(e *core.RequestEvent) error {
	id := e.Request.PathValue("client")
	ctx := e.Request.Context()
	err := e.App.RunInTransaction(func(tx core.App) error {
		_, actor, err := s.staff(tx, e.Request)
		if err != nil {
			return err
		}
		st := storage{tx}
		audited := make(map[string]bool)
		for _, name := range []string{refreshes, accesses, codes} {
			records, err := tx.FindRecordsByFilter(name, "user_id = {:user} && client = {:client} && inactive = false", "", 0, 0,
				dbx.Params{"user": actor.ActorID, "client": id})
			if err != nil {
				return err
			}
			for _, rec := range records {
				if err := st.revoke(name, rec.GetString("grant_id")); err != nil {
					return err
				}
				req, err := st.hydrate(ctx, rec)
				if err != nil {
					return err
				}
				bound := req.GetSession().(*session)
				if audited[bound.Company] {
					continue
				}
				audited[bound.Company] = true
				if err := audit.Append(tx, audit.Event{
					RequestDetails: actor.AuditRequest,
					CompanyID:      bound.Company, ActorCollection: actor.Collection, ActorID: actor.ActorID,
					ResourceType: "oauth_client", ResourceID: id, Action: "mcp.oauth_revoked", OccurredAt: time.Now().UTC(),
					Payload: map[string]any{},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return oauthError(e, http.StatusUnauthorized, "invalid_token")
	}
	return e.NoContent(http.StatusNoContent)
}
