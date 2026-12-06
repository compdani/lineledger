package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/apiv1"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
)

const referenceListsPath = APIPrefix + "/companies/{slug}/reference-lists/{kind}"

// RegisterReferenceListRoutes mounts the settings lists. Reads project the
// company's rows; writes delegate to the REST v1 adapters so the staff editors
// and machine clients share one set of validation and audit rules.
func RegisterReferenceListRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.POST(APIPrefix+"/companies/{slug}/settings/lists/{list}/import/{mode}", func(e *core.RequestEvent) error {
		return importReferenceList(e, policy)
	})
	r.GET(APIPrefix+"/companies/{slug}/settings/lists/{list}/account-options", func(e *core.RequestEvent) error {
		return listAccountOptions(e, policy)
	})
	r.GET(APIPrefix+"/companies/{slug}/form-options/{purpose}/{kind}", func(e *core.RequestEvent) error {
		return listFormOptions(e, policy)
	})
	r.GET(referenceListsPath, func(e *core.RequestEvent) error {
		return listReferenceList(e, policy)
	})
	r.POST(referenceListsPath, func(e *core.RequestEvent) error {
		return saveReferenceList(e, policy)
	})
	r.PUT(referenceListsPath+"/{id}", func(e *core.RequestEvent) error {
		return saveReferenceList(e, policy)
	})
	r.DELETE(referenceListsPath+"/{id}", func(e *core.RequestEvent) error {
		return deleteReferenceList(e, policy)
	})
}

func saveReferenceList(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeReferenceListWrite(e, policy)
	if err != nil {
		return err
	}
	return apiv1.StaffSaveReferenceList(e, e.App, tenant, strings.TrimSpace(e.Request.PathValue("kind")))
}

func deleteReferenceList(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeReferenceListWrite(e, policy)
	if err != nil {
		return err
	}
	return apiv1.StaffDeleteReferenceList(e, e.App, tenant, strings.TrimSpace(e.Request.PathValue("kind")))
}

// authorizeReferenceListWrite uses the lists section, matching Laravel's
// settings/lists route gate and the edit-lock resource requirements.
func authorizeReferenceListWrite(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	if policy == nil {
		return nil, e.InternalServerError("Reference list routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionLists)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func listReferenceList(e *core.RequestEvent, policy *access.Access) error {
	kind := strings.TrimSpace(e.Request.PathValue("kind"))
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
	if err != nil {
		return err
	}
	var rows []map[string]any
	switch kind {
	case "payment-terms":
		rows, err = referenceRows(e.App, tenant.Company.Id, "payment_terms", "", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":        int64(rec.GetFloat("public_id")),
				"record_id": rec.Id,
				"name":      rec.GetString("name"),
				"days":      int64(rec.GetFloat("days")),
				"is_active": rec.GetBool("is_active"),
			}
		})
		sort.SliceStable(rows, func(i, j int) bool {
			left, _ := rows[i]["days"].(int64)
			right, _ := rows[j]["days"].(int64)
			if left != right {
				return left < right
			}
			return rows[i]["name"].(string) < rows[j]["name"].(string)
		})
	case "payment-methods":
		rows, err = referenceRows(e.App, tenant.Company.Id, "payment_methods", "", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":        int64(rec.GetFloat("public_id")),
				"record_id": rec.Id,
				"name":      rec.GetString("name"),
				"is_cheque": rec.GetBool("is_cheque"),
				"is_card":   rec.GetBool("is_card"),
				"is_active": rec.GetBool("is_active"),
			}
		})
	case "item-categories":
		rows, err = referenceRows(e.App, tenant.Company.Id, "item_categories", "", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":          int64(rec.GetFloat("public_id")),
				"record_id":   rec.Id,
				"name":        rec.GetString("name"),
				"parent_id":   relationPublicIDForCompany(e.App, tenant.Company.Id, "item_categories", rec.GetString("parent")),
				"parent_name": relationNameForCompany(e.App, tenant.Company.Id, "item_categories", rec.GetString("parent")),
				"is_active":   rec.GetBool("is_active"),
			}
		})
	case "asset-categories":
		rows, err = referenceRows(e.App, tenant.Company.Id, "asset_categories", "deleted_at = ''", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":                       int64(rec.GetFloat("public_id")),
				"record_id":                rec.Id,
				"name":                     rec.GetString("name"),
				"description":              rec.GetString("description"),
				"default_asset_account_id": relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("asset_account")),
				"default_accumulated_depreciation_account_id": relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("accum_depreciation_account")),
				"default_depreciation_expense_account_id":     relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("depreciation_expense_account")),
				"default_useful_life_months":                  int64(rec.GetFloat("default_useful_life_months")),
				"is_active":                                   rec.GetBool("is_active"),
			}
		})
	case "classifications":
		rows, err = referenceRows(e.App, tenant.Company.Id, "classifications", "", apiv1.ProjectDimensionReference)
	case "locations":
		rows, err = referenceRows(e.App, tenant.Company.Id, "locations", "", apiv1.ProjectDimensionReference)
	case "funds":
		rows, err = referenceRows(e.App, tenant.Company.Id, "funds", "", apiv1.ProjectDimensionReference)
		sort.SliceStable(rows, func(i, j int) bool {
			left, right := rows[i]["is_default"] == true, rows[j]["is_default"] == true
			if left != right {
				return left
			}
			return rowSortKey(rows[i]) < rowSortKey(rows[j])
		})
	case "tax-agencies":
		rows, err = referenceRows(e.App, tenant.Company.Id, ledger.CollectionTaxAgencies, "", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":                  int64(rec.GetFloat("public_id")),
				"record_id":           rec.Id,
				"name":                rec.GetString("name"),
				"registration_number": rec.GetString("registration_number"),
				"payable_account_id":  relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("liability_account")),
				"is_active":           rec.GetBool("is_active"),
			}
		})
	case "tax-codes":
		rows, err = referenceRows(e.App, tenant.Company.Id, ledger.CollectionTaxCodes, "", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":             int64(rec.GetFloat("public_id")),
				"record_id":      rec.Id,
				"code":           rec.GetString("code"),
				"name":           rec.GetString("name"),
				"rate":           rec.GetString("rate"),
				"agency_id":      relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionTaxAgencies, rec.GetString("tax_agency")),
				"applies_to":     rec.GetString("applies_to"),
				"is_recoverable": rec.GetBool("is_recoverable"),
				"is_active":      rec.GetBool("is_active"),
			}
		})
		// Laravel orders the tax-code list by code, not by name.
		sort.SliceStable(rows, func(i, j int) bool {
			return rows[i]["code"].(string) < rows[j]["code"].(string)
		})
	case "tax-authorities":
		// Laravel's TaxAuthorityCatalog convenience list: US state revenue
		// departments not already set up. Nothing is created until an agency
		// is saved; the entry only suggests the agency and payable names.
		existingAgencies, agenciesErr := referenceRows(e.App, tenant.Company.Id, ledger.CollectionTaxAgencies, "", func(rec *core.Record) map[string]any {
			return map[string]any{"name": rec.GetString("name")}
		})
		if agenciesErr != nil {
			return e.InternalServerError("Couldn't load the tax authority catalog.", agenciesErr)
		}
		taken := make(map[string]bool, len(existingAgencies))
		for _, row := range existingAgencies {
			if name, ok := row["name"].(string); ok {
				taken[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
		catalog := make([]map[string]any, 0, len(companies.USRegions))
		for _, region := range companies.USRegions {
			name := region.Name + " Department of Revenue"
			if taken[strings.ToLower(name)] {
				continue
			}
			catalog = append(catalog, map[string]any{
				"key":          "US-" + region.Code,
				"name":         name,
				"account_name": region.Name + " Sales Tax Payable",
			})
		}
		return e.JSON(http.StatusOK, struct {
			Kind  string           `json:"kind"`
			Items []map[string]any `json:"items"`
		}{"tax-authorities", catalog})
	case "items":
		rows, err = referenceRows(e.App, tenant.Company.Id, "items", "deleted_at = '' && is_active = true", func(rec *core.Record) map[string]any {
			return map[string]any{
				"id":                            int64(rec.GetFloat("public_id")),
				"record_id":                     rec.Id,
				"sku":                           rec.GetString("sku"),
				"track_inventory":               rec.GetBool("track_inventory"),
				"name":                          rec.GetString("name"),
				"description":                   rec.GetString("description"),
				"is_active":                     rec.GetBool("is_active"),
				"income_account_id":             relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("income_account")),
				"expense_account_id":            relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, rec.GetString("expense_account")),
				"default_price_cents":           rec.GetInt64("default_price_cents"),
				"default_tax_code_id":           relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionTaxCodes, rec.GetString("default_tax_code")),
				"default_secondary_tax_code_id": relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionTaxCodes, rec.GetString("default_secondary_tax_code")),
			}
		})
	default:
		return e.NotFoundError("The requested reference list wasn't found.", nil)
	}
	if err != nil {
		return e.InternalServerError("Couldn't load the reference list.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}{kind, rows})
}

func referenceRows(
	app core.App,
	companyID, collection, extraFilter string,
	project func(*core.Record) map[string]any,
) ([]map[string]any, error) {
	filter := "company = {:company}"
	if extraFilter != "" {
		filter += " && " + extraFilter
	}
	records, err := app.FindRecordsByFilter(
		collection,
		filter,
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		rows = append(rows, project(rec))
	}
	sort.SliceStable(rows, func(i, j int) bool {
		left := rowSortKey(rows[i])
		right := rowSortKey(rows[j])
		if left != right {
			return left < right
		}
		return rowID(rows[i]) < rowID(rows[j])
	})
	return rows, nil
}

// relationPublicIDForCompany projects a relation's public id only when the
// related row belongs to the same company. A corrupt or hand-edited relation
// must not leak another tenant's numeric id through a read projection.
func relationPublicIDForCompany(app core.App, companyID, collection, recordID string) int64 {
	if app == nil || recordID == "" {
		return 0
	}
	rec, err := app.FindRecordById(collection, recordID)
	if err != nil || rec == nil || rec.GetString("company") != companyID {
		return 0
	}
	return int64(rec.GetFloat("public_id"))
}

// relationNameForCompany projects a related row's name only when it belongs to
// the same company.
func relationNameForCompany(app core.App, companyID, collection, recordID string) string {
	if app == nil || recordID == "" {
		return ""
	}
	rec, err := app.FindRecordById(collection, recordID)
	if err != nil || rec == nil || rec.GetString("company") != companyID {
		return ""
	}
	return rec.GetString("name")
}

func rowSortKey(row map[string]any) string {
	for _, key := range []string{"name", "code", "sku"} {
		if value, ok := row[key].(string); ok {
			return strings.ToLower(value)
		}
	}
	return ""
}

func rowID(row map[string]any) int64 {
	if value, ok := row["id"].(int64); ok {
		return value
	}
	return 0
}

func listAccountOptions(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
	if err != nil {
		return err
	}
	filter, collection := "", ""
	var savedFields []string
	switch e.Request.PathValue("list") {
	case "items":
		filter = "(" + itemAccountFilter + ") OR subtype IN ('inventory', 'cost_of_goods_sold', 'expense')"
		collection = ledger.CollectionItems
		savedFields = []string{"income_account", "expense_account", "inventory_asset_account", "cogs_account"}
	case "asset-categories":
		filter = "subtype = 'fixed_asset' OR type = 'expense'"
		collection = ledger.CollectionAssetCategories
		savedFields = []string{"asset_account", "accum_depreciation_account", "depreciation_expense_account"}
	case "tax-agencies":
		filter = "subtype = 'tax_payable'"
		collection = ledger.CollectionTaxAgencies
		savedFields = []string{"liability_account"}
	default:
		return e.NotFoundError("The requested list wasn't found.", nil)
	}

	params := dbx.Params{"company": tenant.Company.Id}
	selected := make([]string, 0, len(savedFields))
	if raw := e.Request.URL.Query().Get("editing_id"); raw != "" {
		id, err := positivePublicID(raw)
		if err != nil {
			return e.NotFoundError("The requested list entry wasn't found.", nil)
		}
		entryFilter := "company = {:company} && public_id = {:id}"
		if collection != ledger.CollectionTaxAgencies {
			entryFilter += " && deleted_at = ''"
		}
		entry, err := e.App.FindFirstRecordByFilter(collection, entryFilter, dbx.Params{"company": tenant.Company.Id, "id": id})
		if errors.Is(err, sql.ErrNoRows) {
			return e.NotFoundError("The requested list entry wasn't found.", nil)
		}
		if err != nil {
			return e.InternalServerError("Couldn't load the list entry.", err)
		}
		for _, field := range savedFields {
			if id := entry.GetString(field); id != "" {
				params[field] = id
				selected = append(selected, "{:"+field+"}")
			}
		}
	}
	filter = "(is_active = true AND (" + filter + "))"
	if len(selected) > 0 {
		filter += " OR id IN (" + strings.Join(selected, ", ") + ")"
	}
	type option struct {
		ID      int64  `db:"public_id" json:"id"`
		Code    string `db:"code" json:"code"`
		Name    string `db:"name" json:"name"`
		Type    string `db:"type" json:"type"`
		Subtype string `db:"subtype" json:"subtype"`
		Active  bool   `db:"is_active" json:"active"`
	}
	items := make([]option, 0)
	err = e.App.DB().NewQuery(`
		SELECT public_id, code, name, type, subtype, is_active
		FROM accounts
		WHERE company = {:company} AND deleted_at = '' AND (` + filter + `)
		ORDER BY code, public_id
	`).Bind(params).WithContext(e.Request.Context()).All(&items)
	if err != nil {
		return e.InternalServerError("Couldn't load the account options.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}
