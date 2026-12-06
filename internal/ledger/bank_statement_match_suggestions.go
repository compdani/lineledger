package ledger

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/bankstatement"
)

const (
	// DefaultBankStatementSuggestionHistoryDays mirrors config('classification.history_days', 365).
	DefaultBankStatementSuggestionHistoryDays = 365

	// DefaultBankStatementDescriptionHistoryLimit mirrors config('classification.description_history_limit', 1000).
	DefaultBankStatementDescriptionHistoryLimit = 1000

	// MerchantKeyMinLength and MerchantKeyMaxLength mirror App\Services\Classification\Support\MerchantKey.
	MerchantKeyMinLength = 5
	MerchantKeyMaxLength = 191

	historyReasonDescriptionLimit = 40
)

var (
	merchantAmountCurrencyRe = regexp.MustCompile(`(?:cad|usd|c\$|us\$|\$)\s?-?\d[\d,]*(?:\.\d{2})?`)
	merchantAmountPlainRe    = regexp.MustCompile(`-?\b\d[\d,]*\.\d{2}\b`)

	merchantMonthsPat = `jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?`

	merchantDatePatterns = []*regexp.Regexp{
		regexp.MustCompile(`\b\d{4}[-/.]?\d{2}[-/.]?\d{2}\b`),
		regexp.MustCompile(`\b\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4}\b`),
		regexp.MustCompile(`\b\d{1,2}\s?(?:` + merchantMonthsPat + `)\b\.?(?:\s?\d{2,4})?`),
		regexp.MustCompile(`\b(?:` + merchantMonthsPat + `)\b\.?\s\d{1,2}(?:,?\s?\d{2,4})?\b`),
	}

	merchantNonWordRe = regexp.MustCompile(`[^\p{L}\p{N}\s]+`)

	merchantStopLabels = map[string]struct{}{
		"ref": {}, "reference": {}, "trace": {}, "conf": {}, "confirmation": {},
		"auth": {}, "authorization": {}, "seq": {}, "txn": {}, "trn": {},
		"id": {}, "no": {}, "nbr": {}, "num": {},
	}
)

// BankStatementMerchantKey computes the variable-noise-stripped payee key of a
// bank statement description.
//
// It strips currency amounts, dates, reference/store/card numbers, stop labels,
// and punctuation.
func BankStatementMerchantKey(description string) string {
	text := strings.ToLower(bankstatement.NormalizeDescription(description))
	if text == "" {
		return ""
	}

	text = merchantAmountCurrencyRe.ReplaceAllString(text, " ")
	text = merchantAmountPlainRe.ReplaceAllString(text, " ")

	for _, pat := range merchantDatePatterns {
		text = pat.ReplaceAllString(text, " ")
	}

	// Apostrophes vanish ("horton's" -> "hortons"); other punctuation separates.
	text = strings.ReplaceAll(text, "'", "")
	text = strings.ReplaceAll(text, "\u2019", "")
	text = merchantNonWordRe.ReplaceAllString(text, " ")

	tokens := strings.Fields(text)
	kept := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok == "" || isMerchantNoiseToken(tok) {
			continue
		}
		kept = append(kept, tok)
	}

	return truncateRunes(strings.Join(kept, " "), MerchantKeyMaxLength)
}

// IsUsableBankStatementMerchantKey reports whether key is long enough to avoid
// matching generic descriptions ("chq", "fee"), matching MerchantKey::isUsable().
func IsUsableBankStatementMerchantKey(key string) bool {
	return utf8.RuneCountInString(key) >= MerchantKeyMinLength
}

func isMerchantNoiseToken(token string) bool {
	if token == "" {
		return true
	}
	digits := 0
	length := 0
	allDigits := true
	for _, r := range token {
		length++
		if unicode.IsDigit(r) {
			digits++
		} else {
			allDigits = false
		}
	}
	if allDigits {
		return true
	}
	if digits >= 3 {
		return true
	}
	if digits >= 2 && digits*2 >= length {
		return true
	}
	_, stop := merchantStopLabels[token]
	return stop
}

// applyDeterministicSuggestions runs the separable, strictly local/deterministic
// subset of Laravel StatementSuggestionPipeline on unmatched statement lines:
//
//  1. Active bank rules, ordered by priority, then match-type specificity, then
//     public id. A rule fills an empty category and may name the payee. Rules
//     are tenant-wide (not bound to one bank account). A rule whose category is
//     inactive, deleted, outside the tenant, or an AR / AP / Undeposited Funds
//     control account is skipped. An inactive or foreign payee is not copied.
//  2. Description history (exact normalized description first, then MerchantKey
//     fuzzy history) over prior created bank_statement_lines within the lookback
//     window, preferring the same bank account and most recent categorization.
//  3. Contact explicit defaults (default_expense_account and, for outflows,
//     default_tax_code) for unmatched lines that have a suggested contact.
//
// Rules do not store a tax code. When a rule names a payee, step 3 may fill an
// active purchase tax code, and only when amount_cents is negative. A statement
// currency that differs from the bank account currency skips this whole layer,
// so rules never suggest a category across currencies.
//
// Open bills / multi-bill allocations (payables boundary), expense-line tax
// history (expenses collection not yet ported), and AI classification (network
// provider boundary) stay out of this slice.
//
// A line that already has a category, or whose suggestion source is "user",
// is left unchanged so re-running is idempotent and explicit staff choices stay.
func applyDeterministicSuggestions(
	app core.App,
	company *core.Record,
	bankAccountRecordID string,
	currentImportRecordID string,
	lines []*stagedLineWork,
	historyDays int,
	historyLimit int,
	nowUTC time.Time,
) error {
	hasUnmatched := false
	for _, l := range lines {
		if l.matchStatus == StatementLineMatchStatusUnmatched {
			hasUnmatched = true
			break
		}
	}
	if !hasUnmatched {
		return nil
	}

	usableAccounts, err := loadUsableSuggestionAccountRecordIDs(app, company.Id)
	if err != nil {
		return err
	}

	if err := applyBankRuleSuggestions(app, company.Id, lines, usableAccounts); err != nil {
		return err
	}

	if err := applyDescriptionHistorySuggestions(
		app,
		company,
		bankAccountRecordID,
		currentImportRecordID,
		lines,
		usableAccounts,
		historyDays,
		historyLimit,
		nowUTC,
	); err != nil {
		return err
	}

	if err := applyContactDefaultSuggestions(app, company.Id, lines, usableAccounts); err != nil {
		return err
	}

	return nil
}

type historySuggestion struct {
	accountRecID string
	contactRecID string
	reason       string
}

func applyDescriptionHistorySuggestions(
	app core.App,
	company *core.Record,
	bankAccountRecordID string,
	currentImportRecordID string,
	lines []*stagedLineWork,
	usableAccounts map[string]struct{},
	historyDays int,
	historyLimit int,
	nowUTC time.Time,
) error {
	wantedExact := make(map[string]struct{})
	wantedFuzzy := make(map[string]map[string]struct{})
	uncategorized := make([]*stagedLineWork, 0)

	for _, line := range lines {
		if line.matchStatus != StatementLineMatchStatusUnmatched || line.suggestedAccountRecID != "" {
			continue
		}
		uncategorized = append(uncategorized, line)
		norm := bankstatement.NormalizeDescription(line.desc)
		if norm == "" {
			continue
		}
		wantedExact[norm] = struct{}{}
		key := BankStatementMerchantKey(norm)
		if IsUsableBankStatementMerchantKey(key) {
			if wantedFuzzy[key] == nil {
				wantedFuzzy[key] = make(map[string]struct{})
			}
			wantedFuzzy[key][norm] = struct{}{}
		}
	}

	if len(uncategorized) == 0 || len(wantedExact) == 0 {
		return nil
	}

	today := companyToday(company, nowUTC)
	todayTime, err := time.Parse(time.DateOnly, string(today))
	if err != nil {
		todayTime = nowUTC.UTC()
	}
	sinceDate := todayTime.AddDate(0, 0, -historyDays).Format(time.DateOnly)

	type histRow struct {
		PublicID          int64  `db:"public_id"`
		AccountRecID      string `db:"account"`
		SuggestedAccRecID string `db:"suggested_account"`
		SuggestedConRecID string `db:"suggested_contact"`
		Description       string `db:"description"`
		TxnDate           string `db:"txn_date"`
	}

	var histRows []histRow
	if err := app.DB().NewQuery(`
		SELECT public_id,
		       account,
		       suggested_account,
		       suggested_contact,
		       description,
		       txn_date
		FROM ` + CollectionBankStatementLines + `
		WHERE company = {:company}
		  AND bank_statement_import != {:current_import}
		  AND match_status = {:created}
		  AND suggested_account != ''
		  AND txn_date >= {:since}
		ORDER BY txn_date DESC, public_id DESC
		LIMIT {:limit}
	`).Bind(dbx.Params{
		"company":        company.Id,
		"current_import": currentImportRecordID,
		"created":        StatementLineMatchStatusCreated,
		"since":          sinceDate,
		"limit":          historyLimit,
	}).All(&histRows); err != nil {
		return fmt.Errorf("query bank statement description history: %w", err)
	}

	if len(histRows) == 0 {
		return nil
	}

	type candidateSlot struct {
		same *histRow
		any  *histRow
	}
	remember := func(slots map[string]*candidateSlot, key string, row *histRow, sameAcc bool) {
		slot := slots[key]
		if slot == nil {
			slot = &candidateSlot{}
			slots[key] = slot
		}
		if slot.any == nil {
			slot.any = row
		}
		if sameAcc && slot.same == nil {
			slot.same = row
		}
	}

	exactSlots := make(map[string]*candidateSlot)
	fuzzySlots := make(map[string]*candidateSlot)

	for i := range histRows {
		row := &histRows[i]
		if _, ok := usableAccounts[row.SuggestedAccRecID]; !ok {
			continue
		}
		norm := bankstatement.NormalizeDescription(row.Description)
		sameAcc := bankAccountRecordID != "" && row.AccountRecID == bankAccountRecordID

		if _, want := wantedExact[norm]; want {
			remember(exactSlots, norm, row, sameAcc)
		}
		if len(wantedFuzzy) > 0 {
			key := BankStatementMerchantKey(norm)
			if key != "" {
				if _, want := wantedFuzzy[key]; want {
					remember(fuzzySlots, key, row, sameAcc)
				}
			}
		}
	}

	type chosenEntry struct {
		row   *histRow
		fuzzy bool
	}
	chosen := make(map[string]chosenEntry)
	for norm, slot := range exactSlots {
		picked := slot.same
		if picked == nil {
			picked = slot.any
		}
		if picked != nil {
			chosen[norm] = chosenEntry{row: picked, fuzzy: false}
		}
	}
	for key, norms := range wantedFuzzy {
		slot := fuzzySlots[key]
		if slot == nil {
			continue
		}
		picked := slot.same
		if picked == nil {
			picked = slot.any
		}
		if picked == nil {
			continue
		}
		for norm := range norms {
			if _, exists := chosen[norm]; !exists {
				chosen[norm] = chosenEntry{row: picked, fuzzy: true}
			}
		}
	}

	if len(chosen) == 0 {
		return nil
	}

	// Verify referenced contacts are still active & non-deleted in this company.
	contactIDs := make([]string, 0, len(chosen))
	seenContacts := make(map[string]struct{})
	for _, c := range chosen {
		cid := strings.TrimSpace(c.row.SuggestedConRecID)
		if cid != "" {
			if _, dup := seenContacts[cid]; !dup {
				seenContacts[cid] = struct{}{}
				contactIDs = append(contactIDs, cid)
			}
		}
	}
	activeContacts, err := loadActiveContactsByRecordIDs(app, company.Id, contactIDs)
	if err != nil {
		return err
	}

	suggestions := make(map[string]historySuggestion, len(chosen))
	for norm, entry := range chosen {
		contactRecID := ""
		if cid := strings.TrimSpace(entry.row.SuggestedConRecID); cid != "" {
			if _, active := activeContacts[cid]; active {
				contactRecID = cid
			}
		}
		desc := limitRunesWithEllipsis(entry.row.Description, historyReasonDescriptionLimit)
		reason := fmt.Sprintf(`Matches how you categorized "%s" before.`, desc)
		if entry.fuzzy {
			reason = fmt.Sprintf(`Looks like "%s", which you filed before.`, desc)
		}
		suggestions[norm] = historySuggestion{
			accountRecID: entry.row.SuggestedAccRecID,
			contactRecID: contactRecID,
			reason:       reason,
		}
	}

	for _, line := range uncategorized {
		norm := bankstatement.NormalizeDescription(line.desc)
		sug, ok := suggestions[norm]
		if !ok {
			continue
		}
		line.suggestedAccountRecID = sug.accountRecID
		if sug.contactRecID != "" {
			line.suggestedContactRecID = sug.contactRecID
		}
		line.suggestionSource = StatementSuggestionSourceHistory
		line.matchReason = sug.reason
	}

	return nil
}

func applyContactDefaultSuggestions(
	app core.App,
	companyID string,
	lines []*stagedLineWork,
	usableAccounts map[string]struct{},
) error {
	contactIDs := make([]string, 0)
	seen := make(map[string]struct{})
	candidates := make([]*stagedLineWork, 0)

	for _, line := range lines {
		if line.matchStatus != StatementLineMatchStatusUnmatched || line.suggestedContactRecID == "" {
			continue
		}
		needsAccount := line.suggestedAccountRecID == ""
		needsTax := line.amount < 0 && line.suggestedTaxRecID == ""
		if !needsAccount && !needsTax {
			continue
		}
		candidates = append(candidates, line)
		if _, dup := seen[line.suggestedContactRecID]; !dup {
			seen[line.suggestedContactRecID] = struct{}{}
			contactIDs = append(contactIDs, line.suggestedContactRecID)
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	contacts, err := loadActiveContactsByRecordIDs(app, companyID, contactIDs)
	if err != nil {
		return err
	}
	if len(contacts) == 0 {
		return nil
	}

	usableTaxCodes, err := loadUsablePurchaseTaxCodeRecordIDs(app, companyID)
	if err != nil {
		return err
	}

	for _, line := range candidates {
		contact, ok := contacts[line.suggestedContactRecID]
		if !ok {
			continue
		}

		if line.suggestedAccountRecID == "" && contact.defaultExpenseAccountRecID != "" {
			if _, usable := usableAccounts[contact.defaultExpenseAccountRecID]; usable {
				line.suggestedAccountRecID = contact.defaultExpenseAccountRecID
				if line.suggestionSource == "" {
					line.suggestionSource = StatementSuggestionSourceContactDefault
				}
				reason := fmt.Sprintf("Default category for %s.", contact.displayName)
				if strings.TrimSpace(line.matchReason) != "" {
					line.matchReason = strings.TrimSpace(line.matchReason) + " " + reason
				} else {
					line.matchReason = reason
				}
			}
		}

		if line.amount < 0 && line.suggestedTaxRecID == "" && contact.defaultTaxCodeRecID != "" {
			if _, usable := usableTaxCodes[contact.defaultTaxCodeRecID]; usable {
				line.suggestedTaxRecID = contact.defaultTaxCodeRecID
			}
		}
	}

	return nil
}

// loadUsableSuggestionAccountRecordIDs returns active, non-deleted accounts in
// companyID matching Account::scopeSelectableForItemAccount() (asset, liability,
// income, expense; excluding AR, AP, and Undeposited Funds control accounts).
func loadUsableSuggestionAccountRecordIDs(app core.App, companyID string) (map[string]struct{}, error) {
	var ids []string
	if err := app.DB().NewQuery(`
		SELECT id
		FROM ` + CollectionAccounts + `
		WHERE company = {:company}
		  AND is_active = 1
		  AND deleted_at = ''
		  AND type IN ('asset', 'liability', 'income', 'expense')
		  AND subtype NOT IN ('accounts_receivable', 'accounts_payable', 'undeposited_funds')
	`).Bind(dbx.Params{"company": companyID}).Column(&ids); err != nil {
		return nil, fmt.Errorf("query usable suggestion accounts: %w", err)
	}
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

// loadUsablePurchaseTaxCodeRecordIDs returns active purchase-eligible tax codes
// in companyID (matching TaxCode::scopeUsableForPurchases(): is_active = true
// and applies_to IN ('purchase_only', 'both')).
func loadUsablePurchaseTaxCodeRecordIDs(app core.App, companyID string) (map[string]struct{}, error) {
	var ids []string
	if err := app.DB().NewQuery(`
		SELECT id
		FROM ` + CollectionTaxCodes + `
		WHERE company = {:company}
		  AND is_active = 1
		  AND applies_to IN ('purchase_only', 'both')
	`).Bind(dbx.Params{"company": companyID}).Column(&ids); err != nil {
		return nil, fmt.Errorf("query usable purchase tax codes: %w", err)
	}
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

type activeContactDefaults struct {
	recordID                   string
	displayName                string
	defaultExpenseAccountRecID string
	defaultTaxCodeRecID        string
}

func loadActiveContactsByRecordIDs(app core.App, companyID string, recordIDs []string) (map[string]activeContactDefaults, error) {
	out := make(map[string]activeContactDefaults)
	if len(recordIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(recordIDs); start += bankReconciliationQueryChunkSize {
		end := min(start+bankReconciliationQueryChunkSize, len(recordIDs))
		chunk := recordIDs[start:end]

		params := dbx.Params{"company": companyID}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("c%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}

		type row struct {
			ID                    string `db:"id"`
			DisplayName           string `db:"display_name"`
			DefaultExpenseAccount string `db:"default_expense_account"`
			DefaultTaxCode        string `db:"default_tax_code"`
		}
		var rows []row
		if err := app.DB().NewQuery(`
			SELECT id, display_name, default_expense_account, default_tax_code
			FROM ` + CollectionContacts + `
			WHERE company = {:company}
			  AND is_active = 1
			  AND deleted_at = ''
			  AND id IN (` + strings.Join(placeholders, ", ") + `)
		`).Bind(params).All(&rows); err != nil {
			return nil, fmt.Errorf("query active contacts for statement suggestions: %w", err)
		}
		for _, r := range rows {
			out[r.ID] = activeContactDefaults{
				recordID:                   r.ID,
				displayName:                r.DisplayName,
				defaultExpenseAccountRecID: strings.TrimSpace(r.DefaultExpenseAccount),
				defaultTaxCodeRecID:        strings.TrimSpace(r.DefaultTaxCode),
			}
		}
	}
	return out, nil
}

// limitRunesWithEllipsis mirrors Laravel Str::limit($value, $limit, '...').
func limitRunesWithEllipsis(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimRightFunc(truncateRunes(s, limit), unicode.IsSpace) + "..."
}
