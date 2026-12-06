package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

// RegisterPayrollRoutes mounts Work Item 37 employee payroll profile and pay
// run endpoints under SectionPayroll authorization.
func RegisterPayrollRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/payroll"
	registerPayrollRecurringRoutes(r, policy, service, base)
	registerPayrollProfileReadRoutes(r, policy, base)
	registerPayrollTimeRoutes(r, policy, service, base)
	registerEmployeePortalStaffRoutes(r, policy, service)

	r.POST(base+"/profiles", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.EmployeePayrollProfileInput
		err = decodeStrictJSONWithFields(e, &input, func(raw map[string]json.RawMessage) {
			for _, key := range []string{"annual_salary_cents", "hourly_rate_cents"} {
				if _, present := raw[key]; present {
					input.PayAmountsSet = true
				}
			}
		})
		if err != nil {
			return err
		}
		res, err := service.SaveEmployeePayrollProfile(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, res)
	})

	r.GET(base+"/pay-run-earning-types", func(e *core.RequestEvent) error {
		if _, err := authorizeSectionRoute(e, policy, auth.SectionPayroll); err != nil {
			return err
		}
		return e.JSON(http.StatusOK, map[string]any{"items": ledger.PayRunEarningTypes()})
	})

	r.GET(base+"/overview", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var counts struct {
			Employees       int64 `db:"employees" json:"employees"`
			Enrolled        int64 `db:"enrolled" json:"enrolled"`
			ActiveSchedules int64 `db:"active_schedules" json:"active_schedules"`
		}
		err = e.App.DB().NewQuery(`
			SELECT
				COUNT(CASE WHEN c.is_active THEN 1 END) AS employees,
				COUNT(CASE WHEN EXISTS (
					SELECT 1 FROM employee_payroll_profiles AS p
					WHERE p.company = c.company AND p.contact = c.id
				) THEN 1 END) AS enrolled,
				(SELECT COUNT(*) FROM payroll_schedules
				 WHERE company = {:company} AND is_active = true) AS active_schedules
			FROM contacts AS c
			WHERE c.company = {:company} AND c.is_employee = true AND c.deleted_at = ''
		`).Bind(dbx.Params{"company": tenant.Company.Id}).One(&counts)
		if err != nil {
			return e.InternalServerError("Couldn't load payroll overview.", err)
		}
		return e.JSON(http.StatusOK, counts)
	})
	r.GET(base+"/pay-runs", func(e *core.RequestEvent) error {
		return listPayRuns(e, policy)
	})
	r.GET(base+"/cheques", func(e *core.RequestEvent) error {
		return listPayrollCheques(e, policy)
	})
	r.GET(APIPrefix+"/companies/{slug}/payroll-cheques/{id}/print", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested payroll cheque wasn't found.", nil)
		}
		var doc reporting.DocumentPDF
		var filename string
		if err := e.App.RunInTransaction(func(tx core.App) error {
			var err error
			doc, filename, err = reporting.PayrollChequeDocument(tx, tenant.Company, id)
			return err
		}); err != nil {
			if errors.Is(err, ledger.ErrDocumentNotFound) {
				return e.NotFoundError("The requested payroll cheque wasn't found.", nil)
			}
			return documentAPIError(e, err)
		}
		var pdf bytes.Buffer
		if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
			return e.InternalServerError("The cheque could not be rendered.", err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": filename + ".pdf"}))
		return e.Stream(http.StatusOK, "application/pdf", &pdf)
	})
	r.POST(base+"/cheques/{id}/actions/void", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested payroll cheque wasn't found.", nil)
		}
		if err := service.VoidPayrollCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return documentAPIError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})

	r.GET(base+"/pay-runs/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested pay run wasn't found.", nil)
		}
		result, err := service.PayRunDetail(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.POST(base+"/pay-runs", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.PayRunInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		res, err := service.CreateAndCalculatePayRun(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})

	r.POST(base+"/pay-runs/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested pay run wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "issue-cheques":
			var input ledger.IssuePayrollChequesInput
			if err := decodeStrictJSON(e, &input); err != nil {
				return err
			}
			result, err := service.IssuePayrollCheques(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusCreated, map[string]any{"items": result})
		case "recalculate":
			var input ledger.PayRunInput
			if err := decodeStrictJSON(e, &input); err != nil {
				return err
			}
			res, err := service.RecalculatePayRun(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, res)
		case "post":
			var accts ledger.PayRunPostingAccounts
			if err := decodeStrictJSON(e, &accts); err != nil {
				return err
			}
			res, err := service.PostPayRun(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, accts)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, res)
		case "void":
			res, err := service.VoidPayRun(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, res)
		case "pull-time-entries":
			res, err := service.PullTimeEntriesIntoPayRun(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, res)
		default:
			return e.NotFoundError("The requested pay run action wasn't found.", nil)
		}
	})
}

// listPayRuns mirrors the Livewire pay-run index: an optional status filter,
// pay date then id descending, 25-row pages and the employee count.
func listPayRuns(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company}"
	sqlWhere := "run.company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if status := strings.TrimSpace(query.Get("status")); status != "" && status != "all" {
		filter += " && status = {:status}"
		sqlWhere += " AND run.status = {:status}"
		params["status"] = laravelListStatus(ledger.CollectionPayRuns, status)
	}
	page := parseListPage(query)
	total, err := countRecordsByFilter(e.App, ledger.CollectionPayRuns, filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count pay runs.", err)
	}
	type payRunRow struct {
		ID            int64  `db:"id"`
		PayRunNo      string `db:"pay_run_no"`
		PayFrequency  string `db:"pay_frequency"`
		PeriodStart   string `db:"period_start"`
		PeriodEnd     string `db:"period_end"`
		PayDate       string `db:"pay_date"`
		Status        string `db:"status"`
		GrossCents    int64  `db:"gross_cents"`
		Deductions    int64  `db:"employee_deductions_cents"`
		NetCents      int64  `db:"net_cents"`
		Contributions int64  `db:"employer_contributions_cents"`
		Updated       string `db:"updated"`
		LinesCount    int64  `db:"lines_count"`
	}
	rows := make([]payRunRow, 0, page.Limit)
	err = e.App.DB().NewQuery(`
		SELECT run.public_id AS id, run.pay_run_no, run.pay_frequency,
		       run.period_start, run.period_end, run.pay_date, run.status,
		       run.gross_cents, run.employee_deductions_cents, run.net_cents,
		       run.employer_contributions_cents, run.updated,
		       (SELECT COUNT(*) FROM pay_run_items AS item
		         WHERE item.pay_run = run.id AND item.company = run.company) AS lines_count
		FROM pay_runs AS run
		WHERE ` + sqlWhere + `
		ORDER BY run.pay_date DESC, run.public_id DESC
		LIMIT {:limit} OFFSET {:offset}
	`).Bind(dbx.Params{
		"company": tenant.Company.Id,
		"status":  params["status"],
		"limit":   page.Limit, "offset": page.Offset,
	}).WithContext(e.Request.Context()).All(&rows)
	if err != nil {
		return e.InternalServerError("Couldn't load pay runs.", err)
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{
			"id": row.ID, "pay_run_no": row.PayRunNo, "pay_frequency": row.PayFrequency,
			"period_start": row.PeriodStart, "period_end": row.PeriodEnd, "pay_date": row.PayDate,
			"status": row.Status, "gross_cents": row.GrossCents, "employee_deductions_cents": row.Deductions,
			"net_cents": row.NetCents, "employer_contributions_cents": row.Contributions,
			"updated": row.Updated, "lines_count": row.LinesCount,
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

func listPayrollCheques(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
	if err != nil {
		return err
	}
	type chequeRow struct {
		ID          int64        `db:"id" json:"id"`
		PayRunID    int64        `db:"pay_run_id" json:"pay_run_id"`
		ChequeNo    string       `db:"cheque_no" json:"cheque_no"`
		ChequeDate  string       `db:"cheque_date" json:"cheque_date"`
		Status      string       `db:"status" json:"status"`
		PayeeName   string       `db:"payee_name" json:"payee_name"`
		AmountCents ledger.Cents `db:"amount_cents" json:"amount_cents"`
	}
	items := []chequeRow{}
	// Laravel shows every check for a run. Preserve the full company list so
	// the pay-run detail can show its checks and the next check number.
	err = e.App.DB().NewQuery(`
		SELECT cheque.public_id AS id, COALESCE(run.public_id, 0) AS pay_run_id,
		       cheque.cheque_no, cheque.cheque_date, cheque.status, cheque.payee_name, cheque.amount_cents
		FROM payroll_cheques AS cheque
		LEFT JOIN pay_runs AS run ON run.id = cheque.pay_run AND run.company = cheque.company
		WHERE cheque.company = {:company}
		ORDER BY cheque.public_id DESC
	`).Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(e.Request.Context()).All(&items)
	if err != nil {
		return e.InternalServerError("Couldn't load payroll checks.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}
