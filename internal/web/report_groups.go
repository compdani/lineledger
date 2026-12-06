package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	companysettings "github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

type reportGroup struct {
	ID            string                      `json:"id,omitempty"`
	Name          string                      `json:"name"`
	Currency      string                      `json:"currency_code,omitempty"`
	Companies     []string                    `json:"companies"`
	Settings      reporting.CombinedSettings  `json:"settings"`
	AccountLabels map[string]map[int64]string `json:"account_labels,omitempty"`
	CanEdit       bool                        `json:"can_edit"`
	Updated       string                      `json:"updated,omitempty"`
}

type combinedCurrencyMismatch struct {
	Company  string `json:"company"`
	Currency string `json:"currency"`
}

type combinedReportResponse struct {
	reporting.Result
	CurrencyMismatches []combinedCurrencyMismatch `json:"currency_mismatches,omitempty"`
	Nonprofit          bool                       `json:"nonprofit,omitempty"`
}

func registerReportGroupRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	settings := APIPrefix + "/settings/report-groups"
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r.Route(method, settings, reportGroupHandler(policy, "", false))
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		r.Route(method, settings+"/{group}/edit", reportGroupHandler(policy, "", false))
	}
	r.DELETE(settings+"/{group}", reportGroupHandler(policy, "", false))
	base := APIPrefix + "/report-groups/{group}/"
	for _, key := range []string{"income-statement", "balance-sheet", "cash-flow", "trial-balance"} {
		r.GET(base+key, reportGroupHandler(policy, key, false))
		r.GET(base+key+"/export/{format}", reportGroupHandler(policy, key, false))
		if key != "trial-balance" {
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				r.Route(method, base+key+"/sections", reportGroupHandler(policy, key, true))
			}
		}
	}
}

func reportGroupHandler(policy *access.Access, key string, sections bool) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		if !actor.IsStaff() {
			return access.ToAPIError(e, access.ErrAudienceForbidden)
		}

		method := e.Request.Method
		var input reportGroup
		var sectionInput []reporting.CombinedSection
		if method == http.MethodPost || method == http.MethodPut {
			if sections {
				err = decodeStrictJSON(e, &sectionInput)
			} else {
				err = decodeStrictJSON(e, &input)
			}
			if err != nil || input.ID != "" {
				return e.BadRequestError("Submit one valid report group.", nil)
			}
		}
		var result any
		status := http.StatusOK
		pdfGroupName := ""
		err = e.App.RunInTransaction(func(tx core.App) error {
			groupID := e.Request.PathValue("group")
			if groupID == "" && method == http.MethodGet {
				items, err := listReportGroups(tx, policy, actor)
				result = map[string]any{"items": items}
				return err
			}
			var record *core.Record
			if method == http.MethodPost {
				col, err := tx.FindCachedCollectionByNameOrId("report_groups")
				if err != nil {
					return err
				}
				record = core.NewRecord(col)
				record.Set("user", actor.ActorID)
				status = http.StatusCreated
			} else {
				var err error
				record, err = tx.FindRecordById("report_groups", groupID)
				if errors.Is(err, sql.ErrNoRows) {
					return ledger.ErrDocumentNotFound
				}
				if err != nil {
					return err
				}
			}
			owns := record.GetString("user") == actor.ActorID
			if method != http.MethodGet && !owns {
				return ledger.ErrDocumentNotFound
			}
			if method == http.MethodDelete {
				status = http.StatusNoContent
				return tx.Delete(record)
			}
			var companies []*access.AuthorizedTenant
			if method != http.MethodPost {
				var err error
				companies, err = policy.AuthorizeCombinedReport(tx, actor, record.GetStringSlice("companies"))
				if err != nil {
					return err
				}
			}
			if method == http.MethodPost || method == http.MethodPut && !sections {
				input.Name = strings.TrimSpace(input.Name)
				values := input.Companies
				if input.Name == "" || utf8RuneCount(input.Name) > 255 || len(values) < 2 || len(values) > 10 {
					return ledger.ErrInvalidDocument
				}
				if input.Updated != "" && input.Updated != record.GetString("updated") {
					return ledger.ErrDocumentConflict
				}
				var err error
				companies, err = policy.AuthorizeCombinedReport(tx, actor, values)
				if err != nil {
					return err
				}
				if len(companies) != len(values) {
					return ledger.ErrInvalidDocument
				}
				currency := companies[0].Company.GetString("currency_code")
				for _, company := range companies {
					if company.Company.GetString("currency_code") != currency {
						return ledger.ErrInvalidDocument
					}
				}
				if input.Settings.Lines == nil {
					input.Settings.Lines, err = reporting.DefaultCombinedLines(e.Request.Context(), tx, companies)
					if err != nil {
						return err
					}
				}
				if method == http.MethodPut {
					previous, err := projectReportGroup(record)
					if err != nil {
						return err
					}
					reporting.PruneRetypedCombinedLines(previous.Settings, input.Settings)
				}
				if err := reporting.ValidateCombinedSettings(e.Request.Context(), tx, companies, input.Settings); err != nil {
					return err
				}
				record.Set("name", input.Name)
				record.Set("companies", values)
				record.Set("currency_code", currency)
				record.Set("settings", input.Settings)
				if err := tx.Save(record); err != nil {
					return err
				}
			}
			group, err := projectReportGroup(record)
			if err != nil {
				return err
			}
			group.CanEdit = owns
			if sections {
				if method == http.MethodPut {
					if group.Settings.Sections == nil {
						group.Settings.Sections = map[string][]reporting.CombinedSection{}
					}
					group.Settings.Sections[key] = sectionInput
					if err := reporting.ValidateCombinedSettings(e.Request.Context(), tx, companies, group.Settings); err != nil {
						return err
					}
					record.Set("settings", group.Settings)
					if err := tx.Save(record); err != nil {
						return err
					}
				}
				result = map[string]any{"items": group.Settings.Sections[key], "can_edit": owns}
				return nil
			}
			if key == "" {
				labels, err := reporting.CompanyAccountLabels(e.Request.Context(), tx, companies)
				if err != nil {
					return err
				}
				group.AccountLabels = labels
				result = group
				return nil
			}
			groupCompany := core.NewRecord(companies[0].Company.Collection())
			pdfGroupName = group.Name
			// Laravel uses the current company's calendar for the default dates.
			// CurrentCompany verifies live membership before returning its timezone.
			calendar, err := companysettings.CurrentCompany(tx, actor.ActorID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if calendar == nil {
				groupCompany.Set("timezone", "UTC")
			} else {
				groupCompany.Set("timezone", calendar.GetString("timezone"))
			}
			paramKey := "reports." + key
			query := e.Request.URL.Query()
			if key == "cash-flow" || key == "balance-sheet" {
				query.Del("compare")
			}
			// Laravel's combined pages default to the current calendar year to
			// date, not the fiscal year the single-company statements use.
			if key == "income-statement" || key == "cash-flow" {
				today := ledger.CompanyToday(groupCompany)
				if query.Get("start") == "" && query.Get("range") == "" {
					query.Set("start", string(today)[:4]+"-01-01")
				}
				if query.Get("end") == "" {
					query.Set("end", string(today))
				}
			}
			params, err := reporting.ParseParameters(paramKey, query, groupCompany, time.Now())
			if err != nil {
				return err
			}
			statement, err := reporting.RunCombinedReport(e.Request.Context(), tx, companies, key, params, group.Settings, group.Currency)
			if err != nil {
				return err
			}
			response := combinedReportResponse{Result: statement, Nonprofit: true}
			for _, tenant := range companies {
				company := tenant.Company
				if current := company.GetString("currency_code"); current != group.Currency {
					response.CurrencyMismatches = append(response.CurrencyMismatches,
						combinedCurrencyMismatch{Company: company.GetString("name"), Currency: current})
				}
				switch company.GetString("organization_type") {
				case "club", "non_profit", "charity":
				default:
					response.Nonprofit = false
				}
			}
			result = response
			return nil
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		if status == http.StatusNoContent {
			return e.NoContent(status)
		}
		if format := e.Request.PathValue("format"); format != "" {
			if format == "pdf" {
				return streamReportPDF(e, pdfGroupName, result.(combinedReportResponse).Result)
			}
			return sendReportExport(e, format, "combined-"+key, result.(combinedReportResponse).Result)
		}
		return e.JSON(status, result)
	}
}

func projectReportGroup(record *core.Record) (reportGroup, error) {
	group := reportGroup{
		ID: record.Id, Name: record.GetString("name"), Currency: record.GetString("currency_code"),
		Companies: record.GetStringSlice("companies"), Updated: record.GetString("updated"),
	}
	err := json.Unmarshal([]byte(record.GetString("settings")), &group.Settings)
	return group, err
}

func listReportGroups(app core.App, policy *access.Access, actor *access.Principal) ([]reportGroup, error) {
	records, err := app.FindRecordsByFilter("report_groups", "", "name,id", 0, 0)
	if err != nil {
		return nil, err
	}
	items := make([]reportGroup, 0)
	for _, record := range records {
		if _, err := policy.AuthorizeCombinedReport(app, actor, record.GetStringSlice("companies")); err != nil {
			switch {
			case errors.Is(err, access.ErrAccessDenied), errors.Is(err, access.ErrSectionForbidden),
				errors.Is(err, access.ErrSectionDisabled), errors.Is(err, access.ErrCompanySetupIncomplete):
				continue
			default:
				return nil, err
			}
		}
		group, err := projectReportGroup(record)
		if err != nil {
			return nil, err
		}
		group.CanEdit = record.GetString("user") == actor.ActorID
		items = append(items, group)
	}
	return items, nil
}
