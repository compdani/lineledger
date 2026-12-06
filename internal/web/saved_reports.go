package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

const (
	memorizedReports = "memorized_reports"
	memorizedGroups  = "memorized_report_groups"
	reportFavorites  = "report_favorites"
	reportPackages   = "report_packages"
)

type savedReport struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	ReportKey string          `json:"report_key,omitempty"`
	Group     string          `json:"group,omitempty"`
	Settings  json.RawMessage `json:"settings,omitempty"`
	SortOrder int             `json:"sort_order,omitempty"`
	Updated   string          `json:"updated,omitempty"`
}

type packageReport struct {
	ReportKey string     `json:"report_key"`
	Label     string     `json:"label,omitempty"`
	Query     url.Values `json:"query,omitempty"`
}

type reportPackageSettings struct {
	Title           string          `json:"title,omitempty"`
	Subtitle        string          `json:"subtitle,omitempty"`
	Preset          string          `json:"period_preset,omitempty"`
	Compare         string          `json:"comparison_basis,omitempty"`
	ShowCover       *bool           `json:"show_cover,omitempty"`
	ShowLogo        *bool           `json:"show_logo,omitempty"`
	ShowTOC         *bool           `json:"show_toc,omitempty"`
	PreliminaryText string          `json:"preliminary_text,omitempty"`
	EndNotes        string          `json:"end_notes,omitempty"`
	Items           []packageReport `json:"items"`
}

type reportBundle struct {
	Package *savedReport       `json:"package,omitempty"`
	Items   []reporting.Result `json:"items"`
}

func registerSavedReportRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, engine *reporting.Engine, base string) {
	for _, resource := range []struct{ path, collection string }{
		{"/memorized", memorizedReports}, {"/memorized-groups", memorizedGroups},
		{"/favorites", reportFavorites}, {"/management", reportPackages},
	} {
		path := base + resource.path
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			r.Route(method, path, savedReportHandler(policy, engine, resource.collection, false))
		}
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			r.Route(method, path+"/{saved}", savedReportHandler(policy, engine, resource.collection, false))
		}
		if resource.collection != reportFavorites {
			r.GET(path+"/{saved}/run", savedReportHandler(policy, engine, resource.collection, true))
			r.GET(path+"/{saved}/export/{format}", savedReportHandler(policy, engine, resource.collection, true))
		}
	}
}

func savedReportHandler(policy *access.Access, engine *reporting.Engine, collection string, run bool) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		format := e.Request.PathValue("format")
		var input savedReport
		method := e.Request.Method
		if method == http.MethodPost || method == http.MethodPut {
			if err := decodeStrictJSON(e, &input); err != nil {
				return e.BadRequestError("Submit one valid saved report.", nil)
			}
			if input.ID != "" {
				return e.BadRequestError("The body must omit the ID.", nil)
			}
		}
		status := http.StatusOK
		var result any
		err = e.App.RunInTransaction(func(tx core.App) error {
			tenant, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			})
			if err != nil {
				return err
			}
			id := e.Request.PathValue("saved")
			bind := dbx.Params{"company": tenant.Company.Id, "user": tenant.Principal.ActorID}
			filter := "company = {:company} && user = {:user}"
			if id == "" && method == http.MethodGet {
				sort := "name,id"
				if collection == reportFavorites {
					sort = "report_key,id"
				} else if collection == memorizedReports || collection == memorizedGroups {
					sort = "sort_order,name,id"
				}
				records, err := tx.FindRecordsByFilter(collection, filter, sort, 0, 0, bind)
				if err != nil {
					return err
				}
				items := make([]savedReport, 0, len(records))
				for _, record := range records {
					items = append(items, projectSavedReport(record))
				}
				result = map[string]any{"items": items}
				return nil
			}
			var record *core.Record
			if method == http.MethodPost {
				if collection == reportFavorites {
					bind["key"] = input.ReportKey
					record, err = tx.FindFirstRecordByFilter(collection, filter+" && report_key = {:key}", bind)
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
				}
				if record == nil {
					col, err := tx.FindCachedCollectionByNameOrId(collection)
					if err != nil {
						return err
					}
					record = core.NewRecord(col)
					record.Set("company", tenant.Company.Id)
					record.Set("user", tenant.Principal.ActorID)
					if collection == memorizedReports || collection == memorizedGroups {
						var last int
						_ = tx.DB().NewQuery("SELECT COALESCE(MAX(sort_order), -1) FROM " + collection + " WHERE company = {:company} AND user = {:user}").
							Bind(bind).Row(&last)
						record.Set("sort_order", last+1)
					}
					status = http.StatusCreated
				}
			} else {
				bind["id"] = id
				record, err = tx.FindFirstRecordByFilter(collection, filter+" && id = {:id}", bind)
				if errors.Is(err, sql.ErrNoRows) {
					return ledger.ErrDocumentNotFound
				}
				if err != nil {
					return err
				}
			}
			switch {
			case run:
				if format == "zip" && collection == memorizedGroups {
					result, err = buildMemorizedGroupZIP(e, tx, tenant, engine, record, time.Now())
					return err
				}
				result, err = runSavedReports(e, tx, tenant, engine, record)
				return err
			case method == http.MethodGet:
				result = projectSavedReport(record)
			case method == http.MethodDelete:
				status = http.StatusNoContent
				return tx.Delete(record)
			default:
				if input.Updated != "" && input.Updated != record.GetString("updated") {
					return ledger.ErrDocumentConflict
				}
				if err := setSavedReport(e, tx, tenant, engine, record, input); err != nil {
					return err
				}
				if err := tx.Save(record); err != nil {
					return err
				}
				result = projectSavedReport(record)
			}
			return nil
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		if status == http.StatusNoContent {
			return e.NoContent(status)
		}
		if format != "" {
			switch bundle := result.(type) {
			case zipBundle:
				return streamZipBundle(e, bundle)
			case reporting.Result:
				if format == "pdf" {
					company, err := e.App.FindRecordById("companies", tenant.Company.Id)
					if err != nil {
						return err
					}
					return streamReportPDF(e, company.GetString("name"), bundle)
				}
				return sendReportExport(e, format, strings.TrimPrefix(bundle.Key, "reports."), bundle)
			case reportBundle:
				return exportSavedBundle(e, e.App, tenant, engine, collection, bundle, format)
			}
		}
		return e.JSON(status, result)
	}
}

func projectSavedReport(record *core.Record) savedReport {
	result := savedReport{
		ID: record.Id, Name: record.GetString("name"), Group: record.GetString("group"),
		ReportKey: record.GetString("report_key"), Updated: record.GetString("updated"),
		SortOrder: record.GetInt("sort_order"),
	}
	if settings := []byte(record.GetString("settings")); json.Valid(settings) {
		result.Settings = settings
	}
	return result
}

func setSavedReport(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, engine *reporting.Engine, record *core.Record, input savedReport) error {
	collection := record.Collection().Name
	if collection != reportFavorites {
		name := strings.TrimSpace(input.Name)
		if name == "" || utf8RuneCount(name) > 255 {
			return ledger.ErrInvalidDocument
		}
		record.Set("name", name)
	}
	if collection == memorizedGroups {
		return nil
	}
	if collection == reportPackages {
		var settings reportPackageSettings
		if json.Unmarshal(input.Settings, &settings) != nil || len(settings.Items) > 20 ||
			utf8RuneCount(settings.Title) > 255 || utf8RuneCount(settings.Subtitle) > 255 ||
			utf8RuneCount(settings.PreliminaryText) > 10000 || utf8RuneCount(settings.EndNotes) > 10000 {
			return ledger.ErrInvalidDocument
		}
		if settings.Preset == "" {
			settings.Preset = "last_month"
		}
		if !reporting.ValidPackagePreset(settings.Preset) ||
			!slices.Contains([]string{"", "off", "prior_period", "prior_year"}, settings.Compare) {
			return ledger.ErrInvalidDocument
		}
		now := time.Now()
		if _, err := reporting.PackagePeriod(tenant.Company, settings.Preset, now); err != nil {
			return err
		}
		for _, item := range settings.Items {
			if _, _, err := engine.Prepare(tx, tenant.Principal, tenant.Company.Id, item.ReportKey, item.Query, now); err != nil {
				return err
			}
		}
		record.Set("settings", settings)
		return nil
	}
	var query url.Values
	if len(input.Settings) > 0 && json.Unmarshal(input.Settings, &query) != nil {
		return ledger.ErrInvalidDocument
	}
	if _, _, err := engine.Prepare(tx, tenant.Principal, tenant.Company.Id, input.ReportKey, query, time.Now()); err != nil {
		return err
	}
	record.Set("report_key", input.ReportKey)
	if collection == reportFavorites {
		return nil
	}
	if input.Group != "" {
		_, err := tx.FindFirstRecordByFilter(memorizedGroups,
			"id = {:id} && company = {:company} && user = {:user}",
			dbx.Params{"id": input.Group, "company": tenant.Company.Id, "user": tenant.Principal.ActorID})
		if errors.Is(err, sql.ErrNoRows) {
			return ledger.ErrDocumentNotFound
		}
		if err != nil {
			return err
		}
	}
	record.Set("group", input.Group)
	record.Set("settings", query)
	return nil
}

func runSavedReports(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, engine *reporting.Engine, record *core.Record) (any, error) {
	now := time.Now()
	run := func(key string, query url.Values) (reporting.Result, error) {
		return engine.RunInTx(e.Request.Context(), tx, tenant.Principal, tenant.Company.Id, key, query, now, true)
	}
	runMemorized := func(saved *core.Record) (reporting.Result, error) {
		var query url.Values
		if err := json.Unmarshal([]byte(saved.GetString("settings")), &query); err != nil {
			return reporting.Result{}, err
		}
		return run(saved.GetString("report_key"), query)
	}
	switch record.Collection().Name {
	case memorizedReports:
		return runMemorized(record)
	case memorizedGroups:
		rows, err := tx.FindRecordsByFilter(memorizedReports, "company = {:company} && user = {:user} && group = {:group}",
			"name,id", 0, 0, dbx.Params{"company": tenant.Company.Id, "user": tenant.Principal.ActorID, "group": record.Id})
		if err != nil {
			return nil, err
		}
		results := make([]reporting.Result, 0, len(rows))
		for _, saved := range rows {
			result, err := runMemorized(saved)
			if err != nil {
				return nil, err
			}
			results = append(results, result)
		}
		return reportBundle{Items: results}, nil
	case reportPackages:
		var settings reportPackageSettings
		if err := json.Unmarshal([]byte(record.GetString("settings")), &settings); err != nil {
			return nil, err
		}
		preset := reporting.PackagePreset(settings.Preset)
		period, err := reporting.PackagePeriod(tenant.Company, preset, now)
		if err != nil {
			return nil, err
		}
		results := make([]reporting.Result, 0, len(settings.Items))
		for _, item := range settings.Items {
			query := item.Query
			if query == nil {
				query = url.Values{}
			}
			query.Set("range", preset)
			query.Set("start", period.Start)
			query.Set("end", period.End)
			query.Set("as_of", period.End)
			query.Set("from", period.Start)
			query.Set("to", period.End)
			query.Set("year", period.End[:4])
			query.Set("compare", "off")
			switch item.ReportKey {
			case "reports.income-statement", "reports.cash-flow", "reports.balance-sheet", "reports.sales-by-customer",
				"reports.sales-by-item", "reports.sales-by-rep", "reports.purchases-by-item", "reports.purchases-by-vendor":
				query.Set("compare", settings.Compare)
			}
			result, err := run(item.ReportKey, query)
			if err != nil {
				return nil, err
			}
			results = append(results, result)
		}
		pkg := projectSavedReport(record)
		return reportBundle{Package: &pkg, Items: results}, nil
	}
	return nil, ledger.ErrDocumentNotFound
}
