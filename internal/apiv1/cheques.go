package apiv1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

const chequesPath = "/cheques"

// registerChequeRoutes mounts REST v1 cheques on the shared /api/v1 group.
// Wire it from RegisterRoutes with the banking section:
//
//	registerChequeRoutes(v1, keys, limiter)
func registerChequeRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(chequesPath, resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, false, listCheques))
	v1.GET(chequesPath+"/{id}", resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, false, showCheque))
	v1.POST(chequesPath, resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, true, storeCheque))
	v1.PUT(chequesPath+"/{id}", resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, true, updateCheque))
	v1.PATCH(chequesPath+"/{id}", resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, true, updateCheque))
	v1.POST(chequesPath+"/{id}/post", resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, true, postCheque))
	v1.DELETE(chequesPath+"/{id}", resourceRouteInSection(keys, limits, "cheques", auth.SectionBanking, true, deleteCheque))
}

const chequeSelect = `
	SELECT c.id AS record_id,
	       c.public_id AS id,
	       c.cheque_no,
	       a.public_id AS bank_account_id,
	       c.cheque_date,
	       p.public_id AS payee_contact_id,
	       c.payee_name,
	       cm.public_id AS credit_memo_id,
	       rr.public_id AS refunded_receipt_id,
	       inv.public_id AS from_invoice_id,
	       NULLIF(c.memo, '') AS memo,
	       c.amount_cents,
	       c.status,
	       c.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id,
	       NULLIF(c.payee_line1, '') AS payee_line1,
	       NULLIF(c.payee_line2, '') AS payee_line2,
	       NULLIF(c.payee_city, '') AS payee_city,
	       NULLIF(c.payee_region, '') AS payee_region,
	       NULLIF(c.payee_postal_code, '') AS payee_postal_code,
	       NULLIF(c.payee_country, '') AS payee_country
	FROM cheques AS c
	INNER JOIN accounts AS a ON a.id = c.bank_account AND a.company = c.company
	LEFT JOIN contacts AS p ON p.id = c.payee_contact AND p.company = c.company
	LEFT JOIN credit_memos AS cm ON cm.id = c.credit_memo AND cm.company = c.company
	LEFT JOIN customer_receipts AS rr ON rr.id = c.refunded_receipt AND rr.company = c.company
	LEFT JOIN invoices AS inv ON inv.id = c.from_invoice AND inv.company = c.company
	LEFT JOIN journal_entries AS je ON je.id = c.journal_entry AND je.company = c.company
	WHERE c.company = {:company}
	  AND (c.deleted_at = '' OR c.deleted_at IS NULL)
`

type chequeAddressResource struct {
	Line1      *string `json:"line1"`
	Line2      *string `json:"line2"`
	City       *string `json:"city"`
	Region     *string `json:"region"`
	PostalCode *string `json:"postal_code"`
	Country    *string `json:"country"`
}

type chequeLineResource struct {
	ID                 int64   `json:"id"`
	AccountID          int64   `json:"account_id"`
	ContactID          *int64  `json:"contact_id"`
	Description        *string `json:"description"`
	AmountCents        int64   `json:"amount_cents"`
	TaxCodeID          *int64  `json:"tax_code_id"`
	SecondaryTaxCodeID *int64  `json:"secondary_tax_code_id"`
	TaxCents           int64   `json:"tax_cents"`
	SecondaryTaxCents  int64   `json:"secondary_tax_cents"`
}

type chequeResource struct {
	ID                int64                 `json:"id"`
	ChequeNo          string                `json:"cheque_no"`
	BankAccountID     int64                 `json:"bank_account_id"`
	ChequeDate        string                `json:"cheque_date"`
	PayeeContactID    *int64                `json:"payee_contact_id"`
	PayeeName         string                `json:"payee_name"`
	CreditMemoID      *int64                `json:"credit_memo_id"`
	RefundedReceiptID *int64                `json:"refunded_receipt_id"`
	FromInvoiceID     *int64                `json:"from_invoice_id"`
	Memo              *string               `json:"memo"`
	AmountCents       int64                 `json:"amount_cents"`
	Status            string                `json:"status"`
	PostedAt          *string               `json:"posted_at"`
	JournalEntryID    *int64                `json:"journal_entry_id"`
	PayeeAddress      chequeAddressResource `json:"payee_address"`
	Lines             []chequeLineResource  `json:"lines"`
}

type chequeRow struct {
	RecordID          string  `db:"record_id"`
	ID                int64   `db:"id"`
	ChequeNo          string  `db:"cheque_no"`
	BankAccountID     int64   `db:"bank_account_id"`
	ChequeDate        string  `db:"cheque_date"`
	PayeeContactID    *int64  `db:"payee_contact_id"`
	PayeeName         string  `db:"payee_name"`
	CreditMemoID      *int64  `db:"credit_memo_id"`
	RefundedReceiptID *int64  `db:"refunded_receipt_id"`
	FromInvoiceID     *int64  `db:"from_invoice_id"`
	Memo              *string `db:"memo"`
	AmountCents       int64   `db:"amount_cents"`
	Status            string  `db:"status"`
	PostedAtRaw       string  `db:"posted_at_raw"`
	JournalEntryID    *int64  `db:"journal_entry_id"`
	PayeeLine1        *string `db:"payee_line1"`
	PayeeLine2        *string `db:"payee_line2"`
	PayeeCity         *string `db:"payee_city"`
	PayeeRegion       *string `db:"payee_region"`
	PayeePostalCode   *string `db:"payee_postal_code"`
	PayeeCountry      *string `db:"payee_country"`
}

func (row chequeRow) resource(lines []chequeLineResource) (chequeResource, error) {
	if lines == nil {
		lines = []chequeLineResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return chequeResource{}, err
	}
	return chequeResource{
		ID: row.ID, ChequeNo: row.ChequeNo, BankAccountID: row.BankAccountID, ChequeDate: row.ChequeDate,
		PayeeContactID: row.PayeeContactID, PayeeName: row.PayeeName, CreditMemoID: row.CreditMemoID,
		RefundedReceiptID: row.RefundedReceiptID, FromInvoiceID: row.FromInvoiceID, Memo: row.Memo,
		AmountCents: row.AmountCents, Status: apiBankingStatus(row.Status), PostedAt: postedAt,
		JournalEntryID: row.JournalEntryID,
		PayeeAddress: chequeAddressResource{
			Line1: row.PayeeLine1, Line2: row.PayeeLine2, City: row.PayeeCity,
			Region: row.PayeeRegion, PostalCode: row.PayeePostalCode, Country: row.PayeeCountry,
		},
		Lines: lines,
	}, nil
}

func showCheque(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var result chequeResource
	err = app.RunInTransaction(func(txApp core.App) error {
		var loadErr error
		result, loadErr = chequeByID(e.Request.Context(), txApp, tenant.Company.Id, id)
		return loadErr
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func listCheques(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "c.cheque_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "c.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (c.cheque_no LIKE {:search} OR c.payee_name LIKE {:search} OR c.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
	}
	filterSQL := filter.String()
	rows := make([]chequeRow, 0)
	var resources []chequeResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM cheques AS c WHERE c.company = {:company} AND (c.deleted_at = '' OR c.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []chequeResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(chequeSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"cheque_date":  "c.cheque_date",
			"cheque_no":    "c.cheque_no",
			"amount_cents": "c.amount_cents",
			"id":           "c.public_id",
		}, "c.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadChequeLines(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]chequeResource, len(rows))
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
		resources = []chequeResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func storeCheque(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, err := decodeChequeSave(e, true)
	if err != nil {
		return 0, nil, err
	}
	id, err := ledger.NewService(app, policy).V1CreateCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, mapV1BankingError(err)
	}
	result, err := chequeByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateCheque(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	// Scoped lookup stays ahead of the lease so a missing or cross-tenant id is
	// 404 and does not reveal or bump a lock.
	existing, err := chequeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCheques, existing.Id, func() error {
		input, err := decodeChequeSave(e, false)
		if err != nil {
			return err
		}
		input.ChequeID = id
		if _, err := ledger.NewService(app, policy).V1UpdateCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapV1BankingError(err)
		}
		result, err := chequeByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		data = envelope{Data: result}
		return nil
	})
	return http.StatusOK, data, err
}

func postCheque(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := chequeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCheques, existing.Id, func() error {
		if _, err := ledger.NewService(app, policy).V1PostCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapV1BankingError(err)
		}
		result, err := chequeByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		data = envelope{Data: result}
		return nil
	})
	return http.StatusOK, data, err
}

func deleteCheque(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := chequeRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	status := http.StatusNoContent
	var data any
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCheques, existing.Id, func() error {
		deleted, err := ledger.NewService(app, policy).V1DeleteCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return mapV1BankingError(err)
		}
		if !deleted.Voided {
			status = http.StatusNoContent
			data = nil
			return nil
		}
		result, err := chequeByID(e.Request.Context(), app, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		status = http.StatusOK
		data = envelope{Data: result}
		return nil
	})
	return status, data, err
}

func chequeRecord(app core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionCheques,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func chequeByID(ctx context.Context, app core.App, companyID string, publicID int64) (chequeResource, error) {
	var row chequeRow
	err := app.DB().NewQuery(chequeSelect + " AND c.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": publicID}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return chequeResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return chequeResource{}, err
	}
	lines, err := loadChequeLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return chequeResource{}, err
	}
	return row.resource(lines[row.RecordID])
}

type chequeLineRow struct {
	ID                 int64   `db:"id"`
	ChequeRecordID     string  `db:"cheque_record_id"`
	AccountID          int64   `db:"account_id"`
	ContactID          *int64  `db:"contact_id"`
	Description        *string `db:"description"`
	AmountCents        int64   `db:"amount_cents"`
	TaxCodeID          *int64  `db:"tax_code_id"`
	SecondaryTaxCodeID *int64  `db:"secondary_tax_code_id"`
	TaxCents           int64   `db:"tax_cents"`
	SecondaryTaxCents  int64   `db:"secondary_tax_cents"`
}

func loadChequeLines(ctx context.Context, app core.App, companyID string, chequeIDs []string) (map[string][]chequeLineResource, error) {
	grouped := map[string][]chequeLineResource{}
	if len(chequeIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(chequeIDs))
	for i, id := range chequeIDs {
		key := fmt.Sprintf("c%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []chequeLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.cheque AS cheque_record_id,
		       a.public_id AS account_id,
		       c.public_id AS contact_id,
		       NULLIF(l.description, '') AS description,
		       l.amount_cents,
		       tc.public_id AS tax_code_id,
		       stc.public_id AS secondary_tax_code_id,
		       l.tax_cents,
		       l.secondary_tax_cents
		FROM cheque_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts AS c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN tax_codes AS tc ON tc.id = l.tax_code AND tc.company = l.company
		LEFT JOIN tax_codes AS stc ON stc.id = l.secondary_tax_code AND stc.company = l.company
		WHERE l.company = {:company}
		  AND l.cheque IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.ChequeRecordID] = append(grouped[row.ChequeRecordID], chequeLineResource{
			ID: row.ID, AccountID: row.AccountID, ContactID: row.ContactID, Description: row.Description,
			AmountCents: row.AmountCents, TaxCodeID: row.TaxCodeID, SecondaryTaxCodeID: row.SecondaryTaxCodeID,
			TaxCents: row.TaxCents, SecondaryTaxCents: row.SecondaryTaxCents,
		})
	}
	return grouped, nil
}

type chequeLinePayload struct {
	AccountID          json.RawMessage `json:"account_id"`
	ContactID          json.RawMessage `json:"contact_id"`
	Description        json.RawMessage `json:"description"`
	AmountCents        json.RawMessage `json:"amount_cents"`
	TaxCodeID          json.RawMessage `json:"tax_code_id"`
	SecondaryTaxCodeID json.RawMessage `json:"secondary_tax_code_id"`
}

type chequeAddressPayload struct {
	Line1      json.RawMessage `json:"line1"`
	Line2      json.RawMessage `json:"line2"`
	City       json.RawMessage `json:"city"`
	Region     json.RawMessage `json:"region"`
	PostalCode json.RawMessage `json:"postal_code"`
	Country    json.RawMessage `json:"country"`
}

type chequeSavePayload struct {
	Post           json.RawMessage `json:"post"`
	BankAccountID  json.RawMessage `json:"bank_account_id"`
	ChequeNo       json.RawMessage `json:"cheque_no"`
	ChequeDate     json.RawMessage `json:"cheque_date"`
	PayeeContactID json.RawMessage `json:"payee_contact_id"`
	PayeeName      json.RawMessage `json:"payee_name"`
	Memo           json.RawMessage `json:"memo"`
	PayeeAddress   json.RawMessage `json:"payee_address"`
	Lines          json.RawMessage `json:"lines"`
}

func decodeChequeSave(e *core.RequestEvent, create bool) (ledger.V1ChequeSaveInput, error) {
	var body chequeSavePayload
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return ledger.V1ChequeSaveInput{}, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return ledger.V1ChequeSaveInput{}, invalidField("body", "Submit one valid JSON object.")
	}
	fields := map[string][]string{}
	add := func(key, msg string) {
		if _, ok := fields[key]; !ok {
			fields[key] = []string{msg}
		}
	}
	out := ledger.V1ChequeSaveInput{Post: true}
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
	if no, ok := optionalJournalString(body.ChequeNo); !ok || strings.TrimSpace(no) == "" {
		add("cheque_no", "The cheque no field is required.")
	} else if utf8.RuneCountInString(strings.TrimSpace(no)) > bankingMaxDocNoRunes {
		add("cheque_no", "The cheque no field must not be greater than 40 characters.")
	} else {
		out.ChequeNo = strings.TrimSpace(no)
	}
	if raw, ok := optionalJournalString(body.ChequeDate); !ok || strings.TrimSpace(raw) == "" {
		add("cheque_date", "The cheque date field is required.")
	} else if parsed, valid := parseJournalDate(raw); !valid {
		add("cheque_date", "The cheque date field must be a valid date.")
	} else {
		out.ChequeDate = parsed
	}
	if len(body.PayeeContactID) > 0 && string(body.PayeeContactID) != "null" {
		if id, ok := parseOptionalJournalID(body.PayeeContactID); !ok {
			add("payee_contact_id", "The payee contact id field must be an integer.")
		} else {
			out.PayeeContactID = id
		}
	}
	if name, ok := optionalJournalString(body.PayeeName); !ok {
		add("payee_name", "The payee name field must be a string.")
	} else if utf8.RuneCountInString(strings.TrimSpace(name)) > 255 {
		add("payee_name", "The payee name field must not be greater than 255 characters.")
	} else {
		out.PayeeName = strings.TrimSpace(name)
	}
	if out.PayeeName == "" && out.PayeeContactID == 0 && fields["payee_contact_id"] == nil && fields["payee_name"] == nil {
		add("payee_name", "The payee name field is required when payee contact id is not present.")
	}
	if memo, ok := optionalJournalString(body.Memo); !ok {
		add("memo", "The memo field must be a string.")
	} else if len(memo) > 65535 {
		add("memo", "The memo field is invalid.")
	} else {
		out.Memo = memo
	}
	if string(body.PayeeAddress) == "null" {
		add("payee_address", "The payee address field must be an object.")
	} else if len(body.PayeeAddress) > 0 {
		out.Address.Present = true
		var addr chequeAddressPayload
		if err := decodeRequestFields(body.PayeeAddress, &addr, false); err != nil {
			add("payee_address", "The payee address field must be an object.")
		} else {
			out.Address.Line1 = boundedAddress(addr.Line1, "payee_address.line1", 255, add)
			out.Address.Line2 = boundedAddress(addr.Line2, "payee_address.line2", 255, add)
			out.Address.City = boundedAddress(addr.City, "payee_address.city", 255, add)
			out.Address.Region = boundedAddress(addr.Region, "payee_address.region", 255, add)
			out.Address.PostalCode = boundedAddress(addr.PostalCode, "payee_address.postal_code", 255, add)
			country := boundedAddress(addr.Country, "payee_address.country", 2, add)
			if country != "" && utf8.RuneCountInString(country) != 2 {
				add("payee_address.country", "The payee address.country field must be 2 characters.")
			}
			out.Address.Country = country
		}
	}
	out.Lines = decodeChequeLines(body.Lines, add)
	if len(fields) > 0 {
		return ledger.V1ChequeSaveInput{}, &validationError{fields}
	}
	return out, nil
}

func boundedAddress(raw json.RawMessage, field string, max int, add func(string, string)) string {
	value, ok := optionalJournalString(raw)
	if !ok {
		add(field, "The "+strings.ReplaceAll(field, "_", " ")+" field must be a string.")
		return ""
	}
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > max {
		add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", strings.ReplaceAll(field, "_", " "), max))
	}
	return value
}

func decodeChequeLines(raw json.RawMessage, add func(string, string)) []ledger.V1ChequeLineInput {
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
	out := make([]ledger.V1ChequeLineInput, len(rawLines))
	for i, rawLine := range rawLines {
		prefix := fmt.Sprintf("lines.%d", i)
		var lp chequeLinePayload
		if err := decodeRequestFields(rawLine, &lp, false); err != nil {
			add(prefix, "Each line must be a JSON object.")
			continue
		}
		if id, ok := parseRequiredJournalID(lp.AccountID); !ok {
			add(prefix+".account_id", "The account id field is required.")
		} else {
			out[i].AccountID = id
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
		amount, ok := parseSignedBankCents(lp.AmountCents)
		if !ok || amount < 0 {
			add(prefix+".amount_cents", "The amount cents field must be an integer between 0 and 999999999999.")
		} else {
			out[i].AmountCents = amount
		}
		if len(lp.TaxCodeID) > 0 && string(lp.TaxCodeID) != "null" {
			if id, ok := parseOptionalJournalID(lp.TaxCodeID); !ok {
				add(prefix+".tax_code_id", "The tax code id field must be an integer.")
			} else {
				out[i].TaxCodeID = id
			}
		}
		if len(lp.SecondaryTaxCodeID) > 0 && string(lp.SecondaryTaxCodeID) != "null" {
			if id, ok := parseOptionalJournalID(lp.SecondaryTaxCodeID); !ok {
				add(prefix+".secondary_tax_code_id", "The secondary tax code id field must be an integer.")
			} else {
				out[i].SecondaryTaxCodeID = id
			}
		}
	}
	return out
}
