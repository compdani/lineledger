# Juniper Tally

Juniper Tally is an independently maintained, US-English double-entry accounting
app built with Go, PocketBase/SQLite, and Vue. One Go process serves the web
app and API and runs scheduled work and background jobs. Each organization has
its own books, chart of accounts, and team.

The PocketBase migration candidate runs locally. The
[release checklist](docs/pocketbase-parity-checklist.md) tracks staging
verification, production acceptance, and the first-company cutover.

## Run from source

Use the versions in [go.mod](go.mod) and [web/.nvmrc](web/.nvmrc). From the
repository root, build the app and initialize a fresh local data directory.

```sh
(cd web && npm ci && npm run build)
go build -o ./lineledger ./cmd/lineledger
./lineledger migrate up --dir=./pb_data
./lineledger ops bootstrap --app-url=http://127.0.0.1:8090 --dir=./pb_data
./lineledger serve --http=127.0.0.1:8090 --dir=./pb_data --webDir=web/dist
```

Open <http://127.0.0.1:8090/>. For staff sign-in, connect a local SMTP capture
server and create the first staff administrator using the
[local setup guide](cmd/lineledger/README.md#local-setup). Bank statement PDF
import requires Poppler's `pdftotext`, which is included in the container image.

## Run in Docker

The PocketBase Dockerfile embeds the Vue build. Build it from the repository
root and run it locally with a named volume.

```sh
docker build -f deploy/pocketbase/Dockerfile -t juniper-tally:local .
docker run --rm -p 127.0.0.1:8090:8090 \
  --mount type=volume,source=juniper-tally-data,target=/pb/pb_data \
  juniper-tally:local
```

## Deploy on Railway

Create one service from the repository root. Paste this into the service's
**Variables → RAW Editor** and replace the example values with your own.
[Railway Variables](https://docs.railway.com/variables)

```dotenv
RAILWAY_DOCKERFILE_PATH=/deploy/pocketbase/Dockerfile
RAILWAY_RUN_UID=0
PORT=8090
LINELEDGER_ENV=production
LINELEDGER_PUBLIC_URL=https://ledger.example.com
LINELEDGER_PB_SETTINGS_KEY=replace-with-a-generated-32-character-key
LINELEDGER_MAIL_FROM_ADDRESS=no-reply@example.com
LINELEDGER_SMTP_HOST=smtp.example.com
LINELEDGER_SMTP_PORT=587
LINELEDGER_SMTP_USERNAME=replace-with-your-smtp-username
LINELEDGER_SMTP_PASSWORD=replace-with-your-smtp-password
```

- Set `LINELEDGER_PUBLIC_URL` to your public HTTPS origin.
- To restrict native superusers by IP, optionally set `LINELEDGER_SUPERUSER_IPS`
  to comma-separated operator IPs or CIDRs. Omitting it preserves any saved
  list. To remove a saved restriction, run bootstrap with `--superuser-ips=`.
- Generate the settings key once with `openssl rand -base64 24`. Keep the same
  key across redeploys and with your backups. Store it and the SMTP password as
  Railway secrets.
- Use your provider's SMTP settings and verified sender address. Set
  `LINELEDGER_SMTP_TLS=true` for implicit TLS, commonly on port `465`. Railway
  allows outbound SMTP on Pro plans and above. [Railway email delivery](https://docs.railway.com/networking/outbound-networking#email-delivery)

Set the remaining options in the service's **Settings**.

| Setting | Value |
| --- | --- |
| Public domain target port | `8090` |
| Healthcheck path | `/api/lineledger/health/ready` |
| Volume mount path | `/pb/pb_data` for a new service |
| Custom Start Command | Leave blank. Clear any existing override. |

The image starts `/pb/pocketbase` and reads Railway's volume mount path. Keep
an existing volume attached at its current path. The first deployment still
requires operator bootstrap and first-admin provisioning. If you use the
`LINELEDGER_ADMIN_PASSWORD` variable to provision that account, supply it only
for that command. [Railway deployment guide](deploy/pocketbase/README.md#railway-single-container-deployment)

## Repository layout

| Path | Holds |
| --- | --- |
| `cmd/lineledger` | The server binary: `serve`, `migrate`, `ops` and admin commands |
| `internal/` | Go packages: ledger, access, auth, REST API, MCP, jobs, reporting, web handlers |
| `migrations/` | PocketBase schema migrations |
| `api/` | The OpenAPI contract embedded by the REST API |
| `web/` | The Vue app, built into `web/dist` and served by the binary |
| `deploy/pocketbase/` | Container image, entry point and compose file |
| `docs/` | Operator, API, MCP and migration guides |
| `migration/` | Parity manifest, checkers, oracles and evidence |
| `old/` | The original Laravel app, kept as the parity reference ([details](old/README.md)) |

## Project guides

- [Development and tests](cmd/lineledger/README.md)
- [Operator runbooks](docs/operator-runbooks.md)
- [QuickBooks opening balances and full-history import](docs/pocketbase-migration-plan.md#phase-5--import-and-reconcile-quickbooks)
- [REST API](docs/api-v1.md#pocketbase-candidate) and [MCP setup](docs/pocketbase-mcp.md)
- [Migration plan](docs/pocketbase-migration-plan.md) and [release checklist](docs/pocketbase-parity-checklist.md)

## License and attribution

Juniper Tally is a personal fork of LineLedger. See the
[project notice](NOTICE.md) for attribution and corresponding source, and the
[GNU Affero General Public License v3](LICENSE) for license and warranty terms.
