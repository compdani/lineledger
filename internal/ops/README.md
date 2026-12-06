# internal/ops

`internal/ops` is the operator-only bootstrap for the native PocketBase v0.42.3
settings used by LineLedger (migration plan work item 15). It owns:

- canonical metadata: public URL, application name, sender name and address;
- native SMTP configuration;
- native request rate limits and request-log retention;
- optional trust for X-Forwarded-For behind a private reverse proxy;
- the native `_superusers` IP allowlist and OTP + MFA policy;
- a credential-redacting configuration loader and CLI.

It does not register HTTP routes, modify native routes, add or remove cron jobs,
start the cron scheduler, or change the PocketBase production release gate.

## Startup and the dashboard page

`serve` applies the `LINELEDGER_*` setting variables below on every start,
through `ApplyEnvAtStartup`, but only for the variables that are present.
Values saved elsewhere stay. The PocketBase dashboard page **Settings →
Extensions → Juniper Tally** (`internal/setup`) edits the same settings through
`ConfigFromSettings` + `OverlayEnv` + `Apply`, so a variable always wins and its
field shows as read-only there. Before this, only `ops bootstrap` read the
variables, and a server started with SMTP variables kept PocketBase's empty
mail settings.

## Executable wiring

The exact registration signature is:

```go
func RegisterOperatorCLI(app *pocketbase.PocketBase)
```

`cmd/lineledger/main.go` registers it after `pocketbase.New()` and
`auth.Register(app)`:

```go
import "github.com/compdani/lineledger/internal/ops"

app := pocketbase.New()
auth.Register(app)
ops.RegisterOperatorCLI(app)
```

To inspect a company's accounting audit chain from the installed data directory:

```sh
lineledger ops audit-verify example-company --dir=/path/to/pb_data
```

The command returns a JSON verification report with the sequence range and tip
hash. A missing company or failed verification produces a nonzero exit status.

Capture a verified chain tip on external storage and use it on a later check:

```sh
lineledger ops audit-checkpoint example-company --dir=/path/to/pb_data > /external/audit/company-2026-11-27.json
lineledger ops audit-verify example-company --dir=/path/to/pb_data --checkpoint=/external/audit/company-2026-11-27.json
```

Keep the checkpoint where writers of the database cannot replace it. Verification
rechecks the chain from genesis and fails if it cannot find the recorded sequence
and hash, even if the remaining chain validates on its own.

To check the posted ledger independently of the audit chain:

```sh
lineledger ops ledger-check example-company --dir=/path/to/pb_data
```

The command reads a consistent snapshot and reports unbalanced or incomplete
posted entries, invalid or cross-company references, disagreement between
journal headers and lines, and incorrect account balance caches. It emits a
JSON report and exits nonzero when it finds an issue. It makes no repairs.

The process must also pass PocketBase's native settings-encryption flag when it
runs in production:

```sh
export LINELEDGER_PB_SETTINGS_KEY='<exactly 32 characters, managed secret>'
lineledger ops bootstrap --dev=false --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY ...
```

`Apply` fails closed in production when `--encryptionEnv` is unset, when the
named variable is missing, or when the key is not exactly 32 characters. The
key value is never read into the report or an error message.

## Public Go API

```go
func DefaultConfig() Config
func LoadConfigFromEnv(lookup func(string) (string, bool)) (Config, error)
func (c Config) Validate() error
func (c Config) SuperuserMFAEnabled() bool

func Apply(app core.App, cfg Config) (Report, error)
func ApplyWithOptions(app core.App, cfg Config, opts ApplyOptions) (Report, error)

func RegisterOperatorCLI(app *pocketbase.PocketBase)
```

`Apply` is idempotent: it clones the current native settings, changes only the
owned fields, saves, re-reads, and verifies the persisted values. It also
verifies the native `_superusers` collection after changing its auth options.
`ApplyWithOptions` with `DryRun: true` validates the real native models without
writing.

`Report.String` is the operator summary. It never includes an SMTP credential.

## CLI

```sh
# Local, no-mail defaults. SMTP stays disabled; superusers are loopback-only
# and keep password-only Dashboard sign-in.
lineledger ops bootstrap --dir=./pb_data

# Validate without writing.
lineledger ops bootstrap --dry-run --dir=./pb_data

# Production. Non-secret values may be flags; the secret comes from the
# environment or a protected secret file.
export LINELEDGER_ENV=production
export LINELEDGER_SMTP_USERNAME=mailer
export LINELEDGER_SMTP_PASSWORD_FILE=/run/secrets/smtp_password
export LINELEDGER_PB_SETTINGS_KEY='<32-character secret>'
lineledger ops bootstrap --dev=false --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
  --dir=/var/lib/lineledger/pb_data \
  --app-url=https://ledger.example.com \
  --sender-address=no-reply@example.com \
  --smtp-host=smtp.example.com \
  --smtp-port=587
```

There is deliberately no SMTP-password flag. The SMTP username comes from the
environment and the password comes from the environment or a protected secret
file. Credentials must not appear in process arguments, shell history, unit
files, or container commands.

## Environment variables

| Variable | Meaning |
|---|---|
| `LINELEDGER_ENV` | `local` (default) or `production`. |
| `LINELEDGER_TRUST_FORWARDED_FOR` | Defaults to false. Set true only behind a proxy that replaces the client address and keeps the PocketBase backend private. |
| `LINELEDGER_PUBLIC_URL` | Canonical origin, for example `https://ledger.example.com`. Production requires HTTPS, no path, no query, and no credentials. |
| `LINELEDGER_APP_NAME` | Native application name. |
| `LINELEDGER_MAIL_FROM_NAME` | Human sender name. |
| `LINELEDGER_MAIL_FROM_ADDRESS` | Bare sender email address. Required in production. |
| `LINELEDGER_SMTP_ENABLED` | Boolean. A non-empty `LINELEDGER_SMTP_HOST` infers `true` when unset. |
| `LINELEDGER_SMTP_HOST` | SMTP host. Required in production. |
| `LINELEDGER_SMTP_PORT` | SMTP port. Default `587`. |
| `LINELEDGER_SMTP_USERNAME` | SMTP username, if the relay requires auth. |
| `LINELEDGER_SMTP_PASSWORD_FILE` | Preferred credential source. Must be a regular file with no group/world write permission. Trailing CR/LF is stripped. |
| `LINELEDGER_SMTP_PASSWORD` | Direct environment credential. Mutually exclusive with the file. Prefer the file or a managed secret. |
| `LINELEDGER_SMTP_TLS` | `true` for implicit TLS (for example port 465); `false` uses STARTTLS when offered. |
| `LINELEDGER_SMTP_AUTH_METHOD` | `PLAIN` (default) or `LOGIN`. |
| `LINELEDGER_SMTP_LOCAL_NAME` | Optional EHLO/HELO name. |
| `LINELEDGER_SUPERUSER_IPS` | Optional comma/space-separated superuser IPs or CIDRs. Unset preserves the saved list in production. An empty value or `--superuser-ips=` clears it. `0.0.0.0/0` and `::/0` are rejected. |
| `LINELEDGER_SUPERUSER_MFA` | `auto` (default), `enabled`, or `disabled`. Production rejects `disabled`. |
| `LINELEDGER_REQUEST_LOG_MAX_DAYS` | Native request-log retention. Production requires at least one day. |

## Applied native settings

The bootstrap always sets:

- `Meta.AppURL`, `Meta.AppName`, `Meta.SenderName`, `Meta.SenderAddress`;
- `SMTP` from the configuration above;
- `RateLimits.Enabled = true` with the reviewed rule set;
- `TrustedProxy.Headers = ["X-Forwarded-For"]` and `UseLeftmostIP = false`;
- `Logs.MaxDays` and `Logs.LogIP = true`;
- `Batch.Enabled = false` (migration plan item 13).

The bootstrap sets `SuperuserIPs` when provided. Local bootstrap defaults to
loopback addresses.

### Superuser MFA

Pinned PocketBase v0.42.3 supports native superuser MFA through the
`_superusers` auth collection. Because PocketBase forces password auth and
disables OAuth2 for superusers, MFA requires password + email OTP. The
bootstrap sets:

- `PasswordAuth.Enabled = true`;
- `OAuth2.Enabled = false`;
- `OTP.Enabled = true`, `OTP.Duration = 300`, `OTP.Length = 8`;
- `MFA.Enabled = true`, `MFA.Duration = 300`, `MFA.Rule = ""`.

It requires native SMTP whenever it enables MFA. Local `auto` leaves an existing
MFA state untouched so running a local bootstrap cannot silently weaken a
production-shaped installation; use `--superuser-mfa=disabled` to turn it off
explicitly.

The native HTTP test exercises the real pinned model: password sign-in returns
`401` with an `mfaId`, a second-factor OTP plus that `mfaId` returns a token,
and the native `SuperuserIPs` middleware rejects an authenticated request from
outside the allowlist.

## Security invariants

- Secrets are read only from `LINELEDGER_SMTP_PASSWORD_FILE` or
  `LINELEDGER_SMTP_PASSWORD`. Supplying both fails.
- `Secret` redacts under `%v`, `%+v`, `%#v`, `String`, and `MarshalJSON`.
- Errors name configuration fields and environment variables, never values.
- Production requires HTTPS, explicit sender metadata, SMTP, MFA, log
  retention, and a 32-character settings encryption key.
- Production auto-MFA never falls back to password-only superuser access.
- Credentials are not accepted as CLI arguments.

## Tests

```sh
gofmt -l internal/ops
go test ./internal/ops -count=1
go vet ./internal/ops
```

The suite covers configuration fail-closed cases, secret redaction and file
permissions, idempotent apply, dry-run non-mutation, native persisted settings,
real superuser MFA/IP-allowlist HTTP behavior, CLI registration, and the Caddy
example. `TestCaddyfileExampleValidates` runs `caddy adapt --validate` when a
Caddy binary is installed and skips otherwise.

## Remaining work-item 15 scope

This package does not perform deployment or external changes. Still owned
outside this slice:

- applying the Caddy example on a real host, operator VPN configuration, and a
  deliberate SMTP failure/recovery drill;
- provisioning the PocketBase settings-encryption key and volume, plus the
  separate managed key for field-level application encryption;
- protected-file policy and Go-streamed reauthorized downloads for sensitive
  attachments, payroll, and backups (`internal/access`, `web/`);
- full fresh-VM install, restore, readiness, and release-evidence rehearsal
  (work item 16) and the cron production release gate.
