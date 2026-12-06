package apiv1

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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

const creditMemosPath = "/credit-memos"

func registerCreditMemoRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	// Ability-only, matching Laravel's api.ability:credit-memos:* middleware.
	v1.GET(creditMemosPath, resourceRoute(keys, limits, "credit-memos", false, listCreditMemos))
	v1.GET(creditMemosPath+"/{id}", resourceRoute(keys, limits, "credit-memos", false, showCreditMemo))
	v1.POST(creditMemosPath, resourceRoute(keys, limits, "credit-memos", true, storeCreditMemo))
	v1.PUT(creditMemosPath+"/{id}", resourceRoute(keys, limits, "credit-memos", true, updateCreditMemo))
	v1.PATCH(creditMemosPath+"/{id}", resourceRoute(keys, limits, "credit-memos", true, updateCreditMemo))
	v1.POST(creditMemosPath+"/{id}/post", resourceRoute(keys, limits, "credit-memos", true, postCreditMemo))
	v1.POST(creditMemosPath+"/{id}/refund", resourceRoute(keys, limits, "credit-memos", true, refundCreditMemo))
	v1.DELETE(creditMemosPath+"/{id}", resourceRoute(keys, limits, "credit-memos", true, destroyCreditMemo))
}

const creditMemoSelect = `
	SELECT cm.id AS record_id,
	       cm.public_id AS id,
	       cm.credit_memo_no,
	       c.public_id AS contact_id,
	       rep.public_id AS sales_rep_id,
	       cm.credit_memo_date,
	       cm.status,
	       cm.subtotal_cents,
	       cm.tax_cents,
	       cm.total_cents,
	       NULLIF(cm.memo, '') AS memo,
	       cm.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM credit_memos AS cm
	INNER JOIN contacts AS c ON c.id = cm.contact AND c.company = cm.company
	LEFT JOIN contacts AS rep ON rep.id = cm.sales_rep AND rep.company = cm.company
	LEFT JOIN journal_entries AS je ON je.id = cm.journal_entry AND je.company = cm.company
	WHERE cm.company = {:company}
	  AND (cm.deleted_at = '' OR cm.deleted_at IS NULL)
`

type creditMemoLineResource struct {
	ID                 int64   `json:"id"`
	Description        *string `json:"description"`
	Quantity           string  `json:"quantity"`
	UnitPriceCents     int64   `json:"unit_price_cents"`
	AccountID          int64   `json:"account_id"`
	ItemID             *int64  `json:"item_id"`
	TaxCodeID          *int64  `json:"tax_code_id"`
	SecondaryTaxCodeID *int64  `json:"secondary_tax_code_id"`
	LineSubtotalCents  int64   `json:"line_subtotal_cents"`
	LineTaxCents       int64   `json:"line_tax_cents"`
	SecondaryTaxCents  int64   `json:"secondary_tax_cents"`
	LineTotalCents     int64   `json:"line_total_cents"`
}

type creditMemoResource struct {
	ID             int64                    `json:"id"`
	CreditMemoNo   string                   `json:"credit_memo_no"`
	ContactID      int64                    `json:"contact_id"`
	SalesRepID     *int64                   `json:"sales_rep_id"`
	CreditMemoDate string                   `json:"credit_memo_date"`
	Status         string                   `json:"status"`
	SubtotalCents  int64                    `json:"subtotal_cents"`
	TaxCents       int64                    `json:"tax_cents"`
	TotalCents     int64                    `json:"total_cents"`
	Memo           *string                  `json:"memo"`
	PostedAt       *string                  `json:"posted_at"`
	JournalEntryID *int64                   `json:"journal_entry_id"`
	Lines          []creditMemoLineResource `json:"lines"`
	RecordID       string                   `json:"-"`
}

type creditMemoRow struct {
	RecordID       string  `db:"record_id"`
	ID             int64   `db:"id"`
	CreditMemoNo   string  `db:"credit_memo_no"`
	ContactID      int64   `db:"contact_id"`
	SalesRepID     *int64  `db:"sales_rep_id"`
	CreditMemoDate string  `db:"credit_memo_date"`
	Status         string  `db:"status"`
	SubtotalCents  int64   `db:"subtotal_cents"`
	TaxCents       int64   `db:"tax_cents"`
	TotalCents     int64   `db:"total_cents"`
	Memo           *string `db:"memo"`
	PostedAtRaw    string  `db:"posted_at_raw"`
	JournalEntryID *int64  `db:"journal_entry_id"`
}

func (row creditMemoRow) resource(lines []creditMemoLineResource) (creditMemoResource, error) {
	if lines == nil {
		lines = []creditMemoLineResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return creditMemoResource{}, err
	}
	status := row.Status
	if status == "voided" {
		status = "void"
	}
	return creditMemoResource{
		RecordID: row.RecordID, ID: row.ID, CreditMemoNo: row.CreditMemoNo, ContactID: row.ContactID,
		SalesRepID:     row.SalesRepID,
		CreditMemoDate: row.CreditMemoDate, Status: status,
		SubtotalCents: row.SubtotalCents, TaxCents: row.TaxCents, TotalCents: row.TotalCents,
		Memo: row.Memo, PostedAt: postedAt, JournalEntryID: row.JournalEntryID, Lines: lines,
	}, nil
}

func listCreditMemos(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "cm.credit_memo_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "cm.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (cm.credit_memo_no LIKE {:search} OR cm.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]creditMemoRow, 0)
	var resources []creditMemoResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM credit_memos AS cm WHERE cm.company = {:company} AND (cm.deleted_at = '' OR cm.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []creditMemoResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(creditMemoSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"credit_memo_date": "cm.credit_memo_date",
			"credit_memo_no":   "cm.credit_memo_no",
			"total_cents":      "cm.total_cents",
			"id":               "cm.public_id",
		}, "cm.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadCreditMemoLines(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]creditMemoResource, len(rows))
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
		resources = []creditMemoResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := creditMemoByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeCreditMemoWrite(e, true)
	if err != nil {
		return 0, nil, err
	}
	if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
		documentReference{"contact_id", ledger.CollectionContacts, "deleted_at = '' && is_customer = true", input.ContactID},
		documentReference{"sales_rep_id", ledger.CollectionContacts, "deleted_at = '' && is_employee = true", input.SalesRepID}); err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.CreditMemoResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapCreditMemoError(err)
		}
		if post {
			if _, err := service.PostCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, saved.ID); err != nil {
				return mapCreditMemoError(err)
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := creditMemoByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := creditMemoRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result creditMemoResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCreditMemos, existing.Id, func() error {
		input, _, err := decodeCreditMemoWrite(e, false)
		if err != nil {
			return err
		}
		if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
			documentReference{"contact_id", ledger.CollectionContacts, "deleted_at = '' && is_customer = true", input.ContactID},
			documentReference{"sales_rep_id", ledger.CollectionContacts, "deleted_at = '' && is_employee = true", input.SalesRepID}); err != nil {
			return err
		}
		input.ID = id
		if _, err := ledger.NewService(app, policy).SaveCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapCreditMemoError(err)
		}
		result, err = creditMemoByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := creditMemoRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result creditMemoResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCreditMemos, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided credit memo cannot be posted."}
		}
		if _, err := ledger.NewService(app, policy).PostCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapCreditMemoError(err)
		}
		result, err = creditMemoByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := creditMemoRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result creditMemoResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCreditMemos, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Credit memo is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapCreditMemoError(service.DeleteDraftCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapCreditMemoError(err)
		}
		result, err = creditMemoByID(e.Request.Context(), app, tenant.Company.Id, id)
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

func creditMemoByID(ctx context.Context, app core.App, companyID string, id int64) (creditMemoResource, error) {
	var row creditMemoRow
	err := app.DB().NewQuery(creditMemoSelect + " AND cm.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return creditMemoResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return creditMemoResource{}, err
	}
	lines, err := loadCreditMemoLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return creditMemoResource{}, err
	}
	return row.resource(lines[row.RecordID])
}

func creditMemoRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionCreditMemos,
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

type creditMemoLineRow struct {
	ID                int64   `db:"id"`
	CreditMemoID      string  `db:"credit_memo_record_id"`
	Description       *string `db:"description"`
	Quantity          string  `db:"quantity"`
	UnitPriceCents    int64   `db:"unit_price_cents"`
	AccountID         int64   `db:"account_id"`
	LineSubtotalCents int64   `db:"line_subtotal_cents"`
	LineTaxCents      int64   `db:"line_tax_cents"`
	LineTotalCents    int64   `db:"line_total_cents"`
}

func loadCreditMemoLines(ctx context.Context, app core.App, companyID string, memoIDs []string) (map[string][]creditMemoLineResource, error) {
	grouped := map[string][]creditMemoLineResource{}
	if len(memoIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(memoIDs))
	for i, id := range memoIDs {
		key := "cm" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []creditMemoLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.credit_memo AS credit_memo_record_id,
		       NULLIF(l.description, '') AS description,
		       l.quantity,
		       l.unit_price_cents,
		       a.public_id AS account_id,
		       l.line_subtotal_cents,
		       l.line_tax_cents,
		       l.line_total_cents
		FROM credit_memo_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company}
		  AND l.credit_memo IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.CreditMemoID] = append(grouped[row.CreditMemoID], creditMemoLineResource{
			ID: row.ID, Description: row.Description, Quantity: row.Quantity,
			UnitPriceCents: row.UnitPriceCents, AccountID: row.AccountID,
			LineSubtotalCents: row.LineSubtotalCents, LineTaxCents: row.LineTaxCents,
			SecondaryTaxCents: 0, LineTotalCents: row.LineTotalCents,
		})
	}
	return grouped, nil
}

type creditMemoWrite struct {
	Post           *bool                 `json:"post"`
	CreditMemoNo   string                `json:"credit_memo_no"`
	ContactID      int64                 `json:"contact_id"`
	SalesRepID     *int64                `json:"sales_rep_id"`
	CreditMemoDate string                `json:"credit_memo_date"`
	Memo           string                `json:"memo"`
	Lines          []creditMemoLineWrite `json:"lines"`
}

type creditMemoLineWrite struct {
	Description        string          `json:"description"`
	Quantity           json.RawMessage `json:"quantity"`
	UnitPriceCents     json.RawMessage `json:"unit_price_cents"`
	AccountID          int64           `json:"account_id"`
	ItemID             *int64          `json:"item_id"`
	TaxCodeID          *int64          `json:"tax_code_id"`
	SecondaryTaxCodeID *int64          `json:"secondary_tax_code_id"`
}

func decodeCreditMemoWrite(e *core.RequestEvent, creating bool) (ledger.CreditMemoInput, bool, error) {
	var body creditMemoWrite
	if err := decodeDocumentBody(e, &body, "post", "credit_memo_no"); err != nil {
		return ledger.CreditMemoInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid credit memo."},
		}}
	}
	fields := map[string][]string{}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	body.CreditMemoDate = validateDocumentDate(body.CreditMemoDate, "credit_memo_date", true, fields)
	if utf8.RuneCountInString(strings.TrimSpace(body.CreditMemoNo)) > 50 {
		fields["credit_memo_no"] = []string{"The credit memo no field must not be greater than 50 characters."}
	}
	lineFieldError := false
	if len(body.Lines) == 0 {
		fields["lines"] = []string{"The lines field is required."}
		lineFieldError = true
	}
	if len(body.Lines) > 1000 {
		fields["lines"] = []string{"The lines field must not have more than 1000 items."}
		lineFieldError = true
	}
	lines := make([]ledger.DocumentLineInput, 0, len(body.Lines))
	for i, line := range body.Lines {
		prefix := "lines." + strconv.Itoa(i)
		itemID := int64Value(line.ItemID)
		taxID := int64Value(line.TaxCodeID)
		secondaryID := int64Value(line.SecondaryTaxCodeID)
		if line.AccountID < 1 {
			fields[prefix+".account_id"] = []string{"The " + prefix + ".account_id field is required."}
			lineFieldError = true
		}
		qtyText, qtyOK := creditMemoQuantityText(line.Quantity)
		canonical := ""
		if !qtyOK {
			fields[prefix+".quantity"] = []string{ledger.FormatCreditMemoQuantityMessage(prefix+".quantity", "required")}
			lineFieldError = true
		} else {
			var code string
			canonical, code = ledger.CreditMemoQuantity(qtyText, true)
			if code != "" {
				fields[prefix+".quantity"] = []string{ledger.FormatCreditMemoQuantityMessage(prefix+".quantity", code)}
				lineFieldError = true
				canonical = ""
			}
		}
		price := documentLinePrice(line.UnitPriceCents, prefix, 0, fields)
		lineFieldError = lineFieldError || len(fields[prefix+".unit_price_cents"]) > 0
		if utf8.RuneCountInString(line.Description) > 1000 {
			fields[prefix+".description"] = []string{"The description field must not be greater than 1000 characters."}
			lineFieldError = true
		}
		if canonical == "" {
			continue
		}
		lines = append(lines, ledger.DocumentLineInput{
			AccountID: line.AccountID, Description: line.Description,
			Quantity: canonical, UnitPriceCents: price, UseExplicitPrice: true,
			ItemID: itemID, TaxCodeID: taxID, SecondaryTaxCodeID: secondaryID,
		})
	}
	// A malformed line already has a precise field error. The pre-tax subtotal
	// guard matches InvoiceLineRules and runs only when every line parsed.
	if !lineFieldError {
		subtotal, err := ledger.CreditMemoPreTaxSubtotalCents(lines)
		if err != nil || subtotal <= 0 {
			fields["lines"] = []string{ledger.ErrCreditMemoTotal.Error()}
		}
	}
	if len(fields) > 0 {
		return ledger.CreditMemoInput{}, false, &validationError{fields}
	}
	post := creating
	if body.Post != nil {
		post = *body.Post
	}
	var salesRepID int64
	if body.SalesRepID != nil {
		salesRepID = *body.SalesRepID
	}
	return ledger.CreditMemoInput{
		ContactID: body.ContactID, SalesRepID: salesRepID, CreditMemoNo: strings.TrimSpace(body.CreditMemoNo),
		CreditMemoDate: body.CreditMemoDate, Memo: body.Memo, Lines: lines,
	}, post, nil
}

func creditMemoQuantityText(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", true
		}
		return strings.TrimSpace(text), true
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return "", true
	}
	return string(trimmed), true
}

func refundCreditMemo(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := app.FindFirstRecordByFilter(
		ledger.CollectionCreditMemos,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id},
	)
	if err != nil {
		return 0, nil, access.ErrCrossTenantRecord
	}
	if existing.GetString("status") != "posted" {
		return 0, nil, &clientError{http.StatusConflict, "Only a posted credit memo can be refunded."}
	}
	var body struct {
		RefundDate         string `json:"refund_date"`
		ReceiptNo          string `json:"receipt_no"`
		AmountCents        int64  `json:"amount_cents"`
		DepositToAccountID int64  `json:"deposit_to_account_id"`
		PaymentMethodID    *int64 `json:"payment_method_id"`
		Reference          string `json:"reference"`
		Memo               string `json:"memo"`
	}
	if err := decodeBody(e, &body, false); err != nil {
		return 0, nil, &validationError{map[string][]string{"body": {"Submit one valid refund."}}}
	}
	fields := map[string][]string{}
	if strings.TrimSpace(body.RefundDate) == "" {
		fields["refund_date"] = []string{"The refund date field is required."}
	}
	if body.AmountCents < 1 {
		fields["amount_cents"] = []string{"The amount cents field must be at least 1."}
	}
	if body.DepositToAccountID < 1 {
		fields["deposit_to_account_id"] = []string{"The deposit to account id field is required."}
	}
	if msg := refundReceiptNoProblem(app, tenant.Company.Id, body.ReceiptNo); msg != "" {
		fields["receipt_no"] = []string{msg}
	}
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	var methodID int64
	if body.PaymentMethodID != nil {
		methodID = *body.PaymentMethodID
	}
	var result receiptResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCreditMemos, existing.Id, func() error {
		refund, err := ledger.NewService(app, policy).RefundCustomerCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.CustomerRefundInput{
			Method: "card", AmountCents: body.AmountCents, RefundDate: body.RefundDate,
			DepositToAccountID: body.DepositToAccountID, PaymentMethodID: methodID,
			Reference: body.Reference, ReceiptNo: body.ReceiptNo, Memo: body.Memo,
			CreditMemoID: id,
		})
		if err != nil {
			return mapCreditMemoError(err)
		}
		result, err = receiptByID(e.Request.Context(), app, tenant.Company.Id, refund.Receipt.ID)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func mapCreditMemoError(err error) error {
	if err == nil {
		return nil
	}
	if keyed := keyedDocumentValidation(err); keyed != nil {
		return keyed
	}
	switch {
	case errors.Is(err, ledger.ErrCreditMemoTotal):
		return &validationError{map[string][]string{
			"lines": {ledger.ErrCreditMemoTotal.Error()},
		}}
	case errors.Is(err, ledger.ErrDocumentNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return &clientError{http.StatusUnprocessableEntity, "This tax period has already been filed."}
	case errors.Is(err, ledger.ErrJournalConflict):
		return &clientError{http.StatusUnprocessableEntity, "This journal entry has been reconciled and cannot be changed."}
	case errors.Is(err, ledger.ErrDocumentConflict):
		text := "This credit memo conflicts with its current state."
		switch {
		case strings.Contains(err.Error(), "already exists"):
			text = "The credit memo no has already been taken."
		case strings.Contains(err.Error(), "void"):
			text = "A voided credit memo cannot be edited."
		case strings.Contains(err.Error(), "draft"):
			text = "Only a draft credit memo can be edited."
		case strings.Contains(err.Error(), "already"):
			text = "This credit memo is already posted."
		}
		return &clientError{http.StatusConflict, text}
	case errors.Is(err, ledger.ErrInsufficientStock):
		return &clientError{http.StatusUnprocessableEntity, "Insufficient stock to complete this transaction."}
	case errors.Is(err, ledger.ErrInvalidInventory), errors.Is(err, ledger.ErrInventoryConflict):
		return &validationError{map[string][]string{
			"lines": {ledgerDocumentMessage(err)},
		}}
	case errors.Is(err, ledger.ErrInvalidDocument):
		text := ledgerDocumentMessage(err)
		if strings.Contains(text, "refund") || strings.Contains(text, "Refund") || strings.Contains(text, "employee") {
			return &clientError{http.StatusUnprocessableEntity, text}
		}
		return &validationError{map[string][]string{
			"credit_memo": {"The given data was invalid."},
		}}
	case errors.Is(err, access.ErrPermissionDenied):
		return err
	default:
		return err
	}
}
