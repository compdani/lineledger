package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Service owns the nightly insight generator and the optional AI narrator.
type Service struct {
	app      core.App
	template Narrator
	ai       Narrator
	aiUsable bool
	maxCands int
}

// New builds the production service from Laravel's configuration names.
func New(app core.App) *Service {
	return newService(app, AIConfigFromEnv(func(key string) string { return envValue(key) }))
}

func newService(app core.App, config AIConfig) *Service {
	service := &Service{app: app, template: TemplateNarrator{}, maxCands: config.MaxCandidates}
	if service.maxCands < 1 {
		service.maxCands = 3
	}
	if config.Usable() {
		service.ai = ClaudeNarrator{Config: config, Fallback: TemplateNarrator{}}
		service.aiUsable = true
	}
	return service
}

// Generate computes and stores one company's insight for its local day. It is
// idempotent per (company, day): the unique index backstops a concurrent run.
func (s *Service) Generate(ctx context.Context, company *core.Record, now time.Time) (*core.Record, error) {
	if s == nil || s.app == nil || company == nil {
		return nil, errors.New("insights: invalid generator input")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	today := companyToday(company, now)
	date := today.Format(time.DateOnly)
	existing, err := s.existing(company.Id, date)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	candidates := []Candidate{}
	for _, detector := range detectors() {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		found, err := detector.Detect(s.app, company, today)
		if err != nil {
			return nil, fmt.Errorf("detector %s: %w", detector.Key(), err)
		}
		candidates = append(candidates, found...)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	recent, err := s.recent(company.Id, today)
	if err != nil {
		return nil, err
	}
	yesterday := today.AddDate(0, 0, -1).Format(time.DateOnly)
	var yesterdayCategory *Category
	for _, row := range recent {
		if row.InsightDate == yesterday {
			if detector := detectorByKey(row.Type); detector != nil {
				category := detector.Category()
				yesterdayCategory = &category
			}
			break
		}
	}
	ranked := Rank(candidates, recent, yesterdayCategory, company.Id, today)
	if len(ranked) == 0 {
		return nil, nil
	}

	narrator := s.template
	if s.aiUsable && companyNarrationEnabled(company) {
		narrator = s.ai
	}
	offered := ranked
	if len(offered) > s.maxCands {
		offered = offered[:s.maxCands]
	}
	narrated := narrator.Narrate(ctx, offered, s.contextFor(company, date, recent))
	if narrated.Key == "" {
		narrated = Narrated{Key: ranked[0].Key, Headline: ranked[0].Headline, Body: ranked[0].Body, Source: "template"}
	}
	var facts map[string]any
	for _, candidate := range ranked {
		if candidate.Key == narrated.Key {
			facts = candidate.Facts
			break
		}
	}
	if facts == nil {
		facts = ranked[0].Facts
	}

	collection, err := s.app.FindCollectionByNameOrId("daily_insights")
	if err != nil {
		return nil, err
	}
	record := core.NewRecord(collection)
	record.Set("company", company.Id)
	record.Set("insight_date", date)
	record.Set("type", narrated.Key)
	record.Set("source", narrated.Source)
	record.Set("headline", narrated.Headline)
	record.Set("body", narrated.Body)
	record.Set("facts", facts)
	if err := s.app.Save(record); err != nil {
		// A concurrent run may have won the unique (company, date) index.
		if existing, fetchErr := s.existing(company.Id, date); fetchErr == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return s.app.FindRecordById("daily_insights", record.Id)
}

func (s *Service) existing(companyID, date string) (*core.Record, error) {
	record, err := s.app.FindFirstRecordByFilter("daily_insights",
		"company = {:company} && insight_date = {:date}", map[string]any{"company": companyID, "date": date})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return record, err
}

func (s *Service) recent(companyID string, today time.Time) ([]RecentInsight, error) {
	var rows []RecentInsight
	err := s.app.DB().NewQuery(`
		SELECT type, insight_date, headline FROM daily_insights
		WHERE company = {:company} AND insight_date >= {:floor}
		ORDER BY insight_date DESC
	`).Bind(map[string]any{
		"company": companyID, "floor": today.AddDate(0, 0, -21).Format(time.DateOnly),
	}).All(&rows)
	return rows, err
}

func (s *Service) contextFor(company *core.Record, date string, recent []RecentInsight) Context {
	recentContext := make([]map[string]any, 0, minInt(7, len(recent)))
	for index, row := range recent {
		if index >= 7 {
			break
		}
		recentContext = append(recentContext, map[string]any{
			"date": row.InsightDate, "key": row.Type, "headline": row.Headline,
		})
	}
	var organizationType any
	if value := strings.TrimSpace(company.GetString("organization_type")); value != "" {
		organizationType = value
	}
	return Context{
		Today: date,
		Company: map[string]any{
			"organization_type": organizationType,
			"is_non_profit":     isNonProfit(company),
			"tracks_membership": tracksMembership(company),
			"home_currency":     homeCurrency(company),
		},
		RecentInsights: recentContext,
	}
}

func companyNarrationEnabled(company *core.Record) bool {
	var settings struct {
		Insights struct {
			AINarration bool `json:"ai_narration"`
		} `json:"insights"`
	}
	_ = company.UnmarshalJSONField("settings", &settings)
	return settings.Insights.AINarration
}

// Insight is the history-page projection of one stored row.
type Insight struct {
	ID            string         `json:"id"`
	Date          string         `json:"date"`
	Type          string         `json:"type"`
	Source        string         `json:"source"`
	Headline      string         `json:"headline"`
	Body          string         `json:"body"`
	Facts         map[string]any `json:"facts"`
	Category      string         `json:"category,omitempty"`
	CategoryLabel string         `json:"category_label,omitempty"`
	CTA           *CTA           `json:"cta,omitempty"`
}

// History returns one page of stored insights, newest first.
func (s *Service) History(company *core.Record, page, perPage int) ([]Insight, int, error) {
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > 100 {
		perPage = 30
	}
	var total int
	if err := s.app.DB().NewQuery("SELECT COUNT(*) FROM daily_insights WHERE company = {:company}").
		Bind(bind(company)).Row(&total); err != nil {
		return nil, 0, err
	}
	records, err := s.app.FindRecordsByFilter("daily_insights", "company = {:company}", "-insight_date", perPage, (page-1)*perPage, bind(company))
	if err != nil {
		return nil, 0, err
	}
	out := make([]Insight, 0, len(records))
	for _, record := range records {
		out = append(out, s.project(record, company))
	}
	return out, total, nil
}

// Today returns the current or yesterday's insight when one exists. The
// dashboard card accepts yesterday so a read just after midnight keeps its card.
func (s *Service) Today(company *core.Record, now time.Time) (*Insight, error) {
	today := companyToday(company, now)
	records, err := s.app.FindRecordsByFilter("daily_insights",
		"company = {:company} && insight_date >= {:floor}", "-insight_date", 2, 0,
		map[string]any{"company": company.Id, "floor": today.AddDate(0, 0, -1).Format(time.DateOnly)})
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	insight := s.project(records[0], company)
	return &insight, nil
}

func (s *Service) project(record *core.Record, company *core.Record) Insight {
	insight := Insight{
		ID: record.Id, Date: record.GetString("insight_date"), Type: record.GetString("type"),
		Source: record.GetString("source"), Headline: record.GetString("headline"), Body: record.GetString("body"),
	}
	var facts map[string]any
	if json.Valid([]byte(record.GetString("facts"))) {
		_ = json.Unmarshal([]byte(record.GetString("facts")), &facts)
	}
	insight.Facts = facts
	if detector := detectorByKey(insight.Type); detector != nil {
		insight.Category = string(detector.Category())
		insight.CategoryLabel = detector.Category().Label()
		insight.CTA = detector.CTA(company)
	}
	return insight
}

// ShowOnDashboard reads the per-user preference; empty means the Laravel default
// of true.
func ShowOnDashboard(user *core.Record) bool {
	return user.GetString("show_daily_insights") != "false"
}

// SetShowOnDashboard persists the per-user preference.
func SetShowOnDashboard(app core.App, user *core.Record, show bool) error {
	value := "false"
	if show {
		value = "true"
	}
	return app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(user.Collection().Name, user.Id)
		if err != nil {
			return err
		}
		live.Set("show_daily_insights", value)
		return tx.Save(live)
	})
}
