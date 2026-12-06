package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const inventorySettingsPath = APIPrefix + "/companies/{slug}/settings/inventory"

type inventorySettingsResponse struct {
	CostingMethod               string `json:"costing_method"`
	CanChangeCostingMethod      bool   `json:"can_change_costing_method"`
	DefaultInventoryAccountID   int64  `json:"default_inventory_asset_account_id"`
	DefaultInventoryAccountName string `json:"default_inventory_asset_account_name,omitempty"`
	DefaultCOGSAccountID        int64  `json:"default_cogs_account_id"`
	DefaultCOGSAccountName      string `json:"default_cogs_account_name,omitempty"`
}

func serveInventorySettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
	if err != nil {
		return err
	}
	if kind := e.Request.URL.Query().Get("picker"); kind != "" {
		return respondFormOptions(e, tenant, "inventory-settings", kind)
	}
	return inventorySettingsResult(e, tenant.Company)
}

func saveInventorySettings(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
	if err != nil {
		return err
	}
	var body struct {
		CostingMethod             json.RawMessage `json:"costing_method"`
		DefaultInventoryAccountID int64           `json:"default_inventory_asset_account_id"`
		DefaultCOGSAccountID      int64           `json:"default_cogs_account_id"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	var saved *core.Record
	err = e.App.RunInTransaction(func(txApp core.App) error {
		current, err := policy.AuthorizeSection(txApp, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionSettings)
		if err != nil {
			return err
		}
		company := current.Company
		changeable, err := inventoryCostingChangeable(txApp, company.Id)
		if err != nil {
			return err
		}
		fields := map[string][]string{}
		if changeable {
			var method string
			if json.Unmarshal(body.CostingMethod, &method) != nil || (strings.TrimSpace(method) != "fifo" && strings.TrimSpace(method) != "weighted_average") {
				fields["costing_method"] = []string{"Choose FIFO or weighted average."}
			} else {
				company.Set("inventory_costing_method", strings.TrimSpace(method))
			}
		}
		for _, account := range []struct {
			field    string
			relation string
			id       int64
		}{
			{"default_inventory_asset_account_id", "default_inventory_asset_account", body.DefaultInventoryAccountID},
			{"default_cogs_account_id", "default_cogs_account", body.DefaultCOGSAccountID},
		} {
			if account.id == 0 {
				company.Set(account.relation, "")
				continue
			}
			rec, err := txApp.FindFirstRecordByFilter(ledger.CollectionAccounts,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				map[string]any{"company": company.Id, "id": account.id})
			if errors.Is(err, sql.ErrNoRows) {
				fields[account.field] = []string{"The selected account is invalid."}
				continue
			}
			if err != nil {
				return err
			}
			company.Set(account.relation, rec.Id)
		}
		if len(fields) > 0 {
			return &ledger.V1FieldErrors{Fields: fields}
		}
		if err := txApp.Save(company); err != nil {
			return err
		}
		saved = company
		return nil
	})
	if err != nil {
		return documentAPIError(e, err)
	}
	return inventorySettingsResult(e, saved)
}

func inventoryCostingChangeable(app core.App, companyID string) (bool, error) {
	var count int
	err := app.DB().NewQuery(
		"SELECT COUNT(*) FROM " + ledger.CollectionStockMovements + " WHERE company = {:company}",
	).Bind(map[string]any{"company": companyID}).Row(&count)
	return count == 0, err
}

func inventorySettingsResult(e *core.RequestEvent, company *core.Record) error {
	changeable, err := inventoryCostingChangeable(e.App, company.Id)
	if err != nil {
		return documentAPIError(e, err)
	}
	out := inventorySettingsResponse{
		CostingMethod:          company.GetString("inventory_costing_method"),
		CanChangeCostingMethod: changeable,
	}
	if out.CostingMethod == "" {
		out.CostingMethod = "weighted_average"
	}
	project := func(relation string) (int64, string) {
		id := company.GetString(relation)
		if id == "" {
			return 0, ""
		}
		rec, err := e.App.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && id = {:id} && deleted_at = ''",
			map[string]any{"company": company.Id, "id": id})
		if err != nil {
			return 0, ""
		}
		return int64(rec.GetFloat("public_id")), rec.GetString("name")
	}
	out.DefaultInventoryAccountID, out.DefaultInventoryAccountName = project("default_inventory_asset_account")
	out.DefaultCOGSAccountID, out.DefaultCOGSAccountName = project("default_cogs_account")
	return e.JSON(http.StatusOK, out)
}
