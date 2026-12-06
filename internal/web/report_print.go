package web

import (
	"bytes"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/reporting"
)

func registerReportPrintRoute(r *router.Router[*core.RequestEvent], policy *access.Access, engine *reporting.Engine, base string) {
	r.GET(base+"/print/{reportKey}", func(e *core.RequestEvent) error {
		key := e.Request.PathValue("reportKey")
		tenant, err := authorizeSectionRoute(e, policy, reporting.SectionFor(key))
		if err != nil {
			return err
		}
		if !reporting.PagePrintable(key) || !engine.Available(key) {
			return e.NotFoundError("This report is unavailable for printing.", nil)
		}
		query := e.Request.URL.Query()
		var result reporting.Result
		var company string
		err = e.App.RunInTransaction(func(tx core.App) error {
			current, err := tx.FindRecordById("companies", tenant.Company.Id)
			if err != nil {
				return err
			}
			company = current.GetString("name")
			result, err = engine.RunInTx(e.Request.Context(), tx, tenant.Principal, tenant.Company.Id, key, query, time.Now(), true)
			return err
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		taxDetail := false
		if key == "reports.sales-tax" && result.Parameters.Agency != 0 && result.Parameters.Bucket != "" &&
			len(result.Tables) > 1 && len(result.Tables[1].Columns) >= 4 {
			// This is the page's separate drill export.
			detail := result.Tables[1]
			detail.Columns = []reporting.Column{detail.Columns[0], detail.Columns[2], detail.Columns[3]}
			for _, row := range result.Tables[0].Rows {
				id, ok := row.Values["agency_id"].(int64)
				name, named := row.Values["agency"].(string)
				if ok && named && id == result.Parameters.Agency {
					detail.Label = name + " — Tax " + result.Parameters.Bucket
					taxDetail = true
					break
				}
			}
			if taxDetail {
				result.Tables = []reporting.Table{detail}
			}
		}
		var pdf bytes.Buffer
		if err := reporting.PrintPDF(&pdf, company, result); err != nil {
			return err
		}
		name := strings.TrimPrefix(key, "reports.")
		switch {
		case key == "payroll.reports.register":
			name = "payroll-register-" + result.Parameters.Start + "-to-" + result.Parameters.End
		case taxDetail:
			name += "-" + result.Parameters.Bucket + "-" + result.Parameters.Start + "-" + result.Parameters.End
		case key == "reports.form-1099":
			name = "1099-summary-" + strconv.Itoa(result.Parameters.Year)
		case result.Parameters.AsOf != "":
			name += "-" + result.Parameters.AsOf
		case result.Parameters.Start != "":
			name += "-" + result.Parameters.Start + "-" + result.Parameters.End
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name + ".pdf"}))
		return e.Stream(http.StatusOK, "application/pdf", &pdf)
	})
}
