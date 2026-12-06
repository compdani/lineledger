package ledger

import (
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Third-currency payments need the actual amount on the bank statement. The
// document amount still controls applying and settling the receivable/payable.
func validatePaymentFunding(tx core.App, company, bank *core.Record, documentCurrency string, amount Cents) (string, error) {
	bankCurrency := effectiveAccountCurrency(company, bank)
	third := !isCompanyHomeCurrency(company, documentCurrency) && !isCompanyHomeCurrency(company, bankCurrency) && bankCurrency != documentCurrency
	if third {
		if amount <= 0 || int64(amount) > MaxSafeCents {
			return "", fmt.Errorf("%w: %w: enter the funding amount in %s for this %s payment", ErrInvalidDocument, ErrUnsupportedForeignBillPayment, bankCurrency, documentCurrency)
		}
		if err := validateTransferCurrency(tx, company, bankCurrency); err != nil {
			return "", err
		}
		return bankCurrency, nil
	}
	if amount != 0 {
		return "", fmt.Errorf("%w: a funding amount applies only to a third-currency account", ErrInvalidDocument)
	}
	if isCompanyHomeCurrency(company, documentCurrency) && !isCompanyHomeCurrency(company, bankCurrency) {
		return "", fmt.Errorf("%w: %w: a home-currency payment needs a home-currency bank account", ErrInvalidDocument, ErrUnsupportedForeignBillPayment)
	}
	return "", nil
}

func persistPaymentFunding(tx core.App, company, payment, bank *core.Record, documentCurrency string, amount Cents) error {
	previous := payment.GetString("funding_currency_code")
	if previous != "" && amount == 0 && previous == effectiveAccountCurrency(company, bank) && previous != documentCurrency {
		amount = Cents(payment.GetInt64("funding_amount_cents"))
	}
	currency, err := validatePaymentFunding(tx, company, bank, documentCurrency, amount)
	if err != nil {
		return err
	}
	if currency != previous {
		payment.Set("funding_fx_rate", "")
	}
	payment.Set("funding_currency_code", currency)
	payment.Set("funding_amount_cents", int64(amount))
	return nil
}

func paymentFundingValue(tx core.App, company, payment, bank *core.Record, documentCurrency string, date DateOnly) (Cents, billPaymentFXLineMemo, error) {
	amount := Cents(payment.GetInt64("funding_amount_cents"))
	currency, err := validatePaymentFunding(tx, company, bank, documentCurrency, amount)
	if err != nil || currency == "" {
		return 0, billPaymentFXLineMemo{}, err
	}
	if currency != payment.GetString("funding_currency_code") {
		return 0, billPaymentFXLineMemo{}, fmt.Errorf("%w: the funding account currency changed", ErrInvalidDocument)
	}
	rate := payment.GetString("funding_fx_rate")
	if rate == "" {
		rate, err = LookupExchangeRate(tx, company.Id, currency, normalizedCompanyHomeCurrency(company), date)
		if err != nil {
			return 0, billPaymentFXLineMemo{}, err
		}
	}
	rate, valid := NormalizeFXRate(rate)
	if !valid {
		return 0, billPaymentFXLineMemo{}, ErrInvalidExchangeRate
	}
	converted, err := amount.MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil || converted <= 0 {
		return 0, billPaymentFXLineMemo{}, fmt.Errorf("%w: funding home amount is out of range or zero", ErrInvalidDocument)
	}
	payment.Set("funding_fx_rate", rate)
	return converted, billPaymentFXLineMemo{currencyCode: currency, fxRate: rate, foreignDebit: int64(amount)}, nil
}
