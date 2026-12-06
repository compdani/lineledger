package web

import (
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/reporting"
)

// The generic viewer also uses this projection for reports whose original
// endpoints return a different JSON shape.
func registerReportViewRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, engine *reporting.Engine, base string) {
	handle := func(e *core.RequestEvent) error {
		key := e.Request.PathValue("reportKey")
		tenant, err := authorizeSectionRoute(e, policy, reporting.SectionFor(key))
		if err != nil {
			return err
		}
		if !engine.Available(key) {
			return e.NotFoundError("This report is unavailable.", nil)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		if strings.HasSuffix(e.Request.URL.Path, "/definition") {
			var definition reporting.ViewDefinition
			err := e.App.RunInTransaction(func(tx core.App) error {
				live, err := engine.Authorize(tx, tenant.Principal, tenant.Company.Id, key)
				if err != nil {
					return err
				}
				definition = reporting.DescribeView(key, live.Company)
				definition.FilterOptions, err = reportFilterOptions(e.Request.Context(), tx, live.Company.Id, key, definition.Parameters)
				return err
			})
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, definition)
		}
		format := e.Request.PathValue("format")
		query := e.Request.URL.Query()
		now := time.Now()
		var result reporting.Result
		err = e.App.RunInTransaction(func(tx core.App) error {
			var err error
			result, err = engine.RunInTx(e.Request.Context(), tx, tenant.Principal, tenant.Company.Id, key, query, now, format != "")
			return err
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		if format != "" {
			return sendReportExport(e, format, strings.TrimPrefix(key, "reports."), result)
		}
		prefixReportDrills(result)
		return e.JSON(http.StatusOK, result)
	}
	path := base + "/view/{reportKey}"
	r.GET(path, handle)
	r.GET(path+"/definition", handle)
	r.GET(path+"/export/{format}", handle)
}

func prefixReportDrills(result reporting.Result) {
	for _, table := range result.Tables {
		for _, row := range table.Rows {
			for cell, drill := range row.Drills {
				if !strings.HasPrefix(drill.Path, APIPrefix+"/") {
					drill.Path = APIPrefix + drill.Path
					row.Drills[cell] = drill
				}
			}
		}
	}
}
