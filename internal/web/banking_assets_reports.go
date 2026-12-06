package web

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterBankingAssetsReportsRoutes mounts Work Items 35 (Banking deposits,
// cheques, account register), 36 (Fixed Assets register, depreciation,
// disposal), and 39 (Profit & Loss and Balance Sheet statements).
func RegisterBankingAssetsReportsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	registerBankingDocumentRoutes(r, policy, service)

	// Transfers.
	r.GET(base+"/transfers", func(e *core.RequestEvent) error {
		return listTransfers(e, policy)
	})
	r.GET(base+"/transfers/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested transfer wasn't found.", nil)
		}
		result, err := service.GetTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, projectStaffTransfer(e.App, tenant.Company, result))
	})
	r.POST(base+"/transfers", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var input ledger.TransferInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid transfer without a body ID.", nil)
		}
		res, err := service.SaveTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/transfers/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested transfer wasn't found.", nil)
		}
		var input ledger.TransferInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid transfer without a body ID.", nil)
		}
		input.ID = id
		var result ledger.TransferResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTransfers,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionTransfers, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).SaveTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base+"/transfers/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested transfer wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionTransfers, id, func(s *ledger.Service) (ledger.TransferResult, error) {
				return s.PostTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionTransfers, id, func(s *ledger.Service) (ledger.TransferResult, error) {
				return s.VoidTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested transfer action wasn't found.", nil)
		}
	})
	r.DELETE(base+"/transfers/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested transfer wasn't found.", nil)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTransfers,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionTransfers, record.Id)
			if err != nil {
				return err
			}
			if err := ledger.NewService(tx, policy).DeleteDraftTransfer(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})

	// The banking page lists only active bank and credit-card accounts.
	r.GET(base+"/banking/register/accounts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		type registerAccount struct {
			ID   int64  `db:"public_id" json:"id"`
			Code string `db:"code" json:"code"`
			Name string `db:"name" json:"name"`
		}
		items := make([]registerAccount, 0)
		err = e.App.DB().NewQuery(`
			SELECT public_id, code, name FROM accounts
			WHERE company = {:company} AND deleted_at = '' AND is_active = 1
			  AND subtype IN ('bank', 'credit_card')
			ORDER BY code, public_id
		`).Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(e.Request.Context()).All(&items)
		if err != nil {
			return e.InternalServerError("Couldn't load bank register accounts.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	// Other account types need Accounting too, checked in AccountRegister.
	r.GET(base+"/accounts/{id}/register", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested account wasn't found.", nil)
		}
		reg, err := service.AccountRegister(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			id,
			strings.TrimSpace(e.Request.URL.Query().Get("from")),
			strings.TrimSpace(e.Request.URL.Query().Get("to")),
			strings.TrimSpace(e.Request.URL.Query().Get("source")),
		)
		if err != nil {
			if errors.Is(err, ledger.ErrAccountNotFound) || errors.Is(err, ledger.ErrDocumentNotFound) {
				return e.NotFoundError("The requested account wasn't found.", nil)
			}
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, reg)
	})

	// Fixed Assets
	r.GET(base+"/asset-categories", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		records, err := e.App.FindRecordsByFilter(ledger.CollectionAssetCategories,
			"company = {:company} && deleted_at = ''", "name", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load asset categories.", err)
		}
		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			items = append(items, map[string]any{
				"id":                              record.GetInt64("public_id"),
				"name":                            record.GetString("name"),
				"description":                     record.GetString("description"),
				"is_active":                       record.GetBool("is_active"),
				"asset_account_id":                lookupPublicID(e.App, ledger.CollectionAccounts, record.GetString("asset_account")),
				"accum_depreciation_account_id":   lookupPublicID(e.App, ledger.CollectionAccounts, record.GetString("accum_depreciation_account")),
				"depreciation_expense_account_id": lookupPublicID(e.App, ledger.CollectionAccounts, record.GetString("depreciation_expense_account")),
				"default_useful_life_months":      record.GetInt("default_useful_life_months"),
			})
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})
	r.POST(base+"/asset-categories", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
		if err != nil {
			return err
		}
		var input ledger.AssetCategoryInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		res, err := service.SaveAssetCategory(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.GET(base+"/assets", func(e *core.RequestEvent) error {
		return listSubledgerDocs(e, policy, auth.SectionAccounting, ledger.CollectionAssets, "asset_no,name,description,serial_number,location,acquired_date,in_service_date,cost_cents,salvage_value_cents,useful_life_months,accumulated_depreciation_cents,auto_depreciate,status,disposed_at,notes,is_active,updated")
	})
	r.GET(base+"/assets/depreciation-drafts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		type draftRow struct {
			Period        string `db:"period"`
			EntryPublicID int64  `db:"entry_public_id"`
			EntryNo       string `db:"entry_no"`
			EntryDate     string `db:"entry_date"`
			EntryStatus   string `db:"entry_status"`
			AmountCents   int64  `db:"amount_cents"`
			AssetCount    int64  `db:"asset_count"`
		}
		rows := make([]draftRow, 0)
		err = e.App.DB().NewQuery(`
			SELECT substr(d.period, 1, 7) AS period,
			       j.public_id AS entry_public_id,
			       j.entry_no AS entry_no,
			       j.entry_date AS entry_date,
			       CASE WHEN j.is_posted = 1 THEN 'posted' ELSE 'draft' END AS entry_status,
			       SUM(d.amount_cents) AS amount_cents,
			       COUNT(*) AS asset_count
			FROM asset_depreciation_entries d
			JOIN journal_entries j ON j.id = d.journal_entry AND j.company = d.company
			WHERE d.company = {:company}
			GROUP BY substr(d.period, 1, 7), j.public_id, j.entry_no, j.entry_date, j.is_posted
			ORDER BY period DESC, j.public_id DESC`).
			Bind(dbx.Params{"company": tenant.Company.Id}).All(&rows)
		if err != nil {
			return e.InternalServerError("Couldn't load depreciation drafts.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": rows})
	})
	r.GET(base+"/assets/source-prefill", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		id, err := positivePublicID(query.Get("source_id"))
		if err != nil {
			return e.NotFoundError("The requested source line wasn't found.", nil)
		}
		prefill, err := ledger.ResolveAssetSource(e.Request.Context(), e.App, tenant.Company.Id, query.Get("source_type"), id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, prefill)
	})
	r.GET(base+"/assets/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested asset wasn't found.", nil)
		}
		result, err := ledger.NewService(e.App, policy).GetAsset(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base+"/assets", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		var input ledger.AssetInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one new asset without a body ID.", nil)
		}
		res, err := service.SaveAsset(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/assets/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested asset wasn't found.", nil)
		}
		var input ledger.AssetInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one asset without a body ID.", nil)
		}
		input.ID = id
		var result ledger.AssetResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionAssets,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionAssets, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).SaveAsset(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	for _, action := range []string{"archive", "restore", "delete"} {
		method, path := http.MethodPost, base+"/assets/{id}/actions/"+action
		if action == "delete" {
			method, path = http.MethodDelete, base+"/assets/{id}"
		}
		r.Route(method, path, func(e *core.RequestEvent) error {
			return changeAssetLifecycle(e, policy, action)
		})
	}
	r.POST(base+"/assets/{id}/actions/depreciate", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested asset wasn't found.", nil)
		}
		var body struct {
			Period string `json:"period"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		return runStaffLedgerAction(e, policy, tenant, editlock.ResourceAssets, id, func(txService *ledger.Service) (ledger.AssetDepreciationResult, error) {
			return txService.PostAssetDepreciation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.Period)
		})
	})
	r.POST(base+"/assets/{id}/actions/dispose", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested asset wasn't found.", nil)
		}
		var input ledger.AssetDisposalInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		return runStaffLedgerAction(e, policy, tenant, editlock.ResourceAssets, id, func(txService *ledger.Service) (ledger.AssetDisposalResult, error) {
			return txService.DisposeAsset(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
		})
	})

	// Financial Statements (P&L and Balance Sheet)
	r.GET(base+"/reports/profit-and-loss", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		report, err := service.CompareProfitAndLoss(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			strings.TrimSpace(e.Request.URL.Query().Get("from")),
			strings.TrimSpace(e.Request.URL.Query().Get("to")),
			e.Request.URL.Query().Get("compare"),
			e.Request.URL.Query().Get("preset"),
		)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, report)
	})
	r.GET(base+"/reports/balance-sheet", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		report, err := service.CompareBalanceSheet(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			strings.TrimSpace(e.Request.URL.Query().Get("as_of")),
			e.Request.URL.Query().Get("compare"),
			e.Request.URL.Query().Get("period_start"),
		)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, report)
	})
}

func listTransfers(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company} && deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("q")); search != "" {
		filter += " && (transfer_no ~ {:search} || memo ~ {:search})"
		params["search"] = search
	}
	page := parseListPage(query)
	sort := parseListSort(query, map[string]string{
		"transfer_no": "transfer_no", "transfer_date": "transfer_date",
		"from_amount_cents": "from_amount_cents", "status": "status",
	}, "transfer_date", "desc")
	total, err := countRecordsByFilter(e.App, ledger.CollectionTransfers, filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count transfers.", err)
	}
	records, err := e.App.FindRecordsByFilter(
		ledger.CollectionTransfers,
		filter,
		sort+",-public_id",
		page.Limit,
		page.Offset,
		params,
	)
	if err != nil {
		return e.InternalServerError("Couldn't load transfers.", err)
	}
	items := make([]staffTransfer, 0, len(records))
	for _, rec := range records {
		items = append(items, projectStaffTransfer(e.App, tenant.Company, ledger.TransferResult{
			ID: rec.GetInt64("public_id"), RecordID: rec.Id,
			TransferNo: rec.GetString("transfer_no"), TransferDate: rec.GetString("transfer_date"),
			FromAccountID:    accountPublicID(e.App, tenant.Company.Id, rec.GetString("from_account")),
			ToAccountID:      accountPublicID(e.App, tenant.Company.Id, rec.GetString("to_account")),
			FromCurrencyCode: rec.GetString("from_currency_code"), ToCurrencyCode: rec.GetString("to_currency_code"),
			Memo: rec.GetString("memo"), Status: rec.GetString("status"), Updated: rec.GetString("updated"),
			FromAmountCents: ledger.Cents(rec.GetInt64("from_amount_cents")),
			ToAmountCents:   ledger.Cents(rec.GetInt64("to_amount_cents")),
			HomeAmountCents: ledger.Cents(rec.GetInt64("home_amount_cents")), HasHomeAmount: rec.GetBool("has_home_amount_cents"),
		}))
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

type staffTransfer struct {
	ledger.TransferResult
	FromAccountLabel string `json:"from_account_label"`
	ToAccountLabel   string `json:"to_account_label"`
	FromCurrency     string `json:"from_currency_code"`
	ToCurrency       string `json:"to_currency_code"`
	HomeCurrency     string `json:"home_currency_code"`
}

func projectStaffTransfer(app core.App, company *core.Record, transfer ledger.TransferResult) staffTransfer {
	home := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if home == "" {
		home = "USD"
	}
	account := func(id int64, currency string) (string, string) {
		if currency == "" {
			currency = home
		}
		record, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": company.Id, "id": id})
		if err != nil {
			return "", currency
		}
		return record.GetString("code") + " — " + record.GetString("name"), currency
	}
	fromLabel, fromCurrency := account(transfer.FromAccountID, transfer.FromCurrencyCode)
	toLabel, toCurrency := account(transfer.ToAccountID, transfer.ToCurrencyCode)
	return staffTransfer{transfer, fromLabel, toLabel, fromCurrency, toCurrency, home}
}

func accountPublicID(app core.App, companyID, recordID string) int64 {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return 0
	}
	rec, err := app.FindRecordById(ledger.CollectionAccounts, recordID)
	if err != nil || rec == nil || rec.GetString("company") != companyID {
		return 0
	}
	return int64(rec.GetFloat("public_id"))
}

// changeAssetLifecycle mirrors the asset detail actions. Deletion leaves the
// depreciation records and all journal entries linked to the historical asset.
func changeAssetLifecycle(e *core.RequestEvent, policy *access.Access, action string) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested asset wasn't found.", nil)
	}
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeSection(tx, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionAccounting); err != nil {
			return access.ToAPIError(e, err)
		}
		record, err := tx.FindFirstRecordByFilter(ledger.CollectionAssets,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceAssets, record.Id)
		if err != nil {
			return err
		}
		if action == "delete" {
			// Release the lease before the row is soft-deleted: the lease guard
			// refuses a record whose deleted_at is already set.
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			record.Set("deleted_at", types.NowDateTime())
			return tx.Save(record)
		}
		record.Set("is_active", action == "restore")
		if err := tx.Save(record); err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		var apiErr *router.ApiError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return staffActionLeaseError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}
