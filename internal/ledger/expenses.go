package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const (
	// Locked PocketBase collections for pay-now expenses and expense line items.
	CollectionExpenses     = "expenses"
	CollectionExpenseLines = "expense_lines"

	// Global public ID sequence scopes for expense collections.
	SequenceScopePublicExpenses     = "expenses.public_id"
	SequenceScopePublicExpenseLines = "expense_lines.public_id"

	// ExpenseSourceKind is journal_entries.source_kind written on expense
	// journal entries, mirroring App\Models\Expense in ExpensePoster.
	ExpenseSourceKind = "expense"

	// ExpenseStatus values mirroring App\Enums\ExpenseStatus.
	ExpenseStatusDraft  = "draft"
	ExpenseStatusPosted = "posted"
	ExpenseStatusVoid   = "void"

	// Audit resource and actions mirroring AuditAction::ExpensePosted / ExpenseVoided
	// plus draft lifecycle actions.
	auditResourceExpense      = "expense"
	auditActionExpenseCreated = "expense.created"
	auditActionExpenseUpdated = "expense.updated"
	auditActionExpenseDeleted = "expense.deleted"
	auditActionExpensePosted  = "expense.posted"
	auditActionExpenseVoided  = "expense.voided"

	// Explicit feature-limit identifiers where Laravel Expense supports
	// capabilities that are not yet ported to Juniper Tally.
	ExpenseFeatureAttachments = "attachments"

	expenseMaxPayeeNameRunes = 255
	expenseMaxReferenceRunes = 120
	bankLineMemoMaxDetail    = 200
)

var (
	// ErrExpenseNotFound is returned when a non-deleted expense does not exist
	// in the caller's company. It wraps ErrDocumentNotFound.
	ErrExpenseNotFound = fmt.Errorf("%w: expense", ErrDocumentNotFound)

	// ErrExpenseFeatureUnsupported is returned when a caller requests a Laravel
	// Expense capability (attachments) that is explicitly not yet ready.
	ErrExpenseFeatureUnsupported = errors.New("expense feature not yet supported")
)

// ExpenseUnsupportedFeatureError identifies an explicit Laravel Expense feature
// limit (attachments) rejected fail-closed by Juniper Tally. It unwraps to both
// ErrExpenseFeatureUnsupported and ErrInvalidDocument.
type ExpenseUnsupportedFeatureError struct {
	Feature string
	Reason  string
}

func (e *ExpenseUnsupportedFeatureError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("expense feature %s is not yet supported: %s", e.Feature, e.Reason)
	}
	return fmt.Sprintf("expense feature %s is not yet supported", e.Feature)
}

func (e *ExpenseUnsupportedFeatureError) Unwrap() []error {
	return []error{ErrExpenseFeatureUnsupported, ErrInvalidDocument}
}

// ExpenseFeatureLimit describes one explicit Laravel Expense capability that
// is intentionally blocked fail-closed until its backing Juniper Tally slice lands.
type ExpenseFeatureLimit struct {
	Feature string `json:"feature"`
	Reason  string `json:"reason"`
}

// ExpenseFeatureLimits returns the explicit list of Laravel Expense capabilities
// that are not yet ready in Juniper Tally and are refused fail-closed.
func ExpenseFeatureLimits() []ExpenseFeatureLimit {
	return []ExpenseFeatureLimit{
		{
			Feature: ExpenseFeatureAttachments,
			Reason:  "expense attachments are not yet supported",
		},
	}
}

// InclusiveTaxSplitResult holds the exact integer-cent split of a tax-inclusive
// gross amount into net + primary tax + secondary tax, preserving
// NetCents + TaxCents + SecondaryTaxCents == grossCents identically.
type InclusiveTaxSplitResult struct {
	NetCents          Cents
	TaxCents          Cents
	SecondaryTaxCents Cents
}

// TaxForRatePercent computes exact single-rounded tax cents for amount using a
// non-negative percentage rate string (e.g. "5", "13", "9.975"), matching
// Laravel TaxCode::taxFor() with RoundHalfAwayFromZero and zero float arithmetic.
func TaxForRatePercent(amount Cents, ratePercent string) (Cents, error) {
	rateRat, err := parseNonNegativePercentRat(ratePercent)
	if err != nil {
		return 0, err
	}
	return taxForPercentRat(amount, rateRat)
}

// SplitInclusiveTaxRates splits a non-negative tax-inclusive gross amount in
// cents into net + primary tax + secondary tax, matching Laravel
// InclusiveTaxSplit::split() with exact rational arithmetic and single
// RoundHalfAwayFromZero rounding at each step.
//
// Invariant: NetCents + TaxCents + SecondaryTaxCents == grossCents identically.
func SplitInclusiveTaxRates(grossCents Cents, primaryRatePercent, secondaryRatePercent string) (InclusiveTaxSplitResult, error) {
	if _, err := NewCents(int64(grossCents)); err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	if grossCents < 0 {
		return InclusiveTaxSplitResult{}, fmt.Errorf("%w: tax-inclusive amount cannot be negative", ErrInvalidDocument)
	}

	var primaryRat, secondaryRat *big.Rat
	var err error
	if strings.TrimSpace(primaryRatePercent) != "" {
		primaryRat, err = parseNonNegativePercentRat(primaryRatePercent)
		if err != nil {
			return InclusiveTaxSplitResult{}, err
		}
	}
	if strings.TrimSpace(secondaryRatePercent) != "" {
		secondaryRat, err = parseNonNegativePercentRat(secondaryRatePercent)
		if err != nil {
			return InclusiveTaxSplitResult{}, err
		}
	}

	return splitInclusiveTaxRats(grossCents, primaryRat, secondaryRat)
}

func parseNonNegativePercentRat(ratePercent string) (*big.Rat, error) {
	trimmed := strings.TrimSpace(ratePercent)
	if trimmed == "" {
		return big.NewRat(0, 1), nil
	}
	rat, err := parseFixedDecimal(trimmed)
	if err != nil {
		return nil, err
	}
	if rat.Sign() < 0 {
		return nil, fmt.Errorf("%w: tax rate cannot be negative", ErrInvalidDecimal)
	}
	return rat, nil
}

func parseTaxCodePercentRat(code *core.Record) (*big.Rat, error) {
	if code == nil {
		return nil, nil
	}
	return parseNonNegativePercentRat(code.GetString("rate"))
}

func taxForPercentRat(amount Cents, ratePercent *big.Rat) (Cents, error) {
	if _, err := NewCents(int64(amount)); err != nil {
		return 0, err
	}
	if amount == 0 || ratePercent == nil || ratePercent.Sign() == 0 {
		return 0, nil
	}
	// Fresh rational copy because Cents.scale mutates its rate argument.
	fraction := new(big.Rat).Quo(ratePercent, big.NewRat(100, 1))
	return amount.scale(fraction, RoundHalfAwayFromZero)
}

func taxForCode(amount Cents, code *core.Record) (Cents, error) {
	if code == nil || amount == 0 {
		return 0, nil
	}
	rateRat, err := parseTaxCodePercentRat(code)
	if err != nil {
		return 0, err
	}
	return taxForPercentRat(amount, rateRat)
}

func splitInclusiveTax(grossCents Cents, primary, secondary *core.Record) (InclusiveTaxSplitResult, error) {
	if _, err := NewCents(int64(grossCents)); err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	if grossCents < 0 {
		return InclusiveTaxSplitResult{}, fmt.Errorf("%w: tax-inclusive amount cannot be negative", ErrInvalidDocument)
	}
	primaryRat, err := parseTaxCodePercentRat(primary)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	secondaryRat, err := parseTaxCodePercentRat(secondary)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	return splitInclusiveTaxRats(grossCents, primaryRat, secondaryRat)
}

func splitInclusiveTaxRats(grossCents Cents, primaryRat, secondaryRat *big.Rat) (InclusiveTaxSplitResult, error) {
	pZero := primaryRat == nil || primaryRat.Sign() == 0
	sZero := secondaryRat == nil || secondaryRat.Sign() == 0
	if grossCents == 0 || (pZero && sZero) {
		return InclusiveTaxSplitResult{
			NetCents:          grossCents,
			TaxCents:          0,
			SecondaryTaxCents: 0,
		}, nil
	}

	hundred := big.NewRat(100, 1)
	denom := new(big.Rat).Set(hundred)
	if primaryRat != nil {
		denom.Add(denom, primaryRat)
	}
	if secondaryRat != nil {
		denom.Add(denom, secondaryRat)
	}
	netFactor := new(big.Rat).Quo(hundred, denom)

	estimatedNet, err := grossCents.scale(netFactor, RoundHalfAwayFromZero)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}

	taxCents, err := taxForPercentRat(estimatedNet, primaryRat)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	secondaryTaxCents, err := taxForPercentRat(estimatedNet, secondaryRat)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}

	totalTax, err := taxCents.Add(secondaryTaxCents)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}
	netCents, err := grossCents.Add(-totalTax)
	if err != nil {
		return InclusiveTaxSplitResult{}, err
	}

	return InclusiveTaxSplitResult{
		NetCents:          netCents,
		TaxCents:          taxCents,
		SecondaryTaxCents: secondaryTaxCents,
	}, nil
}

// ---------------------------------------------------------------------------
// Explicit Expense Persistence (SaveExpense) & Posting (ExpensePoster)
// ---------------------------------------------------------------------------

type expenseLineSaveInput struct {
	AccountID                 int64
	Description               string
	AmountCents               Cents
	TaxCodeID                 *int64
	TaxOverrideCents          *Cents
	SecondaryTaxCodeID        *int64
	SecondaryTaxOverrideCents *Cents
	AmountIncludesTax         bool
	ClassID                   *int64
	LocationID                *int64
	FundID                    *int64
}

type expenseSaveInput struct {
	PaymentAccountID int64
	PaymentMethodID  *int64
	Reference        string
	ExpenseDate      string
	PayeeContactID   *int64
	PayeeName        string
	Memo             string
	CurrencyCode     string
	FXRate           string
	Lines            []expenseLineSaveInput
}

type resolvedExpenseLine struct {
	account                  *core.Record
	description              string
	amountCents              Cents
	taxCode                  *core.Record
	taxCents                 Cents
	hasTaxOverride           bool
	taxOverrideCents         Cents
	secondaryTaxCode         *core.Record
	secondaryTaxCents        Cents
	hasSecondaryTaxOverride  bool
	secondaryTaxOverrideCent Cents
	classRecordID            string
	locationRecordID         string
	fundRecordID             string
}

type expensePostOptions struct {
	nowUTC             time.Time
	warnCheck          warningCheckResult
	writeJournalOutbox bool
}

type expenseVoidOptions struct {
	voidDate        string
	memo            string
	confirmWarnings bool
	nowUTC          time.Time
}

type voidedExpenseResult struct {
	ExpenseRec                *core.Record
	ExpensePublicID           int64
	OriginalJournalEntryRec   *core.Record
	OriginalJournalEntryPubID int64
	ReversalJournalEntryRec   *core.Record
	ReversalJournalEntryPubID int64
	ReversalJournalEntryNo    string
	VoidDate                  DateOnly
}

type postedExpenseResult struct {
	ExpenseRec              *core.Record
	ExpensePublicID         int64
	JournalEntryRec         *core.Record
	JournalEntryPublicID    int64
	JournalEntryNo          string
	BankJournalLineRec      *core.Record
	BankJournalLinePublicID int64
	ContraJournalLineRec    *core.Record
	ContraJournalLinePubID  int64
	TotalCents              Cents
	HomeAmountCents         Cents
	CurrencyCode            string
	FXRate                  string
	NetAmountCents          Cents
	TaxCents                Cents
	SecondaryTaxCents       Cents
}

// saveExpenseInTx is the explicit expense persistence primitive mirroring
// Laravel SaveExpense::handle(). Callers authorize the actor for their domain
// before calling it. It persists a draft expense header and its expense_lines
// inside txApp without posting to the GL.
func saveExpenseInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	input expenseSaveInput,
	existing *core.Record,
) (*core.Record, []*core.Record, error) {
	companyID := tenant.Company.Id

	var (
		existingLineAccountIDs map[string]struct{}
		existingLineTaxCodeIDs map[string]struct{}
	)
	if existing != nil {
		if existing.GetString("company") != companyID || isRecordSoftDeleted(existing) {
			return nil, nil, ErrExpenseNotFound
		}
		if existing.GetString("status") != ExpenseStatusDraft || strings.TrimSpace(existing.GetString("journal_entry")) != "" {
			return nil, nil, fmt.Errorf("%w: only draft expenses can be edited", ErrDocumentConflict)
		}
		prevLines, prevErr := txApp.FindRecordsByFilter(
			CollectionExpenseLines,
			"company = {:company} && expense = {:expense}",
			"line_order,public_id",
			v1BankingMaxLines,
			0,
			dbx.Params{"company": companyID, "expense": existing.Id},
		)
		if prevErr != nil {
			return nil, nil, fmt.Errorf("load existing expense lines: %w", prevErr)
		}
		existingLineAccountIDs = make(map[string]struct{}, len(prevLines))
		existingLineTaxCodeIDs = make(map[string]struct{}, len(prevLines)*2)
		for _, pl := range prevLines {
			if accID := strings.TrimSpace(pl.GetString("account")); accID != "" {
				existingLineAccountIDs[accID] = struct{}{}
			}
			if tcID := strings.TrimSpace(pl.GetString("tax_code")); tcID != "" {
				existingLineTaxCodeIDs[tcID] = struct{}{}
			}
			if stcID := strings.TrimSpace(pl.GetString("secondary_tax_code")); stcID != "" {
				existingLineTaxCodeIDs[stcID] = struct{}{}
			}
		}
	}

	expDate, err := ParseDateOnly(strings.TrimSpace(input.ExpenseDate))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid expense_date", ErrInvalidDocument)
	}

	payAcc, err := findCompanyAccount(txApp, companyID, input.PaymentAccountID)
	if err != nil {
		return nil, nil, err
	}
	if payAcc == nil || accountDeleted(payAcc) {
		return nil, nil, fmt.Errorf("%w: payment_account %d is unavailable", ErrInvalidDocument, input.PaymentAccountID)
	}
	// An existing draft keeps the payment account it was saved with, even if
	// that account's "Use to pay expenses" switch or active flag was later
	// turned off (matching Laravel expenses.form validation & ExpenseFormTest).
	unchangedPayAcc := existing != nil && existing.GetString("payment_account") == payAcc.Id
	if !unchangedPayAcc {
		if !payAcc.GetBool("is_active") {
			return nil, nil, fmt.Errorf("%w: payment_account %d is unavailable", ErrInvalidDocument, input.PaymentAccountID)
		}
		if !isExpensePaymentSourceAccount(payAcc) {
			return nil, nil, fmt.Errorf("%w: account %d cannot be used to pay expenses", ErrInvalidDocument, input.PaymentAccountID)
		}
	}

	// Derive the expense currency from the tenant payment account (matching
	// Laravel ExpensePoster::buildExpenseLines). Explicit currency_code input,
	// if provided, must agree with the payment account's currency.
	homeCurrency := normalizedCompanyHomeCurrency(tenant.Company)
	payRawCurrency := strings.ToUpper(strings.TrimSpace(payAcc.GetString("currency_code")))
	isForeign := payRawCurrency != "" && payRawCurrency != homeCurrency
	effectiveCurrency := homeCurrency
	if isForeign {
		if !isoCurrencyCodePattern.MatchString(payRawCurrency) {
			return nil, nil, fmt.Errorf("%w: payment_account %d has invalid currency_code %q", ErrInvalidDocument, input.PaymentAccountID, payRawCurrency)
		}
		effectiveCurrency = payRawCurrency
	}
	if reqCurr := strings.ToUpper(strings.TrimSpace(input.CurrencyCode)); reqCurr != "" && reqCurr != effectiveCurrency {
		return nil, nil, fmt.Errorf("%w: expense currency_code %s must match payment account currency %s", ErrInvalidDocument, reqCurr, effectiveCurrency)
	}

	var normalizedFXRate string
	if rawRate := strings.TrimSpace(input.FXRate); rawRate != "" {
		if !isForeign {
			return nil, nil, fmt.Errorf("%w: home-currency expenses cannot set fx_rate", ErrInvalidDocument)
		}
		norm, ok := NormalizeFXRate(rawRate)
		if !ok {
			return nil, nil, fmt.Errorf("%w: %w: fx_rate %q must be a positive decimal with at most 10 whole digits and 8 decimal places", ErrInvalidDocument, ErrInvalidExchangeRate, rawRate)
		}
		normalizedFXRate = norm
	}

	var payMethodRec *core.Record
	if input.PaymentMethodID != nil {
		pmRec, pmErr := findCompanyRecordByPublicID(txApp, access.CollectionPaymentMethods, companyID, *input.PaymentMethodID)
		if pmErr != nil {
			if errors.Is(pmErr, ErrDocumentNotFound) {
				return nil, nil, fmt.Errorf("%w: payment_method %d was not found", ErrInvalidDocument, *input.PaymentMethodID)
			}
			return nil, nil, pmErr
		}
		payMethodRec = pmRec
	}

	var payeeRec *core.Record
	if input.PayeeContactID != nil {
		cRec, cErr := findCompanyContactByPublicID(txApp, companyID, *input.PayeeContactID)
		if cErr != nil {
			return nil, nil, cErr
		}
		payeeRec = cRec
	}

	payeeName := strings.TrimSpace(input.PayeeName)
	if payeeName == "" && payeeRec != nil {
		payeeName = strings.TrimSpace(payeeRec.GetString("display_name"))
	}
	if payeeName == "" {
		return nil, nil, fmt.Errorf("%w: payee_name is required", ErrInvalidDocument)
	}
	if utf8.RuneCountInString(payeeName) > expenseMaxPayeeNameRunes {
		payeeName = truncateRunes(payeeName, expenseMaxPayeeNameRunes)
	}

	ref := strings.TrimSpace(input.Reference)
	if utf8.RuneCountInString(ref) > expenseMaxReferenceRunes {
		ref = truncateRunes(ref, expenseMaxReferenceRunes)
	}

	memo := strings.TrimSpace(input.Memo)
	if len(memo) > maxLongTextBytes {
		return nil, nil, fmt.Errorf("%w: memo exceeds maximum length", ErrInvalidDocument)
	}

	if len(input.Lines) == 0 || len(input.Lines) > v1BankingMaxLines {
		return nil, nil, fmt.Errorf("%w: an expense needs between 1 and %d lines", ErrInvalidDocument, v1BankingMaxLines)
	}

	resolved := make([]resolvedExpenseLine, 0, len(input.Lines))
	var totalCents Cents
	for i, ln := range input.Lines {
		if _, rangeErr := NewCents(int64(ln.AmountCents)); rangeErr != nil {
			return nil, nil, rangeErr
		}
		acc, accErr := findCompanyAccount(txApp, companyID, ln.AccountID)
		if accErr != nil {
			return nil, nil, accErr
		}
		if acc == nil || accountDeleted(acc) {
			return nil, nil, fmt.Errorf("%w: expense line %d account %d is unavailable", ErrInvalidDocument, i+1, ln.AccountID)
		}
		if !acc.GetBool("is_active") {
			if _, kept := existingLineAccountIDs[acc.Id]; !kept {
				return nil, nil, fmt.Errorf("%w: expense line %d account %d is unavailable", ErrInvalidDocument, i+1, ln.AccountID)
			}
		}
		if err := validateExpenseLineAccountCurrency(homeCurrency, effectiveCurrency, acc); err != nil {
			return nil, nil, err
		}

		var primaryTax, secondaryTax *core.Record
		if ln.TaxCodeID != nil {
			tc, tcErr := findCompanyRecordByPublicID(txApp, CollectionTaxCodes, companyID, *ln.TaxCodeID)
			if tcErr != nil {
				if errors.Is(tcErr, ErrDocumentNotFound) {
					return nil, nil, fmt.Errorf("%w: expense line %d tax_code %d was not found", ErrInvalidDocument, i+1, *ln.TaxCodeID)
				}
				return nil, nil, tcErr
			}
			if !isPurchaseUsableTaxCode(tc) {
				if _, kept := existingLineTaxCodeIDs[tc.Id]; !kept {
					return nil, nil, fmt.Errorf("%w: expense line %d tax_code %d is not usable for purchases", ErrInvalidDocument, i+1, *ln.TaxCodeID)
				}
			}
			if _, rateErr := parseTaxCodePercentRat(tc); rateErr != nil {
				return nil, nil, fmt.Errorf("%w: expense line %d tax_code %d has an invalid rate", ErrInvalidDocument, i+1, *ln.TaxCodeID)
			}
			primaryTax = tc
		}
		if ln.SecondaryTaxCodeID != nil {
			stc, stcErr := findCompanyRecordByPublicID(txApp, CollectionTaxCodes, companyID, *ln.SecondaryTaxCodeID)
			if stcErr != nil {
				if errors.Is(stcErr, ErrDocumentNotFound) {
					return nil, nil, fmt.Errorf("%w: expense line %d secondary_tax_code %d was not found", ErrInvalidDocument, i+1, *ln.SecondaryTaxCodeID)
				}
				return nil, nil, stcErr
			}
			if !isPurchaseUsableTaxCode(stc) {
				if _, kept := existingLineTaxCodeIDs[stc.Id]; !kept {
					return nil, nil, fmt.Errorf("%w: expense line %d secondary_tax_code %d is not usable for purchases", ErrInvalidDocument, i+1, *ln.SecondaryTaxCodeID)
				}
			}
			if _, rateErr := parseTaxCodePercentRat(stc); rateErr != nil {
				return nil, nil, fmt.Errorf("%w: expense line %d secondary_tax_code %d has an invalid rate", ErrInvalidDocument, i+1, *ln.SecondaryTaxCodeID)
			}
			secondaryTax = stc
		}
		if primaryTax != nil && secondaryTax != nil && primaryTax.Id == secondaryTax.Id {
			return nil, nil, fmt.Errorf("%w: expense line %d must choose two different tax codes", ErrInvalidDocument, i+1)
		}

		// A tax override only means something against a tax code (SaveExpense.php lines 90-94).
		var override, secondaryOverride *Cents
		if primaryTax != nil && ln.TaxOverrideCents != nil {
			if _, rangeErr := NewCents(int64(*ln.TaxOverrideCents)); rangeErr != nil {
				return nil, nil, rangeErr
			}
			v := *ln.TaxOverrideCents
			override = &v
		}
		if secondaryTax != nil && ln.SecondaryTaxOverrideCents != nil {
			if _, rangeErr := NewCents(int64(*ln.SecondaryTaxOverrideCents)); rangeErr != nil {
				return nil, nil, rangeErr
			}
			v := *ln.SecondaryTaxOverrideCents
			secondaryOverride = &v
		}

		amountCents := ln.AmountCents
		var taxCents, secondaryTaxCents Cents
		if ln.AmountIncludesTax && (primaryTax != nil || secondaryTax != nil) {
			if (override != nil && *override < 0) || (secondaryOverride != nil && *secondaryOverride < 0) {
				return nil, nil, fmt.Errorf("%w: tax override cannot be negative on a tax-inclusive line", ErrInvalidDocument)
			}
			split, splitErr := splitInclusiveTax(amountCents, primaryTax, secondaryTax)
			if splitErr != nil {
				return nil, nil, splitErr
			}
			if override != nil {
				taxCents = *override
			} else {
				taxCents = split.TaxCents
			}
			if secondaryOverride != nil {
				secondaryTaxCents = *secondaryOverride
			} else {
				secondaryTaxCents = split.SecondaryTaxCents
			}

			totalTax, addErr := taxCents.Add(secondaryTaxCents)
			if addErr != nil {
				return nil, nil, addErr
			}
			netCents, subErr := amountCents.Add(-totalTax)
			if subErr != nil {
				return nil, nil, subErr
			}
			if netCents <= 0 {
				return nil, nil, fmt.Errorf("%w: the tax entered is more than the amount", ErrInvalidDocument)
			}
			amountCents = netCents

			// Persist the split as explicit overrides so a re-save reproduces it.
			if primaryTax != nil {
				v := taxCents
				override = &v
			} else {
				override = nil
			}
			if secondaryTax != nil {
				v := secondaryTaxCents
				secondaryOverride = &v
			} else {
				secondaryOverride = nil
			}
		} else {
			if override != nil {
				taxCents = *override
			} else if primaryTax != nil {
				var taxErr error
				taxCents, taxErr = taxForCode(amountCents, primaryTax)
				if taxErr != nil {
					return nil, nil, taxErr
				}
			}
			if secondaryOverride != nil {
				secondaryTaxCents = *secondaryOverride
			} else if secondaryTax != nil {
				var taxErr error
				secondaryTaxCents, taxErr = taxForCode(amountCents, secondaryTax)
				if taxErr != nil {
					return nil, nil, taxErr
				}
			}
		}

		lineTotal, err := amountCents.Add(taxCents)
		if err != nil {
			return nil, nil, err
		}
		lineTotal, err = lineTotal.Add(secondaryTaxCents)
		if err != nil {
			return nil, nil, err
		}
		totalCents, err = totalCents.Add(lineTotal)
		if err != nil {
			return nil, nil, err
		}

		desc := strings.TrimSpace(ln.Description)
		if len(desc) > maxLongTextBytes {
			return nil, nil, fmt.Errorf("%w: expense line %d description exceeds maximum length", ErrInvalidDocument, i+1)
		}

		item := resolvedExpenseLine{
			account:           acc,
			description:       desc,
			amountCents:       amountCents,
			taxCode:           primaryTax,
			taxCents:          taxCents,
			secondaryTaxCode:  secondaryTax,
			secondaryTaxCents: secondaryTaxCents,
		}
		for _, dimension := range []struct {
			input      *int64
			collection string
			target     *string
		}{
			{ln.ClassID, CollectionClassifications, &item.classRecordID},
			{ln.LocationID, CollectionLocations, &item.locationRecordID},
			{ln.FundID, CollectionFunds, &item.fundRecordID},
		} {
			if dimension.input == nil || *dimension.input == 0 {
				continue
			}
			if *dimension.input < 0 || *dimension.input > MaxSafeCents {
				return nil, nil, fmt.Errorf("%w: expense line %d has an invalid dimension", ErrInvalidDocument, i+1)
			}
			record, lookupErr := findCompanyRecordByPublicID(txApp, dimension.collection, companyID, *dimension.input)
			if lookupErr != nil {
				return nil, nil, fmt.Errorf("%w: expense line %d has an invalid dimension", ErrInvalidDocument, i+1)
			}
			*dimension.target = record.Id
		}
		if override != nil {
			item.hasTaxOverride = true
			item.taxOverrideCents = *override
		}
		if secondaryOverride != nil {
			item.hasSecondaryTaxOverride = true
			item.secondaryTaxOverrideCent = *secondaryOverride
		}
		resolved = append(resolved, item)
	}

	expCol, err := txApp.FindCollectionByNameOrId(CollectionExpenses)
	if err != nil {
		return nil, nil, fmt.Errorf("load %s collection: %w", CollectionExpenses, err)
	}
	lineCol, err := txApp.FindCollectionByNameOrId(CollectionExpenseLines)
	if err != nil {
		return nil, nil, fmt.Errorf("load %s collection: %w", CollectionExpenseLines, err)
	}

	expRec := existing
	created := expRec == nil
	if created {
		pubID, seqErr := NextSequence(txApp, SequenceScopePublicExpenses)
		if seqErr != nil {
			return nil, nil, seqErr
		}
		expRec = core.NewRecord(expCol)
		expRec.Set("public_id", pubID)
		expRec.Set("company", companyID)
		expRec.Set("status", ExpenseStatusDraft)
	}

	expRec.Set("payment_account", payAcc.Id)
	if payMethodRec != nil {
		expRec.Set("payment_method", payMethodRec.Id)
	} else {
		expRec.Set("payment_method", "")
	}
	expRec.Set("reference", ref)
	expRec.Set("expense_date", string(expDate))
	if payeeRec != nil {
		expRec.Set("payee_contact", payeeRec.Id)
	} else {
		expRec.Set("payee_contact", "")
	}
	expRec.Set("payee_name", payeeName)
	expRec.Set("memo", memo)
	expRec.Set("amount_cents", int64(totalCents))
	if isForeign {
		expRec.Set("currency_code", payRawCurrency)
		expRec.Set("fx_rate", normalizedFXRate)
	} else {
		expRec.Set("currency_code", "")
		expRec.Set("fx_rate", "")
	}
	expRec.Set("has_home_amount_cents", false)
	expRec.Set("home_amount_cents", int64(0))
	if err := txApp.Save(expRec); err != nil {
		return nil, nil, fmt.Errorf("save expense: %w", err)
	}

	if !created {
		if err := deleteOwnedLines(txApp, CollectionExpenseLines, "expense", companyID, expRec.Id); err != nil {
			return nil, nil, fmt.Errorf("clear expense lines: %w", err)
		}
	}

	lineRecs := make([]*core.Record, 0, len(resolved))
	for i, ln := range resolved {
		linePubID, seqErr := NextSequence(txApp, SequenceScopePublicExpenseLines)
		if seqErr != nil {
			return nil, nil, seqErr
		}
		rec := core.NewRecord(lineCol)
		rec.Set("public_id", linePubID)
		rec.Set("company", companyID)
		rec.Set("expense", expRec.Id)
		rec.Set("account", ln.account.Id)
		rec.Set("description", ln.description)
		rec.Set("amount_cents", int64(ln.amountCents))
		if ln.taxCode != nil {
			rec.Set("tax_code", ln.taxCode.Id)
		}
		rec.Set("tax_cents", int64(ln.taxCents))
		rec.Set("has_tax_override", ln.hasTaxOverride)
		rec.Set("tax_override_cents", int64(ln.taxOverrideCents))
		if ln.secondaryTaxCode != nil {
			rec.Set("secondary_tax_code", ln.secondaryTaxCode.Id)
		}
		rec.Set("secondary_tax_cents", int64(ln.secondaryTaxCents))
		rec.Set("has_secondary_tax_override", ln.hasSecondaryTaxOverride)
		rec.Set("secondary_tax_override_cents", int64(ln.secondaryTaxOverrideCent))
		rec.Set("line_order", i)
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", ln.classRecordID},
			{"location", ln.locationRecordID},
			{"fund", ln.fundRecordID},
		} {
			if dimension.value != "" {
				rec.Set(dimension.field, dimension.value)
			}
		}
		if err := txApp.Save(rec); err != nil {
			return nil, nil, fmt.Errorf("save expense line %d: %w", i, err)
		}
		lineRecs = append(lineRecs, rec)
	}

	return expRec, lineRecs, nil
}

// postExpenseInTx is the explicit home- and foreign-currency expense posting
// primitive mirroring Laravel ExpensePoster::post(), buildExpenseLines(), and
// lockRate().
//
// It posts:
//   - DR Expense account(s) (grouped by account, grossing up non-recoverable
//     primary/secondary tax, with distinct line descriptions joined by "; ")
//   - DR Tax Payable account(s) (grouped by agency liability_account for
//     recoverable tax = input tax credit, memo "Input tax credit")
//   - CR Payment account (full gross amount, memo BankLineMemo::forSource)
//
// Currency is derived from the tenant payment account. For a foreign-currency
// payment account, postExpenseInTx locks the applicable stored exchange rate
// (reusing any normalized fx_rate already on the draft, otherwise resolving via
// LookupExchangeRate with zero network calls), converts the payment total and
// each leg to home cents with RoundHalfAwayFromZero, plugs any rounding
// remainder onto the largest leg (PlugsForeignRounding), writes the foreign
// currency/rate/amounts onto every journal line, and persists currency_code,
// fx_rate, has_home_amount_cents, and home_amount_cents on the expense.
//
// Every journal line carries payee_contact when present. Enforces draft-only
// posting, company lock_date, filed tax period lock (ErrTaxPeriodFiled) across
// both primary and secondary tax codes, category currency compatibility, exact
// balance, account balance updates, and atomic audit/outbox writes.
func postExpenseInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	expenseRec *core.Record,
	opts expensePostOptions,
) (postedExpenseResult, error) {
	company := tenant.Company
	companyID := company.Id

	expensePubID, err := int64FromRecord(expenseRec, "public_id")
	if err != nil {
		return postedExpenseResult{}, err
	}
	if expenseRec.GetString("company") != companyID || isRecordSoftDeleted(expenseRec) {
		return postedExpenseResult{}, ErrExpenseNotFound
	}
	if strings.TrimSpace(expenseRec.GetString("journal_entry")) != "" || expenseRec.GetString("status") != ExpenseStatusDraft {
		return postedExpenseResult{}, fmt.Errorf("%w: expense %d is already %s", ErrDocumentConflict, expensePubID, expenseRec.GetString("status"))
	}

	expDate, err := ParseDateOnly(strings.TrimSpace(expenseRec.GetString("expense_date")))
	if err != nil {
		return postedExpenseResult{}, fmt.Errorf("%w: invalid expense_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(company, expDate); err != nil {
		return postedExpenseResult{}, err
	}

	book, err := loadAccountBook(ctx, txApp, companyID)
	if err != nil {
		return postedExpenseResult{}, err
	}

	payAccID := strings.TrimSpace(expenseRec.GetString("payment_account"))
	payAcc := book.byID[payAccID]
	if payAcc == nil || !payAcc.GetBool("is_active") || accountDeleted(payAcc) {
		return postedExpenseResult{}, fmt.Errorf("%w: expense payment account is unavailable", ErrInvalidDocument)
	}

	homeCurrency := normalizedCompanyHomeCurrency(company)
	payRawCurrency := strings.ToUpper(strings.TrimSpace(payAcc.GetString("currency_code")))
	isForeign := payRawCurrency != "" && payRawCurrency != homeCurrency
	effectiveCurrency := homeCurrency
	if isForeign {
		if !isoCurrencyCodePattern.MatchString(payRawCurrency) {
			return postedExpenseResult{}, fmt.Errorf("%w: expense payment account has invalid currency_code %q", ErrInvalidDocument, payRawCurrency)
		}
		effectiveCurrency = payRawCurrency
	}
	if expCurrency := strings.ToUpper(strings.TrimSpace(expenseRec.GetString("currency_code"))); expCurrency != "" && expCurrency != effectiveCurrency {
		return postedExpenseResult{}, fmt.Errorf("%w: expense currency_code %s does not match payment account currency %s", ErrInvalidDocument, expCurrency, effectiveCurrency)
	}
	if !isForeign && strings.TrimSpace(expenseRec.GetString("fx_rate")) != "" {
		return postedExpenseResult{}, fmt.Errorf("%w: home-currency expense cannot set fx_rate", ErrInvalidDocument)
	}

	lineRecs, err := txApp.FindRecordsByFilter(
		CollectionExpenseLines,
		"company = {:company} && expense = {:expense}",
		"line_order,public_id",
		v1BankingMaxLines,
		0,
		dbx.Params{"company": companyID, "expense": expenseRec.Id},
	)
	if err != nil {
		return postedExpenseResult{}, fmt.Errorf("load expense lines: %w", err)
	}
	if len(lineRecs) == 0 {
		return postedExpenseResult{}, fmt.Errorf("%w: expense has no lines or zero amount; cannot post", ErrInvalidDocument)
	}

	// Enforce filed tax period lock across all primary and secondary tax codes
	// (including non-recoverable taxes), mirroring TaxPeriodLockGuard::ensureNotFiled.
	if err := ensureExpenseTaxPeriodsOpenInTx(txApp, companyID, string(expDate), lineRecs); err != nil {
		return postedExpenseResult{}, err
	}

	type groupedExpenseLeg struct {
		account      *core.Record
		cents        Cents
		descriptions []string
		class        string
		location     string
	}
	expenseLegOrder := make([]string, 0, len(lineRecs))
	expenseLegsByAcc := make(map[string]*groupedExpenseLeg, len(lineRecs))

	taxPayableOrder := make([]string, 0, 4)
	taxByPayableAcc := make(map[string]Cents)

	var (
		totalCents       Cents
		totalNetCents    Cents
		totalTaxCents    Cents
		totalSecTaxCents Cents
	)

	taxCodeCache := make(map[string]*core.Record)
	agencyCache := make(map[string]*core.Record)
	loadTaxCode := func(id string) (*core.Record, error) {
		if rec, ok := taxCodeCache[id]; ok {
			return rec, nil
		}
		rec, findErr := txApp.FindRecordById(CollectionTaxCodes, id)
		if findErr != nil || rec.GetString("company") != companyID {
			return nil, fmt.Errorf("%w: expense tax code missing", ErrInvalidDocument)
		}
		taxCodeCache[id] = rec
		return rec, nil
	}
	loadAgencyPayable := func(agencyID string) (*core.Record, error) {
		if agencyID == "" {
			return nil, fmt.Errorf("%w: recoverable expense tax requires a tax agency with a payable account", ErrInvalidDocument)
		}
		agency, ok := agencyCache[agencyID]
		if !ok {
			rec, findErr := txApp.FindRecordById(CollectionTaxAgencies, agencyID)
			if findErr != nil || rec.GetString("company") != companyID {
				return nil, fmt.Errorf("%w: recoverable expense tax agency is unavailable", ErrInvalidDocument)
			}
			agency = rec
			agencyCache[agencyID] = agency
		}
		payableID := strings.TrimSpace(agency.GetString("liability_account"))
		payable := book.byID[payableID]
		if payable == nil || !payable.GetBool("is_active") || accountDeleted(payable) {
			return nil, fmt.Errorf("%w: recoverable expense tax requires an active payable account", ErrInvalidDocument)
		}
		return payable, nil
	}

	for _, lr := range lineRecs {
		accID := strings.TrimSpace(lr.GetString("account"))
		acc := book.byID[accID]
		if acc == nil || !acc.GetBool("is_active") || accountDeleted(acc) {
			return postedExpenseResult{}, fmt.Errorf("%w: expense line account is unavailable", ErrInvalidDocument)
		}
		if err := validateExpenseLineAccountCurrency(homeCurrency, effectiveCurrency, acc); err != nil {
			return postedExpenseResult{}, err
		}
		netCents, err := CentsFromRecord(lr.GetFloat("amount_cents"))
		if err != nil {
			return postedExpenseResult{}, err
		}
		taxCents, err := CentsFromRecord(lr.GetFloat("tax_cents"))
		if err != nil {
			return postedExpenseResult{}, err
		}
		secTaxCents, err := CentsFromRecord(lr.GetFloat("secondary_tax_cents"))
		if err != nil {
			return postedExpenseResult{}, err
		}

		totalNetCents, err = totalNetCents.Add(netCents)
		if err != nil {
			return postedExpenseResult{}, err
		}
		totalTaxCents, err = totalTaxCents.Add(taxCents)
		if err != nil {
			return postedExpenseResult{}, err
		}
		totalSecTaxCents, err = totalSecTaxCents.Add(secTaxCents)
		if err != nil {
			return postedExpenseResult{}, err
		}

		lineGross, err := netCents.Add(taxCents)
		if err != nil {
			return postedExpenseResult{}, err
		}
		lineGross, err = lineGross.Add(secTaxCents)
		if err != nil {
			return postedExpenseResult{}, err
		}
		totalCents, err = totalCents.Add(lineGross)
		if err != nil {
			return postedExpenseResult{}, err
		}

		var nonRecoverable Cents
		for _, taxPart := range []struct {
			codeID string
			cents  Cents
		}{
			{strings.TrimSpace(lr.GetString("tax_code")), taxCents},
			{strings.TrimSpace(lr.GetString("secondary_tax_code")), secTaxCents},
		} {
			if taxPart.codeID == "" {
				if taxPart.cents != 0 {
					return postedExpenseResult{}, fmt.Errorf("%w: expense tax amount requires a tax code", ErrInvalidDocument)
				}
				continue
			}
			codeRec, codeErr := loadTaxCode(taxPart.codeID)
			if codeErr != nil {
				return postedExpenseResult{}, codeErr
			}
			if taxPart.cents == 0 {
				continue
			}
			if !codeRec.GetBool("is_recoverable") {
				nonRecoverable, err = nonRecoverable.Add(taxPart.cents)
				if err != nil {
					return postedExpenseResult{}, err
				}
				continue
			}
			payableAcc, payErr := loadAgencyPayable(strings.TrimSpace(codeRec.GetString("tax_agency")))
			if payErr != nil {
				return postedExpenseResult{}, payErr
			}
			if _, seen := taxByPayableAcc[payableAcc.Id]; !seen {
				taxPayableOrder = append(taxPayableOrder, payableAcc.Id)
			}
			nextTax, addErr := taxByPayableAcc[payableAcc.Id].Add(taxPart.cents)
			if addErr != nil {
				return postedExpenseResult{}, addErr
			}
			taxByPayableAcc[payableAcc.Id] = nextTax
		}

		legCents, err := netCents.Add(nonRecoverable)
		if err != nil {
			return postedExpenseResult{}, err
		}
		grp, exists := expenseLegsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")]
		if !exists {
			grp = &groupedExpenseLeg{account: acc, class: lr.GetString("class"), location: lr.GetString("location")}
			expenseLegsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")] = grp
			expenseLegOrder = append(expenseLegOrder, acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location"))
		}
		grp.cents, err = grp.cents.Add(legCents)
		if err != nil {
			return postedExpenseResult{}, err
		}
		grp.descriptions = append(grp.descriptions, lr.GetString("description"))
	}

	if totalCents <= 0 {
		return postedExpenseResult{}, fmt.Errorf("%w: expense has no lines or zero amount; cannot post", ErrInvalidDocument)
	}

	type expensePostingLeg struct {
		account  *core.Record
		foreign  Cents
		home     Cents
		memo     string
		class    string
		location string
	}
	legs := make([]expensePostingLeg, 0, len(expenseLegOrder)+len(taxPayableOrder))
	for _, legKey := range expenseLegOrder {
		grp := expenseLegsByAcc[legKey]
		if grp.cents == 0 {
			continue
		}
		legs = append(legs, expensePostingLeg{
			account:  grp.account,
			foreign:  grp.cents,
			memo:     joinLineDescriptions(grp.descriptions),
			class:    grp.class,
			location: grp.location,
		})
	}
	for _, payableAccID := range taxPayableOrder {
		taxAmt := taxByPayableAcc[payableAccID]
		if taxAmt == 0 {
			continue
		}
		legs = append(legs, expensePostingLeg{
			account: book.byID[payableAccID],
			foreign: taxAmt,
			memo:    "Input tax credit",
		})
	}
	if len(legs) == 0 {
		return postedExpenseResult{}, fmt.Errorf("%w: expense has no lines or zero amount; cannot post", ErrInvalidDocument)
	}

	var fxRate string
	payHome := totalCents
	if isForeign {
		var rateErr error
		fxRate, rateErr = lockExpenseRateInTx(txApp, companyID, expenseRec, payRawCurrency, homeCurrency, expDate)
		if rateErr != nil {
			return postedExpenseResult{}, rateErr
		}
		convertedPayHome, mulErr := totalCents.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return postedExpenseResult{}, fmt.Errorf("%w: expense conversion: %v", ErrAmountRange, mulErr)
		}
		if convertedPayHome <= 0 {
			return postedExpenseResult{}, fmt.Errorf("%w: converted home amount must be positive", ErrInvalidDocument)
		}
		payHome = convertedPayHome

		homes := make([]int64, len(legs))
		for i := range legs {
			convertedLeg, legErr := legs[i].foreign.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
			if legErr != nil {
				return postedExpenseResult{}, fmt.Errorf("%w: expense leg conversion: %v", ErrAmountRange, legErr)
			}
			homes[i] = int64(convertedLeg)
		}
		applyDepositRoundingPlug(homes, int64(payHome))
		for i := range legs {
			h, rangeErr := NewCents(homes[i])
			if rangeErr != nil {
				return postedExpenseResult{}, rangeErr
			}
			if h == 0 {
				return postedExpenseResult{}, fmt.Errorf("%w: a foreign expense line rounds to zero home cents and cannot be posted", ErrInvalidDocument)
			}
			if (legs[i].foreign > 0 && h < 0) || (legs[i].foreign < 0 && h > 0) {
				return postedExpenseResult{}, fmt.Errorf("%w: foreign expense rounding plug inverted a leg sign", ErrInvalidDocument)
			}
			legs[i].home = h
		}
	} else {
		for i := range legs {
			legs[i].home = legs[i].foreign
		}
	}

	payeeContactID := strings.TrimSpace(expenseRec.GetString("payee_contact"))
	jLines := make([]subledgerJournalLine, 0, len(legs)+1)
	var fxAmounts []depositFXSide
	if isForeign {
		fxAmounts = make([]depositFXSide, 0, len(legs)+1)
	}
	for _, leg := range legs {
		var debit, credit int64
		if leg.home > 0 {
			debit = int64(leg.home)
		} else {
			credit = int64(-leg.home)
		}
		jLines = append(jLines, subledgerJournalLine{
			account:  leg.account,
			debit:    debit,
			credit:   credit,
			memo:     leg.memo,
			contact:  payeeContactID,
			class:    leg.class,
			location: leg.location,
		})
		if isForeign {
			var fDebit, fCredit int64
			if leg.foreign > 0 {
				fDebit = int64(leg.foreign)
			} else {
				fCredit = int64(-leg.foreign)
			}
			fxAmounts = append(fxAmounts, depositFXSide{debit: fDebit, credit: fCredit})
		}
	}

	bankLegIndex := len(jLines)
	jLines = append(jLines, subledgerJournalLine{
		account: payAcc,
		credit:  int64(payHome),
		memo:    expenseBankLineMemo(expenseRec),
		contact: payeeContactID,
	})
	if isForeign {
		fxAmounts = append(fxAmounts, depositFXSide{credit: int64(totalCents)})
	}

	nowUTC := opts.nowUTC
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}

	entryMemo := expenseJournalMemo(expenseRec)
	jeRec, jePubID, createdLines, accountsByID, err := postSubledgerJournalWithSourceInTx(
		txApp,
		tenant,
		expDate,
		entryMemo,
		ExpenseSourceKind,
		expenseRec.Id,
		expensePubID,
		true,
		jLines,
		nowUTC,
	)
	if err != nil {
		return postedExpenseResult{}, err
	}
	if isForeign {
		if err := stampBankingJournalFX(txApp, companyID, jeRec.Id, depositFXStamp{
			currency: payRawCurrency,
			rate:     fxRate,
			amounts:  fxAmounts,
		}, "expense"); err != nil {
			return postedExpenseResult{}, err
		}
		createdLines, err = loadJournalLines(txApp, companyID, jeRec.Id)
		if err != nil {
			return postedExpenseResult{}, err
		}
	}
	if bankLegIndex >= len(createdLines) {
		return postedExpenseResult{}, fmt.Errorf("%w: expense journal entry missing payment leg", ErrInvalidDocument)
	}

	bankLineRec := createdLines[bankLegIndex]
	bankLinePubID, err := int64FromRecord(bankLineRec, "public_id")
	if err != nil {
		return postedExpenseResult{}, err
	}
	contraLineRec := createdLines[0]
	contraLinePubID, err := int64FromRecord(contraLineRec, "public_id")
	if err != nil {
		return postedExpenseResult{}, err
	}

	expenseRec.Set("amount_cents", int64(totalCents))
	if isForeign {
		expenseRec.Set("currency_code", payRawCurrency)
		expenseRec.Set("fx_rate", fxRate)
		expenseRec.Set("has_home_amount_cents", true)
		expenseRec.Set("home_amount_cents", int64(payHome))
	} else {
		expenseRec.Set("currency_code", "")
		expenseRec.Set("fx_rate", "")
		expenseRec.Set("has_home_amount_cents", false)
		expenseRec.Set("home_amount_cents", int64(0))
	}
	expenseRec.Set("status", ExpenseStatusPosted)
	expenseRec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		expenseRec.Set("posted_by_user", staffID)
	}
	expenseRec.Set("journal_entry", jeRec.Id)
	if err := txApp.Save(expenseRec); err != nil {
		return postedExpenseResult{}, fmt.Errorf("stamp posted expense %d: %w", expensePubID, err)
	}

	expAuditPayload := map[string]any{
		"public_id":          expensePubID,
		"reference":          expenseRec.GetString("reference"),
		"expense_date":       string(expDate),
		"payee_name":         expenseRec.GetString("payee_name"),
		"amount_cents":       int64(totalCents),
		"payment_account_id": int64(payAcc.GetFloat("public_id")),
		"journal_entry_id":   jePubID,
	}
	if isForeign {
		expAuditPayload["currency_code"] = payRawCurrency
		expAuditPayload["fx_rate"] = fxRate
		expAuditPayload["home_amount_cents"] = int64(payHome)
	}
	if payeeContactID != "" {
		if cid := lookupRecordPublicID(txApp, CollectionContacts, payeeContactID); cid > 0 {
			expAuditPayload["payee_contact_id"] = cid
		}
	}
	if pmID := strings.TrimSpace(expenseRec.GetString("payment_method")); pmID != "" {
		if mid := lookupRecordPublicID(txApp, access.CollectionPaymentMethods, pmID); mid > 0 {
			expAuditPayload["payment_method_id"] = mid
		}
	}
	attachWarningAudit(expAuditPayload, opts.warnCheck)
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionExpensePosted, auditResourceExpense, expenseRec.Id, expAuditPayload); err != nil {
		return postedExpenseResult{}, err
	}

	postSnap := snapshotV1JournalEntry(jeRec, createdLines, accountsByID)
	attachWarningAudit(postSnap, opts.warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, jeRec.Id, postSnap); err != nil {
		return postedExpenseResult{}, err
	}
	if opts.writeJournalOutbox {
		outboxRes := Result{
			EntryID:  jePubID,
			EntryNo:  jeRec.GetString("entry_no"),
			Revision: 1,
			Posted:   true,
		}
		dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, companyID, jePubID)
		if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, jeRec, outboxRes, expDate); err != nil {
			return postedExpenseResult{}, err
		}
	}

	return postedExpenseResult{
		ExpenseRec:              expenseRec,
		ExpensePublicID:         expensePubID,
		JournalEntryRec:         jeRec,
		JournalEntryPublicID:    jePubID,
		JournalEntryNo:          jeRec.GetString("entry_no"),
		BankJournalLineRec:      bankLineRec,
		BankJournalLinePublicID: bankLinePubID,
		ContraJournalLineRec:    contraLineRec,
		ContraJournalLinePubID:  contraLinePubID,
		TotalCents:              totalCents,
		HomeAmountCents:         payHome,
		CurrencyCode:            effectiveCurrency,
		FXRate:                  fxRate,
		NetAmountCents:          totalNetCents,
		TaxCents:                totalTaxCents,
		SecondaryTaxCents:       totalSecTaxCents,
	}, nil
}

// voidExpenseInTx is the explicit posted-expense void primitive mirroring
// Laravel ExpensePoster::void() and JournalPoster::void().
//
// It enforces:
//   - posted-only voiding (rejects draft and already-voided expenses)
//   - bank reconciliation / cleared-line lock guard (ErrJournalConflict)
//   - company period lock_date and warn_date confirmation on voidDate
//   - filed tax period lock guard across all primary and secondary tax codes on voidDate
//   - exact line-for-line reversing journal entry with swapped debits/credits,
//     preserved memos/contacts/tax/FX metadata, and preflighted balance updates
//   - atomic journal_entry.posted (reversal), journal_entry.voided (original),
//     expense.voided audit rows, and journal_entry.voided outbox row
func voidExpenseInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	expenseRec *core.Record,
	opts expenseVoidOptions,
) (voidedExpenseResult, error) {
	company := tenant.Company
	companyID := company.Id

	if expenseRec == nil || expenseRec.GetString("company") != companyID || isRecordSoftDeleted(expenseRec) {
		return voidedExpenseResult{}, ErrExpenseNotFound
	}
	expensePubID, err := int64FromRecord(expenseRec, "public_id")
	if err != nil {
		return voidedExpenseResult{}, err
	}

	status := strings.TrimSpace(expenseRec.GetString("status"))
	if status == ExpenseStatusVoid {
		return voidedExpenseResult{}, fmt.Errorf("%w: expense %d is already voided", ErrDocumentConflict, expensePubID)
	}
	origJournalID := strings.TrimSpace(expenseRec.GetString("journal_entry"))
	if status != ExpenseStatusPosted || origJournalID == "" {
		return voidedExpenseResult{}, fmt.Errorf("%w: expense %d is not posted", ErrDocumentConflict, expensePubID)
	}

	orig, err := txApp.FindRecordById(CollectionJournalEntries, origJournalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return voidedExpenseResult{}, fmt.Errorf("%w: expense %d journal entry no longer exists", ErrDocumentConflict, expensePubID)
		}
		return voidedExpenseResult{}, fmt.Errorf("load expense %d journal entry: %w", expensePubID, err)
	}
	if orig.GetString("company") != companyID {
		return voidedExpenseResult{}, ErrJournalNotFound
	}
	if !orig.GetBool("is_posted") {
		return voidedExpenseResult{}, fmt.Errorf("%w: expense %d journal entry is not posted", ErrDocumentConflict, expensePubID)
	}
	if isVoided(orig) || strings.TrimSpace(orig.GetString("reversed_by_entry")) != "" {
		return voidedExpenseResult{}, fmt.Errorf("%w: expense %d journal entry is already voided or reversed", ErrDocumentConflict, expensePubID)
	}

	origRevision, err := int64FromRecord(orig, "revision")
	if err != nil {
		return voidedExpenseResult{}, fmt.Errorf("read expense journal revision: %w", err)
	}
	if origRevision >= MaxSafeCents {
		return voidedExpenseResult{}, fmt.Errorf("expense journal revision overflow: %w", ErrAmountRange)
	}
	origPubID, err := int64FromRecord(orig, "public_id")
	if err != nil {
		return voidedExpenseResult{}, err
	}

	origLines, err := loadJournalLines(txApp, companyID, orig.Id)
	if err != nil {
		return voidedExpenseResult{}, err
	}
	if err := validateStoredLinesForPost(origLines); err != nil {
		return voidedExpenseResult{}, err
	}

	// Clearing / completed-reconciliation lock guard: reversing a line claimed
	// by a completed reconciliation (or cleared) would alter its cleared balance.
	if err := ensureLinesNotClearedOrReconciled(txApp, companyID, origLines); err != nil {
		return voidedExpenseResult{}, err
	}

	nowUTC := opts.nowUTC
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}

	var voidDate DateOnly
	if rawVoidDate := strings.TrimSpace(opts.voidDate); rawVoidDate != "" {
		voidDate, err = ParseDateOnly(rawVoidDate)
		if err != nil {
			return voidedExpenseResult{}, fmt.Errorf("%w: invalid void_date", ErrInvalidDocument)
		}
	} else {
		voidDate = companyToday(company, nowUTC)
	}

	// Period lock_date and warn_date guard on the reversal date (original stays untouched).
	warnCheck, err := checkPeriodDates(company, []DateOnly{voidDate}, opts.confirmWarnings)
	if err != nil {
		return voidedExpenseResult{}, err
	}

	// Tax filing guard across all primary and secondary tax codes on the expense
	// for voidDate, preventing a void reversal from altering a filed return period.
	expLines, err := txApp.FindRecordsByFilter(
		CollectionExpenseLines,
		"company = {:company} && expense = {:expense}",
		"line_order,public_id",
		v1BankingMaxLines,
		0,
		dbx.Params{"company": companyID, "expense": expenseRec.Id},
	)
	if err != nil {
		return voidedExpenseResult{}, fmt.Errorf("load expense lines for void: %w", err)
	}
	if err := ensureExpenseTaxPeriodsOpenInTx(txApp, companyID, string(voidDate), expLines); err != nil {
		return voidedExpenseResult{}, err
	}

	reversalMemo := strings.TrimSpace(opts.memo)
	if reversalMemo == "" {
		if ref := strings.TrimSpace(expenseRec.GetString("reference")); ref != "" {
			reversalMemo = "Void of expense " + ref
		} else {
			reversalMemo = "Void of expense"
		}
	}
	if len(reversalMemo) > maxLongTextBytes {
		return voidedExpenseResult{}, fmt.Errorf("%w: void memo exceeds maximum length", ErrInvalidDocument)
	}

	// Reversals allow accounts that have since been deactivated (matching
	// JournalPoster::void and Service.handleVoid) while rejecting deleted or
	// cross-tenant accounts.
	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, companyID, origLines, false)
	if err != nil {
		return voidedExpenseResult{}, err
	}
	deltas, err := computeDeltaFromStoredLines(origLines, true)
	if err != nil {
		return voidedExpenseResult{}, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return voidedExpenseResult{}, err
	}

	reversalEntryNo, err := nextReversalEntryNo(txApp, orig, nowUTC)
	if err != nil {
		return voidedExpenseResult{}, err
	}
	reversalPubID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return voidedExpenseResult{}, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return voidedExpenseResult{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	reversal := core.NewRecord(entriesCol)
	reversal.Set("public_id", reversalPubID)
	reversal.Set("company", companyID)
	reversal.Set("entry_no", reversalEntryNo)
	reversal.Set("entry_date", string(voidDate))
	reversal.Set("memo", reversalMemo)
	reversal.Set("source_kind", ExpenseSourceKind)
	reversal.Set("source_public_id", expensePubID)
	reversal.Set("has_source_public_id", true)
	reversal.Set("is_posted", true)
	reversal.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		reversal.Set("posted_by_user", staffID)
	}
	reversal.Set("reverses_entry", orig.Id)
	reversal.Set("revision", int64(1))
	if err := txApp.Save(reversal); err != nil {
		return voidedExpenseResult{}, fmt.Errorf("create expense void reversal entry: %w", err)
	}

	reversalLines, err := createReversingLines(txApp, companyID, reversal, voidDate, true, origLines)
	if err != nil {
		return voidedExpenseResult{}, err
	}

	newOrigRevision := origRevision + 1
	orig.Set("voided_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		orig.Set("voided_by_user", staffID)
	}
	orig.Set("reversed_by_entry", reversal.Id)
	orig.Set("revision", newOrigRevision)
	if err := txApp.Save(orig); err != nil {
		return voidedExpenseResult{}, fmt.Errorf("mark original expense journal voided: %w", err)
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return voidedExpenseResult{}, err
	}

	expenseRec.Set("status", ExpenseStatusVoid)
	expenseRec.Set("voided_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		expenseRec.Set("voided_by_user", staffID)
	}
	if err := txApp.Save(expenseRec); err != nil {
		return voidedExpenseResult{}, fmt.Errorf("mark expense %d voided: %w", expensePubID, err)
	}

	reversalSnap := snapshotV1JournalEntry(reversal, reversalLines, accountsByID)
	attachWarningAudit(reversalSnap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, reversal.Id, reversalSnap); err != nil {
		return voidedExpenseResult{}, err
	}

	voidJEAuditPayload := map[string]any{
		"original":           snapshotV1JournalEntry(orig, origLines, accountsByID),
		"reversal_entry_id":  reversalPubID,
		"reversal_record_id": reversal.Id,
		"reversal_entry_no":  reversalEntryNo,
	}
	attachWarningAudit(voidJEAuditPayload, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionVoided, orig.Id, voidJEAuditPayload); err != nil {
		return voidedExpenseResult{}, err
	}

	expVoidAuditPayload := map[string]any{
		"public_id":                 expensePubID,
		"reference":                 expenseRec.GetString("reference"),
		"expense_date":              expenseRec.GetString("expense_date"),
		"void_date":                 string(voidDate),
		"voided_at":                 nowUTC.Format(time.RFC3339Nano),
		"amount_cents":              int64(expenseRec.GetFloat("amount_cents")),
		"journal_entry_id":          origPubID,
		"reversal_journal_entry_id": reversalPubID,
		"reversal_entry_no":         reversalEntryNo,
	}
	if curr := strings.ToUpper(strings.TrimSpace(expenseRec.GetString("currency_code"))); curr != "" {
		expVoidAuditPayload["currency_code"] = curr
	}
	if fxRate := strings.TrimSpace(expenseRec.GetString("fx_rate")); fxRate != "" {
		expVoidAuditPayload["fx_rate"] = fxRate
	}
	if expenseRec.GetBool("has_home_amount_cents") {
		if homeCents, homeErr := CentsFromRecord(expenseRec.GetFloat("home_amount_cents")); homeErr == nil {
			expVoidAuditPayload["home_amount_cents"] = int64(homeCents)
		}
	}
	attachWarningAudit(expVoidAuditPayload, warnCheck)
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionExpenseVoided, auditResourceExpense, expenseRec.Id, expVoidAuditPayload); err != nil {
		return voidedExpenseResult{}, err
	}

	outboxRes := Result{
		EntryID:    origPubID,
		EntryNo:    orig.GetString("entry_no"),
		Revision:   newOrigRevision,
		Posted:     true,
		ReversalID: reversalPubID,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d:rev%d", auditActionVoided, companyID, origPubID, newOrigRevision, reversalPubID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionVoided, dedupeKey, orig, outboxRes, voidDate); err != nil {
		return voidedExpenseResult{}, err
	}

	return voidedExpenseResult{
		ExpenseRec:                expenseRec,
		ExpensePublicID:           expensePubID,
		OriginalJournalEntryRec:   orig,
		OriginalJournalEntryPubID: origPubID,
		ReversalJournalEntryRec:   reversal,
		ReversalJournalEntryPubID: reversalPubID,
		ReversalJournalEntryNo:    reversalEntryNo,
		VoidDate:                  voidDate,
	}, nil
}

// ---------------------------------------------------------------------------
// Shared Expense / Currency / Tax / Memo Helpers
// ---------------------------------------------------------------------------

func normalizedCompanyHomeCurrency(company *core.Record) string {
	home := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if home == "" {
		return "USD"
	}
	return home
}

// validateExpenseLineAccountCurrency enforces currency compatibility between an
// expense's payment account and a category/line account (grounded in Laravel
// StatementLineCurrencyGuard::assertCategoriesFit and Juniper Tally's bank
// statement guard): a line account must be in the company home currency or the
// payment account's own currency.
func validateExpenseLineAccountCurrency(homeCurrency, paymentAccountCurrency string, lineAcc *core.Record) error {
	if lineAcc == nil {
		return nil
	}
	lineCurrency := strings.ToUpper(strings.TrimSpace(lineAcc.GetString("currency_code")))
	if lineCurrency == "" || lineCurrency == homeCurrency || lineCurrency == paymentAccountCurrency {
		return nil
	}
	return fmt.Errorf(
		"%w: that category is an account in another currency (%s vs %s) — record a transfer between the two accounts instead",
		ErrInvalidDocument,
		lineCurrency,
		paymentAccountCurrency,
	)
}

// lockExpenseRateInTx resolves and validates the applicable exchange rate for a
// foreign-currency expense at post time, mirroring Laravel
// ExpensePoster::lockRate():
//   - if the draft already carries fx_rate, validate and normalize it;
//   - otherwise resolve the winning stored rate via LookupExchangeRate
//     (tenant override then shared/global, rate_date <= expense_date,
//     manual > opening > api, zero network calls).
func lockExpenseRateInTx(
	txApp core.App,
	companyID string,
	expenseRec *core.Record,
	foreignCurrency string,
	homeCurrency string,
	expDate DateOnly,
) (string, error) {
	if existing := strings.TrimSpace(expenseRec.GetString("fx_rate")); existing != "" {
		norm, ok := NormalizeFXRate(existing)
		if !ok {
			return "", fmt.Errorf("%w: invalid expense fx_rate %q", ErrInvalidExchangeRate, existing)
		}
		return norm, nil
	}
	rawRate, err := LookupExchangeRate(txApp, companyID, foreignCurrency, homeCurrency, expDate)
	if err != nil {
		return "", err
	}
	norm, ok := NormalizeFXRate(rawRate)
	if !ok {
		return "", fmt.Errorf("%w: invalid exchange rate %q for %s->%s", ErrInvalidExchangeRate, rawRate, foreignCurrency, homeCurrency)
	}
	return norm, nil
}

func ensureExpenseTaxPeriodsOpenInTx(txApp core.App, companyID, entryDate string, lines []*core.Record) error {
	seenCodeIDs := make(map[string]struct{})
	seenAgencyIDs := make(map[string]struct{})
	for _, ln := range lines {
		for _, field := range []string{"tax_code", "secondary_tax_code"} {
			codeID := strings.TrimSpace(ln.GetString(field))
			if codeID == "" {
				continue
			}
			if _, ok := seenCodeIDs[codeID]; ok {
				continue
			}
			seenCodeIDs[codeID] = struct{}{}

			code, err := txApp.FindRecordById(CollectionTaxCodes, codeID)
			if err != nil || code.GetString("company") != companyID {
				return fmt.Errorf("%w: expense tax code missing", ErrInvalidDocument)
			}
			agencyID := strings.TrimSpace(code.GetString("tax_agency"))
			if agencyID == "" {
				continue
			}
			if _, ok := seenAgencyIDs[agencyID]; ok {
				continue
			}
			seenAgencyIDs[agencyID] = struct{}{}

			covered, err := filedReturnCoversDate(txApp, companyID, agencyID, entryDate)
			if err != nil {
				return err
			}
			if covered {
				return ErrTaxPeriodFiled
			}
		}
	}
	return nil
}

// isExpensePaymentSourceAccount mirrors Account::scopeExpensePaymentSources().
func isExpensePaymentSourceAccount(acc *core.Record) bool {
	if acc == nil {
		return false
	}
	subtype := strings.TrimSpace(acc.GetString("subtype"))
	if subtype == "bank" || subtype == "credit_card" {
		return true
	}
	if !acc.GetBool("use_for_expenses") || acc.GetBool("is_system") {
		return false
	}
	switch subtype {
	case "current_asset", "current_liability", "long_term_liability", "other_liability":
		return true
	default:
		return false
	}
}

// isAccountSelectableForItemAccount mirrors Account::scopeSelectableForItemAccount().
func isAccountSelectableForItemAccount(acc *core.Record) bool {
	if acc == nil || !acc.GetBool("is_active") || accountDeleted(acc) {
		return false
	}
	switch strings.TrimSpace(acc.GetString("type")) {
	case "asset", "liability", "income", "expense":
	default:
		return false
	}
	switch strings.TrimSpace(acc.GetString("subtype")) {
	case "accounts_receivable", "accounts_payable", "undeposited_funds":
		return false
	default:
		return true
	}
}

// isPurchaseUsableTaxCode mirrors TaxCode::scopeUsableForPurchases().
func isPurchaseUsableTaxCode(code *core.Record) bool {
	if code == nil || !code.GetBool("is_active") {
		return false
	}
	appliesTo := strings.TrimSpace(code.GetString("applies_to"))
	return appliesTo == "purchase_only" || appliesTo == "both"
}

// expenseJournalMemo mirrors ExpensePoster::post() line 78:
// 'Expense' . ($expense->reference ? ' ' . $expense->reference : ”) . ' — ' . $expense->payee_name.
func expenseJournalMemo(expenseRec *core.Record) string {
	ref := strings.TrimSpace(expenseRec.GetString("reference"))
	payee := strings.TrimSpace(expenseRec.GetString("payee_name"))
	if ref != "" {
		return "Expense " + ref + " \u2014 " + payee
	}
	return "Expense \u2014 " + payee
}

// expenseBankLineMemo mirrors App\Support\Banking\BankLineMemo::forSource($expense).
func expenseBankLineMemo(expenseRec *core.Record) string {
	label := "Expense"
	if ref := strings.TrimSpace(expenseRec.GetString("reference")); ref != "" {
		label = "Expense " + ref
	}
	return composeBankLineMemo(label, expenseRec.GetString("memo"))
}

// composeBankLineMemo mirrors App\Support\Banking\BankLineMemo::compose().
func composeBankLineMemo(label, detail string) string {
	flat := strings.Join(strings.Fields(detail), " ")
	if flat == "" {
		return label
	}
	if utf8.RuneCountInString(flat) > bankLineMemoMaxDetail {
		flat = strings.TrimRightFunc(truncateRunes(flat, bankLineMemoMaxDetail), unicode.IsSpace) + "\u2026"
	}
	return label + ": " + flat
}

// joinLineDescriptions mirrors App\Services\Posting\Concerns\JoinsLineDescriptions.
func joinLineDescriptions(descriptions []string) string {
	seen := make(map[string]struct{}, len(descriptions))
	distinct := make([]string, 0, len(descriptions))
	for _, raw := range descriptions {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		distinct = append(distinct, trimmed)
	}
	return strings.Join(distinct, "; ")
}

func resolveRecordStatementPurchaseTaxCodesInTx(
	txApp core.App,
	companyID string,
	taxCodeID *int64,
	secondaryTaxCodeID *int64,
) (*core.Record, *core.Record, error) {
	// A lone secondary tax code is promoted to primary (RecordStatementLine.php lines 185-187).
	if taxCodeID == nil && secondaryTaxCodeID != nil {
		taxCodeID = secondaryTaxCodeID
		secondaryTaxCodeID = nil
	}
	if taxCodeID == nil {
		return nil, nil, nil
	}
	if secondaryTaxCodeID != nil && *secondaryTaxCodeID == *taxCodeID {
		return nil, nil, fmt.Errorf("%w: choose two different tax codes", ErrInvalidBankStatementImport)
	}

	primary, err := resolveRecordStatementPurchaseTaxCodeInTx(txApp, companyID, *taxCodeID)
	if err != nil {
		return nil, nil, err
	}
	var secondary *core.Record
	if secondaryTaxCodeID != nil {
		secondary, err = resolveRecordStatementPurchaseTaxCodeInTx(txApp, companyID, *secondaryTaxCodeID)
		if err != nil {
			return nil, nil, err
		}
	}
	return primary, secondary, nil
}

func resolveRecordStatementPurchaseTaxCodeInTx(txApp core.App, companyID string, taxCodePublicID int64) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionTaxCodes,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": taxCodePublicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: that tax code is no longer available for purchases — choose another", ErrInvalidBankStatementImport)
		}
		return nil, fmt.Errorf("lookup statement tax code %d: %w", taxCodePublicID, err)
	}
	if !isPurchaseUsableTaxCode(rec) {
		return nil, fmt.Errorf("%w: that tax code is no longer available for purchases — choose another", ErrInvalidBankStatementImport)
	}
	if _, err := parseTaxCodePercentRat(rec); err != nil {
		return nil, fmt.Errorf("%w: tax code %d has an invalid rate", ErrInvalidBankStatementImport, taxCodePublicID)
	}
	return rec, nil
}
