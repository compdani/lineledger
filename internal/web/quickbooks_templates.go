package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/exports"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	accountsTemplatePath  = APIPrefix + "/companies/{slug}/accounts/template"
	listsTemplatePath     = APIPrefix + "/companies/{slug}/settings/lists/{list}/template"
	migrationTemplatePath = APIPrefix + "/companies/{slug}/import-from-quickbooks/templates/{step}"
)

// RegisterImportTemplateRoutes mounts the CSV downloads used by the accounts,
// settings-list and QuickBooks import screens. The headers come from the same
// definitions the importers validate, so a template cannot drift.
func RegisterImportTemplateRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(accountsTemplatePath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		if _, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionAccounting); err != nil {
			return access.ToAPIError(e, err)
		}
		return writeTemplate(e, exports.ChartOfAccountsTemplate())
	})

	r.GET(listsTemplatePath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		if _, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionLists); err != nil {
			return access.ToAPIError(e, err)
		}
		template, ok := exports.ListTemplate(e.Request.PathValue("list"))
		if !ok {
			return e.NotFoundError("No template for this list.", nil)
		}
		return writeTemplate(e, template)
	})

	r.GET(migrationTemplatePath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		if _, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
			AllSections:          ledger.QuickBooksImportSections,
			AllowIncompleteSetup: true,
		}); err != nil {
			return access.ToAPIError(e, err)
		}
		template, ok := exports.MigrationTemplate(e.Request.PathValue("step"))
		if !ok {
			return e.NotFoundError("No template for this step.", nil)
		}
		return writeTemplate(e, template)
	})
}

// RegisterQuickBooksTemplates remains the entry point used by the QuickBooks
// wizard tests and the executable; it now mounts every import template.
func RegisterQuickBooksTemplates(r *router.Router[*core.RequestEvent], policy *access.Access) {
	RegisterImportTemplateRoutes(r, policy)
}

func writeTemplate(e *core.RequestEvent, template exports.Template) error {
	e.Response.Header().Set("Content-Disposition", `attachment; filename="`+template.Filename+`"`)
	return e.Blob(http.StatusOK, template.ContentType, template.Body)
}
