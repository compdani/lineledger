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
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	assetsPath = "/assets"

	assetNumberPrefix = "AST"
	assetNumberScope  = "v1:asset_no:"

	assetRESTMaxCents   = int64(999_999_999_999)
	assetNoMaxRunes     = 40
	assetTextMaxRunes   = 255
	assetLongTextBytes  = 65535
	assetNumberAttempts = 1000

	auditActionAssetCreated = "asset.created"
	auditActionAssetUpdated = "asset.updated"
	auditActionAssetDeleted = "asset.deleted"

	assetResourceType = "asset"
)

// registerAssetRoutes mounts the legacy record-keeping resource. Update and
// delete take the fixed-asset lease. Ledger depreciation and disposal remain
// staff banking commands.
func registerAssetRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(assetsPath, resourceRoute(keys, limits, "assets", false, listAssets))
	v1.GET(assetsPath+"/{id}", resourceRoute(keys, limits, "assets", false, showAsset))
	v1.POST(assetsPath, resourceRoute(keys, limits, "assets", true, saveAsset))
	v1.PUT(assetsPath+"/{id}", resourceRoute(keys, limits, "assets", true, saveAsset))
	v1.PATCH(assetsPath+"/{id}", resourceRoute(keys, limits, "assets", true, saveAsset))
	v1.DELETE(assetsPath+"/{id}", resourceRoute(keys, limits, "assets", true, deleteAsset))
}

// assetResource mirrors App\Http\Resources\Api\V1\AssetResource.
//
// The legacy in-service lifecycle state includes assets with no depreciation
// remaining. Native writers do not store a source pointer.
type assetResource struct {
	ID                               int64   `json:"id"`
	AssetNo                          string  `json:"asset_no"`
	Name                             string  `json:"name"`
	Description                      *string `json:"description"`
	AssetCategoryID                  *int64  `json:"asset_category_id"`
	AssetAccountID                   *int64  `json:"asset_account_id"`
	AccumulatedDepreciationAccountID *int64  `json:"accumulated_depreciation_account_id"`
	DepreciationExpenseAccountID     *int64  `json:"depreciation_expense_account_id"`
	SerialNumber                     *string `json:"serial_number"`
	Location                         *string `json:"location"`
	AcquiredDate                     *string `json:"acquired_date"`
	InServiceDate                    *string `json:"in_service_date"`
	CostCents                        int64   `json:"cost_cents"`
	SalvageValueCents                int64   `json:"salvage_value_cents"`
	UsefulLifeMonths                 *int64  `json:"useful_life_months"`
	Status                           *string `json:"status"`
	DisposedAt                       *string `json:"disposed_at"`
	DisposalNotes                    *string `json:"disposal_notes"`
	Notes                            *string `json:"notes"`
	IsActive                         bool    `json:"is_active"`
	SourceType                       *string `json:"source_type"`
	SourceID                         *int64  `json:"source_id"`
	CreatedAt                        *string `json:"created_at"`
}

func listAssets(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := make(map[string][]string)

	// Soft-deleted rows stay hidden, matching Eloquent's SoftDeletes scope.
	where := "company = {:company} AND deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}

	if rawStatus := strings.TrimSpace(query.Get("status")); rawStatus != "" {
		if rawStatus == "in-service" || rawStatus == "active" {
			// "active" is the native sentinel for the legacy in-service status.
			where += " AND status IN ('in-service', 'active', 'fully_depreciated')"
		} else {
			where += " AND status = {:status}"
			params["status"] = rawStatus
		}
		pager.query.Set("status", rawStatus)
	}

	for _, filter := range []struct {
		key    string
		column string
	}{
		{"from", "acquired_date"},
		{"to", "acquired_date"},
	} {
		raw := strings.TrimSpace(query.Get(filter.key))
		if raw == "" {
			continue
		}
		date, ok := parseJournalDate(raw)
		if !ok {
			fields[filter.key] = []string{"The " + filter.key + " field must be a valid date."}
			continue
		}
		operator := ">="
		if filter.key == "to" {
			operator = "<="
		}
		where += " AND " + filter.column + " " + operator + " {:" + filter.key + "}"
		params[filter.key] = date
		pager.query.Set(filter.key, raw)
	}
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}

	if search := strings.TrimSpace(query.Get("search")); search != "" {
		where += " AND (asset_no LIKE {:search} OR name LIKE {:search} OR serial_number LIKE {:search} OR location LIKE {:search})"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionAssets + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]assetResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionAssets +
			" WHERE " + where + " ORDER BY " + assetSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(ledger.CollectionAssets, id)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, projectAsset(app, rec))
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// assetSQLSort follows AppliesApiListFilters: acquired_date, asset_no, name,
// cost_cents, and id are sortable; the default is id descending. An explicit
// sort is ascending only for direction=asc. public_id is the stable tie-breaker.
func assetSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "acquired_date":
		field = "acquired_date"
	case "asset_no":
		field = "asset_no"
	case "name":
		field = "name"
	case "cost_cents":
		field = "cost_cents"
	case "id":
		field = "public_id"
	}
	if field == "" {
		return "public_id DESC"
	}
	direction := " DESC"
	if values, ok := query["direction"]; ok && len(values) > 0 &&
		strings.EqualFold(strings.TrimSpace(values[0]), "asc") {
		direction = " ASC"
	}
	if field == "public_id" {
		return field + direction
	}
	return field + direction + ", public_id ASC"
}

func showAsset(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := assetPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := assetRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: projectAsset(app, rec)}, nil
}

type assetBody struct {
	AssetNo                          json.RawMessage `json:"asset_no"`
	Name                             json.RawMessage `json:"name"`
	Description                      json.RawMessage `json:"description"`
	AssetCategoryID                  json.RawMessage `json:"asset_category_id"`
	AssetAccountID                   json.RawMessage `json:"asset_account_id"`
	AccumulatedDepreciationAccountID json.RawMessage `json:"accumulated_depreciation_account_id"`
	DepreciationExpenseAccountID     json.RawMessage `json:"depreciation_expense_account_id"`
	SerialNumber                     json.RawMessage `json:"serial_number"`
	Location                         json.RawMessage `json:"location"`
	AcquiredDate                     json.RawMessage `json:"acquired_date"`
	InServiceDate                    json.RawMessage `json:"in_service_date"`
	CostCents                        json.RawMessage `json:"cost_cents"`
	SalvageValueCents                json.RawMessage `json:"salvage_value_cents"`
	UsefulLifeMonths                 json.RawMessage `json:"useful_life_months"`
	Status                           json.RawMessage `json:"status"`
	DisposedAt                       json.RawMessage `json:"disposed_at"`
	DisposalNotes                    json.RawMessage `json:"disposal_notes"`
	Notes                            json.RawMessage `json:"notes"`
	IsActive                         json.RawMessage `json:"is_active"`
}

type assetWrite struct {
	assetNo          string
	assetNoSet       bool
	name             string
	description      string
	category         *core.Record
	assetAccount     *core.Record
	accumAccount     *core.Record
	expenseAccount   *core.Record
	serialNumber     string
	location         string
	acquiredDate     string
	inServiceDate    string
	costCents        int64
	salvageCents     int64
	usefulLife       *int
	status           string
	statusSet        bool
	disposedAt       string
	disposedAtSet    bool
	disposalNotes    string
	disposalNotesSet bool
	notes            string
	isActive         bool
	isActiveSet      bool
}

func saveAsset(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistAsset(e, app, tenant, nil)
	}
	id, err := assetPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Resolve the tenant record before the lease, matching implicit route-model
	// binding. A missing or cross-tenant id is 404 and does not bump a lock.
	existing, err := assetRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	// Update and delete answer 423 while a member holds the fixed-asset lease
	// in the web app. The guard runs in the route's write transaction, so a
	// refused or rolled-back write does not move the conflict version.
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAssets, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistAsset(e, app, tenant, existing)
		return writeErr
	})
	return status, data, err
}

func persistAsset(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body assetBody
	if err := decodeBody(e, &body, false); err != nil {
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}
	write, err := resolveAsset(app, tenant.Company.Id, &body, existing)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		before = assetSnapshot(projectAsset(app, existing))
	}

	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, ledger.CollectionAssets+".public_id")
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(ledger.CollectionAssets)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("accumulated_depreciation_cents", 0)
		if write.assetNoSet {
			rec.Set("asset_no", write.assetNo)
		} else {
			assetNo, err := nextAssetNumber(app, tenant.Company.Id)
			if err != nil {
				return 0, nil, err
			}
			rec.Set("asset_no", assetNo)
		}
	}

	rec.Set("name", write.name)
	rec.Set("description", write.description)
	setAssetRelation(rec, "asset_category", write.category)
	setAssetRelation(rec, "asset_account", write.assetAccount)
	setAssetRelation(rec, "accum_depreciation_account", write.accumAccount)
	setAssetRelation(rec, "depreciation_expense_account", write.expenseAccount)
	rec.Set("serial_number", write.serialNumber)
	rec.Set("location", write.location)
	rec.Set("acquired_date", write.acquiredDate)
	rec.Set("in_service_date", write.inServiceDate)
	rec.Set("cost_cents", write.costCents)
	rec.Set("salvage_value_cents", write.salvageCents)
	if write.usefulLife != nil {
		rec.Set("useful_life_months", *write.usefulLife)
	} else {
		rec.Set("useful_life_months", 0)
	}
	statusValue := write.status
	if statusValue == "in-service" {
		statusValue = "active"
		if existing != nil && existing.GetString("status") == "fully_depreciated" {
			statusValue = "fully_depreciated"
		}
	}
	rec.Set("status", statusValue)
	rec.Set("disposed_at", write.disposedAt)
	rec.Set("disposal_notes", write.disposalNotes)
	rec.Set("notes", write.notes)
	if existing == nil {
		rec.Set("is_active", !write.isActiveSet || write.isActive)
	} else if write.isActiveSet {
		rec.Set("is_active", write.isActive)
	}
	rec.Set("deleted_at", "")

	if err := app.Save(rec); err != nil {
		if uniqueAssetNoError(err) {
			return 0, nil, invalidField("asset_no", "The asset no has already been taken.")
		}
		return 0, nil, err
	}

	resource := projectAsset(app, rec)
	action := auditActionAssetCreated
	payload := map[string]any{"public_id": resource.ID, "after": assetSnapshot(resource)}
	if existing != nil {
		action = auditActionAssetUpdated
		payload["before"] = before
	}
	if err := appendAssetAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func resolveAsset(app core.App, companyID string, body *assetBody, existing *core.Record) (assetWrite, error) {
	fields := make(map[string][]string)
	var write assetWrite

	var message string
	write.name, message = assetString(body.Name, "name", true, assetTextMaxRunes)
	assetReject(fields, "name", message)

	if existing == nil {
		// asset_no is accepted only on create. UpdateAssetRequest has no rule,
		// so a value sent on PATCH/PUT is ignored, exactly like validated().
		write.assetNo, write.assetNoSet, message = assetAssetNo(body.AssetNo)
		assetReject(fields, "asset_no", message)
	}

	write.description, message = assetLongText(body.Description, "description")
	assetReject(fields, "description", message)
	write.serialNumber, message = assetString(body.SerialNumber, "serial number", false, assetTextMaxRunes)
	assetReject(fields, "serial_number", message)
	write.location, message = assetString(body.Location, "location", false, assetTextMaxRunes)
	assetReject(fields, "location", message)
	write.disposalNotes, write.disposalNotesSet, message = assetLongTextPresent(body.DisposalNotes, "disposal notes")
	assetReject(fields, "disposal_notes", message)
	write.notes, message = assetLongText(body.Notes, "notes")
	assetReject(fields, "notes", message)

	write.disposedAt, write.disposedAtSet, message = assetDate(body.DisposedAt, "disposed at")
	assetReject(fields, "disposed_at", message)
	write.acquiredDate, _, message = assetDate(body.AcquiredDate, "acquired date")
	if message == "" && write.acquiredDate == "" {
		message = "The acquired date field is required."
	}
	assetReject(fields, "acquired_date", message)
	write.inServiceDate, _, message = assetDate(body.InServiceDate, "in service date")
	assetReject(fields, "in_service_date", message)

	write.costCents, _, message = assetInteger(body.CostCents, "cost cents", true, assetRESTMaxCents)
	assetReject(fields, "cost_cents", message)
	write.salvageCents, _, message = assetInteger(body.SalvageValueCents, "salvage value cents", false, assetRESTMaxCents)
	assetReject(fields, "salvage_value_cents", message)
	life, lifePresent, lifeMessage := assetInteger(body.UsefulLifeMonths, "useful life months", false, 1200)
	switch {
	case lifeMessage != "":
		assetReject(fields, "useful_life_months", lifeMessage)
	case lifePresent && life < 1:
		assetReject(fields, "useful_life_months", "The useful life months field must be at least 1.")
	case lifePresent:
		value := int(life)
		write.usefulLife = &value
	}

	if set, active, valid := assetCategoryOptionalBool(body.IsActive); !valid {
		assetReject(fields, "is_active", "The is active field must be true or false.")
	} else if set {
		write.isActiveSet = true
		write.isActive = active
	}

	// status is optional. On update, omission preserves the stored status so a
	// ledger-posted disposal cannot be silently reverted to in-service just by
	// omitting the field. Laravel's SaveAsset reset it to in-service; this is a
	// deliberate safety deviation documented with the resource.
	write.status = "in-service"
	if existing != nil {
		write.status = existing.GetString("status")
		if write.status == "" {
			write.status = "in-service"
		}
	}
	if value, set, valid := assetInputStatus(body.Status); set {
		if !valid {
			assetReject(fields, "status", "The selected status is invalid.")
		} else {
			write.status = value
			write.statusSet = true
		}
	}

	if existing != nil && existing.GetString("status") == "disposed" && write.statusSet && write.status != "disposed" {
		assetReject(fields, "status", "A disposed asset cannot be returned to service through the API.")
	}

	retired := write.status == "disposed" || write.status == "sold" || write.status == "lost"
	if retired && write.statusSet && write.disposedAt == "" {
		assetReject(fields, "disposed_at", "The disposed at field is required.")
	}

	if id, present, valid := assetIDValue(body.AssetCategoryID); !present {
		write.category = nil
	} else if !valid {
		assetReject(fields, "asset_category_id", "The selected asset category id is invalid.")
	} else if record, err := assetRelationRecord(app, companyID, id, "", ""); err != nil {
		return write, err
	} else if record == nil {
		assetReject(fields, "asset_category_id", "The selected asset category id is invalid.")
	} else {
		write.category = record
	}

	if id, present, valid := assetIDValue(body.AssetAccountID); !present {
		assetReject(fields, "asset_account_id", "The asset account id field is required.")
	} else if !valid {
		assetReject(fields, "asset_account_id", "The selected asset account id is invalid.")
	} else if record, err := assetRelationRecord(app, companyID, id, ledger.CollectionAccounts, "fixed_asset"); err != nil {
		return write, err
	} else if record == nil {
		assetReject(fields, "asset_account_id", "The selected asset account id is invalid.")
	} else {
		write.assetAccount = record
	}

	for _, account := range []struct {
		field string
		raw   json.RawMessage
		dst   **core.Record
	}{
		{"accumulated_depreciation_account_id", body.AccumulatedDepreciationAccountID, &write.accumAccount},
		{"depreciation_expense_account_id", body.DepreciationExpenseAccountID, &write.expenseAccount},
	} {
		id, present, valid := assetIDValue(account.raw)
		if !present {
			*account.dst = nil
			continue
		}
		if !valid {
			assetReject(fields, account.field, "The selected "+assetFieldLabel(account.field)+" is invalid.")
			continue
		}
		record, err := assetRelationRecord(app, companyID, id, ledger.CollectionAccounts, "")
		if err != nil {
			return write, err
		}
		if record == nil {
			assetReject(fields, account.field, "The selected "+assetFieldLabel(account.field)+" is invalid.")
			continue
		}
		*account.dst = record
	}

	if write.assetNoSet {
		taken, err := assetNoTaken(app, companyID, write.assetNo)
		if err != nil {
			return write, err
		}
		if taken {
			assetReject(fields, "asset_no", "The asset no has already been taken.")
		}
	}

	// Laravel's SaveAsset clears optional fields when they are omitted. A
	// retired asset keeps its stored depreciation setup when those fields are
	// omitted, so a record that already carries a disposal journal is not left
	// incoherent. Its stored disposal fields survive only when status itself was
	// omitted; an explicit retired status still requires a new disposed_at.
	if existing != nil && isRetiredAssetStatus(write.status) {
		if !write.statusSet && !write.disposedAtSet {
			write.disposedAt = existing.GetString("disposed_at")
		}
		if !write.statusSet && !write.disposalNotesSet {
			write.disposalNotes = existing.GetString("disposal_notes")
		}
		if len(body.SalvageValueCents) == 0 {
			write.salvageCents = int64(existing.GetFloat("salvage_value_cents"))
		}
		if len(body.UsefulLifeMonths) == 0 {
			if life := existing.GetInt("useful_life_months"); life > 0 {
				value := life
				write.usefulLife = &value
			}
		}
		if len(body.InServiceDate) == 0 {
			write.inServiceDate = existing.GetString("in_service_date")
		}
		for _, relation := range []struct {
			field string
			raw   json.RawMessage
			dst   **core.Record
		}{
			{"accumulated_depreciation_account_id", body.AccumulatedDepreciationAccountID, &write.accumAccount},
			{"depreciation_expense_account_id", body.DepreciationExpenseAccountID, &write.expenseAccount},
		} {
			if len(relation.raw) != 0 {
				continue
			}
			record, err := storedAssetRelation(app, existing, relation.field)
			if err != nil {
				return write, err
			}
			*relation.dst = record
		}
	}

	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

func storedAssetRelation(app core.App, rec *core.Record, field string) (*core.Record, error) {
	recordID := assetRelationID(rec, field)
	if recordID == "" {
		return nil, nil
	}
	related, err := app.FindRecordById(ledger.CollectionAccounts, recordID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if related.GetString("company") != rec.GetString("company") {
		return nil, nil
	}
	return related, nil
}

func assetInputStatus(raw json.RawMessage) (string, bool, bool) {
	if len(raw) == 0 {
		return "", false, true
	}
	if string(raw) == "null" {
		return "", true, false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, false
	}
	value = strings.TrimSpace(value)
	switch value {
	case "in-service", "disposed", "sold", "lost":
		return value, true, true
	default:
		return "", true, false
	}
}

func isRetiredAssetStatus(status string) bool {
	return status == "disposed" || status == "sold" || status == "lost"
}

func assetAssetNo(raw json.RawMessage) (string, bool, string) {
	if len(raw) == 0 {
		return "", false, ""
	}
	if string(raw) == "null" {
		return "", true, "The asset no field must be a string."
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, "The asset no field must be a string."
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true, "The asset no field must be a string."
	}
	if utf8.RuneCountInString(value) > assetNoMaxRunes {
		return "", true, "The asset no field must not be greater than 40 characters."
	}
	if strings.ContainsRune(value, 0) {
		return "", true, "The asset no field is invalid."
	}
	return value, true, ""
}

func assetString(raw json.RawMessage, label string, required bool, max int) (string, string) {
	if len(raw) == 0 || string(raw) == "null" {
		if required {
			return "", "The " + label + " field is required."
		}
		return "", ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", "The " + label + " field must be a string."
	}
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			return "", "The " + label + " field is required."
		}
		return "", ""
	}
	if utf8.RuneCountInString(value) > max {
		return "", fmt.Sprintf("The %s field must not be greater than %d characters.", label, max)
	}
	if strings.ContainsRune(value, 0) {
		return "", "The " + label + " field is invalid."
	}
	return value, ""
}

func assetLongText(raw json.RawMessage, label string) (string, string) {
	value, _, message := assetLongTextPresent(raw, label)
	return value, message
}

func assetLongTextPresent(raw json.RawMessage, label string) (string, bool, string) {
	if len(raw) == 0 {
		return "", false, ""
	}
	if string(raw) == "null" {
		return "", true, ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, "The " + label + " field must be a string."
	}
	value = strings.TrimSpace(value)
	if len(value) > assetLongTextBytes || strings.ContainsRune(value, 0) {
		return "", true, "The " + label + " field is invalid."
	}
	return value, true, ""
}

func assetDate(raw json.RawMessage, label string) (string, bool, string) {
	if len(raw) == 0 {
		return "", false, ""
	}
	if string(raw) == "null" {
		return "", true, ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, "The " + label + " field must be a valid date."
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true, ""
	}
	parsed, ok := parseJournalDate(value)
	if !ok {
		return "", true, "The " + label + " field must be a valid date."
	}
	return parsed, true, ""
}

// assetInteger accepts JSON integers and Laravel's integer-numeric strings.
// present is false for an omitted, null, or ConvertEmptyStringsToNull value.
func assetInteger(raw json.RawMessage, label string, required bool, max int64) (int64, bool, string) {
	if len(raw) == 0 || string(raw) == "null" {
		if required {
			return 0, false, "The " + label + " field is required."
		}
		return 0, false, ""
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, true, "The " + label + " field must be an integer."
		}
		value = strings.TrimSpace(value)
		if value == "" {
			if required {
				return 0, false, "The " + label + " field is required."
			}
			return 0, false, ""
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, true, "The " + label + " field must be an integer."
	}
	if n < 0 {
		return 0, true, "The " + label + " field must be at least 0."
	}
	if n > max {
		return 0, true, fmt.Sprintf("The %s field must not be greater than %d.", label, max)
	}
	return n, true, ""
}

// assetIDValue returns present=false for omitted, null, or empty-string ids.
// A present non-positive, fractional, or oversized value is invalid.
func assetIDValue(raw json.RawMessage) (int64, bool, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false, true
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, true, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, false, true
		}
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, true, false
	}
	return id, true, true
}

// assetRelationRecord resolves a public id inside the company. Laravel's Rule::
// exists bypasses Eloquent soft deletes and does not require the account active,
// so deleted accounts and (for categories) trashed categories stay valid.
func assetRelationRecord(app core.App, companyID string, publicID int64, collection, subtype string) (*core.Record, error) {
	if collection == "" {
		collection = ledger.CollectionAssetCategories
	}
	if collection != ledger.CollectionAssetCategories && collection != ledger.CollectionAccounts {
		return nil, fmt.Errorf("unsupported asset relation collection %q", collection)
	}
	filter := "company = {:company} && public_id = {:id}"
	params := dbx.Params{"company": companyID, "id": publicID}
	if subtype != "" {
		filter += " && subtype = {:subtype}"
		params["subtype"] = subtype
	}
	rec, err := app.FindFirstRecordByFilter(collection, filter, params)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func setAssetRelation(rec *core.Record, field string, relation *core.Record) {
	if relation == nil {
		rec.Set(field, "")
		return
	}
	rec.Set(field, relation.Id)
}

func assetFieldLabel(field string) string {
	return strings.ReplaceAll(field, "_", " ")
}

func assetNoTaken(app core.App, companyID, assetNo string) (bool, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAssets,
		"company = {:company} && asset_no = {:asset_no}",
		dbx.Params{"company": companyID, "asset_no": assetNo})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec != nil, nil
}

func nextAssetNumber(app core.App, companyID string) (string, error) {
	for attempt := 0; attempt < assetNumberAttempts; attempt++ {
		seq, err := ledger.NextSequence(app, assetNumberScope+companyID)
		if err != nil {
			return "", err
		}
		candidate := fmt.Sprintf("%s-%06d", assetNumberPrefix, seq)
		taken, err := assetNoTaken(app, companyID, candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not allocate a free asset_no after %d attempts", assetNumberAttempts)
}

func uniqueAssetNoError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique") &&
		(strings.Contains(text, "asset_no") || strings.Contains(text, "idx_assets_company_no"))
}

func assetPublicID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func assetRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAssets,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectAsset(app core.App, rec *core.Record) assetResource {
	resource := assetResource{
		ID:                               rec.GetInt64("public_id"),
		AssetNo:                          rec.GetString("asset_no"),
		Name:                             rec.GetString("name"),
		CostCents:                        int64(rec.GetFloat("cost_cents")),
		SalvageValueCents:                int64(rec.GetFloat("salvage_value_cents")),
		IsActive:                         rec.GetBool("is_active"),
		AssetAccountID:                   assetRelationPublicID(app, rec, "asset_account"),
		AccumulatedDepreciationAccountID: assetRelationPublicID(app, rec, "accum_depreciation_account"),
		DepreciationExpenseAccountID:     assetRelationPublicID(app, rec, "depreciation_expense_account"),
	}
	if description := rec.GetString("description"); description != "" {
		resource.Description = &description
	}
	resource.AssetCategoryID = assetRelationPublicID(app, rec, "asset_category")
	if serial := rec.GetString("serial_number"); serial != "" {
		resource.SerialNumber = &serial
	}
	if location := rec.GetString("location"); location != "" {
		resource.Location = &location
	}
	if acquired := rec.GetString("acquired_date"); acquired != "" {
		resource.AcquiredDate = &acquired
	}
	if inService := rec.GetString("in_service_date"); inService != "" {
		resource.InServiceDate = &inService
	}
	if life := rec.GetInt("useful_life_months"); life > 0 {
		value := int64(life)
		resource.UsefulLifeMonths = &value
	}
	if status := rec.GetString("status"); status != "" {
		if status == "active" || status == "fully_depreciated" {
			status = "in-service"
		}
		resource.Status = &status
	}
	if disposedAt := rec.GetString("disposed_at"); disposedAt != "" {
		resource.DisposedAt = &disposedAt
	}
	if disposalNotes := rec.GetString("disposal_notes"); disposalNotes != "" {
		resource.DisposalNotes = &disposalNotes
	}
	if notes := rec.GetString("notes"); notes != "" {
		resource.Notes = &notes
	}
	var sourceType string
	switch rec.GetString("source_type") {
	case "bill":
		sourceType = `App\Models\Bill`
	case "cheque":
		sourceType = `App\Models\Cheque`
	case "journal_entry":
		sourceType = `App\Models\JournalEntry`
	}
	if sourceID := rec.GetInt64("source_id"); sourceType != "" && sourceID > 0 {
		resource.SourceType = &sourceType
		resource.SourceID = &sourceID
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource
}

func assetRelationPublicID(app core.App, rec *core.Record, field string) *int64 {
	recordID := assetRelationID(rec, field)
	if recordID == "" {
		return nil
	}
	collection := ledger.CollectionAccounts
	if field == "asset_category" {
		collection = ledger.CollectionAssetCategories
	}
	related, err := app.FindRecordById(collection, recordID)
	if err != nil || related == nil {
		return nil
	}
	if related.GetString("company") != rec.GetString("company") {
		return nil
	}
	id := related.GetInt64("public_id")
	if id <= 0 {
		return nil
	}
	return &id
}

func assetRelationID(rec *core.Record, field string) string {
	ids := rec.GetStringSlice(field)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func assetSnapshot(resource assetResource) map[string]any {
	return map[string]any{
		"asset_no":                            resource.AssetNo,
		"name":                                resource.Name,
		"description":                         resource.Description,
		"asset_category_id":                   resource.AssetCategoryID,
		"asset_account_id":                    resource.AssetAccountID,
		"accumulated_depreciation_account_id": resource.AccumulatedDepreciationAccountID,
		"depreciation_expense_account_id":     resource.DepreciationExpenseAccountID,
		"serial_number":                       resource.SerialNumber,
		"location":                            resource.Location,
		"acquired_date":                       resource.AcquiredDate,
		"in_service_date":                     resource.InServiceDate,
		"cost_cents":                          resource.CostCents,
		"salvage_value_cents":                 resource.SalvageValueCents,
		"useful_life_months":                  resource.UsefulLifeMonths,
		"status":                              resource.Status,
		"disposed_at":                         resource.DisposedAt,
		"disposal_notes":                      resource.DisposalNotes,
		"notes":                               resource.Notes,
		"is_active":                           resource.IsActive,
	}
}

func deleteAsset(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := assetPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := assetRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	// Soft delete keeps the row, its public id, and the shared public-id and
	// company+asset_no sequences. The fixed-asset lease refuses the write while
	// a staff member is editing the record.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAssets, rec.Id, func() error {
		payload := map[string]any{"public_id": id, "before": assetSnapshot(projectAsset(app, rec))}
		rec.Set("deleted_at", types.NowDateTime())
		if err := app.Save(rec); err != nil {
			return err
		}
		return appendAssetAudit(app, tenant, auditActionAssetDeleted, rec.Id, payload)
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

func appendAssetAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    assetResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}

func assetReject(fields map[string][]string, field, message string) {
	if message == "" {
		return
	}
	if _, exists := fields[field]; !exists {
		fields[field] = []string{message}
	}
}
