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
	paymentMethodsPath = "/payment-methods"

	collectionPaymentMethods = "payment_methods"

	// paymentMethodSequenceScope is the single public-id sequence for payment
	// methods. A future company seeder or importer must call ledger.NextSequence
	// with this exact scope so seeded rows cannot reuse an API id.
	paymentMethodSequenceScope = "payment_methods.public_id"

	auditActionPaymentMethodCreated = "payment_method.created"
	auditActionPaymentMethodUpdated = "payment_method.updated"
	auditActionPaymentMethodDeleted = "payment_method.deleted"

	paymentMethodResourceType = "payment_method"

	paymentMethodInUse = "Payment method is used by other records; deactivate it instead."
)

// Payment methods use the shared v1 key policy and rate limiter.
func registerPaymentMethodRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(paymentMethodsPath, resourceRoute(keys, limits, "payment-methods", false, listPaymentMethods))
	v1.GET(paymentMethodsPath+"/{id}", resourceRoute(keys, limits, "payment-methods", false, showPaymentMethod))
	v1.POST(paymentMethodsPath, resourceRoute(keys, limits, "payment-methods", true, savePaymentMethod))
	v1.PUT(paymentMethodsPath+"/{id}", resourceRoute(keys, limits, "payment-methods", true, savePaymentMethod))
	v1.PATCH(paymentMethodsPath+"/{id}", resourceRoute(keys, limits, "payment-methods", true, savePaymentMethod))
	v1.DELETE(paymentMethodsPath+"/{id}", resourceRoute(keys, limits, "payment-methods", true, deletePaymentMethod))
}

// paymentMethodResource mirrors App\Http\Resources\Api\V1\PaymentMethodResource.
// updated_at is stored and omitted. created_at is ISO-8601, null when unset.
type paymentMethodResource struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	IsCheque  bool    `json:"is_cheque"`
	IsCard    bool    `json:"is_card"`
	IsActive  bool    `json:"is_active"`
	CreatedAt *string `json:"created_at"`
}

func showPaymentMethod(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := paymentMethodID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := paymentMethodRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: projectPaymentMethod(rec)}, nil
}

func listPaymentMethods(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	// status_column is null in the Laravel controller, so inactive methods stay
	// in the list. Search is a raw LIKE on name for both the count and the page.
	where := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		where += " AND name LIKE {:search}"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + collectionPaymentMethods + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]paymentMethodResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + collectionPaymentMethods +
			" WHERE " + where + " ORDER BY " + paymentMethodSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(collectionPaymentMethods, id)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, projectPaymentMethod(rec))
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// paymentMethodSQLSort follows AppliesApiListFilters. Sortable columns are name
// and id. The default is name asc. An explicit sort is ascending only when
// direction=asc. public_id is the stable tie-breaker.
func paymentMethodSQLSort(query map[string][]string) string {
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

type paymentMethodInput struct {
	Name     string          `json:"name"`
	IsCheque json.RawMessage `json:"is_cheque"`
	IsCard   json.RawMessage `json:"is_card"`
	IsActive json.RawMessage `json:"is_active"`
}

// paymentMethodWrite holds validated values. A nil flag was omitted: create
// defaults it and update leaves the stored value unchanged, matching
// SavePaymentMethod's array_key_exists checks.
type paymentMethodWrite struct {
	name     string
	isCheque *bool
	isCard   *bool
	isActive *bool
}

func savePaymentMethod(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistPaymentMethod(e, app, tenant, nil)
	}
	id, err := paymentMethodID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := paymentMethodRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourcePaymentMethods, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistPaymentMethod(e, app, tenant, existing)
		return writeErr
	})
	return status, data, err
}

func persistPaymentMethod(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body paymentMethodInput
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

	write, err := resolvePaymentMethod(&body)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		before = paymentMethodSnapshot(projectPaymentMethod(existing))
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, paymentMethodSequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(collectionPaymentMethods)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}

	rec.Set("name", write.name)
	// Create defaults mirror SavePaymentMethod: cheque/card false and active
	// true. Update only changes a flag the body explicitly supplied.
	if write.isCheque != nil {
		rec.Set("is_cheque", *write.isCheque)
	} else if existing == nil {
		rec.Set("is_cheque", false)
	}
	if write.isCard != nil {
		rec.Set("is_card", *write.isCard)
	} else if existing == nil {
		rec.Set("is_card", false)
	}
	if write.isActive != nil {
		rec.Set("is_active", *write.isActive)
	} else if existing == nil {
		rec.Set("is_active", true)
	}
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}

	resource := projectPaymentMethod(rec)
	action := auditActionPaymentMethodCreated
	payload := map[string]any{"public_id": resource.ID, "after": paymentMethodSnapshot(resource)}
	if existing != nil {
		action = auditActionPaymentMethodUpdated
		payload["before"] = before
	}
	if err := appendPaymentMethodAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func resolvePaymentMethod(body *paymentMethodInput) (paymentMethodWrite, error) {
	fields := make(map[string][]string)
	write := paymentMethodWrite{name: strings.TrimSpace(body.Name)}
	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}

	if value, set, valid := paymentMethodOptionalBool(body.IsCheque); !valid {
		fields["is_cheque"] = []string{"The is cheque field must be true or false."}
	} else if set {
		write.isCheque = &value
	}
	if value, set, valid := paymentMethodOptionalBool(body.IsCard); !valid {
		fields["is_card"] = []string{"The is card field must be true or false."}
	} else if set {
		write.isCard = &value
	}
	if value, set, valid := paymentMethodOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.isActive = &value
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

// paymentMethodOptionalBool reports the value, whether it was supplied, and
// whether it is valid. Absent means create defaults it and update keeps the
// stored flag. JSON null is invalid. Laravel's boolean rule accepts true, false,
// 0, 1, "0", and "1".
func paymentMethodOptionalBool(raw json.RawMessage) (value bool, set bool, ok bool) {
	if len(raw) == 0 {
		return false, false, true
	}
	text := strings.TrimSpace(string(raw))
	quoted := strings.HasPrefix(text, `"`)
	if quoted {
		var value string
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			return false, false, false
		}
		// Laravel's TrimStrings middleware trims quoted values before the
		// boolean rule, so " 1 " is accepted but "true" and " 01 " are not.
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

func deletePaymentMethod(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := paymentMethodID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := paymentMethodRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	// Reference rows in this company are cleared natively by the optional
	// relations. Required, cascading, or another tenant's references are refused
	// below so the delete cannot remove or rewrite records outside this tenant.
	// The lease check runs after the tenant-scoped lookup and rolls back with a
	// refused or failed delete.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourcePaymentMethods, rec.Id, func() error {
		if err := checkDeleteReferences(app, rec, paymentMethodInUse); err != nil {
			return err
		}
		payload := map[string]any{"public_id": id, "before": paymentMethodSnapshot(projectPaymentMethod(rec))}
		if err := app.Delete(rec); err != nil {
			return err
		}
		return appendPaymentMethodAudit(app, tenant, auditActionPaymentMethodDeleted, rec.Id, payload)
	})
	return http.StatusNoContent, nil, err
}

func paymentMethodID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func paymentMethodRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collectionPaymentMethods,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectPaymentMethod(rec *core.Record) paymentMethodResource {
	resource := paymentMethodResource{
		ID:       rec.GetInt64("public_id"),
		Name:     rec.GetString("name"),
		IsCheque: rec.GetBool("is_cheque"),
		IsCard:   rec.GetBool("is_card"),
		IsActive: rec.GetBool("is_active"),
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource
}

func paymentMethodSnapshot(resource paymentMethodResource) map[string]any {
	return map[string]any{
		"name":      resource.Name,
		"is_cheque": resource.IsCheque,
		"is_card":   resource.IsCard,
		"is_active": resource.IsActive,
	}
}

func appendPaymentMethodAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    paymentMethodResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
