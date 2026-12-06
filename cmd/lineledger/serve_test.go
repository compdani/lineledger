package main

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/pbtest"
)

const runMainEnv = "LINELEDGER_TEST_RUN_MAIN"

// TestMain lets the test binary re-execute itself as the real program.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		os.Exit(0)
	}
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}

// Package tests mount a few route groups each, so a pattern that only conflicts
// with another group (the MCP routes against the SPA catch-all) panics in
// production and nowhere else. This starts the real program on an empty volume.
func TestServeStartsOnAFreshVolume(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	cmd := exec.Command(exe, "serve", "--dir", t.TempDir(), "--http", addr)
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = cmd.Process.Kill()
			<-done
		}
	}
	defer stop()

	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// A race-instrumented binary takes minutes to run every migration.
	deadline := time.Now().Add(8 * time.Minute)
	for {
		select {
		case err := <-done:
			stopped = true
			t.Fatalf("server exited before becoming ready: %v\n%s", err, output.String())
		default:
		}
		res, err := client.Get("http://" + addr + "/api/lineledger/health/live")
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("server was not ready in time\n%s", output.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, probe := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/lineledger/health/ready", http.StatusOK},
		{http.MethodGet, "/acme/dashboard", http.StatusOK},
		{http.MethodGet, "/verification", http.StatusOK},
		{http.MethodGet, "/verification/download/test-1", http.StatusNotFound},
		{http.MethodGet, "/up", http.StatusOK},
		{http.MethodGet, "/health/fx", http.StatusOK},
		{http.MethodGet, "/oauth/consent", http.StatusOK},
		{http.MethodGet, "/api/v1/invoices", http.StatusUnauthorized},
		// The default app URL is not this host, so MCP and OAuth refuse it.
		{http.MethodPost, "/mcp/business", http.StatusForbidden},
		{http.MethodGet, "/mcp/business/acme", http.StatusForbidden},
		{http.MethodGet, "/oauth/authorize", http.StatusForbidden},
	} {
		req, err := http.NewRequest(probe.method, "http://"+addr+probe.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != probe.want {
			t.Errorf("%s %s = %d, want %d", probe.method, probe.path, res.StatusCode, probe.want)
		}
		if probe.path == "/oauth/consent" && res.Header.Get("X-Frame-Options") == "" {
			t.Error("the consent page can be framed by another site")
		}
	}
}
