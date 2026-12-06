package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type reportActionOption struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
	Code  string `json:"code,omitempty"`
}

func registerReportActionRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, base string) {
	ar := base + "/unattributed-ar"
	r.GET(ar+"/customers", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		contacts, err := e.App.FindRecordsByFilter(ledger.CollectionContacts,
			"company = {:company} && deleted_at = '' && is_customer = true && is_active = true && display_name ~ {:q}",
			"display_name", 25, 0, dbx.Params{"company": tenant.Company.Id, "q": strings.TrimSpace(e.Request.URL.Query().Get("q"))})
		if err != nil {
			return documentAPIError(e, err)
		}
		options := make([]reportActionOption, 0, len(contacts))
		for _, contact := range contacts {
			options = append(options, reportActionOption{ID: contact.GetInt64("public_id"), Label: contact.GetString("display_name")})
		}
		return e.JSON(http.StatusOK, options)
	})
	r.POST(ar+"/assign", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var input struct {
			Customer int64   `json:"customer_id"`
			Lines    []int64 `json:"line_ids"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		count, err := ledger.NewService(e.App, policy).AssignUnattributedAR(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.Customer, input.Lines)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]int64{"updated": count})
	})
	deferred := base + "/statement-of-operations/recognize-deferred"
	r.GET(deferred, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		if !ledger.CanRecognizeDeferredContribution(tenant.Company) {
			return access.ToAPIError(e, access.ErrSectionForbidden)
		}
		accounts, err := e.App.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && deleted_at = '' && is_active = true && (type = 'liability' || type = 'income')",
			"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return documentAPIError(e, err)
		}
		byType := map[string][]reportActionOption{"liability": {}, "income": {}}
		for _, account := range accounts {
			kind := account.GetString("type")
			byType[kind] = append(byType[kind], reportActionOption{ID: account.GetInt64("public_id"), Code: account.GetString("code"), Label: account.GetString("name")})
		}
		now := time.Now().UTC()
		if loc, err := time.LoadLocation(tenant.Company.GetString("timezone")); err == nil {
			now = now.In(loc)
		}
		return e.JSON(http.StatusOK, map[string]any{"liabilities": byType["liability"], "revenues": byType["income"], "date": now.Format(time.DateOnly), "warn_date": tenant.Company.GetString("warn_date")})
	})
	r.POST(deferred, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var input ledger.DeferredContributionInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := ledger.NewService(e.App, policy).RecognizeDeferredContribution(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if errors.Is(err, ledger.ErrWarningConfirmation) {
			return e.Error(http.StatusConflict, err.Error(), nil)
		}
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
}
