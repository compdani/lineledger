package maintenance

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
)

func TestFXHealthRateLimitMatchesLaravelThrottle(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service.RegisterRoutes(router)
	handler, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 60; index++ {
		request := httptest.NewRequest(http.MethodGet, "/health/fx", nil)
		request.RemoteAddr = "203.0.113.10:4321"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d was throttled before the 60th", index+1)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/health/fx", nil)
	request.RemoteAddr = "203.0.113.10:4321"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("61st request status = %d, want 429", response.Code)
	}
	if response.Header().Get("Retry-After") == "" {
		t.Fatal("throttled response omitted Retry-After")
	}
	// Another client is unaffected.
	other := httptest.NewRequest(http.MethodGet, "/health/fx", nil)
	other.RemoteAddr = "203.0.113.11:4321"
	otherResponse := httptest.NewRecorder()
	handler.ServeHTTP(otherResponse, other)
	if otherResponse.Code == http.StatusTooManyRequests {
		t.Fatal("rate limit leaked across client IPs")
	}
}
