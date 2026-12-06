package apiv1

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const transfersPath = "/transfers"

func registerTransferRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(transfersPath, resourceRoute(keys, limits, "transfers", false, listTransfers))
	v1.GET(transfersPath+"/{id}", resourceRoute(keys, limits, "transfers", false, showTransfer))
	v1.POST(transfersPath, resourceRoute(keys, limits, "transfers", true, storeTransfer))
	v1.PUT(transfersPath+"/{id}", resourceRoute(keys, limits, "transfers", true, updateTransfer))
	v1.PATCH(transfersPath+"/{id}", resourceRoute(keys, limits, "transfers", true, updateTransfer))
	v1.POST(transfersPath+"/{id}/post", resourceRoute(keys, limits, "transfers", true, postTransfer))
	v1.DELETE(transfersPath+"/{id}", resourceRoute(keys, limits, "transfers", true, destroyTransfer))
}

const transferSelect = `
	SELECT t.id AS record_id,
	       t.public_id AS id,
	       t.transfer_no,
	       fa.public_id AS from_account_id,
	       ta.public_id AS to_account_id,
	       t.transfer_date,
	       NULLIF(t.memo, '') AS memo,
	       t.from_amount_cents,
	       t.to_amount_cents,
	       NULLIF(t.from_currency_code, '') AS from_currency_code,
	       NULLIF(t.to_currency_code, '') AS to_currency_code,
	       NULLIF(t.from_fx_rate, '') AS from_fx_rate,
	       NULLIF(t.to_fx_rate, '') AS to_fx_rate,
	       t.home_amount_cents,
	       t.has_home_amount_cents,
	       t.status,
	       t.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM transfers AS t
	INNER JOIN accounts AS fa ON fa.id = t.from_account AND fa.company = t.company
	INNER JOIN accounts AS ta ON ta.id = t.to_account AND ta.company = t.company
	LEFT JOIN journal_entries AS je ON je.id = t.journal_entry AND je.company = t.company
	WHERE t.company = {:company}
	  AND (t.deleted_at = '' OR t.deleted_at IS NULL)
`

type transferResource struct {
	ID              int64   `json:"id"`
	TransferNo      string  `json:"transfer_no"`
	FromAccountID   int64   `json:"from_account_id"`
	ToAccountID     int64   `json:"to_account_id"`
	TransferDate    string  `json:"transfer_date"`
	Memo            *string `json:"memo"`
	FromAmountCents int64   `json:"from_amount_cents"`
	ToAmountCents   int64   `json:"to_amount_cents"`
	FromCurrency    *string `json:"from_currency_code"`
	ToCurrency      *string `json:"to_currency_code"`
	FromFXRate      *string `json:"from_fx_rate"`
	ToFXRate        *string `json:"to_fx_rate"`
	HomeAmountCents *int64  `json:"home_amount_cents"`
	Status          string  `json:"status"`
	PostedAt        *string `json:"posted_at"`
	JournalEntryID  *int64  `json:"journal_entry_id"`
}

type transferRow struct {
	RecordID        string  `db:"record_id"`
	ID              int64   `db:"id"`
	TransferNo      string  `db:"transfer_no"`
	FromAccountID   int64   `db:"from_account_id"`
	ToAccountID     int64   `db:"to_account_id"`
	TransferDate    string  `db:"transfer_date"`
	Memo            *string `db:"memo"`
	FromAmountCents int64   `db:"from_amount_cents"`
	ToAmountCents   int64   `db:"to_amount_cents"`
	FromCurrency    *string `db:"from_currency_code"`
	ToCurrency      *string `db:"to_currency_code"`
	FromFXRate      *string `db:"from_fx_rate"`
	ToFXRate        *string `db:"to_fx_rate"`
	HomeAmountCents int64   `db:"home_amount_cents"`
	HasHomeAmount   bool    `db:"has_home_amount_cents"`
	Status          string  `db:"status"`
	PostedAtRaw     string  `db:"posted_at_raw"`
	JournalEntryID  *int64  `db:"journal_entry_id"`
}

func (row transferRow) resource() (transferResource, error) {
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return transferResource{}, err
	}
	var home *int64
	if row.HasHomeAmount {
		value := row.HomeAmountCents
		home = &value
	}
	return transferResource{
		ID: row.ID, TransferNo: row.TransferNo, FromAccountID: row.FromAccountID, ToAccountID: row.ToAccountID,
		TransferDate: row.TransferDate, Memo: row.Memo, FromAmountCents: row.FromAmountCents,
		ToAmountCents: row.ToAmountCents, FromCurrency: row.FromCurrency, ToCurrency: row.ToCurrency,
		FromFXRate: row.FromFXRate, ToFXRate: row.ToFXRate, HomeAmountCents: home,
		Status: apiInvoiceStatus(row.Status), PostedAt: postedAt, JournalEntryID: row.JournalEntryID,
	}, nil
}

func listTransfers(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "t.transfer_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "t.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (t.transfer_no LIKE {:search} OR t.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]transferRow, 0)
	var resources []transferResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM transfers AS t WHERE t.company = {:company} AND (t.deleted_at = '' OR t.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []transferResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		listSQL := transferSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"transfer_date":     "t.transfer_date",
			"transfer_no":       "t.transfer_no",
			"from_amount_cents": "t.from_amount_cents",
			"id":                "t.public_id",
		}, "t.public_id") + " LIMIT {:limit} OFFSET {:offset}"
		if err := txApp.DB().NewQuery(listSQL).Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		resources = make([]transferResource, len(rows))
		for i := range rows {
			resource, convErr := rows[i].resource()
			if convErr != nil {
				return convErr
			}
			resources[i] = resource
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if resources == nil {
		resources = []transferResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showTransfer(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := transferByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeTransfer(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeTransferWrite(e)
	if err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.TransferResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapLedgerDocumentError(err)
		}
		if post {
			if err := postTransferIfDraft(e, txApp, tenant, policy, saved.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := transferByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateTransfer(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := transferRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result transferResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTransfers, existing.Id, func() error {
		switch existing.GetString("status") {
		case "voided":
			return &clientError{http.StatusConflict, "A voided transfer cannot be edited."}
		case "draft":
		default:
			return &clientError{http.StatusConflict, "This posted document cannot be edited; void and recreate."}
		}
		input, _, err := decodeTransferWrite(e)
		if err != nil {
			return err
		}
		input.ID = id
		if _, err := ledger.NewService(app, policy).SaveTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = transferByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postTransfer(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := transferRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result transferResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTransfers, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided transfer cannot be posted."}
		}
		if existing.GetString("status") != "draft" {
			return &clientError{http.StatusConflict, "Transfer is already posted; void and recreate to change it."}
		}
		if _, err := ledger.NewService(app, policy).PostTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = transferByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyTransfer(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := transferRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result transferResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTransfers, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Transfer is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapLedgerDocumentError(service.DeleteDraftTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = transferByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	if deletedDraft {
		return http.StatusNoContent, nil, nil
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postTransferIfDraft(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, id int64) error {
	rec, err := transferRecord(app, tenant.Company.Id, id)
	if err != nil {
		return err
	}
	if rec.GetString("status") != "draft" {
		return nil
	}
	_, err = ledger.NewService(app, policy).PostTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return mapLedgerDocumentError(err)
}

func transferByID(ctx context.Context, app core.App, companyID string, id int64) (transferResource, error) {
	var row transferRow
	err := app.DB().NewQuery(transferSelect + " AND t.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return transferResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return transferResource{}, err
	}
	return row.resource()
}

func transferRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionTransfers, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": companyID, "id": id,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, access.ErrCrossTenantRecord
		}
		return nil, err
	}
	if rec.GetString("deleted_at") != "" {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, nil
}

type transferWrite struct {
	Post            *bool  `json:"post"`
	TransferNo      string `json:"transfer_no"`
	FromAccountID   int64  `json:"from_account_id"`
	ToAccountID     int64  `json:"to_account_id"`
	TransferDate    string `json:"transfer_date"`
	FromAmountCents int64  `json:"from_amount_cents"`
	ToAmountCents   int64  `json:"to_amount_cents"`
	Memo            string `json:"memo"`
}

func decodeTransferWrite(e *core.RequestEvent) (ledger.TransferInput, bool, error) {
	var body transferWrite
	if err := decodeDocumentBody(e, &body, "post"); err != nil {
		return ledger.TransferInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid transfer."},
		}}
	}
	fields := map[string][]string{}
	if body.FromAccountID < 1 {
		fields["from_account_id"] = []string{"The from account id field is required."}
	}
	if body.ToAccountID < 1 {
		fields["to_account_id"] = []string{"The to account id field is required."}
	}
	if body.FromAccountID > 0 && body.FromAccountID == body.ToAccountID {
		fields["to_account_id"] = []string{"The to account id and from account id must be different."}
	}
	if strings.TrimSpace(body.TransferDate) == "" {
		fields["transfer_date"] = []string{"The transfer date field is required."}
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.TransferNo)) > 40 {
		fields["transfer_no"] = []string{"The transfer no field must not be greater than 40 characters."}
	}
	if body.FromAmountCents < 1 || body.FromAmountCents > 999999999999 {
		fields["from_amount_cents"] = []string{"The from amount cents field must be between 1 and 999999999999."}
	}
	if body.ToAmountCents < 1 || body.ToAmountCents > 999999999999 {
		fields["to_amount_cents"] = []string{"The to amount cents field must be between 1 and 999999999999."}
	}
	if len(fields) > 0 {
		return ledger.TransferInput{}, false, &validationError{fields}
	}
	key, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return ledger.TransferInput{}, false, err
	}
	post := true
	if body.Post != nil {
		post = *body.Post
	}
	return ledger.TransferInput{
		FromAccountID: body.FromAccountID, ToAccountID: body.ToAccountID,
		TransferNo: strings.TrimSpace(body.TransferNo), TransferDate: body.TransferDate,
		FromAmountCents: ledger.Cents(body.FromAmountCents), ToAmountCents: ledger.Cents(body.ToAmountCents),
		Memo: body.Memo, IdempotencyKey: key,
	}, post, nil
}
