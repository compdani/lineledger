package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/insights"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestInsightHistoryAndDashboardPreferenceOverHTTP(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	policy.Register(app)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INSIGHTS_AI_ENABLED", "true")
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	service := insights.New(app)
	insights.RegisterRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Insight HTTP Co", "slug": "insight-http", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Insight Co", "slug": "other-insight", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	owner := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Insight Owner", "email": "insight-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	outsider := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Insight Outsider", "email": "insight-outsider@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Insight Member", "email": "insight-member@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": other.Id, "user": outsider.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": member.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionReports)}, "active": true,
	})
	for _, user := range []*core.Record{owner, outsider, member} {
		for _, doc := range policy.Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version,
				"accepted_at": time.Now().UTC(),
			})
		}
	}
	recurring, err := app.FindCollectionByNameOrId("recurring_documents")
	if err != nil {
		t.Fatal(err)
	}
	row := core.NewRecord(recurring)
	row.Load(map[string]any{
		"company": company.Id, "name": "Paused subscription", "document_kind": "invoice",
		"automation_mode": "draft", "frequency": "monthly", "day_anchor": "day_of_month",
		"day_of_month": 1, "start_date": "2026-01-01", "next_run_date": "2026-02-01",
		"end_type": "never", "is_active": false, "paused_reason": "Internal memo must not leak",
		"template": map[string]any{"contact_id": 1, "lines": []any{}},
	})
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Generate(t.Context(), company, time.Now()); err != nil {
		t.Fatal(err)
	}
	token, err := owner.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	outsiderToken, err := outsider.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := member.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res
	}
	base := web.APIPrefix + "/companies/insight-http/insights"

	if res := do(http.MethodGet, base, "", ""); res.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401; body=%s", res.Code, res.Body)
	}
	if res := do(http.MethodGet, base, "", outsiderToken); res.Code != http.StatusNotFound {
		t.Fatalf("foreign member status = %d, want 404; body=%s", res.Code, res.Body)
	}
	res := do(http.MethodGet, base, "", token)
	if res.Code != http.StatusOK {
		t.Fatalf("history status = %d; body=%s", res.Code, res.Body)
	}
	body := res.Body.String()
	if strings.Contains(body, "Internal memo must not leak") || strings.Contains(body, "paused_reason") {
		t.Fatalf("insight response leaked a private schedule field: %s", body)
	}
	var history struct {
		Insights []struct {
			Type     string         `json:"type"`
			Category string         `json:"category"`
			CTA      map[string]any `json:"cta"`
		} `json:"insights"`
		Total                int  `json:"total"`
		ShowOnDashboard      bool `json:"show_on_dashboard"`
		AINarration          bool `json:"ai_narration"`
		AINarrationAvailable bool `json:"ai_narration_available"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if history.Total != 1 || len(history.Insights) != 1 || history.Insights[0].Category != "hygiene" || history.Insights[0].CTA == nil {
		t.Fatalf("history = %+v", history)
	}
	if !history.ShowOnDashboard {
		t.Fatal("default preference must be on")
	}
	if !history.AINarrationAvailable {
		t.Fatal("AI narration should be available when the operator enabled and keyed it")
	}

	if res := do(http.MethodPut, base+"/preference", `{"show_on_dashboard":false}`, token); res.Code != http.StatusOK {
		t.Fatalf("preference status = %d; body=%s", res.Code, res.Body)
	}
	res = do(http.MethodGet, base, "", token)
	if err := json.Unmarshal(res.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if history.ShowOnDashboard {
		t.Fatal("preference did not persist")
	}
	if res := do(http.MethodPut, base+"/preference", `{"show_on_dashboard":false,"extra":1}`, token); res.Code != http.StatusBadRequest {
		t.Fatalf("unknown preference field status = %d, want 400", res.Code)
	}

	if res := do(http.MethodPut, base+"/ai-narration", `{"ai_narration":true}`, memberToken); res.Code != http.StatusForbidden {
		t.Fatalf("non-owner AI switch status = %d, want 403; body=%s", res.Code, res.Body)
	}
	if res := do(http.MethodPut, base+"/ai-narration", `{"ai_narration":true}`, token); res.Code != http.StatusOK {
		t.Fatalf("owner AI switch status = %d; body=%s", res.Code, res.Body)
	}
	res = do(http.MethodGet, base, "", token)
	if err := json.Unmarshal(res.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if !history.AINarration {
		t.Fatal("AI narration preference did not persist")
	}
	if res := do(http.MethodPut, base+"/ai-narration", `{"ai_narration":true,"extra":1}`, token); res.Code != http.StatusBadRequest {
		t.Fatalf("unknown AI switch field status = %d, want 400", res.Code)
	}

	today := do(http.MethodGet, base+"/today", "", token)
	if today.Code != http.StatusOK || !strings.Contains(today.Body.String(), `"enabled":false`) {
		t.Fatalf("today while hidden = %d %s", today.Code, today.Body)
	}
	if res := do(http.MethodPut, base+"/preference", `{"show_on_dashboard":true}`, token); res.Code != http.StatusOK {
		t.Fatalf("re-enable preference status = %d", res.Code)
	}
	today = do(http.MethodGet, base+"/today", "", token)
	if today.Code != http.StatusOK || !strings.Contains(today.Body.String(), `"type":"recurring-template-paused"`) {
		t.Fatalf("today status = %d body=%s", today.Code, today.Body)
	}
	// The preference is per user: the owner turning the card off must not hide
	// it from another member.
	if res := do(http.MethodPut, base+"/preference", `{"show_on_dashboard":false}`, token); res.Code != http.StatusOK {
		t.Fatalf("owner preference off status = %d", res.Code)
	}
	if res := do(http.MethodGet, base+"/today", "", memberToken); res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), `"enabled":true`) {
		t.Fatalf("member card after owner opt-out = %d %s", res.Code, res.Body)
	}

	// The card accepts yesterday's insight during the gap between the local
	// morning and the 05:00 job: only a row older than yesterday hides it.
	stored, err := app.FindFirstRecordByFilter("daily_insights", "company = {:company}", map[string]any{"company": company.Id})
	if err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	stored.Set("insight_date", yesterday)
	if err := app.Save(stored); err != nil {
		t.Fatal(err)
	}
	if res := do(http.MethodPut, base+"/preference", `{"show_on_dashboard":true}`, token); res.Code != http.StatusOK {
		t.Fatalf("owner preference on status = %d", res.Code)
	}
	today = do(http.MethodGet, base+"/today", "", token)
	if today.Code != http.StatusOK || !strings.Contains(today.Body.String(), `"type":"recurring-template-paused"`) ||
		!strings.Contains(today.Body.String(), `"date":"`+yesterday+`"`) {
		t.Fatalf("yesterday fallback = %d %s", today.Code, today.Body)
	}
	stored.Set("insight_date", time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly))
	if err := app.Save(stored); err != nil {
		t.Fatal(err)
	}
	today = do(http.MethodGet, base+"/today", "", token)
	if today.Code != http.StatusOK || !strings.Contains(today.Body.String(), `"insight":null`) {
		t.Fatalf("stale insight must hide the card = %d %s", today.Code, today.Body)
	}
}
