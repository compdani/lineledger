package apiv1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const bankReconciliationsPath = "/bank-reconciliations"

// registerBankReconciliationRoutes mounts the REST v1 bank reconciliation
// endpoints onto the shared /api/v1 group. Bank reconciliations intentionally
// take no edit locks and never return 423 (matching Laravel's EditLockables and
// docs/api-v1.md).
func registerBankReconciliationRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(bankReconciliationsPath, resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, false, listBankReconciliations))
	v1.GET(bankReconciliationsPath+"/{id}", resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, false, showBankReconciliation))
	v1.POST(bankReconciliationsPath, resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, true, storeBankReconciliation))
	v1.PUT(bankReconciliationsPath+"/{id}", resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, true, updateBankReconciliation))
	v1.PATCH(bankReconciliationsPath+"/{id}", resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, true, updateBankReconciliation))
	v1.POST(bankReconciliationsPath+"/{id}/complete", resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, true, completeBankReconciliation))
	v1.DELETE(bankReconciliationsPath+"/{id}", resourceRouteInSection(keys, limits, "bank-reconciliations", auth.SectionBanking, true, deleteBankReconciliation))
}

const bankReconciliationSelect = `
	SELECT br.public_id AS id,
	       a.public_id AS account_id,
	       br.statement_date,
	       br.beginning_balance_cents,
	       br.ending_balance_cents,
	       br.service_charge_cents,
	       NULLIF(br.service_charge_date, '') AS service_charge_date,
	       sca.public_id AS service_charge_account_id,
	       sce.public_id AS service_charge_entry_id,
	       br.interest_earned_cents,
	       NULLIF(br.interest_earned_date, '') AS interest_earned_date,
	       iea.public_id AS interest_earned_account_id,
	       iee.public_id AS interest_earned_entry_id,
	       br.status,
	       br.marked_line_ids AS marked_line_ids_raw,
	       br.completed_at AS completed_at_raw
	FROM bank_reconciliations AS br
	INNER JOIN accounts AS a ON a.id = br.account AND a.company = br.company
	LEFT JOIN accounts AS sca ON sca.id = br.service_charge_account AND sca.company = br.company
	LEFT JOIN journal_entries AS sce ON sce.id = br.service_charge_entry AND sce.company = br.company
	LEFT JOIN accounts AS iea ON iea.id = br.interest_earned_account AND iea.company = br.company
	LEFT JOIN journal_entries AS iee ON iee.id = br.interest_earned_entry AND iee.company = br.company
	WHERE br.company = {:company}
`

// bankReconciliationResource mirrors App\Http\Resources\Api\V1\BankReconciliationResource.
// The v1 completion endpoint has no staff actor, just like Laravel's API-key
// controller. Staff completions have PocketBase user IDs with no numeric v1 ID.
type bankReconciliationResource struct {
	ID                      int64   `db:"id" json:"id"`
	AccountID               int64   `db:"account_id" json:"account_id"`
	StatementDate           string  `db:"statement_date" json:"statement_date"`
	BeginningBalanceCents   int64   `db:"beginning_balance_cents" json:"beginning_balance_cents"`
	EndingBalanceCents      int64   `db:"ending_balance_cents" json:"ending_balance_cents"`
	ServiceChargeCents      int64   `db:"service_charge_cents" json:"service_charge_cents"`
	ServiceChargeDate       *string `db:"service_charge_date" json:"service_charge_date"`
	ServiceChargeAccountID  *int64  `db:"service_charge_account_id" json:"service_charge_account_id"`
	ServiceChargeEntryID    *int64  `db:"service_charge_entry_id" json:"service_charge_entry_id"`
	InterestEarnedCents     int64   `db:"interest_earned_cents" json:"interest_earned_cents"`
	InterestEarnedDate      *string `db:"interest_earned_date" json:"interest_earned_date"`
	InterestEarnedAccountID *int64  `db:"interest_earned_account_id" json:"interest_earned_account_id"`
	InterestEarnedEntryID   *int64  `db:"interest_earned_entry_id" json:"interest_earned_entry_id"`
	Status                  string  `db:"status" json:"status"`
	MarkedLineIDsRaw        string  `db:"marked_line_ids_raw" json:"-"`
	MarkedLineIDs           []int64 `db:"-" json:"marked_line_ids"`
	CompletedAtRaw          string  `db:"completed_at_raw" json:"-"`
	CompletedAt             *string `db:"-" json:"completed_at"`
	CompletedByUserID       *int64  `db:"-" json:"completed_by_user_id"`
}

func (r *bankReconciliationResource) finalize() error {
	r.MarkedLineIDs = parseStoredMarkedLineIDs(r.MarkedLineIDsRaw)
	completedAt, err := formatJournalTimestamp(r.CompletedAtRaw)
	if err != nil {
		return err
	}
	r.CompletedAt = completedAt
	return nil
}

func parseStoredMarkedLineIDs(raw string) []int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return make([]int64, 0)
	}
	var ids []int64
	if err := json.Unmarshal([]byte(trimmed), &ids); err != nil || ids == nil {
		return make([]int64, 0)
	}
	return ids
}

func projectBankReconciliationResult(res ledger.BankReconciliationResult) (bankReconciliationResource, error) {
	marked := res.MarkedLineIDs
	if marked == nil {
		marked = make([]int64, 0)
	}
	var scDate *string
	if strings.TrimSpace(res.ServiceChargeDate) != "" {
		d := res.ServiceChargeDate
		scDate = &d
	}
	var intDate *string
	if strings.TrimSpace(res.InterestEarnedDate) != "" {
		d := res.InterestEarnedDate
		intDate = &d
	}
	completedAt, err := formatJournalTimestamp(res.CompletedAt)
	if err != nil {
		return bankReconciliationResource{}, err
	}
	return bankReconciliationResource{
		ID:                      res.ID,
		AccountID:               res.AccountID,
		StatementDate:           res.StatementDate,
		BeginningBalanceCents:   int64(res.BeginningBalanceCents),
		EndingBalanceCents:      int64(res.EndingBalanceCents),
		ServiceChargeCents:      int64(res.ServiceChargeCents),
		ServiceChargeDate:       scDate,
		ServiceChargeAccountID:  res.ServiceChargeAccountID,
		ServiceChargeEntryID:    res.ServiceChargeEntryID,
		InterestEarnedCents:     int64(res.InterestEarnedCents),
		InterestEarnedDate:      intDate,
		InterestEarnedAccountID: res.InterestEarnedAccountID,
		InterestEarnedEntryID:   res.InterestEarnedEntryID,
		Status:                  res.Status,
		MarkedLineIDs:           marked,
		CompletedAt:             completedAt,
		CompletedByUserID:       nil,
	}, nil
}

func bankReconciliationByID(ctx context.Context, app core.App, companyID string, publicID int64) (bankReconciliationResource, error) {
	var rec bankReconciliationResource
	err := app.DB().NewQuery(bankReconciliationSelect + " AND br.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": publicID}).
		WithContext(ctx).
		One(&rec)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, access.ErrCrossTenantRecord
	}
	if err != nil {
		return rec, err
	}
	if err := rec.finalize(); err != nil {
		return rec, err
	}
	return rec, nil
}

func showBankReconciliation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankReconciliationID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var result bankReconciliationResource
	err = app.RunInTransaction(func(txApp core.App) error {
		var loadErr error
		result, loadErr = bankReconciliationByID(e.Request.Context(), txApp, tenant.Company.Id, id)
		return loadErr
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func listBankReconciliations(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {

	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := make(map[string][]string)

	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}

	if rawStatus := strings.TrimSpace(query.Get("status")); rawStatus != "" {
		filter.WriteString(" AND br.status = {:status}")
		params["status"] = rawStatus
		pager.query.Set("status", rawStatus)
	}
	if rawFrom := strings.TrimSpace(query.Get("from")); rawFrom != "" {
		fromDate, ok := parseJournalDate(rawFrom)
		if !ok {
			fields["from"] = []string{"The from field must be a valid date."}
		} else {
			filter.WriteString(" AND br.statement_date >= {:from}")
			params["from"] = fromDate
			pager.query.Set("from", rawFrom)
		}
	}
	if rawTo := strings.TrimSpace(query.Get("to")); rawTo != "" {
		toDate, ok := parseJournalDate(rawTo)
		if !ok {
			fields["to"] = []string{"The to field must be a valid date."}
		} else {
			filter.WriteString(" AND br.statement_date <= {:to}")
			params["to"] = toDate
			pager.query.Set("to", rawTo)
		}
	}
	if rawAccountID := strings.TrimSpace(query.Get("account_id")); rawAccountID != "" {
		accID, err := strconv.ParseInt(rawAccountID, 10, 64)
		if err != nil {
			accID = 0
		}
		filter.WriteString(" AND a.public_id = {:account_id}")
		params["account_id"] = accID
		pager.query.Set("account_id", rawAccountID)
	}
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}

	filterSQL := filter.String()
	items := make([]bankReconciliationResource, 0)

	err := app.RunInTransaction(func(txApp core.App) error {
		countSQL := `
			SELECT COUNT(*)
			FROM bank_reconciliations AS br
			INNER JOIN accounts AS a ON a.id = br.account AND a.company = br.company
			WHERE br.company = {:company}` + filterSQL
		if err := txApp.DB().NewQuery(countSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			return nil
		}

		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		orderSQL := bankReconciliationSQLSort(query)

		if err := txApp.DB().NewQuery(bankReconciliationSelect + filterSQL +
			" ORDER BY " + orderSQL + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).WithContext(e.Request.Context()).All(&items); err != nil {
			return err
		}
		for i := range items {
			if err := items[i].finalize(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}

	return http.StatusOK, pager.response(items, len(items)), nil
}

// bankReconciliationSQLSort mirrors BankReconciliationController::index:
// sortable by statement_date, completed_at, id; default sort statement_date desc.
func bankReconciliationSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "statement_date":
		field = "br.statement_date"
	case "completed_at":
		field = "br.completed_at"
	case "id":
		field = "br.public_id"
	}
	if field == "" {
		return "br.statement_date DESC, br.public_id DESC"
	}
	direction := " DESC"
	if values, ok := query["direction"]; ok && len(values) > 0 &&
		strings.EqualFold(strings.TrimSpace(values[0]), "asc") {
		direction = " ASC"
	}
	if field == "br.public_id" {
		return field + direction
	}
	return field + direction + ", br.public_id" + direction
}

// ---------------------------------------------------------------------------
// Write endpoints (store, update, complete, destroy)
// ---------------------------------------------------------------------------

type bankReconciliationAdjustmentPayload struct {
	Cents     json.RawMessage `json:"cents"`
	Date      json.RawMessage `json:"date"`
	AccountID json.RawMessage `json:"account_id"`
}

type bankReconciliationBeginPayload struct {
	AccountID          json.RawMessage `json:"account_id"`
	StatementDate      json.RawMessage `json:"statement_date"`
	EndingBalanceCents json.RawMessage `json:"ending_balance_cents"`
	ServiceCharge      json.RawMessage `json:"service_charge"`
	InterestEarned     json.RawMessage `json:"interest_earned"`
}

type bankReconciliationUpdatePayload struct {
	MarkedLineIDs json.RawMessage `json:"marked_line_ids"`
}

func storeBankReconciliation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, err := decodeBankReconciliationBeginPayload(e)
	if err != nil {
		return 0, nil, err
	}

	res, err := ledger.NewService(app, policy).BeginBankReconciliation(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, mapBankReconciliationError(err, "store")
	}
	resource, err := projectBankReconciliationResult(res)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: resource}, nil
}

func updateBankReconciliation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankReconciliationID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Verify tenant-scoped record existence before validating the payload,
	// matching Laravel's route-model binding (404 before FormRequest).
	if _, err := bankReconciliationByID(e.Request.Context(), app, tenant.Company.Id, id); err != nil {
		return 0, nil, err
	}

	markedIDs, err := decodeBankReconciliationUpdatePayload(e)
	if err != nil {
		return 0, nil, err
	}

	res, err := ledger.NewService(app, policy).ReplaceBankReconciliationMarkedLines(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, markedIDs)
	if err != nil {
		return 0, nil, mapBankReconciliationError(err, "update")
	}
	resource, err := projectBankReconciliationResult(res)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: resource}, nil
}

func completeBankReconciliation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankReconciliationID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}

	res, err := ledger.NewService(app, policy).CompleteBankReconciliation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, mapBankReconciliationError(err, "complete")
	}
	resource, err := projectBankReconciliationResult(res)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: resource}, nil
}

func deleteBankReconciliation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankReconciliationID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}

	if _, err := ledger.NewService(app, policy).CancelOrUndoBankReconciliation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
		return 0, nil, mapBankReconciliationError(err, "delete")
	}
	return http.StatusNoContent, nil, nil
}

// ---------------------------------------------------------------------------
// Payload decoding and error mapping
// ---------------------------------------------------------------------------

func decodeBankReconciliationBeginPayload(e *core.RequestEvent) (ledger.BankReconciliationBeginInput, error) {
	var body bankReconciliationBeginPayload
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return ledger.BankReconciliationBeginInput{}, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return ledger.BankReconciliationBeginInput{}, invalidField("body", "Submit one valid JSON object.")
	}

	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}

	var out ledger.BankReconciliationBeginInput

	if accID, ok := parseRequiredJournalID(body.AccountID); !ok {
		addErr("account_id", "The selected account id is invalid.")
	} else {
		out.AccountID = accID
	}

	if rawDate, ok := optionalJournalString(body.StatementDate); !ok || strings.TrimSpace(rawDate) == "" {
		addErr("statement_date", "The statement date field is required.")
	} else if parsed, valid := parseJournalDate(rawDate); !valid {
		addErr("statement_date", "The statement date field must be a valid date.")
	} else {
		out.StatementDate = parsed
	}

	if ending, ok := parseSignedReconciliationCents(body.EndingBalanceCents); !ok {
		addErr("ending_balance_cents", "The ending balance cents field must be an integer between -999999999999 and 999999999999.")
	} else {
		out.EndingBalanceCents = ending
	}

	out.ServiceCharge = decodeOptionalReconciliationAdjustment("service_charge", body.ServiceCharge, out.StatementDate, addErr)
	out.InterestEarned = decodeOptionalReconciliationAdjustment("interest_earned", body.InterestEarned, out.StatementDate, addErr)

	if len(fields) > 0 {
		return ledger.BankReconciliationBeginInput{}, &validationError{fields}
	}
	return out, nil
}

func decodeOptionalReconciliationAdjustment(
	prefix string,
	raw json.RawMessage,
	defaultDate string,
	addErr func(key, msg string),
) *ledger.BankReconciliationAdjustmentInput {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var payload bankReconciliationAdjustmentPayload
	if err := decodeRequestFields(raw, &payload, false); err != nil {
		addErr(prefix, fmt.Sprintf("The %s field must be an object.", strings.ReplaceAll(prefix, "_", " ")))
		return nil
	}

	var out ledger.BankReconciliationAdjustmentInput
	if cents, ok := parsePositiveReconciliationCents(payload.Cents); !ok {
		addErr(prefix+".cents", "The cents field must be an integer between 1 and 999999999999.")
	} else {
		out.Cents = cents
	}

	if rawDate, ok := optionalJournalString(payload.Date); !ok {
		addErr(prefix+".date", "The date field must be a valid date.")
	} else if strings.TrimSpace(rawDate) != "" {
		if parsed, valid := parseJournalDate(rawDate); !valid {
			addErr(prefix+".date", "The date field must be a valid date.")
		} else {
			out.Date = parsed
		}
	} else {
		out.Date = defaultDate
	}

	if accID, ok := parseRequiredJournalID(payload.AccountID); !ok {
		addErr(prefix+".account_id", "The selected account id is invalid.")
	} else {
		out.AccountID = accID
	}

	return &out
}

func decodeBankReconciliationUpdatePayload(e *core.RequestEvent) ([]int64, error) {
	var body bankReconciliationUpdatePayload
	if err := decodeBody(e, &body, false); err != nil {
		return nil, invalidField("body", "Submit one valid JSON object.")
	}

	trimmed := strings.TrimSpace(string(body.MarkedLineIDs))
	if trimmed == "" {
		return nil, invalidField("marked_line_ids", "The marked line ids field must be present.")
	}
	if trimmed == "null" {
		return nil, invalidField("marked_line_ids", "The marked line ids field must be an array.")
	}

	var rawItems []json.RawMessage
	if err := json.Unmarshal(body.MarkedLineIDs, &rawItems); err != nil {
		return nil, invalidField("marked_line_ids", "The marked line ids field must be an array.")
	}
	if len(rawItems) > ledger.BankReconciliationMaxMarkedLines {
		return nil, invalidField("marked_line_ids", fmt.Sprintf("The marked line ids field must not have more than %d items.", ledger.BankReconciliationMaxMarkedLines))
	}

	fields := make(map[string][]string)
	ids := make([]int64, len(rawItems))
	for i, item := range rawItems {
		id, ok := parseRequiredJournalID(item)
		if !ok {
			fields[fmt.Sprintf("marked_line_ids.%d", i)] = []string{"The selected line id must be a valid integer."}
			continue
		}
		ids[i] = id
	}
	if len(fields) > 0 {
		return nil, &validationError{fields}
	}
	return ids, nil
}

func parseSignedReconciliationCents(raw json.RawMessage) (ledger.Cents, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		trimmed = strings.TrimSpace(s)
		if trimmed == "" {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || n < -ledger.BankReconciliationMaxCents || n > ledger.BankReconciliationMaxCents {
		return 0, false
	}
	return ledger.Cents(n), true
}

func parsePositiveReconciliationCents(raw json.RawMessage) (ledger.Cents, bool) {
	c, ok := parseSignedReconciliationCents(raw)
	if !ok || c < 1 {
		return 0, false
	}
	return c, true
}

func bankReconciliationID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents || strconv.FormatInt(id, 10) != raw {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func mapBankReconciliationError(err error, op string) error {
	var fieldErrs *ledger.V1FieldErrors
	if errors.As(err, &fieldErrs) {
		return &validationError{fieldErrs.Fields}
	}
	switch {
	case errors.Is(err, ledger.ErrBankReconciliationNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrBankReconciliationAlreadyInProgress):
		return &clientError{http.StatusUnprocessableEntity, "This account already has an in-progress reconciliation."}
	case errors.Is(err, ledger.ErrBankReconciliationOutOfBalance):
		// Never disclose internal cent variance (ErrorEnvelopeTest parity).
		return &clientError{http.StatusUnprocessableEntity, "The reconciliation is out of balance; adjust marked items until the difference is zero."}
	case errors.Is(err, ledger.ErrBankReconciliationNotLatest):
		return &clientError{http.StatusConflict, "Only the most recent reconciliation for this account can be undone."}
	case errors.Is(err, ledger.ErrBankReconciliationConflict):
		switch op {
		case "update":
			return &clientError{http.StatusConflict, "Only an in-progress reconciliation can be updated."}
		case "complete":
			return &clientError{http.StatusConflict, "Only an in-progress reconciliation can be completed."}
		default:
			return &clientError{http.StatusConflict, "This reconciliation conflicts with its current state."}
		}
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return &clientError{http.StatusUnprocessableEntity, "No exchange rate is on file for this currency and date."}
	case errors.Is(err, ledger.ErrInvalidBankReconciliation), errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrAmountRange):
		return &clientError{http.StatusUnprocessableEntity, "This document could not be posted."}
	default:
		return err
	}
}
