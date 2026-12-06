package ops

import (
	"testing"
)

func envMap(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func TestApplyEnvAtStartupWritesSMTPAndKeepsDashboardValues(t *testing.T) {
	app := newTestApp(t)
	settings := app.Settings()
	settings.Meta.AppName = "Saved In Dashboard"
	settings.Meta.AppURL = "http://127.0.0.1:8090"
	settings.Meta.SenderAddress = "books@example.test"
	if err := app.Save(settings); err != nil {
		t.Fatal(err)
	}

	report, applied, err := ApplyEnvAtStartup(app, envMap(map[string]string{
		EnvSMTPHost:     "smtp.example.test",
		EnvSMTPPort:     "2525",
		EnvSMTPUsername: "mailer",
		EnvSMTPPassword: "relay-secret",
	}))
	if err != nil || !applied {
		t.Fatalf("apply env at startup = %v, %v", applied, err)
	}
	got := app.Settings()
	if !got.SMTP.Enabled || got.SMTP.Host != "smtp.example.test" || got.SMTP.Port != 2525 ||
		got.SMTP.Username != "mailer" || got.SMTP.Password != "relay-secret" {
		t.Fatalf("SMTP from env was not saved: %+v", got.SMTP)
	}
	if got.Meta.AppName != "Saved In Dashboard" || got.Meta.SenderAddress != "books@example.test" {
		t.Fatalf("env apply replaced values it does not control: %+v", got.Meta)
	}
	if !report.SMTPEnabled || !report.SMTPAuth {
		t.Fatalf("report = %+v", report)
	}
}

func TestApplyEnvAtStartupDoesNothingWithoutVariables(t *testing.T) {
	app := newTestApp(t)
	before := app.Settings().Meta.AppName
	if _, applied, err := ApplyEnvAtStartup(app, envMap(nil)); err != nil || applied {
		t.Fatalf("apply with no variables = %v, %v", applied, err)
	}
	if app.Settings().Meta.AppName != before {
		t.Fatal("settings changed with no variables set")
	}
}

func TestOverlayEnvLocksOnlyPresentVariables(t *testing.T) {
	base := DefaultConfig()
	base.SMTP.Password = NewSecret("saved")
	cfg, locked, err := OverlayEnv(base, envMap(map[string]string{EnvSMTPHost: "smtp.example.test"}))
	if err != nil {
		t.Fatal(err)
	}
	if locked[FieldSMTPHost] != EnvSMTPHost || locked[FieldSMTPEnabled] != EnvSMTPHost || len(locked) != 2 {
		t.Fatalf("locked = %v", locked)
	}
	if !cfg.SMTP.Enabled || cfg.SMTP.Password.reveal() != "saved" || cfg.AppName != base.AppName {
		t.Fatalf("overlay = %+v", cfg)
	}
}
