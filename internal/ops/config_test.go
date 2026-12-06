package ops

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func writeSecret(t *testing.T, contents string, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "smtp-password")
	if err := os.WriteFile(path, []byte(contents), perm); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("chmod secret: %v", err)
	}
	return path
}

func productionEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		EnvEnvironment:      "production",
		EnvPublicURL:        "https://ledger.example.com",
		EnvSenderAddress:    "no-reply@ledger.example.com",
		EnvSMTPHost:         "smtp.example.com",
		EnvSMTPPort:         "587",
		EnvSMTPUsername:     "mailer",
		EnvSMTPPasswordFile: writeSecret(t, "smtp-secret\n", 0o400),
		EnvSuperuserIPs:     "203.0.113.10, 2001:db8::/32",
		EnvSuperuserMFA:     "enabled",
	}
}

func TestDefaultConfigIsNoMailLocalAndValid(t *testing.T) {
	cfg := DefaultConfig()

	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config must validate: %v", err)
	}
	if cfg.Environment != EnvironmentLocal {
		t.Fatalf("environment = %q, want local", cfg.Environment)
	}
	if cfg.SMTP.Enabled {
		t.Fatal("default SMTP must stay disabled")
	}
	if cfg.SuperuserMFAEnabled() {
		t.Fatal("default local superuser MFA must stay off")
	}
	if got, want := cfg.Superuser.IPs, []string{"127.0.0.1/32", "::1/128"}; !equalStrings(got, want) {
		t.Fatalf("default superuser IPs = %v, want %v", got, want)
	}
	if cfg.PublicURL != "http://127.0.0.1:8090" {
		t.Fatalf("default public URL = %q", cfg.PublicURL)
	}
}

func TestLoadProductionConfigWithOptionalSuperuserIPs(t *testing.T) {
	env := productionEnv(t)
	delete(env, EnvSuperuserIPs)
	cfg, err := LoadConfigFromEnv(lookupFrom(env))
	if err != nil || cfg.Superuser.IPs != nil {
		t.Fatalf("omitted allowlist: IPs = %#v, error = %v", cfg.Superuser.IPs, err)
	}
	env[EnvSuperuserIPs] = ""
	cfg, err = LoadConfigFromEnv(lookupFrom(env))
	if err != nil || cfg.Superuser.IPs == nil || len(cfg.Superuser.IPs) != 0 {
		t.Fatalf("empty allowlist: IPs = %#v, error = %v", cfg.Superuser.IPs, err)
	}
}

func TestLoadProductionConfigFromEnv(t *testing.T) {
	env := productionEnv(t)
	cfg, err := LoadConfigFromEnv(lookupFrom(env))
	if err != nil {
		t.Fatalf("load production config: %v", err)
	}

	if cfg.Environment != EnvironmentProduction {
		t.Fatalf("environment = %q", cfg.Environment)
	}
	if !cfg.SMTP.Enabled || cfg.SMTP.Host != "smtp.example.com" || cfg.SMTP.Port != 587 {
		t.Fatalf("unexpected SMTP config: %+v", cfg.SMTP)
	}
	if !cfg.SMTP.Password.IsSet() {
		t.Fatal("expected SMTP password to be loaded from the secret file")
	}
	if !cfg.SuperuserMFAEnabled() {
		t.Fatal("production config must enable superuser MFA")
	}
	if got, want := cfg.Superuser.IPs, []string{"203.0.113.10/32", "2001:db8::/32"}; !equalStrings(got, want) {
		t.Fatalf("superuser IPs = %v, want %v", got, want)
	}

	// The credential must not leak through formatting or JSON.
	dump := fmt.Sprintf("%v|%+v|%#v|%s", cfg, cfg, cfg, cfg.SMTP.Password)
	if strings.Contains(dump, "smtp-secret") {
		t.Fatalf("credential leaked through formatting: %s", dump)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if strings.Contains(string(raw), "smtp-secret") {
		t.Fatalf("credential leaked through JSON: %s", raw)
	}
	if !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("expected redacted marker in JSON: %s", raw)
	}
}

func TestLoadProductionConfigFailClosed(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, env map[string]string)
	}{
		{
			name: "missing public URL",
			mutate: func(_ *testing.T, env map[string]string) {
				delete(env, EnvPublicURL)
			},
		},
		{
			name: "http public URL",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvPublicURL] = "http://ledger.example.com"
			},
		},
		{
			name: "public URL with path",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvPublicURL] = "https://ledger.example.com/app"
			},
		},
		{
			name: "loopback public URL",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvPublicURL] = "https://127.0.0.1"
			},
		},
		{
			name: "missing sender address",
			mutate: func(_ *testing.T, env map[string]string) {
				delete(env, EnvSenderAddress)
			},
		},
		{
			name: "display-name sender address",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSenderAddress] = "LineLedger <no-reply@ledger.example.com>"
			},
		},
		{
			name: "missing SMTP host",
			mutate: func(_ *testing.T, env map[string]string) {
				delete(env, EnvSMTPHost)
			},
		},
		{
			name: "username without password",
			mutate: func(_ *testing.T, env map[string]string) {
				delete(env, EnvSMTPPasswordFile)
			},
		},
		{
			name: "allow entire IPv4 space",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSuperuserIPs] = "0.0.0.0/0"
			},
		},
		{
			name: "allow entire IPv6 space",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSuperuserIPs] = "::/0"
			},
		},
		{
			name: "superuser MFA disabled",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSuperuserMFA] = "disabled"
			},
		},
		{
			name: "invalid auth method",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSMTPAuthMethod] = "CRAM-MD5"
			},
		},
		{
			name: "invalid port",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvSMTPPort] = "70000"
			},
		},
		{
			name: "invalid log retention",
			mutate: func(_ *testing.T, env map[string]string) {
				env[EnvRequestLogMaxDays] = "-1"
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := productionEnv(t)
			test.mutate(t, env)
			if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
}

func TestLoadConfigRejectsInvalidEnvironmentValues(t *testing.T) {
	tests := []struct {
		name string
		key  string
		val  string
	}{
		{name: "environment", key: EnvEnvironment, val: "staging"},
		{name: "SMTP enabled", key: EnvSMTPEnabled, val: "sometimes"},
		{name: "SMTP TLS", key: EnvSMTPTLS, val: "sometimes"},
		{name: "MFA policy", key: EnvSuperuserMFA, val: "sometimes"},
		{name: "malformed allowlist", key: EnvSuperuserIPs, val: "203.0.113.10,,198.51.100.0/24"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := map[string]string{test.key: test.val}
			if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
				t.Fatalf("expected %s=%q to be rejected", test.key, test.val)
			}
		})
	}
}

func TestLoadLocalConfigInfersSMTPFromHost(t *testing.T) {
	env := map[string]string{
		EnvEnvironment:  "local",
		EnvSMTPHost:     "smtp.localhost",
		EnvSMTPUsername: "developer",
	}
	if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
		t.Fatal("expected a missing SMTP password error")
	}

	env[EnvSMTPPassword] = "local-secret"
	cfg, err := LoadConfigFromEnv(lookupFrom(env))
	if err != nil {
		t.Fatalf("load local SMTP config: %v", err)
	}
	if !cfg.SMTP.Enabled {
		t.Fatal("setting a host must infer SMTP enabled")
	}
	if cfg.SuperuserMFAEnabled() {
		t.Fatal("local auto MFA must stay off")
	}
}

func TestSMTPSecretFileRules(t *testing.T) {
	t.Run("group writable rejected", func(t *testing.T) {
		env := productionEnv(t)
		env[EnvSMTPPasswordFile] = writeSecret(t, "secret", 0o620)
		if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
			t.Fatal("expected group-writable secret file to be rejected")
		}
	})

	t.Run("read-only 0444 accepted", func(t *testing.T) {
		env := productionEnv(t)
		env[EnvSMTPPasswordFile] = writeSecret(t, "secret", 0o444)
		cfg, err := LoadConfigFromEnv(lookupFrom(env))
		if err != nil {
			t.Fatalf("0444 secret file must be accepted: %v", err)
		}
		if !cfg.SMTP.Password.IsSet() {
			t.Fatal("expected the 0444 secret to load")
		}
	})

	t.Run("both secret sources rejected", func(t *testing.T) {
		env := productionEnv(t)
		env[EnvSMTPPassword] = "second-secret"
		if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
			t.Fatal("expected mutually exclusive secret sources to be rejected")
		}
	})

	t.Run("control characters rejected", func(t *testing.T) {
		env := productionEnv(t)
		env[EnvSMTPPassword] = "secret\ninjection"
		delete(env, EnvSMTPPasswordFile)
		if _, err := LoadConfigFromEnv(lookupFrom(env)); err == nil {
			t.Fatal("expected control characters in a credential to be rejected")
		}
	})
}

func TestSuperuserIPNormalization(t *testing.T) {
	got, err := normalizeSuperuserIPs([]string{"192.0.2.10", "192.0.2.10/32", "2001:db8::/48", "::ffff:198.51.100.5"})
	if err != nil {
		t.Fatalf("normalize IPs: %v", err)
	}
	want := []string{"192.0.2.10/32", "2001:db8::/48", "198.51.100.5/32"}
	if !equalStrings(got, want) {
		t.Fatalf("normalized IPs = %v, want %v", got, want)
	}

	for _, invalid := range []string{"", "not-an-ip", "2001:db8::%eth0", "::ffff:192.0.2.0/80"} {
		if _, err := normalizeSuperuserIPs([]string{invalid}); err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
}

func TestPublicOriginNormalization(t *testing.T) {
	tests := []struct {
		raw  string
		env  Environment
		want string
		ok   bool
	}{
		{raw: "https://Ledger.Example.com/", env: EnvironmentProduction, want: "https://ledger.example.com", ok: true},
		{raw: "https://ledger.example.com:443", env: EnvironmentProduction, want: "https://ledger.example.com", ok: true},
		{raw: "http://127.0.0.1:8090", env: EnvironmentLocal, want: "http://127.0.0.1:8090", ok: true},
		{raw: "http://localhost:8090/", env: EnvironmentLocal, want: "http://localhost:8090", ok: true},
		{raw: "https://user:pass@ledger.example.com", env: EnvironmentProduction, ok: false},
		{raw: "https://ledger.example.com?token=1", env: EnvironmentProduction, ok: false},
		{raw: "https://ledger.example.com#fragment", env: EnvironmentProduction, ok: false},
		{raw: "ftp://ledger.example.com", env: EnvironmentLocal, ok: false},
		{raw: "https://[::1]", env: EnvironmentProduction, ok: false},
	}

	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			got, err := normalizeOrigin(test.raw, test.env)
			if test.ok {
				if err != nil {
					t.Fatalf("normalize origin: %v", err)
				}
				if got != test.want {
					t.Fatalf("origin = %q, want %q", got, test.want)
				}
			} else if err == nil {
				t.Fatalf("expected %q to be rejected", test.raw)
			}
		})
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
