package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

// RegisterReportingRoutes mounts the Staff Report Center and tabular reports.
func RegisterReportingRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	builders := reporting.StaffBuilders(policy)
	legacy := reporting.LegacyBuilders(policy)
	engine := reporting.NewEngine(policy, builders)
	companyBase := APIPrefix + "/companies/{slug}"
	base := companyBase + "/reports"
	r.GET(base, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		categories, err := reporting.Catalog(e.App, tenant, APIPrefix, func(key string) bool {
			switch key {
			case "reports.management", "report-groups.index", "tax-returns.index":
				return true
			default:
				return engine.Available(key)
			}
		})
		if err != nil {
			return access.ToAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"categories": categories})
	})
	for key := range builders {
		path := base + "/" + strings.TrimPrefix(key, "reports.")
		section := auth.SectionReports
		if key == "reports.sales-by-rep-detail" {
			path = base + "/sales-by-rep/{rep}"
		}
		if key == "reports.contact-statement" {
			path = base + "/contact-statement/{contact}"
		}
		if key == "reports.form-1099" {
			path = base + "/1099-summary"
		}
		if key == "payroll.reports.register" {
			path, section = companyBase+"/payroll/reports/register", auth.SectionPayroll
		}
		if key == "reports.inventory-movement" {
			path, section = companyBase+"/inventory/items/{id}/stock-history", auth.SectionInventory
		}
		handle := func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, section)
			if err != nil {
				return err
			}
			query := e.Request.URL.Query()
			if key == "reports.sales-by-rep-detail" {
				query.Set("rep", e.Request.PathValue("rep"))
			}
			if key == "reports.contact-statement" {
				if _, err := positivePublicID(e.Request.PathValue("contact")); err != nil {
					return e.NotFoundError("The requested contact wasn't found.", nil)
				}
				query.Set("contact", e.Request.PathValue("contact"))
			}
			if key == "reports.inventory-movement" {
				query.Set("item", e.Request.PathValue("id"))
			}
			format := e.Request.PathValue("format")
			if format != "" {
				var result reporting.Result
				err := e.App.RunInTransaction(func(tx core.App) error {
					var err error
					result, err = engine.RunInTx(e.Request.Context(), tx, tenant.Principal, tenant.Company.Id, key, query, time.Now(), true)
					return err
				})
				if err != nil {
					return documentAPIError(e, err)
				}
				return sendReportExport(e, format, strings.TrimPrefix(key, "reports."), result)
			}
			result, err := engine.Run(e.Request.Context(), e.App, tenant.Principal, tenant.Company.Id, key, query, time.Now())
			if err != nil {
				return documentAPIError(e, err)
			}
			if key == "reports.form-1099" {
				e.Response.Header().Set("Cache-Control", "no-store")
			}
			prefixReportDrills(result)
			return e.JSON(http.StatusOK, result)
		}
		if legacy[key] == nil {
			r.GET(path, handle)
		}
		r.GET(path+"/export/{format}", handle)
		if key == "reports.inventory-movement" {
			itemHistory := companyBase + "/inventory/items/{id}"
			r.GET(itemHistory, handle)
			r.GET(itemHistory+"/export/{format}", handle)
		}
	}
	registerReportViewRoutes(r, policy, engine, base)
	registerReportPrintRoute(r, policy, engine, base)
	registerReportActionRoutes(r, policy, base)
	registerReportEmailRoutes(r, policy, engine, base)
	registerSavedReportRoutes(r, policy, engine, base)
	registerReportGroupRoutes(r, policy)
	registerBudgetRoutes(r, policy, companyBase)
	registerStatementSectionRoutes(r, policy, base)

	// The customer statement page lives under Customers in Laravel; its data
	// uses the same contact-statement builder as the report but is authorized
	// by the Customers section. Reports alone cannot open it.
	r.GET(companyBase+"/customers/{id}/statement", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested customer wasn't found.", nil)
		}
		query := e.Request.URL.Query()
		query.Set("contact", strconv.FormatInt(id, 10))
		var result reporting.Result
		err = e.App.RunInTransaction(func(tx core.App) error {
			current, err := policy.AuthorizeSection(tx, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionCustomers)
			if err != nil {
				return err
			}
			result, err = engine.RunAuthorized(e.Request.Context(), tx, current, "reports.contact-statement", query, time.Now(), false)
			return err
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		return e.JSON(http.StatusOK, result)
	})
	r.GET(base+"/audit-log/verify", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var report audit.Report
		err = e.App.RunInTransaction(func(tx core.App) error {
			if _, _, err := engine.Prepare(tx, tenant.Principal, tenant.Company.Id, "reports.audit-log", nil, time.Now()); err != nil {
				return err
			}
			var err error
			report, err = audit.Verify(tx, tenant.Company.Id)
			return err
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		return e.JSON(http.StatusOK, report)
	})
}
