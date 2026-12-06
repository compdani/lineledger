package web

import (
	"errors"
	"fmt"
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

// RegisterFundraisingRoutes mounts the donations.* and grants.* staff APIs.
// Both use Laravel's Fundraising section and additionally require
// companies.features_fundraising, like the pages' self-gate.
func RegisterFundraisingRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	donations := APIPrefix + "/companies/{slug}/donations"
	r.GET(donations, func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		items, err := service.ListDonations(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			query.Get("q"), query.Get("status"))
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	})
	r.GET(donations+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		options, err := donationOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load donation options.", err)
		}
		return e.JSON(http.StatusOK, options)
	})
	r.POST(donations, func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		var input ledger.DonationInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new donation without a body ID.", nil)
		}
		result, err := service.SaveDonation(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.GET(donations+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested donation wasn't found.", nil)
		}
		result, err := service.ReadDonation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.PUT(donations+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested donation wasn't found.", nil)
		}
		var input ledger.DonationInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the donation ID in the path.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, access.CollectionDonations, id, func(s *ledger.Service) (ledger.DonationResult, error) {
			return s.SaveDonation(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(donations+"/{id}/actions/post", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested donation wasn't found.", nil)
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionDonations, id, func(s *ledger.Service) (ledger.DonationResult, error) {
			return s.PostDonation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
	})
	r.POST(donations+"/{id}/actions/void", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested donation wasn't found.", nil)
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionDonations, id, func(s *ledger.Service) (ledger.DonationResult, error) {
			return s.VoidDonation(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
	})

	grants := APIPrefix + "/companies/{slug}/grants"
	r.GET(grants, func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		items, err := service.ListGrants(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			query.Get("q"), query.Get("status"))
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	})
	r.GET(grants+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		options, err := grantOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load grant options.", err)
		}
		return e.JSON(http.StatusOK, options)
	})
	r.POST(grants, func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		var input ledger.GrantInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new grant without a body ID.", nil)
		}
		result, err := service.SaveGrant(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.GET(grants+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested grant wasn't found.", nil)
		}
		result, err := service.ReadGrant(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.PUT(grants+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested grant wasn't found.", nil)
		}
		var input ledger.GrantInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the grant ID in the path.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, access.CollectionGrants, id, func(s *ledger.Service) (ledger.GrantResult, error) {
			return s.SaveGrant(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(grants+"/{id}/actions/post", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested grant wasn't found.", nil)
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionGrants, id, func(s *ledger.Service) (ledger.GrantResult, error) {
			return s.PostGrantAward(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
	})
	r.POST(grants+"/{id}/actions/recognize", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested grant wasn't found.", nil)
		}
		var input struct {
			AmountCents ledger.Cents `json:"amount_cents"`
			Date        string       `json:"date,omitempty"`
			Memo        string       `json:"memo,omitempty"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionGrants, id, func(s *ledger.Service) (ledger.GrantResult, error) {
			return s.RecognizeGrant(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.AmountCents, input.Date, input.Memo)
		})
	})
	r.POST(grants+"/{id}/actions/void", func(e *core.RequestEvent) error {
		tenant, err := authorizeFundraising(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested grant wasn't found.", nil)
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionGrants, id, func(s *ledger.Service) (ledger.GrantResult, error) {
			return s.VoidGrant(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
	})
}

// RegisterMembershipRoutes mounts members.* under Customers and the
// settings/lists membership-levels screen under Lists. Both additionally
// require companies.features_membership.
func RegisterMembershipRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	members := APIPrefix + "/companies/{slug}/membership-members"
	r.GET(members, func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		showInactive := query.Get("inactive") == "1" || query.Get("inactive") == "true"
		items, err := service.ListMembers(e.Request.Context(), tenant.Principal, tenant.Company.Id, query.Get("q"), showInactive)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	})
	r.GET(members+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		options, err := memberOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load member options.", err)
		}
		return e.JSON(http.StatusOK, options)
	})
	r.POST(members, func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		var input memberSaveRequest
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new member without a body ID.", nil)
		}
		var result ledger.MemberResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			if input.NewContact != nil {
				input.NewContact.BillingCountry = strings.ToUpper(strings.TrimSpace(input.NewContact.BillingCountry))
				contact, err := ledger.NewService(tx, policy).SaveContact(e.Request.Context(), tenant.Principal, tenant.Company.Id, *input.NewContact)
				if err != nil {
					return err
				}
				input.ContactID = contact.ID
			}
			result, err = ledger.NewService(tx, policy).SaveMember(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.MemberInput)
			if err != nil {
				return err
			}
			return touchMemberSchedule(tx, tenant, result.RecurringDocumentID)
		})
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.GET(members+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested member wasn't found.", nil)
		}
		result, err := service.ReadMember(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.PUT(members+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested member wasn't found.", nil)
		}
		var input memberSaveRequest
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the member ID in the path.", nil)
		}
		input.ID = id
		var result ledger.MemberResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(access.CollectionMembers,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceMembers, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).SaveMember(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.MemberInput)
			if err != nil {
				return err
			}
			if err := touchMemberSchedule(tx, tenant, result.RecurringDocumentID); err != nil {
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
	r.POST(members+"/{id}/actions/bill-dues", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested member wasn't found.", nil)
		}
		// Laravel does not guard billing with the member's edit lock.
		invoice, err := service.BillMemberDues(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, false, "")
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, invoice)
	})
	r.POST(members+"/{id}/actions/renew", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, false)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested member wasn't found.", nil)
		}
		return runStaffLedgerAction(e, policy, tenant, access.CollectionMembers, id, func(s *ledger.Service) (ledger.MemberResult, error) {
			return s.RenewMember(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
	})

	levels := APIPrefix + "/companies/{slug}/membership-levels"
	r.GET(levels, func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, true)
		if err != nil {
			return err
		}
		items, err := service.ListMembershipLevels(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})
	r.GET(levels+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, true)
		if err != nil {
			return err
		}
		options, err := membershipLevelOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load membership level options.", err)
		}
		return e.JSON(http.StatusOK, options)
	})
	r.POST(levels, func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, true)
		if err != nil {
			return err
		}
		var input ledger.MembershipLevelInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new membership level without a body ID.", nil)
		}
		result, err := service.SaveMembershipLevel(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.GET(levels+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, true)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested membership level wasn't found.", nil)
		}
		result, err := service.ReadMembershipLevel(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return nonprofitAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.PUT(levels+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeMembership(e, policy, true)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested membership level wasn't found.", nil)
		}
		var input ledger.MembershipLevelInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the membership level ID in the path.", nil)
		}
		input.ID = id
		var result ledger.MembershipLevelResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(access.CollectionMembershipLevels,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceMembershipLevels, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).SaveMembershipLevel(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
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
}

type memberSaveRequest struct {
	ledger.MemberInput
	NewContact *ledger.ContactInput `json:"new_contact,omitempty"`
}

func touchMemberSchedule(tx core.App, tenant *access.AuthorizedTenant, recurringDocumentID string) error {
	if strings.TrimSpace(recurringDocumentID) == "" {
		return nil
	}
	return editlock.New(nil, nil).Touch(tx, tenant.Company.Id, editlock.ResourceRecurringDocuments, recurringDocumentID)
}

func authorizeFundraising(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionFundraising)
	if err != nil {
		return nil, err
	}
	if !ledger.CompanyTracksFundraising(tenant.Company) {
		return nil, e.ForbiddenError("Fundraising is not enabled for this company.", nil)
	}
	return tenant, nil
}

func authorizeMembership(e *core.RequestEvent, policy *access.Access, levels bool) (*access.AuthorizedTenant, error) {
	section := auth.SectionCustomers
	if levels {
		section = auth.SectionLists
	}
	tenant, err := authorizeSectionRoute(e, policy, section)
	if err != nil {
		return nil, err
	}
	if !ledger.CompanyTracksMembership(tenant.Company) {
		return nil, e.ForbiddenError("Membership is not enabled for this company.", nil)
	}
	return tenant, nil
}

func nonprofitAPIError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrFundraisingFeatureOff), errors.Is(err, ledger.ErrMembershipFeatureOff):
		return e.ForbiddenError(err.Error(), nil)
	case errors.Is(err, ledger.ErrFundraisingNotFound), errors.Is(err, ledger.ErrMembershipNotFound):
		return e.NotFoundError("The requested record wasn't found.", nil)
	case errors.Is(err, ledger.ErrInvalidContact):
		return e.BadRequestError("The contact contains invalid fields.", nil)
	case errors.Is(err, ledger.ErrContactConflict):
		return e.Error(http.StatusConflict, "The contact changed. Reload it and try again.", nil)
	default:
		return documentAPIError(e, err)
	}
}

type contactOption struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"display_name"`
	IsDonor     bool   `json:"is_donor"`
	IsCustomer  bool   `json:"is_customer"`
}

func optionContacts(app core.App, tenant *access.AuthorizedTenant, filter string) ([]contactOption, error) {
	records, err := app.FindRecordsByFilter(access.CollectionContacts,
		"company = {:company} && deleted_at = '' && is_active = true"+filter,
		"display_name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	items := make([]contactOption, 0, len(records))
	for _, rec := range records {
		items = append(items, contactOption{
			ID:          rec.GetInt64("public_id"),
			DisplayName: rec.GetString("display_name"),
			IsDonor:     rec.GetBool("is_donor"),
			IsCustomer:  rec.GetBool("is_customer"),
		})
	}
	return items, nil
}

type accountOption struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Subtype string `json:"subtype,omitempty"`
	Active  bool   `json:"is_active"`
}

func optionAccounts(app core.App, tenant *access.AuthorizedTenant, filter string) ([]accountOption, error) {
	records, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company} && "+filter, "code", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	items := make([]accountOption, 0, len(records))
	for _, rec := range records {
		items = append(items, accountOption{
			ID:      rec.GetInt64("public_id"),
			Code:    rec.GetString("code"),
			Name:    rec.GetString("name"),
			Subtype: rec.GetString("subtype"),
			Active:  rec.GetBool("is_active"),
		})
	}
	return items, nil
}

func optionFunds(app core.App, tenant *access.AuthorizedTenant) ([]map[string]any, error) {
	records, err := app.FindRecordsByFilter(ledger.CollectionFunds,
		"company = {:company} && is_active = true", "name", 0, 0,
		dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(records))
	// Membership reports and page labels use the fund's name alone.
	for _, rec := range records {
		items = append(items, map[string]any{"id": rec.GetInt64("public_id"), "name": rec.GetString("name")})
	}
	return items, nil
}

func nextDocumentPreview(app core.App, companyID, scope, prefix string) string {
	seq, err := ledger.PeekSequence(app, "company:"+companyID+":"+scope)
	if err != nil || seq < 1 {
		seq = 1
	}
	return fmt.Sprintf("%s-%06d", prefix, seq)
}

func donationOptions(app core.App, tenant *access.AuthorizedTenant) (map[string]any, error) {
	donors, err := optionContacts(app, tenant, "")
	if err != nil {
		return nil, err
	}
	deposits, err := optionAccounts(app, tenant, "(type = 'asset' || type = 'expense') && is_active = true")
	if err != nil {
		return nil, err
	}
	income, err := optionAccounts(app, tenant, "type = 'income' && is_active = true")
	if err != nil {
		return nil, err
	}
	liabilities, err := optionAccounts(app, tenant, "type = 'liability' && is_active = true")
	if err != nil {
		return nil, err
	}
	funds, err := optionFunds(app, tenant)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"donors":               donors,
		"deposit_accounts":     deposits,
		"income_accounts":      income,
		"liability_accounts":   liabilities,
		"funds":                funds,
		"tracks_funds":         ledger.CompanyTracksFunds(tenant.Company),
		"uses_deferral_method": ledger.CompanyUsesDeferralMethod(tenant.Company),
		"next_no":              nextDocumentPreview(app, tenant.Company.Id, "donation_no", "DON"),
		"today":                string(ledger.CompanyToday(tenant.Company)),
	}, nil
}

func grantOptions(app core.App, tenant *access.AuthorizedTenant) (map[string]any, error) {
	funders, err := optionContacts(app, tenant, "")
	if err != nil {
		return nil, err
	}
	assets, err := optionAccounts(app, tenant, "type = 'asset' && is_active = true")
	if err != nil {
		return nil, err
	}
	liabilities, err := optionAccounts(app, tenant, "type = 'liability' && is_active = true")
	if err != nil {
		return nil, err
	}
	income, err := optionAccounts(app, tenant, "type = 'income' && is_active = true")
	if err != nil {
		return nil, err
	}
	funds, err := optionFunds(app, tenant)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"funders":              funders,
		"asset_accounts":       assets,
		"liability_accounts":   liabilities,
		"income_accounts":      income,
		"funds":                funds,
		"tracks_funds":         ledger.CompanyTracksFunds(tenant.Company),
		"uses_deferral_method": ledger.CompanyUsesDeferralMethod(tenant.Company),
		"next_no":              nextDocumentPreview(app, tenant.Company.Id, "grant_no", "GR"),
		"today":                string(ledger.CompanyToday(tenant.Company)),
	}, nil
}

func memberOptions(app core.App, tenant *access.AuthorizedTenant) (map[string]any, error) {
	contacts, err := optionContacts(app, tenant, "")
	if err != nil {
		return nil, err
	}
	levels, err := app.FindRecordsByFilter(access.CollectionMembershipLevels,
		"company = {:company} && is_active = true", "name", 0, 0,
		dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	levelRows := make([]map[string]any, 0, len(levels))
	for _, level := range levels {
		levelRows = append(levelRows, map[string]any{
			"id":                 level.GetInt64("public_id"),
			"name":               level.GetString("name"),
			"default_dues_cents": level.GetInt64("default_dues_cents"),
		})
	}
	return map[string]any{
		"contacts": contacts,
		"levels":   levelRows,
		"next_no":  nextDocumentPreview(app, tenant.Company.Id, "member_no", "MEM"),
		"today":    string(ledger.CompanyToday(tenant.Company)),
	}, nil
}

func membershipLevelOptions(app core.App, tenant *access.AuthorizedTenant) (map[string]any, error) {
	income, err := optionAccounts(app, tenant, "type = 'income' && is_active = true")
	if err != nil {
		return nil, err
	}
	terms, err := app.FindRecordsByFilter("payment_terms",
		"company = {:company}", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	termRows := make([]map[string]any, 0, len(terms))
	for _, term := range terms {
		termRows = append(termRows, map[string]any{"id": term.GetInt64("public_id"), "name": term.GetString("name")})
	}
	codes, err := app.FindRecordsByFilter("tax_codes",
		"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	codeRows := make([]map[string]any, 0, len(codes))
	for _, code := range codes {
		codeRows = append(codeRows, map[string]any{"id": code.GetInt64("public_id"), "name": code.GetString("name"), "code": code.GetString("code")})
	}
	return map[string]any{
		"income_accounts": income,
		"payment_terms":   termRows,
		"tax_codes":       codeRows,
	}, nil
}
