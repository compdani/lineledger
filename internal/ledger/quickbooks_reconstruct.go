package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	CollectionContacts                = access.CollectionContacts
	CollectionItemCategories          = access.CollectionItemCategories
	CollectionItems                   = access.CollectionItems
	CollectionInvoices                = access.CollectionInvoices
	CollectionInvoiceLines            = access.CollectionInvoiceLines
	CollectionCreditMemos             = access.CollectionCreditMemos
	CollectionCreditMemoLines         = access.CollectionCreditMemoLines
	CollectionCustomerReceipts        = access.CollectionCustomerReceipts
	CollectionReceiptApplications     = access.CollectionReceiptApplications
	CollectionBills                   = access.CollectionBills
	CollectionBillLines               = access.CollectionBillLines
	CollectionBillPayments            = access.CollectionBillPayments
	CollectionBillPaymentApplications = access.CollectionBillPaymentApplications
	CollectionSalesOrders             = access.CollectionSalesOrders
	CollectionSalesOrderLines         = access.CollectionSalesOrderLines
	CollectionPurchaseOrders          = access.CollectionPurchaseOrders
	CollectionPurchaseOrderLines      = access.CollectionPurchaseOrderLines
	CollectionVendorCredits           = access.CollectionVendorCredits
	CollectionVendorCreditLines       = access.CollectionVendorCreditLines
	CollectionEstimates               = access.CollectionEstimates
	CollectionEstimateLines           = access.CollectionEstimateLines
	CollectionTransfers               = access.CollectionTransfers
	CollectionDeposits                = access.CollectionDeposits
	CollectionDepositLines            = access.CollectionDepositLines
	CollectionCheques                 = access.CollectionCheques
	CollectionChequeLines             = access.CollectionChequeLines
	CollectionStockAdjustments        = access.CollectionStockAdjustments
	CollectionStockAdjustmentLines    = access.CollectionStockAdjustmentLines
	CollectionAssetCategories         = access.CollectionAssetCategories
	CollectionAssets                  = access.CollectionAssets
)

type reconstructedLineItem struct {
	account *replayAccount
	line    quickbooks.JournalLine
}

type reconstructedBuckets struct {
	ar          []reconstructedLineItem
	ap          []reconstructedLineItem
	bank        []reconstructedLineItem
	undeposited []reconstructedLineItem
	tax         []reconstructedLineItem
	other       []reconstructedLineItem
}

type quickBooksDocumentReconstructor struct {
	contactCache map[string]string
	usedNumbers  map[string]map[string]bool
	// backupDocuments adds the document kinds only the backup import rebuilds.
	backupDocuments bool
}

func newQuickBooksDocumentReconstructor() *quickBooksDocumentReconstructor {
	return &quickBooksDocumentReconstructor{
		contactCache: make(map[string]string),
		usedNumbers:  make(map[string]map[string]bool),
	}
}

func reconstructCategory(txnType string) string {
	t := strings.ToLower(strings.TrimSpace(txnType))
	switch {
	case t == "invoice":
		return "invoice"
	case strings.Contains(t, "credit memo"):
		return "credit_memo"
	case strings.HasPrefix(t, "bill pmt"):
		return "bill_payment"
	case t == "bill":
		return "bill"
	case t == "payment" || t == "receive payment":
		return "receipt"
	case t == "cheque" || t == "check":
		return "cheque"
	case t == "deposit":
		return "deposit"
	default:
		return ""
	}
}

func classifyReconstructLines(items []reconstructedLineItem) reconstructedBuckets {
	var b reconstructedBuckets
	for _, item := range items {
		switch item.account.Subtype {
		case string(quickbooks.SubtypeAccountsReceivable):
			b.ar = append(b.ar, item)
		case string(quickbooks.SubtypeAccountsPayable):
			b.ap = append(b.ap, item)
		case string(quickbooks.SubtypeBank):
			b.bank = append(b.bank, item)
		case string(quickbooks.SubtypeUndepositedFunds):
			b.undeposited = append(b.undeposited, item)
		case string(quickbooks.SubtypeTaxPayable):
			b.tax = append(b.tax, item)
		default:
			b.other = append(b.other, item)
		}
	}
	return b
}

func sumReconstructDebit(items []reconstructedLineItem) int64 {
	var sum int64
	for _, item := range items {
		sum += item.line.DebitCents
	}
	return sum
}

func sumReconstructCredit(items []reconstructedLineItem) int64 {
	var sum int64
	for _, item := range items {
		sum += item.line.CreditCents
	}
	return sum
}

func firstReconstructDebit(items []reconstructedLineItem) *reconstructedLineItem {
	for i := range items {
		if items[i].line.DebitCents > 0 {
			return &items[i]
		}
	}
	return nil
}

// buildInTx reconstructs a native document for an already-posted replay journal
// entry and links them bidirectionally. Returns (true, nil) when a document was
// created, (false, nil) when the transaction stays a plain journal entry.
func (r *quickBooksDocumentReconstructor) buildInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	items []reconstructedLineItem,
	headerContactRecordID string,
	nowUTC time.Time,
) (bool, error) {
	cat := reconstructCategory(block.Type)
	if cat == "" && r.backupDocuments {
		cat = reconstructBackupCategory(block.Type)
	}
	if cat == "" {
		return false, nil
	}

	buckets := classifyReconstructLines(items)

	var (
		sourceKind string
		docRec     *core.Record
		docPubID   int64
		err        error
	)

	switch cat {
	case "invoice":
		sourceKind = "invoice"
		docRec, docPubID, err = r.buildInvoice(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "credit_memo":
		sourceKind = "credit_memo"
		docRec, docPubID, err = r.buildCreditMemo(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "receipt":
		sourceKind = "customer_receipt"
		docRec, docPubID, err = r.buildReceipt(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "bill":
		sourceKind = "bill"
		docRec, docPubID, err = r.buildBill(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "bill_payment":
		sourceKind = "bill_payment"
		docRec, docPubID, err = r.buildBillPayment(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "deposit":
		sourceKind = "deposit"
		docRec, docPubID, err = r.buildDeposit(txApp, tenant, entry, block, buckets, nowUTC)
	case "cheque":
		sourceKind = "cheque"
		docRec, docPubID, err = r.buildCheque(txApp, tenant, entry, block, buckets, headerContactRecordID, nowUTC)
	case "expense":
		sourceKind = "expense"
		docRec, docPubID, err = r.buildExpense(txApp, tenant, entry, block, items, headerContactRecordID, nowUTC)
	case "transfer":
		sourceKind = "transfer"
		docRec, docPubID, err = r.buildTransfer(txApp, tenant, entry, block, items, nowUTC)
	default:
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if docRec == nil {
		return false, nil
	}

	if err := writeObservedSave(txApp, tenant, docRec, nil, sourceKind, true); err != nil {
		return false, err
	}
	entry.Set("source_kind", sourceKind)
	entry.Set("source_public_id", docPubID)
	entry.Set("has_source_public_id", true)
	if err := saveObservedDraft(txApp, tenant, entry, "journal_entry"); err != nil {
		return false, fmt.Errorf("link journal entry to %s: %w", sourceKind, err)
	}
	docRec.Set("journal_entry", entry.Id)
	if err := saveObservedDraft(txApp, tenant, docRec, sourceKind); err != nil {
		return false, fmt.Errorf("link %s to journal entry: %w", sourceKind, err)
	}
	return true, nil
}

func (r *quickBooksDocumentReconstructor) resolveContact(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	name string,
	role string,
	create bool,
) (string, error) {
	companyID := tenant.Company.Id
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	cachePrefix := role
	if !create {
		cachePrefix = "match"
	}
	cacheKey := cachePrefix + "|" + strings.ToLower(name)
	if cached, ok := r.contactCache[cacheKey]; ok {
		return cached, nil
	}

	if !create {
		var rows []struct {
			ID string `db:"id"`
		}
		err := txApp.DB().NewQuery(`
			SELECT id
			FROM ` + CollectionContacts + `
			WHERE company = {:company}
			  AND display_name = {:name}
			  AND deleted_at = ''
			ORDER BY is_customer DESC, is_employee DESC, public_id ASC
			LIMIT 1
		`).Bind(dbx.Params{"company": companyID, "name": name}).All(&rows)
		if err != nil {
			return "", fmt.Errorf("match contact %q: %w", name, err)
		}
		if len(rows) == 0 {
			r.contactCache[cacheKey] = ""
			return "", nil
		}
		r.contactCache[cacheKey] = rows[0].ID
		return rows[0].ID, nil
	}

	existing, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && display_name = {:name} && deleted_at = ''",
		dbx.Params{"company": companyID, "name": name},
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("lookup contact %q: %w", name, err)
	}

	if existing == nil {
		pubID, err := NextSequence(txApp, "contacts.public_id")
		if err != nil {
			return "", err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
		if err != nil {
			return "", fmt.Errorf("load contacts collection: %w", err)
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("display_name", runePrefix(name, 255))
		rec.Set("is_customer", role == "customer")
		rec.Set("is_vendor", role == "vendor")
		rec.Set("is_employee", false)
		rec.Set("is_active", true)
		if err := saveObservedDraft(txApp, tenant, rec, "contact"); err != nil {
			return "", fmt.Errorf("auto-create contact %q: %w", name, err)
		}
		r.contactCache[cacheKey] = rec.Id
		return rec.Id, nil
	}

	changed := false
	if role == "customer" && !existing.GetBool("is_customer") {
		existing.Set("is_customer", true)
		changed = true
	} else if role == "vendor" && !existing.GetBool("is_vendor") {
		existing.Set("is_vendor", true)
		changed = true
	}
	if changed {
		if err := saveObservedDraft(txApp, tenant, existing, "contact"); err != nil {
			return "", fmt.Errorf("update contact role %q: %w", name, err)
		}
	}
	r.contactCache[cacheKey] = existing.Id
	return existing.Id, nil
}

func (r *quickBooksDocumentReconstructor) docNo(block quickbooks.JournalTransaction, entry *core.Record, prefix string) string {
	num := strings.TrimSpace(block.Num)
	if num == "" {
		ext := entry.GetString("source_external_id")
		if len(ext) > 10 {
			ext = ext[:10]
		}
		num = prefix + "-" + strings.ToUpper(ext)
	}
	if r.usedNumbers[prefix] == nil {
		r.usedNumbers[prefix] = make(map[string]bool)
	}
	base := num
	for n := 2; r.usedNumbers[prefix][strings.ToLower(num)]; n++ {
		num = fmt.Sprintf("%s-%d", base, n)
	}
	r.usedNumbers[prefix][strings.ToLower(num)] = true
	return runePrefix(num, 120)
}

func (r *quickBooksDocumentReconstructor) buildInvoice(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	contactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	total := sumReconstructDebit(buckets.ar)
	if contactID == "" {
		var err error
		contactID, err = r.resolveContact(txApp, tenant, block.Name, "customer", true)
		if err != nil {
			return nil, 0, err
		}
	}
	if len(buckets.ar) == 0 || contactID == "" || total <= 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "invoices.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionInvoices)
	if err != nil {
		return nil, 0, err
	}
	entryDate := entry.GetString("entry_date")
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("invoice_no", r.docNo(block, entry, "INV"))
	rec.Set("invoice_date", entryDate)
	rec.Set("due_date", entryDate)
	rec.Set("status", "posted")
	rec.Set("subtotal_cents", sumReconstructCredit(buckets.other))
	rec.Set("tax_cents", sumReconstructCredit(buckets.tax))
	rec.Set("total_cents", total)
	rec.Set("amount_paid_cents", int64(0))
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("is_opening_balance", false)
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	if err := writeReconstructedDocLines(txApp, CollectionInvoiceLines, "invoice_lines.public_id", "invoice", tenant.Company.Id, rec.Id, buckets.other, false); err != nil {
		return nil, 0, err
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildCreditMemo(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	contactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	total := sumReconstructCredit(buckets.ar)
	if contactID == "" {
		var err error
		contactID, err = r.resolveContact(txApp, tenant, block.Name, "customer", true)
		if err != nil {
			return nil, 0, err
		}
	}
	if len(buckets.ar) == 0 || contactID == "" || total <= 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "credit_memos.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionCreditMemos)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("credit_memo_no", r.docNo(block, entry, "CM"))
	rec.Set("credit_memo_date", entry.GetString("entry_date"))
	rec.Set("status", "posted")
	rec.Set("subtotal_cents", sumReconstructDebit(buckets.other))
	rec.Set("tax_cents", sumReconstructDebit(buckets.tax))
	rec.Set("total_cents", total)
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	if err := writeReconstructedDocLines(txApp, CollectionCreditMemoLines, "credit_memo_lines.public_id", "credit_memo", tenant.Company.Id, rec.Id, buckets.other, true); err != nil {
		return nil, 0, err
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildReceipt(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	contactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	amount := sumReconstructCredit(buckets.ar)
	if contactID == "" {
		var err error
		contactID, err = r.resolveContact(txApp, tenant, block.Name, "customer", true)
		if err != nil {
			return nil, 0, err
		}
	}
	var depositTo *reconstructedLineItem
	if len(buckets.bank) > 0 {
		depositTo = &buckets.bank[0]
	} else if len(buckets.undeposited) > 0 {
		depositTo = &buckets.undeposited[0]
	} else {
		depositTo = firstReconstructDebit(buckets.other)
	}
	if len(buckets.ar) == 0 || depositTo == nil || contactID == "" || amount <= 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "customer_receipts.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionCustomerReceipts)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("receipt_no", r.docNo(block, entry, "RCPT"))
	rec.Set("receipt_date", entry.GetString("entry_date"))
	rec.Set("deposit_to_account", depositTo.account.RecordID)
	rec.Set("reference", runePrefix(block.Num, 120))
	rec.Set("amount_cents", amount)
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("status", "posted")
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildBill(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	contactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	total := sumReconstructCredit(buckets.ap)
	if contactID == "" {
		var err error
		contactID, err = r.resolveContact(txApp, tenant, block.Name, "vendor", true)
		if err != nil {
			return nil, 0, err
		}
	}
	if len(buckets.ap) == 0 || contactID == "" || total <= 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "bills.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionBills)
	if err != nil {
		return nil, 0, err
	}
	entryDate := entry.GetString("entry_date")
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("bill_type", "vendor")
	rec.Set("bill_no", r.docNo(block, entry, "BILL"))
	rec.Set("vendor_reference", runePrefix(block.Num, 120))
	rec.Set("bill_date", entryDate)
	rec.Set("due_date", entryDate)
	rec.Set("status", "posted")
	rec.Set("subtotal_cents", sumReconstructDebit(buckets.other))
	rec.Set("tax_cents", sumReconstructDebit(buckets.tax))
	rec.Set("total_cents", total)
	rec.Set("amount_paid_cents", int64(0))
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("is_opening_balance", false)
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	if err := writeReconstructedDocLines(txApp, CollectionBillLines, "bill_lines.public_id", "bill", tenant.Company.Id, rec.Id, buckets.other, true); err != nil {
		return nil, 0, err
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildBillPayment(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	contactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	amount := sumReconstructDebit(buckets.ap)
	if contactID == "" {
		var err error
		contactID, err = r.resolveContact(txApp, tenant, block.Name, "vendor", true)
		if err != nil {
			return nil, 0, err
		}
	}
	if len(buckets.ap) == 0 || len(buckets.bank) == 0 || contactID == "" || amount <= 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "bill_payments.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionBillPayments)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("payment_type", "vendor")
	rec.Set("payment_no", r.docNo(block, entry, "BP"))
	rec.Set("payment_date", entry.GetString("entry_date"))
	rec.Set("paid_from_account", buckets.bank[0].account.RecordID)
	rec.Set("reference", runePrefix(block.Num, 120))
	rec.Set("amount_cents", amount)
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("status", "posted")
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildDeposit(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	amount := sumReconstructDebit(buckets.bank)
	bodyLines := make([]reconstructedLineItem, 0, len(buckets.undeposited)+len(buckets.other)+len(buckets.tax)+len(buckets.ar)+len(buckets.ap))
	bodyLines = append(bodyLines, buckets.undeposited...)
	bodyLines = append(bodyLines, buckets.other...)
	bodyLines = append(bodyLines, buckets.tax...)
	bodyLines = append(bodyLines, buckets.ar...)
	bodyLines = append(bodyLines, buckets.ap...)

	if len(buckets.bank) == 0 || amount <= 0 || len(bodyLines) == 0 {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "deposits.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionDeposits)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("bank_account", buckets.bank[0].account.RecordID)
	rec.Set("deposit_no", r.docNo(block, entry, "DEP"))
	rec.Set("deposit_date", entry.GetString("entry_date"))
	rec.Set("amount_cents", amount)
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("status", "posted")
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	linesCol, err := txApp.FindCollectionByNameOrId(CollectionDepositLines)
	if err != nil {
		return nil, 0, err
	}
	for i, item := range bodyLines {
		linePubID, err := NextSequence(txApp, "deposit_lines.public_id")
		if err != nil {
			return nil, 0, err
		}
		lineContactID := item.line.ContactRecordID
		if lineContactID == "" {
			lineContactID, err = r.resolveContact(txApp, tenant, item.line.Name, "customer", true)
			if err != nil {
				return nil, 0, err
			}
		}
		desc := item.line.Memo
		if desc == "" {
			desc = item.line.Name
		}
		lineRec := core.NewRecord(linesCol)
		lineRec.Set("public_id", linePubID)
		lineRec.Set("company", tenant.Company.Id)
		lineRec.Set("deposit", rec.Id)
		lineRec.Set("account", item.account.RecordID)
		if lineContactID != "" {
			lineRec.Set("contact", lineContactID)
		}
		lineRec.Set("description", truncateReplayText(desc, maxLongTextBytes))
		lineRec.Set("amount_cents", item.line.CreditCents)
		lineRec.Set("line_order", i)
		if err := txApp.Save(lineRec); err != nil {
			return nil, 0, err
		}
	}
	return rec, pubID, nil
}

func (r *quickBooksDocumentReconstructor) buildCheque(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	buckets reconstructedBuckets,
	headerContactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	amount := sumReconstructCredit(buckets.bank)
	bodyLines := make([]reconstructedLineItem, 0, len(buckets.other)+len(buckets.tax))
	bodyLines = append(bodyLines, buckets.other...)
	bodyLines = append(bodyLines, buckets.tax...)

	if len(buckets.bank) == 0 || amount <= 0 || len(bodyLines) == 0 {
		return nil, 0, nil
	}

	payeeContactID := block.ContactRecordID
	if payeeContactID == "" {
		var err error
		payeeContactID, err = r.resolveContact(txApp, tenant, block.Name, "customer", false)
		if err != nil {
			return nil, 0, err
		}
	}
	if payeeContactID == "" {
		payeeContactID = headerContactID
	}

	payeeName := strings.TrimSpace(block.Name)
	if payeeName == "" {
		payeeName = "Imported"
	}

	pubID, err := NextSequence(txApp, "cheques.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionCheques)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("bank_account", buckets.bank[0].account.RecordID)
	rec.Set("cheque_no", r.docNo(block, entry, "CHQ"))
	rec.Set("cheque_date", entry.GetString("entry_date"))
	if payeeContactID != "" {
		rec.Set("payee_contact", payeeContactID)
	}
	rec.Set("payee_name", runePrefix(payeeName, 255))
	rec.Set("amount_cents", amount)
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("status", "posted")
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	linesCol, err := txApp.FindCollectionByNameOrId(CollectionChequeLines)
	if err != nil {
		return nil, 0, err
	}
	for i, item := range bodyLines {
		linePubID, err := NextSequence(txApp, "cheque_lines.public_id")
		if err != nil {
			return nil, 0, err
		}
		desc := item.line.Memo
		if desc == "" {
			desc = item.line.Name
		}
		lineRec := core.NewRecord(linesCol)
		lineRec.Set("public_id", linePubID)
		lineRec.Set("company", tenant.Company.Id)
		lineRec.Set("cheque", rec.Id)
		lineRec.Set("account", item.account.RecordID)
		lineRec.Set("description", truncateReplayText(desc, maxLongTextBytes))
		lineRec.Set("amount_cents", item.line.DebitCents)
		lineRec.Set("tax_cents", int64(0))
		lineRec.Set("line_order", i)
		if err := txApp.Save(lineRec); err != nil {
			return nil, 0, err
		}
	}
	return rec, pubID, nil
}

func writeReconstructedDocLines(
	txApp core.App,
	collectionName string,
	seqScope string,
	parentField string,
	companyID string,
	parentID string,
	items []reconstructedLineItem,
	useDebit bool,
) error {
	col, err := txApp.FindCollectionByNameOrId(collectionName)
	if err != nil {
		return err
	}
	for i, item := range items {
		pubID, err := NextSequence(txApp, seqScope)
		if err != nil {
			return err
		}
		amt := item.line.CreditCents
		if useDebit {
			amt = item.line.DebitCents
		}
		desc := item.line.Memo
		if desc == "" {
			desc = item.line.Name
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set(parentField, parentID)
		rec.Set("account", item.account.RecordID)
		rec.Set("description", truncateReplayText(desc, maxLongTextBytes))
		rec.Set("quantity", "1.0000")
		rec.Set("unit_price_cents", amt)
		rec.Set("line_subtotal_cents", amt)
		rec.Set("line_tax_cents", int64(0))
		rec.Set("line_total_cents", amt)
		rec.Set("line_order", i)
		if err := txApp.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

// applyQuickBooksPaymentsFIFO mirrors GeneralLedgerReplayImporter::applyPaymentsFifo,
// applying reconstructed customer receipts to invoices and bill payments to bills
// oldest-first per contact.
func (s *Service) applyQuickBooksPaymentsFIFO(ctx context.Context, companyID string) error {
	if err := s.applyFIFOSet(ctx, companyID, fifoSetSpec{
		paymentCollection: CollectionCustomerReceipts,
		paymentDateCol:    "receipt_date",
		targetCollection:  CollectionInvoices,
		targetDateCol:     "invoice_date",
		appCollection:     CollectionReceiptApplications,
		appSeqScope:       "receipt_applications.public_id",
		paymentFK:         "customer_receipt",
		targetFK:          "invoice",
	}); err != nil {
		return err
	}
	return s.applyFIFOSet(ctx, companyID, fifoSetSpec{
		paymentCollection: CollectionBillPayments,
		paymentDateCol:    "payment_date",
		targetCollection:  CollectionBills,
		targetDateCol:     "bill_date",
		appCollection:     CollectionBillPaymentApplications,
		appSeqScope:       "bill_payment_applications.public_id",
		paymentFK:         "bill_payment",
		targetFK:          "bill",
	})
}

type fifoSetSpec struct {
	paymentCollection string
	paymentDateCol    string
	targetCollection  string
	targetDateCol     string
	appCollection     string
	appSeqScope       string
	paymentFK         string
	targetFK          string
}

func (s *Service) applyFIFOSet(ctx context.Context, companyID string, spec fifoSetSpec) error {
	var contactRows []struct {
		ContactID string `db:"contact"`
	}
	query := s.app.DB().NewQuery(fmt.Sprintf(`
		SELECT DISTINCT p.contact AS contact
		FROM %s p
		INNER JOIN %s je ON je.id = p.journal_entry
		WHERE p.company = {:company}
		  AND p.deleted_at = ''
		  AND je.source_external_id != ''
		  AND p.contact != ''
	`, spec.paymentCollection, CollectionJournalEntries)).Bind(dbx.Params{"company": companyID})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	if err := query.All(&contactRows); err != nil {
		return fmt.Errorf("find FIFO contacts for %s: %w", spec.paymentCollection, err)
	}

	for _, cRow := range contactRows {
		contactID := cRow.ContactID
		if err := s.app.RunInTransaction(func(txApp core.App) error {
			var payments []struct {
				ID          string `db:"id"`
				AmountCents int64  `db:"amount_cents"`
			}
			if err := txApp.DB().NewQuery(fmt.Sprintf(`
				SELECT id, CAST(amount_cents AS INTEGER) AS amount_cents
				FROM %s
				WHERE company = {:company}
				  AND contact = {:contact}
				  AND deleted_at = ''
				  AND CAST(amount_cents AS INTEGER) > 0
				ORDER BY %s ASC, CAST(public_id AS INTEGER) ASC
			`, spec.paymentCollection, spec.paymentDateCol)).Bind(dbx.Params{
				"company": companyID,
				"contact": contactID,
			}).All(&payments); err != nil {
				return err
			}

			var targets []struct {
				ID              string `db:"id"`
				TotalCents      int64  `db:"total_cents"`
				AmountPaidCents int64  `db:"amount_paid_cents"`
				ReconciledCents int64  `db:"reconciled_cents"`
			}
			if err := txApp.DB().NewQuery(fmt.Sprintf(`
				SELECT id, CAST(total_cents AS INTEGER) AS total_cents, CAST(amount_paid_cents AS INTEGER) AS amount_paid_cents,
				       CAST(reconciled_cents AS INTEGER) AS reconciled_cents
				FROM %s
				WHERE company = {:company}
				  AND contact = {:contact}
				  AND deleted_at = ''
				ORDER BY %s ASC, CAST(public_id AS INTEGER) ASC
			`, spec.targetCollection, spec.targetDateCol)).Bind(dbx.Params{
				"company": companyID,
				"contact": contactID,
			}).All(&targets); err != nil {
				return err
			}

			if len(payments) == 0 || len(targets) == 0 {
				return nil
			}

			appCol, err := txApp.FindCollectionByNameOrId(spec.appCollection)
			if err != nil {
				return err
			}

			cursor := 0
			for _, payment := range payments {
				// Skip payments that already have applications (safe on re-run).
				var alreadyApplied int64
				if err := txApp.DB().NewQuery(fmt.Sprintf(`
					SELECT COALESCE(SUM(CAST(amount_cents AS INTEGER)), 0)
					FROM %s
					WHERE %s = {:payment}
				`, spec.appCollection, spec.paymentFK)).Bind(dbx.Params{"payment": payment.ID}).Row(&alreadyApplied); err != nil {
					return err
				}
				remaining := payment.AmountCents - alreadyApplied
				for remaining > 0 && cursor < len(targets) {
					target := &targets[cursor]
					open := target.TotalCents - target.AmountPaidCents - target.ReconciledCents
					if open <= 0 {
						cursor++
						continue
					}
					applied := min(remaining, open)
					pubID, err := NextSequence(txApp, spec.appSeqScope)
					if err != nil {
						return err
					}
					appRec := core.NewRecord(appCol)
					appRec.Set("public_id", pubID)
					appRec.Set("company", companyID)
					appRec.Set(spec.paymentFK, payment.ID)
					appRec.Set(spec.targetFK, target.ID)
					appRec.Set("amount_cents", applied)
					if err := txApp.Save(appRec); err != nil {
						return err
					}

					newPaid := target.AmountPaidCents + applied
					targetRec, err := txApp.FindRecordById(spec.targetCollection, target.ID)
					if err != nil {
						return err
					}
					targetRec.Set("amount_paid_cents", newPaid)
					updateSettlementStatus(targetRec)
					if err := txApp.Save(targetRec); err != nil {
						return err
					}

					target.AmountPaidCents = newPaid
					remaining -= applied
					if open == applied {
						cursor++
					}
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("apply FIFO %s for contact %s: %w", spec.paymentCollection, contactID, err)
		}
	}
	return nil
}

// BackfillQuickBooksControlContacts mirrors App\Services\Migration\ContactLinkBackfiller::backfill.
// It populates untagged journal_lines.contact values on AR/AP control-account lines from their
// linked source document's contact without overwriting existing contact links. Idempotent.
func (s *Service) BackfillQuickBooksControlContacts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) (int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}

	var updated int64
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
		if err != nil {
			return err
		}

		specs := []struct {
			sourceKind string
			subtype    string
			table      string
		}{
			{"invoice", string(quickbooks.SubtypeAccountsReceivable), CollectionInvoices},
			{"customer_receipt", string(quickbooks.SubtypeAccountsReceivable), CollectionCustomerReceipts},
			{"credit_memo", string(quickbooks.SubtypeAccountsReceivable), CollectionCreditMemos},
			{"bill", string(quickbooks.SubtypeAccountsPayable), CollectionBills},
			{"bill_payment", string(quickbooks.SubtypeAccountsPayable), CollectionBillPayments},
		}

		for _, sp := range specs {
			res, err := txApp.DB().NewQuery(fmt.Sprintf(`
				UPDATE %s
				SET contact = (
					SELECT d.contact
					FROM %s je
					INNER JOIN %s d ON d.company = je.company AND d.public_id = je.source_public_id
					WHERE je.id = %s.journal_entry
					  AND (d.deleted_at = '' OR d.deleted_at IS NULL)
					LIMIT 1
				)
				WHERE company = {:company}
				  AND contact = ''
				  AND account IN (
					SELECT id FROM %s
					WHERE company = {:company} AND subtype = {:subtype}
				  )
				  AND journal_entry IN (
					SELECT je.id
					FROM %s je
					INNER JOIN %s d ON d.company = je.company AND d.public_id = je.source_public_id
					WHERE je.company = {:company}
					  AND je.source_kind = {:source_kind}
					  AND je.has_source_public_id = true
					  AND d.contact != ''
					  AND (d.deleted_at = '' OR d.deleted_at IS NULL)
				  )
			`, CollectionJournalLines, CollectionJournalEntries, sp.table, CollectionJournalLines, CollectionAccounts, CollectionJournalEntries, sp.table)).Bind(dbx.Params{
				"company":     tenant.Company.Id,
				"subtype":     sp.subtype,
				"source_kind": sp.sourceKind,
			}).Execute()
			if err != nil {
				return fmt.Errorf("backfill control contacts for %s: %w", sp.sourceKind, err)
			}
			n, _ := res.RowsAffected()
			updated += n
		}
		now := time.Now().UTC()
		for _, domain := range []reconciliationDomain{invoiceReconciliation, billReconciliation} {
			if _, err := domain.reconcileInTx(ctx, txApp, tenant, "", 0, now, true); err != nil {
				return err
			}
			if _, err := domain.reconcileInTx(ctx, txApp, tenant, "", 0, now, false); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}

// deleteReconstructedDocumentsInTx mirrors QuickBooksMigrationService::deleteReconstructedDocuments.
// Removes only documents (and their lines and applications) linked to replay-owned journal entries
// (source_external_id != ”), preserving independent open invoices and open bills.
func deleteReconstructedDocumentsInTx(txApp core.App, companyID string) error {
	specs := []struct {
		docTable  string
		lineTable string
		lineFK    string
		appTable  string
		appFK     string
	}{
		{CollectionInvoices, CollectionInvoiceLines, "invoice", CollectionReceiptApplications, "invoice"},
		{CollectionCreditMemos, CollectionCreditMemoLines, "credit_memo", "", ""},
		{CollectionCustomerReceipts, "", "", CollectionReceiptApplications, "customer_receipt"},
		{CollectionBills, CollectionBillLines, "bill", CollectionBillPaymentApplications, "bill"},
		{CollectionBillPayments, "", "", CollectionBillPaymentApplications, "bill_payment"},
		{CollectionDeposits, CollectionDepositLines, "deposit", "", ""},
		{CollectionCheques, CollectionChequeLines, "cheque", "", ""},
	}

	importedSubquery := fmt.Sprintf(
		"SELECT id FROM %s WHERE company = {:company} AND source_external_id != ''",
		CollectionJournalEntries,
	)

	for _, sp := range specs {
		docSubquery := fmt.Sprintf(
			"SELECT id FROM %s WHERE company = {:company} AND journal_entry IN (%s)",
			sp.docTable, importedSubquery,
		)
		if sp.lineTable != "" {
			if _, err := txApp.DB().NewQuery(fmt.Sprintf(
				"DELETE FROM %s WHERE %s IN (%s)",
				sp.lineTable, sp.lineFK, docSubquery,
			)).Bind(dbx.Params{"company": companyID}).Execute(); err != nil {
				return fmt.Errorf("delete reconstructed %s: %w", sp.lineTable, err)
			}
		}
		if sp.appTable != "" {
			if _, err := txApp.DB().NewQuery(fmt.Sprintf(
				"DELETE FROM %s WHERE %s IN (%s)",
				sp.appTable, sp.appFK, docSubquery,
			)).Bind(dbx.Params{"company": companyID}).Execute(); err != nil {
				return fmt.Errorf("delete reconstructed %s: %w", sp.appTable, err)
			}
		}
		if _, err := txApp.DB().NewQuery(fmt.Sprintf(
			"DELETE FROM %s WHERE company = {:company} AND journal_entry IN (%s)",
			sp.docTable, importedSubquery,
		)).Bind(dbx.Params{"company": companyID}).Execute(); err != nil {
			return fmt.Errorf("delete reconstructed %s: %w", sp.docTable, err)
		}
	}
	return nil
}

func loadCompanyContactRecordIDsByName(ctx context.Context, txApp core.App, companyID string) (map[string]string, error) {
	var rows []struct {
		ID          string `db:"id"`
		DisplayName string `db:"display_name"`
	}
	query := txApp.DB().NewQuery(`
		SELECT id, display_name
		FROM ` + CollectionContacts + `
		WHERE company = {:company}
		  AND deleted_at = ''
		ORDER BY public_id ASC, id ASC
	`).Bind(dbx.Params{"company": companyID})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, fmt.Errorf("load company contacts for replay: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		if name := strings.TrimSpace(r.DisplayName); name != "" {
			out[strings.ToLower(name)] = r.ID
		}
	}
	return out, nil
}
