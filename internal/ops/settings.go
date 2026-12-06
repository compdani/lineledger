package ops

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	// TrustedProxyHeader is the only client IP header the bootstrap configures.
	// The Caddy example overwrites it with the direct remote address so a
	// client cannot spoof its operator network position.
	TrustedProxyHeader = "X-Forwarded-For"

	superuserOTPDuration = 300
	superuserOTPLength   = 8
	superuserMFADuration = 300
)

// ApplyOptions controls a bootstrap run.
type ApplyOptions struct {
	// DryRun validates all native models and prints the proposed report
	// without writing settings or the _superusers collection.
	DryRun bool
}

// Report summarizes an applied or dry-run bootstrap. It never contains
// credentials.
type Report struct {
	DryRun              bool
	Environment         Environment
	PublicURL           string
	AppName             string
	SenderName          string
	SenderAddress       string
	SMTPEnabled         bool
	SMTPEndpoint        string
	SMTPAuth            bool
	RateLimitRuleCount  int
	SuperuserIPCount    int
	SuperuserMFAEnabled bool
	RequestLogMaxDays   int
	TrustForwardedFor   bool
}

// String returns a credential-free operator summary.
func (r Report) String() string {
	state := "applied"
	if r.DryRun {
		state = "validated (dry run; no changes written)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Juniper Tally native settings %s\n", state)
	fmt.Fprintf(&b, "  environment: %s\n", r.Environment)
	fmt.Fprintf(&b, "  canonical URL: %s\n", r.PublicURL)
	fmt.Fprintf(&b, "  application: %s\n", r.AppName)
	fmt.Fprintf(&b, "  sender: %s <%s>\n", r.SenderName, r.SenderAddress)

	if r.SMTPEnabled {
		auth := "not configured"
		if r.SMTPAuth {
			auth = "configured (credential redacted)"
		}
		fmt.Fprintf(&b, "  SMTP: enabled at %s, auth %s\n", r.SMTPEndpoint, auth)
	} else {
		fmt.Fprintln(&b, "  SMTP: disabled")
	}

	fmt.Fprintf(&b, "  rate limits: enabled with %d rules\n", r.RateLimitRuleCount)
	fmt.Fprintf(&b, "  trust X-Forwarded-For: %t\n", r.TrustForwardedFor)
	fmt.Fprintf(&b, "  superuser allowlist: %d entries\n", r.SuperuserIPCount)
	fmt.Fprintf(&b, "  superuser MFA: %t\n", r.SuperuserMFAEnabled)
	fmt.Fprintf(&b, "  request log retention: %d days\n", r.RequestLogMaxDays)

	return b.String()
}

// Apply normalizes cfg, applies native PocketBase settings, and configures the
// native _superusers collection. It is idempotent and verifies the persisted
// state before returning.
func Apply(app core.App, cfg Config) (Report, error) {
	return ApplyWithOptions(app, cfg, ApplyOptions{})
}

// ApplyWithOptions is Apply with dry-run support.
func ApplyWithOptions(app core.App, cfg Config, opts ApplyOptions) (Report, error) {
	if app == nil {
		return Report{}, errors.New("ops: nil PocketBase app")
	}

	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return Report{}, err
	}
	cfg = normalized

	if cfg.Environment == EnvironmentProduction {
		if app.IsDev() {
			return Report{}, errors.New("production bootstrap requires --dev=false to disable database debug logging")
		}
		if err := requireSettingsEncryption(app); err != nil {
			return Report{}, err
		}
	}

	next, err := proposedSettings(app, cfg)
	if err != nil {
		return Report{}, err
	}
	// Report and verify the effective list, including a preserved native list.
	cfg.Superuser.IPs = next.SuperuserIPs

	applyMFA := cfg.SuperuserMFAEnabled()
	changeMFA := applyMFA || cfg.Superuser.MFA == MFADisabled

	if opts.DryRun {
		if err := app.Validate(next); err != nil {
			return Report{}, fmt.Errorf("validate native settings: %w", err)
		}
		if changeMFA {
			collection, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
			if err != nil {
				return Report{}, fmt.Errorf("find native %s collection: %w", core.CollectionNameSuperusers, err)
			}
			mutateSuperuserCollection(collection, applyMFA)
			if err := app.Validate(collection); err != nil {
				return Report{}, fmt.Errorf("validate native %s auth options: %w", core.CollectionNameSuperusers, err)
			}
		}
		return buildReport(cfg, true), nil
	}

	if err := app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.Save(next); err != nil {
			return fmt.Errorf("save native PocketBase settings: %w", err)
		}
		if changeMFA {
			return setSuperuserMFA(txApp, applyMFA)
		}
		return nil
	}); err != nil {
		return Report{}, err
	}
	if err := verifySettings(app, cfg); err != nil {
		return Report{}, err
	}
	if changeMFA {
		if err := verifySuperuserMFA(app, applyMFA); err != nil {
			return Report{}, err
		}
	}

	return buildReport(cfg, false), nil
}

func proposedSettings(app core.App, cfg Config) (*core.Settings, error) {
	next, err := app.Settings().Clone()
	if err != nil {
		return nil, fmt.Errorf("clone native PocketBase settings: %w", err)
	}

	next.Meta.AppURL = cfg.PublicURL
	next.Meta.AppName = cfg.AppName
	next.Meta.SenderName = cfg.SenderName
	next.Meta.SenderAddress = cfg.SenderAddress

	next.SMTP.Enabled = cfg.SMTP.Enabled
	next.SMTP.Host = cfg.SMTP.Host
	next.SMTP.Port = cfg.SMTP.Port
	next.SMTP.Username = cfg.SMTP.Username
	next.SMTP.Password = cfg.SMTP.Password.reveal()
	next.SMTP.AuthMethod = cfg.SMTP.AuthMethod
	next.SMTP.TLS = cfg.SMTP.TLS
	next.SMTP.LocalName = cfg.SMTP.LocalName

	next.RateLimits.Enabled = true
	next.RateLimits.Rules = rateLimitRules()

	if cfg.Superuser.IPs != nil {
		next.SuperuserIPs = slices.Clone(cfg.Superuser.IPs)
	}

	next.Logs.MaxDays = cfg.Logs.MaxDays
	next.Logs.LogIP = true

	next.TrustedProxy.Headers = trustedProxyHeaders(cfg)
	next.TrustedProxy.UseLeftmostIP = false

	// Migration plan item 13 disables the native batch API for this release.
	next.Batch.Enabled = false

	return next, nil
}

// rateLimitRules is the reviewed native rate-limit policy. It keeps
// PocketBase's stock guards, enables them explicitly, and adds a stricter
// superuser password-authentication rule and an operator Dashboard rule.
func rateLimitRules() []core.RateLimitRule {
	return []core.RateLimitRule{
		{
			Label:       "*:auth",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 10,
			Duration:    10,
		},
		{
			Label:       "*:create",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 20,
			Duration:    5,
		},
		{
			Label:       "/api/batch",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 3,
			Duration:    1,
		},
		{
			Label:       "/api/",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 300,
			Duration:    10,
		},
		{
			Label:       "_superusers:auth",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 5,
			Duration:    60,
		},
		{
			Label:       "/_/",
			Audience:    core.RateLimitRuleAudienceAll,
			MaxRequests: 60,
			Duration:    60,
		},
	}
}

func requireSettingsEncryption(app core.App) error {
	envName := strings.TrimSpace(app.EncryptionEnv())
	if envName == "" {
		return errors.New("production bootstrap requires PocketBase --encryptionEnv pointing at the settings encryption key")
	}
	key, ok := os.LookupEnv(envName)
	if !ok || key == "" {
		return fmt.Errorf("production bootstrap requires a 32-character settings encryption key in %s", envName)
	}
	if len(key) != 32 {
		return fmt.Errorf("settings encryption key in %s must contain exactly 32 characters", envName)
	}
	return nil
}

func verifySettings(app core.App, cfg Config) error {
	got := app.Settings()

	switch {
	case got.Meta.AppURL != cfg.PublicURL:
		return fmt.Errorf("verify native settings: app URL is %q, want %q", got.Meta.AppURL, cfg.PublicURL)
	case got.Meta.AppName != cfg.AppName:
		return fmt.Errorf("verify native settings: application name is %q, want %q", got.Meta.AppName, cfg.AppName)
	case got.Meta.SenderName != cfg.SenderName:
		return fmt.Errorf("verify native settings: sender name is %q, want %q", got.Meta.SenderName, cfg.SenderName)
	case got.Meta.SenderAddress != cfg.SenderAddress:
		return fmt.Errorf("verify native settings: sender address is %q, want %q", got.Meta.SenderAddress, cfg.SenderAddress)
	case got.SMTP.Enabled != cfg.SMTP.Enabled:
		return errors.New("verify native settings: SMTP enabled state was not persisted")
	case got.SMTP.Host != cfg.SMTP.Host:
		return errors.New("verify native settings: SMTP host was not persisted")
	case got.SMTP.Port != cfg.SMTP.Port:
		return errors.New("verify native settings: SMTP port was not persisted")
	case got.SMTP.Username != cfg.SMTP.Username:
		return errors.New("verify native settings: SMTP username was not persisted")
	case got.SMTP.Password != cfg.SMTP.Password.reveal():
		return errors.New("verify native settings: SMTP credential was not persisted")
	case got.SMTP.AuthMethod != cfg.SMTP.AuthMethod:
		return errors.New("verify native settings: SMTP auth method was not persisted")
	case got.SMTP.TLS != cfg.SMTP.TLS:
		return errors.New("verify native settings: SMTP TLS mode was not persisted")
	case got.SMTP.LocalName != cfg.SMTP.LocalName:
		return errors.New("verify native settings: SMTP local name was not persisted")
	case !got.RateLimits.Enabled:
		return errors.New("verify native settings: rate limits are disabled")
	case !slices.Equal(got.RateLimits.Rules, rateLimitRules()):
		return errors.New("verify native settings: rate limit rules were not persisted")
	case !slices.Equal(got.SuperuserIPs, cfg.Superuser.IPs):
		return errors.New("verify native settings: superuser IP allowlist was not persisted")
	case got.Logs.MaxDays != cfg.Logs.MaxDays:
		return errors.New("verify native settings: request log retention was not persisted")
	case !got.Logs.LogIP:
		return errors.New("verify native settings: client IP logging is disabled")
	case !slices.Equal(got.TrustedProxy.Headers, trustedProxyHeaders(cfg)):
		return errors.New("verify native settings: trusted proxy headers were not persisted")
	case got.TrustedProxy.UseLeftmostIP:
		return errors.New("verify native settings: trusted proxy must use the rightmost address")
	case got.Batch.Enabled:
		return errors.New("verify native settings: native batch API must stay disabled")
	}

	return nil
}

func trustedProxyHeaders(cfg Config) []string {
	if cfg.TrustForwardedFor {
		return []string{TrustedProxyHeader}
	}
	return []string{}
}

func setSuperuserMFA(app core.App, enabled bool) error {
	collection, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return fmt.Errorf("find native %s collection: %w", core.CollectionNameSuperusers, err)
	}
	if !collection.IsAuth() {
		return fmt.Errorf("native %s collection is not an auth collection", core.CollectionNameSuperusers)
	}

	mutateSuperuserCollection(collection, enabled)
	if err := app.Save(collection); err != nil {
		return fmt.Errorf("save native %s auth options: %w", core.CollectionNameSuperusers, err)
	}
	return nil
}

func mutateSuperuserCollection(collection *core.Collection, enabled bool) {
	// PocketBase v0.42.3 supports MFA on auth collections, including
	// _superusers. PocketBase forces password auth for _superusers and disables
	// OAuth2, so MFA requires password + email OTP. Set the state explicitly so
	// a dry-run validation sees the real target model.
	collection.PasswordAuth.Enabled = true
	collection.OAuth2.Enabled = false
	collection.OAuth2.Providers = nil

	if enabled {
		collection.OTP.Enabled = true
		collection.OTP.Duration = superuserOTPDuration
		collection.OTP.Length = superuserOTPLength
		collection.MFA.Enabled = true
		collection.MFA.Duration = superuserMFADuration
		collection.MFA.Rule = ""
		return
	}

	collection.OTP.Enabled = false
	collection.MFA.Enabled = false
	collection.MFA.Rule = ""
}

func verifySuperuserMFA(app core.App, enabled bool) error {
	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return fmt.Errorf("verify native %s collection: %w", core.CollectionNameSuperusers, err)
	}
	if err := verifySuperuserMFAConfig(collection, enabled); err != nil {
		return err
	}
	return nil
}

func verifySuperuserMFAConfig(collection *core.Collection, enabled bool) error {
	if !collection.PasswordAuth.Enabled {
		return errors.New("verify native superuser auth: password authentication is disabled")
	}
	if collection.OAuth2.Enabled {
		return errors.New("verify native superuser auth: OAuth2 must stay disabled")
	}

	if enabled {
		switch {
		case !collection.OTP.Enabled:
			return errors.New("verify native superuser auth: OTP is disabled")
		case !collection.MFA.Enabled:
			return errors.New("verify native superuser auth: MFA is disabled")
		case collection.MFA.Rule != "":
			return errors.New("verify native superuser auth: MFA must be unconditional")
		case collection.OTP.Duration != superuserOTPDuration:
			return errors.New("verify native superuser auth: OTP duration was not persisted")
		case collection.OTP.Length != superuserOTPLength:
			return errors.New("verify native superuser auth: OTP length was not persisted")
		case collection.MFA.Duration != superuserMFADuration:
			return errors.New("verify native superuser auth: MFA duration was not persisted")
		}
		return nil
	}

	if collection.MFA.Enabled {
		return errors.New("verify native superuser auth: MFA is still enabled")
	}
	return nil
}

func buildReport(cfg Config, dryRun bool) Report {
	endpoint := ""
	if cfg.SMTP.Enabled {
		endpoint = net.JoinHostPort(cfg.SMTP.Host, strconv.Itoa(cfg.SMTP.Port))
	}

	return Report{
		DryRun:              dryRun,
		Environment:         cfg.Environment,
		PublicURL:           cfg.PublicURL,
		AppName:             cfg.AppName,
		SenderName:          cfg.SenderName,
		SenderAddress:       cfg.SenderAddress,
		SMTPEnabled:         cfg.SMTP.Enabled,
		SMTPEndpoint:        endpoint,
		SMTPAuth:            cfg.SMTP.Username != "",
		RateLimitRuleCount:  len(rateLimitRules()),
		SuperuserIPCount:    len(cfg.Superuser.IPs),
		SuperuserMFAEnabled: cfg.SuperuserMFAEnabled(),
		RequestLogMaxDays:   cfg.Logs.MaxDays,
		TrustForwardedFor:   cfg.TrustForwardedFor,
	}
}
