package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
	"github.com/compdani/lineledger/internal/reporting"
)

type reportEmailInput struct {
	Report         string   `json:"report"`
	Group          string   `json:"group"`
	Recipients     []string `json:"recipients"`
	Subject        string   `json:"subject"`
	Body           string   `json:"body"`
	IncludeXLSX    bool     `json:"attach_xlsx"`
	Frequency      string   `json:"frequency"`
	Start          string   `json:"start_date"`
	Day            int      `json:"day_of_month"`
	Anchor         string   `json:"day_anchor"`
	EndType        string   `json:"end_type"`
	End            string   `json:"end_date"`
	MaxOccurrences int      `json:"max_occurrences"`
}

func registerReportEmailRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, engine *reporting.Engine, base string) {
	const collection = maintenance.ReportEmailScheduleCollection
	handler := func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		method := e.Request.Method
		var input reportEmailInput
		if method == http.MethodPost || method == http.MethodPut {
			if err := decodeStrictJSON(e, &input); err != nil {
				return e.BadRequestError("Submit one report email schedule.", nil)
			}
			if err := input.validate(); err != nil {
				return e.BadRequestError(err.Error(), nil)
			}
		}
		var result any
		status := http.StatusOK
		err = e.App.RunInTransaction(func(tx core.App) error {
			tenant, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			})
			if err != nil {
				return err
			}
			id := e.Request.PathValue("schedule")
			bind := dbx.Params{"company": tenant.Company.Id, "user": tenant.Principal.ActorID}
			const owner = "company = {:company} && user = {:user}"
			if method == http.MethodGet && id == "" {
				rows, err := tx.FindRecordsByFilter(collection, owner, "next_run_date,id", 0, 0, bind)
				if err != nil {
					return err
				}
				items := make([]map[string]any, 0, len(rows))
				for _, row := range rows {
					items = append(items, projectReportEmail(row))
				}
				result = map[string]any{"items": items}
				return nil
			}
			var schedule *core.Record
			if id != "" {
				bind["id"] = id
				schedule, err = tx.FindFirstRecordByFilter(collection, owner+" && id = {:id}", bind)
				if errors.Is(err, sql.ErrNoRows) {
					return access.ErrCrossTenantRecord
				}
				if err != nil {
					return err
				}
			}
			switch method {
			case http.MethodGet:
				if strings.HasSuffix(e.Request.URL.Path, "/history") {
					result, err = reportEmailHistory(tx, schedule)
				} else {
					result = projectReportEmail(schedule)
				}
				return err
			case http.MethodDelete:
				status = http.StatusNoContent
				return tx.Delete(schedule)
			}
			if _, err := maintenance.ReportEmailTargets(tx, engine, tenant.Principal, tenant.Company.Id, input.Report, input.Group, time.Now()); err != nil {
				if errors.Is(err, maintenance.ErrReportEmailUnavailable) {
					return e.BadRequestError("Choose one of your saved reports or groups that can be emailed.", nil)
				}
				return err
			}
			if schedule != nil && (schedule.GetString("report") != input.Report || schedule.GetString("group") != input.Group) {
				return e.BadRequestError("The saved report or group cannot change.", nil)
			}
			if schedule == nil {
				bind["report"], bind["group"] = input.Report, input.Group
				schedule, err = tx.FindFirstRecordByFilter(collection, owner+" && report = {:report} && group = {:group}", bind)
				if errors.Is(err, sql.ErrNoRows) {
					col, err := tx.FindCollectionByNameOrId(collection)
					if err != nil {
						return err
					}
					schedule = core.NewRecord(col)
					schedule.Set("company", tenant.Company.Id)
					schedule.Set("user", tenant.Principal.ActorID)
					status = http.StatusCreated
				} else if err != nil {
					return err
				}
			}
			input.apply(schedule)
			next, err := maintenance.FirstRecurringDate(schedule)
			if err != nil {
				return err
			}
			schedule.Set("next_run_date", next.Format(time.DateOnly))
			schedule.Set("revision", schedule.GetInt("revision")+1)
			schedule.Set("occurrences_generated", 0)
			schedule.Set("is_active", true)
			schedule.Set("paused_reason", "")
			if err := tx.Save(schedule); err != nil {
				return err
			}
			result = projectReportEmail(schedule)
			return nil
		})
		if err != nil {
			var apiErr *router.ApiError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return documentAPIError(e, err)
		}
		if status == http.StatusNoContent {
			return e.NoContent(status)
		}
		return e.JSON(status, result)
	}
	path := base + "/email-schedules"
	r.GET(path, handler)
	r.POST(path, handler)
	r.GET(path+"/{schedule}", handler)
	r.PUT(path+"/{schedule}", handler)
	r.DELETE(path+"/{schedule}", handler)
	r.GET(path+"/{schedule}/history", handler)
}

func (input *reportEmailInput) validate() error {
	if (input.Report == "") == (input.Group == "") {
		return errors.New("Choose a saved report or a saved report group.")
	}
	if input.Frequency == "" {
		input.Frequency = "monthly"
	}
	if input.Anchor == "" || input.Frequency == "weekly" {
		input.Anchor = "day_of_month"
	}
	if input.EndType == "" {
		input.EndType = "never"
	}
	if !slices.Contains([]string{"weekly", "monthly", "quarterly", "semi_annual", "annual"}, input.Frequency) ||
		!slices.Contains([]string{"day_of_month", "last_day", "last_business_day"}, input.Anchor) ||
		!slices.Contains([]string{"never", "on_date", "after_occurrences"}, input.EndType) || input.Day < 0 || input.Day > 31 {
		return errors.New("Choose valid recurrence options.")
	}
	if _, err := time.Parse(time.DateOnly, input.Start); err != nil {
		return errors.New("Enter a valid start date.")
	}
	if input.EndType == "on_date" {
		if _, err := time.Parse(time.DateOnly, input.End); err != nil || input.End < input.Start {
			return errors.New("Enter an end date on or after the start date.")
		}
	} else {
		input.End = ""
	}
	if input.EndType == "after_occurrences" {
		if input.MaxOccurrences < 1 || input.MaxOccurrences > 10000 {
			return errors.New("Enter a number of occurrences from 1 to 10000.")
		}
	} else {
		input.MaxOccurrences = 0
	}
	input.Subject = strings.TrimSpace(input.Subject)
	if len(input.Subject) > 255 || strings.ContainsAny(input.Subject, "\r\n") || len(input.Body) > 5000 {
		return errors.New("Enter a single-line subject up to 255 characters and a message up to 5000 characters.")
	}
	seen := make(map[string]bool)
	addresses := make([]string, 0, min(10, len(input.Recipients)))
	for _, recipient := range input.Recipients {
		recipient = strings.TrimSpace(recipient)
		address, err := mail.ParseAddress(recipient)
		if err != nil || address.Address != recipient || len(recipient) > 254 {
			return errors.New("Enter valid email addresses without display names.")
		}
		if !seen[recipient] {
			seen[recipient] = true
			addresses = append(addresses, recipient)
		}
	}
	if len(addresses) == 0 || len(addresses) > 10 {
		return errors.New("Enter between one and ten email recipients.")
	}
	input.Recipients = addresses
	return nil
}

func (input reportEmailInput) apply(row *core.Record) {
	row.Set("report", input.Report)
	row.Set("group", input.Group)
	row.Set("recipients", input.Recipients)
	row.Set("subject", input.Subject)
	row.Set("body", input.Body)
	row.Set("attach_xlsx", input.IncludeXLSX)
	row.Set("frequency", input.Frequency)
	row.Set("start_date", input.Start)
	row.Set("day_of_month", input.Day)
	row.Set("day_anchor", input.Anchor)
	row.Set("end_type", input.EndType)
	row.Set("end_date", input.End)
	row.Set("max_occurrences", input.MaxOccurrences)
}

func projectReportEmail(row *core.Record) map[string]any {
	out := map[string]any{"id": row.Id, "recipients": json.RawMessage(row.GetString("recipients"))}
	for _, key := range []string{"report", "group", "subject", "body", "frequency", "start_date", "day_anchor",
		"end_type", "end_date", "next_run_date", "paused_reason"} {
		out[key] = row.GetString(key)
	}
	for _, key := range []string{"day_of_month", "max_occurrences", "occurrences_generated"} {
		out[key] = row.GetInt(key)
	}
	out["attach_xlsx"], out["is_active"] = row.GetBool("attach_xlsx"), row.GetBool("is_active")
	return out
}

func reportEmailHistory(tx core.App, schedule *core.Record) (map[string]any, error) {
	prefix := "report-email:" + schedule.Id + ":"
	rows, err := tx.FindRecordsByFilter(string(jobs.Outbox),
		"company = {:company} && kind = {:kind} && dedupe_key ~ {:prefix}", "-available_at,-id", 100, 0,
		dbx.Params{"company": schedule.GetString("company"), "kind": maintenance.ReportEmailKind, "prefix": prefix + "%"})
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !strings.HasPrefix(row.GetString("dedupe_key"), prefix) {
			continue
		}
		var delivery maintenance.ScheduledReportEmail
		if err := json.Unmarshal([]byte(row.GetString("payload")), &delivery); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"id": row.Id, "report": delivery.Report, "scheduled_on": delivery.On,
			"state": row.GetString("state"), "attempts": row.GetInt("attempts"), "finished_at": row.GetString("terminal_at"),
			"sent": row.GetString("delivery_receipt") == "smtp-accepted", "error": row.GetString("last_error"),
		})
	}
	return map[string]any{"items": items, "limit": 100}, nil
}
