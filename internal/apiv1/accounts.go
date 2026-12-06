package apiv1

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const accountSelect = `
	SELECT a.public_id AS id, parent.public_id AS parent_id, a.code, a.name, a.type, a.subtype,
	       a.normal_balance, NULLIF(a.currency_code, '') AS currency_code,
	       NULLIF(a.description, '') AS description, NULLIF(a.cash_flow_activity, '') AS cash_flow_activity,
	       tax.public_id AS default_tax_code_id,
	       a.is_system, a.is_active, a.balance_cents, a.created
	FROM accounts AS a
	LEFT JOIN accounts AS parent ON parent.id = a.parent AND parent.company = a.company
	LEFT JOIN tax_codes AS tax ON tax.id = a.default_tax_code AND tax.company = a.company
	WHERE a.company = {:company} AND a.deleted_at = ''
`

type accountResource struct {
	ID               int64   `db:"id" json:"id"`
	Code             string  `db:"code" json:"code"`
	Name             string  `db:"name" json:"name"`
	Type             string  `db:"type" json:"type"`
	Subtype          string  `db:"subtype" json:"subtype"`
	NormalBalance    string  `db:"normal_balance" json:"normal_balance"`
	CurrencyCode     *string `db:"currency_code" json:"currency_code"`
	ParentID         *int64  `db:"parent_id" json:"parent_id"`
	DefaultTaxCodeID *int64  `db:"default_tax_code_id" json:"default_tax_code_id"`
	Description      *string `db:"description" json:"description"`
	CashFlowActivity *string `db:"cash_flow_activity" json:"cash_flow_activity"`
	IsSystem         bool    `db:"is_system" json:"is_system"`
	IsActive         bool    `db:"is_active" json:"is_active"`
	BalanceCents     int64   `db:"balance_cents" json:"balance_cents"`
	Created          string  `db:"created" json:"-"`
	CreatedAt        *string `db:"-" json:"created_at"`
}

func (a *accountResource) formatDate() error {
	date, err := types.ParseDateTime(a.Created)
	if err != nil {
		return err
	}
	if !date.IsZero() {
		formatted := date.Time().Format("2006-01-02T15:04:05-07:00")
		a.CreatedAt = &formatted
	}
	return nil
}

func accountByID(app core.App, company string, id int64) (accountResource, error) {
	var result accountResource
	err := app.DB().NewQuery(accountSelect + " AND a.public_id = {:id}").
		Bind(dbx.Params{"company": company, "id": id}).One(&result)
	if errors.Is(err, sql.ErrNoRows) {
		return result, access.ErrCrossTenantRecord
	}
	if err != nil {
		return result, err
	}
	return result, result.formatDate()
}

func showAccount(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := accountID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := accountByID(app, tenant.Company.Id, id)
	return http.StatusOK, envelope{Data: result}, err
}

func listAccounts(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	filter := ""
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter = " AND (a.code LIKE {:search} OR a.name LIKE {:search})"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM accounts a WHERE a.company = {:company} AND a.deleted_at = ''" + filter).
		Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
		return 0, nil, err
	}
	items := make([]accountResource, 0)
	if pager.page <= pager.lastPage() {
		sort, direction := "a.code", " ASC"
		switch query.Get("sort") {
		case "code", "name", "balance_cents", "id":
			sort = "a." + query.Get("sort")
			if sort == "a.id" {
				sort = "a.public_id"
			}
			if !strings.EqualFold(query.Get("direction"), "asc") {
				direction = " DESC"
			}
		}
		params["offset"] = (pager.page - 1) * pager.perPage
		params["limit"] = pager.perPage
		err := app.DB().NewQuery(accountSelect + filter +
			" ORDER BY " + sort + direction + ", a.public_id ASC LIMIT {:limit} OFFSET {:offset}").
			Bind(params).WithContext(e.Request.Context()).All(&items)
		if err != nil {
			return 0, nil, err
		}
		for i := range items {
			if err := items[i].formatDate(); err != nil {
				return 0, nil, err
			}
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

type accountInput struct {
	Code             string          `json:"code"`
	Name             string          `json:"name"`
	Subtype          string          `json:"subtype"`
	Description      string          `json:"description"`
	IsActive         json.RawMessage `json:"is_active"`
	ParentID         json.RawMessage `json:"parent_id"`
	CurrencyCode     json.RawMessage `json:"currency_code"`
	CashFlowActivity json.RawMessage `json:"cash_flow_activity"`
	DefaultTaxCodeID json.RawMessage `json:"default_tax_code_id"`
	taxPresent       bool
	taxClear         bool
	taxID            int64
	currencyPresent  bool
	currencyClear    bool
	currencyCode     string
}

func saveAccount(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		data, err := persistAccount(e, app, tenant, policy, ledger.AccountInput{Active: true})
		return http.StatusCreated, data, err
	}
	id, err := accountID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := accountRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	input := ledger.AccountInput{ID: id, ExpectedUpdated: rec.GetString("updated"), Active: rec.GetBool("is_active")}
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAccounts, rec.Id, func() error {
		var saveErr error
		data, saveErr = persistAccount(e, app, tenant, policy, input)
		return saveErr
	})
	return http.StatusOK, data, err
}

func persistAccount(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, input ledger.AccountInput) (any, error) {
	company := tenant.Company.Id

	var body accountInput
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return nil, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return nil, invalidField("body", "Submit one valid JSON object.")
	}

	if err := body.validate(app, company); err != nil {
		return nil, err
	}
	input.Code, input.Name, input.Subtype, input.Description = body.Code, body.Name, body.Subtype, body.Description
	if body.IsActive != nil {
		input.Active = accountBoolean(body.IsActive) == 1
	}
	input.ParentID, _ = parentID(body.ParentID)
	if body.taxPresent {
		input.DefaultTaxCodeSet = true
		if !body.taxClear {
			input.DefaultTaxCodeID = body.taxID
		}
	}
	result, err := ledger.NewService(app, policy).SaveAccount(e.Request.Context(), tenant.Principal, company, input)
	if err != nil {
		switch {
		case errors.Is(err, ledger.ErrAccountNotFound):
			err = access.ErrCrossTenantRecord
		case errors.Is(err, ledger.ErrAccountConflict):
			err = invalidField("code", "The code has already been taken.")
		case errors.Is(err, ledger.ErrInvalidAccountDefaultTaxCode):
			err = invalidField("default_tax_code_id", "The selected default tax code id is invalid.")
		case errors.Is(err, ledger.ErrInvalidAccount):
			err = invalidAccountError(err)
		}
		return nil, err
	}

	if body.currencyPresent {
		if err := applyAccountCurrency(app, tenant, result, body); err != nil {
			return nil, err
		}
	}

	if body.CashFlowActivity != nil {
		var requested string
		if err := json.Unmarshal(body.CashFlowActivity, &requested); err != nil {
			return nil, err
		}
		if err := saveCashFlowActivity(app, tenant, result, strings.TrimSpace(requested)); err != nil {
			return nil, err
		}
	}

	resource, err := accountByID(app, company, result.ID)
	return envelope{Data: resource}, err
}

func (body *accountInput) validate(app core.App, companyID string) error {
	fields := make(map[string][]string)
	required := []struct {
		name, value string
		max         int
	}{
		{"code", body.Code, 20}, {"name", body.Name, 255}, {"subtype", body.Subtype, 255},
	}
	for _, f := range required {
		value := strings.TrimSpace(f.value)
		if value == "" {
			fields[f.name] = []string{"The " + f.name + " field is required."}
		} else if utf8.RuneCountInString(value) > f.max || strings.ContainsAny(value, "\r\n\x00") {
			fields[f.name] = []string{"The " + f.name + " field is invalid."}
		}
	}
	if len(body.Description) > 65535 || strings.ContainsRune(body.Description, 0) {
		fields["description"] = []string{"The description field is invalid."}
	}
	col, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		return err
	}
	subtypes, ok := col.Fields.GetByName("subtype").(*core.SelectField)
	if !ok {
		return errors.New("account subtype field missing")
	}
	if _, exists := fields["subtype"]; !exists && !slices.Contains(subtypes.Values, strings.TrimSpace(body.Subtype)) {
		fields["subtype"] = []string{"The selected subtype is invalid."}
	}
	if _, valid := parentID(body.ParentID); !valid {
		fields["parent_id"] = []string{"The selected parent id is invalid."}
	}
	if body.IsActive != nil && accountBoolean(body.IsActive) < 0 {
		fields["is_active"] = []string{"The is active field must be true or false."}
	}
	present, clear, code, formatOK := parseAccountCurrency(body.CurrencyCode)
	if !formatOK {
		fields["currency_code"] = []string{"The currency code field must be a string."}
	} else if present && !clear {
		enabled, err := enabledForeignCurrencyCodes(app, companyID)
		if err != nil {
			return err
		}
		if !slices.Contains(enabled, code) {
			fields["currency_code"] = []string{"The selected currency code is invalid."}
		}
		body.currencyPresent, body.currencyClear, body.currencyCode = present, clear, code
	} else {
		body.currencyPresent, body.currencyClear, body.currencyCode = present, clear, code
	}
	if body.CashFlowActivity != nil {
		var activity string
		if err := json.Unmarshal(body.CashFlowActivity, &activity); err != nil {
			fields["cash_flow_activity"] = []string{"The selected cash flow activity is invalid."}
		} else {
			switch strings.TrimSpace(activity) {
			case "", "operating", "investing", "financing":
			default:
				fields["cash_flow_activity"] = []string{"The selected cash flow activity is invalid."}
			}
		}
	}
	present, clear, id, formatOK := parseAccountTaxCodeID(body.DefaultTaxCodeID)
	if !formatOK {
		fields["default_tax_code_id"] = []string{"The default tax code id field must be an integer."}
	} else if present && !clear && (id <= 0 || id > ledger.MaxSafeCents) {
		fields["default_tax_code_id"] = []string{"The selected default tax code id is invalid."}
	} else {
		body.taxPresent, body.taxClear, body.taxID = present, clear, id
	}
	if len(fields) > 0 {
		return &validationError{fields}
	}
	return nil
}

// parseAccountCurrency mirrors Laravel's nullable string rule for currency_code.
// Omitted keeps the stored value; null and empty strings clear it; any other
// string is uppercased and trimmed (prepareForValidation) before the enabled
// foreign-currency list is checked.
func parseAccountCurrency(raw json.RawMessage) (present, clear bool, code string, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, false, "", true
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return true, true, "", true
	}
	if trimmed[0] != '"' {
		return true, false, "", false
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err != nil {
		return true, false, "", false
	}
	text = strings.ToUpper(strings.TrimSpace(text))
	if text == "" {
		return true, true, "", true
	}
	return true, false, text, true
}

// enabledForeignCurrencyCodes is Laravel's StoreAccountRequest list: active,
// non-home company currencies, uppercased.
func enabledForeignCurrencyCodes(app core.App, companyID string) ([]string, error) {
	recs, err := app.FindRecordsByFilter(ledger.CollectionCompanyCurrencies,
		"company = {:company} && is_home = false && is_active = true", "currency_code", 0, 0,
		dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(recs))
	for _, rec := range recs {
		code := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
		if code != "" {
			codes = append(codes, code)
		}
	}
	return codes, nil
}

// applyAccountCurrency ports SaveAccount's currency branch: only an active
// multi-currency company's bank / credit-card account that has no journal lines
// may carry a foreign currency. Anything else leaves the stored value alone,
// exactly like the Laravel action.
func applyAccountCurrency(app core.App, tenant *access.AuthorizedTenant, result ledger.AccountResult, body accountInput) error {
	if !tenant.Company.GetBool("multicurrency_enabled") {
		return nil
	}
	subtype := strings.TrimSpace(body.Subtype)
	if subtype != "bank" && subtype != "credit_card" {
		return nil
	}
	rec, err := accountRecord(app, tenant.Company.Id, result.ID)
	if err != nil {
		return err
	}
	var referenced int
	err = app.DB().NewQuery(`SELECT 1 FROM journal_lines WHERE company = {:company} AND account = {:account} LIMIT 1`).
		Bind(dbx.Params{"company": tenant.Company.Id, "account": rec.Id}).Row(&referenced)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	desired := ""
	if !body.currencyClear {
		desired = body.currencyCode
	}
	if rec.GetString("currency_code") == desired {
		return nil
	}
	rec.Set("currency_code", desired)
	updated := types.NowDateTime()
	if last := rec.GetDateTime("updated"); updated.String() <= last.String() {
		updated = last.Add(time.Millisecond)
	}
	rec.SetRaw("updated", updated)
	return app.Save(rec)
}

// SaveAccount owns the chart fields. Apply this reporting override and its
// audit event within the same API transaction as the core account mutation.
func saveCashFlowActivity(app core.App, tenant *access.AuthorizedTenant, account ledger.AccountResult, activity string) error {
	if account.Subtype == "bank" || account.Type == "income" || account.Type == "expense" {
		activity = ""
	}
	rec, err := accountRecord(app, tenant.Company.Id, account.ID)
	if err != nil {
		return err
	}
	previous := rec.GetString("cash_flow_activity")
	if previous == activity {
		return nil
	}
	now := types.NowDateTime()
	updated := now
	if last := rec.GetDateTime("updated"); updated.String() <= last.String() {
		updated = last.Add(time.Millisecond)
	}
	rec.Set("cash_flow_activity", activity)
	rec.SetRaw("updated", updated)
	if err := app.Save(rec); err != nil {
		return err
	}
	return audit.Append(app, audit.Event{
		RequestDetails: tenant.Principal.AuditRequest,
		CompanyID:      tenant.Company.Id, ActorCollection: string(access.ActorAPIKey), ActorID: tenant.Principal.ActorID,
		Action: "account.cash_flow_activity_updated", ResourceType: "account", ResourceID: rec.Id, OccurredAt: now.Time(),
		Payload: map[string]any{"before": previous, "after": activity},
	})
}

// parseAccountTaxCodeID mirrors Laravel's nullable integer rule.
// Omitted leaves the stored value. Null and empty strings clear it. A positive integer,
// or an integer string, is a tax code public id. Zero and out-of-range
// integers are present but not selectable.
func parseAccountTaxCodeID(raw json.RawMessage) (present, clear bool, id int64, formatOK bool) {
	if len(raw) == 0 {
		return false, false, 0, true
	}
	if string(raw) == "null" {
		return true, true, 0, true
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return true, false, 0, false
		}
		value = strings.TrimSpace(text)
	}
	if value == "" {
		return true, true, 0, true
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return true, false, 0, false
	}
	return true, false, parsed, true
}

// Laravel's integer validator accepts integer strings as well as JSON numbers.
func parentID(raw json.RawMessage) (int64, bool) {
	if raw == nil || string(raw) == "null" {
		return 0, true
	}
	value := string(raw)
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, true
		}
	}
	parsed, err := accountID(value)
	return parsed, err == nil
}

func accountBoolean(raw json.RawMessage) int {
	switch string(raw) {
	case `true`, `1`, `"1"`:
		return 1
	case `false`, `0`, `"0"`:
		return 0
	default:
		return -1
	}
}

func invalidAccountError(err error) error {
	switch {
	case strings.Contains(err.Error(), "a system account's type"):
		return &clientError{http.StatusUnprocessableEntity, "A system account's type cannot be changed."}
	case strings.Contains(err.Error(), "an account with transactions"):
		return &clientError{http.StatusUnprocessableEntity, "An account with transactions cannot change its type."}
	case strings.Contains(err.Error(), "parent"):
		return invalidField("parent_id", "The selected parent id is invalid.")
	default:
		return invalidField("subtype", "The selected subtype is invalid for this account.")
	}
}

func invalidField(field, text string) error {
	return &validationError{map[string][]string{field: {text}}}
}

func accountID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func accountRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func deleteAccount(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := accountID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := accountRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceAccounts, rec.Id, func() error {
		return softDeleteAccount(app, tenant, rec, id)
	})
	return http.StatusNoContent, nil, err
}

func softDeleteAccount(app core.App, tenant *access.AuthorizedTenant, rec *core.Record, id int64) error {
	var referenced int
	err := app.DB().NewQuery(`SELECT 1 FROM journal_lines WHERE company = {:company} AND account = {:account} LIMIT 1`).
		Bind(dbx.Params{"company": tenant.Company.Id, "account": rec.Id}).Row(&referenced)
	if err == nil {
		return &clientError{http.StatusConflict, "Account has transactions; deactivate instead."}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := types.NowDateTime()
	if err := ledger.WriteObservedDeletion(app, tenant, rec, "account"); err != nil {
		return err
	}
	rec.Set("deleted_at", now)
	if err := app.Save(rec); err != nil {
		return err
	}
	return nil
}
