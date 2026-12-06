package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	// QuickBooksReplayMaxPreviewRows bounds preview rows returned by
	// PreviewQuickBooksReplay and CommitQuickBooksReplay, matching
	// GeneralLedgerReplayImporter::PREVIEW_LIMIT.
	QuickBooksReplayMaxPreviewRows = 200

	// QuickBooksReplayMaxErrors bounds diagnostics returned by
	// PreviewQuickBooksReplay and CommitQuickBooksReplay, matching
	// GeneralLedgerReplayImporter::addError.
	QuickBooksReplayMaxErrors = 100

	// QuickBooksReplayRoundingToleranceCents is the largest per-transaction
	// debit/credit imbalance absorbed into Conversion Rounding Variance.
	QuickBooksReplayRoundingToleranceCents = 2

	quickBooksReplayVarianceAccountName = "Conversion Rounding Variance"
	quickBooksReplaySourceKind          = "qbd_import"
	quickBooksReplayAutoCreateDesc      = "Created during QuickBooks full-history import."
	quickBooksReplayProgressInterval    = 250
)

// QuickBooksReplayOptions configures PreviewQuickBooksReplay and
// CommitQuickBooksReplay.
type QuickBooksReplayOptions struct {
	// AutoCreateAccounts creates missing accounts during commit (and counts
	// them as would_create_accounts during preview) instead of rejecting the
	// transaction.
	AutoCreateAccounts bool

	// LinkContactNames controls contact linking on posted journal lines and
	// unmatched_names counting when a transaction carries a source contact name.
	LinkContactNames bool

	// ReconstructDocuments builds native documents (invoices, credit memos,
	// customer receipts, bills, bill payments, deposits, cheques) linked to
	// replayed journal entries and applies receipts/payments FIFO oldest-first.
	ReconstructDocuments bool

	// BackupDocuments also rebuilds credit card charges as expenses and funds
	// transfers as transfers. Only the QuickBooks backup import sets it; the
	// Journal CSV and IIF replay keeps the Laravel document set.
	BackupDocuments bool

	// PreviewSkipsPosted makes a dry run count transactions already posted
	// from the same source as duplicates, as the commit would.
	PreviewSkipsPosted bool

	// TypeHints supplies optional account subtype hints from an Account Listing
	// CSV or IIF !ACCNT declarations for auto-created accounts.
	TypeHints quickbooks.TypeHints

	// ContactsByName optionally supplies known company contact IDs keyed by
	// lower-cased display name for unmatched_names accounting and future
	// contact linking.
	ContactsByName map[string]int64

	// OnProgress is invoked every 250 committed transactions and once at the
	// end of CommitQuickBooksReplay when non-nil.
	OnProgress func(committed int)

	// CheckFence, when non-nil, is invoked inside each transaction before
	// posting a replayed journal entry. Returning ErrJobFenced aborts the replay
	// immediately and rolls back the in-flight transaction.
	CheckFence func(txApp core.App) error
}

// QuickBooksReplayPreviewRow matches GeneralLedgerReplayImporter preview rows.
type QuickBooksReplayPreviewRow struct {
	Trans  string `json:"trans"`
	Date   string `json:"date"`
	Type   string `json:"type"`
	Num    string `json:"num"`
	Name   string `json:"name"`
	Lines  int    `json:"lines"`
	Debit  string `json:"debit"`
	Status string `json:"status"`
}

// QuickBooksReplaySummary matches GeneralLedgerReplayImporter::$stats.
type QuickBooksReplaySummary struct {
	Transactions           int      `json:"transactions"`
	Committed              int      `json:"committed"`
	SkippedDuplicate       int      `json:"skipped_duplicate"`
	SkippedZero            int      `json:"skipped_zero"`
	Lines                  int      `json:"lines"`
	Unbalanced             int      `json:"unbalanced"`
	RoundingAdjusted       int      `json:"rounding_adjusted"`
	WouldCreateAccounts    int      `json:"would_create_accounts"`
	ARBalanceCents         int64    `json:"ar_balance_cents"`
	APBalanceCents         int64    `json:"ap_balance_cents"`
	DateMin                *string  `json:"date_min"`
	DateMax                *string  `json:"date_max"`
	DocumentsCreated       int      `json:"documents_created"`
	UnresolvedAccounts     int      `json:"unresolved_accounts"`
	UnresolvedAccountNames []string `json:"unresolved_account_names"`
	UnmatchedNames         int      `json:"unmatched_names"`
}

// QuickBooksReplayResult is the outcome of PreviewQuickBooksReplay or
// CommitQuickBooksReplay.
type QuickBooksReplayResult struct {
	DryRun      bool                         `json:"is_dry_run"`
	PreviewRows []QuickBooksReplayPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic      `json:"errors"`
	CreatedIDs  []int64                      `json:"created_ids"`
	Summary     QuickBooksReplaySummary      `json:"summary"`
	// Backup lists what a QuickBooks backup import left for manual entry.
	Backup *QuickBooksBackupReplaySummary `json:"backup,omitempty"`
}

// OK reports whether the replay produced no diagnostics.
func (r QuickBooksReplayResult) OK() bool {
	return len(r.Errors) == 0
}

// HasErrors reports whether the replay recorded any diagnostics.
func (r QuickBooksReplayResult) HasErrors() bool {
	return !r.OK()
}

// QuickBooksTransactionStream yields parsed QuickBooks transactions from a
// Journal CSV or native IIF source. Both *quickbooks.JournalCSVReader and
// IIF readers satisfy this interface.
type QuickBooksTransactionStream interface {
	Next() (quickbooks.JournalTransaction, error)
}

// QuickBooksTransactionSliceStream adapts an in-memory slice of transactions to
// QuickBooksTransactionStream.
type QuickBooksTransactionSliceStream struct {
	Items []quickbooks.JournalTransaction
	index int
}

// Next returns the next transaction or io.EOF.
func (s *QuickBooksTransactionSliceStream) Next() (quickbooks.JournalTransaction, error) {
	if s == nil || s.index >= len(s.Items) {
		return quickbooks.JournalTransaction{}, errStreamEOF
	}
	item := s.Items[s.index]
	s.index++
	return item, nil
}

// errStreamEOF avoids importing io solely for slice streaming while remaining
// identical to io.EOF via check in readNextTransaction. Wait — callers pass
// io.EOF from standard readers, so we check errors.Is(err, io.EOF) too.
var errStreamEOF = errors.New("EOF")

// QuickBooksReplaySource opens one input stream (one CSV or IIF file).
type QuickBooksReplaySource func() (QuickBooksTransactionStream, error)

// PreviewQuickBooksReplay dry-runs the first provided source (matching
// GeneralLedgerReplayImporter::preview) without mutating accounts, sequences,
// journals, or audit rows.
func (s *Service) PreviewQuickBooksReplay(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	sources []QuickBooksReplaySource,
	opts QuickBooksReplayOptions,
) (QuickBooksReplayResult, error) {
	previewSources := sources
	if len(previewSources) > 1 {
		previewSources = previewSources[:1]
	}
	return s.runQuickBooksReplay(ctx, actor, companyID, previewSources, opts, false)
}

// CommitQuickBooksReplay replays every transaction across all sources into the
// company's general ledger. Each transaction is committed atomically in its own
// PocketBase write transaction with deterministic source_external_id
// deduplication, exact account balance updates, and chained audit entries.
func (s *Service) CommitQuickBooksReplay(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	sources []QuickBooksReplaySource,
	opts QuickBooksReplayOptions,
) (QuickBooksReplayResult, error) {
	return s.runQuickBooksReplay(ctx, actor, companyID, sources, opts, true)
}

type replayAccount struct {
	RecordID      string
	PublicID      int64
	ParentID      string
	Code          string
	Name          string
	Type          string
	Subtype       string
	NormalBalance string
}

type replayAccountResolver struct {
	byRecord        map[string]*replayAccount
	byCode          map[string]*replayAccount
	byPath          map[string]*replayAccount
	byName          map[string]*replayAccount
	takenCodes      map[string]bool
	typeHintsByName map[string]quickbooks.Subtype
	typeHintsByCode map[string]quickbooks.Subtype
	nextCode        int64
}

func loadReplayAccountResolver(ctx context.Context, txApp core.App, companyID string, hints quickbooks.TypeHints) (*replayAccountResolver, error) {
	query := txApp.DB().NewQuery(`
		SELECT
			id,
			public_id,
			COALESCE(parent, '') AS parent,
			code,
			name,
			type,
			subtype,
			normal_balance,
			COALESCE(deleted_at, '') AS deleted_at
		FROM ` + CollectionAccounts + `
		WHERE company = {:company}
		ORDER BY public_id ASC, id ASC
	`).Bind(dbx.Params{"company": companyID})
	if ctx != nil {
		query = query.WithContext(ctx)
	}

	var rows []struct {
		RecordID      string `db:"id"`
		PublicID      int64  `db:"public_id"`
		ParentID      string `db:"parent"`
		Code          string `db:"code"`
		Name          string `db:"name"`
		Type          string `db:"type"`
		Subtype       string `db:"subtype"`
		NormalBalance string `db:"normal_balance"`
		DeletedAt     string `db:"deleted_at"`
	}
	if err := query.All(&rows); err != nil {
		return nil, fmt.Errorf("load company accounts for replay: %w", err)
	}

	snapshots := make([]chartAccountSnapshot, 0, len(rows))
	activeRows := make([]replayAccount, 0, len(rows))
	takenCodes := make(map[string]bool, len(rows))
	var maxNumeric int64

	for _, row := range rows {
		if code := strings.TrimSpace(row.Code); code != "" {
			takenCodes[strings.ToLower(code)] = true
			if parsed, ok := parseNumericAccountCode(code); ok && parsed > maxNumeric {
				maxNumeric = parsed
			}
		}
		if strings.TrimSpace(row.DeletedAt) != "" {
			continue
		}
		snapshots = append(snapshots, chartAccountSnapshot{
			RecordID: row.RecordID,
			PublicID: row.PublicID,
			ParentID: row.ParentID,
			Code:     row.Code,
			Name:     row.Name,
			Type:     row.Type,
		})
		activeRows = append(activeRows, replayAccount{
			RecordID:      row.RecordID,
			PublicID:      row.PublicID,
			ParentID:      row.ParentID,
			Code:          row.Code,
			Name:          row.Name,
			Type:          row.Type,
			Subtype:       row.Subtype,
			NormalBalance: row.NormalBalance,
		})
	}

	paths := accountDisplayPaths(snapshots)
	r := &replayAccountResolver{
		byRecord:        make(map[string]*replayAccount, len(activeRows)),
		byCode:          make(map[string]*replayAccount, len(activeRows)),
		byPath:          make(map[string]*replayAccount, len(activeRows)),
		byName:          make(map[string]*replayAccount, len(activeRows)*2),
		takenCodes:      takenCodes,
		typeHintsByName: make(map[string]quickbooks.Subtype, len(hints.ByName)),
		typeHintsByCode: make(map[string]quickbooks.Subtype, len(hints.ByCode)),
		nextCode:        max(maxNumeric, int64(9000)),
	}
	for k, v := range hints.ByName {
		r.typeHintsByName[strings.ToLower(strings.TrimSpace(k))] = v
	}
	for k, v := range hints.ByCode {
		r.typeHintsByCode[strings.ToLower(strings.TrimSpace(k))] = v
	}
	for i := range activeRows {
		acc := activeRows[i]
		r.index(&acc, paths[acc.RecordID])
	}
	return r, nil
}

func parseNumericAccountCode(code string) (int64, bool) {
	if code == "" {
		return 0, false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(code, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func (r *replayAccountResolver) index(acc *replayAccount, displayPath string) {
	if acc == nil {
		return
	}
	if r.byRecord != nil && acc.RecordID != "" {
		r.byRecord[acc.RecordID] = acc
	}
	if acc.Name != "" {
		r.byName[strings.ToLower(acc.Name)] = acc
	}
	if displayPath != "" {
		r.byPath[strings.ToLower(displayPath)] = acc
	}
	if acc.Code != "" {
		r.byCode[strings.ToLower(acc.Code)] = acc
		r.takenCodes[strings.ToLower(acc.Code)] = true
	}
	if strings.Contains(acc.Name, ":") {
		parts := strings.Split(acc.Name, ":")
		leaf := strings.TrimSpace(parts[len(parts)-1])
		if leaf != "" {
			r.byName[strings.ToLower(leaf)] = acc
		}
	}
}

// findLine resolves a source line. A line that names its account record is
// matched exactly and never by label.
func (r *replayAccountResolver) findLine(line quickbooks.JournalLine) *replayAccount {
	if line.AccountRecordID != "" {
		return r.byRecord[line.AccountRecordID]
	}
	return r.find(line.Account)
}

func (r *replayAccountResolver) find(label string) *replayAccount {
	parsed := quickbooks.ParseAccountLabel(label)
	if parsed.Code != "" {
		if acc, ok := r.byCode[strings.ToLower(parsed.Code)]; ok {
			return acc
		}
	}
	if parsed.PathKey != "" {
		if acc, ok := r.byPath[parsed.PathKey]; ok {
			return acc
		}
	}
	full := strings.ToLower(strings.TrimSpace(label))
	if full != "" {
		if acc, ok := r.byName[full]; ok {
			return acc
		}
	}
	leafName := strings.ToLower(parsed.Name)
	if leafName != "" && leafName != full {
		if acc, ok := r.byName[leafName]; ok {
			return acc
		}
	}
	return nil
}

func (r *replayAccountResolver) resolveSubtypeForAutoCreate(label string) (quickbooks.AccountLabel, quickbooks.Subtype) {
	parsed := quickbooks.ParseAccountLabel(label)
	if parsed.Code != "" {
		if st, ok := r.typeHintsByCode[strings.ToLower(parsed.Code)]; ok && st.Valid() {
			return parsed, st
		}
	}
	if st, ok := r.typeHintsByName[strings.ToLower(strings.TrimSpace(label))]; ok && st.Valid() {
		return parsed, st
	}
	if parsed.PathKey != "" {
		if st, ok := r.typeHintsByName[parsed.PathKey]; ok && st.Valid() {
			return parsed, st
		}
	}
	if parsed.Name != "" {
		if st, ok := r.typeHintsByName[strings.ToLower(parsed.Name)]; ok && st.Valid() {
			return parsed, st
		}
	}
	return parsed, quickbooks.SubtypeOtherAsset
}

func (r *replayAccountResolver) allocateCode(preferred string) string {
	preferred = strings.TrimSpace(preferred)
	if preferred != "" && utf8.RuneCountInString(preferred) <= maxAccountCodeRunes && !r.takenCodes[strings.ToLower(preferred)] {
		r.takenCodes[strings.ToLower(preferred)] = true
		return preferred
	}
	for {
		r.nextCode++
		candidate := strconv.FormatInt(r.nextCode, 10)
		if !r.takenCodes[strings.ToLower(candidate)] {
			r.takenCodes[strings.ToLower(candidate)] = true
			return candidate
		}
	}
}

func (r *replayAccountResolver) createInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	name string,
	subtype quickbooks.Subtype,
	preferredCode string,
	nowUTC time.Time,
) (*replayAccount, error) {
	accountType, normalBalance, ok := accountClassForSubtype(string(subtype))
	if !ok {
		subtype = quickbooks.SubtypeOtherAsset
		accountType, normalBalance, _ = accountClassForSubtype(string(subtype))
	}
	code := r.allocateCode(preferredCode)
	trimmedName := runePrefix(strings.TrimSpace(name), maxAccountNameRunes)
	if trimmedName == "" {
		trimmedName = code
	}

	created, err := createAccount(txApp, tenant, normalizedAccount{
		code:          code,
		name:          trimmedName,
		subtype:       string(subtype),
		description:   quickBooksReplayAutoCreateDesc,
		parentID:      0,
		active:        true,
		accountType:   accountType,
		normalBalance: normalBalance,
	}, nowUTC)
	if err != nil {
		return nil, err
	}
	rec, err := findCompanyAccount(txApp, tenant.Company.Id, created.ID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("reload created account %d", created.ID)
	}
	acc := &replayAccount{
		RecordID:      rec.Id,
		PublicID:      created.ID,
		Code:          created.Code,
		Name:          created.Name,
		Type:          created.Type,
		Subtype:       created.Subtype,
		NormalBalance: created.NormalBalance,
	}
	r.index(acc, acc.Name)
	return acc, nil
}

func (s *Service) runQuickBooksReplay(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	sources []QuickBooksReplaySource,
	opts QuickBooksReplayOptions,
	commit bool,
) (QuickBooksReplayResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksReplayResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return QuickBooksReplayResult{}, err
		}
	}

	var (
		companyRecordID  string
		lockDate         string
		resolver         *replayAccountResolver
		existingHashes   map[string]bool
		contactsByNameDB map[string]string
	)

	// Initial read snapshot: live authorization, lock check, existing accounts,
	// existing contacts, and existing source_external_id fingerprints.
	initErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
		if err != nil {
			return err
		}
		companyRecordID = tenant.Company.Id
		lockDate = strings.TrimSpace(tenant.Company.GetString("lock_date"))

		if commit && lockDate != "" {
			return nil
		}

		resolver, err = loadReplayAccountResolver(ctx, txApp, companyRecordID, opts.TypeHints)
		if err != nil {
			return err
		}

		contactsByNameDB, err = loadCompanyContactRecordIDsByName(ctx, txApp, companyRecordID)
		if err != nil {
			return err
		}

		if commit || opts.PreviewSkipsPosted {
			existingHashes, err = loadExistingReplayHashes(ctx, txApp, companyRecordID)
			if err != nil {
				return err
			}
		} else {
			existingHashes = make(map[string]bool)
		}
		return nil
	})
	if initErr != nil {
		return QuickBooksReplayResult{}, initErr
	}

	res := QuickBooksReplayResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksReplayPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  make([]int64, 0),
		Summary: QuickBooksReplaySummary{
			UnresolvedAccountNames: make([]string, 0),
		},
	}

	if commit && lockDate != "" {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{
			Row:     0,
			Message: fmt.Sprintf("Company is locked at %s. Full transaction history can only be replayed into an unlocked company.", lockDate),
		})
		return res, nil
	}

	addError := func(row int, message string) {
		if len(res.Errors) < QuickBooksReplayMaxErrors {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     row,
				Message: message,
			})
		}
	}

	contacts := make(map[string]int64, len(opts.ContactsByName))
	for k, v := range opts.ContactsByName {
		contacts[strings.ToLower(strings.TrimSpace(k))] = v
	}
	reconstructor := newQuickBooksDocumentReconstructor()
	reconstructor.backupDocuments = opts.BackupDocuments

	seenHashes := make(map[string]bool)
	unresolvedOrder := make([]string, 0)
	unresolvedSeen := make(map[string]bool)
	recordUnresolved := func(label string) {
		key := strings.ToLower(label)
		if !unresolvedSeen[key] {
			unresolvedSeen[key] = true
			unresolvedOrder = append(unresolvedOrder, label)
		}
	}

	var dateMin, dateMax string

	for _, openSource := range sources {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return QuickBooksReplayResult{}, err
			}
		}
		if openSource == nil {
			continue
		}
		stream, err := openSource()
		if err != nil {
			addError(0, err.Error())
			break
		}
		if stream == nil {
			continue
		}

		for {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return QuickBooksReplayResult{}, err
				}
			}
			block, err := readNextReplayTransaction(stream)
			if errors.Is(err, errStreamEOF) {
				break
			}
			if err != nil {
				addError(0, err.Error())
				goto finish
			}

			res.Summary.Transactions++
			rowRef := res.Summary.Transactions

			if len(block.Lines) == 0 {
				addError(rowRef, "Transaction has no postable lines.")
				continue
			}

			entryDate, ok := parseQuickBooksDate(block.Date)
			if !ok {
				addError(rowRef, fmt.Sprintf("Could not parse transaction date '%s'.", block.Date))
				continue
			}
			dateStr := string(entryDate)
			if dateMin == "" || dateStr < dateMin {
				dateMin = dateStr
			}
			if dateMax == "" || dateStr > dateMax {
				dateMax = dateStr
			}

			hash := quickBooksReplayHash(companyRecordID, block)
			if existingHashes[hash] || seenHashes[hash] {
				res.Summary.SkippedDuplicate++
				continue
			}
			seenHashes[hash] = true

			type resolvedReplayLine struct {
				account *replayAccount
				line    quickbooks.JournalLine
			}
			resolved := make([]resolvedReplayLine, 0, len(block.Lines))
			var debitTotal, creditTotal int64
			missing := false
			overflow := false

			// Track any accounts that need auto-creation during this transaction.
			// We create them inside the transaction so a failed post leaves no
			// orphaned accounts, while also keeping resolver consistent.
			type pendingAccount struct {
				label   string
				parsed  quickbooks.AccountLabel
				subtype quickbooks.Subtype
			}
			pendingAccounts := make(map[string]pendingAccount)

			for _, line := range block.Lines {
				acc := resolver.findLine(line)
				if acc == nil {
					if opts.AutoCreateAccounts && line.AccountRecordID == "" {
						if !commit {
							res.Summary.WouldCreateAccounts++
							recordUnresolved(line.Account)
						} else {
							parsed, subtype := resolver.resolveSubtypeForAutoCreate(line.Account)
							pendingAccounts[line.Account] = pendingAccount{
								label:   line.Account,
								parsed:  parsed,
								subtype: subtype,
							}
						}
					} else {
						missing = true
						recordUnresolved(line.Account)
						addError(rowRef, fmt.Sprintf("Account '%s' not found. Import it in the Chart of Accounts step, or enable auto-create.", line.Account))
						continue
					}
				}

				res.Summary.Lines++
				var sumErr error
				debitTotal, sumErr = addInt64Checked(debitTotal, line.DebitCents)
				if sumErr != nil {
					overflow = true
					break
				}
				creditTotal, sumErr = addInt64Checked(creditTotal, line.CreditCents)
				if sumErr != nil {
					overflow = true
					break
				}

				if acc != nil {
					accumulateReplayControlBalance(&res.Summary, acc.Subtype, line.DebitCents, line.CreditCents)
				} else if pending, ok := pendingAccounts[line.Account]; ok {
					accumulateReplayControlBalance(&res.Summary, string(pending.subtype), line.DebitCents, line.CreditCents)
				}

				resolved = append(resolved, resolvedReplayLine{
					account: acc,
					line:    line,
				})
			}

			if overflow {
				addError(rowRef, "Transaction total exceeds supported cent range.")
				continue
			}
			if missing {
				continue
			}

			if debitTotal == 0 && creditTotal == 0 {
				res.Summary.SkippedZero++
				continue
			}

			diff, diffErr := subInt64Checked(debitTotal, creditTotal)
			if diffErr != nil {
				addError(rowRef, "Transaction balance difference exceeds supported cent range.")
				continue
			}
			if diff != 0 {
				absDiff := diff
				if absDiff < 0 {
					absDiff = -absDiff
				}
				if absDiff > QuickBooksReplayRoundingToleranceCents {
					res.Summary.Unbalanced++
					addError(rowRef, fmt.Sprintf("Transaction does not balance: debits %s vs credits %s.", quickbooks.FormatCentsLabel(debitTotal), quickbooks.FormatCentsLabel(creditTotal)))
					continue
				}
				res.Summary.RoundingAdjusted++
			}

			headerContactRecID := block.ContactRecordID
			if headerContactRecID == "" && opts.LinkContactNames && block.Name != "" {
				key := strings.ToLower(block.Name)
				if recID, matchedDB := contactsByNameDB[key]; matchedDB {
					headerContactRecID = recID
				} else if _, matchedOpt := contacts[key]; !matchedOpt {
					res.Summary.UnmatchedNames++
				}
			}

			if len(res.PreviewRows) < QuickBooksReplayMaxPreviewRows {
				status := "ok"
				if diff != 0 {
					status = "rounding adjusted"
				}
				res.PreviewRows = append(res.PreviewRows, QuickBooksReplayPreviewRow{
					Trans:  block.Key,
					Date:   dateStr,
					Type:   block.Type,
					Num:    block.Num,
					Name:   block.Name,
					Lines:  len(resolved),
					Debit:  quickbooks.FormatCentsLabel(debitTotal),
					Status: status,
				})
			}

			if !commit {
				continue
			}

			postInputs := make([]replayPostLine, 0, len(resolved)+1)
			for _, item := range resolved {
				lineContactID := headerContactRecID
				if item.line.ContactRecordID != "" {
					lineContactID = item.line.ContactRecordID
				} else if opts.LinkContactNames && item.line.Name != "" {
					if recID, ok := contactsByNameDB[strings.ToLower(item.line.Name)]; ok {
						lineContactID = recID
					}
				}
				postInputs = append(postInputs, replayPostLine{
					account:         item.account,
					accountLabel:    item.line.Account,
					debitCents:      item.line.DebitCents,
					creditCents:     item.line.CreditCents,
					memo:            item.line.Memo,
					contactRecordID: lineContactID,
				})
			}

			entryPublicID, entryRecordID, resolvedItems, newlyCreatedAccounts, postErr := s.postQuickBooksReplayTransaction(
				ctx,
				actor,
				companyRecordID,
				block,
				entryDate,
				hash,
				postInputs,
				diff,
				resolver,
				opts.AutoCreateAccounts,
				opts.CheckFence,
			)
			if postErr != nil {
				// Authorization errors, worker fencing, or context cancellation must
				// abort the replay immediately rather than silently recording row errors.
				if errors.Is(postErr, access.ErrUnauthenticated) ||
					errors.Is(postErr, access.ErrAccessDenied) ||
					errors.Is(postErr, access.ErrInvalidActor) ||
					errors.Is(postErr, ErrJobFenced) ||
					errors.Is(postErr, context.Canceled) ||
					errors.Is(postErr, context.DeadlineExceeded) {
					return QuickBooksReplayResult{}, postErr
				}
				if errors.Is(postErr, errReplayDuplicateHash) {
					res.Summary.SkippedDuplicate++
					existingHashes[hash] = true
					continue
				}
				addError(rowRef, "Failed to post transaction: "+postErr.Error())
				continue
			}

			for _, createdAcc := range newlyCreatedAccounts {
				resolver.index(createdAcc, createdAcc.Name)
			}
			existingHashes[hash] = true
			res.CreatedIDs = append(res.CreatedIDs, entryPublicID)
			res.Summary.Committed++

			// Best-effort document reconstruction runs in its own transaction so a
			// reconstruction failure never rolls back the posted journal entry.
			if opts.ReconstructDocuments && entryRecordID != "" {
				var docBuilt bool
				reconErr := s.app.RunInTransaction(func(txApp core.App) error {
					tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyRecordID, quickBooksImportAuthorization(postingAuthOptions))
					if err != nil {
						return err
					}
					entryRec, err := txApp.FindRecordById(CollectionJournalEntries, entryRecordID)
					if err != nil {
						return err
					}
					var err2 error
					docBuilt, err2 = reconstructor.buildInTx(txApp, tenant, entryRec, block, resolvedItems, headerContactRecID, time.Now().UTC())
					return err2
				})
				if reconErr == nil && docBuilt {
					res.Summary.DocumentsCreated++
				}
			}

			if opts.OnProgress != nil && res.Summary.Committed%quickBooksReplayProgressInterval == 0 {
				opts.OnProgress(res.Summary.Committed)
			}
		}
	}

finish:
	if commit && opts.ReconstructDocuments && res.Summary.DocumentsCreated > 0 {
		if err := s.applyQuickBooksPaymentsFIFO(ctx, companyRecordID); err != nil {
			addError(0, "Failed to apply FIFO payments: "+err.Error())
		}
	}
	if opts.OnProgress != nil {
		opts.OnProgress(res.Summary.Committed)
	}
	if dateMin != "" {
		v := dateMin
		res.Summary.DateMin = &v
	}
	if dateMax != "" {
		v := dateMax
		res.Summary.DateMax = &v
	}
	res.Summary.UnresolvedAccounts = len(unresolvedOrder)
	res.Summary.UnresolvedAccountNames = unresolvedOrder
	return res, nil
}

type replayPostLine struct {
	account         *replayAccount
	accountLabel    string
	debitCents      int64
	creditCents     int64
	memo            string
	contactRecordID string
}

var errReplayDuplicateHash = errors.New("quickbooks replay: duplicate source_external_id")

func (s *Service) postQuickBooksReplayTransaction(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	block quickbooks.JournalTransaction,
	entryDate DateOnly,
	hash string,
	lines []replayPostLine,
	diff int64,
	resolver *replayAccountResolver,
	autoCreate bool,
	checkFence func(txApp core.App) error,
) (int64, string, []reconstructedLineItem, []*replayAccount, error) {
	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return 0, "", nil, nil, err
			}
		}

		var (
			entryPublicID int64
			entryRecordID string
			resolvedItems []reconstructedLineItem
			createdAccs   []*replayAccount
		)
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			if checkFence != nil {
				if err := checkFence(txApp); err != nil {
					return err
				}
			}
			var err error
			entryPublicID, entryRecordID, resolvedItems, createdAccs, err = s.postQuickBooksReplayTransactionInTx(
				ctx, txApp, actor, companyID, block, entryDate, hash, lines, diff, resolver, autoCreate,
			)
			return err
		})
		if txErr == nil {
			return entryPublicID, entryRecordID, resolvedItems, createdAccs, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return 0, "", nil, nil, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return 0, "", nil, nil, txErr
	}
	return 0, "", nil, nil, fmt.Errorf("quickbooks replay transaction exhausted retries: %w", lastErr)
}

func (s *Service) postQuickBooksReplayTransactionInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	block quickbooks.JournalTransaction,
	entryDate DateOnly,
	hash string,
	lines []replayPostLine,
	diff int64,
	resolver *replayAccountResolver,
	autoCreate bool,
) (int64, string, []reconstructedLineItem, []*replayAccount, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return 0, "", nil, nil, err
	}

	if lockDate := strings.TrimSpace(tenant.Company.GetString("lock_date")); lockDate != "" {
		return 0, "", nil, nil, fmt.Errorf("%w: company is locked at %s", ErrPeriodLocked, lockDate)
	}

	// Re-check hash inside the transaction to keep concurrent or retried
	// workers duplicate-free.
	exists, err := replayHashExists(ctx, txApp, tenant.Company.Id, hash)
	if err != nil {
		return 0, "", nil, nil, err
	}
	if exists {
		return 0, "", nil, nil, errReplayDuplicateHash
	}

	nowUTC := time.Now().UTC()
	txResolver := &replayAccountResolver{
		byCode:          make(map[string]*replayAccount, len(resolver.byCode)),
		byPath:          make(map[string]*replayAccount, len(resolver.byPath)),
		byName:          make(map[string]*replayAccount, len(resolver.byName)),
		takenCodes:      make(map[string]bool, len(resolver.takenCodes)),
		typeHintsByName: resolver.typeHintsByName,
		typeHintsByCode: resolver.typeHintsByCode,
		nextCode:        resolver.nextCode,
	}
	for k, v := range resolver.byCode {
		txResolver.byCode[k] = v
	}
	for k, v := range resolver.byPath {
		txResolver.byPath[k] = v
	}
	for k, v := range resolver.byName {
		txResolver.byName[k] = v
	}
	for k, v := range resolver.takenCodes {
		txResolver.takenCodes[k] = v
	}

	createdAccs := make([]*replayAccount, 0)

	// Normalize lines so every persisted journal_line satisfies PocketBase's
	// non-negative cent constraint and integrity.go's positive-on-exactly-one-side
	// invariant while preserving exact GL effect.
	normalizedLines := make([]validatedLine, 0, len(lines)+1)
	accountsByPublicID := make(map[int64]*core.Record, len(lines)+1)

	resolveTxAccount := func(acc *replayAccount, label string) (*replayAccount, error) {
		if acc != nil {
			return acc, nil
		}
		if existing := txResolver.find(label); existing != nil {
			return existing, nil
		}
		if !autoCreate {
			return nil, fmt.Errorf("account %q not found", label)
		}
		parsed, subtype := txResolver.resolveSubtypeForAutoCreate(label)
		created, err := txResolver.createInTx(txApp, tenant, parsed.Name, subtype, parsed.Code, nowUTC)
		if err != nil {
			return nil, err
		}
		createdAccs = append(createdAccs, created)
		return created, nil
	}

	loadAccountRecord := func(acc *replayAccount) (*core.Record, error) {
		if rec, ok := accountsByPublicID[acc.PublicID]; ok {
			return rec, nil
		}
		rec, err := findCompanyAccount(txApp, tenant.Company.Id, acc.PublicID)
		if err != nil {
			return nil, err
		}
		if rec == nil {
			return nil, fmt.Errorf("%w: account %d not found", ErrAccountNotFound, acc.PublicID)
		}
		accountsByPublicID[acc.PublicID] = rec
		return rec, nil
	}

	resolvedItems := make([]reconstructedLineItem, 0, len(lines))
	for _, line := range lines {
		acc, err := resolveTxAccount(line.account, line.accountLabel)
		if err != nil {
			return 0, "", nil, nil, err
		}
		if _, err := loadAccountRecord(acc); err != nil {
			return 0, "", nil, nil, err
		}
		resolvedItems = append(resolvedItems, reconstructedLineItem{
			account: acc,
			line: quickbooks.JournalLine{
				Account:     line.accountLabel,
				DebitCents:  line.debitCents,
				CreditCents: line.creditCents,
				Memo:        line.memo,
			},
		})

		net, err := subInt64Checked(line.debitCents, line.creditCents)
		if err != nil {
			return 0, "", nil, nil, ErrAmountRange
		}
		if net == 0 {
			continue
		}
		var d, c Cents
		if net > 0 {
			d = Cents(net)
		} else {
			c = Cents(-net)
		}
		if d > Cents(MaxSafeCents) || c > Cents(MaxSafeCents) {
			return 0, "", nil, nil, ErrAmountRange
		}
		normalizedLines = append(normalizedLines, validatedLine{
			accountPublicID: acc.PublicID,
			debit:           d,
			credit:          c,
			memo:            truncateReplayText(line.memo, maxLongTextBytes),
			contactRecordID: line.contactRecordID,
		})
	}
	// Preserve source line names on resolvedItems so deposit/cheque reconstruction
	// sees the original per-line names.
	for i := 0; i < len(resolvedItems) && i < len(block.Lines); i++ {
		resolvedItems[i].line.Name = block.Lines[i].Name
		resolvedItems[i].line.ContactRecordID = block.Lines[i].ContactRecordID
	}

	if diff != 0 {
		varianceAcc := txResolver.find(quickBooksReplayVarianceAccountName)
		if varianceAcc == nil {
			created, err := txResolver.createInTx(txApp, tenant, quickBooksReplayVarianceAccountName, quickbooks.SubtypeOtherExpense, "", nowUTC)
			if err != nil {
				return 0, "", nil, nil, err
			}
			varianceAcc = created
			createdAccs = append(createdAccs, created)
		}
		if _, err := loadAccountRecord(varianceAcc); err != nil {
			return 0, "", nil, nil, err
		}
		var d, c Cents
		if diff < 0 {
			d = Cents(-diff)
		} else {
			c = Cents(diff)
		}
		normalizedLines = append(normalizedLines, validatedLine{
			accountPublicID: varianceAcc.PublicID,
			debit:           d,
			credit:          c,
			memo:            "Conversion rounding variance",
		})
	}

	if len(normalizedLines) < 2 {
		return 0, "", nil, nil, fmt.Errorf("%w: transaction has fewer than two non-zero lines", ErrInvalidCommand)
	}
	if err := ensureBalanced(normalizedLines); err != nil {
		return 0, "", nil, nil, err
	}

	entryNo, err := nextJournalEntryNo(txApp, tenant.Company.Id)
	if err != nil {
		return 0, "", nil, nil, err
	}
	entryPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return 0, "", nil, nil, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return 0, "", nil, nil, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPublicID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(entryDate))
	entry.Set("memo", truncateReplayText(quickBooksReplayMemo(block), maxLongTextBytes))
	entry.Set("source_kind", quickBooksReplaySourceKind)
	entry.Set("source_external_id", hash)
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	entry.Set("revision", int64(1))

	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			if dup, dupErr := replayHashExists(ctx, txApp, tenant.Company.Id, hash); dupErr == nil && dup {
				return 0, "", nil, nil, errReplayDuplicateHash
			}
			return 0, "", nil, nil, fmt.Errorf("%w: %v", errRetryableTxRace, err)
		}
		return 0, "", nil, nil, fmt.Errorf("save replay journal entry: %w", err)
	}

	createdLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, entryDate, true, normalizedLines, accountsByPublicID)
	if err != nil {
		return 0, "", nil, nil, err
	}

	accountsByID := accountsByRecordID(accountsByPublicID)
	deltas, err := computeDeltaFromStoredLines(createdLines, false)
	if err != nil {
		return 0, "", nil, nil, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return 0, "", nil, nil, err
	}
	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return 0, "", nil, nil, err
	}

	if err := writeImportedJournalDraftObservers(txApp, tenant, entry, createdLines); err != nil {
		return 0, "", nil, nil, err
	}
	snap := snapshotJournalEntry(entry, createdLines, accountsByID)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snap); err != nil {
		return 0, "", nil, nil, err
	}

	// Keep parent resolver's nextCode synchronized after commit.
	resolver.nextCode = txResolver.nextCode
	return entryPublicID, entry.Id, resolvedItems, createdAccs, nil
}

func readNextReplayTransaction(stream QuickBooksTransactionStream) (quickbooks.JournalTransaction, error) {
	txn, err := stream.Next()
	if err != nil {
		if errors.Is(err, errStreamEOF) || err.Error() == "EOF" {
			return quickbooks.JournalTransaction{}, errStreamEOF
		}
		return quickbooks.JournalTransaction{}, err
	}
	return txn, nil
}

func loadExistingReplayHashes(ctx context.Context, txApp core.App, companyID string) (map[string]bool, error) {
	query := txApp.DB().NewQuery(`
		SELECT source_external_id
		FROM ` + CollectionJournalEntries + `
		WHERE company = {:company}
		  AND source_external_id != ''
	`).Bind(dbx.Params{"company": companyID})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	var rows []struct {
		Hash string `db:"source_external_id"`
	}
	if err := query.All(&rows); err != nil {
		return nil, fmt.Errorf("load existing replay hashes: %w", err)
	}
	hashes := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.Hash != "" {
			hashes[row.Hash] = true
		}
	}
	return hashes, nil
}

func replayHashExists(ctx context.Context, txApp core.App, companyID, hash string) (bool, error) {
	var exists int
	query := txApp.DB().NewQuery(`
		SELECT 1
		FROM ` + CollectionJournalEntries + `
		WHERE company = {:company}
		  AND source_external_id = {:hash}
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"hash":    hash,
	})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	err := query.Row(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check replay hash: %w", err)
	}
	return exists > 0, nil
}

// quickBooksReplayHash computes the deterministic company-scoped SHA-256
// fingerprint matching GeneralLedgerReplayImporter::hash().
func quickBooksReplayHash(companyID string, block quickbooks.JournalTransaction) string {
	lines := make([]string, len(block.Lines))
	for i, l := range block.Lines {
		lines[i] = fmt.Sprintf("%s:%d:%d", strings.ToLower(l.Account), l.DebitCents, l.CreditCents)
	}
	sort.Strings(lines)
	payload := strings.Join([]string{
		companyID,
		block.Key,
		block.Type,
		block.Num,
		block.Date,
		strings.Join(lines, ";"),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func quickBooksReplayMemo(block quickbooks.JournalTransaction) string {
	parts := make([]string, 0, 3)
	if block.Type != "" {
		parts = append(parts, block.Type)
	}
	if block.Num != "" {
		parts = append(parts, "#"+block.Num)
	}
	if block.Name != "" {
		parts = append(parts, block.Name)
	}
	head := "QuickBooks transaction"
	if len(parts) > 0 {
		head = strings.Join(parts, " ")
	}
	if block.Memo != "" {
		return head + " — " + block.Memo
	}
	return head
}

func accumulateReplayControlBalance(summary *QuickBooksReplaySummary, subtype string, debit, credit int64) {
	switch subtype {
	case string(quickbooks.SubtypeAccountsReceivable):
		summary.ARBalanceCents += debit - credit
	case string(quickbooks.SubtypeAccountsPayable):
		summary.APBalanceCents += credit - debit
	}
}

func parseQuickBooksDate(raw string) (DateOnly, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if d, err := ParseDateOnly(trimmed); err == nil {
		return d, true
	}
	layouts := []string{
		"01/02/2006",
		"1/2/2006",
		"01-02-2006",
		"1-2-2006",
		"2006/01/02",
		"2006/1/2",
		"01/02/06",
		"1/2/06",
		"Jan 2, 2006",
		"Jan 02, 2006",
		"January 2, 2006",
		"January 02, 2006",
		"2-Jan-2006",
		"02-Jan-2006",
		"2-Jan-06",
		"02-Jan-06",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			d, err := ParseDateOnly(t.Format(time.DateOnly))
			if err == nil {
				return d, true
			}
		}
	}
	return "", false
}

func addInt64Checked(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, ErrAmountRange
	}
	return a + b, nil
}

func subInt64Checked(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, ErrAmountRange
	}
	return a - b, nil
}

func truncateReplayText(s string, maxBytes int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
