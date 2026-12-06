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
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	depositsPath         = "/deposits"
	bankingMaxLines      = 1000
	bankingMaxDocNoRunes = 40
	bankingMaxDescRunes  = 1000
	bankingMaxCents      = int64(999_999_999_999)
)

// registerDepositRoutes mounts REST v1 deposits on the shared /api/v1 group.
// Wire it from RegisterRoutes with the banking section, not the accounting
// resourceRoute helper:
//
//	registerDepositRoutes(v1, keys, limiter)
func registerDepositRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(depositsPath, resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, false, listDeposits))
	v1.GET(depositsPath+"/{id}", resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, false, showDeposit))
	v1.POST(depositsPath, resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, true, storeDeposit))
	v1.PUT(depositsPath+"/{id}", resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, true, updateDeposit))
	v1.PATCH(depositsPath+"/{id}", resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, true, updateDeposit))
	v1.POST(depositsPath+"/{id}/post", resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, true, postDeposit))
	v1.DELETE(depositsPath+"/{id}", resourceRouteInSection(keys, limits, "deposits", auth.SectionBanking, true, deleteDeposit))
}

const depositSelect = `
	SELECT d.id AS record_id,
	       d.public_id AS id,
	       d.deposit_no,
	       a.public_id AS bank_account_id,
	       d.deposit_date,
	       NULLIF(d.memo, '') AS memo,
	       d.amount_cents,
	       d.status,
	       d.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM deposits AS d
	INNER JOIN accounts AS a ON a.id = d.bank_account AND a.company = d.company
	LEFT JOIN journal_entries AS je ON je.id = d.journal_entry AND je.company = d.company
	WHERE d.company = {:company}
	  AND (d.deleted_at = '' OR d.deleted_at IS NULL)
`

type depositLineResource struct {
	ID                int64   `json:"id"`
	CustomerReceiptID *int64  `json:"customer_receipt_id"`
	AccountID         *int64  `json:"account_id"`
	ContactID         *int64  `json:"contact_id"`
	Description       *string `json:"description"`
	AmountCents       int64   `json:"amount_cents"`
	DepositRecordID   string  `json:"-"`
}

type depositResource struct {
	RecordID       string                `json:"-"`
	ID             int64                 `json:"id"`
	DepositNo      string                `json:"deposit_no"`
	BankAccountID  int64                 `json:"bank_account_id"`
	DepositDate    string                `json:"deposit_date"`
	Memo           *string               `json:"memo"`
	AmountCents    int64                 `json:"amount_cents"`
	Status         string                `json:"status"`
	PostedAt       *string               `json:"posted_at"`
	JournalEntryID *int64                `json:"journal_entry_id"`
	Lines          []depositLineResource `json:"lines"`
}

type depositRow struct {
	RecordID       string  `db:"record_id"`
	ID             int64   `db:"id"`
	DepositNo      string  `db:"deposit_no"`
	BankAccountID  int64   `db:"bank_account_id"`
	DepositDate    string  `db:"deposit_date"`
	Memo           *string `db:"memo"`
	AmountCents    int64   `db:"amount_cents"`
	Status         string  `db:"status"`
	PostedAtRaw    string  `db:"posted_at_raw"`
	JournalEntryID *int64  `db:"journal_entry_id"`
}

func (row depositRow) resource(lines []depositLineResource) (depositResource, error) {
	if lines == nil {
		lines = []depositLineResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return depositResource{}, err
	}
	return depositResource{
		RecordID: row.RecordID, ID: row.ID, DepositNo: row.DepositNo, BankAccountID: row.BankAccountID,
		DepositDate: row.DepositDate, Memo: row.Memo, AmountCents: row.AmountCents,
		Status: apiBankingStatus(row.Status), PostedAt: postedAt, JournalEntryID: row.JournalEntryID,
		Lines: lines,
	}, nil
}

func showDeposit(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var result depositResource
	err = app.RunInTransaction(func(txApp core.App) error {
		var loadErr error
		result, loadErr = depositByID(e.Request.Context(), txApp, tenant.Company.Id, id)
		return loadErr
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func listDeposits(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "d.deposit_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "d.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (d.deposit_no LIKE {:search} OR d.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
	}
	filterSQL := filter.String()
	rows := make([]depositRow, 0)
	var resources []depositResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM deposits AS d WHERE d.company = {:company} AND (d.deleted_at = '' OR d.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []depositResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(depositSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"deposit_date": "d.deposit_date",
			"deposit_no":   "d.deposit_no",
			"amount_cents": "d.amount_cents",
			"id":           "d.public_id",
		}, "d.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadDepositLines(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]depositResource, len(rows))
		for i := range rows {
			resources[i], err = rows[i].resource(lines[rows[i].RecordID])
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if resources == nil {
		resources = []depositResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func storeDeposit(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, err := decodeDepositSave(e, true)
	if err != nil {
		return 0, nil, err
	}
	if err := validateDepositReferences(app, tenant.Company.Id, &input); err != nil {
		return 0, nil, err
	}
	id, err := ledger.NewService(app, policy).V1CreateDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, mapV1BankingError(err)
	}
	result, err := depositByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateDeposit(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := depositRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceDeposits, existing.Id, func() error {
		input, err := decodeDepositSave(e, false)
		if err != nil {
			return err
		}
		if err := validateDepositReferences(app, tenant.Company.Id, &input); err != nil {
			return err
		}
		input.DepositID = id
		if _, err := ledger.NewService(app, policy).V1UpdateDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapV1BankingError(err)
		}
		result, err := depositByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		data = envelope{Data: result}
		return nil
	})
	return http.StatusOK, data, err
}

func postDeposit(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := depositRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceDeposits, existing.Id, func() error {
		if _, err := ledger.NewService(app, policy).V1PostDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapV1BankingError(err)
		}
		result, err := depositByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		data = envelope{Data: result}
		return nil
	})
	return http.StatusOK, data, err
}

func deleteDeposit(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := depositRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	status := http.StatusNoContent
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceDeposits, existing.Id, func() error {
		deleted, err := ledger.NewService(app, policy).V1DeleteDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return mapV1BankingError(err)
		}
		if !deleted.Voided {
			status = http.StatusNoContent
			data = nil
			return nil
		}
		result, err := depositByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		status = http.StatusOK
		data = envelope{Data: result}
		return nil
	})
	return status, data, err
}

func depositRecord(app core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionDeposits,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func depositByID(ctx context.Context, app core.App, companyID string, publicID int64) (depositResource, error) {
	var row depositRow
	err := app.DB().NewQuery(depositSelect + " AND d.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": publicID}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return depositResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return depositResource{}, err
	}
	lines, err := loadDepositLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return depositResource{}, err
	}
	return row.resource(lines[row.RecordID])
}

type depositLineRow struct {
	ID                int64   `db:"id"`
	DepositRecordID   string  `db:"deposit_record_id"`
	CustomerReceiptID *int64  `db:"customer_receipt_id"`
	AccountID         *int64  `db:"account_id"`
	ContactID         *int64  `db:"contact_id"`
	Description       *string `db:"description"`
	AmountCents       int64   `db:"amount_cents"`
}

func loadDepositLines(ctx context.Context, app core.App, companyID string, depositIDs []string) (map[string][]depositLineResource, error) {
	grouped := map[string][]depositLineResource{}
	if len(depositIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(depositIDs))
	for i, id := range depositIDs {
		key := fmt.Sprintf("d%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []depositLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.deposit AS deposit_record_id,
		       cr.public_id AS customer_receipt_id,
		       CASE WHEN l.customer_receipt != '' THEN NULL ELSE a.public_id END AS account_id,
		       c.public_id AS contact_id,
		       NULLIF(l.description, '') AS description,
		       l.amount_cents
		FROM deposit_lines AS l
		LEFT JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts AS c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN customer_receipts AS cr ON cr.id = l.customer_receipt AND cr.company = l.company
		WHERE l.company = {:company}
		  AND l.deposit IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.DepositRecordID] = append(grouped[row.DepositRecordID], depositLineResource{
			ID: row.ID, CustomerReceiptID: row.CustomerReceiptID, AccountID: row.AccountID,
			ContactID: row.ContactID, Description: row.Description, AmountCents: row.AmountCents,
		})
	}
	return grouped, nil
}

type depositLinePayload struct {
	CustomerReceiptID json.RawMessage `json:"customer_receipt_id"`
	AccountID         json.RawMessage `json:"account_id"`
	ContactID         json.RawMessage `json:"contact_id"`
	Description       json.RawMessage `json:"description"`
	AmountCents       json.RawMessage `json:"amount_cents"`
}

type depositSavePayload struct {
	Post          json.RawMessage `json:"post"`
	BankAccountID json.RawMessage `json:"bank_account_id"`
	DepositNo     json.RawMessage `json:"deposit_no"`
	DepositDate   json.RawMessage `json:"deposit_date"`
	Memo          json.RawMessage `json:"memo"`
	Lines         json.RawMessage `json:"lines"`
}

func decodeDepositSave(e *core.RequestEvent, create bool) (ledger.V1DepositSaveInput, error) {
	var body depositSavePayload
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return ledger.V1DepositSaveInput{}, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return ledger.V1DepositSaveInput{}, invalidField("body", "Submit one valid JSON object.")
	}
	fields := map[string][]string{}
	add := func(key, msg string) {
		if _, ok := fields[key]; !ok {
			fields[key] = []string{msg}
		}
	}
	out := ledger.V1DepositSaveInput{Post: true}
	if create && len(body.Post) > 0 {
		switch accountBoolean(body.Post) {
		case 1:
			out.Post = true
		case 0:
			out.Post = false
		default:
			add("post", "The post field must be true or false.")
		}
	}
	if id, ok := parseRequiredJournalID(body.BankAccountID); !ok {
		add("bank_account_id", "The bank account id field is required.")
	} else {
		out.BankAccountID = id
	}
	if no, ok := optionalJournalString(body.DepositNo); !ok {
		add("deposit_no", "The deposit no field must be a string.")
	} else if utf8.RuneCountInString(strings.TrimSpace(no)) > bankingMaxDocNoRunes {
		add("deposit_no", "The deposit no field must not be greater than 40 characters.")
	} else {
		out.DepositNo = strings.TrimSpace(no)
	}
	if raw, ok := optionalJournalString(body.DepositDate); !ok || strings.TrimSpace(raw) == "" {
		add("deposit_date", "The deposit date field is required.")
	} else if parsed, valid := parseJournalDate(raw); !valid {
		add("deposit_date", "The deposit date field must be a valid date.")
	} else {
		out.DepositDate = parsed
	}
	if memo, ok := optionalJournalString(body.Memo); !ok {
		add("memo", "The memo field must be a string.")
	} else if len(memo) > 65535 {
		add("memo", "The memo field is invalid.")
	} else {
		out.Memo = memo
	}
	out.Lines = decodeDepositLines(body.Lines, add)
	if len(fields) > 0 {
		return ledger.V1DepositSaveInput{}, &validationError{fields}
	}
	return out, nil
}

func validateDepositReferences(app core.App, company string, input *ledger.V1DepositSaveInput) error {
	refs := make([]documentReference, 0, len(input.Lines)*3)
	for i, line := range input.Lines {
		prefix := fmt.Sprintf("lines.%d.", i)
		refs = append(refs,
			documentReference{prefix + "customer_receipt_id", ledger.CollectionCustomerReceipts, "deleted_at = ''", line.CustomerReceiptID},
			documentReference{prefix + "account_id", ledger.CollectionAccounts, "deleted_at = ''", line.AccountID},
			documentReference{prefix + "contact_id", ledger.CollectionContacts, "deleted_at = ''", line.ContactID},
		)
	}
	if err := validateDocumentReferences(app, company, nil, refs...); err != nil {
		return err
	}
	for i := range input.Lines {
		if input.Lines[i].CustomerReceiptID != 0 {
			// SaveDeposit validates optional IDs, then stores a receipt line
			// without the manual account or contact.
			input.Lines[i].AccountID = 0
			input.Lines[i].ContactID = 0
		}
	}
	return nil
}

func decodeDepositLines(raw json.RawMessage, add func(string, string)) []ledger.V1DepositLineInput {
	var rawLines []json.RawMessage
	if len(raw) == 0 || string(raw) == "null" {
		add("lines", "The lines field is required.")
		return nil
	}
	if err := json.Unmarshal(raw, &rawLines); err != nil {
		add("lines", "The lines field must be an array.")
		return nil
	}
	if len(rawLines) < 1 {
		add("lines", "The lines field must have at least 1 items.")
		return nil
	}
	if len(rawLines) > bankingMaxLines {
		add("lines", "The lines field must not have more than 1000 items.")
		return nil
	}
	out := make([]ledger.V1DepositLineInput, len(rawLines))
	for i, rawLine := range rawLines {
		prefix := fmt.Sprintf("lines.%d", i)
		var lp depositLinePayload
		if err := decodeRequestFields(rawLine, &lp, false); err != nil {
			add(prefix, "Each line must be a JSON object.")
			continue
		}
		if len(lp.CustomerReceiptID) > 0 && string(lp.CustomerReceiptID) != "null" {
			if id, ok := parseOptionalJournalID(lp.CustomerReceiptID); !ok {
				add(prefix+".customer_receipt_id", "The customer receipt id field must be an integer.")
			} else {
				out[i].CustomerReceiptID = id
			}
		}
		if len(lp.AccountID) > 0 && string(lp.AccountID) != "null" {
			if id, ok := parseOptionalJournalID(lp.AccountID); !ok {
				add(prefix+".account_id", "The account id field must be an integer.")
			} else {
				out[i].AccountID = id
			}
		}
		if len(lp.ContactID) > 0 && string(lp.ContactID) != "null" {
			if id, ok := parseOptionalJournalID(lp.ContactID); !ok {
				add(prefix+".contact_id", "The contact id field must be an integer.")
			} else {
				out[i].ContactID = id
			}
		}
		if desc, ok := optionalJournalString(lp.Description); !ok {
			add(prefix+".description", "The description field must be a string.")
		} else if utf8.RuneCountInString(desc) > bankingMaxDescRunes {
			add(prefix+".description", "The description field must not be greater than 1000 characters.")
		} else {
			out[i].Description = desc
		}
		if len(lp.AmountCents) == 0 || string(lp.AmountCents) == "null" {
			continue
		}
		amount, ok := parseSignedBankCents(lp.AmountCents)
		if !ok {
			add(prefix+".amount_cents", "The amount cents field must be an integer between -999999999999 and 999999999999.")
			continue
		}
		if amount == 0 {
			add(prefix+".amount_cents", "The selected amount cents is invalid.")
			continue
		}
		out[i].AmountCents = amount
		out[i].AmountSet = true
	}
	return out
}

func apiBankingStatus(stored string) string {
	if stored == "voided" {
		return "void"
	}
	return stored
}

func bankingPublicID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents || strconv.FormatInt(id, 10) != raw {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func mapV1BankingError(err error) error {
	var fields *ledger.V1FieldErrors
	if errors.As(err, &fields) {
		return &validationError{fields.Fields}
	}
	var failure *ledger.V1BankingFailure
	if errors.As(err, &failure) {
		status := http.StatusUnprocessableEntity
		if failure.Conflict {
			status = http.StatusConflict
		}
		return &clientError{status, failure.Message}
	}
	switch {
	case errors.Is(err, ledger.ErrDocumentNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return &clientError{http.StatusUnprocessableEntity, "This tax period has already been filed."}
	case errors.Is(err, ledger.ErrJournalConflict):
		if strings.Contains(err.Error(), "reconciled") || strings.Contains(err.Error(), "cleared") {
			return &clientError{http.StatusUnprocessableEntity, "This transaction includes a reconciled bank line. Undo that reconciliation to change or void it, or post a separate adjusting entry."}
		}
		return &clientError{http.StatusConflict, "This transaction conflicts with its current state."}
	case errors.Is(err, ledger.ErrUnbalanced):
		return &clientError{http.StatusUnprocessableEntity, "The journal entry does not balance."}
	case errors.Is(err, ledger.ErrDocumentConflict):
		return &clientError{http.StatusConflict, "This transaction conflicts with its current state."}
	default:
		return err
	}
}

func appendBankingDateFilters(filter *strings.Builder, params dbx.Params, pager pagination, query interface{ Get(string) string }, column string, fields map[string][]string) {
	if rawFrom := strings.TrimSpace(query.Get("from")); rawFrom != "" {
		fromDate, ok := parseJournalDate(rawFrom)
		if !ok {
			fields["from"] = []string{"The from field must be a valid date."}
		} else {
			filter.WriteString(" AND " + column + " >= {:from}")
			params["from"] = fromDate
			pager.query.Set("from", rawFrom)
		}
	}
	if rawTo := strings.TrimSpace(query.Get("to")); rawTo != "" {
		toDate, ok := parseJournalDate(rawTo)
		if !ok {
			fields["to"] = []string{"The to field must be a valid date."}
		} else {
			filter.WriteString(" AND " + column + " <= {:to}")
			params["to"] = toDate
			pager.query.Set("to", rawTo)
		}
	}
}

func appendBankingStatusFilter(filter *strings.Builder, params dbx.Params, pager pagination, query interface{ Get(string) string }, column string) {
	raw := strings.TrimSpace(query.Get("status"))
	if raw == "" {
		return
	}
	stored := raw
	if raw == "void" || raw == "voided" {
		stored = "voided"
	}
	filter.WriteString(" AND " + column + " = {:status}")
	params["status"] = stored
	pager.query.Set("status", raw)
}

func bankingSQLSort(query interface{ Get(string) string }, columns map[string]string, fallback string) string {
	direction := "DESC"
	if strings.EqualFold(strings.TrimSpace(query.Get("direction")), "asc") {
		direction = "ASC"
	}
	column := columns[strings.TrimSpace(query.Get("sort"))]
	if column == "" {
		return fallback + " DESC"
	}
	return column + " " + direction + ", " + fallback + " ASC"
}

func parseSignedBankCents(raw json.RawMessage) (ledger.Cents, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		value = strings.TrimSpace(value)
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < -bankingMaxCents || n > bankingMaxCents {
		return 0, false
	}
	return ledger.Cents(n), true
}
