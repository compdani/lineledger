package ledger

import (
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	// Idempotency operation name scoped in ll_command_results for SaveBillPayment.
	opBillPaymentSave = "bill_payment.save"
)

type billPaymentFXLineMemo struct {
	currencyCode  string
	fxRate        string
	foreignDebit  int64
	foreignCredit int64
}

type billPaymentResolvedApp struct {
	billRec       *core.Record
	billPubID     int64
	amountCents   Cents
	billFXRate    string // normalized locked rate for foreign bills; "" for home bills
	effectivePaid int64
	total         int64
}

type billPaymentPostingPlan struct {
	isForeign         bool
	currencyCode      string // "" for home payments; uppercase 3-letter code for foreign
	fxRate            string // locked payment rate for foreign payments; "" for home
	bankHome          Cents  // home cents credited to paid_from_account
	apNetDebitHome    Cents  // total home cents debited to AP control across applications
	realizedFXCents   int64  // bankHome - apNetDebitHome (>0 loss debit, <0 gain credit, 0 none)
	controlAcc        *core.Record
	gainLossAcc       *core.Record // non-nil only when isForeign && realizedFXCents != 0
	entryMemo         string
	jLines            []subledgerJournalLine
	fxMemos           []billPaymentFXLineMemo // 1:1 with jLines when isForeign; nil for home
	bankLineHasFXMemo bool
}

func effectiveBillCurrency(company, billRec *core.Record) string {
	home := normalizedCompanyHomeCurrency(company)
	if billRec == nil {
		return home
	}
	code := strings.ToUpper(strings.TrimSpace(billRec.GetString("currency_code")))
	if code == "" {
		return home
	}
	return code
}

func effectiveAccountCurrency(company, acc *core.Record) string {
	home := normalizedCompanyHomeCurrency(company)
	if acc == nil {
		return home
	}
	code := strings.ToUpper(strings.TrimSpace(acc.GetString("currency_code")))
	if code == "" {
		return home
	}
	return code
}

// validateBillPaymentAccountInTx verifies paid_from_account belongs to the
// company, is active and not deleted, and is not an AR/AP control account.
func validateBillPaymentAccountInTx(company *core.Record, paidFrom *core.Record) error {
	if paidFrom == nil || company == nil || paidFrom.GetString("company") != company.Id || accountDeleted(paidFrom) {
		return fmt.Errorf("%w: paid_from_account is unavailable", ErrInvalidDocument)
	}
	if !paidFrom.GetBool("is_active") {
		return fmt.Errorf("%w: paid_from_account %s is inactive", ErrInvalidDocument, paidFrom.GetString("code"))
	}
	switch strings.TrimSpace(paidFrom.GetString("subtype")) {
	case "accounts_receivable", "accounts_payable":
		return fmt.Errorf("%w: paid_from_account %s cannot be an AR or AP control account", ErrInvalidDocument, paidFrom.GetString("code"))
	}
	return nil
}

// Resolve the payment currency from the explicit input, saved currency, or payee.
func resolveBillPaymentCurrencyOnSave(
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
			return "", "", "", false, fmt.Errorf("%w: home-currency bill payments cannot set fx_rate", ErrInvalidDocument)
		}
		return "", "", homeCurrency, false, nil
	}

	if !IsSelectableCurrency(candidate) || !IsSelectableCurrency(homeCurrency) {
		return "", "", "", false, fmt.Errorf("%w: currency %q is not supported for foreign-currency bill payments", ErrInvalidDocument, candidate)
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

// validateForeignBillForPayment verifies that a posted/partial foreign bill
// matches the payment currency and carries a valid locked fx_rate (plus
// defense-in-depth journal currency verification if a journal entry is linked).
func validateForeignBillForPayment(txApp core.App, company, billRec *core.Record, paymentCurrency string) (string, error) {
	billNo := strings.TrimSpace(billRec.GetString("bill_no"))
	billCurr := effectiveBillCurrency(company, billRec)
	if billCurr != paymentCurrency {
		return "", fmt.Errorf(
			"%w: %w: bill %s is denominated in %s, which does not match payment currency %s",
			ErrInvalidDocument,
			ErrUnsupportedForeignBillPayment,
			billNo,
			billCurr,
			paymentCurrency,
		)
	}
	rawBillRate := strings.TrimSpace(billRec.GetString("fx_rate"))
	billRate, ok := NormalizeFXRate(rawBillRate)
	if !ok {
		return "", fmt.Errorf(
			"%w: %w: foreign bill %s is missing a valid locked fx_rate",
			ErrInvalidDocument,
			ErrInvalidExchangeRate,
			billNo,
		)
	}
	if jeID := strings.TrimSpace(billRec.GetString("journal_entry")); jeID != "" && txApp != nil && company != nil {
		lines, err := loadJournalLines(txApp, company.Id, jeID)
		if err != nil {
			return "", err
		}
		for _, ln := range lines {
			if code := strings.ToUpper(strings.TrimSpace(ln.GetString("currency_code"))); code != "" && code != paymentCurrency {
				return "", fmt.Errorf(
					"%w: %w: bill %s journal is denominated in %s, which does not match payment currency %s",
					ErrInvalidDocument,
					ErrUnsupportedForeignBillPayment,
					billNo,
					code,
					paymentCurrency,
				)
			}
		}
	}
	return billRate, nil
}

// resolveExchangeGainLossAccountInTx mirrors Laravel
// BillPaymentPoster::exchangeGainLossAccountId(), validating tenant ownership,
// active status, and home-currency denomination on the company's configured
// realized Exchange Gain or Loss account.
func resolveExchangeGainLossAccountInTx(company *core.Record, book *accountBook) (*core.Record, error) {
	if company == nil || book == nil {
		return nil, fmt.Errorf("%w: %w: company has no Exchange Gain/Loss account; enable a foreign currency first", ErrInvalidDocument, ErrMissingControlAccount)
	}
	accID := strings.TrimSpace(company.GetString("exchange_gain_loss_account"))
	if accID == "" {
		return nil, fmt.Errorf("%w: %w: company %s has no Exchange Gain/Loss account; enable a foreign currency first", ErrInvalidDocument, ErrMissingControlAccount, company.Id)
	}
	acc := book.byID[accID]
	if acc == nil || acc.GetString("company") != company.Id || accountDeleted(acc) {
		return nil, fmt.Errorf("%w: %w: Exchange Gain/Loss account is unavailable", ErrInvalidDocument, ErrMissingControlAccount)
	}
	if !acc.GetBool("is_active") {
		return nil, fmt.Errorf("%w: %w: Exchange Gain/Loss account %s is inactive", ErrInvalidDocument, ErrMissingControlAccount, acc.GetString("code"))
	}
	homeCurrency := normalizedCompanyHomeCurrency(company)
	if accCurr := effectiveAccountCurrency(company, acc); accCurr != homeCurrency {
		return nil, fmt.Errorf("%w: %w: Exchange Gain/Loss account %s must be denominated in home currency %s (got %s)", ErrInvalidDocument, ErrMissingControlAccount, acc.GetString("code"), homeCurrency, accCurr)
	}
	return acc, nil
}

// lockBillPaymentRateInTx mirrors Laravel BillPaymentPoster::lockPaymentRate():
// reuses an explicit saved fx_rate on the draft payment if present, otherwise
// resolves the winning stored as-of rate on or before payDate via
// LookupExchangeRate (tenant override > shared provider, manual > opening > api,
// zero network calls).
func lockBillPaymentRateInTx(
	txApp core.App,
	companyID string,
	paymentRec *core.Record,
	foreignCurrency string,
	homeCurrency string,
	payDate DateOnly,
) (string, error) {
	if existing := strings.TrimSpace(paymentRec.GetString("fx_rate")); existing != "" {
		norm, ok := NormalizeFXRate(existing)
		if !ok {
			return "", fmt.Errorf("%w: %w: invalid bill payment fx_rate %q", ErrInvalidDocument, ErrInvalidExchangeRate, existing)
		}
		return norm, nil
	}
	rawRate, err := LookupExchangeRate(txApp, companyID, foreignCurrency, homeCurrency, payDate)
	if err != nil {
		return "", err
	}
	norm, ok := NormalizeFXRate(rawRate)
	if !ok {
		return "", fmt.Errorf("%w: %w: invalid stored exchange rate %q for %s->%s", ErrInvalidDocument, ErrInvalidExchangeRate, rawRate, foreignCurrency, homeCurrency)
	}
	return norm, nil
}

// buildBillPaymentPostingPlanInTx constructs the balanced GL posting plan for a
// home or foreign bill payment, matching Laravel BillPaymentPoster::buildPaymentLines:
//   - Home payment: preserves existing 2-line home posting (DR control, CR bank).
//   - Foreign vendor payment:
//   - Resolves the currency's dedicated AP control account via company_currencies.
//   - Locks payment rate (saved override or as-of stored rate, zero network calls).
//   - Clears AP at each applied bill's locked rate (carrying value), stamping
//     per-line foreign memo (currency_code, bill fx_rate, foreign_debit_cents).
//   - Credits paid_from_account for bankHome = roundHalfAwayFromZero(amount * ratePay),
//     stamping foreign memo ONLY when paid_from_account is denominated in the
//     payment's own foreign currency (plain home-cents leg when paid from home bank).
//   - Computes exact realized exchange gain/loss residual = bankHome - apNetDebitHome:
//     residual > 0 -> DR Exchange Gain or Loss ("Realized exchange loss")
//     residual < 0 -> CR Exchange Gain or Loss ("Realized exchange gain")
//     residual == 0 -> no gain/loss line.
//   - Verifies exact home debit/credit balance before any ledger mutation.
func buildBillPaymentPostingPlanInTx(
	txApp core.App,
	company *core.Record,
	book *accountBook,
	paymentRec *core.Record,
	contactRec *core.Record,
	paidFrom *core.Record,
	payType string,
	payDate DateOnly,
	amount Cents,
	resolvedApps []billPaymentResolvedApp,
) (billPaymentPostingPlan, error) {
	homeCurrency := normalizedCompanyHomeCurrency(company)
	rawPayCurr := strings.ToUpper(strings.TrimSpace(paymentRec.GetString("currency_code")))
	isForeign := rawPayCurr != "" && rawPayCurr != homeCurrency

	effectiveCurr := homeCurrency
	if isForeign {
		if !isoCurrencyCodePattern.MatchString(rawPayCurr) || !IsSelectableCurrency(rawPayCurr) || !IsSelectableCurrency(homeCurrency) {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: payment currency %q is not supported", ErrInvalidDocument, rawPayCurr)
		}
		effectiveCurr = rawPayCurr
	} else if strings.TrimSpace(paymentRec.GetString("fx_rate")) != "" {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: home-currency bill payment cannot set fx_rate", ErrInvalidDocument)
	}

	if err := validateBillPaymentAccountInTx(company, paidFrom); err != nil {
		return billPaymentPostingPlan{}, err
	}
	fundingHome, fundingMemo, err := paymentFundingValue(txApp, company, paymentRec, paidFrom, effectiveCurr, payDate)
	if err != nil {
		return billPaymentPostingPlan{}, err
	}

	controlAcc, err := resolveBillControlAccountInTx(txApp, company, book, payType, rawPayCurr)
	if err != nil {
		return billPaymentPostingPlan{}, err
	}

	payNo := strings.TrimSpace(paymentRec.GetString("payment_no"))
	if !isForeign {
		// Preserve exact existing home-currency & QuickBooks posting behavior.
		return billPaymentPostingPlan{
			isForeign:      false,
			currencyCode:   "",
			fxRate:         "",
			bankHome:       amount,
			apNetDebitHome: amount,
			controlAcc:     controlAcc,
			entryMemo:      "Bill Payment " + payNo,
			jLines: []subledgerJournalLine{
				{account: controlAcc, debit: int64(amount), memo: "Bill Payment " + payNo, contact: paymentRec.GetString("contact")},
				{account: paidFrom, credit: int64(amount), memo: composeBankLineMemo("Payment", paymentRec.GetString("memo"))},
			},
		}, nil
	}

	var appliedForeign Cents
	for _, app := range resolvedApps {
		var addErr error
		appliedForeign, addErr = appliedForeign.Add(app.amountCents)
		if addErr != nil {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: bill payment applications overflow", ErrAmountRange)
		}
	}
	if appliedForeign > amount {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: bill payment applications exceed the payment amount", ErrInvalidDocument)
	}

	ratePay, err := lockBillPaymentRateInTx(txApp, company.Id, paymentRec, rawPayCurr, homeCurrency, payDate)
	if err != nil {
		return billPaymentPostingPlan{}, err
	}
	bankHome, err := amount.MultiplyDecimal(ratePay, RoundHalfAwayFromZero)
	if err != nil {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: payment home conversion: %v", ErrAmountRange, err)
	}
	if bankHome <= 0 {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: converted payment home amount must be positive", ErrInvalidDocument)
	}

	contactName := ""
	if contactRec != nil {
		contactName = strings.TrimSpace(contactRec.GetString("display_name"))
	}
	apLineMemo := "Bill"
	if contactName != "" {
		apLineMemo = "Bill — " + contactName
	}
	entryMemo := "Payment " + payNo
	if contactName != "" {
		entryMemo = "Payment " + payNo + " — " + contactName
	}
	bankLineMemo := composeBankLineMemo("Payment", paymentRec.GetString("memo"))

	jLines := make([]subledgerJournalLine, 0, len(resolvedApps)+2)
	fxMemos := make([]billPaymentFXLineMemo, 0, len(resolvedApps)+2)

	var apNetDebitHome Cents
	for _, app := range resolvedApps {
		apHome, mulErr := app.amountCents.MultiplyDecimal(app.billFXRate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: bill carrying value conversion: %v", ErrAmountRange, mulErr)
		}
		if apHome <= 0 {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: applied bill carrying value rounds to zero home cents and cannot be posted", ErrInvalidDocument)
		}
		apNetDebitHome, err = apNetDebitHome.Add(apHome)
		if err != nil {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: AP debit sum overflow", ErrAmountRange)
		}
		jLines = append(jLines, subledgerJournalLine{
			account: controlAcc,
			debit:   int64(apHome),
			memo:    apLineMemo,
			contact: paymentRec.GetString("contact"),
		})
		fxMemos = append(fxMemos, billPaymentFXLineMemo{
			currencyCode: rawPayCurr,
			fxRate:       app.billFXRate,
			foreignDebit: int64(app.amountCents),
		})
	}

	if remainder := amount - appliedForeign; remainder > 0 {
		home, err := remainder.MultiplyDecimal(ratePay, RoundHalfAwayFromZero)
		if err != nil || home == 0 {
			return billPaymentPostingPlan{}, fmt.Errorf("%w: unapplied payment home amount is out of range or zero", ErrInvalidDocument)
		}
		apNetDebitHome, err = apNetDebitHome.Add(home)
		if err != nil {
			return billPaymentPostingPlan{}, err
		}
		jLines = append(jLines, subledgerJournalLine{
			account: controlAcc, debit: int64(home), memo: apLineMemo, contact: paymentRec.GetString("contact"),
		})
		fxMemos = append(fxMemos, billPaymentFXLineMemo{currencyCode: rawPayCurr, fxRate: ratePay, foreignDebit: int64(remainder)})
	}

	paidFromCurr := effectiveAccountCurrency(company, paidFrom)
	bankLineHasFX := paidFromCurr == rawPayCurr || fundingMemo.currencyCode != ""
	if fundingMemo.currencyCode != "" {
		bankHome = fundingHome
		fundingMemo.foreignCredit, fundingMemo.foreignDebit = fundingMemo.foreignDebit, 0
	}
	jLines = append(jLines, subledgerJournalLine{
		account: paidFrom,
		credit:  int64(bankHome),
		memo:    bankLineMemo,
	})
	if fundingMemo.currencyCode != "" {
		fxMemos = append(fxMemos, fundingMemo)
	} else if bankLineHasFX {
		fxMemos = append(fxMemos, billPaymentFXLineMemo{
			currencyCode:  rawPayCurr,
			fxRate:        ratePay,
			foreignCredit: int64(amount),
		})
	} else {
		fxMemos = append(fxMemos, billPaymentFXLineMemo{})
	}

	// Realized exchange gain/loss balances the entry in home cents:
	//   residual = bankHome - apNetDebitHome
	//   > 0 => paid more home cents than AP carrying value => realized loss (debit)
	//   < 0 => paid less home cents than AP carrying value => realized gain (credit)
	residualCents, subErr := bankHome.Sub(apNetDebitHome)
	if subErr != nil {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: realized exchange gain/loss overflow", ErrAmountRange)
	}
	residual := int64(residualCents)
	var gainLossAcc *core.Record
	if residual != 0 {
		gainLossAcc, err = resolveExchangeGainLossAccountInTx(company, book)
		if err != nil {
			return billPaymentPostingPlan{}, err
		}
		var dr, cr int64
		var fxMemo string
		if residual > 0 {
			dr = residual
			fxMemo = "Realized exchange loss"
		} else {
			cr = -residual
			fxMemo = "Realized exchange gain"
		}
		jLines = append(jLines, subledgerJournalLine{
			account: gainLossAcc,
			debit:   dr,
			credit:  cr,
			memo:    fxMemo,
		})
		// Realized FX gain/loss is purely a home-currency P&L line (no foreign memo).
		fxMemos = append(fxMemos, billPaymentFXLineMemo{})
	}

	// Final balance verification before returning plan.
	var sumDr, sumCr Cents
	for _, ln := range jLines {
		sumDr, err = sumDr.Add(Cents(ln.debit))
		if err != nil {
			return billPaymentPostingPlan{}, err
		}
		sumCr, err = sumCr.Add(Cents(ln.credit))
		if err != nil {
			return billPaymentPostingPlan{}, err
		}
	}
	if sumDr != sumCr || sumDr <= 0 {
		return billPaymentPostingPlan{}, fmt.Errorf("%w: foreign bill payment journal unbalanced (debit=%d credit=%d)", ErrUnbalanced, sumDr, sumCr)
	}

	return billPaymentPostingPlan{
		isForeign:         true,
		currencyCode:      rawPayCurr,
		fxRate:            ratePay,
		bankHome:          bankHome,
		apNetDebitHome:    apNetDebitHome,
		realizedFXCents:   residual,
		controlAcc:        controlAcc,
		gainLossAcc:       gainLossAcc,
		entryMemo:         entryMemo,
		jLines:            jLines,
		fxMemos:           fxMemos,
		bankLineHasFXMemo: bankLineHasFX,
	}, nil
}

// stampBillPaymentJournalFXInTx writes per-line foreign memos onto the created
// journal lines of a posted foreign bill payment. Lines with an empty
// currencyCode (home bank leg, realized FX gain/loss leg) remain pure home lines.
func stampBillPaymentJournalFXInTx(txApp core.App, createdLines []*core.Record, plan billPaymentPostingPlan) error {
	if !plan.isForeign {
		return nil
	}
	if len(createdLines) != len(plan.fxMemos) {
		return fmt.Errorf("%w: bill payment journal line count (%d) does not match foreign memo count (%d)", ErrInvalidDocument, len(createdLines), len(plan.fxMemos))
	}
	for i, line := range createdLines {
		memo := plan.fxMemos[i]
		if memo.currencyCode == "" {
			continue
		}
		line.Set("currency_code", memo.currencyCode)
		line.Set("fx_rate", memo.fxRate)
		line.Set("foreign_debit_cents", memo.foreignDebit)
		line.Set("foreign_credit_cents", memo.foreignCredit)
		if err := txApp.Save(line); err != nil {
			return fmt.Errorf("save bill payment foreign memo on journal line %d: %w", i, err)
		}
	}
	return nil
}

type canonicalBillPaymentSaveInput struct {
	ID                int64                         `json:"id"`
	ContactID         int64                         `json:"contact_id"`
	PaymentType       string                        `json:"payment_type"`
	PaymentNo         string                        `json:"payment_no"`
	PaymentDate       string                        `json:"payment_date"`
	PaidFromAccountID int64                         `json:"paid_from_account_id"`
	Reference         string                        `json:"reference"`
	AmountCents       Cents                         `json:"amount_cents"`
	CurrencyCode      string                        `json:"currency_code"`
	FXRate            string                        `json:"fx_rate"`
	Memo              string                        `json:"memo"`
	Applications      []BillPaymentApplicationInput `json:"applications"`
}

func canonicalBillPaymentSavePayload(input BillPaymentInput) canonicalBillPaymentSaveInput {
	apps := make([]BillPaymentApplicationInput, len(input.Applications))
	copy(apps, input.Applications)
	return canonicalBillPaymentSaveInput{
		ID:                input.ID,
		ContactID:         input.ContactID,
		PaymentType:       normalizedBillType(input.PaymentType),
		PaymentNo:         strings.TrimSpace(input.PaymentNo),
		PaymentDate:       strings.TrimSpace(input.PaymentDate),
		PaidFromAccountID: input.PaidFromAccountID,
		Reference:         strings.TrimSpace(input.Reference),
		AmountCents:       input.AmountCents,
		CurrencyCode:      strings.ToUpper(strings.TrimSpace(input.CurrencyCode)),
		FXRate:            strings.TrimSpace(input.FXRate),
		Memo:              strings.TrimSpace(input.Memo),
		Applications:      apps,
	}
}
