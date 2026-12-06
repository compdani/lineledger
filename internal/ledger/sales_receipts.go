package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	CollectionSalesReceipts     = "sales_receipts"
	CollectionSalesReceiptLines = "sales_receipt_lines"
	salesReceiptSource          = "sales_receipt"
)

var salesReceiptAuth = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionCustomers},
}

type SalesReceiptLineInput struct {
	DocumentLineInput
}

type SalesReceiptLineResult struct {
	DocumentLineResult
	AccountLabel      string `json:"account_label,omitempty"`
	TaxLabel          string `json:"tax_label,omitempty"`
	SecondaryTaxLabel string `json:"secondary_tax_label,omitempty"`
}

type SalesReceiptInput struct {
	ID                 int64                   `json:"id,omitempty"`
	ContactID          int64                   `json:"contact_id,omitempty"`
	NewContactName     string                  `json:"new_contact_name,omitempty"`
	SalesReceiptNo     string                  `json:"sales_receipt_no"`
	ReceiptDate        string                  `json:"receipt_date"`
	DepositToAccountID int64                   `json:"deposit_to_account_id"`
	PaymentMethodID    int64                   `json:"payment_method_id,omitempty"`
	Reference          string                  `json:"reference"`
	Memo               string                  `json:"memo"`
	CurrencyCode       string                  `json:"currency_code,omitempty"`
	Post               bool                    `json:"post,omitempty"`
	ExpectedUpdated    string                  `json:"expected_updated,omitempty"`
	Lines              []SalesReceiptLineInput `json:"lines"`
}

type SalesReceiptResult struct {
	ID                 int64                    `json:"id"`
	RecordID           string                   `json:"record_id"`
	ContactID          int64                    `json:"contact_id,omitempty"`
	ContactName        string                   `json:"contact_name,omitempty"`
	SalesReceiptNo     string                   `json:"sales_receipt_no"`
	ReceiptDate        string                   `json:"receipt_date"`
	DepositToAccountID int64                    `json:"deposit_to_account_id"`
	DepositAccountName string                   `json:"deposit_account_name,omitempty"`
	PaymentMethodID    int64                    `json:"payment_method_id,omitempty"`
	PaymentMethodName  string                   `json:"payment_method_name,omitempty"`
	Reference          string                   `json:"reference"`
	Memo               string                   `json:"memo"`
	CurrencyCode       string                   `json:"currency_code,omitempty"`
	FXRate             string                   `json:"fx_rate,omitempty"`
	Status             string                   `json:"status"`
	SubtotalCents      Cents                    `json:"subtotal_cents"`
	TaxCents           Cents                    `json:"tax_cents"`
	TotalCents         Cents                    `json:"total_cents"`
	HomeTotalCents     Cents                    `json:"home_total_cents,omitempty"`
	JournalEntryID     int64                    `json:"journal_entry_id,omitempty"`
	Updated            string                   `json:"updated"`
	Lines              []SalesReceiptLineResult `json:"lines,omitempty"`
}

func (s *Service) SaveSalesReceipt(ctx context.Context, actor *access.Principal, companyID string, input SalesReceiptInput) (SalesReceiptResult, error) {
	return s.runSalesReceipt(ctx, actor, companyID, func(app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
		date, err := ParseDateOnly(strings.TrimSpace(input.ReceiptDate))
		if err != nil {
			return nil, fmt.Errorf("%w: enter a valid receipt date", ErrInvalidDocument)
		}
		company := tenant.Company
		deposit, err := findCompanyAccount(app, company.Id, input.DepositToAccountID)
		if err != nil || deposit == nil || !isSalesReceiptDepositAccount(deposit) {
			return nil, fmt.Errorf("%w: select a bank or Undeposited Funds account", ErrInvalidDocument)
		}
		var record *core.Record
		if input.ID != 0 {
			record, err = salesReceiptForSave(app, company, nil, input)
			if err != nil {
				return nil, err
			}
		}
		if strings.TrimSpace(input.NewContactName) != "" {
			created, err := createDocumentContactInTx(app, tenant, actor, input.NewContactName, input.ContactID, documentContactCustomer)
			if err != nil {
				return nil, err
			}
			input.ContactID = created.GetInt64("public_id")
		}
		var contact *core.Record
		if input.ContactID != 0 {
			contact, err = findCompanyContactByPublicID(app, company.Id, input.ContactID)
			if err != nil {
				return nil, err
			}
			if !contact.GetBool("is_customer") {
				return nil, fmt.Errorf("%w: select a customer", ErrInvalidDocument)
			}
		}
		lines, subtotal, tax, err := prepareSalesReceiptLines(app, company.Id, input.Lines)
		if err != nil {
			return nil, err
		}
		total, err := subtotal.Add(tax)
		if err != nil {
			return nil, err
		}
		if record == nil {
			record, err = salesReceiptForSave(app, company, contact, input)
			if err != nil {
				return nil, err
			}
		}
		if !deposit.GetBool("is_active") && deposit.Id != record.GetString("deposit_to_account") {
			return nil, fmt.Errorf("%w: select an active deposit account", ErrInvalidDocument)
		}
		if contact != nil {
			record.Set("contact", contact.Id)
		} else {
			record.Set("contact", "")
		}
		if err := assignPaymentMethod(app, company.Id, record, input.PaymentMethodID); err != nil {
			return nil, err
		}
		number := strings.TrimSpace(input.SalesReceiptNo)
		if number == "" {
			number = record.GetString("sales_receipt_no")
		}
		if number == "" {
			number, err = nextSalesReceiptNumber(app, company.Id)
			if err != nil {
				return nil, err
			}
		}
		reference, memo := strings.TrimSpace(input.Reference), strings.TrimSpace(input.Memo)
		if utf8.RuneCountInString(number) > 40 || utf8.RuneCountInString(reference) > 100 || utf8.RuneCountInString(memo) > maxLongTextBytes {
			return nil, fmt.Errorf("%w: receipt number, reference or memo is too long", ErrInvalidDocument)
		}
		record.Set("sales_receipt_no", number)
		record.Set("receipt_date", string(date))
		record.Set("deposit_to_account", deposit.Id)
		record.Set("reference", reference)
		record.Set("memo", memo)
		record.Set("subtotal_cents", subtotal)
		record.Set("tax_cents", tax)
		record.Set("total_cents", total)
		if err := app.Save(record); err != nil {
			if isUniqueConstraintError(err) {
				return nil, fmt.Errorf("%w: sales receipt number %q already exists", ErrDocumentConflict, number)
			}
			return nil, err
		}
		if input.ID != 0 {
			if err := deleteOwnedLines(app, CollectionSalesReceiptLines, salesReceiptSource, company.Id, record.Id); err != nil {
				return nil, err
			}
		}
		if _, err := saveDocLinesInTx(app, company.Id, CollectionSalesReceiptLines, salesReceiptSource, "sales_receipt_lines.public_id", record.Id, lines); err != nil {
			return nil, err
		}
		if input.Post || record.GetString("status") == "posted" {
			if err := postSalesReceiptInTx(ctx, app, tenant, record); err != nil {
				return nil, err
			}
		}
		return record, nil
	})
}

func salesReceiptForSave(app core.App, company, contact *core.Record, input SalesReceiptInput) (*core.Record, error) {
	if input.ID != 0 {
		record, err := findCompanyRecordByPublicID(app, CollectionSalesReceipts, company.Id, input.ID)
		if err != nil {
			return nil, err
		}
		if input.ExpectedUpdated != "" && input.ExpectedUpdated != record.GetString("updated") {
			return nil, fmt.Errorf("%w: the sales receipt changed. Reload it before saving", ErrDocumentConflict)
		}
		if record.GetString("status") == "voided" {
			return nil, fmt.Errorf("%w: a voided sales receipt cannot be edited", ErrDocumentConflict)
		}
		if err := ensureSalesReceiptUndeposited(app, company.Id, record); err != nil {
			return nil, err
		}
		return record, nil
	}
	col, err := app.FindCollectionByNameOrId(CollectionSalesReceipts)
	if err != nil {
		return nil, err
	}
	id, err := NextSequence(app, "sales_receipts.public_id")
	if err != nil {
		return nil, err
	}
	record := core.NewRecord(col)
	record.Set("company", company.Id)
	record.Set("public_id", id)
	record.Set("status", "draft")
	currency := strings.ToUpper(strings.TrimSpace(input.CurrencyCode))
	if currency == "" && contact != nil {
		currency = effectiveBillCurrency(company, contact)
	}
	if !isCompanyHomeCurrency(company, currency) {
		if !IsSelectableCurrency(currency) {
			return nil, fmt.Errorf("%w: unsupported sales currency %q", ErrInvalidDocument, currency)
		}
		record.Set("currency_code", currency)
	}
	return record, nil
}

var (
	receiptSystemNumber  = regexp.MustCompile(`^[A-Z]{1,8}-[0-9]{6}$`)
	receiptCustomNumber  = regexp.MustCompile(`^(.*?)([0-9]+)([^0-9]*)$`)
	receiptDefaultPrefix = regexp.MustCompile(`^SR-([0-9]+)`)
)

// Continue the latest receipt's custom number format, otherwise use the
// highest SR sequence. Deleted draft numbers remain taken.
func nextSalesReceiptNumber(app core.App, company string, previewOnly ...bool) (string, error) {
	preview := len(previewOnly) > 0 && previewOnly[0]
	var numbers []struct {
		Number string `db:"sales_receipt_no"`
	}
	err := app.DB().NewQuery(`
		SELECT sales_receipt_no FROM sales_receipts
		WHERE company = {:company} ORDER BY public_id DESC
	`).Bind(dbx.Params{"company": company}).All(&numbers)
	if err != nil {
		return "", err
	}
	prefix, suffix, width := "SR-", "", 6
	custom := len(numbers) != 0 && !receiptSystemNumber.MatchString(numbers[0].Number)
	if custom {
		parts := receiptCustomNumber.FindStringSubmatch(numbers[0].Number)
		custom = parts != nil
		if custom {
			prefix, suffix, width = parts[1], parts[3], len(parts[2])
		}
	}
	var highest int64
	for _, row := range numbers {
		var digits string
		if custom {
			parts := receiptCustomNumber.FindStringSubmatch(row.Number)
			if parts == nil || parts[1] != prefix || parts[3] != suffix {
				continue
			}
			digits = parts[2]
		} else {
			parts := receiptDefaultPrefix.FindStringSubmatch(row.Number)
			if parts == nil {
				continue
			}
			digits = parts[1]
		}
		value, parseErr := strconv.ParseInt(digits, 10, 64)
		if parseErr == nil && value > highest {
			highest = value
		}
	}
	// Allocate from the shared per-company sequence so two concurrent saves
	// cannot read the same highest number and mint the same receipt. The scope
	// includes a custom prefix/suffix/width so two formats never share a counter.
	scope := "company:" + company + ":sales_receipt_no"
	if custom {
		scope += ":" + prefix + "|" + suffix + "|" + strconv.Itoa(width)
	}
	for attempt := 0; attempt < 20; attempt++ {
		var seq int64
		if preview {
			seq = highest + 1
		} else {
			var err error
			seq, err = NextSequenceAtLeast(app, scope, highest)
			if err != nil {
				return "", err
			}
		}
		digits := strconv.FormatInt(seq, 10)
		number := prefix + strings.Repeat("0", max(0, width-len(digits))) + digits + suffix
		if utf8.RuneCountInString(number) > 40 {
			return "", fmt.Errorf("%w: enter a custom sales receipt number of at most 40 characters", ErrInvalidDocument)
		}
		exists, err := app.FindFirstRecordByFilter("sales_receipts",
			"company = {:company} && sales_receipt_no = {:number}",
			dbx.Params{"company": company, "number": number})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if exists == nil {
			return number, nil
		}
		highest = seq
	}
	return "", fmt.Errorf("%w: could not allocate a free sales receipt number", ErrDocumentConflict)
}

func prepareSalesReceiptLines(app core.App, company string, inputs []SalesReceiptLineInput) ([]validatedDocLine, Cents, Cents, error) {
	if len(inputs) == 0 || len(inputs) > 1000 {
		return nil, 0, 0, fmt.Errorf("%w: enter between one and 1000 receipt lines", ErrInvalidDocument)
	}
	base := make([]DocumentLineInput, len(inputs))
	for i, input := range inputs {
		base[i] = input.DocumentLineInput
		base[i].LineTaxCents = 0
	}
	prepared, extras, err := prepareSalesLines(app, company, base, false, true)
	if err != nil {
		return nil, 0, 0, err
	}
	lines, _, _, _, err := validateDocLineTotals(app, company, prepared, false, true)
	if err != nil {
		return nil, 0, 0, err
	}
	applySalesLineExtras(lines, extras)
	var subtotal, tax Cents
	for i := range lines {
		line, input := &lines[i], inputs[i]
		// Sales receipts already carried a discount before the shared line
		// helper did; it now uses the same TaxCalculator math as the other
		// sales documents.
		if err := validateLineAdjustments(input.DocumentLineInput); err != nil {
			return nil, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		gross, err := line.unitPrice.MultiplyDecimal(line.quantity, RoundTowardZero)
		if err != nil {
			return nil, 0, 0, err
		}
		adjusted, err := applyLineAdjustments(gross, input.LineDiscountCents, input.LineDiscountPct, input.LineMarkupCents, input.LineMarkupPct)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		line.lineSubtotal = adjusted.subtotal
		line.discountCents = adjusted.discount
		line.discountPct = adjusted.discountPct
		line.markupCents = adjusted.markup
		line.markupPct = adjusted.markupPct
		for _, field := range []struct {
			id    string
			cents *Cents
		}{{line.taxCodeRecordID, &line.lineTax}, {line.secondaryTaxRecord, &line.secondaryTax}} {
			if field.id == "" {
				continue
			}
			code, err := app.FindRecordById(CollectionTaxCodes, field.id)
			if err != nil {
				return nil, 0, 0, err
			}
			*field.cents, err = taxForCode(line.lineSubtotal, code)
			if err != nil {
				return nil, 0, 0, err
			}
		}
		lineTax, err := line.lineTax.Add(line.secondaryTax)
		if err != nil {
			return nil, 0, 0, err
		}
		line.lineTotal, err = line.lineSubtotal.Add(lineTax)
		if err != nil {
			return nil, 0, 0, err
		}
		subtotal, err = subtotal.Add(line.lineSubtotal)
		if err != nil {
			return nil, 0, 0, err
		}
		tax, err = tax.Add(lineTax)
		if err != nil {
			return nil, 0, 0, err
		}
	}
	return lines, subtotal, tax, nil
}

func (s *Service) runSalesReceipt(ctx context.Context, actor *access.Principal, company string, apply func(core.App, *access.AuthorizedTenant) (*core.Record, error)) (SalesReceiptResult, error) {
	var result SalesReceiptResult
	err := s.runV1Tx(ctx, func(app core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(app, actor, company, salesReceiptAuth)
		if err != nil {
			return err
		}
		record, err := apply(app, tenant)
		if err != nil {
			return err
		}
		result, err = ReadSalesReceipt(app, record, true)
		return err
	})
	if err != nil {
		return SalesReceiptResult{}, err
	}
	return result, nil
}

func ReadSalesReceipt(app core.App, record *core.Record, withLines bool) (SalesReceiptResult, error) {
	result := SalesReceiptResult{
		ID: record.GetInt64("public_id"), RecordID: record.Id, Status: record.GetString("status"),
		SalesReceiptNo: record.GetString("sales_receipt_no"), ReceiptDate: record.GetString("receipt_date"),
		Reference: record.GetString("reference"), Memo: record.GetString("memo"),
		SubtotalCents: Cents(record.GetInt64("subtotal_cents")), TaxCents: Cents(record.GetInt64("tax_cents")),
		TotalCents: Cents(record.GetInt64("total_cents")), HomeTotalCents: Cents(record.GetInt64("home_total_cents")),
		CurrencyCode: record.GetString("currency_code"), FXRate: record.GetString("fx_rate"), Updated: record.GetString("updated"),
		DepositToAccountID: lookupRecordPublicID(app, CollectionAccounts, record.GetString("deposit_to_account")),
		PaymentMethodID:    lookupRecordPublicID(app, "payment_methods", record.GetString("payment_method")),
		JournalEntryID:     lookupRecordPublicID(app, CollectionJournalEntries, record.GetString("journal_entry")),
	}
	if id := record.GetString("contact"); id != "" {
		contact, err := app.FindRecordById(CollectionContacts, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return SalesReceiptResult{}, err
		}
		if contact != nil && contact.GetString("company") == record.GetString("company") {
			result.ContactID = contact.GetInt64("public_id")
			result.ContactName = contact.GetString("display_name")
		}
	}
	if withLines {
		company := record.GetString("company")
		result.DepositAccountName = salesReceiptChoiceLabel(app, company, CollectionAccounts, record.GetString("deposit_to_account"), false)
		result.PaymentMethodName = salesReceiptChoiceLabel(app, company, "payment_methods", record.GetString("payment_method"), false)
		lines, err := loadDocLineRecords(app, company, CollectionSalesReceiptLines, salesReceiptSource, record.Id)
		if err != nil {
			return SalesReceiptResult{}, err
		}
		for _, line := range lines {
			result.Lines = append(result.Lines, SalesReceiptLineResult{
				DocumentLineResult: projectDocumentLine(app, line),
				AccountLabel:       salesReceiptChoiceLabel(app, company, CollectionAccounts, line.GetString("account"), true),
				TaxLabel:           salesReceiptChoiceLabel(app, company, CollectionTaxCodes, line.GetString("tax_code"), false),
				SecondaryTaxLabel:  salesReceiptChoiceLabel(app, company, CollectionTaxCodes, line.GetString("secondary_tax_code"), false),
			})
		}
	}
	return result, nil
}

func salesReceiptChoiceLabel(app core.App, company, collection, id string, withCode bool) string {
	if id == "" {
		return ""
	}
	record, err := app.FindRecordById(collection, id)
	if err != nil || record.GetString("company") != company {
		return ""
	}
	name := record.GetString("name")
	code := record.GetString("code")
	if name == "" {
		return code
	}
	if withCode && code != "" {
		return code + " — " + name
	}
	return name
}

func isSalesReceiptDepositAccount(account *core.Record) bool {
	subtype := account.GetString("subtype")
	return subtype == "bank" || subtype == "undeposited_funds"
}

func (s *Service) PostSalesReceipt(ctx context.Context, actor *access.Principal, company string, id int64) (SalesReceiptResult, error) {
	return s.runSalesReceipt(ctx, actor, company, func(app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
		record, err := findCompanyRecordByPublicID(app, CollectionSalesReceipts, company, id)
		if err != nil {
			return nil, err
		}
		if record.GetString("status") != "draft" {
			return nil, fmt.Errorf("%w: only a draft sales receipt can be posted", ErrDocumentConflict)
		}
		return record, postSalesReceiptInTx(ctx, app, tenant, record)
	})
}

func (s *Service) VoidSalesReceipt(ctx context.Context, actor *access.Principal, company string, id int64) (SalesReceiptResult, error) {
	return s.runSalesReceipt(ctx, actor, company, func(app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
		record, err := findCompanyRecordByPublicID(app, CollectionSalesReceipts, company, id)
		if err != nil {
			return nil, err
		}
		journal := record.GetString("journal_entry")
		if record.GetString("status") != "posted" || journal == "" {
			return nil, fmt.Errorf("%w: only a posted sales receipt can be voided", ErrDocumentConflict)
		}
		if err := ensureSalesReceiptUndeposited(app, company, record); err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		if err := reverseSaleStock(app, tenant.Company, salesReceiptSource, record.Id, string(companyToday(tenant.Company, now))); err != nil {
			return nil, err
		}
		if _, err := voidSubledgerJournalInTx(app, tenant, journal, "Void of sales receipt "+record.GetString("sales_receipt_no"), now); err != nil {
			return nil, err
		}
		record.Set("status", "voided")
		record.Set("voided_at", now)
		record.Set("voided_by_user", tenant.Principal.ActorID)
		if err := app.Save(record); err != nil {
			return nil, err
		}
		return record, writeDocumentAuditRow(app, tenant, now, "sales_receipt.voided", salesReceiptSource, record.Id,
			map[string]any{
				"journal_entry_id": lookupRecordPublicID(app, CollectionJournalEntries, record.GetString("journal_entry")), "sales_receipt_no": record.GetString("sales_receipt_no")})
	})
}

func (s *Service) DeleteDraftSalesReceipt(ctx context.Context, actor *access.Principal, company string, id int64) error {
	_, err := s.runSalesReceipt(ctx, actor, company, func(app core.App, tenant *access.AuthorizedTenant) (*core.Record, error) {
		record, err := findCompanyRecordByPublicID(app, CollectionSalesReceipts, company, id)
		if err != nil {
			return nil, err
		}
		if record.GetString("status") != "draft" {
			return nil, fmt.Errorf("%w: only a draft sales receipt can be deleted", ErrDocumentConflict)
		}
		now := time.Now().UTC()
		record.Set("deleted_at", now)
		if err := app.Save(record); err != nil {
			return nil, err
		}
		return record, writeDocumentAuditRow(app, tenant, now, "sales_receipt.deleted", salesReceiptSource, record.Id,
			map[string]any{"sales_receipt_no": record.GetString("sales_receipt_no")})
	})
	return err
}

func postSalesReceiptInTx(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, record *core.Record) error {
	company := tenant.Company
	date, err := ParseDateOnly(record.GetString("receipt_date"))
	if err != nil {
		return err
	}
	if err := enforceCompanyLockDate(company, date); err != nil {
		return err
	}
	book, err := loadAccountBook(ctx, app, company.Id)
	if err != nil {
		return err
	}
	lineRecords, err := loadDocLineRecords(app, company.Id, CollectionSalesReceiptLines, salesReceiptSource, record.Id)
	if err != nil {
		return err
	}
	if len(lineRecords) == 0 || record.GetInt64("total_cents") <= 0 {
		return fmt.Errorf("%w: a sales receipt needs lines and a positive total to post", ErrInvalidDocument)
	}
	codes := documentTaxCodeIDs(lineRecords)
	if err := ensureTaxCodeRecordsOpen(app, company.Id, codes, string(date)); err != nil {
		return err
	}
	journal := record.GetString("journal_entry")
	if journal != "" {
		if err := reverseSaleStock(app, company, salesReceiptSource, record.Id, ""); err != nil {
			return err
		}
	}
	lines, err := payNowJournalLines(app, company, book, record, date, lineRecords)
	if err != nil {
		return err
	}
	stock, err := saleStockJournalLines(app, book, company, date, salesReceiptSource, record.Id, "Sales receipt "+record.GetString("sales_receipt_no"), lineRecords)
	if err != nil {
		return err
	}
	lines = append(lines, stock...)
	number := record.GetString("sales_receipt_no")
	title := "Sales receipt " + number
	if id := record.GetString("contact"); id != "" {
		contact, err := app.FindRecordById(CollectionContacts, id)
		if err != nil {
			return err
		}
		title = "Sales receipt " + number + " — " + contact.GetString("display_name")
	}
	now := time.Now().UTC()
	action := "sales_receipt.posted"
	details := map[string]any{"sales_receipt_no": number, "total_cents": record.GetInt64("total_cents")}
	if journal == "" {
		entry, publicID, _, _, err := postSubledgerJournalWithSourceInTx(app, tenant, date, title, salesReceiptSource, record.Id, record.GetInt64("public_id"), true, lines, now)
		if err != nil {
			return err
		}
		if err := writeSubledgerJournalPosted(app, tenant, now, entry); err != nil {
			return err
		}
		record.Set("journal_entry", entry.Id)
		record.Set("posted_at", now)
		record.Set("posted_by_user", tenant.Principal.ActorID)
		record.Set("status", "posted")
		details["journal_id"] = publicID
	} else {
		action = "sales_receipt.reposted"
		if err := attachStockMovementJournal(app, company.Id, salesReceiptSource, record.Id, journal); err != nil {
			return err
		}
		before, err := journalAuditSnapshot(app, company.Id, journal)
		if err != nil {
			return err
		}
		if err := repostSubledgerJournal(app, tenant, journal, date, title, lines, codes); err != nil {
			return err
		}
		after, err := journalAuditSnapshot(app, company.Id, journal)
		if err != nil {
			return err
		}
		details["journal_before"], details["journal_after"] = before, after
	}
	if err := app.Save(record); err != nil {
		return err
	}
	return writeDocumentAuditRow(app, tenant, now, action, salesReceiptSource, record.Id, details)
}

func payNowJournalLines(app core.App, company *core.Record, book *accountBook, receipt *core.Record, date DateOnly, records []*core.Record) ([]subledgerJournalLine, error) {
	deposit := book.byID[receipt.GetString("deposit_to_account")]
	if deposit == nil || !isSalesReceiptDepositAccount(deposit) {
		return nil, fmt.Errorf("%w: deposit account is unavailable", ErrInvalidDocument)
	}
	journal := []subledgerJournalLine{{account: deposit, debit: receipt.GetInt64("total_cents"), memo: composeBankLineMemo("Deposit", receipt.GetString("memo"))}}
	income := make([]subledgerJournalLine, 0, len(records))
	indices := make(map[string]int)
	for _, record := range records {
		id := record.GetString("account") + ":" + record.GetString("class") + ":" + record.GetString("location")
		account := book.byID[record.GetString("account")]
		if account == nil {
			return nil, fmt.Errorf("%w: receipt line account is unavailable", ErrInvalidDocument)
		}
		index, exists := indices[id]
		if !exists {
			index = len(income)
			indices[id] = index
			income = append(income, subledgerJournalLine{
				account: account, class: record.GetString("class"), location: record.GetString("location"),
			})
		}
		group := &income[index]
		value, err := Cents(group.credit - group.debit).Add(Cents(record.GetInt64("line_subtotal_cents")))
		if err != nil {
			return nil, err
		}
		group.credit, group.debit = max(0, int64(value)), max(0, -int64(value))
	}
	for _, leg := range income {
		if leg.credit != 0 || leg.debit != 0 {
			journal = append(journal, leg)
		}
	}
	taxes, err := salesTaxLegs(app, book, records, false)
	if err != nil {
		return nil, err
	}
	journal = append(journal, taxes...)
	return convertSaleJournalCurrency(app, company, receipt, date, journal, 0)
}
