package documents

import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

// ContactOption is one active contact the review screen may file against.
type ContactOption struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"display_name"`
	IsCustomer  bool   `json:"is_customer"`
	IsVendor    bool   `json:"is_vendor"`
	IsEmployee  bool   `json:"is_employee"`
}

// AccountOption is one line or payment account.
type AccountOption struct {
	ID             int64  `json:"id"`
	Code           string `json:"code"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Subtype        string `json:"subtype"`
	Active         bool   `json:"active"`
	UseForExpenses bool   `json:"use_for_expenses"`
}

// TaxCodeOption is one active purchase tax code.
type TaxCodeOption struct {
	ID     int64  `json:"id"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	Rate   string `json:"rate"`
	RateBP int64  `json:"rate_bp"`
}

// BankLineOption is one unmatched money-out statement line.
type BankLineOption struct {
	ID          int64  `json:"id"`
	AccountID   int64  `json:"account_id"`
	AccountCode string `json:"account_code"`
	AccountName string `json:"account_name"`
	TxnDate     string `json:"txn_date"`
	AmountCents int64  `json:"amount_cents"`
	Description string `json:"description"`
}

// ReviewLine is the opening line grid row.
type ReviewLine struct {
	AccountID                 *int64        `json:"account_id"`
	Description               string        `json:"description"`
	AmountCents               ledger.Cents  `json:"amount_cents"`
	TaxCodeID                 *int64        `json:"tax_code_id"`
	SecondaryTaxCodeID        *int64        `json:"secondary_tax_code_id"`
	TaxOverrideCents          *ledger.Cents `json:"tax_override_cents"`
	SecondaryTaxOverrideCents *ledger.Cents `json:"secondary_tax_override_cents"`
}

// ReviewOptions is the picker data for the review screen.
type ReviewOptions struct {
	Contacts        []ContactOption  `json:"contacts"`
	Accounts        []AccountOption  `json:"accounts"`
	PaymentAccounts []AccountOption  `json:"payment_accounts"`
	TaxCodes        []TaxCodeOption  `json:"tax_codes"`
	BankLines       []BankLineOption `json:"bank_lines"`
}

// ReviewDefaults pre-fills the review form from the OCR extraction.
type ReviewDefaults struct {
	DocumentType   string       `json:"document_type"`
	Vendor         string       `json:"vendor"`
	Date           string       `json:"date"`
	ContactID      *int64       `json:"contact_id"`
	Lines          []ReviewLine `json:"lines"`
	CategoryReason string       `json:"category_reason,omitempty"`
}

// InboxDetail is the inbox review payload.
type InboxDetail struct {
	Item               InboxItem      `json:"item"`
	CompanyOcrEnabled  bool           `json:"company_ocr_enabled"`
	OperatorOcrEnabled bool           `json:"operator_ocr_enabled"`
	OCRAvailable       bool           `json:"ocr_available"`
	Options            ReviewOptions  `json:"options"`
	Defaults           ReviewDefaults `json:"defaults"`
}

// InboxDetail assembles the review page for one item.
func (s *Service) InboxDetail(tenant *access.AuthorizedTenant, publicID int64) (*InboxDetail, error) {
	item, err := s.FindInboxItem(tenant.Company.Id, publicID)
	if err != nil {
		return nil, err
	}
	companyOcr := CompanyOcrEnabled(tenant.Company)
	operatorOcr := s.OperatorOCRAvailable()
	detail := &InboxDetail{
		Item:               *item,
		CompanyOcrEnabled:  companyOcr,
		OperatorOcrEnabled: operatorOcr,
		OCRAvailable:       companyOcr && operatorOcr,
	}
	if detail.Options, err = s.reviewOptions(tenant.Company.Id, item); err != nil {
		return nil, err
	}
	if detail.Defaults, err = s.reviewDefaults(tenant, item, detail.Options); err != nil {
		return nil, err
	}
	return detail, nil
}

func (s *Service) reviewOptions(companyID string, item *InboxItem) (ReviewOptions, error) {
	options := ReviewOptions{
		Contacts: []ContactOption{}, Accounts: []AccountOption{},
		PaymentAccounts: []AccountOption{}, TaxCodes: []TaxCodeOption{}, BankLines: []BankLineOption{},
	}

	contacts, err := s.app.FindRecordsByFilter("contacts",
		"company = {:company} && is_active = true && deleted_at = ''",
		"display_name", 1000, 0, dbx.Params{"company": companyID})
	if err != nil {
		return options, err
	}
	for _, contact := range contacts {
		options.Contacts = append(options.Contacts, ContactOption{
			ID:          int64(contact.GetFloat("public_id")),
			DisplayName: contact.GetString("display_name"),
			IsCustomer:  contact.GetBool("is_customer"),
			IsVendor:    contact.GetBool("is_vendor"),
			IsEmployee:  contact.GetBool("is_employee"),
		})
	}

	accounts, err := s.app.FindRecordsByFilter("accounts",
		"company = {:company} && is_active = true && deleted_at = ''",
		"code", 1000, 0, dbx.Params{"company": companyID})
	if err != nil {
		return options, err
	}
	for _, account := range accounts {
		if !selectableItemAccount(account) {
			continue
		}
		option := accountOption(account)
		options.Accounts = append(options.Accounts, option)
		if isExpensePaymentAccount(account) {
			options.PaymentAccounts = append(options.PaymentAccounts, option)
		}
	}

	taxCodes, err := s.app.FindRecordsByFilter("tax_codes",
		"company = {:company} && is_active = true",
		"code", 500, 0, dbx.Params{"company": companyID})
	if err != nil {
		return options, err
	}
	for _, code := range taxCodes {
		appliesTo := strings.TrimSpace(code.GetString("applies_to"))
		if appliesTo != "" && appliesTo != "purchase_only" && appliesTo != "both" {
			continue
		}
		rate := strings.TrimSpace(code.GetString("rate"))
		options.TaxCodes = append(options.TaxCodes, TaxCodeOption{
			ID: int64(code.GetFloat("public_id")), Code: code.GetString("code"),
			Name: code.GetString("name"), Rate: rate, RateBP: rateBasisPoints(rate),
		})
	}

	lines, err := s.app.FindRecordsByFilter("bank_statement_lines",
		"company = {:company} && created_journal_entry = '' && amount_cents < 0 && "+
			"(match_status = 'unmatched' || match_status = 'suggested')",
		"-txn_date", 50, 0, dbx.Params{"company": companyID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return options, err
	}
	for _, line := range lines {
		option := BankLineOption{
			ID: int64(line.GetFloat("public_id")), TxnDate: line.GetString("txn_date"),
			AmountCents: line.GetInt64("amount_cents"), Description: line.GetString("description"),
		}
		if account, err := s.app.FindRecordById("accounts", line.GetString("account")); err == nil && account.GetString("company") == companyID {
			option.AccountID = int64(account.GetFloat("public_id"))
			option.AccountCode = account.GetString("code")
			option.AccountName = account.GetString("name")
		}
		options.BankLines = append(options.BankLines, option)
	}
	sort.SliceStable(options.BankLines, func(i, j int) bool {
		total := int64(0)
		if item.Extracted.AmountCents != nil {
			total = *item.Extracted.AmountCents
		}
		leftMatch := absInt64(options.BankLines[i].AmountCents) == total
		rightMatch := absInt64(options.BankLines[j].AmountCents) == total
		if leftMatch != rightMatch {
			return leftMatch
		}
		return options.BankLines[i].TxnDate > options.BankLines[j].TxnDate
	})
	return options, nil
}

func accountOption(account interface {
	GetString(string) string
	GetBool(string) bool
	GetFloat(string) float64
}) AccountOption {
	return AccountOption{
		ID: int64(account.GetFloat("public_id")), Code: account.GetString("code"),
		Name: account.GetString("name"), Type: account.GetString("type"),
		Subtype: account.GetString("subtype"), Active: account.GetBool("is_active"),
		UseForExpenses: account.GetBool("use_for_expenses"),
	}
}

func selectableItemAccount(account interface {
	GetString(string) string
	GetBool(string) bool
}) bool {
	if account == nil || !account.GetBool("is_active") {
		return false
	}
	switch strings.TrimSpace(account.GetString("type")) {
	case "asset", "liability", "income", "expense":
	default:
		return false
	}
	switch strings.TrimSpace(account.GetString("subtype")) {
	case "accounts_receivable", "accounts_payable", "undeposited_funds":
		return false
	default:
		return true
	}
}

func rateBasisPoints(rate string) int64 {
	trimmed := strings.TrimSpace(rate)
	if trimmed == "" {
		return 0
	}
	// The stored rate is a percentage with at most five decimals. Parsing into
	// hundredths of a basis point keeps exact arithmetic without float drift.
	parts := strings.SplitN(trimmed, ".", 2)
	whole := int64(0)
	for _, r := range parts[0] {
		if r < '0' || r > '9' {
			return 0
		}
		whole = whole*10 + int64(r-'0')
	}
	fraction := int64(0)
	scale := int64(1)
	if len(parts) == 2 {
		for index, r := range parts[1] {
			if r < '0' || r > '9' || index >= 7 {
				return 0
			}
			fraction = fraction*10 + int64(r-'0')
			scale *= 10
		}
	}
	// rate * 100 = basis points, rounded like Laravel's round(rate * 100).
	return int64(math.Round(float64(whole)*100 + float64(fraction)*100/float64(scale)))
}

func (s *Service) reviewDefaults(tenant *access.AuthorizedTenant, item *InboxItem, options ReviewOptions) (ReviewDefaults, error) {
	date := strings.TrimSpace(item.Extracted.Date)
	if _, err := ledger.ParseDateOnly(date); err != nil {
		date = string(ledger.CompanyToday(tenant.Company))
	}
	documentType := strings.TrimSpace(item.SuggestedDocumentType)
	if documentType == "" {
		documentType = DocumentTypeBill
	}
	defaults := ReviewDefaults{
		DocumentType: documentType,
		Vendor:       strings.TrimSpace(item.Extracted.Vendor),
		Date:         date,
		ContactID:    item.SuggestedContactID,
		Lines:        []ReviewLine{},
	}

	var accountID *int64
	if item.Extracted.SuggestedAccountID != nil && optionHasAccount(options.Accounts, *item.Extracted.SuggestedAccountID) {
		value := *item.Extracted.SuggestedAccountID
		accountID = &value
		defaults.CategoryReason = item.Extracted.SuggestedAccountReason
	} else if suggestion := s.suggestAccount(tenant.Company.Id, item.SuggestedContactID, defaults.Vendor); suggestion != nil {
		accountID = suggestion.accountID
		defaults.CategoryReason = suggestion.reason
	}
	if accountID == nil {
		for _, option := range options.Accounts {
			if option.Type == "expense" && option.Active {
				value := option.ID
				accountID = &value
				break
			}
		}
	}

	total := int64(0)
	if item.Extracted.AmountCents != nil {
		total = *item.Extracted.AmountCents
	}
	var primaryTax *ExtractionTax
	for index := range item.Extracted.Taxes {
		tax := &item.Extracted.Taxes[index]
		if tax.TaxCodeID != nil && tax.AmountCents != nil {
			primaryTax = tax
			break
		}
	}
	base := total
	if primaryTax != nil {
		base = max(0, total-*primaryTax.AmountCents)
	}
	line := ReviewLine{
		AccountID: accountID, Description: defaults.Vendor,
		AmountCents: ledger.Cents(base),
	}
	if primaryTax != nil {
		codeID := *primaryTax.TaxCodeID
		override := ledger.Cents(*primaryTax.AmountCents)
		line.TaxCodeID = &codeID
		line.TaxOverrideCents = &override
	}
	defaults.Lines = append(defaults.Lines, line)
	return defaults, nil
}

func optionHasAccount(options []AccountOption, id int64) bool {
	for _, option := range options {
		if option.ID == id {
			return true
		}
	}
	return false
}

type accountSuggestion struct {
	accountID *int64
	reason    string
}

func (s *Service) suggestAccount(companyID string, contactID *int64, vendor string) *accountSuggestion {
	if contactID != nil {
		contact, err := s.app.FindFirstRecordByFilter("contacts",
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": companyID, "id": *contactID})
		if err == nil && contact != nil {
			if relation := contact.GetString("default_expense_account"); relation != "" {
				if account, err := s.app.FindRecordById("accounts", relation); err == nil {
					if account.GetString("company") == companyID && selectableItemAccount(account) {
						id := int64(account.GetFloat("public_id"))
						return &accountSuggestion{accountID: &id, reason: "Default category for " + contact.GetString("display_name") + "."}
					}
				}
			}
			if suggestion := s.accountFromHistory(companyID, contact.Id); suggestion != nil {
				return &accountSuggestion{accountID: suggestion, reason: "You usually file " + contact.GetString("display_name") + " here."}
			}
		}
	}
	if strings.TrimSpace(vendor) != "" {
		if suggestion := s.accountFromDescription(companyID, vendor); suggestion != nil {
			return &accountSuggestion{accountID: suggestion, reason: "Based on how you categorized this vendor before."}
		}
	}
	return nil
}

type historyRow struct {
	accountID string
	taxCodeID string
	date      string
}

func (s *Service) accountFromHistory(companyID, contactRecordID string) *int64 {
	rows := []historyRow{}
	for _, source := range []struct {
		collection string
		lineCol    string
		contactCol string
		dateCol    string
	}{
		{"expenses", "expense", "payee_contact", "expense_date"},
		{"bills", "bill", "contact", "bill_date"},
	} {
		headers, err := s.app.FindRecordsByFilter(source.collection,
			"company = {:company} && "+source.contactCol+" = {:contact} && posted_at != '' && voided_at = ''",
			"-"+source.dateCol, 200, 0, dbx.Params{"company": companyID, "contact": contactRecordID})
		if err != nil {
			continue
		}
		for _, header := range headers {
			lines, err := s.app.FindRecordsByFilter(source.collection[:len(source.collection)-1]+"_lines",
				"company = {:company} && "+source.lineCol+" = {:parent}",
				"line_order", 200, 0, dbx.Params{"company": companyID, "parent": header.Id})
			if err != nil {
				continue
			}
			for _, line := range lines {
				rows = append(rows, historyRow{
					accountID: line.GetString("account"), taxCodeID: line.GetString("tax_code"),
					date: header.GetString(source.dateCol),
				})
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].date > rows[j].date })
	counts := map[string]int{}
	first := map[string]int{}
	for index, row := range rows {
		if row.accountID == "" {
			continue
		}
		counts[row.accountID]++
		if _, ok := first[row.accountID]; !ok {
			first[row.accountID] = index
		}
	}
	best := ""
	for id := range counts {
		if best == "" || counts[id] > counts[best] || (counts[id] == counts[best] && first[id] < first[best]) {
			best = id
		}
	}
	if best == "" {
		return nil
	}
	account, err := s.app.FindRecordById("accounts", best)
	if err != nil || account.GetString("company") != companyID || !selectableItemAccount(account) {
		return nil
	}
	id := int64(account.GetFloat("public_id"))
	return &id
}

func (s *Service) accountFromDescription(companyID, description string) *int64 {
	description = strings.TrimSpace(description)
	if description == "" {
		return nil
	}
	// Laravel matches deterministic history by normalized description first,
	// then by the same merchant key (StatementSuggestionPipeline ->
	// CategorySuggester). SQLite cannot apply the normalizer, so compare the
	// most recent categorized statement lines in Go.
	normalized := bankstatement.NormalizeDescription(description)
	merchantKey := ledger.BankStatementMerchantKey(description)
	lines, err := s.app.FindRecordsByFilter("bank_statement_lines",
		"company = {:company} && match_status = 'created' && suggested_account != ''",
		"-txn_date,-id", 500, 0, dbx.Params{"company": companyID})
	if err != nil || len(lines) == 0 {
		return nil
	}
	var matched *core.Record
	for _, line := range lines {
		if bankstatement.NormalizeDescription(line.GetString("description")) == normalized {
			matched = line
			break
		}
	}
	if matched == nil && ledger.IsUsableBankStatementMerchantKey(merchantKey) {
		for _, line := range lines {
			if ledger.BankStatementMerchantKey(line.GetString("description")) == merchantKey {
				matched = line
				break
			}
		}
	}
	if matched == nil {
		return nil
	}
	account, err := s.app.FindRecordById("accounts", matched.GetString("suggested_account"))
	if err != nil || account.GetString("company") != companyID || !selectableItemAccount(account) {
		return nil
	}
	id := int64(account.GetFloat("public_id"))
	return &id
}
