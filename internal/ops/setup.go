package ops

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Setting keys reported by OverlayEnv for values an environment variable
// controls. The dashboard setup page shows these fields as read-only.
const (
	FieldEnvironment       = "environment"
	FieldPublicURL         = "publicUrl"
	FieldAppName           = "appName"
	FieldSenderName        = "senderName"
	FieldSenderAddress     = "senderAddress"
	FieldSMTPEnabled       = "smtp.enabled"
	FieldSMTPHost          = "smtp.host"
	FieldSMTPPort          = "smtp.port"
	FieldSMTPUsername      = "smtp.username"
	FieldSMTPPassword      = "smtp.password"
	FieldSMTPTLS           = "smtp.tls"
	FieldSMTPAuthMethod    = "smtp.authMethod"
	FieldSMTPLocalName     = "smtp.localName"
	FieldSuperuserIPs      = "superuser.ips"
	FieldSuperuserMFA      = "superuser.mfa"
	FieldRequestLogMaxDays = "logs.maxDays"
	FieldTrustForwardedFor = "trustForwardedFor"
)

var settingEnvFields = []struct{ env, field string }{
	{EnvEnvironment, FieldEnvironment},
	{EnvPublicURL, FieldPublicURL},
	{EnvAppName, FieldAppName},
	{EnvSenderName, FieldSenderName},
	{EnvSenderAddress, FieldSenderAddress},
	{EnvSMTPEnabled, FieldSMTPEnabled},
	{EnvSMTPHost, FieldSMTPHost},
	{EnvSMTPPort, FieldSMTPPort},
	{EnvSMTPUsername, FieldSMTPUsername},
	{EnvSMTPPassword, FieldSMTPPassword},
	{EnvSMTPPasswordFile, FieldSMTPPassword},
	{EnvSMTPTLS, FieldSMTPTLS},
	{EnvSMTPAuthMethod, FieldSMTPAuthMethod},
	{EnvSMTPLocalName, FieldSMTPLocalName},
	{EnvSuperuserIPs, FieldSuperuserIPs},
	{EnvSuperuserMFA, FieldSuperuserMFA},
	{EnvRequestLogMaxDays, FieldRequestLogMaxDays},
	{EnvTrustForwardedFor, FieldTrustForwardedFor},
}

// ConfigFromSettings reads the saved native settings back into a Config, so a
// change made in one place (the dashboard, the CLI, the environment) keeps
// every other saved value. The SMTP password is carried as a Secret.
func ConfigFromSettings(app core.App) (Config, error) {
	settings := app.Settings()
	cfg := Config{
		Environment:   EnvironmentLocal,
		PublicURL:     settings.Meta.AppURL,
		AppName:       settings.Meta.AppName,
		SenderName:    settings.Meta.SenderName,
		SenderAddress: settings.Meta.SenderAddress,
		SMTP: SMTPConfig{
			Enabled:    settings.SMTP.Enabled,
			Host:       settings.SMTP.Host,
			Port:       settings.SMTP.Port,
			Username:   settings.SMTP.Username,
			Password:   NewSecret(settings.SMTP.Password),
			AuthMethod: settings.SMTP.AuthMethod,
			TLS:        settings.SMTP.TLS,
			LocalName:  settings.SMTP.LocalName,
		},
		Superuser: SuperuserConfig{
			IPs: slices.Clone(settings.SuperuserIPs),
			MFA: MFAAuto,
		},
		Logs:              LogsConfig{MaxDays: settings.Logs.MaxDays},
		TrustForwardedFor: slices.Contains(settings.TrustedProxy.Headers, TrustedProxyHeader),
	}
	if cfg.Superuser.IPs == nil {
		cfg.Superuser.IPs = []string{}
	}
	if cfg.SMTP.Port == 0 {
		cfg.SMTP.Port = 587
	}
	if cfg.SMTP.AuthMethod == "" {
		cfg.SMTP.AuthMethod = "PLAIN"
	}
	superusers, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return Config{}, fmt.Errorf("find native %s collection: %w", core.CollectionNameSuperusers, err)
	}
	if superusers.MFA.Enabled && superusers.OTP.Enabled {
		cfg.Superuser.MFA = MFAEnabled
	}
	return cfg, nil
}

// SettingEnvSet reports whether any environment variable that controls a
// native setting is present.
func SettingEnvSet(lookup func(string) (string, bool)) bool {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	for _, item := range settingEnvFields {
		if _, ok := lookup(item.env); ok {
			return true
		}
	}
	return false
}

// OverlayEnv replaces only the fields whose environment variables are present
// and returns them as field key -> variable name. Unset variables leave base
// alone, so values saved from the dashboard survive a restart.
func OverlayEnv(base Config, lookup func(string) (string, bool)) (Config, map[string]string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	fromEnv, err := loadConfigFromEnv(lookup)
	if err != nil {
		return Config{}, nil, err
	}
	cfg := base
	cfg.Superuser.IPs = slices.Clone(base.Superuser.IPs)
	locked := map[string]string{}
	for _, item := range settingEnvFields {
		if _, ok := lookup(item.env); !ok {
			continue
		}
		locked[item.field] = item.env
		switch item.field {
		case FieldEnvironment:
			cfg.Environment = fromEnv.Environment
		case FieldPublicURL:
			cfg.PublicURL = fromEnv.PublicURL
		case FieldAppName:
			cfg.AppName = fromEnv.AppName
		case FieldSenderName:
			cfg.SenderName = fromEnv.SenderName
		case FieldSenderAddress:
			cfg.SenderAddress = fromEnv.SenderAddress
		case FieldSMTPEnabled:
			cfg.SMTP.Enabled = fromEnv.SMTP.Enabled
		case FieldSMTPHost:
			cfg.SMTP.Host = fromEnv.SMTP.Host
			if _, explicit := lookup(EnvSMTPEnabled); !explicit {
				// As in `ops bootstrap`, a host turns SMTP on.
				cfg.SMTP.Enabled = fromEnv.SMTP.Enabled
				locked[FieldSMTPEnabled] = EnvSMTPHost
			}
		case FieldSMTPPort:
			cfg.SMTP.Port = fromEnv.SMTP.Port
		case FieldSMTPUsername:
			cfg.SMTP.Username = fromEnv.SMTP.Username
		case FieldSMTPPassword:
			cfg.SMTP.Password = fromEnv.SMTP.Password
		case FieldSMTPTLS:
			cfg.SMTP.TLS = fromEnv.SMTP.TLS
		case FieldSMTPAuthMethod:
			cfg.SMTP.AuthMethod = fromEnv.SMTP.AuthMethod
		case FieldSMTPLocalName:
			cfg.SMTP.LocalName = fromEnv.SMTP.LocalName
		case FieldSuperuserIPs:
			cfg.Superuser.IPs = slices.Clone(fromEnv.Superuser.IPs)
		case FieldSuperuserMFA:
			cfg.Superuser.MFA = fromEnv.Superuser.MFA
		case FieldRequestLogMaxDays:
			cfg.Logs.MaxDays = fromEnv.Logs.MaxDays
		case FieldTrustForwardedFor:
			cfg.TrustForwardedFor = fromEnv.TrustForwardedFor
		}
	}
	return cfg, locked, nil
}

// ApplyEnvAtStartup writes the settings named by LINELEDGER_* environment
// variables into the native settings when the server starts. Before this,
// only `lineledger ops bootstrap` read them, so a server started with SMTP
// variables kept PocketBase's own (empty) mail settings. It does nothing when
// no such variable is set.
func ApplyEnvAtStartup(app core.App, lookup func(string) (string, bool)) (Report, bool, error) {
	if !SettingEnvSet(lookup) {
		return Report{}, false, nil
	}
	base, err := ConfigFromSettings(app)
	if err != nil {
		return Report{}, false, err
	}
	cfg, _, err := OverlayEnv(base, lookup)
	if err != nil {
		return Report{}, false, err
	}
	report, err := Apply(app, cfg)
	if err != nil {
		return Report{}, false, fmt.Errorf("apply LINELEDGER_* settings at startup: %w", err)
	}
	return report, true, nil
}

// SuperuserIPAllowed reports whether ip may reach the dashboard under the
// allowlist ips. An empty list allows every address, as in PocketBase.
func SuperuserIPAllowed(ips []string, ip string) (bool, error) {
	normalized, err := normalizeSuperuserIPs(ips)
	if err != nil {
		return false, err
	}
	if len(normalized) == 0 {
		return true, nil
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false, nil
	}
	addr = addr.Unmap()
	for _, item := range normalized {
		prefix, err := netip.ParsePrefix(item)
		if err == nil && prefix.Contains(addr) {
			return true, nil
		}
	}
	return false, nil
}
