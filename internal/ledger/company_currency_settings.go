package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const companyCurrencySettingsRateLimit = 25

// exactStoredRateText matches the exchange_rates.rate column: a strictly
// positive decimal(18,8) value kept as text. Listing returns this text unchanged
// so a stored "1.25000000" is never passed through a binary float.
var exactStoredRateText = regexp.MustCompile(`^(?:[1-9][0-9]{0,9}(?:\.[0-9]{1,8})?|0\.(?:[1-9][0-9]{0,7}|0[1-9][0-9]{0,6}|00[1-9][0-9]{0,5}|000[1-9][0-9]{0,4}|0000[1-9][0-9]{0,3}|00000[1-9][0-9]{0,2}|000000[1-9][0-9]?|0000000[1-9]))$`)

// currencySettingsReadAuthOptions is the staff settings gate for the currency
// settings snapshot. Machine credentials are not given this page projection.
var currencySettingsReadAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionSettings},
}

// selectableCurrencyCatalog is App\Support\Currency::selectable() in display order.
// JPY is named for home-currency display but omitted here because it is not a
// two-decimal selectable currency.
var selectableCurrencyCatalog = []string{
	"CAD", "USD", "EUR", "GBP", "AUD", "NZD", "CHF",
	"MXN", "INR", "SGD", "HKD", "CNY", "ZAR", "BRL", "SEK", "NOK", "DKK",
}

var currencyDisplayNames = map[string]string{
	"CAD": "Canadian Dollar",
	"USD": "US Dollar",
	"EUR": "Euro",
	"GBP": "British Pound",
	"AUD": "Australian Dollar",
	"NZD": "New Zealand Dollar",
	"CHF": "Swiss Franc",
	"JPY": "Japanese Yen",
	"MXN": "Mexican Peso",
	"INR": "Indian Rupee",
	"SGD": "Singapore Dollar",
	"HKD": "Hong Kong Dollar",
	"CNY": "Chinese Yuan",
	"ZAR": "South African Rand",
	"BRL": "Brazilian Real",
	"SEK": "Swedish Krona",
	"NOK": "Norwegian Krone",
	"DKK": "Danish Krone",
}

// CurrencyCodeView is one ISO code with the English display name used by the
// Laravel currency picker ("USD — US Dollar").
type CurrencyCodeView struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

// MappedCurrencyAccount is an active account mapped to an enabled currency.
// Inactive, deleted, or other-tenant accounts are omitted.
type MappedCurrencyAccount struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// EnabledCurrencyView is one non-home company_currencies row.
type EnabledCurrencyView struct {
	ID              string                 `json:"id"`
	CurrencyCode    string                 `json:"currency_code"`
	Name            string                 `json:"name"`
	IsHome          bool                   `json:"is_home"`
	IsActive        bool                   `json:"is_active"`
	ARAccount       *MappedCurrencyAccount `json:"ar_account,omitempty"`
	APAccount       *MappedCurrencyAccount `json:"ap_account,omitempty"`
	GainLossAccount *MappedCurrencyAccount `json:"gain_loss_account,omitempty"`
}

// StoredExchangeRateView is one stored rate in the company scheme: base is the
// foreign currency, quote is the home currency, and Rate is exact decimal text
// (home units per 1 foreign unit) on RateDate.
type StoredExchangeRateView struct {
	ID        string `json:"id"`
	Shared    bool   `json:"shared"`
	BaseCode  string `json:"base_code"`
	QuoteCode string `json:"quote_code"`
	Rate      string `json:"rate"`
	RateDate  string `json:"rate_date"`
	Source    string `json:"source"`
	Provider  string `json:"provider,omitempty"`
}

// CurrencyRevaluationView is one period-end revaluation row, as shown on the
// currencies page. The rates are the exact decimal text snapshot.
type CurrencyRevaluationView struct {
	ID             int64             `json:"id"`
	AsOf           string            `json:"as_of_date"`
	RateSnapshot   map[string]string `json:"rate_snapshot"`
	JournalEntryID int64             `json:"journal_entry_id"`
	JournalEntryNo string            `json:"journal_entry_no"`
	ReversalID     int64             `json:"reversal_entry_id"`
}

// CompanyCurrencySettings is the staff currency settings snapshot.
//
// Rates include only this tenant's rows and explicitly shared rows (company
// stored as empty). Other tenants' rows are excluded. Quote is always the
// company home currency, matching the Laravel settings page and
// SetManualExchangeRate (foreign base, home quote).
type CompanyCurrencySettings struct {
	HomeCurrency   CurrencyCodeView          `json:"home_currency"`
	HomeSelectable bool                      `json:"home_selectable"`
	Available      []CurrencyCodeView        `json:"available"`
	Currencies     []EnabledCurrencyView     `json:"currencies"`
	Rates          []StoredExchangeRateView  `json:"rates"`
	Revaluations   []CurrencyRevaluationView `json:"revaluations"`
}

type storedRateListRow struct {
	ID        string `db:"id"`
	Company   string `db:"company"`
	BaseCode  string `db:"base_code"`
	QuoteCode string `db:"quote_code"`
	Rate      string `db:"rate"`
	RateDate  string `db:"rate_date"`
	Source    string `db:"source"`
	Provider  string `db:"provider"`
}

// GetCompanyCurrencySettings returns the settings projection after a live
// settings-section authorization check (membership, setup, and legal acceptance
// included). It reads stored rows only and does not call an exchange-rate provider.
func (s *Service) GetCompanyCurrencySettings(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) (CompanyCurrencySettings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CompanyCurrencySettings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return CompanyCurrencySettings{}, err
		}
	}
	var settings CompanyCurrencySettings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, currencySettingsReadAuthOptions)
		if err != nil {
			return err
		}
		settings, err = loadCompanyCurrencySettings(txApp, tenant.Company)
		return err
	})
	return settings, err
}

// SetCompanyManualExchangeRate records a tenant manual override through
// SetManualExchangeRate. The foreign currency must already be enabled on this
// company (active or inactive, never the home currency). The quote side is
// forced to the company home currency so a caller cannot flip the pair.
func (s *Service) SetCompanyManualExchangeRate(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input ManualExchangeRateInput,
) (ExchangeRate, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExchangeRate{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ExchangeRate{}, err
		}
	}
	var saved ExchangeRate
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, currencySettingsReadAuthOptions)
		if err != nil {
			return err
		}
		home := normalizedCompanyHomeCurrency(tenant.Company)
		foreign, err := normalizeCurrencyCode(input.ForeignCurrency)
		if err != nil || !IsSelectableCurrency(foreign) || foreign == home {
			return fmt.Errorf("%w: currency is not an enabled foreign currency", ErrInvalidExchangeRate)
		}
		if supplied := strings.ToUpper(strings.TrimSpace(input.HomeCurrency)); supplied != "" && supplied != home {
			return fmt.Errorf("%w: quote currency must be the company home currency", ErrInvalidExchangeRate)
		}
		row, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyCurrencies,
			"company = {:company} && currency_code = {:code}",
			dbx.Params{"company": tenant.Company.Id, "code": foreign},
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: currency is not enabled for this company", ErrInvalidExchangeRate)
			}
			return fmt.Errorf("lookup company currency %s: %w", foreign, err)
		}
		if row.GetString("company") != tenant.Company.Id || row.GetBool("is_home") {
			return fmt.Errorf("%w: currency is not an enabled foreign currency", ErrInvalidExchangeRate)
		}
		input.ForeignCurrency = foreign
		input.HomeCurrency = home
		input.Rate = strings.TrimSpace(input.Rate)
		saved, err = setManualExchangeRateInTx(txApp, tenant, input)
		return err
	})
	return saved, err
}

// DeactivateCompanyCurrency turns off one enabled foreign currency. Existing
// documents keep their amounts; Laravel only hides the currency from new forms.
func (s *Service) DeactivateCompanyCurrency(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	currencyRowID string,
) (string, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return "", access.ErrInvalidActor
	}
	currencyRowID = strings.TrimSpace(currencyRowID)
	if currencyRowID == "" {
		return "", fmt.Errorf("%w: currency id is required", ErrInvalidExchangeRate)
	}
	var code string
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, currencySettingsReadAuthOptions)
		if err != nil {
			return err
		}
		row, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyCurrencies,
			"id = {:id} && company = {:company}",
			dbx.Params{"id": currencyRowID, "company": tenant.Company.Id},
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: currency is not enabled for this company", ErrInvalidExchangeRate)
			}
			return fmt.Errorf("lookup company currency: %w", err)
		}
		if row.GetString("company") != tenant.Company.Id || row.GetBool("is_home") {
			return fmt.Errorf("%w: currency is not enabled for this company", ErrInvalidExchangeRate)
		}
		code = strings.ToUpper(strings.TrimSpace(row.GetString("currency_code")))
		row.Set("is_active", false)
		if err := txApp.Save(row); err != nil {
			return fmt.Errorf("deactivate company currency: %w", err)
		}
		return nil
	})
	return code, err
}

func loadCompanyCurrencySettings(app core.App, company *core.Record) (CompanyCurrencySettings, error) {
	homeCode := normalizedCompanyHomeCurrency(company)
	home := currencyCodeView(homeCode)
	out := CompanyCurrencySettings{
		HomeCurrency:   home,
		HomeSelectable: IsSelectableCurrency(homeCode),
		Available:      []CurrencyCodeView{},
		Currencies:     []EnabledCurrencyView{},
		Rates:          []StoredExchangeRateView{},
		Revaluations:   []CurrencyRevaluationView{},
	}

	rows, err := app.FindRecordsByFilter(
		CollectionCompanyCurrencies,
		"company = {:company}",
		"currency_code",
		0,
		0,
		dbx.Params{"company": company.Id},
	)
	if err != nil {
		return CompanyCurrencySettings{}, fmt.Errorf("list company currencies: %w", err)
	}
	taken := map[string]struct{}{homeCode: {}}
	for _, row := range rows {
		if row.GetString("company") != company.Id {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(row.GetString("currency_code")))
		if code == "" {
			continue
		}
		taken[code] = struct{}{}
		if row.GetBool("is_home") || code == homeCode {
			continue
		}
		view := EnabledCurrencyView{
			ID:           row.Id,
			CurrencyCode: code,
			Name:         currencyDisplayName(code),
			IsHome:       false,
			IsActive:     row.GetBool("is_active"),
		}
		ar, err := activeMappedAccount(app, company.Id, row.GetString("ar_account"))
		if err != nil {
			return CompanyCurrencySettings{}, err
		}
		ap, err := activeMappedAccount(app, company.Id, row.GetString("ap_account"))
		if err != nil {
			return CompanyCurrencySettings{}, err
		}
		gain, err := activeMappedAccount(app, company.Id, row.GetString("gain_loss_account"))
		if err != nil {
			return CompanyCurrencySettings{}, err
		}
		view.ARAccount = ar
		view.APAccount = ap
		view.GainLossAccount = gain
		out.Currencies = append(out.Currencies, view)
	}

	if out.HomeSelectable {
		for _, code := range selectableCurrencyCatalog {
			if _, exists := taken[code]; exists {
				continue
			}
			out.Available = append(out.Available, currencyCodeView(code))
		}
	}

	rates, err := listCompanyExchangeRateViews(app, company.Id, homeCode)
	if err != nil {
		return CompanyCurrencySettings{}, err
	}
	out.Rates = rates
	revaluations, err := listCurrencyRevaluationViews(app, company.Id)
	if err != nil {
		return CompanyCurrencySettings{}, err
	}
	out.Revaluations = revaluations
	return out, nil
}

func listCurrencyRevaluationViews(app core.App, companyID string) ([]CurrencyRevaluationView, error) {
	var rows []struct {
		ID           int64  `db:"public_id"`
		AsOf         string `db:"as_of_date"`
		Snapshot     string `db:"rate_snapshot"`
		JournalID    int64  `db:"journal_public_id"`
		JournalEntry string `db:"journal_entry_no"`
		ReversalID   int64  `db:"reversal_public_id"`
	}
	err := app.DB().NewQuery(`
		SELECT r.public_id, r.as_of_date, r.rate_snapshot,
		       COALESCE(j.public_id, 0) AS journal_public_id, COALESCE(j.entry_no, '') AS journal_entry_no,
		       COALESCE(rev.public_id, 0) AS reversal_public_id
		FROM ` + currencyRevaluations + ` r
		LEFT JOIN journal_entries j ON j.id = r.journal_entry AND j.company = r.company
		LEFT JOIN journal_entries rev ON rev.id = r.reversal_entry AND rev.company = r.company
		WHERE r.company = {:company}
		ORDER BY r.as_of_date DESC, r.public_id DESC
		LIMIT 12
	`).Bind(dbx.Params{"company": companyID}).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("list currency revaluations: %w", err)
	}
	out := make([]CurrencyRevaluationView, 0, len(rows))
	for _, row := range rows {
		snapshot := map[string]string{}
		if strings.TrimSpace(row.Snapshot) != "" {
			if err := json.Unmarshal([]byte(row.Snapshot), &snapshot); err != nil {
				return nil, fmt.Errorf("decode currency revaluation snapshot: %w", err)
			}
		}
		out = append(out, CurrencyRevaluationView{
			ID: row.ID, AsOf: row.AsOf, RateSnapshot: snapshot,
			JournalEntryID: row.JournalID, JournalEntryNo: row.JournalEntry,
			ReversalID: row.ReversalID,
		})
	}
	return out, nil
}

func listCompanyExchangeRateViews(app core.App, companyID, homeCode string) ([]StoredExchangeRateView, error) {
	quote, err := normalizeCurrencyCode(homeCode)
	if err != nil {
		return nil, fmt.Errorf("%w: home currency %q", ErrInvalidExchangeRate, homeCode)
	}
	var rows []storedRateListRow
	err = app.DB().NewQuery(`
		SELECT id,
		       COALESCE(company, '') AS company,
		       base_code,
		       quote_code,
		       rate,
		       rate_date,
		       source,
		       COALESCE(provider, '') AS provider
		FROM ` + CollectionExchangeRates + `
		WHERE (company = {:company} OR company = '')
		  AND quote_code = {:quote}
		ORDER BY rate_date DESC, id DESC
		LIMIT {:limit}
	`).Bind(dbx.Params{
		"company": companyID,
		"quote":   quote,
		"limit":   companyCurrencySettingsRateLimit,
	}).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("list exchange rates: %w", err)
	}
	out := make([]StoredExchangeRateView, 0, len(rows))
	for _, row := range rows {
		owner := strings.TrimSpace(row.Company)
		if owner != "" && owner != companyID {
			continue
		}
		rateText := strings.TrimSpace(row.Rate)
		if !exactStoredRateText.MatchString(rateText) {
			return nil, fmt.Errorf("%w: stored rate %q is not exact decimal text", ErrInvalidExchangeRate, rateText)
		}
		rateDate, err := ParseDateOnly(strings.TrimSpace(row.RateDate))
		if err != nil {
			return nil, fmt.Errorf("%w: stored rate_date %q: %w", ErrInvalidExchangeRate, row.RateDate, err)
		}
		source := strings.TrimSpace(row.Source)
		if !isValidExchangeRateSource(source) {
			return nil, fmt.Errorf("%w: stored source %q", ErrInvalidExchangeRate, source)
		}
		base := strings.ToUpper(strings.TrimSpace(row.BaseCode))
		if base == "" || base == quote {
			continue
		}
		out = append(out, StoredExchangeRateView{
			ID:        row.ID,
			Shared:    owner == "",
			BaseCode:  base,
			QuoteCode: quote,
			Rate:      rateText,
			RateDate:  string(rateDate),
			Source:    source,
			Provider:  strings.TrimSpace(row.Provider),
		})
	}
	return out, nil
}

func activeMappedAccount(app core.App, companyID, accountID string) (*MappedCurrencyAccount, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, nil
	}
	rec, err := app.FindRecordById(CollectionAccounts, accountID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("load mapped account: %w", err)
	}
	if rec.GetString("company") != companyID || accountDeleted(rec) || !rec.GetBool("is_active") {
		return nil, nil
	}
	publicID := int64(rec.GetFloat("public_id"))
	if publicID <= 0 {
		return nil, nil
	}
	return &MappedCurrencyAccount{
		ID:   publicID,
		Code: rec.GetString("code"),
		Name: rec.GetString("name"),
	}, nil
}

func currencyCodeView(code string) CurrencyCodeView {
	name := currencyDisplayName(code)
	return CurrencyCodeView{Code: code, Name: name, Label: code + " — " + name}
}

func currencyDisplayName(code string) string {
	if name, ok := currencyDisplayNames[code]; ok {
		return name
	}
	return code
}
