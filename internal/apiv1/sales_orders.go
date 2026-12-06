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

const salesOrdersPath = "/sales-orders"

func registerSalesOrderRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	v1.GET(salesOrdersPath, resourceRoute(keys, limits, "sales-orders", false, listSalesOrders))
	v1.GET(salesOrdersPath+"/{id}", resourceRoute(keys, limits, "sales-orders", false, showSalesOrder))
	v1.POST(salesOrdersPath, resourceRoute(keys, limits, "sales-orders", true, storeSalesOrder))
	v1.PUT(salesOrdersPath+"/{id}", resourceRoute(keys, limits, "sales-orders", true, updateSalesOrder))
	v1.PATCH(salesOrdersPath+"/{id}", resourceRoute(keys, limits, "sales-orders", true, updateSalesOrder))
	v1.POST(salesOrdersPath+"/{id}/fulfill", resourceRoute(keys, limits, "sales-orders", true, fulfillSalesOrder))
	v1.POST(salesOrdersPath+"/{id}/cancel", resourceRoute(keys, limits, "sales-orders", true, cancelSalesOrder))
	v1.DELETE(salesOrdersPath+"/{id}", resourceRoute(keys, limits, "sales-orders", true, destroySalesOrder))
}

const salesOrderSelect = `
	SELECT so.id AS record_id,
	       so.public_id AS id,
	       so.order_no,
	       c.public_id AS contact_id,
	       so.order_date,
	       NULLIF(so.expected_date, '') AS expected_date,
	       terms.public_id AS terms_id,
	       so.status,
	       so.subtotal_cents,
	       so.tax_cents,
	       so.total_cents,
	       NULLIF(so.memo, '') AS memo,
	       NULLIF(so.customer_message, '') AS customer_message
	FROM sales_orders AS so
	INNER JOIN contacts AS c ON c.id = so.contact AND c.company = so.company
	LEFT JOIN payment_terms AS terms ON terms.id = so.terms AND terms.company = so.company
	WHERE so.company = {:company}
	  AND (so.deleted_at = '' OR so.deleted_at IS NULL)
`

type salesOrderLineResource struct {
	ID                 int64   `json:"id"`
	Description        *string `json:"description"`
	QtyOrdered         string  `json:"qty_ordered"`
	QtyInvoiced        string  `json:"qty_invoiced"`
	QtyBackordered     string  `json:"qty_backordered"`
	UnitPriceCents     int64   `json:"unit_price_cents"`
	AccountID          int64   `json:"account_id"`
	ItemID             *int64  `json:"item_id"`
	TaxCodeID          *int64  `json:"tax_code_id"`
	SecondaryTaxCodeID *int64  `json:"secondary_tax_code_id"`
	LineSubtotalCents  int64   `json:"line_subtotal_cents"`
	LineTaxCents       int64   `json:"line_tax_cents"`
	SecondaryTaxCents  int64   `json:"secondary_tax_cents"`
	LineTotalCents     int64   `json:"line_total_cents"`
	RecordID           string  `json:"-"`
	OrderedScaled      int64   `json:"-"`
	InvoicedScaled     int64   `json:"-"`
}

type salesOrderResource struct {
	ID              int64                    `json:"id"`
	OrderNo         string                   `json:"order_no"`
	ContactID       int64                    `json:"contact_id"`
	OrderDate       string                   `json:"order_date"`
	ExpectedDate    *string                  `json:"expected_date"`
	TermsID         *int64                   `json:"terms_id"`
	Status          string                   `json:"status"`
	SubtotalCents   int64                    `json:"subtotal_cents"`
	TaxCents        int64                    `json:"tax_cents"`
	TotalCents      int64                    `json:"total_cents"`
	Memo            *string                  `json:"memo"`
	CustomerMessage *string                  `json:"customer_message"`
	Lines           []salesOrderLineResource `json:"lines"`
	RecordID        string                   `json:"-"`
}

type salesOrderRow struct {
	RecordID        string  `db:"record_id"`
	ID              int64   `db:"id"`
	OrderNo         string  `db:"order_no"`
	ContactID       int64   `db:"contact_id"`
	OrderDate       string  `db:"order_date"`
	ExpectedDate    *string `db:"expected_date"`
	TermsID         *int64  `db:"terms_id"`
	Status          string  `db:"status"`
	SubtotalCents   int64   `db:"subtotal_cents"`
	TaxCents        int64   `db:"tax_cents"`
	TotalCents      int64   `db:"total_cents"`
	Memo            *string `db:"memo"`
	CustomerMessage *string `db:"customer_message"`
}

func (row salesOrderRow) resource(lines []salesOrderLineResource) salesOrderResource {
	if lines == nil {
		lines = []salesOrderLineResource{}
	}
	ordered := make([]int64, len(lines))
	invoiced := make([]int64, len(lines))
	for i := range lines {
		ordered[i] = lines[i].OrderedScaled
		invoiced[i] = lines[i].InvoicedScaled
	}
	return salesOrderResource{
		RecordID: row.RecordID, ID: row.ID, OrderNo: row.OrderNo, ContactID: row.ContactID,
		OrderDate: row.OrderDate, ExpectedDate: row.ExpectedDate, TermsID: row.TermsID,
		Status:        ledger.EffectiveSalesOrderStatus(row.Status, ordered, invoiced),
		SubtotalCents: row.SubtotalCents, TaxCents: row.TaxCents, TotalCents: row.TotalCents,
		Memo: row.Memo, CustomerMessage: row.CustomerMessage, Lines: lines,
	}
}

func listSalesOrders(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	var filter strings.Builder
	params := dbx.Params{"company": tenant.Company.Id}
	appendBankingDateFilters(&filter, params, pager, query, "so.order_date", fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	if status := strings.TrimSpace(query.Get("status")); status != "" {
		filter.WriteString(" AND so.status = {:status}")
		params["status"] = status
		pager.query.Set("status", status)
	}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		filter.WriteString(" AND (so.order_no LIKE {:search} OR so.memo LIKE {:search})")
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
	}
	filterSQL := filter.String()
	rows := make([]salesOrderRow, 0)
	var resources []salesOrderResource
	err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.DB().NewQuery("SELECT COUNT(*) FROM sales_orders AS so WHERE so.company = {:company} AND (so.deleted_at = '' OR so.deleted_at IS NULL)" + filterSQL).
			Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			resources = []salesOrderResource{}
			return nil
		}
		params["limit"] = pager.perPage
		params["offset"] = (pager.page - 1) * pager.perPage
		if err := txApp.DB().NewQuery(salesOrderSelect + filterSQL + " ORDER BY " + bankingSQLSort(query, map[string]string{
			"order_date":    "so.order_date",
			"expected_date": "so.expected_date",
			"order_no":      "so.order_no",
			"total_cents":   "so.total_cents",
			"id":            "so.public_id",
		}, "so.public_id") + " LIMIT {:limit} OFFSET {:offset}").Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
			return err
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].RecordID
		}
		lines, err := loadSalesOrderLines(e.Request.Context(), txApp, tenant.Company.Id, ids)
		if err != nil {
			return err
		}
		resources = make([]salesOrderResource, len(rows))
		for i := range rows {
			resources[i] = rows[i].resource(lines[rows[i].RecordID])
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if resources == nil {
		resources = []salesOrderResource{}
	}
	return http.StatusOK, pager.response(resources, len(resources)), nil
}

func showSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := salesOrderByID(e.Request.Context(), app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func storeSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	input, err := decodeSalesOrderWrite(e)
	if err != nil {
		return 0, nil, err
	}
	saved, err := ledger.NewService(app, policy).SaveSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return 0, nil, mapLedgerDocumentError(err)
	}
	result, err := salesOrderByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: result}, nil
}

func updateSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	return mutateSalesOrder(e, app, tenant, policy, func(id int64) error {
		input, err := decodeSalesOrderWrite(e)
		if err != nil {
			return err
		}
		input.ID = id
		_, err = ledger.NewService(app, policy).SaveSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return mapLedgerDocumentError(err)
	})
}

func cancelSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	return mutateSalesOrder(e, app, tenant, policy, func(id int64) error {
		_, err := ledger.NewService(app, policy).CancelSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		return mapSalesOrderConflict(err)
	})
}

func destroySalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := salesOrderRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceSalesOrders, existing.Id, func() error {
		return mapSalesOrderConflict(ledger.NewService(app, policy).DeleteSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

func fulfillSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := salesOrderRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var invoice invoiceResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceSalesOrders, existing.Id, func() error {
		lines, err := decodeFulfillment(e)
		if err != nil {
			return err
		}
		saved, err := ledger.NewService(app, policy).FulfillSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, lines)
		if err != nil {
			return mapSalesOrderConflict(err)
		}
		invoice, err = invoiceByID(e.Request.Context(), app, tenant.Company.Id, saved.ID)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, envelope{Data: invoice}, nil
}

func mutateSalesOrder(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access, write func(int64) error) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := salesOrderRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	var result salesOrderResource
	err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceSalesOrders, existing.Id, func() error {
		if err := write(id); err != nil {
			return err
		}
		result, err = salesOrderByID(e.Request.Context(), app, tenant.Company.Id, id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: result}, nil
}

func mapSalesOrderConflict(err error) error {
	mapped := mapLedgerDocumentError(err)
	var client *clientError
	if errors.As(mapped, &client) && client.status == http.StatusConflict {
		text := ledgerDocumentMessage(err)
		switch {
		case strings.Contains(text, "already cancelled"):
			client.text = "Sales order is already cancelled."
		case strings.Contains(text, "fully invoiced"):
			client.text = "A fully invoiced sales order cannot be cancelled."
		case strings.Contains(text, "cannot be deleted"):
			client.text = "A sales order with invoices cannot be deleted; cancel it instead."
		case strings.Contains(text, "no longer be edited"):
			client.text = "This sales order can no longer be edited."
		case strings.Contains(text, "cannot be fulfilled"):
			client.text = "This sales order cannot be fulfilled."
		}
	}
	return mapped
}

func salesOrderByID(ctx context.Context, app core.App, companyID string, id int64) (salesOrderResource, error) {
	var row salesOrderRow
	err := app.DB().NewQuery(salesOrderSelect + " AND so.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return salesOrderResource{}, access.ErrCrossTenantRecord
	}
	if err != nil {
		return salesOrderResource{}, err
	}
	lines, err := loadSalesOrderLines(ctx, app, companyID, []string{row.RecordID})
	if err != nil {
		return salesOrderResource{}, err
	}
	return row.resource(lines[row.RecordID]), nil
}

func salesOrderRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionSalesOrders, "company = {:company} && public_id = {:id}", dbx.Params{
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

type salesOrderLineRow struct {
	ID            int64   `db:"id"`
	RecordID      string  `db:"record_id"`
	OrderID       string  `db:"order_id"`
	Description   *string `db:"description"`
	Quantity      string  `db:"quantity"`
	UnitPrice     int64   `db:"unit_price_cents"`
	AccountID     int64   `db:"account_id"`
	ItemID        *int64  `db:"item_id"`
	TaxCodeID     *int64  `db:"tax_code_id"`
	SecondaryID   *int64  `db:"secondary_tax_code_id"`
	Subtotal      int64   `db:"line_subtotal_cents"`
	Tax           int64   `db:"line_tax_cents"`
	SecondaryTax  int64   `db:"secondary_tax_cents"`
	Total         int64   `db:"line_total_cents"`
	InvoicedScale float64 `db:"invoiced_scale"`
}

func loadSalesOrderLines(ctx context.Context, app core.App, companyID string, orderIDs []string) (map[string][]salesOrderLineResource, error) {
	grouped := map[string][]salesOrderLineResource{}
	if len(orderIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(orderIDs))
	for i, id := range orderIDs {
		key := "so" + strconv.Itoa(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	var rows []salesOrderLineRow
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.id AS record_id,
		       l.sales_order AS order_id,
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
		       l.line_total_cents,
		       COALESCE((
		         SELECT SUM(CAST(il.quantity AS REAL) * 10000)
		         FROM invoice_lines AS il
		         INNER JOIN invoices AS i ON i.id = il.invoice AND i.company = il.company
		         WHERE il.sales_order_line = l.id
		           AND i.status != 'voided'
		           AND (i.deleted_at = '' OR i.deleted_at IS NULL)
		       ), 0) AS invoiced_scale
		FROM sales_order_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN items AS item ON item.id = l.item AND item.company = l.company
		LEFT JOIN tax_codes AS tax ON tax.id = l.tax_code AND tax.company = l.company
		LEFT JOIN tax_codes AS tax2 ON tax2.id = l.secondary_tax_code AND tax2.company = l.company
		WHERE l.company = {:company}
		  AND l.sales_order IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		ordered, _ := ledger.ScaleQuantity(row.Quantity)
		invoiced := int64(row.InvoicedScale + 0.5)
		if invoiced < 0 {
			invoiced = 0
		}
		back := ordered - invoiced
		if back < 0 {
			back = 0
		}
		grouped[row.OrderID] = append(grouped[row.OrderID], salesOrderLineResource{
			ID: row.ID, Description: row.Description, QtyOrdered: row.Quantity,
			QtyInvoiced: ledger.FormatQuantity(invoiced), QtyBackordered: ledger.FormatQuantity(back),
			UnitPriceCents: row.UnitPrice, AccountID: row.AccountID,
			ItemID: row.ItemID, TaxCodeID: row.TaxCodeID, SecondaryTaxCodeID: row.SecondaryID,
			LineSubtotalCents: row.Subtotal, LineTaxCents: row.Tax, SecondaryTaxCents: row.SecondaryTax, LineTotalCents: row.Total,
			RecordID: row.RecordID, OrderedScaled: ordered, InvoicedScaled: invoiced,
		})
	}
	return grouped, nil
}

type salesOrderLineWrite struct {
	Description        string          `json:"description"`
	Quantity           json.RawMessage `json:"quantity"`
	UnitPriceCents     json.RawMessage `json:"unit_price_cents"`
	AccountID          int64           `json:"account_id"`
	ItemID             *int64          `json:"item_id"`
	TaxCodeID          *int64          `json:"tax_code_id"`
	SecondaryTaxCodeID *int64          `json:"secondary_tax_code_id"`
}

type salesOrderWrite struct {
	ContactID       int64                 `json:"contact_id"`
	OrderDate       string                `json:"order_date"`
	ExpectedDate    string                `json:"expected_date"`
	TermsID         *int64                `json:"terms_id"`
	Memo            string                `json:"memo"`
	CustomerMessage string                `json:"customer_message"`
	Lines           []salesOrderLineWrite `json:"lines"`
}

func decodeSalesOrderWrite(e *core.RequestEvent) (ledger.SalesOrderInput, error) {
	var body salesOrderWrite
	if err := decodeBody(e, &body, false); err != nil {
		return ledger.SalesOrderInput{}, &validationError{map[string][]string{
			"body": {"Submit one valid sales order."},
		}}
	}
	fields := map[string][]string{}
	if body.ContactID < 1 {
		fields["contact_id"] = []string{"The contact id field is required."}
	}
	body.OrderDate = validateDocumentDate(body.OrderDate, "order_date", true, fields)
	body.ExpectedDate = validateDocumentDate(body.ExpectedDate, "expected_date", false, fields)
	if body.OrderDate != "" && body.ExpectedDate != "" && body.ExpectedDate < body.OrderDate {
		fields["expected_date"] = []string{"The expected date field must be a date after or equal to order date."}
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
	lines := make([]ledger.SalesOrderLineInput, 0, len(body.Lines))
	for i, line := range body.Lines {
		prefix := "lines." + strconv.Itoa(i)
		if line.AccountID < 1 {
			fields[prefix+".account_id"] = []string{"The account id field is required."}
		}
		quantity := positiveDocumentQuantity(line.Quantity, prefix+".quantity", fields)
		price := documentLinePrice(line.UnitPriceCents, prefix, 0, fields)
		if utf8.RuneCountInString(line.Description) > 1000 {
			fields[prefix+".description"] = []string{"The description field must not be greater than 1000 characters."}
		}
		var itemID, taxID, secondaryID int64
		if line.ItemID != nil {
			itemID = *line.ItemID
		}
		if line.TaxCodeID != nil {
			taxID = *line.TaxCodeID
		}
		if line.SecondaryTaxCodeID != nil {
			secondaryID = *line.SecondaryTaxCodeID
		}
		lines = append(lines, ledger.SalesOrderLineInput{
			AccountID: line.AccountID, Description: line.Description,
			Quantity: quantity, UnitPriceCents: price,
			ItemID: itemID, TaxCodeID: taxID, SecondaryTaxCodeID: secondaryID,
		})
	}
	if len(fields) > 0 {
		return ledger.SalesOrderInput{}, &validationError{fields}
	}
	key, err := optionalIdempotencyKey(e.Request)
	if err != nil {
		return ledger.SalesOrderInput{}, err
	}
	return ledger.SalesOrderInput{
		ContactID: body.ContactID, OrderDate: body.OrderDate, ExpectedDate: body.ExpectedDate,
		TermsID: termsID, Memo: body.Memo, CustomerMessage: body.CustomerMessage, IdempotencyKey: key, Lines: lines,
	}, nil
}

func decodeFulfillment(e *core.RequestEvent) ([]ledger.SalesOrderFulfillment, error) {
	var body struct {
		Lines map[string]json.RawMessage `json:"lines"`
	}
	if err := decodeBody(e, &body, false); err != nil || len(body.Lines) == 0 {
		return nil, &validationError{map[string][]string{
			"lines": {"The lines field is required."},
		}}
	}
	out := make([]ledger.SalesOrderFulfillment, 0, len(body.Lines))
	fields := map[string][]string{}
	for key, raw := range body.Lines {
		id, err := strconv.ParseInt(key, 10, 64)
		text := strings.Trim(string(raw), `"`)
		if err != nil || id < 1 || strings.TrimSpace(text) == "" || text == "null" {
			fields["lines."+key] = []string{"The quantity must be greater than 0."}
			continue
		}
		out = append(out, ledger.SalesOrderFulfillment{LineID: id, Quantity: text})
	}
	if len(fields) > 0 {
		return nil, &validationError{fields}
	}
	return out, nil
}
