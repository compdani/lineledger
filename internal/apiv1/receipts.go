package apiv1

import (
	"context"
	"database/sql"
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
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const receiptsPath = "/receipts"

func registerReceiptRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(receiptsPath, resourceRoute(keys, limits, "receipts", false, listReceipts))
	v1.GET(receiptsPath+"/{id}", resourceRoute(keys, limits, "receipts", false, showReceipt))
	v1.POST(receiptsPath, resourceRoute(keys, limits, "receipts", true, storeReceipt))
	v1.PUT(receiptsPath+"/{id}", resourceRoute(keys, limits, "receipts", true, updateReceipt))
	v1.PATCH(receiptsPath+"/{id}", resourceRoute(keys, limits, "receipts", true, updateReceipt))
	v1.POST(receiptsPath+"/{id}/post", resourceRoute(keys, limits, "receipts", true, postReceipt))
	v1.DELETE(receiptsPath+"/{id}", resourceRoute(keys, limits, "receipts", true, destroyReceipt))
}

const receiptSelect = `
	SELECT cr.id AS record_id,
	       cr.public_id AS id,
	       cr.receipt_no,
	       c.public_id AS contact_id,
	       cr.receipt_date,
	       dep.public_id AS deposit_to_account_id,
	       pm.public_id AS payment_method_id,
	       NULLIF(cr.reference, '') AS reference,
	       cr.amount_cents,
	       cr.currency_code,
	       cr.fx_rate,
	       cr.funding_currency_code,
	       cr.funding_amount_cents,
	       cr.funding_fx_rate,
	       cr.home_amount_cents,
	       NULLIF(cr.memo, '') AS memo,
	       cm.public_id AS credit_memo_id,
	       src.public_id AS refunded_receipt_id,
	       inv.public_id AS from_invoice_id,
	       cr.status,
	       cr.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM customer_receipts AS cr
	INNER JOIN contacts AS c ON c.id = cr.contact AND c.company = cr.company
	INNER JOIN accounts AS dep ON dep.id = cr.deposit_to_account AND dep.company = cr.company
	LEFT JOIN payment_methods AS pm ON pm.id = cr.payment_method AND pm.company = cr.company
	LEFT JOIN credit_memos AS cm ON cm.id = cr.credit_memo AND cm.company = cr.company
	LEFT JOIN customer_receipts AS src ON src.id = cr.refunded_receipt AND src.company = cr.company
	LEFT JOIN invoices AS inv ON inv.id = cr.from_invoice AND inv.company = cr.company
	LEFT JOIN journal_entries AS je ON je.id = cr.journal_entry AND je.company = cr.company
	WHERE cr.company = {:company}
	  AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)
`

type receiptApplicationResource struct {
	ID          int64 `json:"id"`
	InvoiceID   int64 `json:"invoice_id"`
	AmountCents int64 `json:"amount_cents"`
}

type receiptResource struct {
	ID                  int64                        `json:"id"`
	ReceiptNo           string                       `json:"receipt_no"`
	ContactID           int64                        `json:"contact_id"`
	ReceiptDate         string                       `json:"receipt_date"`
	DepositToAccountID  int64                        `json:"deposit_to_account_id"`
	PaymentMethodID     *int64                       `json:"payment_method_id"`
	Reference           *string                      `json:"reference"`
	AmountCents         int64                        `json:"amount_cents"`
	UnappliedCents      int64                        `json:"unapplied_cents"`
	RefundedCents       int64                        `json:"refunded_cents"`
	CreditMemoID        *int64                       `json:"credit_memo_id"`
	RefundedReceiptID   *int64                       `json:"refunded_receipt_id"`
	FromInvoiceID       *int64                       `json:"from_invoice_id"`
	Memo                *string                      `json:"memo"`
	Status              string                       `json:"status"`
	PostedAt            *string                      `json:"posted_at"`
	JournalEntryID      *int64                       `json:"journal_entry_id"`
	Applications        []receiptApplicationResource `json:"applications"`
	RecordID            string                       `json:"-"`
	CurrencyCode        string                       `json:"currency_code,omitempty"`
	FXRate              string                       `json:"fx_rate,omitempty"`
	FundingCurrencyCode string                       `json:"funding_currency_code,omitempty"`
	FundingAmountCents  int64                        `json:"funding_amount_cents,omitzero"`
	FundingFXRate       string                       `json:"funding_fx_rate,omitempty"`
	HomeAmountCents     int64                        `json:"home_amount_cents,omitzero"`
}

type receiptRow struct {
	RecordID            string  `db:"record_id"`
	ID                  int64   `db:"id"`
	ReceiptNo           string  `db:"receipt_no"`
	ContactID           int64   `db:"contact_id"`
	ReceiptDate         string  `db:"receipt_date"`
	DepositToAccountID  int64   `db:"deposit_to_account_id"`
	PaymentMethodID     *int64  `db:"payment_method_id"`
	Reference           *string `db:"reference"`
	AmountCents         int64   `db:"amount_cents"`
	Memo                *string `db:"memo"`
	CreditMemoID        *int64  `db:"credit_memo_id"`
	RefundedReceiptID   *int64  `db:"refunded_receipt_id"`
	FromInvoiceID       *int64  `db:"from_invoice_id"`
	Status              string  `db:"status"`
	PostedAtRaw         string  `db:"posted_at_raw"`
	JournalEntryID      *int64  `db:"journal_entry_id"`
	CurrencyCode        string  `db:"currency_code"`
	FXRate              string  `db:"fx_rate"`
	FundingCurrencyCode string  `db:"funding_currency_code"`
	FundingAmountCents  int64   `db:"funding_amount_cents"`
	FundingFXRate       string  `db:"funding_fx_rate"`
	HomeAmountCents     int64   `db:"home_amount_cents"`
}

func (row receiptRow) resource(apps []receiptApplicationResource, refunded int64, homeCurrency string) (receiptResource, error) {
	if apps == nil {
		apps = []receiptApplicationResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return receiptResource{}, err
	}
	isRefund := row.CreditMemoID != nil || row.RefundedReceiptID != nil
	var applied int64
	for _, app := range apps {
		applied += app.AmountCents
	}
	unapplied := int64(0)
	shownRefunded := int64(0)
	if !isRefund {
		unapplied = row.AmountCents - applied - refunded
		if unapplied < 0 {
			unapplied = 0
		}
		shownRefunded = refunded
	}
	// The FX memo is additive to the Laravel resource and only carries
	// information on a foreign-currency document; omit it entirely on a home
	// receipt so that response keeps Laravel's exact key set.
	resource := receiptResource{
		RecordID: row.RecordID, ID: row.ID, ReceiptNo: row.ReceiptNo, ContactID: row.ContactID,
		ReceiptDate: row.ReceiptDate, DepositToAccountID: row.DepositToAccountID,
		PaymentMethodID: row.PaymentMethodID, Reference: row.Reference, AmountCents: row.AmountCents,
		UnappliedCents: unapplied, RefundedCents: shownRefunded, Memo: row.Memo,
		CreditMemoID: row.CreditMemoID, RefundedReceiptID: row.RefundedReceiptID, FromInvoiceID: row.FromInvoiceID,
		Status: apiInvoiceStatus(row.Status), PostedAt: postedAt, JournalEntryID: row.JournalEntryID,
		Applications: apps,
	}
	if documentIsForeign(row.CurrencyCode, homeCurrency) {
		resource.CurrencyCode, resource.FXRate, resource.HomeAmountCents = row.CurrencyCode, row.FXRate, row.HomeAmountCents
	}
	if documentIsForeign(row.FundingCurrencyCode, homeCurrency) {
		resource.FundingCurrencyCode, resource.FundingAmountCents, resource.FundingFXRate = row.FundingCurrencyCode, row.FundingAmountCents, row.FundingFXRate
	}
	return resource, nil
}

func companyCurrency(app core.App, companyID string) string {
	rec, err := app.FindRecordById("companies", companyID)
	if err != nil {
		return ""
	}
	return rec.GetString("currency_code")
}

func documentIsForeign(code, homeCurrency string) bool {
	code = strings.ToUpper(strings.TrimSpace(code))
	home := strings.ToUpper(strings.TrimSpace(homeCurrency))
	if home == "" {
		home = "USD"
	}
	return code != "" && code != home
}

func listReceipts(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "cr.receipt_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "cr.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (cr.receipt_no LIKE {:search} OR cr.reference LIKE {:search} OR cr.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]receiptRow, 0)
	var resources []receiptResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM customer_receipts AS cr WHERE cr.company = {:company} AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []receiptResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(receiptSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"receipt_date": "cr.receipt_date",
			"receipt_no":   "cr.receipt_no",
			"amount_cents": "cr.amount_cents",
			"id":           "cr.public_id",
		}, "cr.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		apps, err := loadReceiptApplications(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		refunded, err := refundedCentsByReceipt(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]receiptResource, len(rows))
		for i := range rows {
			resources[i], err = rows[i].resource(apps[rows[i].RecordID], refunded[rows[i].RecordID], tenant.Company.GetString("currency_code"))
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
		resources = []receiptResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showReceipt(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := receiptByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeReceipt(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeReceiptWrite(e, true)
	if err != nil {
		return 0, nil, err
	}
	if err := requireDepositAccount(app, tenant.Company.Id, input.DepositToAccountID, ""); err != nil {
		return 0, nil, err
	}
	if err := validateReceiptReferences(app, tenant.Company.Id, input, true); err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.CustomerReceiptResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapLedgerDocumentError(err)
		}
		if post {
			if err := postReceiptIfDraft(e, txApp, tenant, policy, saved.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := receiptByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateReceipt(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := receiptRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result receiptResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCustomerReceipts, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided receipt cannot be edited."}
		}
		input, _, err := decodeReceiptWrite(e, false)
		if err != nil {
			return err
		}
		input.ID = id
		if err := requireDepositAccount(app, tenant.Company.Id, input.DepositToAccountID, existing.GetString("deposit_to_account")); err != nil {
			return err
		}
		if err := validateReceiptReferences(app, tenant.Company.Id, input, false); err != nil {
			return err
		}
		if _, err := ledger.NewService(app, policy).SaveCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = receiptByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postReceipt(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := receiptRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result receiptResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCustomerReceipts, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided receipt cannot be posted."}
		}
		if err := postReceiptIfDraft(e, app, tenant, policy, id); err != nil {
			return err
		}
		result, err = receiptByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyReceipt(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := receiptRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result receiptResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCustomerReceipts, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Receipt is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapLedgerDocumentError(service.DeleteDraftCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = receiptByID(e.Request.Context(), app, tenant.Company.Id, id)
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

func postReceiptIfDraft(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, id int64) error {
	rec, err := receiptRecord(app, tenant.Company.Id, id)
	if err != nil {
		return err
	}
	if rec.GetString("status") != "draft" {
		return nil
	}
	_, err = ledger.NewService(app, policy).PostCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return mapLedgerDocumentError(err)
}

func receiptByID(ctx context.Context, app core.App, companyID string, id int64) (receiptResource, error) {
	var row receiptRow
	err := app.DB().NewQuery(receiptSelect + " AND cr.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return receiptResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return receiptResource{}, err
	}
	apps, err := loadReceiptApplications(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return receiptResource{}, err
	}
	refunded, err := refundedCentsByReceipt(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return receiptResource{}, err
	}
	return row.resource(apps[row.RecordID], refunded[row.RecordID], companyCurrency(app, companyID))
}

func refundedCentsByReceipt(ctx context.Context, app core.App, companyID string, receiptIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(receiptIDs) == 0 {
		return out, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(receiptIDs))
	for i, id := range receiptIDs {
		key := "rc" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	inList := strings.Join(holders, ", ")
	type sumRow struct {
		ID    string `db:"id"`
		Cents int64  `db:"cents"`
	}
	var cheques []sumRow
	if err := app.DB().NewQuery(`
		SELECT refunded_receipt AS id, COALESCE(SUM(amount_cents), 0) AS cents
		FROM cheques
		WHERE company = {:company} AND status != 'voided'
		  AND (deleted_at = '' OR deleted_at IS NULL)
		  AND refunded_receipt IN (` + inList + `)
		GROUP BY refunded_receipt
	`).Bind(params).WithContext(ctx).All(&cheques); err != nil {
		return nil, err
	}
	var cards []sumRow
	if err := app.DB().NewQuery(`
		SELECT refunded_receipt AS id, COALESCE(SUM(amount_cents), 0) AS cents
		FROM customer_receipts
		WHERE company = {:company} AND status != 'voided'
		  AND (deleted_at = '' OR deleted_at IS NULL)
		  AND refunded_receipt IN (` + inList + `)
		GROUP BY refunded_receipt
	`).Bind(params).WithContext(ctx).All(&cards); err != nil {
		return nil, err
	}
	for _, row := range cheques {
		out[row.ID] += row.Cents
	}
	for _, row := range cards {
		out[row.ID] -= row.Cents
	}
	return out, nil
}

func receiptRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionCustomerReceipts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": id},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, access.ErrCrossTenantRecord
		}
		return nil, err
	}
	return rec, nil
}

type receiptApplicationRow struct {
	ID          int64  `db:"id"`
	ReceiptID   string `db:"receipt_id"`
	InvoiceID   int64  `db:"invoice_id"`
	AmountCents int64  `db:"amount_cents"`
}

func loadReceiptApplications(ctx context.Context, app core.App, companyID string, receiptIDs []string) (map[string][]receiptApplicationResource, error) {
	grouped := map[string][]receiptApplicationResource{}
	if len(receiptIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(receiptIDs))
	for i, id := range receiptIDs {
		key := "rc" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []receiptApplicationRow
	err := app.DB().NewQuery(`
		SELECT a.public_id AS id,
		       a.customer_receipt AS receipt_id,
		       i.public_id AS invoice_id,
		       a.amount_cents
		FROM receipt_applications AS a
		INNER JOIN invoices AS i ON i.id = a.invoice AND i.company = a.company
		WHERE a.company = {:company}
		  AND a.customer_receipt IN (` + strings.Join(holders, ", ") + `)
		ORDER BY a.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.ReceiptID] = append(grouped[row.ReceiptID], receiptApplicationResource{
			ID: row.ID, InvoiceID: row.InvoiceID, AmountCents: row.AmountCents,
		})
	}
	return grouped, nil
}

type receiptWrite struct {
	Post               *bool                     `json:"post"`
	ReceiptNo          string                    `json:"receipt_no"`
	ContactID          int64                     `json:"contact_id"`
	ReceiptDate        string                    `json:"receipt_date"`
	DepositToAccountID int64                     `json:"deposit_to_account_id"`
	PaymentMethodID    *int64                    `json:"payment_method_id"`
	Reference          string                    `json:"reference"`
	AmountCents        int64                     `json:"amount_cents"`
	Memo               string                    `json:"memo"`
	Applications       []receiptApplicationWrite `json:"applications"`
	CurrencyCode       string                    `json:"currency_code"`
	FXRate             string                    `json:"fx_rate"`
	FundingAmountCents int64                     `json:"funding_amount_cents"`
}

type receiptApplicationWrite struct {
	InvoiceID   int64 `json:"invoice_id"`
	AmountCents int64 `json:"amount_cents"`
}

func decodeReceiptWrite(e *core.RequestEvent, creating bool) (ledger.CustomerReceiptInput, bool, error) {
	var body receiptWrite
	if err := decodeDocumentBody(e, &body, "post", "receipt_no"); err != nil {
		return ledger.CustomerReceiptInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid receipt."},
		}}
	}
	fields := map[string][]string{}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	body.ReceiptDate = validateDocumentDate(body.ReceiptDate, "receipt_date", true, fields)
	if body.DepositToAccountID < 1 {
		fields["deposit_to_account_id"] = []string{"The deposit to account id field is required."}
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.ReceiptNo)) > 50 {
		fields["receipt_no"] = []string{"The receipt no field must not be greater than 50 characters."}
	}
	if utf8.RuneCountInString(body.Reference) > 100 {
		fields["reference"] = []string{"The reference field must not be greater than 100 characters."}
	}
	if body.AmountCents < 1 || body.AmountCents > 999999999999 {
		fields["amount_cents"] = []string{"The amount cents field must be between 1 and 999999999999."}
	}
	if body.FundingAmountCents < 0 || body.FundingAmountCents > ledger.MaxSafeCents {
		fields["funding_amount_cents"] = []string{"The funding amount must be between 0 and 9007199254740991 cents."}
	}
	if len(body.Applications) > 1000 {
		fields["applications"] = []string{"The applications field must not have more than 1000 items."}
	}
	var applied int64
	apps := make([]ledger.ReceiptApplicationInput, 0, len(body.Applications))
	for i, app := range body.Applications {
		prefix := "applications." + strconv.Itoa(i)
		if app.InvoiceID < 1 {
			fields[prefix+".invoice_id"] = []string{"The invoice id field is required."}
		}
		if app.AmountCents < 1 {
			fields[prefix+".amount_cents"] = []string{"The amount cents field must be at least 1."}
		} else if app.AmountCents > 999999999999 {
			fields[prefix+".amount_cents"] = []string{"The amount cents field must not be greater than 999999999999."}
		} else {
			applied += app.AmountCents
		}
		apps = append(apps, ledger.ReceiptApplicationInput{
			InvoiceID: app.InvoiceID, AmountCents: ledger.Cents(app.AmountCents),
		})
	}
	if applied > body.AmountCents && body.AmountCents > 0 {
		fields["applications"] = []string{"Sum of application amounts cannot exceed the receipt amount."}
	}
	if len(fields) > 0 {
		return ledger.CustomerReceiptInput{}, false, &validationError{fields}
	}
	key, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return ledger.CustomerReceiptInput{}, false, err
	}
	post := creating
	if body.Post != nil {
		post = *body.Post
	}
	methodID := int64(0)
	if body.PaymentMethodID != nil {
		methodID = *body.PaymentMethodID
	}
	return ledger.CustomerReceiptInput{
		CurrencyCode: body.CurrencyCode, FXRate: body.FXRate, FundingAmountCents: ledger.Cents(body.FundingAmountCents),
		ContactID: body.ContactID, ReceiptNo: strings.TrimSpace(body.ReceiptNo),
		ReceiptDate: body.ReceiptDate, DepositToAccountID: body.DepositToAccountID,
		Reference: body.Reference, AmountCents: ledger.Cents(body.AmountCents),
		Memo: body.Memo, PaymentMethodID: methodID, IdempotencyKey: key, Applications: apps,
	}, post, nil
}

func validateReceiptReferences(app core.App, company string, input ledger.CustomerReceiptInput, creating bool) error {
	refs := []documentReference{
		{"contact_id", ledger.CollectionContacts, "deleted_at = '' && is_customer = true", input.ContactID},
		{"payment_method_id", "payment_methods", "", input.PaymentMethodID},
	}
	if err := validateDocumentReferences(app, company, nil, refs...); err != nil {
		return err
	}
	if len(input.Applications) == 0 {
		return nil
	}
	contact, err := app.FindFirstRecordByFilter(ledger.CollectionContacts, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": input.ContactID})
	if err != nil {
		return err
	}
	status := " && (status = 'posted' || status = 'partial')"
	if !creating {
		status = " && (status = 'posted' || status = 'partial' || status = 'paid')"
	}
	fields := map[string][]string{}
	for i, application := range input.Applications {
		field := fmt.Sprintf("applications.%d.invoice_id", i)
		invoice, err := app.FindFirstRecordByFilter(ledger.CollectionInvoices,
			"company = {:company} && public_id = {:id} && deleted_at = ''"+status,
			dbx.Params{"company": company, "id": application.InvoiceID})
		if errors.Is(err, sql.ErrNoRows) {
			fields[field] = []string{"The selected " + strings.ReplaceAll(field, "_", " ") + " is invalid."}
			continue
		}
		if err != nil {
			return err
		}
		if invoice.GetString("contact") != contact.Id {
			fields[field] = []string{"Invoice does not belong to the same customer."}
		}
	}
	if len(fields) != 0 {
		return &validationError{fields}
	}
	return nil
}

func requireDepositAccount(app core.App, companyID string, publicID int64, savedRecordID string) error {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": companyID, "id": publicID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return &validationError{map[string][]string{
			"deposit_to_account_id": {"The selected deposit to account id is invalid."},
		}}
	}
	if err != nil {
		return err
	}
	if savedRecordID != "" && rec.Id == savedRecordID {
		return nil
	}
	switch rec.GetString("subtype") {
	case "bank", "undeposited_funds":
		return nil
	default:
		return &validationError{map[string][]string{
			"deposit_to_account_id": {"The selected deposit to account id is invalid."},
		}}
	}
}
