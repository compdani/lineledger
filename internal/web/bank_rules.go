package web

import (
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const bankRulesPath = APIPrefix + "/companies/{slug}/bank-rules"

// RegisterBankRuleRoutes mounts the staff Banking category rules API.
func RegisterBankRuleRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(bankRulesPath+"/options", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		return listBankRuleOptions(e, policy, tenant)
	}))
	r.GET(bankRulesPath, bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		rules, err := service.ListBankRules(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		return bankRuleResponse(e, http.StatusOK, rules, err)
	}))
	r.GET(bankRulesPath+"/{id}", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankRuleResponse(e, 0, nil, ledger.ErrBankRuleNotFound)
		}
		rule, err := service.GetBankRule(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		return bankRuleResponse(e, http.StatusOK, rule, err)
	}))
	r.POST(bankRulesPath, bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		return saveBankRuleRequest(e, tenant, service, 0, http.StatusCreated)
	}))
	r.PUT(bankRulesPath+"/{id}", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankRuleResponse(e, 0, nil, ledger.ErrBankRuleNotFound)
		}
		return saveBankRuleRequest(e, tenant, service, id, http.StatusOK)
	}))
	r.DELETE(bankRulesPath+"/{id}", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankRuleResponse(e, 0, nil, ledger.ErrBankRuleNotFound)
		}
		if err := service.DeleteBankRule(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
			return bankRuleResponse(e, 0, nil, err)
		}
		return e.NoContent(http.StatusNoContent)
	}))
	r.POST(bankRulesPath+"/from-statement-line", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		var input ledger.BankRuleFromLineInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		rule, err := service.CreateBankRuleFromStatementLine(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return bankRuleResponse(e, http.StatusOK, rule, err)
	}))
}

type bankRuleAccountOption struct {
	ID      int64  `db:"id" json:"id"`
	Code    string `db:"code" json:"code"`
	Name    string `db:"name" json:"name"`
	Type    string `db:"type" json:"type"`
	Subtype string `db:"subtype" json:"subtype"`
	Active  bool   `db:"active" json:"active"`
}

type bankRulePurchaseTaxCodeOption struct {
	ID            int64  `db:"id" json:"id"`
	Code          string `db:"code" json:"code"`
	Name          string `db:"name" json:"name"`
	Rate          string `db:"rate" json:"rate"`
	IsRecoverable bool   `db:"is_recoverable" json:"is_recoverable"`
}

type bankRuleContactOption struct {
	ID               int64  `db:"id" json:"id"`
	DisplayName      string `db:"display_name" json:"display_name"`
	IsVendor         bool   `db:"is_vendor" json:"is_vendor"`
	Active           bool   `db:"active" json:"active"`
	DefaultTaxCodeID *int64 `db:"default_tax_code_id" json:"default_tax_code_id"`
}

func listBankRuleOptions(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant) error {
	result := struct {
		Accounts         []bankRuleAccountOption         `json:"accounts"`
		Contacts         []bankRuleContactOption         `json:"contacts"`
		PurchaseTaxCodes []bankRulePurchaseTaxCodeOption `json:"purchase_tax_codes"`
	}{
		make([]bankRuleAccountOption, 0),
		make([]bankRuleContactOption, 0),
		make([]bankRulePurchaseTaxCodeOption, 0),
	}
	err := e.App.RunInTransaction(func(app core.App) error {
		current, err := policy.AuthorizeInTx(app, tenant.Principal, tenant.Company.Id, bankRecStaffAuthOptions())
		if err != nil {
			return err
		}
		params := dbx.Params{"company": current.Company.Id}
		ctx := e.Request.Context()
		if err := app.DB().NewQuery(`
			SELECT a.public_id AS id, a.code, a.name, a.type, a.subtype, a.is_active AS active
			FROM accounts AS a
			WHERE a.company = {:company} AND a.deleted_at = '' AND (
				(a.is_active = 1 AND
					(a.subtype IN ('bank', 'credit_card') OR
					(a.type IN ('asset', 'liability', 'income', 'expense') AND
					 a.subtype NOT IN ('accounts_receivable', 'accounts_payable', 'undeposited_funds'))))
				OR EXISTS (SELECT 1 FROM bank_rules AS r WHERE r.company = a.company AND r.action_account = a.id)
			)
			ORDER BY a.code, a.public_id
		`).Bind(params).WithContext(ctx).All(&result.Accounts); err != nil {
			return err
		}
		if err := app.DB().NewQuery(`
			SELECT c.public_id AS id, c.display_name, c.is_vendor, c.is_active AS active,
			       tax.public_id AS default_tax_code_id
			FROM contacts AS c
			LEFT JOIN tax_codes AS tax
			       ON tax.id = c.default_tax_code
			      AND tax.company = c.company
			      AND tax.is_active = 1
			      AND tax.applies_to IN ('purchase_only', 'both')
			WHERE c.company = {:company} AND c.deleted_at = '' AND (
				c.is_active = 1 OR EXISTS (
					SELECT 1 FROM bank_rules AS r WHERE r.company = c.company AND r.action_contact = c.id
				)
			)
			ORDER BY c.display_name, c.public_id
		`).Bind(params).WithContext(ctx).All(&result.Contacts); err != nil {
			return err
		}
		return app.DB().NewQuery(`
			SELECT t.public_id AS id, t.code, t.name, t.rate, t.is_recoverable
			FROM tax_codes AS t
			WHERE t.company = {:company} AND t.is_active = 1
			  AND t.applies_to IN ('purchase_only', 'both')
			ORDER BY t.code, t.public_id
		`).Bind(params).WithContext(ctx).All(&result.PurchaseTaxCodes)
	})
	return bankRuleResponse(e, http.StatusOK, result, err)
}

func saveBankRuleRequest(e *core.RequestEvent, tenant *access.AuthorizedTenant, service *ledger.Service, id int64, status int) error {
	var input ledger.BankRuleInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	input.ID = id
	rule, err := service.SaveBankRule(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	return bankRuleResponse(e, status, rule, err)
}

func bankRuleResponse(e *core.RequestEvent, status int, result any, err error) error {
	var fields *ledger.V1FieldErrors
	switch {
	case errors.Is(err, ledger.ErrBankRuleNotFound):
		return e.NotFoundError("The requested resource wasn't found.", nil)
	case errors.As(err, &fields):
		return e.JSON(http.StatusUnprocessableEntity, struct {
			Status  int                 `json:"status"`
			Message string              `json:"message"`
			Data    map[string][]string `json:"data"`
		}{http.StatusUnprocessableEntity, "Check the rule fields.", fields.Fields})
	default:
		return bankStatementResponse(e, status, result, err)
	}
}
