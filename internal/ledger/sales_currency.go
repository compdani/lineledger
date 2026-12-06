package ledger

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// assignSalesCurrency freezes the denomination and locked rate of an existing
// posting. For new documents the customer's currency is the default.
func assignSalesCurrency(company, document, contact *core.Record, currency, fxRate string) error {
	home := normalizedCompanyHomeCurrency(company)
	currency = strings.ToUpper(strings.TrimSpace(currency))
	fxRate = strings.TrimSpace(fxRate)
	sameContact := document.GetString("contact") == contact.Id
	posted := document.GetString("journal_entry") != ""
	if currency == "" {
		switch {
		case sameContact || posted:
			currency = effectiveBillCurrency(company, document)
		default:
			currency = effectiveBillCurrency(company, contact)
		}
	}
	if posted && currency != effectiveBillCurrency(company, document) {
		return fmt.Errorf("%w: the currency of a posted document cannot be changed", ErrInvalidDocument)
	}
	if fxRate == "" && currency == effectiveBillCurrency(company, document) {
		fxRate = document.GetString("fx_rate")
	}
	if fxRate != "" {
		rate, ok := NormalizeFXRate(fxRate)
		if !ok || currency == home {
			return fmt.Errorf("%w: %w: enter a positive rate for a foreign-currency document", ErrInvalidDocument, ErrInvalidExchangeRate)
		}
		if posted && rate != document.GetString("fx_rate") {
			return fmt.Errorf("%w: the locked exchange rate cannot be changed", ErrInvalidDocument)
		}
		fxRate = rate
	}
	if currency == home {
		currency = ""
	} else if !IsSelectableCurrency(currency) {
		return fmt.Errorf("%w: unsupported sales currency %q", ErrInvalidDocument, currency)
	}
	document.Set("currency_code", currency)
	document.Set("fx_rate", fxRate)
	return nil
}

func resolveReceivableControl(tx core.App, company *core.Record, book *accountBook, currency string) (*core.Record, error) {
	if isCompanyHomeCurrency(company, currency) {
		account := resolveHomeSystemAccountBySubtype(book, "accounts_receivable")
		if account == nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidDocument, msgMissingSystemAR)
		}
		return account, nil
	}
	mapping, err := tx.FindFirstRecordByFilter(CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:currency} && is_home = false",
		dbx.Params{"company": company.Id, "currency": currency})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if mapping != nil {
		account := book.byID[mapping.GetString("ar_account")]
		if account != nil && !accountDeleted(account) && account.GetBool("is_active") &&
			account.GetString("subtype") == "accounts_receivable" && effectiveAccountCurrency(company, account) == currency {
			return account, nil
		}
	}
	return nil, fmt.Errorf("%w: %w: enable %s and configure its Accounts Receivable control account", ErrInvalidDocument, ErrMissingControlAccount, currency)
}

func lockSalesRate(tx core.App, company, document *core.Record, currency string, date DateOnly) (string, error) {
	rate := document.GetString("fx_rate")
	if rate == "" {
		var err error
		rate, err = LookupExchangeRate(tx, company.Id, currency, normalizedCompanyHomeCurrency(company), date)
		if err != nil {
			return "", err
		}
	}
	rate, ok := NormalizeFXRate(rate)
	if !ok {
		return "", fmt.Errorf("%w: invalid locked rate for %s on %s", ErrInvalidExchangeRate, currency, date)
	}
	document.Set("fx_rate", rate)
	return rate, nil
}

// convertSalesPosting groups the signed counter-legs by account before
// rounding, then puts the residual on the largest leg as Laravel does.
func convertSalesPosting(tx core.App, company *core.Record, book *accountBook, document *core.Record, date DateOnly, lines []subledgerJournalLine, controlIndex int) ([]subledgerJournalLine, error) {
	currency := document.GetString("currency_code")
	control, err := resolveReceivableControl(tx, company, book, currency)
	if err != nil {
		return nil, err
	}
	lines[controlIndex].account = control
	return convertSaleJournalCurrency(tx, company, document, date, lines, controlIndex)
}

func convertSaleJournalCurrency(tx core.App, company, document *core.Record, date DateOnly, lines []subledgerJournalLine, controlIndex int) ([]subledgerJournalLine, error) {
	currency := document.GetString("currency_code")
	if isCompanyHomeCurrency(company, currency) {
		return lines, nil
	}
	rate, err := lockSalesRate(tx, company, document, currency, date)
	if err != nil {
		return nil, err
	}
	ar := lines[controlIndex]
	arForeign := Cents(ar.debit - ar.credit)
	arHome, err := arForeign.MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil || arHome == 0 {
		return nil, fmt.Errorf("%w: sales document home total is out of range or zero", ErrInvalidDocument)
	}
	ar.setFX(int64(arHome), int64(arForeign), currency, rate)
	document.Set("home_total_cents", absInt64(int64(arHome)))

	grouped := make([]subledgerJournalLine, 0, len(lines)-1)
	amounts := make([]Cents, 0, len(lines)-1)
	indexByAccount := make(map[string]int)
	for i, line := range lines {
		if i == controlIndex {
			continue
		}
		index, exists := indexByAccount[line.account.Id]
		if !exists || line.tax {
			index = len(grouped)
			if !line.tax {
				indexByAccount[line.account.Id] = index
			}
			grouped = append(grouped, line)
			amounts = append(amounts, 0)
		}
		amounts[index], err = amounts[index].Add(Cents(line.debit - line.credit))
		if err != nil {
			return nil, err
		}
	}
	homes := make([]int64, len(amounts))
	for i, amount := range amounts {
		home, err := amount.MultiplyDecimal(rate, RoundHalfAwayFromZero)
		if err != nil {
			return nil, err
		}
		homes[i] = int64(home)
	}
	applyBillRoundingPlug(homes, -int64(arHome))
	result := make([]subledgerJournalLine, 0, 1+len(grouped))
	if controlIndex == 0 {
		result = append(result, ar)
	}
	for i, line := range grouped {
		if homes[i] == 0 && amounts[i] == 0 {
			continue
		}
		if homes[i] == 0 || (homes[i] < 0) != (amounts[i] < 0) || absInt64(homes[i]) > MaxSafeCents {
			return nil, fmt.Errorf("%w: a converted sales line has an invalid home amount", ErrInvalidDocument)
		}
		line.setFX(homes[i], int64(amounts[i]), currency, rate)
		result = append(result, line)
	}
	if controlIndex != 0 {
		result = append(result, ar)
	}
	return result, nil
}

func (line *subledgerJournalLine) setFX(home, foreign int64, currency, rate string) {
	line.debit, line.credit = max(home, 0), max(-home, 0)
	line.fx = billPaymentFXLineMemo{
		currencyCode: currency, fxRate: rate,
		foreignDebit: max(foreign, 0), foreignCredit: max(-foreign, 0),
	}
}

func stampSalesJournalFX(tx core.App, records []*core.Record, lines []subledgerJournalLine) error {
	for i, line := range lines {
		if line.fx.currencyCode == "" && line.taxAgency == "" {
			continue
		}
		record := records[i]
		if line.fx.currencyCode != "" {
			record.Set("currency_code", line.fx.currencyCode)
			record.Set("fx_rate", line.fx.fxRate)
			record.Set("foreign_debit_cents", line.fx.foreignDebit)
			record.Set("foreign_credit_cents", line.fx.foreignCredit)
		}
		if line.taxAgency != "" {
			record.Set("tax_agency", line.taxAgency)
		}
		if err := tx.Save(record); err != nil {
			return err
		}
	}
	return nil
}

func salesReceiptPosting(tx core.App, company *core.Record, book *accountBook, receipt *core.Record, date DateOnly) ([]subledgerJournalLine, error) {
	currency := effectiveBillCurrency(company, receipt)
	home := normalizedCompanyHomeCurrency(company)
	deposit := book.byID[receipt.GetString("deposit_to_account")]
	if deposit == nil {
		return nil, fmt.Errorf("%w: deposit_to_account missing", ErrInvalidDocument)
	}
	depositCurrency := effectiveAccountCurrency(company, deposit)
	fundingHome, fundingMemo, err := paymentFundingValue(tx, company, receipt, deposit, currency, date)
	if err != nil {
		return nil, err
	}
	ar, err := resolveReceivableControl(tx, company, book, currency)
	if err != nil {
		return nil, err
	}
	applications, err := tx.FindRecordsByFilter(CollectionReceiptApplications,
		"company = {:company} && customer_receipt = {:id}", "public_id", 0, 0,
		dbx.Params{"company": company.Id, "id": receipt.Id})
	if err != nil {
		return nil, err
	}
	amount := Cents(receipt.GetInt64("amount_cents"))
	memo := "Receipt " + receipt.GetString("receipt_no")
	contact := receipt.GetString("contact")
	foreign := currency != home
	var rate string
	depositHome := amount
	if foreign {
		rate, err = lockSalesRate(tx, company, receipt, currency, date)
		if err != nil {
			return nil, err
		}
		depositHome, err = amount.MultiplyDecimal(rate, RoundHalfAwayFromZero)
		if err != nil || depositHome == 0 {
			return nil, fmt.Errorf("%w: receipt home amount is out of range or zero", ErrInvalidDocument)
		}
		receipt.Set("home_amount_cents", int64(depositHome))
	}
	if fundingMemo.currencyCode != "" {
		depositHome = fundingHome
		receipt.Set("home_amount_cents", int64(depositHome))
	}
	bankLabel := "Deposit"
	if amount < 0 {
		bankLabel = "Refund"
	}
	bankMemo := composeBankLineMemo(bankLabel, receipt.GetString("memo"))
	bankLine := subledgerJournalLine{account: deposit, memo: bankMemo}
	bankLine.debit, bankLine.credit = max(int64(depositHome), 0), max(-int64(depositHome), 0)
	if fundingMemo.currencyCode != "" {
		bankLine.fx = fundingMemo
	} else if foreign && depositCurrency == currency {
		bankLine.setFX(int64(depositHome), int64(amount), currency, rate)
	}
	lines := []subledgerJournalLine{bankLine}
	var arNet, applied Cents
	for _, application := range applications {
		invoice, err := tx.FindRecordById(CollectionInvoices, application.GetString("invoice"))
		if err != nil {
			return nil, err
		}
		if isRecordSoftDeleted(invoice) {
			return nil, fmt.Errorf("%w: applied invoice must belong to the receipt customer and currency", ErrInvalidDocument)
		}
		if invoice.GetString("company") != company.Id || invoice.GetString("contact") != contact ||
			effectiveBillCurrency(company, invoice) != currency {
			return nil, fmt.Errorf("%w: applied invoice must belong to the receipt customer and currency", ErrInvalidDocument)
		}
		if !foreign {
			continue
		}
		invoiceRate, ok := NormalizeFXRate(invoice.GetString("fx_rate"))
		if !ok {
			return nil, fmt.Errorf("%w: applied invoice has no valid locked exchange rate", ErrInvalidExchangeRate)
		}
		part := Cents(application.GetInt64("amount_cents"))
		partHome, err := part.MultiplyDecimal(invoiceRate, RoundHalfAwayFromZero)
		if err != nil || partHome == 0 {
			return nil, fmt.Errorf("%w: receipt application home amount is out of range or zero", ErrInvalidDocument)
		}
		applied, err = applied.Add(part)
		if err != nil {
			return nil, err
		}
		arNet, err = arNet.Add(partHome)
		if err != nil {
			return nil, err
		}
		leg := subledgerJournalLine{account: ar, memo: memo, contact: contact}
		leg.setFX(-int64(partHome), -int64(part), currency, invoiceRate)
		lines = append(lines, leg)
	}
	if !foreign {
		return receiptJournalLines(int64(amount), deposit, ar, contact, bankMemo, memo)
	}
	remainder := amount - applied
	if remainder != 0 {
		carryingRate, err := refundSourceRate(tx, company, receipt, currency)
		if err != nil {
			return nil, err
		}
		if carryingRate == "" {
			carryingRate = rate
		}
		remainderHome, err := remainder.MultiplyDecimal(carryingRate, RoundHalfAwayFromZero)
		if err != nil || remainderHome == 0 {
			return nil, fmt.Errorf("%w: unapplied receipt home amount is out of range or zero", ErrInvalidDocument)
		}
		arNet, err = arNet.Add(remainderHome)
		if err != nil {
			return nil, err
		}
		leg := subledgerJournalLine{account: ar, memo: memo, contact: contact}
		leg.setFX(-int64(remainderHome), -int64(remainder), currency, carryingRate)
		lines = append(lines, leg)
	}
	if difference := int64(arNet - depositHome); difference != 0 {
		fxAccount, err := resolveExchangeGainLossAccountInTx(company, book)
		if err != nil {
			return nil, err
		}
		lines = append(lines, realizedExchangeLine(fxAccount, difference))
	}
	return lines, nil
}

func realizedExchangeLine(account *core.Record, difference int64) subledgerJournalLine {
	memo := "Realized exchange gain"
	if difference > 0 {
		memo = "Realized exchange loss"
	}
	return subledgerJournalLine{account: account, debit: max(difference, 0), credit: max(-difference, 0), memo: memo}
}

func refundSourceRate(tx core.App, company, refund *core.Record, currency string) (string, error) {
	for _, ref := range []struct{ field, collection string }{
		{"credit_memo", CollectionCreditMemos}, {"refunded_receipt", CollectionCustomerReceipts},
	} {
		id := refund.GetString(ref.field)
		if id == "" {
			continue
		}
		source, err := tx.FindRecordById(ref.collection, id)
		if err != nil {
			return "", err
		}
		if isRecordSoftDeleted(source) {
			return "", fmt.Errorf("%w: refund source currency does not match", ErrInvalidDocument)
		}
		if source.GetString("company") != company.Id || effectiveBillCurrency(company, source) != currency {
			return "", fmt.Errorf("%w: refund source currency does not match", ErrInvalidDocument)
		}
		if isCompanyHomeCurrency(company, currency) {
			return "", nil
		}
		rate, valid := NormalizeFXRate(source.GetString("fx_rate"))
		if !valid {
			return "", fmt.Errorf("%w: refund source has no locked exchange rate", ErrInvalidExchangeRate)
		}
		return rate, nil
	}
	return "", nil
}
