package web

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
)

type onboardingTip struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Link  string `json:"link,omitempty"`
	Label string `json:"link_label,omitempty"`
}

type onboardingState struct {
	Enabled   bool     `json:"enabled"`
	Dismissed bool     `json:"dismissed"`
	Completed []string `json:"completed"`
}

type onboardingView struct {
	onboardingState
	Tips []onboardingTip `json:"tips"`
}

func workspaceOnboarding(workspace *workspaceAccess) onboardingView {
	var saved struct {
		Onboarding onboardingState `json:"onboarding"`
	}
	company := workspace.tenant.Company
	_ = company.UnmarshalJSONField("settings", &saved)
	if saved.Onboarding.Completed == nil {
		saved.Onboarding.Completed = []string{}
	}
	base := "/" + company.GetString("slug")
	tips := []onboardingTip{
		{"customize-sidebar", "Customize your sidebar", "Did you know you can customize the sidebar and hide features you're not using? Tidy the navigation to match how you work.", "/settings/navigation", "Open navigation settings"},
		{"bank-register", "Bank register", "The bank register is where you can view and manage your bank transactions. You can import transactions from your bank, categorize them, and reconcile them with your bank statement.", base + "/banking/register", "Open bank register"},
	}
	if !workspace.can(auth.SectionBanking) {
		tips[1].Link = ""
	}
	if company.GetBool(companies.FeatureMembership) {
		tips = append(tips,
			onboardingTip{"members", "Members", "Manage your organization's membership - add members, choose their membership level and create invoices for them.", base + "/members", "Open members"},
			onboardingTip{"membership-levels", "Membership Levels", "Manage your organization's membership levels - create different tiers with different benefits and pricing.", base + "/settings/lists/membership-levels", "Open membership levels"})
		if !workspace.can(auth.SectionCustomers) {
			tips[2].Link = ""
		}
		if !workspace.can(auth.SectionLists) {
			tips[3].Link = ""
		}
	}
	return onboardingView{onboardingState: saved.Onboarding, Tips: tips}
}

func updateDashboardOnboarding(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	var input struct {
		Dismiss   bool   `json:"dismiss"`
		Tip       string `json:"tip"`
		Completed *bool  `json:"completed"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	if input.Dismiss {
		if input.Tip != "" || input.Completed != nil {
			return e.BadRequestError("Submit one onboarding action.", nil)
		}
	} else if input.Tip == "" || input.Completed == nil {
		return e.BadRequestError("Submit one onboarding action.", nil)
	}
	var view onboardingView
	err := e.App.RunInTransaction(func(tx core.App) error {
		workspace, err := workspaceAccessForApp(e, tx, policy)
		if err != nil {
			return err
		}
		view = workspaceOnboarding(workspace)
		if !view.Enabled {
			return e.ForbiddenError("Getting-started tips are disabled.", nil)
		}
		if input.Dismiss {
			view.Dismissed = true
		} else {
			if !slices.ContainsFunc(view.Tips, func(tip onboardingTip) bool { return tip.Key == input.Tip }) {
				return e.BadRequestError("Choose an available tip.", nil)
			}
			if *input.Completed && !slices.Contains(view.Completed, input.Tip) {
				view.Completed = append(view.Completed, input.Tip)
			}
			if !*input.Completed {
				view.Completed = slices.DeleteFunc(view.Completed, func(key string) bool { return key == input.Tip })
			}
		}
		company := workspace.tenant.Company
		settings := companySettings(company)
		settings["onboarding"] = view.onboardingState
		company.Set("settings", settings)
		return tx.Save(company)
	})
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, view)
}

func restartCompanyOnboarding(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	slug := e.Request.PathValue("slug")
	if _, err := policy.AuthorizeCompanyBySlug(e.App, actor, slug, companySettingsWriteAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	var body struct {
		Expected string `json:"expected_updated"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	version, err := service.RestartOnboarding(actor, slug, body.Expected, func(tx core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error) {
		return beginStaffActionLease(e, tx, tenant, editlock.ResourceCompanies, company.Id)
	})
	if err != nil {
		var locked *editlock.Locked
		var lost *editlock.Lost
		if errors.As(err, &locked) || errors.As(err, &lost) || errors.Is(err, sql.ErrNoRows) {
			return staffActionLeaseError(e, err)
		}
		return companyError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]string{"updated": version})
}
