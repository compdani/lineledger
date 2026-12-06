package ops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func caddyfilePath(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "deploy", "pocketbase", "Caddyfile")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("locate example Caddyfile: %v", err)
	}
	return path
}

func TestCaddyfileExampleOperatorBoundary(t *testing.T) {
	raw, err := os.ReadFile(caddyfilePath(t))
	if err != nil {
		t.Fatalf("read example Caddyfile: %v", err)
	}
	content := string(raw)

	required := []string{
		"admin off",
		"strict_sni_host on",
		"{$LINELEDGER_PUBLIC_HOST:ledger.example.com}",
		"path /_ /_/*",
		"/api/collections/_superusers",
		"not remote_ip",
		"header_up X-Forwarded-For {remote_host}",
		"request>headers>Authorization delete",
		"request>headers>Cookie delete",
		"request>headers>Referer delete",
		"request>uri query",
		"replace token REDACTED",
		"replace otpId REDACTED",
		"replace mfaId REDACTED",
		"Content-Security-Policy",
		"Strict-Transport-Security",
		"X-Content-Type-Options",
		"-Access-Control-Allow-Origin",
		"{$LINELEDGER_UPSTREAM:127.0.0.1:8090}",
	}
	for _, want := range required {
		if !strings.Contains(content, want) {
			t.Fatalf("example Caddyfile is missing %q", want)
		}
	}

	forbidden := []string{
		"tls internal",
		"on_demand",
		"header_up X-Forwarded-For {http.request.header.X-Forwarded-For}",
	}
	for _, unwanted := range forbidden {
		if strings.Contains(content, unwanted) {
			t.Fatalf("example Caddyfile contains unsafe directive %q", unwanted)
		}
	}
}

func TestCaddyfileExampleValidates(t *testing.T) {
	caddy, err := exec.LookPath("caddy")
	if err != nil {
		t.Skip("caddy binary is not installed")
	}

	config, err := filepath.Abs(caddyfilePath(t))
	if err != nil {
		t.Fatalf("resolve Caddyfile: %v", err)
	}
	logFile := filepath.Join(t.TempDir(), "lineledger-access.log")

	command := exec.Command(caddy, "adapt", "--config", config, "--adapter", "caddyfile", "--validate")
	command.Env = append(os.Environ(), "LINELEDGER_CADDY_LOG="+logFile)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("caddy validation failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), `"strict_sni_host":true`) {
		t.Fatalf("adapted config is missing strict SNI host handling: %s", output)
	}
	if !strings.Contains(string(output), `"handler":"reverse_proxy"`) {
		t.Fatalf("adapted config is missing a reverse proxy: %s", output)
	}
	if !strings.Contains(string(output), `"set":{"X-Forwarded-For"`) {
		t.Fatalf("adapted config must overwrite X-Forwarded-For, not append to it: %s", output)
	}
}
