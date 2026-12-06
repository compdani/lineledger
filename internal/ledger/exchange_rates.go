package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	// CollectionExchangeRates is the locked PocketBase collection storing exact
	// decimal(18,8) exchange rates (home/quote units per 1 foreign/base unit).
	CollectionExchangeRates = "exchange_rates"

	// Exchange rate source values matching Laravel App\Models\ExchangeRate.
	ExchangeRateSourceAPI     = "api"
	ExchangeRateSourceManual  = "manual"
	ExchangeRateSourceOpening = "opening"

	maxExchangeRateProviderRunes = 64

	auditActionExchangeRateUpserted = "exchange_rate.upserted"
	auditResourceExchangeRate       = "exchange_rate"
)

var (
	// ErrMissingExchangeRate is returned when no stored tenant override or
	// shared/global rate exists on or before the requested as-of date.
	ErrMissingExchangeRate = errors.New("missing exchange rate")

	// ErrInvalidExchangeRate is returned when exchange-rate lookup or write
	// arguments (currency codes, rate text, date, source, company, or provider)
	// fail validation.
	ErrInvalidExchangeRate = errors.New("invalid exchange rate")

	isoCurrencyCodePattern = regexp.MustCompile(`^[A-Z]{3}$`)

	exchangeRateReadAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AnySection:     []auth.Section{auth.SectionAccounting, auth.SectionSettings},
		RequiredScopes: []string{"accounting:read"},
	}

	exchangeRateWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionSettings},
		RequiredScopes: []string{"settings:write"},
	}
)

// MissingExchangeRateError reports the specific currency pair and as-of date
// that had no stored rate on file.
type MissingExchangeRateError struct {
	BaseCode  string
	QuoteCode string
	AsOf      DateOnly
}

func (e *MissingExchangeRateError) Error() string {
	return fmt.Sprintf("no exchange rate found for %s->%s on or before %s", e.BaseCode, e.QuoteCode, e.AsOf)
}

func (e *MissingExchangeRateError) Unwrap() error {
	return ErrMissingExchangeRate
}

// ExchangeRate represents one stored exchange rate row ("Rate" quote units per
// 1 base unit on RateDate). CompanyID is empty for shared/global rates and set
// to the company's PocketBase record ID for tenant-specific overrides.
type ExchangeRate struct {
	ID        string     `json:"id"`
	CompanyID string     `json:"company_id"`
	BaseCode  string     `json:"base_code"`
	QuoteCode string     `json:"quote_code"`
	Rate      string     `json:"rate"`
	RateDate  DateOnly   `json:"rate_date"`
	Source    string     `json:"source"`
	Provider  string     `json:"provider"`
	FetchedAt *time.Time `json:"fetched_at,omitempty"`
}

// ExchangeRateWriteInput describes one validated exchange-rate upsert.
//
// Leave CompanyID empty for shared/global rates (for example, scheduled
// provider fetches with Source = ExchangeRateSourceAPI). Set CompanyID to a
// company record ID for tenant-specific overrides (Source = ExchangeRateSourceManual
// or ExchangeRateSourceOpening).
type ExchangeRateWriteInput struct {
	CompanyID string
	BaseCode  string
	QuoteCode string
	Rate      string
	RateDate  DateOnly
	Source    string
	Provider  string
	FetchedAt *time.Time
}

// ManualExchangeRateInput describes a tenant-scoped manual rate override written
// through Service.SetManualExchangeRate. HomeCurrency is optional and defaults
// to the tenant company's currency_code.
type ManualExchangeRateInput struct {
	ForeignCurrency string
	HomeCurrency    string
	Rate            string
	RateDate        DateOnly
}

type storedExchangeRateRow struct {
	ID        string `db:"id"`
	Company   string `db:"company"`
	BaseCode  string `db:"base_code"`
	QuoteCode string `db:"quote_code"`
	Rate      string `db:"rate"`
	RateDate  string `db:"rate_date"`
	Source    string `db:"source"`
	Provider  string `db:"provider"`
	FetchedAt string `db:"fetched_at"`
}

// LookupExchangeRate resolves the exact decimal exchange rate ("quote units per
// 1 base unit") for foreignCurrency->homeCurrency as of asOf using only native
// PocketBase storage (never making external provider HTTP calls).
//
// Scope and date precedence follow Laravel's ExchangeRateService.
//  1. Identity: foreign == home returns "1".
//  2. Tenant-specific stored rate for companyID with rate_date <= asOf,
//     most recent rate_date first, then deterministic source precedence
//     (manual > opening > api) for same-date rows.
//  3. Shared stored rate (empty company) with rate_date <= asOf,
//     using the same date and source precedence.
//  4. ErrMissingExchangeRate when no stored rate applies.
func LookupExchangeRate(app core.App, companyID, foreignCurrency, homeCurrency string, asOf DateOnly) (string, error) {
	rec, err := LookupStoredExchangeRate(app, companyID, foreignCurrency, homeCurrency, asOf)
	if err != nil {
		return "", err
	}
	return rec.Rate, nil
}

// LookupStoredExchangeRate resolves the winning stored ExchangeRate record for
// foreignCurrency->homeCurrency on or before asOf, enforcing tenant isolation
// and deterministic source precedence without performing external calls.
func LookupStoredExchangeRate(app core.App, companyID, foreignCurrency, homeCurrency string, asOf DateOnly) (ExchangeRate, error) {
	if app == nil {
		return ExchangeRate{}, fmt.Errorf("%w: app is required", ErrInvalidExchangeRate)
	}
	base, err := normalizeCurrencyCode(foreignCurrency)
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: base currency %q: %w", ErrInvalidExchangeRate, foreignCurrency, err)
	}
	quote, err := normalizeCurrencyCode(homeCurrency)
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: quote currency %q: %w", ErrInvalidExchangeRate, homeCurrency, err)
	}
	date, err := ParseDateOnly(strings.TrimSpace(string(asOf)))
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: as-of date %q: %w", ErrInvalidExchangeRate, asOf, err)
	}

	companyID = strings.TrimSpace(companyID)
	if base == quote {
		return ExchangeRate{
			CompanyID: companyID,
			BaseCode:  base,
			QuoteCode: quote,
			Rate:      "1",
			RateDate:  date,
		}, nil
	}

	if companyID != "" {
		row, found, err := queryStoredExchangeRate(app, companyID, base, quote, date)
		if err != nil {
			return ExchangeRate{}, err
		}
		if found {
			return row, nil
		}
	}

	row, found, err := queryStoredExchangeRate(app, "", base, quote, date)
	if err != nil {
		return ExchangeRate{}, err
	}
	if found {
		return row, nil
	}

	return ExchangeRate{}, &MissingExchangeRateError{
		BaseCode:  base,
		QuoteCode: quote,
		AsOf:      date,
	}
}

func queryStoredExchangeRate(app core.App, companyID, base, quote string, asOf DateOnly) (ExchangeRate, bool, error) {
	var raw storedExchangeRateRow
	err := app.DB().NewQuery(`
		SELECT id, company, base_code, quote_code, rate, rate_date, source, provider, fetched_at
		FROM ` + CollectionExchangeRates + `
		WHERE company = {:company}
		  AND base_code = {:base}
		  AND quote_code = {:quote}
		  AND rate_date <= {:as_of}
		ORDER BY
		  rate_date DESC,
		  CASE source
		    WHEN 'manual' THEN 3
		    WHEN 'opening' THEN 2
		    WHEN 'api' THEN 1
		    ELSE 0
		  END DESC,
		  updated DESC,
		  created DESC,
		  id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"base":    base,
		"quote":   quote,
		"as_of":   string(asOf),
	}).One(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ExchangeRate{}, false, nil
	}
	if err != nil {
		return ExchangeRate{}, false, fmt.Errorf("lookup exchange rate %s->%s as of %s: %w", base, quote, asOf, err)
	}

	normalizedRate, ok := NormalizeFXRate(raw.Rate)
	if !ok {
		return ExchangeRate{}, false, fmt.Errorf("%w: stored rate %q for %s->%s on %s is malformed", ErrInvalidExchangeRate, raw.Rate, base, quote, raw.RateDate)
	}
	rateDate, err := ParseDateOnly(strings.TrimSpace(raw.RateDate))
	if err != nil {
		return ExchangeRate{}, false, fmt.Errorf("%w: stored rate_date %q is invalid: %w", ErrInvalidExchangeRate, raw.RateDate, err)
	}

	return ExchangeRate{
		ID:        raw.ID,
		CompanyID: raw.Company,
		BaseCode:  raw.BaseCode,
		QuoteCode: raw.QuoteCode,
		Rate:      normalizedRate,
		RateDate:  rateDate,
		Source:    raw.Source,
		Provider:  raw.Provider,
		FetchedAt: parseStoredTimestamp(raw.FetchedAt),
	}, true, nil
}

// UpsertExchangeRate validates and stores one exact exchange rate row in
// PocketBase, updating in place on the natural key (company, base_code,
// quote_code, rate_date, source).
//
// Safe to call inside an active transaction (txApp) from operator workflows,
// CLI/admin tools, or future background provider fetchers.
func UpsertExchangeRate(txApp core.App, input ExchangeRateWriteInput) (ExchangeRate, error) {
	if txApp == nil {
		return ExchangeRate{}, fmt.Errorf("%w: app is required", ErrInvalidExchangeRate)
	}
	base, err := normalizeCurrencyCode(input.BaseCode)
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: base currency %q: %w", ErrInvalidExchangeRate, input.BaseCode, err)
	}
	quote, err := normalizeCurrencyCode(input.QuoteCode)
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: quote currency %q: %w", ErrInvalidExchangeRate, input.QuoteCode, err)
	}
	if base == quote {
		return ExchangeRate{}, fmt.Errorf("%w: base and quote currencies must differ (%s)", ErrInvalidExchangeRate, base)
	}

	rate, ok := NormalizeFXRate(input.Rate)
	if !ok {
		return ExchangeRate{}, fmt.Errorf("%w: rate %q must be a positive decimal with at most 10 whole digits and 8 decimal places", ErrInvalidExchangeRate, input.Rate)
	}

	rateDate, err := ParseDateOnly(strings.TrimSpace(string(input.RateDate)))
	if err != nil {
		return ExchangeRate{}, fmt.Errorf("%w: rate_date %q: %w", ErrInvalidExchangeRate, input.RateDate, err)
	}

	source := strings.TrimSpace(input.Source)
	if !isValidExchangeRateSource(source) {
		return ExchangeRate{}, fmt.Errorf("%w: unsupported source %q", ErrInvalidExchangeRate, input.Source)
	}

	provider := strings.TrimSpace(input.Provider)
	if utf8.RuneCountInString(provider) > maxExchangeRateProviderRunes || strings.ContainsAny(provider, "\r\n\x00") {
		return ExchangeRate{}, fmt.Errorf("%w: invalid provider %q", ErrInvalidExchangeRate, input.Provider)
	}

	companyID := strings.TrimSpace(input.CompanyID)
	if companyID != "" {
		if _, err := txApp.FindRecordById(auth.CollectionCompanies, companyID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ExchangeRate{}, fmt.Errorf("%w: company %q does not exist", ErrInvalidExchangeRate, companyID)
			}
			return ExchangeRate{}, fmt.Errorf("verify exchange rate company %q: %w", companyID, err)
		}
	}

	var fetchedAt *time.Time
	if input.FetchedAt != nil && !input.FetchedAt.IsZero() {
		utc := input.FetchedAt.UTC()
		fetchedAt = &utc
	}

	rec, err := txApp.FindFirstRecordByFilter(
		CollectionExchangeRates,
		"company = {:company} && base_code = {:base} && quote_code = {:quote} && rate_date = {:rate_date} && source = {:source}",
		dbx.Params{
			"company":   companyID,
			"base":      base,
			"quote":     quote,
			"rate_date": string(rateDate),
			"source":    source,
		},
	)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return ExchangeRate{}, fmt.Errorf("lookup existing exchange rate: %w", err)
		}
		col, colErr := txApp.FindCollectionByNameOrId(CollectionExchangeRates)
		if colErr != nil {
			return ExchangeRate{}, fmt.Errorf("load %s collection: %w", CollectionExchangeRates, colErr)
		}
		rec = core.NewRecord(col)
		rec.Set("company", companyID)
		rec.Set("base_code", base)
		rec.Set("quote_code", quote)
		rec.Set("rate_date", string(rateDate))
		rec.Set("source", source)
	}

	rec.Set("rate", rate)
	rec.Set("provider", provider)
	if fetchedAt != nil {
		rec.Set("fetched_at", *fetchedAt)
	} else {
		rec.Set("fetched_at", "")
	}

	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ExchangeRate{}, fmt.Errorf("%w: concurrent exchange rate insert: %w", errRetryableTxRace, err)
		}
		return ExchangeRate{}, fmt.Errorf("save exchange rate: %w", err)
	}

	return ExchangeRate{
		ID:        rec.Id,
		CompanyID: companyID,
		BaseCode:  base,
		QuoteCode: quote,
		Rate:      rate,
		RateDate:  rateDate,
		Source:    source,
		Provider:  provider,
		FetchedAt: fetchedAt,
	}, nil
}

// UpsertSharedProviderExchangeRate writes one validated shared/global provider
// rate (company = ”, source = "api"). Intended for future scheduled fetch
// workers or operator sync jobs running outside journal transactions.
func UpsertSharedProviderExchangeRate(
	txApp core.App,
	baseCode, quoteCode, rate string,
	rateDate DateOnly,
	provider string,
	fetchedAt time.Time,
) (ExchangeRate, error) {
	if fetchedAt.IsZero() {
		fetchedAt = time.Now().UTC()
	} else {
		fetchedAt = fetchedAt.UTC()
	}
	return UpsertExchangeRate(txApp, ExchangeRateWriteInput{
		CompanyID: "",
		BaseCode:  baseCode,
		QuoteCode: quoteCode,
		Rate:      rate,
		RateDate:  rateDate,
		Source:    ExchangeRateSourceAPI,
		Provider:  provider,
		FetchedAt: &fetchedAt,
	})
}

// LookupExchangeRate resolves the effective stored exchange rate for a tenant
// after live authorization. HomeCurrency defaults to the company's home
// currency_code when omitted.
func (s *Service) LookupExchangeRate(
	ctx context.Context,
	actor *access.Principal,
	companyID, foreignCurrency, homeCurrency string,
	asOf DateOnly,
) (ExchangeRate, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExchangeRate{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ExchangeRate{}, err
		}
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, exchangeRateReadAuthOptions)
	if err != nil {
		return ExchangeRate{}, err
	}
	quote := strings.TrimSpace(homeCurrency)
	if quote == "" {
		quote = tenant.Company.GetString("currency_code")
	}
	return LookupStoredExchangeRate(s.app, tenant.Company.Id, foreignCurrency, quote, asOf)
}

// SetManualExchangeRate atomically records or updates a company-scoped manual
// exchange-rate override after live SectionSettings authorization, recording an
// audit event in the same database transaction.
func (s *Service) SetManualExchangeRate(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input ManualExchangeRateInput,
) (ExchangeRate, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExchangeRate{}, access.ErrInvalidActor
	}
	var saved ExchangeRate
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, exchangeRateWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		var err error
		saved, err = setManualExchangeRateInTx(txApp, tenant, input)
		return err
	})
	return saved, err
}

func setManualExchangeRateInTx(txApp core.App, tenant *access.AuthorizedTenant, input ManualExchangeRateInput) (ExchangeRate, error) {
	quote := strings.TrimSpace(input.HomeCurrency)
	if quote == "" {
		quote = tenant.Company.GetString("currency_code")
	}
	res, upsertErr := UpsertExchangeRate(txApp, ExchangeRateWriteInput{
		CompanyID: tenant.Company.Id,
		BaseCode:  input.ForeignCurrency,
		QuoteCode: quote,
		Rate:      input.Rate,
		RateDate:  input.RateDate,
		Source:    ExchangeRateSourceManual,
	})
	if upsertErr != nil {
		return ExchangeRate{}, upsertErr
	}

	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	if auditErr := audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          auditActionExchangeRateUpserted,
		ResourceType:    auditResourceExchangeRate,
		ResourceID:      res.ID,
		OccurredAt:      time.Now().UTC(),
		Payload: map[string]any{
			"base_code":  res.BaseCode,
			"quote_code": res.QuoteCode,
			"rate":       res.Rate,
			"rate_date":  string(res.RateDate),
			"source":     res.Source,
		},
	}); auditErr != nil {
		return ExchangeRate{}, fmt.Errorf("save exchange rate audit row: %w", auditErr)
	}
	return res, nil
}

func normalizeCurrencyCode(raw string) (string, error) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if !isoCurrencyCodePattern.MatchString(code) {
		return "", ErrInvalidExchangeRate
	}
	return code, nil
}

func isValidExchangeRateSource(source string) bool {
	switch source {
	case ExchangeRateSourceAPI, ExchangeRateSourceManual, ExchangeRateSourceOpening:
		return true
	default:
		return false
	}
}

func parseStoredTimestamp(raw string) *time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.000Z",
		"2006-01-02 15:04:05Z",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			utc := parsed.UTC()
			return &utc
		}
	}
	return nil
}
