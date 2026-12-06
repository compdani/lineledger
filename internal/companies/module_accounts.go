package companies

import (
	"database/sql"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

// ensureModuleAccounts mirrors the account and fund backfills on the Laravel
// settings save. The caller commits the settings and account audit rows together.
func ensureModuleAccounts(txApp core.App, company *core.Record, actor *access.Principal) error {
	if company.GetBool(FeatureFunds) && company.GetString("contribution_method") == "restricted_fund" {
		if err := ensureDefaultFund(txApp, company, actor); err != nil {
			return err
		}
	}
	if company.GetBool(FeatureFundraising) {
		if _, err := ledger.EnsureFundraisingAccounts(txApp, company, actor); err != nil {
			return err
		}
	}
	if company.GetBool(FeatureInventory) {
		return ensureInventoryAccounts(txApp, company, actor)
	}
	// Laravel's EnsurePayrollAccounts is Canadian-only.
	return nil
}

func ensureInventoryAccounts(tx core.App, company *core.Record, actor *access.Principal) error {
	fields := map[string]string{
		"inventory":          "default_inventory_asset_account",
		"cost_of_goods_sold": "default_cogs_account",
	}
	defaults := map[string]any{}
	for _, row := range usCoreAccounts {
		field, isInventory := fields[row.Subtype]
		if !isInventory {
			continue
		}
		account, err := tx.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && code = {:code}",
			dbx.Params{"company": company.Id, "code": row.Code})
		var id string
		switch {
		case errors.Is(err, sql.ErrNoRows):
			seed := AccountSeed{Code: row.Code, Name: row.Name, Subtype: row.Subtype, IsSystem: row.IsSystem}
			ids, err := seedChart(tx, company.Id, actor, []AccountSeed{seed}, false)
			if err != nil {
				return err
			}
			id = ids[row.Code]
		case err != nil:
			return err
		default:
			id = account.Id
		}

		if company.GetString(field) == "" {
			company.Set(field, id)
			defaults[field] = id
		}
	}
	if len(defaults) == 0 {
		return nil
	}
	return audit.Append(tx, audit.Event{
		CompanyID: company.Id, ActorCollection: actor.Collection, ActorID: actor.ActorID,
		RequestDetails: actor.AuditRequest, Action: "company.inventory_defaults_backfilled",
		ResourceType: "company", ResourceID: company.Id, Payload: defaults,
	})
}

func ensureDefaultFund(txApp core.App, company *core.Record, actor *access.Principal) error {
	_, err := txApp.FindFirstRecordByFilter("funds", "company = {:company} && is_default = true", dbx.Params{"company": company.Id})
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	publicID, err := ledger.NextSequence(txApp, "funds.public_id")
	if err != nil {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId("funds")
	if err != nil {
		return err
	}
	fund := core.NewRecord(col)
	fund.Load(map[string]any{"company": company.Id, "public_id": publicID, "name": "General Fund", "fund_type": "general", "is_default": true, "is_active": true})
	if err := txApp.Save(fund); err != nil {
		return err
	}
	return audit.Append(txApp, audit.Event{
		CompanyID: company.Id, ActorCollection: actor.Collection, ActorID: actor.ActorID,
		RequestDetails: actor.AuditRequest, Action: "fund.created", ResourceType: "fund",
		ResourceID: fund.Id, Payload: map[string]any{"attributes": ledger.AuditModelAttributes(fund)},
	})
}
