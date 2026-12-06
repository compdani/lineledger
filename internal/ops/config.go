// Package ops owns the operator-only bootstrap for native PocketBase settings
// used by Juniper Tally (migration plan work item 15).
//
// The package deliberately does not touch PocketBase routes, built-in system
// jobs, the PocketBase cron scheduler, or the cron production release gate. It
// changes only native settings, the native _superusers auth collection options,
// and nothing else.
package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/tools/mailer"
	"github.com/compdani/lineledger/internal/project"
)

// Environment names supported by the operator bootstrap.
type Environment string

const (
	// EnvironmentLocal is the default. It applies no-mail-friendly defaults so
	// a developer can sign in to the local Dashboard without SMTP or OTP.
	EnvironmentLocal Environment = "local"

	// EnvironmentProduction requires a canonical HTTPS origin, explicit SMTP,
	// and superuser MFA.
	EnvironmentProduction Environment = "production"
)

// SuperuserMFAPolicy controls the native _superusers OTP + MFA configuration.
type SuperuserMFAPolicy string

const (
	// MFAAuto enables MFA in production and leaves the local state unchanged.
	MFAAuto SuperuserMFAPolicy = "auto"

	// MFAEnabled requires SMTP and enables native superuser OTP + MFA.
	MFAEnabled SuperuserMFAPolicy = "enabled"

	// MFADisabled explicitly turns native superuser OTP + MFA off.
	MFADisabled SuperuserMFAPolicy = "disabled"
)

// Environment variable names read by LoadConfigFromEnv. Secrets are read only
// from the environment or a secret file; they are never command-line flags.
const (
	EnvEnvironment       = "LINELEDGER_ENV"
	EnvPublicURL         = "LINELEDGER_PUBLIC_URL"
	EnvAppName           = "LINELEDGER_APP_NAME"
	EnvSenderName        = "LINELEDGER_MAIL_FROM_NAME"
	EnvSenderAddress     = "LINELEDGER_MAIL_FROM_ADDRESS"
	EnvSMTPEnabled       = "LINELEDGER_SMTP_ENABLED"
	EnvSMTPHost          = "LINELEDGER_SMTP_HOST"
	EnvSMTPPort          = "LINELEDGER_SMTP_PORT"
	EnvSMTPUsername      = "LINELEDGER_SMTP_USERNAME"
	EnvSMTPPassword      = "LINELEDGER_SMTP_PASSWORD"
	EnvSMTPPasswordFile  = "LINELEDGER_SMTP_PASSWORD_FILE"
	EnvSMTPTLS           = "LINELEDGER_SMTP_TLS"
	EnvSMTPAuthMethod    = "LINELEDGER_SMTP_AUTH_METHOD"
	EnvSMTPLocalName     = "LINELEDGER_SMTP_LOCAL_NAME"
	EnvSuperuserIPs      = "LINELEDGER_SUPERUSER_IPS"
	EnvSuperuserMFA      = "LINELEDGER_SUPERUSER_MFA"
	EnvRequestLogMaxDays = "LINELEDGER_REQUEST_LOG_MAX_DAYS"
	EnvTrustForwardedFor = "LINELEDGER_TRUST_FORWARDED_FOR"
)

const (
	maxSecretLength     = 4096
	maxSecretFileSize   = 64 * 1024
	maxDisplayNameRunes = 255
	maxRequestLogDays   = 3650
)

// Secret holds a credential that must never appear in arguments, structured
// logs, or JSON output. Its zero value means "not provided".
type Secret struct {
	value string
	set   bool
}

// NewSecret wraps value as a redacted credential. An empty value is treated as
// not provided.
func NewSecret(value string) Secret {
	return Secret{value: value, set: value != ""}
}

// IsSet reports whether a value was provided.
func (s Secret) IsSet() bool { return s.set }

// String implements fmt.Stringer and always redacts the value.
func (s Secret) String() string {
	if !s.set {
		return ""
	}
	return "[REDACTED]"
}

// GoString implements fmt.GoStringer and always redacts the value.
func (s Secret) GoString() string { return s.String() }

// MarshalJSON redacts the value so accidental config logging cannot leak it.
func (s Secret) MarshalJSON() ([]byte, error) {
	if !s.set {
		return []byte(`""`), nil
	}
	return []byte(`"[REDACTED]"`), nil
}

func (s Secret) reveal() string { return s.value }

// SMTPConfig is the native PocketBase SMTP configuration supplied by an
// operator.
type SMTPConfig struct {
	Enabled    bool   `json:"enabled"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   Secret `json:"password"`
	AuthMethod string `json:"authMethod"`
	TLS        bool   `json:"tls"`
	LocalName  string `json:"localName"`
}

// SuperuserConfig is the native operator boundary configuration.
type SuperuserConfig struct {
	// IPs is the native PocketBase SuperuserIPs allowlist. Nil preserves the
	// saved setting. An empty slice clears it. Bare addresses become CIDRs.
	IPs []string `json:"ips"`

	// MFA selects the native _superusers OTP + MFA policy.
	MFA SuperuserMFAPolicy `json:"mfa"`
}

// LogsConfig controls native request-log retention.
type LogsConfig struct {
	MaxDays int `json:"maxDays"`
}

// Config is the complete operator bootstrap input.
type Config struct {
	Environment   Environment     `json:"environment"`
	PublicURL     string          `json:"publicUrl"`
	AppName       string          `json:"appName"`
	SenderName    string          `json:"senderName"`
	SenderAddress string          `json:"senderAddress"`
	SMTP          SMTPConfig      `json:"smtp"`
	Superuser     SuperuserConfig `json:"superuser"`
	Logs          LogsConfig      `json:"logs"`
	// TrustForwardedFor is for a private backend behind a proxy that sets the client IP.
	TrustForwardedFor bool `json:"trustForwardedFor"`
}

// DefaultConfig returns the no-mail local defaults. SMTP stays disabled, the
// superuser Dashboard is restricted to loopback, and superuser MFA is left
// untouched so local password-only sign-in keeps working.
func DefaultConfig() Config {
	return Config{
		Environment:   EnvironmentLocal,
		PublicURL:     "http://127.0.0.1:8090",
		AppName:       project.Name,
		SenderName:    project.Name,
		SenderAddress: "no-reply@juniper-tally.test",
		SMTP: SMTPConfig{
			Enabled:    false,
			Port:       587,
			AuthMethod: "PLAIN",
		},
		Superuser: SuperuserConfig{
			IPs: []string{"127.0.0.1/32", "::1/128"},
			MFA: MFAAuto,
		},
		Logs: LogsConfig{MaxDays: 5},
	}
}

// SuperuserMFAEnabled resolves the configured MFA policy for this environment.
func (c Config) SuperuserMFAEnabled() bool {
	switch c.Superuser.MFA {
	case MFAEnabled:
		return true
	case MFADisabled:
		return false
	default:
		return c.Environment == EnvironmentProduction
	}
}

// Validate normalizes and validates c without mutating the caller.
func (c Config) Validate() error {
	_, err := normalizeConfig(c)
	return err
}

// LoadConfigFromEnv builds, normalizes, and validates a Config from environment
// variables. A nil lookup uses os.LookupEnv. The SMTP password is read from
// LINELEDGER_SMTP_PASSWORD_FILE when set, otherwise from
// LINELEDGER_SMTP_PASSWORD. Setting both is rejected.
func LoadConfigFromEnv(lookup func(string) (string, bool)) (Config, error) {
	cfg, err := loadConfigFromEnv(lookup)
	if err != nil {
		return Config{}, err
	}
	return normalizeConfig(cfg)
}

// loadConfigFromEnv parses environment overrides without final validation so
// the CLI can still apply explicit flags before failing closed.
func loadConfigFromEnv(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}

	cfg := DefaultConfig()

	if raw, ok := lookup(EnvEnvironment); ok {
		env, err := parseEnvironment(raw)
		if err != nil {
			return Config{}, err
		}
		cfg.Environment = env
	}

	if cfg.Environment == EnvironmentProduction {
		// Production must opt in explicitly. Do not let local loopback or a
		// synthetic sender address silently become production configuration.
		cfg.PublicURL = ""
		cfg.SenderAddress = ""
		cfg.Superuser.IPs = nil
		cfg.Logs.MaxDays = 30
	}

	if raw, ok := lookup(EnvPublicURL); ok {
		cfg.PublicURL = raw
	}
	if raw, ok := lookup(EnvAppName); ok {
		cfg.AppName = raw
	}
	if raw, ok := lookup(EnvSenderName); ok {
		cfg.SenderName = raw
	}
	if raw, ok := lookup(EnvSenderAddress); ok {
		cfg.SenderAddress = raw
	}
	if raw, ok := lookup(EnvTrustForwardedFor); ok {
		enabled, err := parseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be a boolean", EnvTrustForwardedFor)
		}
		cfg.TrustForwardedFor = enabled
	}

	var smtpEnabledSet bool
	if raw, ok := lookup(EnvSMTPEnabled); ok {
		enabled, err := parseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be a boolean", EnvSMTPEnabled)
		}
		cfg.SMTP.Enabled = enabled
		smtpEnabledSet = true
	}
	if raw, ok := lookup(EnvSMTPHost); ok {
		cfg.SMTP.Host = raw
	}
	if raw, ok := lookup(EnvSMTPPort); ok {
		port, err := parsePort(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s %w", EnvSMTPPort, err)
		}
		cfg.SMTP.Port = port
	}
	if raw, ok := lookup(EnvSMTPUsername); ok {
		cfg.SMTP.Username = raw
	}
	if raw, ok := lookup(EnvSMTPTLS); ok {
		tls, err := parseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be a boolean", EnvSMTPTLS)
		}
		cfg.SMTP.TLS = tls
	}
	if raw, ok := lookup(EnvSMTPAuthMethod); ok {
		method, err := normalizeAuthMethod(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", EnvSMTPAuthMethod, err)
		}
		cfg.SMTP.AuthMethod = method
	}
	if raw, ok := lookup(EnvSMTPLocalName); ok {
		cfg.SMTP.LocalName = raw
	}
	if !smtpEnabledSet {
		// A configured host implies SMTP is enabled. An empty host leaves the
		// local no-mail default in place.
		cfg.SMTP.Enabled = strings.TrimSpace(cfg.SMTP.Host) != ""
	}

	if raw, ok := lookup(EnvSuperuserIPs); ok {
		ips, err := parseIPList(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", EnvSuperuserIPs, err)
		}
		cfg.Superuser.IPs = ips
	}
	if raw, ok := lookup(EnvSuperuserMFA); ok {
		policy, err := parseMFAPolicy(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", EnvSuperuserMFA, err)
		}
		cfg.Superuser.MFA = policy
	}
	if raw, ok := lookup(EnvRequestLogMaxDays); ok {
		days, err := parseNonNegativeInt(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s %w", EnvRequestLogMaxDays, err)
		}
		cfg.Logs.MaxDays = days
	}

	password, err := loadSMTPPassword(lookup)
	if err != nil {
		return Config{}, err
	}
	if password.IsSet() {
		cfg.SMTP.Password = password
	}

	return cfg, nil
}

func loadSMTPPassword(lookup func(string) (string, bool)) (Secret, error) {
	filePath, fileSet := lookup(EnvSMTPPasswordFile)
	direct, directSet := lookup(EnvSMTPPassword)

	switch {
	case fileSet && directSet:
		return Secret{}, fmt.Errorf("%s and %s are mutually exclusive", EnvSMTPPasswordFile, EnvSMTPPassword)
	case fileSet:
		if strings.TrimSpace(filePath) == "" {
			return Secret{}, fmt.Errorf("%s must not be empty", EnvSMTPPasswordFile)
		}
		value, err := readSecretFile(filePath)
		if err != nil {
			return Secret{}, err
		}
		return NewSecret(value), nil
	case directSet:
		value, err := normalizeSecretValue(direct)
		if err != nil {
			return Secret{}, fmt.Errorf("%s: %w", EnvSMTPPassword, err)
		}
		return NewSecret(value), nil
	default:
		return Secret{}, nil
	}
}

func readSecretFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read SMTP password file: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("read SMTP password file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("SMTP password file must be a regular file")
	}
	// Docker/Kubernetes secrets are commonly mounted 0444. Reject any
	// group/world write permission so another account cannot swap the secret.
	if info.Mode().Perm()&0o022 != 0 {
		return "", errors.New("SMTP password file must not be group- or world-writable")
	}

	raw, err := io.ReadAll(io.LimitReader(file, maxSecretFileSize+1))
	if err != nil {
		return "", fmt.Errorf("read SMTP password file: %w", err)
	}
	if len(raw) > maxSecretFileSize {
		return "", fmt.Errorf("SMTP password file exceeds %d bytes", maxSecretFileSize)
	}

	value, err := normalizeSecretValue(strings.TrimRight(string(raw), "\r\n"))
	if err != nil {
		return "", fmt.Errorf("SMTP password file: %w", err)
	}
	return value, nil
}

func normalizeSecretValue(value string) (string, error) {
	if value == "" {
		return "", errors.New("credential must not be empty")
	}
	if len(value) > maxSecretLength {
		return "", fmt.Errorf("credential exceeds %d bytes", maxSecretLength)
	}
	if !utf8.ValidString(value) {
		return "", errors.New("credential must be valid UTF-8")
	}
	for _, r := range value {
		if r == '\x00' || r == '\r' || r == '\n' || unicode.IsControl(r) {
			return "", errors.New("credential must not contain control characters")
		}
	}
	return value, nil
}

func normalizeConfig(c Config) (Config, error) {
	switch c.Environment {
	case "":
		c.Environment = EnvironmentLocal
	case EnvironmentLocal, EnvironmentProduction:
	default:
		return Config{}, fmt.Errorf("environment %q is not supported", c.Environment)
	}

	var err error

	c.PublicURL, err = normalizeOrigin(c.PublicURL, c.Environment)
	if err != nil {
		return Config{}, err
	}
	c.AppName, err = normalizeDisplayName(c.AppName, "application name")
	if err != nil {
		return Config{}, err
	}
	c.SenderName, err = normalizeDisplayName(c.SenderName, "sender name")
	if err != nil {
		return Config{}, err
	}
	c.SenderAddress, err = normalizeEmail(c.SenderAddress, "sender address")
	if err != nil {
		return Config{}, err
	}

	c.SMTP.Host, err = normalizeHostname(c.SMTP.Host, "SMTP host")
	if err != nil {
		return Config{}, err
	}
	c.SMTP.Username = strings.TrimSpace(c.SMTP.Username)
	if err := rejectControl(c.SMTP.Username, "SMTP username"); err != nil {
		return Config{}, err
	}
	c.SMTP.AuthMethod, err = normalizeAuthMethod(c.SMTP.AuthMethod)
	if err != nil {
		return Config{}, err
	}
	c.SMTP.LocalName, err = normalizeHostname(c.SMTP.LocalName, "SMTP local name")
	if err != nil {
		return Config{}, err
	}
	if err := validateSMTP(c.SMTP); err != nil {
		return Config{}, err
	}

	c.Superuser.IPs, err = normalizeSuperuserIPs(c.Superuser.IPs)
	if err != nil {
		return Config{}, err
	}
	if c.Superuser.MFA == "" {
		c.Superuser.MFA = MFAAuto
	}
	switch c.Superuser.MFA {
	case MFAAuto, MFAEnabled, MFADisabled:
	default:
		return Config{}, fmt.Errorf("superuser MFA policy %q is not supported", c.Superuser.MFA)
	}

	if c.Environment == EnvironmentProduction {
		if c.Superuser.MFA == MFADisabled {
			return Config{}, errors.New("production requires superuser MFA")
		}
		if !c.SMTP.Enabled {
			return Config{}, errors.New("production requires native SMTP")
		}
		if c.Logs.MaxDays < 1 {
			return Config{}, errors.New("production requires request log retention of at least one day")
		}
	}
	if c.SuperuserMFAEnabled() && !c.SMTP.Enabled {
		return Config{}, errors.New("superuser MFA requires native SMTP so OTP mail can be delivered")
	}
	if c.Logs.MaxDays < 0 || c.Logs.MaxDays > maxRequestLogDays {
		return Config{}, fmt.Errorf("request log retention must be between 0 and %d days", maxRequestLogDays)
	}

	return c, nil
}

func validateSMTP(c SMTPConfig) error {
	if c.Enabled && c.Host == "" {
		return errors.New("SMTP host is required when SMTP is enabled")
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("SMTP port %d is out of range", c.Port)
	}
	if c.Enabled && c.Port == 0 {
		return errors.New("SMTP port is required when SMTP is enabled")
	}
	if c.Username != "" && !c.Password.IsSet() {
		return errors.New("SMTP password is required when an SMTP username is set")
	}
	if c.Username == "" && c.Password.IsSet() {
		return errors.New("SMTP username is required when an SMTP password is set")
	}
	return nil
}

func normalizeOrigin(raw string, env Environment) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("canonical public URL is required")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("canonical public URL is invalid: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("canonical public URL must use http or https")
	}
	if env == EnvironmentProduction && u.Scheme != "https" {
		return "", errors.New("production canonical public URL must use https")
	}
	if u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", errors.New("canonical public URL must not contain credentials, a query, a fragment, or an escaped path")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("canonical public URL must be an origin without a path")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("canonical public URL must include a host")
	}

	host := strings.ToLower(u.Hostname())
	if strings.ContainsAny(host, " \t\r\n") {
		return "", errors.New("canonical public URL host is invalid")
	}
	if _, err := netip.ParseAddr(host); err != nil {
		normalizedHost, err := normalizeHostname(host, "canonical public URL host")
		if err != nil {
			return "", err
		}
		if normalizedHost != host {
			return "", errors.New("canonical public URL host must not include a trailing dot")
		}
	}
	if env == EnvironmentProduction {
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return "", errors.New("production canonical public URL must not be loopback")
		}
		if addr, err := netip.ParseAddr(host); err == nil && (addr.IsLoopback() || addr.IsUnspecified()) {
			return "", errors.New("production canonical public URL must not be loopback or unspecified")
		}
	}

	port := u.Port()
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", errors.New("canonical public URL port is invalid")
		}
	}
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}

	hostPort := host
	if strings.Contains(host, ":") {
		hostPort = "[" + host + "]"
	}
	if port != "" {
		hostPort = net.JoinHostPort(host, port)
	}

	return u.Scheme + "://" + hostPort, nil
}

func normalizeDisplayName(raw, field string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if utf8.RuneCountInString(value) > maxDisplayNameRunes {
		return "", fmt.Errorf("%s exceeds %d characters", field, maxDisplayNameRunes)
	}
	if err := rejectControl(value, field); err != nil {
		return "", err
	}
	return value, nil
}

func normalizeEmail(raw, field string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if err := rejectControl(value, field); err != nil {
		return "", err
	}
	if len(value) > 254 {
		return "", fmt.Errorf("%s exceeds 254 characters", field)
	}

	addr, err := mail.ParseAddress(value)
	if err != nil || addr.Name != "" || addr.Address != value {
		return "", fmt.Errorf("%s must be a bare email address", field)
	}
	return value, nil
}

func normalizeHostname(raw, field string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "", nil
	}
	value = strings.TrimSuffix(value, ".")
	if strings.ContainsAny(value, " \t\r\n/\\") {
		return "", fmt.Errorf("%s is invalid", field)
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		if addr.Zone() != "" {
			return "", fmt.Errorf("%s must not contain a zone", field)
		}
		return value, nil
	}
	if len(value) > 253 {
		return "", fmt.Errorf("%s is too long", field)
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) == 0 || len(label) > 63 {
			return "", fmt.Errorf("%s is invalid", field)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("%s is invalid", field)
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
				continue
			}
			return "", fmt.Errorf("%s is invalid", field)
		}
	}
	return value, nil
}

func normalizeAuthMethod(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "", mailer.SMTPAuthPlain:
		return mailer.SMTPAuthPlain, nil
	case mailer.SMTPAuthLogin:
		return mailer.SMTPAuthLogin, nil
	default:
		return "", errors.New("SMTP auth method must be PLAIN or LOGIN")
	}
}

func normalizeSuperuserIPs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return raw, nil
	}

	result := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))

	for _, item := range raw {
		value := strings.TrimSpace(item)
		if value == "" {
			return nil, errors.New("superuser IP allowlist contains an empty entry")
		}

		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			addr, addrErr := netip.ParseAddr(value)
			if addrErr != nil {
				return nil, fmt.Errorf("superuser allowlist entry %q is not an IP or CIDR", value)
			}
			if addr.Zone() != "" {
				return nil, fmt.Errorf("superuser allowlist entry %q must not contain a zone", value)
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		} else {
			addr := prefix.Addr()
			if addr.Zone() != "" {
				return nil, fmt.Errorf("superuser allowlist entry %q must not contain a zone", value)
			}
			if addr.Is4In6() {
				if prefix.Bits() < 96 {
					return nil, fmt.Errorf("superuser allowlist entry %q is not a valid IPv4-mapped prefix", value)
				}
				prefix = netip.PrefixFrom(addr.Unmap(), prefix.Bits()-96)
			}
		}

		if !prefix.IsValid() {
			return nil, fmt.Errorf("superuser allowlist entry %q is invalid", value)
		}
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("superuser allowlist entry %q would allow the entire address space", value)
		}

		canonical := prefix.Masked().String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		result = append(result, canonical)
	}

	return result, nil
}

func parseIPList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{}, nil
	}

	var fields []string
	for _, segment := range strings.Split(raw, ",") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return nil, errors.New("allowlist contains an empty entry")
		}
		fields = append(fields, strings.Fields(segment)...)
	}
	return fields, nil
}

func parseEnvironment(raw string) (Environment, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(EnvironmentLocal):
		return EnvironmentLocal, nil
	case string(EnvironmentProduction):
		return EnvironmentProduction, nil
	default:
		return "", fmt.Errorf("%s must be local or production", EnvEnvironment)
	}
}

func parseMFAPolicy(raw string) (SuperuserMFAPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return MFAAuto, nil
	case "enabled", "on", "true":
		return MFAEnabled, nil
	case "disabled", "off", "false":
		return MFADisabled, nil
	default:
		return "", fmt.Errorf("MFA policy %q must be auto, enabled, or disabled", raw)
	}
}

func parseBool(raw string) (bool, error) {
	return strconv.ParseBool(strings.TrimSpace(raw))
}

func parsePort(raw string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, errors.New("must be an integer")
	}
	return port, nil
}

func parseNonNegativeInt(raw string) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 0 {
		return 0, errors.New("must be a non-negative integer")
	}
	return value, nil
}

func rejectControl(value, field string) error {
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return nil
}

// Ensure Secret is not serialized with formatting verbs that bypass Stringer.
var (
	_ fmt.Stringer   = Secret{}
	_ fmt.GoStringer = Secret{}
	_ json.Marshaler = Secret{}
)
