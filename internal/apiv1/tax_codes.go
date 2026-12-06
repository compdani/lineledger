package apiv1

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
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
	taxCodesPath = "/tax-codes"

	// Keep this scope in sync with internal/ledger taxCodeSeqScope. The v1
	// resource and the ledger tax service must draw from one public-id
	// sequence so a code created through either path can never reuse an id.
	taxCodeSequenceScope = "tax_codes.public_id"

	taxCodeMaxCodeRunes = 20
	taxCodeMaxNameRunes = 255

	auditActionTaxCodeCreated = "tax_code.created"
	auditActionTaxCodeUpdated = "tax_code.updated"
	auditActionTaxCodeDeleted = "tax_code.deleted"

	taxCodeResourceType = "tax_code"

	taxAppliesToSaleOnly     = "sale_only"
	taxAppliesToPurchaseOnly = "purchase_only"
	taxAppliesToBoth         = "both"

	// The v1 contract uses basis points (1% = 100 bp) and allows three
	// decimals, e.g. QST at 997.5 bp. Internally the value is kept in
	// thousandths of a basis point so every accepted rate is exact.
	taxRateMilliPerBasisPoint = int64(1000)
	taxRateMaxBasisPoints     = int64(100000)
	taxRateMaxMilli           = taxRateMaxBasisPoints * taxRateMilliPerBasisPoint

	// The PocketBase rate column stores the percentage the staff UI shows:
	// 13% is "13" and QST 9.975% is "9.975". A basis point is 1/100 of a
	// percent, so one thousandth of a basis point is 1/100000 percent.
	taxRateMilliPerPercent = int64(100000)
)

var (
	taxRateJSONNumberPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)
	taxRateNumericString     = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
)

// Tax codes use the shared v1 key policy and rate limiter. RegisterRoutes must
// mount this on the shared /api/v1 group alongside the other v1 resources.
func registerTaxCodeRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(taxCodesPath, resourceRoute(keys, limits, "tax-codes", false, listTaxCodes))
	v1.GET(taxCodesPath+"/{id}", resourceRoute(keys, limits, "tax-codes", false, showTaxCode))
	v1.POST(taxCodesPath, resourceRoute(keys, limits, "tax-codes", true, saveTaxCode))
	v1.PUT(taxCodesPath+"/{id}", resourceRoute(keys, limits, "tax-codes", true, saveTaxCode))
	v1.PATCH(taxCodesPath+"/{id}", resourceRoute(keys, limits, "tax-codes", true, saveTaxCode))
	v1.DELETE(taxCodesPath+"/{id}", resourceRoute(keys, limits, "tax-codes", true, deleteTaxCode))
}

// taxRateBasisPoints is a non-negative rate in thousandths of a basis point.
// It marshals as a JSON number, keeping whole rates as integers and writing the
// smallest exact decimal for fractional rates, matching the Laravel resource.
type taxRateBasisPoints struct {
	milli int64
}

func (r taxRateBasisPoints) MarshalJSON() ([]byte, error) {
	return []byte(r.numberString()), nil
}

func (r *taxRateBasisPoints) UnmarshalJSON(raw []byte) error {
	value, message := parseTaxRateBasisPoints(json.RawMessage(raw))
	if message != "" {
		return errors.New(message)
	}
	*r = value
	return nil
}

// numberString renders 1300 as "1300", 997.5 as "997.5", and 997.125 as
// "997.125" without a binary floating-point round trip.
func (r taxRateBasisPoints) numberString() string {
	whole := r.milli / taxRateMilliPerBasisPoint
	remainder := r.milli % taxRateMilliPerBasisPoint
	if remainder == 0 {
		return strconv.FormatInt(whole, 10)
	}
	fraction := fmt.Sprintf("%03d", remainder)
	fraction = strings.TrimRight(fraction, "0")
	return strconv.FormatInt(whole, 10) + "." + fraction
}

// percentString renders the rate for the PocketBase rate column, which stores
// percentages at the source field scale: 1300 bp -> "13", 997.5 bp -> "9.975".
func (r taxRateBasisPoints) percentString() string {
	whole := r.milli / taxRateMilliPerPercent
	remainder := r.milli % taxRateMilliPerPercent
	if remainder == 0 {
		return strconv.FormatInt(whole, 10)
	}
	fraction := fmt.Sprintf("%05d", remainder)
	fraction = strings.TrimRight(fraction, "0")
	return strconv.FormatInt(whole, 10) + "." + fraction
}

// taxCodeResource mirrors the Laravel v1 resource. PocketBase stores the
// optional agency as a relation and the percentage the rate column holds, so
// agency_id is projected from the related agency's public id and
// rate_basis_points is derived from that percentage. A blank applies_to, which
// only a row written before the backfill can still have, projects as "both".
type taxCodeResource struct {
	ID              int64              `json:"id"`
	Code            string             `json:"code"`
	Name            string             `json:"name"`
	RateBasisPoints taxRateBasisPoints `json:"rate_basis_points"`
	AgencyID        *int64             `json:"agency_id"`
	AppliesTo       string             `json:"applies_to"`
	IsRecoverable   bool               `json:"is_recoverable"`
	IsActive        bool               `json:"is_active"`
	CreatedAt       *string            `json:"created_at"`
}

func showTaxCode(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := taxCodeID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := taxCodeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	resource, err := projectTaxCode(app, rec)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: resource}, nil
}

func listTaxCodes(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	where := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		// Laravel searches code and name with a raw LIKE. Use the same raw
		// LIKE for both the count and the page so wildcard input behaves
		// consistently.
		where += " AND (code LIKE {:search} OR name LIKE {:search})"
		params["search"] = "%" + search + "%"
	}

	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + ledger.CollectionTaxCodes + " WHERE " + where).
		Bind(params).Row(&pager.total); err != nil {
		return 0, nil, err
	}

	items := make([]taxCodeResource, 0)
	if pager.page <= pager.lastPage() {
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + ledger.CollectionTaxCodes +
			" WHERE " + where + " ORDER BY " + taxCodeSQLSort(query) + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).Column(&ids); err != nil {
			return 0, nil, err
		}
		for _, id := range ids {
			rec, err := app.FindRecordById(ledger.CollectionTaxCodes, id)
			if err != nil {
				return 0, nil, err
			}
			resource, err := projectTaxCode(app, rec)
			if err != nil {
				return 0, nil, err
			}
			items = append(items, resource)
		}
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}

// taxCodeSQLSort follows AppliesApiListFilters: the default is code asc, a
// whitelisted sort direction is ascending only for direction=asc, otherwise
// descending. public_id is the stable tie-breaker. rate_basis_points sorts on
// the stored percentage as a number rather than as text.
func taxCodeSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "code":
		field = "code"
	case "name":
		field = "name"
	case "rate_basis_points":
		field = "CAST(rate AS REAL)"
	case "id":
		field = "public_id"
	}
	if field == "" {
		return "code ASC, public_id ASC"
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

type taxCodeInput struct {
	Code            string          `json:"code"`
	Name            string          `json:"name"`
	RateBasisPoints json.RawMessage `json:"rate_basis_points"`
	AgencyID        json.RawMessage `json:"agency_id"`
	AppliesTo       string          `json:"applies_to"`
	IsRecoverable   json.RawMessage `json:"is_recoverable"`
	IsActive        json.RawMessage `json:"is_active"`
}

type taxCodeWrite struct {
	code        string
	name        string
	rate        taxRateBasisPoints
	agency      *core.Record
	appliesTo   string
	recoverable *bool
	active      *bool
}

func saveTaxCode(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	if e.Request.Method == http.MethodPost {
		return persistTaxCode(e, app, tenant, nil)
	}
	id, err := taxCodeID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := taxCodeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTaxCodes, existing.Id, func() error {
		var writeErr error
		status, data, writeErr = persistTaxCode(e, app, tenant, existing)
		return writeErr
	})
	return status, data, err
}

func persistTaxCode(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}

	var body taxCodeInput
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
	write, err := resolveTaxCode(app, tenant.Company.Id, &body, exclude)
	if err != nil {
		return 0, nil, err
	}

	var before map[string]any
	if existing != nil {
		previous, err := projectTaxCode(app, existing)
		if err != nil {
			return 0, nil, err
		}
		before = taxCodeSnapshot(previous)
	}
	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, taxCodeSequenceScope)
		if err != nil {
			return 0, nil, err
		}
		rec, err = newTaxCodeRecord(app, tenant.Company.Id, publicID)
		if err != nil {
			return 0, nil, err
		}
	}

	rec.Set("code", write.code)
	rec.Set("name", write.name)
	rec.Set("rate", write.rate.percentString())
	if write.agency == nil {
		rec.Set("tax_agency", "")
	} else {
		rec.Set("tax_agency", write.agency.Id)
	}
	rec.Set("applies_to", write.appliesTo)
	// Laravel's SaveTaxCode defaults both flags to true on create and leaves
	// them untouched on update when the request omits them.
	if write.recoverable != nil {
		rec.Set("is_recoverable", *write.recoverable)
	} else if existing == nil {
		rec.Set("is_recoverable", true)
	}
	if write.active != nil {
		rec.Set("is_active", *write.active)
	} else if existing == nil {
		rec.Set("is_active", true)
	}
	if err := app.Save(rec); err != nil {
		if mapped := taxCodeSaveError(err); mapped != nil {
			return 0, nil, mapped
		}
		return 0, nil, err
	}

	resource, err := projectTaxCode(app, rec)
	if err != nil {
		return 0, nil, err
	}
	action := auditActionTaxCodeCreated
	payload := map[string]any{"public_id": resource.ID, "after": taxCodeSnapshot(resource)}
	if existing != nil {
		action = auditActionTaxCodeUpdated
		payload["before"] = before
	}
	if err := appendTaxCodeAudit(app, tenant, action, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func newTaxCodeRecord(app core.App, companyID string, publicID int64) (*core.Record, error) {
	col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	return rec, nil
}

func resolveTaxCode(app core.App, companyID string, body *taxCodeInput, excludeRecordID string) (taxCodeWrite, error) {
	fields := make(map[string][]string)
	write := taxCodeWrite{
		code:      strings.TrimSpace(body.Code),
		name:      strings.TrimSpace(body.Name),
		appliesTo: strings.TrimSpace(body.AppliesTo),
	}

	if write.code == "" {
		fields["code"] = []string{"The code field is required."}
	} else if utf8.RuneCountInString(write.code) > taxCodeMaxCodeRunes {
		fields["code"] = []string{"The code field must not be greater than 20 characters."}
	}
	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > taxCodeMaxNameRunes {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}

	// rate_basis_points is required|numeric|min:0|max:100000. Laravel's save
	// action then rounds the accepted value to three decimals.
	rate, rateMessage := parseTaxRateBasisPoints(body.RateBasisPoints)
	if rateMessage != "" {
		fields["rate_basis_points"] = []string{rateMessage}
	} else {
		write.rate = rate
	}

	// agency_id is nullable|integer and must name an agency in the caller's
	// company. An omitted value clears the relation, matching SaveTaxCode.
	agencyPublicID, valid := taxCodeOptionalPublicID(body.AgencyID)
	if !valid {
		fields["agency_id"] = []string{"The selected agency id is invalid."}
	} else if agencyPublicID != 0 {
		agency, err := app.FindFirstRecordByFilter(ledger.CollectionTaxAgencies,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": companyID, "id": agencyPublicID})
		if errors.Is(err, sql.ErrNoRows) {
			fields["agency_id"] = []string{"The selected agency id is invalid."}
		} else if err != nil {
			// Surface infrastructure failures rather than turning them into a 422.
			return write, err
		} else {
			write.agency = agency
		}
	}

	// applies_to is required Rule::enum(TaxAppliesTo).
	switch write.appliesTo {
	case taxAppliesToSaleOnly, taxAppliesToPurchaseOnly, taxAppliesToBoth:
	case "":
		fields["applies_to"] = []string{"The applies to field is required."}
	default:
		fields["applies_to"] = []string{"The selected applies to is invalid."}
	}

	if recoverable, set, valid := taxCodeOptionalBool(body.IsRecoverable); !valid {
		fields["is_recoverable"] = []string{"The is recoverable field must be true or false."}
	} else if set {
		write.recoverable = &recoverable
	}
	if active, set, valid := taxCodeOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.active = &active
	}

	if _, exists := fields["code"]; !exists && write.code != "" {
		taken, err := taxCodeTaken(app, companyID, write.code, excludeRecordID)
		if err != nil {
			return write, err
		}
		// Laravel's unique rule and the native (company, code) index are both
		// effectively case-insensitive in the production database collation.
		// Check explicitly so a clear 422 wins over a driver error.
		if taken {
			fields["code"] = []string{"The code has already been taken."}
		}
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

// parseTaxRateBasisPoints accepts a JSON number or numeric string, matching
// Laravel's numeric rule, and rounds it half-up to the column's three decimal
// places. Errors are user-facing field messages.
func parseTaxRateBasisPoints(raw json.RawMessage) (taxRateBasisPoints, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return taxRateBasisPoints{}, "The rate basis points field is required."
	}
	text, ok := taxRateText(trimmed)
	if !ok {
		return taxRateBasisPoints{}, "The rate basis points field must be a number."
	}
	if text == "" {
		return taxRateBasisPoints{}, "The rate basis points field is required."
	}
	if len(text) > 64 {
		return taxRateBasisPoints{}, "The rate basis points field must be a number."
	}
	if extreme, message, handled := taxRateExtremeExponent(text); handled {
		return extreme, message
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return taxRateBasisPoints{}, "The rate basis points field must be a number."
	}
	if value.Sign() < 0 {
		return taxRateBasisPoints{}, "The rate basis points field must be at least 0."
	}
	if value.Cmp(new(big.Rat).SetInt64(taxRateMaxBasisPoints)) > 0 {
		return taxRateBasisPoints{}, "The rate basis points field must not be greater than 100000."
	}
	scaled := new(big.Rat).Mul(value, new(big.Rat).SetInt64(taxRateMilliPerBasisPoint))
	milli, ok := roundRatHalfUp(scaled)
	if !ok || milli > taxRateMaxMilli {
		return taxRateBasisPoints{}, "The rate basis points field must not be greater than 100000."
	}
	return taxRateBasisPoints{milli: milli}, ""
}

func taxRateText(raw []byte) (string, bool) {
	if len(raw) > 0 && raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return "", true
		}
		return value, taxRateNumericString.MatchString(value)
	}
	value := string(raw)
	return value, taxRateJSONNumberPattern.MatchString(value)
}

// taxRateExtremeExponent resolves exponents that would force a huge rational
// allocation before math/big sees them. A very small positive value rounds to
// zero; a very large one is over the maximum. Exact exponents in the normal
// range are left to math/big.
func taxRateExtremeExponent(text string) (taxRateBasisPoints, string, bool) {
	index := strings.IndexAny(text, "eE")
	if index < 0 {
		return taxRateBasisPoints{}, "", false
	}
	exponentText := text[index+1:]
	if exponent, err := strconv.Atoi(exponentText); err == nil && exponent >= -300 && exponent <= 300 {
		return taxRateBasisPoints{}, "", false
	}
	mantissa := strings.TrimLeft(text[:index], "+-")
	mantissa = strings.ReplaceAll(mantissa, ".", "")
	if strings.Trim(mantissa, "0") == "" {
		return taxRateBasisPoints{}, "", true
	}
	if strings.HasPrefix(text, "-") {
		return taxRateBasisPoints{}, "The rate basis points field must be at least 0.", true
	}
	if strings.HasPrefix(exponentText, "-") {
		return taxRateBasisPoints{}, "", true
	}
	return taxRateBasisPoints{}, "The rate basis points field must not be greater than 100000.", true
}

// roundRatHalfUp rounds a non-negative rational to the nearest integer, with
// halves rounded away from zero, using integer arithmetic only.
func roundRatHalfUp(value *big.Rat) (int64, bool) {
	if value == nil || value.Sign() < 0 {
		return 0, false
	}
	quotient := new(big.Int)
	remainder := new(big.Int)
	quotient.QuoRem(value.Num(), value.Denom(), remainder)
	if remainder.Sign() != 0 {
		twice := new(big.Int).Lsh(remainder, 1)
		if twice.Cmp(value.Denom()) >= 0 {
			quotient.Add(quotient, big.NewInt(1))
		}
	}
	if !quotient.IsInt64() {
		return 0, false
	}
	return quotient.Int64(), true
}

func parseTaxCodeStoredRate(raw string) (taxRateBasisPoints, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return taxRateBasisPoints{}, errors.New("tax code has no rate")
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return taxRateBasisPoints{}, fmt.Errorf("tax code rate %q is not a decimal", raw)
	}
	if value.Sign() < 0 {
		return taxRateBasisPoints{}, fmt.Errorf("tax code rate %q is negative", raw)
	}
	scaled := new(big.Rat).Mul(value, new(big.Rat).SetInt64(taxRateMilliPerPercent))
	milli, ok := roundRatHalfUp(scaled)
	if !ok || milli > taxRateMaxMilli {
		return taxRateBasisPoints{}, fmt.Errorf("tax code rate %q is out of range", raw)
	}
	return taxRateBasisPoints{milli: milli}, nil
}

// taxCodeOptionalPublicID accepts null, empty strings (Laravel's
// ConvertEmptyStringsToNull), JSON integers, and integer strings. Positive ids
// stay in the same safe range as the rest of the numeric v1 surface.
func taxCodeOptionalPublicID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, true
	}
	value := string(trimmed)
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &value); err != nil {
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

// taxCodeOptionalBool reports the value, whether it was supplied, and whether
// it is valid. Absent means "leave unchanged/default"; JSON null is invalid.
func taxCodeOptionalBool(raw json.RawMessage) (bool, bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, false, true
	}
	switch string(trimmed) {
	case "true", "1", `"1"`:
		return true, true, true
	case "false", "0", `"0"`:
		return false, true, true
	default:
		return false, false, false
	}
}

func taxCodeTaken(app core.App, companyID, code, excludeRecordID string) (bool, error) {
	var id string
	query := "SELECT id FROM " + ledger.CollectionTaxCodes +
		" WHERE company = {:company} AND LOWER(code) = LOWER({:code})"
	params := dbx.Params{"company": companyID, "code": code}
	if excludeRecordID != "" {
		query += " AND id != {:exclude}"
		params["exclude"] = excludeRecordID
	}
	query += " LIMIT 1"
	err := app.DB().NewQuery(query).Bind(params).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return id != "", nil
}

func taxCodeSaveError(err error) error {
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "unique"):
		if strings.Contains(message, "public_id") {
			return nil
		}
		return invalidField("code", "The code has already been taken.")
	case strings.Contains(message, "tax_agency") && strings.Contains(message, "required"):
		return invalidField("agency_id", "The selected agency id is invalid.")
	default:
		return nil
	}
}

func deleteTaxCode(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := taxCodeID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := taxCodeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	// The lease check runs after the tenant-scoped lookup and rolls back with a
	// refused or failed delete.
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTaxCodes, rec.Id, func() error {
		if err := checkDeleteReferences(app, rec, "Tax code is used by other records; deactivate it instead."); err != nil {
			return err
		}
		resource, err := projectTaxCode(app, rec)
		if err != nil {
			return err
		}
		payload := map[string]any{"public_id": id, "before": taxCodeSnapshot(resource)}
		if err := app.Delete(rec); err != nil {
			return err
		}
		return appendTaxCodeAudit(app, tenant, auditActionTaxCodeDeleted, rec.Id, payload)
	})
	return http.StatusNoContent, nil, err
}

func taxCodeID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func taxCodeRecord(app core.App, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionTaxCodes,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func projectTaxCode(app core.App, rec *core.Record) (taxCodeResource, error) {
	rate, err := parseTaxCodeStoredRate(rec.GetString("rate"))
	if err != nil {
		return taxCodeResource{}, err
	}
	resource := taxCodeResource{
		ID:              rec.GetInt64("public_id"),
		Code:            rec.GetString("code"),
		Name:            rec.GetString("name"),
		RateBasisPoints: rate,
		AppliesTo:       rec.GetString("applies_to"),
		IsRecoverable:   rec.GetBool("is_recoverable"),
		IsActive:        rec.GetBool("is_active"),
	}
	if resource.AppliesTo == "" {
		resource.AppliesTo = taxAppliesToBoth
	}
	agencyID, err := taxCodeAgencyPublicID(app, rec)
	if err != nil {
		return resource, err
	}
	resource.AgencyID = agencyID
	if created := rec.GetDateTime("created"); !created.IsZero() {
		formatted := created.Time().Format("2006-01-02T15:04:05-07:00")
		resource.CreatedAt = &formatted
	}
	return resource, nil
}

func taxCodeAgencyPublicID(app core.App, rec *core.Record) (*int64, error) {
	agencyRecordID := taxCodeRelationID(rec, "tax_agency")
	if agencyRecordID == "" {
		return nil, nil
	}
	agency, err := app.FindRecordById(ledger.CollectionTaxAgencies, agencyRecordID)
	if err != nil {
		return nil, err
	}
	// Defensive tenant check for corrupt or manually edited relation values.
	if companyID := taxCodeRelationID(rec, "company"); companyID != "" &&
		taxCodeRelationID(agency, "company") != companyID {
		return nil, fmt.Errorf("tax code %s agency belongs to another company", rec.Id)
	}
	id := agency.GetInt64("public_id")
	if id <= 0 {
		return nil, nil
	}
	return &id, nil
}

func taxCodeRelationID(rec *core.Record, field string) string {
	ids := rec.GetStringSlice(field)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func taxCodeSnapshot(resource taxCodeResource) map[string]any {
	return map[string]any{
		"code":              resource.Code,
		"name":              resource.Name,
		"rate_basis_points": resource.RateBasisPoints,
		"agency_id":         resource.AgencyID,
		"applies_to":        resource.AppliesTo,
		"is_recoverable":    resource.IsRecoverable,
		"is_active":         resource.IsActive,
	}
}

func appendTaxCodeAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceID string, payload map[string]any) error {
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
		ResourceType:    taxCodeResourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
