# internal/web

`internal/web` is the LineLedger HTTP boundary that sits beside PocketBase's
native APIs. It owns:

- the application API prefix (`/api/lineledger`),
- fail-closed liveness and readiness handlers,
- PocketBase-aware readiness checks for the database and compiled migrations,
- authenticated manual journal routes that delegate mutations to the Go ledger service,
- a reusable strict SPA/static handler that accepts any `fs.FS`.

Authentication, accounting rules, the Vue build, and collection migrations live
in their respective packages.

## Routes

| Route | Purpose |
|---|---|
| `GET /api/lineledger/health/live` | Process liveness. No database, filesystem, mail, or other dependency is touched. |
| `GET /api/lineledger/health/ready` | Traffic readiness. Returns `200` only when every configured check passes; otherwise `503`. |

Health routes are anonymous. Journal routes use PocketBase's native staff token
and the live Accounting section policy.

### Chart of accounts

`GET /api/lineledger/companies/{slug}/accounts` returns the company's current
chart to staff with Accounting access. Each record includes public account
and parent IDs, account type and subtype, active and system flags, current
balance in cents, and the last update timestamp. A parent ID of zero means the
account is at the root. Soft-deleted accounts are excluded.

The page order is ascending public ID. Use `limit` (1–100) and pass the returned
`next_after` value as the next page's `after` cursor.

Send `POST` to the same path to create an account, or `PUT /{id}` relative to
that path to replace its editable fields. Send `code`, `name`, `subtype`,
`description`, `parent_id`, and `active`. The service derives the type and
normal side from the subtype. Include the account's returned `updated` value
as `expected_updated` on edits. A stale edit or duplicate code returns `409`.
System flags and balances are maintained by the server.

### Ledger trial balance

`GET /api/lineledger/companies/{slug}/ledger/trial-balance?as_of=YYYY-MM-DD`
returns cumulative posted debit and credit balances through the given date,
with exact cent totals. Staff need the Reports section. This ledger check
includes all earlier posted activity.

`GET /api/lineledger/companies/{slug}/reports/trial-balance?as_of=YYYY-MM-DD`
uses the company's fiscal-year start. Income and expense rows show the
current fiscal year, and prior-year profit or loss rolls into the designated
retained earnings account when one exists. Both routes require Reports access.

### Manual journals

The route prefix is `/api/lineledger/companies/{slug}/journal-entries`. Journal and
account IDs in these routes are numeric public IDs. Draft creation and edits
accept `date`, `entry_no`, `memo`, and `lines`. Each line uses `account_id`,
`debit_cents`, `credit_cents`, and optional `memo`. Send integer cent amounts.
Drafts can be saved while unbalanced. Posting and edits to posted journals
require debits and credits to balance exactly.

| Method and suffix | Behavior |
|---|---|
| `GET /` | Return headers ordered by descending public ID. Use `limit` (1–100) and the returned `next_before` value as the `before` cursor. |
| `GET /{id}` | Return the current journal revision and ordered lines. |
| `POST /` | Create a draft. Omit `entry_no` to allocate a journal number. |
| `PATCH /{id}` | Replace an editable journal's header and lines using its current `revision`. |
| `POST /{id}/actions/post` | Post a draft using its current `revision`. |
| `POST /{id}/actions/reverse` | Create a linked reversing draft using the original journal's current `revision` and an optional reversal `date`. |
| `POST /{id}/actions/void` | Void a posted journal and post its reversal using the original journal's current `revision` and an optional reversal `date`. |

Use a separate `Idempotency-Key` for each intended mutation. Retry the same
payload with the same key to recover the committed result. The response includes
`replayed` on a retry. A stale revision or changed payload returns `409`.
Locked periods return `423`. A warning requires resubmission with
`confirm_warnings: true` before posting can proceed.

### Staff workspace, search and reminders

`GET /api/lineledger/companies/{slug}/dashboard` returns the staff dashboard
widgets. The route itself is ungated like Laravel's dashboard, but each widget
is filtered by live section access: cash balances need Banking, AR needs
Customers, AP needs Vendors, and the profit summary needs Reports. The figures
come from the existing `internal/reporting` builders rather than new accounting
math. `POST .../dashboard/actions/dismiss-import-banner` records the per-company
QuickBooks banner dismissal in `companies.settings`.

`GET .../navigation` returns the section-gated navigation groups in Laravel's
order. `GET .../search?q=` searches invoices, credit memos, bills, bill payments,
receipts, cheques, deposits, journal entries, contacts, accounts and items, five
rows per group, scoped to the route company with soft-deleted rows excluded.

`GET .../reminders` lists the single current reminder tier for each open invoice
that is not already present in the durable `ll_outbox` history. `POST
.../reminders/{invoice}/send` enqueues the existing `invoice.reminder` outbox
intent, `POST .../reminders/{invoice}/snooze` sets `reminders_muted`, and `POST
.../reminders/contacts/{contact}/disable` clears the customer's reminder
consent. All reminder routes require Customers access.

### Customer payment portal

`GET /api/lineledger/portal/customer/{slug}/invoices` returns the signed-in
portal contact's open and paid invoices, each with its exact `balance_cents`
(`total - paid - reconciled`), plus the customer, company and open total due.
`GET .../invoices/{id}` returns the invoice lines, totals, balance, customer PO
and the company's payment instructions. `GET .../statement?start=&end=` returns
the AR activity statement for the date range, defaulting to 1 January of the
company's current year through today. Draft and voided invoices, another
contact's invoice and another company's portal all return `404`.

`GET .../invoices/{id}/pdf` streams the staff invoice layout inline and
`GET .../statement/pdf` downloads the staff activity-statement layout, both
through loaders scoped to the signed-in portal contact. Deactivating the contact
stops the next portal request even while its session token remains valid;
revoking the last active link rotates the token so the next request is `401`.

Staff with Customers access manage enrollment at
`GET/POST/DELETE /api/lineledger/companies/{slug}/contacts/{id}/portal` (status,
invite, revoke). The invitation email uses PocketBase's mail path and points at
the portal sign-in page; no magic-link token is minted. Sending an invoice
(`POST .../invoices/{id}/actions/send-portal`) or statement
(`POST .../customers/{id}/statement/email`) prepares the eligible customer's
portal identity, emails the portal deep link and attaches the PDF. Callback
recipients and messages are validated.

The portal enables Pay now for a configured Stripe connection and an eligible
USD balance. The authenticated `POST /pay/{slug}/pay` derives the amount from
the customer's invoices and opens hosted Checkout. Owners can Connect or
Disconnect in company settings. The browser OAuth callback returns at
`/stripe/connect/callback` and completes using its staff bearer session.
`POST /stripe/webhook` verifies a signed body and commits an ingress record
and job before responding. The worker checks the connected account, Checkout
Session and PaymentIntent before posting.

### Reserved PocketBase namespaces

The application prefix is deliberately disjoint from PocketBase's reserved
routes (`/api/collections`, `/api/files`, `/api/health`, and the operator
dashboard under `/_/`). The SPA handler additionally refuses to serve HTML for
any path under `/api` or `/_`, even if a matching file exists in the build
output.

## Health semantics

- Liveness is `200 {"status":"ok","version":"..."}` whenever the process can
  answer HTTP.
- Readiness is fail-closed. An empty check list, a check with no implementation,
  a check error, or an expired probe deadline returns
  `503 {"status":"not_ready",...}`.
- Check errors are not returned to callers. Only check names and `ok`/`failed`
  states are exposed. Runtime logs and the check implementations own detail.
- Each probe has a two-second context deadline. Checks must honour the supplied
  context.

`PocketBaseReadinessChecks` currently checks:

1. `database`: a parameter-free `SELECT 1` against PocketBase's data DB.
2. `schema`: at least one application migration is compiled into the binary and
   every registered application migration appears in PocketBase's `_migrations`
   history.

The schema check returns `503` when no application migrations are compiled in
or a compiled migration is missing from the applied history. The executable
also supplies `DataVersionCheck`, which requires the expected enabled
`data_version` marker in `site_settings`. The marker is seeded by the
identity migration. See [the command README](../../cmd/lineledger/README.md).

## SPA/static policy

`NewSPAHandler(fsys)` validates that `fsys` contains a root `index.html` and
returns an `http.Handler`. `RegisterSPA` mounts it as the router's `GET`
catch-all after native routes are registered. Go's `ServeMux` picks the more
specific native route first.

| Request | Result |
|---|---|
| Existing file | Served with range/HEAD support. `/assets/*` gets one-year immutable caching; other files get a one-hour public cache. |
| `/` or an extensionless unknown path | Root `index.html`, `Cache-Control: no-cache`. |
| `/index.html` | `301` to `/` (query string preserved). |
| `/api` or `/api/...` | PocketBase-style JSON `404`; never the SPA shell. |
| `/_` or `/_/...` | Plain `404`; never the SPA shell. |
| `/assets/*`, `/static/*`, `/fonts/*` | Missing files are hard `404`s; never the SPA shell. |
| Any path whose final segment has an extension, or any dot-prefixed segment | Missing files are hard `404`s. |
| Non-GET/HEAD | The standalone handler returns `405` with `Allow: GET, HEAD`. The mounted GET route leaves other methods to PocketBase. |
| Path containing `..`, NUL, or an invalid `fs.FS` path | Rejected. Rooted cleaning cannot escape the supplied filesystem. |

The handler works with `fstest.MapFS`, `embed.FS`, `os.DirFS`, or a sub-FS. It
does not require PocketBase, but `RegisterSPA` wraps it in PocketBase's router
when used by the application.

### Vue build and embedded assets

Vite emits `web/dist`. A checkout build uses that directory via
`--webDir=web/dist`, so rebuilding the Vue workspace updates the files served
by a local Go process. The [production Dockerfile](../../deploy/pocketbase/Dockerfile)
copies the Vite output into the `internal/webassets/dist` embed directory before
compiling. The normal `serve` command then uses embedded assets. The
checked-in embed directory contains a placeholder for Go-only builds.

An explicit nonexistent `--webDir` disables SPA serving. See the
[local setup](../../cmd/lineledger/README.md#local-setup) for commands.

## Tests

```sh
go test ./internal/web -count=1
gofmt -l internal/web
go vet ./internal/web
```

The suite uses synthetic `fstest.MapFS` fixtures for the SPA policy and a
disposable `tests.NewTestApp()` in the routing integration test. The
integration test proves that app routes and the catch-all do not shadow native
`/api/health` or `/api/collections` routes.
