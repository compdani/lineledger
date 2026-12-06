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
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	journalEntriesPath     = "/journal-entries"
	journalMaxLineCents    = int64(999_999_999_999)
	journalMaxLinesPerReq  = 1000
	journalMaxLineMemoLen  = 1000
	journalMaxEntryNoLen   = 40
	journalMaxMemoBytes    = 65535
	journalMaxIdemKeyRunes = 128
)

// registerJournalEntryRoutes mounts the REST v1 manual journal entry endpoints
// onto the shared /api/v1 group with API key authentication, rate limiting,
// resource-level scopes, and transaction-bound write reauthorization.
func registerJournalEntryRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(journalEntriesPath, resourceRoute(keys, limits, "journal-entries", false, listJournalEntries))
	v1.GET(journalEntriesPath+"/{id}", resourceRoute(keys, limits, "journal-entries", false, showJournalEntry))
	v1.POST(journalEntriesPath, resourceRoute(keys, limits, "journal-entries", true, storeJournalEntry))
	v1.PUT(journalEntriesPath+"/{id}", resourceRoute(keys, limits, "journal-entries", true, updateJournalEntry))
	v1.PATCH(journalEntriesPath+"/{id}", resourceRoute(keys, limits, "journal-entries", true, updateJournalEntry))
	v1.POST(journalEntriesPath+"/{id}/post", resourceRoute(keys, limits, "journal-entries", true, postJournalEntry))
	v1.DELETE(journalEntriesPath+"/{id}", resourceRoute(keys, limits, "journal-entries", true, deleteJournalEntry))
}

const journalEntrySelect = `
	SELECT je.id AS record_id,
	       je.public_id AS id,
	       je.entry_no,
	       je.entry_date,
	       NULLIF(je.memo, '') AS memo,
	       je.is_posted,
	       je.posted_at,
	       je.voided_at,
	       rev_by.public_id AS reversed_by_entry_id,
	       revs.public_id AS reverses_entry_id
	FROM journal_entries AS je
	LEFT JOIN journal_entries AS rev_by ON rev_by.id = je.reversed_by_entry AND rev_by.company = je.company
	LEFT JOIN journal_entries AS revs ON revs.id = je.reverses_entry AND revs.company = je.company
	WHERE je.company = {:company}
`

// journalLineResource mirrors App\Http\Resources\Api\V1\JournalEntryResource lines.
// tax_code_id is an optional reporting tag backed by journal_lines.tax_code.
type journalLineResource struct {
	ID                 int64   `db:"id" json:"id"`
	JournalEntryID     string  `db:"journal_entry_id" json:"-"`
	AccountID          int64   `db:"account_id" json:"account_id"`
	ContactID          *int64  `db:"contact_id" json:"contact_id"`
	TaxCodeID          *int64  `db:"tax_code_id" json:"tax_code_id"`
	DebitCents         int64   `db:"debit_cents" json:"debit_cents"`
	CreditCents        int64   `db:"credit_cents" json:"credit_cents"`
	Memo               *string `db:"memo" json:"memo"`
	CurrencyCode       *string `db:"currency_code" json:"currency_code"`
	FXRate             *string `db:"fx_rate" json:"fx_rate"`
	ForeignDebitCents  int64   `db:"foreign_debit_cents" json:"foreign_debit_cents"`
	ForeignCreditCents int64   `db:"foreign_credit_cents" json:"foreign_credit_cents"`
}

// journalEntryResource mirrors App\Http\Resources\Api\V1\JournalEntryResource.
type journalEntryResource struct {
	RecordID          string                `db:"record_id" json:"-"`
	ID                int64                 `db:"id" json:"id"`
	EntryNo           string                `db:"entry_no" json:"entry_no"`
	EntryDate         string                `db:"entry_date" json:"entry_date"`
	Memo              *string               `db:"memo" json:"memo"`
	IsPosted          bool                  `db:"is_posted" json:"is_posted"`
	Status            string                `db:"-" json:"status"`
	TotalDebitsCents  int64                 `db:"-" json:"total_debits_cents"`
	TotalCreditsCents int64                 `db:"-" json:"total_credits_cents"`
	PostedRaw         string                `db:"posted_at" json:"-"`
	PostedAt          *string               `db:"-" json:"posted_at"`
	VoidedRaw         string                `db:"voided_at" json:"-"`
	VoidedAt          *string               `db:"-" json:"voided_at"`
	ReversedByEntryID *int64                `db:"reversed_by_entry_id" json:"reversed_by_entry_id"`
	ReversesEntryID   *int64                `db:"reverses_entry_id" json:"reverses_entry_id"`
	Lines             []journalLineResource `db:"-" json:"lines"`
}

func (j *journalEntryResource) finalize(lines []journalLineResource) error {
	if lines == nil {
		lines = make([]journalLineResource, 0)
	}
	var totalDebits, totalCredits int64
	for i := range lines {
		totalDebits += lines[i].DebitCents
		totalCredits += lines[i].CreditCents
		if lines[i].FXRate != nil {
			if normalized, ok := ledger.NormalizeFXRate(*lines[i].FXRate); ok {
				lines[i].FXRate = &normalized
			}
		}
	}
	j.Lines = lines
	j.TotalDebitsCents = totalDebits
	j.TotalCreditsCents = totalCredits

	postedAt, err := formatJournalTimestamp(j.PostedRaw)
	if err != nil {
		return err
	}
	voidedAt, err := formatJournalTimestamp(j.VoidedRaw)
	if err != nil {
		return err
	}
	j.PostedAt = postedAt
	j.VoidedAt = voidedAt

	switch {
	case j.VoidedAt != nil:
		j.Status = "void"
	case j.IsPosted:
		j.Status = "posted"
	default:
		j.Status = "draft"
	}
	return nil
}

func formatJournalTimestamp(raw string) (*string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	dt, err := types.ParseDateTime(raw)
	if err != nil {
		return nil, err
	}
	if dt.IsZero() {
		return nil, nil
	}
	formatted := dt.Time().Format("2006-01-02T15:04:05-07:00")
	return &formatted, nil
}

func journalEntryByID(ctx context.Context, app core.App, companyID string, publicID int64) (journalEntryResource, error) {
	var entry journalEntryResource
	err := app.DB().NewQuery(journalEntrySelect + " AND je.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": publicID}).
		WithContext(ctx).
		One(&entry)
	if errors.Is(err, sql.ErrNoRows) {
		return entry, access.ErrCrossTenantRecord
	}
	if err != nil {
		return entry, err
	}
	linesByEntry, err := loadJournalLinesByEntries(ctx, app, companyID, []string{entry.RecordID})
	if err != nil {
		return entry, err
	}
	if err := entry.finalize(linesByEntry[entry.RecordID]); err != nil {
		return entry, err
	}
	return entry, nil
}

func loadJournalLinesByEntries(ctx context.Context, app core.App, companyID string, entryRecordIDs []string) (map[string][]journalLineResource, error) {
	grouped := make(map[string][]journalLineResource, len(entryRecordIDs))
	if len(entryRecordIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	placeholders := make([]string, len(entryRecordIDs))
	for i, id := range entryRecordIDs {
		key := fmt.Sprintf("e%d", i)
		placeholders[i] = "{:" + key + "}"
		params[key] = id
	}
	query := `
		SELECT l.public_id AS id,
		       l.journal_entry AS journal_entry_id,
		       a.public_id AS account_id,
		       c.public_id AS contact_id,
		       tc.public_id AS tax_code_id,
		       l.debit_cents,
		       l.credit_cents,
		       NULLIF(l.memo, '') AS memo,
		       NULLIF(l.currency_code, '') AS currency_code,
		       NULLIF(l.fx_rate, '') AS fx_rate,
		       l.foreign_debit_cents,
		       l.foreign_credit_cents
		FROM journal_lines AS l
		JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts AS c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN tax_codes AS tc ON tc.id = l.tax_code AND tc.company = l.company
		WHERE l.company = {:company}
		  AND l.journal_entry IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC, l.id ASC
	`
	var lines []journalLineResource
	if err := app.DB().NewQuery(query).Bind(params).WithContext(ctx).All(&lines); err != nil {
		return nil, err
	}
	for _, line := range lines {
		grouped[line.JournalEntryID] = append(grouped[line.JournalEntryID], line)
	}
	return grouped, nil
}

func showJournalEntry(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := journalEntryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var result journalEntryResource
	err = app.RunInTransaction(func(txApp core.App) error {
		var loadErr error
		result, loadErr = journalEntryByID(e.Request.Context(), txApp, tenant.Company.Id, id)
		return loadErr
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func listJournalEntries(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := make(map[string][]string)

	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}

	if rawFrom := strings.TrimSpace(query.Get("from")); rawFrom != "" {
		fromDate, ok := parseJournalDate(rawFrom)
		if !ok {
			fields["from"] = []string{"The from field must be a valid date."}
		} else {
			filter.WriteString(" AND je.entry_date >= {:from}")
			params["from"] = fromDate
			pager.query.Set("from", rawFrom)
		}
	}
	if rawTo := strings.TrimSpace(query.Get("to")); rawTo != "" {
		toDate, ok := parseJournalDate(rawTo)
		if !ok {
			fields["to"] = []string{"The to field must be a valid date."}
		} else {
			filter.WriteString(" AND je.entry_date <= {:to}")
			params["to"] = toDate
			pager.query.Set("to", rawTo)
		}
	}
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}

	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (je.entry_no LIKE {:search} OR je.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
	}

	filterSQL := filter.String()
	items := make([]journalEntryResource, 0)

	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM journal_entries AS je WHERE je.company = {:company}" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			return nil
		}

		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		orderSQL := journalSQLSort(query)

		if err := txApp.DB().NewQuery(journalEntrySelect + filterSQL +
			" ORDER BY " + orderSQL + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).WithContext(e.Request.Context()).All(&items); err != nil {
			return err
		}

		recordIDs := make([]string, len(items))
		for i := range items {
			recordIDs[i] = items[i].RecordID
		}
		linesByEntry, err := loadJournalLinesByEntries(e.Request.Context(), txApp, tenant.Company.Id, recordIDs)
		if err != nil {
			return err
		}
		for i := range items {
			if err := items[i].finalize(linesByEntry[items[i].RecordID]); err != nil {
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

// journalSQLSort mirrors JournalEntryController::index AppliesApiListFilters:
// sortable by entry_date, entry_no, id; default sort entry_date desc.
func journalSQLSort(query map[string][]string) string {
	raw := ""
	if values, ok := query["sort"]; ok && len(values) > 0 {
		raw = strings.TrimSpace(values[0])
	}
	field := ""
	switch raw {
	case "entry_date":
		field = "je.entry_date"
	case "entry_no":
		field = "je.entry_no"
	case "id":
		field = "je.public_id"
	}
	if field == "" {
		return "je.entry_date DESC, je.public_id DESC"
	}
	direction := " DESC"
	if values, ok := query["direction"]; ok && len(values) > 0 &&
		strings.EqualFold(strings.TrimSpace(values[0]), "asc") {
		direction = " ASC"
	}
	if field == "je.public_id" {
		return field + direction
	}
	return field + direction + ", je.public_id" + direction
}

// ---------------------------------------------------------------------------
// Write endpoints (store, update, post, delete/void)
// ---------------------------------------------------------------------------

type journalLinePayload struct {
	AccountID          json.RawMessage `json:"account_id"`
	DebitCents         json.RawMessage `json:"debit_cents"`
	CreditCents        json.RawMessage `json:"credit_cents"`
	Memo               json.RawMessage `json:"memo"`
	ContactID          json.RawMessage `json:"contact_id"`
	TaxCodeID          json.RawMessage `json:"tax_code_id"`
	CurrencyCode       json.RawMessage `json:"currency_code"`
	FXRate             json.RawMessage `json:"fx_rate"`
	ForeignDebitCents  json.RawMessage `json:"foreign_debit_cents"`
	ForeignCreditCents json.RawMessage `json:"foreign_credit_cents"`
}

type journalSavePayload struct {
	Post      json.RawMessage `json:"post"`
	EntryNo   json.RawMessage `json:"entry_no"`
	EntryDate json.RawMessage `json:"entry_date"`
	Memo      json.RawMessage `json:"memo"`
	Lines     json.RawMessage `json:"lines"`
}

func storeJournalEntry(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	idemKey, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return 0, nil, err
	}
	input, err := decodeJournalSavePayload(e, true)
	if err != nil {
		return 0, nil, err
	}
	input.IdempotencyKey = idemKey

	res, err := ledger.NewService(app, policy).V1CreateJournalEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, mapV1JournalError(err, "store")
	}

	resource, err := journalEntryByID(e.Request.Context(), app, tenant.Company.Id, res.EntryID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: resource}, nil
}

func updateJournalEntry(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := journalEntryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := journalEntryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceJournalEntries, rec.Id, func() error {
		idemKey, keyErr := optionalIdempotencyKey(e.Request)
		if keyErr != nil {
			return keyErr
		}
		input, parseErr := decodeJournalSavePayload(e, false)
		if parseErr != nil {
			return parseErr
		}
		input.EntryID = id
		input.IdempotencyKey = idemKey

		res, updateErr := ledger.NewService(app, policy).V1UpdateJournalEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if updateErr != nil {
			return mapV1JournalError(updateErr, "update")
		}
		resource, loadErr := journalEntryByID(e.Request.Context(), app, tenant.Company.Id, res.EntryID)
		if loadErr != nil {
			return loadErr
		}
		data = envelope{Data: resource}
		return nil
	})
	return http.StatusOK, data, err
}

func postJournalEntry(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := journalEntryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rec, err := journalEntryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}

	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceJournalEntries, rec.Id, func() error {
		idemKey, keyErr := optionalIdempotencyKey(e.Request)
		if keyErr != nil {
			return keyErr
		}
		res, postErr := ledger.NewService(app, policy).V1PostJournalEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.V1JournalActionInput{
			EntryID:        id,
			IdempotencyKey: idemKey,
		})
		if postErr != nil {
			return mapV1JournalError(postErr, "post")
		}
		resource, loadErr := journalEntryByID(e.Request.Context(), app, tenant.Company.Id, res.EntryID)
		if loadErr != nil {
			return loadErr
		}
		data = envelope{Data: resource}
		return nil
	})
	return http.StatusOK, data, err
}

func deleteJournalEntry(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := journalEntryID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	idemKey, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return 0, nil, err
	}

	rec, err := journalEntryRecord(app, tenant.Company.Id, id)
	if err != nil {
		// If a draft was already deleted under this Idempotency-Key, allow the
		// ledger idempotency store to replay 204 (or report 409/404 otherwise).
		if errors.Is(err, access.ErrCrossTenantRecord) && idemKey != "" {
			res, delErr := ledger.NewService(app, policy).V1DeleteOrVoidJournalEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.V1JournalActionInput{
				EntryID:        id,
				IdempotencyKey: idemKey,
			})
			if delErr != nil {
				return 0, nil, mapV1JournalError(delErr, "delete")
			}
			if !res.Voided {
				return http.StatusNoContent, nil, nil
			}
		}
		return 0, nil, err
	}

	var status int
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceJournalEntries, rec.Id, func() error {
		res, delErr := ledger.NewService(app, policy).V1DeleteOrVoidJournalEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.V1JournalActionInput{
			EntryID:        id,
			IdempotencyKey: idemKey,
		})
		if delErr != nil {
			return mapV1JournalError(delErr, "delete")
		}
		if res.Voided {
			resource, loadErr := journalEntryByID(e.Request.Context(), app, tenant.Company.Id, res.EntryID)
			if loadErr != nil {
				return loadErr
			}
			status = http.StatusOK
			data = envelope{Data: resource}
			return nil
		}
		status = http.StatusNoContent
		data = nil
		return nil
	})
	return status, data, err
}

// ---------------------------------------------------------------------------
// Decoding, validation, and error translation
// ---------------------------------------------------------------------------

func decodeJournalSavePayload(e *core.RequestEvent, isCreate bool) (ledger.V1JournalSaveInput, error) {
	var body journalSavePayload
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return ledger.V1JournalSaveInput{}, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return ledger.V1JournalSaveInput{}, invalidField("body", "Submit one valid JSON object.")
	}

	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}

	out := ledger.V1JournalSaveInput{Post: true}

	if isCreate && len(body.Post) > 0 {
		switch accountBoolean(body.Post) {
		case 1:
			out.Post = true
		case 0:
			out.Post = false
		default:
			addErr("post", "The post field must be true or false.")
		}
	}

	if entryNo, ok := optionalJournalString(body.EntryNo); !ok {
		addErr("entry_no", "The entry no field must be a string.")
	} else {
		trimmed := strings.TrimSpace(entryNo)
		if utf8.RuneCountInString(trimmed) > journalMaxEntryNoLen || strings.ContainsAny(trimmed, "\r\n\x00") {
			addErr("entry_no", "The entry no field must not be greater than 40 characters.")
		}
		out.EntryNo = trimmed
	}

	if rawDate, ok := optionalJournalString(body.EntryDate); !ok || strings.TrimSpace(rawDate) == "" {
		addErr("entry_date", "The entry date field is required.")
	} else if parsed, valid := parseJournalDate(rawDate); !valid {
		addErr("entry_date", "The entry date field must be a valid date.")
	} else {
		out.EntryDate = parsed
	}

	if memo, ok := optionalJournalString(body.Memo); !ok {
		addErr("memo", "The memo field must be a string.")
	} else if len(memo) > journalMaxMemoBytes || strings.ContainsRune(memo, 0) {
		addErr("memo", "The memo field is invalid.")
	} else {
		out.Memo = memo
	}

	var rawLines []json.RawMessage
	if len(body.Lines) == 0 || string(body.Lines) == "null" {
		addErr("lines", "The lines field is required.")
	} else if err := json.Unmarshal(body.Lines, &rawLines); err != nil {
		addErr("lines", "The lines field must be an array.")
	} else if len(rawLines) < 2 {
		addErr("lines", "The lines field must have at least 2 items.")
	} else if len(rawLines) > journalMaxLinesPerReq {
		addErr("lines", fmt.Sprintf("The lines field must not have more than %d items.", journalMaxLinesPerReq))
	} else {
		out.Lines = make([]ledger.V1JournalLineInput, len(rawLines))
		for i, rawLine := range rawLines {
			prefix := fmt.Sprintf("lines.%d.", i)
			var lp journalLinePayload
			if err := decodeRequestFields(rawLine, &lp, false); err != nil {
				addErr(fmt.Sprintf("lines.%d", i), "Each line must be a JSON object.")
				continue
			}

			var li ledger.V1JournalLineInput

			if id, valid := parseRequiredJournalID(lp.AccountID); !valid {
				addErr(prefix+"account_id", "The account id field must be a valid integer.")
			} else {
				li.AccountID = id
			}

			if debit, valid := parseRequiredJournalCents(lp.DebitCents); !valid {
				addErr(prefix+"debit_cents", "The debit cents field must be an integer between 0 and 999999999999.")
			} else {
				li.DebitCents = debit
			}

			if credit, valid := parseRequiredJournalCents(lp.CreditCents); !valid {
				addErr(prefix+"credit_cents", "The credit cents field must be an integer between 0 and 999999999999.")
			} else {
				li.CreditCents = credit
			}

			if lineMemo, ok := optionalJournalString(lp.Memo); !ok {
				addErr(prefix+"memo", "The memo field must be a string.")
			} else if utf8.RuneCountInString(lineMemo) > journalMaxLineMemoLen || strings.ContainsRune(lineMemo, 0) {
				addErr(prefix+"memo", "The memo field must not be greater than 1000 characters.")
			} else {
				li.Memo = lineMemo
			}

			if contactID, valid := parseOptionalJournalID(lp.ContactID); !valid {
				addErr(prefix+"contact_id", "The selected contact id is invalid.")
			} else {
				li.ContactID = contactID
			}

			if taxCodeID, valid := parseOptionalJournalID(lp.TaxCodeID); !valid {
				addErr(prefix+"tax_code_id", "The selected tax code id is invalid.")
			} else {
				li.TaxCodeID = taxCodeID
			}

			if currencyCode, ok := optionalJournalString(lp.CurrencyCode); !ok {
				addErr(prefix+"currency_code", "The currency code field must be a string.")
			} else {
				trimmed := strings.TrimSpace(currencyCode)
				if trimmed != "" && utf8.RuneCountInString(trimmed) != 3 {
					addErr(prefix+"currency_code", "The currency code field must be 3 characters.")
				} else {
					li.CurrencyCode = strings.ToUpper(trimmed)
				}
			}

			if fxRate, valid := parseOptionalFXRate(lp.FXRate); !valid {
				addErr(prefix+"fx_rate", "Enter an exchange rate above zero, with at most 8 decimal places.")
			} else {
				li.FXRate = fxRate
			}

			if fDebit, valid := parseOptionalJournalCents(lp.ForeignDebitCents); !valid {
				addErr(prefix+"foreign_debit_cents", "The foreign debit cents field must be an integer between 0 and 999999999999.")
			} else {
				li.ForeignDebitCents = fDebit
			}

			if fCredit, valid := parseOptionalJournalCents(lp.ForeignCreditCents); !valid {
				addErr(prefix+"foreign_credit_cents", "The foreign credit cents field must be an integer between 0 and 999999999999.")
			} else {
				li.ForeignCreditCents = fCredit
			}

			out.Lines[i] = li
		}
	}

	if len(fields) > 0 {
		return ledger.V1JournalSaveInput{}, &validationError{fields}
	}
	return out, nil
}

func mapV1JournalError(err error, op string) error {
	var fieldErrs *ledger.V1FieldErrors
	if errors.As(err, &fieldErrs) {
		return &validationError{fieldErrs.Fields}
	}
	var linkedErr *ledger.V1SourceLinkedError
	if errors.As(err, &linkedErr) {
		if op == "delete" && linkedErr.Draft {
			return &clientError{http.StatusUnprocessableEntity, linkedErr.Error()}
		}
		return &clientError{http.StatusConflict, linkedErr.Error()}
	}
	switch {
	case errors.Is(err, ledger.ErrJournalNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrV1EntryNoTaken):
		return invalidField("entry_no", "The entry no has already been taken.")
	case errors.Is(err, ledger.ErrV1AlreadyVoided):
		switch op {
		case "update":
			return &clientError{http.StatusConflict, "A voided journal entry cannot be edited."}
		case "post":
			return &clientError{http.StatusConflict, "A voided journal entry cannot be posted."}
		default:
			return &clientError{http.StatusConflict, "Journal entry is already voided."}
		}
	case errors.Is(err, ledger.ErrV1AlreadyPosted):
		return &clientError{http.StatusConflict, "This entry is already posted."}
	case errors.Is(err, ledger.ErrV1AlreadyReversed):
		return &clientError{http.StatusConflict, "This journal entry has already been reversed."}
	case errors.Is(err, ledger.ErrV1IdempotencyClash):
		return &clientError{http.StatusConflict, "Idempotency-Key was already used with a different request payload."}
	case errors.Is(err, ledger.ErrUnbalanced):
		return &clientError{http.StatusUnprocessableEntity, "The journal entry does not balance."}
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrV1ReconciledLocked):
		return &clientError{http.StatusUnprocessableEntity, "This transaction includes a reconciled bank line. Undo that reconciliation to change or void it, or post a separate adjusting entry."}
	case errors.Is(err, ledger.ErrJournalConflict):
		return &clientError{http.StatusConflict, "This journal entry conflicts with its current state."}
	case errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrAmountRange):
		return &clientError{http.StatusUnprocessableEntity, "The journal entry could not be processed."}
	default:
		return err
	}
}

func journalEntryID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents || strconv.FormatInt(id, 10) != raw {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func journalEntryRecord(app core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func optionalIdempotencyKey(r *http.Request) (string, error) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 {
		return "", &clientError{http.StatusUnprocessableEntity, "Supply at most one Idempotency-Key header."}
	}
	key := strings.TrimSpace(values[0])
	if key == "" || utf8.RuneCountInString(key) > journalMaxIdemKeyRunes || strings.ContainsAny(key, "\r\n\x00,") {
		return "", &clientError{http.StatusUnprocessableEntity, "Supply a valid Idempotency-Key header of up to 128 characters."}
	}
	return key, nil
}

func parseJournalDate(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if d, err := ledger.ParseDateOnly(raw); err == nil {
		return string(d), true
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format(time.DateOnly), true
		}
	}
	return "", false
}

func optionalJournalString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func parseRequiredJournalID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	id, ok := parseOptionalJournalID(raw)
	return id, ok && id > 0
}

func parseOptionalJournalID(raw json.RawMessage) (int64, bool) {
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

func parseRequiredJournalCents(raw json.RawMessage) (ledger.Cents, bool) {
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
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 || n > journalMaxLineCents {
		return 0, false
	}
	return ledger.Cents(n), true
}

func parseOptionalJournalCents(raw json.RawMessage) (ledger.Cents, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		if strings.TrimSpace(s) == "" {
			return 0, true
		}
	}
	return parseRequiredJournalCents(raw)
}

func parseOptionalFXRate(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	value := strings.TrimSpace(string(raw))
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", false
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return "", true
		}
	}
	normalized, ok := ledger.NormalizeFXRate(value)
	return normalized, ok
}
