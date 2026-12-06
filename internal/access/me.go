package access

import (
	"net/http"
	"slices"

	"github.com/compdani/lineledger/internal/auth"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// MePath is the authenticated session bootstrap endpoint returning the caller's
// verified identity, audience, and live allowed companies.
const MePath = "/api/lineledger/me"

// MeCompany is one live allowed company entry returned by GET /api/lineledger/me.
// For staff, Role is the member's live company role (owner, admin, accountant, custom).
// For customer and employee portals, Role matches the portal audience (customer or employee).
type MeCompany struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type MeSectionAccess struct {
	Sections         []auth.Section `json:"sections"`
	DisabledSections []auth.Section `json:"disabled_sections,omitempty"`
}

// MeResponse is the exact response envelope for GET /api/lineledger/me.
type MeResponse struct {
	ID               string                     `json:"id"`
	Email            string                     `json:"email"`
	Name             string                     `json:"name"`
	Locale           string                     `json:"locale"`
	Audience         string                     `json:"audience"`
	Companies        []MeCompany                `json:"companies"`
	CompanyAccess    map[string]MeSectionAccess `json:"company_access,omitempty"`
	CurrentCompany   string                     `json:"current_company,omitempty"`
	SiteAdmin        bool                       `json:"site_admin,omitempty"`
	OutstandingLegal []legalDocument            `json:"outstandingLegal,omitempty"`
}

// handleMe serves GET /api/lineledger/me using PocketBase's native request auth.
//
// Policy notes (see internal/access/README.md for the full matrix):
//   - Fails closed on unauthenticated/expired/rotated tokens (401), PocketBase
//     _superusers or unsupported collections (403), disabled/unverified staff
//     (403), and inactive/unverified/unlinked portal accounts (403).
//   - Intentionally NOT blocked by pending staff legal acceptance, incomplete
//     company setup, or zero company memberships so the app shell can bootstrap
//     session identity and route staff to legal acceptance, company creation, or
//     the setup wizard. Those restrictions apply on tenant business endpoints
//     (AuthorizeCompany / AuthorizeSection / AuthorizeCombinedReport) and native
//     projections (company_nav_summaries, user_preferences).
//   - Customer and employee portal audiences are never gated by staff legal
//     acceptance or company setup completion, and receive only active,
//     non-deleted companies with an active portal_contact_links row for that
//     specific audience (reconciliation and revoked links are excluded).
func (a *Access) handleMe(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")

	principal, err := a.AuthenticateRequest(e.App, e)
	if err != nil {
		return ToAPIError(e, err)
	}
	if !principal.Kind.IsInteractive() {
		return e.ForbiddenError("Actor audience is not permitted.", nil)
	}

	companies, err := a.AllowedCompanies(e.App, principal)
	if err != nil {
		return ToAPIError(e, err)
	}
	if companies == nil {
		companies = []MeCompany{}
	}

	var outstanding []legalDocument
	var sectionAccess map[string]MeSectionAccess
	currentCompany := ""
	if principal.IsStaff() {
		sectionAccess, err = meSectionAccess(e.App, principal.ActorID, companies)
		if err != nil {
			return ToAPIError(e, err)
		}
		pending, err := OutstandingLegalDocuments(e.App, principal.ActorID, a.opts.RequiredLegalDocs)
		if err != nil {
			return ToAPIError(e, err)
		}
		outstanding, err = legalDocuments(pending)
		if err != nil {
			return ToAPIError(e, err)
		}
		var row struct {
			Slug string `db:"slug"`
		}
		err = e.App.DB().NewQuery(`
			SELECT c.slug
			FROM users u
			INNER JOIN company_members m ON m.company = u.current_company
			INNER JOIN companies c ON c.id = m.company
			WHERE u.id = {:user}
			  AND m.user = u.id
			  AND m.active = 1
			  AND m.revoked_at = ''
			  AND c.active = 1
			  AND c.deleted_at = ''
		`).Bind(dbx.Params{"user": principal.ActorID}).One(&row)
		if err == nil {
			currentCompany = row.Slug
		}
	}

	return e.JSON(http.StatusOK, MeResponse{
		ID:               principal.ActorID,
		Email:            principal.Email,
		Name:             principal.Name,
		Locale:           "en",
		Audience:         string(principal.Kind),
		Companies:        companies,
		CompanyAccess:    sectionAccess,
		CurrentCompany:   currentCompany,
		SiteAdmin:        principal.IsSiteAdmin(),
		OutstandingLegal: outstanding,
	})
}

// Only the caller's own section grants and section availability are projected.
// Sidebar visibility preferences have no effect on access to a page.
func meSectionAccess(app core.App, userID string, memberships []MeCompany) (map[string]MeSectionAccess, error) {
	if len(memberships) == 0 {
		return nil, nil
	}
	disabled, err := DisabledSections(app)
	if err != nil {
		return nil, err
	}
	result := make(map[string]MeSectionAccess, len(memberships))
	for _, entry := range memberships {
		membership, err := auth.FindActiveMembership(app, entry.ID, userID)
		if err != nil {
			return nil, err
		}
		company, err := app.FindRecordById(auth.CollectionCompanies, entry.ID)
		if err != nil {
			return nil, err
		}
		companyDisabled := slices.Clone(disabled)
		if sectionEnabled(company, auth.SectionPayroll, disabled) {
			companyDisabled = slices.DeleteFunc(companyDisabled, func(section auth.Section) bool {
				return section == auth.SectionPayroll
			})
		} else if !slices.Contains(disabled, auth.SectionPayroll) {
			companyDisabled = append(companyDisabled, auth.SectionPayroll)
		}
		result[entry.Slug] = MeSectionAccess{
			Sections:         auth.EffectiveSections(auth.CompanyRole(membership.GetString("role")), membership.GetStringSlice("sections")),
			DisabledSections: companyDisabled,
		}
	}
	return result, nil
}
