package web

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// readinessTimeout bounds a single readiness probe. Individual checks must
// honour the supplied context.
const readinessTimeout = 2 * time.Second

// Check is one fail-closed readiness dependency. A readiness endpoint is only
// ready when every check succeeds. An empty check list is intentionally not
// ready: the application must declare what "ready" means.
type Check struct {
	Name string
	Run  func(context.Context) error
}

type checkResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type healthResponse struct {
	Status  string        `json:"status"`
	Version string        `json:"version"`
	Checks  []checkResult `json:"checks,omitempty"`
}

type livenessHandler struct {
	version string
}

// NewLivenessHandler reports process liveness only. It must not touch the
// database, filesystem, mailer, or any other dependency.
func NewLivenessHandler(version string) http.Handler {
	return livenessHandler{version: version}
}

func (h livenessHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}

	writeJSON(w, r, http.StatusOK, healthResponse{
		Status:  "ok",
		Version: h.version,
	})
}

type readinessHandler struct {
	version string
	checks  []Check
}

// NewReadinessHandler reports application readiness. Readiness fails closed:
// no checks, a missing check implementation, a check error, or an expired
// probe deadline all produce 503. Check errors are not exposed in the response;
// the check name and failed state are.
func NewReadinessHandler(version string, checks ...Check) http.Handler {
	cloned := make([]Check, len(checks))
	copy(cloned, checks)

	return readinessHandler{
		version: version,
		checks:  cloned,
	}
}

func (h readinessHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
	defer cancel()

	results := make([]checkResult, 0, len(h.checks))
	ready := len(h.checks) > 0

	for _, check := range h.checks {
		status := "ok"

		switch {
		case check.Name == "" || check.Run == nil:
			status = "failed"
			ready = false
		case ctx.Err() != nil:
			// Do not start new work after the probe deadline.
			status = "failed"
			ready = false
		default:
			if err := check.Run(ctx); err != nil || ctx.Err() != nil {
				status = "failed"
				ready = false
			}
		}

		results = append(results, checkResult{
			Name:   check.Name,
			Status: status,
		})
	}

	status := http.StatusOK
	state := "ready"
	if !ready {
		status = http.StatusServiceUnavailable
		state = "not_ready"
	}

	writeJSON(w, r, status, healthResponse{
		Status:  state,
		Version: h.version,
		Checks:  results,
	})
}

func requireGetOrHead(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
		return false
	}
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "Internal server error.", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)

	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
