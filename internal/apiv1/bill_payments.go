package apiv1

import (
	"context"
	"database/sql"
	"errors"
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

const billPaymentsPath = "/bill-payments"

func registerBillPaymentRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(billPaymentsPath, resourceRoute(keys, limits, "bill-payments", false, listBillPayments))
	v1.GET(billPaymentsPath+"/{id}", resourceRoute(keys, limits, "bill-payments", false, showBillPayment))
	v1.POST(billPaymentsPath, resourceRoute(keys, limits, "bill-payments", true, storeBillPayment))
	v1.PUT(billPaymentsPath+"/{id}", resourceRoute(keys, limits, "bill-payments", true, updateBillPayment))
	v1.PATCH(billPaymentsPath+"/{id}", resourceRoute(keys, limits, "bill-payments", true, updateBillPayment))
	v1.POST(billPaymentsPath+"/{id}/post", resourceRoute(keys, limits, "bill-payments", true, postBillPayment))
	v1.DELETE(billPaymentsPath+"/{id}", resourceRoute(keys, limits, "bill-payments", true, destroyBillPayment))
}

const billPaymentSelect = `
	SELECT p.id AS record_id,
	       p.public_id AS id,
	       p.payment_no,
	       p.payment_type,
	       c.public_id AS contact_id,
	       p.payment_date,
	       a.public_id AS paid_from_account_id,
	       pm.public_id AS payment_method_id,
	       NULLIF(p.reference, '') AS reference,
	       p.amount_cents,
	       p.currency_code,
	       p.fx_rate,
	       p.funding_currency_code,
	       p.funding_amount_cents,
	       p.funding_fx_rate,
	       p.home_amount_cents,
	       NULLIF(p.memo, '') AS memo,
	       p.status,
	       p.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM bill_payments AS p
	INNER JOIN contacts AS c ON c.id = p.contact AND c.company = p.company
	INNER JOIN accounts AS a ON a.id = p.paid_from_account AND a.company = p.company
	LEFT JOIN payment_methods AS pm ON pm.id = p.payment_method AND pm.company = p.company
	LEFT JOIN journal_entries AS je ON je.id = p.journal_entry AND je.company = p.company
	WHERE p.company = {:company}
	  AND (p.deleted_at = '' OR p.deleted_at IS NULL)
`

type billPaymentApplicationResource struct {
	ID          int64 `json:"id"`
	BillID      int64 `json:"bill_id"`
	AmountCents int64 `json:"amount_cents"`
}

type billPaymentResource struct {
	ID                  int64                            `json:"id"`
	PaymentNo           string                           `json:"payment_no"`
	PaymentType         string                           `json:"payment_type"`
	ContactID           int64                            `json:"contact_id"`
	PaymentDate         string                           `json:"payment_date"`
	PaidFromAccount     int64                            `json:"paid_from_account_id"`
	PaymentMethodID     *int64                           `json:"payment_method_id"`
	Reference           *string                          `json:"reference"`
	AmountCents         int64                            `json:"amount_cents"`
	Memo                *string                          `json:"memo"`
	Status              string                           `json:"status"`
	PostedAt            *string                          `json:"posted_at"`
	JournalEntryID      *int64                           `json:"journal_entry_id"`
	Applications        []billPaymentApplicationResource `json:"applications"`
	RecordID            string                           `json:"-"`
	CurrencyCode        string                           `json:"currency_code,omitempty"`
	FXRate              string                           `json:"fx_rate,omitempty"`
	FundingCurrencyCode string                           `json:"funding_currency_code,omitempty"`
	FundingAmountCents  int64                            `json:"funding_amount_cents,omitzero"`
	FundingFXRate       string                           `json:"funding_fx_rate,omitempty"`
	HomeAmountCents     int64                            `json:"home_amount_cents,omitzero"`
}

type billPaymentRow struct {
	RecordID            string  `db:"record_id"`
	ID                  int64   `db:"id"`
	PaymentNo           string  `db:"payment_no"`
	PaymentType         string  `db:"payment_type"`
	ContactID           int64   `db:"contact_id"`
	PaymentDate         string  `db:"payment_date"`
	PaidFromAccount     int64   `db:"paid_from_account_id"`
	PaymentMethodID     *int64  `db:"payment_method_id"`
	Reference           *string `db:"reference"`
	AmountCents         int64   `db:"amount_cents"`
	Memo                *string `db:"memo"`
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

func (row billPaymentRow) resource(apps []billPaymentApplicationResource, homeCurrency string) (billPaymentResource, error) {
	if apps == nil {
		apps = []billPaymentApplicationResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return billPaymentResource{}, err
	}
	// The FX memo is additive to the Laravel resource and only carries
	// information on a foreign-currency document; omit it on a home payment.
	resource := billPaymentResource{
		RecordID: row.RecordID, ID: row.ID, PaymentNo: row.PaymentNo, PaymentType: apiBillType(row.PaymentType),
		ContactID: row.ContactID, PaymentDate: row.PaymentDate, PaidFromAccount: row.PaidFromAccount,
		PaymentMethodID: row.PaymentMethodID, Reference: row.Reference, AmountCents: row.AmountCents,
		Memo: row.Memo, Status: apiInvoiceStatus(row.Status), PostedAt: postedAt,
		JournalEntryID: row.JournalEntryID, Applications: apps,
	}
	if documentIsForeign(row.CurrencyCode, homeCurrency) {
		resource.CurrencyCode, resource.FXRate, resource.HomeAmountCents = row.CurrencyCode, row.FXRate, row.HomeAmountCents
	}
	if documentIsForeign(row.FundingCurrencyCode, homeCurrency) {
		resource.FundingCurrencyCode, resource.FundingAmountCents, resource.FundingFXRate = row.FundingCurrencyCode, row.FundingAmountCents, row.FundingFXRate
	}
	return resource, nil
}

func listBillPayments(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "p.payment_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "p.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (p.payment_no LIKE {:search} OR p.reference LIKE {:search} OR p.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]billPaymentRow, 0)
	var resources []billPaymentResource
	err := app.RunInTransaction(func(txApp core.App) error {
		countSQL := "SELECT COUNT(*) FROM bill_payments AS p WHERE p.company = {:company} AND (p.deleted_at = '' OR p.deleted_at IS NULL)" + filterSQL
		if err := txApp.DB().NewQuery(countSQL).Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []billPaymentResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		listSQL := billPaymentSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"payment_date": "p.payment_date",
			"payment_no":   "p.payment_no",
			"amount_cents": "p.amount_cents",
			"id":           "p.public_id",
		}, "p.public_id") + " LIMIT {:limit} OFFSET {:offset}"
		if err := txApp.DB().NewQuery(listSQL).Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		apps, err := loadBillPaymentApplications(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]billPaymentResource, len(rows))
		for i := range rows {
			resources[i], err = rows[i].resource(apps[rows[i].RecordID], tenant.Company.GetString("currency_code"))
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
		resources = []billPaymentResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showBillPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := billPaymentByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeBillPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeBillPaymentWrite(e, "")
	if err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.BillPaymentResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapLedgerDocumentError(err)
		}
		if post {
			if err := postBillPaymentIfDraft(e, txApp, tenant, policy, saved.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := billPaymentByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateBillPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billPaymentRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result billPaymentResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBillPayments, existing.Id, func() error {
		switch existing.GetString("status") {
		case "voided":
			return &clientError{http.StatusConflict, "A voided payment cannot be edited."}
		case "draft", "posted":
		default:
			return &clientError{http.StatusConflict, "Only a draft payment can be edited."}
		}
		input, _, err := decodeBillPaymentWrite(e, existing.GetString("payment_type"))
		if err != nil {
			return err
		}
		input.ID = id
		if _, err := ledger.NewService(app, policy).SaveBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = billPaymentByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postBillPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billPaymentRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result billPaymentResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBillPayments, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided payment cannot be posted."}
		}
		if err := postBillPaymentIfDraft(e, app, tenant, policy, id); err != nil {
			return err
		}
		result, err = billPaymentByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyBillPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billPaymentRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result billPaymentResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBillPayments, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Payment is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapLedgerDocumentError(service.DeleteDraftBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = billPaymentByID(e.Request.Context(), app, tenant.Company.Id, id)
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

func postBillPaymentIfDraft(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, id int64) error {
	rec, err := billPaymentRecord(app, tenant.Company.Id, id)
	if err != nil {
		return err
	}
	if rec.GetString("status") != "draft" {
		return nil
	}
	_, err = ledger.NewService(app, policy).PostBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return mapLedgerDocumentError(err)
}

func billPaymentByID(ctx context.Context, app core.App, companyID string, id int64) (billPaymentResource, error) {
	var row billPaymentRow
	err := app.DB().NewQuery(billPaymentSelect + " AND p.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return billPaymentResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return billPaymentResource{}, err
	}
	apps, err := loadBillPaymentApplications(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return billPaymentResource{}, err
	}
	return row.resource(apps[row.RecordID], companyCurrency(app, companyID))
}

func billPaymentRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionBillPayments, "company = {:company} && public_id = {:id} && deleted_at = ''", dbx.Params{
		"company": companyID, "id": id,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, access.ErrCrossTenantRecord
		}
		return nil, err
	}
	return rec, nil
}

type billPaymentAppRow struct {
	ID          int64  `db:"id"`
	PaymentID   string `db:"payment_id"`
	BillID      int64  `db:"bill_id"`
	AmountCents int64  `db:"amount_cents"`
}

func loadBillPaymentApplications(ctx context.Context, app core.App, companyID string, paymentIDs []string) (map[string][]billPaymentApplicationResource, error) {
	grouped := map[string][]billPaymentApplicationResource{}
	if len(paymentIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(paymentIDs))
	for i, id := range paymentIDs {
		key := "bp" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []billPaymentAppRow
	err := app.DB().NewQuery(`
		SELECT a.public_id AS id, a.bill_payment AS payment_id, b.public_id AS bill_id, a.amount_cents
		FROM bill_payment_applications AS a
		INNER JOIN bills AS b ON b.id = a.bill AND b.company = a.company
		WHERE a.company = {:company} AND a.bill_payment IN (` + strings.Join(holders, ", ") + `)
		ORDER BY a.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.PaymentID] = append(grouped[row.PaymentID], billPaymentApplicationResource{
			ID: row.ID, BillID: row.BillID, AmountCents: row.AmountCents,
		})
	}
	return grouped, nil
}

type billPaymentAppWrite struct {
	BillID      int64 `json:"bill_id"`
	AmountCents int64 `json:"amount_cents"`
}

type billPaymentWrite struct {
	Post               *bool                 `json:"post"`
	PaymentType        string                `json:"payment_type"`
	PaymentNo          string                `json:"payment_no"`
	ContactID          int64                 `json:"contact_id"`
	PaymentDate        string                `json:"payment_date"`
	PaidFromAccount    int64                 `json:"paid_from_account_id"`
	PaymentMethodID    *int64                `json:"payment_method_id"`
	Reference          string                `json:"reference"`
	AmountCents        int64                 `json:"amount_cents"`
	Memo               string                `json:"memo"`
	Applications       []billPaymentAppWrite `json:"applications"`
	CurrencyCode       string                `json:"currency_code"`
	FXRate             string                `json:"fx_rate"`
	FundingAmountCents int64                 `json:"funding_amount_cents"`
}

func decodeBillPaymentWrite(e *core.RequestEvent, existingType string) (ledger.BillPaymentInput, bool, error) {
	var body billPaymentWrite
	if err := decodeDocumentBody(e, &body, "post", "payment_no", "payment_type"); err != nil {
		return ledger.BillPaymentInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid bill payment."},
		}}
	}
	fields := map[string][]string{}
	payType := existingType
	if payType == "" {
		payType = storedBillType(body.PaymentType)
	}
	if payType != "vendor" && payType != "employee_reimbursement" {
		fields["payment_type"] = []string{"The selected payment type is invalid."}
	}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	if strings.TrimSpace(body.PaymentDate) == "" {
		fields["payment_date"] = []string{"The payment date field is required."}
	}
	if body.PaidFromAccount < 1 {
		fields["paid_from_account_id"] = []string{"The paid from account id field is required."}
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.PaymentNo)) > 40 {
		fields["payment_no"] = []string{"The payment no field must not be greater than 40 characters."}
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
	apps := make([]ledger.BillPaymentApplicationInput, 0, len(body.Applications))
	for i, app := range body.Applications {
		prefix := "applications." + strconv.Itoa(i)
		if app.BillID < 1 {
			fields[prefix+".bill_id"] = []string{"The bill id field is required."}
		}
		if app.AmountCents < 1 {
			fields[prefix+".amount_cents"] = []string{"The amount cents field must be at least 1."}
		}
		applied += app.AmountCents
		apps = append(apps, ledger.BillPaymentApplicationInput{BillID: app.BillID, AmountCents: ledger.Cents(app.AmountCents)})
	}
	if applied > body.AmountCents && body.AmountCents > 0 {
		fields["applications"] = []string{"Sum of application amounts cannot exceed the payment amount."}
	}
	if len(fields) > 0 {
		return ledger.BillPaymentInput{}, false, &validationError{fields}
	}
	key, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return ledger.BillPaymentInput{}, false, err
	}
	post := true
	if body.Post != nil {
		post = *body.Post
	}
	methodID := int64(0)
	if body.PaymentMethodID != nil {
		methodID = *body.PaymentMethodID
	}
	return ledger.BillPaymentInput{
		CurrencyCode: body.CurrencyCode, FXRate: body.FXRate, FundingAmountCents: ledger.Cents(body.FundingAmountCents),
		ContactID: body.ContactID, PaymentType: payType, PaymentNo: strings.TrimSpace(body.PaymentNo),
		PaymentDate: body.PaymentDate, PaidFromAccountID: body.PaidFromAccount, Reference: body.Reference,
		AmountCents: ledger.Cents(body.AmountCents), Memo: body.Memo, PaymentMethodID: methodID,
		IdempotencyKey: key, Applications: apps,
	}, post, nil
}
