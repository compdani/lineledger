package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func prepareProposal(app core.App, tenant *access.AuthorizedTenant, kind string, args arguments) (proposalPayload, error) {
	p := proposalPayload{Kind: kind, Memo: args.text("memo"), Post: true}
	if raw := args["post"]; len(raw) != 0 && json.Unmarshal(raw, &p.Post) != nil {
		return p, errInvalidArguments
	}
	dateKey := map[string]string{"invoice": "invoice_date", "bill": "bill_date", "expense": "date", "journal_entry": "entry_date"}[kind]
	p.Date = args.text(dateKey)
	if _, err := ledger.ParseDateOnly(p.Date); err != nil {
		return p, &actionError{fmt.Sprintf("A valid %q (YYYY-MM-DD) is required.", dateKey)}
	}
	if strings.ContainsRune(p.Memo, 0) || utf8.RuneCountInString(p.Memo) > 4000 {
		return p, errInvalidArguments
	}
	if kind == "expense" {
		expense, err := resolveRef(app, tenant, "accounts", rawOr(args, "expense_account", "expense_account_id"))
		if err != nil {
			return p, err
		}
		payment, err := resolveRef(app, tenant, "accounts", rawOr(args, "paid_from", "paid_from_account_id"))
		if err != nil {
			return p, err
		}
		cents, err := inputCents(args, "amount", false)
		if err != nil || cents <= 0 || expense.Id == payment.Id {
			return p, &actionError{"A positive expense amount and two distinct accounts are required."}
		}
		p.Journal = []ledger.V1JournalLineInput{
			{AccountID: publicID(expense), DebitCents: cents, Memo: p.Memo},
			{AccountID: publicID(payment), CreditCents: cents, Memo: p.Memo},
		}
		return p, nil
	}

	var inputs []arguments
	if json.Unmarshal(args["lines"], &inputs) != nil || len(inputs) == 0 || len(inputs) > 200 ||
		(kind == "journal_entry" && len(inputs) < 2) {
		return p, &actionError{"Provide valid lines for this proposal."}
	}
	if kind == "invoice" || kind == "bill" {
		contactRole := "customer"
		if kind == "bill" {
			contactRole = "vendor"
		}
		contact, err := resolveRef(app, tenant, "contacts", rawOr(args, "contact_id", contactRole))
		if err != nil || !contact.GetBool("is_"+contactRole) {
			return p, &actionError{"No matching " + contactRole + " was found in this company."}
		}
		p.ContactID = publicID(contact)
		p.DueDate, p.VendorReference, p.CustomerMessage = args.text("due_date"), args.text("vendor_reference"), args.text("customer_message")
		if p.DueDate != "" {
			if _, err := ledger.ParseDateOnly(p.DueDate); err != nil || p.DueDate < p.Date {
				return p, &actionError{"The due date must be on or after the document date."}
			}
		}
		if utf8.RuneCountInString(p.VendorReference) > 120 || utf8.RuneCountInString(p.CustomerMessage) > 4000 ||
			strings.ContainsRune(p.CustomerMessage, 0) || strings.ContainsRune(p.VendorReference, 0) {
			return p, errInvalidArguments
		}
	}
	for i, line := range inputs {
		account, err := resolveRef(app, tenant, "accounts", rawOr(line, "account", "account_id"))
		if err != nil {
			return p, &actionError{fmt.Sprintf("Line %d: no matching account was found.", i+1)}
		}
		if kind == "journal_entry" {
			debit, debitErr := inputCents(line, "debit", true)
			credit, creditErr := inputCents(line, "credit", true)
			if debitErr != nil || creditErr != nil || debit < 0 || credit < 0 || (debit > 0) == (credit > 0) {
				return p, &actionError{fmt.Sprintf("Line %d: provide one positive debit or credit amount.", i+1)}
			}
			p.Journal = append(p.Journal, ledger.V1JournalLineInput{
				AccountID: publicID(account), DebitCents: debit, CreditCents: credit, Memo: line.text("memo"),
			})
			continue
		}
		price, err := inputCents(line, "unit_price", false)
		quantity := display(scalar(line["quantity"]), "1")
		taxID, taxErr := parseOptionalID(line["tax_code_id"])
		if err != nil || (kind == "bill" && price < 0) || strings.HasPrefix(quantity, "-") || taxErr != nil {
			return p, &actionError{fmt.Sprintf("Line %d: invalid quantity, unit price, or tax code.", i+1)}
		}
		p.Document = append(p.Document, ledger.DocumentLineInput{
			AccountID: publicID(account), Description: line.text("description"),
			Quantity: quantity, UnitPriceCents: price, TaxCodeID: taxID,
		})
	}
	return p, nil
}

func parseOptionalID(raw json.RawMessage) (int64, error) {
	if value := scalar(raw); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id < 0 || id > ledger.MaxSafeCents {
			return 0, errInvalidArguments
		}
		return id, nil
	}
	return 0, nil
}

func scalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var value string
		_ = json.Unmarshal(raw, &value)
		return strings.TrimSpace(value)
	}
	return string(raw)
}

func rawOr(input arguments, primary, fallback string) json.RawMessage {
	if scalar(input[primary]) != "" {
		return input[primary]
	}
	return input[fallback]
}

func inputCents(args arguments, name string, optional bool) (ledger.Cents, error) {
	if cents := scalar(args[name+"_cents"]); cents != "" {
		return ledger.ParseCents(json.Number(cents))
	}
	if value := scalar(args[name]); value != "" {
		return ledger.Cents(100).MultiplyDecimal(value, ledger.RoundHalfAwayFromZero)
	}
	if optional {
		return 0, nil
	}
	return 0, errInvalidArguments
}

func publicID(rec *core.Record) int64 {
	return int64(rec.GetInt("public_id"))
}

func resolveRef(app core.App, tenant *access.AuthorizedTenant, collection string, raw json.RawMessage) (*core.Record, error) {
	value := scalar(raw)
	if value == "" {
		return nil, errInvalidArguments
	}
	if id, err := strconv.ParseInt(value, 10, 64); err == nil && id > 0 {
		if rec, err := resolveByID(app, tenant, collection, id); err == nil {
			return rec, nil
		}
		// A numeric JSON value is an ID. Numeric strings may be account codes.
		if len(raw) == 0 || raw[0] != '"' {
			return nil, errInvalidArguments
		}
	}
	filter, order := "display_name ~ {:value}", "display_name,public_id"
	if collection == "accounts" {
		filter, order = "code = {:value} || name ~ {:value}", "code,public_id"
	}
	rows, err := records(app, tenant, collection, filter, order, 1, dbx.Params{"value": value})
	if err != nil || len(rows) == 0 {
		return nil, errInvalidArguments
	}
	return rows[0], nil
}

func resolveByID(app core.App, tenant *access.AuthorizedTenant, collection string, id int64) (*core.Record, error) {
	rows, err := records(app, tenant, collection, "public_id = {:id}", "", 1, dbx.Params{"id": id})
	if err != nil || len(rows) != 1 {
		return nil, errInvalidArguments
	}
	return rows[0], nil
}

func (p proposalPayload) references() (accounts, taxes []int64) {
	for _, line := range p.Document {
		accounts = append(accounts, line.AccountID)
		taxes = append(taxes, line.TaxCodeID)
	}
	for _, line := range p.Journal {
		accounts = append(accounts, line.AccountID)
	}
	return accounts, taxes
}

func (p proposalPayload) journalInput() ledger.V1JournalSaveInput {
	return ledger.V1JournalSaveInput{EntryDate: p.Date, Memo: p.Memo, Lines: p.Journal, Post: p.Post}
}

func previewProposal(app core.App, tenant *access.AuthorizedTenant, spec action, p proposalPayload) (string, error) {
	c := tenant.Company
	mode := "Post to the ledger on confirmation."
	if !p.Post {
		mode = "Save as draft on confirmation."
	}
	out := []string{strings.Replace(spec.title, "Propose ", "Proposed ", 1), "Date: " + p.Date, mode}
	if p.DueDate != "" {
		out = append(out, "Due date: "+p.DueDate)
	}
	if p.Memo != "" {
		out = append(out, "Memo: "+p.Memo)
	}
	if p.CustomerMessage != "" {
		out = append(out, "Customer message: "+p.CustomerMessage)
	}
	if p.VendorReference != "" {
		out = append(out, "Vendor reference: "+p.VendorReference)
	}
	currency, home, rate := "", "", ""
	if p.ContactID > 0 {
		contact, err := resolveByID(app, tenant, "contacts", p.ContactID)
		role := "customer"
		if p.Kind == "bill" {
			role = "vendor"
		}
		if err != nil || !contact.GetBool("is_"+role) {
			return "", &actionError{"The referenced " + role + " is unavailable."}
		}
		out = append(out, title(role)+": "+contact.GetString("display_name"))
		currency, home, rate, err = ledger.MCPDocumentCurrency(app, tenant, p.ContactID, p.Date, p.Post)
		if err != nil && !errors.Is(err, ledger.ErrMissingExchangeRate) {
			return "", actionLedgerError(err)
		}
		out = append(out, "Currency: "+currency)
		if p.Post && currency != home {
			out = append(out, "Exchange rate ("+home+" per "+currency+"): "+display(rate, "unavailable"))
		}
	}
	ids, _ := p.references()
	for i, id := range ids {
		account, err := resolveByID(app, tenant, "accounts", id)
		if err != nil || !account.GetBool("is_active") {
			return "", &actionError{fmt.Sprintf("Line %d: no active matching account was found.", i+1)}
		}
		switch account.GetString("subtype") {
		case "accounts_receivable", "accounts_payable", "undeposited_funds", "retained_earnings":
			return "", &actionError{fmt.Sprintf("Line %d: the selected account is a system/control account and cannot be posted to directly.", i+1)}
		}
		if p.Kind == "expense" && i == 1 && !ledger.MCPExpensePaymentAccount(account) {
			return "", &actionError{"The selected payment account cannot pay expenses."}
		}
		if len(p.Document) > 0 {
			line := p.Document[i]
			out = append(out, fmt.Sprintf("• %s — %s × %s %s", accountLabel(account), line.Quantity, moneyInCurrency(currency, line.UnitPriceCents), line.Description))
		} else {
			line := p.Journal[i]
			out = append(out, fmt.Sprintf("• %s — Debit: %s, Credit: %s %s", accountLabel(account), money(c, line.DebitCents), money(c, line.CreditCents), line.Memo))
		}
	}
	if len(p.Document) > 0 {
		sub, tax, total, err := ledger.MCPDocumentTotals(app, tenant, p.Document, p.Kind == "invoice")
		if err != nil {
			return "", actionLedgerError(err)
		}
		out = append(out, "Subtotal: "+moneyInCurrency(currency, sub), "Sales tax: "+moneyInCurrency(currency, tax), "Total: "+moneyInCurrency(currency, total))
		if rate != "" {
			homeTotal, err := total.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero)
			if err != nil {
				return "", actionLedgerError(err)
			}
			out = append(out, "Home total: "+moneyInCurrency(home, homeTotal))
		}
		return lines(out)
	}
	total, err := ledger.MCPJournalTotal(app, tenant, p.journalInput())
	if err != nil {
		return "", actionLedgerError(err)
	}
	return lines(append(out, "Total debits and credits: "+money(c, total)))
}

func commitProposal(ctx context.Context, app core.App, policy *access.Access, tenant *access.AuthorizedTenant, p proposalPayload) (string, error) {
	svc := ledger.NewService(app, policy)
	c, actor := tenant.Company.Id, tenant.Principal
	const draft = "Saved as a draft (not posted)."
	var postedID int64
	switch p.Kind {
	case "journal_entry", "expense":
		result, err := svc.V1CreateJournalEntry(ctx, actor, c, p.journalInput())
		if err != nil {
			return "", err
		}
		if !p.Post {
			return draft, nil
		}
		return fmt.Sprintf("Posted to the ledger as journal entry %s.", result.EntryNo), nil
	case "invoice":
		var message *string
		if p.CustomerMessage != "" {
			message = &p.CustomerMessage
		}
		result, err := svc.SaveInvoice(ctx, actor, c, ledger.InvoiceInput{
			ContactID: p.ContactID, InvoiceDate: p.Date, DueDate: p.DueDate, Memo: p.Memo,
			CustomerMessage: message, Lines: p.Document,
		})
		if err != nil {
			return "", err
		}
		if !p.Post {
			return draft, nil
		}
		posted, err := svc.PostInvoice(ctx, actor, c, result.ID)
		if err != nil {
			return "", err
		}
		postedID = posted.JournalEntryID
	case "bill":
		result, err := svc.SaveBill(ctx, actor, c, ledger.BillInput{
			ContactID: p.ContactID, BillType: "vendor", BillDate: p.Date, DueDate: p.DueDate, Memo: p.Memo,
			VendorReference: p.VendorReference, Lines: p.Document,
		})
		if err != nil {
			return "", err
		}
		if !p.Post {
			return draft, nil
		}
		posted, err := svc.PostBill(ctx, actor, c, result.ID)
		if err != nil {
			return "", err
		}
		postedID = posted.JournalEntryID
	default:
		return "", errInvalidArguments
	}
	journal, err := resolveByID(app, tenant, "journal_entries", postedID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Posted to the ledger as journal entry %s.", journal.GetString("entry_no")), nil
}
