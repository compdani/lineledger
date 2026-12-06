package ledger

import (
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// reconstructBackupCategory names the document kinds that only the backup
// import rebuilds. A Credit Card Credit stays a journal entry: an expense
// must total more than zero.
func reconstructBackupCategory(txnType string) string {
	switch strings.ToLower(strings.TrimSpace(txnType)) {
	case "credit card charge":
		return "expense"
	case "funds transfer":
		return "transfer"
	default:
		return ""
	}
}

// buildExpense rebuilds a card charge paid from one bank or credit card
// account. Every other line becomes an expense line, so the lines add up to
// the amount paid. Anything else stays a journal entry.
func (r *quickBooksDocumentReconstructor) buildExpense(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	items []reconstructedLineItem,
	headerContactID string,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	payment := -1
	for i, item := range items {
		subtype := item.account.Subtype
		if (subtype == string(quickbooks.SubtypeCreditCard) || subtype == string(quickbooks.SubtypeBank)) &&
			item.line.CreditCents > 0 && item.line.DebitCents == 0 {
			if payment >= 0 {
				return nil, 0, nil
			}
			payment = i
		}
	}
	if payment < 0 {
		return nil, 0, nil
	}
	amount := items[payment].line.CreditCents
	var bodyTotal int64
	body := make([]reconstructedLineItem, 0, len(items)-1)
	for i, item := range items {
		if i == payment {
			continue
		}
		net, err := subInt64Checked(item.line.DebitCents, item.line.CreditCents)
		if err != nil {
			return nil, 0, nil
		}
		if net == 0 {
			continue
		}
		if bodyTotal, err = addInt64Checked(bodyTotal, net); err != nil {
			return nil, 0, nil
		}
		body = append(body, item)
	}
	if amount <= 0 || len(body) == 0 || bodyTotal != amount {
		return nil, 0, nil
	}

	payeeContactID := block.ContactRecordID
	if payeeContactID == "" {
		payeeContactID = headerContactID
	}
	payeeName := strings.TrimSpace(block.Name)
	if payeeName == "" {
		payeeName = "Imported"
	}
	pubID, err := NextSequence(txApp, "expenses.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionExpenses)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("payment_account", items[payment].account.RecordID)
	rec.Set("reference", runePrefix(strings.TrimSpace(block.Num), 120))
	rec.Set("expense_date", entry.GetString("entry_date"))
	if payeeContactID != "" {
		rec.Set("payee_contact", payeeContactID)
	}
	rec.Set("payee_name", runePrefix(payeeName, 255))
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("amount_cents", amount)
	rec.Set("currency_code", "")
	rec.Set("fx_rate", "")
	rec.Set("has_home_amount_cents", false)
	rec.Set("home_amount_cents", int64(0))
	rec.Set("status", "posted")
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, 0, err
	}

	linesCol, err := txApp.FindCollectionByNameOrId(CollectionExpenseLines)
	if err != nil {
		return nil, 0, err
	}
	for i, item := range body {
		linePubID, err := NextSequence(txApp, "expense_lines.public_id")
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
		lineRec.Set("expense", rec.Id)
		lineRec.Set("account", item.account.RecordID)
		lineRec.Set("description", truncateReplayText(desc, maxLongTextBytes))
		lineRec.Set("amount_cents", item.line.DebitCents-item.line.CreditCents)
		lineRec.Set("tax_cents", int64(0))
		lineRec.Set("line_order", i)
		if err := txApp.Save(lineRec); err != nil {
			return nil, 0, err
		}
	}
	return rec, pubID, nil
}

// buildTransfer rebuilds a funds transfer between two accounts that can take
// part in transfers, in the company's home currency. Anything else stays a
// journal entry.
func (r *quickBooksDocumentReconstructor) buildTransfer(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entry *core.Record,
	block quickbooks.JournalTransaction,
	items []reconstructedLineItem,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	var from, to *reconstructedLineItem
	for i := range items {
		item := &items[i]
		switch {
		case item.line.DebitCents == 0 && item.line.CreditCents == 0:
		case item.line.CreditCents > 0 && item.line.DebitCents == 0 && from == nil:
			from = item
		case item.line.DebitCents > 0 && item.line.CreditCents == 0 && to == nil:
			to = item
		default:
			return nil, 0, nil
		}
	}
	if from == nil || to == nil || from.line.CreditCents != to.line.DebitCents || from.account.RecordID == to.account.RecordID {
		return nil, 0, nil
	}
	fromAcc, err := txApp.FindRecordById(CollectionAccounts, from.account.RecordID)
	if err != nil {
		return nil, 0, err
	}
	toAcc, err := txApp.FindRecordById(CollectionAccounts, to.account.RecordID)
	if err != nil {
		return nil, 0, err
	}
	if !isTransferAccount(fromAcc) || !isTransferAccount(toAcc) ||
		!isCompanyHomeCurrency(tenant.Company, effectiveAccountCurrency(tenant.Company, fromAcc)) ||
		!isCompanyHomeCurrency(tenant.Company, effectiveAccountCurrency(tenant.Company, toAcc)) {
		return nil, 0, nil
	}

	pubID, err := NextSequence(txApp, "transfers.public_id")
	if err != nil {
		return nil, 0, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionTransfers)
	if err != nil {
		return nil, 0, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("from_account", fromAcc.Id)
	rec.Set("to_account", toAcc.Id)
	rec.Set("transfer_no", runePrefix(r.docNo(block, entry, "XFR"), 40)) // The column holds 40 characters.
	rec.Set("transfer_date", entry.GetString("entry_date"))
	rec.Set("memo", truncateReplayText(block.Memo, maxLongTextBytes))
	rec.Set("from_amount_cents", from.line.CreditCents)
	rec.Set("to_amount_cents", to.line.DebitCents)
	rec.Set("from_currency_code", "")
	rec.Set("to_currency_code", "")
	rec.Set("from_fx_rate", "")
	rec.Set("to_fx_rate", "")
	rec.Set("has_home_amount_cents", false)
	rec.Set("home_amount_cents", int64(0))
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
