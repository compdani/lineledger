package ledger

import (
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// depositFXStamp is the foreign memo written onto a deposit's journal lines
// after the shared sub-ledger poster has stored the home-cent amounts.
// Currency is empty for a home-currency deposit, and nothing is written.
//
// Gaps versus DepositPoster, left in place because this slice cannot change
// migrations or the shared deposit router:
//   - deposits have no fx_rate, currency_code, or home_amount_cents columns, so
//     the rate is not locked on the document. Post and repost each resolve the
//     PocketBase rate for the deposit date (tenant override, then shared).
//   - the v1 payload has no per-deposit rate override.
//   - a leg whose home cents round to zero cannot be posted. The shared
//     sub-ledger poster rejects a zero-amount line, and dropping the leg would
//     leave the foreign memo short of the bank line.
type depositFXStamp struct {
	currency string
	rate     string
	amounts  []depositFXSide
}

type depositFXSide struct {
	debit  int64
	credit int64
}

type depositFXLeg struct {
	account *core.Record
	foreign int64
	home    int64
	memo    string
	contact string
}

// buildDepositJournalLines converts a foreign-bank deposit at the stored rate
// for depositDate and leaves a home-currency deposit on the legacy 1:1 path.
func buildDepositJournalLines(txApp core.App, company *core.Record, book *accountBook, bank *core.Record, depositDate DateOnly, detail string, total int64, lineRecs []*core.Record) ([]subledgerJournalLine, depositFXStamp, error) {
	bankMemo := composeBankLineMemo("Deposit", detail)
	currency, foreign := depositBankCurrency(company, bank)
	if !foreign {
		lines, err := buildHomeDepositJournalLines(book, bank, bankMemo, total, lineRecs)
		return lines, depositFXStamp{}, err
	}
	lines, stamp, err := buildForeignDepositJournalLines(txApp, company, book, bank, currency, depositDate, bankMemo, total, lineRecs)
	return lines, stamp, err
}

func depositBankCurrency(company, bank *core.Record) (string, bool) {
	if company == nil || bank == nil {
		return "", false
	}
	code := strings.ToUpper(strings.TrimSpace(bank.GetString("currency_code")))
	home := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if code == "" || code == home {
		return "", false
	}
	return code, true
}

func buildForeignDepositJournalLines(txApp core.App, company *core.Record, book *accountBook, bank *core.Record, currency string, depositDate DateOnly, bankMemo string, total int64, lineRecs []*core.Record) ([]subledgerJournalLine, depositFXStamp, error) {
	if bank == nil {
		return nil, depositFXStamp{}, fmt.Errorf("%w: bank_account missing", ErrInvalidDocument)
	}
	if total == 0 {
		return nil, depositFXStamp{}, &V1BankingFailure{Message: "A deposit needs at least one line and a total other than zero."}
	}
	homeCurrency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	rate, err := depositFXRate(txApp, company.Id, currency, homeCurrency, depositDate)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	for _, lr := range lineRecs {
		if strings.TrimSpace(lr.GetString("customer_receipt")) != "" || lr.GetString("sales_receipt") != "" {
			return nil, depositFXStamp{}, &V1BankingFailure{Message: "A foreign-currency deposit cannot batch Undeposited Funds receipts; deposit foreign receipts directly to the bank."}
		}
	}
	bankHome, err := depositHomeCents(total, rate)
	if err != nil {
		return nil, depositFXStamp{}, err
	}
	if bankHome == 0 {
		return nil, depositFXStamp{}, &V1BankingFailure{Message: "The converted deposit total is zero."}
	}

	legs := make([]depositFXLeg, 0, len(lineRecs))
	for _, lr := range lineRecs {
		foreign := int64(lr.GetFloat("amount_cents"))
		if foreign == 0 {
			continue
		}
		if book == nil {
			return nil, depositFXStamp{}, fmt.Errorf("%w: deposit line account missing", ErrInvalidDocument)
		}
		acc := book.byID[lr.GetString("account")]
		if acc == nil {
			return nil, depositFXStamp{}, fmt.Errorf("%w: deposit line account missing", ErrInvalidDocument)
		}
		home, err := depositHomeCents(foreign, rate)
		if err != nil {
			return nil, depositFXStamp{}, err
		}
		legs = append(legs, depositFXLeg{
			account: acc,
			foreign: foreign,
			home:    home,
			memo:    lr.GetString("description"),
			contact: lr.GetString("contact"),
		})
	}
	if len(legs) == 0 {
		return nil, depositFXStamp{}, &V1BankingFailure{Message: "A deposit needs at least one line and a total other than zero."}
	}
	homes := make([]int64, len(legs))
	for i := range legs {
		homes[i] = legs[i].home
	}
	applyDepositRoundingPlug(homes, bankHome)
	for i := range legs {
		legs[i].home = homes[i]
		if legs[i].home == 0 {
			return nil, depositFXStamp{}, &V1BankingFailure{Message: "A foreign deposit line rounds to zero home cents, so it can't be posted."}
		}
	}

	bankDebit, bankCredit := depositBankSides(bankHome)
	foreignBankDebit, foreignBankCredit := depositBankSides(total)
	lines := make([]subledgerJournalLine, 0, len(legs)+1)
	amounts := make([]depositFXSide, 0, len(legs)+1)
	lines = append(lines, subledgerJournalLine{
		account: bank,
		debit:   bankDebit,
		credit:  bankCredit,
		memo:    bankMemo,
	})
	amounts = append(amounts, depositFXSide{debit: foreignBankDebit, credit: foreignBankCredit})
	for _, leg := range legs {
		// A negative line debits its account so only the net hits the bank.
		debit, credit := int64(0), leg.home
		foreignDebit, foreignCredit := int64(0), leg.foreign
		if leg.home < 0 {
			debit, credit = -leg.home, 0
		}
		if leg.foreign < 0 {
			foreignDebit, foreignCredit = -leg.foreign, 0
		}
		lines = append(lines, subledgerJournalLine{
			account: leg.account,
			debit:   debit,
			credit:  credit,
			memo:    leg.memo,
			contact: leg.contact,
		})
		amounts = append(amounts, depositFXSide{debit: foreignDebit, credit: foreignCredit})
	}
	return lines, depositFXStamp{currency: currency, rate: rate, amounts: amounts}, nil
}

func depositFXRate(txApp core.App, companyID, currency, homeCurrency string, asOf DateOnly) (string, error) {
	rate, err := LookupExchangeRate(txApp, companyID, currency, homeCurrency, asOf)
	if err != nil {
		if errors.Is(err, ErrMissingExchangeRate) {
			return "", &V1BankingFailure{Message: fmt.Sprintf("No %s exchange rate is on file for this date.", currency)}
		}
		return "", err
	}
	normalized, ok := NormalizeFXRate(rate)
	if !ok {
		return "", &V1BankingFailure{Message: fmt.Sprintf("No %s exchange rate is on file for this date.", currency)}
	}
	return normalized, nil
}

func depositHomeCents(foreign int64, rate string) (int64, error) {
	return bankingHomeCents(foreign, rate, "deposit")
}

// bankingHomeCents converts statement cents to home cents at a stored rate.
// label distinguishes the document in a conversion error.
func bankingHomeCents(foreign int64, rate, label string) (int64, error) {
	home, err := Cents(foreign).MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil {
		return 0, fmt.Errorf("%w: %s conversion: %v", ErrAmountRange, label, err)
	}
	return int64(home), nil
}

// applyDepositRoundingPlug nudges the largest leg so converted lines sum to
// the converted deposit total. Ties keep the earliest leg, matching
// PlugsForeignRounding.
func applyDepositRoundingPlug(homes []int64, target int64) {
	if len(homes) == 0 {
		return
	}
	var sum int64
	for _, home := range homes {
		sum += home
	}
	plug := target - sum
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

func depositBankSides(amount int64) (debit, credit int64) {
	if amount >= 0 {
		return amount, 0
	}
	return 0, -amount
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func stampDepositJournalFX(txApp core.App, companyID, journalID string, stamp depositFXStamp) error {
	return stampBankingJournalFX(txApp, companyID, journalID, stamp, "deposit")
}

func stampSwappedDepositFX(txApp core.App, companyID string, original []*core.Record, reversalID string) error {
	return stampSwappedBankingFX(txApp, companyID, original, reversalID, "deposit")
}

// stampBankingJournalFX writes the statement-currency memo onto a posted
// journal. An empty currency leaves a home-currency entry untouched.
func stampBankingJournalFX(txApp core.App, companyID, journalID string, stamp depositFXStamp, label string) error {
	if stamp.currency == "" {
		return nil
	}
	lines, err := loadJournalLines(txApp, companyID, journalID)
	if err != nil {
		return err
	}
	if len(lines) != len(stamp.amounts) {
		return fmt.Errorf("%w: %s journal line count does not match the foreign memo", ErrInvalidDocument, label)
	}
	for i, line := range lines {
		line.Set("currency_code", stamp.currency)
		line.Set("fx_rate", stamp.rate)
		line.Set("foreign_debit_cents", stamp.amounts[i].debit)
		line.Set("foreign_credit_cents", stamp.amounts[i].credit)
		if err := txApp.Save(line); err != nil {
			return fmt.Errorf("save %s foreign memo on journal line %d: %w", label, i, err)
		}
	}
	return nil
}

// stampSwappedBankingFX copies a voided entry's foreign memo onto its reversal
// with the debit and credit swapped, matching createReversingLines.
func stampSwappedBankingFX(txApp core.App, companyID string, original []*core.Record, reversalID, label string) error {
	hasForeign := false
	for _, line := range original {
		if strings.TrimSpace(line.GetString("currency_code")) != "" {
			hasForeign = true
			break
		}
	}
	if !hasForeign {
		return nil
	}
	reversal, err := loadJournalLines(txApp, companyID, reversalID)
	if err != nil {
		return err
	}
	if len(reversal) != len(original) {
		return fmt.Errorf("%w: reversal line count does not match the %s", ErrInvalidDocument, label)
	}
	for i, orig := range original {
		code := strings.TrimSpace(orig.GetString("currency_code"))
		if code == "" {
			continue
		}
		line := reversal[i]
		line.Set("currency_code", code)
		line.Set("fx_rate", orig.GetString("fx_rate"))
		line.Set("foreign_debit_cents", int64(orig.GetFloat("foreign_credit_cents")))
		line.Set("foreign_credit_cents", int64(orig.GetFloat("foreign_debit_cents")))
		if err := txApp.Save(line); err != nil {
			return fmt.Errorf("save reversed %s foreign memo on journal line %d: %w", label, i, err)
		}
	}
	return nil
}
