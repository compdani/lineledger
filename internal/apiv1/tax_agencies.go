package apiv1

import (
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
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	taxAgenciesPath = "/tax-agencies"

	// Keep this scope in sync with internal/ledger taxAgencySeqScope. The v1
	// resource and the ledger tax service must draw from one public-id
	// sequence so an agency created through either path can never reuse an id.
	taxAgencySequenceScope = "tax_agencies.public_id"

	auditActionTaxAgencyCreated = "tax_agency.created"
	auditActionTaxAgencyUpdated = "tax_agency.updated"
	auditActionTaxAgencyDeleted = "tax_agency.deleted"

	taxAgencyResourceType = "tax_agency"
)

// Tax agencies use the shared v1 key policy and rate limiter.
func registerTaxAgencyRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(taxAgenciesPath, resourceRoute(keys, limits, "tax-agencies", false, listTaxAgencies))
	v1.GET(taxAgenciesPath+"/{id}", resourceRoute(keys, limits, "tax-agencies", false, showTaxAgency))
	v1.POST(taxAgenciesPath, resourceRoute(keys, limits, "tax-agencies", true, saveTaxAgency))
	v1.PUT(taxAgenciesPath+"/{id}", resourceRoute(keys, limits, "tax-agencies", true, saveTaxAgency))
	v1.PATCH(taxAgenciesPath+"/{id}", resourceRoute(keys, limits, "tax-agencies", true, saveTaxAgency))
	v1.DELETE(taxAgenciesPath+"/{id}", resourceRoute(keys, limits, "tax-agencies", true, deleteTaxAgency))
}

// taxAgencyResource mirrors the Laravel v1 resource. The PocketBase
// tax_agencies collection names the required relation `liability_account`
// where Laravel stores `payable_account_id`; the API keeps the legacy name and
// translates both ways. Laravel stores a blank registration number as null;
// PocketBase has no nullable text column, so an empty string projects as null.
type taxAgencyResource struct {
	ID                 int64   `json:"id"`
	Name               string  `json:"name"`
	RegistrationNumber *string `json:"registration_number"`
	PayableAccountID   int64   `json:"payable_account_id"`
	IsActive           bool    `json:"is_active"`
	CreatedAt          *string `json:"created_at"`
}

func showTaxAgency(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := taxAgencyID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := taxAgencyRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	resource, err := projectTaxAgency(app, rec)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: resource}, nil
}

func listTaxAgencies(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	where := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		// Laravel searches name and registration_number with a raw LIKE. Use the
		// same raw LIKE for both the count and the page so wildcard input behaves
		// consistently.
		where += " AND (name LIKE {:search} OR registration_number LIKE {:search})"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionTaxAgencies + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]taxAgencyResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionTaxAgencies +
			" WHERE " + where + " ORDER BY " + taxAgencySQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(ledger.CollectionTaxAgencies, id)
			if err != nil {
				return 0, nil, err
			}
			resource, err := projectTaxAgency(app, rec)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, resource)
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// taxAgencySQLSort follows AppliesApiListFilters: the default is name asc, a
// whitelisted sort direction is ascending only for direction=asc, otherwise
// descending. public_id is the stable tie-breaker.
func taxAgencySQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "name":
		field = "name"
	case "id":
		field = "public_id"
	}
	if field == "" {
		return "name ASC, public_id ASC"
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

type taxAgencyInput struct {
	Name               string          `json:"name"`
	RegistrationNumber json.RawMessage `json:"registration_number"`
	PayableAccountID   json.RawMessage `json:"payable_account_id"`
	IsActive           json.RawMessage `json:"is_active"`
}

type taxAgencyWrite struct {
	name         string
	registration string
	account      *core.Record
	// nil leaves is_active untouched on update and defaults to true on create.
	isActive *bool
}

func saveTaxAgency(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistTaxAgency(e, app, tenant, nil, false)
	}
	id, err := taxAgencyID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := taxAgencyRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTaxAgencies, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistTaxAgency(e, app, tenant, existing, false)
		return writeErr
	})
	return status, data, err
}

func persistTaxAgency(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record, staff bool) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body taxAgencyInput
	// Only the staff page may leave the account to be created.
	var page struct {
		taxAgencyInput
		PayableAccountName string `json:"payable_account_name"`
	}
	var decodeErr error
	if staff {
		decodeErr = decodeBody(e, &page, false)
		body = page.taxAgencyInput
	} else {
		decodeErr = decodeBody(e, &body, false)
	}
	if err := decodeErr; err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return 0, nil, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}

	exclude := ""
	if existing != nil {
		exclude = existing.Id
	}
	write, err := resolveTaxAgency(app, tenant.Company.Id, &body, exclude, !(staff && existing == nil))
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		previous, err := projectTaxAgency(app, existing)
		if err != nil {
			return 0, nil, err
		}
		before = taxAgencySnapshot(previous)
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, taxAgencySequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxAgencies)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}

	if write.account == nil && existing == nil && staff {
		created, err := createTaxPayableAccount(app, tenant.Company.Id, write.name, page.PayableAccountName)
		if err != nil {
			return 0, nil, err
		}
		write.account = created
	}
	rec.Set("name", write.name)
	// Laravel's SaveTaxAgency always writes registration_number, so an absent
	// value on update clears it to null just like an explicit null.
	rec.Set("registration_number", write.registration)
	rec.Set("liability_account", write.account.Id)
	if write.isActive != nil {
		rec.Set("is_active", *write.isActive)
	} else if existing == nil {
		rec.Set("is_active", true)
	}
	if err := app.Save(rec); err != nil {
		if taxAgencyNameUniqueError(err) {
			return 0, nil, invalidField("name", "The name has already been taken.")
		}
		return 0, nil, err
	}

	resource, err := projectTaxAgency(app, rec)
	if err != nil {
		return 0, nil, err
	}
	action := auditActionTaxAgencyCreated
	payload := map[string]any{"public_id": resource.ID, "after": taxAgencySnapshot(resource)}
	if existing != nil {
		action = auditActionTaxAgencyUpdated
		payload["before"] = before
	}
	if err := appendTaxAgencyAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

// createTaxPayableAccount mirrors Laravel SaveTaxAgency: a new authority saved
// without a payable account gets one in the 22xx liability band, named after
// the authority (or the catalog's suggested account name).
func createTaxPayableAccount(app core.App, companyID, agencyName, requestedName string) (*core.Record, error) {
	name := strings.TrimSpace(requestedName)
	if name == "" {
		name = agencyName + " Payable"
	}
	used := map[string]bool{}
	rows, err := app.FindRecordsByFilter(ledger.CollectionAccounts, "company = {:company}", "code", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		used[row.GetString("code")] = true
	}
	code := ""
	for candidate := 2210; candidate <= 2290; candidate += 10 {
		value := strconv.Itoa(candidate)
		if !used[value] {
			code = value
			break
		}
	}
	if code == "" {
		for candidate := 2211; candidate <= 2299; candidate++ {
			value := strconv.Itoa(candidate)
			if !used[value] {
				code = value
				break
			}
		}
	}
	if code == "" {
		return nil, fmt.Errorf("no free tax payable account code")
	}
	publicID, err := ledger.NextSequence(app, ledger.SequenceScopePublicAccounts)
	if err != nil {
		return nil, err
	}
	col, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("type", "liability")
	rec.Set("subtype", "tax_payable")
	rec.Set("normal_balance", "credit")
	rec.Set("is_active", true)
	rec.Set("is_system", false)
	rec.Set("balance_cents", 0)
	if err := app.Save(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func resolveTaxAgency(app core.App, companyID string, body *taxAgencyInput, excludeRecordID string, requireAccount bool) (taxAgencyWrite, error) {
	fields := make(map[string][]string)
	write := taxAgencyWrite{name: strings.TrimSpace(body.Name)}

	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}

	// registration_number is nullable|string|max:50 in Laravel. Empty strings
	// and null both project as null because the native column is non-nullable.
	if raw := body.RegistrationNumber; len(raw) > 0 && string(raw) != "null" {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			fields["registration_number"] = []string{"The registration number field must be a string."}
		} else {
			write.registration = strings.TrimSpace(value)
			if utf8.RuneCountInString(write.registration) > 50 {
				fields["registration_number"] = []string{"The registration number field must not be greater than 50 characters."}
			}
		}
	}

	// payable_account_id is required and must exist in the caller's company.
	// Laravel's Rule::exists does not restrict the account type, so neither do
	// we; soft-deleted accounts are treated as absent like the accounts resource.
	accountID, valid := taxAgencyAccountID(body.PayableAccountID)
	switch {
	case !valid:
		if requireAccount {
			fields["payable_account_id"] = []string{"The selected payable account id is invalid."}
		}
	case accountID != 0:
		account, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": companyID, "id": accountID})
		if errors.Is(err, sql.ErrNoRows) {
			fields["payable_account_id"] = []string{"The selected payable account id is invalid."}
		} else if err != nil {
			// Surface infrastructure failures rather than turning them into a 422.
			return write, err
		} else {
			write.account = account
		}
	}
	if write.account == nil && requireAccount && valid && accountID == 0 {
		fields["payable_account_id"] = []string{"The selected payable account id is invalid."}
	}

	if active, set, valid := taxAgencyOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.isActive = &active
	}

	if _, exists := fields["name"]; !exists {
		taken, err := taxAgencyNameTaken(app, companyID, write.name, excludeRecordID)
		if err != nil {
			return write, err
		}
		// Laravel has no unique rule for tax agency names, but the native
		// tax_agencies collection has a unique (company, name) index. Reject
		// explicitly instead of allowing a database error to become a 500.
		if taken {
			fields["name"] = []string{"The name has already been taken."}
		}
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

// taxAgencyAccountID accepts JSON integers and integer strings, matching
// Laravel's integer validator. It rejects null, empty strings, and values
// outside the safe public-id range.
func taxAgencyAccountID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, false
	}
	return id, true
}

// taxAgencyOptionalBool reports the value, whether it was supplied, and whether
// it is valid. Absent means "leave unchanged/default"; JSON null is invalid.
func taxAgencyOptionalBool(raw json.RawMessage) (bool, bool, bool) {
	if len(raw) == 0 {
		return false, false, true
	}
	switch string(raw) {
	case "true", "1", `"1"`:
		return true, true, true
	case "false", "0", `"0"`:
		return false, true, true
	default:
		return false, false, false
	}
}

func taxAgencyNameTaken(app core.App, companyID, name, excludeRecordID string) (bool, error) {
	filter := "company = {:company} && name = {:name}"
	params := dbx.Params{"company": companyID, "name": name}
	if excludeRecordID != "" {
		filter += " && id != {:exclude}"
		params["exclude"] = excludeRecordID
	}
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionTaxAgencies, filter, params)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec != nil, nil
}

func taxAgencyNameUniqueError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique") && strings.Contains(message, "name") &&
		!strings.Contains(message, "public_id")
}

func deleteTaxAgency(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := taxAgencyID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := taxAgencyRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	// Laravel refuses the delete while tax codes reference the agency, with
	// this exact message. PocketBase uses a hard delete, so keep the check.
	// The lease check runs after the tenant-scoped lookup and rolls back with a
	// refused or failed delete.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTaxAgencies, rec.Id, func() error {
		if _, err := app.FindFirstRecordByFilter(ledger.CollectionTaxCodes,
			"company = {:company} && tax_agency = {:agency}",
			dbx.Params{"company": tenant.Company.Id, "agency": rec.Id}); err == nil {
			return &clientError{http.StatusConflict, "Agency has tax codes; reassign or remove them first."}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Laravel's tax_returns foreign key restricts deletion, so an agency with
		// any return (including a soft-deleted one) currently becomes an unhandled
		// 500. Report the same conflict safely instead of leaving a dangling native
		// relation; PocketBase relations also refuse the hard delete.
		if _, err := app.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && tax_agency = {:agency}",
			dbx.Params{"company": tenant.Company.Id, "agency": rec.Id}); err == nil {
			return &clientError{http.StatusConflict, "Agency has tax returns; reassign or remove them first."}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		if err := checkDeleteReferences(app, rec, "Agency is used by other records; reassign or remove them first."); err != nil {
			return err
		}
		resource, err := projectTaxAgency(app, rec)
		if err != nil {
			return err
		}
		payload := map[string]any{"public_id": id, "before": taxAgencySnapshot(resource)}
		if err := app.Delete(rec); err != nil {
			return err
		}
		return appendTaxAgencyAudit(app, tenant, auditActionTaxAgencyDeleted, rec.Id, payload)
	})
	return http.StatusNoContent, nil, err
}

func taxAgencyID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func taxAgencyRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionTaxAgencies,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectTaxAgency(app core.App, rec *core.Record) (taxAgencyResource, error) {
	resource := taxAgencyResource{
		ID:       rec.GetInt64("public_id"),
		Name:     rec.GetString("name"),
		IsActive: rec.GetBool("is_active"),
	}
	if registration := rec.GetString("registration_number"); registration != "" {
		resource.RegistrationNumber = &registration
	}
	accountID := taxAgencyRelationID(rec, "liability_account")
	if accountID == "" {
		return resource, fmt.Errorf("tax agency %s has no liability account", rec.Id)
	}
	account, err := app.FindRecordById(ledger.CollectionAccounts, accountID)
	if err != nil {
		return resource, err
	}
	// Defensive tenant check for corrupt or manually edited relation values.
	if companyID := taxAgencyRelationID(rec, "company"); companyID != "" &&
		taxAgencyRelationID(account, "company") != companyID {
		return resource, fmt.Errorf("tax agency %s liability account belongs to another company", rec.Id)
	}
	resource.PayableAccountID = account.GetInt64("public_id")
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource, nil
}

func taxAgencyRelationID(rec *core.Record, field string) string {
	ids := rec.GetStringSlice(field)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func taxAgencySnapshot(resource taxAgencyResource) map[string]any {
	return map[string]any{
		"name":                resource.Name,
		"registration_number": resource.RegistrationNumber,
		"payable_account_id":  resource.PayableAccountID,
		"is_active":           resource.IsActive,
	}
}

func appendTaxAgencyAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    taxAgencyResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
