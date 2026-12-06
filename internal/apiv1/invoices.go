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

const invoicesPath = "/invoices"

func registerInvoiceRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	// Ability-only, matching Laravel's api.ability:invoices:* middleware.
	v1.GET(invoicesPath, resourceRoute(keys, limits, "invoices", false, listInvoices))
	v1.GET(invoicesPath+"/{id}", resourceRoute(keys, limits, "invoices", false, showInvoice))
	v1.POST(invoicesPath, resourceRoute(keys, limits, "invoices", true, storeInvoice))
	v1.PUT(invoicesPath+"/{id}", resourceRoute(keys, limits, "invoices", true, updateInvoice))
	v1.PATCH(invoicesPath+"/{id}", resourceRoute(keys, limits, "invoices", true, updateInvoice))
	v1.POST(invoicesPath+"/{id}/post", resourceRoute(keys, limits, "invoices", true, postInvoice))
	v1.POST(invoicesPath+"/{id}/refund", resourceRoute(keys, limits, "invoices", true, refundInvoice))
	v1.DELETE(invoicesPath+"/{id}", resourceRoute(keys, limits, "invoices", true, destroyInvoice))
}

const invoiceSelect = `
	SELECT i.id AS record_id,
	       i.public_id AS id,
	       i.invoice_no,
	       c.public_id AS contact_id,
	       rep.public_id AS sales_rep_id,
	       terms.public_id AS terms_id,
	       i.invoice_date,
	       i.due_date,
	       i.status,
	       i.subtotal_cents,
	       i.tax_cents,
	       i.total_cents,
	       i.amount_paid_cents,
	       i.reconciled_cents,
	       NULLIF(i.memo, '') AS memo,
	       NULLIF(i.customer_po, '') AS customer_po,
	       fs.public_id AS form_style_id,
	       so.public_id AS sales_order_id,
	       i.posted_at AS posted_at_raw,
	       je.public_id AS journal_entry_id
	FROM invoices AS i
	INNER JOIN contacts AS c ON c.id = i.contact AND c.company = i.company
	LEFT JOIN contacts AS rep ON rep.id = i.sales_rep AND rep.company = i.company
	LEFT JOIN payment_terms AS terms ON terms.id = i.terms AND terms.company = i.company
	LEFT JOIN form_styles AS fs ON fs.id = i.form_style AND fs.company = i.company
	LEFT JOIN sales_orders AS so ON so.id = i.sales_order AND so.company = i.company
	LEFT JOIN journal_entries AS je ON je.id = i.journal_entry AND je.company = i.company
	WHERE i.company = {:company}
	  AND (i.deleted_at = '' OR i.deleted_at IS NULL)
`

type invoiceLineResource struct {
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

type invoiceResource struct {
	ID              int64                 `json:"id"`
	InvoiceNo       string                `json:"invoice_no"`
	ContactID       int64                 `json:"contact_id"`
	SalesRepID      *int64                `json:"sales_rep_id"`
	SalesOrderID    *int64                `json:"sales_order_id"`
	InvoiceDate     string                `json:"invoice_date"`
	DueDate         string                `json:"due_date"`
	TermsID         *int64                `json:"terms_id"`
	FormStyleID     *int64                `json:"form_style_id"`
	Status          string                `json:"status"`
	SubtotalCents   int64                 `json:"subtotal_cents"`
	TaxCents        int64                 `json:"tax_cents"`
	TotalCents      int64                 `json:"total_cents"`
	AmountPaidCents int64                 `json:"amount_paid_cents"`
	BalanceCents    int64                 `json:"balance_cents"`
	Memo            *string               `json:"memo"`
	CustomerPO      *string               `json:"customer_po"`
	PostedAt        *string               `json:"posted_at"`
	JournalEntryID  *int64                `json:"journal_entry_id"`
	Lines           []invoiceLineResource `json:"lines"`
	RecordID        string                `json:"-"`
}

type invoiceRow struct {
	RecordID        string  `db:"record_id"`
	ID              int64   `db:"id"`
	InvoiceNo       string  `db:"invoice_no"`
	ContactID       int64   `db:"contact_id"`
	SalesRepID      *int64  `db:"sales_rep_id"`
	TermsID         *int64  `db:"terms_id"`
	InvoiceDate     string  `db:"invoice_date"`
	DueDate         string  `db:"due_date"`
	Status          string  `db:"status"`
	SubtotalCents   int64   `db:"subtotal_cents"`
	TaxCents        int64   `db:"tax_cents"`
	TotalCents      int64   `db:"total_cents"`
	AmountPaidCents int64   `db:"amount_paid_cents"`
	ReconciledCents int64   `db:"reconciled_cents"`
	Memo            *string `db:"memo"`
	CustomerPO      *string `db:"customer_po"`
	FormStyleID     *int64  `db:"form_style_id"`
	SalesOrderID    *int64  `db:"sales_order_id"`
	PostedAtRaw     string  `db:"posted_at_raw"`
	JournalEntryID  *int64  `db:"journal_entry_id"`
}

func (row invoiceRow) resource(lines []invoiceLineResource) (invoiceResource, error) {
	if lines == nil {
		lines = []invoiceLineResource{}
	}
	postedAt, err := formatJournalTimestamp(row.PostedAtRaw)
	if err != nil {
		return invoiceResource{}, err
	}
	return invoiceResource{
		RecordID: row.RecordID, ID: row.ID, InvoiceNo: row.InvoiceNo, ContactID: row.ContactID,
		SalesRepID: row.SalesRepID, TermsID: row.TermsID,
		InvoiceDate: row.InvoiceDate, DueDate: row.DueDate, Status: apiInvoiceStatus(row.Status),
		SubtotalCents: row.SubtotalCents, TaxCents: row.TaxCents, TotalCents: row.TotalCents,
		AmountPaidCents: row.AmountPaidCents, BalanceCents: row.TotalCents - row.AmountPaidCents - row.ReconciledCents,
		Memo: row.Memo, CustomerPO: row.CustomerPO, SalesOrderID: row.SalesOrderID,
		FormStyleID: row.FormStyleID,
		PostedAt:    postedAt, JournalEntryID: row.JournalEntryID,
		Lines: lines,
	}, nil
}

func apiInvoiceStatus(stored string) string {
	if stored == "voided" {
		return "void"
	}
	return stored
}

func showInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := invoiceByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func listInvoices(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "i.invoice_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	appendBankingStatusFilter(&filter, params, pager, query, "i.status")
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (i.invoice_no LIKE {:search} OR i.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]invoiceRow, 0)
	var resources []invoiceResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM invoices AS i WHERE i.company = {:company} AND (i.deleted_at = '' OR i.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []invoiceResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(invoiceSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"invoice_date": "i.invoice_date",
			"due_date":     "i.due_date",
			"invoice_no":   "i.invoice_no",
			"total_cents":  "i.total_cents",
			"id":           "i.public_id",
		}, "i.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadInvoiceLines(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]invoiceResource, len(rows))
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
		resources = []invoiceResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func storeInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, post, err := decodeInvoiceWrite(e, true)
	if err != nil {
		return 0, nil, err
	}
	if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
		documentReference{"contact_id", ledger.CollectionContacts, "deleted_at = '' && is_customer = true", input.ContactID},
		documentReference{"sales_rep_id", ledger.CollectionContacts, "deleted_at = '' && is_employee = true", input.SalesRepID},
		documentReference{"terms_id", "payment_terms", "", input.TermsID},
		documentReference{"form_style_id", ledger.CollectionFormStyles, "", int64Value(input.FormStyleID)}); err != nil {
		return 0, nil, err
	}
	// Laravel's ApiController::posting runs create-then-post in one
	// transaction, so a post that fails (locked period, missing control
	// account, ...) also rolls back the document it just saved.
	var saved ledger.InvoiceResult
	if err := app.RunInTransaction(func(txApp core.App) error {
		var err error
		service := ledger.NewService(txApp, policy)
		saved, err = service.SaveInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return mapInvoiceError(err)
		}
		if post {
			if _, err := service.PostInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, saved.ID); err != nil {
				return mapInvoiceError(err)
			}
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	result, err := invoiceByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := invoiceRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result invoiceResource
	err = guardInvoiceWrite(app, tenant.Company.Id, existing.Id, func() error {
		input, _, err := decodeInvoiceWrite(e, false)
		if err != nil {
			return err
		}
		if err := validateDocumentReferences(app, tenant.Company.Id, input.Lines,
			documentReference{"contact_id", ledger.CollectionContacts, "deleted_at = '' && is_customer = true", input.ContactID},
			documentReference{"sales_rep_id", ledger.CollectionContacts, "deleted_at = '' && is_employee = true", input.SalesRepID},
			documentReference{"terms_id", "payment_terms", "", input.TermsID},
			documentReference{"form_style_id", ledger.CollectionFormStyles, "", int64Value(input.FormStyleID)}); err != nil {
			return err
		}
		input.ID = id
		if _, err := ledger.NewService(app, policy).SaveInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, input); err != nil {
			return mapInvoiceError(err)
		}
		result, err = invoiceByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func postInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := invoiceRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result invoiceResource
	err = guardInvoiceWrite(app, tenant.Company.Id, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "A voided invoice cannot be posted."}
		}
		if _, err := ledger.NewService(app, policy).PostInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapInvoiceError(err)
		}
		result, err = invoiceByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func destroyInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := invoiceRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	deletedDraft := false
	var result invoiceResource
	err = guardInvoiceWrite(app, tenant.Company.Id, existing.Id, func() error {
		if existing.GetString("status") == "voided" {
			return &clientError{http.StatusConflict, "Invoice is already voided."}
		}
		if existing.GetString("status") == "draft" {
			deletedDraft = true
			return mapInvoiceError(service.DeleteDraftInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
		}
		if _, err := service.VoidInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return mapInvoiceError(err)
		}
		result, err = invoiceByID(e.Request.Context(), app, tenant.Company.Id, id)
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

func guardInvoiceWrite(app core.App, companyID, recordID string, write func() error) error {
	return editlock.GuardMachineWrite(app, companyID, editlock.ResourceInvoices, recordID, write)
}

func invoiceByID(ctx context.Context, app core.App, companyID string, id int64) (invoiceResource, error) {
	var row invoiceRow
	err := app.DB().NewQuery(invoiceSelect + " AND i.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return invoiceResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return invoiceResource{}, err
	}
	lines, err := loadInvoiceLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return invoiceResource{}, err
	}
	return row.resource(lines[row.RecordID])
}

func invoiceRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionInvoices,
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

type invoiceLineRow struct {
	ID                 int64   `db:"id"`
	InvoiceRecordID    string  `db:"invoice_record_id"`
	Description        *string `db:"description"`
	Quantity           string  `db:"quantity"`
	UnitPriceCents     int64   `db:"unit_price_cents"`
	AccountID          int64   `db:"account_id"`
	ItemID             *int64  `db:"item_id"`
	TaxCodeID          *int64  `db:"tax_code_id"`
	SecondaryTaxCodeID *int64  `db:"secondary_tax_code_id"`
	LineSubtotalCents  int64   `db:"line_subtotal_cents"`
	LineTaxCents       int64   `db:"line_tax_cents"`
	SecondaryTaxCents  int64   `db:"secondary_tax_cents"`
	LineTotalCents     int64   `db:"line_total_cents"`
}

func loadInvoiceLines(ctx context.Context, app core.App, companyID string, invoiceIDs []string) (map[string][]invoiceLineResource, error) {
	grouped := map[string][]invoiceLineResource{}
	if len(invoiceIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(invoiceIDs))
	for i, id := range invoiceIDs {
		key := "inv" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []invoiceLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.invoice AS invoice_record_id,
		       NULLIF(l.description, '') AS description,
		       l.quantity,
		       l.unit_price_cents,
		       a.public_id AS account_id,
		       item.public_id AS item_id,
		       tax.public_id AS tax_code_id,
		       tax2.public_id AS secondary_tax_code_id,
		       l.line_subtotal_cents,
		       l.line_tax_cents,
		       l.secondary_tax_cents,
		       l.line_total_cents
		FROM invoice_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN items AS item ON item.id = l.item AND item.company = l.company
		LEFT JOIN tax_codes AS tax ON tax.id = l.tax_code AND tax.company = l.company
		LEFT JOIN tax_codes AS tax2 ON tax2.id = l.secondary_tax_code AND tax2.company = l.company
		WHERE l.company = {:company}
		  AND l.invoice IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.InvoiceRecordID] = append(grouped[row.InvoiceRecordID], invoiceLineResource{
			ID: row.ID, Description: row.Description, Quantity: formatStoredDocumentQuantity(row.Quantity),
			UnitPriceCents: row.UnitPriceCents, AccountID: row.AccountID,
			ItemID: row.ItemID, TaxCodeID: row.TaxCodeID, SecondaryTaxCodeID: row.SecondaryTaxCodeID,
			LineSubtotalCents: row.LineSubtotalCents, LineTaxCents: row.LineTaxCents,
			SecondaryTaxCents: row.SecondaryTaxCents, LineTotalCents: row.LineTotalCents,
		})
	}
	return grouped, nil
}

type invoiceWrite struct {
	Post        *bool              `json:"post"`
	InvoiceNo   string             `json:"invoice_no"`
	ContactID   int64              `json:"contact_id"`
	SalesRepID  *int64             `json:"sales_rep_id"`
	InvoiceDate string             `json:"invoice_date"`
	DueDate     string             `json:"due_date"`
	TermsID     *int64             `json:"terms_id"`
	FormStyleID *int64             `json:"form_style_id"`
	Memo        string             `json:"memo"`
	CustomerPO  *string            `json:"customer_po"`
	Lines       []invoiceLineWrite `json:"lines"`
}

type invoiceLineWrite struct {
	Description        string          `json:"description"`
	Quantity           json.RawMessage `json:"quantity"`
	UnitPriceCents     json.RawMessage `json:"unit_price_cents"`
	AccountID          int64           `json:"account_id"`
	ItemID             *int64          `json:"item_id"`
	TaxCodeID          *int64          `json:"tax_code_id"`
	SecondaryTaxCodeID *int64          `json:"secondary_tax_code_id"`
}

func decodeInvoiceWrite(e *core.RequestEvent, creating bool) (ledger.InvoiceInput, bool, error) {
	var body invoiceWrite
	if err := decodeDocumentBody(e, &body, "post", "invoice_no"); err != nil {
		return ledger.InvoiceInput{}, false, &validationError{map[string][]string{
			"body": {"Submit one valid invoice."},
		}}
	}
	fields := map[string][]string{}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	body.InvoiceDate = validateDocumentDate(body.InvoiceDate, "invoice_date", true, fields)
	body.DueDate = validateDocumentDate(body.DueDate, "due_date", false, fields)
	if body.InvoiceDate != "" && body.DueDate != "" && body.DueDate < body.InvoiceDate {
		fields["due_date"] = []string{"The due date field must be a date after or equal to invoice date."}
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.InvoiceNo)) > 50 {
		fields["invoice_no"] = []string{"The invoice no field must not be greater than 50 characters."}
	}
	if body.CustomerPO == nil {
		empty := ""
		body.CustomerPO = &empty
	}
	if body.CustomerPO != nil && utf8.RuneCountInString(strings.TrimSpace(*body.CustomerPO)) > 100 {
		fields["customer_po"] = []string{"The customer po field must not be greater than 100 characters."}
	}
	var salesRepID int64
	if body.SalesRepID != nil {
		salesRepID = *body.SalesRepID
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
		itemID := int64Value(line.ItemID)
		taxID := int64Value(line.TaxCodeID)
		secondaryID := int64Value(line.SecondaryTaxCodeID)
		if line.AccountID < 1 {
			fields[prefix+".account_id"] = []string{"The " + prefix + ".account_id field is required."}
		}
		quantity := positiveDocumentQuantity(line.Quantity, prefix+".quantity", fields)
		// Laravel allows a negative invoice line (a discount posted to a
		// contra-revenue account) but keeps the same numeric bounds.
		price := documentLinePrice(line.UnitPriceCents, prefix, -999999999999, fields)
		if utf8.RuneCountInString(line.Description) > 1000 {
			fields[prefix+".description"] = []string{"The description field must not be greater than 1000 characters."}
		}
		lines = append(lines, ledger.DocumentLineInput{
			AccountID: line.AccountID, Description: line.Description,
			Quantity: quantity, UnitPriceCents: price, UseExplicitPrice: true,
			ItemID: itemID, TaxCodeID: taxID, SecondaryTaxCodeID: secondaryID,
		})
	}
	if len(fields) > 0 {
		return ledger.InvoiceInput{}, false, &validationError{fields}
	}
	post := creating
	if body.Post != nil {
		post = *body.Post
	}
	return ledger.InvoiceInput{
		ContactID: body.ContactID, SalesRepID: salesRepID, InvoiceNo: strings.TrimSpace(body.InvoiceNo),
		InvoiceDate: body.InvoiceDate, DueDate: body.DueDate, TermsID: termsID, Memo: body.Memo,
		FormStyleID: body.FormStyleID, CustomerPO: body.CustomerPO, Lines: lines,
	}, post, nil
}

func refundInvoice(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	invoice, err := invoiceRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	status := invoice.GetString("status")
	if status != "posted" && status != "partial" && status != "paid" {
		return 0, nil, &clientError{http.StatusConflict, "Only a posted invoice can issue a refund."}
	}
	var body struct {
		RefundedReceiptID  int64  `json:"refunded_receipt_id"`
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
	if body.RefundedReceiptID < 1 {
		fields["refunded_receipt_id"] = []string{"The refunded receipt id field is required."}
	}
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
	payment, err := app.FindFirstRecordByFilter(
		ledger.CollectionCustomerReceipts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": body.RefundedReceiptID},
	)
	if err != nil {
		return 0, nil, &validationError{map[string][]string{
			"refunded_receipt_id": {"The selected refunded receipt id is invalid."},
		}}
	}
	var methodID int64
	if body.PaymentMethodID != nil {
		methodID = *body.PaymentMethodID
	}
	var result receiptResource
	// Laravel's api.edit_lock middleware guards the route-bound invoice, and
	// the refund also touches the payment: either one being edited is a 423
	// (tests/Feature/Api/V1/RefundInvoiceTest.php).
	err = guardInvoiceWrite(app, tenant.Company.Id, invoice.Id, func() error {
		return editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceCustomerReceipts, payment.Id, func() error {
			refund, err := ledger.NewService(app, policy).RefundCustomerCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.CustomerRefundInput{
				Method: "card", AmountCents: body.AmountCents, RefundDate: body.RefundDate,
				DepositToAccountID: body.DepositToAccountID, PaymentMethodID: methodID,
				Reference: body.Reference, ReceiptNo: body.ReceiptNo, Memo: body.Memo,
				RefundedReceiptID: body.RefundedReceiptID, FromInvoiceID: id,
			})
			if err != nil {
				return mapInvoiceError(err)
			}
			result, err = receiptByID(e.Request.Context(), app, tenant.Company.Id, refund.Receipt.ID)
			return err
		})
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func mapInvoiceError(err error) error {
	if err == nil {
		return nil
	}
	if keyed := keyedDocumentValidation(err); keyed != nil {
		return keyed
	}
	switch {
	case errors.Is(err, ledger.ErrDocumentNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{http.StatusUnprocessableEntity, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return &clientError{http.StatusUnprocessableEntity, "This tax period has already been filed."}
	case errors.Is(err, ledger.ErrJournalConflict):
		return &clientError{http.StatusUnprocessableEntity, "This journal entry has been reconciled and cannot be changed."}
	case errors.Is(err, ledger.ErrDocumentConflict):
		text := "This invoice conflicts with its current state."
		if strings.Contains(err.Error(), "void") {
			text = "A voided invoice cannot be edited."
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
		if strings.Contains(text, "applied") || strings.Contains(text, "refund") || strings.Contains(text, "Refund") || strings.Contains(text, "employee") || strings.Contains(text, "terms") {
			return &clientError{http.StatusUnprocessableEntity, text}
		}
		return &validationError{map[string][]string{
			"invoice": {"The given data was invalid."},
		}}
	default:
		return err
	}
}
