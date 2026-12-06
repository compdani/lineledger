package ledger

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

func resolveManualJournalContacts(tx core.App, company string, inputs []LineInput, lines []validatedLine, accounts map[int64]*core.Record) error {
	for i, input := range inputs {
		account := accounts[input.AccountID]
		var contactID string
		if input.ContactID != 0 {
			contact, err := findCompanyContactByPublicID(tx, company, input.ContactID)
			if err != nil {
				return fmt.Errorf("%w: line %d has an invalid contact", ErrInvalidCommand, i+1)
			}
			contactID = contact.Id
		}
		if err := validateManualJournalContact(tx, company, account, contactID); err != nil {
			return err
		}
		lines[i].contactRecordID = contactID
		if err := resolveManualJournalDimensions(tx, company, i, input, &lines[i]); err != nil {
			return err
		}
	}
	return nil
}

// resolveManualJournalDimensions resolves the optional reporting dimensions on
// one manual journal line. Laravel's journal form and SaveJournalEntry accept
// class_id, location_id and fund_id on every line.
func resolveManualJournalDimensions(tx core.App, company string, index int, input LineInput, line *validatedLine) error {
	for _, dimension := range []struct {
		name       string
		input      int64
		collection string
		recID      *string
	}{
		{"class_id", input.ClassID, CollectionClassifications, &line.classRecordID},
		{"location_id", input.LocationID, CollectionLocations, &line.locationRecordID},
		{"fund_id", input.FundID, CollectionFunds, &line.fundRecordID},
		{"tax_code_id", input.TaxCodeID, CollectionTaxCodes, &line.taxCodeRecordID},
	} {
		if dimension.input == 0 {
			continue
		}
		if dimension.input < 0 || dimension.input > MaxSafeCents {
			return fmt.Errorf("%w: line %d has an invalid %s", ErrInvalidCommand, index+1, dimension.name)
		}
		rec, err := findCompanyRecordByPublicID(tx, dimension.collection, company, dimension.input)
		if err != nil {
			return fmt.Errorf("%w: line %d has an invalid %s", ErrInvalidCommand, index+1, dimension.name)
		}
		*dimension.recID = rec.Id
	}
	return nil
}

func validateManualJournalContact(tx core.App, company string, account *core.Record, contactID string) error {
	var role string
	switch account.GetString("subtype") {
	case "accounts_receivable":
		role = "is_customer"
	case "accounts_payable":
		role = "is_vendor"
	}
	if contactID == "" {
		if role == "" {
			return nil
		}
		return fmt.Errorf("%w: a control account line requires a contact", ErrInvalidCommand)
	}
	contact, err := tx.FindRecordById(CollectionContacts, contactID)
	if err != nil || contact.GetString("company") != company || isRecordSoftDeleted(contact) ||
		(role != "" && !contact.GetBool(role)) {
		return fmt.Errorf("%w: the journal line contact cannot be used on this account", ErrInvalidCommand)
	}
	return nil
}

// resolveManualJournalCurrencies applies Laravel's ForeignJournalLines, the
// same rules as the REST API: a home account takes a foreign memo only when it
// is complete, and a line on a foreign account is in that account's currency
// and agrees with its home amount at the rate. A rate on file fills a missing one.
func resolveManualJournalCurrencies(tx core.App, company *core.Record, date DateOnly, inputs []LineInput, lines []validatedLine, accounts map[int64]*core.Record) error {
	home := normalizedCompanyHomeCurrency(company)
	rateFor := func(currency string) (string, bool, error) {
		rate, err := LookupExchangeRate(tx, company.Id, currency, home, date)
		if errors.Is(err, ErrMissingExchangeRate) {
			return "", false, nil
		}
		return rate, err == nil, err
	}
	for i, input := range inputs {
		account := accounts[input.AccountID]
		if account == nil {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(account.GetString("currency_code")))
		if currency == home {
			currency = ""
		}
		resolved, field, message, err := resolveV1FXLine(V1JournalLineInput{
			AccountID: input.AccountID, DebitCents: input.DebitCents, CreditCents: input.CreditCents, Memo: input.Memo,
			CurrencyCode: input.CurrencyCode, FXRate: input.FXRate,
			ForeignDebitCents: input.ForeignDebitCents, ForeignCreditCents: input.ForeignCreditCents,
		}, currency, home, i, rateFor)
		if err != nil {
			return err
		}
		if field != "" {
			return fmt.Errorf("%w: line %d %s: %s", ErrInvalidCommand, i+1, field, message)
		}
		lines[i].currencyCode, lines[i].fxRate = resolved.currencyCode, resolved.fxRate
		lines[i].foreignDebitCents, lines[i].foreignCreditCents = resolved.foreignDebitCents, resolved.foreignCreditCents
	}
	return nil
}

// resolveCommandJournalNewContacts mints contacts typed into the staff journal
// form's per-line picker before the entry is validated, inside the entry's
// transaction. A zero-amount line or a non-control account is left alone so the
// normal validator reports it and the transaction leaves no contact behind.
func resolveCommandJournalNewContacts(txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal, cmd Command) (Command, error) {
	cmd.Lines = slices.Clone(cmd.Lines)
	for i := range cmd.Lines {
		line := &cmd.Lines[i]
		role, err := newDocumentLineContactRole(txApp, tenant, line.AccountID, line.ContactID, line.NewContactName)
		if err != nil {
			return cmd, err
		}
		if role == nil || (line.DebitCents == 0 && line.CreditCents == 0 && line.ForeignDebitCents == 0 && line.ForeignCreditCents == 0) {
			continue
		}
		contact, err := createDocumentContactInTx(txApp, tenant, actor, line.NewContactName, line.ContactID, *role)
		if err != nil {
			return cmd, err
		}
		line.ContactID = contact.GetInt64("public_id")
		line.NewContactName = ""
	}
	return cmd, nil
}
