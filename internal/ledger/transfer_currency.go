package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func foreignTransferCode(company *core.Record, currency string) string {
	if isCompanyHomeCurrency(company, currency) {
		return ""
	}
	return currency
}

func validateTransferCurrency(tx core.App, company *core.Record, currency string) error {
	if isCompanyHomeCurrency(company, currency) {
		return nil
	}
	_, err := tx.FindFirstRecordByFilter(CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:currency} && is_home = false",
		dbx.Params{"company": company.Id, "currency": currency})
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: enable %s before transferring money in that currency", ErrInvalidDocument, currency)
	}
	return err
}

func validateTransferAmounts(fromCurrency, toCurrency string, from, to Cents) error {
	if from <= 0 || to <= 0 || int64(from) > MaxSafeCents || int64(to) > MaxSafeCents {
		return fmt.Errorf("%w: transfer amounts must be positive and within range", ErrInvalidDocument)
	}
	if fromCurrency == toCurrency && from != to {
		return fmt.Errorf("%w: a same-currency transfer must move the same amount on both sides", ErrInvalidDocument)
	}
	return nil
}

func buildTransferPosting(ctx context.Context, tx core.App, company, transfer, fromAccount, toAccount *core.Record, date DateOnly, memo string) ([]subledgerJournalLine, error) {
	fromCurrency := effectiveAccountCurrency(company, fromAccount)
	toCurrency := effectiveAccountCurrency(company, toAccount)
	fromAmount := Cents(transfer.GetInt64("from_amount_cents"))
	toAmount := Cents(transfer.GetInt64("to_amount_cents"))
	if err := validateTransferAmounts(fromCurrency, toCurrency, fromAmount, toAmount); err != nil {
		return nil, err
	}

	lines := make([]subledgerJournalLine, 0, 3)
	for _, leg := range []struct {
		key, currency string
		account       *core.Record
		amount        Cents
	}{
		{"to", toCurrency, toAccount, toAmount},
		{"from", fromCurrency, fromAccount, -fromAmount},
	} {
		if leg.account.GetString("company") != company.Id || accountDeleted(leg.account) || !leg.account.GetBool("is_active") || !isTransferAccount(leg.account) {
			return nil, fmt.Errorf("%w: transfer account is unavailable", ErrInvalidDocument)
		}
		if err := validateTransferCurrency(tx, company, leg.currency); err != nil {
			return nil, err
		}
		accountLine := subledgerJournalLine{account: leg.account, memo: memo, debit: max(int64(leg.amount), 0), credit: max(-int64(leg.amount), 0)}
		currency := foreignTransferCode(company, leg.currency)
		transfer.Set(leg.key+"_currency_code", currency)
		if currency != "" {
			rate := transfer.GetString(leg.key + "_fx_rate")
			if rate == "" {
				var err error
				rate, err = LookupExchangeRate(tx, company.Id, currency, normalizedCompanyHomeCurrency(company), date)
				if err != nil {
					return nil, err
				}
			}
			rate, valid := NormalizeFXRate(rate)
			if !valid {
				return nil, fmt.Errorf("%w: invalid %s transfer exchange rate", ErrInvalidExchangeRate, leg.key)
			}
			home, err := leg.amount.MultiplyDecimal(rate, RoundHalfAwayFromZero)
			if err != nil || home == 0 {
				return nil, fmt.Errorf("%w: %s transfer home amount is out of range or zero", ErrInvalidDocument, leg.key)
			}
			accountLine.setFX(int64(home), int64(leg.amount), currency, rate)
			transfer.Set(leg.key+"_fx_rate", rate)
		}
		lines = append(lines, accountLine)
	}
	fromHome, toHome := lines[1].credit, lines[0].debit
	transfer.Set("home_amount_cents", fromHome)
	if spread := toHome - fromHome; spread != 0 {
		book, err := loadAccountBook(ctx, tx, company.Id)
		if err != nil {
			return nil, err
		}
		account, err := resolveExchangeGainLossAccountInTx(company, book)
		if err != nil {
			return nil, err
		}
		lines = append(lines, realizedExchangeLine(account, -spread))
	}
	return lines, nil
}
