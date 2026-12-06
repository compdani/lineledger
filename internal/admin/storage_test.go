package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestAnonymousStorageProbeDetectsPublicObjects(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		fail bool
	}{
		{"private", http.StatusForbidden, false},
		{"public", http.StatusOK, true},
		{"redirect", http.StatusTemporaryRedirect, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/files/.lineledger-storage-check/example.txt" ||
					r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Errorf("expected an unsigned object GET, got %s %s", r.Method, r.URL.RequestURI())
				}
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(tc.code)
			}))
			defer server.Close()

			config := core.S3Config{Endpoint: server.URL, Bucket: "files", ForcePathStyle: true}
			err := probeAnonymousStorageRead(config, ".lineledger-storage-check/example.txt")
			if (err != nil) != tc.fail {
				t.Errorf("status %d produced %v, want failure %t", tc.code, err, tc.fail)
			}
		})
	}
}
