package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const contactsPath = APIPrefix + "/companies/{slug}/contacts"

// contactHTTPSections are the Laravel sections that open the contact directory.
// There is no auth.SectionContacts; customers, vendors, and employees each
// gate their own role, and any one of them may open the shared list.
var contactHTTPSections = []auth.Section{
	auth.SectionCustomers,
	auth.SectionVendors,
	auth.SectionEmployees,
}

// RegisterContactRoutes exposes company contacts to staff who can reach a
// contact section. Writes re-authorize inside the ledger transaction.
func RegisterContactRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(contactsPath, func(e *core.RequestEvent) error {
		return listContacts(e, policy)
	})
	r.POST(contactsPath, func(e *core.RequestEvent) error {
		return saveContact(e, policy, service, true)
	})
	r.GET(contactsPath+"/{id}", func(e *core.RequestEvent) error {
		return viewContact(e, policy)
	})
	r.PUT(contactsPath+"/{id}", func(e *core.RequestEvent) error {
		return saveContact(e, policy, service, false)
	})
	r.POST(contactsPath+"/{id}/actions/merge", func(e *core.RequestEvent) error {
		return mergeContact(e, policy, service)
	})
}

// RegisterContactDirectoryRoutes mounts the shared contact directory plus the
// Other names list. Callers that only need the directory may use
// RegisterContactRoutes; cmd/lineledger registers both through this wrapper.
func RegisterContactDirectoryRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	RegisterContactRoutes(r, policy, service)
	RegisterOtherNameRoutes(r, policy, service)
}

func saveContact(e *core.RequestEvent, policy *access.Access, service *ledger.Service, create bool) error {
	tenant, err := authorizeContactRoute(e, policy, contactHTTPSections...)
	if err != nil {
		return err
	}
	var input ledger.ContactInput
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || input.ID != 0 {
		return e.BadRequestError("Submit one valid contact without a body ID.", nil)
	}
	status := http.StatusCreated
	if !create {
		input.ID, err = positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested contact wasn't found.", nil)
		}
		status = http.StatusOK
	}
	result, err := service.SaveContact(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	switch {
	case err == nil:
		recordID := ""
		if rec, lookupErr := e.App.FindFirstRecordByFilter("contacts",
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": result.ID}); lookupErr == nil {
			recordID = rec.Id
		}
		return e.JSON(status, struct {
			ledger.ContactResult
			RecordID string `json:"record_id"`
		}{result, recordID})
	case errors.Is(err, ledger.ErrInvalidContact):
		return e.BadRequestError("The contact contains invalid fields.", nil)
	case errors.Is(err, ledger.ErrContactNotFound):
		return e.NotFoundError("The requested contact wasn't found.", nil)
	case errors.Is(err, ledger.ErrContactConflict):
		return e.Error(http.StatusConflict, "The contact changed. Reload it and try again.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The opening balance date is in a locked period.", nil)
	case errors.Is(err, ledger.ErrWarningConfirmation):
		return e.Error(http.StatusConflict, "Confirm the backdated opening balance warning before continuing.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

func mergeContact(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeContactRoute(e, policy, contactHTTPSections...)
	if err != nil {
		return err
	}
	sourceID, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested contact wasn't found.", nil)
	}
	var body struct {
		TargetID int64 `json:"target_id"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	result, err := service.MergeContact(e.Request.Context(), tenant.Principal, tenant.Company.Id, sourceID, body.TargetID)
	switch {
	case err == nil:
		return e.JSON(http.StatusOK, result)
	case errors.Is(err, ledger.ErrInvalidContact):
		return e.BadRequestError("Choose two different contacts to merge.", nil)
	case errors.Is(err, ledger.ErrContactNotFound):
		return e.NotFoundError("The requested contact wasn't found.", nil)
	case errors.Is(err, ledger.ErrContactCurrencyMismatch):
		return e.BadRequestError("Contacts must have the same currency to be merged.", nil)
	case errors.Is(err, ledger.ErrContactConflict):
		return e.Error(http.StatusConflict, "The contact merge conflicts with existing records.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

type contactListItem struct {
	ID                       int64  `db:"id" json:"id"`
	RecordID                 string `db:"record_id" json:"record_id"`
	DisplayName              string `db:"display_name" json:"display_name"`
	CompanyName              string `db:"company_name" json:"company_name"`
	FirstName                string `db:"first_name" json:"first_name"`
	LastName                 string `db:"last_name" json:"last_name"`
	JobTitle                 string `db:"job_title" json:"job_title"`
	Email                    string `db:"email" json:"email"`
	Phone                    string `db:"phone" json:"phone"`
	Mobile                   string `db:"mobile" json:"mobile"`
	AccountNo                string `db:"account_no" json:"account_no"`
	TaxNumber                string `db:"tax_number" json:"tax_number"`
	DefaultTermsID           int64  `db:"default_terms_id" json:"default_terms_id"`
	DefaultTaxCodeID         int64  `db:"default_tax_code_id" json:"default_tax_code_id"`
	PreferredPaymentMethodID int64  `db:"preferred_payment_method_id" json:"preferred_payment_method_id"`
	DefaultExpenseAccountID  int64  `db:"default_expense_account_id" json:"default_expense_account_id"`
	CreditLimitCents         int64  `db:"credit_limit_cents" json:"credit_limit_cents"`
	Locale                   string `db:"locale" json:"locale"`
	ParentID                 int64  `db:"parent_id" json:"parent_id"`
	ParentName               string `db:"parent_name" json:"parent_name"`
	InvoiceEmailsEnabled     bool   `db:"invoice_emails_enabled" json:"invoice_emails_enabled"`
	ReminderEmailsEnabled    bool   `db:"reminder_emails_enabled" json:"reminder_emails_enabled"`
	IsCustomer               bool   `db:"is_customer" json:"is_customer"`
	IsVendor                 bool   `db:"is_vendor" json:"is_vendor"`
	Track1099                bool   `db:"track_1099" json:"track_1099"`
	IsOtherName              bool   `db:"is_other_name" json:"is_other_name"`
	IsEmployee               bool   `db:"is_employee" json:"is_employee"`
	ARBalanceCents           int64  `db:"ar_balance_cents" json:"ar_balance_cents"`
	APBalanceCents           int64  `db:"ap_balance_cents" json:"ap_balance_cents"`
	BillingLine1             string `db:"billing_line1" json:"billing_line1"`
	BillingLine2             string `db:"billing_line2" json:"billing_line2"`
	BillingCity              string `db:"billing_city" json:"billing_city"`
	BillingRegion            string `db:"billing_region" json:"billing_region"`
	BillingPostalCode        string `db:"billing_postal_code" json:"billing_postal_code"`
	BillingCountry           string `db:"billing_country" json:"billing_country"`
	ShippingLine1            string `db:"shipping_line1" json:"shipping_line1"`
	ShippingLine2            string `db:"shipping_line2" json:"shipping_line2"`
	ShippingCity             string `db:"shipping_city" json:"shipping_city"`
	ShippingRegion           string `db:"shipping_region" json:"shipping_region"`
	ShippingPostalCode       string `db:"shipping_postal_code" json:"shipping_postal_code"`
	ShippingCountry          string `db:"shipping_country" json:"shipping_country"`
	Notes                    string `db:"notes" json:"notes"`
	Active                   bool   `db:"active" json:"active"`
	CurrencyCode             string `db:"currency_code" json:"currency_code"`
	Created                  string `db:"created" json:"created"`
	Updated                  string `db:"updated" json:"updated"`
}

func listContacts(e *core.RequestEvent, policy *access.Access) error {
	sections := contactHTTPSections
	role := strings.TrimSpace(e.Request.URL.Query().Get("role"))
	switch role {
	case "":
	case "customer":
		sections = []auth.Section{auth.SectionCustomers}
	case "vendor":
		sections = []auth.Section{auth.SectionVendors}
	case "employee":
		sections = []auth.Section{auth.SectionEmployees}
	default:
		e.Response.Header().Set("Cache-Control", "no-store")
		return e.BadRequestError("Role must be customer, vendor, or employee.", nil)
	}
	tenant, err := authorizeContactRoute(e, policy, sections...)
	if err != nil {
		return err
	}

	pageMode := e.Request.URL.Query().Get("page") != "" || e.Request.URL.Query().Get("per_page") != ""
	defaultLimit := int64(50)
	if pageMode {
		defaultLimit = 25
	}
	limit := defaultLimit
	if raw := e.Request.URL.Query().Get("limit"); raw != "" && !pageMode {
		limit, err = positivePublicID(raw)
		if err != nil || limit > 100 {
			return e.BadRequestError("The limit must be between 1 and 100.", nil)
		}
	}
	var after int64
	if raw := e.Request.URL.Query().Get("after"); raw != "" && !pageMode {
		after, err = positivePublicID(raw)
		if err != nil {
			return e.BadRequestError("Use a valid contact ID as the cursor.", nil)
		}
	}
	active := strings.TrimSpace(e.Request.URL.Query().Get("active"))
	switch active {
	case "", "true", "false":
	default:
		return e.BadRequestError("Active must be true or false.", nil)
	}
	queryText := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	if utf8RuneCount(queryText) > 255 {
		return e.BadRequestError("Search text must be 255 characters or fewer.", nil)
	}

	visibility, err := contactVisibilitySQL(tenant.Principal)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	where := "company = {:company} AND deleted_at = '' AND " + visibility
	params := dbx.Params{"company": tenant.Company.Id}
	if !pageMode {
		where += " AND public_id > {:after}"
		params["after"] = after
		params["limit"] = limit + 1
	}
	switch role {
	case "customer":
		where += " AND is_customer = 1"
	case "vendor":
		where += " AND is_vendor = 1"
	case "employee":
		where += " AND is_employee = 1"
	}
	switch active {
	case "true":
		where += " AND is_active = 1"
	case "false":
		where += " AND is_active = 0"
	}
	if queryText != "" {
		where += `
		  AND (
		    LOWER(display_name) LIKE {:q} ESCAPE '!'
		    OR LOWER(company_name) LIKE {:q} ESCAPE '!'
		    OR LOWER(email) LIKE {:q} ESCAPE '!'
		  )`
		params["q"] = contactSearchPattern(queryText)
	}
	balanceColumns := `
		       COALESCE((SELECT SUM(CAST(line.debit_cents AS INTEGER) - CAST(line.credit_cents AS INTEGER))
		         FROM journal_lines AS line
		         JOIN journal_entries AS entry ON entry.id = line.journal_entry AND entry.company = line.company
		         JOIN accounts AS account ON account.id = line.account AND account.company = line.company
		         WHERE line.company = contacts.company AND line.contact = contacts.id
		           AND account.subtype = 'accounts_receivable' AND line.is_posted = 1 AND entry.is_posted = 1), 0) AS ar_balance_cents,
		       COALESCE((SELECT SUM(CAST(line.credit_cents AS INTEGER) - CAST(line.debit_cents AS INTEGER))
		         FROM journal_lines AS line
		         JOIN journal_entries AS entry ON entry.id = line.journal_entry AND entry.company = line.company
		         JOIN accounts AS account ON account.id = line.account AND account.company = line.company
		         WHERE line.company = contacts.company AND line.contact = contacts.id
		           AND account.subtype = 'accounts_payable' AND line.is_posted = 1 AND entry.is_posted = 1), 0) AS ap_balance_cents,`
	sqlText := `
		SELECT public_id AS id, id AS record_id, display_name, company_name, first_name, last_name,
		       job_title, email, phone, mobile, account_no, tax_number, is_customer, is_vendor, is_employee, is_other_name, track_1099,
		       billing_line1, billing_line2, billing_city, billing_region,
		       billing_postal_code, billing_country, shipping_line1, shipping_line2,
		       shipping_city, shipping_region, shipping_postal_code, shipping_country,
		       notes, is_active AS active, currency_code, credit_limit_cents, locale,
		       invoice_emails_enabled, reminder_emails_enabled,
		       COALESCE((SELECT public_id FROM payment_terms WHERE payment_terms.id = contacts.default_terms), 0) AS default_terms_id,
		       COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = contacts.default_tax_code), 0) AS default_tax_code_id,
		       COALESCE((SELECT public_id FROM payment_methods WHERE payment_methods.id = contacts.preferred_payment_method), 0) AS preferred_payment_method_id,
		       COALESCE((SELECT public_id FROM accounts WHERE accounts.id = contacts.default_expense_account), 0) AS default_expense_account_id,
		       COALESCE((SELECT public_id FROM contacts AS parent WHERE parent.id = contacts.parent), 0) AS parent_id,
		       COALESCE((SELECT display_name FROM contacts AS parent WHERE parent.id = contacts.parent), '') AS parent_name,
		       ` + balanceColumns + `
		       created, updated
		FROM contacts
		WHERE ` + where
	items := make([]contactListItem, 0)
	if pageMode {
		page := parseListPage(e.Request.URL.Query())
		var countRow struct {
			Count int64 `db:"count"`
		}
		if err := e.App.DB().NewQuery("SELECT COUNT(*) AS count FROM contacts WHERE " + where).
			Bind(params).One(&countRow); err != nil {
			return e.InternalServerError("Couldn't count contacts.", err)
		}
		sortField := strings.TrimSpace(e.Request.URL.Query().Get("sort"))
		sortDirection := strings.ToLower(strings.TrimSpace(e.Request.URL.Query().Get("dir")))
		if sortDirection != "desc" {
			sortDirection = "asc"
		}
		order := "display_name COLLATE NOCASE " + strings.ToUpper(sortDirection) + ", public_id ASC"
		if sortField == "open_balance" {
			order = "ar_balance_cents " + sortDirection + ", display_name COLLATE NOCASE ASC, public_id ASC"
			if role == "vendor" || role == "employee" {
				order = "ap_balance_cents " + sortDirection + ", display_name COLLATE NOCASE ASC, public_id ASC"
			}
		}
		sqlText += " ORDER BY " + order + " LIMIT {:limit} OFFSET {:offset}"
		params["limit"] = page.Limit
		params["offset"] = page.Offset
		if err := e.App.DB().NewQuery(sqlText).Bind(params).WithContext(e.Request.Context()).All(&items); err != nil {
			return e.InternalServerError("Couldn't load contacts.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, countRow.Count)})
	}
	// The cursor remains a public-id walk so a picker that pages through
	// every contact cannot skip a row; the Livewire-style role page uses the
	// page mode above and its display-name order.
	sqlText += `
		ORDER BY public_id ASC
		LIMIT {:limit}`
	if err := e.App.DB().NewQuery(sqlText).Bind(params).WithContext(e.Request.Context()).All(&items); err != nil {
		return e.InternalServerError("Couldn't load contacts.", err)
	}
	var nextAfter *int64
	if int64(len(items)) > limit {
		items = items[:limit]
		next := items[len(items)-1].ID
		nextAfter = &next
	}
	return e.JSON(http.StatusOK, struct {
		Items     []contactListItem `json:"items"`
		NextAfter *int64            `json:"next_after"`
	}{items, nextAfter})
}

func viewContact(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeContactRoute(e, policy, contactHTTPSections...)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested contact wasn't found.", nil)
	}
	visibility, err := contactVisibilitySQL(tenant.Principal)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	items := make([]contactListItem, 0, 1)
	err = e.App.DB().NewQuery(`
		SELECT public_id AS id, id AS record_id, display_name, company_name, first_name, last_name,
		       job_title, email, phone, mobile, account_no, tax_number, is_customer, is_vendor, is_employee, is_other_name, track_1099,
		       billing_line1, billing_line2, billing_city, billing_region,
		       billing_postal_code, billing_country, shipping_line1, shipping_line2,
		       shipping_city, shipping_region, shipping_postal_code, shipping_country,
		       notes, is_active AS active, currency_code, credit_limit_cents, locale,
		       invoice_emails_enabled, reminder_emails_enabled,
		       COALESCE((SELECT public_id FROM payment_terms WHERE payment_terms.id = contacts.default_terms), 0) AS default_terms_id,
		       COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = contacts.default_tax_code), 0) AS default_tax_code_id,
		       COALESCE((SELECT public_id FROM payment_methods WHERE payment_methods.id = contacts.preferred_payment_method), 0) AS preferred_payment_method_id,
		       COALESCE((SELECT public_id FROM accounts WHERE accounts.id = contacts.default_expense_account), 0) AS default_expense_account_id,
		       COALESCE((SELECT public_id FROM contacts AS parent WHERE parent.id = contacts.parent), 0) AS parent_id,
		       COALESCE((SELECT display_name FROM contacts AS parent WHERE parent.id = contacts.parent), '') AS parent_name,
		       created, updated
		FROM contacts
		WHERE company = {:company} AND deleted_at = '' AND public_id = {:id}
		  AND ` + visibility + `
		LIMIT 1
	`).Bind(dbx.Params{
		"company": tenant.Company.Id,
		"id":      id,
	}).WithContext(e.Request.Context()).All(&items)
	if err != nil {
		return e.InternalServerError("Couldn't load the contact.", err)
	}
	if len(items) == 0 {
		return e.NotFoundError("The requested contact wasn't found.", nil)
	}
	return e.JSON(http.StatusOK, items[0])
}

func authorizeContactRoute(e *core.RequestEvent, policy *access.Access, sections ...auth.Section) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil || len(sections) == 0 {
		return nil, e.InternalServerError("Contact routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	var denied error
	for _, section := range sections {
		tenant, authErr := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), section)
		if authErr == nil {
			return tenant, nil
		}
		denied = authErr
		if contactAuthStop(authErr) {
			return nil, access.ToAPIError(e, authErr)
		}
	}
	if denied == nil {
		denied = access.ErrSectionForbidden
	}
	return nil, access.ToAPIError(e, denied)
}

func contactAuthStop(err error) bool {
	return errors.Is(err, access.ErrAccessDenied) ||
		errors.Is(err, access.ErrUnauthenticated) ||
		errors.Is(err, access.ErrAccountIneligible) ||
		errors.Is(err, access.ErrAudienceForbidden) ||
		errors.Is(err, access.ErrLegalAcceptanceRequired) ||
		errors.Is(err, access.ErrCompanySetupIncomplete) ||
		errors.Is(err, access.ErrMaintenanceMode) ||
		errors.Is(err, access.ErrInvalidActor)
}

func contactVisibilitySQL(actor *access.Principal) (string, error) {
	parts := make([]string, 0, 3)
	if actor.CanAccessSection(auth.SectionCustomers) {
		parts = append(parts, "is_customer = 1")
	}
	if actor.CanAccessSection(auth.SectionVendors) {
		parts = append(parts, "is_vendor = 1")
	}
	if actor.CanAccessSection(auth.SectionEmployees) {
		parts = append(parts, "is_employee = 1")
	}
	if len(parts) == 0 {
		return "", access.ErrSectionForbidden
	}
	return "(" + strings.Join(parts, " OR ") + ")", nil
}

func contactSearchPattern(q string) string {
	replacer := strings.NewReplacer(`!`, `!!`, `%`, `!%`, `_`, `!_`)
	return "%" + replacer.Replace(strings.ToLower(strings.TrimSpace(q))) + "%"
}

func utf8RuneCount(value string) int {
	n := 0
	for range value {
		n++
	}
	return n
}
