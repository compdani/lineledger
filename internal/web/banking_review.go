package web

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterBankingReviewRoutes mounts the For Review queue: committed statement
// lines still awaiting a decision, their inter-account transfer suggestions,
// and the exclude/restore actions.
func RegisterBankingReviewRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"
	review := base + "/bank-statement-review"

	r.GET(review, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var accountID int64
		if raw := strings.TrimSpace(e.Request.URL.Query().Get("account_id")); raw != "" {
			accountID, err = positivePublicID(raw)
			if err != nil {
				return e.BadRequestError("Choose a valid account.", nil)
			}
		}
		lines, err := service.ListReviewBankStatementLines(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			accountID, e.Request.URL.Query().Get("show_excluded") == "1")
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": lines})
	})

	r.GET(review+"/transfer-pairs", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		pairs, err := service.SuggestBankStatementTransfers(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": pairs})
	})

	r.POST(review+"/transfer-pairs", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var body struct {
			OutID int64 `json:"out_id"`
			InID  int64 `json:"in_id"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		if body.OutID <= 0 || body.InID <= 0 {
			return e.BadRequestError("Choose both legs of the transfer.", nil)
		}
		var result ledger.TransferResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, leaseErr := beginBulkReviewLease(e, tx, tenant, []int64{body.OutID, body.InID})
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).RecordBankStatementTransferPair(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.OutID, body.InID)
			if leaseErr != nil {
				return leaseErr
			}
			return finish(tx)
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})

	r.POST(base+"/bank-statement-lines/{id}/actions/exclude", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested statement line wasn't found.", nil)
		}
		var body struct {
			Excluded bool `json:"excluded"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		var result ledger.BankStatementLineResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			line, loadErr := findReviewLine(tx, tenant.Company.Id, id)
			if loadErr != nil {
				return loadErr
			}
			finish, leaseErr := beginReviewLineLease(e, tx, tenant, line)
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).SetBankStatementLineExcluded(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.Excluded)
			if leaseErr != nil {
				return leaseErr
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.PUT(base+"/bank-statement-lines/{id}/bill-suggestion", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested statement line wasn't found.", nil)
		}
		var body struct {
			BillID      *int64                               `json:"bill_id"`
			Allocations []ledger.BankStatementBillAllocation `json:"bill_allocations"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		var result ledger.BankStatementLineResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			line, loadErr := findReviewLine(tx, tenant.Company.Id, id)
			if loadErr != nil {
				return loadErr
			}
			finish, leaseErr := beginReviewLineLease(e, tx, tenant, line)
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).SetBankStatementLineBillSuggestion(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.BankStatementBillSuggestionInput{
				StatementLineID: id, BillID: body.BillID, Allocations: body.Allocations,
			})
			if leaseErr != nil {
				return leaseErr
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.POST(base+"/bank-statement-lines/{id}/split", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested statement line wasn't found.", nil)
		}
		var input ledger.BankStatementLineSplitInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		input.StatementLineID = id
		var result ledger.BankStatementSplitResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			line, loadErr := findReviewLine(tx, tenant.Company.Id, id)
			if loadErr != nil {
				return loadErr
			}
			finish, leaseErr := beginReviewLineLease(e, tx, tenant, line)
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).SplitBankStatementLine(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if leaseErr != nil {
				return leaseErr
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.POST(base+"/bank-statement-lines/actions/bulk-categorize", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var body struct {
			LineIDs   []int64 `json:"line_ids"`
			AccountID int64   `json:"account_id"`
			ContactID *int64  `json:"contact_id"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		var count int
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, err := beginBulkReviewLease(e, tx, tenant, body.LineIDs)
			if err != nil {
				return err
			}
			count, err = ledger.NewService(tx, policy).BulkCategorizeBankStatementLines(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.LineIDs, body.AccountID, body.ContactID)
			if err != nil {
				return err
			}
			return finish(tx)
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]int{"count": count})
	})

	r.POST(base+"/bank-statement-lines/actions/bulk-excluded", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var body struct {
			LineIDs  []int64 `json:"line_ids"`
			Excluded bool    `json:"excluded"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		var count int
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, err := beginBulkReviewLease(e, tx, tenant, body.LineIDs)
			if err != nil {
				return err
			}
			count, err = ledger.NewService(tx, policy).SetBankStatementLinesExcluded(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.LineIDs, body.Excluded)
			if err != nil {
				return err
			}
			return finish(tx)
		})
		if err != nil {
			return reviewAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]int{"count": count})
	})
}

func findReviewLine(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionBankStatementLines,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": id})
	if err != nil {
		return nil, ledger.ErrBankStatementLineNotFound
	}
	return rec, nil
}

func beginReviewLineLease(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, line *core.Record) (func(core.App) error, error) {
	importID := strings.TrimSpace(line.GetString("bank_statement_import"))
	if importID == "" {
		return nil, ledger.ErrBankStatementLineNotFound
	}
	return beginStaffActionLease(e, tx, tenant, editlock.ResourceBankStatementImports, importID)
}

func beginBulkReviewLease(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, lineIDs []int64) (func(core.App) error, error) {
	var finishers []func(core.App) error
	seen := map[string]bool{}
	for _, id := range lineIDs {
		line, err := findReviewLine(tx, tenant.Company.Id, id)
		if err != nil {
			return nil, err
		}
		importID := strings.TrimSpace(line.GetString("bank_statement_import"))
		if importID == "" || seen[importID] {
			continue
		}
		seen[importID] = true
		finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceBankStatementImports, importID)
		if err != nil {
			return nil, err
		}
		if finish != nil {
			finishers = append(finishers, finish)
		}
	}
	return func(tx core.App) error {
		for _, finish := range finishers {
			if err := finish(tx); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func reviewAPIError(e *core.RequestEvent, err error) error {
	var locked *editlock.Locked
	if errors.As(err, &locked) {
		return writeStaffLocked(e, locked)
	}
	var lost *editlock.Lost
	if errors.As(err, &lost) {
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	}
	return bankStatementResponse(e, 0, nil, err)
}
