package web

import (
	"bytes"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/stripe"
)

const (
	portalCustomerInvoicesPath  = APIPrefix + "/portal/customer/{slug}/invoices"
	portalCustomerStatementPath = APIPrefix + "/portal/customer/{slug}/statement"
)

// portalInvoiceStatuses are the invoice states a customer may see. Drafts and
// voided invoices stay hidden from the portal exactly as Laravel's dashboard
// and document controller only expose live receivables.
var portalInvoiceStatuses = []string{"posted", "partial", "paid"}

type portalCompanyView struct {
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	CurrencyCode string `json:"currency_code"`
}

type portalCustomerView struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type portalInvoiceList struct {
	Customer            portalCustomerView   `json:"customer"`
	Company             portalCompanyView    `json:"company"`
	Items               []portalInvoiceEntry `json:"items"`
	TotalDueCents       int64                `json:"total_due_cents"`
	PayableCents        int64                `json:"payable_cents"`
	PaymentInstructions string               `json:"payment_instructions"`
	PaymentsEnabled     bool                 `json:"payments_enabled"`
}

type portalInvoiceEntry struct {
	ID              int64  `json:"id"`
	InvoiceNo       string `json:"invoice_no"`
	InvoiceDate     string `json:"invoice_date"`
	DueDate         string `json:"due_date"`
	Status          string `json:"status"`
	SubtotalCents   int64  `json:"subtotal_cents"`
	TaxCents        int64  `json:"tax_cents"`
	TotalCents      int64  `json:"total_cents"`
	AmountPaidCents int64  `json:"amount_paid_cents"`
	ReconciledCents int64  `json:"reconciled_cents"`
	BalanceCents    int64  `json:"balance_cents"`
	CurrencyCode    string `json:"currency_code"`
	Open            bool   `json:"open"`
}

type portalInvoiceLine struct {
	Description       string `json:"description"`
	Quantity          string `json:"quantity"`
	UnitPriceCents    int64  `json:"unit_price_cents"`
	LineSubtotalCents int64  `json:"line_subtotal_cents"`
	LineTaxCents      int64  `json:"line_tax_cents"`
	LineTotalCents    int64  `json:"line_total_cents"`
}

type portalInvoiceDetail struct {
	portalInvoiceEntry
	CustomerPO          string                               `json:"customer_po"`
	Lines               []portalInvoiceLine                  `json:"lines"`
	PaymentSchedule     []ledger.InvoicePaymentRequestResult `json:"payment_schedule"`
	ShowPaymentSchedule bool                                 `json:"show_payment_schedule"`
	PaymentInstructions string                               `json:"payment_instructions"`
	PaymentsEnabled     bool                                 `json:"payments_enabled"`
}

type portalStatement struct {
	Customer          portalCustomerView   `json:"customer"`
	Company           portalCompanyView    `json:"company"`
	Start             string               `json:"start"`
	End               string               `json:"end"`
	OpeningCents      int64                `json:"opening_cents"`
	PeriodDebitCents  int64                `json:"period_debit_cents"`
	PeriodCreditCents int64                `json:"period_credit_cents"`
	ClosingCents      int64                `json:"closing_cents"`
	Lines             []portalStatementRow `json:"lines"`
}

type portalStatementRow struct {
	Date         string `json:"date"`
	Type         string `json:"type"`
	DocNo        string `json:"doc_no"`
	Memo         string `json:"memo"`
	DebitCents   int64  `json:"debit_cents"`
	CreditCents  int64  `json:"credit_cents"`
	RunningCents int64  `json:"running_cents"`
}

// registerPortalRoutes mounts the customer payment portal data API, its PDF
// downloads, and the staff enrollment helpers. It assumes the employee portal
// routes are registered separately by RegisterTaxAndPortalRoutes.
func registerPortalRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, payments *stripe.Service) {
	r.GET(portalCustomerInvoicesPath, func(e *core.RequestEvent) error {
		return portalCustomerInvoices(e, policy, payments)
	})
	r.GET(portalCustomerInvoicesPath+"/{id}", func(e *core.RequestEvent) error {
		return portalCustomerInvoice(e, policy, payments)
	})
	r.GET(portalCustomerInvoicesPath+"/{id}/pdf", func(e *core.RequestEvent) error {
		return portalCustomerInvoicePDF(e, policy)
	})
	r.GET(portalCustomerStatementPath, func(e *core.RequestEvent) error {
		return portalCustomerStatement(e, policy)
	})
	r.GET(portalCustomerStatementPath+"/pdf", func(e *core.RequestEvent) error {
		return portalCustomerStatementPDF(e, policy)
	})
	registerPortalStaffRoutes(r, policy, payments)
}

// portalCustomerContext authorizes the customer portal and resolves the
// signed-in account's linked contact for the route company. It denies access
// when the contact is no longer an active customer, so deactivating the contact
// stops the next request even though the portal account's session token lives on.
func portalCustomerContext(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, *core.Record, error) {
	tenant, err := authorizePortal(e, policy, access.ActorCustomer)
	if err != nil {
		return nil, nil, err
	}
	contact, err := portalLinkedContact(e.App, tenant)
	if err != nil {
		return nil, nil, access.ToAPIError(e, err)
	}
	if !contact.GetBool("is_customer") || !contact.GetBool("is_active") {
		return nil, nil, access.ToAPIError(e, access.ErrAccessDenied)
	}
	return tenant, contact, nil
}

func portalCompanyProjection(company *core.Record) portalCompanyView {
	return portalCompanyView{
		Name:         company.GetString("name"),
		Slug:         company.GetString("slug"),
		CurrencyCode: company.GetString("currency_code"),
	}
}

func portalCustomerProjection(contact *core.Record) portalCustomerView {
	return portalCustomerView{
		ID:    int64(contact.GetFloat("public_id")),
		Name:  contact.GetString("display_name"),
		Email: contact.GetString("email"),
	}
}

func portalInvoiceProjection(record *core.Record, company *core.Record) portalInvoiceEntry {
	total := record.GetInt64("total_cents")
	paid := record.GetInt64("amount_paid_cents")
	reconciled := record.GetInt64("reconciled_cents")
	status := record.GetString("status")
	balance := total - paid - reconciled
	currency := strings.TrimSpace(record.GetString("currency_code"))
	if currency == "" {
		currency = company.GetString("currency_code")
	}
	return portalInvoiceEntry{
		ID:              int64(record.GetFloat("public_id")),
		InvoiceNo:       record.GetString("invoice_no"),
		InvoiceDate:     record.GetString("invoice_date"),
		DueDate:         record.GetString("due_date"),
		Status:          status,
		SubtotalCents:   record.GetInt64("subtotal_cents"),
		TaxCents:        record.GetInt64("tax_cents"),
		TotalCents:      total,
		AmountPaidCents: paid,
		ReconciledCents: reconciled,
		BalanceCents:    balance,
		CurrencyCode:    currency,
		Open:            (status == "posted" || status == "partial") && balance > 0,
	}
}

func portalCustomerInvoices(e *core.RequestEvent, policy *access.Access, payments *stripe.Service) error {
	tenant, contact, err := portalCustomerContext(e, policy)
	if err != nil {
		return err
	}
	records, err := e.App.FindRecordsByFilter(
		ledger.CollectionInvoices,
		"company = {:company} && contact = {:contact} && deleted_at = ''",
		"due_date,invoice_date,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "contact": contact.Id},
	)
	if err != nil {
		return e.InternalServerError("Couldn't load invoices.", err)
	}
	items := make([]portalInvoiceEntry, 0, len(records))
	var totalDue, payable int64
	for _, record := range records {
		entry := portalInvoiceProjection(record, tenant.Company)
		if !slicesContains(portalInvoiceStatuses, entry.Status) {
			continue
		}
		if entry.Open {
			totalDue += entry.BalanceCents
			if entry.CurrencyCode == "USD" {
				payable += entry.BalanceCents
			}
		}
		items = append(items, entry)
	}
	return e.JSON(http.StatusOK, portalInvoiceList{
		Customer:            portalCustomerProjection(contact),
		Company:             portalCompanyProjection(tenant.Company),
		Items:               items,
		TotalDueCents:       totalDue,
		PaymentsEnabled:     payments.PaymentsEnabled(e.App, tenant.Company),
		PayableCents:        payable,
		PaymentInstructions: portalPaymentInstructions(tenant.Company),
	})
}

func portalCustomerInvoice(e *core.RequestEvent, policy *access.Access, payments *stripe.Service) error {
	tenant, contact, err := portalCustomerContext(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	record, err := findPortalInvoice(e.App, tenant.Company.Id, contact.Id, id)
	if err != nil {
		return portalDocumentError(e, err)
	}
	lines, err := e.App.FindRecordsByFilter(
		ledger.CollectionInvoiceLines,
		"company = {:company} && invoice = {:invoice}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "invoice": record.Id},
	)
	if err != nil {
		return e.InternalServerError("Couldn't load the invoice lines.", err)
	}
	entry := portalInvoiceProjection(record, tenant.Company)
	detail := portalInvoiceDetail{
		portalInvoiceEntry:  entry,
		CustomerPO:          record.GetString("customer_po"),
		Lines:               make([]portalInvoiceLine, 0, len(lines)),
		PaymentSchedule:     []ledger.InvoicePaymentRequestResult{},
		ShowPaymentSchedule: portalShowPaymentSchedule(tenant.Company),
		PaymentInstructions: portalPaymentInstructions(tenant.Company),
		PaymentsEnabled:     payments.PaymentsEnabled(e.App, tenant.Company) && entry.CurrencyCode == "USD",
	}
	if detail.ShowPaymentSchedule {
		if schedule, err := ledger.InvoicePaymentScheduleFor(e.App, record); err == nil {
			detail.PaymentSchedule = schedule.Requests
		}
	}
	for _, line := range lines {
		detail.Lines = append(detail.Lines, portalInvoiceLine{
			Description:       line.GetString("description"),
			Quantity:          line.GetString("quantity"),
			UnitPriceCents:    line.GetInt64("unit_price_cents"),
			LineSubtotalCents: line.GetInt64("line_subtotal_cents"),
			LineTaxCents:      line.GetInt64("line_tax_cents"),
			LineTotalCents:    line.GetInt64("line_total_cents"),
		})
	}
	return e.JSON(http.StatusOK, detail)
}

func portalCustomerStatement(e *core.RequestEvent, policy *access.Access) error {
	tenant, contact, err := portalCustomerContext(e, policy)
	if err != nil {
		return err
	}
	start, end, err := portalStatementRange(tenant.Company, e.Request.URL.Query())
	if err != nil {
		return e.BadRequestError("The statement end date must be on or after the start date.", nil)
	}
	table, err := portalStatementTable(e, tenant, contact, start, end)
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, portalStatementPayload(tenant.Company, contact, table, start, end))
}

func portalCustomerInvoicePDF(e *core.RequestEvent, policy *access.Access) error {
	tenant, contact, err := portalCustomerContext(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	if _, err := findPortalInvoice(e.App, tenant.Company.Id, contact.Id, id); err != nil {
		return portalDocumentError(e, err)
	}
	doc, filename, err := reporting.LoadDocument(e.App, tenant.Company, reporting.DocumentSpecs[0], id, false)
	if err != nil {
		return portalDocumentError(e, err)
	}
	return portalStreamPDF(e, doc, filename, "inline")
}

func portalCustomerStatementPDF(e *core.RequestEvent, policy *access.Access) error {
	tenant, contact, err := portalCustomerContext(e, policy)
	if err != nil {
		return err
	}
	start, end, err := portalStatementRange(tenant.Company, e.Request.URL.Query())
	if err != nil {
		return e.BadRequestError("The statement end date must be on or after the start date.", nil)
	}
	values := url.Values{"type": {"activity"}, "start": {start}, "end": {end}}
	doc, _, err := reporting.CustomerStatementDocument(e.Request.Context(), e.App, tenant, int64(contact.GetFloat("public_id")), values, time.Now())
	if err != nil {
		return portalDocumentError(e, err)
	}
	filename := "statement-" + start + "-to-" + end
	return portalStreamPDF(e, doc, filename, "attachment")
}

func portalStreamPDF(e *core.RequestEvent, doc reporting.DocumentPDF, filename, disposition string) error {
	var pdf bytes.Buffer
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		return err
	}
	filename = reporting.DocumentFilenameCharacters.ReplaceAllString(filename, "")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": filename + ".pdf"}))
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.Stream(http.StatusOK, "application/pdf", &pdf)
}

func portalDocumentError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrDocumentNotFound), errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("The requested document wasn't found.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

func findPortalInvoice(app core.App, companyID, contactID string, publicID int64) (*core.Record, error) {
	record, err := app.FindFirstRecordByFilter(
		ledger.CollectionInvoices,
		"company = {:company} && contact = {:contact} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "contact": contactID, "id": publicID},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return nil, err
	}
	if !slicesContains(portalInvoiceStatuses, record.GetString("status")) {
		return nil, ledger.ErrDocumentNotFound
	}
	return record, nil
}

// portalStatementTable builds the same AR activity table the staff Contact
// statement report uses, scoped to the portal contact.
func portalStatementTable(e *core.RequestEvent, tenant *access.AuthorizedTenant, contact *core.Record, start, end string) (reporting.Table, error) {
	tables, err := reporting.ContactStatement(e.Request.Context(), e.App, tenant, reporting.Parameters{
		Contact: int64(contact.GetFloat("public_id")),
		Start:   start,
		End:     end,
		Kind:    "ar",
	})
	if err != nil {
		return reporting.Table{}, portalDocumentError(e, err)
	}
	if len(tables) == 0 {
		return reporting.Table{}, e.InternalServerError("The statement could not be built.", nil)
	}
	return tables[0], nil
}

func portalStatementPayload(company, contact *core.Record, table reporting.Table, start, end string) portalStatement {
	result := portalStatement{
		Customer:          portalCustomerProjection(contact),
		Company:           portalCompanyProjection(company),
		Start:             start,
		End:               end,
		OpeningCents:      portalCents(table.Totals["opening"]),
		PeriodDebitCents:  portalCents(table.Totals["period_debit"]),
		PeriodCreditCents: portalCents(table.Totals["period_credit"]),
		ClosingCents:      portalCents(table.Totals["closing"]),
		Lines:             make([]portalStatementRow, 0, len(table.Rows)),
	}
	for _, row := range table.Rows {
		value := func(key string) string {
			text, _ := row.Values[key].(string)
			return text
		}
		result.Lines = append(result.Lines, portalStatementRow{
			Date:         value("date"),
			Type:         value("type"),
			DocNo:        value("doc_no"),
			Memo:         value("memo"),
			DebitCents:   portalCents(row.Values["debit"]),
			CreditCents:  portalCents(row.Values["credit"]),
			RunningCents: portalCents(row.Values["running"]),
		})
	}
	return result
}

func portalCents(value any) int64 {
	switch amount := value.(type) {
	case ledger.Cents:
		return int64(amount)
	case int64:
		return amount
	case int:
		return int64(amount)
	case float64:
		return int64(amount)
	default:
		return 0
	}
}

// portalStatementRange applies Laravel's portal defaults: 1 January of the
// company's current year through today, in the company time zone.
func portalStatementRange(company *core.Record, query url.Values) (string, string, error) {
	loc := time.UTC
	if zone := strings.TrimSpace(company.GetString("timezone")); zone != "" {
		if loaded, err := time.LoadLocation(zone); err == nil {
			loc = loaded
		}
	}
	now := time.Now().In(loc)
	end := strings.TrimSpace(query.Get("end"))
	if end == "" {
		end = now.Format(time.DateOnly)
	} else if _, err := time.Parse(time.DateOnly, end); err != nil {
		return "", "", err
	}
	start := strings.TrimSpace(query.Get("start"))
	if start == "" {
		start = time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc).Format(time.DateOnly)
	} else if _, err := time.Parse(time.DateOnly, start); err != nil {
		return "", "", err
	}
	if start > end {
		return "", "", ledger.ErrInvalidDate
	}
	return start, end, nil
}

func portalShowPaymentSchedule(company *core.Record) bool {
	var settings struct {
		InvoiceSettings struct {
			ShowPaymentSchedule *bool `json:"show_payment_schedule"`
		} `json:"invoice_settings"`
	}
	_ = company.UnmarshalJSONField("settings", &settings)
	return settings.InvoiceSettings.ShowPaymentSchedule == nil || *settings.InvoiceSettings.ShowPaymentSchedule
}

func portalPaymentInstructions(company *core.Record) string {
	var settings struct {
		InvoiceSettings struct {
			PaymentInstructions string `json:"payment_instructions"`
		} `json:"invoice_settings"`
	}
	_ = company.UnmarshalJSONField("settings", &settings)
	return strings.TrimSpace(settings.InvoiceSettings.PaymentInstructions)
}

func slicesContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func int64PublicID(record *core.Record) int64 {
	if record == nil {
		return 0
	}
	return int64(record.GetFloat("public_id"))
}

func portalContactRef(contact *core.Record) string {
	return strconv.FormatInt(int64PublicID(contact), 10)
}
