# Juniper Tally on PocketBase

Juniper Tally is a personal, independently maintained fork of LineLedger. See
the [project notice](../../NOTICE.md) for attribution and licensing.
The container is a migration candidate. Use a fresh PocketBase volume and
keep it on loopback for the initial operator setup.

## Contents

| File | Purpose |
|---|---|
| `Dockerfile` | Builds the PocketBase binary and Vue assets into a non-root runtime. |
| `compose.yaml` | Runs one instance with a named data volume and loopback publication. |
| `container-smoke.sh` | Verifies first boot, readiness, SPA deep links, staff API authentication, the embedded OpenAPI endpoint, fork branding and notices, and persistence on a disposable volume. |
| `Caddyfile` | Optional reverse proxy with a canonical HTTPS origin, strict SNI/host handling, operator-only paths, security headers, trusted client-IP forwarding, and credential-redacted access logs. |
| [Operator bootstrap](../../internal/ops/README.md) | API, CLI, environment variables, and tests. |

## 1. Build and local no-mail bootstrap

From the repository root:

```sh
docker compose -f deploy/pocketbase/compose.yaml up -d --build
./deploy/pocketbase/container-smoke.sh
```

The image and frontend source link use `JUNIPER_TALLY_SOURCE_URL` at build time.
For a release, set it to the corresponding source of the exact version being
distributed, including local changes. The default points to the development
repository. The [original source](https://github.com/lineledger/lineledger) is
listed separately for attribution.

The reference Compose file is a loopback development sample. It publishes
port 8090, keeps one persistent volume, and uses the embedded SPA. Keep the
vendor's first-superuser installer on the private operator network. Complete
native operator setup and app bootstrap explicitly before exposing an
instance. Staff login needs SMTP for its emailed code.

For a checkout build with and without local SMTP, follow the
[local setup](../../cmd/lineledger/README.md#local-setup). A source build
uses `--webDir=web/dist`; the production image embeds the actual build.

The `ops` command runs locally on the host through the CLI.

The public `/api/v1/openapi.json` endpoint serves the contract embedded at
build time and documents the v1 operations mounted in the current release.

The service prunes expired edit-lease rows on startup and daily at midnight
UTC. `EDIT_LOCKS_PRUNE_AFTER_DAYS` defaults to seven. To run the same sweep
manually, use `ops edit-locks-prune` with the installation's `--dir` and
`--encryptionEnv` arguments. The command prints the count removed.

## 2. Provision production secrets

The production bootstrap requires:

1. A canonical HTTPS origin.
2. An explicit sender address and SMTP relay.
3. Native superuser MFA, which needs SMTP for the OTP factor.
4. PocketBase settings encryption via `--encryptionEnv`. Payroll uses that key for employee tax IDs unless `LINELEDGER_PAYROLL_TAX_ID_KEY` supplies a separate 32-byte key.

The native superuser IP allowlist is optional. Set `LINELEDGER_SUPERUSER_IPS`
to operator source IPs or VPN CIDRs to configure it. Omitting it preserves any
saved list. Set it to an empty value or pass `ops bootstrap --superuser-ips=` to
clear a saved list.

Create the SMTP credential as a protected file. Do not put it in a command
argument, unit file, or shell history:

```sh
sudo install -d -m 0700 /run/secrets
sudo install -m 0400 /dev/stdin /run/secrets/lineledger-smtp-password <<'SMTP_SECRET'
replace-with-the-smtp-password
SMTP_SECRET
```

Create the 32-character PocketBase settings key with your secret manager. The
bootstrap rejects a missing key in production:

```sh
# Example only: generate once and store the result in the deployment secret
# manager. Never commit or log the value.
export LINELEDGER_PB_SETTINGS_KEY="$(openssl rand -base64 32 | cut -c1-32)"
```

`--encryptionEnv` names the variable; PocketBase reads the value itself. If the
key is lost, PocketBase cannot decrypt the stored settings. Use the same
`--encryptionEnv` and `--dir` values for the bootstrap command and the
subsequent `serve` process.

## 3. Production bootstrap

Use a fresh data volume for the first release. The host examples below use
`/var/lib/lineledger/pb_data`. The reference container uses
`/pb/pb_data` inside the image. On a container deployment
run the same commands with the image's binary, user and mounted volume, one
instance at a time. Supply the production environment privately to both
bootstrap and serve. The sample Compose file omits production secrets.

```sh
export LINELEDGER_ENV=production
export LINELEDGER_PUBLIC_URL=https://ledger.example.com
export LINELEDGER_MAIL_FROM_ADDRESS=no-reply@example.com
export LINELEDGER_SMTP_HOST=smtp.example.com
export LINELEDGER_SMTP_PORT=587
export LINELEDGER_SMTP_USERNAME=mailer
export LINELEDGER_SMTP_PASSWORD_FILE=/run/secrets/lineledger-smtp-password

/tmp/lineledger migrate up \
  --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
  --dir=/var/lib/lineledger/pb_data

/tmp/lineledger ops bootstrap --dev=false \
  --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
  --dir=/var/lib/lineledger/pb_data
```

After staging SMTP works, provision the first staff site admin once. This is
the app account used to sign in and accept terms, separate from the native
operator superuser at `/_/`.

```sh
/tmp/lineledger admin:provision --name="Site administrator" --email=admin@example.com \
  --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
  --dir=/var/lib/lineledger/pb_data < /run/secrets/lineledger-first-admin-password
```

Provide the initial password through a protected file or
`LINELEDGER_ADMIN_PASSWORD` from the secret manager. Keep the native
PocketBase superuser installer on the operator network and complete the
superuser account there.

Add non-secret overrides as flags when preferred. The command prints a
credential-free summary. Run the bootstrap while the PocketBase service is
stopped (one writable instance per installation), then start `serve` with the
same `--dir` and `--encryptionEnv`. `--dry-run` validates the real native
settings and `_superusers` models without writing:

```sh
/tmp/lineledger ops bootstrap --dev=false --dry-run \
  --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
  --dir=/var/lib/lineledger/pb_data
```

### Production guard rails

The bootstrap refuses to run in production when:

- the public URL is not HTTPS, has a path/query/credential, or is loopback;
- the sender address is missing, contains a display name, or has control
  characters;
- SMTP is not enabled or the relay host/port is invalid;
- an SMTP username has no credential, or a credential has no username;
- a supplied superuser allowlist is malformed or includes `0.0.0.0/0` or
  `::/0`;
- superuser MFA is disabled;
- request log retention is below one day;
- `--encryptionEnv` is unset, the named variable is missing, or the key is not
  exactly 32 characters.

Supplying both `LINELEDGER_SMTP_PASSWORD_FILE` and
`LINELEDGER_SMTP_PASSWORD` is rejected. A secret file must be regular and must
not be group- or world-writable (Docker/Kubernetes `0444` mounts are accepted).

### Staff password screening

Set `LINELEDGER_ENV=production` in the PocketBase process environment to enable
the default Have I Been Pwned range check for new staff passwords. The request
sends a five-character SHA-1 prefix and asks for padding. A provider error or a
three-second timeout allows the password to proceed through the rest of validation.
Set `PWNED_PASSWORDS_URL` to use a compatible provider, or set
`PWNED_PASSWORDS_ENABLED=false` to turn screening off. Local development and tests
default to screening off.

### Stripe Connect

Set `STRIPE_CLIENT_ID`, `STRIPE_SECRET` and `STRIPE_WEBHOOK_SECRET` in the
PocketBase `serve` process environment. For Compose, inject them through a
private deployment override or the deployment secret manager. All three are
required to offer portal payments. Hosted Checkout uses the platform's secret
key server-side and uses the company's connected account for the charge.
`STRIPE_KEY` is for the Laravel Payment Element.

Register `https://<canonical-origin>/stripe/connect/callback` as the OAuth
redirect URI and `https://<canonical-origin>/stripe/webhook` as a **connected
accounts** webhook. Subscribe to `payment_intent.succeeded`,
`checkout.session.completed`, `checkout.session.async_payment_succeeded` and
`account.application.deauthorized`. Use the signing secret for that endpoint.
The platform key and Connect client ID must be in the same Stripe mode. The
PocketBase App URL set during operator bootstrap supplies the origin for OAuth
and customer return links.

Use the owner-only Online payments panel in company settings to connect or
reconnect. A USD customer with open USD invoices can then pay in the portal.
In test mode, compare the connected account's paid Checkout Session, succeeded
PaymentIntent, settlement fee, posted customer receipt and two ledger entries.
Use the existing maintenance worker and SMTP transport for receipts and owner
notices. Refunds recorded in the ledger also require issuing the refund from
the connected account's Stripe Dashboard.

## 4. Serve directly with PocketBase

Juniper Tally serves Vue, public assets, and protected application downloads
through the PocketBase process. PocketBase can also terminate HTTPS directly
and manage certificates for a public DNS name. The reference Compose file is
a loopback HTTP example. The commands below use the direct host deployment.

1. Point the canonical hostname at the server and allow inbound TCP 80 and
   443 for certificate validation and web traffic. Run the binary as a
   dedicated non-root user with permission to bind those ports and write to
   its data directory.
2. Run production bootstrap with
   `LINELEDGER_TRUST_FORWARDED_FOR=false` (the default). Re-run bootstrap if
   switching an existing data directory from a reverse proxy, so the old
   forwarded-header setting is cleared. If using an allowlist, set it to the
   real operator source IPs or VPN ranges.
3. Start the service using the same data directory and encryption setting
   used during bootstrap:

   ```sh
   /tmp/lineledger serve ledger.example.com \
     --origins=https://ledger.example.com --dev=false \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY \
     --dir=/var/lib/lineledger/pb_data --webDir=/opt/juniper-tally/web/dist
   ```

   Place the built SPA at the path supplied to `--webDir`. A build that
   embeds the real SPA can omit that flag. Keep the data directory persistent
   for TLS renewal. Verify HTTPS from outside the host and run the health and
   access checks below. [PocketBase production deployment](https://pocketbase.io/docs/going-to-production/)

Native superuser MFA protects operator sign-in. A configured allowlist also
restricts superuser API use. When serving directly, the Dashboard page at `/_/` can
still load publicly. If you require the path itself to be private, enforce
that restriction at your network edge.

### Railway single-container deployment

Deploy one service from the [PocketBase Dockerfile](Dockerfile). It packages
the Go server, embedded Vue app, scheduler, and background workers together.
Railway terminates HTTPS for the public domain and forwards to PocketBase over
HTTP. [Railway Dockerfile builds](https://docs.railway.com/builds/dockerfiles) ·
[Railway public networking](https://docs.railway.com/networking/public-networking)

| Railway setting | Value |
|---|---|
| Source root directory | Repository root |
| `RAILWAY_DOCKERFILE_PATH` | `/deploy/pocketbase/Dockerfile` |
| Replicas | `1` |
| `PORT` and public domain target port | `8090` |
| Healthcheck path | `/api/lineledger/health/ready` |
| Persistent volume mount path | `/pb/pb_data` for a new Railway service |
| `RAILWAY_RUN_UID` | `0` for Railway's root-owned volume |
| Custom Start Command | Leave blank to use the image's entry point |

Create and attach the volume in Railway's dashboard before the first
deployment. Mount `/pb/pb_data` directly so `/pb/pocketbase` stays visible
from the image. The image uses Railway's `RAILWAY_VOLUME_MOUNT_PATH` at startup,
so an existing volume can stay at its current mount path. Pass the mounted path
as `--dir` when running operator commands. [Railway volumes](https://docs.railway.com/volumes) ·
[Railway healthchecks](https://docs.railway.com/deployments/healthchecks)

If the deployment repeatedly exits with `unable to open database file (14)`,
check the mount path and `--dir` first. The image runs as UID `10001` by default.
Railway mounts volumes as root, so set `RAILWAY_RUN_UID=0` in the app service's
Variables and redeploy with the same volume attached. [Railway volume permissions](https://docs.railway.com/volumes#permissions)

Use the [Railway Variables block](../../README.md#deploy-on-railway) for the
service's runtime and production bootstrap settings. Staff and operator email
codes require working SMTP. Railway currently allows outbound SMTP on Pro and
above.
[Railway outbound networking](https://docs.railway.com/networking/outbound-networking)

Run migration, bootstrap, and first-admin provisioning as runtime setup against
the mounted volume before starting `serve`. Railway attaches volumes at startup,
after its pre-deploy command has run. Use the same data directory and encryption
flag for each command. Clear any existing Railway Start Command override. The
image starts `/pb/pocketbase` on port `8090` and passes
`--encryptionEnv=LINELEDGER_PB_SETTINGS_KEY` itself. The
[first-deployment runbook](../../docs/operator-runbooks.md#first-deployment-on-railway)
includes the temporary Start Command for setup.
[Railway start commands](https://docs.railway.com/deployments/start-command)

Railway staging verification remains open. Rehearse setup on a fresh volume,
confirm data survives redeployment, and verify email and the operator IP
restriction through the Railway edge before opening access. Railway documents
`X-Real-IP` for the client address. The app's optional proxy setting currently
trusts `X-Forwarded-For`. Keep that setting off until the edge behavior and
operator access path have been verified. [Railway request headers](https://docs.railway.com/networking/public-networking/specs-and-limits)

### Optional Caddy reverse proxy

Copy `Caddyfile`, then replace:

- `{$LINELEDGER_PUBLIC_HOST:ledger.example.com}` with the production host;
- `203.0.113.0/24` and `2001:db8:ffff::/48` with the operator VPN egress ranges;
- `{$LINELEDGER_UPSTREAM:127.0.0.1:8090}` if PocketBase is not on loopback.

Set `LINELEDGER_TRUST_FORWARDED_FOR=true` during bootstrap only when all
requests reach PocketBase through an edge that replaces the forwarded client
address. Set `LINELEDGER_CADDY_LOG` to the approved log path. Keep the PocketBase serve
address on loopback (for example `--http=127.0.0.1:8090`) so the Caddy boundary
cannot be bypassed. The example:

- serves exactly one public host and enables strict SNI/host checking;
- returns `404` for `/_/*` and the named PocketBase superuser-only API surfaces
  from outside the operator network;
- overwrites `X-Forwarded-For` with the direct remote address so a client
  cannot spoof its operator position; PocketBase trusts only that header;
- sends HSTS and other security headers, removes PocketBase's wildcard CORS
  grants so the browser-facing API stays same-origin, and applies CSP to the
  SPA path only;
- deletes `Authorization`, `Proxy-Authorization`, `Cookie`, `Referer`, and
  API-key headers, and redacts query credentials/tokens from access logs;
- caps request bodies at 25 MB.

When configured, the native PocketBase `SuperuserIPs` allowlist applies to
every superuser-only API route, including collection
management routes that share the `/api/collections` prefix with staff/portal
auth. Caddy's path rule is defense in depth for the obvious operator surfaces.

If Caddy itself is behind another trusted load balancer, configure Caddy's
`trusted_proxies` for that balancer and make the balancer overwrite the client
address. Do not make PocketBase trust a header that an untrusted client can set.

Validate the example:

```sh
LINELEDGER_CADDY_LOG="$(mktemp "${TMPDIR:-/tmp}/lineledger-caddy.XXXXXX")" \
  caddy adapt --config deploy/pocketbase/Caddyfile --adapter caddyfile --validate
```

The repository test runs the same command when Caddy is installed and always
checks the required operator-boundary directives.

## 5. Verify before launch

```sh
go test ./internal/ops -count=1
go vet ./internal/ops
```

On the deployment host, also verify manually:

- `ops bootstrap --dry-run` succeeds with the production environment;
- `/api/health` and `/api/lineledger/health/ready` return success;
- if an allowlist is configured, native operator authentication and
  authenticated superuser requests from outside it return `403`;
- if the deployment hides the Dashboard path, verify that restriction;
- a superuser sign-in returns an MFA challenge and requires the OTP;
- the SMTP vendor's sandbox/test endpoint receives a message before using real
  recipients;
- access logs contain no `Authorization`, cookie, SMTP credential, OTP ID, MFA
  ID, or file token.

Do not enable the first production company until work item 16's fresh-VM
install, restore, identity, and mail-recovery rehearsal passes.

## Remaining deployment verification

Record the clean-host build and install, the deployed HTTPS and operator-network
boundary, real SMTP delivery and recovery, protected-file checks, and
timed restore with managed keys and off-host backups. The local example and
the automated tests exercise the implementation. Production acceptance
requires evidence from the actual deployment environment.

See the [release checklist](../../docs/pocketbase-parity-checklist.md)
for the scheduler gate, first-company rehearsal and approvals.
