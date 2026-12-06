package apiv1

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	contactNotesMax = 65535

	auditActionContactCreated = "contact.created"
	auditActionContactUpdated = "contact.updated"
	auditActionContactDeleted = "contact.deleted"
	auditResourceContact      = "contact"
)

// contactRole is one v1 route over the shared contacts collection.
// Customers are a sales scope. Vendors and employees are purchases scopes,
// matching app/Enums/ApiResource.php. A write sets only this role flag and
// never clears the others.
type contactRole struct {
	path    string
	flag    string
	section auth.Section
}

var contactRoles = []contactRole{
	{path: "customers", flag: "is_customer", section: auth.SectionCustomers},
	{path: "vendors", flag: "is_vendor", section: auth.SectionVendors},
	{path: "employees", flag: "is_employee", section: auth.SectionEmployees},
}

// registerContactRoutes mounts the three role-scoped contact resources.
// Sales abilities cover customers, and purchases abilities cover vendors and
// employees. Update and delete share one contacts lease and answer 423 while
// a staff member holds it. Create does not take that lease.
func registerContactRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	for _, role := range contactRoles {
		mountContactRole(v1, keys, limits, role)
	}
}

func mountContactRole(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits, role contactRole) {
	path := "/" + role.path
	v1.GET(path, resourceRouteInSection(keys, limits, role.path, role.section, false, listContacts(role)))
	v1.GET(path+"/{id}", resourceRouteInSection(keys, limits, role.path, role.section, false, showContact(role)))
	v1.POST(path, resourceRouteInSection(keys, limits, role.path, role.section, true, saveContact(role)))
	v1.PUT(path+"/{id}", resourceRouteInSection(keys, limits, role.path, role.section, true, saveContact(role)))
	v1.PATCH(path+"/{id}", resourceRouteInSection(keys, limits, role.path, role.section, true, saveContact(role)))
	v1.DELETE(path+"/{id}", resourceRouteInSection(keys, limits, role.path, role.section, true, deleteContact(role)))
}

// contactAddressResource is one billing or shipping block. Empty stored text
// is JSON null, matching the Laravel resource.
type contactAddressResource struct {
	Line1      *string `json:"line1"`
	Line2      *string `json:"line2"`
	City       *string `json:"city"`
	Region     *string `json:"region"`
	PostalCode *string `json:"postal_code"`
	Country    *string `json:"country"`
}

// contactResource mirrors App\Http\Resources\Api\V1\ContactResource.
// account_no, is_active, and default_expense_account_id are accepted on write
// and omitted here. updated_at is stored and omitted. contacts.currency_code is
// deliberately omitted too: the Laravel Store/UpdateContactRequest and
// ContactResource do not expose it, so v1 writes leave the stored currency
// untouched (staff contact saves and the contact form own it).
type contactResource struct {
	ID                    int64                  `json:"id"`
	DisplayName           string                 `json:"display_name"`
	CompanyName           *string                `json:"company_name"`
	FirstName             *string                `json:"first_name"`
	LastName              *string                `json:"last_name"`
	Email                 *string                `json:"email"`
	Phone                 *string                `json:"phone"`
	TaxNumber             *string                `json:"tax_number"`
	IsCustomer            bool                   `json:"is_customer"`
	IsVendor              bool                   `json:"is_vendor"`
	IsEmployee            bool                   `json:"is_employee"`
	InvoiceEmailsEnabled  bool                   `json:"invoice_emails_enabled"`
	ReminderEmailsEnabled bool                   `json:"reminder_emails_enabled"`
	BillingAddress        contactAddressResource `json:"billing_address"`
	ShippingAddress       contactAddressResource `json:"shipping_address"`
	DefaultTermsID        *int64                 `json:"default_terms_id"`
	DefaultTaxCodeID      *int64                 `json:"default_tax_code_id"`
	DefaultIncomeAccount  *int64                 `json:"default_income_account_id"`
	Notes                 *string                `json:"notes"`
	CreatedAt             *string                `json:"created_at"`
}

func showContact(role contactRole) resourceOperation {
	return func(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
		id, err := contactPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		rec, err := contactRecord(app, tenant.Company.Id, id, role)
		if err != nil {
			return 0, nil, err
		}
		resource, err := projectContact(app, rec)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, envelope{Data: resource}, nil
	}
}

func listContacts(role contactRole) resourceOperation {
	return func(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
		query := e.Request.URL.Query()
		pager := newPagination(e)
		// status_column is null, so inactive contacts stay in the list.
		// Soft-deleted rows stay hidden, matching Eloquent SoftDeletes.
		where := "company = {:company} AND deleted_at = '' AND " + role.flag + " = 1"
		params := dbx.Params{"company": tenant.Company.Id}
		if search := strings.TrimSpace(query.Get("search")); search != "" {
			where += " AND (display_name LIKE {:search} OR company_name LIKE {:search} OR email LIKE {:search})"
			params["search"] = "%" + search + "%"
		}
		if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionContacts + " WHERE " + where).
			Bind(params).Row(&pager.total); err != nil {
			return 0, nil, err
		}

		items := make([]contactResource, 0)
		if pager.page <= pager.lastPage() {
			params["limit"] = pager.perPage
			params["offset"] = (pager.page - 1) * pager.perPage
			var ids []string
			if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionContacts +
				" WHERE " + where + " ORDER BY " + contactSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
				Bind(params).Column(&ids); err != nil {
				return 0, nil, err
			}
			for _, id := range ids {
				rec, err := app.FindRecordById(ledger.CollectionContacts, id)
				if err != nil {
					return 0, nil, err
				}
				resource, err := projectContact(app, rec)
				if err != nil {
					return 0, nil, err
				}
				items = append(items, resource)
			}
		}
		return http.StatusOK, pager.response(items, len(items)), nil
	}
}

// contactSQLSort follows AppliesApiListFilters. Sortable columns are
// display_name, created_at, and id. The default is display_name asc. An
// explicit sort is ascending only when direction=asc. public_id is the stable
// tie-breaker.
func contactSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "display_name":
		field = "display_name"
	case "created_at":
		field = "`created`"
	case "id":
		field = "public_id"
	}
	if field == "" {
		return "display_name ASC, public_id ASC"
	}
	direction := " DESC"
	if values, ok := query["direction"]; ok && len(values) > 0 &&
		strings.EqualFold(strings.TrimSpace(values[0]), "asc") {
		direction = " ASC"
	}
	sort := field + direction
	if field != "public_id" {
		sort += ", public_id ASC"
	}
	return sort
}

type contactBody struct {
	DisplayName           json.RawMessage `json:"display_name"`
	CompanyName           json.RawMessage `json:"company_name"`
	AccountNo             json.RawMessage `json:"account_no"`
	FirstName             json.RawMessage `json:"first_name"`
	LastName              json.RawMessage `json:"last_name"`
	Email                 json.RawMessage `json:"email"`
	Phone                 json.RawMessage `json:"phone"`
	TaxNumber             json.RawMessage `json:"tax_number"`
	Notes                 json.RawMessage `json:"notes"`
	IsActive              json.RawMessage `json:"is_active"`
	InvoiceEmailsEnabled  json.RawMessage `json:"invoice_emails_enabled"`
	ReminderEmailsEnabled json.RawMessage `json:"reminder_emails_enabled"`
	BillingAddress        json.RawMessage `json:"billing_address"`
	ShippingAddress       json.RawMessage `json:"shipping_address"`
	DefaultTermsID        json.RawMessage `json:"default_terms_id"`
	DefaultTaxCodeID      json.RawMessage `json:"default_tax_code_id"`
	DefaultIncomeAccount  json.RawMessage `json:"default_income_account_id"`
	DefaultExpenseAccount json.RawMessage `json:"default_expense_account_id"`
}

// contactWrite is a validated SaveContact command for one role route.
// Nil flags were omitted. Relation ids are PocketBase record ids; an empty
// relation id clears the pointer. SaveContact writes every other scalar even
// when the key was omitted, which clears it. currency_code is not part of the
// v1 request, so applyContactWrite never touches it: a contact's stored
// currency survives both creates (empty home default) and updates.
type contactWrite struct {
	displayName           string
	companyName           string
	accountNo             string
	firstName             string
	lastName              string
	email                 string
	phone                 string
	taxNumber             string
	notes                 string
	isActive              *bool
	invoiceEmails         *bool
	reminderEmails        *bool
	billing               [6]string
	shipping              [6]string
	defaultTerms          string
	defaultTaxCode        string
	defaultIncomeAccount  string
	defaultExpenseAccount string
}

func saveContact(role contactRole) resourceOperation {
	return func(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
		if e.Request.Method == http.MethodPost {
			return persistContact(e, app, tenant, role, nil)
		}
		id, err := contactPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		// Role and tenant lookup stays ahead of any lease so a missing,
		// cross-tenant, soft-deleted, or wrong-role id is 404 and does not
		// reveal or bump the shared contact lock.
		existing, err := contactRecord(app, tenant.Company.Id, id, role)
		if err != nil {
			return 0, nil, err
		}
		var status int
		var data any
		err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceContacts, existing.Id, func() error {
			var writeErr error
			status, data, writeErr = persistContact(e, app, tenant, role, existing)
			return writeErr
		})
		return status, data, err
	}
}

func persistContact(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, role contactRole, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	var body contactBody
	if err := decodeBody(e, &body, false); err != nil {
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}
	write, err := resolveContact(&body, app, tenant.Company.Id)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		before, err = contactSnapshot(app, existing)
		if err != nil {
			return 0, nil, err
		}
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, ledger.ContactPublicIDScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(ledger.CollectionContacts)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("is_customer", false)
		rec.Set("is_vendor", false)
		rec.Set("is_employee", false)
	}
	original := rec.Original()
	applyContactWrite(rec, write, role, existing == nil)
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}
	resource, err := projectContact(app, rec)
	if err != nil {
		return 0, nil, err
	}
	after, err := contactSnapshot(app, rec)
	if err != nil {
		return 0, nil, err
	}
	action := auditActionContactCreated
	payload := map[string]any{"public_id": resource.ID, "role": role.flag, "after": after}
	if existing != nil {
		action = auditActionContactUpdated
		changes := ledger.AuditModelChanges(ledger.AuditModelAttributes(original), ledger.AuditModelAttributes(rec))
		if len(changes) == 0 {
			return status, envelope{Data: resource}, nil
		}
		payload["before"] = before
		payload["changes"] = changes
	} else {
		payload["attributes"] = ledger.AuditModelAttributes(rec)
	}
	if err := appendContactAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func applyContactWrite(rec *core.Record, write contactWrite, role contactRole, create bool) {
	rec.Set("display_name", write.displayName)
	rec.Set("company_name", write.companyName)
	rec.Set("account_no", write.accountNo)
	rec.Set("first_name", write.firstName)
	rec.Set("last_name", write.lastName)
	rec.Set("email", write.email)
	rec.Set("phone", write.phone)
	rec.Set("tax_number", write.taxNumber)
	rec.Set("notes", write.notes)
	rec.Set("billing_line1", write.billing[0])
	rec.Set("billing_line2", write.billing[1])
	rec.Set("billing_city", write.billing[2])
	rec.Set("billing_region", write.billing[3])
	rec.Set("billing_postal_code", write.billing[4])
	rec.Set("billing_country", write.billing[5])
	rec.Set("shipping_line1", write.shipping[0])
	rec.Set("shipping_line2", write.shipping[1])
	rec.Set("shipping_city", write.shipping[2])
	rec.Set("shipping_region", write.shipping[3])
	rec.Set("shipping_postal_code", write.shipping[4])
	rec.Set("shipping_country", write.shipping[5])
	rec.Set("default_terms", write.defaultTerms)
	rec.Set("default_tax_code", write.defaultTaxCode)
	rec.Set("default_income_account", write.defaultIncomeAccount)
	rec.Set("default_expense_account", write.defaultExpenseAccount)
	rec.Set(role.flag, true)
	if write.isActive != nil {
		rec.Set("is_active", *write.isActive)
	} else if create {
		rec.Set("is_active", true)
	}
	if write.invoiceEmails != nil {
		rec.Set("invoice_emails_enabled", *write.invoiceEmails)
	} else if create {
		rec.Set("invoice_emails_enabled", false)
	}
	if write.reminderEmails != nil {
		rec.Set("reminder_emails_enabled", *write.reminderEmails)
	} else if create {
		rec.Set("reminder_emails_enabled", false)
	}
}

func resolveContact(body *contactBody, app core.App, companyID string) (contactWrite, error) {
	fields := map[string][]string{}
	write := contactWrite{}
	var errText string
	write.displayName, errText = contactText(body.DisplayName, "display_name", 255, true)
	contactReject(fields, "display_name", errText)
	write.companyName, errText = contactText(body.CompanyName, "company_name", 255, false)
	contactReject(fields, "company_name", errText)
	write.accountNo, errText = contactText(body.AccountNo, "account_no", 100, false)
	contactReject(fields, "account_no", errText)
	write.firstName, errText = contactText(body.FirstName, "first_name", 255, false)
	contactReject(fields, "first_name", errText)
	write.lastName, errText = contactText(body.LastName, "last_name", 255, false)
	contactReject(fields, "last_name", errText)
	write.email, errText = contactEmail(body.Email)
	contactReject(fields, "email", errText)
	write.phone, errText = contactText(body.Phone, "phone", 255, false)
	contactReject(fields, "phone", errText)
	write.taxNumber, errText = contactText(body.TaxNumber, "tax_number", 255, false)
	contactReject(fields, "tax_number", errText)
	write.notes, errText = contactText(body.Notes, "notes", contactNotesMax, false)
	contactReject(fields, "notes", errText)

	if value, set, ok := contactOptionalBool(body.IsActive); !ok {
		contactReject(fields, "is_active", "The is active field must be true or false.")
	} else if set {
		write.isActive = &value
	}
	if value, set, ok := contactOptionalBool(body.InvoiceEmailsEnabled); !ok {
		contactReject(fields, "invoice_emails_enabled", "The invoice emails enabled field must be true or false.")
	} else if set {
		write.invoiceEmails = &value
	}
	if value, set, ok := contactOptionalBool(body.ReminderEmailsEnabled); !ok {
		contactReject(fields, "reminder_emails_enabled", "The reminder emails enabled field must be true or false.")
	} else if set {
		write.reminderEmails = &value
	}

	var addressErr bool
	write.billing, addressErr = contactAddress(body.BillingAddress, "billing_address", fields)
	if addressErr {
		write.billing = [6]string{}
	}
	write.shipping, addressErr = contactAddress(body.ShippingAddress, "shipping_address", fields)
	if addressErr {
		write.shipping = [6]string{}
	}

	termsID, termsClear, termsOK := contactOptionalPublicID(body.DefaultTermsID)
	taxID, taxClear, taxOK := contactOptionalPublicID(body.DefaultTaxCodeID)
	incomeID, incomeClear, incomeOK := contactOptionalPublicID(body.DefaultIncomeAccount)
	expenseID, expenseClear, expenseOK := contactOptionalPublicID(body.DefaultExpenseAccount)
	if !termsOK {
		contactReject(fields, "default_terms_id", "The default terms id field must be an integer.")
	}
	if !taxOK {
		contactReject(fields, "default_tax_code_id", "The default tax code id field must be an integer.")
	}
	if !incomeOK {
		contactReject(fields, "default_income_account_id", "The default income account id field must be an integer.")
	}
	if !expenseOK {
		contactReject(fields, "default_expense_account_id", "The default expense account id field must be an integer.")
	}

	if termsOK && !termsClear {
		id, ok, err := contactOwnedID(app, "payment_terms", companyID, termsID, "is_active = true")
		if err != nil {
			return write, err
		}
		if !ok {
			contactReject(fields, "default_terms_id", "The selected default terms id is invalid.")
		}
		write.defaultTerms = id
	}
	if taxOK && !taxClear {
		id, ok, err := contactOwnedID(app, "tax_codes", companyID, taxID, "is_active = true")
		if err != nil {
			return write, err
		}
		if !ok {
			contactReject(fields, "default_tax_code_id", "The selected default tax code id is invalid.")
		}
		write.defaultTaxCode = id
	}
	if incomeOK && !incomeClear {
		id, ok, err := contactOwnedID(app, ledger.CollectionAccounts, companyID, incomeID,
			"is_active = true && deleted_at = '' && type = 'income'")
		if err != nil {
			return write, err
		}
		if !ok {
			contactReject(fields, "default_income_account_id", "The selected default income account id is invalid.")
		}
		write.defaultIncomeAccount = id
	}
	if expenseOK && !expenseClear {
		id, ok, err := contactOwnedID(app, ledger.CollectionAccounts, companyID, expenseID,
			"is_active = true && deleted_at = '' && type = 'expense'")
		if err != nil {
			return write, err
		}
		if !ok {
			contactReject(fields, "default_expense_account_id", "The selected default expense account id is invalid.")
		}
		write.defaultExpenseAccount = id
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

func contactReject(fields map[string][]string, name, message string) {
	if message != "" && len(fields[name]) == 0 {
		fields[name] = []string{message}
	}
}

func contactText(raw json.RawMessage, name string, max int, required bool) (string, string) {
	label := strings.ReplaceAll(name, "_", " ")
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if required {
			return "", "The " + label + " field is required."
		}
		return "", ""
	}
	if trimmed[0] != '"' {
		return "", "The " + label + " field must be a string."
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", "The " + label + " field must be a string."
	}
	// Laravel's TrimStrings middleware trims the value before max and email rules.
	value = strings.TrimSpace(value)
	if required && value == "" {
		return "", "The " + label + " field is required."
	}
	if utf8.RuneCountInString(value) > max {
		return "", fmt.Sprintf("The %s field must not be greater than %d characters.", label, max)
	}
	if strings.ContainsRune(value, 0) {
		return "", "The " + label + " field must be a string."
	}
	return value, ""
}

func contactEmail(raw json.RawMessage) (string, string) {
	value, message := contactText(raw, "email", 255, false)
	if message != "" || value == "" {
		return value, message
	}
	local, domain, ok := strings.Cut(value, "@")
	if !ok || strings.ContainsAny(value, " \t") || local == "" || domain == "" ||
		strings.Count(value, "@") != 1 || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", "The email field must be a valid email address."
	}
	return value, ""
}

func contactAddress(raw json.RawMessage, name string, fields map[string][]string) ([6]string, bool) {
	label := strings.ReplaceAll(name, "_", " ")
	var out [6]string
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] == '[' {
		return out, false
	}
	if trimmed[0] != '{' {
		contactReject(fields, name, "The "+label+" field must be an array.")
		return out, true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		contactReject(fields, name, "The "+label+" field must be an array.")
		return out, true
	}
	parts := []struct {
		key     string
		max     int
		country bool
	}{
		{"line1", 255, false},
		{"line2", 255, false},
		{"city", 255, false},
		{"region", 255, false},
		{"postal_code", 255, false},
		{"country", 255, true},
	}
	for i, part := range parts {
		field := name + "." + part.key
		value, message := contactText(obj[part.key], field, part.max, false)
		if part.country && message == "" && value != "" && utf8.RuneCountInString(value) != 2 {
			message = "The " + strings.ReplaceAll(field, "_", " ") + " field must be 2 characters."
			value = ""
		}
		contactReject(fields, field, message)
		out[i] = value
	}
	return out, false
}

// contactOptionalBool reports the value, whether it was supplied, and whether
// it is valid. Absent means create defaults it and update keeps the stored
// flag. JSON null is invalid. Laravel's boolean rule accepts true, false, 0,
// 1, "0", and "1".
func contactOptionalBool(raw json.RawMessage) (value bool, set bool, ok bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, false, true
	}
	text := strings.TrimSpace(string(raw))
	quoted := strings.HasPrefix(text, `"`)
	if quoted {
		var value string
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			return false, false, false
		}
		text = strings.TrimSpace(value)
	}
	switch {
	case !quoted && (text == "true" || text == "1"), quoted && text == "1":
		return true, true, true
	case !quoted && (text == "false" || text == "0"), quoted && text == "0":
		return false, true, true
	default:
		return false, false, false
	}
}

// contactOptionalPublicID accepts an omitted key, null, and empty strings as
// "clear". JSON integers and integer strings are ids. Anything else is not an
// integer. Non-positive and out-of-range ids are reported by the caller as an
// invalid selection.
func contactOptionalPublicID(raw json.RawMessage) (id int64, clear bool, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, true, true
	}
	value := string(trimmed)
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return 0, false, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, true, true
		}
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false, false
	}
	return parsed, false, true
}

func contactOwnedID(app core.App, collection, companyID string, publicID int64, extra string) (string, bool, error) {
	if publicID <= 0 || publicID > ledger.MaxSafeCents {
		return "", false, nil
	}
	filter := "company = {:company} && public_id = {:id}"
	if extra != "" {
		filter += " && " + extra
	}
	rec, err := app.FindFirstRecordByFilter(collection, filter, dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if rec.GetString("company") != companyID {
		return "", false, nil
	}
	return rec.Id, true, nil
}

func deleteContact(role contactRole) resourceOperation {
	return func(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
		id, err := contactPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		rec, err := contactRecord(app, tenant.Company.Id, id, role)
		if err != nil {
			return 0, nil, err
		}
		// The lease check runs after the role-scoped lookup, inside the route
		// transaction. A refused or failed delete rolls the version bump back
		// with the rest of the transaction.
		err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceContacts, rec.Id, func() error {
			if err := ledger.WriteObservedDeletion(app, tenant, rec, "contact"); err != nil {
				return err
			}
			// Soft delete keeps the row, its public id, and every sub-ledger
			// reference. A later create takes the next contacts.public_id.
			rec.Set("deleted_at", types.NowDateTime())
			if err := app.Save(rec); err != nil {
				return err
			}
			return nil
		})
		return http.StatusNoContent, nil, err
	}
}

func contactPublicID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func contactRecord(app core.App, company string, id int64, role contactRole) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = '' && "+role.flag+" = true",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectContact(app core.App, rec *core.Record) (contactResource, error) {
	terms, err := contactRelationPublicID(app, "payment_terms", rec.GetString("default_terms"))
	if err != nil {
		return contactResource{}, err
	}
	tax, err := contactRelationPublicID(app, "tax_codes", rec.GetString("default_tax_code"))
	if err != nil {
		return contactResource{}, err
	}
	income, err := contactRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("default_income_account"))
	if err != nil {
		return contactResource{}, err
	}
	resource := contactResource{
		ID:                    rec.GetInt64("public_id"),
		DisplayName:           rec.GetString("display_name"),
		CompanyName:           nullString(rec.GetString("company_name")),
		FirstName:             nullString(rec.GetString("first_name")),
		LastName:              nullString(rec.GetString("last_name")),
		Email:                 nullString(rec.GetString("email")),
		Phone:                 nullString(rec.GetString("phone")),
		TaxNumber:             nullString(rec.GetString("tax_number")),
		IsCustomer:            rec.GetBool("is_customer"),
		IsVendor:              rec.GetBool("is_vendor"),
		IsEmployee:            rec.GetBool("is_employee"),
		InvoiceEmailsEnabled:  rec.GetBool("invoice_emails_enabled"),
		ReminderEmailsEnabled: rec.GetBool("reminder_emails_enabled"),
		BillingAddress: contactAddressResource{
			Line1:      nullString(rec.GetString("billing_line1")),
			Line2:      nullString(rec.GetString("billing_line2")),
			City:       nullString(rec.GetString("billing_city")),
			Region:     nullString(rec.GetString("billing_region")),
			PostalCode: nullString(rec.GetString("billing_postal_code")),
			Country:    nullString(rec.GetString("billing_country")),
		},
		ShippingAddress: contactAddressResource{
			Line1:      nullString(rec.GetString("shipping_line1")),
			Line2:      nullString(rec.GetString("shipping_line2")),
			City:       nullString(rec.GetString("shipping_city")),
			Region:     nullString(rec.GetString("shipping_region")),
			PostalCode: nullString(rec.GetString("shipping_postal_code")),
			Country:    nullString(rec.GetString("shipping_country")),
		},
		DefaultTermsID:       terms,
		DefaultTaxCodeID:     tax,
		DefaultIncomeAccount: income,
		Notes:                nullString(rec.GetString("notes")),
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource, nil
}

func contactRelationPublicID(app core.App, collection, id string) (*int64, error) {
	if strings.TrimSpace(id) == "" {
		return nil, nil
	}
	rec, err := app.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	publicID := rec.GetInt64("public_id")
	return &publicID, nil
}

func nullString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func contactSnapshot(app core.App, rec *core.Record) (map[string]any, error) {
	resource, err := projectContact(app, rec)
	if err != nil {
		return nil, err
	}
	expense, err := contactRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("default_expense_account"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"display_name":               resource.DisplayName,
		"company_name":               resource.CompanyName,
		"account_no":                 nullString(rec.GetString("account_no")),
		"first_name":                 resource.FirstName,
		"last_name":                  resource.LastName,
		"email":                      resource.Email,
		"phone":                      resource.Phone,
		"tax_number":                 resource.TaxNumber,
		"is_customer":                resource.IsCustomer,
		"is_vendor":                  resource.IsVendor,
		"is_employee":                resource.IsEmployee,
		"is_active":                  rec.GetBool("is_active"),
		"invoice_emails_enabled":     resource.InvoiceEmailsEnabled,
		"reminder_emails_enabled":    resource.ReminderEmailsEnabled,
		"billing_address":            resource.BillingAddress,
		"shipping_address":           resource.ShippingAddress,
		"default_terms_id":           resource.DefaultTermsID,
		"default_tax_code_id":        resource.DefaultTaxCodeID,
		"default_income_account_id":  resource.DefaultIncomeAccount,
		"default_expense_account_id": expense,
		"notes":                      resource.Notes,
		"currency_code":              strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code"))),
	}, nil
}

func appendContactAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	return audit.Append(app, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    auditResourceContact,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
