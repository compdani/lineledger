package ledger

import (
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func prepareBillTaxes(tx core.App, company string, inputs []DocumentLineInput, lines []validatedDocLine) (subtotal, tax, total Cents, err error) {
	for i, input := range inputs {
		line := &lines[i]
		if input.TaxCodeID != 0 && input.TaxCodeID == input.SecondaryTaxCodeID {
			return 0, 0, 0, fmt.Errorf("%w: line %d uses the same tax code twice", ErrInvalidDocument, i+1)
		}
		if input.TaxCodeID != 0 || input.SecondaryTaxCodeID != 0 {
			gross, err := input.UnitPriceCents.MultiplyDecimal(line.quantity, RoundTowardZero)
			if err != nil {
				return 0, 0, 0, err
			}
			if err := validateLineAdjustments(input); err != nil {
				return 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
			}
			adjusted, err := applyLineAdjustments(gross, input.LineDiscountCents, input.LineDiscountPct, input.LineMarkupCents, input.LineMarkupPct)
			if err != nil {
				return 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
			}
			line.lineSubtotal = adjusted.subtotal
		}
		if input.TaxCodeID != 0 {
			line.taxCodeRecordID, line.lineTax, err = resolveBillLineTax(tx, company, input.TaxCodeID, line.lineSubtotal)
			if err != nil {
				return 0, 0, 0, err
			}
			if input.TaxOverrideCents != nil {
				if _, err := NewCents(int64(*input.TaxOverrideCents)); err != nil {
					return 0, 0, 0, fmt.Errorf("%w: line %d: the tax override is out of range", ErrInvalidDocument, i+1)
				}
				override := *input.TaxOverrideCents
				line.taxOverride = &override
				line.lineTax = override
			}
		}
		if input.SecondaryTaxCodeID != 0 {
			line.secondaryTaxRecord, line.secondaryTax, err = resolveBillLineTax(tx, company, input.SecondaryTaxCodeID, line.lineSubtotal)
			if err != nil {
				return 0, 0, 0, err
			}
			if input.SecondaryTaxOverrideCents != nil {
				if _, err := NewCents(int64(*input.SecondaryTaxOverrideCents)); err != nil {
					return 0, 0, 0, fmt.Errorf("%w: line %d: the tax override is out of range", ErrInvalidDocument, i+1)
				}
				override := *input.SecondaryTaxOverrideCents
				line.secondaryTaxOverride = &override
				line.secondaryTax = override
			}
		}
		lineTax, err := line.lineTax.Add(line.secondaryTax)
		if err != nil {
			return 0, 0, 0, err
		}
		line.lineTotal, err = line.lineSubtotal.Add(lineTax)
		if err != nil {
			return 0, 0, 0, err
		}
		subtotal, err = subtotal.Add(line.lineSubtotal)
		if err != nil {
			return 0, 0, 0, err
		}
		tax, err = tax.Add(lineTax)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	total, err = subtotal.Add(tax)
	if err == nil && total <= 0 {
		err = fmt.Errorf("%w: bill total must be positive", ErrInvalidDocument)
	}
	return subtotal, tax, total, err
}

func resolveBillLineTax(tx core.App, company string, publicID int64, subtotal Cents) (string, Cents, error) {
	code, err := resolveTaxCodeRecord(tx, company, publicID)
	if err != nil {
		return "", 0, err
	}
	if !isPurchaseUsableTaxCode(code) {
		return "", 0, fmt.Errorf("%w: tax code %d is unavailable for purchases", ErrInvalidDocument, publicID)
	}
	amount, err := taxForCode(subtotal, code)
	return code.Id, amount, err
}

type billTaxLeg struct {
	account *core.Record
	agency  string
	amount  Cents
}

func billLineTaxLegs(tx core.App, book *accountBook, company *core.Record, line *core.Record) (Cents, []billTaxLeg, error) {
	var grossUp Cents
	var legs []billTaxLeg
	for _, field := range []struct{ code, cents string }{
		{"tax_code", "line_tax_cents"}, {"secondary_tax_code", "secondary_tax_cents"},
	} {
		amount := Cents(line.GetInt64(field.cents))
		if amount == 0 {
			continue
		}
		codeID := line.GetString(field.code)
		if codeID == "" {
			// Existing imports and staff drafts may carry uncoded tax cents.
			payable := resolveHomeSystemAccountBySubtype(book, "tax_payable")
			if payable == nil {
				return 0, nil, fmt.Errorf("%w: missing system tax_payable account", ErrInvalidDocument)
			}
			legs = append(legs, billTaxLeg{account: payable, amount: amount})
			continue
		}
		code, err := tx.FindRecordById(CollectionTaxCodes, codeID)
		if err != nil || code.GetString("company") != company.Id {
			return 0, nil, fmt.Errorf("%w: bill line tax code is unavailable", ErrInvalidDocument)
		}
		if !code.GetBool("is_recoverable") {
			grossUp, err = grossUp.Add(amount)
			if err != nil {
				return 0, nil, err
			}
			continue
		}
		agency, err := tx.FindRecordById(CollectionTaxAgencies, code.GetString("tax_agency"))
		if err != nil || agency.GetString("company") != company.Id {
			return 0, nil, fmt.Errorf("%w: bill line tax agency is unavailable", ErrInvalidDocument)
		}
		payable := book.byID[agency.GetString("liability_account")]
		if payable == nil || !payable.GetBool("is_active") || effectiveAccountCurrency(company, payable) != normalizedCompanyHomeCurrency(company) {
			return 0, nil, fmt.Errorf("%w: bill line tax agency needs an active home-currency payable account", ErrInvalidDocument)
		}
		legs = append(legs, billTaxLeg{account: payable, agency: agency.Id, amount: amount})
	}
	return grossUp, legs, nil
}

func ensureSavedBillTaxesOpen(tx core.App, company string, bill *core.Record) error {
	lines, err := loadDocLineRecords(tx, company, CollectionBillLines, "bill", bill.Id)
	if err != nil {
		return err
	}
	return ensureTaxCodeRecordsOpen(tx, company, documentTaxCodeIDs(lines), bill.GetString("bill_date"))
}
