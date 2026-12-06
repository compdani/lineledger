package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const (
	// DefaultBankStatementMatchDateToleranceDays mirrors
	// config('banking.statement_import.match.date_tolerance_days', 4).
	DefaultBankStatementMatchDateToleranceDays = 4

	// MaxBankStatementMatchDateToleranceDays bounds caller-supplied match windows.
	MaxBankStatementMatchDateToleranceDays = 365

	// Match confidence scores mirroring App\Services\Banking\Import\StatementMatcher.
	BankStatementMatchConfidenceExact    = 100
	BankStatementMatchConfidenceNear     = 85
	BankStatementMatchConfidenceMultiple = 60
	BankStatementMatchConfidenceAnyDate  = 50

	// Match reason strings mirroring Laravel StatementMatcher::match().
	bankStatementReasonExactMatch       = "Exact amount and date."
	bankStatementReasonNearMultiple     = "Amount matches several nearby entries."
	bankStatementReasonDifferentDate    = "Amount matches an entry on a different date."
	bankStatementReasonUnmatched        = "No matching entry — add it."
	bankStatementReasonCurrencyMismatch = "Statement currency does not match the bank account currency."

	// Audit action written when staged match verdicts are persisted.
	auditActionBankStatementMatched = "bank_statement_import.matched"
)

// BankStatementBillAllocation represents one suggested bill payment allocation
// persisted in bank_statement_lines.suggested_bill_allocations.
type BankStatementBillAllocation struct {
	BillID      int64 `json:"bill_id"`
	AmountCents Cents `json:"amount_cents"`
}

// BankStatementMatchInput configures a deterministic existing-ledger statement
// match run (read-only staff preview or staged match persistence).
//
// No network or AI provider calls are performed and no books (journal entries,
// journal lines, account balances, or reconciliations) are written.
type BankStatementMatchInput struct {
	ImportID int64 `json:"import_id"`

	// DateToleranceDays overrides the default 4-day near-date tolerance window.
	// Nil uses DefaultBankStatementMatchDateToleranceDays (4); &0 requires exact
	// calendar date matches in Pass A/B.
	DateToleranceDays *int `json:"date_tolerance_days,omitempty"`

	// IncludeSuggestions enables the separable deterministic suggestion layer.
	// Active bank rules run first, then description / MerchantKey history over
	// prior created lines, then active contact defaults for category and
	// purchase tax code. A category already chosen, or suggestion source
	// "user", is left alone. Defaults to true when nil.
	IncludeSuggestions *bool `json:"include_suggestions,omitempty"`

	// HistoryDays overrides the 365-day lookback window for deterministic
	// description history when positive. Zero uses DefaultBankStatementSuggestionHistoryDays.
	HistoryDays int `json:"history_days,omitempty"`

	// HistoryLimit overrides the 1000-row scan cap for deterministic
	// description history when positive. Zero uses DefaultBankStatementDescriptionHistoryLimit.
	HistoryLimit int `json:"history_limit,omitempty"`
}

// BankStatementMatchSummary mirrors Laravel StatementMatcher::match()'s summary counts.
type BankStatementMatchSummary struct {
	Total     int `json:"total"`
	Matched   int `json:"matched"`
	Suggested int `json:"suggested"`
	Unmatched int `json:"unmatched"`
	Duplicate int `json:"duplicate"`
}

// BankStatementMatchedCandidate exposes read-only context about the existing
// posted journal line matched or suggested for a staged statement line.
type BankStatementMatchedCandidate struct {
	JournalLineID  int64  `json:"journal_line_id"`
	JournalEntryID int64  `json:"journal_entry_id"`
	EntryNo        string `json:"entry_no"`
	EntryDate      string `json:"entry_date"`
	AmountCents    Cents  `json:"amount_cents"`
	CurrencyCode   string `json:"currency_code"`
	EntryMemo      string `json:"entry_memo,omitempty"`
	LineMemo       string `json:"line_memo,omitempty"`
}

// BankStatementMatchLinePreview pairs a statement line's verdict/suggestions
// with its matched or suggested ledger candidate preview (when any).
type BankStatementMatchLinePreview struct {
	Line      BankStatementLineResult        `json:"line"`
	Candidate *BankStatementMatchedCandidate `json:"candidate,omitempty"`
}

// BankStatementMatchResult is the transport-agnostic response for both
// PreviewBankStatementImportMatches (dry-run read-only preview) and
// MatchBankStatementImport (persisted staged verdicts, zero writes to books).
type BankStatementMatchResult struct {
	ImportID          int64                           `json:"import_id"`
	AccountID         int64                           `json:"account_id"`
	AccountCurrency   string                          `json:"account_currency"`
	StatementCurrency string                          `json:"statement_currency,omitempty"`
	CurrencyMismatch  bool                            `json:"currency_mismatch,omitempty"`
	Status            string                          `json:"status"`
	DateToleranceDays int                             `json:"date_tolerance_days"`
	Persisted         bool                            `json:"persisted"`
	Summary           BankStatementMatchSummary       `json:"summary"`
	Lines             []BankStatementMatchLinePreview `json:"lines"`
}

// PreviewBankStatementImportMatches computes a read-only staff preview of
// deterministic existing-ledger matches (and optional deterministic category/
// contact/tax suggestions) for a staged bank statement import.
//
// Live Banking authorization is enforced (`banking:read` / SectionBanking).
// Neither books nor staged import records are modified.
func (s *Service) PreviewBankStatementImportMatches(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementMatchInput,
) (BankStatementMatchResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementMatchResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementMatchResult{}, err
		}
	}

	opts, err := normalizeBankStatementMatchInput(input)
	if err != nil {
		return BankStatementMatchResult{}, err
	}

	var result BankStatementMatchResult
	err = s.app.RunInTransaction(func(app core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(app, actor, companyID, bankStatementImportReadAuthOptions)
		if err != nil {
			return err
		}
		plan, err := computeBankStatementMatchPlan(app, tenant.Company, opts, time.Now().UTC())
		if err != nil {
			return err
		}
		result, err = buildBankStatementMatchResult(app, tenant.Company.Id, plan, false)
		return err
	})
	return result, err
}

// MatchBankStatementImport runs deterministic existing-ledger matching (and
// optional deterministic suggestions) inside a single live-authorized write
// transaction, persisting verdicts onto the staged bank_statement_lines and
// transitioning the staged bank_statement_imports record to status "ready".
//
// Books (journal_entries, journal_lines, accounts, bank_reconciliations, bills)
// are never written in this slice.
func (s *Service) MatchBankStatementImport(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementMatchInput,
) (BankStatementMatchResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementMatchResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementMatchResult{}, err
		}
	}

	opts, err := normalizeBankStatementMatchInput(input)
	if err != nil {
		return BankStatementMatchResult{}, err
	}

	var out BankStatementMatchResult
	err = s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		nowUTC := time.Now().UTC()
		plan, planErr := computeBankStatementMatchPlan(txApp, tenant.Company, opts, nowUTC)
		if planErr != nil {
			return planErr
		}

		if persistErr := persistBankStatementMatchPlanInTx(txApp, plan); persistErr != nil {
			return persistErr
		}

		res, buildErr := buildBankStatementMatchResult(txApp, tenant.Company.Id, plan, true)
		if buildErr != nil {
			return buildErr
		}

		if auditErr := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementImport, auditActionBankStatementMatched, plan.importRec.Id, map[string]any{
			"public_id":           res.ImportID,
			"account_id":          res.AccountID,
			"status":              res.Status,
			"date_tolerance_days": res.DateToleranceDays,
			"currency_mismatch":   res.CurrencyMismatch,
			"line_count":          res.Summary.Total,
			"matched_count":       res.Summary.Matched,
			"suggested_count":     res.Summary.Suggested,
			"unmatched_count":     res.Summary.Unmatched,
			"duplicate_count":     res.Summary.Duplicate,
		}); auditErr != nil {
			return auditErr
		}

		out = res
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Internal plan, candidate loading, and deterministic matching engine
// ---------------------------------------------------------------------------

type normalizedMatchOptions struct {
	importID           int64
	dateToleranceDays  int
	includeSuggestions bool
	historyDays        int
	historyLimit       int
}

func normalizeBankStatementMatchInput(input BankStatementMatchInput) (normalizedMatchOptions, error) {
	if input.ImportID <= 0 || input.ImportID > MaxSafeCents {
		return normalizedMatchOptions{}, ErrBankStatementImportNotFound
	}
	tolerance := DefaultBankStatementMatchDateToleranceDays
	if input.DateToleranceDays != nil {
		if *input.DateToleranceDays < 0 || *input.DateToleranceDays > MaxBankStatementMatchDateToleranceDays {
			return normalizedMatchOptions{}, fmt.Errorf("%w: date_tolerance_days must be between 0 and %d", ErrInvalidBankStatementImport, MaxBankStatementMatchDateToleranceDays)
		}
		tolerance = *input.DateToleranceDays
	}
	if input.HistoryDays < 0 || input.HistoryDays > 3650 {
		return normalizedMatchOptions{}, fmt.Errorf("%w: history_days must be between 0 and 3650", ErrInvalidBankStatementImport)
	}
	if input.HistoryLimit < 0 || input.HistoryLimit > 10000 {
		return normalizedMatchOptions{}, fmt.Errorf("%w: history_limit must be between 0 and 10000", ErrInvalidBankStatementImport)
	}
	historyDays := input.HistoryDays
	if historyDays == 0 {
		historyDays = DefaultBankStatementSuggestionHistoryDays
	}
	historyLimit := input.HistoryLimit
	if historyLimit == 0 {
		historyLimit = DefaultBankStatementDescriptionHistoryLimit
	}
	includeSuggestions := true
	if input.IncludeSuggestions != nil {
		includeSuggestions = *input.IncludeSuggestions
	}
	return normalizedMatchOptions{
		importID:           input.ImportID,
		dateToleranceDays:  tolerance,
		includeSuggestions: includeSuggestions,
		historyDays:        historyDays,
		historyLimit:       historyLimit,
	}, nil
}

type ledgerCandidate struct {
	RecordID       string
	PublicID       int64
	JournalEntryID int64
	EntryNo        string
	EntryDate      string
	EntryTime      time.Time
	SignedCents    Cents
	CurrencyCode   string
	EntryMemo      string
	LineMemo       string
	Claimed        bool
}

type stagedLineWork struct {
	rec       *core.Record
	publicID  int64
	lineOrder int
	txnDate   string
	txnTime   time.Time
	amount    Cents
	desc      string
	fp        string

	// Existing suggestion fields loaded from the staged record (preserved
	// idempotently when the line remains unmatched).
	existingSuggestedAccountRecID       string
	existingSuggestedContactRecID       string
	existingSuggestedBillRecID          string
	existingSuggestedBillAllocationsRaw string
	existingSuggestedTaxRecID           string
	existingSuggestedSecondaryTaxRecID  string
	existingSuggestionSource            string
	existingMatchReason                 string

	// Computed match verdict.
	matchStatus   string
	matchedCand   *ledgerCandidate
	hasConfidence bool
	confidence    int
	matchReason   string

	// Computed suggestion fields (only non-empty for unmatched lines).
	suggestedAccountRecID       string
	suggestedContactRecID       string
	suggestedBillRecID          string
	suggestedBillAllocationsRaw string
	suggestedTaxRecID           string
	suggestedSecondaryTaxRecID  string
	suggestionSource            string
}

func (w *stagedLineWork) hasExistingSuggestion() bool {
	if w.existingSuggestedAccountRecID != "" || w.existingSuggestedBillRecID != "" {
		return true
	}
	raw := strings.TrimSpace(w.existingSuggestedBillAllocationsRaw)
	return raw != "" && raw != "null" && raw != "[]"
}

type bankStatementMatchPlan struct {
	importRec         *core.Record
	importPublicID    int64
	accountRec        *core.Record
	accountPublicID   int64
	accountCurrency   string
	statementCurrency string
	currencyMismatch  bool
	toleranceDays     int
	summary           BankStatementMatchSummary
	// linesInDisplayOrder preserves (line_order ASC, public_id ASC) for output.
	linesInDisplayOrder []*stagedLineWork
}

func computeBankStatementMatchPlan(
	app core.App,
	company *core.Record,
	opts normalizedMatchOptions,
	nowUTC time.Time,
) (*bankStatementMatchPlan, error) {
	impRec, err := findBankStatementImportByPublicID(app, company.Id, opts.importID)
	if err != nil {
		return nil, err
	}

	status := impRec.GetString("status")
	switch status {
	case BankStatementImportStatusParsed, BankStatementImportStatusMatching, BankStatementImportStatusReady:
		// Eligible for matching preview / staged matching.
	case BankStatementImportStatusCommitted:
		return nil, fmt.Errorf("%w: committed import %d cannot be re-matched", ErrBankStatementImportConflict, opts.importID)
	default:
		return nil, fmt.Errorf("%w: import %d in status %q must be parsed before matching", ErrBankStatementImportConflict, opts.importID, status)
	}

	bankAcc, err := app.FindRecordById(CollectionAccounts, impRec.GetString("account"))
	if err != nil || bankAcc == nil || bankAcc.GetString("company") != company.Id || bankAcc.GetString("deleted_at") != "" {
		return nil, fmt.Errorf("%w: staged import account is no longer available", ErrBankStatementImportConflict)
	}
	subtype := strings.TrimSpace(bankAcc.GetString("subtype"))
	if subtype != "bank" && subtype != "credit_card" {
		return nil, fmt.Errorf("%w: account subtype %q is not bank or credit_card", ErrInvalidBankStatementImport, subtype)
	}
	accountPubID, err := int64FromRecord(bankAcc, "public_id")
	if err != nil {
		return nil, err
	}

	homeCurrency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if homeCurrency == "" {
		homeCurrency = "USD"
	}
	accRawCurrency := strings.ToUpper(strings.TrimSpace(bankAcc.GetString("currency_code")))
	isForeign := accRawCurrency != "" && accRawCurrency != homeCurrency
	accountCurrency := homeCurrency
	if isForeign {
		accountCurrency = accRawCurrency
	}

	var meta BankStatementImportParseMeta
	if rawMeta := strings.TrimSpace(impRec.GetString("parse_meta")); rawMeta != "" && rawMeta != "null" {
		if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
			return nil, fmt.Errorf("%w: invalid staged statement metadata", ErrBankStatementImportConflict)
		}
	}
	statementCurrency := strings.ToUpper(strings.TrimSpace(meta.Currency))
	currencyMismatch := statementCurrency != "" && statementCurrency != accountCurrency

	lineRecs, err := app.FindRecordsByFilter(
		CollectionBankStatementLines,
		"company = {:company} && bank_statement_import = {:imp}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": company.Id, "imp": impRec.Id},
	)
	if err != nil {
		return nil, fmt.Errorf("load bank statement lines for matching: %w", err)
	}

	displayLines := make([]*stagedLineWork, 0, len(lineRecs))
	matchOrder := make([]*stagedLineWork, 0, len(lineRecs))
	for _, lr := range lineRecs {
		if lr.GetString("account") != bankAcc.Id {
			return nil, fmt.Errorf("%w: staged statement line account mismatch", ErrBankStatementImportConflict)
		}
		if strings.TrimSpace(lr.GetString("created_journal_entry")) != "" {
			return nil, fmt.Errorf("%w: import %d already has lines linked to created journal entries", ErrBankStatementImportConflict, opts.importID)
		}
		pubID, err := int64FromRecord(lr, "public_id")
		if err != nil {
			return nil, err
		}
		orderVal, err := int64FromRecord(lr, "line_order")
		if err != nil {
			return nil, err
		}
		amt, err := CentsFromRecord(lr.GetFloat("amount_cents"))
		if err != nil {
			return nil, err
		}
		txnDate := strings.TrimSpace(lr.GetString("txn_date"))
		txnTime, err := time.Parse(time.DateOnly, txnDate)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid statement line txn_date %q", ErrInvalidBankStatementImport, txnDate)
		}
		w := &stagedLineWork{
			rec:                                 lr,
			publicID:                            pubID,
			lineOrder:                           int(orderVal),
			txnDate:                             txnDate,
			txnTime:                             txnTime,
			amount:                              amt,
			desc:                                lr.GetString("description"),
			fp:                                  lr.GetString("fingerprint"),
			existingSuggestedAccountRecID:       strings.TrimSpace(lr.GetString("suggested_account")),
			existingSuggestedContactRecID:       strings.TrimSpace(lr.GetString("suggested_contact")),
			existingSuggestedBillRecID:          strings.TrimSpace(lr.GetString("suggested_bill")),
			existingSuggestedBillAllocationsRaw: strings.TrimSpace(lr.GetString("suggested_bill_allocations")),
			existingSuggestedTaxRecID:           strings.TrimSpace(lr.GetString("suggested_tax_code")),
			existingSuggestedSecondaryTaxRecID:  strings.TrimSpace(lr.GetString("suggested_secondary_tax_code")),
			existingSuggestionSource:            strings.TrimSpace(lr.GetString("suggestion_source")),
			existingMatchReason:                 lr.GetString("match_reason"),
		}
		displayLines = append(displayLines, w)
		matchOrder = append(matchOrder, w)
	}

	// Laravel StatementMatcher::match() evaluates lines ordered by (txn_date ASC, id ASC).
	sort.Slice(matchOrder, func(i, j int) bool {
		if matchOrder[i].txnDate != matchOrder[j].txnDate {
			return matchOrder[i].txnDate < matchOrder[j].txnDate
		}
		return matchOrder[i].publicID < matchOrder[j].publicID
	})

	committedFingerprints, err := loadCommittedFingerprintsInTx(app, company.Id, bankAcc.Id, impRec.Id)
	if err != nil {
		return nil, err
	}

	var available map[Cents][]*ledgerCandidate
	if !currencyMismatch {
		available, err = loadCandidateBookLines(app, company.Id, bankAcc.Id, accountCurrency, isForeign, impRec.Id)
		if err != nil {
			return nil, err
		}
	} else {
		available = map[Cents][]*ledgerCandidate{}
	}

	summary := evaluateStatementMatches(matchOrder, committedFingerprints, available, opts.dateToleranceDays, currencyMismatch)

	if opts.includeSuggestions && !currencyMismatch {
		if err := applyDeterministicSuggestions(
			app,
			company,
			bankAcc.Id,
			impRec.Id,
			matchOrder,
			opts.historyDays,
			opts.historyLimit,
			nowUTC,
		); err != nil {
			return nil, err
		}
	}

	return &bankStatementMatchPlan{
		importRec:           impRec,
		importPublicID:      opts.importID,
		accountRec:          bankAcc,
		accountPublicID:     accountPubID,
		accountCurrency:     accountCurrency,
		statementCurrency:   statementCurrency,
		currencyMismatch:    currencyMismatch,
		toleranceDays:       opts.dateToleranceDays,
		summary:             summary,
		linesInDisplayOrder: displayLines,
	}, nil
}

// evaluateStatementMatches implements Laravel StatementMatcher::match()'s
// deterministic greedy one-to-one 3-pass matching algorithm:
//
//   - Stage 0: duplicate split (already committed on same bank account, or repeated
//     within the same statement file) — duplicates never claim a candidate.
//   - Pass A: exact amount and exact calendar date (confidence 100, claims candidate).
//   - Pass B: exact amount within date tolerance; unique candidate auto-matches
//     (confidence 85, claims candidate), multiple candidates suggest the nearest
//     by date without claiming (confidence 60).
//   - Pass C: exact amount outside the date window suggests the first remaining
//     unclaimed candidate without claiming (confidence 50); otherwise unmatched.
func evaluateStatementMatches(
	lines []*stagedLineWork,
	seenFingerprints map[string]struct{},
	available map[Cents][]*ledgerCandidate,
	toleranceDays int,
	currencyMismatch bool,
) BankStatementMatchSummary {
	summary := BankStatementMatchSummary{Total: len(lines)}

	// Stage 0 — split duplicates first so they never claim a candidate.
	active := make([]*stagedLineWork, 0, len(lines))
	for _, line := range lines {
		if line.fp != "" {
			if _, seen := seenFingerprints[line.fp]; seen {
				line.matchStatus = StatementLineMatchStatusDuplicate
				line.matchedCand = nil
				line.hasConfidence = false
				line.confidence = 0
				line.matchReason = bankStatementDuplicateReason
				summary.Duplicate++
				continue
			}
			seenFingerprints[line.fp] = struct{}{}
		}
		active = append(active, line)
	}

	resolved := make([]bool, len(active))

	// Pass A — exact amount and exact date.
	for i, line := range active {
		if cand := claimExactCandidate(available[line.amount], line.txnDate); cand != nil {
			line.matchStatus = StatementLineMatchStatusMatched
			line.matchedCand = cand
			line.hasConfidence = true
			line.confidence = BankStatementMatchConfidenceExact
			line.matchReason = bankStatementReasonExactMatch
			summary.Matched++
			resolved[i] = true
		}
	}

	// Pass B — exact amount within toleranceDays; unique candidate claims,
	// multiple candidates suggest nearest by date without claiming.
	for i, line := range active {
		if resolved[i] {
			continue
		}
		near := candidatesWithinDays(available[line.amount], line.txnTime, toleranceDays)
		switch {
		case len(near) == 1:
			near[0].cand.Claimed = true
			line.matchStatus = StatementLineMatchStatusMatched
			line.matchedCand = near[0].cand
			line.hasConfidence = true
			line.confidence = BankStatementMatchConfidenceNear
			line.matchReason = fmt.Sprintf("%d-day amount match.", toleranceDays)
			summary.Matched++
			resolved[i] = true
		case len(near) > 1:
			line.matchStatus = StatementLineMatchStatusSuggested
			line.matchedCand = near[0].cand
			line.hasConfidence = true
			line.confidence = BankStatementMatchConfidenceMultiple
			line.matchReason = bankStatementReasonNearMultiple
			summary.Suggested++
			resolved[i] = true
		}
	}

	// Pass C — exact amount outside date window suggests without claiming;
	// otherwise unmatched (carrying forward any existing suggestions idempotently).
	for i, line := range active {
		if resolved[i] {
			continue
		}
		if cand := firstUnclaimedCandidate(available[line.amount]); cand != nil {
			line.matchStatus = StatementLineMatchStatusSuggested
			line.matchedCand = cand
			line.hasConfidence = true
			line.confidence = BankStatementMatchConfidenceAnyDate
			line.matchReason = bankStatementReasonDifferentDate
			summary.Suggested++
			continue
		}

		line.matchStatus = StatementLineMatchStatusUnmatched
		line.matchedCand = nil
		line.hasConfidence = false
		line.confidence = 0
		if currencyMismatch {
			line.matchReason = bankStatementReasonCurrencyMismatch
		} else {
			line.matchReason = bankStatementReasonUnmatched
		}
		// Preserve any pre-populated suggestion fields on unmatched lines so
		// re-running matching + suggestions is idempotent.
		if !currencyMismatch {
			line.suggestedAccountRecID = line.existingSuggestedAccountRecID
			line.suggestedContactRecID = line.existingSuggestedContactRecID
			line.suggestedBillRecID = line.existingSuggestedBillRecID
			line.suggestedBillAllocationsRaw = line.existingSuggestedBillAllocationsRaw
			line.suggestedTaxRecID = line.existingSuggestedTaxRecID
			line.suggestedSecondaryTaxRecID = line.existingSuggestedSecondaryTaxRecID
			line.suggestionSource = line.existingSuggestionSource
			if line.hasExistingSuggestion() && strings.TrimSpace(line.existingMatchReason) != "" {
				line.matchReason = line.existingMatchReason
			}
		}
		summary.Unmatched++
	}

	return summary
}

func claimExactCandidate(pool []*ledgerCandidate, txnDate string) *ledgerCandidate {
	for _, c := range pool {
		if c.Claimed {
			continue
		}
		if c.EntryDate == txnDate {
			c.Claimed = true
			return c
		}
	}
	return nil
}

type nearCandidate struct {
	cand *ledgerCandidate
	days int
}

func candidatesWithinDays(pool []*ledgerCandidate, txnTime time.Time, toleranceDays int) []nearCandidate {
	var matches []nearCandidate
	for _, c := range pool {
		if c.Claimed {
			continue
		}
		days := absDaysDiff(c.EntryTime, txnTime)
		if days <= toleranceDays {
			matches = append(matches, nearCandidate{cand: c, days: days})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].days != matches[j].days {
			return matches[i].days < matches[j].days
		}
		return matches[i].cand.PublicID < matches[j].cand.PublicID
	})
	return matches
}

func firstUnclaimedCandidate(pool []*ledgerCandidate) *ledgerCandidate {
	for _, c := range pool {
		if !c.Claimed {
			return c
		}
	}
	return nil
}

func absDaysDiff(a, b time.Time) int {
	diff := a.Sub(b)
	if diff < 0 {
		diff = -diff
	}
	return int(diff / (24 * time.Hour))
}

// loadCandidateBookLines loads uncleared, unmarked, unreconciled, uncommitted,
// posted, non-voided (and without unsettled void reversals) journal lines on
// one company's bank or credit-card account, keyed by their signed amount in
// the account's own currency (AccountCurrencyAmounts parity) and ordered
// deterministically by journal_lines.public_id ASC.
func loadCandidateBookLines(
	app core.App,
	companyID string,
	bankAccountRecordID string,
	accountCurrency string,
	isForeign bool,
	excludeImportRecordID string,
) (map[Cents][]*ledgerCandidate, error) {
	markedPubIDs, err := loadInProgressMarkedLinePublicIDs(app, companyID, bankAccountRecordID)
	if err != nil {
		return nil, err
	}
	committedLineRecordIDs, err := loadCommittedMatchedJournalLineRecordIDs(app, companyID, bankAccountRecordID, excludeImportRecordID)
	if err != nil {
		return nil, err
	}

	type candidateRow struct {
		RecordID           string `db:"id"`
		PublicID           int64  `db:"public_id"`
		JournalEntryRecID  string `db:"journal_entry"`
		JournalEntryPubID  int64  `db:"journal_entry_public_id"`
		EntryNo            string `db:"entry_no"`
		EntryDate          string `db:"entry_date"`
		EntryMemo          string `db:"entry_memo"`
		LineMemo           string `db:"line_memo"`
		DebitCents         int64  `db:"debit_cents"`
		CreditCents        int64  `db:"credit_cents"`
		CurrencyCode       string `db:"currency_code"`
		ForeignDebitCents  int64  `db:"foreign_debit_cents"`
		ForeignCreditCents int64  `db:"foreign_credit_cents"`
		StatementFigure    int    `db:"statement_figure"`
		VoidOrigEntryRecID string `db:"void_orig_entry_id"`
	}

	statementFigureExpr := "0"
	if isForeign {
		statementFigureExpr = bankStatementFigureSQL
	}

	var rows []candidateRow
	query := `
		SELECT jl.id,
		       jl.public_id,
		       jl.journal_entry,
		       je.public_id AS journal_entry_public_id,
		       je.entry_no,
		       CASE WHEN jl.entry_date != '' THEN jl.entry_date ELSE je.entry_date END AS entry_date,
		       je.memo AS entry_memo,
		       jl.memo AS line_memo,
		       jl.debit_cents,
		       jl.credit_cents,
		       jl.currency_code,
		       jl.foreign_debit_cents,
		       jl.foreign_credit_cents,
		       ` + statementFigureExpr + ` AS statement_figure,
		       COALESCE((
		           SELECT v.id
		           FROM ` + CollectionJournalEntries + ` AS v
		           WHERE v.company = jl.company
		             AND v.reversed_by_entry = jl.journal_entry
		             AND v.voided_at != ''
		           LIMIT 1
		       ), '') AS void_orig_entry_id
		FROM ` + CollectionJournalLines + ` AS jl
		INNER JOIN ` + CollectionJournalEntries + ` AS je
		        ON je.id = jl.journal_entry
		       AND je.company = jl.company
		WHERE jl.company = {:company}
		  AND jl.account = {:account}
		  AND jl.is_posted = 1
		  AND jl.cleared_at = ''
		  AND jl.bank_reconciliation = ''
		  AND je.is_posted = 1
		  AND je.voided_at = ''
		ORDER BY jl.public_id ASC
	`
	if err := app.DB().NewQuery(query).Bind(dbx.Params{
		"company": companyID,
		"account": bankAccountRecordID,
	}).All(&rows); err != nil {
		return nil, fmt.Errorf("query candidate book lines: %w", err)
	}

	voidPairSettledCache := make(map[string]bool)
	byAmount := make(map[Cents][]*ledgerCandidate)

	for _, r := range rows {
		// Exclude lines already marked on an in-progress bank reconciliation.
		if _, marked := markedPubIDs[r.PublicID]; marked {
			continue
		}
		// Exclude lines already matched/created on a committed statement import.
		if _, committed := committedLineRecordIDs[r.RecordID]; committed {
			continue
		}

		// Exclude unsettled void reversals (JournalLine::scopeWithoutUnsettledVoids parity).
		if r.VoidOrigEntryRecID != "" {
			settled, cached := voidPairSettledCache[r.VoidOrigEntryRecID]
			if !cached {
				var checkErr error
				settled, checkErr = isVoidPairSettledOnAccount(app, companyID, bankAccountRecordID, r.VoidOrigEntryRecID, r.JournalEntryRecID, markedPubIDs)
				if checkErr != nil {
					return nil, checkErr
				}
				voidPairSettledCache[r.VoidOrigEntryRecID] = settled
			}
			if !settled {
				continue
			}
		}

		// Compute signed amount in the bank account's own currency.
		var signedRaw int64
		if !isForeign {
			signedRaw = r.DebitCents - r.CreditCents
		} else {
			lineCurrency := strings.ToUpper(strings.TrimSpace(r.CurrencyCode))
			switch {
			case lineCurrency == accountCurrency:
				signedRaw = r.ForeignDebitCents - r.ForeignCreditCents
			case lineCurrency == "" && r.StatementFigure == 1:
				signedRaw = r.DebitCents - r.CreditCents
			default:
				signedRaw = 0
			}
			if signedRaw == 0 {
				continue
			}
		}

		signed, err := NewCents(signedRaw)
		if err != nil {
			return nil, err
		}
		entryTime, err := time.Parse(time.DateOnly, strings.TrimSpace(r.EntryDate))
		if err != nil {
			continue
		}

		byAmount[signed] = append(byAmount[signed], &ledgerCandidate{
			RecordID:       r.RecordID,
			PublicID:       r.PublicID,
			JournalEntryID: r.JournalEntryPubID,
			EntryNo:        r.EntryNo,
			EntryDate:      strings.TrimSpace(r.EntryDate),
			EntryTime:      entryTime,
			SignedCents:    signed,
			CurrencyCode:   accountCurrency,
			EntryMemo:      r.EntryMemo,
			LineMemo:       r.LineMemo,
		})
	}

	return byAmount, nil
}

func loadInProgressMarkedLinePublicIDs(app core.App, companyID, bankAccountRecordID string) (map[int64]struct{}, error) {
	recs, err := app.FindRecordsByFilter(
		CollectionBankReconciliations,
		"company = {:company} && account = {:account} && status = {:status}",
		"",
		0,
		0,
		dbx.Params{
			"company": companyID,
			"account": bankAccountRecordID,
			"status":  BankReconciliationStatusInProgress,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("load in-progress reconciliation marked lines: %w", err)
	}
	out := make(map[int64]struct{})
	for _, rec := range recs {
		for _, id := range decodeMarkedLineIDs(rec) {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

func loadCommittedMatchedJournalLineRecordIDs(
	app core.App,
	companyID string,
	bankAccountRecordID string,
	excludeImportRecordID string,
) (map[string]struct{}, error) {
	var ids []string
	if err := app.DB().NewQuery(`
		SELECT DISTINCT l.matched_journal_line
		FROM ` + CollectionBankStatementLines + ` AS l
		INNER JOIN ` + CollectionBankStatementImports + ` AS i
		        ON i.id = l.bank_statement_import
		       AND i.company = l.company
		WHERE l.company = {:company}
		  AND l.account = {:account}
		  AND i.status = {:status}
		  AND l.bank_statement_import != {:exclude}
		  AND l.matched_journal_line != ''
		  AND l.match_status IN ({:matched}, {:created})
	`).Bind(dbx.Params{
		"company": companyID,
		"account": bankAccountRecordID,
		"status":  BankStatementImportStatusCommitted,
		"exclude": excludeImportRecordID,
		"matched": StatementLineMatchStatusMatched,
		"created": StatementLineMatchStatusCreated,
	}).Column(&ids); err != nil {
		return nil, fmt.Errorf("query committed matched journal lines: %w", err)
	}
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

// bankStatementFigureSQL recognizes legacy bank entries written in statement
// units and their reversals. Callers join journal lines as jl and entries as je.
const bankStatementFigureSQL = `
			CASE WHEN (
				je.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				OR EXISTS (
					SELECT 1
					FROM ` + CollectionJournalEntries + ` AS orig
					WHERE orig.id = je.reverses_entry
					  AND orig.company = je.company
					  AND orig.source_kind IN ('bank_statement_import', 'bank_reconciliation')
					  AND NOT EXISTS (
						  SELECT 1
						  FROM ` + CollectionJournalLines + ` AS orig_line
						  WHERE orig_line.journal_entry = orig.id
							AND orig_line.company = orig.company
							AND orig_line.account = jl.account
							AND orig_line.currency_code != ''
					  )
				)
			) THEN 1 ELSE 0 END`

// isVoidPairSettledOnAccount reports whether either half of a voided entry pair
// (original or reversal) has any line on bankAccountRecordID that is cleared,
// stamped to a reconciliation, or marked in an in-progress reconciliation.
func isVoidPairSettledOnAccount(
	app core.App,
	companyID string,
	bankAccountRecordID string,
	origEntryRecID string,
	reversalEntryRecID string,
	markedPubIDs map[int64]struct{},
) (bool, error) {
	type pairLineRow struct {
		PublicID           int64  `db:"public_id"`
		ClearedAt          string `db:"cleared_at"`
		BankReconciliation string `db:"bank_reconciliation"`
	}
	var rows []pairLineRow
	if err := app.DB().NewQuery(`
		SELECT public_id, cleared_at, bank_reconciliation
		FROM ` + CollectionJournalLines + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND (journal_entry = {:orig} OR journal_entry = {:rev})
	`).Bind(dbx.Params{
		"company": companyID,
		"account": bankAccountRecordID,
		"orig":    origEntryRecID,
		"rev":     reversalEntryRecID,
	}).All(&rows); err != nil {
		return false, fmt.Errorf("check void pair settlement: %w", err)
	}
	for _, r := range rows {
		if strings.TrimSpace(r.ClearedAt) != "" || strings.TrimSpace(r.BankReconciliation) != "" {
			return true, nil
		}
		if _, marked := markedPubIDs[r.PublicID]; marked {
			return true, nil
		}
	}
	return false, nil
}

// ---------------------------------------------------------------------------
// Staged persistence & result projection
// ---------------------------------------------------------------------------

func persistBankStatementMatchPlanInTx(txApp core.App, plan *bankStatementMatchPlan) error {
	for _, w := range plan.linesInDisplayOrder {
		lr := w.rec
		lr.Set("match_status", w.matchStatus)
		if w.matchedCand != nil {
			lr.Set("matched_journal_line", w.matchedCand.RecordID)
		} else {
			lr.Set("matched_journal_line", "")
		}
		if w.hasConfidence {
			lr.Set("has_match_confidence", true)
			lr.Set("match_confidence", w.confidence)
		} else {
			lr.Set("has_match_confidence", false)
			lr.Set("match_confidence", 0)
		}
		lr.Set("match_reason", truncateRunes(w.matchReason, bankStatementMaxShortFieldRunes))

		if w.matchStatus == StatementLineMatchStatusUnmatched {
			lr.Set("suggested_account", w.suggestedAccountRecID)
			lr.Set("suggested_contact", w.suggestedContactRecID)
			lr.Set("suggested_bill", w.suggestedBillRecID)
			lr.Set("suggested_tax_code", w.suggestedTaxRecID)
			lr.Set("suggested_secondary_tax_code", w.suggestedSecondaryTaxRecID)
			lr.Set("suggestion_source", w.suggestionSource)
		} else {
			lr.Set("suggested_account", "")
			lr.Set("suggested_contact", "")
			lr.Set("suggested_bill", "")
			lr.Set("suggested_bill_allocations", nil)
			lr.Set("suggested_tax_code", "")
			lr.Set("suggested_secondary_tax_code", "")
			lr.Set("suggestion_source", "")
		}

		if err := txApp.Save(lr); err != nil {
			return fmt.Errorf("save matched bank statement line %d: %w", w.publicID, err)
		}
	}

	plan.importRec.Set("line_count", plan.summary.Total)
	plan.importRec.Set("matched_count", plan.summary.Matched)
	plan.importRec.Set("duplicate_count", plan.summary.Duplicate)
	plan.importRec.Set("status", BankStatementImportStatusReady)
	if err := txApp.Save(plan.importRec); err != nil {
		return fmt.Errorf("update bank statement import match counts: %w", err)
	}
	return nil
}

func buildBankStatementMatchResult(
	app core.App,
	companyID string,
	plan *bankStatementMatchPlan,
	persisted bool,
) (BankStatementMatchResult, error) {
	lines := make([]BankStatementMatchLinePreview, 0, len(plan.linesInDisplayOrder))
	for _, w := range plan.linesInDisplayOrder {
		base, err := buildBankStatementLineResult(app, companyID, plan.importPublicID, plan.accountPublicID, w.rec)
		if err != nil {
			return BankStatementMatchResult{}, err
		}

		// Overlay computed verdicts so dry-run previews and persisted runs return
		// identical line projections.
		base.MatchStatus = w.matchStatus
		base.MatchReason = truncateRunes(w.matchReason, bankStatementMaxShortFieldRunes)
		if w.hasConfidence {
			c := w.confidence
			base.MatchConfidence = &c
		} else {
			base.MatchConfidence = nil
		}

		var candPreview *BankStatementMatchedCandidate
		if w.matchedCand != nil {
			jlPub := w.matchedCand.PublicID
			base.MatchedJournalLineID = &jlPub
			candPreview = &BankStatementMatchedCandidate{
				JournalLineID:  w.matchedCand.PublicID,
				JournalEntryID: w.matchedCand.JournalEntryID,
				EntryNo:        w.matchedCand.EntryNo,
				EntryDate:      w.matchedCand.EntryDate,
				AmountCents:    w.matchedCand.SignedCents,
				CurrencyCode:   w.matchedCand.CurrencyCode,
				EntryMemo:      w.matchedCand.EntryMemo,
				LineMemo:       w.matchedCand.LineMemo,
			}
		} else {
			base.MatchedJournalLineID = nil
		}

		if w.matchStatus == StatementLineMatchStatusUnmatched {
			base.SuggestedAccountID = optionalRecordPublicID(app, CollectionAccounts, companyID, w.suggestedAccountRecID)
			base.SuggestedContactID = optionalRecordPublicID(app, CollectionContacts, companyID, w.suggestedContactRecID)
			base.SuggestedBillID = optionalRecordPublicID(app, CollectionBills, companyID, w.suggestedBillRecID)
			base.SuggestedBillAllocations = decodeBillAllocations(w.suggestedBillAllocationsRaw)
			base.SuggestedTaxCodeID = optionalRecordPublicID(app, CollectionTaxCodes, companyID, w.suggestedTaxRecID)
			base.SuggestedSecondaryTaxCodeID = optionalRecordPublicID(app, CollectionTaxCodes, companyID, w.suggestedSecondaryTaxRecID)
			base.SuggestionSource = w.suggestionSource
		} else {
			base.SuggestedAccountID = nil
			base.SuggestedContactID = nil
			base.SuggestedBillID = nil
			base.SuggestedBillAllocations = nil
			base.SuggestedTaxCodeID = nil
			base.SuggestedSecondaryTaxCodeID = nil
			base.SuggestionSource = ""
		}

		lines = append(lines, BankStatementMatchLinePreview{
			Line:      base,
			Candidate: candPreview,
		})
	}

	status := plan.importRec.GetString("status")
	if persisted {
		status = BankStatementImportStatusReady
	}

	return BankStatementMatchResult{
		ImportID:          plan.importPublicID,
		AccountID:         plan.accountPublicID,
		AccountCurrency:   plan.accountCurrency,
		StatementCurrency: plan.statementCurrency,
		CurrencyMismatch:  plan.currencyMismatch,
		Status:            status,
		DateToleranceDays: plan.toleranceDays,
		Persisted:         persisted,
		Summary:           plan.summary,
		Lines:             lines,
	}, nil
}

// buildBankStatementLineResult projects one bank_statement_lines record into
// BankStatementLineResult, shared by GetBankStatementImport and match previews.
func buildBankStatementLineResult(
	app core.App,
	companyID string,
	importPublicID int64,
	accountPublicID int64,
	lr *core.Record,
) (BankStatementLineResult, error) {
	lPubID, err := int64FromRecord(lr, "public_id")
	if err != nil {
		return BankStatementLineResult{}, err
	}
	orderVal, err := int64FromRecord(lr, "line_order")
	if err != nil {
		return BankStatementLineResult{}, err
	}
	amt, err := CentsFromRecord(lr.GetFloat("amount_cents"))
	if err != nil {
		return BankStatementLineResult{}, err
	}
	bal, err := optionalCentsFromRecord(lr, "has_balance", "balance_cents")
	if err != nil {
		return BankStatementLineResult{}, err
	}
	var confPtr *int
	if lr.GetBool("has_match_confidence") {
		cVal, err := int64FromRecord(lr, "match_confidence")
		if err != nil {
			return BankStatementLineResult{}, err
		}
		ci := int(cVal)
		confPtr = &ci
	}
	var rawMap map[string]string
	if rawStr := strings.TrimSpace(lr.GetString("raw")); rawStr != "" && rawStr != "null" {
		_ = json.Unmarshal([]byte(rawStr), &rawMap)
	}

	return BankStatementLineResult{
		ID:                          lPubID,
		RecordID:                    lr.Id,
		ImportID:                    importPublicID,
		AccountID:                   accountPublicID,
		LineOrder:                   int(orderVal),
		TxnDate:                     lr.GetString("txn_date"),
		AmountCents:                 amt,
		Description:                 lr.GetString("description"),
		CheckNumber:                 lr.GetString("check_number"),
		Reference:                   lr.GetString("reference"),
		ExternalID:                  lr.GetString("external_id"),
		Fingerprint:                 lr.GetString("fingerprint"),
		BalanceCents:                bal,
		Raw:                         rawMap,
		MatchStatus:                 lr.GetString("match_status"),
		MatchConfidence:             confPtr,
		MatchReason:                 lr.GetString("match_reason"),
		MatchedJournalLineID:        optionalRecordPublicID(app, CollectionJournalLines, companyID, lr.GetString("matched_journal_line")),
		CreatedJournalEntryID:       optionalRecordPublicID(app, CollectionJournalEntries, companyID, lr.GetString("created_journal_entry")),
		SuggestedAccountID:          optionalRecordPublicID(app, CollectionAccounts, companyID, lr.GetString("suggested_account")),
		SuggestedContactID:          optionalRecordPublicID(app, CollectionContacts, companyID, lr.GetString("suggested_contact")),
		SuggestedBillID:             optionalRecordPublicID(app, CollectionBills, companyID, lr.GetString("suggested_bill")),
		SuggestedBillAllocations:    decodeBillAllocations(lr.GetString("suggested_bill_allocations")),
		SuggestedTaxCodeID:          optionalRecordPublicID(app, CollectionTaxCodes, companyID, lr.GetString("suggested_tax_code")),
		SuggestedSecondaryTaxCodeID: optionalRecordPublicID(app, CollectionTaxCodes, companyID, lr.GetString("suggested_secondary_tax_code")),
		SuggestionSource:            lr.GetString("suggestion_source"),
	}, nil
}

func decodeBillAllocations(raw string) []BankStatementBillAllocation {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil
	}
	var out []BankStatementBillAllocation
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// Ensure errors import stays used even if future refactors rearrange sentinels.
var _ = errors.Is
