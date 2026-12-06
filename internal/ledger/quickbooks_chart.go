package ledger

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	// QuickBooksChartActionCreate marks a preview row that will create (or
	// created) a new account. Matches Laravel's ChartOfAccountsImporter.
	QuickBooksChartActionCreate = "create"

	// QuickBooksChartActionSkipExists marks a preview row skipped because the
	// account code (or previously imported numberless path) already exists.
	QuickBooksChartActionSkipExists = "skip (exists)"

	// QuickBooksChartMaxPreviewRows caps the sample rows returned in
	// QuickBooksChartResult.PreviewRows, matching the migration plan and
	// wizard state limit while Summary still reports exact file-wide counts.
	QuickBooksChartMaxPreviewRows = 200

	// QuickBooksChartMaxErrors caps the diagnostics returned in
	// QuickBooksChartResult.Errors, matching the migration plan and wizard
	// state limit while Summary.Errors reports the exact total.
	QuickBooksChartMaxErrors = 100

	// QuickBooksChartMaxRows bounds the number of normalized chart rows one
	// preview or commit call will process.
	QuickBooksChartMaxRows = 65536
)

// quickBooksValidSubtypeList matches AccountSubtype::cases() order in Laravel
// so unknown-subtype diagnostics are verbatim compatible.
const quickBooksValidSubtypeList = "bank, accounts_receivable, undeposited_funds, inventory, current_asset, fixed_asset, other_asset, accounts_payable, credit_card, tax_payable, current_liability, long_term_liability, other_liability, equity, retained_earnings, unrestricted_net_assets, restricted_net_assets, endowment_net_assets, income, other_income, cost_of_goods_sold, expense, other_expense"

// QuickBooksChartPreviewRow is one ordered non-error row planned or applied by
// PreviewQuickBooksChart or CommitQuickBooksChart. Export imports retain
// Laravel's five fields. Backup restore also binds destination account IDs.
type QuickBooksChartPreviewRow struct {
	Row       int     `json:"row"`
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Parent    *string `json:"parent"`
	Action    string  `json:"action"`
	AccountID int64   `json:"account_id,omitempty"`
	ParentID  int64   `json:"parent_account_id,omitempty"`
	// SourceCode is the backup's own number when another account already
	// holds it: the row reuses an account of the same name or takes Code.
	SourceCode string `json:"source_code,omitempty"`
}

// QuickBooksChartSummary reports exact file-wide counts across all input rows,
// even when PreviewRows or Errors are bounded to QuickBooksChartMaxPreviewRows
// / QuickBooksChartMaxErrors.
type QuickBooksChartSummary struct {
	Rows            int `json:"rows"`
	Created         int `json:"created"`
	SkippedExisting int `json:"skipped_existing"`
	LinkedExisting  int `json:"linked_existing,omitempty"`
	WouldCreate     int `json:"would_create"`
	Errors          int `json:"errors"`
}

// QuickBooksChartResult is the outcome of PreviewQuickBooksChart or
// CommitQuickBooksChart. CreatedIDs carries public numeric account IDs only
// (never internal PocketBase record IDs).
type QuickBooksChartResult struct {
	Format           quickbooks.Format           `json:"format,omitempty"`
	DryRun           bool                        `json:"is_dry_run"`
	PreviewRows      []QuickBooksChartPreviewRow `json:"preview_rows"`
	Errors           []quickbooks.Diagnostic     `json:"errors"`
	CreatedIDs       []int64                     `json:"created_ids"`
	Summary          QuickBooksChartSummary      `json:"summary"`
	PreviewTruncated bool                        `json:"preview_truncated,omitempty"`
	ErrorsTruncated  bool                        `json:"errors_truncated,omitempty"`
	// Starter lists, for a backup restore that replaces the starting chart,
	// what happens to each account the company started with.
	Starter []QuickBooksChartStarterRow `json:"starter,omitempty"`
}

// OK reports whether the preview or commit recorded no row diagnostics.
func (r QuickBooksChartResult) OK() bool {
	return len(r.Errors) == 0 && r.Summary.Errors == 0
}

// HasErrors reports whether the preview or commit recorded any row diagnostics.
func (r QuickBooksChartResult) HasErrors() bool {
	return !r.OK()
}

type chartAccountSnapshot struct {
	RecordID  string `db:"id"`
	PublicID  int64  `db:"public_id"`
	ParentID  string `db:"parent"`
	Code      string `db:"code"`
	Name      string `db:"name"`
	Type      string `db:"type"`
	Subtype   string `db:"subtype"`
	DeletedAt string `db:"deleted_at"`
}

type chartAccountEntry struct {
	publicID       int64
	code           string
	accountType    string
	label          string
	subtype        string
	name           string
	recordID       string
	parentRecordID string
}

// PreviewQuickBooksChart evaluates a parsed QuickBooks Account Listing or
// LineLedger chart template against the company's live chart of accounts inside
// a read snapshot without writing any accounts, sequences, or audit rows.
//
// Live Accounting authorization is rechecked inside the snapshot transaction.
func (s *Service) PreviewQuickBooksChart(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	chart quickbooks.Chart,
) (QuickBooksChartResult, error) {
	return s.runQuickBooksChart(ctx, actor, companyID, chart, false)
}

// CommitQuickBooksChart imports valid rows from a parsed QuickBooks Account
// Listing or LineLedger chart template into the company's chart of accounts
// inside one write transaction.
//
// Live Accounting authorization is rechecked inside the write transaction.
// Valid rows are partially committed using the same ordered code/path mapping
// as PreviewQuickBooksChart while row-level validation problems are skipped and
// reported in QuickBooksChartResult.Errors. Any fatal persistence failure rolls
// back all created accounts, sequence increments, and audit rows atomically.
func (s *Service) CommitQuickBooksChart(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	chart quickbooks.Chart,
) (QuickBooksChartResult, error) {
	return s.runQuickBooksChart(ctx, actor, companyID, chart, true)
}

func (s *Service) runQuickBooksChart(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	chart quickbooks.Chart,
	commit bool,
) (QuickBooksChartResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksChartResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return QuickBooksChartResult{}, err
		}
	}
	if err := validateQuickBooksChartInput(chart); err != nil {
		return QuickBooksChartResult{}, err
	}

	var result QuickBooksChartResult
	err := retryQuickBooksTransaction(ctx, func() error {
		return s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.runQuickBooksChartInTx(ctx, txApp, actor, companyID, chart, commit, nil)
			return err
		})
	})
	if err != nil {
		return QuickBooksChartResult{}, err
	}
	return result, nil
}

func retryQuickBooksTransaction(ctx context.Context, run func() error) error {
	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		txErr := run()
		if !isBusyError(txErr) && !errors.Is(txErr, errRetryableTxRace) {
			return txErr
		}
		lastErr = txErr
		backoff := time.Duration(attempt%5+1) * time.Millisecond
		if ctx == nil {
			time.Sleep(backoff)
			continue
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("quickbooks transaction exhausted retries: %w", lastErr)
}

func validateQuickBooksChartInput(chart quickbooks.Chart) error {
	switch chart.Format {
	case "", quickbooks.FormatTemplate, quickbooks.FormatAccountListing:
	default:
		return fmt.Errorf("%w: unsupported quickbooks chart format %q", ErrInvalidAccount, chart.Format)
	}
	if len(chart.Rows) > QuickBooksChartMaxRows {
		return fmt.Errorf("%w: chart exceeds maximum of %d rows", ErrInvalidAccount, QuickBooksChartMaxRows)
	}
	return nil
}

func (s *Service) runQuickBooksChartInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	chart quickbooks.Chart,
	commit bool,
	restore *quickBooksBackupChartOptions,
) (QuickBooksChartResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
	if err != nil {
		return QuickBooksChartResult{}, err
	}

	existingAccounts, err := loadCompanyChartAccounts(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksChartResult{}, err
	}
	var starter []QuickBooksChartStarterRow
	if restore != nil && restore.chartOnly {
		// Work on a copy: adopted rows take the starting account's type.
		chart.Rows = slices.Clone(chart.Rows)
		existingAccounts, starter, err = planBackupChartOnly(ctx, txApp, tenant, existingAccounts, &chart, restore, commit, time.Now().UTC())
		if err != nil {
			return QuickBooksChartResult{}, err
		}
	}

	// Build display paths only across non-deleted accounts owned by this tenant.
	activeAccounts := make([]chartAccountSnapshot, 0, len(existingAccounts))
	for _, acc := range existingAccounts {
		if strings.TrimSpace(acc.DeletedAt) == "" {
			activeAccounts = append(activeAccounts, acc)
		}
	}
	existingPaths := accountDisplayPaths(activeAccounts)

	// existingCodes and taken include soft-deleted accounts because the SQLite
	// unique index idx_accounts_company_code covers all rows for the company.
	// Parent/path lookup maps hold only non-deleted accounts because
	// createAccount rejects soft-deleted parents.
	existingCodes := make(map[string]bool, len(existingAccounts))
	existingCodesFolded := make(map[string]bool, len(existingAccounts))
	ambiguousNumberless := make(map[string]bool)
	taken := make(map[string]bool, len(existingAccounts)+len(chart.Rows))
	byCode := make(map[string]chartAccountEntry, len(activeAccounts)+len(chart.Rows))
	byPath := make(map[string]chartAccountEntry, len(activeAccounts)+len(chart.Rows))
	importedByPath := make(map[string]chartAccountEntry)
	// Restore leaves existing accounts out of byPath, so it tracks their paths
	// here to avoid creating a second account under the same name and parent.
	restoreByID := make(map[string]chartAccountEntry)
	restorePaths := make(map[string]chartAccountEntry)
	restorePathsAmbiguous := make(map[string]bool)

	for _, acc := range existingAccounts {
		existingCodes[acc.Code] = true
		if restore != nil {
			existingCodesFolded[strings.ToLower(acc.Code)] = true
		}
		taken[strings.ToLower(acc.Code)] = true
	}
	for _, acc := range activeAccounts {
		path := existingPaths[acc.RecordID]
		pathKey := strings.ToLower(path)
		entry := chartAccountEntry{
			publicID:       acc.PublicID,
			code:           acc.Code,
			accountType:    acc.Type,
			label:          path,
			subtype:        acc.Subtype,
			name:           acc.Name,
			recordID:       acc.RecordID,
			parentRecordID: acc.ParentID,
		}
		byCode[acc.Code] = entry
		if restore != nil {
			restoreByID[acc.RecordID] = entry
			if _, seen := restorePaths[pathKey]; seen {
				restorePathsAmbiguous[pathKey] = true
			}
			restorePaths[pathKey] = entry
		} else {
			byPath[pathKey] = entry
		}
		if isQuickBooksCodeFromName(acc.Code, acc.Name) {
			if _, found := importedByPath[pathKey]; restore != nil && found {
				ambiguousNumberless[pathKey] = true
			}
			importedByPath[pathKey] = entry
		}
	}

	// Reserve every explicit code in the file (including rows listed below a
	// numberless account) and index all codes/paths in the file to distinguish
	// later parents from missing parents.
	codesInFile := make(map[string]bool, len(chart.Rows))
	pathsInFile := make(map[string]bool, len(chart.Rows))
	for _, row := range chart.Rows {
		if code := strings.TrimSpace(row.Code); code != "" {
			codesInFile[code] = true
			taken[strings.ToLower(code)] = true
		}
		if path := strings.TrimSpace(row.Path); path != "" {
			pathsInFile[strings.ToLower(path)] = true
		}
	}

	seenInFile := make(map[string]int, len(chart.Rows))
	processedCodes := make(map[string]bool, len(chart.Rows))
	processedPaths := make(map[string]bool, len(chart.Rows))

	previewLimit, errorLimit := QuickBooksChartMaxPreviewRows, QuickBooksChartMaxErrors
	if restore != nil {
		previewLimit, errorLimit = len(chart.Rows), len(chart.Rows)
	}
	res := QuickBooksChartResult{
		Format:      chart.Format,
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksChartPreviewRow, 0, min(len(chart.Rows), previewLimit)),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  make([]int64, 0),
		Summary: QuickBooksChartSummary{
			Rows: len(chart.Rows),
		},
		Starter: starter,
	}

	addPreview := func(row QuickBooksChartPreviewRow) {
		if len(res.PreviewRows) < previewLimit {
			res.PreviewRows = append(res.PreviewRows, row)
			return
		}
		res.PreviewTruncated = true
	}
	addError := func(rowNum int, message string) {
		res.Summary.Errors++
		if len(res.Errors) < errorLimit {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: message,
			})
			return
		}
		res.ErrorsTruncated = true
	}

	nowUTC := time.Now().UTC()

	linkedRows := make(map[string]int)
	if restore != nil {
		for row, recordID := range restore.applied {
			linkedRows[recordID] = row
		}
	}
	reuseBackupAccount := func(row int, existing chartAccountEntry, sourceCode string) error {
		if linkedRow := linkedRows[existing.recordID]; linkedRow != 0 && linkedRow != row {
			addError(row, "This destination account is already linked to another account in the backup.")
			return nil
		}
		if linkedRows[existing.recordID] == 0 {
			if commit {
				rec, err := txApp.FindRecordById(CollectionAccounts, existing.recordID)
				if err != nil {
					return err
				}
				if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountCreated, rec.Id, map[string]any{
					"account": snapshotAccount(txApp, rec), "attributes": AuditModelAttributes(rec),
					"quickbooks_backup": restore.reference(row), "reused": true,
				}); err != nil {
					return err
				}
			}
			linkedRows[existing.recordID] = row
			res.Summary.LinkedExisting++
		}
		res.Summary.SkippedExisting++
		addPreview(QuickBooksChartPreviewRow{Row: row, Code: existing.code, Name: existing.name,
			Action: QuickBooksChartActionSkipExists, AccountID: existing.publicID, SourceCode: sourceCode})
		return nil
	}

	for i, row := range chart.Rows {
		rowNum := row.Row
		if rowNum <= 0 {
			rowNum = i + 2
		}

		code := strings.TrimSpace(row.Code)
		name := strings.TrimSpace(row.Name)
		subtypeRaw := strings.ToLower(strings.TrimSpace(string(row.Subtype)))
		path := strings.TrimSpace(row.Path)
		pathKey := strings.ToLower(path)
		parentCode := strings.TrimSpace(row.ParentCode)
		parentLabel := strings.TrimSpace(row.ParentLabel)
		parentNumber := strings.TrimSpace(row.ParentNumber)
		description := strings.TrimSpace(row.Description)

		if code != "" {
			processedCodes[code] = true
		}
		if pathKey != "" {
			processedPaths[pathKey] = true
		}

		missingCode := code == "" && (pathKey == "" || chart.Format == quickbooks.FormatTemplate)
		if missingCode || name == "" || subtypeRaw == "" {
			addError(rowNum, "code, name and subtype are required.")
			continue
		}

		accountType, normalBalance, ok := accountClassForSubtype(subtypeRaw)
		if !ok {
			addError(rowNum, fmt.Sprintf("Unknown subtype '%s'. Valid values: %s", subtypeRaw, quickBooksValidSubtypeList))
			continue
		}

		// sourceCode is the backup's number when another account holds it and
		// the account is restored under a free number instead.
		sourceCode := ""
		if restore != nil {
			selected := restore.selected[rowNum]
			if prior, applied := restore.applied[rowNum]; applied {
				existing, found := restoreByID[prior]
				if !found {
					if selected {
						addError(rowNum, "The account previously restored from this backup has been removed.")
					}
					continue
				}
				byPath[pathKey] = existing
				if selected {
					if err := reuseBackupAccount(rowNum, existing, ""); err != nil {
						return QuickBooksChartResult{}, err
					}
				}
				continue
			}
			existing, found := byCode[code]
			if code == "" {
				existing, found = importedByPath[pathKey]
				if ambiguousNumberless[pathKey] {
					if selected {
						addError(rowNum, "Several destination accounts match this unnumbered backup account.")
					}
					continue
				}
			}

			if found || (code != "" && existingCodesFolded[strings.ToLower(code)]) {
				parentMatches := existing.parentRecordID == "" && parentLabel == ""
				if parent, ok := byPath[strings.ToLower(parentLabel)]; ok && parent.recordID != "" {
					parentMatches = existing.parentRecordID == parent.recordID
				}
				if !found || !parentMatches || !strings.EqualFold(existing.label, path) ||
					!strings.EqualFold(existing.name, name) || existing.subtype != subtypeRaw {
					if code == "" {
						if selected {
							addError(rowNum, "An existing account conflicts with this backup account's code, type or hierarchy.")
						}
						continue
					}
					// Another account holds the backup's number, as when the
					// starting chart numbers its built-in accounts differently.
					// Reuse an account with the same name, parent and type;
					// otherwise restore this one under a free number.
					if same, ok := restorePaths[pathKey]; ok {
						switch {
						case restorePathsAmbiguous[pathKey]:
							if selected {
								addError(rowNum, "Several existing accounts already use this backup account's name and parent.")
							}
						case same.accountType != accountType:
							if selected {
								addError(rowNum, "An existing account with this name and parent is a different type of account.")
							}
						default:
							byPath[pathKey] = same
							if selected {
								if err := reuseBackupAccount(rowNum, same, code); err != nil {
									return QuickBooksChartResult{}, err
								}
							}
						}
						continue
					}
					if !selected {
						continue
					}
					sourceCode = code
					code = unusedQuickBooksCode(code, taken)
					taken[strings.ToLower(code)] = true
				} else {
					byPath[pathKey] = existing
					if selected {
						if err := reuseBackupAccount(rowNum, existing, ""); err != nil {
							return QuickBooksChartResult{}, err
						}
					}
					continue
				}
			}
			if !selected {
				continue
			}
			if existing, ok := restorePaths[pathKey]; ok {
				// Built-in accounts such as Accounts Receivable or Retained
				// Earnings already exist under this app's numbers. Reuse one
				// when it is the same kind of account; the new code is dropped.
				switch {
				case restorePathsAmbiguous[pathKey]:
					addError(rowNum, "Several existing accounts already use this backup account's name and parent.")
				case existing.accountType != accountType:
					addError(rowNum, "An existing account with this name and parent is a different type of account.")
				default:
					byPath[pathKey] = existing
					if err := reuseBackupAccount(rowNum, existing, ""); err != nil {
						return QuickBooksChartResult{}, err
					}
				}
				continue
			}
		}

		if code == "" {
			if existing, exists := importedByPath[pathKey]; exists {
				byPath[pathKey] = existing
				res.Summary.SkippedExisting++
				addPreview(QuickBooksChartPreviewRow{
					Row:    rowNum,
					Code:   existing.code,
					Name:   name,
					Parent: nil,
					Action: QuickBooksChartActionSkipExists,
				})
				continue
			}

			if fieldErr := validateQuickBooksRowText("", name, description); fieldErr != "" {
				addError(rowNum, fieldErr)
				continue
			}

			code = unusedQuickBooksCode(name, taken)
			taken[strings.ToLower(code)] = true
		} else if existingCodes[code] {
			if pathKey != "" {
				if existing, ok := byCode[code]; ok {
					byPath[pathKey] = existing
				}
			}
			res.Summary.SkippedExisting++
			addPreview(QuickBooksChartPreviewRow{
				Row:    rowNum,
				Code:   code,
				Name:   name,
				Parent: nil,
				Action: QuickBooksChartActionSkipExists,
			})
			continue
		} else if fieldErr := validateQuickBooksRowText(code, name, description); fieldErr != "" {
			addError(rowNum, fieldErr)
			continue
		}

		if firstRow, dup := seenInFile[code]; dup {
			addError(rowNum, fmt.Sprintf("Duplicate code '%s' — already used on row %d. Account codes must be unique.", code, firstRow))
			continue
		}
		seenInFile[code] = rowNum

		var (
			parent    *chartAccountEntry
			parentErr string
		)
		if parentLabel != "" {
			parentKey := strings.ToLower(parentLabel)
			if found, ok := byPath[parentKey]; ok {
				cp := found
				parent = &cp
			} else if restore == nil && parentNumber != "" {
				if found, ok := byCode[parentNumber]; ok {
					cp := found
					parent = &cp
				}
			}
			parentErr = quickBooksParentError(parent, parentLabel, processedPaths[parentKey], pathsInFile[parentKey])
		} else if parentCode != "" {
			if parentCode == code {
				parentErr = "An account cannot be its own parent."
			} else {
				if found, ok := byCode[parentCode]; ok {
					cp := found
					parent = &cp
				}
				parentErr = quickBooksParentError(parent, parentCode, processedCodes[parentCode], codesInFile[parentCode])
			}
		}

		if parent != nil && parentErr == "" && parent.accountType != accountType {
			parentErr = "The parent account must be the same account type."
		}
		if parentErr != "" {
			addError(rowNum, parentErr)
			continue
		}

		var parentDisplay *string
		var parentPublicID int64
		if parent != nil {
			label := parent.label
			parentDisplay = &label
			parentPublicID = parent.publicID
		}

		entryLabel := path
		if entryLabel == "" {
			entryLabel = name
		}
		entry := chartAccountEntry{
			code:        code,
			accountType: accountType,
			label:       entryLabel,
		}

		if commit {
			norm := normalizedAccount{
				code:          code,
				name:          name,
				subtype:       subtypeRaw,
				description:   description,
				parentID:      parentPublicID,
				active:        true,
				accountType:   accountType,
				normalBalance: normalBalance,
			}
			if restore != nil {
				norm.quickBooksBackup = restore.reference(rowNum)
			}
			created, err := createAccount(txApp, tenant, norm, nowUTC)
			if err != nil {
				return QuickBooksChartResult{}, err
			}
			entry.publicID = created.ID
			res.Summary.Created++
			res.CreatedIDs = append(res.CreatedIDs, created.ID)
		}

		res.Summary.WouldCreate++
		preview := QuickBooksChartPreviewRow{Row: rowNum, Code: code, Name: name, Parent: parentDisplay, Action: QuickBooksChartActionCreate, SourceCode: sourceCode}
		if restore != nil {
			preview.AccountID = entry.publicID
			preview.ParentID = parentPublicID
		}
		addPreview(preview)

		byCode[code] = entry
		if pathKey != "" {
			byPath[pathKey] = entry
		}
	}

	return res, nil
}

func loadCompanyChartAccounts(ctx context.Context, txApp core.App, companyID string) ([]chartAccountSnapshot, error) {
	query := txApp.DB().NewQuery(`
		SELECT
			id,
			public_id,
			parent,
			code,
			name,
			type,
			subtype,
			deleted_at
		FROM ` + CollectionAccounts + `
		WHERE company = {:company}
		ORDER BY public_id ASC, id ASC
	`).Bind(dbx.Params{
		"company": companyID,
	})
	if ctx != nil {
		query = query.WithContext(ctx)
	}
	var rows []chartAccountSnapshot
	if err := query.All(&rows); err != nil {
		return nil, fmt.Errorf("load company accounts: %w", err)
	}
	return rows, nil
}

// accountDisplayPaths builds each account's colon-separated display path from
// root to leaf, matching QuickBooksAccountLabel::pathsOf(). It stops at missing
// parents or pre-existing parent cycles.
func accountDisplayPaths(accounts []chartAccountSnapshot) map[string]string {
	byID := make(map[string]chartAccountSnapshot, len(accounts))
	for _, acc := range accounts {
		byID[acc.RecordID] = acc
	}

	paths := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		names := []string{acc.Name}
		seen := map[string]bool{acc.RecordID: true}
		parentID := strings.TrimSpace(acc.ParentID)
		for parentID != "" && !seen[parentID] {
			parent, ok := byID[parentID]
			if !ok {
				break
			}
			seen[parentID] = true
			names = append(names, parent.Name)
			parentID = strings.TrimSpace(parent.ParentID)
		}
		for left, right := 0, len(names)-1; left < right; left, right = left+1, right-1 {
			names[left], names[right] = names[right], names[left]
		}
		paths[acc.RecordID] = strings.Join(names, ":")
	}
	return paths
}

// isQuickBooksCodeFromName reports whether code is one unusedQuickBooksCode
// would generate from name: the first 20 runes of name, or that prefix with a
// "-2", "-3", ... collision suffix. Seeded or explicitly numbered accounts do
// not match, so numberless QuickBooks rows are not merged into them.
func isQuickBooksCodeFromName(code, name string) bool {
	base := strings.ToLower(runePrefix(name, maxAccountCodeRunes))
	lowerCode := strings.ToLower(code)
	if lowerCode == base {
		return true
	}

	dash := strings.LastIndexByte(lowerCode, '-')
	if dash < 0 {
		return false
	}
	prefix := lowerCode[:dash]
	numStr := lowerCode[dash+1:]
	if numStr == "" {
		return false
	}
	for i := 0; i < len(numStr); i++ {
		if numStr[i] < '0' || numStr[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 2 {
		return false
	}

	keep := maxAccountCodeRunes - (len(numStr) + 1)
	if keep < 0 {
		return false
	}
	expectedPrefix := trimRightPHP(runePrefix(base, keep))
	return prefix == expectedPrefix
}

// unusedQuickBooksCode cuts name to 20 runes and appends "-2", "-3", ... when
// the candidate (case-insensitively) is already reserved in taken.
func unusedQuickBooksCode(name string, taken map[string]bool) string {
	base := runePrefix(name, maxAccountCodeRunes)
	code := base
	for n := 2; taken[strings.ToLower(code)]; n++ {
		suffix := "-" + strconv.Itoa(n)
		keep := maxAccountCodeRunes - len(suffix)
		if keep < 0 {
			keep = 0
		}
		code = trimRightPHP(runePrefix(base, keep)) + suffix
	}
	return code
}

func quickBooksParentError(parent *chartAccountEntry, parentName string, alreadyRead, inFile bool) string {
	switch {
	case parent != nil:
		return ""
	case alreadyRead:
		return fmt.Sprintf("Parent account '%s' has an error of its own, so this row cannot go under it.", parentName)
	case inFile:
		return fmt.Sprintf("Parent account '%s' must be listed above this row.", parentName)
	default:
		return fmt.Sprintf("Parent account '%s' is not in this file or the chart of accounts.", parentName)
	}
}

func validateQuickBooksRowText(code, name, description string) string {
	if code != "" && utf8.RuneCountInString(code) > maxAccountCodeRunes {
		return fmt.Sprintf("Account code exceeds %d characters.", maxAccountCodeRunes)
	}
	if utf8.RuneCountInString(name) > maxAccountNameRunes {
		return fmt.Sprintf("Account name exceeds %d characters.", maxAccountNameRunes)
	}
	if utf8.RuneCountInString(description) > maxLongTextBytes || len(description) > maxLongTextBytes {
		return fmt.Sprintf("Account description exceeds %d characters.", maxLongTextBytes)
	}
	if strings.ContainsAny(code, "\r\n\x00") || strings.ContainsAny(name, "\r\n\x00") || strings.ContainsRune(description, '\x00') {
		return "Account text contains unsupported control characters."
	}
	return ""
}

func runePrefix(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func trimRightPHP(s string) string {
	return strings.TrimRight(s, " \t\n\r\x00\v")
}
