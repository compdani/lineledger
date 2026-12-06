package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
)

const (
	// CollectionBankRules is the locked PocketBase collection of tenant bank
	// categorization rules. API rules stay nil; ledger methods are the writer.
	CollectionBankRules = "bank_rules"

	// SequenceScopePublicBankRules allocates global public ids for bank rules.
	SequenceScopePublicBankRules = "bank_rules.public_id"

	// Bank rule match types mirror App\Enums\BankRuleMatchType.
	BankRuleMatchContains    = "contains"
	BankRuleMatchStartsWith  = "starts_with"
	BankRuleMatchEquals      = "equals"
	BankRuleMatchRegex       = "regex"
	BankRuleMatchMerchantKey = "merchant_key"

	// maxBankRuleEvaluateDescriptions bounds one staff evaluation call.
	maxBankRuleEvaluateDescriptions = 2000

	auditActionBankRuleCreated = "bank_rule.created"
	auditActionBankRuleUpdated = "bank_rule.updated"
	auditActionBankRuleDeleted = "bank_rule.deleted"
	auditResourceBankRule      = "bank_rule"
)

var (
	// ErrBankRuleNotFound is returned when a bank rule does not exist in the
	// caller's company.
	ErrBankRuleNotFound = errors.New("bank rule not found")
)

// BankRuleInput creates or replaces one tenant bank rule.
//
// ID 0 creates a rule. Any other ID replaces that rule. Priority is stored as
// given, including 0 (lower numbers win). Active nil stores true on create and
// leaves the stored flag on update. ActionContactID 0 clears the payee.
//
// The category must be an active account of this company that a statement line
// could be recorded against (asset, liability, income, or expense, excluding
// accounts receivable, accounts payable, and undeposited funds). The payee,
// when set, must be an active contact of this company. Nothing here posts a
// journal entry.
type BankRuleInput struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	MatchType       string `json:"match_type"`
	MatchPattern    string `json:"match_pattern"`
	ActionAccountID int64  `json:"action_account_id"`
	ActionContactID int64  `json:"action_contact_id"`
	Priority        int64  `json:"priority"`
	Active          *bool  `json:"is_active"`
}

// BankRuleResult is the stored bank rule. IDs are public numeric ids.
type BankRuleResult struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	MatchType       string `json:"match_type"`
	MatchPattern    string `json:"match_pattern"`
	ActionAccountID int64  `json:"action_account_id"`
	ActionContactID *int64 `json:"action_contact_id"`
	Priority        int64  `json:"priority"`
	Active          bool   `json:"is_active"`
}

// BankRuleFromLineInput turns one staged statement line into a merchant-key
// rule ("Always do this") and fills sibling unmatched lines on an uncommitted
// import. It does not post a journal entry or change match status.
type BankRuleFromLineInput struct {
	StatementLineID int64 `json:"statement_line_id"`
	ActionAccountID int64 `json:"action_account_id"`
	ActionContactID int64 `json:"action_contact_id"`
}

// BankRuleMatch is one description that an active, usable rule covers.
// Descriptions with no match are omitted. Index is the caller's slice index.
type BankRuleMatch struct {
	Index       int            `json:"index"`
	Description string         `json:"description"`
	Rule        BankRuleResult `json:"rule"`
}

type storedBankRule struct {
	publicID        int64
	name            string
	matchType       string
	pattern         string
	priority        int64
	active          bool
	accountRecID    string
	accountPublicID int64
	contactRecID    string
	contactPublicID int64
}

// BankRuleSpecificity reports how narrowly a match type applies. Lower wins a
// tie at the same priority, matching BankRuleMatchType::specificity().
// Unknown types sort after every real type.
func BankRuleSpecificity(matchType string) int {
	switch matchType {
	case BankRuleMatchEquals:
		return 0
	case BankRuleMatchMerchantKey:
		return 1
	case BankRuleMatchStartsWith:
		return 2
	case BankRuleMatchContains:
		return 3
	case BankRuleMatchRegex:
		return 4
	default:
		return 99
	}
}

// BankRuleMatches reports whether pattern matches description for matchType.
//
// Contains, starts-with, and equals are case-insensitive via Unicode ToLower
// (PHP mb_strtolower). An empty pattern never matches. Merchant-key compares
// BankStatementMerchantKey on both sides and rejects keys shorter than
// MerchantKeyMinLength, so reference numbers, dates, and currency amounts do
// not have to agree.
//
// Regex is case-insensitive RE2, not PCRE. Compatibility with
// BankRuleMatchType::Regex (`/pattern/i` after escaping `/`):
//   - `/` is literal in RE2, which matches PHP's escaped delimiter.
//   - Case folding is forced with a `(?i)` prefix. A pattern that compiles but
//     turns the flag back off is applied as written.
//   - A pattern that does not compile never matches, matching PHP's silenced
//     preg_match failure.
//   - RE2 rejects backreferences, look-around, atomic groups, possessive
//     quantifiers, recursion, and conditionals. Those patterns never match.
//   - RE2 matching is linear in the description, so a stored pattern cannot
//     cause catastrophic backtracking.
//   - Go ToLower and RE2 case folding differ from PHP for a few characters
//     (for example Turkish I).
func BankRuleMatches(matchType, pattern, description string) bool {
	if pattern == "" || strings.TrimSpace(matchType) == "" {
		return false
	}
	switch matchType {
	case BankRuleMatchContains:
		return strings.Contains(strings.ToLower(description), strings.ToLower(pattern))
	case BankRuleMatchStartsWith:
		return strings.HasPrefix(strings.ToLower(description), strings.ToLower(pattern))
	case BankRuleMatchEquals:
		return strings.ToLower(description) == strings.ToLower(pattern)
	case BankRuleMatchRegex:
		return bankRuleRegexMatches(pattern, description)
	case BankRuleMatchMerchantKey:
		key := BankStatementMerchantKey(pattern)
		if !IsUsableBankStatementMerchantKey(key) {
			return false
		}
		return BankStatementMerchantKey(description) == key
	default:
		return false
	}
}

func bankRuleRegexMatches(pattern, haystack string) bool {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return false
	}
	return re.MatchString(haystack)
}

// SaveBankRule creates or replaces one bank rule for a banking-authorized
// staff member, API key, or integration. It does not post journal entries.
func (s *Service) SaveBankRule(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankRuleInput,
) (BankRuleResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankRuleResult{}, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return BankRuleResult{}, err
	}
	if fieldErr := validateBankRuleText(input); fieldErr != nil {
		return BankRuleResult{}, fieldErr
	}

	var out BankRuleResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		rec, saveErr := saveBankRuleInTx(txApp, tenant, input, time.Now().UTC())
		if saveErr != nil {
			return saveErr
		}
		res, buildErr := bankRuleResultFromRecord(txApp, tenant.Company.Id, rec)
		if buildErr != nil {
			return buildErr
		}
		out = res
		return nil
	})
	return out, err
}

// GetBankRule loads one bank rule in the caller's company.
func (s *Service) GetBankRule(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	rulePublicID int64,
) (BankRuleResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankRuleResult{}, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return BankRuleResult{}, err
	}
	if rulePublicID <= 0 || rulePublicID > MaxSafeCents {
		return BankRuleResult{}, ErrBankRuleNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return BankRuleResult{}, err
	}
	rec, err := findBankRuleByPublicID(s.app, tenant.Company.Id, rulePublicID)
	if err != nil {
		return BankRuleResult{}, err
	}
	return bankRuleResultFromRecord(s.app, tenant.Company.Id, rec)
}

// ListBankRules returns the company's rules ordered by priority, then name,
// then public id. Inactive rules are included.
func (s *Service) ListBankRules(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) ([]BankRuleResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}
	recs, err := s.app.FindRecordsByFilter(
		CollectionBankRules,
		"company = {:company}",
		"priority,name,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return nil, fmt.Errorf("list bank rules: %w", err)
	}
	out := make([]BankRuleResult, 0, len(recs))
	for _, rec := range recs {
		res, buildErr := bankRuleResultFromRecord(s.app, tenant.Company.Id, rec)
		if buildErr != nil {
			return nil, buildErr
		}
		out = append(out, res)
	}
	return out, nil
}

// DeleteBankRule removes one tenant bank rule. Statement lines keep any
// category already suggested. No journal entry is posted.
func (s *Service) DeleteBankRule(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	rulePublicID int64,
) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if rulePublicID <= 0 || rulePublicID > MaxSafeCents {
		return ErrBankRuleNotFound
	}
	return s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		rec, findErr := findBankRuleByPublicID(txApp, tenant.Company.Id, rulePublicID)
		if findErr != nil {
			return findErr
		}
		recID := rec.Id
		name := rec.GetString("name")
		if err := txApp.Delete(rec); err != nil {
			return fmt.Errorf("delete bank rule %d: %w", rulePublicID, err)
		}
		return writeBankStatementAudit(txApp, tenant, time.Now().UTC(), auditResourceBankRule, auditActionBankRuleDeleted, recID, map[string]any{
			"public_id": rulePublicID,
			"name":      name,
		})
	})
}

// EvaluateBankRules returns the first active rule that would categorize each
// description, using the same order as suggestion application: priority, then
// specificity, then public id. A rule whose category is no longer usable is
// skipped. The call does not write statement lines or post journal entries.
// Keys with no match are omitted.
func (s *Service) EvaluateBankRules(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	descriptions []string,
) ([]BankRuleMatch, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if len(descriptions) > maxBankRuleEvaluateDescriptions {
		return nil, bankRuleFieldError("descriptions", "Too many descriptions.")
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}
	usable, err := loadUsableSuggestionAccountRecordIDs(s.app, tenant.Company.Id)
	if err != nil {
		return nil, err
	}
	rules, err := loadSortedActiveBankRules(s.app, tenant.Company.Id)
	if err != nil {
		return nil, err
	}
	out := make([]BankRuleMatch, 0)
	if len(rules) == 0 {
		return out, nil
	}
	for i, description := range descriptions {
		rule := selectStoredBankRule(rules, description, usable)
		if rule == nil {
			continue
		}
		out = append(out, BankRuleMatch{
			Index:       i,
			Description: description,
			Rule:        rule.result(),
		})
	}
	return out, nil
}

// CreateBankRuleFromStatementLine saves a merchant-key rule for one staged
// line and fills unmatched siblings on the same uncommitted import.
// Re-running for the same payee updates that rule instead of inserting another.
// The line's match status is unchanged, and no journal entry is posted.
func (s *Service) CreateBankRuleFromStatementLine(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankRuleFromLineInput,
) (BankRuleResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankRuleResult{}, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return BankRuleResult{}, err
	}
	if input.StatementLineID <= 0 || input.StatementLineID > MaxSafeCents {
		return BankRuleResult{}, ErrBankStatementLineNotFound
	}

	var out BankRuleResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		line, lineErr := findCompanyRecordByPublicID(txApp, CollectionBankStatementLines, tenant.Company.Id, input.StatementLineID)
		if lineErr != nil {
			if errors.Is(lineErr, ErrDocumentNotFound) {
				return ErrBankStatementLineNotFound
			}
			return lineErr
		}
		key := BankStatementMerchantKey(line.GetString("description"))
		if !IsUsableBankStatementMerchantKey(key) {
			return bankRuleFieldError("rule", "This description is too short to build a rule from.")
		}
		if _, accErr := findUsableBankRuleAccount(txApp, tenant.Company.Id, input.ActionAccountID); accErr != nil {
			if fe, ok := accErr.(*V1FieldErrors); ok {
				return &V1FieldErrors{Fields: map[string][]string{
					"rule": fe.Fields["action_account_id"],
				}}
			}
			return accErr
		}

		var contactPublicID int64
		var contactName string
		if input.ActionContactID != 0 {
			contact, contactErr := findActiveBankRuleContact(txApp, tenant.Company.Id, input.ActionContactID)
			if contactErr != nil {
				if fe, ok := contactErr.(*V1FieldErrors); ok {
					return &V1FieldErrors{Fields: map[string][]string{
						"rule": fe.Fields["action_contact_id"],
					}}
				}
				return contactErr
			}
			contactPublicID = input.ActionContactID
			contactName = strings.TrimSpace(contact.GetString("display_name"))
		}

		existing, findErr := findMerchantKeyBankRule(txApp, tenant.Company.Id, key)
		if findErr != nil {
			return findErr
		}
		var existingID int64
		var priority int64
		if existing != nil {
			var idErr error
			existingID, idErr = int64FromRecord(existing, "public_id")
			if idErr != nil {
				return idErr
			}
			priority, idErr = int64FromRecord(existing, "priority")
			if idErr != nil {
				return idErr
			}
		}

		name := contactName
		if name == "" {
			name = bankRuleTitle(key)
		}
		name = truncateRunes(name, bankStatementMaxNameRunes)
		active := true
		rec, saveErr := saveBankRuleInTx(txApp, tenant, BankRuleInput{
			ID:              existingID,
			Name:            name,
			MatchType:       BankRuleMatchMerchantKey,
			MatchPattern:    key,
			ActionAccountID: input.ActionAccountID,
			ActionContactID: contactPublicID,
			Priority:        priority,
			Active:          &active,
		}, time.Now().UTC())
		if saveErr != nil {
			return saveErr
		}

		if strings.TrimSpace(line.GetString("created_journal_entry")) == "" {
			line.Set("suggested_account", rec.GetString("action_account"))
			if contactID := strings.TrimSpace(rec.GetString("action_contact")); contactID != "" {
				line.Set("suggested_contact", contactID)
			}
			line.Set("suggestion_source", StatementSuggestionSourceRule)
			line.Set("match_reason", bankRuleMatchReason(rec.GetString("name")))
			if err := txApp.Save(line); err != nil {
				return fmt.Errorf("save bank rule suggestion on statement line %d: %w", input.StatementLineID, err)
			}
		}

		importID := strings.TrimSpace(line.GetString("bank_statement_import"))
		if importID != "" {
			imp, impErr := txApp.FindRecordById(CollectionBankStatementImports, importID)
			if impErr != nil {
				return fmt.Errorf("load bank statement import for bank rule: %w", impErr)
			}
			if imp.GetString("company") == tenant.Company.Id && imp.GetString("status") != BankStatementImportStatusCommitted {
				if err := applyStoredBankRulesToImport(txApp, tenant.Company.Id, imp.Id); err != nil {
					return err
				}
			}
		}

		res, buildErr := bankRuleResultFromRecord(txApp, tenant.Company.Id, rec)
		if buildErr != nil {
			return buildErr
		}
		out = res
		return nil
	})
	return out, err
}

func saveBankRuleInTx(txApp core.App, tenant *access.AuthorizedTenant, input BankRuleInput, nowUTC time.Time) (*core.Record, error) {
	if fieldErr := validateBankRuleText(input); fieldErr != nil {
		return nil, fieldErr
	}
	account, err := findUsableBankRuleAccount(txApp, tenant.Company.Id, input.ActionAccountID)
	if err != nil {
		return nil, err
	}
	var contactID string
	if input.ActionContactID != 0 {
		contact, contactErr := findActiveBankRuleContact(txApp, tenant.Company.Id, input.ActionContactID)
		if contactErr != nil {
			return nil, contactErr
		}
		contactID = contact.Id
	}

	var rec *core.Record
	created := false
	if input.ID == 0 {
		col, colErr := txApp.FindCollectionByNameOrId(CollectionBankRules)
		if colErr != nil {
			return nil, fmt.Errorf("load %s collection: %w", CollectionBankRules, colErr)
		}
		pubID, seqErr := NextSequence(txApp, SequenceScopePublicBankRules)
		if seqErr != nil {
			return nil, seqErr
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		if input.Active == nil {
			rec.Set("is_active", true)
		} else {
			rec.Set("is_active", *input.Active)
		}
		created = true
	} else {
		existing, findErr := findBankRuleByPublicID(txApp, tenant.Company.Id, input.ID)
		if findErr != nil {
			return nil, findErr
		}
		rec = existing
		if input.Active != nil {
			rec.Set("is_active", *input.Active)
		}
	}

	rec.Set("name", strings.TrimSpace(input.Name))
	rec.Set("match_type", input.MatchType)
	rec.Set("match_pattern", input.MatchPattern)
	rec.Set("action_account", account.Id)
	rec.Set("action_contact", contactID)
	rec.Set("priority", input.Priority)
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("save bank rule: %w", err)
	}

	action := auditActionBankRuleUpdated
	if created {
		action = auditActionBankRuleCreated
	}
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return nil, err
	}
	if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankRule, action, rec.Id, map[string]any{
		"public_id":     pubID,
		"name":          rec.GetString("name"),
		"match_type":    rec.GetString("match_type"),
		"priority":      input.Priority,
		"is_active":     rec.GetBool("is_active"),
		"has_contact":   contactID != "",
		"account_scope": "company",
	}); err != nil {
		return nil, err
	}
	return rec, nil
}

func validateBankRuleText(input BankRuleInput) error {
	fields := map[string][]string{}
	add := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		add("name", "The name field is required.")
	} else if utf8.RuneCountInString(name) > bankStatementMaxNameRunes {
		add("name", "The name field must not exceed 255 characters.")
	} else if strings.ContainsAny(name, "\r\n\x00") {
		add("name", "The name field contains invalid control characters.")
	}
	switch input.MatchType {
	case BankRuleMatchContains, BankRuleMatchStartsWith, BankRuleMatchEquals, BankRuleMatchRegex, BankRuleMatchMerchantKey:
	default:
		add("match_type", "The selected match type is invalid.")
	}
	pattern := input.MatchPattern
	if strings.TrimSpace(pattern) == "" {
		add("match_pattern", "The match pattern field is required.")
	} else if utf8.RuneCountInString(pattern) > bankStatementMaxShortFieldRunes {
		add("match_pattern", "The match pattern field must not exceed 255 characters.")
	} else if strings.ContainsAny(pattern, "\r\n\x00") {
		add("match_pattern", "The match pattern field contains invalid control characters.")
	} else if input.MatchType == BankRuleMatchRegex {
		if _, err := regexp.Compile("(?i)" + pattern); err != nil {
			add("match_pattern", "The match pattern is not a valid regular expression.")
		}
	}
	if input.Priority < 0 || input.Priority > MaxSafeCents {
		add("priority", "The priority must be zero or a positive integer.")
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return ErrBankRuleNotFound
	}
	if len(fields) > 0 {
		return &V1FieldErrors{Fields: fields}
	}
	return nil
}

func findUsableBankRuleAccount(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, bankRuleFieldError("action_account_id", "The selected account id is invalid.")
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionAccounts, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, bankRuleFieldError("action_account_id", "That category is not available — choose another.")
		}
		return nil, err
	}
	if !accountUsableForBankRule(rec) {
		return nil, bankRuleFieldError("action_account_id", "That category is not available — choose another.")
	}
	return rec, nil
}

func accountUsableForBankRule(rec *core.Record) bool {
	if rec == nil || !rec.GetBool("is_active") || strings.TrimSpace(rec.GetString("deleted_at")) != "" {
		return false
	}
	switch rec.GetString("type") {
	case "asset", "liability", "income", "expense":
	default:
		return false
	}
	switch rec.GetString("subtype") {
	case "accounts_receivable", "accounts_payable", "undeposited_funds":
		return false
	default:
		return true
	}
}

func findActiveBankRuleContact(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, bankRuleFieldError("action_contact_id", "The selected contact id is invalid.")
	}
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && public_id = {:id} && is_active = true && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, bankRuleFieldError("action_contact_id", "The selected contact id is invalid.")
		}
		return nil, fmt.Errorf("load bank rule contact %d: %w", publicID, err)
	}
	return rec, nil
}

func findBankRuleByPublicID(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := findCompanyRecordByPublicID(txApp, CollectionBankRules, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, ErrBankRuleNotFound
		}
		return nil, err
	}
	return rec, nil
}

func findMerchantKeyBankRule(txApp core.App, companyID, pattern string) (*core.Record, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionBankRules,
		"company = {:company} && match_type = {:match_type} && match_pattern = {:pattern}",
		"public_id",
		1,
		0,
		dbx.Params{
			"company":    companyID,
			"match_type": BankRuleMatchMerchantKey,
			"pattern":    pattern,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("find merchant-key bank rule: %w", err)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	return recs[0], nil
}

func bankRuleResultFromRecord(app core.App, companyID string, rec *core.Record) (BankRuleResult, error) {
	id, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return BankRuleResult{}, err
	}
	priority, err := int64FromRecord(rec, "priority")
	if err != nil {
		return BankRuleResult{}, err
	}
	accountID := optionalRecordPublicID(app, CollectionAccounts, companyID, rec.GetString("action_account"))
	if accountID == nil {
		return BankRuleResult{}, fmt.Errorf("bank rule %d action account is missing", id)
	}
	return BankRuleResult{
		ID:              id,
		Name:            rec.GetString("name"),
		MatchType:       rec.GetString("match_type"),
		MatchPattern:    rec.GetString("match_pattern"),
		ActionAccountID: *accountID,
		ActionContactID: optionalRecordPublicID(app, CollectionContacts, companyID, rec.GetString("action_contact")),
		Priority:        priority,
		Active:          rec.GetBool("is_active"),
	}, nil
}

func (r storedBankRule) result() BankRuleResult {
	var contactID *int64
	if r.contactPublicID > 0 {
		id := r.contactPublicID
		contactID = &id
	}
	return BankRuleResult{
		ID:              r.publicID,
		Name:            r.name,
		MatchType:       r.matchType,
		MatchPattern:    r.pattern,
		ActionAccountID: r.accountPublicID,
		ActionContactID: contactID,
		Priority:        r.priority,
		Active:          r.active,
	}
}

func loadSortedActiveBankRules(app core.App, companyID string) ([]storedBankRule, error) {
	recs, err := app.FindRecordsByFilter(
		CollectionBankRules,
		"company = {:company} && is_active = true",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load active bank rules: %w", err)
	}
	out := make([]storedBankRule, 0, len(recs))
	for _, rec := range recs {
		pubID, err := int64FromRecord(rec, "public_id")
		if err != nil {
			return nil, err
		}
		priority, err := int64FromRecord(rec, "priority")
		if err != nil {
			return nil, err
		}
		accountPub := optionalRecordPublicID(app, CollectionAccounts, companyID, rec.GetString("action_account"))
		var accountPublicID int64
		if accountPub != nil {
			accountPublicID = *accountPub
		}
		contactPub := optionalRecordPublicID(app, CollectionContacts, companyID, rec.GetString("action_contact"))
		var contactPublicID int64
		if contactPub != nil {
			contactPublicID = *contactPub
		}
		out = append(out, storedBankRule{
			publicID:        pubID,
			name:            rec.GetString("name"),
			matchType:       rec.GetString("match_type"),
			pattern:         rec.GetString("match_pattern"),
			priority:        priority,
			active:          rec.GetBool("is_active"),
			accountRecID:    strings.TrimSpace(rec.GetString("action_account")),
			accountPublicID: accountPublicID,
			contactRecID:    strings.TrimSpace(rec.GetString("action_contact")),
			contactPublicID: contactPublicID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].priority != out[j].priority {
			return out[i].priority < out[j].priority
		}
		si := BankRuleSpecificity(out[i].matchType)
		sj := BankRuleSpecificity(out[j].matchType)
		if si != sj {
			return si < sj
		}
		return out[i].publicID < out[j].publicID
	})
	return out, nil
}

func selectStoredBankRule(rules []storedBankRule, description string, usableAccounts map[string]struct{}) *storedBankRule {
	for i := range rules {
		if _, ok := usableAccounts[rules[i].accountRecID]; !ok {
			continue
		}
		if BankRuleMatches(rules[i].matchType, rules[i].pattern, description) {
			return &rules[i]
		}
	}
	return nil
}

func activeContactsForBankRules(app core.App, companyID string, rules []storedBankRule) (map[string]activeContactDefaults, error) {
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, rule := range rules {
		if rule.contactRecID == "" {
			continue
		}
		if _, ok := seen[rule.contactRecID]; ok {
			continue
		}
		seen[rule.contactRecID] = struct{}{}
		ids = append(ids, rule.contactRecID)
	}
	return loadActiveContactsByRecordIDs(app, companyID, ids)
}

// applyBankRuleSuggestions fills empty categories on unmatched lines from the
// company's active bank rules. It runs before description history. Lines that
// already have a category, or whose stored suggestion source is "user", are
// preserved. Purchase tax is left for the contact-default step, which applies
// it only to outflows.
func applyBankRuleSuggestions(
	app core.App,
	companyID string,
	lines []*stagedLineWork,
	usableAccounts map[string]struct{},
) error {
	pending := false
	for _, line := range lines {
		if bankRuleLineOpen(line) {
			pending = true
			break
		}
	}
	if !pending {
		return nil
	}
	rules, err := loadSortedActiveBankRules(app, companyID)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	contacts, err := activeContactsForBankRules(app, companyID, rules)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if !bankRuleLineOpen(line) {
			continue
		}
		rule := selectStoredBankRule(rules, line.desc, usableAccounts)
		if rule == nil {
			continue
		}
		line.suggestedAccountRecID = rule.accountRecID
		if rule.contactRecID != "" {
			if _, ok := contacts[rule.contactRecID]; ok {
				line.suggestedContactRecID = rule.contactRecID
			}
		}
		line.suggestionSource = StatementSuggestionSourceRule
		line.matchReason = bankRuleMatchReason(rule.name)
	}
	return nil
}

func bankRuleLineOpen(line *stagedLineWork) bool {
	if line == nil || line.matchStatus != StatementLineMatchStatusUnmatched {
		return false
	}
	if line.suggestedAccountRecID != "" {
		return false
	}
	if line.suggestionSource == StatementSuggestionSourceUser || line.existingSuggestionSource == StatementSuggestionSourceUser {
		return false
	}
	return true
}

func applyStoredBankRulesToImport(txApp core.App, companyID, importRecordID string) error {
	usable, err := loadUsableSuggestionAccountRecordIDs(txApp, companyID)
	if err != nil {
		return err
	}
	rules, err := loadSortedActiveBankRules(txApp, companyID)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	contacts, err := activeContactsForBankRules(txApp, companyID, rules)
	if err != nil {
		return err
	}
	lines, err := txApp.FindRecordsByFilter(
		CollectionBankStatementLines,
		"company = {:company} && bank_statement_import = {:imp} && match_status = {:status}",
		"public_id",
		0,
		0,
		dbx.Params{
			"company": companyID,
			"imp":     importRecordID,
			"status":  StatementLineMatchStatusUnmatched,
		},
	)
	if err != nil {
		return fmt.Errorf("load statement lines for bank rules: %w", err)
	}
	for _, ln := range lines {
		if strings.TrimSpace(ln.GetString("suggested_account")) != "" {
			continue
		}
		if ln.GetString("suggestion_source") == StatementSuggestionSourceUser {
			continue
		}
		rule := selectStoredBankRule(rules, ln.GetString("description"), usable)
		if rule == nil {
			continue
		}
		ln.Set("suggested_account", rule.accountRecID)
		if rule.contactRecID != "" {
			if _, ok := contacts[rule.contactRecID]; ok {
				ln.Set("suggested_contact", rule.contactRecID)
			}
		}
		ln.Set("suggestion_source", StatementSuggestionSourceRule)
		ln.Set("match_reason", bankRuleMatchReason(rule.name))
		if err := txApp.Save(ln); err != nil {
			return fmt.Errorf("save bank rule suggestion on statement line %s: %w", ln.Id, err)
		}
	}
	return nil
}

func bankRuleMatchReason(name string) string {
	return truncateRunes(`Categorized by rule "`+name+`".`, bankStatementMaxShortFieldRunes)
}

func bankRuleTitle(s string) string {
	words := strings.Fields(s)
	for i, word := range words {
		words[i] = titleBankRuleWord(word)
	}
	return strings.Join(words, " ")
}

func titleBankRuleWord(word string) string {
	runes := []rune(strings.ToLower(word))
	if len(runes) == 0 {
		return word
	}
	runes[0] = unicode.ToTitle(runes[0])
	return string(runes)
}

func bankRuleFieldError(field, msg string) error {
	return &V1FieldErrors{Fields: map[string][]string{field: {msg}}}
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
