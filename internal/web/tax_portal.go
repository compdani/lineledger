package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/stripe"
)

const (
	taxAgenciesPath = APIPrefix + "/companies/{slug}/tax-agencies"
	taxCodesPath    = APIPrefix + "/companies/{slug}/tax-codes"
	taxReturnsPath  = APIPrefix + "/companies/{slug}/tax-returns"
)

// RegisterTaxAndPortalRoutes mounts staff sales tax routes plus the
// customer and employee portal self-service projections.
func RegisterTaxAndPortalRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service, payments ...*stripe.Service) {
	var paymentService *stripe.Service
	if len(payments) > 0 {
		paymentService = payments[0]
	}
	r.GET(taxAgenciesPath, func(e *core.RequestEvent) error {
		return listTaxAgencies(e, policy)
	})
	r.POST(taxAgenciesPath, func(e *core.RequestEvent) error {
		return createTaxAgency(e, policy, service)
	})
	r.GET(taxCodesPath, func(e *core.RequestEvent) error {
		return listTaxCodes(e, policy)
	})
	r.POST(taxCodesPath, func(e *core.RequestEvent) error {
		return createTaxCode(e, policy, service)
	})
	r.GET(taxReturnsPath, func(e *core.RequestEvent) error {
		return listTaxReturns(e, policy)
	})
	r.POST(taxReturnsPath, func(e *core.RequestEvent) error {
		return prepareTaxReturn(e, policy, service)
	})
	r.POST(taxReturnsPath+"/{id}/actions/file", func(e *core.RequestEvent) error {
		return fileTaxReturn(e, policy, service)
	})
	r.POST(taxReturnsPath+"/{id}/actions/void", func(e *core.RequestEvent) error {
		return voidTaxReturn(e, policy, service)
	})
	registerTaxReturnPageRoutes(r, policy, service)
	registerPortalRoutes(r, policy, paymentService)
	registerEmployeePortalRoutes(r, policy, service)
}

func createTaxAgency(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionLists)
	if err != nil {
		return err
	}
	if service == nil {
		return e.InternalServerError("Tax routes are not configured.", nil)
	}
	var input ledger.TaxAgencyInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.SaveTaxAgency(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return taxAPIError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

func createTaxCode(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionLists)
	if err != nil {
		return err
	}
	if service == nil {
		return e.InternalServerError("Tax routes are not configured.", nil)
	}
	var input ledger.TaxCodeInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.SaveTaxCode(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return taxAPIError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

func prepareTaxReturn(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
	if err != nil {
		return err
	}
	if service == nil {
		return e.InternalServerError("Tax routes are not configured.", nil)
	}
	var input ledger.TaxReturnInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.PrepareTaxReturn(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return taxAPIError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

func fileTaxReturn(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
	if err != nil {
		return err
	}
	if service == nil {
		return e.InternalServerError("Tax routes are not configured.", nil)
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested tax return wasn't found.", nil)
	}
	var body struct {
		SettlementAccountID int64 `json:"settlement_account_id"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	result, err := service.FileTaxReturn(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.SettlementAccountID)
	if err != nil {
		return taxAPIError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func voidTaxReturn(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
	if err != nil {
		return err
	}
	if service == nil {
		return e.InternalServerError("Tax routes are not configured.", nil)
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested tax return wasn't found.", nil)
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if e.Request.ContentLength > 0 {
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
	}
	if body.Reason != "" {
		var result ledger.TaxFiling
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionTaxReturns, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).CancelTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.Reason)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}
	result, err := service.VoidTaxReturn(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return taxAPIError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func listTaxAgencies(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeTaxListsOrReports(e, policy)
	if err != nil {
		return err
	}
	records, err := e.App.FindRecordsByFilter(
		ledger.CollectionTaxAgencies,
		"company = {:company}",
		"public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return e.InternalServerError("Couldn't load tax agencies.", err)
	}
	items := make([]ledger.TaxAgencyResult, 0, len(records))
	for _, rec := range records {
		items = append(items, ledger.TaxAgencyResult{
			ID:                 int64(rec.GetFloat("public_id")),
			Name:               rec.GetString("name"),
			RegistrationNumber: rec.GetString("registration_number"),
			LiabilityAccountID: relationPublicID(e.App, ledger.CollectionAccounts, rec.GetString("liability_account")),
			IsActive:           rec.GetBool("is_active"),
			Created:            rec.GetDateTime("created").String(),
			Updated:            rec.GetDateTime("updated").String(),
		})
	}
	return e.JSON(http.StatusOK, struct {
		Items []ledger.TaxAgencyResult `json:"items"`
	}{items})
}

func listTaxCodes(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeTaxListsOrReports(e, policy)
	if err != nil {
		return err
	}
	records, err := e.App.FindRecordsByFilter(
		ledger.CollectionTaxCodes,
		"company = {:company}",
		"public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return e.InternalServerError("Couldn't load tax codes.", err)
	}
	items := make([]ledger.TaxCodeResult, 0, len(records))
	for _, rec := range records {
		items = append(items, ledger.TaxCodeResult{
			ID:            int64(rec.GetFloat("public_id")),
			TaxAgencyID:   relationPublicID(e.App, ledger.CollectionTaxAgencies, rec.GetString("tax_agency")),
			Code:          rec.GetString("code"),
			Name:          rec.GetString("name"),
			Rate:          rec.GetString("rate"),
			IsRecoverable: rec.GetBool("is_recoverable"),
			IsActive:      rec.GetBool("is_active"),
			Created:       rec.GetDateTime("created").String(),
			Updated:       rec.GetDateTime("updated").String(),
		})
	}
	return e.JSON(http.StatusOK, struct {
		Items []ledger.TaxCodeResult `json:"items"`
	}{items})
}

func listTaxReturns(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company} && deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if status := strings.TrimSpace(query.Get("status")); status != "" && status != "all" {
		filter += " && status = {:status}"
		params["status"] = laravelListStatus(ledger.CollectionTaxReturns, status)
	}
	if search := strings.TrimSpace(query.Get("q")); search != "" {
		filter += " && (tax_return_no ~ {:search} || (tax_agency.company = {:company} && tax_agency.name ~ {:search}))"
		params["search"] = search
	}
	page := parseListPage(query)
	sort := parseListSort(query, map[string]string{
		"tax_return_no": "tax_return_no", "period_end": "period_end", "status": "status",
		"net_cents": "net_tax_cents", "agency": "tax_agency.name",
	}, "period_end", "desc")
	total, err := countRecordsByFilter(e.App, ledger.CollectionTaxReturns, filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count tax returns.", err)
	}
	records, err := e.App.FindRecordsByFilter(
		ledger.CollectionTaxReturns,
		filter,
		sort+",-public_id",
		page.Limit,
		page.Offset,
		params,
	)
	if err != nil {
		return e.InternalServerError("Couldn't load tax returns.", err)
	}
	items := make([]ledger.TaxReturnResult, 0, len(records))
	for _, rec := range records {
		filedAt := ""
		if !rec.GetDateTime("filed_at").IsZero() {
			filedAt = rec.GetDateTime("filed_at").String()
		}
		items = append(items, ledger.TaxReturnResult{
			ID:               int64(rec.GetFloat("public_id")),
			TaxReturnNo:      rec.GetString("tax_return_no"),
			TaxAgencyID:      relationPublicID(e.App, ledger.CollectionTaxAgencies, rec.GetString("tax_agency")),
			PeriodStart:      rec.GetString("period_start"),
			PeriodEnd:        rec.GetString("period_end"),
			Status:           rec.GetString("status"),
			SalesTaxCents:    int64(rec.GetFloat("sales_tax_cents")),
			InputTaxCents:    int64(rec.GetFloat("input_tax_cents")),
			AdjustmentsCents: int64(rec.GetFloat("adjustments_cents")),
			NetTaxCents:      int64(rec.GetFloat("net_tax_cents")),
			Notes:            rec.GetString("notes"),
			JournalEntryID:   relationPublicID(e.App, ledger.CollectionJournalEntries, rec.GetString("journal_entry")),
			FiledAt:          filedAt,
			Created:          rec.GetDateTime("created").String(),
			Updated:          rec.GetDateTime("updated").String(),
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

func authorizeTaxSection(e *core.RequestEvent, policy *access.Access, section auth.Section) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil {
		return nil, e.InternalServerError("Tax routes are not configured.", nil)
	}
	return authorizeSectionRoute(e, policy, section)
}

// authorizeTaxListsOrReports lets the tax-return screen and the settings lists
// share the read-only agency/code projections. Laravel reads agencies from the
// Reports page without requiring the Lists section; writes still need Lists.
func authorizeTaxListsOrReports(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil {
		return nil, e.InternalServerError("Tax routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionLists},
	})
	if err == nil {
		return tenant, nil
	}
	tenant, fallbackErr := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionReports},
	})
	if fallbackErr != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func authorizeTaxRead(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil {
		return nil, e.InternalServerError("Tax routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AnySection:       []auth.Section{auth.SectionAccounting, auth.SectionReports},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func authorizePortal(e *core.RequestEvent, policy *access.Access, kind access.ActorKind) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil {
		return nil, e.InternalServerError("Portal routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{kind},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func portalLinkedContact(app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
	if app == nil || tenant == nil || tenant.Company == nil || tenant.PortalLink == nil {
		return nil, access.ErrAccessDenied
	}
	ref := strings.TrimSpace(tenant.PortalLink.GetString("contact_record_id"))
	if ref == "" {
		ref = strings.TrimSpace(tenant.PortalLink.GetString("contact_ref"))
	}
	if ref == "" {
		if id := int64(tenant.PortalLink.GetFloat("contact_id")); id > 0 {
			ref = strconv.FormatInt(id, 10)
		}
	}
	if ref == "" {
		return nil, access.ErrAccessDenied
	}
	if rec, err := app.FindRecordById(ledger.CollectionContacts, ref); err == nil && rec != nil {
		if rec.GetString("company") == tenant.Company.Id && rec.GetDateTime("deleted_at").IsZero() {
			return rec, nil
		}
		return nil, access.ErrAccessDenied
	}
	publicID, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || publicID < 1 {
		return nil, access.ErrAccessDenied
	}
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": publicID},
	)
	if err != nil || rec == nil {
		return nil, access.ErrAccessDenied
	}
	return rec, nil
}

func relationPublicID(app core.App, collection, recordID string) int64 {
	if app == nil || recordID == "" {
		return 0
	}
	rec, err := app.FindRecordById(collection, recordID)
	if err != nil || rec == nil {
		return 0
	}
	return int64(rec.GetFloat("public_id"))
}

func taxAPIError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrInvalidDocument),
		errors.Is(err, ledger.ErrInvalidDate),
		errors.Is(err, ledger.ErrInvalidDecimal),
		errors.Is(err, ledger.ErrAmountRange),
		errors.Is(err, ledger.ErrUnbalanced):
		return e.BadRequestError("The tax request contains invalid fields.", nil)
	case errors.Is(err, ledger.ErrDocumentNotFound), errors.Is(err, ledger.ErrJournalNotFound):
		return e.NotFoundError("The requested tax record wasn't found.", nil)
	case errors.Is(err, ledger.ErrDocumentConflict), errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.Error(http.StatusConflict, "The tax record conflicts with an existing record.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The selected posting period is locked.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
