package ledger

import (
	"fmt"
	"sort"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Cheque foreign posting follows ChequePoster and the v1 deposit FX path.
// Every direct leg — expense, AR/AP control, recoverable tax, and the bank
// credit — is denominated in the bank account's statement currency. Home cents
// are the stored rate for the cheque date (tenant override, then shared), and
// any rounding remainder is plugged onto the largest debit so the entry
// balances exactly. The foreign amounts are a journal memo, not a second ledger.
//
// The cheques collection has no fx_rate or home_amount_cents column, so the
// rate is not locked on the document. Post and repost each resolve it again.
// A leg whose home cents round to zero cannot be posted: the shared sub-ledger
// poster rejects a zero-amount line, and dropping the leg would leave the
// foreign memo short of the bank credit.
func buildChequeJournalLines(txApp core.App, company *core.Record, book *accountBook, bank *core.Record, chequeDate DateOnly, cheque *core.Record, lineRecs []*core.Record) ([]subledgerJournalLine, depositFXStamp, error) {
	if bank == nil || book == nil {
		return nil, depositFXStamp{}, fmt.Errorf("%w: bank_account missing", ErrInvalidDocument)
	}
	bankMemo := composeBankLineMemo("Cheque "+cheque.GetString("cheque_no"), cheque.GetString("memo"))
	legs, total, err := collectChequePostingLegs(txApp, book, lineRecs)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	if total <= 0 {
		return nil, depositFXStamp{}, &V1BankingFailure{Message: "Cheque has no lines or zero amount; cannot post."}
	}
	currency := effectiveAccountCurrency(company, bank)
	carryingRate, err := refundSourceRate(txApp, company, cheque, currency)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	if isCompanyHomeCurrency(company, currency) {
		debits := make([]int64, len(legs))
		for i, leg := range legs {
			debits[i] = leg.foreign
		}
		return emitChequeJournalLines(bank, bankMemo, legs, debits, total), depositFXStamp{}, nil
	}
	if carryingRate != "" {
		return buildForeignRefundChequeLines(txApp, company, book, bank, chequeDate, bankMemo, legs, total, currency, carryingRate)
	}
	return buildForeignChequeJournalLines(txApp, company, bank, currency, chequeDate, bankMemo, legs, total)
}

type chequePostingLeg struct {
	account  *core.Record
	foreign  int64
	memo     string
	contact  string
	class    string
	location string
}

func collectChequePostingLegs(txApp core.App, book *accountBook, lineRecs []*core.Record) ([]chequePostingLeg, int64, error) {
	legs := make([]chequePostingLeg, 0, len(lineRecs)+1)
	taxByAccount := map[string]int64{}
	var total int64
	for _, lr := range lineRecs {
		amt := int64(lr.GetFloat("amount_cents"))
		tax := int64(lr.GetFloat("tax_cents"))
		secondary := int64(lr.GetFloat("secondary_tax_cents"))
		if amt < 0 || tax < 0 || secondary < 0 {
			return nil, 0, fmt.Errorf("%w: cheque line amount must be positive", ErrInvalidDocument)
		}
		acc := book.byID[lr.GetString("account")]
		if acc == nil {
			return nil, 0, fmt.Errorf("%w: cheque line account missing", ErrInvalidDocument)
		}
		nonRecoverable, err := groupChequeTaxes(txApp, book, lr, tax, secondary, taxByAccount)
		if err != nil {
			return nil, 0, err
		}
		if expense := amt + nonRecoverable; expense > 0 {
			legs = append(legs, chequePostingLeg{
				account:  acc,
				foreign:  expense,
				memo:     lr.GetString("description"),
				contact:  lr.GetString("contact"),
				class:    lr.GetString("class"),
				location: lr.GetString("location"),
			})
		}
		total += amt + tax + secondary
	}
	accountIDs := make([]string, 0, len(taxByAccount))
	for id := range taxByAccount {
		accountIDs = append(accountIDs, id)
	}
	sort.Strings(accountIDs)
	for _, id := range accountIDs {
		if taxByAccount[id] == 0 {
			continue
		}
		legs = append(legs, chequePostingLeg{
			account: book.byID[id],
			foreign: taxByAccount[id],
			memo:    "Input tax credit",
		})
	}
	return legs, total, nil
}

func buildForeignChequeJournalLines(txApp core.App, company *core.Record, bank *core.Record, currency string, chequeDate DateOnly, bankMemo string, legs []chequePostingLeg, total int64) ([]subledgerJournalLine, depositFXStamp, error) {
	if company == nil {
		return nil, depositFXStamp{}, fmt.Errorf("%w: company missing", ErrInvalidDocument)
	}
	rate, err := depositFXRate(txApp, company.Id, currency, company.GetString("currency_code"), chequeDate)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	bankHome, err := bankingHomeCents(total, rate, "cheque")
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	if bankHome <= 0 {
		return nil, depositFXStamp{}, &V1BankingFailure{Message: "The converted cheque total is zero."}
	}
	homes := make([]int64, len(legs))
	for i, leg := range legs {
		home, err := bankingHomeCents(leg.foreign, rate, "cheque")
		if err != nil {
			return nil, depositFXStamp{}, err
		}
		homes[i] = home
	}
	applyDepositRoundingPlug(homes, bankHome)
	for _, home := range homes {
		if home <= 0 {
			return nil, depositFXStamp{}, &V1BankingFailure{Message: "A foreign cheque line rounds to zero home cents, so it can't be posted."}
		}
	}
	amounts := make([]depositFXSide, 0, len(legs)+1)
	for _, leg := range legs {
		amounts = append(amounts, depositFXSide{debit: leg.foreign})
	}
	amounts = append(amounts, depositFXSide{credit: total})
	return emitChequeJournalLines(bank, bankMemo, legs, homes, bankHome), depositFXStamp{currency: currency, rate: rate, amounts: amounts}, nil
}

func emitChequeJournalLines(bank *core.Record, bankMemo string, legs []chequePostingLeg, debits []int64, bankCredit int64) []subledgerJournalLine {
	lines := make([]subledgerJournalLine, 0, len(legs)+1)
	for i, leg := range legs {
		lines = append(lines, subledgerJournalLine{
			account:  leg.account,
			debit:    debits[i],
			memo:     leg.memo,
			contact:  leg.contact,
			class:    leg.class,
			location: leg.location,
		})
	}
	lines = append(lines, subledgerJournalLine{account: bank, credit: bankCredit, memo: bankMemo})
	return lines
}

func buildForeignRefundChequeLines(tx core.App, company *core.Record, book *accountBook, bank *core.Record, date DateOnly, bankMemo string, legs []chequePostingLeg, amount int64, currency, carryingRate string) ([]subledgerJournalLine, depositFXStamp, error) {
	ar, err := resolveReceivableControl(tx, company, book, currency)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	if len(legs) != 1 || legs[0].account.Id != ar.Id || legs[0].contact == "" || amount != legs[0].foreign {
		return nil, depositFXStamp{}, fmt.Errorf("%w: a foreign refund cheque needs one receivable line in the refund currency", ErrInvalidDocument)
	}
	bankRate, err := depositFXRate(tx, company.Id, currency, normalizedCompanyHomeCurrency(company), date)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	bankHome, err := bankingHomeCents(amount, bankRate, "refund cheque")
	if err != nil || bankHome <= 0 {
		return nil, depositFXStamp{}, fmt.Errorf("%w: invalid refund cheque value in home currency", ErrInvalidDocument)
	}
	arHome, err := bankingHomeCents(amount, carryingRate, "refund cheque receivable")
	if err != nil || arHome <= 0 {
		return nil, depositFXStamp{}, fmt.Errorf("%w: invalid refund cheque carrying value", ErrInvalidDocument)
	}
	lines := emitChequeJournalLines(bank, bankMemo, legs, []int64{arHome}, bankHome)
	lines[0].setFX(arHome, amount, currency, carryingRate)
	lines[1].setFX(-bankHome, -amount, currency, bankRate)
	if difference := bankHome - arHome; difference != 0 {
		account, err := resolveExchangeGainLossAccountInTx(company, book)
		if err != nil {
			return nil, depositFXStamp{}, err
		}
		lines = append(lines, realizedExchangeLine(account, difference))
	}
	return lines, depositFXStamp{}, nil
}
