package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// ExpenseOptionAccount is one account choice on the pay-now expense form.
// CurrencyCode is resolved to the company home currency when the account has
// no explicit currency, which is how the expense posting path treats it.
type ExpenseOptionAccount struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	CurrencyCode string `json:"currency_code"`
	Active       bool   `json:"active"`
}

// ExpenseOptionPaymentMethod is one payment-method choice.
type ExpenseOptionPaymentMethod struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// ExpenseOptionPayee is one payable contact choice.
type ExpenseOptionPayee struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Active      bool   `json:"active"`
	AccountNo   string `json:"account_no"`
	IsCustomer  bool   `json:"is_customer"`
	IsVendor    bool   `json:"is_vendor"`
	IsEmployee  bool   `json:"is_employee"`
	IsOtherName bool   `json:"is_other_name"`
}

// ExpenseOptionTaxCode is one purchase tax-code choice. RatePercent is the
// exact percentage the expense service applies, rendered as a decimal string
// so no binary-float rounding can alter the rate.
type ExpenseOptionTaxCode struct {
	ID            int64  `json:"id"`
	Code          string `json:"code"`
	Name          string `json:"name"`
	RatePercent   string `json:"rate_percent"`
	IsRecoverable bool   `json:"is_recoverable"`
	Active        bool   `json:"active"`
}

// ExpenseOptions is the option snapshot for creating or maintaining a pay-now
// expense. CurrencyCode is the company home currency. Every slice is non-nil.
type ExpenseOptions struct {
	PaymentAccounts []ExpenseOptionAccount       `json:"payment_accounts"`
	LineAccounts    []ExpenseOptionAccount       `json:"line_accounts"`
	PaymentMethods  []ExpenseOptionPaymentMethod `json:"payment_methods"`
	Payees          []ExpenseOptionPayee         `json:"payees"`
	TaxCodes        []ExpenseOptionTaxCode       `json:"tax_codes"`
	CurrencyCode    string                       `json:"currency_code"`
	Today           string                       `json:"today"`
}

// GetExpenseOptions returns the live Purchasing read options the expense form
// offers, inside one tenant-scoped database snapshot.
//
// With expensePublicID == 0 the result is every active choice. With a positive
// id the already-selected payment account, line accounts, payment method,
// payee, and tax codes are retained even when they have since been deactivated
// or re-flagged, matching SaveExpense's draft-maintenance rules. A missing,
// deleted, or foreign expense id fails uniformly with ErrExpenseNotFound.
func (s *Service) GetExpenseOptions(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	expensePublicID int64,
) (ExpenseOptions, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExpenseOptions{}, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return ExpenseOptions{}, err
	}
	if expensePublicID < 0 || expensePublicID > MaxSafeCents {
		return ExpenseOptions{}, ErrExpenseNotFound
	}

	var out ExpenseOptions
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseReadAuthOptions)
		if err != nil {
			return err
		}
		out, err = buildExpenseOptionsInTx(txApp, tenant.Company, expensePublicID)
		return err
	})
	if err != nil {
		return ExpenseOptions{}, err
	}
	return out, nil
}

func buildExpenseOptionsInTx(
	app core.App,
	company *core.Record,
	expensePublicID int64,
) (ExpenseOptions, error) {
	companyID := company.Id
	homeCurrency := expenseOptionsHomeCurrency(company)
	out := ExpenseOptions{
		PaymentAccounts: make([]ExpenseOptionAccount, 0),
		LineAccounts:    make([]ExpenseOptionAccount, 0),
		PaymentMethods:  make([]ExpenseOptionPaymentMethod, 0),
		Payees:          make([]ExpenseOptionPayee, 0),
		TaxCodes:        make([]ExpenseOptionTaxCode, 0),
		CurrencyCode:    homeCurrency,
		Today:           string(companyToday(company, time.Now().UTC())),
	}

	var (
		retainedPaymentAccountID string
		retainedPaymentMethodID  string
		retainedPayeeContactID   string
		retainedLineAccountIDs   = make(map[string]struct{})
		retainedTaxCodeIDs       = make(map[string]struct{})
	)

	if expensePublicID > 0 {
		expenseRec, err := findActiveExpenseByPublicID(app, companyID, expensePublicID)
		if err != nil {
			return ExpenseOptions{}, err
		}
		retainedPaymentAccountID = strings.TrimSpace(expenseRec.GetString("payment_account"))
		retainedPaymentMethodID = strings.TrimSpace(expenseRec.GetString("payment_method"))
		retainedPayeeContactID = strings.TrimSpace(expenseRec.GetString("payee_contact"))

		lineRecs, err := app.FindRecordsByFilter(
			CollectionExpenseLines,
			"company = {:company} && expense = {:expense}",
			"line_order,public_id",
			v1BankingMaxLines,
			0,
			dbx.Params{"company": companyID, "expense": expenseRec.Id},
		)
		if err != nil {
			return ExpenseOptions{}, fmt.Errorf("load expense options lines: %w", err)
		}
		for _, lineRec := range lineRecs {
			if accountID := strings.TrimSpace(lineRec.GetString("account")); accountID != "" {
				retainedLineAccountIDs[accountID] = struct{}{}
			}
			for _, field := range []string{"tax_code", "secondary_tax_code"} {
				if codeID := strings.TrimSpace(lineRec.GetString(field)); codeID != "" {
					retainedTaxCodeIDs[codeID] = struct{}{}
				}
			}
		}
	}

	params := dbx.Params{"company": companyID}

	accounts, err := app.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company}",
		"code,public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return ExpenseOptions{}, fmt.Errorf("list expense option accounts: %w", err)
	}
	for _, account := range accounts {
		if accountDeleted(account) {
			continue
		}
		active := account.GetBool("is_active")
		_, retainedLineAccount := retainedLineAccountIDs[account.Id]
		if !active && !retainedLineAccount && account.Id != retainedPaymentAccountID {
			continue
		}
		option, err := expenseOptionAccount(account, homeCurrency)
		if err != nil {
			return ExpenseOptions{}, err
		}
		if option.ID < 1 {
			continue
		}
		if (active && isExpensePaymentSourceAccount(account)) || account.Id == retainedPaymentAccountID {
			out.PaymentAccounts = append(out.PaymentAccounts, option)
		}
		if active || retainedLineAccount {
			out.LineAccounts = append(out.LineAccounts, option)
		}
	}

	paymentMethods, err := app.FindRecordsByFilter(
		access.CollectionPaymentMethods,
		"company = {:company}",
		"name,public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return ExpenseOptions{}, fmt.Errorf("list expense option payment methods: %w", err)
	}
	for _, method := range paymentMethods {
		active := method.GetBool("is_active")
		if !active && method.Id != retainedPaymentMethodID {
			continue
		}
		pubID, err := int64FromRecord(method, "public_id")
		if err != nil {
			return ExpenseOptions{}, err
		}
		if pubID < 1 {
			continue
		}
		out.PaymentMethods = append(out.PaymentMethods, ExpenseOptionPaymentMethod{
			ID:     pubID,
			Name:   method.GetString("name"),
			Active: active,
		})
	}

	contacts, err := app.FindRecordsByFilter(
		CollectionContacts,
		"company = {:company}",
		"display_name,public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return ExpenseOptions{}, fmt.Errorf("list expense option payees: %w", err)
	}
	for _, contact := range contacts {
		if isRecordSoftDeleted(contact) {
			continue
		}
		active := contact.GetBool("is_active")
		if !active && contact.Id != retainedPayeeContactID {
			continue
		}
		payable := contact.GetBool("is_vendor") ||
			contact.GetBool("is_employee") ||
			contact.GetBool("is_customer") ||
			contact.GetBool("is_other_name")
		if !payable && contact.Id != retainedPayeeContactID {
			continue
		}
		pubID, err := int64FromRecord(contact, "public_id")
		if err != nil {
			return ExpenseOptions{}, err
		}
		if pubID < 1 {
			continue
		}
		out.Payees = append(out.Payees, ExpenseOptionPayee{
			ID:          pubID,
			Name:        contact.GetString("display_name"),
			Active:      active,
			AccountNo:   contact.GetString("account_no"),
			IsCustomer:  contact.GetBool("is_customer"),
			IsVendor:    contact.GetBool("is_vendor"),
			IsEmployee:  contact.GetBool("is_employee"),
			IsOtherName: contact.GetBool("is_other_name"),
		})
	}

	taxCodes, err := app.FindRecordsByFilter(
		CollectionTaxCodes,
		"company = {:company}",
		"code,public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return ExpenseOptions{}, fmt.Errorf("list expense option tax codes: %w", err)
	}
	for _, taxCode := range taxCodes {
		_, retained := retainedTaxCodeIDs[taxCode.Id]
		if !retained && !isPurchaseUsableTaxCode(taxCode) {
			continue
		}
		ratePercent, err := canonicalExpenseTaxRatePercent(taxCode.GetString("rate"))
		if err != nil {
			// The expense service would refuse this code for the same reason,
			// so it cannot be a usable option even when it is retained.
			continue
		}
		pubID, err := int64FromRecord(taxCode, "public_id")
		if err != nil {
			return ExpenseOptions{}, err
		}
		if pubID < 1 {
			continue
		}
		out.TaxCodes = append(out.TaxCodes, ExpenseOptionTaxCode{
			ID:            pubID,
			Code:          taxCode.GetString("code"),
			Name:          taxCode.GetString("name"),
			RatePercent:   ratePercent,
			IsRecoverable: taxCode.GetBool("is_recoverable"),
			Active:        taxCode.GetBool("is_active"),
		})
	}

	return out, nil
}

func expenseOptionAccount(account *core.Record, homeCurrency string) (ExpenseOptionAccount, error) {
	pubID, err := int64FromRecord(account, "public_id")
	if err != nil {
		return ExpenseOptionAccount{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(account.GetString("currency_code")))
	if currency == "" {
		currency = homeCurrency
	}
	return ExpenseOptionAccount{
		ID:           pubID,
		Code:         account.GetString("code"),
		Name:         account.GetString("name"),
		CurrencyCode: currency,
		Active:       account.GetBool("is_active"),
	}, nil
}

func expenseOptionsHomeCurrency(company *core.Record) string {
	currency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if currency == "" {
		return "USD"
	}
	return currency
}

// canonicalExpenseTaxRatePercent uses the same stored percentage as expense
// posting, including rates below one percent.
func canonicalExpenseTaxRatePercent(raw string) (string, error) {
	rate, err := parseNonNegativePercentRat(raw)
	if err != nil {
		return "", err
	}
	_, fraction, _ := strings.Cut(strings.TrimSpace(raw), ".")
	if len(fraction) == 0 {
		return rate.FloatString(0), nil
	}
	return strings.TrimRight(strings.TrimRight(rate.FloatString(len(fraction)), "0"), "."), nil
}
