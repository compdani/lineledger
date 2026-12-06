package web

import (
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/exports"
	"github.com/compdani/lineledger/internal/ledger"
)

func RegisterOpeningBalanceRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	const base = APIPrefix + "/companies/{slug}/opening-balances"
	for _, step := range []string{"", "trial-balance", "receivables", "payables", "cheques", "deposits"} {
		path := base
		if step != "" {
			path += "/" + step
		}
		r.GET(path, func(e *core.RequestEvent) error {
			tenant, err := authorizeOpeningBalanceRoute(e, policy)
			if err != nil {
				return err
			}
			view, err := service.GetOpeningBalances(e.Request.Context(), tenant.Principal, tenant.Company.Id)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, view)
		})
		r.POST(path, func(e *core.RequestEvent) error {
			tenant, err := authorizeOpeningBalanceRoute(e, policy)
			if err != nil {
				return err
			}
			e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 16<<10)
			var command ledger.OpeningBalanceCommand
			if err := e.BindBody(&command); err != nil {
				return e.BadRequestError("Enter a valid opening balance command.", nil)
			}
			save := func(s *ledger.Service) error {
				return s.SaveOpeningBalance(e.Request.Context(), tenant.Principal, tenant.Company.Id, step, command)
			}
			if command.ID != 0 && (step == "deposits" || step == "cheques") {
				return runOpeningBankAction(e, policy, tenant, step, command.ID, save)
			}
			if err := save(service); err != nil {
				return documentAPIError(e, err)
			}
			return e.NoContent(http.StatusNoContent)
		})
	}

	r.GET(base+"/templates/{step}", func(e *core.RequestEvent) error {
		if _, err := authorizeOpeningBalanceRoute(e, policy); err != nil {
			return err
		}
		template, ok := exports.OpeningBalanceTemplate(e.Request.PathValue("step"))
		if !ok {
			return e.NotFoundError("No template for this step.", nil)
		}
		return writeTemplate(e, template)
	})

	r.POST(base+"/import/{step}/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorizeOpeningBalanceRoute(e, policy)
		if err != nil {
			return err
		}
		step, mode := e.Request.PathValue("step"), e.Request.PathValue("mode")
		if _, ok := exports.OpeningBalanceTemplate(step); !ok || (mode != "commit" && mode != "preview") {
			return e.NotFoundError("The requested import action wasn't found.", nil)
		}
		const limit = ledger.OpeningBalanceCSVMaxBytes
		e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, limit+(1<<16))
		if err := e.Request.ParseMultipartForm(limit); err != nil {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		defer e.Request.MultipartForm.RemoveAll()
		if len(e.Request.MultipartForm.File["file"]) != 1 {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		file, header, err := e.Request.FormFile("file")
		if err != nil {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		defer file.Close()
		if header.Size > limit {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		result, err := service.ImportOpeningBalances(e.Request.Context(), tenant.Principal, tenant.Company.Id, step, file, mode == "commit")
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
}

func authorizeOpeningBalanceRoute(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		MinRole: auth.RoleOwner, AllSections: []auth.Section{auth.SectionAccounting},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func runOpeningBankAction(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant, collection string, id int64, save func(*ledger.Service) error) error {
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := findBankingRecord(tx, collection, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		if !record.GetBool("is_opening_balance") {
			return ledger.ErrDocumentNotFound
		}
		finish, err := beginStaffActionLease(e, tx, tenant, collection, record.Id)
		if err != nil {
			return err
		}
		if err := save(ledger.NewService(tx, policy)); err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if errors.Is(err, ledger.ErrDocumentNotFound) {
		return e.NotFoundError("The requested item wasn't found.", nil)
	}
	if err != nil {
		return staffActionLeaseError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}
