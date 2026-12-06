package ops

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

func newTestApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("create disposable PocketBase app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

func testProductionConfig() Config {
	cfg := DefaultConfig()
	cfg.Environment = EnvironmentProduction
	cfg.PublicURL = "https://ledger.example.test"
	cfg.SenderAddress = "no-reply@ledger.example.test"
	cfg.Logs.MaxDays = 30
	cfg.SMTP = SMTPConfig{
		Enabled:    true,
		Host:       "smtp.example.test",
		Port:       587,
		Username:   "mailer",
		Password:   NewSecret("smtp-secret"),
		AuthMethod: "PLAIN",
	}
	cfg.Superuser.IPs = []string{"127.0.0.1/32", "::1/128"}
	cfg.Superuser.MFA = MFAEnabled
	return cfg
}

func TestApplyLocalDefaults(t *testing.T) {
	app := newTestApp(t)

	report, err := Apply(app, DefaultConfig())
	if err != nil {
		t.Fatalf("apply local defaults: %v", err)
	}
	if report.DryRun {
		t.Fatal("expected a real apply report")
	}
	if report.Environment != EnvironmentLocal || report.SMTPEnabled || report.SuperuserMFAEnabled {
		t.Fatalf("unexpected local report: %+v", report)
	}
	if strings.Contains(report.String(), "smtp-secret") {
		t.Fatal("report leaked a credential")
	}

	settings := app.Settings()
	if settings.Meta.AppURL != "http://127.0.0.1:8090" {
		t.Fatalf("app URL = %q", settings.Meta.AppURL)
	}
	if settings.Meta.AppName != "Juniper Tally" || settings.Meta.SenderName != "Juniper Tally" {
		t.Fatalf("unexpected metadata: %+v", settings.Meta)
	}
	if settings.Meta.SenderAddress != "no-reply@juniper-tally.test" {
		t.Fatalf("sender address = %q", settings.Meta.SenderAddress)
	}
	if settings.SMTP.Enabled {
		t.Fatal("local SMTP must stay disabled")
	}
	if !settings.RateLimits.Enabled {
		t.Fatal("rate limits must be enabled")
	}
	if len(settings.RateLimits.Rules) != len(rateLimitRules()) {
		t.Fatalf("rate limit rule count = %d", len(settings.RateLimits.Rules))
	}
	if !equalStrings(settings.SuperuserIPs, []string{"127.0.0.1/32", "::1/128"}) {
		t.Fatalf("superuser IPs = %v", settings.SuperuserIPs)
	}
	if settings.Logs.MaxDays != 5 || !settings.Logs.LogIP {
		t.Fatalf("unexpected logs config: %+v", settings.Logs)
	}
	if len(settings.TrustedProxy.Headers) != 0 || settings.TrustedProxy.UseLeftmostIP {
		t.Fatalf("unexpected trusted proxy config: %+v", settings.TrustedProxy)
	}
	if settings.Batch.Enabled {
		t.Fatal("native batch must stay disabled")
	}

	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if collection.MFA.Enabled || collection.OTP.Enabled {
		t.Fatalf("local auto MFA must leave the native superuser collection at password-only: mfa=%v otp=%v",
			collection.MFA.Enabled, collection.OTP.Enabled)
	}
}

func TestApplyProductionSettingsIdempotent(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)

	before, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	tokenSecret := before.AuthToken.Secret

	cfg := testProductionConfig()
	report, err := Apply(app, cfg)
	if err != nil {
		t.Fatalf("apply production settings: %v", err)
	}
	if report.SMTPEndpoint != "smtp.example.test:587" {
		t.Fatalf("SMTP endpoint = %q", report.SMTPEndpoint)
	}
	if !report.SMTPAuth || !report.SuperuserMFAEnabled {
		t.Fatalf("unexpected production report: %+v", report)
	}
	if strings.Contains(report.String(), "smtp-secret") {
		t.Fatal("report leaked a credential")
	}

	settings := app.Settings()
	if settings.Meta.AppURL != cfg.PublicURL || settings.Meta.SenderAddress != cfg.SenderAddress {
		t.Fatalf("metadata was not applied: %+v", settings.Meta)
	}
	if !settings.SMTP.Enabled || settings.SMTP.Host != cfg.SMTP.Host || settings.SMTP.Password != "smtp-secret" {
		t.Fatalf("SMTP was not applied: %+v", settings.SMTP)
	}
	if !equalStrings(settings.SuperuserIPs, cfg.Superuser.IPs) {
		t.Fatalf("superuser IPs = %v", settings.SuperuserIPs)
	}
	if settings.Logs.MaxDays != 30 || !settings.Logs.LogIP {
		t.Fatalf("unexpected logs config: %+v", settings.Logs)
	}

	rawSettings, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if strings.Contains(string(rawSettings), "smtp-secret") {
		t.Fatalf("native settings JSON leaked the SMTP credential: %s", rawSettings)
	}

	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySuperuserMFAConfig(collection, true); err != nil {
		t.Fatalf("native superuser model: %v", err)
	}
	if collection.AuthToken.Secret != tokenSecret {
		t.Fatal("changing superuser auth options must not rotate the auth token key")
	}

	// Applying the same configuration again is a no-op.
	secondReport, err := Apply(app, cfg)
	if err != nil {
		t.Fatalf("re-apply production settings: %v", err)
	}
	if secondReport != report {
		t.Fatalf("second report = %+v, want %+v", secondReport, report)
	}
	collection, err = app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if collection.AuthToken.Secret != tokenSecret {
		t.Fatal("re-applying must not rotate the superuser auth token key")
	}
}

func TestApplyProductionOptionalSuperuserIPs(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)
	cfg := testProductionConfig()
	configuredIPs := cfg.Superuser.IPs
	cfg.Superuser.IPs = nil
	report, err := Apply(app, cfg)
	if err != nil || report.SuperuserIPCount != 0 || !report.SuperuserMFAEnabled {
		t.Fatalf("fresh bootstrap without an allowlist: report = %+v, error = %v", report, err)
	}
	cfg.Superuser.IPs = configuredIPs
	if _, err := Apply(app, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Superuser.IPs = nil
	report, err = Apply(app, cfg)
	if err != nil || report.SuperuserIPCount != len(configuredIPs) || !equalStrings(app.Settings().SuperuserIPs, configuredIPs) {
		t.Fatalf("omitted allowlist should preserve IPs: report = %+v, IPs = %v, error = %v", report, app.Settings().SuperuserIPs, err)
	}
	cfg.Superuser.IPs = []string{}
	report, err = Apply(app, cfg)
	if err != nil || report.SuperuserIPCount != 0 || len(app.Settings().SuperuserIPs) != 0 || !report.SuperuserMFAEnabled {
		t.Fatalf("explicitly clearing the allowlist: report = %+v, IPs = %v, error = %v", report, app.Settings().SuperuserIPs, err)
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)

	originalURL := app.Settings().Meta.AppURL
	collectionBefore, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	otpBefore := collectionBefore.OTP.Enabled
	mfaBefore := collectionBefore.MFA.Enabled

	report, err := ApplyWithOptions(app, testProductionConfig(), ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run production settings: %v", err)
	}
	if !report.DryRun {
		t.Fatal("expected dry-run report")
	}
	if !strings.Contains(report.String(), "dry run") {
		t.Fatalf("dry-run report is not explicit: %s", report.String())
	}
	if app.Settings().Meta.AppURL != originalURL {
		t.Fatal("dry run changed native settings")
	}
	collectionAfter, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if collectionAfter.OTP.Enabled != otpBefore || collectionAfter.MFA.Enabled != mfaBefore {
		t.Fatal("dry run changed the native superuser collection")
	}
}

func TestApplyProductionRequiresSettingsEncryption(t *testing.T) {
	t.Setenv("pb_test_env", "")
	app := newTestApp(t)

	originalURL := app.Settings().Meta.AppURL
	if _, err := Apply(app, testProductionConfig()); err == nil {
		t.Fatal("expected production apply without a settings encryption key to fail")
	}
	if app.Settings().Meta.AppURL != originalURL {
		t.Fatal("failed production apply changed native settings")
	}
}

func TestApplyRejectsInvalidConfigWithoutWriting(t *testing.T) {
	app := newTestApp(t)
	originalURL := app.Settings().Meta.AppURL

	cfg := DefaultConfig()
	cfg.SenderAddress = ""
	if _, err := Apply(app, cfg); err == nil {
		t.Fatal("expected an invalid sender address to fail")
	}
	if app.Settings().Meta.AppURL != originalURL {
		t.Fatal("invalid config changed native settings")
	}
}

func TestApplyRollsBackSettingsWhenSuperuserSaveFails(t *testing.T) {
	app := newTestApp(t)
	before := app.Settings().Meta.AppURL
	app.OnCollectionUpdate(core.CollectionNameSuperusers).BindFunc(func(*core.CollectionEvent) error {
		return errors.New("synthetic superuser update failure")
	})
	cfg := DefaultConfig()
	cfg.PublicURL = "http://127.0.0.1:9090"
	cfg.Superuser.MFA = MFADisabled
	if _, err := Apply(app, cfg); err == nil {
		t.Fatal("bootstrap succeeded despite a failed superuser save")
	}
	if err := app.ReloadSettings(); err != nil {
		t.Fatal(err)
	}
	if got := app.Settings().Meta.AppURL; got != before {
		t.Fatalf("bootstrap persisted settings after a failed superuser save: %q", got)
	}
}

func TestApplyExplicitlyDisablesSuperuserMFA(t *testing.T) {
	app := newTestApp(t)
	cfg := DefaultConfig()
	cfg.Superuser.MFA = MFADisabled

	if _, err := Apply(app, cfg); err != nil {
		t.Fatalf("apply local MFA-disabled config: %v", err)
	}
	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if collection.MFA.Enabled || collection.OTP.Enabled {
		t.Fatal("explicitly disabled superuser MFA must turn both OTP and MFA off")
	}
}

func TestApplyAutoLocalDoesNotWeakenExistingMFA(t *testing.T) {
	app := newTestApp(t)

	collection, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	mutateSuperuserCollection(collection, true)
	if err := app.Save(collection); err != nil {
		t.Fatalf("pre-enable superuser MFA: %v", err)
	}

	if _, err := Apply(app, DefaultConfig()); err != nil {
		t.Fatalf("apply local auto config: %v", err)
	}
	collection, err = app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if !collection.MFA.Enabled {
		t.Fatal("local auto policy must not silently disable existing superuser MFA")
	}
}
