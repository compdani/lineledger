package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const (
	// CollectionCompanyCurrencies is the locked PocketBase collection storing
	// per-company enabled currencies and their AR/AP control account mappings
	// (mirroring Laravel App\Models\CompanyCurrency).
	CollectionCompanyCurrencies = "company_currencies"

	// BillSourceKind is journal_entries.source_kind written on vendor bill and
	// employee reimbursement journal entries.
	BillSourceKind = "bill"

	// Idempotency operation name scoped in ll_command_results for SaveBill.
	opBillSave = "bill.save"

	auditActionCompanyCurrencyEnabled = "company_currency.enabled"
	auditResourceCompanyCurrency      = "company_currency"
)

var (
	// ErrMissingControlAccount is returned when a required home or foreign
	// currency AR/AP control account is missing, misconfigured, or disabled.
	ErrMissingControlAccount = errors.New("missing currency control account")

	// ErrUnsupportedForeignBillPayment is returned when a bill payment path
	// receives an unsupported foreign/mixed-currency or unapplied foreign
	// combination (for example, paying a home bill from a foreign bank account,
	// paying a foreign bill from a third-currency bank account, mixing bill and
	// payment currencies, or leaving an unapplied foreign-currency remainder).
	ErrUnsupportedForeignBillPayment = errors.New("unsupported foreign-currency bill payment combination")
)

// selectableTwoDecimalCurrencies mirrors App\Support\Currency::CURRENCIES
// entries with decimals == 2. Zero-decimal currencies (e.g. JPY) and unknown
// codes are rejected because Money/Cents assumes two decimal places.
var selectableTwoDecimalCurrencies = map[string]struct{}{
	"CAD": {},
	"USD": {},
	"EUR": {},
	"GBP": {},
	"AUD": {},
	"NZD": {},
	"CHF": {},
	"MXN": {},
	"INR": {},
	"SGD": {},
	"HKD": {},
	"CNY": {},
	"ZAR": {},
	"BRL": {},
	"SEK": {},
	"NOK": {},
	"DKK": {},
}

// CompanyCurrencyResult is the projection of one enabled company_currencies row.
type CompanyCurrencyResult struct {
	ID                          string `json:"id"`
	CurrencyCode                string `json:"currency_code"`
	IsHome                      bool   `json:"is_home"`
	IsActive                    bool   `json:"is_active"`
	ARAccountID                 int64  `json:"ar_account_id,omitempty"`
	APAccountID                 int64  `json:"ap_account_id,omitempty"`
	ExchangeGainLossAccountID   int64  `json:"exchange_gain_loss_account_id,omitempty"`
	UnrealizedGainLossAccountID int64  `json:"unrealized_gain_loss_account_id,omitempty"`
}

// IsSelectableCurrency reports whether code is a known two-decimal ISO 4217
// currency supported for multi-currency accounting (mirroring Currency::isSelectable).
func IsSelectableCurrency(code string) bool {
	_, ok := selectableTwoDecimalCurrencies[strings.ToUpper(strings.TrimSpace(code))]
	return ok
}

func isCompanyHomeCurrency(company *core.Record, code string) bool {
	trimmed := strings.ToUpper(strings.TrimSpace(code))
	return trimmed == "" || trimmed == normalizedCompanyHomeCurrency(company)
}

func isBillForeignCurrency(company, billRec *core.Record) (string, bool) {
	if company == nil || billRec == nil {
		return "", false
	}
	code := strings.ToUpper(strings.TrimSpace(billRec.GetString("currency_code")))
	if code == "" || code == normalizedCompanyHomeCurrency(company) {
		return "", false
	}
	return code, true
}

// EnableCompanyCurrency enables a foreign currency on a company, idempotently
// recording the home currency row and creating dedicated system AR and AP
// control accounts for the foreign currency (mirroring Laravel
// App\Actions\Accounting\EnableCompanyCurrency).
//
// Requires live SectionSettings / settings:write authorization inside the
// transaction and writes an atomic audit row.
func (s *Service) EnableCompanyCurrency(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	currencyCode string,
) (CompanyCurrencyResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CompanyCurrencyResult{}, access.ErrInvalidActor
	}
	var out CompanyCurrencyResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = CompanyCurrencyResult{}
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, exchangeRateWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		res, enableErr := enableCompanyCurrencyInTx(ctx, txApp, tenant, currencyCode)
		if enableErr != nil {
			return enableErr
		}
		out = res
		return nil
	})
	if err != nil {
		return CompanyCurrencyResult{}, err
	}
	return out, nil
}

func enableCompanyCurrencyInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	rawCurrencyCode string,
) (CompanyCurrencyResult, error) {
	company := tenant.Company
	code := strings.ToUpper(strings.TrimSpace(rawCurrencyCode))
	if !IsSelectableCurrency(code) {
		return CompanyCurrencyResult{}, fmt.Errorf("%w: currency %q is not available for multi-currency", ErrInvalidDocument, rawCurrencyCode)
	}
	homeCurrency := normalizedCompanyHomeCurrency(company)
	if !IsSelectableCurrency(homeCurrency) {
		return CompanyCurrencyResult{}, fmt.Errorf("%w: multi-currency is not available with home currency %q", ErrInvalidDocument, homeCurrency)
	}
	if code == homeCurrency {
		return CompanyCurrencyResult{}, fmt.Errorf("%w: home currency %s cannot be added as a foreign currency", ErrInvalidDocument, code)
	}

	ccCol, err := txApp.FindCollectionByNameOrId(CollectionCompanyCurrencies)
	if err != nil {
		return CompanyCurrencyResult{}, fmt.Errorf("load %s collection: %w", CollectionCompanyCurrencies, err)
	}

	// Ensure home currency row exists idempotently.
	if _, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:code}",
		dbx.Params{"company": company.Id, "code": homeCurrency},
	); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return CompanyCurrencyResult{}, fmt.Errorf("lookup home company currency: %w", err)
		}
		homeRow := core.NewRecord(ccCol)
		homeRow.Set("company", company.Id)
		homeRow.Set("currency_code", homeCurrency)
		homeRow.Set("is_home", true)
		homeRow.Set("is_active", true)
		if saveErr := txApp.Save(homeRow); saveErr != nil {
			if isUniqueConstraintError(saveErr) {
				return CompanyCurrencyResult{}, fmt.Errorf("%w: concurrent home currency insert: %w", errRetryableTxRace, saveErr)
			}
			return CompanyCurrencyResult{}, fmt.Errorf("save home company currency: %w", saveErr)
		}
	}

	book, err := loadAccountBook(ctx, txApp, company.Id)
	if err != nil {
		return CompanyCurrencyResult{}, err
	}

	// Lazily flip multicurrency_enabled and create the two home-currency FX P&L
	// system accounts (7990 Exchange Gain or Loss, 7991 Unrealized Gain or Loss)
	// the first time a foreign currency is enabled, matching Laravel
	// EnableCompanyCurrency::ensureEnabled().
	if err := ensureCompanyMulticurrencyAccountsInTx(txApp, company, book); err != nil {
		return CompanyCurrencyResult{}, err
	}

	existing, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:code}",
		dbx.Params{"company": company.Id, "code": code},
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CompanyCurrencyResult{}, fmt.Errorf("lookup company currency %s: %w", code, err)
	}

	var rec *core.Record
	if existing != nil {
		rec = existing
		rec.Set("is_active", true)
		if strings.TrimSpace(rec.GetString("ar_account")) == "" {
			arAcc, createErr := createForeignControlAccountInTx(txApp, company.Id, book, code, "accounts_receivable")
			if createErr != nil {
				return CompanyCurrencyResult{}, createErr
			}
			rec.Set("ar_account", arAcc.Id)
		}
		if strings.TrimSpace(rec.GetString("ap_account")) == "" {
			apAcc, createErr := createForeignControlAccountInTx(txApp, company.Id, book, code, "accounts_payable")
			if createErr != nil {
				return CompanyCurrencyResult{}, createErr
			}
			rec.Set("ap_account", apAcc.Id)
		}
		if err := txApp.Save(rec); err != nil {
			return CompanyCurrencyResult{}, fmt.Errorf("reactivate company currency %s: %w", code, err)
		}
	} else {
		arAcc, createErr := createForeignControlAccountInTx(txApp, company.Id, book, code, "accounts_receivable")
		if createErr != nil {
			return CompanyCurrencyResult{}, createErr
		}
		apAcc, createErr := createForeignControlAccountInTx(txApp, company.Id, book, code, "accounts_payable")
		if createErr != nil {
			return CompanyCurrencyResult{}, createErr
		}
		rec = core.NewRecord(ccCol)
		rec.Set("company", company.Id)
		rec.Set("currency_code", code)
		rec.Set("is_home", false)
		rec.Set("is_active", true)
		rec.Set("ar_account", arAcc.Id)
		rec.Set("ap_account", apAcc.Id)
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return CompanyCurrencyResult{}, fmt.Errorf("%w: concurrent company currency insert: %w", errRetryableTxRace, err)
			}
			return CompanyCurrencyResult{}, fmt.Errorf("save company currency %s: %w", code, err)
		}
	}

	arPubID := lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("ar_account"))
	apPubID := lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("ap_account"))
	realizedFXPubID := lookupRecordPublicID(txApp, CollectionAccounts, company.GetString("exchange_gain_loss_account"))
	unrealizedFXPubID := lookupRecordPublicID(txApp, CollectionAccounts, company.GetString("unrealized_gain_loss_account"))

	auditPayload := map[string]any{
		"currency_code": code,
		"ar_account_id": arPubID,
		"ap_account_id": apPubID,
		"is_active":     true,
	}
	if realizedFXPubID > 0 {
		auditPayload["exchange_gain_loss_account_id"] = realizedFXPubID
	}
	if unrealizedFXPubID > 0 {
		auditPayload["unrealized_gain_loss_account_id"] = unrealizedFXPubID
	}
	if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), auditActionCompanyCurrencyEnabled, auditResourceCompanyCurrency, rec.Id, auditPayload); err != nil {
		return CompanyCurrencyResult{}, err
	}

	return CompanyCurrencyResult{
		ID:                          rec.Id,
		CurrencyCode:                code,
		IsHome:                      false,
		IsActive:                    true,
		ARAccountID:                 arPubID,
		APAccountID:                 apPubID,
		ExchangeGainLossAccountID:   realizedFXPubID,
		UnrealizedGainLossAccountID: unrealizedFXPubID,
	}, nil
}

func ensureCompanyMulticurrencyAccountsInTx(txApp core.App, company *core.Record, book *accountBook) error {
	companiesCol, err := txApp.FindCollectionByNameOrId("companies")
	if err != nil {
		return fmt.Errorf("load companies collection: %w", err)
	}
	dirty := false
	if companiesCol.Fields.GetByName("multicurrency_enabled") != nil && !company.GetBool("multicurrency_enabled") {
		company.Set("multicurrency_enabled", true)
		dirty = true
	}
	if companiesCol.Fields.GetByName("exchange_gain_loss_account") != nil && strings.TrimSpace(company.GetString("exchange_gain_loss_account")) == "" {
		acc, createErr := createHomeFXSystemAccountInTx(
			txApp,
			company.Id,
			book,
			"7990",
			"Exchange Gain or Loss",
			"Realized foreign exchange gains and losses on settlement.",
		)
		if createErr != nil {
			return createErr
		}
		company.Set("exchange_gain_loss_account", acc.Id)
		dirty = true
	}
	if companiesCol.Fields.GetByName("unrealized_gain_loss_account") != nil && strings.TrimSpace(company.GetString("unrealized_gain_loss_account")) == "" {
		acc, createErr := createHomeFXSystemAccountInTx(
			txApp,
			company.Id,
			book,
			"7991",
			"Unrealized Gain or Loss",
			"Period-end revaluation of open foreign balances (reversed next period).",
		)
		if createErr != nil {
			return createErr
		}
		company.Set("unrealized_gain_loss_account", acc.Id)
		dirty = true
	}
	if !dirty {
		return nil
	}
	if err := txApp.Save(company); err != nil {
		return fmt.Errorf("save company multicurrency FX accounts: %w", err)
	}
	return nil
}

func createHomeFXSystemAccountInTx(
	txApp core.App,
	companyID string,
	book *accountBook,
	desiredCode string,
	name string,
	description string,
) (*core.Record, error) {
	accountsCol, err := txApp.FindCollectionByNameOrId(CollectionAccounts)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionAccounts, err)
	}
	code := uniqueForeignControlAccountCode(txApp, companyID, desiredCode)
	pubID, err := NextSequence(txApp, SequenceScopePublicAccounts)
	if err != nil {
		return nil, err
	}
	acc := core.NewRecord(accountsCol)
	acc.Set("public_id", pubID)
	acc.Set("company", companyID)
	acc.Set("code", code)
	acc.Set("name", name)
	acc.Set("type", "expense")
	acc.Set("subtype", "other_expense")
	acc.Set("normal_balance", normalBalanceDebit)
	acc.Set("currency_code", "")
	acc.Set("is_system", true)
	acc.Set("is_active", true)
	acc.Set("balance_cents", int64(0))
	acc.Set("description", description)
	if err := txApp.Save(acc); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: concurrent FX system account code %s: %w", errRetryableTxRace, code, err)
		}
		return nil, fmt.Errorf("create FX system account %s: %w", name, err)
	}
	if book != nil {
		book.byID[acc.Id] = acc
		book.byCode[code] = acc
	}
	return acc, nil
}

func createForeignControlAccountInTx(
	txApp core.App,
	companyID string,
	book *accountBook,
	currencyCode string,
	subtype string,
) (*core.Record, error) {
	accountsCol, err := txApp.FindCollectionByNameOrId(CollectionAccounts)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionAccounts, err)
	}

	var defaultCode, englishLabel, acctType, normalBal string
	switch subtype {
	case "accounts_receivable":
		defaultCode = "1100"
		englishLabel = "Accounts Receivable"
		acctType = "asset"
		normalBal = normalBalanceDebit
	case "accounts_payable":
		defaultCode = "2000"
		englishLabel = "Accounts Payable"
		acctType = "liability"
		normalBal = normalBalanceCredit
	default:
		return nil, fmt.Errorf("%w: unsupported control account subtype %q", ErrInvalidDocument, subtype)
	}

	home := resolveHomeSystemAccountBySubtype(book, subtype)
	baseCode := defaultCode
	baseName := englishLabel
	if home != nil {
		if c := strings.TrimSpace(home.GetString("code")); c != "" {
			baseCode = c
		}
		if n := strings.TrimSpace(home.GetString("name")); n != "" {
			baseName = n
		}
	}

	desiredCode := baseCode + "-" + currencyCode
	code := uniqueForeignControlAccountCode(txApp, companyID, desiredCode)
	pubID, err := NextSequence(txApp, SequenceScopePublicAccounts)
	if err != nil {
		return nil, err
	}

	acc := core.NewRecord(accountsCol)
	acc.Set("public_id", pubID)
	acc.Set("company", companyID)
	acc.Set("code", code)
	acc.Set("name", fmt.Sprintf("%s (%s)", baseName, currencyCode))
	acc.Set("type", acctType)
	acc.Set("subtype", subtype)
	acc.Set("normal_balance", normalBal)
	acc.Set("currency_code", currencyCode)
	acc.Set("is_system", true)
	acc.Set("is_active", true)
	acc.Set("balance_cents", int64(0))
	acc.Set("description", fmt.Sprintf("Foreign %s control account for %s.", englishLabel, currencyCode))
	if err := txApp.Save(acc); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: concurrent control account code %s: %w", errRetryableTxRace, code, err)
		}
		return nil, fmt.Errorf("create foreign %s control account for %s: %w", subtype, currencyCode, err)
	}
	if book != nil {
		book.byID[acc.Id] = acc
		book.byCode[code] = acc
	}
	return acc, nil
}

func uniqueForeignControlAccountCode(txApp core.App, companyID, desired string) string {
	code := desired
	if len(code) > maxAccountCodeRunes {
		code = code[:maxAccountCodeRunes]
	}
	base := code
	for suffix := 2; ; suffix++ {
		_, err := txApp.FindFirstRecordByFilter(
			CollectionAccounts,
			"company = {:company} && code = {:code}",
			dbx.Params{"company": companyID, "code": code},
		)
		if errors.Is(err, sql.ErrNoRows) {
			return code
		}
		tail := fmt.Sprintf("-%d", suffix)
		prefix := base
		if len(prefix)+len(tail) > maxAccountCodeRunes {
			prefix = prefix[:maxAccountCodeRunes-len(tail)]
		}
		code = prefix + tail
	}
}

// resolveHomeSystemAccountBySubtype mirrors ControlAccountResolver::homeControlAccount:
// returns the lowest-code home-currency (currency_code == "") system account
// matching subtype, so foreign control accounts can never hijack home postings.
func resolveHomeSystemAccountBySubtype(book *accountBook, subtype string) *core.Record {
	if book == nil {
		return nil
	}
	var found *core.Record
	for _, rec := range book.byID {
		if rec == nil || rec.GetString("subtype") != subtype || !rec.GetBool("is_system") {
			continue
		}
		if strings.TrimSpace(rec.GetString("currency_code")) != "" {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

// resolveBillControlAccountInTx mirrors Laravel BillPoster::controlAccount and
// ControlAccountResolver::resolve for vendor bills and employee reimbursements.
func resolveBillControlAccountInTx(
	txApp core.App,
	company *core.Record,
	book *accountBook,
	billType string,
	billCurrency string,
) (*core.Record, error) {
	switch normalizedBillType(billType) {
	case "employee_reimbursement":
		reimbAcc := book.employeeReimbursementsPayable()
		if reimbAcc == nil {
			return nil, fmt.Errorf("%w: %w: this organization has no Employee Reimbursements Payable account", ErrInvalidDocument, ErrMissingControlAccount)
		}
		if strings.TrimSpace(reimbAcc.GetString("currency_code")) != "" {
			return nil, fmt.Errorf("%w: %w: Employee Reimbursements Payable must be a home-currency account", ErrInvalidDocument, ErrMissingControlAccount)
		}
		return reimbAcc, nil

	case "vendor":
		if isCompanyHomeCurrency(company, billCurrency) {
			apAcc := resolveHomeSystemAccountBySubtype(book, "accounts_payable")
			if apAcc == nil {
				return nil, fmt.Errorf("%w: %w: %s", ErrInvalidDocument, ErrMissingControlAccount, msgMissingSystemAP)
			}
			return apAcc, nil
		}
		code := strings.ToUpper(strings.TrimSpace(billCurrency))
		return resolveForeignAPControlAccountInTx(txApp, company, book, code)

	default:
		return nil, fmt.Errorf("%w: unsupported bill_type %q", ErrInvalidDocument, billType)
	}
}

// resolveForeignAPControlAccountInTx mirrors ControlAccountResolver::foreignControlAccount
// for AccountsPayable, validating tenant ownership, active status, subtype, and
// exact currency match on the mapped account.
func resolveForeignAPControlAccountInTx(
	txApp core.App,
	company *core.Record,
	book *accountBook,
	currencyCode string,
) (*core.Record, error) {
	ccRec, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:code}",
		dbx.Params{"company": company.Id, "code": currencyCode},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: %w: no accounts_payable control account for %s on company %s; enable the currency first", ErrInvalidDocument, ErrMissingControlAccount, currencyCode, company.Id)
		}
		return nil, fmt.Errorf("lookup company currency %s: %w", currencyCode, err)
	}
	if ccRec.GetBool("is_home") {
		return nil, fmt.Errorf("%w: %w: currency %s is marked as home and has no foreign AP control account", ErrInvalidDocument, ErrMissingControlAccount, currencyCode)
	}
	apAccountID := strings.TrimSpace(ccRec.GetString("ap_account"))
	if apAccountID == "" {
		return nil, fmt.Errorf("%w: %w: no accounts_payable control account for %s on company %s; enable the currency first", ErrInvalidDocument, ErrMissingControlAccount, currencyCode, company.Id)
	}
	apAcc := book.byID[apAccountID]
	if apAcc == nil || apAcc.GetString("company") != company.Id || accountDeleted(apAcc) {
		return nil, fmt.Errorf("%w: %w: accounts_payable control account for %s is unavailable", ErrInvalidDocument, ErrMissingControlAccount, currencyCode)
	}
	if !apAcc.GetBool("is_active") {
		return nil, fmt.Errorf("%w: %w: accounts_payable control account for %s is inactive", ErrInvalidDocument, ErrMissingControlAccount, currencyCode)
	}
	if apAcc.GetString("subtype") != "accounts_payable" {
		return nil, fmt.Errorf("%w: %w: mapped %s control account is not an accounts_payable account", ErrInvalidDocument, ErrMissingControlAccount, currencyCode)
	}
	accCurrency := strings.ToUpper(strings.TrimSpace(apAcc.GetString("currency_code")))
	if accCurrency != currencyCode {
		return nil, fmt.Errorf("%w: %w: mapped accounts_payable control account currency %q does not match bill currency %s", ErrInvalidDocument, ErrMissingControlAccount, accCurrency, currencyCode)
	}
	return apAcc, nil
}

// resolveBillCurrencyOnSave mirrors Laravel SaveBill::resolveCurrencyCode:
// explicit input.CurrencyCode wins; else on create (or draft vendor change)
// inherit the vendor contact's currency_code; else keep the existing draft's
// currency_code. Home currency normalizes to "" (NULL equivalent).
//
// Employee reimbursements always settle in the home currency and reject foreign
// currency_code or fx_rate inputs fail-closed.
func resolveBillCurrencyOnSave(
	company *core.Record,
	contactRec *core.Record,
	existingDraft *core.Record,
	rawCurrencyCode string,
	rawFXRate string,
) (storedCurrency string, storedRate string, effectiveCurrency string, isForeign bool, err error) {
	homeCurrency := normalizedCompanyHomeCurrency(company)
	explicitCurr := strings.ToUpper(strings.TrimSpace(rawCurrencyCode))
	trimmedRate := strings.TrimSpace(rawFXRate)

	candidate := explicitCurr
	if candidate == "" {
		if existingDraft != nil && existingDraft.GetString("contact") == contactRec.Id {
			candidate = strings.ToUpper(strings.TrimSpace(existingDraft.GetString("currency_code")))
		}
		if candidate == "" {
			candidate = strings.ToUpper(strings.TrimSpace(contactRec.GetString("currency_code")))
		}
	}

	if candidate != "" && !isoCurrencyCodePattern.MatchString(candidate) {
		return "", "", "", false, fmt.Errorf("%w: invalid currency_code %q", ErrInvalidDocument, candidate)
	}

	if candidate == "" || candidate == homeCurrency {
		if trimmedRate != "" {
			return "", "", "", false, fmt.Errorf("%w: home-currency bills cannot set fx_rate", ErrInvalidDocument)
		}
		return "", "", homeCurrency, false, nil
	}

	if !IsSelectableCurrency(candidate) {
		return "", "", "", false, fmt.Errorf("%w: currency %q is not supported for foreign-currency bills", ErrInvalidDocument, candidate)
	}

	var normalizedRate string
	if trimmedRate != "" {
		norm, ok := NormalizeFXRate(trimmedRate)
		if !ok {
			return "", "", "", false, fmt.Errorf("%w: %w: fx_rate %q must be a positive decimal with at most 10 whole digits and 8 decimal places", ErrInvalidDocument, ErrInvalidExchangeRate, rawFXRate)
		}
		normalizedRate = norm
	}

	return candidate, normalizedRate, candidate, true, nil
}

func validateBillLineAccountCurrency(homeCurrency, billCurrency string, lineAcc *core.Record) error {
	if lineAcc == nil {
		return nil
	}
	lineCurr := strings.ToUpper(strings.TrimSpace(lineAcc.GetString("currency_code")))
	if lineCurr == "" || lineCurr == homeCurrency || lineCurr == billCurrency {
		return nil
	}
	return fmt.Errorf(
		"%w: bill line account %s is denominated in %s, which does not match bill currency %s",
		ErrInvalidDocument,
		lineAcc.GetString("code"),
		lineCurr,
		billCurrency,
	)
}

type billPostingPlan struct {
	subtotalForeign Cents
	taxForeign      Cents
	totalForeign    Cents
	controlHome     Cents
	isForeign       bool
	currencyCode    string
	fxRate          string
	apAccount       *core.Record
	jLines          []subledgerJournalLine
	fxAmounts       []billFXSide
}

type billFXSide struct {
	debit  int64
	credit int64
}

// buildBillPostingPlanInTx mirrors Laravel BillPoster::writeExpenseAndControlLines
// and PlugsForeignRounding:
//   - recalculates exact subtotal/tax/total from persisted bill_lines
//   - groups expense/asset debit legs by account (joining distinct descriptions)
//   - posts recoverable tax to its agency account and expenses nonrecoverable tax
//   - credits the currency-resolved AP / reimbursement control account
//   - for foreign bills, locks the draft's fx_rate override or resolves the
//     as-of stored rate via LookupExchangeRate (zero network calls), converts
//     total and legs with RoundHalfAwayFromZero, plugs any rounding remainder
//     onto the largest debit leg (earliest wins ties), and verifies exact
//     home and foreign debit/credit equality.
func buildBillPostingPlanInTx(
	txApp core.App,
	company *core.Record,
	book *accountBook,
	bill *core.Record,
	billDate DateOnly,
	lineRecs []*core.Record,
) (billPostingPlan, error) {
	homeCurrency := normalizedCompanyHomeCurrency(company)
	billType := normalizedBillType(bill.GetString("bill_type"))
	rawBillCurr := strings.ToUpper(strings.TrimSpace(bill.GetString("currency_code")))
	isForeign := rawBillCurr != "" && rawBillCurr != homeCurrency
	effectiveCurrency := homeCurrency
	if isForeign {
		if !isoCurrencyCodePattern.MatchString(rawBillCurr) || !IsSelectableCurrency(rawBillCurr) {
			return billPostingPlan{}, fmt.Errorf("%w: bill currency %q is not supported", ErrInvalidDocument, rawBillCurr)
		}
		effectiveCurrency = rawBillCurr
	} else if strings.TrimSpace(bill.GetString("fx_rate")) != "" {
		return billPostingPlan{}, fmt.Errorf("%w: home-currency bill cannot set fx_rate", ErrInvalidDocument)
	}

	apAcc, err := resolveBillControlAccountInTx(txApp, company, book, billType, rawBillCurr)
	if err != nil {
		return billPostingPlan{}, err
	}

	type groupedExpenseLeg struct {
		account      *core.Record
		cents        Cents
		descriptions []string
		class        string
		location     string
	}
	legOrder := make([]string, 0, len(lineRecs))
	legsByAcc := make(map[string]*groupedExpenseLeg, len(lineRecs))

	var subtotalCents, taxCents Cents
	taxLegs := make([]billTaxLeg, 0)
	taxIndex := make(map[string]int)
	if err := ensureTaxCodeRecordsOpen(txApp, company.Id, documentTaxCodeIDs(lineRecs), string(billDate)); err != nil {
		return billPostingPlan{}, err
	}
	for _, lr := range lineRecs {
		acc := book.byID[lr.GetString("account")]
		if acc == nil || accountDeleted(acc) || !acc.GetBool("is_active") {
			return billPostingPlan{}, fmt.Errorf("%w: bill line account is unavailable", ErrInvalidDocument)
		}
		// Laravel BillPoster::effectiveDebitAccountId: a tracked item debits
		// the inventory asset account instead of the chosen expense account.
		if itemID := lr.GetString("item"); itemID != "" {
			item, err := txApp.FindRecordById(CollectionItems, itemID)
			if err != nil || item.GetString("company") != company.Id {
				return billPostingPlan{}, fmt.Errorf("%w: bill item is unavailable", ErrInvalidDocument)
			}
			if item.GetBool("track_inventory") {
				acc, err = resolveInventoryAssetAccount(txApp, company.Id, item)
				if err != nil {
					return billPostingPlan{}, err
				}
			}
		}
		if err := validateBillLineAccountCurrency(homeCurrency, effectiveCurrency, acc); err != nil {
			return billPostingPlan{}, err
		}
		lineSub, err := CentsFromRecord(lr.GetFloat("line_subtotal_cents"))
		if err != nil {
			return billPostingPlan{}, err
		}
		lineTax, err := Cents(lr.GetInt64("line_tax_cents")).Add(Cents(lr.GetInt64("secondary_tax_cents")))
		if err != nil {
			return billPostingPlan{}, err
		}
		grossUp, lineTaxes, err := billLineTaxLegs(txApp, book, company, lr)
		if err != nil {
			return billPostingPlan{}, err
		}
		for _, tax := range lineTaxes {
			key := tax.agency
			if idx, found := taxIndex[key]; found {
				taxLegs[idx].amount, err = taxLegs[idx].amount.Add(tax.amount)
				if err != nil {
					return billPostingPlan{}, err
				}
			} else {
				taxIndex[key] = len(taxLegs)
				taxLegs = append(taxLegs, tax)
			}
		}

		subtotalCents, err = subtotalCents.Add(lineSub)
		if err != nil {
			return billPostingPlan{}, err
		}
		taxCents, err = taxCents.Add(lineTax)
		if err != nil {
			return billPostingPlan{}, err
		}

		grp, ok := legsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")]
		if !ok {
			grp = &groupedExpenseLeg{account: acc, class: lr.GetString("class"), location: lr.GetString("location")}
			legsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")] = grp
			legOrder = append(legOrder, acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location"))
		}
		gross, err := lineSub.Add(grossUp)
		if err != nil {
			return billPostingPlan{}, err
		}
		grp.cents, err = grp.cents.Add(gross)
		if err != nil {
			return billPostingPlan{}, err
		}
		grp.descriptions = append(grp.descriptions, lr.GetString("description"))
	}

	totalForeign, err := subtotalCents.Add(taxCents)
	if err != nil {
		return billPostingPlan{}, err
	}
	if totalForeign <= 0 {
		return billPostingPlan{}, fmt.Errorf("%w: bill total must be positive", ErrInvalidDocument)
	}

	type billPostingLeg struct {
		account  *core.Record
		foreign  Cents
		home     Cents
		memo     string
		agency   string
		class    string
		location string
	}
	legs := make([]billPostingLeg, 0, len(legOrder)+len(taxLegs))
	for _, legKey := range legOrder {
		grp := legsByAcc[legKey]
		if grp.cents == 0 {
			continue
		}
		legs = append(legs, billPostingLeg{
			account:  grp.account,
			foreign:  grp.cents,
			memo:     joinLineDescriptions(grp.descriptions),
			class:    grp.class,
			location: grp.location,
		})
	}
	for _, tax := range taxLegs {
		legs = append(legs, billPostingLeg{
			account: tax.account,
			foreign: tax.amount,
			memo:    "Input tax credit",
			agency:  tax.agency,
		})
	}
	if len(legs) == 0 {
		return billPostingPlan{}, fmt.Errorf("%w: bill has no non-zero posting legs", ErrInvalidDocument)
	}

	var fxRate string
	controlHome := totalForeign
	if isForeign {
		fxRate, err = lockBillRateInTx(txApp, company.Id, bill, rawBillCurr, homeCurrency, billDate)
		if err != nil {
			return billPostingPlan{}, err
		}
		convertedTotal, mulErr := totalForeign.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return billPostingPlan{}, fmt.Errorf("%w: bill total conversion: %v", ErrAmountRange, mulErr)
		}
		if convertedTotal <= 0 {
			return billPostingPlan{}, fmt.Errorf("%w: converted bill home total must be positive", ErrInvalidDocument)
		}
		controlHome = convertedTotal

		homes := make([]int64, len(legs))
		for i := range legs {
			convertedLeg, legErr := legs[i].foreign.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
			if legErr != nil {
				return billPostingPlan{}, fmt.Errorf("%w: bill line conversion: %v", ErrAmountRange, legErr)
			}
			homes[i] = int64(convertedLeg)
		}
		applyBillRoundingPlug(homes, int64(controlHome))
		for i := range legs {
			h, rangeErr := NewCents(homes[i])
			if rangeErr != nil {
				return billPostingPlan{}, rangeErr
			}
			if h == 0 {
				return billPostingPlan{}, fmt.Errorf("%w: a foreign bill line rounds to zero home cents and cannot be posted", ErrInvalidDocument)
			}
			if (legs[i].foreign > 0 && h < 0) || (legs[i].foreign < 0 && h > 0) {
				return billPostingPlan{}, fmt.Errorf("%w: foreign bill rounding plug inverted a leg sign", ErrInvalidDocument)
			}
			legs[i].home = h
		}
	} else {
		for i := range legs {
			legs[i].home = legs[i].foreign
		}
	}

	jLines := make([]subledgerJournalLine, 0, len(legs)+1)
	var fxAmounts []billFXSide
	if isForeign {
		fxAmounts = make([]billFXSide, 0, len(legs)+1)
	}

	var foreignDebitSum, foreignCreditSum Cents
	for _, leg := range legs {
		var debit, credit int64
		if leg.home > 0 {
			debit = int64(leg.home)
		} else {
			credit = int64(-leg.home)
		}
		jLines = append(jLines, subledgerJournalLine{
			account:   leg.account,
			debit:     debit,
			credit:    credit,
			taxAgency: leg.agency,
			memo:      leg.memo,
			class:     leg.class,
			location:  leg.location,
		})
		if isForeign {
			var fDebit, fCredit int64
			if leg.foreign > 0 {
				fDebit = int64(leg.foreign)
				foreignDebitSum, err = foreignDebitSum.Add(leg.foreign)
				if err != nil {
					return billPostingPlan{}, err
				}
			} else {
				fCredit = int64(-leg.foreign)
				foreignCreditSum, err = foreignCreditSum.Add(-leg.foreign)
				if err != nil {
					return billPostingPlan{}, err
				}
			}
			fxAmounts = append(fxAmounts, billFXSide{debit: fDebit, credit: fCredit})
		}
	}

	jLines = append(jLines, subledgerJournalLine{
		account: apAcc,
		credit:  int64(controlHome),
		memo:    "Bill " + bill.GetString("bill_no"),
		contact: bill.GetString("contact"),
	})
	if isForeign {
		foreignCreditSum, err = foreignCreditSum.Add(totalForeign)
		if err != nil {
			return billPostingPlan{}, err
		}
		if foreignDebitSum != foreignCreditSum {
			return billPostingPlan{}, fmt.Errorf("%w: foreign bill journal unbalanced (foreign debit=%d credit=%d)", ErrUnbalanced, foreignDebitSum, foreignCreditSum)
		}
		fxAmounts = append(fxAmounts, billFXSide{credit: int64(totalForeign)})
	}

	return billPostingPlan{
		subtotalForeign: subtotalCents,
		taxForeign:      taxCents,
		totalForeign:    totalForeign,
		controlHome:     controlHome,
		isForeign:       isForeign,
		currencyCode:    rawBillCurr,
		fxRate:          fxRate,
		apAccount:       apAcc,
		jLines:          jLines,
		fxAmounts:       fxAmounts,
	}, nil
}

// lockBillRateInTx mirrors Laravel BillPoster::lockRate(): reuses an existing
// saved override on the draft bill if present, otherwise resolves the winning
// stored exchange rate on or before billDate via LookupExchangeRate (tenant
// override first, then shared/global, manual > opening > api, zero network calls).
func lockBillRateInTx(
	txApp core.App,
	companyID string,
	bill *core.Record,
	foreignCurrency string,
	homeCurrency string,
	billDate DateOnly,
) (string, error) {
	if existing := strings.TrimSpace(bill.GetString("fx_rate")); existing != "" {
		norm, ok := NormalizeFXRate(existing)
		if !ok {
			return "", fmt.Errorf("%w: %w: invalid bill fx_rate %q", ErrInvalidDocument, ErrInvalidExchangeRate, existing)
		}
		return norm, nil
	}
	rawRate, err := LookupExchangeRate(txApp, companyID, foreignCurrency, homeCurrency, billDate)
	if err != nil {
		return "", err
	}
	norm, ok := NormalizeFXRate(rawRate)
	if !ok {
		return "", fmt.Errorf("%w: %w: invalid stored exchange rate %q for %s->%s", ErrInvalidDocument, ErrInvalidExchangeRate, rawRate, foreignCurrency, homeCurrency)
	}
	return norm, nil
}

// applyBillRoundingPlug nudges the largest leg (by abs value, earliest wins
// ties) so converted debit legs sum exactly to targetHome, matching Laravel
// App\Services\Posting\Concerns\PlugsForeignRounding.
func applyBillRoundingPlug(homes []int64, targetHome int64) {
	if len(homes) == 0 {
		return
	}
	var sum int64
	for _, h := range homes {
		sum += h
	}
	plug := targetHome - sum
	if plug == 0 {
		return
	}
	largest := 0
	for i := range homes {
		if absInt64(homes[i]) > absInt64(homes[largest]) {
			largest = i
		}
	}
	homes[largest] += plug
}

// stampBillJournalFXInTx writes the foreign-currency memo onto every journal
// line of a posted foreign bill entry. No-op for home-currency bills.
func stampBillJournalFXInTx(txApp core.App, companyID, journalID string, plan billPostingPlan) error {
	if !plan.isForeign {
		return nil
	}
	lines, err := loadJournalLines(txApp, companyID, journalID)
	if err != nil {
		return err
	}
	if len(lines) != len(plan.fxAmounts) {
		return fmt.Errorf("%w: bill journal line count does not match foreign memo", ErrInvalidDocument)
	}
	for i, line := range lines {
		line.Set("currency_code", plan.currencyCode)
		line.Set("fx_rate", plan.fxRate)
		line.Set("foreign_debit_cents", plan.fxAmounts[i].debit)
		line.Set("foreign_credit_cents", plan.fxAmounts[i].credit)
		if err := txApp.Save(line); err != nil {
			return fmt.Errorf("save bill foreign memo on journal line %d: %w", i, err)
		}
	}
	return nil
}

// voidBillJournalInTx mirrors Laravel JournalPoster::void() and
// JournalLine::reversingAttributes(): creates a posted reversing entry whose
// lines swap BOTH home debit/credit AND foreign debit/credit while preserving
// exact currency_code, fx_rate, contact, memo, and line_order, and updates
// account balances atomically.
func voidBillJournalInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	origJournalID string,
	memo string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	companyID := tenant.Company.Id
	orig, err := txApp.FindRecordById(CollectionJournalEntries, origJournalID)
	if err != nil {
		return nil, 0, fmt.Errorf("load bill journal %s to void: %w", origJournalID, err)
	}
	if orig.GetString("company") != companyID {
		return nil, 0, ErrJournalNotFound
	}
	if !orig.GetBool("is_posted") {
		return nil, 0, fmt.Errorf("%w: bill journal entry is not posted", ErrDocumentConflict)
	}
	if isVoided(orig) || strings.TrimSpace(orig.GetString("reversed_by_entry")) != "" {
		return nil, 0, fmt.Errorf("%w: bill journal entry is already voided or reversed", ErrDocumentConflict)
	}

	origRevision, err := int64FromRecord(orig, "revision")
	if err != nil {
		return nil, 0, fmt.Errorf("read bill journal revision: %w", err)
	}
	if origRevision >= MaxSafeCents {
		return nil, 0, fmt.Errorf("bill journal revision overflow: %w", ErrAmountRange)
	}

	// Like JournalPoster::void: the reversal is dated on the company's current
	// date, and that date is what the lock date is checked against.
	voidDate := companyToday(tenant.Company, nowUTC)
	if err := enforceCompanyLockDate(tenant.Company, voidDate); err != nil {
		return nil, 0, err
	}

	origLines, err := loadJournalLines(txApp, companyID, orig.Id)
	if err != nil {
		return nil, 0, err
	}
	if err := validateStoredLinesForPost(origLines); err != nil {
		return nil, 0, err
	}
	if err := ensureLinesNotClearedOrReconciled(txApp, companyID, origLines); err != nil {
		return nil, 0, err
	}

	// Reversals allow accounts deactivated after original posting (matching
	// JournalPoster::void), while still rejecting deleted or cross-tenant accounts.
	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, companyID, origLines, false)
	if err != nil {
		return nil, 0, err
	}
	deltas, err := computeDeltaFromStoredLines(origLines, true)
	if err != nil {
		return nil, 0, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return nil, 0, err
	}

	reversalEntryNo, err := nextReversalEntryNo(txApp, orig, nowUTC)
	if err != nil {
		return nil, 0, err
	}
	reversalPubID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return nil, 0, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return nil, 0, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	reversal := core.NewRecord(entriesCol)
	reversal.Set("public_id", reversalPubID)
	reversal.Set("company", companyID)
	reversal.Set("entry_no", reversalEntryNo)
	reversal.Set("entry_date", string(voidDate))
	reversal.Set("memo", memo)
	reversal.Set("source_kind", orig.GetString("source_kind"))
	if srcID := strings.TrimSpace(orig.GetString("source_id")); srcID != "" {
		reversal.Set("source_id", srcID)
	}
	if orig.GetBool("has_source_public_id") {
		reversal.Set("source_public_id", int64(orig.GetFloat("source_public_id")))
		reversal.Set("has_source_public_id", true)
	}
	reversal.Set("is_posted", true)
	reversal.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		reversal.Set("posted_by_user", staffID)
	}
	reversal.Set("reverses_entry", orig.Id)
	reversal.Set("revision", int64(1))
	if err := txApp.Save(reversal); err != nil {
		return nil, 0, fmt.Errorf("save bill void reversal journal entry: %w", err)
	}

	reversalLines, err := createReversingLines(txApp, companyID, reversal, voidDate, true, origLines)
	if err != nil {
		return nil, 0, err
	}

	orig.Set("voided_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		orig.Set("voided_by_user", staffID)
	}
	orig.Set("reversed_by_entry", reversal.Id)
	orig.Set("revision", origRevision+1)
	if err := txApp.Save(orig); err != nil {
		return nil, 0, fmt.Errorf("mark original bill journal voided: %w", err)
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return nil, 0, err
	}
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, reversal.Id,
		snapshotJournalEntry(reversal, reversalLines, accountsByID)); err != nil {
		return nil, 0, err
	}
	if err := writeSubledgerJournalVoid(txApp, tenant, nowUTC, orig, reversal, origLines, accountsByID); err != nil {
		return nil, 0, err
	}
	return reversal, reversalPubID, nil
}

// ensureBillIsHomeCurrencyForPayment refuses any foreign-currency bill on
// home-only bill payment paths (SaveBillPayment, PostBillPayment, and Banking
// bill-payment recording) until the FX payment & realized gain/loss milestone.
func ensureBillIsHomeCurrencyForPayment(txApp core.App, company, billRec *core.Record) error {
	if code, foreign := isBillForeignCurrency(company, billRec); foreign {
		return fmt.Errorf(
			"%w: %w: bill %s is denominated in %s",
			ErrInvalidDocument,
			ErrUnsupportedForeignBillPayment,
			billRec.GetString("bill_no"),
			code,
		)
	}
	// Defense-in-depth: also refuse if the posted bill's journal carries any
	// foreign currency line memo (e.g. legacy or externally mutated rows).
	if jeID := strings.TrimSpace(billRec.GetString("journal_entry")); jeID != "" && txApp != nil && company != nil {
		lines, err := loadJournalLines(txApp, company.Id, jeID)
		if err != nil {
			return err
		}
		homeCurrency := normalizedCompanyHomeCurrency(company)
		for _, ln := range lines {
			if code := strings.ToUpper(strings.TrimSpace(ln.GetString("currency_code"))); code != "" && code != homeCurrency {
				return fmt.Errorf(
					"%w: %w: bill %s posted in foreign currency %s",
					ErrInvalidDocument,
					ErrUnsupportedForeignBillPayment,
					billRec.GetString("bill_no"),
					code,
				)
			}
		}
	}
	return nil
}

// ensureBillPaymentSourceHomeCurrency refuses foreign-currency payment accounts
// and unapplied foreign-vendor payments on home-only bill payment paths.
func ensureBillPaymentSourceHomeCurrency(company, paidFromAcc, contactRec *core.Record, payType string, hasApplications bool) error {
	homeCurrency := normalizedCompanyHomeCurrency(company)
	if paidFromAcc != nil {
		if accCurr := strings.ToUpper(strings.TrimSpace(paidFromAcc.GetString("currency_code"))); accCurr != "" && accCurr != homeCurrency {
			return fmt.Errorf(
				"%w: %w: paid_from_account %s is denominated in %s",
				ErrInvalidDocument,
				ErrUnsupportedForeignBillPayment,
				paidFromAcc.GetString("code"),
				accCurr,
			)
		}
	}
	if !hasApplications && normalizedBillType(payType) == "vendor" && contactRec != nil {
		if vendorCurr := strings.ToUpper(strings.TrimSpace(contactRec.GetString("currency_code"))); vendorCurr != "" && vendorCurr != homeCurrency {
			return fmt.Errorf(
				"%w: %w: vendor %s is denominated in %s",
				ErrInvalidDocument,
				ErrUnsupportedForeignBillPayment,
				contactRec.GetString("display_name"),
				vendorCurr,
			)
		}
	}
	return nil
}

type canonicalBillSaveInput struct {
	ID              int64               `json:"id"`
	ContactID       int64               `json:"contact_id"`
	NewContactName  string              `json:"new_contact_name,omitempty"`
	BillType        string              `json:"bill_type"`
	BillNo          string              `json:"bill_no"`
	VendorReference string              `json:"vendor_reference"`
	BillDate        string              `json:"bill_date"`
	DueDate         string              `json:"due_date"`
	Memo            string              `json:"memo"`
	CurrencyCode    string              `json:"currency_code"`
	FXRate          string              `json:"fx_rate"`
	Lines           []DocumentLineInput `json:"lines"`
}

func canonicalBillSavePayload(input BillInput) canonicalBillSaveInput {
	lines := make([]DocumentLineInput, len(input.Lines))
	for i, ln := range input.Lines {
		qty := strings.TrimSpace(ln.Quantity)
		if qty == "" {
			qty = "1.0000"
		}
		lines[i] = DocumentLineInput{
			AccountID:        ln.AccountID,
			Description:      strings.TrimSpace(ln.Description),
			Quantity:         qty,
			UnitPriceCents:   ln.UnitPriceCents,
			LineTaxCents:     ln.LineTaxCents,
			TaxOverrideCents: ln.TaxOverrideCents, SecondaryTaxOverrideCents: ln.SecondaryTaxOverrideCents,
			TaxCodeID: ln.TaxCodeID, SecondaryTaxCodeID: ln.SecondaryTaxCodeID,
		}
	}
	return canonicalBillSaveInput{
		ID:              input.ID,
		ContactID:       input.ContactID,
		NewContactName:  input.NewContactName,
		BillType:        normalizedBillType(input.BillType),
		BillNo:          strings.TrimSpace(input.BillNo),
		VendorReference: strings.TrimSpace(input.VendorReference),
		BillDate:        strings.TrimSpace(input.BillDate),
		DueDate:         strings.TrimSpace(input.DueDate),
		Memo:            strings.TrimSpace(input.Memo),
		CurrencyCode:    strings.ToUpper(strings.TrimSpace(input.CurrencyCode)),
		FXRate:          strings.TrimSpace(input.FXRate),
		Lines:           lines,
	}
}
