package ledger

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// Reasons a backup transaction is listed for manual entry instead of imported.
const (
	QuickBooksBackupUnresolvedUnreadable  = "unreadable"
	QuickBooksBackupUnresolvedAccountsGap = "account_not_restored"
)

// QuickBooksBackupUnresolvedTransaction is a backup transaction the import
// leaves out, with enough detail to enter it by hand.
type QuickBooksBackupUnresolvedTransaction struct {
	Trans       string   `json:"trans,omitempty"`
	Date        string   `json:"date,omitempty"`
	Type        string   `json:"type,omitempty"`
	Num         string   `json:"num,omitempty"`
	Name        string   `json:"name,omitempty"`
	Lines       int      `json:"lines"`
	AmountCents int64    `json:"amount_cents"`
	Reason      string   `json:"reason"`
	Accounts    []string `json:"accounts,omitempty"`
}

// quickBooksBackupReplay is the staged history mapped onto the company: each
// line names the restored account and contact exactly.
type quickBooksBackupReplay struct {
	Transactions []quickbooks.JournalTransaction
	Unresolved   []QuickBooksBackupUnresolvedTransaction
	// Nonposting counts estimates, purchase orders and other records that
	// never reach the ledger. QuickBooks leaves them out of the Journal too.
	Nonposting int
	// UnlinkedNames counts backup names on importable transactions that
	// were not restored in the directory step. Their lines import without a
	// contact.
	UnlinkedNames int
}

// planQuickBooksBackupReplay maps the staged history onto the accounts and
// contacts restored from the same backup. An account restored from the
// backup is used wherever it now sits; one the restore reused, such as a
// built-in Accounts Receivable, is found by its unique name path. A
// transaction with any other account is listed, never imported in part.
func planQuickBooksBackupReplay(ctx context.Context, tx core.App, companyID string, stage quickBooksBackupStage, history *quickBooksBackupHistory) (quickBooksBackupReplay, error) {
	var plan quickBooksBackupReplay
	accounts, err := mapQuickBooksBackupAccounts(ctx, tx, companyID, stage)
	if err != nil {
		return plan, err
	}
	contacts, err := mapQuickBooksBackupContacts(ctx, tx, companyID, stage.SourceSHA256)
	if err != nil {
		return plan, err
	}
	paths := make(map[uint32]string, len(stage.Accounts))
	for _, row := range quickBooksBackupChartRows(stage.Accounts) {
		paths[row.ID] = row.Path
	}
	names := make(map[uint32]string)
	if stage.Directory != nil {
		for _, contact := range stage.Directory.Contacts {
			names[contact.ID] = contact.Name
		}
	}
	accountLabel := func(id uint16) string {
		if path := paths[uint32(id)]; path != "" {
			return path
		}
		return "Backup account " + strconv.Itoa(int(id))
	}
	partyName := func(id uint16) (name, recordID string) {
		if id == 0 {
			return "", ""
		}
		if linked, ok := contacts[uint32(id)]; ok {
			return linked.name, linked.recordID
		}
		return names[uint32(id)], ""
	}
	keyPrefix := "qbb:" + stage.SourceSHA256[:min(16, len(stage.SourceSHA256))] + ":"

	unlinked := make(map[uint16]bool)
	for _, txn := range history.Transactions {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		if txn.Classification == "nonposting" {
			plan.Nonposting++
			continue
		}
		trans := txn.JournalNumber
		key := keyPrefix + trans
		if trans == "" {
			key = keyPrefix + "g" + strconv.FormatUint(uint64(txn.GroupID), 10)
		}
		block := quickbooks.JournalTransaction{
			Key: key, Type: txn.DocumentType, Num: strings.TrimSpace(txn.Reference), Date: txn.Date,
			Memo: strings.TrimSpace(txn.Memo),
		}
		if block.Type == "" && txn.KindCode != 0 {
			block.Type = fmt.Sprintf("QuickBooks kind %d", txn.KindCode)
		}
		var missing []string
		var debits int64
		var parties []uint16
		for _, line := range txn.Lines {
			if line.ContactID != 0 && block.Name == "" {
				block.Name, block.ContactRecordID = partyName(line.ContactID)
			}
			if line.AccountID == 0 {
				continue
			}
			out := quickbooks.JournalLine{Account: accountLabel(line.AccountID), Memo: strings.TrimSpace(line.Memo)}
			out.AccountRecordID = accounts[uint32(line.AccountID)]
			if out.AccountRecordID == "" && !slices.Contains(missing, out.Account) {
				missing = append(missing, out.Account)
			}
			if line.Cents >= 0 {
				out.DebitCents = line.Cents
				debits += line.Cents
			} else {
				out.CreditCents = -line.Cents
			}
			if line.ContactID != 0 {
				out.Name, out.ContactRecordID = partyName(line.ContactID)
				parties = append(parties, line.ContactID)
			}
			block.Lines = append(block.Lines, out)
		}
		if len(missing) > 0 {
			plan.Unresolved = append(plan.Unresolved, QuickBooksBackupUnresolvedTransaction{
				Trans: trans, Date: txn.Date, Type: block.Type, Num: block.Num, Name: block.Name,
				Lines: len(block.Lines), AmountCents: debits, Reason: QuickBooksBackupUnresolvedAccountsGap, Accounts: missing,
			})
			continue
		}
		for _, party := range parties {
			if _, linked := contacts[uint32(party)]; !linked {
				unlinked[party] = true
			}
		}
		plan.Transactions = append(plan.Transactions, block)
	}
	for _, txn := range history.Unreadable {
		plan.Unresolved = append(plan.Unresolved, QuickBooksBackupUnresolvedTransaction{
			Date: txn.Date, Lines: txn.Lines, Reason: QuickBooksBackupUnresolvedUnreadable,
		})
	}
	plan.UnlinkedNames = len(unlinked)
	return plan, nil
}

// mapQuickBooksBackupAccounts returns the company account record for each
// staged backup account that the restore created or reused.
func mapQuickBooksBackupAccounts(ctx context.Context, tx core.App, companyID string, stage quickBooksBackupStage) (map[uint32]string, error) {
	existing, err := loadCompanyChartAccounts(ctx, tx, companyID)
	if err != nil {
		return nil, err
	}
	active := make([]chartAccountSnapshot, 0, len(existing))
	live := make(map[string]bool, len(existing))
	for _, acc := range existing {
		if strings.TrimSpace(acc.DeletedAt) == "" {
			active = append(active, acc)
			live[acc.RecordID] = true
		}
	}
	byPath := make(map[string]string, len(active))
	ambiguous := make(map[string]bool)
	for recordID, path := range accountDisplayPaths(active) {
		key := strings.ToLower(path)
		if _, seen := byPath[key]; seen {
			ambiguous[key] = true
		}
		byPath[key] = recordID
	}

	var links []struct {
		SourceID uint32 `db:"source_id"`
		RecordID string `db:"resource_id"`
	}
	err = tx.DB().NewQuery(`
		SELECT json_extract(payload, '$.quickbooks_backup.id') AS source_id, resource_id
		FROM ` + CollectionAuditRows + `
		WHERE company = {:company} AND action = {:action}
		  AND json_extract(payload, '$.quickbooks_backup.sha256') = {:hash}
	`).Bind(dbx.Params{"company": companyID, "action": auditActionAccountCreated, "hash": stage.SourceSHA256}).WithContext(ctx).All(&links)
	if err != nil {
		return nil, err
	}
	created := make(map[uint32]string, len(links))
	for _, link := range links {
		created[link.SourceID] = link.RecordID
	}

	out := make(map[uint32]string, len(stage.Accounts))
	for _, row := range quickBooksBackupChartRows(stage.Accounts) {
		if recordID, ok := created[row.ID]; ok {
			if live[recordID] {
				out[row.ID] = recordID
			}
			continue
		}
		key := strings.ToLower(row.Path)
		if recordID, ok := byPath[key]; ok && !ambiguous[key] {
			out[row.ID] = recordID
		}
	}
	return out, nil
}

type quickBooksBackupContact struct {
	recordID, name string
}

// mapQuickBooksBackupContacts returns the contact linked to each backup name
// by the directory step for the same backup. A name linked to two different
// contacts is left out.
func mapQuickBooksBackupContacts(ctx context.Context, tx core.App, companyID, sourceHash string) (map[uint32]quickBooksBackupContact, error) {
	var rows []struct {
		SourceID uint32 `db:"source_id"`
		RecordID string `db:"record_id"`
		Name     string `db:"display_name"`
	}
	err := tx.DB().NewQuery(`
		SELECT json_extract(a.payload, '$.source_id') AS source_id, c.id AS record_id, c.display_name
		FROM ` + CollectionAuditRows + ` AS a
		INNER JOIN ` + CollectionContacts + ` AS c ON c.id = a.resource_id AND c.company = a.company AND c.deleted_at = ''
		WHERE a.company = {:company} AND a.action = {:action} AND a.resource_type = 'contact'
		  AND json_extract(a.payload, '$.sha256') = {:hash}
	`).Bind(dbx.Params{"company": companyID, "action": auditActionBackupDirectoryLinked, "hash": sourceHash}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	out := make(map[uint32]quickBooksBackupContact, len(rows))
	conflict := make(map[uint32]bool)
	for _, row := range rows {
		if prior, ok := out[row.SourceID]; ok && prior.recordID != row.RecordID {
			conflict[row.SourceID] = true
		}
		out[row.SourceID] = quickBooksBackupContact{recordID: row.RecordID, name: row.Name}
	}
	for id := range conflict {
		delete(out, id)
	}
	return out, nil
}

// quickBooksBackupReplaySource adapts a plan to the replay pipeline.
func quickBooksBackupReplaySource(plan quickBooksBackupReplay) QuickBooksReplaySource {
	return func() (QuickBooksTransactionStream, error) {
		return &QuickBooksTransactionSliceStream{Items: plan.Transactions}, nil
	}
}

// quickBooksBackupReplayFormat is the source_format of a backup replay job.
const quickBooksBackupReplayFormat = "qbb"

// maxQuickBooksBackupUnresolved bounds the list kept in the job result. The
// count still covers every transaction left out.
const maxQuickBooksBackupUnresolved = 2000

// QuickBooksBackupReplaySummary reports what a backup import left out.
type QuickBooksBackupReplaySummary struct {
	Unresolved         []QuickBooksBackupUnresolvedTransaction `json:"unresolved"`
	UnresolvedTotal    int                                     `json:"unresolved_total"`
	UnresolvedByReason map[string]int                          `json:"unresolved_by_reason"`
	Nonposting         int                                     `json:"nonposting"`
	UnlinkedNames      int                                     `json:"unlinked_names"`
}

func (plan quickBooksBackupReplay) summary() *QuickBooksBackupReplaySummary {
	counts := make(map[string]int)
	for _, row := range plan.Unresolved {
		counts[row.Reason]++
	}
	return &QuickBooksBackupReplaySummary{
		Unresolved:         plan.Unresolved[:min(len(plan.Unresolved), maxQuickBooksBackupUnresolved)],
		UnresolvedTotal:    len(plan.Unresolved),
		UnresolvedByReason: counts,
		Nonposting:         plan.Nonposting,
		UnlinkedNames:      plan.UnlinkedNames,
	}
}

// findQuickBooksBackupHistoryJob returns the run's current backup inspection
// when it has a staged transaction history.
func findQuickBooksBackupHistoryJob(tx core.App, run *core.Record, jobID string) (*core.Record, quickBooksBackupStage, error) {
	var stage quickBooksBackupStage
	job, err := findQuickBooksBackupJob(tx, run)
	if err != nil {
		return nil, stage, err
	}
	if job == nil || job.Id != strings.TrimSpace(jobID) || quickBooksBackupExpired(job, time.Now()) || job.GetInt("progress_done") != 1 {
		return nil, stage, errQuickBooksBackupHistoryUnavailable
	}
	if err := job.UnmarshalJSONField("result", &stage); err != nil {
		return nil, stage, err
	}
	if stage.HistoryFile == nil || stage.Diagnostic != "legacy_header_validated" {
		return nil, stage, errQuickBooksBackupHistoryUnavailable
	}
	return job, stage, nil
}
