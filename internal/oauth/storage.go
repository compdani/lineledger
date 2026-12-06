package oauth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/ory/fosite"
)

const (
	clients    = "ll_oauth_clients"
	codes      = "ll_oauth_auth_codes"
	accesses   = "ll_oauth_access_tokens"
	refreshes  = "ll_oauth_refresh_tokens"
	challenges = "ll_oauth_pkce"
	keys       = "ll_oauth_keys"
)

type storage struct{ app core.App }

type session struct {
	fosite.DefaultSession
	Company      string `json:"company"`
	Membership   string `json:"membership"`
	Role         string `json:"role"`
	TokenKeyHash string `json:"token_key_hash"`
	Resource     string `json:"resource"`
}

func (s *session) Clone() fosite.Session {
	copy := *s
	copy.ExpiresAt = maps.Clone(s.ExpiresAt)
	return &copy
}

type requestData struct {
	At                time.Time        `json:"at"`
	RequestedScopes   fosite.Arguments `json:"requested_scopes"`
	GrantedScopes     fosite.Arguments `json:"granted_scopes"`
	RequestedAudience fosite.Arguments `json:"requested_audience"`
	GrantedAudience   fosite.Arguments `json:"granted_audience"`
	Form              url.Values       `json:"form"`
	Session           *session         `json:"session"`
}

func hash(s string) string {
	value := sha256.Sum256([]byte(s))
	return hex.EncodeToString(value[:])
}

func (s storage) GetClient(_ context.Context, id string) (fosite.Client, error) {
	rec, err := s.app.FindRecordById(clients, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fosite.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &fosite.DefaultClient{
		ID: rec.Id, Public: true, RedirectURIs: rec.GetStringSlice("redirect_uris"),
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
		Scopes: []string{readScope, writeScope},
	}, nil
}

func (s storage) ClientAssertionJWTValid(context.Context, string) error {
	return fosite.ErrInvalidClient
}

func (s storage) SetClientAssertionJWT(context.Context, string, time.Time) error {
	return fosite.ErrInvalidClient
}

func (s storage) write(name, signature string, requester fosite.Requester, tokenType fosite.TokenType) error {
	if signature == "" {
		return fosite.ErrInvalidRequest
	}
	data, ok := requester.GetSession().(*session)
	if !ok || data.Subject == "" || data.Resource == "" {
		return fosite.ErrServerError
	}
	expiry := data.GetExpiresAt(tokenType)
	if expiry.IsZero() {
		return fosite.ErrServerError
	}
	form := make(url.Values)
	for _, f := range []string{"redirect_uri", "code_challenge", "code_challenge_method"} {
		if value := requester.GetRequestForm().Get(f); value != "" {
			form.Set(f, value)
		}
	}
	col, err := s.app.FindCollectionByNameOrId(name)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("signature_hash", hash(signature))
	rec.Set("grant_id", requester.GetID())
	rec.Set("client", requester.GetClient().GetID())
	rec.Set("user_id", data.Subject)
	rec.Set("session", requestData{
		At: requester.GetRequestedAt(), RequestedScopes: requester.GetRequestedScopes(),
		GrantedScopes: requester.GetGrantedScopes(), RequestedAudience: requester.GetRequestedAudience(),
		GrantedAudience: requester.GetGrantedAudience(), Form: form, Session: data,
	})
	rec.Set("expires_at", expiry)
	return s.app.Save(rec)
}

func (s storage) find(name, signature string) (*core.Record, error) {
	if signature == "" {
		return nil, fosite.ErrNotFound
	}
	rec, err := s.app.FindFirstRecordByFilter(name, "signature_hash = {:hash}", dbx.Params{"hash": hash(signature)})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fosite.ErrNotFound
	}
	return rec, err
}

func (s storage) hydrate(ctx context.Context, rec *core.Record) (*fosite.Request, error) {
	client, err := s.GetClient(ctx, rec.GetString("client"))
	if err != nil {
		return nil, err
	}
	var data requestData
	if err := rec.UnmarshalJSONField("session", &data); err != nil {
		return nil, err
	}
	if data.Session == nil || data.Session.Subject != rec.GetString("user_id") {
		return nil, fosite.ErrServerError
	}
	return &fosite.Request{
		ID: rec.GetString("grant_id"), Client: client, RequestedAt: data.At, Form: data.Form,
		RequestedScope: data.RequestedScopes, GrantedScope: data.GrantedScopes, RequestedAudience: data.RequestedAudience,
		GrantedAudience: data.GrantedAudience, Session: data.Session,
	}, nil
}

func (s storage) read(ctx context.Context, name, signature string, inactive error) (fosite.Requester, error) {
	rec, err := s.find(name, signature)
	if err != nil {
		return nil, err
	}
	if !rec.GetDateTime("expires_at").Time().After(time.Now()) {
		return nil, fosite.ErrNotFound
	}
	r, err := s.hydrate(ctx, rec)
	if err != nil {
		return nil, err
	}
	if rec.GetBool("inactive") {
		return r, inactive
	}
	return r, nil
}

func (s storage) invalidate(name, signature string) error {
	rec, err := s.find(name, signature)
	if err != nil {
		return err
	}
	rec.Set("inactive", true)
	return s.app.Save(rec)
}

func (s storage) delete(name, signature string) error {
	rec, err := s.find(name, signature)
	if errors.Is(err, fosite.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.app.Delete(rec)
}

func (s storage) revoke(name, grantID string) error {
	if grantID == "" || !strings.HasPrefix(name, "ll_oauth_") {
		return fosite.ErrInvalidRequest
	}
	_, err := s.app.DB().NewQuery(fmt.Sprintf("UPDATE %s SET inactive = TRUE WHERE grant_id = {:grant} AND inactive = FALSE", name)).
		Bind(dbx.Params{"grant": grantID}).Execute()
	return err
}

func (s storage) CreateAuthorizeCodeSession(_ context.Context, signature string, requester fosite.Requester) error {
	return s.write(codes, signature, requester, fosite.AuthorizeCode)
}

func (s storage) GetAuthorizeCodeSession(ctx context.Context, signature string, _ fosite.Session) (fosite.Requester, error) {
	return s.read(ctx, codes, signature, fosite.ErrInvalidatedAuthorizeCode)
}

func (s storage) InvalidateAuthorizeCodeSession(_ context.Context, signature string) error {
	return s.invalidate(codes, signature)
}

func (s storage) CreateAccessTokenSession(_ context.Context, signature string, requester fosite.Requester) error {
	return s.write(accesses, signature, requester, fosite.AccessToken)
}

func (s storage) GetAccessTokenSession(ctx context.Context, signature string, _ fosite.Session) (fosite.Requester, error) {
	return s.read(ctx, accesses, signature, fosite.ErrNotFound)
}

func (s storage) DeleteAccessTokenSession(_ context.Context, signature string) error {
	return s.delete(accesses, signature)
}

func (s storage) CreateRefreshTokenSession(_ context.Context, signature, _ string, requester fosite.Requester) error {
	return s.write(refreshes, signature, requester, fosite.RefreshToken)
}

func (s storage) GetRefreshTokenSession(ctx context.Context, signature string, _ fosite.Session) (fosite.Requester, error) {
	return s.read(ctx, refreshes, signature, fosite.ErrInactiveToken)
}

func (s storage) DeleteRefreshTokenSession(_ context.Context, signature string) error {
	return s.delete(refreshes, signature)
}

func (s storage) RevokeRefreshToken(_ context.Context, grantID string) error {
	return s.revoke(refreshes, grantID)
}

func (s storage) RevokeAccessToken(_ context.Context, grantID string) error {
	return s.revoke(accesses, grantID)
}

func (s storage) RotateRefreshToken(ctx context.Context, grantID, _ string) error {
	return s.revokeFamily(ctx, grantID)
}

func (s storage) revokeFamily(ctx context.Context, grantID string) error {
	if err := s.RevokeRefreshToken(ctx, grantID); err != nil {
		return err
	}
	return s.RevokeAccessToken(ctx, grantID)
}

func (s storage) GetPKCERequestSession(ctx context.Context, signature string, _ fosite.Session) (fosite.Requester, error) {
	return s.read(ctx, challenges, signature, fosite.ErrNotFound)
}

func (s storage) CreatePKCERequestSession(_ context.Context, signature string, requester fosite.Requester) error {
	return s.write(challenges, signature, requester, fosite.AuthorizeCode)
}

// DeletePKCERequestSession spends the challenge. The row stays until it expires
// so a replayed code can prove it holds the original verifier.
func (s storage) DeletePKCERequestSession(_ context.Context, signature string) error {
	err := s.invalidate(challenges, signature)
	if errors.Is(err, fosite.ErrNotFound) {
		return nil
	}
	return err
}

func (s storage) spentChallenge(ctx context.Context, signature string) string {
	rec, err := s.find(challenges, signature)
	if err != nil {
		return ""
	}
	req, err := s.hydrate(ctx, rec)
	if err != nil {
		return ""
	}
	return req.GetRequestForm().Get("code_challenge")
}
