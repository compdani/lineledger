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
)

type OpeningBalanceContact struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Currency         string `json:"currency"`
	Customer         bool   `json:"customer"`
	Vendor           bool   `json:"vendor"`
	Receivable       int64  `json:"receivable_cents"`
	Payable          int64  `json:"payable_cents"`
	ReceivableNumber string `json:"receivable_number"`
	PayableNumber    string `json:"payable_number"`
}

type openingDocumentKind struct {
	collection string
	lines      string
	kind       string
	label      string
	voidStatus string
}

var (
	openingInvoice = openingDocumentKind{CollectionInvoices, CollectionInvoiceLines, "invoice", "invoice", "voided"}
	openingBill    = openingDocumentKind{CollectionBills, CollectionBillLines, "bill", "bill", "voided"}
	openingMemo    = openingDocumentKind{CollectionCreditMemos, CollectionCreditMemoLines, "credit_memo", "credit memo", "voided"}
	openingCredit  = openingDocumentKind{CollectionVendorCredits, CollectionVendorCreditLines, "vendor_credit", "vendor credit", "void"}
	openingCheque  = openingDocumentKind{CollectionCheques, CollectionChequeLines, "cheque", "cheque", "voided"}
	openingDeposit = openingDocumentKind{CollectionDeposits, CollectionDepositLines, "deposit", "deposit", "voided"}
)

func (k openingDocumentKind) numberField() string { return k.kind + "_no" }
func (k openingDocumentKind) dateField() string   { return k.kind + "_date" }

func openingDocuments(tx core.App, company string, kind openingDocumentKind, contact string) ([]*core.Record, error) {
	filter := "company = {:company} && is_opening_balance = true && deleted_at = '' && journal_entry != '' && status != {:void}"
	params := dbx.Params{"company": company, "void": kind.voidStatus}
	if contact != "" {
		filter += " && contact = {:contact}"
		params["contact"] = contact
	}
	return tx.FindRecordsByFilter(kind.collection, filter, "public_id", 0, 0, params)
}

func openingContactKinds(customer bool) (openingDocumentKind, openingDocumentKind) {
	if customer {
		return openingInvoice, openingMemo
	}
	return openingBill, openingCredit
}

func saveOpeningBalanceContact(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, customer bool, cmd OpeningBalanceCommand) error {
	company := tenant.Company.Id
	contact, err := findCompanyContactByPublicID(tx, company, cmd.ID)
	if err != nil || isRecordSoftDeleted(contact) || (customer && !contact.GetBool("is_customer")) || (!customer && !contact.GetBool("is_vendor")) {
		return fmt.Errorf("%w: contact not found", ErrInvalidDocument)
	}
	if cmd.Amount > MaxSafeCents || cmd.Amount < -MaxSafeCents {
		return ErrAmountRange
	}
	number := strings.TrimSpace(cmd.Number)
	if utf8.RuneCountInString(number) > 40 {
		return fmt.Errorf("%w: document number is longer than 40 characters", ErrInvalidDocument)
	}
	positiveKind, negativeKind := openingContactKinds(customer)
	positive, err := openingDocuments(tx, company, positiveKind, contact.Id)
	if err != nil {
		return err
	}
	negative, err := openingDocuments(tx, company, negativeKind, contact.Id)
	if err != nil {
		return err
	}
	var net int64
	for _, doc := range positive {
		net += doc.GetInt64("total_cents")
	}
	for _, doc := range negative {
		net -= doc.GetInt64("total_cents")
	}
	if net == cmd.Amount && (number == "" || len(positive)+len(negative) != 1) {
		return nil
	}
	if len(positive) == 1 && len(negative) == 0 && cmd.Amount > 0 {
		return repostOpeningContactDocument(ctx, tx, tenant, state, positiveKind, positive[0], cmd.Amount, number)
	}
	if len(negative) == 1 && len(positive) == 0 && cmd.Amount < 0 {
		return repostOpeningContactDocument(ctx, tx, tenant, state, negativeKind, negative[0], -cmd.Amount, number)
	}
	asOf := DateOnly(state.GetString("as_of_date"))
	for _, group := range []struct {
		kind openingDocumentKind
		docs []*core.Record
	}{{positiveKind, positive}, {negativeKind, negative}} {
		for _, doc := range group.docs {
			if err := voidOpeningDocument(ctx, tx, tenant, group.kind, doc, asOf); err != nil {
				return err
			}
		}
	}
	switch {
	case cmd.Amount > 0:
		return createOpeningContactDocument(ctx, tx, tenant, state, positiveKind, contact, asOf, cmd.Amount, number)
	case cmd.Amount < 0:
		return createOpeningContactDocument(ctx, tx, tenant, state, negativeKind, contact, asOf, -cmd.Amount, number)
	default:
		return nil
	}
}

func guardUnsettledOpeningDocument(tx core.App, company string, kind openingDocumentKind, doc *core.Record) error {
	var applied int64
	var err error
	switch kind {
	case openingInvoice:
		applied, err = liveInvoiceAppliedCents(tx, company, doc.Id)
	case openingBill:
		applied, err = liveBillPaidCentsInTx(tx, company, doc.Id)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	if applied > 0 || doc.GetInt64("amount_paid_cents") > 0 || doc.GetInt64("reconciled_cents") > 0 {
		return fmt.Errorf("%w: opening %s %s already has payments applied", ErrDocumentConflict, kind.label, doc.GetString(kind.numberField()))
	}
	return nil
}

var (
	openingNumberParts  = regexp.MustCompile(`^(.*?)([0-9]+)([^0-9]*)$`)
	openingSystemNumber = regexp.MustCompile(`^[A-Z]{1,8}-[0-9]{6}$`)
	openingNumberDigits = regexp.MustCompile(`^[0-9]+`)
)

func assignOpeningNumber(tx core.App, company string, kind openingDocumentKind, doc *core.Record, number, prefix string) error {
	field := kind.numberField()
	if number == "" {
		if doc.GetString(field) != "" {
			return nil
		}
		next, err := nextOpeningDocumentNumber(tx, company, kind, prefix)
		if err != nil {
			return err
		}
		number = next
	}
	if number == doc.GetString(field) {
		return nil
	}
	_, err := tx.FindFirstRecordByFilter(kind.collection,
		"company = {:company} && "+field+" = {:number} && id != {:id}",
		dbx.Params{"company": company, "number": number, "id": doc.Id})
	if errors.Is(err, sql.ErrNoRows) {
		doc.Set(field, number)
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s number %s is already in use", ErrDocumentConflict, kind.label, number)
}

func nextOpeningDocumentNumber(tx core.App, company string, kind openingDocumentKind, prefix string) (string, error) {
	records, err := tx.FindRecordsByFilter(kind.collection, "company = {:company}", "-public_id", 0, 0, dbx.Params{"company": company})
	if err != nil {
		return "", err
	}
	field := kind.numberField()
	stem, width, suffix := prefix+"-", 6, ""
	custom := false
	if len(records) != 0 {
		last := records[0].GetString(field)
		parts := openingNumberParts.FindStringSubmatch(last)
		if !openingSystemNumber.MatchString(last) && len(parts) != 0 {
			stem, suffix, custom = parts[1], parts[3], true
			width = len(parts[2])
		}
	}
	var highest int64
	for _, record := range records {
		number := record.GetString(field)
		var digits string
		if custom {
			match := openingNumberParts.FindStringSubmatch(number)
			if len(match) == 0 || match[1] != stem || match[3] != suffix {
				continue
			}
			digits = match[2]
		} else {
			if !strings.HasPrefix(number, stem) {
				continue
			}
			digits = openingNumberDigits.FindString(strings.TrimPrefix(number, stem))
		}
		if digits == "" {
			continue
		}
		n, err := strconv.ParseInt(digits, 10, 64)
		if err != nil {
			return "", ErrAmountRange
		}
		highest = max(highest, n)
	}
	scope := "company:" + company + ":" + kind.kind + "_no"
	if custom {
		scope += ":" + stem + "|" + suffix + "|" + strconv.Itoa(width)
	}
	for attempt := 0; attempt < 20; attempt++ {
		seq, err := NextSequenceAtLeast(tx, scope, highest)
		if err != nil {
			return "", err
		}
		number := fmt.Sprintf("%s%0*d%s", stem, width, seq, suffix)
		exists, err := tx.FindFirstRecordByFilter(kind.collection,
			"company = {:company} && "+field+" = {:number}",
			dbx.Params{"company": company, "number": number})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if exists == nil {
			return number, nil
		}
		highest = seq
	}
	return "", fmt.Errorf("%w: could not allocate a free document number", ErrDocumentConflict)
}

func newOpeningDocument(tx core.App, company string, kind openingDocumentKind, date DateOnly) (*core.Record, error) {
	col, err := tx.FindCollectionByNameOrId(kind.collection)
	if err != nil {
		return nil, err
	}
	publicID, err := NextSequence(tx, kind.collection+".public_id")
	if err != nil {
		return nil, err
	}
	doc := core.NewRecord(col)
	doc.Set("public_id", publicID)
	doc.Set("company", company)
	doc.Set(kind.dateField(), string(date))
	doc.Set("is_opening_balance", true)
	doc.Set("status", "draft")
	return doc, nil
}

func createOpeningContactDocument(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, kind openingDocumentKind, contact *core.Record, date DateOnly, amount int64, number string) error {
	doc, err := postOpeningContactDocument(ctx, tx, tenant, kind, contact, date, amount, number, "Opening balance", "Opening balance")
	if err != nil {
		return err
	}
	return linkOpeningDocumentJournal(tx, tenant.Company.Id, state.Id, doc.GetString("journal_entry"))
}

// postOpeningContactDocument creates and posts one opening-balance document
// against Opening Balance Equity. An empty number takes the next OB number.
func postOpeningContactDocument(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, kind openingDocumentKind, contact *core.Record, date DateOnly, amount int64, number, memo, lineDescription string) (*core.Record, error) {
	company := tenant.Company
	if err := enforceCompanyLockDate(company, date); err != nil {
		return nil, err
	}
	obe, err := requireOpeningEquity(tx, company.Id)
	if err != nil {
		return nil, err
	}
	doc, err := newOpeningDocument(tx, company.Id, kind, date)
	if err != nil {
		return nil, err
	}
	if err := assignOpeningNumber(tx, company.Id, kind, doc, number, "OB"); err != nil {
		return nil, err
	}
	if kind == openingInvoice || kind == openingBill {
		doc.Set("due_date", string(date))
	}
	if kind == openingBill {
		doc.Set("bill_type", "vendor")
	}
	if currency := effectiveBillCurrency(company, contact); currency != normalizedCompanyHomeCurrency(company) {
		doc.Set("currency_code", currency)
	}
	doc.Set("contact", contact.Id)
	doc.Set("memo", memo)
	doc.Set("subtotal_cents", amount)
	doc.Set("total_cents", amount)
	if kind == openingCredit {
		err = tx.Save(doc)
	} else {
		err = saveObservedDraft(tx, tenant, doc, kind.kind)
	}
	if err != nil {
		return nil, err
	}
	if err := createOpeningDocumentLine(tx, kind.lines, kind.lines+".public_id", kind.kind, company.Id, doc.Id, obe.Id, lineDescription, amount); err != nil {
		return nil, err
	}
	switch kind {
	case openingInvoice:
		err = postDraftInvoiceInTx(ctx, tx, tenant, doc)
	case openingBill:
		err = postDraftBillInTx(ctx, tx, tenant, doc)
	case openingMemo:
		err = postDraftCreditMemoInTx(ctx, tx, tenant, doc)
	default:
		err = postVendorCreditInTx(tx, tenant, doc)
	}
	if err != nil {
		return nil, err
	}
	return doc, nil
}

func requireOpeningEquity(tx core.App, company string) (*core.Record, error) {
	obe, err := findOpeningBalanceEquityAccount(tx, company)
	if err != nil {
		return nil, err
	}
	if obe == nil {
		return nil, fmt.Errorf("%w: missing Opening Balance Equity account", ErrInvalidDocument)
	}
	return obe, nil
}

func repostOpeningContactDocument(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, kind openingDocumentKind, doc *core.Record, amount int64, number string) error {
	company := tenant.Company.Id
	current := doc.GetInt64("total_cents")
	if current == amount && (number == "" || number == doc.GetString(kind.numberField())) {
		return nil
	}
	if err := guardOpeningSourceLines(tx, company, doc); err != nil {
		return err
	}
	if current != amount {
		if err := guardUnsettledOpeningDocument(tx, company, kind, doc); err != nil {
			return err
		}
		lines, err := loadDocLineRecords(tx, company, kind.lines, kind.kind, doc.Id)
		if err != nil {
			return err
		}
		for _, line := range lines {
			line.Set("unit_price_cents", amount)
			line.Set("line_subtotal_cents", amount)
			line.Set("line_total_cents", amount)
			if err := tx.Save(line); err != nil {
				return err
			}
		}
		doc.Set("subtotal_cents", amount)
		doc.Set("total_cents", amount)
	}
	if err := assignOpeningNumber(tx, company, kind, doc, number, "OB"); err != nil {
		return err
	}
	var err error
	switch kind {
	case openingInvoice:
		err = repostInvoiceRecordInTx(ctx, tx, tenant, doc)
	case openingBill:
		err = repostPostedBillInTx(ctx, tx, tenant, doc)
	case openingMemo:
		err = repostCreditMemoRecordInTx(ctx, tx, tenant, doc)
	default:
		err = repostPostedVendorCreditInTx(tx, tenant, doc)
	}
	if err != nil {
		return err
	}
	return linkOpeningDocumentJournal(tx, company, state.Id, doc.GetString("journal_entry"))
}

func guardOpeningSourceLines(tx core.App, company string, doc *core.Record) error {
	entry, err := tx.FindFirstRecordByFilter(CollectionJournalEntries,
		"id = {:id} && company = {:company} && is_posted = true && voided_at = ''",
		dbx.Params{"id": doc.GetString("journal_entry"), "company": company})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrJournalNotFound
		}
		return err
	}
	lines, err := loadJournalLines(tx, company, entry.Id)
	if err != nil {
		return err
	}
	return ensureLinesNotClearedOrReconciled(tx, company, lines)
}

func voidOpeningDocument(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, kind openingDocumentKind, doc *core.Record, date DateOnly) error {
	company := tenant.Company.Id
	if err := guardOpeningSourceLines(tx, company, doc); err != nil {
		return err
	}
	if err := guardUnsettledOpeningDocument(tx, company, kind, doc); err != nil {
		return err
	}
	if kind == openingMemo {
		hasRefunds, err := creditMemoHasLiveRefunds(tx, company, doc.Id)
		if err != nil {
			return err
		}
		if hasRefunds {
			return fmt.Errorf("%w: remove refunds before voiding the credit memo", ErrDocumentConflict)
		}
	}
	now := time.Now().UTC()
	number := doc.GetString(kind.numberField())
	if _, err := voidSubledgerJournalAtInTx(tx, tenant, doc.GetString("journal_entry"), "Void of "+kind.label+" "+number, now, openingReversalDate(tenant.Company, date)); err != nil {
		return err
	}
	doc.Set("status", kind.voidStatus)
	setIfFieldExists(doc.Collection(), doc, "voided_at", now)
	setIfFieldExists(doc.Collection(), doc, "voided_by_user", staffUserID(tenant.Principal))
	if err := tx.Save(doc); err != nil {
		return err
	}
	switch kind {
	case openingMemo:
		if err := invoiceReconciliation.releaseInTx(ctx, tx, tenant, doc.GetString("contact"), now); err != nil {
			return err
		}
	case openingCredit:
		if err := billReconciliation.releaseInTx(ctx, tx, tenant, doc.GetString("contact"), now); err != nil {
			return err
		}
	}
	return writeDocumentAuditRow(tx, tenant, now, kind.kind+".voided", kind.kind, doc.Id, map[string]any{kind.numberField(): number})
}

func linkOpeningDocumentJournal(tx core.App, company, stateID, journalID string) error {
	entry, err := tx.FindFirstRecordByFilter(CollectionJournalEntries,
		"id = {:id} && company = {:company}", dbx.Params{"id": journalID, "company": company})
	if err != nil {
		return err
	}
	if entry.GetString("opening_balance_state") == stateID {
		return nil
	}
	entry.Set("opening_balance_state", stateID)
	return tx.Save(entry)
}
