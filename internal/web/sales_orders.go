package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterSalesOrderRoutes mounts the staff sales-order screens. Sales orders
// never post; fulfilment creates a draft invoice through the existing ledger
// service, and the effective status is calculated from the live invoiced
// quantity on every read.
func RegisterSalesOrderRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/sales-orders"

	r.GET(base, func(e *core.RequestEvent) error {
		return listStaffSalesOrders(e, policy)
	})
	r.GET(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested sales order wasn't found.", nil)
		}
		result, err := loadStaffSalesOrder(e.App, tenant.Company.Id, id)
		if err != nil {
			return staffSalesOrderError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.SalesOrderInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit one valid sales order without a body ID.", nil)
		}
		saved, err := service.SaveSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return staffSalesOrderError(e, err)
		}
		result, err := loadStaffSalesOrder(e.App, tenant.Company.Id, saved.ID)
		if err != nil {
			return staffSalesOrderError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.PUT(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested sales order wasn't found.", nil)
		}
		var input ledger.SalesOrderInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit one valid sales order without a body ID.", nil)
		}
		input.ID = id
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionSalesOrders, id,
			func(s *ledger.Service) error {
				_, err := s.SaveSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
				return err
			},
			func(app core.App) (any, error) { return loadStaffSalesOrder(app, tenant.Company.Id, id) },
		)
	})
	r.DELETE(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested sales order wasn't found.", nil)
		}
		return deleteStaffBankingDocument(e, policy, tenant, ledger.CollectionSalesOrders, id,
			func(s *ledger.Service) error {
				return s.DeleteSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
	})
	r.POST(base+"/{id}/fulfill", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested sales order wasn't found.", nil)
		}
		var payload struct {
			Lines []struct {
				LineID   int64  `json:"line_id"`
				Quantity string `json:"quantity"`
			} `json:"lines"`
		}
		if err := decodeStrictJSON(e, &payload); err != nil {
			return err
		}
		lines := make([]ledger.SalesOrderFulfillment, 0, len(payload.Lines))
		for _, line := range payload.Lines {
			lines = append(lines, ledger.SalesOrderFulfillment{LineID: line.LineID, Quantity: line.Quantity})
		}
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionSalesOrders, id,
			func(s *ledger.Service) error {
				_, err := s.FulfillSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, lines)
				return err
			},
			func(app core.App) (any, error) { return loadStaffSalesOrder(app, tenant.Company.Id, id) },
		)
	})
	r.POST(base+"/{id}/cancel", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested sales order wasn't found.", nil)
		}
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionSalesOrders, id,
			func(s *ledger.Service) error {
				_, err := s.CancelSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
				return err
			},
			func(app core.App) (any, error) { return loadStaffSalesOrder(app, tenant.Company.Id, id) },
		)
	})
}

type staffSalesOrderInvoice struct {
	ID          int64  `json:"id"`
	InvoiceNo   string `json:"invoice_no"`
	InvoiceDate string `json:"invoice_date"`
	TotalCents  int64  `json:"total_cents"`
	Status      string `json:"status"`
}

type staffSalesOrderLine struct {
	ID                 int64  `json:"id"`
	AccountID          int64  `json:"account_id"`
	ItemID             int64  `json:"item_id,omitempty"`
	Description        string `json:"description"`
	ServiceDate        string `json:"service_date,omitempty"`
	Quantity           string `json:"quantity"`
	QtyInvoiced        string `json:"qty_invoiced"`
	QtyBackordered     string `json:"qty_backordered"`
	UnitPriceCents     int64  `json:"unit_price_cents"`
	LineDiscountCents  int64  `json:"line_discount_cents"`
	LineDiscountPct    string `json:"line_discount_pct"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineSubtotalCents  int64  `json:"line_subtotal_cents"`
	LineTaxCents       int64  `json:"line_tax_cents"`
	SecondaryTaxCents  int64  `json:"secondary_tax_cents"`
	LineTotalCents     int64  `json:"line_total_cents"`
}

type staffSalesOrderSummary struct {
	ID              int64  `json:"id"`
	RecordID        string `json:"record_id"`
	OrderNo         string `json:"order_no"`
	ContactID       int64  `json:"contact_id"`
	ContactName     string `json:"contact_name"`
	OrderDate       string `json:"order_date"`
	ExpectedDate    string `json:"expected_date"`
	TermsID         int64  `json:"terms_id,omitempty"`
	TermsName       string `json:"terms_name,omitempty"`
	SalesRepID      int64  `json:"sales_rep_id,omitempty"`
	SalesRepName    string `json:"sales_rep_name,omitempty"`
	Status          string `json:"status"`
	StoredStatus    string `json:"stored_status"`
	SubtotalCents   int64  `json:"subtotal_cents"`
	TaxCents        int64  `json:"tax_cents"`
	TotalCents      int64  `json:"total_cents"`
	Memo            string `json:"memo"`
	CustomerMessage string `json:"customer_message"`
	CustomerPO      string `json:"customer_po,omitempty"`
	ShipDate        string `json:"ship_date,omitempty"`
	ShipVia         string `json:"ship_via,omitempty"`
	FOB             string `json:"fob,omitempty"`
	TrackingNo      string `json:"tracking_no,omitempty"`
	Updated         string `json:"updated"`
}

type staffSalesOrderDetail struct {
	staffSalesOrderSummary
	Lines    []staffSalesOrderLine    `json:"lines"`
	Invoices []staffSalesOrderInvoice `json:"invoices"`
}

type staffSalesOrderRow struct {
	RecordID        string `db:"record_id"`
	ID              int64  `db:"id"`
	OrderNo         string `db:"order_no"`
	ContactID       int64  `db:"contact_id"`
	ContactName     string `db:"contact_name"`
	OrderDate       string `db:"order_date"`
	ExpectedDate    string `db:"expected_date"`
	TermsID         int64  `db:"terms_id"`
	TermsName       string `db:"terms_name"`
	SalesRepID      int64  `db:"sales_rep_id"`
	SalesRepName    string `db:"sales_rep_name"`
	StoredStatus    string `db:"stored_status"`
	SubtotalCents   int64  `db:"subtotal_cents"`
	TaxCents        int64  `db:"tax_cents"`
	TotalCents      int64  `db:"total_cents"`
	Memo            string `db:"memo"`
	CustomerMessage string `db:"customer_message"`
	CustomerPO      string `db:"customer_po"`
	ShipDate        string `db:"ship_date"`
	ShipVia         string `db:"ship_via"`
	FOB             string `db:"fob"`
	TrackingNo      string `db:"tracking_no"`
	Updated         string `db:"updated"`
}

const staffSalesOrderSelect = `
	SELECT so.id AS record_id,
	       so.public_id AS id,
	       so.order_no,
	       c.public_id AS contact_id,
	       c.display_name AS contact_name,
	       so.order_date,
	       COALESCE(so.expected_date, '') AS expected_date,
	       COALESCE(terms.public_id, 0) AS terms_id,
	       COALESCE(terms.name, '') AS terms_name,
	       COALESCE(rep.public_id, 0) AS sales_rep_id,
	       COALESCE(rep.display_name, '') AS sales_rep_name,
	       so.status AS stored_status,
	       so.subtotal_cents,
	       so.tax_cents,
	       so.total_cents,
	       COALESCE(so.memo, '') AS memo,
	       COALESCE(so.customer_message, '') AS customer_message,
	       COALESCE(so.customer_po, '') AS customer_po,
	       COALESCE(so.ship_date, '') AS ship_date,
	       COALESCE(so.ship_via, '') AS ship_via,
	       COALESCE(so.fob, '') AS fob,
	       COALESCE(so.tracking_no, '') AS tracking_no,
	       so.updated
	FROM sales_orders AS so
	INNER JOIN contacts AS c ON c.id = so.contact AND c.company = so.company
	LEFT JOIN payment_terms AS terms ON terms.id = so.terms AND terms.company = so.company
	LEFT JOIN contacts AS rep ON rep.id = so.sales_rep AND rep.company = so.company
	WHERE so.company = {:company}
	  AND (so.deleted_at = '' OR so.deleted_at IS NULL)
`

func listStaffSalesOrders(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	rows := make([]staffSalesOrderRow, 0)
	if err := e.App.DB().NewQuery(staffSalesOrderSelect + ` ORDER BY so.order_date DESC, so.public_id DESC`).
		Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(e.Request.Context()).All(&rows); err != nil {
		return staffSalesOrderError(e, err)
	}
	recordIDs := make([]string, len(rows))
	for i := range rows {
		recordIDs[i] = rows[i].RecordID
	}
	lines, err := loadStaffSalesOrderLines(e.App, tenant.Company.Id, recordIDs)
	if err != nil {
		return staffSalesOrderError(e, err)
	}
	status := strings.ToLower(strings.TrimSpace(query.Get("status")))
	if status == "all" {
		status = ""
	}
	switch status {
	case "", "open", "partial", "closed", "cancelled":
	default:
		return e.BadRequestError("Choose open, partial, closed or cancelled sales orders.", nil)
	}
	search := strings.ToLower(strings.TrimSpace(query.Get("q")))
	items := make([]staffSalesOrderSummary, 0, len(rows))
	for _, row := range rows {
		item := staffSalesOrderSummaryFromRow(row, lines[row.RecordID])
		if status != "" && item.Status != status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(item.OrderNo), search) &&
			!strings.Contains(strings.ToLower(item.ContactName), search) {
			continue
		}
		items = append(items, item)
	}
	page := parseListPage(query)
	total := int64(len(items))
	startIndex := page.Offset
	if startIndex > len(items) {
		startIndex = len(items)
	}
	endIndex := startIndex + page.Limit
	if endIndex > len(items) {
		endIndex = len(items)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items[startIndex:endIndex], "meta": paginationMeta(page, total)})
}

func loadStaffSalesOrder(app core.App, companyID string, id int64) (staffSalesOrderDetail, error) {
	var row staffSalesOrderRow
	err := app.DB().NewQuery(staffSalesOrderSelect + " AND so.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return staffSalesOrderDetail{}, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return staffSalesOrderDetail{}, err
	}
	lines, err := loadStaffSalesOrderLines(app, companyID, []string{row.RecordID})
	if err != nil {
		return staffSalesOrderDetail{}, err
	}
	invoices, err := loadStaffSalesOrderInvoices(app, companyID, row.RecordID)
	if err != nil {
		return staffSalesOrderDetail{}, err
	}
	return staffSalesOrderDetail{
		staffSalesOrderSummary: staffSalesOrderSummaryFromRow(row, lines[row.RecordID]),
		Lines:                  lines[row.RecordID],
		Invoices:               invoices,
	}, nil
}

func staffSalesOrderSummaryFromRow(row staffSalesOrderRow, lines []staffSalesOrderLine) staffSalesOrderSummary {
	ordered := make([]int64, len(lines))
	invoiced := make([]int64, len(lines))
	for i, line := range lines {
		ordered[i], _ = ledger.ScaleQuantity(line.Quantity)
		invoiced[i], _ = ledger.ScaleQuantity(line.QtyInvoiced)
	}
	return staffSalesOrderSummary{
		ID: row.ID, RecordID: row.RecordID, OrderNo: row.OrderNo,
		ContactID: row.ContactID, ContactName: row.ContactName,
		OrderDate: row.OrderDate, ExpectedDate: row.ExpectedDate,
		TermsID: row.TermsID, TermsName: row.TermsName,
		SalesRepID: row.SalesRepID, SalesRepName: row.SalesRepName,
		Status:        ledger.EffectiveSalesOrderStatus(row.StoredStatus, ordered, invoiced),
		StoredStatus:  row.StoredStatus,
		SubtotalCents: row.SubtotalCents, TaxCents: row.TaxCents, TotalCents: row.TotalCents,
		Memo: row.Memo, CustomerMessage: row.CustomerMessage,
		CustomerPO: row.CustomerPO, ShipDate: row.ShipDate, ShipVia: row.ShipVia,
		FOB: row.FOB, TrackingNo: row.TrackingNo, Updated: row.Updated,
	}
}

type staffSalesOrderLineRow struct {
	ID                 int64   `db:"id"`
	OrderID            string  `db:"order_id"`
	AccountID          int64   `db:"account_id"`
	ItemID             int64   `db:"item_id"`
	Description        string  `db:"description"`
	ServiceDate        string  `db:"service_date"`
	Quantity           string  `db:"quantity"`
	UnitPriceCents     int64   `db:"unit_price_cents"`
	LineDiscountCents  int64   `db:"line_discount_cents"`
	LineDiscountPct    string  `db:"line_discount_pct"`
	TaxCodeID          int64   `db:"tax_code_id"`
	SecondaryTaxCodeID int64   `db:"secondary_tax_code_id"`
	ClassID            int64   `db:"class_id"`
	LocationID         int64   `db:"location_id"`
	FundID             int64   `db:"fund_id"`
	LineSubtotalCents  int64   `db:"line_subtotal_cents"`
	LineTaxCents       int64   `db:"line_tax_cents"`
	SecondaryTaxCents  int64   `db:"secondary_tax_cents"`
	LineTotalCents     int64   `db:"line_total_cents"`
	InvoicedScale      float64 `db:"invoiced_scale"`
}

func loadStaffSalesOrderLines(app core.App, companyID string, orderIDs []string) (map[string][]staffSalesOrderLine, error) {
	grouped := map[string][]staffSalesOrderLine{}
	if len(orderIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(orderIDs))
	for i, id := range orderIDs {
		key := fmt.Sprintf("so%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	rows := make([]staffSalesOrderLineRow, 0)
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.sales_order AS order_id,
		       a.public_id AS account_id,
		       COALESCE(item.public_id, 0) AS item_id,
		       COALESCE(l.description, '') AS description,
		       COALESCE(l.service_date, '') AS service_date,
		       l.quantity,
		       l.unit_price_cents,
		       l.line_discount_cents,
		       COALESCE(l.line_discount_pct, '') AS line_discount_pct,
		       COALESCE(tax.public_id, 0) AS tax_code_id,
		       COALESCE(tax2.public_id, 0) AS secondary_tax_code_id,
		       COALESCE(cl.public_id, 0) AS class_id,
		       COALESCE(loc.public_id, 0) AS location_id,
		       COALESCE(f.public_id, 0) AS fund_id,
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
		LEFT JOIN classifications AS cl ON cl.id = l.class AND cl.company = l.company
		LEFT JOIN locations AS loc ON loc.id = l.location AND loc.company = l.company
		LEFT JOIN funds AS f ON f.id = l.fund AND f.company = l.company
		WHERE l.company = {:company}
		  AND l.sales_order IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(context.Background()).All(&rows)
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
		grouped[row.OrderID] = append(grouped[row.OrderID], staffSalesOrderLine{
			ID: row.ID, AccountID: row.AccountID, ItemID: row.ItemID,
			Description: row.Description, ServiceDate: row.ServiceDate, Quantity: row.Quantity,
			QtyInvoiced: ledger.FormatQuantity(invoiced), QtyBackordered: ledger.FormatQuantity(back),
			UnitPriceCents: row.UnitPriceCents, LineDiscountCents: row.LineDiscountCents,
			LineDiscountPct: row.LineDiscountPct,
			TaxCodeID:       row.TaxCodeID, SecondaryTaxCodeID: row.SecondaryTaxCodeID,
			ClassID: row.ClassID, LocationID: row.LocationID, FundID: row.FundID,
			LineSubtotalCents: row.LineSubtotalCents, LineTaxCents: row.LineTaxCents,
			SecondaryTaxCents: row.SecondaryTaxCents, LineTotalCents: row.LineTotalCents,
		})
	}
	return grouped, nil
}

func loadStaffSalesOrderInvoices(app core.App, companyID, orderRecordID string) ([]staffSalesOrderInvoice, error) {
	rows := make([]struct {
		ID          int64  `db:"id"`
		InvoiceNo   string `db:"invoice_no"`
		InvoiceDate string `db:"invoice_date"`
		TotalCents  int64  `db:"total_cents"`
		Status      string `db:"status"`
	}, 0)
	err := app.DB().NewQuery(`
		SELECT i.public_id AS id, i.invoice_no, i.invoice_date, i.total_cents, i.status
		FROM invoices AS i
		WHERE i.company = {:company} AND i.sales_order = {:order}
		  AND (i.deleted_at = '' OR i.deleted_at IS NULL)
		ORDER BY i.public_id ASC
	`).Bind(dbx.Params{"company": companyID, "order": orderRecordID}).All(&rows)
	if err != nil {
		return nil, err
	}
	out := make([]staffSalesOrderInvoice, 0, len(rows))
	for _, row := range rows {
		out = append(out, staffSalesOrderInvoice{
			ID: row.ID, InvoiceNo: row.InvoiceNo, InvoiceDate: row.InvoiceDate,
			TotalCents: row.TotalCents, Status: row.Status,
		})
	}
	return out, nil
}

func staffSalesOrderError(e *core.RequestEvent, err error) error {
	if errors.Is(err, ledger.ErrDocumentConflict) {
		text := err.Error()
		if i := strings.LastIndex(text, ": "); i >= 0 {
			text = strings.TrimSpace(text[i+2:])
		}
		return e.Error(http.StatusConflict, text, nil)
	}
	if errors.Is(err, ledger.ErrInvalidDocument) {
		text := err.Error()
		if i := strings.LastIndex(text, ": "); i >= 0 {
			text = strings.TrimSpace(text[i+2:])
		}
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{"lines": {text}},
		})
	}
	return documentAPIError(e, err)
}
