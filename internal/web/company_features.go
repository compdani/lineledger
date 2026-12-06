package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/companies"
)

// RegisterCompanyFeatureRoutes exposes the module switches every member needs
// to mirror Laravel's view-level gates: hiding a form field or a list tab is a
// presentation rule, not a server block, so the read is open to any member of
// the company.
func RegisterCompanyFeatureRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(companyCollectionPath+"/{slug}/features", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorStaff},
		})
		if err != nil {
			return access.ToAPIError(e, err)
		}
		features := make(map[string]bool, len(companies.ModuleFeatureKeys))
		for _, key := range companies.ModuleFeatureKeys {
			features[key] = tenant.Company.GetBool(key)
		}
		return e.JSON(http.StatusOK, map[string]any{"features": features})
	})
}
