package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
)

const recurringDocumentCollection = "recurring_documents"

type recurringDocumentContent struct {
	ContactID       int64                      `json:"contact_id"`
	NewContactName  string                     `json:"new_contact_name,omitempty"`
	Memo            string                     `json:"memo"`
	BillType        string                     `json:"bill_type,omitempty"`
	VendorReference string                     `json:"vendor_reference,omitempty"`
	Lines           []ledger.DocumentLineInput `json:"lines"`
}

type recurringDocumentInput struct {
	recurringScheduleInput
	recurringDocumentContent
	Mode    string `json:"automation_mode"`
	TermsID int64  `json:"terms_id"`
}

type recurringDocumentView struct {
	recurringDocumentInput
	ContactName string `json:"contact_name,omitempty"`
	ID          string `json:"id"`
	RecordID    string `json:"record_id"`
	Type        string `json:"document_type"`
	NextRunDate string `json:"next_run_date"`
	Generated   int64  `json:"occurrences_generated"`
	LastRun     string `json:"last_generated_at"`
	PauseReason string `json:"paused_reason"`
	Updated     string `json:"updated"`
}

// recurringDocumentSections are the two sections that reach Laravel's shared
// recurring page. Section::forRouteName maps recurring.* to both, and
// EnsureSectionAccess grants the page when the member can reach either; the
// form itself then lets that member create an invoice or a bill schedule.
var recurringDocumentSections = []auth.Section{auth.SectionCustomers, auth.SectionVendors}

func recurringDocumentAuthOptions() access.CompanyAuthOptions {
	return access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AnySection:       recurringDocumentSections,
	}
}

func RegisterRecurringDocumentRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	const listPath = APIPrefix + "/companies/{slug}/recurring-documents"
	r.GET(listPath, func(e *core.RequestEvent) error {
		return listRecurringDocuments(e, policy)
	})
	r.GET(listPath+"/options", func(e *core.RequestEvent) error {
		return recurringDocumentOptions(e, policy)
	})
	const path = APIPrefix + "/companies/{slug}/recurring-documents/{kind}"
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, kind, _, err := authorizeRecurringDocument(e, policy)
		if err != nil {
			return err
		}
		records, err := e.App.FindRecordsByFilter(recurringDocumentCollection,
			"company = {:company} && document_kind = {:kind} && deleted_at = ''", "-is_active,name,id", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "kind": kind})
		if err != nil {
			return recurringDocumentError(e, err)
		}
		out := make([]recurringDocumentView, 0, len(records))
		for _, row := range records {
			view, err := recurringDocumentProjection(e.App, row)
			if err != nil {
				return recurringDocumentError(e, err)
			}
			out = append(out, view)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": out})
	})
	r.GET(path+"/{id}", func(e *core.RequestEvent) error {
		tenant, kind, _, err := authorizeRecurringDocument(e, policy)
		if err != nil {
			return err
		}
		row, err := findRecurringDocument(e.App, tenant.Company.Id, kind, e.Request.PathValue("id"))
		if err != nil {
			return recurringDocumentError(e, err)
		}
		view, err := recurringDocumentProjection(e.App, row)
		if err != nil {
			return recurringDocumentError(e, err)
		}
		return e.JSON(http.StatusOK, view)
	})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		pattern := path
		if method != http.MethodPost {
			pattern += "/{id}"
		}
		r.Route(method, pattern, func(e *core.RequestEvent) error {
			return writeRecurringDocument(e, policy, method)
		})
	}
	r.GET(path+"/{id}/generated", func(e *core.RequestEvent) error {
		return listRecurringDocumentGenerated(e, policy)
	})
	r.POST(path+"/{id}/generate", func(e *core.RequestEvent) error {
		return generateRecurringDocumentNow(e, policy)
	})
	r.POST(path+"/{id}/pause", func(e *core.RequestEvent) error {
		return setRecurringDocumentActive(e, policy, false)
	})
	r.POST(path+"/{id}/resume", func(e *core.RequestEvent) error {
		return setRecurringDocumentActive(e, policy, true)
	})
}

// listRecurringDocuments is Laravel's single recurring page: invoice and bill
// schedules in one list, active first and then next run date, with an optional
// type filter and 25-row pages. Hidden documents never appear.
func listRecurringDocuments(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeRecurringDocumentTenant(e, policy)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company} && deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if kind := strings.TrimSpace(query.Get("type")); kind != "" && kind != "all" {
		if kind != "invoice" && kind != "bill" {
			return e.BadRequestError("Choose invoice or bill schedules.", nil)
		}
		filter += " && document_kind = {:kind}"
		params["kind"] = kind
	}
	page := parseListPage(query)
	total, err := countRecordsByFilter(e.App, recurringDocumentCollection, filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count recurring documents.", err)
	}
	rows, err := e.App.FindRecordsByFilter(recurringDocumentCollection, filter, "-is_active,next_run_date,id", page.Limit, page.Offset, params)
	if err != nil {
		return e.InternalServerError("Couldn't load recurring documents.", err)
	}
	items := make([]recurringDocumentView, 0, len(rows))
	for _, row := range rows {
		item, err := recurringDocumentProjection(e.App, row)
		if err != nil {
			return recurringDocumentError(e, err)
		}
		items = append(items, item)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

func authorizeRecurringDocument(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, string, auth.Section, error) {
	kind := e.Request.PathValue("kind")
	section := auth.SectionCustomers
	switch kind {
	case "invoice":
	case "bill":
		section = auth.SectionVendors
	default:
		return nil, "", "", e.NotFoundError("The requested recurring document type wasn't found.", nil)
	}
	tenant, err := authorizeRecurringDocumentTenant(e, policy)
	if err != nil {
		return nil, "", "", err
	}
	return tenant, kind, section, nil
}

// authorizeRecurringDocumentTenant mirrors Laravel's route pair: access is
// granted by Customers OR Vendors, but both sections must be enabled
// platform-wide because EnsureSectionEnabled aborts unless every section
// mapped to recurring.* is on.
func authorizeRecurringDocumentTenant(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	tenant, err := authorizeAnySectionRoute(e, policy, recurringDocumentSections...)
	if err != nil {
		return nil, err
	}
	for _, section := range recurringDocumentSections {
		enabled, err := access.SectionEnabled(e.App, tenant.Company, section)
		if err != nil {
			return nil, e.InternalServerError("Couldn't check whether recurring documents are available.", err)
		}
		if !enabled {
			return nil, e.NotFoundError("The requested route wasn't found.", nil)
		}
	}
	return tenant, nil
}

// recurringDocumentOptions serves the current schedule kind's form. Saved
// values can come from a tenant-owned schedule so editing retains its choices.
func recurringDocumentOptions(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeRecurringDocumentTenant(e, policy)
	if err != nil {
		return err
	}
	kind := strings.TrimSpace(e.Request.URL.Query().Get("kind"))
	if kind == "" {
		kind = "invoice"
	}
	if kind != "invoice" && kind != "bill" {
		return e.BadRequestError("Choose invoice or bill schedules.", nil)
	}
	company := tenant.Company.Id
	keep := map[string][]int64{}
	if id := strings.TrimSpace(e.Request.URL.Query().Get("editing_id")); id != "" {
		record, err := findRecurringDocument(e.App, company, kind, id)
		if err != nil {
			return recurringDocumentError(e, err)
		}
		schedule, err := recurringDocumentProjection(e.App, record)
		if err != nil {
			return recurringDocumentError(e, err)
		}
		keep["contacts"] = []int64{schedule.ContactID}
		keep["terms"] = []int64{schedule.TermsID}
		for _, line := range schedule.Lines {
			keep["accounts"] = append(keep["accounts"], line.AccountID)
			keep["items"] = append(keep["items"], line.ItemID)
			keep["codes"] = append(keep["codes"], line.TaxCodeID, line.SecondaryTaxCodeID)

		}
	}
	saved, err := json.Marshal(keep)
	if err != nil {
		return e.InternalServerError("Couldn't load the saved schedule options.", err)
	}

	type contactOption struct {
		ID               int64  `db:"id" json:"id"`
		DisplayName      string `db:"display_name" json:"display_name"`
		IsCustomer       bool   `db:"is_customer" json:"is_customer"`
		IsVendor         bool   `db:"is_vendor" json:"is_vendor"`
		DefaultTermsID   int64  `db:"default_terms_id" json:"default_terms_id,omitempty"`
		DefaultTaxCodeID int64  `db:"default_tax_code_id" json:"default_tax_code_id,omitempty"`
	}
	type accountOption struct {
		ID               int64  `db:"id" json:"id"`
		Code             string `db:"code" json:"code"`
		Name             string `db:"name" json:"name"`
		Type             string `db:"type" json:"type"`
		Subtype          string `db:"subtype" json:"subtype"`
		DefaultTaxCodeID int64  `db:"default_tax_code_id" json:"default_tax_code_id"`
		IsActive         bool   `db:"is_active" json:"is_active"`
	}
	type itemOption struct {
		ID                      int64  `db:"id" json:"id"`
		Name                    string `db:"name" json:"name"`
		SKU                     string `db:"sku" json:"sku"`
		Description             string `db:"description" json:"description"`
		IncomeAccountID         int64  `db:"income_account_id" json:"income_account_id"`
		ExpenseAccountID        int64  `db:"expense_account_id" json:"expense_account_id"`
		DefaultPriceCents       int64  `db:"default_price_cents" json:"default_price_cents"`
		DefaultTaxCodeID        int64  `db:"default_tax_code_id" json:"default_tax_code_id"`
		DefaultSecondaryTaxCode int64  `db:"default_secondary_tax_code_id" json:"default_secondary_tax_code_id"`
		IsActive                bool   `db:"is_active" json:"is_active"`
	}
	type taxCodeOption struct {
		ID            int64  `db:"id" json:"id"`
		Code          string `db:"code" json:"code"`
		Name          string `db:"name" json:"name"`
		Rate          string `db:"rate" json:"rate"`
		AppliesTo     string `db:"applies_to" json:"applies_to"`
		IsRecoverable bool   `db:"is_recoverable" json:"is_recoverable"`
		IsActive      bool   `db:"is_active" json:"is_active"`
	}
	type termOption struct {
		ID       int64  `db:"id" json:"id"`
		Name     string `db:"name" json:"name"`
		Days     int64  `db:"days" json:"days"`
		IsActive bool   `db:"is_active" json:"is_active"`
	}

	query := func(target any, sql string) error {
		return e.App.DB().NewQuery(sql).Bind(dbx.Params{"company": company, "kind": kind, "saved": string(saved)}).
			WithContext(e.Request.Context()).All(target)
	}

	contacts := make([]contactOption, 0)
	if err := query(&contacts, `
		SELECT c.public_id AS id, c.display_name, c.is_customer, c.is_vendor,
		       COALESCE(terms.public_id, 0) AS default_terms_id,
		       COALESCE(tax.public_id, 0) AS default_tax_code_id
		FROM contacts c
		LEFT JOIN payment_terms terms ON terms.id = c.default_terms AND terms.company = c.company
		LEFT JOIN tax_codes tax ON tax.id = c.default_tax_code AND tax.company = c.company
		WHERE c.company = {:company} AND c.deleted_at = ''
		  AND ((c.is_active = 1 AND (({:kind} = 'bill' AND c.is_vendor = 1) OR ({:kind} = 'invoice' AND c.is_customer = 1)))
		       OR c.public_id IN (SELECT value FROM json_each({:saved}, '$.contacts')))
		ORDER BY c.display_name COLLATE NOCASE ASC, c.public_id ASC`); err != nil {
		return e.InternalServerError("Couldn't load contact options.", err)
	}
	accounts := make([]accountOption, 0)
	if err := query(&accounts, `
		SELECT public_id AS id, code, name, type, subtype, COALESCE(is_active, 0) AS is_active,
		       COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.company = {:company} AND tax_codes.id = accounts.default_tax_code), 0) AS default_tax_code_id
		FROM accounts
		WHERE company = {:company} AND deleted_at = ''
		  AND ((is_active = 1 AND (
		       ({:kind} = 'bill' AND `+purchaseAccountFilter+`) OR
		       ({:kind} = 'invoice' AND `+itemAccountFilter+`)))
		       OR public_id IN (SELECT value FROM json_each({:saved}, '$.accounts')))
		ORDER BY code ASC, public_id ASC`); err != nil {
		return e.InternalServerError("Couldn't load account options.", err)
	}
	items := make([]itemOption, 0)
	if err := query(&items, `
		SELECT public_id AS id, name, COALESCE(sku, '') AS sku, COALESCE(description, '') AS description, default_price_cents,
		       COALESCE((SELECT public_id FROM accounts WHERE accounts.company = {:company} AND accounts.id = items.income_account), 0) AS income_account_id,
		       COALESCE((SELECT public_id FROM accounts WHERE accounts.company = {:company} AND accounts.id = items.expense_account), 0) AS expense_account_id,
		       COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.company = {:company} AND tax_codes.id = items.default_tax_code), 0) AS default_tax_code_id,
		       COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.company = {:company} AND tax_codes.id = items.default_secondary_tax_code), 0) AS default_secondary_tax_code_id,
		       is_active
		FROM items
		WHERE company = {:company} AND deleted_at = ''
		  AND (is_active = 1 OR public_id IN (SELECT value FROM json_each({:saved}, '$.items')))
		ORDER BY name COLLATE NOCASE ASC, public_id ASC`); err != nil {
		return e.InternalServerError("Couldn't load item options.", err)
	}
	taxCodes := make([]taxCodeOption, 0)
	if err := query(&taxCodes, `
		SELECT public_id AS id, code, name, rate, COALESCE(applies_to, 'both') AS applies_to, is_recoverable, is_active
		FROM tax_codes
		WHERE company = {:company}
		  AND ((is_active = 1 AND (applies_to = 'both' OR
		       ({:kind} = 'bill' AND applies_to = 'purchase_only') OR
		       ({:kind} = 'invoice' AND applies_to = 'sale_only')))
		       OR public_id IN (SELECT value FROM json_each({:saved}, '$.codes')))
		ORDER BY code ASC, public_id ASC`); err != nil {
		return e.InternalServerError("Couldn't load tax code options.", err)
	}
	terms := make([]termOption, 0)
	if err := query(&terms, `
		SELECT public_id AS id, name, days, COALESCE(is_active, 0) AS is_active
		FROM payment_terms
		WHERE company = {:company}
		  AND (is_active = 1 OR public_id IN (SELECT value FROM json_each({:saved}, '$.terms')))
		ORDER BY days ASC, public_id ASC`); err != nil {
		return e.InternalServerError("Couldn't load payment terms.", err)
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, map[string]any{
		"kind":          kind,
		"contacts":      contacts,
		"accounts":      accounts,
		"items":         items,
		"tax_codes":     taxCodes,
		"payment_terms": terms,
	})
}

func recurringDocumentError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, maintenance.ErrRecurringNotFound):
		return e.NotFoundError("The requested recurring document wasn't found.", nil)
	case errors.Is(err, maintenance.ErrRecurringPaused), errors.Is(err, maintenance.ErrRecurringOccurrenceExists):
		return e.Error(http.StatusUnprocessableEntity, err.Error(), nil)
	case errors.Is(err, errRecurringDocumentChanged):
		return e.Error(http.StatusConflict, err.Error(), nil)
	default:
		return recurringJournalAPIError(e, err)
	}
}

var errRecurringDocumentChanged = errors.New("this recurring document changed; reload it before saving")

func findRecurringDocument(app core.App, company, kind, id string) (*core.Record, error) {
	return app.FindFirstRecordByFilter(recurringDocumentCollection,
		"company = {:company} && document_kind = {:kind} && id = {:id}", dbx.Params{"company": company, "kind": kind, "id": id})
}

func recurringDocumentProjection(app core.App, row *core.Record) (recurringDocumentView, error) {
	view := recurringDocumentView{
		recurringDocumentInput: recurringDocumentInput{recurringScheduleInput: recurringScheduleProjection(row), Mode: row.GetString("automation_mode")},
		ID:                     row.Id, RecordID: row.Id, Type: row.GetString("document_kind"), NextRunDate: row.GetString("next_run_date"),
		Generated: row.GetInt64("occurrences_generated"), LastRun: row.GetString("last_generated_at"),
		PauseReason: row.GetString("paused_reason"), Updated: row.GetString("updated"),
	}
	if err := json.Unmarshal([]byte(row.GetString("template")), &view.recurringDocumentContent); err != nil {
		return recurringDocumentView{}, err
	}
	if id := row.GetString("terms"); id != "" {
		terms, err := app.FindRecordById("payment_terms", id)
		if err != nil {
			return recurringDocumentView{}, err
		}
		if terms.GetString("company") == row.GetString("company") {
			view.TermsID = terms.GetInt64("public_id")
		}
	}
	// The list names the contact even when it can no longer be chosen.
	contact, err := app.FindFirstRecordByFilter(ledger.CollectionContacts, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": row.GetString("company"), "id": view.ContactID})
	if err == nil {
		view.ContactName = contact.GetString("display_name")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return recurringDocumentView{}, err
	}
	return view, nil
}

func writeRecurringDocument(e *core.RequestEvent, policy *access.Access, method string) error {
	tenant, kind, _, err := authorizeRecurringDocument(e, policy)
	if err != nil {
		return err
	}
	var input recurringDocumentInput
	if method != http.MethodDelete {
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
	}
	company := tenant.Company.Id
	var view recurringDocumentView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, recurringDocumentAuthOptions()); err != nil {
			return err
		}
		var row *core.Record
		var finish func(core.App) error
		if method == http.MethodPost {
			col, err := tx.FindCollectionByNameOrId(recurringDocumentCollection)
			if err != nil {
				return err
			}
			row = core.NewRecord(col)
			row.Set("company", company)
			row.Set("document_kind", kind)
			row.Set("is_active", true)
		} else {
			var err error
			row, err = findRecurringDocument(tx, company, kind, e.Request.PathValue("id"))
			if err != nil {
				return err
			}
			finish, err = beginStaffActionLease(e, tx, tenant, editlock.ResourceRecurringDocuments, row.Id)
			if err != nil {
				return err
			}
			if method == http.MethodDelete {
				if finish != nil {
					if err := finish(tx); err != nil {
						return err
					}
				}
				return tx.Delete(row)
			}
			if input.ExpectedUpdated != "" && input.ExpectedUpdated != row.GetString("updated") {
				return errRecurringDocumentChanged
			}
		}
		if strings.TrimSpace(input.NewContactName) != "" && method != http.MethodDelete {
			role := "customer"
			if kind == "bill" {
				role = "vendor"
			}
			contact, err := ledger.CreateDocumentContactInTx(tx, tenant, tenant.Principal, input.NewContactName, input.ContactID, role)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
			applyNewRecurringContactDefaults(tx, tenant.Company.Id, kind, contact, &input)
			// The template stores the resolved contact only; keeping the typed
			// name would mint it on every generated document.
			input.NewContactName = ""
		}
		if err := applyRecurringDocumentInput(tx, row, &input); err != nil {
			return err
		}
		if err := tx.Save(row); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		var err error
		view, err = recurringDocumentProjection(tx, row)
		return err
	})
	if err != nil {
		return recurringDocumentError(e, err)
	}
	if method == http.MethodDelete {
		return e.NoContent(http.StatusNoContent)
	}
	if method == http.MethodPost {
		return e.JSON(http.StatusCreated, view)
	}
	return e.JSON(http.StatusOK, view)
}

type recurringGeneratedDocument struct {
	ID           int64  `json:"id"`
	DocumentNo   string `json:"document_no"`
	DocumentDate string `json:"document_date"`
	TotalCents   int64  `json:"total_cents"`
	Status       string `json:"status"`
	Path         string `json:"path"`
}

func recurringDocumentRecord(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant) (*core.Record, func(core.App) error, error) {
	kind := e.Request.PathValue("kind")
	row, err := findRecurringDocument(tx, tenant.Company.Id, kind, e.Request.PathValue("id"))
	if err != nil {
		return nil, nil, err
	}
	finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceRecurringDocuments, row.Id)
	if err != nil {
		return nil, nil, err
	}
	return row, finish, nil
}

func listRecurringDocumentGenerated(e *core.RequestEvent, policy *access.Access) error {
	tenant, kind, _, err := authorizeRecurringDocument(e, policy)
	if err != nil {
		return err
	}
	row, err := findRecurringDocument(e.App, tenant.Company.Id, kind, e.Request.PathValue("id"))
	if err != nil {
		return recurringDocumentError(e, err)
	}
	collection, dateField, noField := ledger.CollectionInvoices, "invoice_date", "invoice_no"
	if kind == "bill" {
		collection, dateField, noField = ledger.CollectionBills, "bill_date", "bill_no"
	}
	records, err := e.App.FindRecordsByFilter(collection,
		"company = {:company} && recurring_document = {:schedule} && deleted_at = ''",
		"-"+dateField+",-public_id", 50, 0,
		dbx.Params{"company": tenant.Company.Id, "schedule": row.Id})
	if err != nil {
		return e.InternalServerError("Couldn't load generated documents.", err)
	}
	items := make([]recurringGeneratedDocument, 0, len(records))
	for _, record := range records {
		path := "/" + tenant.Company.GetString("slug") + "/sales/invoices/" + strconv.FormatInt(int64(record.GetFloat("public_id")), 10)
		if kind == "bill" {
			if record.GetString("bill_type") == "employee_reimbursement" {
				path = "/" + tenant.Company.GetString("slug") + "/reimbursements/" + strconv.FormatInt(int64(record.GetFloat("public_id")), 10)
			} else {
				path = "/" + tenant.Company.GetString("slug") + "/purchases/bills/" + strconv.FormatInt(int64(record.GetFloat("public_id")), 10)
			}
		}
		items = append(items, recurringGeneratedDocument{
			ID: int64(record.GetFloat("public_id")), DocumentNo: record.GetString(noField),
			DocumentDate: record.GetString(dateField), TotalCents: record.GetInt64("total_cents"),
			Status: record.GetString("status"), Path: path,
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func generateRecurringDocumentNow(e *core.RequestEvent, policy *access.Access) error {
	tenant, _, _, err := authorizeRecurringDocument(e, policy)
	if err != nil {
		return err
	}
	var generated maintenance.GeneratedRecurring
	var item recurringDocumentView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, recurringDocumentAuthOptions()); err != nil {
			return err
		}
		row, finish, err := recurringDocumentRecord(e, tx, tenant)
		if err != nil {
			return err
		}
		generated, err = maintenance.GenerateRecurringOne(e.Request.Context(), tx, tenant.Principal,
			recurringDocumentCollection, row.Id, time.Now())
		if err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		fresh, err := findRecurringDocument(tx, tenant.Company.Id, row.GetString("document_kind"), row.Id)
		if err != nil {
			return err
		}
		item, err = recurringDocumentProjection(tx, fresh)
		return err
	})
	if err != nil {
		return recurringDocumentError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"generated": generated, "schedule": item})
}

func setRecurringDocumentActive(e *core.RequestEvent, policy *access.Access, active bool) error {
	tenant, _, _, err := authorizeRecurringDocument(e, policy)
	if err != nil {
		return err
	}
	var item recurringDocumentView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, recurringDocumentAuthOptions()); err != nil {
			return err
		}
		row, finish, err := recurringDocumentRecord(e, tx, tenant)
		if err != nil {
			return err
		}
		if active && row.GetString("next_run_date") == "" {
			return recurringJournalValidation("This schedule has ended. Create a new schedule to run it again.")
		}
		row.Set("is_active", active)
		if active {
			row.Set("paused_reason", "")
		}
		if err := tx.Save(row); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		item, err = recurringDocumentProjection(tx, row)
		return err
	})
	if err != nil {
		return recurringDocumentError(e, err)
	}
	return e.JSON(http.StatusOK, item)
}

func applyRecurringDocumentInput(tx core.App, row *core.Record, input *recurringDocumentInput) error {
	company := row.GetString("company")
	kind := row.GetString("document_kind")
	role := "is_customer"
	if kind == "bill" {
		role = "is_vendor"
		if input.BillType == "reimbursement" || input.BillType == "employee_reimbursement" {
			role = "is_employee"
			input.BillType = "employee_reimbursement"
		} else if input.BillType != "" && input.BillType != "vendor" {
			return recurringJournalValidation("Select a valid bill type.")
		}
		input.Mode = "draft"
	}
	if input.Mode == "" {
		input.Mode = "draft"
	}
	switch input.Mode {
	case "draft", "post", "post_and_email":
	default:
		return recurringJournalValidation("Select a valid automation mode.")
	}
	contact, err := recurringDocumentReference(tx, "contacts", company, input.ContactID, "Select a contact from this company.")
	if err != nil {
		return err
	}
	if !contact.GetBool(role) || !contact.GetBool("is_active") || contact.GetString("deleted_at") != "" {
		return recurringJournalValidation("Select an active contact with the document's role.")
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = contact.GetString("display_name")
	}
	if len([]rune(input.VendorReference)) > 100 || len(input.Memo) > 65535 || strings.ContainsRune(input.Memo+input.VendorReference, 0) {
		return recurringJournalValidation("Enter a valid memo and reference.")
	}
	if len(input.Lines) == 0 || len(input.Lines) > 1000 {
		return recurringJournalValidation("Enter between one and 1000 document lines.")
	}
	for _, line := range input.Lines {
		quantity, err := strconv.ParseFloat(line.Quantity, 64)
		if err != nil || !(quantity > 0 && quantity <= 1000000) || line.UnitPriceCents < 0 {
			return recurringJournalValidation("Enter a positive quantity and a nonnegative price on every line.")
		}
		if _, err := (ledger.Cents(1)).MultiplyDecimal(line.Quantity, ledger.RoundHalfAwayFromZero); err != nil {
			return recurringJournalValidation("Enter a decimal quantity on every line.")
		}
		for _, reference := range []struct {
			table, message string
			id             int64
		}{
			{"accounts", "Select an account from this company.", line.AccountID},
			{"items", "Select an item from this company.", line.ItemID},
			{"tax_codes", "Select a tax code from this company.", line.TaxCodeID},
			{"tax_codes", "Select a second tax code from this company.", line.SecondaryTaxCodeID},
		} {
			if reference.id != 0 || reference.table == "accounts" {
				if _, err := recurringDocumentReference(tx, reference.table, company, reference.id, reference.message); err != nil {
					return err
				}
			}
		}
	}
	terms := ""
	if input.TermsID != 0 {
		term, err := recurringDocumentReference(tx, "payment_terms", company, input.TermsID, "Select terms from this company.")
		if err != nil {
			return err
		}
		terms = term.Id
	}
	row.Set("terms", terms)
	row.Set("automation_mode", input.Mode)
	row.Set("template", input.recurringDocumentContent)
	return applyRecurringSchedule(row, &input.recurringScheduleInput)
}

// Laravel applies the defaults after inline creation too. A name-only new
// contact normally has neither default; keep the form choices in that case.
func applyNewRecurringContactDefaults(tx core.App, company, kind string, contact *core.Record, input *recurringDocumentInput) {
	if terms := lookupCompanyRelationPublicID(tx, company, "payment_terms", contact.GetString("default_terms")); terms > 0 {
		input.TermsID = terms
	}
	codeID := contact.GetString("default_tax_code")
	if codeID == "" {
		return
	}
	code, err := tx.FindRecordById(ledger.CollectionTaxCodes, codeID)
	if err != nil || code.GetString("company") != company || !code.GetBool("is_active") {
		return
	}
	side := "sale_only"
	if kind == "bill" {
		side = "purchase_only"
	}
	if applies := code.GetString("applies_to"); applies != side && applies != "both" {
		return
	}
	for i := range input.Lines {
		if input.Lines[i].TaxCodeID == 0 {
			input.Lines[i].TaxCodeID = code.GetInt64("public_id")
		}
	}
}

func recurringDocumentReference(tx core.App, table, company string, id int64, message string) (*core.Record, error) {
	if id <= 0 {
		return nil, recurringJournalValidation(message)
	}
	row, err := tx.FindFirstRecordByFilter(table, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, recurringJournalValidation(message)
	}
	return row, err
}
