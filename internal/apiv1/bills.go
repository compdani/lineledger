package apiv1

import (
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

const billsPath = "/bills"

func registerBillRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(billsPath, resourceRoute(keys, limits, "bills", false, listBills))
	v1.GET(billsPath+"/{id}", resourceRoute(keys, limits, "bills", false, showBill))
	v1.POST(billsPath, resourceRoute(keys, limits, "bills", true, storeBill))
	v1.PUT(billsPath+"/{id}", resourceRoute(keys, limits, "bills", true, updateBill))
	v1.PATCH(billsPath+"/{id}", resourceRoute(keys, limits, "bills", true, updateBill))
	v1.POST(billsPath+"/{id}/post", resourceRoute(keys, limits, "bills", true, postBill))
	v1.DELETE(billsPath+"/{id}", resourceRoute(keys, limits, "bills", true, destroyBill))
}

const billSelect = `
	SELECT b.id AS record_id,
	       b.public_id AS id,
	       b.bill_no,
	       b.bill_type,
	       c.public_id AS contact_id,
	       NULLIF(b.vendor_reference, '') AS vendor_reference,
	       b.bill_date,
	       b.due_date,
	       terms.public_id AS terms_id,
	       b.status,
	       b.subtotal_cents,
	       b.tax_cents,
	       b.total_cents,
	       b.amount_paid_cents,
	       b.reconciled_cents,
	       NULLIF(b.memo, '') AS memo,
	       b.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM bills AS b
	INNER JOIN contacts AS c ON c.id = b.contact AND c.company = b.company
	LEFT JOIN payment_terms AS terms ON terms.id = b.terms AND terms.company = b.company
	LEFT JOIN journal_entries AS je ON je.id = b.journal_entry AND je.company = b.company
	WHERE b.company = {:company}
	  AND (b.deleted_at = '' OR b.deleted_at IS NULL)
`

type billLineResource struct {
	ID                 int64   `json:"id"`
	ItemID             *int64  `json:"item_id"`
	AccountID          int64   `json:"account_id"`
	Description        *string `json:"description"`
	Quantity           string  `json:"quantity"`
	UnitPriceCents     int64   `json:"unit_price_cents"`
	TaxCodeID          *int64  `json:"tax_code_id"`
	SecondaryTaxCodeID *int64  `json:"secondary_tax_code_id"`
	LineSubtotalCents  int64   `json:"line_subtotal_cents"`
	LineTaxCents       int64   `json:"line_tax_cents"`
	SecondaryTaxCents  int64   `json:"secondary_tax_cents"`
	LineTotalCents     int64   `json:"line_total_cents"`
}

type billResource struct {
	ID              int64              `json:"id"`
	BillNo          string             `json:"bill_no"`
	BillType        string             `json:"bill_type"`
	ContactID       int64              `json:"contact_id"`
	VendorReference *string            `json:"vendor_reference"`
	BillDate        string             `json:"bill_date"`
	DueDate         string             `json:"due_date"`
	TermsID         *int64             `json:"terms_id"`
	Status          string             `json:"status"`
	SubtotalCents   int64              `json:"subtotal_cents"`
	TaxCents        int64              `json:"tax_cents"`
	TotalCents      int64              `json:"total_cents"`
	AmountPaidCents int64              `json:"amount_paid_cents"`
	Memo            *string            `json:"memo"`
	PostedAt        *string            `json:"posted_at"`
	JournalEntryID  *int64             `json:"journal_entry_id"`
	Lines           []billLineResource `json:"lines"`
	RecordID        string             `json:"-"`
}

type billRow struct {
	RecordID        string  `db:"record_id"`
	ID              int64   `db:"id"`
	BillNo          string  `db:"bill_no"`
	BillType        string  `db:"bill_type"`
	ContactID       int64   `db:"contact_id"`
	VendorReference *string `db:"vendor_reference"`
	BillDate        string  `db:"bill_date"`
	DueDate         string  `db:"due_date"`
	TermsID         *int64  `db:"terms_id"`
	Status          string  `db:"status"`
	SubtotalCents   int64   `db:"subtotal_cents"`
	TaxCents        int64   `db:"tax_cents"`
	TotalCents      int64   `db:"total_cents"`
	AmountPaidCents int64   `db:"amount_paid_cents"`
	ReconciledCents int64   `db:"reconciled_cents"`
	Memo            *string `db:"memo"`
	PostedAtRaw     string  `db:"posted_at_raw"`
	JournalEntryID  *int64  `db:"journal_entry_id"`
}

func (row billRow) resource(lines []billLineResource) (billResource, error) {
	if lines == nil {
		lines = []billLineResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return billResource{}, err
	}
	return billResource{
		RecordID: row.RecordID, ID: row.ID, BillNo: row.BillNo, BillType: apiBillType(row.BillType),
		ContactID: row.ContactID, VendorReference: row.VendorReference, BillDate: row.BillDate,
		DueDate: row.DueDate, TermsID: row.TermsID, Status: apiInvoiceStatus(row.Status),
		SubtotalCents: row.SubtotalCents, TaxCents: row.TaxCents, TotalCents: row.TotalCents,
		AmountPaidCents: row.AmountPaidCents, Memo: row.Memo, PostedAt: postedAt,
		JournalEntryID: row.JournalEntryID, Lines: lines,
	}, nil
}

func listBills(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "b.bill_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "b.status")
	if billType := strings.TrimSpace(query.Get("bill_type")); billType != "" {
		filter.WriteString(" AND b.bill_type = {:bill_type}")
		params["bill_type"] = storedBillType(billType)
		pager.query.Set("bill_type", billType)
	}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (b.bill_no LIKE {:search} OR b.vendor_reference LIKE {:search} OR b.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	return finishBillList(e, app, tenant.Company.Id, pager, params, filter.String(), query)
}

func finishBillList(e *core.RequestEvent, app core.App, companyID string, pager pagination, params dbx.Params, filterSQL string, query interface{ Get(string) string }) (int, any, error) {
	rows := make([]billRow, 0)
	var resources []billResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM bills AS b WHERE b.company = {:company} AND (b.deleted_at = '' OR b.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []billResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(billSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"bill_date":   "b.bill_date",
			"due_date":    "b.due_date",
			"bill_no":     "b.bill_no",
			"total_cents": "b.total_cents",
			"id":          "b.public_id",
		}, "b.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadBillLines(e.Request.Context(), txApp, companyID, ids)
		if err != nil {
			return err
		}
		resources = make([]billResource, len(rows))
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
		resources = []billResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showBill(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := billByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeBill(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeBillWrite(e, "")
	if err != nil {
		return 0, nil, err
	}
	contactFilter := "deleted_at = '' && is_vendor = true"
	if input.BillType == "employee_reimbursement" {
		contactFilter = "deleted_at = '' && is_employee = true"
	}
	if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
		documentReference{"contact_id", ledger.CollectionContacts, contactFilter, input.ContactID},
		documentReference{"terms_id", "payment_terms", "", input.TermsID}); err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.BillResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapLedgerDocumentError(err)
		}
		if post {
			if err := postBillIfDraft(e, txApp, tenant, policy, saved.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := billByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateBill(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result billResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBills, existing.Id, func() error {
		switch existing.GetString("status") {
		case "voided":
			return &clientError{http.StatusConflict, "A voided bill cannot be edited."}
		case "draft", "posted", "partial", "paid":
		default:
			return &clientError{http.StatusConflict, "Only a draft bill can be edited."}
		}
		input, _, err := decodeBillWrite(e, existing.GetString("bill_type"))
		if err != nil {
			return err
		}
		contactFilter := "deleted_at = '' && is_vendor = true"
		if input.BillType == "employee_reimbursement" {
			contactFilter = "deleted_at = '' && is_employee = true"
		}
		if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
			documentReference{"contact_id", ledger.CollectionContacts, contactFilter, input.ContactID},
			documentReference{"terms_id", "payment_terms", "", input.TermsID}); err != nil {
			return err
		}
		input.ID = id
		if _, err := ledger.NewService(app, policy).SaveBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = billByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postBill(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result billResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBills, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided bill cannot be posted."}
		}
		if err := postBillIfDraft(e, app, tenant, policy, id); err != nil {
			return err
		}
		result, err = billByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyBill(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := billRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result billResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceBills, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Bill is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapLedgerDocumentError(service.DeleteDraftBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapLedgerDocumentError(err)
		}
		result, err = billByID(e.Request.Context(), app, tenant.Company.Id, id)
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

func postBillIfDraft(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, id int64) error {
	rec, err := billRecord(app, tenant.Company.Id, id)
	if err != nil {
		return err
	}
	if rec.GetString("status") != "draft" {
		return nil
	}
	_, err = ledger.NewService(app, policy).PostBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return mapLedgerDocumentError(err)
}

func billByID(ctx context.Context, app core.App, companyID string, id int64) (billResource, error) {
	var row billRow
	err := app.DB().NewQuery(billSelect + " AND b.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return billResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return billResource{}, err
	}
	lines, err := loadBillLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return billResource{}, err
	}
	return row.resource(lines[row.RecordID])
}

func billRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionBills, "company = {:company} && public_id = {:id} && deleted_at = ''", dbx.Params{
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

type billLineRow struct {
	ID                 int64   `db:"id"`
	BillID             string  `db:"bill_id"`
	Description        *string `db:"description"`
	Quantity           string  `db:"quantity"`
	UnitPrice          int64   `db:"unit_price_cents"`
	AccountID          int64   `db:"account_id"`
	ItemID             *int64  `db:"item_id"`
	Subtotal           int64   `db:"line_subtotal_cents"`
	Tax                int64   `db:"line_tax_cents"`
	SecondaryTax       int64   `db:"secondary_tax_cents"`
	TaxCodeID          *int64  `db:"tax_code_id"`
	SecondaryTaxCodeID *int64  `db:"secondary_tax_code_id"`
	Total              int64   `db:"line_total_cents"`
}

func loadBillLines(ctx context.Context, app core.App, companyID string, billIDs []string) (map[string][]billLineResource, error) {
	grouped := map[string][]billLineResource{}
	if len(billIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(billIDs))
	for i, id := range billIDs {
		key := "bl" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []billLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id, l.bill AS bill_id, NULLIF(l.description, '') AS description,
		       l.quantity, l.unit_price_cents, a.public_id AS account_id,
		       item.public_id AS item_id,
		       l.line_subtotal_cents, l.line_tax_cents, l.secondary_tax_cents, l.line_total_cents,
		       tax.public_id AS tax_code_id, secondary.public_id AS secondary_tax_code_id
		FROM bill_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN items AS item ON item.id = l.item AND item.company = l.company
		LEFT JOIN tax_codes AS tax ON tax.id = l.tax_code AND tax.company = l.company
		LEFT JOIN tax_codes AS secondary ON secondary.id = l.secondary_tax_code AND secondary.company = l.company
		WHERE l.company = {:company} AND l.bill IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.BillID] = append(grouped[row.BillID], billLineResource{
			ID: row.ID, Description: row.Description, Quantity: formatStoredDocumentQuantity(row.Quantity),
			UnitPriceCents: row.UnitPrice, AccountID: row.AccountID, ItemID: row.ItemID,
			LineSubtotalCents: row.Subtotal, LineTaxCents: row.Tax, LineTotalCents: row.Total,
			TaxCodeID: row.TaxCodeID, SecondaryTaxCodeID: row.SecondaryTaxCodeID, SecondaryTaxCents: row.SecondaryTax,
		})
	}
	return grouped, nil
}

type billLineWrite struct {
	Description        string          `json:"description"`
	Quantity           json.RawMessage `json:"quantity"`
	UnitPriceCents     json.RawMessage `json:"unit_price_cents"`
	AccountID          int64           `json:"account_id"`
	ItemID             *int64          `json:"item_id"`
	TaxCodeID          *int64          `json:"tax_code_id"`
	SecondaryTaxCodeID *int64          `json:"secondary_tax_code_id"`
}

type billWrite struct {
	Post            *bool           `json:"post"`
	BillType        string          `json:"bill_type"`
	BillNo          string          `json:"bill_no"`
	ContactID       int64           `json:"contact_id"`
	VendorReference string          `json:"vendor_reference"`
	BillDate        string          `json:"bill_date"`
	DueDate         string          `json:"due_date"`
	TermsID         *int64          `json:"terms_id"`
	Memo            string          `json:"memo"`
	Lines           []billLineWrite `json:"lines"`
}

func decodeBillWrite(e *core.RequestEvent, existingType string) (ledger.BillInput, bool, error) {
	var body billWrite
	if err := decodeDocumentBody(e, &body, "post", "bill_no", "bill_type"); err != nil {
		return ledger.BillInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid bill."},
		}}
	}
	fields := map[string][]string{}
	billType := existingType
	if billType == "" {
		billType = storedBillType(body.BillType)
	}
	if billType != "vendor" && billType != "employee_reimbursement" {
		fields["bill_type"] = []string{"The selected bill type is invalid."}
	}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	body.BillDate = validateDocumentDate(body.BillDate, "bill_date", true, fields)
	body.DueDate = validateDocumentDate(body.DueDate, "due_date", false, fields)
	if body.BillDate != "" && body.DueDate != "" && body.DueDate < body.BillDate {
		fields["due_date"] = []string{"The due date field must be a date after or equal to bill date."}
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.BillNo)) > 40 {
		fields["bill_no"] = []string{"The bill no field must not be greater than 40 characters."}
	}
	if utf8.RuneCountInString(body.VendorReference) > 100 {
		fields["vendor_reference"] = []string{"The vendor reference field must not be greater than 100 characters."}
	}
	var termsID int64
	if body.TermsID != nil {
		termsID = *body.TermsID
	}
	if len(body.Lines) == 0 {
		fields["lines"] = []string{"The lines field is required."}
	}
	if len(body.Lines) > 1000 {
		fields["lines"] = []string{"The lines field must not have more than 1000 items."}
	}
	lines := make([]ledger.DocumentLineInput, 0, len(body.Lines))
	for i, line := range body.Lines {
		prefix := "lines." + strconv.Itoa(i)
		if line.AccountID < 1 {
			fields[prefix+".account_id"] = []string{"The account id field is required."}
		}
		quantity := positiveDocumentQuantity(line.Quantity, prefix+".quantity", fields)
		price := documentLinePrice(line.UnitPriceCents, prefix, 0, fields)
		var taxCodeID, secondaryTaxCodeID int64
		if line.TaxCodeID != nil {
			taxCodeID = *line.TaxCodeID
		}
		if line.SecondaryTaxCodeID != nil {
			secondaryTaxCodeID = *line.SecondaryTaxCodeID
		}
		var itemID int64
		if line.ItemID != nil {
			itemID = *line.ItemID
		}
		lines = append(lines, ledger.DocumentLineInput{
			AccountID: line.AccountID, Description: line.Description,
			Quantity: quantity, UnitPriceCents: price,
			ItemID: itemID, TaxCodeID: taxCodeID, SecondaryTaxCodeID: secondaryTaxCodeID,
		})
	}
	if len(fields) > 0 {
		return ledger.BillInput{}, false, &validationError{fields}
	}
	key, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return ledger.BillInput{}, false, err
	}
	post := true
	if body.Post != nil {
		post = *body.Post
	}
	return ledger.BillInput{
		ContactID: body.ContactID, BillType: billType, BillNo: strings.TrimSpace(body.BillNo),
		VendorReference: body.VendorReference, BillDate: body.BillDate, DueDate: body.DueDate,
		TermsID: termsID, Memo: body.Memo, IdempotencyKey: key, Lines: lines,
	}, post, nil
}
