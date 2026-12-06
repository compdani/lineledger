package web

import (
	"bytes"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func registerDocumentPrintRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, base string) {
	for _, spec := range reporting.DocumentSpecs {
		handler := func(cheque bool) func(*core.RequestEvent) error {
			return func(e *core.RequestEvent) error {
				if spec.Path == "bill-payments" {
					return withBillPaymentPrintTenant(e, policy, func(tx core.App, tenant *access.AuthorizedTenant, id int64) (reporting.DocumentPDF, string, error) {
						return reporting.LoadDocument(tx, tenant.Company, spec, id, cheque)
					}, "inline")
				}
				return withDocumentPrintTenant(e, policy, spec.Section, func(tx core.App, tenant *access.AuthorizedTenant, id int64) (reporting.DocumentPDF, string, error) {
					return reporting.LoadDocument(tx, tenant.Company, spec, id, cheque)
				}, "inline")
			}
		}
		r.GET(base+"/"+spec.Path+"/{id}/print", handler(false))
		if spec.Path == "receipts" {
			r.GET(base+"/customer-receipts/{id}/print", handler(false))
		}
		if spec.Path == "bill-payments" {
			r.GET(base+"/"+spec.Path+"/{id}/print-cheque", handler(true))
		}
	}
	for _, route := range []struct{ path, disposition string }{{"print", "inline"}, {"download", "attachment"}} {
		r.GET(base+"/customers/{id}/statement/"+route.path, func(e *core.RequestEvent) error {
			return withDocumentPrintTenant(e, policy, auth.SectionCustomers, func(tx core.App, tenant *access.AuthorizedTenant, id int64) (reporting.DocumentPDF, string, error) {
				return reporting.CustomerStatementDocument(e.Request.Context(), tx, tenant, id, e.Request.URL.Query(), time.Now())
			}, route.disposition)
		})
	}
}

func withBillPaymentPrintTenant(e *core.RequestEvent, policy *access.Access, load func(core.App, *access.AuthorizedTenant, int64) (reporting.DocumentPDF, string, error), disposition string) error {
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
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested document wasn't found.", nil)
	}
	_, err = e.App.FindFirstRecordByFilter(ledger.CollectionBillPayments,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return e.NotFoundError("The requested document wasn't found.", nil)
	}
	if err != nil {
		return documentAPIError(e, err)
	}
	// Every bill-payments page is under Vendors in Laravel, whoever was paid.
	tenant, err = policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionVendors)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	var doc reporting.DocumentPDF
	var filename string
	if err := e.App.RunInTransaction(func(tx core.App) error {
		current, err := policy.AuthorizeSection(tx, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionVendors)
		if err != nil {
			return err
		}
		doc, filename, err = load(tx, current, id)
		return err
	}); err != nil {
		return documentAPIError(e, err)
	}
	var pdf bytes.Buffer
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		return err
	}
	filename = reporting.DocumentFilenameCharacters.ReplaceAllString(filename, "")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": filename + ".pdf"}))
	return e.Stream(http.StatusOK, "application/pdf", &pdf)
}

func withDocumentPrintTenant(e *core.RequestEvent, policy *access.Access, section auth.Section, load func(core.App, *access.AuthorizedTenant, int64) (reporting.DocumentPDF, string, error), disposition string) error {
	tenant, err := authorizeSectionRoute(e, policy, section)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested document wasn't found.", nil)
	}
	var doc reporting.DocumentPDF
	var filename string
	if err := e.App.RunInTransaction(func(tx core.App) error {
		current, err := policy.AuthorizeSection(tx, tenant.Principal, tenant.Company.GetString("slug"), section)
		if err != nil {
			return err
		}
		doc, filename, err = load(tx, current, id)
		return err
	}); err != nil {
		return documentAPIError(e, err)
	}
	var pdf bytes.Buffer
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		return err
	}
	filename = reporting.DocumentFilenameCharacters.ReplaceAllString(filename, "")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": filename + ".pdf"}))
	return e.Stream(http.StatusOK, "application/pdf", &pdf)
}
