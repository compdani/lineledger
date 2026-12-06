package apiv1

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const stockAdjustmentsPath = "/stock-adjustments"

func registerStockAdjustmentRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	route := func(write bool, run resourceOperation) func(*core.RequestEvent) error {
		return resourceRouteInSection(keys, limits, "stock-adjustments", auth.SectionInventory, write, run)
	}
	v1.GET(stockAdjustmentsPath, route(false, listStockAdjustments))
	v1.GET(stockAdjustmentsPath+"/{id}", route(false, showStockAdjustment))
	v1.POST(stockAdjustmentsPath, route(true, saveStockAdjustment))
	v1.PATCH(stockAdjustmentsPath+"/{id}", route(true, saveStockAdjustment))
	v1.PUT(stockAdjustmentsPath+"/{id}", route(true, saveStockAdjustment))
	v1.POST(stockAdjustmentsPath+"/{id}/post", route(true, postStockAdjustment))
	v1.DELETE(stockAdjustmentsPath+"/{id}", route(true, deleteStockAdjustment))
}

type stockAdjustmentLine struct {
	ID        int64   `json:"id"`
	ItemID    int64   `json:"item_id"`
	QtyChange string  `json:"qty_change"`
	UnitCost  int64   `json:"unit_cost_cents"`
	Notes     *string `json:"notes"`
}

type stockAdjustmentResource struct {
	ID             int64                 `json:"id"`
	AdjustmentNo   string                `json:"adjustment_no"`
	AdjustmentDate string                `json:"adjustment_date"`
	Reason         string                `json:"reason"`
	Notes          *string               `json:"notes"`
	JournalEntryID *int64                `json:"journal_entry_id"`
	PostedAt       *string               `json:"posted_at"`
	VoidedAt       *string               `json:"voided_at"`
	Lines          []stockAdjustmentLine `json:"lines"`
}

func stockAdjustmentProjection(doc ledger.StockAdjustmentResult) (stockAdjustmentResource, error) {
	posted, err := formatJournalTimestamp(doc.PostedAt)
	if err != nil {
		return stockAdjustmentResource{}, err
	}
	voided, err := formatJournalTimestamp(doc.VoidedAt)
	if err != nil {
		return stockAdjustmentResource{}, err
	}
	result := stockAdjustmentResource{
		ID: doc.ID, AdjustmentNo: doc.AdjustmentNo, AdjustmentDate: doc.AdjustmentDate,
		Reason: doc.Reason, Notes: nullableText(doc.Notes), PostedAt: posted, VoidedAt: voided,
		Lines: make([]stockAdjustmentLine, len(doc.Lines)),
	}
	if doc.JournalEntryID != 0 {
		result.JournalEntryID = &doc.JournalEntryID
	}
	for i, line := range doc.Lines {
		result.Lines[i] = stockAdjustmentLine{ID: line.ID, ItemID: line.ItemID, QtyChange: itemQuantityText(line.QtyChange),
			UnitCost: line.UnitCostCents, Notes: nullableText(line.Notes)}
	}
	return result, nil
}

func stockAdjustmentRecord(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return nil, err
	}
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionStockAdjustments, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": tenant.Company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func listStockAdjustments(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	return listNumberedCollection(e, app, tenant, numberedCollectionView{
		table: ledger.CollectionStockAdjustments, date: "adjustment_date", number: "adjustment_no", reference: "notes",
		sorts: map[string]string{"adjustment_date": "adjustment_date", "adjustment_no": "adjustment_no", "id": "public_id"},
	}, func(tx core.App, row *core.Record) (stockAdjustmentResource, error) {
		doc, err := ledger.ReadStockAdjustment(tx, row)
		if err != nil {
			return stockAdjustmentResource{}, err
		}
		return stockAdjustmentProjection(doc)
	})
}

func showStockAdjustment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	row, err := stockAdjustmentRecord(e, app, tenant)
	if err != nil {
		return 0, nil, err
	}
	document, err := ledger.ReadStockAdjustment(app, row)
	return respondStockAdjustment(http.StatusOK, document, err)
}

func saveStockAdjustment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	status := http.StatusCreated
	var id int64
	if e.Request.PathValue("id") != "" {
		row, err := stockAdjustmentRecord(e, app, tenant)
		if err != nil {
			return 0, nil, err
		}
		id, status = row.GetInt64("public_id"), http.StatusOK
	}
	var input struct {
		Post   json.RawMessage `json:"post"`
		No     json.RawMessage `json:"adjustment_no"`
		Date   json.RawMessage `json:"adjustment_date"`
		Reason json.RawMessage `json:"reason"`
		Notes  json.RawMessage `json:"notes"`
		Lines  []struct {
			ItemID json.RawMessage `json:"item_id"`
			Qty    json.RawMessage `json:"qty_change"`
			Cost   json.RawMessage `json:"unit_cost_cents"`
			Notes  json.RawMessage `json:"notes"`
		} `json:"lines"`
	}
	if err := decodeBody(e, &input, false); err != nil {
		return 0, nil, invalidField("body", "Submit one valid stock adjustment.")
	}
	fields := map[string][]string{}
	stock := ledger.StockAdjustmentInput{ID: id, Lines: make([]ledger.StockAdjustmentLineInput, 0, len(input.Lines))}
	post := true
	if id == 0 {
		var message string
		stock.AdjustmentNo, message = itemText(input.No, "adjustment no", 40, len(input.No) > 0)
		itemReject(fields, "adjustment_no", message)
		if stock.AdjustmentNo != "" {
			count, err := app.CountRecords(ledger.CollectionStockAdjustments,
				dbx.HashExp{"company": tenant.Company.Id, "adjustment_no": stock.AdjustmentNo})
			if err != nil {
				return 0, nil, err
			}
			if count > 0 {
				itemReject(fields, "adjustment_no", "The adjustment no has already been taken.")
			}
		}
		if value, set, ok := itemOptionalBool(input.Post); !ok || (!set && len(input.Post) > 0) {
			itemReject(fields, "post", "The post field must be true or false.")
		} else if set {
			post = value
		}
	}
	date, _, dateError := assetDate(input.Date, "adjustment date")
	if date == "" && dateError == "" {
		dateError = "The adjustment date field is required."
	}
	stock.AdjustmentDate = date
	itemReject(fields, "adjustment_date", dateError)
	var reasonError string
	stock.Reason, reasonError = itemText(input.Reason, "reason", 40, false)
	switch stock.Reason {
	case "opening_balance", "shrinkage", "damage", "recount", "write_off", "other":
	case "":
		if reasonError != "" {
			itemReject(fields, "reason", reasonError)
		} else {
			itemReject(fields, "reason", "The reason field is required.")
		}
	default:
		itemReject(fields, "reason", "The selected reason is invalid.")
	}
	var message string
	stock.Notes, message = itemText(input.Notes, "description", 2000, false)
	if message != "" {
		itemReject(fields, "notes", strings.Replace(message, "description", "notes", 1))
	}
	if len(input.Lines) < 1 || len(input.Lines) > 1000 {
		itemReject(fields, "lines", "A stock adjustment needs between 1 and 1000 lines.")
	}
	for i, line := range input.Lines {
		prefix := fmt.Sprintf("lines.%d.", i)
		itemID, clear, ok := itemOptionalPublicID(line.ItemID)
		switch {
		case !ok:
			itemReject(fields, prefix+"item_id", "The item id field must be an integer.")
		case clear:
			itemReject(fields, prefix+"item_id", "The item id field is required.")
		default:
			owned, err := itemOwnedID(app, ledger.CollectionItems, tenant.Company.Id, itemID, "track_inventory = true && deleted_at = ''")
			if err != nil {
				return 0, nil, err
			}
			if !owned {
				itemReject(fields, prefix+"item_id", "The selected item id is invalid.")
			}
		}
		qty, message := stockAdjustmentQuantity(line.Qty)
		itemReject(fields, prefix+"qty_change", message)
		cost, _, message := itemOptionalInteger(line.Cost, "unit cost cents", 0, 999999999999)
		itemReject(fields, prefix+"unit_cost_cents", message)
		notes, message := itemText(line.Notes, "description", 1000, false)
		itemReject(fields, prefix+"notes", strings.Replace(message, "description", "notes", 1))
		stock.Lines = append(stock.Lines, ledger.StockAdjustmentLineInput{
			ItemID: itemID, QtyChange: qty, UnitCostCents: &cost, Notes: notes,
		})
	}
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	service := ledger.NewService(app, policy)
	result, err := service.CreateStockAdjustment(e.Request.Context(), tenant.Principal, tenant.Company.Id, stock)
	if err == nil && id == 0 && post {
		result, err = service.PostStockAdjustment(e.Request.Context(), tenant.Principal, tenant.Company.Id, result.ID, 0)
	}
	return respondStockAdjustment(status, result, err)
}

var stockQuantityNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]{1,2})?$`)

func stockAdjustmentQuantity(raw json.RawMessage) (string, string) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return "", "The qty change field is required."
	}
	if strings.HasPrefix(text, `"`) {
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", "The qty change field must be a number."
		}
	}
	text = strings.TrimSpace(text)
	if len(text) > 64 || !stockQuantityNumber.MatchString(text) {
		return "", "The qty change field must be a number."
	}
	rat, ok := new(big.Rat).SetString(text)
	if !ok {
		return "", "The qty change field must be a number."
	}
	scaled := new(big.Rat).Mul(rat, big.NewRat(itemQuantityScale, 1))
	if !scaled.IsInt() || !scaled.Num().IsInt64() || scaled.Num().BitLen() > 54 {
		return "", "The qty change is outside the supported range or precision."
	}
	qty := scaled.Num().Int64()
	if qty == 0 || qty > 9999999999999999 || qty < -9999999999999999 {
		return "", "The selected qty change is invalid."
	}
	return itemQuantityFromMicros(qty), ""
}

func postStockAdjustment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	row, err := stockAdjustmentRecord(e, app, tenant)
	if err != nil {
		return 0, nil, err
	}
	doc, err := ledger.NewService(app, policy).PostStockAdjustment(e.Request.Context(), tenant.Principal, tenant.Company.Id, row.GetInt64("public_id"), 0)
	return respondStockAdjustment(http.StatusOK, doc, err)
}

func deleteStockAdjustment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	row, err := stockAdjustmentRecord(e, app, tenant)
	if err != nil {
		return 0, nil, err
	}
	service := ledger.NewService(app, policy)
	id := row.GetInt64("public_id")
	if row.GetString("status") == "draft" {
		return http.StatusNoContent, nil, stockAdjustmentError(service.DeleteDraftStockAdjustment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id))
	}
	doc, err := service.VoidStockAdjustment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return respondStockAdjustment(http.StatusOK, doc, err)
}

func respondStockAdjustment(status int, doc ledger.StockAdjustmentResult, err error) (int, any, error) {
	if err != nil {
		return 0, nil, stockAdjustmentError(err)
	}
	result, err := stockAdjustmentProjection(doc)
	return status, envelope{Data: result}, err
}

func stockAdjustmentError(err error) error {
	switch {
	case errors.Is(err, ledger.ErrInventoryConflict):
		return &clientError{http.StatusConflict, ledgerDocumentMessage(err)}
	case errors.Is(err, ledger.ErrItemNotFound), errors.Is(err, ledger.ErrInsufficientStock), errors.Is(err, ledger.ErrInvalidInventory):
		return &validationError{map[string][]string{"lines": {ledgerDocumentMessage(err)}}}
	default:
		return mapLedgerDocumentError(err)
	}
}
