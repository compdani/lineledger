package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	headerEditLockToken   = "X-Edit-Lock-Token"
	headerEditLockVersion = "X-Edit-Lock-Version"
)

// RegisterExpenseRoutes mounts the staff Purchasing workflows for pay-now expenses.
func RegisterExpenseRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/expenses"
	route := func(handler func(*core.RequestEvent, *access.AuthorizedTenant, int64) error) func(*core.RequestEvent) error {
		return func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
			if err != nil {
				return err
			}
			var id int64
			if raw := e.Request.PathValue("id"); raw != "" {
				id, err = positivePublicID(raw)
				if err != nil {
					return expenseAPIError(e, ledger.ErrExpenseNotFound)
				}
			}
			return handler(e, tenant, id)
		}
	}
	respond := func(e *core.RequestEvent, status int, tenant *access.AuthorizedTenant, result ledger.ExpenseResult, err error) error {
		if err != nil {
			return expenseAPIError(e, err)
		}
		return writeExpense(e, status, tenant, result)
	}

	r.GET(base, route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, _ int64) error {
		filter, err := expenseListFilter(e.Request)
		if err != nil {
			return expenseAPIError(e, err)
		}
		query := e.Request.URL.Query()
		page := parseListPage(query)
		// Laravel's page uses ?page=; the earlier Vue list used limit/offset.
		// Honour either so no caller silently drops its window.
		if query.Get("page") == "" && query.Get("per_page") == "" {
			page = listPage{Page: 1, PerPage: filter.Limit, Limit: filter.Limit, Offset: filter.Offset}
			if page.PerPage <= 0 {
				page.PerPage = 25
			}
			page.Page = page.Offset/page.PerPage + 1
		}
		filter.Limit = page.PerPage
		filter.Offset = page.Offset
		items, total, err := service.ListExpensesPage(e.Request.Context(), tenant.Principal, tenant.Company.Id, filter)
		if err != nil {
			return expenseAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
	}))
	r.GET(base+"/{id}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		result, err := service.GetExpense(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		return respond(e, http.StatusOK, tenant, result, err)
	}))
	save := route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.ExpenseInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit an expense without a body ID.", nil)
		}
		input.ID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		if id > 0 {
			input.StaffLease = staffExpenseLease(e, tenant)
		}
		result, err := service.SaveExpense(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		status := http.StatusOK
		if id == 0 {
			status = http.StatusCreated
		}
		return respond(e, status, tenant, result, err)
	})
	r.POST(base, save)
	r.PUT(base+"/{id}", save)
	r.DELETE(base+"/{id}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		_, err := service.DeleteExpense(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.DeleteExpenseInput{
			ExpenseID: id, IdempotencyKey: e.Request.Header.Get("Idempotency-Key"),
			StaffLease: staffExpenseLease(e, tenant),
		})
		if err != nil {
			return expenseAPIError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	}))
	r.POST(base+"/{id}/actions/post", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.PostExpenseInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ExpenseID != 0 {
			return e.BadRequestError("Submit the expense ID in the URL.", nil)
		}
		input.ExpenseID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		input.StaffLease = staffExpenseLease(e, tenant)
		result, err := service.PostExpense(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return respond(e, http.StatusOK, tenant, result, err)
	}))
	r.POST(base+"/{id}/actions/void", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.VoidExpenseInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ExpenseID != 0 {
			return e.BadRequestError("Submit the expense ID in the URL.", nil)
		}
		input.ExpenseID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		input.StaffLease = staffExpenseLease(e, tenant)
		result, err := service.VoidExpense(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return respond(e, http.StatusOK, tenant, result, err)
	}))
}

func expenseListFilter(r *http.Request) (ledger.ExpenseListFilter, error) {
	query := r.URL.Query()
	filter := ledger.ExpenseListFilter{
		Search: query.Get("search"), Status: query.Get("status"),
		FromDate: query.Get("from_date"), ToDate: query.Get("to_date"),
	}
	for _, field := range []struct {
		name string
		dest **int64
	}{
		{"payment_account_id", &filter.PaymentAccountID},
		{"payment_method_id", &filter.PaymentMethodID},
		{"payee_contact_id", &filter.PayeeContactID},
	} {
		if raw := query.Get(field.name); raw != "" {
			id, err := positivePublicID(raw)
			if err != nil {
				return filter, ledger.ErrInvalidDocument
			}
			*field.dest = &id
		}
	}
	for _, field := range []struct {
		name string
		dest *int
	}{
		{"limit", &filter.Limit},
		{"offset", &filter.Offset},
	} {
		if raw := query.Get(field.name); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 0 {
				return filter, ledger.ErrInvalidDocument
			}
			*field.dest = value
		}
	}
	return filter, nil
}

func expenseAPIError(e *core.RequestEvent, err error) error {
	var locked *editlock.Locked
	var lost *editlock.Lost
	switch {
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.Is(err, ledger.ErrExpenseNotFound):
		return e.NotFoundError("The requested expense wasn't found.", nil)
	case errors.Is(err, ledger.ErrWarningConfirmation):
		return apiErrorWithData(e, http.StatusConflict, "Confirm the backdated expense warning before continuing.", map[string]any{"confirmation_required": true})
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.Error(http.StatusConflict, "The tax return covering this transaction has already been filed.", nil)
	case errors.Is(err, ledger.ErrV1IdempotencyClash):
		return e.Error(http.StatusConflict, "The request key was already used for a different expense operation.", nil)
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return e.Error(http.StatusUnprocessableEntity, "No exchange rate is on file for this currency and date.", nil)
	case errors.Is(err, ledger.ErrInvalidExchangeRate):
		return e.Error(http.StatusUnprocessableEntity, "The expense exchange rate is invalid.", nil)
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrInvalidDate), errors.Is(err, ledger.ErrAmountRange):
		return e.Error(http.StatusUnprocessableEntity, err.Error(), nil)
	default:
		return documentAPIError(e, err)
	}
}

type expenseResponse struct {
	ledger.ExpenseResult
	LockRecordID string               `json:"record_id,omitempty"`
	EditLock     *expenseEditLockView `json:"edit_lock,omitempty"`
}

type expenseEditLockView struct {
	Noun         string `json:"noun"`
	HolderName   string `json:"holder_name"`
	Message      string `json:"message"`
	CanTakeOver  bool   `json:"can_take_over"`
	SinceMs      int64  `json:"since_ms"`
	LastActiveMs int64  `json:"last_active_ms"`
}

func writeExpense(e *core.RequestEvent, status int, tenant *access.AuthorizedTenant, result ledger.ExpenseResult) error {
	body := expenseResponse{ExpenseResult: result, LockRecordID: result.RecordID}
	// Keep write receipts replayable after a lease ends or a draft is deleted.
	if e.Request.Method == http.MethodGet && result.RecordID != "" && tenant != nil && tenant.Principal != nil && tenant.Company != nil {
		holder, err := editlock.New(nil, nil).OtherHolder(e.App, tenant.Principal.ActorID, tenant.Company.Id, editlock.ResourceExpenses, result.RecordID)
		if err != nil {
			return expenseAPIError(e, err)
		}
		if holder != nil {
			name := holder.Name
			if name == "" {
				name = "Someone"
			}
			role := tenant.Principal.Role
			body.EditLock = &expenseEditLockView{
				Noun:         editlock.Noun(editlock.ResourceExpenses),
				HolderName:   name,
				Message:      name + " is editing this expense.",
				CanTakeOver:  role == auth.RoleOwner || role == auth.RoleAdmin,
				SinceMs:      holder.AcquiredAtMs,
				LastActiveMs: holder.LastActiveAtMs,
			}
		}
	}
	return e.JSON(status, body)
}

func staffExpenseLease(e *core.RequestEvent, tenant *access.AuthorizedTenant) *ledger.ExpenseStaffLease {
	token := strings.TrimSpace(e.Request.Header.Get(headerEditLockToken))
	version := strings.TrimSpace(e.Request.Header.Get(headerEditLockVersion))
	userID := ""
	companyID := ""
	if tenant != nil && tenant.Principal != nil {
		userID = tenant.Principal.ActorID
	}
	if tenant != nil && tenant.Company != nil {
		companyID = tenant.Company.Id
	}
	mgr := editlock.New(nil, nil)
	return &ledger.ExpenseStaffLease{
		Begin: func(txApp core.App, recordID string) (func(core.App) error, error) {
			return mgr.BeginStaffWrite(txApp, userID, companyID, editlock.ResourceExpenses, recordID, token, version)
		},
	}
}

func writeStaffLocked(e *core.RequestEvent, locked *editlock.Locked) error {
	if e == nil || locked == nil {
		return nil
	}
	retry := locked.RetryAfterSeconds
	if retry < 1 {
		retry = 1
	}
	e.Response.Header().Set("Retry-After", strconv.Itoa(retry))
	return e.JSON(http.StatusLocked, map[string]string{"message": locked.Error()})
}
