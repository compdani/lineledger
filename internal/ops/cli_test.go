package ops

import (
	"bytes"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase"
)

func TestRegisterOperatorCLI(t *testing.T) {
	pb := pocketbase.NewWithConfig(pocketbase.Config{
		DefaultDataDir: t.TempDir(),
	})

	RegisterOperatorCLI(pb)
	RegisterOperatorCLI(pb) // idempotent: no duplicate "ops" command.

	var opsCommands int
	for _, command := range pb.RootCmd.Commands() {
		if command.Name() == "ops" {
			opsCommands++
		}
	}
	if opsCommands != 1 {
		t.Fatalf("ops command count = %d, want 1", opsCommands)
	}

	command, _, err := pb.RootCmd.Find([]string{"ops", "bootstrap"})
	if err != nil {
		t.Fatalf("find ops bootstrap: %v", err)
	}
	if command == nil || command.Name() != "bootstrap" {
		t.Fatalf("ops bootstrap command not registered: %#v", command)
	}

	for _, forbidden := range []string{"smtp-password", "smtp-password-value", "password", "smtp-username"} {
		if command.Flags().Lookup(forbidden) != nil {
			t.Fatalf("credential flag --%s must not exist", forbidden)
		}
	}
	for _, required := range []string{"app-url", "smtp-host", "superuser-ips", "superuser-mfa", "dry-run"} {
		if command.Flags().Lookup(required) == nil {
			t.Fatalf("missing operator flag --%s", required)
		}
	}
}

func TestBootstrapCommandDryRun(t *testing.T) {
	app := newTestApp(t)
	lookup := lookupFrom(map[string]string{EnvEnvironment: "local"})

	command := newBootstrapCommand(app, lookup)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs([]string{"--dry-run", "--app-url=http://127.0.0.1:8099"})

	originalURL := app.Settings().Meta.AppURL
	if err := command.Execute(); err != nil {
		t.Fatalf("execute bootstrap dry run: %v\n%s", err, output.String())
	}
	if !strings.Contains(output.String(), "dry run") {
		t.Fatalf("dry-run output is not explicit: %s", output.String())
	}
	if !strings.Contains(output.String(), "http://127.0.0.1:8099") {
		t.Fatalf("dry-run output missing canonical URL: %s", output.String())
	}
	if app.Settings().Meta.AppURL != originalURL {
		t.Fatal("dry run wrote native settings")
	}
}

func TestBootstrapCommandRejectsWholeInternetAllowlist(t *testing.T) {
	app := newTestApp(t)
	lookup := lookupFrom(map[string]string{EnvEnvironment: "local"})

	command := newBootstrapCommand(app, lookup)
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--superuser-ips=0.0.0.0/0"})

	if err := command.Execute(); err == nil {
		t.Fatal("expected a whole-internet allowlist to be rejected")
	}
}
