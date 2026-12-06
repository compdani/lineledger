package access

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

// Access provides fail-closed live authentication resolution, tenant/membership/
// section/portal authorization, PocketBase request guards, and /api/lineledger/me.
type Access struct {
	opts Options
}

// New constructs an Access service with the provided options (or DefaultOptions
// when omitted).
func New(opts ...Options) *Access {
	return &Access{
		opts: normalizeOptions(opts...),
	}
}

// Options returns a copy of the active policy options.
func (a *Access) Options() Options {
	if a == nil {
		return DefaultOptions()
	}
	cp := a.opts
	if len(a.opts.RequiredLegalDocs) > 0 {
		cp.RequiredLegalDocs = slices.Clone(a.opts.RequiredLegalDocs)
	}
	return cp
}

// CompanyAuthOptions controls live tenant authorization requirements.
// All unspecified restrictions fail closed by default:
//   - AllowedAudiences defaults to [ActorStaff] when empty.
//   - Staff legal acceptance is required unless AllowPendingLegal is true.
//   - Company setup_completed_at is required unless AllowIncompleteSetup is true.
//   - Maintenance mode blocks non-site-admin actors unless AllowDuringMaintenance is true.
type CompanyAuthOptions struct {
	// AllowedAudiences restricts which ActorKind values may authorize on this route.
	// Empty defaults to [ActorStaff].
	AllowedAudiences []ActorKind

	// MinRole requires a staff member to hold at least this company role.
	MinRole auth.CompanyRole

	// RequiredPermission requires a staff member to hold this company permission.
	RequiredPermission auth.CompanyPermission

	// AnySection grants access when the staff member has at least one enabled
	// section in this slice (matches EnsureSectionAccess for shared routes like recurring.*).
	AnySection []auth.Section

	// AllSections requires every section in this slice to be both enabled and granted.
	AllSections []auth.Section

	// RequiredScopes requires an ActorAPIKey or ActorIntegration principal to hold
	// every listed scope.
	RequiredScopes []string

	// AllowPendingLegal exempts a staff route (such as legal acceptance or
	// edit-lock release) from the current legal document check.
	AllowPendingLegal bool

	// AllowIncompleteSetup exempts onboarding/setup routes from requiring
	// companies.setup_completed_at != ''.
	AllowIncompleteSetup bool

	// AllowDuringMaintenance permits non-site-admin access while maintenance_mode is on.
	AllowDuringMaintenance bool
}

// AuthorizedTenant is the live-verified result of tenant authorization.
type AuthorizedTenant struct {
	Principal  *Principal
	Company    *core.Record
	Membership *core.Record // non-nil only for ActorStaff
	PortalLink *core.Record // non-nil only for ActorCustomer / ActorEmployee
}

// AuthenticateRequest resolves the live interactive Principal from PocketBase's
// native request authentication state (e.Auth), always reloading the underlying
// auth record from app so revocations and deactivations apply immediately.
//
// PocketBase _superusers are rejected with ErrAudienceForbidden so operator
// accounts never assume application roles.
func (a *Access) AuthenticateRequest(app core.App, e *core.RequestEvent) (*Principal, error) {
	if e == nil || e.Auth == nil {
		return nil, ErrUnauthenticated
	}
	if app == nil {
		app = e.App
	}
	principal, err := a.ResolvePrincipal(app, e.Auth)
	if err != nil {
		return nil, err
	}
	principal.SetAuditRequest(e)
	if principal.IsPortal() {
		boundCompany, err := auth.PortalPasswordSessionCompany(
			app, rawBearerToken(e), principal.ActorID, time.Now().UTC())
		if err != nil {
			return nil, ErrUnauthenticated
		}
		principal.PasswordSessionCompanyID = boundCompany
	}
	if decide, ok := e.Get(PeriodLockKey).(func(core.App, *core.Record, auth.CompanyRole, string) error); ok && principal.IsStaff() {
		principal.PeriodLock = decide
	}
	return principal, nil
}

func rawBearerToken(e *core.RequestEvent) string {
	if e == nil || e.Request == nil {
		return ""
	}
	value := strings.TrimSpace(e.Request.Header.Get("Authorization"))
	if scheme, rest, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(rest)
	}
	return value
}

// ResolvePrincipal reloads authRecord live from app and verifies audience-specific
// eligibility before returning a verified Principal.
func (a *Access) ResolvePrincipal(app core.App, authRecord *core.Record) (*Principal, error) {
	if app == nil || authRecord == nil || authRecord.Collection() == nil {
		return nil, ErrUnauthenticated
	}

	colName := authRecord.Collection().Name
	switch colName {
	case auth.CollectionUsers:
		liveUser, err := app.FindRecordById(auth.CollectionUsers, authRecord.Id)
		if err != nil {
			return nil, ErrUnauthenticated
		}
		if !auth.IsStaffEligible(liveUser) {
			return nil, ErrAccountIneligible
		}
		return &Principal{
			Kind:              ActorStaff,
			ActorID:           liveUser.Id,
			Collection:        auth.CollectionUsers,
			Email:             liveUser.Email(),
			Name:              liveUser.GetString("name"),
			SiteAdmin:         liveUser.GetBool("site_admin"),
			TwoFactorEnrolled: !liveUser.GetDateTime("two_factor_enrolled_at").IsZero(),
			liveVerified:      true,
		}, nil

	case auth.CollectionCustomerPortal, auth.CollectionEmployeePortal:
		audience, ok := auth.PortalAudienceForCollection(colName)
		if !ok {
			return nil, ErrAudienceForbidden
		}
		liveAccount, err := app.FindRecordById(colName, authRecord.Id)
		if err != nil {
			return nil, ErrUnauthenticated
		}
		if !liveAccount.Verified() {
			return nil, ErrAccountIneligible
		}
		eligible, err := auth.IsPortalAccountEligible(app, audience, liveAccount)
		if err != nil {
			return nil, err
		}
		if !eligible {
			return nil, ErrAccountIneligible
		}

		kind := ActorCustomer
		if audience == auth.AudienceEmployee {
			kind = ActorEmployee
		}
		return &Principal{
			Kind:         kind,
			ActorID:      liveAccount.Id,
			Collection:   colName,
			Email:        liveAccount.Email(),
			Name:         liveAccount.GetString("name"),
			liveVerified: true,
		}, nil

	default:
		// Reject _superusers and any unknown auth collection from application roles.
		return nil, ErrAudienceForbidden
	}
}

// AuthorizeSiteAdmin reloads the live staff user from app and verifies they are
// an eligible application site administrator. PocketBase _superusers and portal
// accounts are always rejected.
func (a *Access) AuthorizeSiteAdmin(app core.App, p *Principal) (*Principal, error) {
	if app == nil || !p.IsVerified() {
		return nil, ErrInvalidActor
	}
	if p.Kind != ActorStaff {
		return nil, ErrAudienceForbidden
	}

	liveUser, err := app.FindRecordById(auth.CollectionUsers, p.ActorID)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	if !auth.IsStaffEligible(liveUser) {
		return nil, ErrAccountIneligible
	}
	if !liveUser.GetBool("site_admin") {
		return nil, ErrPermissionDenied
	}

	return &Principal{
		Kind:         ActorStaff,
		ActorID:      liveUser.Id,
		Collection:   auth.CollectionUsers,
		Email:        liveUser.Email(),
		Name:         liveUser.GetString("name"),
		SiteAdmin:    true,
		liveVerified: true,
	}, nil
}

// AuthorizeStaffOnboarding reloads the live staff user and checks maintenance
// mode and current legal acceptance for an operation that does not yet have a
// company, such as company creation and its setup options. Portal audiences and
// PocketBase _superusers are always rejected. Company setup completion and
// membership are deliberately not required.
func (a *Access) AuthorizeStaffOnboarding(app core.App, p *Principal) (*Principal, error) {
	if app == nil || !p.IsVerified() {
		return nil, ErrInvalidActor
	}
	if p.Kind != ActorStaff {
		return nil, ErrAudienceForbidden
	}
	liveStaff, err := a.reloadEligibleStaff(app, p.ActorID)
	if err != nil {
		return nil, err
	}
	if err := a.checkMaintenance(app, liveStaff.SiteAdmin, false); err != nil {
		return nil, err
	}
	if err := a.checkStaffLegal(app, liveStaff.ActorID, false); err != nil {
		return nil, err
	}
	return liveStaff, nil
}

// AuthorizeCompanyBySlug authorizes p against the company identified by slug,
// reloading all account, company, membership/portal-link, legal, setup,
// maintenance, and section state live from app before any business lookup.
func (a *Access) AuthorizeCompanyBySlug(app core.App, p *Principal, slug string, opts CompanyAuthOptions) (*AuthorizedTenant, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, ErrAccessDenied
	}
	return a.authorizeCompany(app, p, func(lookupApp core.App) (*core.Record, error) {
		return lookupApp.FindFirstRecordByFilter(
			auth.CollectionCompanies,
			"slug = {:slug}",
			dbx.Params{"slug": slug},
		)
	}, opts)
}

// AuthorizeCompanyByID authorizes p against the company identified by companyID.
func (a *Access) AuthorizeCompanyByID(app core.App, p *Principal, companyID string, opts CompanyAuthOptions) (*AuthorizedTenant, error) {
	companyID = strings.TrimSpace(companyID)
	if companyID == "" {
		return nil, ErrAccessDenied
	}
	return a.authorizeCompany(app, p, func(lookupApp core.App) (*core.Record, error) {
		return lookupApp.FindRecordById(auth.CollectionCompanies, companyID)
	}, opts)
}

// AuthorizeInTx reloads live authorization inside a mutating database
// transaction (app.RunInTransaction), ensuring concurrent membership revocation,
// role changes, account deactivation, or company deletion stop the write.
func (a *Access) AuthorizeInTx(txApp core.App, p *Principal, companyID string, opts CompanyAuthOptions) (*AuthorizedTenant, error) {
	return a.AuthorizeCompanyByID(txApp, p, companyID, opts)
}

// AuthorizeSection is a convenience guard for staff routes that require active
// company membership, completed setup, current legal acceptance, and access to
// one enabled section.
func (a *Access) AuthorizeSection(app core.App, p *Principal, companySlug string, section auth.Section) (*AuthorizedTenant, error) {
	if !section.IsValid() {
		return nil, ErrSectionForbidden
	}
	return a.AuthorizeCompanyBySlug(app, p, companySlug, CompanyAuthOptions{
		AllowedAudiences: []ActorKind{ActorStaff},
		AllSections:      []auth.Section{section},
	})
}

// AuthorizeCombinedReport verifies that staff principal p has live active
// membership, completed setup, current legal acceptance, and every requested
// section (defaulting to SectionReports when omitted) enabled and granted in
// EVERY constituent company before combined-report aggregation.
//
// If any constituent company is missing, inactive, soft-deleted, or lacks active
// membership, this fails closed with uniform ErrAccessDenied without revealing
// which foreign company ID exists.
func (a *Access) AuthorizeCombinedReport(
	app core.App,
	p *Principal,
	companyIDs []string,
	requiredSections ...auth.Section,
) ([]*AuthorizedTenant, error) {
	if app == nil || !p.IsVerified() {
		return nil, ErrInvalidActor
	}
	if p.Kind != ActorStaff {
		return nil, ErrAudienceForbidden
	}
	if len(companyIDs) == 0 {
		return nil, ErrAccessDenied
	}

	sections := requiredSections
	if len(sections) == 0 {
		sections = []auth.Section{auth.SectionReports}
	}
	for _, s := range sections {
		if !s.IsValid() {
			return nil, ErrSectionForbidden
		}
	}

	// Reload staff account and enforce global staff gates once before touching companies.
	liveStaff, err := a.reloadEligibleStaff(app, p.ActorID)
	if err != nil {
		return nil, err
	}
	if err := a.checkMaintenance(app, liveStaff.SiteAdmin, false); err != nil {
		return nil, err
	}
	if err := a.checkStaffLegal(app, liveStaff.ActorID, false); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(companyIDs))
	uniqueIDs := make([]string, 0, len(companyIDs))
	for _, raw := range companyIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, ErrAccessDenied
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}

	// Phase 1: verify active membership across ALL constituent companies first so
	// an attacker cannot distinguish a nonexistent company ID from an unauthorized
	// company via section/setup error codes.
	type candidate struct {
		company    *core.Record
		membership *core.Record
	}
	candidates := make([]candidate, 0, len(uniqueIDs))
	for _, companyID := range uniqueIDs {
		company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
		if err != nil || !auth.IsCompanyActive(company) {
			return nil, ErrAccessDenied
		}
		membership, err := findLiveMembership(app, company.Id, liveStaff.ActorID)
		if err != nil {
			if errors.Is(err, auth.ErrMembershipNotFound) {
				return nil, ErrAccessDenied
			}
			return nil, err
		}
		candidates = append(candidates, candidate{company: company, membership: membership})
	}

	// Phase 2: now that active membership in every constituent company is proven,
	// verify completed setup and every requested section.
	tenants := make([]*AuthorizedTenant, 0, len(candidates))
	for _, c := range candidates {
		if c.company.GetDateTime("setup_completed_at").IsZero() {
			return nil, ErrCompanySetupIncomplete
		}
		for _, sec := range sections {
			enabled, err := SectionEnabled(app, c.company, sec)
			if err != nil {
				return nil, err
			}
			if !enabled {
				return nil, ErrSectionDisabled
			}
			if !auth.CanAccessSection(c.membership, sec) {
				return nil, ErrSectionForbidden
			}
		}

		scoped := liveStaff.clone()
		scoped.CompanyID = c.company.Id
		scoped.CompanySlug = c.company.GetString("slug")
		scoped.Role = auth.CompanyRole(c.membership.GetString("role"))
		scoped.Sections = auth.EffectiveSections(scoped.Role, c.membership.GetStringSlice("sections"))

		tenants = append(tenants, &AuthorizedTenant{
			Principal:  scoped,
			Company:    c.company,
			Membership: c.membership,
		})
	}

	return tenants, nil
}

// LoadCompanyScopedRecord fetches a record by ID from collectionName strictly
// within an already-authorized tenant. Missing records and records belonging to
// any other company return the exact same ErrCrossTenantRecord (404) so callers
// can never probe cross-tenant IDs.
func (a *Access) LoadCompanyScopedRecord(
	app core.App,
	tenant *AuthorizedTenant,
	collectionName string,
	recordID string,
	companyField string,
) (*core.Record, error) {
	if app == nil || tenant == nil || tenant.Company == nil || !tenant.Principal.MatchesCompany(tenant.Company.Id) {
		return nil, ErrInvalidActor
	}
	if strings.TrimSpace(collectionName) == "" || strings.TrimSpace(recordID) == "" || strings.TrimSpace(companyField) == "" {
		return nil, ErrCrossTenantRecord
	}

	rec, err := app.FindRecordById(collectionName, recordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrCrossTenantRecord
		}
		return nil, err
	}
	if rec.GetString(companyField) != tenant.Company.Id {
		return nil, ErrCrossTenantRecord
	}

	return rec, nil
}

// AllowedCompanies returns the live, deterministic list of companies accessible
// to an interactive principal (staff, customer, or employee).
func (a *Access) AllowedCompanies(app core.App, p *Principal) ([]MeCompany, error) {
	if app == nil || !p.IsVerified() {
		return nil, ErrInvalidActor
	}

	switch p.Kind {
	case ActorStaff:
		type row struct {
			ID   string `db:"id"`
			Slug string `db:"slug"`
			Name string `db:"name"`
			Role string `db:"role"`
		}
		var rows []row
		err := app.DB().NewQuery(`
			SELECT c.id, c.slug, c.name, m.role
			FROM ` + auth.CollectionCompanyMembers + ` m
			INNER JOIN ` + auth.CollectionCompanies + ` c ON c.id = m.company
			WHERE m.user = {:user}
			  AND m.active = 1
			  AND m.revoked_at = ''
			  AND c.active = 1
			  AND c.deleted_at = ''
			ORDER BY LOWER(c.name) ASC, c.slug ASC, c.id ASC
		`).Bind(dbx.Params{"user": p.ActorID}).All(&rows)
		if err != nil {
			return nil, err
		}

		out := make([]MeCompany, 0, len(rows))
		for _, r := range rows {
			if !auth.CompanyRole(r.Role).IsValid() {
				continue
			}
			out = append(out, MeCompany{
				ID:   r.ID,
				Slug: r.Slug,
				Name: r.Name,
				Role: r.Role,
			})
		}
		return out, nil

	case ActorCustomer, ActorEmployee:
		audience, ok := p.Kind.PortalAudience()
		if !ok {
			return nil, ErrAudienceForbidden
		}
		accountField := audience.LinkAccountField()
		type row struct {
			ID   string `db:"id"`
			Slug string `db:"slug"`
			Name string `db:"name"`
		}
		var rows []row
		boundClause := ""
		params := dbx.Params{
			"audience":  string(audience),
			"accountId": p.ActorID,
			"status":    auth.PortalLinkActive,
		}
		if p.PasswordSessionCompanyID != "" {
			boundClause = " AND l.company = {:boundCompany}"
			params["boundCompany"] = p.PasswordSessionCompanyID
		}
		err := app.DB().NewQuery(`
			SELECT c.id, c.slug, c.name
			FROM ` + auth.CollectionPortalContactLinks + ` l
			INNER JOIN ` + auth.CollectionCompanies + ` c ON c.id = l.company
			WHERE l.audience = {:audience}
			  AND l.account_id = {:accountId}
			  AND l.` + accountField + ` = {:accountId}
			  AND l.status = {:status}
			  AND c.active = 1
			  AND c.deleted_at = ''` + boundClause + `
			ORDER BY LOWER(c.name) ASC, c.slug ASC, c.id ASC
		`).Bind(params).All(&rows)
		if err != nil {
			return nil, err
		}

		out := make([]MeCompany, 0, len(rows))
		for _, r := range rows {
			if p.Kind == ActorEmployee {
				company, findErr := app.FindRecordById(auth.CollectionCompanies, r.ID)
				if findErr != nil || !auth.IsCompanyActive(company) {
					continue
				}
				enabled, secErr := SectionEnabled(app, company, auth.SectionPayroll)
				if secErr != nil {
					return nil, secErr
				}
				if !enabled {
					continue
				}
			}
			out = append(out, MeCompany{
				ID:   r.ID,
				Slug: r.Slug,
				Name: r.Name,
				Role: string(audience),
			})
		}
		return out, nil

	default:
		return nil, ErrAudienceForbidden
	}
}

// ---------------------------------------------------------------------------
// Internal authorization pipeline
// ---------------------------------------------------------------------------

func (a *Access) authorizeCompany(
	app core.App,
	p *Principal,
	findCompany func(core.App) (*core.Record, error),
	opts CompanyAuthOptions,
) (*AuthorizedTenant, error) {
	if app == nil || !p.IsVerified() {
		return nil, ErrInvalidActor
	}

	allowed := opts.AllowedAudiences
	if len(allowed) == 0 {
		allowed = []ActorKind{ActorStaff}
	}
	if !slices.Contains(allowed, p.Kind) {
		return nil, ErrAudienceForbidden
	}

	switch p.Kind {
	case ActorStaff:
		return a.authorizeStaffCompany(app, p, findCompany, opts)
	case ActorCustomer, ActorEmployee:
		return a.authorizePortalCompany(app, p, findCompany, opts)
	case ActorAPIKey, ActorIntegration:
		return a.authorizeScopedMachineCompany(app, p, findCompany, opts)
	case ActorWorker:
		return a.authorizeWorkerCompany(app, p, findCompany, opts)
	default:
		return nil, ErrAudienceForbidden
	}
}

func (a *Access) authorizeStaffCompany(
	app core.App,
	p *Principal,
	findCompany func(core.App) (*core.Record, error),
	opts CompanyAuthOptions,
) (*AuthorizedTenant, error) {
	// Reload live staff record before touching tenant records.
	liveStaff, err := a.reloadEligibleStaff(app, p.ActorID)
	if err != nil {
		return nil, err
	}
	if err := a.checkMaintenance(app, liveStaff.SiteAdmin, opts.AllowDuringMaintenance); err != nil {
		return nil, err
	}
	if err := a.checkStaffLegal(app, liveStaff.ActorID, opts.AllowPendingLegal); err != nil {
		return nil, err
	}

	company, err := findCompany(app)
	if err != nil || !auth.IsCompanyActive(company) {
		return nil, ErrAccessDenied
	}

	membership, err := findLiveMembership(app, company.Id, liveStaff.ActorID)
	if err != nil {
		if errors.Is(err, auth.ErrMembershipNotFound) {
			return nil, ErrAccessDenied
		}
		return nil, err
	}

	role := auth.CompanyRole(membership.GetString("role"))
	if !role.IsValid() {
		return nil, ErrAccessDenied
	}

	// Laravel's EnforceTwoFactor: a company may require owners and admins to
	// have two-factor authentication before using the company. Native staff
	// sign-in already combines a password with an emailed code; the account's
	// first completed OTP sign-in is recorded as its enrollment. An account
	// that has never completed that flow (for example a synthetic token) is
	// refused. Lower roles are exempt.
	if company.GetBool("require_two_factor") && role.IsAtLeast(auth.RoleAdmin) && !p.TwoFactorEnrolled {
		return nil, ErrTwoFactorEnrollmentRequired
	}

	// Only check setup/role/section AFTER active membership is verified so
	// non-members never receive setup or section-disabled oracles for foreign tenants.
	if !opts.AllowIncompleteSetup && company.GetDateTime("setup_completed_at").IsZero() {
		return nil, ErrCompanySetupIncomplete
	}

	if opts.MinRole != "" {
		if !opts.MinRole.IsValid() || !role.IsAtLeast(opts.MinRole) {
			return nil, ErrPermissionDenied
		}
	}
	if opts.RequiredPermission != "" {
		if !auth.HasCompanyPermission(membership, opts.RequiredPermission) {
			return nil, ErrPermissionDenied
		}
	}

	if err := checkRequiredSections(app, company, membership, opts.AllSections, opts.AnySection); err != nil {
		return nil, err
	}

	scoped := liveStaff.clone()
	scoped.CompanyID = company.Id
	scoped.CompanySlug = company.GetString("slug")
	scoped.Role = role
	scoped.Sections = auth.EffectiveSections(role, membership.GetStringSlice("sections"))

	scoped.AuditRequest = p.AuditRequest
	scoped.PeriodLock = p.PeriodLock
	if decide := scoped.PeriodLock; decide != nil {
		company.SetRaw(PeriodLockKey, func(date string) error { return decide(app, company, role, date) })
	}
	return &AuthorizedTenant{
		Principal:  scoped,
		Company:    company,
		Membership: membership,
	}, nil
}

func (a *Access) authorizePortalCompany(
	app core.App,
	p *Principal,
	findCompany func(core.App) (*core.Record, error),
	opts CompanyAuthOptions,
) (*AuthorizedTenant, error) {
	audience, ok := p.Kind.PortalAudience()
	if !ok {
		return nil, ErrAudienceForbidden
	}

	if err := a.checkMaintenance(app, false, opts.AllowDuringMaintenance); err != nil {
		return nil, err
	}

	// Reload live portal account.
	liveAccount, err := app.FindRecordById(audience.CollectionName(), p.ActorID)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	if !liveAccount.Verified() {
		return nil, ErrAccountIneligible
	}
	eligible, err := auth.IsPortalAccountEligible(app, audience, liveAccount)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, ErrAccountIneligible
	}

	company, err := findCompany(app)
	if err != nil || !auth.IsCompanyActive(company) {
		return nil, ErrAccessDenied
	}
	if p.PasswordSessionCompanyID != "" && p.PasswordSessionCompanyID != company.Id {
		return nil, ErrAccessDenied
	}

	accountField := audience.LinkAccountField()
	link, err := app.FindFirstRecordByFilter(
		auth.CollectionPortalContactLinks,
		"audience = {:audience} && company = {:company} && account_id = {:account} && "+accountField+" = {:account} && status = {:status}",
		dbx.Params{
			"audience": string(audience),
			"company":  company.Id,
			"account":  liveAccount.Id,
			"status":   auth.PortalLinkActive,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccessDenied
		}
		return nil, err
	}

	if p.Kind == ActorEmployee {
		enabled, err := SectionEnabled(app, company, auth.SectionPayroll)
		if err != nil {
			return nil, err
		}
		if !enabled {
			return nil, ErrSectionDisabled
		}
	}

	scoped := p.clone()
	scoped.Email = liveAccount.Email()
	scoped.Name = liveAccount.GetString("name")
	scoped.CompanyID = company.Id
	scoped.CompanySlug = company.GetString("slug")
	scoped.ContactRef = link.GetString("contact_ref")

	return &AuthorizedTenant{
		Principal:  scoped,
		Company:    company,
		PortalLink: link,
	}, nil
}

func (a *Access) authorizeScopedMachineCompany(
	app core.App,
	p *Principal,
	findCompany func(core.App) (*core.Record, error),
	opts CompanyAuthOptions,
) (*AuthorizedTenant, error) {
	if err := a.checkMaintenance(app, false, opts.AllowDuringMaintenance); err != nil {
		return nil, err
	}

	company, err := findCompany(app)
	if err != nil || !auth.IsCompanyActive(company) || !p.MatchesCompany(company.Id) {
		return nil, ErrAccessDenied
	}

	if !opts.AllowIncompleteSetup && company.GetDateTime("setup_completed_at").IsZero() {
		return nil, ErrCompanySetupIncomplete
	}

	for _, scope := range opts.RequiredScopes {
		if !p.HasScope(scope) {
			return nil, ErrPermissionDenied
		}
	}

	for _, sec := range opts.AllSections {
		enabled, err := SectionEnabled(app, company, sec)
		if err != nil {
			return nil, err
		}
		if !enabled {
			return nil, ErrSectionDisabled
		}
	}
	if len(opts.AnySection) > 0 {
		anyEnabled := false
		for _, sec := range opts.AnySection {
			enabled, err := SectionEnabled(app, company, sec)
			if err != nil {
				return nil, err
			}
			if enabled {
				anyEnabled = true
				break
			}
		}
		if !anyEnabled {
			return nil, ErrSectionDisabled
		}
	}

	scoped := p.clone()
	scoped.CompanyID = company.Id
	scoped.CompanySlug = company.GetString("slug")
	return &AuthorizedTenant{
		Principal: scoped,
		Company:   company,
	}, nil
}

func (a *Access) authorizeWorkerCompany(
	app core.App,
	p *Principal,
	findCompany func(core.App) (*core.Record, error),
	_ CompanyAuthOptions,
) (*AuthorizedTenant, error) {
	if strings.TrimSpace(p.JobName) == "" || strings.TrimSpace(p.LeaseToken) == "" {
		return nil, ErrInvalidActor
	}

	company, err := findCompany(app)
	if err != nil || !auth.IsCompanyActive(company) {
		return nil, ErrAccessDenied
	}
	if p.CompanyID != "" && p.CompanyID != company.Id {
		return nil, ErrAccessDenied
	}

	scoped := p.clone()
	scoped.CompanyID = company.Id
	scoped.CompanySlug = company.GetString("slug")
	return &AuthorizedTenant{
		Principal: scoped,
		Company:   company,
	}, nil
}

func (a *Access) reloadEligibleStaff(app core.App, userID string) (*Principal, error) {
	liveUser, err := app.FindRecordById(auth.CollectionUsers, userID)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	if !auth.IsStaffEligible(liveUser) {
		return nil, ErrAccountIneligible
	}
	return &Principal{
		Kind:         ActorStaff,
		ActorID:      liveUser.Id,
		Collection:   auth.CollectionUsers,
		Email:        liveUser.Email(),
		Name:         liveUser.GetString("name"),
		SiteAdmin:    liveUser.GetBool("site_admin"),
		liveVerified: true,
	}, nil
}

func (a *Access) checkMaintenance(app core.App, isSiteAdmin, allowDuringMaintenance bool) error {
	if !a.opts.EnforceMaintenance || allowDuringMaintenance || isSiteAdmin {
		return nil
	}
	on, err := MaintenanceModeEnabled(app)
	if err != nil {
		return err
	}
	if on {
		return ErrMaintenanceMode
	}
	return nil
}

func (a *Access) checkStaffLegal(app core.App, userID string, allowPendingLegal bool) error {
	if allowPendingLegal || len(a.opts.RequiredLegalDocs) == 0 {
		return nil
	}
	ok, err := HasCurrentLegalAcceptance(app, userID, a.opts.RequiredLegalDocs)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLegalAcceptanceRequired
	}
	return nil
}

func findLiveMembership(app core.App, companyID, userID string) (*core.Record, error) {
	membership, err := app.FindFirstRecordByFilter(
		auth.CollectionCompanyMembers,
		"company = {:company} && user = {:user} && active = true && revoked_at = ''",
		dbx.Params{
			"company": companyID,
			"user":    userID,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, auth.ErrMembershipNotFound
		}
		return nil, err
	}
	return membership, nil
}

func checkRequiredSections(
	app core.App,
	company *core.Record,
	membership *core.Record,
	allSections []auth.Section,
	anySections []auth.Section,
) error {
	for _, sec := range allSections {
		if !sec.IsValid() {
			return ErrSectionForbidden
		}
		enabled, err := SectionEnabled(app, company, sec)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrSectionDisabled
		}
		if !auth.CanAccessSection(membership, sec) {
			return ErrSectionForbidden
		}
	}

	if len(anySections) > 0 {
		anyEnabled := false
		for _, sec := range anySections {
			if !sec.IsValid() {
				continue
			}
			enabled, err := SectionEnabled(app, company, sec)
			if err != nil {
				return err
			}
			if !enabled {
				continue
			}
			anyEnabled = true
			if auth.CanAccessSection(membership, sec) {
				return nil
			}
		}
		if !anyEnabled {
			return ErrSectionDisabled
		}
		return ErrSectionForbidden
	}

	return nil
}
