package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

const defaultFrankfurterURL = "https://api.frankfurter.dev/v1"

type RateProvider interface {
	Rates(context.Context, string, []string, ledger.DateOnly) (map[string]json.Number, error)
}

type Frankfurter struct {
	BaseURL string
	Client  *http.Client
}

func (f Frankfurter) Rates(ctx context.Context, base string, quotes []string, date ledger.DateOnly) (map[string]json.Number, error) {
	root := f.BaseURL
	if root == "" {
		root = defaultFrankfurterURL
	}
	u, err := url.Parse(strings.TrimRight(root, "/") + "/" + string(date))
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("base", base)
	query.Set("symbols", strings.Join(quotes, ","))
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Frankfurter returned HTTP %d", res.StatusCode)
	}
	var body struct {
		Rates map[string]json.Number `json:"rates"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&body); err != nil {
		return nil, err
	}
	return body.Rates, nil
}

type pair struct {
	Base  string `db:"base"`
	Quote string `db:"quote"`
}

func activePairs(ctx context.Context, app core.App) ([]pair, error) {
	var pairs []pair
	err := app.DB().NewQuery(`
		SELECT DISTINCT UPPER(cc.currency_code) AS base, UPPER(c.currency_code) AS quote
		FROM company_currencies cc JOIN companies c ON c.id = cc.company
		WHERE cc.is_active = 1 AND cc.is_home = 0 AND c.multicurrency_enabled = 1
		  AND c.deleted_at = '' AND UPPER(cc.currency_code) != UPPER(c.currency_code)
		ORDER BY base, quote
	`).WithContext(ctx).All(&pairs)
	return pairs, err
}

func (s *Service) fetchRates(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	date := ledger.DateOnly(window.Start.Format(time.DateOnly))
	pairs, err := activePairs(ctx, s.app)
	if err != nil {
		return err
	}
	var problems []error
	for len(pairs) > 0 {
		end := 1
		for end < len(pairs) && pairs[end].Base == pairs[0].Base {
			end++
		}
		group := pairs[:end]
		pairs = pairs[end:]
		if err := ctx.Err(); err != nil {
			return err
		}
		base := group[0].Base
		quotes := make([]string, 0, len(group))
		for _, p := range group {
			quotes = append(quotes, p.Quote)
		}
		rates, err := s.RateProvider.Rates(ctx, base, quotes, date)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		valid := make(map[string]string, len(quotes))
		for _, quote := range quotes {
			rate, ok := providerRate(rates[quote].String())
			if !ok {
				problems = append(problems, errors.New("requested exchange rate missing or invalid"))
				continue
			}
			valid[quote] = rate
		}
		if len(valid) == 0 {
			continue
		}
		fetchedAt := time.Now().UTC()
		if err := lease.Transaction(func(tx core.App) error {
			for _, quote := range quotes {
				if rate, exists := valid[quote]; exists {
					if _, err := ledger.UpsertSharedProviderExchangeRate(tx, base, quote, rate, date, "frankfurter", fetchedAt); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return errors.Join(problems...)
}

// providerRate rounds the provider's number to the Laravel decimal(18,8)
// field without first passing the value through binary floating point.
func providerRate(raw string) (string, bool) {
	if len(raw) > 40 {
		return "", false
	}
	if _, exponent, found := strings.Cut(strings.ToLower(raw), "e"); found {
		e, err := strconv.Atoi(exponent)
		if err != nil || e < -32 || e > 32 {
			return "", false
		}
	}
	rate, ok := new(big.Rat).SetString(raw)
	if !ok || rate.Sign() <= 0 {
		return "", false
	}
	return ledger.NormalizeFXRate(rate.FloatString(8))
}

type StalePair struct {
	Base      string   `json:"base"`
	Quote     string   `json:"quote"`
	FetchedAt *string  `json:"fetched_at"`
	AgeHours  *float64 `json:"age_hours"`
	Reason    string   `json:"reason"`
}

type RateHealth struct {
	Status          string      `json:"status"`
	Healthy         bool        `json:"healthy"`
	Reason          string      `json:"reason"`
	CheckedAt       string      `json:"checked_at"`
	MaxAgeHours     int         `json:"max_age_hours"`
	ExpectedPairs   int         `json:"expected_pairs"`
	NewestFetchedAt *string     `json:"newest_fetched_at"`
	AgeHours        *float64    `json:"age_hours"`
	StalePairs      []StalePair `json:"stale_pairs"`
}

func (s *Service) RateHealth(ctx context.Context, now time.Time) (RateHealth, error) {
	now = now.UTC()
	pairs, err := activePairs(ctx, s.app)
	if err != nil {
		return RateHealth{}, err
	}
	report := RateHealth{Status: "ok", Healthy: true, CheckedAt: now.Format(time.RFC3339),
		MaxAgeHours: s.FXMaxAgeHours, ExpectedPairs: len(pairs), StalePairs: []StalePair{}}
	if len(pairs) == 0 {
		report.Reason = "No active foreign currencies configured; nothing to fetch."
		return report, nil
	}
	var newest time.Time
	for _, p := range pairs {
		var raw string
		err := s.app.DB().NewQuery(`SELECT COALESCE(MAX(fetched_at), '')
			FROM exchange_rates
			WHERE company = '' AND source = 'api' AND base_code = {:base} AND quote_code = {:quote}
		`).WithContext(ctx).Bind(map[string]any{"base": p.Base, "quote": p.Quote}).Row(&raw)
		if err != nil {
			return RateHealth{}, err
		}
		stale := StalePair{Base: p.Base, Quote: p.Quote, Reason: "never fetched"}
		if raw != "" {
			fetched, err := time.Parse(types.DefaultDateLayout, raw)
			if err != nil {
				return RateHealth{}, err
			}
			if fetched.After(newest) {
				newest = fetched
			}
			age := max(0, now.Sub(fetched).Hours())
			if age <= float64(s.FXMaxAgeHours) {
				continue
			}
			iso := fetched.Format(time.RFC3339)
			rounded := math.Round(age*100) / 100
			stale.FetchedAt, stale.AgeHours = &iso, &rounded
			stale.Reason = fmt.Sprintf("last fetched %.1fh ago (max %dh)", age, s.FXMaxAgeHours)
		}
		report.StalePairs = append(report.StalePairs, stale)
	}
	if !newest.IsZero() {
		iso := newest.Format(time.RFC3339)
		age := math.Round(max(0, now.Sub(newest).Hours())*100) / 100
		report.NewestFetchedAt, report.AgeHours = &iso, &age
	}
	if len(report.StalePairs) == 0 {
		report.Reason = fmt.Sprintf("All %d foreign currency pair(s) refreshed within %dh.", len(pairs), s.FXMaxAgeHours)
		return report, nil
	}
	labels := make([]string, 0, len(report.StalePairs))
	for _, p := range report.StalePairs {
		labels = append(labels, p.Base+"→"+p.Quote)
	}
	report.Healthy, report.Status = false, "stale"
	report.Reason = fmt.Sprintf("%d of %d foreign currency pair(s) stale (older than %dh): %s.",
		len(labels), len(pairs), s.FXMaxAgeHours, strings.Join(labels, ", "))
	return report, nil
}
