package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLivenessHandlerReportsOKWithoutDependencies(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, LivenessPath, nil)

	NewLivenessHandler("test-version").ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" {
		t.Fatalf("status field = %q, want ok", body.Status)
	}
	if body.Version != "test-version" {
		t.Fatalf("version = %q, want test-version", body.Version)
	}
	if len(body.Checks) != 0 {
		t.Fatalf("liveness checks = %+v, want none", body.Checks)
	}
}

func TestReadinessHandlerFailsClosedWithoutChecks(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, ReadinessPath, nil)

	NewReadinessHandler("test-version").ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "not_ready" {
		t.Fatalf("status field = %q, want not_ready", body.Status)
	}
}

func TestReadinessHandlerIsReadyWhenAllChecksPass(t *testing.T) {
	calls := 0
	handler := NewReadinessHandler("test-version",
		Check{Name: "database", Run: func(context.Context) error {
			calls++
			return nil
		}},
		Check{Name: "schema", Run: func(context.Context) error {
			calls++
			return nil
		}},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, ReadinessPath, nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if calls != 2 {
		t.Fatalf("check calls = %d, want 2", calls)
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ready" {
		t.Fatalf("status field = %q, want ready", body.Status)
	}
	if len(body.Checks) != 2 {
		t.Fatalf("checks = %+v, want 2", body.Checks)
	}
	for _, check := range body.Checks {
		if check.Status != "ok" {
			t.Fatalf("check %q status = %q, want ok", check.Name, check.Status)
		}
	}
}

func TestReadinessHandlerFailsAndHidesCheckErrors(t *testing.T) {
	handler := NewReadinessHandler("test-version",
		Check{Name: "database", Run: func(context.Context) error { return nil }},
		Check{Name: "schema", Run: func(context.Context) error {
			return errors.New("secret database path /private/pb_data/data.db")
		}},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, ReadinessPath, nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret database path") {
		t.Fatalf("readiness response leaked check error: %s", rec.Body.String())
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "not_ready" {
		t.Fatalf("status field = %q, want not_ready", body.Status)
	}
	if len(body.Checks) != 2 {
		t.Fatalf("checks = %+v, want 2", body.Checks)
	}
	if body.Checks[0].Status != "ok" || body.Checks[1].Status != "failed" {
		t.Fatalf("check statuses = %+v, want [ok failed]", body.Checks)
	}
}

func TestReadinessHandlerTreatsIncompleteChecksAsFailed(t *testing.T) {
	handler := NewReadinessHandler("test-version",
		Check{Name: ""},
		Check{Name: "schema"},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, ReadinessPath, nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	for _, check := range body.Checks {
		if check.Status != "failed" {
			t.Fatalf("check %+v status = %q, want failed", check, check.Status)
		}
	}
}

func TestReadinessHandlerRejectsSuccessAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handler := NewReadinessHandler("test-version", Check{
		Name: "database", Run: func(context.Context) error {
			cancel()
			return nil
		},
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, ReadinessPath, nil)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
}

func TestHealthHandlersHandleHEADWithoutBody(t *testing.T) {
	for name, handler := range map[string]http.Handler{
		"liveness":  NewLivenessHandler("test-version"),
		"readiness": NewReadinessHandler("test-version", Check{Name: "database", Run: func(context.Context) error { return nil }}),
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodHead, "/", nil)

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("HEAD body = %q, want empty", rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}
		})
	}
}

func TestHealthHandlersRejectOtherMethods(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, LivenessPath, nil)

	NewLivenessHandler("test-version").ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
}
