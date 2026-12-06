package apiv1

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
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
	itemsPath = "/items"

	auditActionItemDeleted = "item.deleted"
	auditResourceItem      = "item"

	itemOptionalPriceMax = int64(999999999999)

	// PocketBase stores quantities as four-decimal text. Laravel's decimal:4
	// columns round to the same scale, so the v1 projection always answers with
	// four decimals while the native columns keep their trimmed canonical text.
	itemQuantityScale = int64(10000)
	itemQuantityMax   = int64(9999999999999999)
)

// registerItemRoutes mounts the inventory catalogue. Update and delete take the
// same item edit lease as the lists dialog. Create does not.
func registerItemRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(itemsPath, resourceRouteInSection(keys, limits, "items", auth.SectionInventory, false, listItems))
	v1.GET(itemsPath+"/{id}", resourceRouteInSection(keys, limits, "items", auth.SectionInventory, false, showItem))
	v1.POST(itemsPath, resourceRouteInSection(keys, limits, "items", auth.SectionInventory, true, saveItem))
	v1.PUT(itemsPath+"/{id}", resourceRouteInSection(keys, limits, "items", auth.SectionInventory, true, saveItem))
	v1.PATCH(itemsPath+"/{id}", resourceRouteInSection(keys, limits, "items", auth.SectionInventory, true, saveItem))
	v1.DELETE(itemsPath+"/{id}", resourceRouteInSection(keys, limits, "items", auth.SectionInventory, true, deleteItem))
}

// itemResource mirrors App\Http\Resources\Api\V1\ItemResource. The item
// category is not part of the v1 resource. created_at is ISO-8601, null when
// unset. qty_on_hand and reorder_point are four-decimal strings, matching the
// decimal:4 casts on the Laravel model.
type itemResource struct {
	ID                        int64   `json:"id"`
	Name                      string  `json:"name"`
	SKU                       *string `json:"sku"`
	Description               *string `json:"description"`
	IncomeAccountID           *int64  `json:"income_account_id"`
	ExpenseAccountID          *int64  `json:"expense_account_id"`
	DefaultTaxCodeID          *int64  `json:"default_tax_code_id"`
	DefaultSecondaryTaxCodeID *int64  `json:"default_secondary_tax_code_id"`
	DefaultPriceCents         int64   `json:"default_price_cents"`
	TrackInventory            bool    `json:"track_inventory"`
	InventoryAssetAccountID   *int64  `json:"inventory_asset_account_id"`
	COGSAccountID             *int64  `json:"cogs_account_id"`
	ReorderPoint              *string `json:"reorder_point"`
	QtyOnHand                 string  `json:"qty_on_hand"`
	UnitCostCents             int64   `json:"unit_cost_cents"`
	IsActive                  bool    `json:"is_active"`
	CreatedAt                 *string `json:"created_at"`
}

func listItems(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	// status_column is null in the Laravel controller, so inactive items stay
	// in the list. Soft-deleted rows stay hidden, matching Eloquent SoftDeletes.
	where := "company = {:company} AND deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		where += " AND (name LIKE {:search} OR sku LIKE {:search})"
		params["search"] = "%" + search + "%"
	}
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionItems + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]itemResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionItems +
			" WHERE " + where + " ORDER BY " + itemSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(ledger.CollectionItems, id)
			if err != nil {
				return 0, nil, err
			}
			resource, err := projectItem(app, rec)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, resource)
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// itemSQLSort follows AppliesApiListFilters. Sortable columns are name, sku,
// default_price_cents, and id. The default is name asc. An explicit sort is
// ascending only when direction=asc. public_id is the stable tie-breaker.
func itemSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "name":
		field = "name"
	case "sku":
		field = "sku"
	case "default_price_cents":
		field = "default_price_cents"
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

func showItem(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := itemPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := itemRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	resource, err := projectItem(app, rec)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: resource}, nil
}

func saveItem(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistItem(e, app, tenant, policy, nil)
	}
	id, err := itemPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Resolve the tenant record before the lease, matching implicit route-model
	// binding. A missing or cross-tenant id is 404 and does not bump a lock.
	existing, err := itemRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceItems, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistItem(e, app, tenant, policy, existing)
		return writeErr
	})
	return status, data, err
}

func persistItem(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	var body itemBody
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return 0, nil, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}
	input, err := resolveItem(&body, app, tenant.Company.Id, existing)
	if err != nil {
		return 0, nil, err
	}

	result, err := ledger.NewService(app, policy).SaveItem(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, itemSaveError(err)
	}
	rec, err := itemRecord(app, tenant.Company.Id, result.ID)
	if err != nil {
		return 0, nil, err
	}
	resource, err := projectItem(app, rec)
	if err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

type itemBody struct {
	Name                      json.RawMessage `json:"name"`
	SKU                       json.RawMessage `json:"sku"`
	Description               json.RawMessage `json:"description"`
	IncomeAccountID           json.RawMessage `json:"income_account_id"`
	ExpenseAccountID          json.RawMessage `json:"expense_account_id"`
	DefaultTaxCodeID          json.RawMessage `json:"default_tax_code_id"`
	DefaultSecondaryTaxCodeID json.RawMessage `json:"default_secondary_tax_code_id"`
	DefaultPriceCents         json.RawMessage `json:"default_price_cents"`
	IsActive                  json.RawMessage `json:"is_active"`
	TrackInventory            json.RawMessage `json:"track_inventory"`
	InventoryAssetAccountID   json.RawMessage `json:"inventory_asset_account_id"`
	COGSAccountID             json.RawMessage `json:"cogs_account_id"`
	ReorderPoint              json.RawMessage `json:"reorder_point"`
	OpeningQty                json.RawMessage `json:"opening_qty"`
	OpeningCostCents          json.RawMessage `json:"opening_cost_cents"`
}

// resolveItem mirrors StoreItemRequest / UpdateItemRequest and
// App\Actions\MasterData\SaveItem. Every mutable field replaces its stored
// value; only is_active is optional on update. track_inventory defaults to
// false on both create and update, exactly like the Laravel action's
// `(bool) ($data['track_inventory'] ?? false)`.
func resolveItem(body *itemBody, app core.App, companyID string, existing *core.Record) (ledger.ItemInput, error) {
	fields := map[string][]string{}
	input := ledger.ItemInput{
		AllowInactiveAccounts:      true,
		DefaultTaxCodeSet:          true,
		DefaultSecondaryTaxCodeSet: true,
	}
	if existing != nil {
		input.ID = existing.GetInt64("public_id")
		input.ExpectedUpdated = existing.GetString("updated")
		input.Active = existing.GetBool("is_active")
	} else {
		input.Active = true
	}

	var message string
	var err error
	input.Name, message = itemText(body.Name, "name", 255, true)
	itemReject(fields, "name", message)
	input.SKU, message = itemText(body.SKU, "sku", 100, false)
	itemReject(fields, "sku", message)
	input.Description, message = itemText(body.Description, "description", 65535, false)
	itemReject(fields, "description", message)

	tracking := false
	if value, set, ok := itemOptionalBool(body.TrackInventory); !ok {
		itemReject(fields, "track_inventory", "The track inventory field must be true or false.")
	} else if set {
		tracking = value
	}
	input.TrackInventory = tracking
	input.Type = "service"
	if tracking {
		input.Type = "inventory"
	}

	if value, set, ok := itemOptionalBool(body.IsActive); !ok {
		itemReject(fields, "is_active", "The is active field must be true or false.")
	} else if set {
		input.Active = value
	}

	incomeID, incomeClear, incomeOK := itemOptionalPublicID(body.IncomeAccountID)
	switch {
	case !incomeOK:
		itemReject(fields, "income_account_id", "The income account id field must be an integer.")
	case incomeClear:
		itemReject(fields, "income_account_id", "The income account id field is required.")
	default:
		owned, err := itemOwnedID(app, ledger.CollectionAccounts, companyID, incomeID, "deleted_at = ''")
		if err != nil {
			return input, err
		}
		if !owned {
			itemReject(fields, "income_account_id", "The selected income account id is invalid.")
		}
		input.IncomeAccountID = incomeID
	}

	input.ExpenseAccountID, message, err = itemOptionalOwnedID(body.ExpenseAccountID,
		app, ledger.CollectionAccounts, companyID, "deleted_at = ''", "expense account id")
	if err != nil {
		return input, err
	}
	itemReject(fields, "expense_account_id", message)
	input.DefaultTaxCodeID, message, err = itemOptionalOwnedID(body.DefaultTaxCodeID,
		app, ledger.CollectionTaxCodes, companyID, "", "default tax code id")
	if err != nil {
		return input, err
	}
	itemReject(fields, "default_tax_code_id", message)
	input.DefaultSecondaryTaxCodeID, message, err = itemOptionalOwnedID(body.DefaultSecondaryTaxCodeID,
		app, ledger.CollectionTaxCodes, companyID, "", "default secondary tax code id")
	if err != nil {
		return input, err
	}
	itemReject(fields, "default_secondary_tax_code_id", message)

	price, present, message := itemOptionalInteger(body.DefaultPriceCents, "default price cents", 0, itemOptionalPriceMax)
	itemReject(fields, "default_price_cents", message)
	if present {
		input.DefaultPriceCents = price
	}

	reorder, present, message := itemOptionalQuantity(body.ReorderPoint, "reorder point")
	itemReject(fields, "reorder_point", message)
	if present {
		input.ReorderPoint = reorder
	}
	openingQty, present, message := itemOptionalQuantity(body.OpeningQty, "opening qty")
	itemReject(fields, "opening_qty", message)
	if present {
		input.OpeningQty = openingQty
	}
	openingCost, present, message := itemOptionalInteger(body.OpeningCostCents, "opening cost cents", 0, itemOptionalPriceMax)
	itemReject(fields, "opening_cost_cents", message)
	if present {
		input.OpeningCostCents = openingCost
	}

	assetID, assetClear, assetOK := itemOptionalPublicID(body.InventoryAssetAccountID)
	switch {
	case !assetOK:
		itemReject(fields, "inventory_asset_account_id", "The inventory asset account id field must be an integer.")
	case tracking && assetClear:
		itemReject(fields, "inventory_asset_account_id",
			"The inventory asset account id field is required when track inventory is true.")
	case !assetClear:
		owned, err := itemOwnedID(app, ledger.CollectionAccounts, companyID, assetID, "deleted_at = ''")
		if err != nil {
			return input, err
		}
		if !owned {
			itemReject(fields, "inventory_asset_account_id", "The selected inventory asset account id is invalid.")
		}
		input.InventoryAssetAccountID = assetID
	}

	cogsID, cogsClear, cogsOK := itemOptionalPublicID(body.COGSAccountID)
	switch {
	case !cogsOK:
		itemReject(fields, "cogs_account_id", "The cogs account id field must be an integer.")
	case tracking && cogsClear:
		itemReject(fields, "cogs_account_id", "The cogs account id field is required when track inventory is true.")
	case !cogsClear:
		owned, err := itemOwnedID(app, ledger.CollectionAccounts, companyID, cogsID, "deleted_at = ''")
		if err != nil {
			return input, err
		}
		if !owned {
			itemReject(fields, "cogs_account_id", "The selected cogs account id is invalid.")
		}
		input.COGSAccountID = cogsID
	}

	// SaveItem discards both inventory account pointers whenever tracking is
	// false, even when a valid id was supplied.
	if !tracking {
		input.InventoryAssetAccountID = 0
		input.COGSAccountID = 0
	}
	if len(fields) > 0 {
		return input, &validationError{fields}
	}
	return input, nil
}

func itemReject(fields map[string][]string, name, message string) {
	if message != "" && len(fields[name]) == 0 {
		fields[name] = []string{message}
	}
}

// itemText mirrors Laravel's TrimStrings and nullable string rules. Required
// fields reject null, blanks, and non-strings. Optional fields turn null and
// blank strings into an empty value.
func itemText(raw json.RawMessage, label string, max int, required bool) (string, string) {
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
	value = strings.TrimSpace(value)
	if required && value == "" {
		return "", "The " + label + " field is required."
	}
	if utf8.RuneCountInString(value) > max || len(value) > max {
		return "", fmt.Sprintf("The %s field must not be greater than %d characters.", label, max)
	}
	if strings.ContainsRune(value, '\x00') || (label != "description" && strings.ContainsAny(value, "\r\n")) {
		return "", "The " + label + " field must not contain control characters."
	}
	return value, ""
}

// itemOptionalBool accepts Laravel's boolean values and rejects null. Absent
// means create defaults it and update keeps the stored flag.
func itemOptionalBool(raw json.RawMessage) (value bool, set bool, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, false, true
	}
	text := string(trimmed)
	quoted := strings.HasPrefix(text, `"`)
	if quoted {
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return false, false, false
		}
		text = strings.TrimSpace(text)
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

// itemOptionalPublicID accepts an omitted key, null, and empty strings as
// "clear". JSON integers and integer strings are ids. Anything else is not an
// integer. Non-positive and out-of-range ids are reported by the caller as an
// invalid selection.
func itemOptionalPublicID(raw json.RawMessage) (id int64, clear bool, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, true, true
	}
	text := string(trimmed)
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return 0, false, false
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, true, true
		}
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, false, false
	}
	return parsed, false, true
}

// itemOptionalOwnedID validates a nullable company relation and returns zero
// for a cleared key. The returned message is a field validation error.
func itemOptionalOwnedID(raw json.RawMessage, app core.App, collection, companyID, extra, label string) (int64, string, error) {
	id, clear, ok := itemOptionalPublicID(raw)
	if !ok {
		return 0, "The " + label + " field must be an integer.", nil
	}
	if clear {
		return 0, "", nil
	}
	owned, err := itemOwnedID(app, collection, companyID, id, extra)
	if err != nil {
		return 0, "", err
	}
	if !owned {
		return 0, "The selected " + label + " is invalid.", nil
	}
	return id, "", nil
}

func itemOwnedID(app core.App, collection, companyID string, publicID int64, extra string) (bool, error) {
	if publicID <= 0 || publicID > ledger.MaxSafeCents {
		return false, nil
	}
	filter := "company = {:company} && public_id = {:id}"
	if extra != "" {
		filter += " && " + extra
	}
	rec, err := app.FindFirstRecordByFilter(collection, filter, dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec.GetString("company") == companyID, nil
}

// itemOptionalInteger accepts JSON integers, integer strings, and integral
// JSON numbers such as 1500.0 the way Laravel's integer rule does. The value is
// parsed exactly, never through float64.
func itemOptionalInteger(raw json.RawMessage, label string, min, max int64) (int64, bool, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, ""
	}
	text := string(trimmed)
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return 0, false, "The " + label + " field must be an integer."
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, false, ""
		}
	}
	if len(text) > 64 || !stockQuantityNumber.MatchString(text) {
		return 0, false, "The " + label + " field must be an integer."
	}
	rat, ok := new(big.Rat).SetString(text)
	if !ok || !rat.IsInt() || !rat.Num().IsInt64() {
		return 0, false, "The " + label + " field must be an integer."
	}
	value := rat.Num().Int64()
	if value < min {
		return 0, false, fmt.Sprintf("The %s field must be at least %d.", label, min)
	}
	if value > max {
		return 0, false, fmt.Sprintf("The %s field must not be greater than %d.", label, max)
	}
	return value, true, ""
}

// itemOptionalQuantity rounds to the four decimal places in Laravel's stock
// quantity columns before passing the value to the inventory service.
func itemOptionalQuantity(raw json.RawMessage, label string) (string, bool, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false, ""
	}
	text := string(trimmed)
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", false, "The " + label + " field must be a number."
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return "", false, ""
		}
	}
	if len(text) > 64 || !stockQuantityNumber.MatchString(text) {
		return "", false, "The " + label + " field must be a number."
	}
	rat, ok := new(big.Rat).SetString(text)
	if !ok {
		return "", false, "The " + label + " field must be a number."
	}
	if rat.Sign() < 0 {
		return "", false, "The " + label + " field must be at least 0."
	}
	scaled := new(big.Rat).Mul(rat, big.NewRat(itemQuantityScale, 1))
	micros, err := strconv.ParseInt(scaled.FloatString(0), 10, 64)
	if err != nil || micros > itemQuantityMax {
		return "", false, "The " + label + " field must not be greater than 999999999999.9999."
	}
	return itemQuantityFromMicros(micros), true, ""
}

// itemQuantityFromMicros writes the trimmed canonical quantity used by the
// native items columns. The API projection restores four decimals.
func itemQuantityFromMicros(micros int64) string {
	negative := micros < 0
	if negative {
		micros = -micros
	}
	whole := micros / itemQuantityScale
	body := strconv.FormatInt(whole, 10)
	if frac := micros % itemQuantityScale; frac != 0 {
		fracText := fmt.Sprintf("%04d", frac)
		body += "." + strings.TrimRight(fracText, "0")
	}
	if negative {
		body = "-" + body
	}
	return body
}

func projectItem(app core.App, rec *core.Record) (itemResource, error) {
	resource := itemResource{
		ID:                rec.GetInt64("public_id"),
		Name:              rec.GetString("name"),
		DefaultPriceCents: rec.GetInt64("default_price_cents"),
		TrackInventory:    rec.GetBool("track_inventory"),
		QtyOnHand:         itemQuantityText(rec.GetString("qty_on_hand")),
		UnitCostCents:     rec.GetInt64("avg_cost_cents"),
		IsActive:          rec.GetBool("is_active"),
	}
	resource.SKU = nullString(rec.GetString("sku"))
	resource.Description = nullString(rec.GetString("description"))
	if reorder := strings.TrimSpace(rec.GetString("reorder_point")); reorder != "" {
		text := itemQuantityText(reorder)
		resource.ReorderPoint = &text
	}

	companyID := rec.GetString("company")
	var err error
	if resource.IncomeAccountID, err = itemRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("income_account"), companyID); err != nil {
		return resource, err
	}
	if resource.ExpenseAccountID, err = itemRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("expense_account"), companyID); err != nil {
		return resource, err
	}
	if resource.InventoryAssetAccountID, err = itemRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("inventory_asset_account"), companyID); err != nil {
		return resource, err
	}
	if resource.COGSAccountID, err = itemRelationPublicID(app, ledger.CollectionAccounts, rec.GetString("cogs_account"), companyID); err != nil {
		return resource, err
	}
	if resource.DefaultTaxCodeID, err = itemRelationPublicID(app, ledger.CollectionTaxCodes, rec.GetString("default_tax_code"), companyID); err != nil {
		return resource, err
	}
	if resource.DefaultSecondaryTaxCodeID, err = itemRelationPublicID(app, ledger.CollectionTaxCodes, rec.GetString("default_secondary_tax_code"), companyID); err != nil {
		return resource, err
	}
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource, nil
}

func itemRelationPublicID(app core.App, collection, id, companyID string) (*int64, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	rec, err := app.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Defensive tenant check for corrupt or manually edited relation values.
	if company := strings.TrimSpace(rec.GetString("company")); company != "" && company != companyID {
		return nil, nil
	}
	publicID := rec.GetInt64("public_id")
	if publicID <= 0 {
		return nil, nil
	}
	return &publicID, nil
}

// itemQuantityText always answers with the four decimals Laravel's decimal:4
// casts produce. A malformed stored value is returned unchanged so a corrupt
// row is visible rather than silently rewritten.
func itemQuantityText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "0.0000"
	}
	return formatStoredDocumentQuantity(raw)
}

func deleteItem(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := itemPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := itemRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceItems, rec.Id, func() error {
		resource, err := projectItem(app, rec)
		if err != nil {
			return err
		}
		// Soft delete keeps the row, its stable public id, stock movements, cost
		// layers, and every document reference. The native qty_on_hand and cost
		// caches stay consistent for a later restore. A later create takes the
		// next items.public_id.
		rec.Set("deleted_at", types.NowDateTime())
		if err := app.Save(rec); err != nil {
			return err
		}
		actorCollection := strings.TrimSpace(tenant.Principal.Collection)
		if actorCollection == "" {
			actorCollection = string(tenant.Principal.Kind)
		}
		return audit.Append(app, audit.Event{
			RequestDetails:  tenant.Principal.AuditRequest,
			CompanyID:       tenant.Company.Id,
			ActorCollection: actorCollection,
			ActorID:         tenant.Principal.ActorID,
			Action:          auditActionItemDeleted,
			ResourceType:    auditResourceItem,
			ResourceID:      rec.Id,
			OccurredAt:      time.Now().UTC(),
			Payload:         map[string]any{"public_id": id, "before": resource},
		})
	})
	return http.StatusNoContent, nil, err
}

func itemPublicID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func itemRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionItems,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func itemSaveError(err error) error {
	switch {
	case errors.Is(err, ledger.ErrItemNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity,
			"The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrInvalidItemDefaultTaxCode):
		return invalidField("default_tax_code_id", "The selected default tax code id is invalid.")
	case errors.Is(err, ledger.ErrInventoryConflict):
		if strings.Contains(strings.ToLower(err.Error()), "sku") {
			return invalidField("sku", "The sku has already been taken.")
		}
		return &clientError{http.StatusConflict, "The item was changed by another request."}
	case errors.Is(err, ledger.ErrInvalidInventory):
		message := strings.ToLower(err.Error())
		switch {
		case strings.Contains(message, "opening balance equity"),
			strings.Contains(message, "posting period"),
			strings.Contains(message, "locked"):
			return &clientError{http.StatusUnprocessableEntity, "This document could not be posted."}
		case strings.Contains(message, "income account"):
			return invalidField("income_account_id", "The selected income account id is invalid.")
		case strings.Contains(message, "expense account"):
			return invalidField("expense_account_id", "The selected expense account id is invalid.")
		case strings.Contains(message, "inventory asset account"):
			return invalidField("inventory_asset_account_id", "The selected inventory asset account id is invalid.")
		case strings.Contains(message, "cogs account"):
			return invalidField("cogs_account_id", "The selected cogs account id is invalid.")
		default:
			return &clientError{http.StatusUnprocessableEntity, "This item could not be saved."}
		}
	}
	return err
}
