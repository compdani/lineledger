package backup

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"time"
)

// ErrMAUIHistoryLimit reports a backup with more split records than the
// decoder holds in memory. The history is then not read at all.
var ErrMAUIHistoryLimit = errors.New("quickbooks backup has too many transaction lines to read")

// MAUITransactionHistory is every transaction a MAUI backup holds, with all
// of its lines. Accounts and names stay as backup IDs. The import maps them
// to the accounts and contacts restored from the same backup.
type MAUITransactionHistory struct {
	Accounts     []MAUIAccount                 `json:"-"`
	Contacts     map[uint32]MAUIContactPreview `json:"-"`
	Transactions []MAUITransaction             `json:"transactions"`
	// Unreadable lists transactions whose lines could not all be decoded.
	// They are listed for manual entry rather than imported in part.
	Unreadable []MAUIUnreadableTransaction `json:"unreadable,omitempty"`
}

type MAUITransaction struct {
	GroupID uint32 `json:"group_id"`
	// JournalNumber is the Trans # on the QuickBooks Journal report. It is
	// empty when no single document header agrees with the group.
	JournalNumber string `json:"journal_number,omitempty"`
	Date          string `json:"date"`
	// KindCode is the raw document kind. DocumentType is its Journal label,
	// empty for kinds without a verified label.
	KindCode       uint16                `json:"kind_code,omitempty"`
	DocumentType   string                `json:"document_type,omitempty"`
	Reference      string                `json:"reference,omitempty"`
	Memo           string                `json:"memo,omitempty"`
	Settlement     string                `json:"settlement,omitempty"`
	Classification string                `json:"classification"`
	Lines          []MAUITransactionLine `json:"lines"`
}

// MAUITransactionLine is one split. The first line is the document head, for
// example the bank line of a check. Lines without an account carry no amount
// in the ledger.
type MAUITransactionLine struct {
	SplitID   uint32 `json:"split_id"`
	AccountID uint16 `json:"account_id,omitempty"`
	ContactID uint16 `json:"contact_id,omitempty"`
	Cents     int64  `json:"cents"`
	Reference string `json:"reference,omitempty"`
	Memo      string `json:"memo,omitempty"`
	DueDate   string `json:"due_date,omitempty"`
}

type MAUIUnreadableTransaction struct {
	GroupID uint32 `json:"group_id"`
	Date    string `json:"date,omitempty"`
	Lines   int    `json:"lines"`
	Reason  string `json:"reason"`
}

const (
	MAUIUnreadableInvalidLine = "invalid_line"
	MAUIUnreadableBrokenChain = "broken_chain"
)

// ReadMAUITransactions reads the chart, the directory and every transaction
// from the expanded QBW in one bounded pass.
func ReadMAUITransactions(ctx context.Context, src io.Reader, maxBytes int64) (MAUITransactionHistory, error) {
	var probe mauiInspectionProbe
	accounts, err := readMAUIAccounts(ctx, src, maxBytes, &probe)
	if err != nil {
		return MAUITransactionHistory{}, err
	}
	return mauiHistory(ctx, &probe, accounts)
}

func mauiHistory(ctx context.Context, probe *mauiInspectionProbe, accounts []MAUIAccount) (MAUITransactionHistory, error) {
	history := MAUITransactionHistory{Accounts: accounts}
	_, history.Contacts = probe.directory.preview()
	journal := &probe.journal
	journal.joinSplitFragments()
	if journal.preview.Splits.Limited {
		return MAUITransactionHistory{}, ErrMAUIHistoryLimit
	}
	byID := make(map[uint32]MAUIAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	documents := journal.documentIndex()
	matched := make(map[uint32]bool)
	unknownKinds := 0
	for _, id := range slices.Sorted(maps.Keys(journal.groups)) {
		if err := ctx.Err(); err != nil {
			return MAUITransactionHistory{}, err
		}
		group := journal.groups[id]
		if id == ^uint32(0) {
			continue
		}
		head := journal.splits[id+1]
		date := ""
		if day, ok := mauiDate(head.date); ok && head.group == id {
			date = day.Format(time.DateOnly)
		}
		if group.invalid {
			history.Unreadable = append(history.Unreadable, MAUIUnreadableTransaction{GroupID: id, Date: date, Lines: group.count, Reason: MAUIUnreadableInvalidLine})
			continue
		}
		lines, ok := journal.chain(id, group.count)
		if !ok {
			history.Unreadable = append(history.Unreadable, MAUIUnreadableTransaction{GroupID: id, Date: date, Lines: group.count, Reason: MAUIUnreadableBrokenChain})
			continue
		}
		var labels MAUIJournalGroup
		labels.ID = id
		journal.decorateDocument(&labels, head, documents, matched, &unknownKinds)
		txn := MAUITransaction{
			GroupID:        id,
			JournalNumber:  labels.JournalNumber,
			Date:           date,
			DocumentType:   labels.DocumentType,
			Reference:      head.Reference,
			Memo:           head.Memo,
			Settlement:     labels.Settlement,
			Classification: mauiClassify(lines, byID),
			Lines:          make([]MAUITransactionLine, len(lines)),
		}
		if kind, ok := decodeMAUIDocumentKind(head.kindSuffix); ok && len(head.kindSuffix) > 0 {
			txn.KindCode = uint16(kind)
		}
		for i, split := range lines {
			line := MAUITransactionLine{
				SplitID:   split.ID,
				AccountID: split.AccountID,
				ContactID: split.party,
				Reference: split.Reference,
				Memo:      split.Memo,
				DueDate:   split.DueDate,
			}
			if split.Cents != nil {
				line.Cents = *split.Cents
			}
			txn.Lines[i] = line
		}
		history.Transactions = append(history.Transactions, txn)
	}
	return history, ctx.Err()
}

// chain follows a group's split chain from its head. It reports false when a
// split is missing, belongs elsewhere, has another date, or the chain does not
// end after exactly count splits.
func (p *mauiJournalProbe) chain(id uint32, count int) ([]mauiSplit, bool) {
	date := p.splits[id+1].date
	next := id + 1
	lines := make([]mauiSplit, 0, count)
	for range count {
		split, present := p.splits[next]
		if !present || split.group != id || split.date != date {
			return nil, false
		}
		lines = append(lines, split)
		next = split.next
	}
	return lines, next == 0
}

// mauiClassify matches walkGroup: nonposting when any line uses a nonposting
// account, a posting candidate when every account is known and the amounts
// net to zero with at least one nonzero amount, and unresolved otherwise.
func mauiClassify(lines []mauiSplit, accounts map[uint32]MAUIAccount) string {
	nonposting, unknown, hasAmount := false, false, false
	var net int64
	for _, split := range lines {
		if split.AccountID == 0 {
			continue
		}
		nativeType := ""
		if account, found := accounts[uint32(split.AccountID)]; found {
			nativeType = account.NativeType()
		}
		nonposting = nonposting || nativeType == "NONPOSTING"
		unknown = unknown || nativeType == ""
		if split.Cents != nil {
			hasAmount = hasAmount || *split.Cents != 0
			net += *split.Cents
		}
	}
	switch {
	case nonposting:
		return "nonposting"
	case hasAmount && !unknown && net == 0:
		return "posting_candidate"
	default:
		return "unresolved"
	}
}
