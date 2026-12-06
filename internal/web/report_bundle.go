package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

// zipBundle is a fully rendered memorized-group archive, streamed after the
// ownership transaction commits.
type zipBundle struct {
	name string
	data []byte
}

// exportSavedBundle streams a PDF or spreadsheet for a saved report or a
// management package. Management packages use the same single PDF renderer as
// every other report.
func exportSavedBundle(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, engine *reporting.Engine, collection string, bundle reportBundle, format string) error {
	switch format {
	case "csv", "xlsx":
		return sendReportExport(e, format, strings.ReplaceAll(collection, "_", "-"), bundle.Items...)
	case "pdf":
		company, err := tx.FindRecordById("companies", tenant.Company.Id)
		if err != nil {
			return err
		}
		if bundle.Package == nil {
			if len(bundle.Items) != 1 {
				return e.BadRequestError("Choose csv or xlsx.", nil)
			}
			return streamReportPDF(e, company.GetString("name"), bundle.Items[0])
		}
		var settings reportPackageSettings
		if err := json.Unmarshal(bundle.Package.Settings, &settings); err != nil {
			return ledger.ErrInvalidDocument
		}
		return streamPackagePDF(e, tx, company, *bundle.Package, settings, bundle.Items)
	default:
		return e.BadRequestError("Choose csv, xlsx or pdf.", nil)
	}
}

func streamReportPDF(e *core.RequestEvent, company string, result reporting.Result) error {
	var pdf bytes.Buffer
	if err := reporting.PrintPDF(&pdf, company, result); err != nil {
		return err
	}
	name := reporting.FileName(result.Key, result) + ".pdf"
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	return e.Stream(http.StatusOK, "application/pdf", &pdf)
}

// streamPackagePDF assembles the management package. The package's period is
// re-resolved at download time against the company's local calendar, so
// "Last Month" always covers the most recent completed month. Every item is
// re-authorized before rendering; a report the owner can no longer open
// refuses the whole download instead of silently shrinking the package.
func streamPackagePDF(e *core.RequestEvent, tx core.App, company *core.Record, saved savedReport, settings reportPackageSettings, items []reporting.Result) error {
	at := time.Now()
	period, err := reporting.PackagePeriod(company, settings.Preset, at)
	if err != nil {
		return err
	}
	title := strings.TrimSpace(settings.Title)
	if title == "" {
		title = saved.Name
	}
	show := func(value *bool) bool { return value == nil || *value }
	pkg := reporting.ReportPackage{
		Company: company.GetString("name"), Title: title, Subtitle: settings.Subtitle,
		Period: period.Start + " – " + period.End, Comparison: reporting.ComparisonLabel(settings.Compare),
		ShowCover: show(settings.ShowCover), ShowTOC: show(settings.ShowTOC),
		Preliminary: settings.PreliminaryText, EndNotes: settings.EndNotes,
	}
	if pkg.ShowCover && show(settings.ShowLogo) {
		kind := companies.BrandingDocumentLogo
		if strings.TrimSpace(company.GetString(kind)) == "" {
			kind = companies.BrandingLogo
		}
		if data, _, err := companies.BrandingLogoBytes(tx, company, kind); err == nil {
			pkg.Logo = data
			// The setting is in CSS pixels, 96 to the inch.
			pkg.LogoHeight = float64(company.GetInt("document_logo_max_height")) * 25.4 / 96
		}
	}
	for i, item := range settings.Items {
		if i >= len(items) || !reporting.Printable(item.ReportKey) {
			continue
		}
		label := strings.TrimSpace(item.Label)
		if label == "" {
			label = reporting.Label(item.ReportKey)
		}
		pkg.Reports = append(pkg.Reports, reporting.PackageReport{Label: label, Result: items[i]})
	}
	if len(pkg.Reports) == 0 {
		return e.BadRequestError("None of the reports in this package can be rendered as PDF.", nil)
	}
	var pdf bytes.Buffer
	if err := reporting.PrintPackagePDF(&pdf, pkg); err != nil {
		return err
	}
	name := companies.Slugify(saved.Name)
	if name == "" {
		name = "management-reports"
	}
	name += "-" + period.Start + "-" + period.End + ".pdf"
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	return e.Stream(http.StatusOK, "application/pdf", &pdf)
}

// buildMemorizedGroupZIP renders every PDF-capable report in a memorized
// group. Reports that left the catalog or that this member may no longer open
// are skipped, matching Laravel's ReportBundleBuilder; a group with nothing
// renderable is refused rather than producing an empty archive.
func buildMemorizedGroupZIP(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, engine *reporting.Engine, group *core.Record, at time.Time) (zipBundle, error) {
	company, err := tx.FindRecordById("companies", tenant.Company.Id)
	if err != nil {
		return zipBundle{}, err
	}
	rows, err := tx.FindRecordsByFilter("memorized_reports",
		"company = {:company} && user = {:user} && group = {:group}",
		"name,id", 0, 0, dbx.Params{
			"company": tenant.Company.Id, "user": tenant.Principal.ActorID, "group": group.Id,
		})
	if err != nil {
		return zipBundle{}, err
	}
	var reports []reporting.BundleReport
	for _, row := range rows {
		key := row.GetString("report_key")
		if !reporting.Printable(key) || !engine.Available(key) {
			continue
		}
		var query url.Values
		if queryJSON := row.GetString("settings"); queryJSON != "" {
			if err := json.Unmarshal([]byte(queryJSON), &query); err != nil {
				return zipBundle{}, err
			}
		}
		if _, _, err := engine.Prepare(tx, tenant.Principal, tenant.Company.Id, key, query, at); err != nil {
			if reportAccessDenied(err) {
				continue
			}
			return zipBundle{}, err
		}
		result, err := engine.RunInTx(e.Request.Context(), tx, tenant.Principal, tenant.Company.Id, key, query, at, true)
		if err != nil {
			return zipBundle{}, err
		}
		reports = append(reports, reporting.BundleReport{Name: row.GetString("name"), Result: result})
	}
	if len(reports) == 0 {
		return zipBundle{}, ledger.ErrInvalidCommand
	}
	var buffer bytes.Buffer
	if err := reporting.PrintBundleZIP(&buffer, company.GetString("name"), reports); err != nil {
		return zipBundle{}, err
	}
	name := companies.Slugify(group.GetString("name"))
	if name == "" {
		name = "memorized"
	}
	name += "-reports-" + string(ledger.CompanyToday(company)) + ".zip"
	return zipBundle{name: name, data: buffer.Bytes()}, nil
}

func streamZipBundle(e *core.RequestEvent, bundle zipBundle) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": bundle.name}))
	return e.Stream(http.StatusOK, "application/zip", bytes.NewReader(bundle.data))
}

func reportAccessDenied(err error) bool {
	return errors.Is(err, access.ErrAccessDenied) || errors.Is(err, access.ErrSectionForbidden) ||
		errors.Is(err, access.ErrSectionDisabled) || errors.Is(err, access.ErrCompanySetupIncomplete) ||
		errors.Is(err, access.ErrAudienceForbidden) || errors.Is(err, access.ErrLegalAcceptanceRequired)
}
