package companies

import (
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// ReseedForImport gives a company whose data was wiped the same starting data
// a company set up to import from QuickBooks receives: the required accounts,
// payment terms and methods, and the default tax agency and codes. The company
// is marked to start from an import again. The caller owns the transaction.
func ReseedForImport(txApp core.App, company *core.Record, actor *access.Principal) error {
	if company == nil || actor == nil {
		return fmt.Errorf("reseed company: missing company or actor")
	}
	rows := BuildChart(company.GetString("industry"), company.GetString("organization_type"), true, nil)
	ids, err := seedChart(txApp, company.Id, actor, SeedRows(rows), true)
	if err != nil {
		return err
	}
	if err := setDefaultInventoryAccounts(txApp, company, rows, ids); err != nil {
		return err
	}
	if err := seedPaymentTerms(txApp, company.Id); err != nil {
		return err
	}
	if err := seedPaymentMethods(txApp, company.Id); err != nil {
		return err
	}
	taxPayableID := seedTaxPayableID(rows, ids)
	if err := seedTax(txApp, company.Id, taxPayableID); err != nil {
		return err
	}
	if number := company.GetString("tax_number"); number != "" {
		if err := applyTaxNumber(txApp, company.Id, taxPayableID, number); err != nil {
			return err
		}
	}
	settings := map[string]any{}
	if err := company.UnmarshalJSONField("settings", &settings); err != nil || settings == nil {
		settings = map[string]any{}
	}
	// Invoice settings store the account's public ID inside JSON.
	if invoice, ok := settings["invoice_settings"].(map[string]any); ok {
		delete(invoice, "default_sales_account_id")
	}
	company.Set("multicurrency_enabled", false)
	setup, _ := settings["setup"].(map[string]any)
	if setup == nil {
		setup = map[string]any{}
	}
	setup["start_mode"] = StartModeImport
	settings["setup"] = setup
	company.Set("settings", settings)
	return txApp.Save(company)
}
