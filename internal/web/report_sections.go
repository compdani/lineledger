package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

func registerStatementSectionRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, base string) {
	registerCashFlowActivityRoute(r, policy, base)
	for _, statement := range []string{"income-statement", "balance-sheet", "cash-flow"} {
		path := base + "/" + statement + "/sections"
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			r.Route(method, path, func(e *core.RequestEvent) error {
				tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
				if err != nil {
					return err
				}
				if method == http.MethodGet && e.Request.URL.Query().Get("picker") == "accounts" {
					return reportSectionAccountOptions(e, tenant.Company.Id, statement)
				}
				var sections []reporting.StatementSection
				if method == http.MethodPut {
					if err := decodeStrictJSON(e, &sections); err != nil {
						return err
					}
				}
				err = e.App.RunInTransaction(func(tx core.App) error {
					if _, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
						AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
					}); err != nil {
						return err
					}
					if method == http.MethodPut {
						if sections == nil {
							sections = []reporting.StatementSection{}
						}
						return reporting.SaveStatementSections(e.Request.Context(), tx, tenant.Company.Id, statement, sections)
					}
					var err error
					sections, err = reporting.StatementSections(tx, tenant.Company.Id, statement)
					return err
				})
				if err != nil {
					return documentAPIError(e, err)
				}
				return e.JSON(http.StatusOK, map[string]any{"items": sections})
			})
		}
	}
}

func reportSectionAccountOptions(e *core.RequestEvent, company, statement string) error {
	type option struct {
		ID               int64  `db:"public_id" json:"id"`
		Code             string `db:"code" json:"code"`
		Name             string `db:"name" json:"name"`
		Type             string `db:"type" json:"type"`
		Subtype          string `db:"subtype" json:"subtype"`
		CashFlowActivity string `db:"cash_flow_activity" json:"cash_flow_activity,omitempty"`
	}
	columns := "public_id, code, name, type, subtype"
	filter := "type IN ('asset', 'liability', 'equity')"
	switch statement {
	case "income-statement":
		filter = "type IN ('income', 'expense')"
	case "cash-flow":
		filter += " AND subtype != 'bank'"
		columns += ", cash_flow_activity"
	}
	rows := make([]option, 0)
	err := e.App.DB().NewQuery("SELECT " + columns + " FROM accounts WHERE company = {:company} AND deleted_at = '' AND " + filter +
		" ORDER BY code, public_id").Bind(dbx.Params{"company": company}).WithContext(e.Request.Context()).All(&rows)
	if err != nil {
		return e.InternalServerError("Couldn't load the report account options.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": rows})
}
