package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// registerPayrollTimeRoutes mounts the pay-schedule, time-entry, time-off
// policy/request and staff-calendar APIs. Every route re-authorizes the
// Payroll section; the two lockable records take the staff lease on update.
func registerPayrollTimeRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service, base string) {
	r.GET(base+"/schedules", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		items, err := service.ListPayrollSchedules(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.POST(base+"/schedules", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.PayrollScheduleInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID == 0 {
			result, err := service.SavePayrollSchedule(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusCreated, result)
		}
		result, err := runPayrollLeasedSave(e, policy, tenant, editlock.ResourcePayrollSchedules, input.ID,
			func(svc *ledger.Service) (ledger.PayrollScheduleResult, error) {
				return svc.SavePayrollSchedule(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			})
		if err != nil {
			return err
		}
		return e.JSON(http.StatusOK, result)
	})

	r.GET(base+"/schedules/{id}/next-period", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested pay schedule wasn't found.", nil)
		}
		result, err := service.PayrollScheduleNextPeriod(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.GET(base+"/time-entry-pay-codes", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		options, err := service.TimeEntryPayCodes(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"options": options})
	})

	r.GET(base+"/time-entry-options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		options, err := service.TimeEntryOptions(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, options)
	})

	r.GET(base+"/time-entries", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		filter := ledger.TimeEntryFilter{
			Status:     strings.TrimSpace(e.Request.URL.Query().Get("status")),
			PayCode:    strings.TrimSpace(e.Request.URL.Query().Get("pay_code")),
			ContactID:  queryPublicID(e, "employee"),
			CustomerID: queryPublicID(e, "customer"),
		}
		items, err := service.ListTimeEntries(e.Request.Context(), tenant.Principal, tenant.Company.Id, filter)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.POST(base+"/time-entries", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.TimeEntryInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := service.SaveTimeEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		status := http.StatusOK
		if input.ID == 0 {
			status = http.StatusCreated
		}
		return e.JSON(status, result)
	})

	r.POST(base+"/time-entries/status", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input struct {
			IDs    []int64 `json:"ids"`
			Status string  `json:"status"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		changed, err := service.SetTimeEntryStatus(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.IDs, input.Status)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"changed": changed})
	})

	r.POST(base+"/time-entries/bill", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input struct {
			CustomerID int64 `json:"customer_id"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		invoice, err := service.CreateInvoiceFromTimeEntries(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.CustomerID)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, invoice)
	})

	r.GET(base+"/time-entries/{id}/history", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested time entry wasn't found.", nil)
		}
		history, err := service.ListTimeEntryHistory(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": history})
	})

	r.GET(base+"/time-off-policies", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		items, err := service.ListTimeOffPolicies(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.POST(base+"/time-off-policies", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.TimeOffPolicyInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID == 0 {
			result, err := service.SaveTimeOffPolicy(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusCreated, result)
		}
		result, err := runPayrollLeasedSave(e, policy, tenant, editlock.ResourceTimeOffPolicies, input.ID,
			func(svc *ledger.Service) (ledger.TimeOffPolicyResult, error) {
				return svc.SaveTimeOffPolicy(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			})
		if err != nil {
			return err
		}
		return e.JSON(http.StatusOK, result)
	})

	r.GET(base+"/time-off-requests/projection", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		result, err := service.TimeOffBalanceProjection(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			queryPublicID(e, "contact"), queryPublicID(e, "policy"), queryPublicID(e, "exclude"))
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.GET(base+"/time-off-requests", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var statuses []string
		for _, status := range strings.Split(e.Request.URL.Query().Get("status"), ",") {
			if value := strings.TrimSpace(status); value != "" {
				statuses = append(statuses, value)
			}
		}
		filter := ledger.TimeOffRequestFilter{
			Statuses:  statuses,
			ContactID: queryPublicID(e, "employee"),
			PolicyID:  queryPublicID(e, "policy"),
			From:      strings.TrimSpace(e.Request.URL.Query().Get("from")),
			To:        strings.TrimSpace(e.Request.URL.Query().Get("to")),
		}
		items, err := service.ListTimeOffRequests(e.Request.Context(), tenant.Principal, tenant.Company.Id, filter)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.POST(base+"/time-off-requests", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		var input ledger.TimeOffRequestInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := service.SaveTimeOffRequest(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		status := http.StatusOK
		if input.ID == 0 {
			status = http.StatusCreated
		}
		return e.JSON(status, result)
	})

	r.POST(base+"/time-off-requests/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested time-off request wasn't found.", nil)
		}
		var input struct {
			Note            string `json:"note"`
			GenerateEntries *bool  `json:"generate_entries"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		generate := true
		if input.GenerateEntries != nil {
			generate = *input.GenerateEntries
		}
		result, err := service.DecideTimeOffRequest(e.Request.Context(), tenant.Principal, tenant.Company.Id, id,
			e.Request.PathValue("action"), input.Note, generate)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
}

func runPayrollLeasedSave[T any](e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	resource string, publicID int64, apply func(*ledger.Service) (T, error)) (T, error) {
	var result T
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindFirstRecordByFilter(resource,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": publicID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ledger.ErrDocumentNotFound
			}
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, resource, record.Id)
		if err != nil {
			return err
		}
		result, err = apply(ledger.NewService(tx, policy))
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		return result, staffActionLeaseError(e, err)
	}
	return result, nil
}

func queryPublicID(e *core.RequestEvent, key string) int64 {
	raw := strings.TrimSpace(e.Request.URL.Query().Get(key))
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}
