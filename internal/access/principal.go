package access

import (
	"context"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

// ActorKind identifies the explicit actor class carried by a Principal.
// Every authorization decision fails closed on unknown or empty kinds.
type ActorKind string

const (
	// ActorStaff is an interactive staff user backed by the "users" auth collection.
	ActorStaff ActorKind = "staff"

	// ActorCustomer is an external customer portal account backed by "customer_portal_accounts".
	ActorCustomer ActorKind = "customer"

	// ActorEmployee is an external employee portal account backed by "employee_portal_accounts".
	ActorEmployee ActorKind = "employee"

	// ActorAPIKey is a tenant-scoped machine credential (v1 REST / API-key MCP, Phase 4 item 50).
	ActorAPIKey ActorKind = "key"

	// ActorIntegration is a delegated integration/OAuth/webhook actor (Phase 4 items 51 & 53).
	ActorIntegration ActorKind = "integration"

	// ActorWorker is an internal durable job or scheduled worker actor (Phase 4 item 52).
	ActorWorker ActorKind = "worker"
)

// IsValid reports whether k is one of the six defined application actor kinds.
func (k ActorKind) IsValid() bool {
	switch k {
	case ActorStaff, ActorCustomer, ActorEmployee, ActorAPIKey, ActorIntegration, ActorWorker:
		return true
	default:
		return false
	}
}

// IsInteractive reports whether k represents a PocketBase-authenticated human audience.
func (k ActorKind) IsInteractive() bool {
	return k == ActorStaff || k == ActorCustomer || k == ActorEmployee
}

// IsPortal reports whether k represents one of the two external portal audiences.
func (k ActorKind) IsPortal() bool {
	return k == ActorCustomer || k == ActorEmployee
}

// PortalAudience returns the corresponding auth.PortalAudience for portal actor kinds.
func (k ActorKind) PortalAudience() (auth.PortalAudience, bool) {
	switch k {
	case ActorCustomer:
		return auth.AudienceCustomer, true
	case ActorEmployee:
		return auth.AudienceEmployee, true
	default:
		return "", false
	}
}

// Principal is the typed, fail-closed actor context used across LineLedger's
// Go services and HTTP handlers (migration plan item 13).
//
// Zero-value or manually fabricated Principals have liveVerified=false and are
// rejected by every authorization check. Interactive principals are resolved
// strictly from live PocketBase auth records; non-interactive principals (key,
// integration, worker) are constructed only through validated helpers/interfaces.
type Principal struct {
	AuditRequest audit.RequestDetails
	Kind         ActorKind
	ActorID      string
	Collection   string
	Email        string
	Name         string
	SiteAdmin    bool
	CompanyID    string
	CompanySlug  string
	Role         auth.CompanyRole
	Sections     []auth.Section
	ContactRef   string
	Scopes       []string
	JobName      string
	LeaseToken   string

	// PasswordSessionCompanyID is set only for an employee-portal token issued
	// by the password sign-in route. That session may open only this company;
	// emailed-code sessions leave it empty and keep multi-company access.
	PasswordSessionCompanyID string

	// PeriodLock decides whether one interactive request may write a date in
	// the company's closed period. API keys, AI apps and workers never have it.
	PeriodLock func(app core.App, company *core.Record, role auth.CompanyRole, date string) error

	// TwoFactorEnrolled is true once the staff account has completed the
	// native password-then-OTP sign-in. Companies that require two-factor ask
	// owners and admins for it before any company route runs.
	TwoFactorEnrolled bool

	liveVerified bool
}

// PeriodLockKey is where an authorized company record carries the request's
// closed-period decision, bound to the transaction it was loaded in.
const PeriodLockKey = "@periodLock"

// IsVerified reports whether p was constructed through live verification and
// carries a valid actor kind and non-empty identifier.
func (p *Principal) IsVerified() bool {
	return p != nil && p.liveVerified && p.Kind.IsValid() && strings.TrimSpace(p.ActorID) != ""
}

// IsStaff reports whether p is a verified interactive staff principal.
func (p *Principal) IsStaff() bool {
	return p.IsVerified() && p.Kind == ActorStaff
}

// IsCustomer reports whether p is a verified customer portal principal.
func (p *Principal) IsCustomer() bool {
	return p.IsVerified() && p.Kind == ActorCustomer
}

// IsEmployee reports whether p is a verified employee portal principal.
func (p *Principal) IsEmployee() bool {
	return p.IsVerified() && p.Kind == ActorEmployee
}

// IsPortal reports whether p is a verified customer or employee portal principal.
func (p *Principal) IsPortal() bool {
	return p.IsVerified() && p.Kind.IsPortal()
}

// IsSiteAdmin reports whether p is a verified staff principal with site_admin=true.
func (p *Principal) IsSiteAdmin() bool {
	return p.IsStaff() && p.SiteAdmin
}

// HasCompany reports whether p is explicitly bound to a tenant company ID.
func (p *Principal) HasCompany() bool {
	return p.IsVerified() && p.CompanyID != ""
}

// MatchesCompany reports whether p is bound to companyID.
func (p *Principal) MatchesCompany(companyID string) bool {
	return p.HasCompany() && companyID != "" && p.CompanyID == companyID
}

// HasRoleAtLeast reports whether a company-scoped staff principal holds at least min.
func (p *Principal) HasRoleAtLeast(min auth.CompanyRole) bool {
	if !p.IsStaff() || !p.HasCompany() || !min.IsValid() || !p.Role.IsValid() {
		return false
	}
	return p.Role.IsAtLeast(min)
}

// HasPermission reports whether a company-scoped staff principal holds perm.
func (p *Principal) HasPermission(perm auth.CompanyPermission) bool {
	if !p.IsStaff() || !p.HasCompany() || !p.Role.IsValid() {
		return false
	}
	return p.Role.HasPermission(perm)
}

// CanAccessSection reports whether a company-scoped staff principal holds section.
func (p *Principal) CanAccessSection(section auth.Section) bool {
	if !p.IsStaff() || !p.HasCompany() || !section.IsValid() {
		return false
	}
	if p.Role == auth.RoleOwner {
		return true
	}
	return slices.Contains(p.Sections, section)
}

// HasScope checks a "{domain}:{action}" or "{resource}:{action}" scope on a
// key or integration principal. Fails closed on empty/unknown scopes or other
// actor kinds. Write scopes imply the matching read scope, and coarse domain
// grants satisfy resources in that domain (matching app/Enums/ApiAbility.php
// and app/Enums/ApiResource.php).
func (p *Principal) HasScope(required string) bool {
	if !p.IsVerified() || (p.Kind != ActorAPIKey && p.Kind != ActorIntegration) {
		return false
	}
	reqTarget, reqAction, ok := parseScope(required)
	if !ok {
		return false
	}
	if len(p.Scopes) == 0 {
		return false
	}

	reqDomain := resourceDomain(reqTarget)

	for _, raw := range p.Scopes {
		if raw == "*" {
			return true
		}
		grantTarget, grantAction, ok := parseScope(raw)
		if !ok {
			continue
		}
		if !actionSatisfies(grantAction, reqAction) {
			continue
		}
		if grantTarget == reqTarget || (reqDomain != "" && grantTarget == reqDomain) {
			return true
		}
	}

	return false
}

func (p *Principal) clone() *Principal {
	if p == nil {
		return nil
	}
	cp := *p
	if len(p.Sections) > 0 {
		cp.Sections = slices.Clone(p.Sections)
	}
	if len(p.Scopes) > 0 {
		cp.Scopes = slices.Clone(p.Scopes)
	}
	return &cp
}

// ---------------------------------------------------------------------------
// Distinct narrow interfaces for future non-interactive actors (Phase 4)
// ---------------------------------------------------------------------------

// APIKeyAuthenticator resolves a tenant-scoped v1/MCP API key (Phase 4 item 50)
// into a verified ActorAPIKey Principal.
type APIKeyAuthenticator interface {
	AuthenticateAPIKey(ctx context.Context, app core.App, rawKey string) (*Principal, error)
}

// IntegrationAuthenticator resolves a delegated integration or MCP OAuth token
// (Phase 4 items 51 & 53) into a verified ActorIntegration Principal bound to
// the requested company slug.
type IntegrationAuthenticator interface {
	AuthenticateIntegration(ctx context.Context, app core.App, token, companySlug string) (*Principal, error)
}

// WorkerAuthorizer resolves a leased background job execution (Phase 4 item 52)
// into a verified ActorWorker Principal bound to a specific job lease and tenant.
type WorkerAuthorizer interface {
	AuthorizeWorker(ctx context.Context, app core.App, jobName, leaseToken, companyID string) (*Principal, error)
}

// NewAPIKeyPrincipal validates the target company is live and active in app and
// returns a verified ActorAPIKey Principal for Phase 4 API-key authenticators.
func NewAPIKeyPrincipal(app core.App, keyID, companyID string, scopes []string) (*Principal, error) {
	if app == nil || strings.TrimSpace(keyID) == "" || strings.TrimSpace(companyID) == "" {
		return nil, ErrInvalidActor
	}
	company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
	if err != nil || !auth.IsCompanyActive(company) {
		return nil, ErrAccessDenied
	}
	return &Principal{
		Kind:         ActorAPIKey,
		ActorID:      strings.TrimSpace(keyID),
		CompanyID:    company.Id,
		CompanySlug:  company.GetString("slug"),
		Scopes:       normalizeScopes(scopes),
		liveVerified: true,
	}, nil
}

// NewIntegrationPrincipal validates the target company is live and active in app
// and returns a verified ActorIntegration Principal for Phase 4 OAuth/webhook adapters.
func NewIntegrationPrincipal(app core.App, integrationID, companyID string, scopes []string) (*Principal, error) {
	if app == nil || strings.TrimSpace(integrationID) == "" || strings.TrimSpace(companyID) == "" {
		return nil, ErrInvalidActor
	}
	company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
	if err != nil || !auth.IsCompanyActive(company) {
		return nil, ErrAccessDenied
	}
	return &Principal{
		Kind:         ActorIntegration,
		ActorID:      strings.TrimSpace(integrationID),
		CompanyID:    company.Id,
		CompanySlug:  company.GetString("slug"),
		Scopes:       normalizeScopes(scopes),
		liveVerified: true,
	}, nil
}

// NewWorkerPrincipal validates the job lease metadata and (when companyID is set)
// that the target company is live and active in app, returning a verified
// ActorWorker Principal for Phase 4 durable job runners.
func NewWorkerPrincipal(app core.App, jobName, leaseToken, companyID string) (*Principal, error) {
	jobName = strings.TrimSpace(jobName)
	leaseToken = strings.TrimSpace(leaseToken)
	companyID = strings.TrimSpace(companyID)
	if app == nil || jobName == "" || leaseToken == "" {
		return nil, ErrInvalidActor
	}

	var companySlug string
	if companyID != "" {
		company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
		if err != nil || !auth.IsCompanyActive(company) {
			return nil, ErrAccessDenied
		}
		companyID = company.Id
		companySlug = company.GetString("slug")
	}

	return &Principal{
		Kind:         ActorWorker,
		ActorID:      jobName + ":" + leaseToken,
		CompanyID:    companyID,
		CompanySlug:  companySlug,
		JobName:      jobName,
		LeaseToken:   leaseToken,
		liveVerified: true,
	}, nil
}

func normalizeScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]string, 0, len(scopes))
	seen := make(map[string]struct{}, len(scopes))
	for _, raw := range scopes {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func parseScope(scope string) (target, action string, ok bool) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	target, action, found := strings.Cut(scope, ":")
	if !found || target == "" || (action != "read" && action != "write") {
		return "", "", false
	}
	return target, action, true
}

func actionSatisfies(grantAction, reqAction string) bool {
	if grantAction == reqAction {
		return true
	}
	return grantAction == "write" && reqAction == "read"
}

// resourceDomain mirrors app/Enums/ApiResource.php::domain().
func resourceDomain(resource string) string {
	switch resource {
	case "customers", "sales-orders", "invoices", "receipts", "credit-memos":
		return "sales"
	case "vendors", "employees", "bills", "bill-payments":
		return "purchases"
	case "cheques", "deposits", "transfers", "bank-reconciliations":
		return "banking"
	case "accounts", "journal-entries", "assets", "asset-categories":
		return "accounting"
	case "items", "stock-adjustments":
		return "inventory"
	case "tax-codes", "tax-agencies", "tax-returns", "tax-return-payments":
		return "tax"
	case "payment-terms", "payment-methods":
		return "settings"
	default:
		return ""
	}
}
