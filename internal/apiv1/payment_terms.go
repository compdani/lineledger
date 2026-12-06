package apiv1

import (
	"database/sql"
	"encoding/json"
	"errors"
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
	paymentTermsPath = "/payment-terms"

	collectionPaymentTerms = "payment_terms"

	// paymentTermSequenceScope is the single public-id sequence for payment
	// terms. A future company seeder or importer must call ledger.NextSequence
	// with this exact scope so seeded rows cannot reuse an API id.
	paymentTermSequenceScope = "payment_terms.public_id"

	auditActionPaymentTermCreated = "payment_term.created"
	auditActionPaymentTermUpdated = "payment_term.updated"
	auditActionPaymentTermDeleted = "payment_term.deleted"

	paymentTermResourceType = "payment_term"

	paymentTermInUse = "Payment term is used by other records; deactivate it instead."
)

// Payment terms use the shared v1 key policy and rate limiter.
func registerPaymentTermRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(paymentTermsPath, resourceRoute(keys, limits, "payment-terms", false, listPaymentTerms))
	v1.GET(paymentTermsPath+"/{id}", resourceRoute(keys, limits, "payment-terms", false, showPaymentTerm))
	v1.POST(paymentTermsPath, resourceRoute(keys, limits, "payment-terms", true, savePaymentTerm))
	v1.PUT(paymentTermsPath+"/{id}", resourceRoute(keys, limits, "payment-terms", true, savePaymentTerm))
	v1.PATCH(paymentTermsPath+"/{id}", resourceRoute(keys, limits, "payment-terms", true, savePaymentTerm))
	v1.DELETE(paymentTermsPath+"/{id}", resourceRoute(keys, limits, "payment-terms", true, deletePaymentTerm))
}

// paymentTermResource mirrors App\Http\Resources\Api\V1\PaymentTermResource.
// updated_at is stored and omitted. created_at is ISO-8601, null when unset.
type paymentTermResource struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Days      int     `json:"days"`
	IsActive  bool    `json:"is_active"`
	CreatedAt *string `json:"created_at"`
}

func showPaymentTerm(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := paymentTermID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := paymentTermRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: projectPaymentTerm(rec)}, nil
}

func listPaymentTerms(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	// status_column is null in the Laravel controller, so inactive terms stay
	// in the list. Search is a raw LIKE on name for both the count and the page.
	where := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		where += " AND name LIKE {:search}"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + collectionPaymentTerms + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]paymentTermResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + collectionPaymentTerms +
			" WHERE " + where + " ORDER BY " + paymentTermSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(collectionPaymentTerms, id)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, projectPaymentTerm(rec))
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// paymentTermSQLSort follows AppliesApiListFilters. Sortable columns are name,
// days, and id. The default is days asc. An explicit sort is ascending only
// when direction=asc. public_id is the stable tie-breaker.
func paymentTermSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "name":
		field = "name"
	case "days":
		field = "days"
	case "id":
		field = "public_id"
	}
	if field == "" {
		return "days ASC, public_id ASC"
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

type paymentTermInput struct {
	Name     string          `json:"name"`
	Days     json.RawMessage `json:"days"`
	IsActive json.RawMessage `json:"is_active"`
}

type paymentTermWrite struct {
	name     string
	days     int
	isActive *bool
}

func savePaymentTerm(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistPaymentTerm(e, app, tenant, nil)
	}
	id, err := paymentTermID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := paymentTermRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourcePaymentTerms, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistPaymentTerm(e, app, tenant, existing)
		return writeErr
	})
	return status, data, err
}

func persistPaymentTerm(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body paymentTermInput
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field == "name" {
			return 0, nil, invalidField("name", "The name field must be a string.")
		}
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return 0, nil, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}

	write, err := resolvePaymentTerm(&body)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		before = paymentTermSnapshot(projectPaymentTerm(existing))
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, paymentTermSequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(collectionPaymentTerms)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}

	rec.Set("name", write.name)
	rec.Set("days", write.days)
	// Create defaults to active when the body omits is_active. Update leaves
	// the stored flag alone unless the body includes it, matching SavePaymentTerm.
	if write.isActive != nil {
		rec.Set("is_active", *write.isActive)
	} else if existing == nil {
		rec.Set("is_active", true)
	}
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}

	resource := projectPaymentTerm(rec)
	action := auditActionPaymentTermCreated
	payload := map[string]any{"public_id": resource.ID, "after": paymentTermSnapshot(resource)}
	if existing != nil {
		action = auditActionPaymentTermUpdated
		payload["before"] = before
	}
	if err := appendPaymentTermAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func resolvePaymentTerm(body *paymentTermInput) (paymentTermWrite, error) {
	fields := make(map[string][]string)
	write := paymentTermWrite{name: strings.TrimSpace(body.Name)}
	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}

	days, daysErr := paymentTermDays(body.Days)
	if daysErr != "" {
		fields["days"] = []string{daysErr}
	} else {
		write.days = days
	}

	if active, set, valid := paymentTermOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.isActive = &active
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

// paymentTermDays accepts the JSON integers and integer strings Laravel's
// integer rule accepts. Null, blank, and a missing field are required. Values
// outside 0..365 use the min/max messages. Fractional and non-numeric values
// are not integers.
func paymentTermDays(raw json.RawMessage) (int, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, "The days field is required."
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, "The days field must be an integer."
		}
		value = strings.TrimSpace(text)
		if value == "" {
			return 0, "The days field is required."
		}
	}
	if value == "" || strings.ContainsAny(value, ".eE+") || strings.Contains(value, " ") {
		return 0, "The days field must be an integer."
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, "The days field must be an integer."
	}
	if n < 0 {
		return 0, "The days field must be at least 0."
	}
	if n > 365 {
		return 0, "The days field must not be greater than 365."
	}
	return int(n), ""
}

// paymentTermOptionalBool reports the value, whether it was supplied, and
// whether it is valid. Absent means create defaults to true and update keeps
// the stored flag. JSON null is invalid. Laravel's boolean rule accepts true,
// false, 0, 1, "0", and "1".
func paymentTermOptionalBool(raw json.RawMessage) (value bool, set bool, ok bool) {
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

func deletePaymentTerm(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := paymentTermID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := paymentTermRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	// PocketBase clears optional single references as part of the delete. The
	// lease check runs after the tenant-scoped lookup and rolls back with a
	// refused or failed delete.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourcePaymentTerms, rec.Id, func() error {
		if err := checkDeleteReferences(app, rec, paymentTermInUse); err != nil {
			return err
		}
		payload := map[string]any{"public_id": id, "before": paymentTermSnapshot(projectPaymentTerm(rec))}
		if err := app.Delete(rec); err != nil {
			return err
		}
		return appendPaymentTermAudit(app, tenant, auditActionPaymentTermDeleted, rec.Id, payload)
	})
	return http.StatusNoContent, nil, err
}

func paymentTermID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func paymentTermRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collectionPaymentTerms,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectPaymentTerm(rec *core.Record) paymentTermResource {
	resource := paymentTermResource{
		ID:       rec.GetInt64("public_id"),
		Name:     rec.GetString("name"),
		Days:     rec.GetInt("days"),
		IsActive: rec.GetBool("is_active"),
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource
}

func paymentTermSnapshot(resource paymentTermResource) map[string]any {
	return map[string]any{
		"name":      resource.Name,
		"days":      resource.Days,
		"is_active": resource.IsActive,
	}
}

func appendPaymentTermAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    paymentTermResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
