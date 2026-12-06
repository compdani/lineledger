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
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	assetCategoriesPath = "/asset-categories"

	// Keep this scope in sync with internal/ledger quickBooksAssetCategorySeqScope.
	// The v1 resource and the QuickBooks importer must draw from one public-id
	// sequence so an imported category can never reuse an API-created id.
	assetCategorySequenceScope = "asset_categories.public_id"

	auditActionAssetCategoryCreated = "asset_category.created"
	auditActionAssetCategoryUpdated = "asset_category.updated"
	auditActionAssetCategoryDeleted = "asset_category.deleted"

	assetCategoryResourceType = "asset_category"
)

// Asset categories use the shared v1 key policy and rate limiter.
func registerAssetCategoryRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(assetCategoriesPath, resourceRoute(keys, limits, "asset-categories", false, listAssetCategories))
	v1.GET(assetCategoriesPath+"/{id}", resourceRoute(keys, limits, "asset-categories", false, showAssetCategory))
	v1.POST(assetCategoriesPath, resourceRoute(keys, limits, "asset-categories", true, saveAssetCategory))
	v1.PUT(assetCategoriesPath+"/{id}", resourceRoute(keys, limits, "asset-categories", true, saveAssetCategory))
	v1.PATCH(assetCategoriesPath+"/{id}", resourceRoute(keys, limits, "asset-categories", true, saveAssetCategory))
	v1.DELETE(assetCategoriesPath+"/{id}", resourceRoute(keys, limits, "asset-categories", true, deleteAssetCategory))
}

// assetCategoryResource mirrors the Laravel v1 resource. description is JSON
// null when the stored text is empty. is_active defaults to true on create and
// is left unchanged when an update omits it. DELETE sets deleted_at and keeps
// the row, its public id, and any fixed-asset relation.
type assetCategoryResource struct {
	ID                                      int64   `json:"id"`
	Name                                    string  `json:"name"`
	Description                             *string `json:"description"`
	DefaultAssetAccountID                   *int64  `json:"default_asset_account_id"`
	DefaultAccumulatedDepreciationAccountID *int64  `json:"default_accumulated_depreciation_account_id"`
	DefaultDepreciationExpenseAccountID     *int64  `json:"default_depreciation_expense_account_id"`
	DefaultUsefulLifeMonths                 *int64  `json:"default_useful_life_months"`
	IsActive                                bool    `json:"is_active"`
	CreatedAt                               *string `json:"created_at"`
}

func showAssetCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := assetCategoryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := assetCategoryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: projectAssetCategory(app, rec)}, nil
}

func listAssetCategories(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	// Soft-deleted categories stay in the table and out of the list, matching
	// Eloquent's SoftDeletes scope. Search is a raw LIKE on name or description,
	// including SQL wildcards, for both the count and the page.
	where := "company = {:company} AND deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		where += " AND (name LIKE {:search} OR description LIKE {:search})"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionAssetCategories + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]assetCategoryResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionAssetCategories +
			" WHERE " + where + " ORDER BY " + assetCategorySQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(ledger.CollectionAssetCategories, id)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, projectAssetCategory(app, rec))
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// assetCategorySQLSort follows AppliesApiListFilters: the default is name asc,
// a whitelisted sort direction is ascending only for direction=asc, otherwise
// descending. public_id is the stable tie-breaker.
func assetCategorySQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "name":
		field = "name"
	case "created_at":
		field = "created"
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

type assetCategoryInput struct {
	Name                             string          `json:"name"`
	Description                      json.RawMessage `json:"description"`
	DefaultAssetAccountID            json.RawMessage `json:"default_asset_account_id"`
	DefaultAccumDepreciationAcctID   json.RawMessage `json:"default_accumulated_depreciation_account_id"`
	DefaultDepreciationExpenseAcctID json.RawMessage `json:"default_depreciation_expense_account_id"`
	DefaultUsefulLifeMonths          json.RawMessage `json:"default_useful_life_months"`
	IsActive                         json.RawMessage `json:"is_active"`
}

type assetCategoryWrite struct {
	name           string
	description    string
	isActiveSet    bool
	isActive       bool
	assetAccount   *core.Record
	accumAccount   *core.Record
	expenseAccount *core.Record
	usefulLife     *int
}

func saveAssetCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistAssetCategory(e, app, tenant, nil)
	}
	id, err := assetCategoryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing, trashed, or
	// cross-tenant id is 404 and does not reveal or bump a lock.
	existing, err := assetCategoryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAssetCategories, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistAssetCategory(e, app, tenant, existing)
		return writeErr
	})
	return status, data, err
}

func persistAssetCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body assetCategoryInput
	if err := decodeBody(e, &body, false); err != nil {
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
	write, err := resolveAssetCategory(app, tenant.Company.Id, &body, exclude)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		before = assetCategorySnapshot(projectAssetCategory(app, existing))
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, assetCategorySequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(ledger.CollectionAssetCategories)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}

	rec.Set("name", write.name)
	rec.Set("description", write.description)
	// Create defaults to active when the body omits is_active. Update leaves
	// the stored flag alone unless the body includes it, matching SaveAssetCategory.
	if existing == nil {
		rec.Set("is_active", !write.isActiveSet || write.isActive)
	} else if write.isActiveSet {
		rec.Set("is_active", write.isActive)
	}
	rec.Set("deleted_at", "")
	setAssetCategoryRelation(rec, "asset_account", write.assetAccount)
	setAssetCategoryRelation(rec, "accum_depreciation_account", write.accumAccount)
	setAssetCategoryRelation(rec, "depreciation_expense_account", write.expenseAccount)
	if write.usefulLife != nil {
		rec.Set("default_useful_life_months", *write.usefulLife)
	} else {
		rec.Set("default_useful_life_months", 0)
	}
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}

	resource := projectAssetCategory(app, rec)
	action := auditActionAssetCategoryCreated
	payload := map[string]any{"public_id": resource.ID, "after": assetCategorySnapshot(resource)}
	if existing != nil {
		action = auditActionAssetCategoryUpdated
		payload["before"] = before
	}
	if err := appendAssetCategoryAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func resolveAssetCategory(app core.App, companyID string, body *assetCategoryInput, excludeRecordID string) (assetCategoryWrite, error) {
	fields := make(map[string][]string)
	write := assetCategoryWrite{name: strings.TrimSpace(body.Name)}

	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}

	// description is nullable|string. TrimStrings plus ConvertEmptyStringsToNull
	// store a missing, null, or blank value as empty text, which the resource
	// projects as JSON null. Omitted description clears a stored value.
	if raw := body.Description; len(raw) > 0 && string(raw) != "null" {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			fields["description"] = []string{"The description field must be a string."}
		} else {
			value = strings.TrimSpace(value)
			if len(value) > 65535 || strings.ContainsRune(value, 0) {
				fields["description"] = []string{"The description field is invalid."}
			} else {
				write.description = value
			}
		}
	}

	var err error
	write.assetAccount, err = resolveAssetCategoryAccount(app, companyID, body.DefaultAssetAccountID,
		"default_asset_account_id", fields, func(rec *core.Record) bool {
			return rec.GetString("subtype") == "fixed_asset"
		})
	if err != nil {
		return write, err
	}
	write.accumAccount, err = resolveAssetCategoryAccount(app, companyID, body.DefaultAccumDepreciationAcctID,
		"default_accumulated_depreciation_account_id", fields, func(rec *core.Record) bool {
			return rec.GetString("subtype") == "fixed_asset"
		})
	if err != nil {
		return write, err
	}
	write.expenseAccount, err = resolveAssetCategoryAccount(app, companyID, body.DefaultDepreciationExpenseAcctID,
		"default_depreciation_expense_account_id", fields, func(rec *core.Record) bool {
			return rec.GetString("type") == "expense"
		})
	if err != nil {
		return write, err
	}

	if life, valid := assetCategoryOptionalInt(body.DefaultUsefulLifeMonths, 1, 1200); !valid {
		fields["default_useful_life_months"] = []string{"The default useful life months must be between 1 and 1200."}
	} else {
		write.usefulLife = life
	}

	if set, active, valid := assetCategoryOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.isActiveSet = true
		write.isActive = active
	}

	if _, exists := fields["name"]; !exists {
		taken, err := assetCategoryNameTaken(app, companyID, write.name, excludeRecordID)
		if err != nil {
			return write, err
		}
		if taken {
			fields["name"] = []string{"The name has already been taken."}
		}
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

func resolveAssetCategoryAccount(
	app core.App,
	companyID string,
	raw json.RawMessage,
	field string,
	fields map[string][]string,
	accept func(*core.Record) bool,
) (*core.Record, error) {
	id, valid := assetCategoryOptionalID(raw)
	if !valid {
		fields[field] = []string{"The selected " + strings.ReplaceAll(field, "_", " ") + " is invalid."}
		return nil, nil
	}
	if id == 0 {
		return nil, nil
	}
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		fields[field] = []string{"The selected " + strings.ReplaceAll(field, "_", " ") + " is invalid."}
		return nil, nil
	}
	if err != nil {
		// Surface infrastructure failures rather than turning them into a 422.
		return nil, err
	}
	if rec == nil || !accept(rec) {
		fields[field] = []string{"The selected " + strings.ReplaceAll(field, "_", " ") + " is invalid."}
		return nil, nil
	}
	return rec, nil
}

// assetCategoryOptionalID accepts null, empty strings (Laravel's
// ConvertEmptyStringsToNull), JSON integers, and integer strings. Positive ids
// stay in the same safe range as the rest of the numeric v1 surface.
func assetCategoryOptionalID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, true
		}
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, false
	}
	return id, true
}

func assetCategoryOptionalInt(raw json.RawMessage, min, max int) (*int, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, true
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < int64(min) || n > int64(max) {
		return nil, false
	}
	out := int(n)
	return &out, true
}

// assetCategoryOptionalBool reports whether is_active was present. Laravel's
// boolean rule accepts true, false, 0, 1, "0", and "1". An omitted field is
// valid and unset so create can default to true and update can keep the stored
// value. A present null is invalid.
func assetCategoryOptionalBool(raw json.RawMessage) (set bool, value bool, ok bool) {
	if len(raw) == 0 {
		return false, false, true
	}
	switch string(raw) {
	case "true", "1", `"1"`:
		return true, true, true
	case "false", "0", `"0"`:
		return true, false, true
	default:
		return false, false, false
	}
}

func assetCategoryNameTaken(app core.App, companyID, name, excludeRecordID string) (bool, error) {
	filter := "company = {:company} && name = {:name} && deleted_at = ''"
	params := dbx.Params{"company": companyID, "name": name}
	if excludeRecordID != "" {
		filter += " && id != {:exclude}"
		params["exclude"] = excludeRecordID
	}
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAssetCategories, filter, params)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec != nil, nil
}

func setAssetCategoryRelation(rec *core.Record, field string, account *core.Record) {
	if account == nil {
		rec.Set(field, "")
		return
	}
	rec.Set(field, account.Id)
}

func deleteAssetCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := assetCategoryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := assetCategoryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	// Soft delete keeps the row, its public id, and fixed-asset relations.
	// Laravel's asset exists rule still accepts a trashed category id, and
	// hard-deleting here would both reuse nothing safely and drop the relation.
	// The lease check runs in this same authenticated transaction, after the
	// live company lookup, and rolls back with a refused or failed delete.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAssetCategories, rec.Id, func() error {
		payload := map[string]any{"public_id": id, "before": assetCategorySnapshot(projectAssetCategory(app, rec))}
		rec.Set("deleted_at", types.NowDateTime())
		if err := app.Save(rec); err != nil {
			return err
		}
		return appendAssetCategoryAudit(app, tenant, auditActionAssetCategoryDeleted, rec.Id, payload)
	})
	return http.StatusNoContent, nil, err
}

func assetCategoryID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func assetCategoryRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAssetCategories,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectAssetCategory(app core.App, rec *core.Record) assetCategoryResource {
	resource := assetCategoryResource{
		ID:       rec.GetInt64("public_id"),
		Name:     rec.GetString("name"),
		IsActive: rec.GetBool("is_active"),
	}
	if description := rec.GetString("description"); description != "" {
		resource.Description = &description
	}
	resource.DefaultAssetAccountID = assetCategoryRelationPublicID(app, rec, "asset_account")
	resource.DefaultAccumulatedDepreciationAccountID = assetCategoryRelationPublicID(app, rec, "accum_depreciation_account")
	resource.DefaultDepreciationExpenseAccountID = assetCategoryRelationPublicID(app, rec, "depreciation_expense_account")
	if life := rec.GetInt("default_useful_life_months"); life > 0 {
		value := int64(life)
		resource.DefaultUsefulLifeMonths = &value
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource
}

func assetCategoryRelationPublicID(app core.App, rec *core.Record, field string) *int64 {
	recordID := assetCategoryRelationID(rec, field)
	if recordID == "" {
		return nil
	}
	account, err := app.FindRecordById(ledger.CollectionAccounts, recordID)
	if err != nil || account == nil {
		return nil
	}
	// Defensive tenant check for corrupt or manually edited relation values.
	if companyID := assetCategoryRelationID(rec, "company"); companyID != "" &&
		assetCategoryRelationID(account, "company") != companyID {
		return nil
	}
	id := account.GetInt64("public_id")
	if id <= 0 {
		return nil
	}
	return &id
}

func assetCategoryRelationID(rec *core.Record, field string) string {
	ids := rec.GetStringSlice(field)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func assetCategorySnapshot(resource assetCategoryResource) map[string]any {
	return map[string]any{
		"name":                     resource.Name,
		"description":              resource.Description,
		"default_asset_account_id": resource.DefaultAssetAccountID,
		"default_accumulated_depreciation_account_id": resource.DefaultAccumulatedDepreciationAccountID,
		"default_depreciation_expense_account_id":     resource.DefaultDepreciationExpenseAccountID,
		"default_useful_life_months":                  resource.DefaultUsefulLifeMonths,
		"is_active":                                   resource.IsActive,
	}
}

func appendAssetCategoryAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    assetCategoryResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
