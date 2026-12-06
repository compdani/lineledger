package insights

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/spf13/cobra"
)

func testApp(t *testing.T) *core.BaseApp {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	return app
}

func testCompany(t *testing.T, app core.App, slug string, settings map[string]any) *core.Record {
	t.Helper()
	collection, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Set("name", "Insight "+slug)
	record.Set("slug", slug)
	record.Set("active", true)
	record.Set("currency_code", "USD")
	record.Set("timezone", "UTC")
	record.Set("fiscal_year_start_month", 1)
	if settings != nil {
		record.Set("settings", settings)
	}
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	return record
}

func pausedRecurring(t *testing.T, app core.App, company *core.Record) *core.Record {
	t.Helper()
	collection, err := app.FindCollectionByNameOrId("recurring_documents")
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Set("company", company.Id)
	record.Set("name", "Customer subscription")
	record.Set("document_kind", "invoice")
	record.Set("automation_mode", "draft")
	record.Set("frequency", "monthly")
	record.Set("day_anchor", "day_of_month")
	record.Set("day_of_month", 1)
	record.Set("start_date", "2026-01-01")
	record.Set("next_run_date", "2026-02-01")
	record.Set("end_type", "never")
	record.Set("is_active", false)
	record.Set("paused_reason", "A line account was archived")
	record.Set("template", map[string]any{"contact_id": 1, "lines": []any{}})
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestSelectorAntiRepeatUrgentAndDeterministicOrder(t *testing.T) {
	today := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	candidates := []Candidate{
		{Key: "a", Category: CategoryFact, Score: 50},
		{Key: "b", Category: CategoryDeadline, Score: 50},
		{Key: "urgent", Category: CategoryHygiene, Score: 10, Urgent: true},
	}
	recent := []RecentInsight{
		{Type: "a", InsightDate: "2026-05-19"},
		{Type: "urgent", InsightDate: "2026-05-19"},
	}
	ranked := Rank(candidates, recent, nil, "company-1", today)
	foundA, foundUrgent := false, false
	for _, candidate := range ranked {
		if candidate.Key == "a" {
			foundA = true
		}
		if candidate.Key == "urgent" {
			foundUrgent = true
		}
	}
	if foundA {
		t.Fatal("fact shown yesterday must be suppressed for 21 days")
	}
	if !foundUrgent {
		t.Fatal("urgent candidate must bypass anti-repeat")
	}
	first := Rank(candidates, nil, nil, "company-1", today)
	second := Rank(candidates, nil, nil, "company-1", today)
	if len(first) != len(second) {
		t.Fatal("ranking is not deterministic")
	}
	for index := range first {
		if first[index].Key != second[index].Key {
			t.Fatal("ranking order changed between identical runs")
		}
	}
}

func TestGeneratorIsIdempotentPerCompanyDayAndUsesTemplateByDefault(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-idempotent", nil)
	pausedRecurring(t, app, company)
	service := newService(app, AIConfig{})
	now := time.Date(2026, 5, 20, 18, 0, 0, 0, time.UTC)

	first, err := service.Generate(context.Background(), company, now)
	if err != nil || first == nil {
		t.Fatalf("first generate: %v %v", first, err)
	}
	if first.GetString("type") != "recurring-template-paused" || first.GetString("source") != "template" {
		t.Fatalf("insight = %s/%s", first.GetString("type"), first.GetString("source"))
	}
	second, err := service.Generate(context.Background(), company, now.Add(time.Hour))
	if err != nil || second == nil || second.Id != first.Id {
		t.Fatalf("second generate = %v %v, want same record %s", second, err, first.Id)
	}
	var count int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM daily_insights WHERE company = {:company}").
		Bind(map[string]any{"company": company.Id}).Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("daily_insights rows = %d, want 1", count)
	}
}

func TestGeneratorUsesCompanyCalendarDay(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-timezone", nil)
	company.Set("timezone", "America/Los_Angeles")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	pausedRecurring(t, app, company)
	service := newService(app, AIConfig{})
	// 2026-05-20 02:00 UTC is still May 19 in Los Angeles.
	insight, err := service.Generate(context.Background(), company, time.Date(2026, 5, 20, 2, 0, 0, 0, time.UTC))
	if err != nil || insight == nil {
		t.Fatal(err)
	}
	if got := insight.GetString("insight_date"); got != "2026-05-19" {
		t.Fatalf("insight_date = %q, want company-local 2026-05-19", got)
	}
}

func TestGeneratorSkipsEmptyBooks(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-empty", nil)
	service := newService(app, AIConfig{})
	insight, err := service.Generate(context.Background(), company, time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if insight != nil {
		t.Fatalf("empty books produced %s", insight.GetString("headline"))
	}
}

func TestAINarrationIsDoublyOptInAndGroundsAmounts(t *testing.T) {
	candidate := Candidate{
		Key: "cash-trend-30d", Category: CategoryFact, Score: 50,
		Facts:    map[string]any{"current_cents": 4_820_000, "current_display": "$48,200", "pct_change": 12},
		Headline: "Cash is up 12% over the last 30 days", Body: "Your bank balances total $48,200.",
	}
	narrationContext := Context{Today: "2026-06-10", Company: map[string]any{"home_currency": "USD"}}

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "_cents") || strings.Contains(string(body), "4820000") {
			t.Errorf("raw cents crossed the wire: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"tool_use","name":"provide_daily_insight","input":{"chosen_key":"cash-trend-30d","headline":"Your cash climbed 12% this month","body":"Bank balances now sit at $48,200 — nice tailwind."}}]}`))
	}))
	defer server.Close()

	narrator := ClaudeNarrator{Config: AIConfig{
		Enabled: true, APIKey: "test-key", BaseURL: server.URL, Model: "claude-test",
		Timeout: 2 * time.Second, Client: server.Client(),
	}, Fallback: TemplateNarrator{}}
	narrated := narrator.Narrate(context.Background(), []Candidate{candidate}, narrationContext)
	if narrated.Source != "ai" || narrated.Headline != "Your cash climbed 12% this month" {
		t.Fatalf("narrated = %+v", narrated)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want 1", requests.Load())
	}

	// Invented money falls back to the template.
	invented := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"tool_use","name":"provide_daily_insight","input":{"chosen_key":"cash-trend-30d","headline":"You are rich","body":"Balances are $999,999."}}]}`))
	}))
	defer invented.Close()
	fallback := ClaudeNarrator{Config: AIConfig{APIKey: "k", BaseURL: invented.URL, Model: "m", Timeout: time.Second, Client: invented.Client()}, Fallback: TemplateNarrator{}}
	if got := fallback.Narrate(context.Background(), []Candidate{candidate}, narrationContext); got.Source != "template" {
		t.Fatalf("invented amount was accepted: %+v", got)
	}
}

func TestNarrationIsOffWhenOperatorGateIsClosed(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-ai-gate", map[string]any{"insights": map[string]any{"ai_narration": true}})
	pausedRecurring(t, app, company)

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"content":[]}`))
	}))
	defer server.Close()

	// Company opted in, but the operator switch/key is absent.
	service := newService(app, AIConfig{Enabled: false, BaseURL: server.URL, Client: server.Client(), Timeout: time.Second})
	insight, err := service.Generate(context.Background(), company, time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC))
	if err != nil || insight == nil {
		t.Fatal(err)
	}
	if insight.GetString("source") != "template" {
		t.Fatalf("source = %q, want template", insight.GetString("source"))
	}
	if requests.Load() != 0 {
		t.Fatal("AI endpoint was called while the operator gate was closed")
	}

	// Operator enabled+keyed, company not opted in.
	other := testCompany(t, app, "insight-ai-company-off", nil)
	pausedRecurring(t, app, other)
	enabled := newService(app, AIConfig{
		Enabled: true, APIKey: "k", BaseURL: server.URL, Model: "m",
		Timeout: time.Second, Client: server.Client(),
	})
	insight, err = enabled.Generate(context.Background(), other, time.Date(2026, 5, 21, 12, 0, 0, 0, time.UTC))
	if err != nil || insight == nil {
		t.Fatal(err)
	}
	if insight.GetString("source") != "template" {
		t.Fatalf("source = %q, want template", insight.GetString("source"))
	}
	if requests.Load() != 0 {
		t.Fatal("AI endpoint was called while the company switch was closed")
	}
}

func TestAICompanyOptInCallsTheConfiguredEndpoint(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-ai-on", map[string]any{"insights": map[string]any{"ai_narration": true}})
	pausedRecurring(t, app, company)

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"content":[{"type":"tool_use","name":"provide_daily_insight","input":{"chosen_key":"recurring-template-paused","headline":"One recurring template is paused","body":"Something stopped it from generating on schedule."}}]}`))
	}))
	defer server.Close()
	service := newService(app, AIConfig{
		Enabled: true, APIKey: "k", BaseURL: server.URL, Model: "m",
		Timeout: time.Second, Client: server.Client(),
	})
	insight, err := service.Generate(context.Background(), company, time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC))
	if err != nil || insight == nil {
		t.Fatal(err)
	}
	if insight.GetString("source") != "ai" || requests.Load() != 1 {
		t.Fatalf("source = %q requests = %d", insight.GetString("source"), requests.Load())
	}
}

func TestHistoryAndProjectionExposeCategoryAndCTA(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-history", nil)
	pausedRecurring(t, app, company)
	service := newService(app, AIConfig{})
	if _, err := service.Generate(context.Background(), company, time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	insights, total, err := service.History(company, 1, 30)
	if err != nil || total != 1 || len(insights) != 1 {
		t.Fatalf("history = %d/%d, %v", len(insights), total, err)
	}
	if insights[0].Category != string(CategoryHygiene) || insights[0].CTA == nil {
		encoded, _ := json.Marshal(insights[0])
		t.Fatalf("projection = %s", encoded)
	}
}

func TestGenerateCommandSyncAndQueuedAreIdempotent(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "insight-command", nil)
	pausedRecurring(t, app, company)
	command := &cobra.Command{}
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&bytes.Buffer{})
	if err := runGenerateCommand(command, app, []string{"insight-command"}, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "insight-command — A recurring template is paused (template).") {
		t.Fatalf("sync output = %q", output.String())
	}
	output.Reset()
	if err := runGenerateCommand(command, app, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := runGenerateCommand(command, app, nil, false); err != nil {
		t.Fatal(err)
	}
	var jobsCount int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_jobs WHERE kind = {:kind}").
		Bind(map[string]any{"kind": companyKind}).Row(&jobsCount); err != nil {
		t.Fatal(err)
	}
	if jobsCount != 1 {
		t.Fatalf("queued intents = %d, want one deduped intent", jobsCount)
	}
	if !strings.Contains(output.String(), "insight-command — queued.") {
		t.Fatalf("queue output = %q", output.String())
	}
}

func TestInsightScheduleCatchUpEnqueuesOneWindow(t *testing.T) {
	app := testApp(t)
	testCompany(t, app, "insight-schedule-one", nil)
	testCompany(t, app, "insight-schedule-two", nil)
	at := time.Date(2026, 5, 20, 5, 30, 0, 0, time.UTC)
	schedule := jobs.Schedule{Kind: generateKind, Hour: 5}
	if err := schedule.EnqueueDue(app, at); err != nil {
		t.Fatal(err)
	}
	if err := schedule.EnqueueDue(app, at.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_jobs WHERE kind = {:kind}").
		Bind(map[string]any{"kind": generateKind}).Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("schedule intents = %d, want 1", count)
	}
}
