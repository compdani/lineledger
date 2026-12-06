package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/ory/fosite"
	"github.com/ory/fosite/compose"
	"github.com/ory/fosite/handler/oauth2"
)

const (
	QAPath      = "/mcp/business"
	ActionsPath = "/mcp/business-actions"
	readScope   = "mcp:read"
	writeScope  = "mcp:write"
	consents    = "ll_oauth_consents"
)

type Service struct {
	policy       *access.Access
	registration addressLimiter
}

func New(policy *access.Access) *Service {
	return &Service{policy: policy}
}

func (s *Service) provider(app core.App) (fosite.OAuth2Provider, oauth2.CoreStrategy, error) {
	key, err := app.FindRecordById(keys, "mcpoauthsecret0")
	if err != nil {
		return nil, nil, err
	}
	secret, err := hex.DecodeString(key.GetString("secret"))
	if err != nil || len(secret) != 32 {
		return nil, nil, fosite.ErrServerError
	}
	// Laravel Passport issues a ten-minute code and fifteen-day access token
	// (AppServiceProvider). This port keeps the shorter five-minute code and
	// fifteen-minute access token: matching Passport's longer windows would
	// weaken an existing safeguard. Refresh stays at Passport's thirty days.
	config := &fosite.Config{
		GlobalSecret: secret, EnforcePKCE: true,
		AuthorizeCodeLifespan: 5 * time.Minute, AccessTokenLifespan: 15 * time.Minute, RefreshTokenLifespan: 30 * 24 * time.Hour,
		RefreshTokenScopes: []string{readScope, writeScope},
	}
	strategy := compose.NewOAuth2HMACStrategy(config)
	provider := compose.Compose(config, storage{app}, strategy,
		compose.OAuth2AuthorizeExplicitFactory,
		compose.OAuth2RefreshTokenGrantFactory,
		compose.OAuth2PKCEFactory)
	return provider, strategy, nil
}

func issuer(app core.App) string {
	u, err := url.Parse(app.Settings().Meta.AppURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func ValidRequestSite(r *http.Request, app core.App) bool {
	base, err := url.Parse(issuer(app))
	if err != nil || base.Host == "" || !strings.EqualFold(base.Host, r.Host) {
		return false
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 0 || (len(origins) == 1 && origins[0] == issuer(app))
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func resourceScope(raw, issuer string) (slug, scope string) {
	if issuer == "" || !strings.HasPrefix(raw, issuer+"/") {
		return "", ""
	}
	path := strings.TrimPrefix(raw, issuer)
	for _, prefix := range []string{QAPath, ActionsPath} {
		if slug, ok := strings.CutPrefix(path, prefix+"/"); ok && len(slug) <= 120 && slugPattern.MatchString(slug) {
			if prefix == ActionsPath {
				return slug, writeScope
			}
			return slug, readScope
		}
	}
	return "", ""
}

func MetadataPath(resourcePath string) string {
	return "/.well-known/oauth-protected-resource" + resourcePath
}

func MetadataURL(app core.App, resourcePath string) string {
	base := issuer(app)
	if slug, _ := resourceScope(base+resourcePath, base); slug == "" {
		return ""
	}
	return base + MetadataPath(resourcePath)
}

func (s *Service) Authenticate(ctx context.Context, app core.App, token, path string) (*access.AuthorizedTenant, string, error) {
	if !validToken(token) {
		return nil, "", access.ErrUnauthenticated
	}
	resource := issuer(app) + path
	slug, scope := resourceScope(resource, issuer(app))
	if slug == "" {
		return nil, "", access.ErrUnauthenticated
	}
	_, strategy, err := s.provider(app)
	if err != nil {
		return nil, "", access.ErrUnauthenticated
	}
	st := storage{app}
	r, err := st.GetAccessTokenSession(ctx, strategy.AccessTokenSignature(ctx, token), nil)
	if err != nil || strategy.ValidateAccessToken(ctx, r, token) != nil || !r.GetGrantedScopes().Has(scope) {
		return nil, "", access.ErrUnauthenticated
	}
	tenant, err := s.liveTenant(app, r.GetSession(), resource)
	if err != nil || tenant.Company.GetString("slug") != slug {
		return nil, "", access.ErrUnauthenticated
	}
	return tenant, r.GetID(), nil
}

func (s *Service) liveTenant(app core.App, bound fosite.Session, resource string) (*access.AuthorizedTenant, error) {
	session, ok := bound.(*session)
	if !ok || session.Subject == "" || session.Resource != resource {
		return nil, access.ErrUnauthenticated
	}
	slug, _ := resourceScope(resource, issuer(app))
	if slug == "" {
		return nil, access.ErrUnauthenticated
	}
	user, err := app.FindRecordById(auth.CollectionUsers, session.Subject)
	if err != nil || subtle.ConstantTimeCompare([]byte(hash(user.TokenKey())), []byte(session.TokenKeyHash)) != 1 {
		return nil, access.ErrUnauthenticated
	}
	actor, err := s.policy.ResolvePrincipal(app, user)
	if err != nil {
		return nil, err
	}
	tenant, err := s.policy.AuthorizeCompanyBySlug(app, actor, slug, access.CompanyAuthOptions{})
	if err != nil || tenant.Company.Id != session.Company || tenant.Membership.Id != session.Membership ||
		string(tenant.Principal.Role) != session.Role {
		return nil, access.ErrUnauthenticated
	}
	return tenant, nil
}

// The token formats have a single delimiter and are generated by Fosite.
func validToken(raw string) bool {
	return len(raw) >= 40 && len(raw) <= 256 && strings.Count(raw, ".") == 1 &&
		!strings.ContainsAny(raw, " \t\n\r")
}

func randomOpaque() string {
	var random [32]byte
	_, _ = rand.Read(random[:])
	return base64.RawURLEncoding.EncodeToString(random[:])
}

func bearer(r *http.Request) string {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(r.Header.Values("Authorization")) != 1 || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return value
}

func (s *Service) staff(app core.App, r *http.Request) (*core.Record, *access.Principal, error) {
	raw := bearer(r)
	if raw == "" || len(raw) > 8192 {
		return nil, nil, access.ErrUnauthenticated
	}
	user, err := app.FindAuthRecordByToken(raw, core.TokenTypeAuth)
	if err != nil {
		return nil, nil, access.ErrUnauthenticated
	}
	p, err := s.policy.ResolvePrincipal(app, user)
	if err != nil || !p.IsStaff() {
		return nil, nil, access.ErrUnauthenticated
	}
	return user, p, nil
}

func (s *Service) authorizeRequest(ctx context.Context, app core.App, query url.Values) (fosite.OAuth2Provider, fosite.AuthorizeRequester, string, error) {
	for _, values := range query {
		if len(values) != 1 {
			return nil, nil, "", fosite.ErrInvalidRequest
		}
	}
	resource := query.Get("resource")
	slug, scope := resourceScope(resource, issuer(app))
	if slug == "" {
		return nil, nil, "", fosite.ErrInvalidRequest
	}
	pkce := query.Get("code_challenge")
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(pkce)
	if err != nil || len(decoded) != 32 || query.Get("code_challenge_method") != "S256" || query.Get("response_type") != "code" {
		return nil, nil, "", fosite.ErrInvalidRequest
	}
	requestedScope := query.Get("scope")
	if requestedScope != "" && requestedScope != scope {
		return nil, nil, "", fosite.ErrInvalidScope
	}
	client, err := (storage{app}).GetClient(ctx, query.Get("client_id"))
	if err != nil {
		return nil, nil, "", fosite.ErrInvalidClient
	}
	if redirect := query.Get("redirect_uri"); !validRedirect(redirect, redirectOrigins(issuer(app))) || !slices.Contains(client.GetRedirectURIs(), redirect) {
		return nil, nil, "", fosite.ErrInvalidRequest
	}
	for _, field := range []string{"request", "request_uri", "audience", "response_mode"} {
		if query.Has(field) {
			return nil, nil, "", fosite.ErrInvalidRequest
		}
	}
	canonical := make(url.Values)
	for _, field := range []string{"client_id", "redirect_uri", "response_type", "state", "code_challenge", "code_challenge_method", "resource"} {
		canonical.Set(field, query.Get(field))
	}
	canonical.Set("scope", scope)
	req := (&http.Request{Method: http.MethodGet, URL: &url.URL{RawQuery: canonical.Encode()}}).WithContext(ctx)
	provider, _, err := s.provider(app)
	if err != nil {
		return nil, nil, "", err
	}
	authorize, err := provider.NewAuthorizeRequest(ctx, req)
	return provider, authorize, slug, err
}

func isInvalidGrant(err error) bool {
	return errors.Is(err, fosite.ErrInvalidGrant) || errors.Is(err, fosite.ErrInvalidatedAuthorizeCode) ||
		errors.Is(err, fosite.ErrInactiveToken) || errors.Is(err, fosite.ErrNotFound)
}
