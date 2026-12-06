package apiv1

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const taxReturnsPath = "/tax-returns"

func registerTaxReturnRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	const resource = "tax-returns"
	v1.GET(taxReturnsPath, resourceRoute(keys, limits, resource, false, listTaxFilings))
	v1.GET(taxReturnsPath+"/{id}", resourceRoute(keys, limits, resource, false, showTaxFiling))
	v1.POST(taxReturnsPath, resourceRoute(keys, limits, resource, true, saveTaxFiling))
	v1.PATCH(taxReturnsPath+"/{id}", resourceRoute(keys, limits, resource, true, guardTaxFiling(saveTaxFiling)))
	v1.PUT(taxReturnsPath+"/{id}", resourceRoute(keys, limits, resource, true, guardTaxFiling(saveTaxFiling)))
	v1.DELETE(taxReturnsPath+"/{id}", resourceRoute(keys, limits, resource, true, guardTaxFiling(deleteTaxFiling)))
	v1.POST(taxReturnsPath+"/{id}/file", resourceRoute(keys, limits, resource, true, guardTaxFiling(fileTaxFiling)))
	v1.POST(taxReturnsPath+"/{id}/void", resourceRoute(keys, limits, resource, true, guardTaxFiling(voidTaxFiling)))
}

func guardTaxFiling(run resourceOperation) resourceOperation {
	return func(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
		id, err := bankingPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		rec, err := taxRecord(app, ledger.CollectionTaxReturns, tenant.Company.Id, id)
		if err != nil {
			return 0, nil, err
		}
		var status int
		var result any
		err = editlock.GuardMachineWrite(app, tenant.Company.Id, editlock.ResourceTaxReturns, rec.Id, func() error {
			var err error
			status, result, err = run(e, app, tenant, policy)
			return err
		})
		return status, result, err
	}
}

func showTaxFiling(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	record, err := taxRecord(app, ledger.CollectionTaxReturns, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	result, err := ledger.ReadTaxFiling(app, record, true)
	return http.StatusOK, envelope{Data: taxFilingDetails(result)}, err
}

func saveTaxFiling(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	status, id := http.StatusCreated, int64(0)
	if e.Request.PathValue("id") != "" {
		var err error
		id, err = bankingPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		status = http.StatusOK
	}
	var payload struct {
		ledger.FilingInput
		Adjustments *[]struct {
			Kind        string       `json:"kind"`
			AccountID   int64        `json:"account_id"`
			AmountCents ledger.Cents `json:"amount_cents"`
			Memo        string       `json:"memo"`
		} `json:"adjustments"`
	}
	if err := decodeDocumentBody(e, &payload, "tax_return_no"); err != nil {
		return 0, nil, &validationError{map[string][]string{"body": {"Submit one valid tax return."}}}
	}
	input := payload.FilingInput
	if payload.Adjustments != nil {
		adjustments := make([]ledger.FilingAdjustment, len(*payload.Adjustments))
		for i, item := range *payload.Adjustments {
			adjustments[i] = ledger.FilingAdjustment{
				Kind: item.Kind, AccountID: item.AccountID, AmountCents: item.AmountCents, Memo: item.Memo,
			}
		}
		input.Adjustments = &adjustments
	}
	result, err := ledger.NewService(app, policy).SaveTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
	return status, envelope{Data: taxFilingDetails(result)}, taxFilingError(err)
}

func fileTaxFiling(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var input struct {
		Accepted *ledger.Cents `json:"accepted_difference_cents"`
	}
	if err := decodeBody(e, &input, false); err != nil && !errors.Is(err, io.EOF) {
		return 0, nil, &validationError{map[string][]string{"accepted_difference_cents": {"The accepted difference must be an integer."}}}
	}
	result, err := ledger.NewService(app, policy).PostTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.Accepted)
	return http.StatusOK, envelope{Data: taxFilingDetails(result)}, taxFilingError(err)
}

func voidTaxFiling(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	input := struct {
		Reason string `json:"void_reason"`
	}{"Voided via API"}
	if err := decodeBody(e, &input, false); err != nil && !errors.Is(err, io.EOF) {
		return 0, nil, &validationError{map[string][]string{"void_reason": {"The void reason must be a string."}}}
	}
	result, err := ledger.NewService(app, policy).CancelTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.Reason)
	return http.StatusOK, envelope{Data: taxFilingDetails(result)}, taxFilingError(err)
}

func deleteTaxFiling(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	err = ledger.NewService(app, policy).DeleteTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return http.StatusNoContent, nil, taxFilingError(err)
}

func taxFilingError(err error) error {
	var diff *ledger.TaxFilingDifference
	if errors.As(err, &diff) {
		return &validationError{map[string][]string{"accepted_difference_cents": {diff.Error()}}}
	}
	if errors.Is(err, ledger.ErrInvalidDate) {
		return &validationError{map[string][]string{"period_end": {"Enter a valid date range."}}}
	}
	return mapLedgerDocumentError(err)
}

func taxRecord(app core.App, table, company string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(table, "company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

type taxFilingDetail struct {
	ledger.TaxFiling
	Lines       []ledger.FilingLine       `json:"lines"`
	Adjustments []ledger.FilingAdjustment `json:"adjustments"`
}

func taxFilingDetails(result ledger.TaxFiling) taxFilingDetail {
	detail := taxFilingDetail{TaxFiling: result, Lines: []ledger.FilingLine{}, Adjustments: []ledger.FilingAdjustment{}}
	if result.Lines != nil {
		detail.Lines = *result.Lines
	}
	if result.Adjustments != nil {
		detail.Adjustments = *result.Adjustments
	}
	return detail
}

type numberedCollectionView struct {
	table, date, number, reference string
	sorts                          map[string]string
	draftStatus                    string
}

func listTaxFilings(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	return listNumberedCollection(e, app, tenant, numberedCollectionView{
		table: ledger.CollectionTaxReturns, date: "period_end", number: "tax_return_no",
		reference: "filing_reference", draftStatus: "prepared",
		sorts: map[string]string{"period_end": "period_end", "period_start": "period_start", "tax_return_no": "tax_return_no", "net_cents": "net_tax_cents", "id": "public_id"},
	}, func(tx core.App, rec *core.Record) (ledger.TaxFiling, error) {
		return ledger.ReadTaxFiling(tx, rec, false)
	})
}

func listNumberedCollection[T any](e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, view numberedCollectionView, project func(core.App, *core.Record) (T, error)) (int, any, error) {
	query := e.Request.URL.Query()
	pager := newPagination(e)
	fields := map[string][]string{}
	params := dbx.Params{"company": tenant.Company.Id}
	var filter strings.Builder
	filter.WriteString(" FROM " + view.table + " WHERE company = {:company}")
	if view.draftStatus != "" {
		filter.WriteString(" AND deleted_at = ''")
	}
	appendBankingDateFilters(&filter, params, pager, query, view.date, fields)
	if len(fields) > 0 {
		return 0, nil, &validationError{fields}
	}
	if raw := strings.TrimSpace(query.Get("status")); raw != "" && view.draftStatus != "" {
		status := raw
		switch status {
		case "draft":
			status = view.draftStatus
		case "void":
			status = "voided"
		}
		params["status"] = status
		pager.query.Set("status", raw)
		filter.WriteString(" AND status = {:status}")
	}
	if search := strings.TrimSpace(query.Get("search")); search != "" {
		params["search"] = "%" + search + "%"
		pager.query.Set("search", search)
		filter.WriteString(" AND (" + view.number + " LIKE {:search} OR " + view.reference + " LIKE {:search})")
	}
	items := make([]T, 0)
	err := app.RunInTransaction(func(tx core.App) error {
		if err := tx.DB().NewQuery("SELECT COUNT(*)" + filter.String()).Bind(params).WithContext(e.Request.Context()).Row(&pager.total); err != nil {
			return err
		}
		if pager.page > pager.lastPage() {
			return nil
		}
		params["limit"], params["offset"] = pager.perPage, (pager.page-1)*pager.perPage
		order := bankingSQLSort(query, view.sorts, "public_id")
		var ids []string
		if err := tx.DB().NewQuery("SELECT id" + filter.String() + " ORDER BY " + order + " LIMIT {:limit} OFFSET {:offset}").
			Bind(params).WithContext(e.Request.Context()).Column(&ids); err != nil {
			return err
		}
		for _, id := range ids {
			rec, err := tx.FindRecordById(view.table, id)
			if err != nil {
				return err
			}
			item, err := project(tx, rec)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pager.response(items, len(items)), nil
}
