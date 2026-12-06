# PocketBase release evidence

This is an implementation evidence log. Entries are snapshots from the
indicated development phase and can name superseded requirements, source files
or commands. See the [current status, decisions and gates](../docs/pocketbase-parity-checklist.md)
for release planning and the [operator runbooks](../docs/operator-runbooks.md)
for current procedures.


This register defines the release checks from work item 03 of the [migration plan](../docs/pocketbase-migration-plan.md). Operations records the exact release image digest and configuration revision with each rehearsal. Use synthetic fixtures for automated runs. Keep actual QuickBooks source files and financial evidence in restricted storage and record only their evidence references here.

## US-only scope change

Owner decision 2026-11-27: US-only scope; preserved on branch pocketbase-ca-uk.

- Removed Canadian statutory payroll calculations and verification, Canadian payroll remittances, year-end slips and Record of Employment routes, reports and export tooling. The default calculator withholds zero and posts net pay as gross pay less explicit deductions.
- Preserved employee profiles, encrypted employee tax IDs, earnings, deductions, recurring items, pay runs, YTD, accruals, posting accounts and payroll checks.
- Removed Canadian GIFI, CCA and statutory tax reporting, Canadian official donation receipts and charity reporting, and UK VAT and statutory accounts from the report catalog. US 1099, generic sales tax and foreign currencies remain in scope.
- Removed French UI, language switching, document locale settings and retired help pages. Deleted migrations 1795700116, 1795700117 and 1795700118 and removed country-specific fields from the shared migrations.
- Retired 38 parity rows with owner approval. The required fixture set uses `mixed-currency-us`, `us-payroll` and `us-1099` for these areas.

The dated implementation evidence below records the previous scope. US payroll withholding, FICA and W-2 follow parity.

## Phase 0 evidence

Work item 00 has a [scope manifest](parity-manifest.yaml) with 675 rows and 663 release-blocking rows. The source and structure check passes with `python3 migration/check_parity_manifest.py`. The same command with `--release` fails while implementation tests, fixture availability, and approvals are still pending.

Work item 01 has [seven executable Laravel reference snapshots](oracles/README.md). They cover QuickBooks opening balances, Journal CSV and IIF replay and reconstruction, independent open invoices and bills, a 2,001-transaction smoke test, and a representative ledger. The reconstruction snapshots cover first-file preview, all seven supported document types, oldest-first applications, control reconciliation, duplicate replay, rollback, re-import and both book-lock choices. The targeted SQLite suite passes with 104 tests and 580 assertions. [The oracle README](oracles/README.md) lists the remaining financial fixture and frontend coverage.

Work item 02 has a [disposable PocketBase proof suite](../internal/pbproof/README.md) for native auth, protected-file access, tenant rules and ledger transaction behavior. The suite passes on the pinned Go and PocketBase versions. The backend auth tests in work item 12 now exercise the single-use OTP/MFA reservation. The race-detector run reported a separate PocketBase cron cleanup race. Track that finding through the platform readiness gate and repeat the check on any PocketBase version change.

## Phase 1 evidence

The [Go executable](../cmd/lineledger/README.md) registers the identity and access migrations and native auth hooks. A fresh local startup applied the four migrations and passed the collection policy, database, schema and data-version checks. Changing the data-version marker returned `503` in the readiness test. Static assets are confined to the configured build directory. Integration tests cover concurrency and single-use sign-in for staff and both portals, verification, password reset and email change.

The [access policy](../internal/access/README.md) is wired into the executable. It validates the collection manifest at startup, exposes `/api/lineledger/me` for staff and both portal audiences, keeps the sensitive base collections locked, and checks live ownership and tenant access inside native preference write transactions. A fresh executable returned `401` for anonymous `/me`. Tenant reference projections, attachment rules and non-interactive authenticators remain tied to their later schemas and integrations.

The Vue auth slice is built from `web/` and served by the Go executable through `--webDir`. Vue uses native PocketBase sign-in and recovery calls, with `/me` revalidation on protected navigation and separate staff and portal sessions. CI installs from the lockfile on Node 24.22.1 and runs the web tests and build. A disposable HTTP run served the login, company picker, both portals and all three email confirmation routes with the built assets. Staff with outstanding legal documents now see `/legal/accept` before the workspace. The endpoint records only the current displayed versions in a transaction and leaves an existing acceptance intact on retry. Browser journeys, embedded assets and company onboarding remain pending.

Before relying on the new legal flow in production, confirm the approved in-app documents and identifiers. The implementation preserves the Laravel policy identifiers (`2026-07-28`) and regional marketing links. The linked pages currently show August 15, 2026 revisions and describe their scope as the marketing sites. [Terms](https://lineledger.ca/terms), [Privacy](https://lineledger.ca/privacy)

The [operator bootstrap](../deploy/pocketbase/README.md) is wired into `lineledger ops bootstrap`. Disposable CLI dry-run and apply checks passed, along with race-enabled tests for the command and operator packages. Settings and superuser MFA policy are written in one transaction. Production configuration requires settings encryption and disables debug logging. Real SMTP, the deployed proxy and operator network, site-admin provisioning, and fresh-VM restore are still unverified.

## Review remediation

The review's authentication and schema findings were addressed through fragment-based staff email links, OTP-only portal verification, removal of the default avatar field, closed-signup audit logging, transactional legal acceptance, staff password length and complexity, idempotent contact enrollment and invitation handling, direct account deactivation revocation, tested schema rollback and strict data-version readiness. Portal OTP completion now runs its native verification writes and authorization read in one transaction after reserving the code. Go CI runs tests with the race detector. Laravel CI checks registered web route methods and paths against the manifest.

HTTP-only test harnesses omit the wall-clock scheduler. The Go executable mitigates F-09 locally through the managed clock described below. Phase 1 readiness still tracks the upstream correction. Production compromised-password screening and the remaining QuickBooks comparison cases are tracked in the integration and importer work.

Post-fix verification passed for `go vet`, the five Go packages with `-race`, the Laravel runtime route audit, and the targeted SQLite suite with 104 tests and 580 assertions. The two reconstruction snapshots and the large-import snapshot also matched on disposable MySQL 8.4.

## Phase 2 schema and money foundation

The table map covers 158 source tables and 144 Eloquent models. The first field contract covers all 64 source columns in accounts, journal entries, and journal lines. It specifies relation targets, source nullability, exact cent and FX storage, lookup and uniqueness indexes, and a tenant relation derived from the journal header. These are design requirements for subsequent PocketBase migrations.

The catalog check applied the Laravel migrations to in-memory SQLite and verified table coverage, posting column coverage, and posting nullability. CI runs the structural check and the live catalog check. To reproduce with Laravel dependencies installed:

```sh
APP_ENV=testing php migration/oracles/bin/schema-catalog.php > /tmp/lineledger-schema-catalog.json
python3 migration/check_schema_map.py --catalog /tmp/lineledger-schema-catalog.json
```

The Go ledger tests exercise safe-integer boundaries at JSON and PocketBase record conversion, checked addition, exact fixed-point multiplication and division with explicit rounding, and calendar-date validation.

## Phase 2 manual posting slice

The fifth application migration adds locked accounts, journals, lines, public ID sequences, command results, and outbox collections. Schema tests cover validation, indexes, locked API rules, and a fresh install and down/up round trip. The existing readiness marker stays at data version 1 for this additive migration. The compiled migration history check requires migration 0005.

The journal command path reauthorizes inside the PocketBase transaction, validates dates and revisions, and coordinates balance changes, audit and outbox writes. Drafts can be saved and edited while unbalanced. Attempts to post an unbalanced draft or make an already-posted entry unbalanced leave the ledger and revision intact. The integration suite covers concurrent duplicate posting, changed-payload conflicts, scoped accounts and journals, period lock boundaries, linked draft reversals, immediate void reversals, and atomic rollback when outbox creation fails. The authenticated HTTP test covers draft creation, posting and replay, posted detail, and live membership revocation.

Generated void reversals currently use the company journal sequence. The compatibility work still needs to decide how to retain Laravel's `REV-` numbering within the entry-number limit. Draft deletion, control-account contact validation, and source-linked edits remain open.

Full Go tests, `go vet ./...`, focused race-enabled tests across ledger, web, migrations, access, and the executable package, and both schema and parity checks passed locally. A built binary on a fresh temporary data directory returned `200` for readiness and `401` for anonymous journal access. Worker dispatch, server-driven fiscal and reconciliation warnings and overrides, FX and dependent document workflows, and both QuickBooks parity comparisons remain open.

## Phase 2 audit, chart, and ledger trial balance

Migration 0006 extends the locked audit collection with a canonical versioned hash envelope and per-company sequencing. It backfills development audit events in order and applies SQLite insert, update, and delete guards. Tests cover rollback, per-company sequence isolation, upgrade and tamper or gap detection. Off-database chain checkpoints and tenant archive and purge remain open.

The chart create and edit API enforces same-company hierarchy, guards type changes and stale edits, and records the mutation in the journal audit chain. The authenticated fresh-database test creates two accounts, updates one, posts and retries a journal, and reads 1,050 debit and credit cents in both trial balance views. It verifies the resulting five-row chain, account pagination and tenant isolation, and live revocation. The fiscal view resets income and expense balances at the company's fiscal year boundary and rolls prior profit or loss into retained earnings. The cumulative ledger check remains available.

Full Go tests, `go vet ./...`, and race checks for the audit, ledger, web, and migration packages passed locally. The built binary applied all six migrations to an empty temporary directory. A second migration run reported no changes. The operator command test verifies a seeded chain and rejects an unknown company.

Fiscal trial balance tests reproduce the Laravel scenarios for a non-January fiscal year, prior earnings with no direct activity on the retained earnings account, and an overdrawn bank balance. They also cover leap-day cutoffs, prior losses, an absent retained earnings account, and preservation of the cumulative view. The staff API currently requires an explicit `as_of` date. The Laravel UI defaults it to the company's current date.

The local `ops ledger-check` command reports posted journal, reference, and account balance defects in one tenant snapshot. Tests cover a healthy ledger, posted voids and unbalanced drafts, invalid and cross-company references, mismatched header and line fields, and incorrect or overflowing balances. The command test verifies that an inconsistent cache produces a nonzero exit result and leaves the stored value intact. Audit-chain verification remains a separate command.

## QuickBooks onboarding, background worker, and Phase 3 core business modules

The [QuickBooks parity manifest](quickbooks-parity.yaml) records **64 verified cases out of 65** (leaving only `reconciliation.first_company_rehearsal`, pending real production company exports). All **seven of seven** Laravel golden oracle snapshots (`quickbooks-opening-balance.json`, `quickbooks-full-history-journal-csv.json`, `quickbooks-full-history-iif.json`, `quickbooks-full-history-reconstruction.json`, `quickbooks-full-history-iif-reconstruction.json`, the 2,001-transaction `quickbooks-large-import.json`, and the 3-year multi-document `representative-ledger.json`) match in Go to the cent with `ledger.CheckIntegrity` and `audit.Verify` passing under `-race`.

- **Migrations `0007`–`0011` (`migrations/`)**: fresh install, idempotent re-run, and full rollback round trips pass under `-race`, and every non-system collection is locked (`nil` API rules) and manifested in `internal/access/manifest.go`:
  - `0007`: `data_migration_runs`, `ll_quickbooks_uploads` (`Protected: true`)
  - `0008`: 21 sub-ledger collections (contacts, item categories, items, invoices/lines, credit memos/lines, customer receipts/applications, bills/lines, bill payments/applications, deposits/lines, cheques/lines with non-unique cheque numbers, stock adjustments/lines, asset categories, assets) and `journal_lines.contact`
  - `0009`: `ll_jobs` durable fenced job queue + `data_migration_runs.fencing_token`
  - `0010`: `stock_layers`, `stock_movements`, `companies.inventory_costing_method`, `stock_adjustments.status` & `voided_at`
  - `0011`: `cca_pools`, `tax_agencies`, `tax_codes`, `tax_returns`, `asset_categories.cca_class`, `employee_payroll_profiles`, `pay_runs`, `pay_run_items`
- **QuickBooks parsers, importers, replay, reconstruction & fenced worker (`internal/quickbooks`, `internal/ledger/quickbooks_*.go`, `internal/web/quickbooks_*.go`)**: verified Go parsers and importers reproduce all six QuickBooks golden snapshots to the cent, including 7 reconstructed document types, oldest-first FIFO applications, control-contact backfill, repeat-safe rollback, byte-for-byte SHA-256 large-import worker replay (`4,402` lines, `249,131,400¢`), and rollback fencing.
- **Phase 3 backend services & authenticated HTTP APIs (`internal/ledger/`, `internal/payroll/`, `internal/web/`, mounted in `cmd/lineledger/main.go`)**:
  - **Work Item 30 — Contacts Master Data** (`contacts.go`): role-gated (`customers`/`vendors`/`employees`) CRUD, search/filter/cursor pagination, optimistic concurrency (`expected_updated`), and atomic `MergeContact` repointing all same-company sub-ledger and journal references.
  - **Work Item 31 — Chart of Accounts, Manual Journals & Trial Balance**: chart hierarchy CRUD + standalone QuickBooks Chart CSV import, draft/post/void/reverse journals with `Idempotency-Key`, and fiscal/cumulative trial balance.
  - **Work Item 32 — Inventory Foundations** (`inventory.go`): item categories & catalog CRUD, 4-decimal fixed-point quantities, FIFO and Weighted Average costing layers, stock adjustment post/void (preventing void of already-consumed inbound layers), and inventory valuation reconciliation.
  - **Work Items 33, 34 & 39 — Sales/AR, Purchasing/AP & Aging** (`sales_ar.go`, `purchasing_ap.go`, `aging.go`, `subledger_docs.go`): invoices, credit memos, customer receipts with multi-invoice applications, bills, bill payments with multi-bill applications, and as-of AR/AP aging buckets matching `representative-ledger.json` to the cent.
  - **Work Items 35, 36 & 39 — Banking, Fixed Assets & Financial Statements** (`banking.go`, `assets.go`, `reports.go`, `banking_assets_reports.go`): signed deposits, repeated-number cheques, running-balance account register, fixed asset register, idempotent monthly book depreciation, asset disposal gain/loss, Profit & Loss, and balanced Balance Sheet.
  - **Work Item 37 — Canadian Payroll Engine & Pay Runs** (`internal/payroll/constants_data.json`, `engine.go`, `internal/ledger/payroll.go`, `internal/web/payroll.go`): verbatim Laravel 2025/2026 federal & 13-province/territory tax tables (`math/big` rational CPP/CPP2, QPP/QPP2, EI/reduced QC EI, QPIP, federal/provincial/QC income tax, ON surtax + health premium, BC Factor S, YT income-tested BPA, 16.5% QC abatement, YTD caps, status-Indian exemption, unloaded-year refusal), AES-256-GCM SIN encryption (never returned in API responses), and pay run calculate/post/void.
  - **Work Items 38 & 40 — Sales Tax Returns, CCA Schedule & Customer/Employee Portals** (`tax.go`, `tax_portal.go`): tax agencies & codes, tax return prepare/file/void with `EnsureTaxPeriodNotFiled` period lock, CRA T2125 Area A CCA schedule with half-year rule, and audience-scoped self-service endpoints (`/api/lineledger/portal/customer/{slug}/invoices`, `/api/lineledger/portal/employee/{slug}/pay-stubs`, excluding drafts/voids and SINs).
- **Phase 3 Vue 3 workspace & portals (`web/`)**: complete bilingual EN/FR SPA (`1,143` keys per locale with zero parity gaps) covering `QuickBooksImportView`, `ChartOfAccountsView` (including standalone CSV import), `JournalEntriesView`, `TrialBalanceView`, `ContactsView`, `InventoryView`, `InvoicesView`, `BillsView`, `AgingReportView`, `BankingView`, `FixedAssetsView`, `FinancialStatementsView`, `PayrollView`, `TaxReturnsView` (returns, agencies/codes, CCA schedule), and `PortalView` (customer invoices & employee pay stubs).
- **Verification**: `gofmt` clean, `go vet ./...` clean, `go build ./cmd/lineledger` clean, `-race -count=1` passing across `cmd/lineledger`, `migrations`, `internal/access`, `internal/payroll`, `internal/quickbooks`, `internal/web`, `internal/web/postingtest`, and `internal/ledger`, `python3 migration/check_parity_manifest.py` passing (`675 / 675`), and `cd web && npm test && npm run build` passing (**30 test files / 215 tests**, `vue-tsc`, and production Vite bundle).

Remaining QuickBooks parity work before launch: the first-company rehearsal with real QuickBooks exports (`reconciliation.first_company_rehearsal`). Next migration phase: **Phase 4** (API v1 compatibility adapter, MCP servers + OAuth, durable cron schedules, and external provider integrations).

## Phase 4 foundation and fork identity

The PocketBase executable registers tenant API key management and v1 CRUD
for accounts, asset categories, tax agencies, tax codes, journals, payment terms,
payment methods, customers, vendors and employees. These resources share v1
authentication and the request limiter. Focused tests cover live expiry and
revocation, scoped public IDs, one-time plaintext issuance and machine actor
audit.

Tax agencies use the legacy payable-account field name and stable public IDs.
Tests through the production router cover tenant scope, tax-domain grants,
filters, pagination, and conflicts on deletion when tax codes or returns
reference the agency. A duplicate name within a company also fails validation
to preserve the native unique index.
The shared machine-route accounting section gate remains a difference from
Laravel, which gates by API-key ability.

Migration 0020 adds the tax-code sales/purchase applicability state,
nullable agency, and exact five-decimal percentage storage. The v1 adapter
uses native validation and preserves three-decimal basis-point values. The
upgrade backfills existing codes as applicable to both sales and purchases.
Rollback refuses to discard values the earlier schema cannot represent.
The staff tax-code editor still accepts up to four decimal places.

Migration 0019 adds locked payment terms. The v1 API supports zero-day
terms, settings-domain scopes, search, and sorting. Deletion uses native
PocketBase cleanup for optional references within the same company and
refuses required or cross-company references. The existing ledger
documents do not yet reference payment terms. Contact defaults are supported.
The native read projection for payment terms remains open.

Migration 0021 adds locked payment methods and optional links from bill
payments and customer receipts. The v1 adapter supports settings-domain scopes,
search, sorting and active, cheque and card flags. Deleting a method clears
same-company links without changing either payment amount. The delete checks
refuse required and cross-company references. The receipt and bill-payment
write forms do not yet set these links. The native payment-method read
projection remains open.

Migration 0026 adds contact account numbers, email preferences and optional
default terms, tax-code and account relations. The three v1 contact resources
share stable public IDs and keep the roles on one row. Writes preserve other
role flags, and a soft delete preserves the row for existing ledger references.
Each route uses its own section and API-key scope.

Migration 0024 adds the optional account default tax code. REST v1 returns
the tenant's tax-code public ID, preserves the value on omission, and clears
it on null, a blank string, or deletion of the referenced code. Unknown and
cross-company IDs are rejected before the account write. Tests cover rollback
and the machine edit-lease guard. The Vue account form does not set this field.

The v1 journal adapter supports tenant-scoped list and detail reads,
draft creation and editing, atomic default posting, posted edits, draft
deletion, and reversal of manual posted entries. Machine writes check staff
edit leases after resolving the tenant's journal. A production-router
regression rejects the posted outbox write and verifies that the journal,
account balance and audit rows roll back, then retries with the same
idempotency key. Migration 0022 adds tenant-scoped tax-code tags on journal
lines. Tags leave posting amounts unchanged and are preserved on reversal.
REST v1 tax-code deletion clears optional references through PocketBase and
preserves journal lines and balances. Deletion refuses required or
cross-company references. The Go adapter also rejects
dual-sided lines and direct voiding of source-linked posted journals.

Migration 0023 adds locked bank reconciliations, the journal-line relation,
and a unique constraint for one open reconciliation per bank account.
REST v1 supports starting, marking lines, completing, cancelling and undoing
the latest reconciliation. Tests cover exact cents, cross-tenant scoping,
foreign-currency adjustments and rollback. Completed reconciliations block
changes to their marked journal lines. The shared subledger void path also
checks that lock. A regression verifies the balance stays unchanged when
voiding a reconciled deposit and the void succeeds after undoing the
reconciliation. The API leaves `completed_by_user_id` null because staff
records do not have numeric public IDs.

The staff Banking workspace links to reconciliation setup, history and
detail. The Vue screens support account switching, statement adjustments,
marking individual or all lines, completing a balanced statement, cancelling
and undoing the latest reconciliation. Both screens use the authenticated
company routes. Subledger reversal entries now link back to the original
journal, so the workspace can hide unsettled void pairs. Attachments, exports,
and saved account preferences remain open.

The bank-statement parser covers mapped CSV and OFX, QFX and QuickBooks
QBO bank feeds. Synthetic fixtures verify exact cents, date and sign rules,
closing balances, mapping diagnostics and stable transaction fingerprints.
Migration 0030 adds locked PocketBase collections for mapping profiles,
staged imports and parsed lines. The ledger service selects an explicit,
saved or detected mapping, stores the preview without posting and detects
overlaps with committed statements for the same bank account. Tests cover
remapping against the original file hash, idempotent retries, live
authorization and rollback on a failed line or audit write.

The staff Banking API under `/api/lineledger/companies/{slug}/bank-statement-imports`
supports listing, staging, mapping, and matching. Upload and mapping requests
send a multipart `file` and a JSON `options` field. Remapping resends the same
file bytes. `GET /{id}/matches` previews matches without writes. `POST /{id}/matches`
persists the verdicts, marks the import ready, and adds an audit event without
posting or opening a reconciliation. Staff can upload, map and review
matches in the Vue Banking workspace. Matching uses each bank account's
currency and excludes previously reconciled and committed lines. Migration
0034 adds locked company-wide bank rules. The staff API can save, list and
delete rules and create a merchant-key rule from a statement line. The
matcher applies enabled rules before local transaction history while preserving
staff selections. Payee tax defaults apply only to outflows. Regex rules use
Go RE2, which excludes backreferences and look-around. Staff can manage rules
from Banking or create a merchant-key rule from a statement line. Both Vue
screens use Banking-authorized picker options that omit chart balances and
private contact details. Staff can upload and remap first-sheet OOXML XLSX
statements using the CSV mapping workflow. The parser caps decompression and
keeps dates and cent amounts exact in verified fixtures. Legacy binary XLS,
password-protected workbooks and PDF parsing remain open, along with raw
file storage, payable and transfer suggestions, and staged posting.

Staff can confirm selected existing journal matches and commit a ready import
to an in-progress reconciliation. Commit revalidates matches in its write
transaction, marks the eligible journal lines, and supports idempotent retries.
An operator can leave unresolved suggestions for review. Confirmed-match
commit creates no postings. The reconciliation still requires the normal
balance check and completion action. After commit, the staff API can record
an unresolved statement line as a balanced direct journal. It posts inflows
and untaxed outflows without a payee, retains foreign amounts at the stored
rate, enforces accounting periods and prevents duplicate posting on retry.
The Vue screens now confirm saved matches, commit imports, redirect the
legacy import URL and record eligible committed lines. Unchanged retries
reuse their idempotency key. The reconciliation link leads to the selected
bank account's working session. The staff API can apply a committed outflow
to one home-currency bill or to explicit allocations across several bills.
The same transaction rechecks live open balances, posts the payment, and links
its bank journal line to the statement. Standalone AP permissions still apply
to standalone bill payments. The Banking API lists eligible same-payee
bills for a committed outflow and returns their live open balances. Migration
0035 adds locked pay-now expenses. The staff API can record home-currency
vendor and taxed statement outflows, with exact tax-inclusive splits and
idempotent posting. Filed tax periods block recording. Prepared tax returns
use the posted home-currency balance of expense journal lines on the
selected agency's payable account. The original and reversal contribute in
their respective posting periods and cancel when both fall in one period.
The Banking picker API returns eligible purchase tax codes and payee
defaults without exposing private contact data. The Vue bill picker supports
a full payment or exact split allocations without an expense category. A
changed balance is refreshed before staff can retry. The statement review
screen offers primary and secondary purchase taxes, supports overriding tax
suggestions and payee defaults, and shows the expense ID after recording.
The staff Purchasing API now lists expenses, saves and deletes drafts, posts
them, and voids posted expenses through reversing journals. The lifecycle
enforces accounting periods, filed tax periods, and completed reconciliation
locks. Standalone and statement-recorded expenses can post in the payment
account's currency. Posting locks the saved draft rate or the stored rate
effective on the expense date, posts exact home amounts, and retains foreign
amounts and the rate on journal lines. Voiding reverses both amounts at the
original rate. The staff API reports missing rates as a validation error.
A route test posts a USD 5.00 input tax credit at 1.35 and verifies CAD 6.75
in the tax return. The staff Vue list, create, edit, and detail routes use
the Purchasing API and its tenant-scoped options. Existing selections stay
available when they become inactive. Option rates use the same percentage as
expense posting, including rates below one percent. The form preserves explicit
zero tax overrides and saved foreign draft rates. The detail shows the locked
rate and the posted home amount. Migration 0037 extends edit leases to
expenses. The editor acquires, renews, and releases its lease. Staff HTTP
writes check the lease in the expense transaction. Owners and admins can take
over, and idempotent writes replay even after release or draft deletion.
Expense attachments and reporting dimensions remain open. The rebuilt Linux arm64 candidate served the expense creation deep
link, rejected an anonymous options request with HTTP 401, and kept its data across restart
on a disposable volume.

Migration 0036 adds locked company currency mappings and vendor-bill FX
fields. Staff with Settings access can enable a currency and create its
AR and AP control accounts. The Purchasing API saves and posts foreign
vendor bills, locks the rate effective on the bill date or uses the draft
override, and reverses home and foreign amounts at the original rate.
AP aging converts open foreign balances using the posted bill's locked rate.
The bill list displays the bill currency. A route test posts USD 105.00 at 1.35 and verifies CAD 141.75 in the
aging report. The staff contacts API stores a vendor's enabled currency as
the default for new bills. It preserves the stored choice when the field is
omitted and locks the choice after invoicing, billing, or payment activity.
Contact merges require matching currencies. The legacy REST v1 contact
contract keeps its existing fields. The staff contact form still needs the
currency picker. The staff Currencies settings page enables currencies, shows
the company's mapped accounts and stored rates, and saves manual rates as
exact decimal text. Currency validation, rate storage, and the audit entry
share a transaction. Rate provider sync and period-end revaluation remain
open. Per-line bill tax codes and agency attribution also remain open.
Uncoded foreign bill tax is excluded from agency returns.

Migration 0038 adds locked bill-payment FX data and company gain/loss
account mappings. Purchasing payments and eligible bank statement outflows
can settle foreign vendor bills. The journal clears AP at each bill's
carrying rate, credits the funding account at the payment rate, and posts
the difference as a realized gain or loss. Voiding reverses the original
amounts and restores the bill balance. The staff payment form sends the
bill currency and filters out third-currency accounts. An API test posts
USD 105.00 at 1.40 and restores the CAD 141.75 payable when voided.
Foreign unapplied amounts, third-currency funding and foreign employee
reimbursements remain unsupported. Statement payments require the bank
account to use the bill currency for foreign bills.

Migration 0029 and the production REST v1 router support deposits and cheques
from draft through post, update and void. Recoverable cheque tax posts to the
tax agency's payable account. Filed tax periods block replacement and void
of a posted cheque. Route tests cover posted and draft transitions, tenant
scoping and posting rollback. Foreign-currency deposits and cheques use the
PocketBase rate in effect on the document date and retain the foreign amounts
on journal lines. Cheque expense, control-account and tax legs use the bank's
statement currency. Posted edits use the rate for the updated date, and voids
reverse the stored home and foreign amounts. Tests cover missing-rate rollback,
rounding, negative deposits and reconciliation locks. A foreign-bank deposit
rejects Undeposited Funds receipt batching. Rates are resolved per post.
Tax returns use each cheque journal's posted home amounts on the selected
agency's payable account. Direct agency remittances and uncoded tax written
to the system account are excluded. Each reversal follows its journal date.
The cheque void command still dates reversals on the original posting date.
Changes to source-linked cheques, dimensions, sales receipt links and manual
tax overrides remain open.

Migration 0027 adds an item's primary and secondary tax defaults. The
production REST v1 item catalogue supports tenant-scoped CRUD, soft deletion
and opening stock posted through the inventory ledger. Tests cover tax
references, exact quantities and opening stock rollback. Legacy duplicate-SKU
behavior and the staff tax-default editor remain open.
Migration 0031 covers REST v1 deposit and cheque update, post, and delete,
plus item update and delete, with the shared edit lease. Tenant-scoped lookup
runs before the lease check. A held lease returns 423 and `Retry-After`.
Rollback removes leases for these three resources and preserves earlier
leases. Lease versions roll back with rejected writes in PocketBase.
The Vue editing screens still need to acquire these leases.

The public v1 document advertises the newly mounted routes. The Linux/arm64
container smoke passed with migrations through 0030, including readiness,
SPA, OpenAPI and restart against the same PocketBase data directory.

Migration 0018 adds locked storage for exact decimal exchange rates. Journal
create and update use an explicit line rate first, then an implied rate, then
the latest stored rate on or before the entry date. A rate for the current
company takes precedence over shared rates. For same-day rows in one scope,
PocketBase prefers manual, opening, then provider rates. Laravel uses the
highest row ID for that tie. The HTTP tests cover shared fallback, tenant
precedence, and rejection when the applicable date has no rate. Provider
fetching and alerts, the staff rate-management interface, and FX support in
other document posters remain open.

Migration 0032 and REST v1 add fixed-asset catalogue CRUD with legacy search,
filters, numbering, and soft deletion. These API writes are record-keeping
commands. Staff depreciation and disposal post through the ledger service.
The API projects fully depreciated assets as in service until retirement and
preserves the ledger's depreciation state on an in-service update. Native
staff and QuickBooks asset writers now set new assets active. Source pointers
still project as null. Migration 0033 adds the fixed-asset lease. A held
lease blocks v1 updates and deletion with HTTP 423 and `Retry-After`.
The Vue asset editing screens still need to acquire these leases.

Migration 0016 adds asset-category descriptions, active state and soft
deletion. The migration preserves existing public IDs and backfills existing
categories as active. REST v1 searches descriptions and names, and deleting
a category preserves the fixed-asset links. Staff and QuickBooks create
active categories. If a QuickBooks import encounters a name that exists
only on a deleted category, it creates an active category with a new public
ID. An API client can also reuse a deleted name, which matches Laravel's
validation rule. The migration round trip and the QuickBooks fixed-asset
regression passed in the Go suite.

Migration 0015 adds a locked edit-lease collection and the app mounts staff
acquire, heartbeat, and release. REST v1 account updates and deletes check
leases inside the authenticated write transaction. The HTTP regression test
checks a live lease's 423 response and retry interval, cross-tenant masking,
and successful retry after release. Journal leases are available through the
staff API and enforced on v1 journal writes. Migration 0017 adds asset-category
leases using the staff Lists permission. Update and delete tests check
`423`, `Retry-After`, cross-tenant masking and successful writes after
release. Its rollback preserves existing account and journal lease tokens.
Migration 0025 extends the Lists permission and v1 write guards to payment
terms, payment methods, tax agencies and tax codes. Rollback removes leases
for those four resources and preserves earlier leases. Migration 0028 adds
one shared contact lease for the customer, vendor and employee routes.
Staff need access to a role the contact holds. Role and membership revocation
stop renewal, and the holder can release the lease. Machine updates and
deletes check the lease after the tenant and role lookup. Rolling back 0028
preserves earlier leases. Staff UI adoption and edit leases for additional
legacy resources remain open.

Edit-lease cleanup runs through native PocketBase cron at midnight UTC and
once on startup. A repeatable time-based sweep handles missed windows without
a separate run record. The local `ops edit-locks-prune` command uses the same
`EDIT_LOCKS_PRUNE_AFTER_DAYS` policy, which defaults to seven days. Tests invoke
the registered cron job and check that both sweeps preserve live leases. A
fresh-volume CLI invocation passed. Scheduled failures are logged while
operator email alerts remain open.

The full Go suite, `go vet`, and targeted race checks for the API, edit locks,
and migrations passed. A fresh temporary PocketBase server reached readiness
and returned 401 at the mounted asset-category and staff lease endpoints
when called without credentials. The structural manifest check passed. The
release check still requires the outstanding parity proofs.

The public `/api/v1/openapi.json` endpoint serves the embedded Laravel v1
contract without an API key. It resolves shared operation fragments and
advertises authored operations only when their routes are mounted. It keeps
the relative `/api/v1` server URL. The PocketBase image includes the contract
in the binary. The Linux/arm64 smoke check served it on first boot and after
restart using the same disposable data directory.
Full v1 parity still requires the remaining resources and lifecycle actions.

The integrity worker registers its daily 04:00 UTC cron schedule and catches
up the most recent due window on startup. Tests cover durable deduplication,
lease fencing and restart behavior, and a detected account mismatch. Schedule
runs and API keys are locked in the native access manifest.

Juniper Tally has an original mark, visible upstream attribution, a local
license copy, source links, and its own versioned terms and privacy pages.
The native collection policies and staff gates require the new version
without rewriting historical acceptances. The Docker build includes the
project notice and uses the configured source URL in the Vue footer.

Go tests, `go vet`, all 215 Vue tests, and the Vue build passed. The
Linux/arm64 candidate built and passed non-root startup, readiness, SPA, a
read-only root filesystem, and restart persistence on Apple's container
backend. Compose configuration parsed. Docker Engine Compose runtime,
operator network and real SMTP, restore, and production verification remain
open. Laravel code stays available pending release parity.

The Linux arm64 container smoke check also verified the Juniper Tally logo,
the public terms with upstream attribution and warranty disclaimer, a public
license identical to the packaged license, and the packaged corresponding
source notice. These checks passed on first boot and after restart.

## Hard-tier progress

F-09 remains present in PocketBase v0.42.3. On 2026-11-27,
`go list -m -json ganigeorgiev.com/pocketbase/pocketbase@latest` returned
v0.42.3 and no newer tagged upstream release was available. The Go executable
keeps PocketBase's cron registry and built-in jobs, runs them on its own UTC
minute clock, and waits for active callbacks before database teardown.
`go test -race ./internal/auth ./internal/pbproof ./internal/scheduler -count=1`
passed. The scheduler regression uses a simulated minute boundary to confirm
dispatch, suppression of overlapping runs, and shutdown ordering.

Migration 0100 extends the locked job and outbox collections and adds locked
attempt history and verified ingress receipts. Targeted tests cover transactional
rollback, changed-payload dedupe conflicts, concurrent claims, lease renewal,
fencing, retry limits, checked replay, and handling a crash before or after a
provider receipt. The worker and producers are documented in
[internal/jobs](../internal/jobs/README.md). Existing QuickBooks jobs and
journal outbox rows retain their existing handlers and ownership.

The Go server registers durable FX fetch, FX health, depreciation draft
generation, security monitoring and failed-job monitoring at their Laravel UTC
cadences. Tests cover stored FX precision and the public GET/HEAD probe with a
local provider, sanitized monitoring digests, and the company time zone,
book lock, month bundling, final-month remainder and idempotency for depreciation
drafts. FX fetch retains partial successes and retries provider failures.
Operator SMTP uses explicitly configured recipients and saves an acceptance
receipt after DATA. Live provider and SMTP rehearsals, remaining schedule and
queued-job ports, manual operator replay tooling, and full schedule parity
remain open.

The time-off schedule advances annual and anniversary grants and resets YTD
usage and carryover in the company timezone. The binary also accepts
`payroll:accrue-time-off [company] --date YYYY-MM-DD`. The accrual regression
covers repeat execution, enrollment with an opening balance, caps including
zero, dollar carryover, and a leap-day anniversary.

Recurring generation commits the schedule cursor, occurrence record, document
and outbound intent together. Migration `1795700105` keeps one occurrence per
tenant, schedule and scheduled date, including after an edit to a generated
document's date. Bills and journals are drafts. Invoices can be drafts or
auto-posted, and an invoice in a locked period remains a draft. Catch-up
queues only the latest generated invoice for email when it posted. Staff
journal schedule CRUD at `/api/lineledger/companies/{slug}/recurring-journal-entries`
accepts journal lines or copies them from an active journal template. The
schedule resolves foreign journal amounts at the occurrence date. Tests cover
the month-end cursor, end rules, duplicate prevention, authorization, and the
snapshot surviving deletion of its source template. Staff can also manage
invoice and bill schedules at `/api/lineledger/companies/{slug}/recurring-documents/{kind}`.
The document route checks the customer or vendor section, validates tenant
references, preserves the cursor after the first occurrence and keeps bills
in draft mode.
[Recurring document CRUD regression](../internal/web/postingtest/recurring_documents_test.go)

Reminders select the highest active due tier in the company timezone and use
one durable outbound intent per invoice and tier. Delivery reloads the
outstanding amount, current recipient and opt-in before sending. Recurring
invoice and reminder messages use the current portal entry point and SMTP
acceptance receipts. PDF attachments, direct payment links, branded sender
settings, reminder administration, recurring-document screens, and scheduled
report delivery remain open.

Foreign invoices and credit memos now lock posting rates and resolve the
currency-specific AR account. Receipt applications use the invoice carrying
rate, recognize realized FX and reverse their home and foreign entries on
void. Foreign refunds clear the original carrying amount and recognize any
difference at the refund rate. AR aging presents home cents. Foreign AR and
AP permit unapplied amounts and third-currency funding with an explicit
actual bank amount. REST v1 receipts and bill payments accept the funding
amount and expose the locked bank currency and rate. Foreign reimbursements
use the employee payable control.
REST v1 transfers lock both rates and recognize the home-currency spread.
The staff revaluation action records a closing adjustment and its next-day
reversal together. Tests cover exact cents and voids. Remaining FX coverage
includes older posters, the revaluation history UI, and third-currency
funding inputs in staff forms.
[FX regressions](../internal/ledger/sales_currency_test.go) ·
[REST funding regression](../internal/apiv1/payment_funding_test.go)

Bill rows accept primary and secondary tax codes. Recoverable raw and home
amounts carry their agency to journal and filing projections, even when
agencies share a payable account. The REST v1 filing lifecycle saves a
snapshot with exclusions and adjustments, checks overlaps, and uses
separate remittances and refunds. The older staff filing route still posts a
settlement as part of filing. Staff workflow alignment, the VAT nine-box
snapshot and the Laravel black-box comparison remain open.
[Bill tax regression](../internal/ledger/bill_taxes_test.go) ·
[REST tax lifecycle](../internal/apiv1/tax_returns_test.go)

Staff deposit and cheque post and void, asset depreciation and disposal,
and journal template writes now check the lease in the write transaction.
The banking and asset views pass the held token and version. The journal
template backend accepts lease credentials. Acquiring a lease in the journal
template editor and the remaining advisory editors stays open.
[Staff action lease regression](../internal/web/postingtest/staff_action_lease_test.go)

REST v1 stock adjustments support drafts, posting, deletion and void with
cost-layer restoration. Staff valuation and stock history use dated stock
movements and expose a stock-to-ledger difference. Staff item CRUD stores
ordered bundle components. Invoices and sales receipts consume tracked items
and bundle components and post the corresponding inventory and COGS legs.
[REST stock regression](../internal/apiv1/stock_adjustments_test.go) ·
[Costing and valuation regressions](../internal/ledger/inventory_test.go)

Generated reversal numbers use `REV-`, a truncated source number and
a UTC timestamp, with an additional suffix on collision, within 40
characters. Staff manual journals require a same-company active customer or
vendor on AR or AP control accounts and allow revision-checked draft
deletion. The advisory fiscal-period warnings and override flow are already
present. Source-linked edit parity and control-account contact selection in
the editor remain open.
[Manual journal regression](../internal/ledger/manual_journal_parity_test.go)

Operator audit verification supports a versioned checkpoint exported to
external storage. Verification walks the chain from genesis and matches
the checkpoint in the same snapshot. The regression strips a suffix from
a valid chain and catches it with the saved checkpoint. Ledger checks now
detect broken reversal links and paired journals with uncancelled foreign
units, applications with an invalid amount or contact/company mismatch, and
durable work with inconsistent lease history. Retention and purge, broader
subsystem checks, and offsite retention policy and rehearsal remain open.
[Audit checkpoint regression](../internal/audit/checkpoint_test.go) ·
[Application and durable job integrity regression](../internal/ledger/integrity_subledgers_test.go)

The baseline Canada and Québec verification suite matched 391 reference
amounts across 117 cases and identified 545 components awaiting reference
values. The binary exposed commands to check that matrix and rederive
28 contribution maxima.
Historical source and tests are preserved on `pocketbase-ca-uk`.

The staff GIFI download uses chart mappings and exact-cent accrual balances.
It folds prior and current earnings into equity, refuses an unmapped
nonzero balance or an unbalanced export, and writes ordered ASCII GIFI01
records with CRLF. The release still needs editable GIFI mapping, the
complete company header fields, the report UI, and a tax-software
import rehearsal. T4A XML, US 1099 and UK statutory exports
remain open.
Historical source and tests are preserved on `pocketbase-ca-uk`.

The staff Profit and Loss and Balance Sheet endpoints accept prior-period
and prior-year comparisons. The current and comparative reports use the same
read snapshot. The staff comparison controls and broader report catalog,
cash-basis calculations, drill-through, memorization and consolidation
remain open.
[Statement comparison regression](../internal/web/postingtest/banking_assets_reports_test.go)

The shared-tree verification passed `go build ./...`, `go vet ./...`,
and the Go package suites for ledger, REST v1, staff web and posting,
edit locks, migrations, maintenance, jobs, payroll, audit, ops, scheduler
and the executable. Targeted race runs passed for the scheduler, durable
jobs, maintenance, ledger, audit, staff posting and edit locks. Vue
typecheck and build passed, and Vitest passed 337 tests in 56 files. Both
payroll verification commands passed from the built binary. The parity
manifest and schema map passed structural validation.

### Payroll engine and staff endpoints

The Laravel oracle fills all 545 previously missing reference components and
adds QPP2, employer contributions and the earnings used for annual limits.
`TestLaravelPayrollCalculationReferences` matched 2,106 amounts across 117
cases. The embedded federal and provincial tables matched Laravel's tables,
and `TestLoadedPayrollConstants` rederived 28 contribution ceilings.
Historical source and tests are preserved on `pocketbase-ca-uk`.

Staff can calculate, recalculate, post and void pay runs. A posting checks
earlier calculations, the saved year-to-date basis and annual caps. Manual
overtime and bonus earnings, recurring deductions and noncash taxable
benefits match Laravel cent amounts in the ledger tests. Vacation, policy and
banked-time accruals and settlements reverse with the GL on the company's
current date. Payroll cheques post against net pay clearing and must be voided
before the run. CRA, Revenu Québec and workers' compensation remittances snapshot
posted liabilities, prevent duplicate payments by period start and support
reversal. Tests exercise the ledger, annual caps, paid status and staff routes.
[Ledger tests](../internal/ledger/payroll_test.go) ·
[Staff posting tests](../internal/web/postingtest/payroll_test.go)

Staff can finalize and unlock T4 and RL-1 amounts and export T4, RL-1 and ROE
XML. T4 and ROE passed CRA 1-27-1 and Service Canada W-2.0 validation. RL-1
matches a versioned Laravel output fixture. Official Revenu Québec partner
schema validation remains open. `payroll:verify-slip-templates` uses Python 3
and PyMuPDF and verified 68 field impressions on each shipped T4 template.
`payroll:backfill-accounts` creates missing Canadian payroll accounts and
preserves existing accounts.
Historical source and tests are preserved on `pocketbase-ca-uk`.

Migration `1795700118` upgrades the earlier SIN format. Configure a 32-byte
secret with `LINELEDGER_PAYROLL_SIN_KEY` or use the key passed to PocketBase
with `--encryptionEnv`. Store the key separately from the database and retain
it with the deployment's backup credentials. The staff regression scans
PocketBase activity logs and audit payloads after successful and rejected
profile saves and an authorized statutory download. Finalized slip snapshots
store amounts and contact references. Staff XML downloads resolve the SIN
only while generating the file.
[SIN and staff export tests](../internal/web/postingtest/payroll_test.go)

Payroll schedule and time-entry integration, cheque and pay stub PDFs,
banked-time aging, and employee portal work remain open. The staff remittance
API takes explicit period and due dates. Older PocketBase pay runs may lack
statutory bases saved by the current calculator. Review those historical
amounts before filing from a migrated database.

This payroll pass passed `go build ./...`, `go vet ./...`, and
`go test ./internal/ledger ./internal/payroll ./internal/access ./internal/maintenance ./internal/web/... ./migrations/ ./cmd/lineledger -count=1`.
The payroll Go files are formatted, both migration validators passed, and
regenerating the calculation JSON produced the checked-in fixture byte for
byte. The binary created 25 accounts on a disposable Canadian company and
created zero on the second backfill.

### Staff Report Center and report engine

The Go Report Center embeds Laravel's US report catalog, including payroll and cross-company navigation, and identifies the available staff APIs. The report engine resolves company-local fiscal dates, prior periods, and report filters in the same read transaction that rechecks staff access and computes the rows. The PocketBase schema lacks the Laravel inventory and payroll opt-in fields, so those catalog entries use the PocketBase module availability and live section grants. Class, location and fund filtering requires the corresponding feature flags and line relations.

`TestCatalogMatchesLaravel` runs the PHP catalog exporter. `TestReportParameters` covers the fiscal presets, basis and dimensions. `TestStaffReportCatalogAccess` exercises live membership changes and the US and owner-only entries. The `staff-reports` Laravel oracle and the Go posting tests compare journal reports, sales and purchases, cash and accrual statements, open documents and aging, inventory, Payroll Register, and Sales Tax on the same synthetic records. The sales and purchase evidence covers invoices, credit memos, bills and the existing expense path. The sales receipt regression verifies pay-now sales in the customer and item reports.

### US staff reports and exports

The staff API serves the three budget reports from locked company budget and
monthly target records. Staff can enter those targets under `/budgets`.
`TestStaffBudgetReportsMatchLaravel` verifies month inclusion for a mid-month
start, variance sign and rounding, and exclusion after budget deletion.
`TestStaffSupportingReportsMatchLaravel` compares both contact statements,
Vendor Activity and Unattributed AR. `TestStaffListReportsMatchLaravel` covers
account and contact lists. The financial oracle now includes Profit Insights,
the cash forecast's cash position and weekly balances, and the net-asset
roll-forward. Inventory movement and the generic Payroll Register also have
Laravel comparisons.

`TestStaffForm1099MatchesLaravel` compares the `us-1099` fixture at the 2025
and 2026 thresholds, including payments one cent below and above each
threshold, home-currency amounts, and card exclusions. The report marks
an unpublished threshold year as provisional. The contact API and Vue
contact form retain the vendor tracking flag. `TestStaffVendor1099TrackingContactAPI`
also covers an update from a client that omits the field.

`TestStaffSavedReportsRecheckAccess` exercises memorized reports, groups,
favourites and management packages. `TestStaffCombinedReportsRecheckEveryCompany`
verifies the combined trial balance, income statement, balance sheet and cash
flow, with a shared viewer, an owner-only edit and membership revocation.
Company report APIs expose private resources at `/reports/memorized`,
`/reports/memorized-groups`, `/reports/favorites`, and `/reports/management`.
Combined configurations are at `/settings/report-groups` and their statements
are under `/report-groups/{group}` within the staff API.
Company statement sections can be configured on the three Laravel-equivalent
section paths. `TestStaffStatementSectionsPreserveTotals` verifies anchor
validation, duplicate assignment rejection, and unchanged statement totals.
Report and bundle endpoints expose `/export/csv` and `/export/xlsx` with the
same filters and access checks. The export tests cover full-result downloads,
exact decimal text, workbook numeric cells and formula-like source text.

The remaining catalog work includes open purchase orders, fundraising and
membership reports, and the print route. Remaining evidence includes nonprofit statement
presentation, forecast detail and Laravel audit-log comparisons. Management
package PDF, memorized group ZIP, scheduled report email and full Vue report
screens remain open.


### Staff report completion pass

- **Sales and purchases.** `TestStaffSalesAndPurchasesReportsMatchLaravel`
  still matches posted invoices, credit memos, bills and expenses.
  `TestSalesReceiptUndepositedFundsAndReports` covers posted pay-now sales
  in the customer summary, customer detail and item reports.
- **Catalog and print.** Open purchase orders, donations by donor and fund,
  grants summary, membership roster and membership revenue by level are
  blocked on PocketBase source collections. The staff print endpoint returns
  an inline PDF for an available report in Laravel's print registry and
  reuses the viewer filters. `TestStaffReportPrintUsesFiltersAndLiveAccess`
  covers date filters, unsupported keys and membership changes. The new Go
  PDF renderer serves individual reports. The report baseline had no Go
  package renderer or ZIP assembly for report groups. Both remain pending.
- **Laravel evidence.** `php migration/oracles/bin/run.php
  --scenario=staff-reports --verify` matches the updated fixture.
  `TestStaffFinancialReportsMatchLaravel` compares forecast details and
  doubtful receivables as well as the nonprofit position, operations and
  net-asset presentation. `TestStaffAuditReportOwnerGateAndFilters` compares
  accounting and security event projections and the audit chain result.
- **Scheduled email.** Migration `1795700127` adds locked, member-owned
  schedules. The 07:00 UTC job dispatches per company, skips missed
  occurrences, resolves saved presets against the company calendar, checks
  the owner again in the transaction that reserves the SMTP send, and
  records delivery in the durable
  outbox. The staff API at `/reports/email-schedules` returns send history.
  Attachments are CSV with optional XLSX. The operator command
  `reports:send-scheduled [company]` queues work. Laravel's inline `--sync`
  option remains pending. Tests include
  `TestScheduledReportEmailDedupeAttachmentsAndRevocation`,
  `TestScheduledReportEmailDispatchesAtSevenUTC`, and
  `TestStaffReportEmailScheduleAndHistory`.
- **Vue.** English catalog, generic report viewer and print screens load at
  the Laravel paths. The viewer uses server filter definitions and presents
  tables, totals, pagination, drill-through and authenticated exports. The
  older combined aging and financial-statement pages remain available at
  their existing links. Saved-report, package, report-group and email
  schedule administration have staff APIs. Their dedicated Vue controls
  remain pending. `StaffReportsView.test.ts` and
  `TestStaffReportViewerProjectsLegacyAndDetailReports` exercise the
  tabular viewer and its routes.

Verification passed for `go build ./...`, `go vet ./...`, `go test ./... -count=1`,
`npm test`, `npm run typecheck`, `npm run build`, and both migration validators.
`gofmt -l .` returned no files.

**Tracked sales and returns.** Migration `1795700128` links each reversal to
the exact movement it cancels. Draft invoices, credit memos, and fulfilled
sales orders accept tracked items. Posting consumes FIFO layers in receipt
order or uses weighted-average cost, including tracked bundle components.
Shortages roll back posting and posted edits. Reposting restores prior layers
before applying the new lines, and void dates the stock and journal reversals
on the company’s current date. `TestInvoiceTrackedStockLifecycle`,
`TestInvoiceV1TrackedStockDraftAndPost`, and
`TestInventoryBundleComponentsPostAgainstStock` cover the posting and
reversal cases using Laravel’s `InvoicePostsCogsTest.php`,
`FifoCostingTest.php`, and `WeightedAverageCostingTest.php` as references.
The requested credit memo returns use the item’s current cost or its last
live issue cost if depleted. Laravel’s current credit memo poster has no
stock-return implementation.

**Pay-now sales receipts.** Migration `1795700129` adds locked receipt
and line collections and the staff edit lease. The Vue list and form
use the Laravel paths. Posting debits cash, credits income and tax, and
records inventory and COGS when applicable. Posted edits reuse the journal,
draft deletion sets `deleted_at`, and void uses the company’s current date.
Sales reports include posted receipts by customer and item. A receipt posted
to Undeposited Funds can be selected in the staff deposit form, and a voided
deposit releases it for selection again. `TestSalesReceiptHTTPFormAndPosting`
and `TestSalesReceiptUndepositedFundsAndReports` mirror Laravel’s
`SalesReceiptFormTest.php`, `SalesReceiptPostingTest.php`,
`SalesReceiptDepositTest.php`, and `SalesReceiptReportTest.php`.
`TestSalesReceiptForeignRateAndRounding` checks the locked exchange rate and
rounding adjustment. `SalesReceiptsView.test.ts` covers the staff form and lease.
Print and PDF export remain planned. Receipt line class, location and fund
dimensions and customer preferred payment method defaulting lack Go storage.

Verification passed for the Go build, vet and full test suite, the Vue test
suite (394 tests), typecheck and build, and both migration validators.
`gofmt -l .` returned no files. The existing portal OTP proof returned 403
on the first complete run and passed both its focused rerun and the full retry.

## Medium-tier review remediation

A review of the medium-tier REST v1 and document work (2026-11-27) found the
following. Each fix has a regression test.

- Every document void dates its reversal on the company's current date and
  checks only that date against the lock date, matching JournalPoster::void.
  A document from a closed period can now be voided in the open one, and its
  reversal lands in the current tax period (`TestDocumentVoidDatesReversalTodayAndChecksTodaysLock`).
  This supersedes the earlier note that cheque voids date reversals on the
  original posting date.
- A refund that sits on a live deposit can't be voided until it comes off the
  deposit. A voided receipt keeps its applications as history, and the
  invoices it paid reopen (`TestReceiptVoidRefundOnDepositAndKeptApplications`).
- REST v1 create-and-post runs in one transaction for invoices, credit memos,
  receipts, bills, bill payments and transfers, so a failed post leaves no
  draft and no used number (`TestCreateAndPostRollsBackTheDraftWhenPostingFails`).
- Invoice refunds return 423 while the invoice or the payment is being edited
  (`TestInvoiceRefundRespectsTheInvoiceLease`).
- Validation failures return Laravel's field-keyed `errors`: duplicate document
  numbers are 422 on the number field (not 409), refund input errors are keyed
  to `amount_cents`, `refunded_receipt_id`, `refund_date` and so on, line errors
  to `lines`, and a duplicate or over-long refund `receipt_no` is a 422 instead
  of a 500 (`TestDocumentValidationErrorsAreKeyedLikeLaravel`).
- Issuing or revoking an API key requires a password confirmation made with
  the same token within three hours, like Laravel's session-bound
  password.confirm. A fresh token alone is no longer enough. Password
  confirmation and logout-all are limited to five attempts per user per
  minute (`TestPrivilegedStaffRequiresPasswordConfirmationForThisToken`,
  `TestLogoutAllAndPasswordConfirmation`).
- An API key with an empty ability list is still refused. Laravel treats it as
  unrestricted. Every production key is issued fresh, so this is an accepted,
  documented difference: send `["*"]` for an unrestricted key.
- Staff saves, posts and voids of invoices, credit memos, receipts, bills and
  bill payments honour the edit lease and return 423 while someone else holds
  it. The Vue invoice, credit memo and bill screens take the lease around post
  and void (`TestSubledgerDocumentRoutesARAPAgingAndAuth`, `InvoicesView.test.ts`).
- Invoice, bill and sales order line amounts truncate quantity × unit price
  toward zero, like TaxCalculator::line. They previously rounded half away
  from zero, and so did the Vue form preview
  (`TestInvoiceLineSubtotalTruncatesLikeLaravel`, `documents/api.test.ts`).
- Repost audit rows carry `journal_before` and `journal_after` snapshots for
  invoices, credit memos, receipts, bills and bill payments.
- Page links keep the `status`, `from`, `to`, `account_id` and `bill_type`
  filters, like `withQueryString()` (`TestListPageLinksKeepFilters`).
- The Laravel `/{company}/invoices`, `/credit-memos` and `/bills` URLs redirect
  to the Vue screens. The served OpenAPI notes that `form_style_id` must be
  null until form styles exist.
- Already fixed before this pass, and now covered by tests: reposted foreign
  sales documents keep their foreign amounts, and a sales order fulfillment
  invoice takes the customer's currency
  (`TestSalesOrderFulfillmentInvoiceUsesCustomerCurrency`).

Still open from the review: draft deletes remove the row, where Laravel soft
deletes. Every reader of those collections would need a `deleted_at` filter,
so this is scheduled as its own change. A bill void still refuses when the
original tax period is filed, which Laravel doesn't check.

## MCP and reimbursement review remediation (2026-11-28)

- **Server start.** The MCP and OAuth routes used methodless patterns, which
  conflict with the SPA's `GET /{path...}` and panicked the real program at
  startup while every package test passed. They are mounted per method.
  `TestServeStartsOnAFreshVolume` now starts the real program.
- **Reimbursements.** Vendors-only staff could list reimbursements through the
  bill list and create, edit, post, void or delete them through the bill
  routes and service functions. The ledger now requires Employees for staff,
  and the bill list and dashboard show vendor bills only. API keys keep
  Laravel's v1 behaviour.
- **Reimbursement payments** follow Laravel's section map: every bill-payments
  page is under Vendors. This supersedes the earlier statements here that
  payments, payment print, leases and payment attachments need Employees.
  Entering and paying a reimbursement are separate permissions.
- **Dependencies.** Fosite v0.49.0 pulled in seven advisories that govulncheck
  reported as reachable (go-jose, grpc, OpenTelemetry). All are upgraded, and Go
  moves to 1.27.4 for a standard library advisory. govulncheck reports none.
- **MCP protocol.** `ping` dropped its empty `result`, which JSON-RPC requires.
- **OAuth.** A code replayed with its verifier now revokes the grant it issued;
  unused registered clients are pruned after seven days; the registration limit
  uses the trusted client address.

Approving an MCP app requires the same token-bound password confirmation as
issuing an API key (owner decision 2026-11-28). Laravel does not ask, so this
is an accepted difference. `TestOAuthApprovalRequiresPasswordConfirmation`.

## Release checks

| Check | Passing threshold | Evidence to record | Owner |
|---|---|---|---|
| QuickBooks compatibility | Both import modes and every parity row pass against the Laravel reference. | CI run, input fixture identifiers, and comparison output for opening balances, Journal CSV and IIF. | Engineering |
| Accounting reconciliation | Zero unexplained cent, quantity, or aging differences for the first company. | Signed comparison covering trial balance, AR/AP, bank reconciliation, inventory and assets where applicable. Include explanations for accepted representation differences. | Company owner and accounting |
| Tenant isolation | Zero unauthorized reads or writes across tenants and account types. | Native PocketBase and app authorization matrix covering collections, queries, protected files and custom commands. | Security |
| Recovery point | Restore a point no more than one hour before the simulated outage. | Outage time, last recoverable write, backup timestamp, and reconciliation of accepted provider events. | Operations |
| Recovery time | Restore service within four hours of declaring the outage. | Timestamped restore on a separate VM. Include image, secrets and files, ledger integrity, and readiness before reopening writes. | Operations |
| First-company posting pause | At most two hours from the final QuickBooks export until LineLedger is open for normal posting. | Record both timestamps and the duration of export, input preparation, import and sign-off. If the rehearsal exceeds the target, revise the process or obtain owner approval for a longer pause before scheduling. | Operations and company owner |

## Identity approval

Staff use native PocketBase password sign-in followed by an email OTP. Account recovery also uses the mailbox, so control of that mailbox can enable both password reset and the second sign-in step. Customer and employee portals use native email OTP in separate account collections. Operator superusers are separate from staff and use PocketBase MFA and an operator network allowlist. Record the native auth proof and obtain product and security sign-off on these choices before scheduling the first production launch.

| Approval | Status | Evidence |
|---|---|---|
| Product approval of staff, portal, and recovery flows | Pending | |
| Security approval of email-based MFA/recovery and operator controls | Pending | |
| First-company reconciliation and posting boundary | Pending | |
| Backup and restore rehearsal | Pending | |

## Easy-tier progress

**Bookkeeping.** The parity manifest now links the public docs and journal-template rows as `implemented` with passing Vue or Go tests. The home redirect and the tax-code, asset-category and payment-method settings rows stay `in_progress`: `/me` has no Laravel current-company field, the asset-category CCA field is deferred, and the payment-method card flag is not jurisdiction-gated. Classes, locations and funds are `planned` on the medium tier's reporting-dimension and nonprofit work; form styles, membership levels and other names stay `blocked` with a blocker and owner. The migration plan status table now covers work items 32–39 and 50–56. `.github/workflows/tests.yml` runs the manifest checker and appends the `Rows:` status counts to the GitHub step summary.

**Vue edit leases.** A shared `web/src/editlock` client and `useServerEditLock` composable acquire, renew (30-second heartbeat) and release leases. Heartbeats report activity only after a keypress, pointer, input or change; a lease that the server marks idle stops beating and is re-acquired on the next interaction, so a forgotten tab cannot hold a record forever. Accounts, manual journal entries, contacts, items, fixed-asset depreciation/disposal, and deposit/cheque post and void actions use it. The staff APIs project `record_id` for these resources, and the account/item forms show the held/take-over state. The owner/admin check is enforced by the server; the UI offers the action. The payment-term, payment-method, tax-agency, tax-code and asset-category editors acquire leases too; item categories are create-only and no longer offer an edit action that would duplicate the row, because their native collection has no parent or active field. Only the reference-list and expense staff writes verify the lease token in the transaction; the other staff writes rely on `expected_updated` or the journal revision, so their leases are advisory on those routes while programme v1 writes still return 423.

**Small forms.** The staff tax-code editor accepts five decimal places and the Vitest case now posts `9.97555` while rejecting six. The contact form loads enabled currencies and sends `currency_code`; the backend already validated and preserved the stored value. The account form sets the optional default tax code, and the item form sets both primary and secondary defaults; `internal/web` projects and accepts those fields. Read-only reference lists are exposed at `/api/lineledger/companies/{slug}/reference-lists/{kind}` for payment terms, payment methods, tax agencies, tax codes, item categories, asset categories and items, with a Vue settings screen at `/:company/settings/lists`.

**Reference lists and journal templates.** `POST/PUT/DELETE /api/lineledger/companies/{slug}/reference-lists/{kind}` now delegate payment terms, payment methods, tax agencies, tax codes and asset categories to the same v1 validation, audit and persistence helpers the REST adapters use; updates run in one transaction under the edit lease, and a stale lease is a `409` rather than a `500`. A delete first verifies and releases the caller's own lease, then the adapter's machine guard is the single writer check, so deleting while holding the lease works and another member's live lease still returns `423`. The settings screen creates, edits and deactivates those rows, reads `?tab=`, and keeps Laravel's per-list URLs (`/settings/lists/tax-codes`, `/settings/lists/items`, ...) working as redirects. Item categories can be created through the existing inventory route but have no edit or deactivate until the medium-tier schema work adds `parent` and `is_active`. Tax agencies require an existing payable account because the v1 adapter does; Laravel's blank-field auto-create is not duplicated. The payment-method card flag is shown to every company, and the asset-category CCA class is left to the tax work.

Migration `1795700300` adds locked `journal_entry_templates` and `journal_entry_template_lines` collections. Staff routes under `/api/lineledger/companies/{slug}/journal-entry-templates` list, show, create, edit and delete templates, and `POST /{id}/journal-drafts` turns a template into an unposted draft through the existing journal service. The Vue screens live at the Laravel paths `/:company/journal-entry-templates`, `/create` and `/:id/edit`; they show a debit/credit balance indicator and a create-draft action, reload when the shared component changes route, and refuse an inactive template. A draft from a template refuses a line that has both a debit and a credit instead of silently dropping one side. Class, location and fund template columns are deferred with the reporting-dimension work, and the template form does not yet take a staff edit lease because the lease registry has no journal-template resource. The former note that recurring journal screens were skipped is superseded: `internal/web` now has staff CRUD handlers and the Vue screens are recorded below.

**Public pages.** The 36 Laravel docs pages are generated from `resources/views/pages/docs` into `web/src/docs/content.ts` and served by `DocsView` under `/docs/:slug`, with `/docs` and `/settings` redirects. The port now renders headings, text, ordered and unordered lists, Flux and plain tables, screenshots and callouts. `migration/build_docs.py` regenerates `content.ts` from the Blade source, resolves its paths from the repository root, refuses to write when no source pages are found, and `npm run copy-docs` copies the 272 screenshots into the Vite output so the embedded binary serves them. Docs are rendered with text interpolation only (no `v-html`). `POST /csp-report` is mounted and always returns 204, logging an allowlisted truncated subset, with a 16 KiB body cap and a per-IP 10-per-minute limit matching Laravel's throttle. An authenticated `/` now sends a single-company member to that company's dashboard and a multi-company member to the picker; `/me` does not yet carry Laravel's current-company field, so the home row stays `in_progress`. The welcome/setup page and the `/welcome` redirect still depend on the item 14 company-creation work, which the medium tier owns.

**Runbooks.** [operator-runbooks.md](../docs/operator-runbooks.md) records onboarding, credential recovery, rate/mail health, backup/restore, cheque printing, tenant export, provider reconnection and PocketBase upgrades from the code as it exists. Cheque printing, tenant export, Stripe reconnection and rate/mail automation are marked TODO.

**Verification run.** `npm test` passed 53 files / 332 tests, `npm run typecheck` and `npm run build` passed, `go build ./...` and `go vet ./...` passed, and `go test ./internal/web/... ./internal/apiv1/ ./internal/editlock/ ./migrations/ -count=1` passed before the concurrent v1 agent added migration `1795700204`. A final rerun of `./migrations/` fails only `TestPhase1MigrationsFreshInstallIdempotentAndReversible` because that new migration is not yet in the test's expected list. The final `./internal/apiv1/` rerun also reports two failures in the concurrent invoice/credit-memo work (`TestCreditMemosV1LifecycleAbilityAndEditLock` and `TestInvoicesV1CustomerPOLifecycleAndAbilityGate`, both expecting `409` and getting `200`); those tests passed earlier on the settled tree before that work landed. `./internal/web/...` and `./internal/editlock/` still pass. The full `go test ./...` was not rerun for this pass; the self-review note records the exact commands and results.

**Recurring schedules.** The Vue screens for recurring journal entries and recurring invoices/bills now live at the Laravel paths: `/:company/recurring-journal`, `/create`, `/:id/edit`, `/:id` and `/:company/recurring`, `/create`, `/:id/edit`, `/:id` (`RecurringJournalsView.vue` and `RecurringDocumentsView.vue`). No redirects are needed because the Laravel URLs are already the screen URLs. Both screens list the Laravel columns, create and edit the calendar rule (frequency, start, day anchor, end rule) and line template, pause/resume with `is_active`, and delete with a confirmation. A new memorized entry can copy an active journal-entry template's lines; Laravel's `?from=` memorize button has no Vue source screen yet. Invoice schedules expose the automation mode; bill schedules always draft. Validation before save mirrors the server's messages (balanced journal lines, account per amount line, contact per schedule, positive quantity, nonnegative price, end date on or after start), and a `422` from the API is shown in the page notice. Lists and show screens call the existing staff routes under `/api/lineledger/companies/{slug}/recurring-journal-entries` and `/recurring-documents/{kind}`; the editors send the projection's `updated` as `expected_updated`. The edit-lease registry has no recurring-journal or recurring-document resource, so these editors skip `useServerEditLock` and rely on optimistic concurrency instead. `web/src/views/RecurringJournalsView.test.ts` and `RecurringDocumentsView.test.ts` cover list, create (invoice, bill and template copy), edit with `expected_updated`, pause/resume, and client and server validation messages. Not matched: there is no staff "generate now" endpoint, so that action is absent. Pause and resume re-submit the stored template through `PUT` because there is no status-only endpoint, so a schedule whose contact or line references were deactivated after creation can refuse a pause until it is edited. The show screens do not list generated occurrences because `internal/web` has no projection of documents or entries linked to a schedule; the `show` manifest rows stay `in_progress` with that note, while list/create/edit are `implemented`. Contact pickers load the first 100 active customers or vendors per role rather than Laravel's searchable combo; inline contact creation, contact-driven terms/tax defaults, and class/location line dimensions are not ported because the schedule payloads do not carry those fields. `npm test` passed 59 files / 355 tests, `npm run typecheck` and `npm run build` passed, and `python3 migration/check_parity_manifest.py` passed. `go build ./...` passed. `go test ./internal/web/... -count=1` passed for `internal/web`; the `postingtest` package reported only the concurrent payroll work's unmanifested `payroll_remittances` collection, which this change did not touch.

**Staff payroll screens.** The payroll screens now sit at the Laravel paths: `/:company/payroll` is a hub, `/:company/payroll/employees` and `/employees/:contact/setup` list and edit profiles, `/:company/pay-runs`, `/create` and `/:id` list, calculate and show a run, and `/:company/payroll/reports/{remittances,t4,rl1,roe}` cover remittances and year-end. Laravel URLs that differ now redirect: `/:id/edit` opens the calculated detail screen, and the separate PD7A, Revenu Québec and workers’ compensation report pages open the combined remittance screen with that agency selected. `PayRunsView` filters the list by status, creates a run from selected employees and period dates, opens the calculated earnings/deductions preview per employee, recalculates, posts with the account mapping and voids; the same screen lists company payroll cheques and can void one. `PayrollEmployeesView` saves province, pay frequency and type, rate, TD1 claim amounts, additional tax, annual deductions, exemptions, dates, workers’ compensation and recurring earning/deduction items through the existing profile and recurring-item routes. The SIN is submitted once, cleared from component state before the request starts, and afterwards only `••• •••` plus the last three digits is rendered; the tests assert the full value never appears in the mounted HTML. `PayrollRemittancesView` records a CRA, Revenu Québec or workers’ compensation remittance against a bank account, previews the posted agency summary, and reverses a paid row. `PayrollSlipsView` loads a tax year, shows each T4 or RL-1 slip and totals, finalizes/unlocks the snapshot and downloads the XML through the authenticated staff client; `PayrollRoeView` builds the ROE from an employee, last day and reason and downloads the ROE Web XML.

The new read-only `internal/web/payroll_profiles.go` projects `GET /payroll/profiles` and `/payroll/profiles/{contact}` so the list and editor can load saved profiles without ever returning `sin_encrypted`; the write path stays in `internal/ledger`. Pay runs, employee payroll profiles, remittances and slips are not registered in `internal/editlock/editlock.go`, so those editors do not take `useServerEditLock` and rely on the server’s status and conflict checks. Not matched: the Go API has no pay-stub or payroll-cheque print/PDF route, no standalone printable PD7A, Revenu Québec or workers’ compensation statement, and no T4/RL-1 PDF or CSV export; the ROE PDF export is also absent. The pay-run list projection omits Laravel’s employee count, and there is no dry-run calculation endpoint, so Create calculates and stores a draft before the preview appears. Verification: `npm test` passed 64 files / 382 tests, `npm run typecheck` and `npm run build` passed, `go build ./...` and `go vet ./...` passed, `go test ./internal/web/... -count=1` passed (the payroll posting test now also reads the profile list and one profile and asserts neither response contains the SIN), and `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=142, in_progress=165, planned=365`.

**Employee self-service portal.** `internal/ledger/employee_portal.go` and `employee_portal_time_off.go` add the employee-only service path, and `internal/web/employee_portal.go` mounts `/api/lineledger/portal/employee/{slug}` with the dashboard, address, time, time-off, pay-stub PDF and logout routes. `internal/web/employee_portal_staff.go` adds the Payroll-section staff invite and pay-stub preview. Sign-in is the existing native PocketBase email OTP on `employee_portal_accounts`: a one-time, expiring, hashed code; the same dummy 200 for known and unknown emails; single-use redemption (the concurrent proof is `TestConcurrentSingleUseChallengeRedemption`); and no emailed link, so a GET cannot consume anything. The employee portal has no password form (the Laravel optional portal password is not ported), and no emailed code is accepted where a staff password is required. Every request re-authorizes the live portal account and its active link for the route company, then rechecks that the linked contact is still an active employee, is not soft-deleted, has an active payroll profile, and still owns the portal account's mailbox. A deactivated, archived, merged (soft-deleted source) or re-emailed contact loses the next request even while its token lives. A staff token, a customer token, an employee of another company and a customer-only contact are refused. `POST /api/lineledger/portal/employee/{slug}/logout` rotates the portal account token key and records `employee_portal_logged_out`, so the old token is rejected server-side; this ends every session for that portal identity, stronger than Laravel's current-session invalidation.

Auth changes in this slice: (1) portal OTP requests now carry a five-per-mailbox-and-client-address-fifteen-minute limiter on top of PocketBase's native per-IP rule, for both the customer and employee portals; (2) `POST .../logout` rotates the employee portal account token key so the session ends server-side; (3) every employee portal request rechecks that the portal account mailbox still matches the contact, so a re-emailed contact loses the old mailbox immediately; (4) every request rechecks the active contact, active payroll profile, active company and Payroll section, so deactivation, archiving or termination ends the current session at once; (5) no password was removed or replaced, and no emailed code is accepted where a staff password is required. The employee portal remains OTP-only with no password form, matching the port's approved customer-portal mechanism. The dashboard and `GET .../pay-stubs` expose only the signed-in employee's posted/paid pay statements, the latest year-to-date gross, deductions and net, and accrual balances. `GET .../pay-stubs/{id}/pdf` renders the owned statement through `internal/reporting.EmployeePayStubDocument`; another employee, another company, a draft, a voided run and a calculated run are 404 on the portal. The staff preview at `GET /api/lineledger/companies/{slug}/pay-runs/lines/{id}/stub` uses the same ledger projection and renderer, hides only a draft or voided run, and the test decodes both PDFs' streams and requires identical content. The PDF includes gross, deductions, net, employer contributions, vacation accrual and year-to-date gross/deductions/net.

`GET/PUT .../info` exposes and edits only the six Contact mailing-address fields. The strict decoder refuses pay, tax, role, approver and status keys, the encrypted tax identifier is never read or returned, and the security event records field names only. The US port has no TD1/W-4 columns, so Laravel's TD1 claim fields are not offered. `GET/POST/PUT/DELETE .../time` forces the signed-in contact and Pending, refuses a client-supplied status, rate, location or contact, permits a billable customer/service and class exactly as Laravel does, and refuses an edit or delete once the entry is approved, billed or pulled into a pay run. The portal also refuses a date on or before the company lock date (`ledger.CompanyToday` is used for company dates); Laravel does not check the lock date on time entries. The audit rows name the employee actor and include the created snapshot or the changed values. `GET/POST .../time-off` returns assigned/default policy balances, the live projection, the employee's own requests and the optional approved-absence team calendar. Submission forces the contact and Pending, accepts only an assigned or company-default active policy, validates Mon–Fri working days and the one-year span, and queues `payroll.time_off_submitted` through `ll_outbox` in the same transaction. The notice goes to the designated approver when they are an active member, otherwise to every active Payroll member; it is deduped per request/recipient and rechecks the company, user, membership, Payroll section (for fallback recipients) and pending status at send.

Vue: `PortalView` keeps the OTP sign-in and mounts `EmployeePortalDashboard`, `EmployeeInfoView`, `EmployeeTimeView` and `EmployeeTimeOffView` at `/my-pay/{company}`, `/info`, `/time` and `/time-off`. `PayrollEmployeesView` gains the Payroll-section "Send portal invite" button (the invite email points at `/my-pay/{slug}/login` and carries no token), and `PayRunsView` downloads the staff pay-stub preview. `PortalSelfService.test.ts`, `portal/api.test.ts` and `routes.test.ts` cover the screens, the API paths and the routes. The Go test `TestEmployeePortalAuthIsolationAndPayStatements` plus the info, time, time-off, logout and staff tests cover the server behavior, cross-employee and cross-company 404s, the no-store headers, the sanitized security event, the outbox row and the byte-identical PDF content.

Not matched: the port has no employee-portal password or magic-link token, so Laravel's password form, forgot-password link and `portal_login_links` table are not ported; the login is the same OTP flow as the customer portal. Laravel shows a masked SIN last-three on the statement and exposes TD1 claims; the US port stores no SIN last-4 and has no TD1/W-4 columns, so neither appears. The portal pay-stub URL is an API path (`/api/lineledger/portal/employee/{slug}/pay-stubs/{id}/pdf`) rather than Laravel's `/my-pay/{company}/pay-statements/{payRunLine}/pdf`; the SPA route is unchanged. The team calendar is a month grid with approved absences only, without Laravel's policy-category colors because the port's policy rows carry no category. A portal time entry on or before the company lock date is refused (stricter than Laravel). Logout ends every session for the portal identity rather than the current one. Laravel's magic-link request throttle included the company in its key; the port's shared portal OTP limiter keys on the mailbox and client address (five per fifteen minutes) because the OTP request body has no company, and PocketBase's native per-IP auth rule remains the outer guard. Employee portal accounts can be linked to more than one company when the same email is enrolled in each (the shared portal identity model); each request is scoped to the company in the URL and its active employee link, so no request reads another company's data. A contact merge does not repoint the durable portal link to the survivor (the same deliberate customer-portal policy): the merged source stops at once, and the survivor is enrolled on the next staff invite. The copied Employee portal docs page still describes Laravel's password and magic-link sign-in and the Canadian SIN/T4/RL-1 details; it was left as the Laravel reference page rather than rewritten for the port. The Vue time calendar opens the log form when a day is selected; Laravel's separate day panel with per-entry actions is folded into the list view. The OTP request limiter is in-memory per process, so several app processes do not share one budget; PocketBase's native per-IP rule still applies on every process.

Verification: `gofmt -l cmd internal migrations` returned no files; `go vet ./...` passed; `go test ./... -count=1 -timeout=40m` exited 0 (all packages, including `internal/web/postingtest`, `internal/auth` and `migrations`); focused `go test ./internal/web/postingtest -run 'TestEmployeePortal|TestPortal' -race -count=1` exited 0; `go test ./cmd/lineledger -run TestServeStarts` exited 0; `npm test` passed 107 files / 572 tests; `npm run typecheck` and `npm run build` passed; `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=378, in_progress=168, planned=87, retired=40`; `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`); `govulncheck ./cmd/lineledger` reported no vulnerabilities; and `git diff --check` exited 0. Mutation checks in a copy outside the checkout: contact active/employee, mailbox binding, profile active, entry pending/consumed, pay-run lock, own-entry ownership, company lock date, portal stub status, stub contact filter, stub by-id ownership, strict decoder, forced Pending, time-off notice, policy availability, server logout, the portal no-store header and the OTP per-email limiter each killed a focused test. The staff-preview handler's Payroll-section mutation alone survived because the ledger service re-authorizes with the same section; removing that second gate killed the test.

**Estimates.** Migration `1795700301` adds locked `estimates` and `estimate_lines` collections and appends `estimates` to the `edit_locks.resource` allowlist. `internal/ledger/estimates.go` saves a non-posting quote with an `EST-000001` number, customer PO, memo, customer message, optional expiry and terms, primary and secondary sales tax, and a percentage or fixed line discount. Line gross truncates toward zero and tax applies to the discounted subtotal through the existing sales-tax helpers; nothing touches the general ledger. Status follows `EstimateStatus`: pending, accepted, rejected, converted, with `expired` derived at read time for a pending quote past its expiry, and accept/reject are the same no-ops on ineligible rows as the Laravel show actions. A converted quote is locked from edit and delete and cannot convert again. Conversion calls `SaveInvoice` (draft, unposted) or `SaveSalesOrder` on a transaction-bound service, links `converted_invoice` or `converted_sales_order`, and marks the estimate converted; it is one-way. Staff routes live under `/api/lineledger/companies/{slug}/estimates` with list, show, create, edit, delete, and accept/reject/convert actions, all behind the customers section and the staff lease. The Vue screens sit at the Laravel paths `/:company/estimates`, `/create`, `/:id`, and `/:id/edit`, show the derived status, calculate discounted totals client-side, and offer accept, reject, convert to invoice, convert to sales order, edit and delete. `internal/ledger/estimates_test.go` mirrors `tests/Feature/Sales/EstimateTest.php`, `EstimateConversionTest.php`, and `ConvertEstimateToSalesOrderTest.php`; `internal/web/postingtest/estimates_test.go` covers the HTTP surface and `web/src/views/EstimatesView.test.ts` covers the screens. Not matched: estimate line class/location/fund dimensions have no collections, the estimate print/PDF row stays planned, invoice and sales-order line discounts/service dates have no fields in the shared save inputs so a discounted quote is refused at conversion instead of overstating the customer's document, the sales-order conversion does not carry `customer_po` because that column is absent, and a zero-quantity quote cannot convert because `SaveInvoice` refuses a non-positive total. Verification: `npm test` passed 70 files / 394 tests, `npm run typecheck` and `npm run build` passed, `go build ./...` and `go vet ./...` passed, and the estimate tests plus `./migrations/`, `./internal/editlock/`, `./internal/access/` passed. A full `go test ./...` run passed every package except `internal/auth`'s load-sensitive concurrent-challenge test, which passed when rerun alone; `python3 migration/check_parity_manifest.py` and `python3 migration/check_schema_map.py` passed.



**Saved reports, combined report groups and report email schedules.** The Vue screens now cover the report-administration APIs in `internal/web/saved_reports.go`, `report_groups.go` and `report_email.go`. `SavedReportsView` lives at the Laravel path `/:company/reports/memorized` and lists memorized reports, saved report groups, favourites and email schedules. It creates, edits and deletes memorized reports (name, catalog report key, saved query parameters as JSON, group membership), toggles favourites against `/reports/favorites`, creates and deletes saved groups, and creates/edits/deletes report email schedules with recipients, subject, message, frequency, start date, day-of-month anchor, end rule and XLSX attachment. Each schedule can reveal its durable send history from `/reports/email-schedules/{id}/history`, including scheduled date, state, sent flag, finish time and error. `ReportGroupsView` lives at the Laravel cross-company paths `/settings/report-groups` and `/settings/report-groups/:group/edit`; it lists groups with currency and member companies, creates a group from two or more companies, edits group name and company membership with the revision check, and deletes a group. The report catalog links to both screens, adds favourite toggles to every available report card (against `/reports/favorites`), and the existing catalog test targets the report links explicitly. All strings are English. `web/src/reports/saved.ts` and `web/src/reports/groups.ts` hold the bearer-token API clients; `SavedReportsView.test.ts` (5 cases) and `ReportGroupsView.test.ts` (4 cases) cover list, create, edit, favourite toggle, group membership and send history. Management-package screens remain open; the API already exists.

Verification: `npm test` passed 73 files / 411 tests, `npm run typecheck` and `npm run build` passed, and `python3 migration/check_parity_manifest.py` passed. `go build ./...` and `go vet ./...` passed. The full Go suite also exposed that migrations `1795700300`/`1795700301` create `journal_entry_template_lines` and `estimate_lines` after `1795700210` had already added the dimension fields, so the template-line projection queried a missing `class` column. Migration `1795700302_late_reporting_dimension_lines` re-applies the optional class/location/fund fields idempotently to those late collections. `go test ./... -count=1` then passed, including `internal/web/postingtest` and `migrations`.

**Flaky portal OTP and auth-concurrency tests.** Both intermittent failures had the same timing dependency, in test synchronization around PocketBase's background mailer rather than in product auth logic. `request-otp` creates the OTP, then hands the message to `routine.FireAndForget`; `mails.SendRecordOTP` makes the captured message visible first and only then saves the OTP's `sentTo` field. Native `recordAuthWithOTP` marks the record verified only when `otpSentTo` matches the record email, so redeeming a code as soon as the test mailer saw the message could read an OTP whose `sentTo` write had not committed. The auth then skipped the `verified = true` upgrade and the staff or portal AuthRule returned `403`. Under full-suite load the writer goroutine routinely lost the race; on an idle machine the 5 ms poll usually let it win, which is why focused reruns passed. A deterministic probe that delayed the OTP model update by 200 ms reproduced `good=0 bad=10` (ten 403 responses). Both test harnesses now make `requestOTP` wait until `FindOTPById(otpId).SentTo()` equals the requested email before returning, so the test waits on real persisted state instead of assuming the goroutine finished; the same probe then reported `good=10 bad=0`. No product code changed. Repeat runs after the fix: `go test ./internal/pbproof/ -run TestPortalOTPOnlyAndCollectionSeparation -count=20 -race` passed (111 s) and `go test ./internal/auth/ -run TestConcurrentSingleUseChallengeRedemption -count=20` passed (427 s), alongside a race-enabled run of the concurrency test (610 s, pass).

**Bank statement formats, PDF extraction and protected originals.** `internal/bankstatement` now reads legacy binary `.xls` statements through the same first-sheet, header-normalization, mapping-detection and commit path as CSV/XLSX. The Compound File container is opened with `github.com/richardlehane/mscfb`, which was already in `go.sum` as an Excelize dependency, and a bounded BIFF8 decoder handles BOUNDSHEET sheet selection, DATEMODE, FORMAT/XF date styles, SST/CONTINUE shared strings, LABELSST/LABEL/RSTRING/NUMBER/RK/MULRK/FORMULA cached results and BOOLERR, with limits on stream bytes, columns and cell bytes. BIFF5 and older workbooks return `ErrLegacyXLS`; BIFF `FILEPASS` and OOXML `EncryptionInfo`/`EncryptedPackage` containers return `ErrEncryptedWorkbook`. No new third-party module is required: `go mod tidy` only promotes `mscfb` from indirect to direct.

PDF statements use the deterministic tier of Laravel's two-tier design. `PDFTextExtractor` is a small interface; `PdftotextExtractor` runs `pdftotext -layout -nopgbrk <path> -` with `exec.Command` (never a shell), a 60-second timeout, a 16 MiB extracted-text cap, and a 0600 scratch file that is removed after the parse. `PDFParser` rejects non-PDF bytes, returns `ErrPDFExtractorMissing` when poppler is absent, and otherwise structures the text with a port of `PdfTextStructurer`: balance-delta signing from an opening balance, the trailing-amount fallback, year inference for bare month/day dates, opening/summary row skipping, description slicing, and the last running balance or labelled closing balance. Scanned image PDFs and true user-password PDFs return Laravel's CSV/OFX guidance. The staff API surfaces the missing-dependency error as `503` and the layout errors as `422` with the user-facing message. `deploy/pocketbase/Dockerfile` installs `poppler-utils` in the Alpine runtime, and `docs/operator-runbooks.md` section 9 records the check, the limits and the fallback behaviour.

Password-protected workbooks match Laravel: OpenSpout's XLSX/XLS readers have no password option and the Laravel import UI never sends one, so the port refuses encrypted OOXML and BIFF workbooks with `ErrEncryptedWorkbook` and the staff message "Remove the workbook password before uploading it." No password field exists in the upload request (unknown JSON keys are rejected), and no password value is stored or logged.

Migration `1795700303` adds the protected `bank_statement_imports.file` field (20 MiB, `Protected: true`). `PreviewBankStatementImport` stores the original bytes with the staged header, including the `needs_mapping` branch, and `BankStatementImportResult`/`Summary` expose `original_file`. Staff read the exact upload through `GET /api/lineledger/companies/{slug}/bank-statement-imports/{id}/original` after the normal banking-section authorization check; the native `/api/files` route stays blocked and a cross-tenant request is `404`. The Vue upload and remap file inputs now accept `.xls` and `.pdf`, and `sourceFormatFromFilename` maps `.xls` to the Excel workflow and `.pdf` to PDF.

Tests: `TestXLSParserSingleSignedFirstSheetOnly`, `TestXLSParserDebitCreditBlankCells`, `TestXLSParserMalformedAndLegacyVersions`, `TestBIFFEncryptionAndOldVersionRejected`, `TestDecodeRKNumbers`, `TestPDFStructuresSingleSignedText`, `TestPDFStructuresDayFirstAndParenthesised`, `TestPDFStructuresBalanceDelta`, `TestPDFStructuresIgnoresLinesWithoutLeadingDate`, `TestPDFStructureUsesLabelledClosingBalance`, `TestPDFParserErrorsAndExtractorSelection`, the poppler-gated `TestPdftotextExtractorReadsGeneratedPDF`, `TestBankStatementImportLegacyXLSAndOriginalFile`, `TestStaffLegacyXLSAndOriginalFileDownload`, `TestStaffPDFStatementDependencyOrLayoutError` and `TestStaffBankStatementPasswordOptionRejected`. Fixtures `legacy_single_signed.xls`, `legacy_debit_credit.xls`, `pdf_single_signed.txt`, `pdf_day_first.txt` and `pdf_balance_delta.txt` are synthetic. Verification: `go build ./...`, `go vet ./...` and `gofmt -l` over the touched files are clean. `go test ./internal/bankstatement/ -count=1`, `go test ./internal/ledger/ -run BankStatement -count=1`, `go test ./internal/web/postingtest/ -run 'BankStatement|StaffLegacyXLS|StaffPDF' -count=1`, and `go test ./migrations/ -count=1` pass. The full `go test ./... -count=1` run reported three failures: one stale PDF-unsupported expectation in this slice (`TestBankStatementImportTenantIsolationAuthAndReauth`, now updated and passing in the targeted rerun) and two tests owned by the concurrent deposit/sales-receipt work (`TestSalesReceiptUndepositedFundsAndReports` and `TestStaffBankingAssetAndTemplateActionsEnforceEditLeases`), which now expect `409`/`423` but receive `422`/`500` from the in-flight `internal/ledger/v1_banking.go` and `internal/web/banking_documents.go` changes; this change does not touch those files. In `web/`, `npm test` passed 76 files / 427 tests, `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=10, implemented=227, in_progress=174, planned=226, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

Not matched: there is no AI PDF fallback (Laravel tier 2 is optional and off by default), no BIFF5 or BIFF2-4 reader, and no password decryption because Laravel has none. `.xls` formulas use their cached results, and a formula with no cached string is stored empty like the XLSX reader does. The import detail screen does not render a download control for the protected original; staff clients and operators can call the `/original` route directly.

**Budgets and test time.** The ledger suite built a fresh PocketBase app and applied every migration in every case, so `go test ./internal/ledger` took 562.46 s without the race detector. `internal/pbtest` now builds one migrated data directory per test binary, closes it, and copies it into each case's own `t.TempDir()`; every case still has separate databases, connections and storage, and the migration tests keep running the runner themselves. The ledger package uses it through its two setup helpers and now takes 71.16 s (67.34 s inside the full suite). The same template is used by the 110 tests in `internal/web/postingtest` (293.96 s to 16.24 s), the `internal/apiv1` fixture (323.14 s to 40.05 s), and the shared fixtures in access (29.21 s to 5.40 s), auth (73.44 s to 16.64 s), jobs (16.42 s to 3.70 s), maintenance (30.91 s to 3.94 s), mcp (41.53 s to 4.59 s), scheduler (27.53 s to 3.82 s), editlock (59.93 s to 9.09 s) and audit (70.58 s to 4.58 s). With `-race`, `./internal/ledger` takes 1041.74 s. `.github/workflows/migration-parity.yml` now runs four race shards (`ledger`, `http`, `api`, `rest`), each with `-timeout=35m`, and allows 60 minutes for the job.

Migration `1795700500` adds Laravel's optional class/location scope to `budgets` and appends `budgets` to the edit-lock allowlist. The staff API now projects `record_id`, scope ids, notes and account count; validates a 255-character name, a 2000–2100 fiscal year, company-owned class/location ids, unique accounts, twelve monthly amounts and at least one account on create; soft-deletes under the lease; duplicates a budget with its lines; and serves prior-year actuals for the form's seed (`GET /budgets/seed`). Laravel's all-zero-row skip is copied. `BudgetVsActual` and `BudgetVsActualByMonth` fall back to the budget's class/location when the report does not choose one. Vue screens at `/:company/budgets`, `/create` and `/:budget/edit` list, create, edit, duplicate and delete, seed from blank, prior-year actuals or another budget, and send the edit lease token and version on update. `web/src/views/BudgetsView.test.ts` and `internal/web/postingtest/budgets_test.go` cover list, create, edit, delete, duplicate, seed, validation, the reports-section gate, scope filtering and the `423` lease refusal; the existing `TestStaffBudgetReportsMatchLaravel` oracle comparison still passes. Not matched: the port has no `features_budgets` company toggle and no budget print/PDF export; budget lines carry no `company` column because their budget owns the tenant; and the report renders in the generic report viewer rather than Laravel's bespoke page layout.

Verification: `go build ./...`, `go vet ./...` and `gofmt -l cmd internal migrations` are clean. `go test ./... -count=1 -timeout=40m` passed in 55.95 s. The `-race` ledger run passed in 1041.74 s, and `internal/apiv1` passed under `-race` in 900.69 s. In `web/`, `npm test` passed 95 files / 503 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=11, implemented=315, in_progress=167, planned=144, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed.

## Medium-tier progress

The production binary embeds the Vue build. An empty `--webDir` serves that copy; a directory still overrides it for local development, and a missing directory still serves APIs only. The image build copies the Vite `dist` over the placeholder before `go build` and no longer passes `--webDir`. `TestEmptyWebDirServesEmbeddedAssets` reads the embedded `index.html`.

`POST /api/lineledger/auth/logout-all` checks the staff password and rotates the token key, which invalidates every other device. The response is `200` with a new `token` signed by the rotated key; that token is the caller's continuing session. The bearer used for the call stops working. `POST /api/lineledger/auth/confirm-password` records `password_confirmed`. Issuing and revoking API keys call `RequirePrivilegedStaff`: a token issued within 10 minutes is enough, and an older live token is accepted for three hours after that confirmation. `internal/auth/recent_test.go` and `internal/web/postingtest/session_test.go` cover the window, a wrong password (`422`), and logout of the other device.

`GET /api/lineledger/companies/{slug}/protected-files/ll_quickbooks_uploads/{id}` streams the staged QuickBooks file after a settings-section company check. A cross-company id is `404`. The native `/api/files` URL for that protected field stays `404`. Reference projections and per-company jurisdiction rules are still open. Compromised-password screening, Turnstile, SMTP, and browser journeys are unchanged.

REST v1 invoices are mounted and advertised in the served OpenAPI document: list, show, create (draft or post), update, post, and delete. Create and update store `customer_po` (migration `1795700200`, max 100). Stored `voided` is returned as Laravel's `void`. Draft delete is `204`; voiding a posted invoice is `200`. The shared accounting-section gate is off `resourceRoute`, so machine routes that use that helper are gated by API-key ability. Domain routes such as banking, inventory, and contacts still honor their section kill switch. `go test ./internal/apiv1/` passed, including `TestInvoicesV1CustomerPOLifecycleAndAbilityGate`.

Invoice update, post, and delete return `423` with `Retry-After` while a staff lease is held (migration `1795700201`, customers section, `invoices:write`). A missing or cross-tenant id stays `404`. Create is not guarded. `TestInvoiceMachineWritesRespectStaffLease` covers that. Still open on invoices: refunds, posted-invoice edits and repost, `sales_rep_id` / `terms_id`, and line tax codes. Home-currency balance is `total_cents - amount_paid_cents`; there is no `reconciled_cents` column.

REST v1 credit memos are mounted and advertised for list, show, create (draft or post), draft update, post, and delete. Stored `voided` is returned as `void`. Draft delete is `204`; voiding a posted credit memo is `200`. Search, status, and sort match the OpenAPI list parameters. A staff lease returns `423` with `Retry-After` on update, post, and delete (migration `1795700202`). Keys need `credit-memos:read` or `credit-memos:write`; `sales:read` can show a memo and `invoices:write` cannot. `TestCreditMemosV1LifecycleAbilityAndEditLock` covers this. Refunds, posted repost, and `sales_rep_id` are not implemented.

Credit memo lines accept a quantity from -1,000,000 to 1,000,000. The staff API and Vue form allow 0 on a line; REST v1 refuses 0, including `"0.00"`, `"-0.0"`, and a value that rounds to 0.0000. The API refuses a pre-tax subtotal of zero or less before save (`422`, `lines`: "The credit memo total must be greater than zero."). The staff API refuses a tax-inclusive total of zero or less the same way, also before save, so a rejected draft update leaves the memo unchanged. A negative-quantity line is stored at four decimal places and posts as a credit to its account; negative line tax credits tax payable. Void reverses that credit. `TestCreditMemoV1NegativeQuantities`, `TestCreditMemoNegativeQuantitiesAndNonPositiveTotal`, and `CreditMemosView.test.ts` cover this. Posted credit-memo repost is still open.

REST v1 receipts, sales orders, bills, bill payments, and transfers are mounted and advertised. Receipts create, update, and post through the existing customer-receipt service, including applications to the same customer's posted invoices; voiding a posted receipt restores those invoice balances. Sales orders do not post. Fulfillment creates a draft invoice linked to the order line, and effective status is open, partial, closed, or cancelled from the live invoiced quantity. Bills and bill payments keep the existing foreign-currency posting rules and return `422` for an unsupported currency or a missing rate. Transfers post a balanced home-currency bank-to-bank journal and refuse a foreign account or unequal amounts. Update, post, and delete on all five return `423` with `Retry-After` while a staff lease is held (migration `1795700203`). Stored `voided` is returned as `void`. Draft delete is `204`. `TestReceiptsV1ApplicationsAbilityAndEditLock`, `TestSalesOrdersV1FulfillCancelAndEditLock`, `TestBillsAndPaymentsV1PostVoidFXAndAbility`, and `TestTransfersV1PostVoidAndHomeCurrency` cover this. Not matched: posted repost for receipts, bills, and bill payments; receipt refunds and `refunded_cents`; sales-order line tax, items, and terms; bill line tax and `terms_id`; cross-currency transfers and exchange gain or loss. Fulfillment invoices use the UTC date.

The profile page offers “Sign out other devices”. It posts the password to `POST /api/lineledger/auth/logout-all` and stores the returned token as the continuing staff session. A refused password (`422`) leaves the current token in place. `web/src/auth/logout-other.test.ts` covers both. Later medium-tier items (transfers UI, the rest of the sales and purchasing documents, attachments, banking leftovers, company settings, PDFs, portals, mail, nonprofit) were not started.

**Verification.** `go build ./...`, `go vet` on `internal/ledger`, `internal/apiv1`, `internal/web`, and `internal/web/postingtest`, and `go test ./internal/ledger/ ./internal/apiv1/ ./internal/web/... ./internal/editlock/ ./migrations/` passed. `python3 migration/check_parity_manifest.py` and `python3 migration/check_schema_map.py` passed. Vue `typecheck` and `build` passed, along with the credit-memo, route, and logout-other Vitest files.

Posted invoices, credit memos, receipts, bills, and bill payments can be edited and reposted in place (migration `1795700204`). The existing journal entry keeps its id and number. Lines are deleted and rewritten, account balances move by the difference, and both the original entry date and the new document date are checked against the company lock date. A completed reconciliation on any of those lines returns `422`. A journal line that carries a tax code covered by a filed return returns `422`. Invoice applications are left in place and the total cannot fall below what receipts already applied (`TestPostedDocumentRepostKeepsJournalAndLocks`, mirroring `tests/Feature/Api/V1/InvoiceLifecycleTest.php`). Receipt and bill-payment edits recompute every document they apply to now or applied to before the edit. A refund receipt cannot be edited. Voiding a credit memo or payment that still has a live refund is refused.

`POST /api/v1/invoices/{id}/refund` and `POST /api/v1/credit-memos/{id}/refund` record a posted negative customer receipt (card). The domain also records a draft cheque refund. Refunds store `refunded_receipt_id`, `credit_memo_id`, and `from_invoice_id`. `refunded_cents` counts non-void cheques, including drafts, plus card refunds. A second refund that would exceed the remaining credit is `422`, including when a draft cheque already holds that credit (`TestReceiptRefundsCardChequeAndDuplicate`, mirroring `RefundInvoiceTest`, `RefundCreditMemoTest`, and `CreditMemoRefundTest`). The invoice refund locks the payment, not the invoice.

Sales orders store `item_id`, tax codes, and `terms_id`, and tax is calculated at the line's rate. Fulfillment copies the item, tax codes, and recalculated tax onto the draft invoice, dates that invoice in the company time zone, and sets the due date from the order's terms (`TestSalesOrderTaxTermsAndCompanyDate`, mirroring `SaveSalesOrder` and `FulfillSalesOrder`). Bills accept item lines and `terms_id` (due date is the bill date plus the term's days when `due_date` is omitted). Per-line bill tax codes stay `422`.

`sales_rep_id` is stored on invoices and credit memos and must be an employee. `terms_id` is stored on invoices. Still refused, and still unmatched: invoice and credit-memo line `item_id` / `tax_code_id` / `secondary_tax_code_id`, `form_style_id`, per-line bill tax codes, cross-currency transfers, and inventory cost layers. Staff PUT and POST of these documents use the same domain save and repost.

Invoice and credit-memo lines now store `item_id`, `tax_code_id`, and `secondary_tax_code_id` (migration `1795700205` adds those columns to credit-memo lines; invoice lines already had them). A blank line adopts the item's income account, description, price, and usable sales tax codes. A line that already has a price keeps that price and its tax codes. Primary and secondary tax are each `TaxCalculator` rounding on the same pre-tax subtotal — secondary tax is not compounded — and posting credits each agency's payable account (`Sales tax` on an invoice, `Sales tax reversal` on a credit memo). Uncoded tax still uses the system tax payable account. Repost and void follow those legs. A sales-order fulfillment invoice posts the copied item and tax. Inventory-tracked items return 422 (`ErrInventoryTrackedSale`): Laravel posts cost of goods sold from cost layers, and the inventory service does not return a sale-issue cost, so those items are refused instead of posting a zero cost. `form_style_id` stays refused because there is no form-styles collection. Bill line tax was left to the concurrent purchasing work. `TestInvoiceAndCreditMemoLineTaxAndItems` mirrors `InvoicePostingTest`, `InvoiceSecondaryTaxTest`, `InvoiceItemPickKeepsPriceTest`, and the negative-quantity sales-by-item case.

Staff transfers are `GET/POST/PUT/DELETE /api/lineledger/companies/{slug}/transfers` plus post and void actions. The Vue screen at `/{company}/transfers` lists, creates, edits, posts, and voids home-currency transfers and takes an edit lease on the editor and on post/void (`TransfersView.test.ts`). The account register accepts a `source` filter, keeps the running balance, and links a row to its source document when the journal names one. Cross-currency transfers stay refused.

**Negative document lines.** Invoice, bill and sales-order lines now accept a negative unit price, like Laravel's `TaxCalculator::line` and `intdiv` math: the line stores a signed subtotal and tax, and quantity × price still truncates toward zero. REST v1 invoices take `unit_price_cents` from −999,999,999,999 to 999,999,999,999 and a net-credit or zero pre-tax subtotal returns `422` on `lines` with "The invoice total must be greater than zero. Use a credit memo for a net credit." (`TestInvoiceV1NegativeLinePostsRepostsAndVoids`, `TestInvoiceV1NetCreditAndUnitPriceBounds`, mirroring `tests/Feature/Api/V1/CreateInvoiceTest.php` and `InvoiceLifecycleTest.php`). REST v1 bills and sales orders keep Laravel's `min:0` request rule (`TestBillsAndSalesOrdersV1KeepZeroUnitPriceFloor`), while the shared ledger save path accepts the signed lines the staff forms and `SaveBill`/`SaveSalesOrder` send. Posting flips each signed leg: an invoice discount debits its contra-revenue account and reduces the agency tax credit, and a bill discount credits the expense account and can credit the agency payable when its negative input tax exceeds the positive lines' tax (`TestInvoiceNegativeLinePostsNetAndTaxLegs`, `TestBillNegativeLinePostsCreditedExpense`, `TestSalesOrderDiscountLineFulfillsAndPosts`, `TestMixedSignLineTaxRoundingBoundary`). A foreign invoice converts both signs at the locked rate and keeps the foreign memo on each line (`TestForeignInvoiceDiscountLine`). Repost rewrites the same journal with the new signed legs and void reverses every leg (`TestInvoiceV1NegativeLinePostsRepostsAndVoids`). The Vue invoice and bill totals show signed lines; REST requests still enforce the per-document floors.

### Easy-tier self-review

The critical review found and fixed these defects in the easy-tier work:

- `web/src/views/SettingsListsView.vue`: the item-category row offered Edit, but Save always called the create route, so editing a category created a duplicate. The edit action is gone and the row stays create-only. The same screen now releases a held lease before a create, opens the tab named by `?tab=`, and keeps the tab in the URL.
- `web/src/router/routes.ts`: Laravel's per-list URLs (`/{company}/settings/lists/tax-codes`, `/items`, `/payment-terms`, ...) had no Vue route and fell through to the not-found screen. They now redirect to the combined screen with the matching tab.
- `web/src/views/JournalEntryTemplatesView.vue`: list, create and edit share one route component, but data loaded only in `onMounted`, so opening Edit from the list showed an empty form and Save overwrote nothing. The view now watches the route and reloads. Inactive templates no longer offer or accept a draft.
- `web/src/editlock/useEditLock.ts`: every heartbeat reported `active: true`, so an abandoned tab renewed its lease forever. Heartbeats now report real interaction, a server `idle` pauses the keeper, and the next interaction re-acquires the lease.
- `internal/apiv1/reference_staff.go`: a stale or replaced edit lease on a reference-list update fell through to `500`; it now returns `409` with the lease state. Deleting a reference row while holding its lease always hit `423` because both the staff wrapper and the v1 adapter checked the same live lease; the wrapper now verifies and releases the caller's token and leaves the adapter's machine guard as the single check.
- `internal/web/journal_templates.go`: a draft from a template silently skipped a line that had both a debit and a credit, dropping an amount. It now refuses that template with `422`. Inactive templates are refused server-side. The draft POST also rejects trailing JSON.
- `internal/web/csp_report.go`: the public report sink had no rate limit, unlike Laravel's 10-per-minute per-IP throttle. It now has a bounded per-IP limiter that drops (but still answers `204` for) excess reports.
- `migration/build_docs.py`: resolved its source and target from the caller's working directory, so running it elsewhere found no pages and overwrote `content.ts` with an empty list. It now anchors to the repository root and refuses to write zero pages.
- `internal/web/reference_lists.go`, `internal/web/inventory.go`, `internal/web/subledger_docs.go`: new projections resolved related public ids without checking the related row's company or joined tax codes without a company predicate. They now return `0`/no row for a cross-company relation.
- Docs and tests: the docs test now checks all 36 pages for a unique title, heading, paragraphs and blocks, and covers ordered lists and callouts. Added `internal/web/csp_report_test.go`, `web/src/editlock/useEditLock.test.ts`, reference-list tenant/section/lease tests, journal-template tenant/section/inactive/dual-sided tests, per-list redirect tests, a five-decimal tax-code editor test, and item-category edit tests. `SettingsListsView.test.ts` uses the real field ids for the tax-code editor.
- Manifest and docs honesty: `web.home`, `web.lists.asset-categories`, `web.lists.payment-methods` and `web.lists.tax-codes` were downgraded to `in_progress` with notes (current-company redirect, CCA class, jurisdiction card flag, and agency auto-created payable account/catalog prefill respectively). The migration-plan rows 32 and 38, the checklist status table and the operator runbook's logout-all note were corrected.

Found but not fixed (owned by the concurrent v1/ledger work or outside the easy-tier files):

- Only the reference-list and expense staff writes verify a lease token in the transaction. Accounts, journals, contacts, items, fixed-asset depreciation/disposal and deposit/cheque actions take a lease and show the blocked state, but the write itself relies on `expected_updated`/revision or no check at all. Moving that into the transaction needs the ledger service hooks.
- The journal-template form has no edit lease because `internal/editlock/editlock.go` has no journal-template resource. Laravel's form uses `GuardsEditLockedForm`. The template draft does not copy account default tax codes, and class/location/fund columns remain deferred.
- Docs text is generated in English only; Laravel's `__()` translations are not applied to the French locale.
- `GET /api/lineledger/companies/{slug}/reference-lists/tax-agencies` cannot auto-create a Tax Payable account the way `SaveTaxAgency` does, and the agency catalog prefill is absent.
- The edit-lease acquire path exposes `changed_at_ms`, but the Vue composable does not reload a form when a save landed between loading the record and taking the lease.

Verification for this review: `go build ./...` and `go vet ./...` passed; `go test ./internal/web/... ./internal/apiv1/ ./internal/editlock/ ./migrations/ -count=1` passed on the settled easy-tier tree. On the final rerun, `./internal/web/...` and `./internal/editlock/` still pass; `./internal/apiv1/` reports two failures from the concurrent invoice/credit-memo edits (`TestCreditMemosV1LifecycleAbilityAndEditLock` and `TestInvoicesV1CustomerPOLifecycleAndAbilityGate`), and `./migrations/` fails only `TestPhase1MigrationsFreshInstallIdempotentAndReversible` after the concurrent v1 agent added migration `1795700204` without updating the expected list in `migrations/migrations_test.go`. I did not edit those shared files. In `web/`, `npm test` passed 53 files / 332 tests, `npm run typecheck` passed, and `npm run build` passed; `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=99, in_progress=142, planned=431`, and `python3 migration/check_schema_map.py` passed.

**Recurring schedule gaps and soft-deleted drafts.** Migration `1795700206` appends `recurring_journal_entries` and `recurring_documents` to the `edit_locks.resource` allowlist, and migration `1795700207` adds `sales_orders.deleted_at` and `transfers.deleted_at`. Both recurring editors and show screens now take `useServerEditLock`; template saves, deletes, pause/resume, and Generate now send the lease token and version, and the staff handlers check `BeginStaffWrite` inside the write transaction. The shared recurring-document lease narrows by `document_kind`, so an invoice schedule needs customers and a bill schedule needs vendors.

Staff routes now include `GET .../{id}/generated`, `POST .../{id}/generate`, `POST .../{id}/pause`, and `POST .../{id}/resume` for both schedule types. Generate now calls an exported `maintenance.GenerateRecurringOne`, which reuses the scheduled job's draft builder, posting mode and auto-post period-lock degradation, records the same `ll_recurring_occurrences` row before advancing the cursor, and enqueues the post-and-email outbox intent. A duplicate scheduled date returns `422`; a paused schedule returns `422`; a live member lease returns `423`. The generated lists read `journal_entries.recurring_journal_entry`, `invoices.recurring_document`, and `bills.recurring_document`, newest first and excluding soft-deleted documents.

Every draft destroy path (`DeleteDraftInvoice`, `DeleteDraftCreditMemo`, `DeleteDraftCustomerReceipt`, `DeleteDraftBill`, `DeleteDraftBillPayment`, `DeleteSalesOrder`, `DeleteDraftTransfer`) now sets `deleted_at` and keeps the row, so the unique company/number index keeps the number reserved. Readers changed to treat a soft-deleted row as absent: `findCompanyRecordByPublicID` (defensive `ErrDocumentNotFound` for every ledger lookup), staff `listSubledgerDocs`, REST v1 invoice/credit-memo/receipt/bill/bill-payment list and detail filters, sales-order and transfer selects/counts/record lookups, `listTransfers`, the account-register source link, bank-statement suggestion projections, AR/AP aging, receipt/bill-payment application and recompute queries, invoice/bill repost refund-source checks, sales-order fulfillment quantity and order lookups, edit leases (`editlock.requireRecord` already refused deleted rows), integrity application joins, and QuickBooks reconstruction/control-contact and FIFO targets. Tests: `TestRecurringJournalGenerateNowPauseAndLease`, `TestRecurringJournalGenerateNowRejectsDuplicateOccurrence`, `TestRecurringDocumentGenerateNowPostingPauseAndLease`, `TestRecurringBillGenerateNowStaysDraft`, `TestDraftSoftDeletesHideRowsAndKeepNumbers`, `TestSoftDeletedInvoiceV1HiddenAndNumberTaken`, `TestSoftDeletedSalesOrderAndTransferV1StayHidden`, plus the updated recurring Vue suites.

Verification: `go build ./...`, `go vet ./...`, `gofmt -l` on the touched Go files, and `go test ./internal/ledger/ ./internal/apiv1/ ./internal/web/... ./internal/editlock/ ./migrations/ -count=1` passed, including the concurrent reporting suite. `npm test` passed 64 files / 383 tests, `npm run typecheck` and `npm run build` passed, and both `python3 migration/check_parity_manifest.py` and `python3 migration/check_schema_map.py` passed. Not matched: there is no restore or undelete action, soft-deleted lines/applications are removed exactly as Laravel's destroy paths do for invoices, credit memos, receipts, bills and bill payments, sales-order lines stay in place but are unreachable through the order, and receipt/bill-payment/sales-order/transfer deletes still record no audit event (unchanged from their prior hard-delete behavior).

### US company onboarding and settings

Migration `1795700208` adds the Laravel `companies.settings` JSON document and appends `companies` to the `edit_locks.resource` allowlist. The settings document stores the setup answers (`start_mode`, `start_date`, optional `import_mode`, `charges_tax`), the onboarding block (`enabled`, `completed`, `dismissed`) and `accounting_basis`. The company lease is keyed by the company row itself, so the settings editor takes and releases it through the existing `useServerEditLock` flow; `editlock.requireRecord` special-cases the tenant root.

`internal/companies` is the US company creation command. It validates the name against Laravel's `CompanyName` reserved list (extended with the Vue entry paths), transliterates the slug like `Str::slug`, allocates the next `-N` suffix from the largest existing suffix including soft-deleted companies, and writes the company, creator owner membership and every default in one transaction. A fresh company receives all 33 `AmericanDefaults::accounts()` rows with the same type, subtype, normal balance, system flag and Bank Loan description; a QuickBooks import company receives only the 10 `coreAccounts()` rows. Both branches seed the four payment terms, five payment methods, the State Department of Revenue agency on `2200 Sales Tax Payable`, the TAX and EX zero-rate codes (`applies_to = both`), USD, January fiscal year, the region's timezone and `setup_completed_at`. The API returns `next` as the dashboard for a fresh company or `/{slug}/import-from-quickbooks?mode=` for the import branch. Company settings are owner-only (`settings` section plus owner role), return the in-scope US capabilities (`form_1099`, `vendor_1099_tracking`), and write with `expected_updated` returning `409` on a stale row. The setup options endpoint exposes only US states, the selectable currencies, fiscal months, timezones, bases and region defaults.

The Vue shell adds `/welcome` and `/companies/new` (`CompanySetupView`), `/:company/settings/company` (`CompanySettingsView`) with the Laravel `/settings/companies/{company}` redirect, a "New organization" action on the picker, and the Laravel no-company redirect: `staffDestination` and the router guard send a staff user with no company to `/welcome`, while `/welcome` sends an existing member back to `/companies`.

The Laravel oracle scenario `company-defaults-us` creates `Cedar Ridge Trading` in Washington through `CreateCompany` and captures the company fields, onboarding block, chart rows, payment terms, payment methods, tax agency and codes, inventory defaults and capabilities in `migration/oracles/golden/company-defaults-us.json`. `TestUSCompanyCreationSeedsLaravelGoldenDefaults` compares the Go-seeded rows with that golden; `TestUSImportCompanySeedsOnlyThePostingCore` compares the import core plus the shared lookups. Slug and duplicate behaviour is covered by `TestCompanySlugRulesReservedNamesAndDuplicates` (`acme-1`, `acme-5` soft-deleted and `acme-10` produce `acme-11`), reserved names by the same test, settings by `TestCompanySettingsReadUpdateOwnerAndStaleGuard`, the company edit lease by `TestCompanySettingsWriteRespectsEditLease`, and the current-legal-acceptance gate by `TestCompanyCreationRequiresCurrentLegalAcceptance`. Pure unit tests are `TestUSChartMatchesLaravelAmericanDefaults`, `TestUSCoreChartIsThePostingMinimum`, `TestUSPaymentAndTaxDefaults`, `TestUSCapabilities`, `TestUSRegionsAndTimezoneDefaults`, `TestSlugifyMatchesLaravelStrSlug`, `TestReservedCompanyNamesMatchLaravel` and `TestSlugSuffix`. Vue tests are `CompanySetupView.test.ts`, `CompanySettingsView.test.ts`, `CompanyPickerView.test.ts` and `companies/api.test.ts`, with updated `me`, `HomeRedirectView` and route suites.

Not matched: the condensed wizard does not port organization type, industry, feature toggles, chart selection, the tax-number field, backup restore or invitation acceptance. The 8-step Laravel layout is reduced to organization, start mode and review. Accounting basis is stored on the company but reports still choose accrual or cash per report; Laravel has no persisted company basis. Lock dates use the port's existing `lock_date` (block) plus `warn_date` (confirm) instead of Laravel's single `lock_mode` switch. Fresh setup lands on the dashboard. Owners can open the manual workspace from Accounting.

**Company onboarding verification.** `go build ./...`, `go vet ./...`, `gofmt -l` on the touched Go files, and `go test ./... -count=1` passed. `npm test` passed 66 files / 381 tests, `npm run typecheck` passed, and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=11, implemented=167, in_progress=183, planned=275, retired=39; release_blockers=625; unique_keys=675; planned_tests=675; fixtures=18`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). The Laravel golden was captured with `php migration/oracles/bin/run.php --driver=sqlite --scenario=company-defaults-us --write` on PHP 8.5.9; the runner wrote `migration/oracles/golden/company-defaults-us.json`.

**Purchase orders, receipt conversion and vendor credits.** Migration `1795700209` creates the locked `purchase_orders`, `purchase_order_lines`, `vendor_credits` and `vendor_credit_lines` collections, adds `bills.purchase_order` and `bill_lines.purchase_order_line`, and appends `purchase_orders` and `vendor_credits` to the edit-lock allowlist. Purchase orders store the Laravel header (vendor, `PO-000001` number, date, expected date, terms, ship-to, memo and vendor message), item and primary/secondary tax lines, and cents truncated toward zero with `RoundTowardZero`. `SavePurchaseOrder` refuses to edit once any quantity is billed, and `effectiveStatus` derives open, partial, closed or the sticky cancelled from live linked bill lines. `FulfillPurchaseOrder` creates one draft `BILL-000001` for the requested quantities, writes `purchase_order` on the bill and `purchase_order_line` on each line, refuses over-billing, and copies terms, memo and item/tax references; draft deletion and voiding release the billed quantity because it is summed live. Nothing posts from a purchase order. Posting the draft bill calls the existing inventory service unchanged: tracked-item lines debit the item's inventory asset account, and `billStockReceiptsInTx` records an inbound layer at `(line subtotal + non-recoverable tax) / quantity` (converted at the bill's locked rate when foreign). Bill repost reverses and re-records those receipts, and void reverses them. Vendor credits save drafts (item, service date, tax codes, contact currency) and post `DR Accounts Payable / CR expense or inventory / CR agency tax payable`, flipping signed legs for negative lines, with a foreign rounding plug on the largest credit leg. A posted credit edits and reposts in place on the same journal; void writes a reversing journal dated on the company's current date. Draft deletes are `deleted_at` soft deletes. AP aging now reconciles each vendor to the posted AP control balance in `internal/ledger/aging.go`, so a posted credit lowers the aging total and a void restores it, matching Laravel's `OpenDocumentAgingBuilder`. `PurchaseSummary` nets posted vendor-credit line subtotals into purchases-by-vendor and purchases-by-item, and the Open Purchase Orders report reads the new `purchase_orders` source.

Staff routes live under `/api/lineledger/companies/{slug}/purchase-orders` (list, show, create, update, receive, cancel, delete) and `/vendor-credits` (list, show, create, update, post/repost, void, delete), all behind the vendors section and the staff edit lease on updates and actions. The Vue screens are at the Laravel URLs `/:company/purchase-orders`, `/create`, `/:id`, `/:id/edit` and `/:company/vendor-credits`, `/create`, `/:id`, `/:id/edit`, with English copy in `web/src/i18n/en.ts`. The purchase-order screen lists status and totals, creates and edits headers and lines (items, accounts, quantities, prices, tax codes, terms), shows ordered/billed/backordered quantities, receives selected quantities into a draft bill, and offers cancel and draft delete. The vendor-credit screen lists credits, saves drafts, posts, reposts through edit, voids, and deletes drafts.

Tests: `TestPurchaseOrderLifecyclePartialReceiptAndStatus` mirrors `tests/Feature/Purchasing/FulfillPurchaseOrderTest.php`; `TestPurchaseOrderReceivesStockWhenFulfillmentBillIsPosted` mirrors its tracked-item receipt case and `BillPoster` costing; `TestVendorCreditPostingApplicationAndVoidRestoration` and `TestVendorCreditNegativeLineAndRepost` mirror `tests/Feature/Accounting/VendorCreditPostingTest.php` and the application/void cases in `BillReconcilerTest.php`; `TestStaffPurchaseOrderReceiveConvertAndReport` and `TestStaffVendorCreditPostVoidAndAPAging` cover the staff HTTP surface, the open-purchase-order source query, purchase-report netting and AP aging; `TestStaffPurchaseOrderEditLeaseAndSoftDelete` covers the edit lease and draft tombstone. `web/src/documents/purchasingApi.test.ts` and `web/src/views/PurchasingViews.test.ts` cover the API paths and the list/form/receive/post screens.

Not matched: there is no purchase-order or vendor-credit PDF print route (the manifest print/export rows stay planned), no explicit per-bill vendor-credit application or refund because Laravel has neither (its credit is GL-netted through `BillReconciler`, and the port has no `reconciled_cents` on bills), and no REST v1 resources because Laravel's `routes/api.php` exposes none. Purchase-order and vendor-credit lines do not carry class, location, fund or line-discount dimensions because those columns are absent from the shared document collections. The item picker stores the chosen item but does not prefill its purchase account, description or price because the reference-list projection only exposes SKU and name. Foreign vendor credits support a stored rate and home totals, but the Vue form has no currency override, matching the Laravel form's contact-currency rule.

**Purchase-order and vendor-credit verification.** `go build ./...`, `go vet ./...`, and `gofmt -l` over the touched Go files passed. `go test ./... -count=1` passed, including `internal/ledger`, `internal/web/postingtest`, `internal/reporting`, `internal/apiv1`, `internal/access`, `internal/editlock` and `migrations`; the long-running ledger and posting suites were rerun after the concurrent sales-receipt and estimate work settled, and the one stale invoice-lock expectation from that run passed on rerun. In `web/`, `npm test` passed 70 files / 394 tests, `npm run typecheck` passed, and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=10, implemented=190, in_progress=177, planned=259, retired=39; release_blockers=625; unique_keys=675; planned_tests=675; fixtures=18`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

### Invoice and bill reconciliation

Migration `1795700130` adds integer `reconciled_cents` to invoices and bills.
The staff action closes one document or closes a company's supported balances
oldest first from Open Invoices and Open Bills. It compares tenant- and
contact-scoped document balances with posted AR or AP control lines through the
company's current date. It uses foreign memo cents for foreign contacts and
includes both sides of a journal reversal. Closing and reopening each
document records a signed delta in the audit chain. Cash applications keep
their own paid amount.

Credit memo, vendor credit, customer receipt, bill payment, cheque, and
manual journal voids release unsupported amounts in their posting transaction.
Posting or reposting a refund cheque also releases affected balances.
QuickBooks full-history cleanup reconciles after tagging control lines and
applying FIFO payments. The read-only ledger integrity check reports invalid
or unsupported reconciliation. Staff balances, v1 projections, reports,
aging, reminders, payment applications, and bank-statement bill selection
use the revised open amount.

`TestInvoiceAndBillReconciliationWriteOff`,
`TestInvoiceAndBillReconciliationReleasesVoidedCredit`,
`TestReconciliationReleasesVoidedReceiptAndControlCheque`,
`TestIntegrityReportsUnsupportedDocumentReconciliation`, and
`TestQuickBooksCleanupReconcilesImportedBalances` cover the posting, integrity
and QuickBooks cleanup behavior. The tests cite the Laravel accounting cases they mirror.

### Staff document PDFs

Staff print handlers render invoice, credit memo, estimate, sales order,
sales receipt, customer receipt, bill, reimbursement, bill payment,
purchase order, vendor credit, and voucher cheque PDFs. Bill payments made by
check have a separate voucher endpoint. Open-invoice and activity customer
statements support inline and attachment responses, date bounds, and optional
columns. The native handlers check the selected company, section, and live
membership before loading content. Company print settings support the classic
and airy invoice layouts, embedded company logo, display options, footer,
and payment instructions. The Vue print buttons use the existing staff
session. The invoice form-style editor, standalone receipt/payment and sales
order screens, and customer portal PDF routes remain separate open items.

`TestStaffDocumentPDFContentAndAccess` extracts the PDF text and verifies
document numbers, amounts, line descriptions, tax, terms, addresses,
company branding, statement dispositions, and tenant and section checks.

Verification for the two entries above: `go build ./...`, the focused
ledger and v1 suites, the migration suite, 394 Vue tests, the Vue typecheck
and build, and both Python parity checkers passed. The reconciliation and
PDF integration tests also passed with a temporary Go overlay that pointed
the concurrent sales-receipt test assertions at the renamed discount
fields. Plain `go vet ./...` and `go test ./... -count=1` hit those stale
sales-receipt test fields in the shared tree. The full test run additionally
reported stale estimate-conversion and expense-dimension expectations in
the concurrent dimensions work. The formatting sweep flagged
`internal/editlock/editlock.go` in that work.

**Reporting dimensions and line discounts.** Migration `1795700210_reporting_dimensions.go` creates the locked `classifications`, `locations` and `funds` collections (public id, company, name, active; funds also carry `fund_type` and `is_default`) and adds optional `class`, `location` and `fund` relations to journal, invoice, bill, cheque, credit-memo, estimate, sales-order, stock-adjustment, deposit, purchase-order, vendor-credit, expense, sales-receipt and journal-entry-template lines. The journal-entry-template and estimate lines are created later by migrations `1795700300`/`1795700301`; migration `1795700302_late_reporting_dimension_lines.go` (concurrent work) repeats the idempotent field add after those collections exist, so a fresh database and an upgraded one converge. Migration `1795700211_document_line_discounts.go` adds the missing `line_discount_cents`/`line_discount_pct` columns to invoice, credit-memo, sales-order and bill lines, plus `line_markup_cents`/`line_markup_pct` on invoice lines. `classifications`, `locations` and `funds` joined the edit-lease allowlist, the access manifest and the reference-list routes; the Vue settings screen now has Classes, Locations and Funds tabs, and the per-list redirects work.

`internal/ledger` resolves each line's class, location and fund inside `validateDocLineTotals` (and the credit-memo variant), stores the relation ids in `saveDocLinesInTx`, and projects them back through `DocumentLineResult`. The invoice, credit-memo, receipt, bill, vendor-credit, expense and cheque posters copy class and location onto the revenue or expense leg; AR, AP, tax and bank legs stay untagged, matching Laravel's posters. Manual journals and their templates carry fund because Laravel's SaveJournalEntry does; the document posters do not, and the deposit poster stays untagged like Laravel's. Manual journals, journal-entry templates, recurring journals and their draft generation carry all three dimensions. The report engine already grouped and filtered posted journal lines by class/location/fund through `lineDimensions`; no query change was needed now that the columns exist.

Line adjustments live in `internal/ledger/line_adjustments.go` and mirror `TaxCalculator::line` exactly: the gross quantity × unit price truncates toward zero, markup raises the base, discount reduces it, both percentages round half away from zero, percent wins over a fixed amount, and the discount clamps to the base. `sales_line_tax.go`, `bill_taxes.go`, sales-receipt/credit-memo/sales-order/sales-order-fulfilment/estimate conversion, bill, purchase-order and vendor-credit saves all call it before tax, so the stored `line_subtotal_cents` is net and posting/repost/void need no special case. The estimate conversion refusal is gone; a discounted quote now carries its computed discount and percentage into the draft invoice or open sales order. REST v1 keeps Laravel's request and resource shapes (which do not carry these fields); the staff JSON routes accept them. Vue invoice, credit-memo, sales-receipt, estimate, bill, purchase-order, vendor-credit, expense, journal, journal-template and recurring forms expose the pickers, and the invoice/credit-memo/receipt/bill previews apply the same percentage math.

Tests: `TestLineAdjustmentsMirrorTaxCalculator`, `TestLineAdjustmentRoundingBoundaries`, `TestInvoiceAndBillLineDiscountsAndDimensions` (invoice markup/discount and dimensions, repost of a posted discounted invoice, void, bill discount and dimension legs, discounted receipt and credit memo), `TestEstimateLineDiscountAndTruncation` (both conversions now succeed), `TestDimensionReferenceListsCRUD`, the updated `TestSalesReceipt...` discount assertions, `SettingsListsView.test.ts` dimension tabs, `InvoicesView.test.ts` discount/markup preview and payload, and `salesTax.test.ts` adjustment boundaries. Not matched: there is no Vue sales-order form, so its discount picker is missing; cheque and deposit staff forms do not exist, so their new line relations are reachable only from the schema/poster, not from a screen; Laravel's REST v1 resources do not return dimensions or discounts, so those endpoints stay unchanged; invoice-template lines have no Go collection.

The earlier PDF/reconciliation note above listed stale expectations in the concurrent dimensions work; those were the old estimate-conversion refusal and expense feature-limit tests, and both were updated with the implementation (`TestEstimateLineDiscountAndTruncation`, `TestExpenseServiceExplicitFeatureLimits`), so the shared tree no longer needs an overlay.

Verification for the dimensions and discount work: `go build ./...`, `go vet ./...`, and `gofmt -l` on the touched files were clean, and `go test ./... -count=1` passed every package (`internal/ledger` 577.958s, `internal/apiv1` 315.442s, `internal/web/postingtest` 261.824s, `migrations` 17.738s, `internal/editlock` 57.124s). In `web/`, `npm test` passed 73 files / 411 tests, `npm run typecheck` and `npm run build` passed, and both `python3 migration/check_parity_manifest.py` (`implemented=227, in_progress=174, planned=226`) and `python3 migration/check_schema_map.py` passed.

**Cheque, deposit and sales-order staff screens.** The Laravel paths now have Vue screens: `/{company}/cheques` (list, create, edit, show, print, post, void, delete draft), `/{company}/deposits` (list, create, edit, show, post, void, delete draft) and `/{company}/sales-orders` (list, create, edit, show, print, partial-quantity fulfilment into a draft invoice, cancel, delete draft). The cheque editor takes the bank account, payee contact or free-text name, number, date, memo, and lines with account, line customer/vendor for AR/AP, description, amount, primary and secondary purchase tax, class, location and fund. The deposit editor batches the `GET /deposits/undeposited-sales-receipts` picker and manual signed account lines with class/location/fund. The sales-order editor takes customer, number, dates, terms, sales rep, memo, customer message and lines with item, account, description, quantity, unit price, discount percentage, primary and secondary sales tax, class, location and fund. Every editor holds the staff edit lease from `useEditLock.ts`, sends `X-Edit-Lock-Token`/`X-Edit-Lock-Version` on update, post/void, fulfil/cancel and delete, and displays server field errors from the API.

The staff API backing the screens is mounted by `internal/web/banking_documents.go` and `internal/web/sales_orders.go`: deposit/cheque list, show, create, update and delete plus post/void actions, the Undeposited Funds sales-receipt picker, and sales-order list, show, create, update, delete, fulfill and cancel. Existing posting services are reused unchanged; `V1DepositLineInput` gained a `sales_receipt_id` source so the deposit save path can batch pay-now sales receipts alongside customer receipts. Lease failures return `423` with `Retry-After`, a receipt already on another deposit returns `409`, and missing/cross-tenant ids return `404`. `TestStaffBankingAndSalesOrderDocuments` covers the lifecycle, including posting a sales-receipt deposit and fulfilling one partial sales-order quantity.

Vitest adds `ChequesView.test.ts`, `DepositsView.test.ts` and `SalesOrdersView.test.ts` (list, create, edit with lease headers, post/void or fulfil/cancel, and server validation display). The manifest rows `web.cheques.*`, `web.deposits.*` and `web.sales-orders.*` are `implemented` with those test links. This supersedes the earlier note that there was no Vue sales-order form and no cheque or deposit staff form.

Verification: `go build ./...`, `go vet ./...` and `go test ./... -count=1` passed (including `internal/web/postingtest` 250.210s and `internal/ledger` 561.468s). `npm test` passed 76 files / 427 tests, `npm run typecheck` and `npm run build` passed, and `python3 migration/check_parity_manifest.py` passed (`implemented=239, in_progress=172, planned=216`).

**Document attachments.** Migration `1795700304_create_attachments.go` adds the locked `attachments` collection: a company relation, `attachable_type`/`attachable_id` (the document's public id), `disk`, a protected `file` field capped at 10 MiB, `original_filename`, `description`, `mime_type`, `size_bytes`, `uploaded_by` and autodate columns. The field is `Protected: true` and the collection has no API rules, so PocketBase never serves it from `/api/files`; the access manifest keeps `AllowNativeFileDownloads` false.

`internal/web/attachments.go` mounts `GET/POST /api/lineledger/companies/{slug}/attachments?document_type=&document_id=`, `GET .../attachments/{id}/download` and `DELETE .../attachments/{id}`. It supports Laravel's document types: invoices, credit memos, estimates, sales orders, sales receipts, customer receipts, bills, bill payments, purchase orders, vendor credits, expenses, cheques, deposits, journal entries and bank reconciliations. Every request resolves the live document scoped to the route company, treats a soft-deleted parent as missing, and checks the section that owns it: Customers, Vendors (bills and bill payments refine to Employees for `employee_reimbursement`), Banking or Accounting. Download also accepts the Documents section, matching `AttachmentAccess`'s attachment-index fallback. Cross-company attachment ids and soft-deleted parents return `404`; a live member without the owning section gets `403`.

Uploads accept the Laravel extension allowlist (`pdf`, `png`, `jpg`, `jpeg`, `webp`, `gif`, `doc`, `docx`, `xls`, `xlsx`) and the 10 MB per-file cap. Each upload is content-sniffed: the PDF/image/OLE magic must match, Office Open XML files must contain the expected document/workbook part, and any file whose trimmed bytes start with `<` is refused so a renamed HTML or SVG page cannot be stored. Downloads set `Content-Disposition: attachment` (sanitized filename), `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` and the canonical MIME type. Upload and delete append `attachment.uploaded`/`attachment.deleted` audit rows in the same transaction as the row change.

`web/src/attachments/api.ts` carries the bearer-token client; uploads use `XMLHttpRequest` for real byte progress. `web/src/components/AttachmentsPanel.vue` is the reusable panel: lazy expandable (or always visible on detail pages), list with size, authenticated download, inline confirm-and-delete, and upload with progress and server field errors. It is imported and mounted once on the invoice, credit-memo and bill list rows and on the detail screens for estimates, sales orders, sales receipts, purchase orders, vendor credits, expenses, cheques, deposits, journal entries and bank reconciliations. Expenses are covered by the same panel. English strings only.

Tests: `internal/web/postingtest/attachments_test.go` covers unauthenticated access, upload/list/download/delete on invoices, journal entries, bank reconciliations, vendor bills and employee reimbursements; the wrong-section `403`; the Documents download fallback; cross-company `404`; hidden attachments on a soft-deleted invoice; executable, renamed-HTML and SVG refusal; the 10 MB cap; the native `/api/files` `404`; and the audit rows. `web/src/components/AttachmentsPanel.test.ts` covers listing and downloading, upload progress, upload validation errors, confirmed deletion and the compact lazy-load mode. The manifest rows `web.attachments.download` and `export.attachment-download` are `implemented` with the posting test link, and the checklist item is ticked.

Verification: `go build ./...`, `go vet ./...`, `gofmt -l` over the touched Go files and `go test ./... -count=1` passed (including `internal/ledger` 593.762s, `internal/apiv1` 307.372s and `internal/web/postingtest` 264.104s). In `web/`, `npm test` passed 77 files / 432 tests, `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=10, implemented=241, in_progress=172, planned=214, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

Not matched: the download route always forces an attachment; Laravel's optional `?inline=1` preview for PDFs and raster images is not ported, so staff cannot open a PDF in a new tab from the panel. The panel does not expose Laravel's rename/description metadata editor, the cross-company attachment index or document folders, and there is no backup/restore exporter or inbound-email attachment consumer for the new collection. Upload, list and delete are new staff endpoints because Laravel implemented them as Livewire component actions rather than named routes. The list returns the uploader's record id rather than a joined display name.

### Company members, invitations and branding

Migration `1795700212` adds the Laravel company branding columns (`brand_name`, `brand_initials`, `brand_text_color`, `brand_background_color`, `document_logo_max_height`) and two protected file fields, `logo` and `document_logo` (2 MiB each). `companies.settings` keeps its 256 KiB limit: like Laravel's `Company::documentLogoDataUri`, PDFs read the document logo (or the workspace logo when none is set) from its protected file at render time. Native `/api/files` downloads stay blocked; the staff route streams both marks after a live company membership check.

`internal/auth/membership.go` ports the Laravel member-management commands behind the same `member:update` / `member:remove` permissions (owner-only). `UpdateMemberAccess` accepts a preset role or custom sections, refuses the owner role, refuses changing yourself, blocks demoting the last active owner, stores custom sections only for the custom role, and writes `company_member_role_changed` with from/to roles and sections only when the value actually changes. `RemoveMember` soft-deactivates the membership (`active = false`, `revoked_at`) so an invitation can reactivate the same row, protects the last active owner, writes `company_member_removed`, and rotates the target's `tokenKey` plus pending MFA/OTP so sessions provisioned under the old access level stop on the next request. A role downgrade (lower level or a removed custom section) rotates the token the same way. Live membership, role and section checks still run on every request, so a membership deactivated directly in the database also stops the next request even before the token rotates. These mirror `tests/Feature/Companies/CompanyMemberTest.php`, `MemberSectionAccessTest.php` and `Audit/MembershipSecurityLogTest.php`.

Invitations now default to Laravel's three-day expiry. `ResendInvitation` rotates the hashed single-use token and extends expiry, invalidating the old link; `PreviewInvitation` returns the company, inviter, role, sections and pending/expired/accepted/cancelled state for the public acceptance screen; `SendInvitationEmail` sends the acceptance link through PocketBase's `MailClient`, and logs and skips delivery when SMTP is not configured. `RegisterInvitationUser` is the invitation-link registration path: it requires `registrations_enabled`, an unexpired pending token whose normalized email matches, the Fortify password policy, matching confirmation and the legal acceptance checkbox, records `terms` and `privacy` acceptances and `signup_completed`, creates the staff identity and redeems the invitation in one transaction. Possession of the emailed token is treated as mailbox proof, so the new account starts verified; the response sends the user to the normal password + OTP sign-in. Existing accounts accept through `POST /api/lineledger/invitations/{token}/accept` after sign-in. Reuse, expiry, cancellation and email mismatches return Laravel's validation messages.

`internal/companies/branding.go` saves the branding block and mirrors it into `settings` (`brand_name`, `brand_initials`, brand colors and document height). Uploading or deleting a logo changes only its protected file; `reporting.DocumentPDF.LoadLogo` reads it when an invoice, document or statement PDF is rendered. Brand colors drive the Vue workspace mark preview; the current Go PDF renderer keeps its fixed table palette, so the stored colors are not applied to PDFs.

Staff routes live under `/api/lineledger/companies/{slug}`: members list/update/delete, invitations list/create/resend/revoke, and branding get/update plus logo upload/delete/download. All writes take the existing company edit lease, so the settings screen's lease also guards member, invitation and branding changes. The Vue screen at `/:company/settings/company` now has General, Members, Invitations and Branding tabs; the Members tab lists effective and custom sections, edits roles/sections and confirms removal inline; Invitations sends, resends and revokes; Branding edits the name, initials, colors and document height and uploads both protected marks. `/invitations/:token/accept` renders the public preview, signs an existing user in to accept, or offers invitation-link registration when the registration setting is open. `/register` is the public staff registration page and posts through PocketBase's native users create route with the same registrations and legal gates. All strings are English.

Tests: `TestCompanyMemberManagementRulesAndAudit`, `TestInvitationResendPreviewExpiryReuseAndEmail` and `TestInvitationRegistrationRespectsRegistrationsTermsAndReuse` in `internal/auth/auth_test.go`; `TestStaffCompanyMembersInvitationsAndBranding` in `internal/web/postingtest/company_members_test.go` covers the staff HTTP lifecycle, admin refusal, self-elevation refusal, cross-company member and invitation isolation, token revocation on removal, direct membership deactivation, invitation preview/accept/reuse/expiry, invitation-link registration gates, branding colors, protected logo bytes, no logo copy in `settings`, an embedded image in the invoice PDF and no image after the logo is deleted; `CompanySettingsView.test.ts` (8 cases) covers the general form, members, invitations and branding tabs; `web/src/companies/admin.test.ts` and `invitation.test.ts` cover the clients; `InvitationAcceptView.test.ts` and `RegisterView.test.ts` cover the public screens. The Laravel tests mirrored are `tests/Feature/Companies/CompanyMemberTest.php`, `CompanyInvitationTest.php`, `MemberSectionAccessTest.php`, `tests/Feature/Audit/MembershipSecurityLogTest.php`, `tests/Feature/Auth/RegistrationThrottleTest.php` and the public signup cases in `tests/Feature/Auth/AuthenticationTest.php`.

Not matched: the settings screen stays owner-only, so Laravel's admin-level invitation permission (`invitation:create` / `invitation:cancel`) is unreachable from the UI even though the auth role model still models it. The last-owner guard cannot normally be reached through the API because the only caller with removal permission is another owner, which makes the count at least two; the sole owner is stopped by the self-modification guard, and the service check remains defence in depth. Invitation-link registration marks the account verified from token possession rather than sending a verification email first; this is an accepted difference (owner decision 2026-11-28), since the link only reaches the invited mailbox. Brand colors are stored and previewed in the app chrome but are not read by the current Go invoice/statement renderer, which hardcodes its palette and only reads the logo. There is no queued invitation mail retry, no browser journey through a real SMTP relay, and the invitation resend/revoke UI does not surface the new link when SMTP is disabled.

Verification: `go build ./...`, `go vet ./...` and `gofmt -l` over the touched Go files passed. `go test ./... -count=1 -timeout=20m` passed every package, including `internal/ledger` (579.060s), `internal/apiv1` (306.006s), `internal/web/postingtest` (265.841s), `internal/auth` (64.453s) and `migrations` (15.320s). In `web/`, `npm test` passed 81 files / 448 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=10, implemented=243, in_progress=172, planned=212, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

**Dashboard, section-aware search, navigation and payment reminders.** The staff dashboard at `/{company}/dashboard` is now a real financial overview rather than a link hub. `internal/web/workspace.go` mounts `GET /api/lineledger/companies/{slug}/dashboard`, `POST .../dashboard/actions/dismiss-import-banner` and `GET .../navigation`. The dashboard composes the existing reporting builders (`reporting.CashOnHand`, `reporting.Aging` and `reporting.IncomeStatement`) instead of adding new accounting math, and filters every widget through live section access: a member without Banking receives no cash balances, a vendor-only member receives no AR, and a member without Reports receives no profit summary. It returns cash on hand with a 30-day change, AR and AP control totals with overdue portions, open-invoice and due-this-week counts, month-to-date net income with prior-month change, fiscal-year-to-date income/expense/net, recent posted invoices, bills, bill payments, receipts, cheques and deposits, section-filtered shortcuts, and the in-progress QuickBooks import banner with a per-company dismissal stored in `companies.settings`. The Vue `StaffHomeView` renders those widgets, the import banner and its dismiss action in English.

Global search at `GET /api/lineledger/companies/{slug}/search?q=` mirrors Laravel's `GlobalSearch`: invoice, credit-memo, bill, bill-payment, receipt, cheque, deposit, journal-entry, contact, account, item and tax-return groups, five rows each, tenant-scoped with `deleted_at = ''`, and section-gated by the destination screen (Customers, Vendors, Employees, Banking, Accounting, Reports or Lists). Contacts filter by the roles the searcher can reach. The shell (`AppShell.vue`) renders the search box, debounces 250 ms, and links each result into the existing Vue screens. `GET .../navigation` returns Laravel's group order and labels (Banking, Sales, Purchases, Inventory, Employees, Payroll, Accounting, Reports) filtered by live section access; the shell only requests it when a staff token exists, so view tests without a session do not make network calls.

The payment-reminder worklist at `/{company}/reminders` is mounted by `internal/web/reminders.go` behind the Customers section. `GET .../reminders` reuses migration `1795700104`'s tiers and the scheduled job's current-tier selection, excluding a tier already present in the durable `ll_outbox` history. `POST .../reminders/{invoice}/send` enqueues the existing `invoice.reminder` outbox intent (the existing maintenance sender still rechecks balance, mute state and, when bypassed, skips only the customer opt-in clause); `POST .../reminders/{invoice}/snooze` sets `reminders_muted`; `POST .../reminders/contacts/{contact}/disable` clears `reminder_emails_enabled`. The Show reminders-off toggle sets `show_opted_out`, matching Laravel's manual-chase path. `RemindersView.vue` lists invoice, customer, due date with days overdue, balance, current tier subject, last send time, and Send now, Skip and Turn off reminders actions.

Tests: `internal/web/postingtest/workspace_test.go` covers unauthenticated access, owner versus customer-only versus reports-only widget and navigation gating, foreign-tenant 404s, the import banner and its dismissal, search caps and soft-delete/cross-company exclusion, opted-out visibility, send-to-outbox payload bypass, snooze/contact-disable and a vendor-only 403 on the reminders worklist. `AppShell.test.ts` (4), `StaffHomeView.test.ts` (3) and `RemindersView.test.ts` (4) cover the navigation groups, debounced search, gated dashboard widgets, banner dismissal and reminder actions. Manifest rows `web.dashboard` and `web.reminders.index` are `implemented`; `web.navigation.edit` stays `planned` with a note that the per-user sidebar settings page is not ported, while the section-aware shell menu is. The checklist item is split so the insights card remains open.

**Customer payment portal (invoices, statements and PDFs).** `internal/web/portal.go` mounts the customer portal data API. `GET /api/lineledger/portal/customer/{slug}/invoices` returns the signed-in contact's posted, partial and paid invoices with `total_cents`, `amount_paid_cents`, `reconciled_cents`, `balance_cents` (`total - paid - reconciled`), `open`, the open total due, and a `payments_enabled` flag. `GET .../invoices/{id}` adds the ordered lines, customer PO and the company's payment instructions. `GET .../statement?start=&end=` returns the AR activity statement (opening, period debit and credit, closing and running rows) and defaults to 1 January of the company's current year through today. The statement shows invoices, credit memos, receipts and journals because it reuses `reporting.ContactStatement`. Every route resolves the live portal account and its active contact link for the route company, requires the contact to remain an active customer, and returns `404` for another contact, another company, a draft or a voided invoice. A directly deactivated contact loses the next request while its token lives on; revoking the last live link rotates the token and returns `401`.

`GET .../invoices/{id}/pdf` renders the staff invoice document inline through `loadDocumentPrint`; `GET .../statement/pdf` downloads the staff activity statement through `reporting.CustomerStatementDocument` with a `statement-YYYY-MM-DD-to-YYYY-MM-DD.pdf` filename. Both reuse the existing layout code unchanged.

Staff with Customers access use `GET /api/lineledger/companies/{slug}/contacts/{id}/portal` for status, `POST .../portal/invite` to enroll and email the invitation, and `DELETE .../portal` to revoke. `internal/web/portal_staff.go` sends mail through PocketBase's `MailClient`, logs and skips when SMTP is off, and reports that in the response. The invitation points at `/pay/{slug}/login`; the port is OTP-only, so no magic-link token is stored. `POST .../invoices/{id}/actions/send-portal` and `POST .../customers/{id}/statement/email` validate recipients and dates, prepare an eligible customer's portal enrollment (the OTP equivalent of Laravel minting a magic link), attach the PDF, set Reply-To from the invoice settings, and link the portal invoice or statement. The Vue contacts screen opens `PortalStaffPanel` with status, invite/revoke and statement email; the invoice row opens an email panel with To, CC and message.

The Vue router adds `/pay/{company}/invoices/{invoice}` and `/pay/{company}/statement`; `PortalView` keeps the native OTP sign-in and mounts `PortalDashboard`, `PortalInvoiceView` and `PortalStatementView`. The dashboard shows the open total due, open invoices with PDFs, an all-invoices filter for paid invoices, and a link to the statement. The invoice page shows lines, totals, balance, payment instructions and the PDF; the statement page edits Start and End and downloads the PDF. All strings are English. The Stripe Connect evidence below covers eligibility and the Pay now action.

Tests: `TestPortalCustomerDataPDFsAndIsolation` mirrors `tests/Feature/Portal/PortalAccessTest.php`, `PortalTenantIsolationTest.php` and `PortalAuthTest.php`; it covers anonymous `401`, staff-token `403`, a second contact and second company `404`, draft and void hiding, the `reconciled_cents` balance, invoice detail isolation, invoice and statement PDF text (`INV-OPEN`, the balance, line descriptions, opening and closing balances, `CM-1`, `REC-1`), statement defaults and date validation, contact deactivation and link revocation. `TestPortalStaffEnrollmentInvitationAndDocumentEmail` mirrors `tests/Feature/Portal/PortalAuthTest.php` and `tests/Feature/Portal/InvoiceSendTest.php`; it covers status, ineligible and cross-company contacts, the invitation mail, automatic enrollment when a document is emailed, the invoice and statement mail links and attachments, and immediate revocation. The OTP-only sign-in proof remains `TestPortalOTPOnlyAndCollectionSeparation` in `internal/pbproof/auth_test.go`. Vue tests are `PortalDashboard.test.ts`, `PortalInvoiceView.test.ts`, `PortalStatementView.test.ts`, `PortalStaffPanel.test.ts`, `staffApi.test.ts`, the updated `portal/api.test.ts`, `PortalSelfService.test.ts` (employee pay stubs and sign-out), `routes.test.ts` and `InvoicesView.test.ts`.

Verification: `go build ./...`, `go vet ./...` and `gofmt -l` over the new Go files passed. `go test ./... -count=1 -timeout=30m` passed every package, including `internal/ledger` (689.498s), `internal/apiv1` (397.429s), `internal/web/postingtest` (370.786s), `internal/auth` (99.194s) and `migrations` (19.174s). In `web/`, `npm test` passed 91 files / 485 tests, `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=11, implemented=255, in_progress=170, planned=201, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

Not matched: the invoice page has no payment schedule because the port has no payment-request collection. Magic-link token consumption is replaced by native email OTP, so invitation and document emails point at the portal sign-in page rather than signing the customer in on the first click. The statement email panel sends the activity statement only; the API also accepts the open-invoice style, and the invoice panel exposes To and CC but not BCC even though the API accepts it. There is no browser journey through a real SMTP relay.


**Stripe Connect.** Connect and Disconnect require the Settings section and
the company owner role. The staff panel follows the Go company-settings
owner gate. The Connect action at
`/{company}/settings/stripe/connect` issues a hashed, short-lived state
bound to the authenticated owner and company. The browser GET at
`/stripe/connect/callback` moves the response into a fragment so assets
load without the code in their referrers. The SPA exchanges it via an
authenticated POST. The server consumes the state before the exchange,
rechecks ownership and creates Stripe Clearing, Merchant Processing Fees and
Card (Stripe). Disconnect clears the local account and pending states. A
provider permission error during checkout pauses payments and durably queues
a notice to the current owner. Provider deauthorization removes the current
link and a stale event cannot clear a newer link.

The portal lists Pay now for customers with an eligible USD balance when
Stripe is configured. The server scopes checkout to the signed-in portal
contact and derives an amount from that contact's open invoices. PocketBase
uses Stripe-hosted Checkout in English, preserving the app CSP. Repeat
submissions for the same invoice balances reuse the same Stripe idempotency
key. The local Checkout Session ID commits before the response supplies the
hosted URL.

`POST /stripe/webhook` limits request bodies to 1 MiB, verifies the original
bytes with the Connect endpoint secret and a five-minute timestamp tolerance,
then commits a unique event receipt and its job together. The receipt keeps
the fields needed for settlement and an original-body hash. The job rechecks
the account, server-issued Checkout Session and Stripe PaymentIntent. It
atomically posts the gross receipt (debit Stripe Clearing, credit AR), applies
up to the currently open USD balance oldest due date first, and leaves any
remainder on account. The fee has a separate debit to Merchant Processing
Fees and credit to Stripe Clearing. A job interrupted before or after posting
can retry without another receipt for the same PaymentIntent. Locked dates
defer settlement. The receipt email uses the durable outbox. Invoice and
receipt refund forms display the Stripe Dashboard instruction for Stripe
source payments and record the ledger refund through the existing workflow.

Server proof uses [Stripe route and posting tests](../internal/web/postingtest/stripe_test.go),
[provider contract tests](../internal/stripe/client_test.go) and
[local SMTP tests](../internal/maintenance/stripe_test.go). Five temporary
Go overlays independently removed webhook signature verification, OAuth user
binding, webhook account/company lookup restrictions, portal contact
scoping and the processing enqueue. The corresponding server tests failed
with the checks removed. Unsigned webhook requests received 200, the other
owner completed the OAuth state, the foreign account triggered Stripe
lookups, another contact's invoice raised the charge from 10,000 to 105,000
cents, and the acknowledged event lacked a queued job. The manifest marks
the routes implemented.

The full Go suite, vet, formatting check, fresh-volume startup, Vue tests,
typecheck and production build passed. Both parity checkers passed. The
Stripe API client, maintenance mail and HTTP posting tests used local fakes.
Race checks passed for Stripe, maintenance, access, web, HTTP posting and
ledger. The full ledger race suite took 18m54s with a 40-minute timeout after
the default ten-minute run timed out during the bank-statement migration
rollback. The isolated rollback and the rest of the ledger suite also
passed separately.

Stripe test-mode OAuth, browser Checkout, provider delivery and
reconciliation against Stripe's reported fee and receipt linkage still need
a configured test platform and connected account. The server tests also
simulate payment events arriving after deauthorization. Applying one still
depends on Stripe permitting the connected-account session and intent reads.

Dashboard, search, navigation and reminders verification: `go build ./...`, `go vet ./...` and `gofmt -l` over the touched Go files were clean. `go test ./... -count=1 -timeout=25m` passed every package, including `internal/ledger` (673.768s), `internal/apiv1` (383.692s), `internal/web/postingtest` (357.868s), `internal/auth` (95.300s) and `migrations` (26.863s). In `web/`, `npm test` passed 91 files / 485 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed (`blocked=11, implemented=255, in_progress=170, planned=201, retired=39`) and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

**MCP API-key transport checkpoint.** Both unscoped endpoints are mounted in the Go binary. They reuse API v1 key verification, enforce the configured public application Host and exact Origin, bound JSON request bodies to 256 KiB, and implement the legacy handshake and stateless 2026-07-28 header checks. The routes skip PocketBase's native bearer parser and activity logger. The protocol uses JSON responses and returns 405 for GET and DELETE. `TestAPIKeyTransports`, `TestTransportRequestBoundary`, `TestStatelessProtocolHeaders`, and the binary package tests passed. No dependencies were added. Read tools, write tools, resources, prompts, and OAuth remain open at this checkpoint.

**MCP read tools.** The Go Q&A endpoint lists all 20 tools and returns MCP text results. It reuses the ledger and reporting calculators for financial statements, sales, inventory, AR/AP, general ledger, sales tax, and Form 1099. Tenant-filtered lookups supply reference IDs and invoice/contact filters. `TestReadToolCatalogScopeAndTenantIsolation` exercises the listed tools over HTTP, checks each ability gate, and verifies that foreign balances and foreign or soft-deleted references do not appear in the local responses. The package tests passed without new dependencies. Remaining parity checks include posted-data fixtures for each business report, Laravel's full company profile field set, and section authorization via OAuth.

**MCP resources and prompts.** The Q&A catalog exposes the six retained reference URIs with the same renderers and permission gates as the tools, plus the four guided prompts. The year-end workflow covers US reporting. The GIFI resource returns resource-not-found and is absent from the advertised resources. `TestReferenceResourcesMatchTools` and `TestPromptCatalogAndValidation` passed with the other MCP tests. No dependencies were added. Guided wording was adapted for the available Go tools and US scope.

**MCP propose and confirm.** The Business Actions server now exposes all five tools. A locked proposal stores canonical IDs and cents, payload and token digests, actor and credential bindings, expiry, preview, and the stable result. Confirmation reauthenticates inside the transaction, applies both write switches, revalidates the payload and live books/tax locks, then calls the existing ledger save and post commands. Proposal creation and confirmation each append an audit event in their transaction without recording the plaintext token. `TestProposalsGateCredentialAndReplay` and `TestWriteToolsUseScopedAccountsAndPostingLocks` passed. They cover both switches at propose and confirm, missing ability, another key, expiry, same-token retry, foreign contact/account references, the live books and tax locks, all four ledger paths and draft invoice message storage. The fresh-install, migration-reversal and locked-collection tests passed for migration 1795700400. No dependencies were added. OAuth actor/section cases and the staff company opt-in UI remain open.

**MCP OAuth backend.** Both company-scoped routes now use Fosite authorization code with S256 PKCE and per-resource metadata. Fosite v0.49.0 is the latest tagged release and is Apache-2.0 licensed; it supplies the code exchange, PKCE validation, HMAC opaque token strategy, and refresh rotation. Locked Go collections store digests, bounded sessions, redirect metadata, consent nonces and the signing key. Consent is single-use and bound to the live staff login, company and request. The access route revalidates role, membership, tokenKey and exact resource on every request; refresh reuse revokes the entire grant. Dynamic client registration validates allowed redirect origins and applies per-address and process-wide rate limits. `TestOAuthDiscoveryPKCEAndCodeReplay`, `TestOAuthRefreshReuseRevocationAndLiveTenant`, and `TestOAuthSectionsAndProposalActor` passed. Migration 1795700401 passed the fresh-install, reversal and locked collection checks. The Vue screens and real connector staging checks remain open.

**MCP staff screens and operator setup.** The Vue consent screen displays the registered client, company, requested scope, and callback host before a decision. Profile links to the authorized-apps list, which lists the user's active connections and revokes them after confirmation. The company settings save exposes the owner opt-in through the existing edit lease and refuses to enable it while the operator switch is off. `McpOAuthViews.test.ts` covers verified consent details, callback rejection, and the revoke UI. The full Vue suite passed with 95 files and 500 tests, and typecheck and production build passed. [Connector setup](../docs/pocketbase-mcp.md) documents the two scopes, HTTPS origin, resource indicator, registration and write enablement. Go build, vet and both migration checkers passed. Real Claude and other connector rehearsals remain open.

The shared checkout passed `go test ./... -count=1 -timeout=40m` with exit code 0, including the MCP and OAuth packages, the ledger, PocketBase HTTP integration tests, and migrations. The targeted ledger race tests `TestFiscalTrialBalanceLaravelFiscalYearFixtureAndCumulativeBackwardsCompat` and `TestTrialBalanceAsOfScopeOrderingAndExclusion` also passed. `TestRegistrationLimitsAndRedirectOrigins` exercises concurrent registration rate limiting and exact redirect-origin rejection. The formatting scan still reports `internal/web/subledger_docs.go` in the concurrent sales-document changes.

**Employee reimbursements and the full AR document screens.** The employee-reimbursement staff API is mounted with `web.RegisterReimbursementRoutes`: list with status/search filters and `contact_name`, options (employees, expense accounts, purchase tax codes, payment accounts and methods, next `REIM-` number), detail, create, update, post/repost, void, delete draft, and a save-and-post payment endpoint. Every route authorizes the Employees section, including print and payment print; `internal/web/document_print.go` now chooses Employees or Vendors from a bill payment's `payment_type`, and attachments already narrowed reimbursement bills to Employees. The ledger gained Employees-section wrappers (`SaveReimbursement`, `PostReimbursement`, `VoidReimbursement`, `DeleteDraftReimbursement`, `SaveReimbursementPayment`, `PostReimbursementPayment`, `VoidReimbursementPayment`) over the existing bill storage and BillPoster/BillPaymentPoster, plus `PayReimbursement` for the one save-and-post unit of work. The edit-lock service now narrows the shared `bills` and `bill_payments` leases by `bill_type`/`payment_type`, so an Employees member can lock a reimbursement and cannot lock a vendor bill (and the reverse). The Vue screen at `/:company/reimbursements`, `/create`, `/:bill` and `/:bill/edit` lists, creates, edits/reposts, pays, voids, deletes drafts and prints, takes `useServerEditLock` on the bill resource, and shows 423/409 errors. Tests: `TestEmployeeReimbursementRoutesLifecycleAndSection` (list/options/detail/create/edit-repost/pay/void/delete/print, Employees vs Vendors, 423 and the payment PDF gate), `TestReceiptReallocationAndCreditMemoRefund`, `ReimbursementsView.test.ts`.

The invoice, credit-memo and customer-receipt staff APIs gained detail routes and full projections. `GET /invoices/{id}` returns the invoice, lines, contact/sales-rep/terms names, posted receipt applications, and the customer's overpayments with live refunds; `GET /credit-memos/{id}` returns lines plus refunded cents and refunds; `GET /customer-receipts/{id}` returns applications with invoice numbers, payment method and deposit names, unapplied credit, and refunds. Receipts have list, detail, PUT update and draft delete; credit memos have PUT update and draft delete. `POST .../actions/refund` on invoices, credit memos and receipts wraps the existing `RefundCustomerCredit` service and accepts card and cheque refunds. `GET /sales-document-options` supplies customers, sales accounts, items, sales tax codes, terms, sales reps, payment methods, deposit accounts and classes/locations/funds under Customers. The shared list endpoint now filters status/search and `open=1`; bills gained `GET /bills/{id}` and `GET /bills/options` (payment methods and bank/card accounts). Global search now links invoices, credit memos, receipts, vendor bills and reimbursements to their detail routes, and recurring generated documents carry a `path` to the same routes. The Vue screens replace the create-only invoice and credit-memo views: invoice list/create/detail/edit with terms, sales rep, customer PO, dimensions and per-line discount/markup; credit-memo list/create/detail/edit with sales rep, dimensions, discounts and refunds; customer-receipt list/create/detail/edit with application across invoices, partial payment and overpayment, card/cheque refunds and reallocation; bills gained a detail route and the payment form now sends `payment_method_id`. Tests: `TestInvoiceDetailApplicationsAndRefund`, `TestReceiptReallocationAndCreditMemoRefund`, `TestInvoiceEditorLeaseAndConflict`, `InvoicesView.test.ts`, `CreditMemosView.test.ts`, `ReceiptsView.test.ts`, `BillsView.test.ts`.

Not matched: invoice payment-schedule milestones, sending/emailing invoices, invoice templates and invoice settings field toggles, and the invoice share/print/PDF email flow stay on their separate checklist rows. The port's schema has no invoice shipping fields (`ship_date`, `ship_via`, `fob`, `tracking_no`), document-level discount or invoice `customer_message`, so those Laravel form fields are absent; line service dates are likewise not stored. Refund removal buttons (void a card refund, delete/void a refund cheque) are not on the detail screens, though the underlying services exist on the banking screens. Bill payments still have no standalone detail screen; they print and are shown through their bill. The reimbursement form has no currency or FX-rate controls, like Laravel's; an employee contact's currency still flows through the shared bill-currency path, and posting uses the resolved control account. Tax overrides on reimbursement lines are not exposed because bill lines have no override columns. Migrations were not needed and none were added.

Verification: `go build ./...`, `go vet ./...`, `gofmt -l` over the touched Go files, `go test ./... -count=1 -timeout=40m` (passed), and in `web/` `npm test` (95 files / 503 tests), `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` and `python3 migration/check_schema_map.py` passed.

All 11 MCP tests passed with the race detector in six groups. The first combined race run reached Go's default ten-minute timeout during PocketBase fixture setup. The grouped retries used a 20-minute timeout and completed with exit code 0 for each group. The OAuth, company and reporting packages passed their race checks. A final `go build ./...`, `go vet ./...`, `gofmt -l cmd internal migrations` and `git diff --check` passed. The concurrent sales-document file was formatted before the final scan.

### Nonprofit: donations, grants, membership and reports (2026-11-28)

Migration `1795700650_fundraising_membership.go` adds Laravel's two company module toggles (`features_membership`, `features_fundraising`), `features_funds`, `contribution_method`, the `is_donor`/`is_member` contact flags, `invoices.member_id`, and the `membership_levels`, `members`, `donations`, `grants` and `grant_recognitions` collections. All five collections are locked in the access manifest, and `donations`, `grants`, `members` and `membership_levels` join the staff edit-lock allowlist. Official donation receipts and their PDF stay retired under the 2026-11-27 US-only decision.

**Donations.** `SaveDonation` creates or edits only drafts, numbers them `DON-000001`, validates company-owned contacts, funds and accounts, carries the restriction note only on restricted gifts, and flags the donor. `PostDonation` books DR the deposit account / CR donation revenue, or CR the deferred/restricted liability for a restricted gift under the deferral method, or CR revenue tagged with the fund under the restricted-fund method; the entry date is the donation date and is checked against the company lock. `VoidDonation` reverses the journal on the company's current date and checks only that date against the lock, then marks the donation void. The five staff routes are list, options, create, detail/update and post/void, all under the Fundraising section and `features_fundraising`, with a lease on update, post and void. The Vue list/create/edit/show screens use the Laravel paths. `EnsureFundraisingAccounts` is implemented as an idempotent backfill by name keyword (4900/4910/2500, stepping to a free code) but, like Laravel, is not auto-called by the settings flow. Laravel has no donation repost or release action, so neither is added.

**Grants.** `SaveGrant` drafts the award, numbers it `GR-000001`, flags the funder and validates the recognition method. `PostGrantAward` books DR deposit / CR deferred liability for a restricted award under the deferral method, otherwise CR grant revenue; the restricted-fund method tags both legs with the fund, and the entry date is the period start (or company today). Deferred awards start Active at zero recognized; other awards start Completed at full recognized. `RecognizeGrant` releases deferred revenue with a `grant_recognitions` row, refuses over-recognition, enforces the recognition-date lock and completes the grant at the award total. `VoidGrant` reverses every live recognition and the award on the company's current date. The Vue list/create/edit/show screens include the recognize modal, and the staff routes carry the Fundraising section and `features_fundraising`.

**Membership.** Membership levels are a lease-guarded settings screen at `/{company}/settings/lists/membership-levels` under Lists (matching Laravel's `lists.*` mapping), with name uniqueness, dues, frequency, revenue account, terms and default tax code. Members sit under Customers: `SaveMember` numbers `MEM-000001`, flags the contact as member and customer, preserves the difference between a null dues override and an explicit zero, and keeps a linked recurring invoice schedule in sync. Turning auto-renew off pauses the schedule with Laravel's pause reason and clears its run date; re-enabling reactivates the same schedule. `BillMemberDues` creates a draft through the existing invoice service and stamps `member_id`; the show screen links to the invoice editor. `RenewMember` advances the term by the level cadence. The scheduled recurring-document engine now stamps `member_id` on a generated dues invoice, matching `RecurringDocumentGenerator`. Members, levels and dues are all gated on `features_membership` in the service as well as the routes.

**Reports.** The report engine now serves Donations by Donor, Donations by Fund, Grants Summary, Membership Roster and Dues Revenue by Level. The donation and dues-revenue reports default to the company's current calendar year like the Laravel pages, and the roster defaults to active members. Availability is filtered by `features_fundraising` / `features_membership` (and the fund method for Donations by Fund). The `staff-reports` Laravel oracle gained a `nonprofit_reports` block built through the production save/post/recognition services and the Livewire pages; the Go server tests compare every row and amount. Membership Roster is printable through the existing print registry; the other four use CSV/XLSX exports through the report engine, as the generic viewer allows.

Tests: `TestDonationSavePostRestrictedAndVoid`, `TestDonationRestrictedFundMethodCreditsFundTag`, `TestGrantAwardRecognitionVoidAndStraightLine`, `TestGrantRestrictedFundMethodRecognizesImmediately`, `TestFundraisingFeatureGateEnforcedInService`, `TestMemberDuesAndStatus`, `TestMemberAutoRenewSchedule`, `TestMemberStatusDatesAndFeatureGate`, `TestAutoRenewScheduleGeneratesMemberInvoice`, `TestEnsureFundraisingAccountsBackfills`, `TestDonationRoutesSectionFeatureLeaseAndLifecycle`, `TestGrantRoutesSectionFeatureAndLifecycle`, `TestMembershipRoutesSectionsFeatureAndLifecycle`, `TestStaffDonationsAndGrantsReportsMatchLaravel`, `TestStaffDonationsByFundMatchesLaravel`, `TestStaffMembershipReportsMatchLaravel`, plus `NonprofitViews.test.ts` (6 cases).

Not matched or uncertain: Laravel's `DocumentNumberGenerator` continues a user-adopted custom document-number format while the port uses a per-company sequence, the same difference as the existing invoices/bills; the port has no UI switch for the three feature toggles because Laravel's settings pages do not expose them either; donation revenue falls back to the first income account when no donation/contribution account exists, exactly as Laravel does; and Laravel's global search, account-register source links and `SourceLinkResolver` do not include donations, grants or members, so the port adds no search group or clickable source for them and relies on the stored journal source ids.

Verification: `go build ./...`, `go vet ./...` and `gofmt -l cmd internal migrations` are clean. `go test ./... -count=1 -timeout=40m` passed for every package, including `cmd/lineledger`'s fresh-volume server test. In `web/`, `npm test` passed 99 files / 523 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=4, implemented=338, in_progress=167, planned=128, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`).

**Invoice form styles, templates, fields and customer email.** Migration `1795700600` creates the locked `form_styles` collection (`public_id`, company, name, `layout` classic/airy, `show_logo`, `accent_color`, `footer_message`, `is_default`, `is_active`) and adds the optional `invoices.form_style` relation. `internal/ledger/form_styles.go` copies `SaveFormStyle`'s single-default invariant: the first active style becomes the default, a new default clears its siblings, and a non-default style stays non-default once one exists. `internal/web/sales_templates.go` mounts list/create/update under the Lists section with the `form_styles` edit lease, and `web/src/views/FormStylesView.vue` is the settings list at Laravel's `/settings/lists/form-styles` path. The invoice form shows the active styles, defaults new invoices to the company default, and sends `form_style_id`. `internal/reporting/invoice_style.go` applies the invoice's chosen style, else the company's active default, over the invoice-settings PDF output: layout, logo visibility, accent colour on the title/table headers/total rule, and a footer-message override. A company with no styles renders exactly as before.

Migration `1795700601` creates `invoice_templates` (soft-deleting) and `invoice_template_lines`, and registers the `invoice_templates` edit lease. `internal/ledger/invoice_templates.go` saves the header and replaces the line set in one transaction, keeps a zero quantity, validates company-owned item/account/tax/class/location references, and exposes a field-error map. The staff routes list, show, create, update and delete under Customers; delete verifies the lease before the tombstone. `web/src/views/InvoiceTemplatesView.vue` ports the index/create/edit pages, including delete, the 423 state and the lease headers. The invoice create form shows the template picker unless `invoice_settings.show_template` is false, replaces a blank first line or appends the template lines, and hides the picker when editing an invoice.

Migration `1795700602` adds `ship_date`, `ship_via`, `fob` and `tracking_no` to invoices; `customer_message` was already present from `1795700400`. `InvoiceInput` now carries all five plus `form_style_id`; the three optional shipping strings and the message use nil-means-preserve pointer semantics, so a REST v1 edit that does not carry them cannot erase a message set through MCP, while the staff form always sends the fields and an explicit empty string clears one. The invoice detail projection, staff screen, show page and PDF print the new fields. REST v1 accepts and returns `form_style_id`; the OpenAPI description no longer says styles are unsupported. Shipping fields and `customer_message` remain staff-only because Laravel's v1 requests do not carry them.

`internal/salesmail` is the one invoice and statement sender. `internal/web/portal_staff.go` now delegates its invoice and statement emails to it, and `internal/maintenance/customer_mail.go` connects the recurring `post_and_email` outbox intent to the same composer with the PDF and portal link. The shared rules: the contact's `invoice_emails_enabled` gates automated sends (human sends bypass it without changing the flag), To/CC/BCC are carried, Reply-To uses `invoice_settings.email_from_address` with `email_from_name`, the subject is Laravel's `Invoice :no from :company` or `Statement from :company`, the body uses the custom/default intro, invoice detail or statement balance, the portal button, the plain-link fallback, and company branding. The From identity is a no-reply mailbox on the platform sender's domain with the company display name. Staff statement email keeps its existing optional BCC (Laravel's statement notification only supports CC). The recurring job enrols the portal identity with the company's first active member, attaches `invoice-<no>.pdf`, and records `smtp-accepted` only after the relay accepts; an opted-out customer's intent ends `cancelled` with no delivery receipt. A missing SMTP server returns `sent:false` and sends nothing.

Tests: `TestSaveFormStyleSingleDefaultAndValidation`, `TestSaveInvoiceTemplateReplacesLinesAndKeepsZeroQuantity`, `TestStaffFormStylesInvoiceFieldsAndPDF` (section gates, cross-tenant style, default style, shipping/message persistence, forced clear, PDF footer/message/ship fields), `TestStaffInvoiceTemplatesCRUDLeaseAndAccess` (CRUD, zero quantity, 423, soft delete, options payload), `TestSendInvoiceRequiresOptInAndComposesSharedTemplate`, `TestStatementEmailUsesLaravelSubjectBalanceAndFilename`, `TestRecurringInvoiceEmailUsesSharedSenderWithPDFAndPortalLink`, `TestRecurringInvoiceEmailIsCancelledWhenCustomerOptedOut`, the updated `TestPortalStaffEnrollmentInvitationAndDocumentEmail`, `FormStylesView.test.ts`, `InvoiceTemplatesView.test.ts` and the extended `InvoicesView.test.ts`.

Not matched: the settings invoice page (`web.settings.invoices`) is still not built, so `show_template`, `email_default_message` and `email_from_name` are read from the company settings JSON but have no Vue editor; the form-style screen is a dedicated route rather than a tab on the combined lists screen; the Go `airy` layout changes the title scale and spacing rather than using Laravel's separate Blade template; statement email has no column-selection input and prints the saved default columns; the automated SMTP delivery sends the shared plain-text body plus the PDF (no HTML alternative), while staff sends through PocketBase's MailClient with HTML; and there is no public share link because the portal uses one-time email codes.

Verification for the form styles, templates, fields and email work: `go build ./...`, `go vet ./...`, `gofmt -l cmd internal migrations` (empty) and `go test ./... -count=1 -timeout=40m` exited 0 on the settled shared tree. In `web/`, `npm test` passed 99 files / 523 tests, `npm run typecheck` passed, and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=4, implemented=338, in_progress=167, planned=128, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). No Go dependency was added, so no `govulncheck` run was required for this work. The shared checkout still carries the concurrent fundraising/membership edits; this work did not modify them.

### Review of the nonprofit and invoice email round (2026-11-28)

- The agent's statement that Laravel has no module switches was wrong: `companies.edit` has them. Organization type (set once), membership, fundraising, contribution method and funds are now on the company settings screen, and enabling funds seeds the General Fund.
- The emailed invoice was a second renderer that left out subtotal, tax, discounts and memo. Print, portal and both email paths now use `reporting.LoadDocument`.
- Automated invoice email named the company's first member as the person who enrolled the customer. It now names nobody, still sends when another contact has the same email, and is cancelled for a suspended company or deleted contact.
- Contact merge left estimates, orders, sales receipts, expenses, purchase orders, vendor credits, payroll, sales reps, bank rules and recurring templates on the deleted contact. `TestContactMergeCoversEveryContactRelation` now enumerates the schema. Two members, two payroll profiles, or two lines of one pay run refuse to merge.
- Member renewal dates, inactive levels, the suggested recognition amount, the restricted-gift memo and form dates now follow Laravel.

### Invoice settings, company module switches and setup-wizard modules (2026-11-28)

**Invoice settings.** Migration `1795700750` does not touch invoice storage; Laravel's `invoice_settings` collection stays in `companies.settings.invoice_settings`. `internal/companies/invoice_settings.go` and `internal/web/invoice_settings.go` mount `GET`/`PUT /api/lineledger/companies/{slug}/invoice-settings`. GET uses the Settings-section gate of Laravel's `settings.invoices` page; PUT uses `Gate::authorize('update', company)` (Owner/Admin through `company:update`) and takes the existing `companies` staff edit lease in the same transaction. The projection returns Laravel's `InvoiceSetting::defaults()` values merged over the stored keys plus the active income accounts. The save merges only the supplied keys into `invoice_settings`, with explicit `null` clearing the default sales account, and writes the company tax number. Concurrent saves are serialized in-process and stay inside a PocketBase transaction; `accounting_basis`, `mcp`, `reminders` and unknown top-level or invoice keys survive. The default sales account must be an active, non-deleted income account of the same company. `internal/reporting/document_pdf.go` now honours the header toggles (`show_company_name`, `show_legal_name`, `show_company_address`, `show_company_phone`, `show_company_email`, `show_company_website`, `show_tax_number`) and prints the Tax No. line; the line columns, footer and payment instructions already used the stored keys. The invoice send dialog now pre-fills `email_default_message` (or Laravel's fallback sentence) through `email_default_message` in the invoice options payload, which `internal/salesmail` already uses. `internal/ledger/sales_line_tax.go` codes a line with no account from the live default sales account, matching the invoice and sales-receipt forms.

**Module switches.** Migration `1795700750` adds Laravel's eleven remaining `companies.features_*` booleans. New companies created through the API get the Laravel migration defaults (employees, inventory, fixed assets, estimates, sales orders, purchase orders, recurring invoices, recurring bills and budgets on; classes, locations, membership and fundraising off). The setup wizard sends its own choices, with Laravel's General-industry defaults (all offered modules off). Existing companies are backfilled with every switch on so nothing they could use before this migration disappears; the backfill leaves stored class and location line tags untouched. `internal/web/workspace.go` gates the navigation exactly as Laravel's `SidebarNavCatalog` does (employees, inventory, fixed assets, estimates, sales orders, purchase orders, recurring invoices and bills, budgets). `internal/reporting/catalog.go` continues to gate inventory and purchase-order reports. `GET /api/lineledger/companies/{slug}/features` is the read-only switch source for the Vue presentation gates. `SettingsListsView` hides the class, location, asset-category and membership-level entries; the invoice, bill, cheque, deposit, credit memo, estimate, expense, invoice-template, journal, journal-template, purchase-order, recurring-document, recurring-journal, sales-order, sales-receipt and vendor-credit forms hide class/location fields; invoice and credit-memo sales-rep fields hide with Employees. Nothing is blocked server-side when a switch is off, matching Laravel: pages, APIs and existing tags remain reachable. The setup wizard now has an organization/modules step: organization type (US list, no charity), contribution method for non-profits and the twelve Laravel wizard module choices.

**Reimbursement Pay.** The reimbursement options payload now carries `can_pay`, true only when the member holds the Vendors section and that section is enabled. The Vue detail screen hides Pay employee and its form when false; the payment route still refuses, unchanged.

**Contact portal link.** Deliberately not moved on contact merge. Laravel repoints `portal_login_links`, which are single-use hashed magic-link tokens. The port's `portal_contact_links` is a durable company/email → contact-ref grant; repointing the loser's link would give the loser's email address durable access to the survivor's invoices and statements. A conditional move only when the loser's email is already the survivor's email was considered, but the merge already unions the survivor's email and there is no Laravel equivalent to compare against, so the link row is left on the soft-deleted loser and access is refused through the live contact lookup.

Tests: `TestInvoiceSettingsDefaultsMergeValidationAndLease`, `TestInvoiceSettingsConcurrentSavesKeepEveryKey`, `TestCompanyModuleSwitchesGateNavigation`, `TestCompanyModuleSwitchesGateReportCatalog`, `TestCompanyModuleSwitchOffKeepsStoredDimensionTags`, `TestCompanyCreationWizardOrganizationAndModules`, `TestCompanyModuleFeatureMigrationBackfillsExistingCompanies`, `TestInvoiceLineUsesConfiguredDefaultSalesAccount`, the extended `TestEmployeeReimbursementRoutesLifecycleAndSection` and `TestInvoiceDetailApplicationsAndRefund`, and the extended `TestCompanySetupOptionsAreUSOnly`. Vue coverage: `InvoiceSettingsView.test.ts` (4), `CompanySettingsView.test.ts` (module fieldset), `CompanySetupView.test.ts` (organization/contribution/modules), `SettingsListsView.test.ts` (tab gates), `InvoicesView.test.ts` (field gates and default send message) and `ReimbursementsView.test.ts` (hidden Pay).

Not matched or uncertain: the invoice settings screen does not expose `show_template` as a checkbox because Laravel's screen does not either; the value is stored, returned and honoured by the invoice template picker. The US company-settings organization-type picker still lists Charity inherited from the earlier port even though Laravel hides it outside Canada; it is not offered by the new wizard. The company-settings Features section now hides the Employees/Inventory/Fundraising switches when the site operator disables that section, matching Laravel. The PDF does not print a legal name when the company has none and does not carry Laravel's separate document-locale header. The Laravel wizard also asks industry and chart selection; those remain unported.

Verification: `gofmt -l cmd internal migrations` is empty, `go vet ./...` exited 0, and `go test ./... -count=1 -timeout=40m` exited 0 for every package, including `cmd/lineledger`, `internal/web/postingtest` and `migrations`. `go test ./cmd/lineledger -run TestServeStartsOnAFreshVolume` exited 0. In `web/`, `npm test` passed 100 files / 535 tests, and `npm run typecheck` and `npm run build` exited 0. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=343, in_progress=168, planned=123, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). The first full Go run saw one failure in the concurrent agent's Stripe posting test; after that agent's next save the test passed alone and the final full run was clean.

### Review of the Stripe and settings round (2026-11-28)

- The invoice settings screen saved a tax number, and offered switches for legal name, phone, email and website, but none of the five fields existed, so the number was discarded. Migration `1795700749` adds them, company settings edits them, and `TestCompanyDetailsSaveAndPrint` checks that each saves, prints and hides.
- The Tax column printed for companies that never saved invoice settings although Laravel and the screen say off. It now follows Laravel. Charity is no longer offered for US companies.
- A Stripe event for a suspended company was stored without a job and could never be replayed, and a payment was dropped if its Stripe account had since been linked to another company. The server-issued checkout now names the tenant first.
- A payment whose fee Stripe had not published yet was recorded without its fee journal, as in Laravel. It now waits up to six attempts and then records the payment without a fee. The API version is pinned.
- Added tests for copied metadata, invoices outside the checkout, reconnection during session creation and a state spent by a failed exchange; each check's removal fails a test.

### Setup wizard, organizations, personal settings and CSV templates (2026-11-28)

**Setup wizard.** `internal/companies/chart.go` ports `ChartTemplateBuilder` for the US jurisdiction: the ten `AmericanDefaults::coreAccounts()` rows, the industry operating layers, the inventory/sales-tax/employee/fixed-asset gates, the common Bank Loan row, and the for-profit/non-profit organization-type equity pass. The standard General chart is byte-equal to `USChart()` and asserted by `TestUSStandardChartMatchesAmericanDefaults`. The wizard options payload now carries `industries` with `Industry::recommendedFeatures`, the three `chart_modes`, and `source_companies` resolved only from the caller's live memberships. `POST /api/lineledger/company-setup/chart-preview` rebuilds the preview server-side; copy mode rechecks the source membership inside the transaction, excludes soft-deleted source accounts, and returns no name or account from a foreign company (`TestSetupChartPreviewCopyAuthorisesTheSourceCompany`). Creation accepts `industry`, `chart_mode`, `source_company_id`, `selected_accounts`, `charges_tax` and `tax_number`; one transaction rebuilds the chart, seeds only the selected codes plus locked system rows, stores the industry and tax number, writes `registration_number` onto the tax agency when 2200 exists, switches the owner's `current_company`, and pre-hides the five sales-oriented sidebar links for a new non-profit (`TestCompanyCreationStoresIndustryChartSelectionAndSalesTax`, `TestCompanyCreationCopiesLiveSourceChartOnly`). Schema migration `1795700840` adds `companies.industry`, `users.current_company`, `users.calculator_mode` and the select-backed `users.escape_goes_back` (empty means Laravel's true default).

**Organizations and switch.** `/settings/companies` lists live memberships and creates a full-default company. `POST /companies/{company}/switch` resolves live membership, remembers `users.current_company`, records `company_switched` metadata, ignores a foreign `from` slug, and returns the dashboard path. `/me` now carries `current_company` and the Vue home redirect uses it. The owner delete lives on the company settings screen: exact name, owner role, soft delete, memberships/invitations/API keys retained, other users' pointers cleared (the port has no personal company), and the caller moved to the alphabetically first remaining company (`TestCompanyListSwitchAndDeleteAuthorization`). Non-members get the access layer's uniform 404 rather than Laravel's 403.

**Personal settings.** Appearance stores calculator mode and Escape on the user row and keeps theme browser-local with light/dark/system variables; the Vue shell has no sidebar calculator or global Escape-back handler yet, so those two stored choices do not yet change the shell. Sidebar preferences are one `navigation.hidden` value per user/company in `user_preferences`; the shell and settings screen share `buildNavigation`, hidden groups remove their section, hidden feature keys survive, and reset clears the preference (`TestNavigationPreferencesFilterTheSidebarAndStayPerUser`). The legal screen lists the fork's terms/privacy with the latest acceptance date and stale flag (`TestLegalSettingsListsAcceptanceState`). Security is step-up gated by native email MFA: `/api/lineledger/auth/two-factor/status` reports the window, `/confirm` validates a fresh OTP against the live account and records a token-bound confirmation, and `/settings/security` returns only inside Laravel's three-hour window. Password change rechecks the current password, enforces Laravel's 12-character mixed-case policy, returns a continuing token, and PocketBase revokes every other session by rotating tokenKey; sign-out-others reuses `/auth/logout-all` and keeps the continuing token confirmed (`TestSecurityStepUpPasswordChangeAndSessionRevocation`). Individual session listing and TOTP enable/disable are not available with stateless native tokens and mandatory MFA.

**CSV templates.** `internal/exports/templates.go` renders the accounting, items and item-categories templates with PHP `fputcsv` quoting, while the QuickBooks controller delegates to the ten checked-in step files. All headers are asserted byte-for-byte in `TestImportTemplateHeadersAndSectionGates`; example rows are US-only (Austin/TX/US and TAX, not Toronto/ON/CA and GST). Accounting requires the accounting section, lists require lists, migration requires settings, and cross-company requests are 404.

Verification on the settled shared tree: `gofmt -l cmd internal migrations` was empty, `go vet ./...` exited 0, `go test ./... -count=1 -timeout=40m` exited 0 for every package (including `internal/web/postingtest` and `migrations`), and `go test ./cmd/lineledger -run TestServeStartsOnAFreshVolume` exited 0. In `web/`, `npm test` passed 106 files / 557 tests, and `npm run typecheck` and `npm run build` exited 0. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=357, in_progress=171, planned=106, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). `git diff --check` exited 0. No Go dependency changed, so no `govulncheck` run was required. The shared checkout also carries the concurrent payroll time-entry, schedule and time-off work; this work did not modify those files except the shared migration order and route registration.

### Pay schedules, time entries, time-off policies/requests and staff calendar (2026-11-28)

**Schema and access.** Migration `1795700850` adds `companies.payroll_overtime_weekly_threshold_hours`, `time_off_policies.public_id/category/is_default`, the `payroll_schedules` and `time_entries` collections, and `pay_runs.payroll_schedule`. Migration `1795700851` adds `time_off_requests` and `time_entries.time_off_request`. Both are reversible, listed in `migrations/migrations_test.go`, and every collection is a locked base policy in `internal/access/manifest.go`. `payroll_schedules` and `time_off_policies` join the staff edit-lock allowlist and take the Payroll section lease, matching `App\Support\EditLocks\EditLockables`; time entries and requests are deliberately not lockable there either. `time_entries.contact`, `time_entries.customer` and `time_off_requests.contact` are in `contactReferenceColumns`, so a contact merge repoints them.

**Pay schedules.** `SavePayrollSchedule` validates the name, frequency, anchor date and 0–60 day pay offset, denormalizes `periods_per_year`, and stores the company-scoped row. The list and next-period endpoints feed the Vue screen and the pay-run create form. `payroll.NextOpenPeriod` advances from the last non-void run on the schedule, else rolls the anchor forward to the first period ending on/after the company's local today, and applies the pay offset. Semi-monthly arithmetic intentionally keeps Laravel/Carbon's month-overflow behaviour (`2025-01-31` → `2025-03-15`). `migration/oracles/bin/payroll-dates.php` runs the real `App\Enums\PayFrequency` and the pay-run form's `computePeriod()` to produce `migration/oracles/golden/payroll-time.json`; `TestPayFrequencyDatesMatchLaravelOracle` compares every next-period-end, period-start and computed open-period value. Save and edit take the `payroll_schedules` lease.

**Time entries.** `SaveTimeEntry` validates the employee contact, date, 0–24 hours, the company's selectable pay codes, the optional billable customer/item/class/location and the billable rate. A leave code materializes the employee's policy assignment; banked overtime requires the employee's toggle and agreement date. Non-billable saves clear the stray customer, item and rate. Staff creates default to Approved; edits of a paid or billed entry are refused. Every create/update appends Laravel's `TimeEntryAuditPayload` shape (`attributes` on create, `changes` from/to on update). `SetTimeEntryStatus` approves or rejects in bulk, skips entries already consumed by a run or invoice, and writes `time_entry.approved`/`time_entry.rejected`/`time_entry.updated` rows. The API also exposes a payroll-authorized employee/customer/item/class/location option set and the pay-code catalogue (wage codes plus active policies and banked overtime only when an active employee may bank it), so a Payroll-only member does not need the Lists or Customers section.

`PullTimeEntriesIntoPayRun` releases this run's previous stamps, re-reads each line's approved unstamped entries in the period (excluding denied/cancelled generated leave), fills an hourly employee's hours, splits regular hours past the company's weekly threshold into a 1.5× overtime earning by ISO week, and turns every other pay code into a manual earning stamped `source: time_entries`. It recalculates the run in the same transaction, then claims the entries with a conditional `pay_run IS EMPTY` update and fails if another pull won the race. A void clears the run's stamps. Re-pulls replace only rows the pull owns and never duplicate or double-pay an entry, including a second run over the same period.

**Time-off policies and requests.** `SaveTimeOffPolicy` stores name, generated or supplied code, category, hours/dollars unit, accrual method, rate in the port's existing `rate_hundredths` shape, annual cap, carryover, paid, default-for-new-employees and active, rejects earning-catalogue codes except `sick`/`vacation_pay`, and enforces the company/code uniqueness. New payroll profiles auto-assign every active default policy. `SaveTimeOffRequest` records staff requests, validates the active policy and employee, computes working-day hours, and sends a substantive edit of a manager-approved request back to Pending. `DecideTimeOffRequest` walks pending → manager approved → approved (or deny/cancel), optionally generates one approved entry per working day skipping any day the employee already has an entry, and cancels only unconsumed or draft/calculated-run entries, re-pulling affected drafts. `TimeOffBalanceProjection` subtracts open requests and approved-but-unconsumed entries from the posted balance. Posting reuse is the existing accrual settlement path: the posted leave hours drew `balance_hundredths`/`used_ytd_hundredths` through `applyPayrollAccrualTakes`.

**Staff calendar.** The Vue month grid loads requests overlapping the Sunday-to-Saturday grid, renders approved leave in solid chips and in-flight requests outlined, filters employee/type/pending, and lets a working day open to manager-approve, confirm pay or deny.

Laravel differences and deliberate omissions: the pull returns a recalculated run rather than leaving it Draft as `app/Actions/Payroll/PullTimeEntriesIntoPayRun.php:200` does; a draft-run cancel still re-pulls as Laravel does. The staff time-entry screen does not create an invoice from billable time (`resources/views/pages/payroll/time-entries/⚡index.blade.php:281`) or render the per-entry audit-history panel; the audit rows themselves are written. Time-off submission/decision notifications (`app/Actions/Payroll/DecideTimeOffRequest.php:106`) and the portal’s own time/time-off pages stay for the employee-portal task. The employee setup screen has no explicit policy-assignment editor; defaults are auto-assigned and a first leave use materializes the chosen policy, as `app/Models/EmployeePayrollProfile.php:142` does. `SavePayrollSchedule`/`SaveTimeOffPolicy` default omitted booleans (`app/Actions/Payroll/SavePayrollSchedule.php:36`) whereas the JSON commands take explicit values; the Vue forms always send them. No `companies.usesPayroll()` check is added because the port has no `features_payroll` column; the screens use the same Payroll-section gate as every existing payroll route. The staff calendar has no PDF export, matching the Laravel page's list-only scope. Dollar-unit policies keep Laravel's page-level projection guard in the Vue screens (`app/Services/Payroll/TimeOffBalanceProjection.php` itself is unit-agnostic).

Tests: `TestPayrollScheduleSaveReloadAndPayRunLink`, `TestPayFrequencyDatesMatchLaravelOracle`, `TestTimeEntrySaveReloadBillableFieldsAndAudit`, `TestTimeEntryStatusLocksConsumedAndAudits`, `TestTimeEntryPayCodesUseActivePoliciesAndEmployeeBankedGate`, `TestPullTimeEntriesPaysOnceVoidsAndRepulls`, `TestConcurrentPullsNeverPayTheSameEntryTwice`, `TestTimeOffPolicySaveReloadCapsAndReservedCodes`, `TestTimeOffRequestLifecycleProjectionEntriesAndPosting`, `TestTimeOffRequestCancelRepullsDraftRun`, `TestTimeOffRequestValidationAndApprovalRules`, `TestTimeOffPolicyDefaultsAssignedToNewProfiles`, `TestStaffCalendarListFiltersOverlapAndOrder`, `TestConcurrentTimeOffApprovalsGenerateEachDayOnce`, `TestTimeOffApprovalSkipsDaysWithExistingEntries`, `TestPayrollTimeRoutesSectionsCrossCompanyAndLifecycle`, plus `payrollTime.test.ts` and `PayrollTimeViews.test.ts` (5 view cases). Mutation checks: removing the approved/unstamped pull filter made the second-run claim conflict fire; removing the void release left five stamps; removing the consumed-entry save lock allowed the edit; removing the existing-entry skip generated a duplicate leave day; renaming the audit `pay_code` key broke the created-payload assertion. Self-review caught an OR-precedence bug in the request-list status filter (the company predicate made the status alternatives true); `TestStaffCalendarListFiltersOverlapAndOrder` now asserts an approved-only filter excludes a pending request.

Verification: `gofmt -l cmd internal migrations` empty, `go vet ./...` and `git diff --check` clean; `go test ./... -count=1 -timeout=40m` passed every package; `go test ./cmd/lineledger -run TestServeStartsOnAFreshVolume` passed; focused race runs passed for `internal/ledger` (177s) and for `internal/payroll`, `internal/web`, `internal/web/postingtest`, `internal/access` and `internal/maintenance`. In `web/`, `npm test` passed 106 files / 557 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed with `Rows: blocked=3, implemented=357, in_progress=171, planned=106, retired=39; release_blockers=626; unique_keys=676; planned_tests=676; fixtures=19`, and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). No Go dependency changed, so no `govulncheck` run was required.

Differences from Laravel in this slice: the US-only wizard omits Laravel's restore-backup branch, the charity/legal-structure tier, provincial sales tax and VAT; it keeps the port's accounting-basis picker, which Laravel asks on the settings page instead. The chart review headings use the plain account-type labels rather than the organization-specific equity heading. Copy, switch and delete re-check live memberships, and non-members receive the access layer's uniform 404 instead of Laravel's 403. The port has no personal companies, so deleting a company clears another user's remembered company where Laravel falls back to that user's personal company. Appearance stores calculator mode and Escape without the sidebar calculator or global Escape handler, and security has no individual browser-session list or 2FA enable/disable/trusted-device/recovery-code UI under mandatory native email MFA; a password change therefore revokes every other session through PocketBase's token-key rotation. The legal page lists the fork's terms and privacy only. CSV example rows are US-adapted (Austin/TX/US, TAX) while every header is Laravel's.

### Review of the wizard, settings and payroll time round (2026-11-28)

- The emailed step-up code had been accepted in place of the password for API keys and AI app approvals. Both ask for the password again (`TestTwoFactorCodeIsNotAPassword`).
- Company deletion asked only for the name. It needs the two-factor step-up, as Laravel's page does. Rotating a session no longer restarts the step-up window, wrong current passwords are limited, and password changes are logged.
- Dropping an employee from a pay run left their time stamped to it, so no run could pay it. A second pull reset a salary typed by the operator, and pulled overtime was paid on top of typed overtime. Editing a time-off policy cleared its posting accounts.
- Time billing, entry history and request notifications were not ported. The payroll billing, history, notification, approver/assignment and settings round below closes those gaps; the portal submission notice remains with the unported employee portal.

### Payroll billing, time-off notices, approver and generic settings (2026-11-28)

Laravel's time-entry bill action is ported as `POST /api/lineledger/companies/{slug}/payroll/time-entries/bill`: one line per approved, billable, un-invoiced entry for the chosen customer, in date order, with the entry's rate or the service item's default price, the customer's income account/tax defaults overridden by the item, the item's secondary tax, the entry description or item name or "Time", class/location, and the company-local invoice date. It reuses `SaveInvoice` through a Payroll-authorized path because Laravel's time-entry page requires Payroll, not Customers, to create the draft. The invoice and the conditional one-time stamp commit in one transaction; a concurrent loser rolls back its invoice. Tests cover save/reload/defaults, a payroll-only member succeeding, a customers-only member refused, the second request refusing, two concurrent requests producing one invoice, and the stamp surviving both draft delete and void, which is exactly Laravel's soft-delete/status behavior (`time_entries.invoice_id` has `nullOnDelete` only for a hard delete, and no route hard-deletes an invoice).

The per-entry history panel reads the newest 20 company-scoped `ll_audit_rows` for the entry (created, updated, deleted, approved, rejected), resolves the staff or portal actor name, renders changes in company time, and returns 404 for another company. `GET .../time-entries/{id}/history` is covered alongside the Vue panel.

Time-off decisions enqueue durable outbox notices in the same transaction. `TimeOffRequestAwaitingConfirmation` goes to every active Payroll-section member after manager approval, one deduped intent per request and user. `TimeOffRequestDecided` goes to the employee on approve, deny and cancel. The sender reloads the request, company, employee and policy, uses Laravel's subjects/text/links, and cancels a staff notice when the member is inactive, revoked, or no longer has Payroll (including a platform-wide Payroll kill switch). Employee-profile `approver` and `time_off_policies` fields now persist, validate company membership, and move opening balances by their difference; assignments are deactivated rather than deleted. Laravel's staff request form does not send a submitted notice, and Laravel's portal submission action is not ported, so no new-request staff notice was invented.

The generic payroll settings API and Vue screen save standard annual hours, the weekly overtime threshold (read by the pull), banked-overtime liability, the employee-portal team calendar, and the payroll contact/work location. Canadian CRA/Revenu Québec identifiers, dental, remittance, federal-regulation, provincial pay-statement and workers' compensation fields are intentionally absent. The page gate is the Settings section, matching Laravel's route.

Company settings and its members/invitations/branding routes now require a fresh two-factor step-up after authentication, live membership and role. Non-members still receive the uniform 404, API-key and MCP paths are unchanged, and the Vue page preserves unsaved general/branding/invitation input in session storage, redirects to `/two-factor-confirm?from=<same tab>`, and restores it on return. The step-up window expiry was tested with an old confirmation event.

Tests: `TestBillApprovedTimeIntoDraftInvoiceOnceWithDefaults`, `TestBillTimeConcurrentRequestsStampEachEntryAtMostOnce`, `TestInvoiceDeleteAndVoidKeepLaravelTimeStamp`, `TestTimeEntryHistoryIsCompanyScopedAndNewestFirst`, `TestTimeEntryBillHistoryAndProfileOptionsRoutes`, `TestEmployeeProfileApproverAndExplicitTimeOffPolicies`, `TestTimeOffDecisionsQueueDedupedOutboxNotices`, `TestTimeOffNoticesCancelForRevokedInactiveOrPayrolllessRecipients`, `TestTimeOffNoticesUseLaravelSubjectsAndText`, `TestPayrollSettingsGateSaveReloadAndPullEffect`, `TestCompanySettingsRoutesRequireTwoFactorAfterMembership`, plus `PayrollTimeViews.test.ts`, `PayrollEmployeesView.test.ts`, `PayrollSettingsView.test.ts`, `CompanySettingsView.test.ts` and `payroll/api.test.ts`. Mutation checks: removing the step-up call made the 2FA test read settings successfully; removing the send-time Payroll-section check left a notice pending instead of cancelled; changing the bill action's gate to the Customers gate let a customers-only member bill and refused the payroll-only member; replacing the restored-draft order lost the branding draft; removing the history company predicate leaked a forged row from another company. `TestTwoFactorCodeIsNotAPassword` remains green. The concurrent bill test exercises two simultaneous requests; SQLite serializes them, so removing the conditional update alone did not reproduce a double bill in that harness, but the update keeps the read-then-write race safe on the statement itself.

Verification: `gofmt -l cmd internal migrations` empty, `go vet ./...` and `git diff --check` clean; `go test ./... -count=1 -timeout=40m` passed every package; `go test ./cmd/lineledger -run TestServeStartsOnAFreshVolume` passed; focused race runs passed for the ledger billing/history/profile/notice cases, the maintenance notices, and the web billing/settings/step-up cases with `TestTwoFactorCodeIsNotAPassword`. In `web/`, `npm test` passed 107 files / 566 tests, and `npm run typecheck` and `npm run build` passed. `python3 migration/check_parity_manifest.py` passed (`implemented=366, in_progress=169, planned=99, blocked=3, retired=39`), and `python3 migration/check_schema_map.py` passed (`158 tables, 144 models, 63 mapped posting columns`). No Go dependency changed, so no `govulncheck` run was required.


### Manual opening balances

Migration `1795700900` adds the locked company workspace and per-account draft targets, links the maintained journal to its workspace, and marks opening credit memos, checks and deposits on their regular document collections. Reverting the migration removes the relations and restores the previous collection shapes.

The owner can set the company-local as-of date, import or edit each balance grid, and finalize or reopen the workspace. A trial balance target is an as-of GL balance. The posting subtracts other posted activity through the target date, skips AR, AP, inventory, foreign-currency accounts and opening equity, and offsets the difference to Opening Balance Equity or Opening Balance Net Assets. It rebuilds the same journal when the targets change. Its bank and credit-card lines carry a legacy cleared date for the first reconciliation. Opening checks and deposits retain their original dates and appear as separate uncleared items. AR and AP use the existing invoice, bill, credit memo and vendor credit posters, including per-currency control accounts and locked exchange rates. The workspace retains a staged target and an apply error when a period or completed reconciliation blocks a rebuild.

`TestOpeningBalancesOwnerRoutesAndTemplates` covers the seven route gates, seven CSV templates, SPA coexistence, and locked rules. `TestOpeningBalancesPostingAndReconciliation` compares the home-currency journal legs with the rules in Laravel's `OpeningBalanceJournalSyncTest`, `CustomerVendorOpeningBalanceSyncTest` and `OutstandingItemsSyncTest`, then checks the first reconciliation, a completed reconciliation, and the shared bank edit lease. `TestOpeningBalancesConcurrentSavesLockAndImportRollback` covers repeated concurrent saves, cross-company accounts, neighboring company data, lock and reopen, and the QuickBooks trial balance exclusion. `TestOpeningBalancesForeignContactsAndAppliedPayments` checks locked rates, currency-specific controls, settlement guards, exact CSV rounding and rollback after a posting error.

`TestOpeningBalancesReusesQuickBooksActivity` verifies that a matching QuickBooks balance is absorbed into the manual target, a changed target posts only the difference, and an earlier manual date cannot double-post a later imported balance. `TestOpeningBalancesInventoryAndAssets` covers FIFO layers and movements, the cross-workflow inventory guard, the fixed asset opening journal and the maintained journal's subsequent netting.

Four temporary Go overlays removed the service owner gate, existing-activity netting, cleared-line guard and QuickBooks trial-balance overlap guard in isolation. Each produced its corresponding test failure. The checkout kept the production checks throughout.

The Vue screens use explicit saves and authenticated CSV downloads. The Laravel components save grid cells through Livewire and its template controller streams from the company path. The Go workspace reuses the port's source-document audit and journal presentation, including its document memo wording. Its extra safeguards refuse a manual edit to an independently cleared opening item and prevent QuickBooks and the manual workspace from importing the same trial balance or opening inventory. Import validation is bounded to 5 MB and the existing row limit. A posting failure rolls back the entire batch.

The final Go suite, focused race checks for the ledger, web routes and migrations, fresh-volume startup test, gofmt, vet and diff checks passed. The Vue suite passed 561 tests in 107 files, and typecheck and production build passed. The parity manifest and schema map validators passed. The Go module files retained their existing dependencies. Live checks and rehearsals remain postponed.

### Review of the opening balances and payroll leftovers round (2026-11-28)

- Finalizing opening balances wrote the as-of date over a later lock date, which reopened closed books. Laravel does the same. The lock now only moves forward. This is a deliberate difference.
- A missing or renamed Opening Balance Equity account made every workspace page fail. It is now a message on the page.
- The QuickBooks guards are tested one by one: trial balance, invoices, bills and inventory, from each side that has one.
- An employee was not told when an approved request was cancelled, and payroll was not told when a request was approved again after an edit, because the messages shared a dedupe key.
- The settings draft kept across the two-factor step-up is restored only over the settings it was typed against, within 30 minutes, and then removed.
- The two-factor test covered 9 of the 14 settings routes. It covers all 14. Laravel needs only the Payroll section to bill time onto an invoice, confirmed in `routes/web.php` and the page.
- Livewire actions on Laravel's company settings page do not recheck the step-up. The port rechecks every route, which is stricter.

### Billed time released, tax-and-filing retired (2026-11-28)

- Deleting a draft invoice or voiding an invoice makes the time billed on it billable again, with a history row on each entry. Editing keeps it billed, and another invoice's time is untouched. Laravel leaves the stamp, so those hours could never be billed again. This is a deliberate difference (owner decision 2026-11-28). Removing either call, or widening the release to other invoices, fails `TestInvoiceDeleteAndVoidReleaseTheirTime`.
- `web.settings.tax-and-filing` is retired under the US-only decision: Laravel answers 404 unless the company supports `CraTaxFiling`. The sales-tax return pages stay, because US companies use them.

### PocketBase tenant backup and restore

The owner can create, list, cancel, delete and download signed company backups at the Laravel settings URL. A verified staff user can inspect a bundle, confirm the restore and follow its status at `/companies/restore`, including before they have a company. The picker and the setup wizard link to the restore page. The restore creates a separate company with a new slug, record IDs and public IDs. The source and the unrelated company in the rich fixture exported byte-identical bundles before and after the restore.

The bundle includes PocketBase ledger rows, payroll and subledger collections, company settings, budget lines, original bank-statement files and import mappings, opening balances, logos, attachments and accounting audit events. Laravel excludes budgets, bank-statement staging and mappings, and transient migration runs. The Go backup includes the migration-run history but leaves out staged QuickBooks uploads and old worker references. It recomputes bank statement fingerprints and rebuilds the audit chain for the destination. Cross-company report groups, per-user preferences, operational job and security records, portal enrollment and invitations are excluded. Laravel restores inert invitation, API-key and MCP proposal history. The Go bundle omits those records and removes integration account identifiers from audit events. Stripe connection and payment-intent identifiers, OAuth grants, keys, sessions, password hashes, MFA data and portal tokens are excluded. Company and contact tax numbers, and payroll tax IDs, are sealed in the ZIP. Payroll tax IDs are re-encrypted for the destination company and contact. Laravel's encrypted-column exporter can emit plaintext or replace unreadable ciphertext with null. The Go exporter refuses an unreadable encrypted value.

An installation signs the manifest with its local Ed25519 key. Every data and file entry has a SHA-256 digest covered by that signature. For cross-installation restore, obtain the source verification key with `backup:public-key` and configure it in the destination's `LINELEDGER_BACKUP_TRUSTED_KEYS`. For bundles containing tax IDs, configure the same base64-encoded 32-byte `LINELEDGER_BACKUP_ENCRYPTION_KEY` on the source before export and on the destination before restore. Same-installation backups can use the installation's local key. The ZIP parser applies compressed and expanded size limits, per-entry size, compression ratio, file count and JSONL line limits. It refuses unknown collections or fields, unsafe paths, links, missing entries and unsupported schema versions. Laravel bundles are refused before database writes. Go requires the original archive layout, while Laravel tolerates some archives re-zipped with an enclosing folder and warns about some missing or unrecognized content.

Laravel's user remapping is kept. The importer becomes an owner. An existing staff account matched by email retains its source membership role, sections and active or revoked state. Unmatched memberships are skipped and unmatched historical staff activity is attributed to the importer. The bundle never creates a user or changes site privileges. The backup page and each action require an eligible verified staff account, live company ownership, Settings access and a fresh two-factor confirmation. Laravel applies its company two-factor enrollment policy only when that company requires it. Go requires fresh confirmation for this surface in every company. Restore keeps the verified-staff onboarding gate and may be used with no company. The port also applies its normal legal and maintenance checks and its Livewire-equivalent 60 uploads per minute limit. There is no backup-specific subscription gate in the Laravel routes. Download uses a company-bound one-hour signed capability plus the current staff token. It also checks the archive's seven-day expiry, returns private no-store headers and serves directly from the private data volume. Laravel can redirect downloads to object storage and changes the current company on a page load. Go backup reads and downloads do neither.

Web exports and restores run in the existing fenced worker. Repeated confirmation of a restore request returns the same operation. Publication and completion recheck the lease and permissions, and restore completion commits with the new company. The export opens a read-only SQLite WAL transaction before reading tenant data, so writes can continue against the live DB. File keys are immutable and a missing source blob fails the attempt. Restore checks ledger integrity, document control-account postings and inventory control before publishing memberships. A failed restore rolls back rows and synchronously cleans its file journal. Scheduled cleanup handles files left by an interrupted process. Cancelled work cannot publish after cancellation wins the transaction. The Go CLI supports queueing and dry runs, and synchronous export writes an explicit output file. Go retries interrupted work through the lease framework and keeps status in the workspace. Laravel's queue jobs specify one attempt. The Go pruning schedule enqueues midnight UTC work and catches up at startup. It uses the durable job monitor for failures in place of Laravel's schedule-specific failure alert. The tenant ZIP and staged upload are on the private application data volume. Restored attachments and logos use the destination's PocketBase filesystem, including S3 when configured.

Go queues and displays export and restore progress as operation states. The preview shows the company and matched user totals. Laravel also shows grouped table/file counts, user samples and version warnings. The Go restore pauses scheduled report emails for recipient review and coalesces duplicate per-user report favorites or schedules after user fallback. Ledger coverage beyond the exercised fixture and some historical numeric or free-form JSON references remain open. In particular, historical snapshots can contain identifiers with no remaining typed source record, and draft payroll YTD fingerprints can require recalculation after account IDs change. The feature and tenant restore bundle rows remain in progress. This slice does not change the manifest's pre-existing entry for `backup:repair-encrypted-columns`. That command repairs legacy Laravel encrypted casts and was excluded from this work.

The synchronous CLI is an operator path. It requires an active company for export and an active, verified, non-disabled staff recipient for restore. Laravel's synchronous import only looks up an existing user. Go can inspect a bundle in dry-run mode without choosing an owner. A successful Go restore removes the staged upload and gives the user a link to open the new company. The Laravel page redirects as soon as the restore completes. Go stores ZIP entries without compression and limits the archive to 100 MiB so its web importer can accept every exported archive. Laravel's CLI can produce larger archives. Go keeps the completed operation record but does not show Laravel's per-table step results or prune byte totals.

`TestBackupRichRoundTrip` exercises posted payroll and partially paid receivables and payables, trial balance, aging, inventory, bank-register activity, document sequence values, row counts, report references, a budget join and attachment bytes. It restores on the source installation and a separate installation. The registry tests reject newly introduced tenant collections and fields until their backup policy is declared. The security tests exercise separate archive refusals and roll back injected failures after row insertion, integrity checks, file publication and membership insertion. The HTTP workflow verifies live revocation, owner role, step-up, verified email, upload throttling, non-cacheable GET and HEAD downloads, tenant and archive expiry checks, request-scoped restore, duplicate confirmation, cancellation and scheduled pruning.

In a copy outside the checkout, the matching test exited 1 for each of 38 mutation cases. Archive cases covered traversal, absolute and Windows paths, symlinks, duplicate names, per-entry bytes, total expanded bytes, compression ratio, entry count, unknown table and column, oversized JSONL line, checksum, signature, version, and both the legacy marker and actual Laravel directory layout. Restore cases covered forged company identity, cross-company relation resolution, journal balance, AR control postings, settlement applications, inventory controls, JSON credentials, wrong encryption key, tampered membership, filesystem rollback and schema additions. HTTP cases covered owner role, step-up, verified email, tenant-bound download, signed capability, archive expiry, no-store headers, upload rate and idempotent confirmation. These cases include separate inputs for several shared checks.

The built binary completed synchronous export, dry-run inspection, synchronous restore and pruning in a temporary data volume. Each command exited 0. The source and destination payroll encryption keys were distinct in the cross-installation encryption test, which verified the restored tax ID with the destination key.

Verification exited 0 for `gofmt -l cmd internal migrations` (empty output), `go vet ./...`, `go test ./... -count=1 -timeout=40m`, the fresh-volume startup test, the focused backup and HTTP race tests, both migration validators, and `git diff --check`. In `web/`, `npm test` passed 572 tests in 107 files, and typecheck and production build exited 0. `govulncheck` exited 0 and reported no vulnerabilities. One earlier HTTP race run exercised PocketBase's native cron start/stop in the test harness. The binary uses LineLedger's replacement scheduler, and the harness now disables the native ticker and enqueues the scheduled window directly. The focused rerun passed.

### Review of the backup and employee portal round (2026-11-28)

- The portal sign-in limit answered 429 only for addresses that have an account, which told a caller which addresses exist. It now counts every submitted address, as Laravel does, for both portals.
- A pay statement showed regular and vacation pay and totals only. It now itemises every earning, deduction, employer benefit and accrual with its year-to-date amount, as `PayStatementYtdCalculator` does. The year is the whole calendar year of posted runs, in either direction, as in Laravel. The masked tax identifier Laravel prints is not shown.
- An address saved from the portal ignored a staff member's edit lease and overwrote newer changes. It now yields to both.
- The portal time list returned the billing rate. It no longer does. The team calendar returns at most six weeks per request.
- The employee portal signs in with an emailed code only so far. Laravel also offers an optional portal password, which the owner asked to have ported (2026-11-28).
- A company over 100 MiB, or with a table over 64 MiB, could not be exported at all. Rows are now compressed and archives may reach 4 GiB. The web upload stays at 100 MiB, as in Laravel, and `backup:import --sync` restores larger ones. This replaces the 100 MiB export limit described above.
- One user could stage any number of uploads, each kept for a week. The limit is three. A second export request returns the one in progress; Laravel queues another.
- Mutations: eight of the backup limits and eighteen of the portal fixes each failed a test.

### Documents and inbox round (2026-11-28)

Details, Laravel differences, auth changes and the worker's mutations are in `migration/lane-notes/documents-inbox.md`. The review changed these points:

- Promotion is one transaction: the claim, the bill or expense, the attachment and the item commit together. Two reviewers choosing different document types used to create two documents, and a crash could leave a document behind that another user would create again. The idempotency key and the separate claim described in the notes are gone.
- A receipt read that finished late could reopen an item already promoted or dismissed. It now changes only an item still being read. A promoted item can no longer be dismissed.
- A deposit could be matched as a payment. Zero lines are skipped and the read date is the default, as in Laravel.
- Inbound mail is refused for a suspended or deleted company and from a disabled or unverified user.
- A folder's creator who loses the Documents section loses the folder's files.
- The inbox settings saved the whole company row and could undo another change made meanwhile.
- Tax overrides are range-checked and part of the bill's idempotency payload.
- Files can be dropped on the inbox, and an item whose reading failed can be reviewed.
- Backups include folders and inbox items. Sharing follows the memberships that are restored, as in Laravel. The forwarding address is never exported. A restored unread document waits for review.
- The category suggestion matches earlier bank descriptions by substring; Laravel also normalizes them. Open.

### Employee portal password and REST API v1 (2026-11-28)

Details are in `migration/lane-notes/employee-portal-password.md` and `migration/lane-notes/api-v1.md`. The review changed these points of the password work:

- The sign-in compared the password while holding the database write lock, so a few requests from anyone could have stalled every write. It compares first and rechecks access and the stored password in the transaction.
- Refused sign-ins were rolled back with their transaction and never reached the security log.
- A token whose session could not be read counted as an unbound session. It is refused. Password tokens cannot be refreshed, and expired bindings are removed.
- The compromised-password check of Laravel's production password rule is still missing for staff and portal passwords. It is on the checklist (item 12).

Every API v1 operation was compared with its Laravel controller, request and resource. The ability, section, isolation, response-shape and OpenAPI tests enumerate the registered operations.

### Site administration and support (2026-11-28)

Details, Laravel differences and auth changes are in `migration/lane-notes/admin-support.md`. The review changed these points:

- The console opened with an emailed code. It asks for the password, as Laravel's `password.confirm` does, and an emailed code never replaces it.
- The last-admin checks ran before their transaction, so two admins could remove each other. They are part of it. Changing the last admin's email address is refused, because the new address would have to be verified first. Both are stricter than Laravel.
- `admin:provision` kept the password, sessions and keys of whoever had already registered the address. It replaces them, checks the password policy, and reads the password from standard input or `LINELEDGER_ADMIN_PASSWORD` instead of an argument.
- A purge was refused for any company with an audit chain, and missed some stored files. It removes the company's chain, sequences, files and backup bundles, and nothing of any other company. The append-only guard is lifted only inside the transaction. This replaces the limit in the notes.
- Times written by disable were in a form the rest of the system could not read.
- A support message and its notifications commit together.
- Deliberate difference: the first person to register does not become the site admin, as in Laravel. The operator runs `admin:provision`.
- The site admin's payroll grant is not part of a company backup.

### Bills, payments, assets, banking and tax pages, first part (2026-11-28)

The screens and routes are merged from `migration/lane-notes/bills-assets-banking.md`. The review found one test for all the new routes and two mutations, so rows proven only by that test stay in progress until the follow-up round. The notes' claim that every new route is in the isolation loop is wrong: the loop covers seven lists. A held or lost edit lease on a tax return is answered as such. Open: lease on tax payments, transfer pairing tests, the split dialog, bulk categorize and pay bills, the statement import job, reconciliation exports, saved account preference and the cheque gaps.

### Reports, management packages and bundles (2026-11-29)

Details are in `migration/lane-notes/reports.md`. The management package PDF and the memorized group ZIP are no longer blocked. The review changed these points:

- `reports:send-scheduled --sync` sent before it recorded anything, so the server running at the same time could send the same email. It queues and advances in one transaction, claims each email before sending, and leaves one it could not send for the server to retry.
- The list of contents ran off the page, and its page numbers shifted, when it needed a second page.
- The cover logo used its pixel height as millimetres.

### Insights, proof, legal acceptance and operator commands (2026-11-29)

Details are in `migration/lane-notes/insights-proof-commands.md`. The review changed these points:

- The insight worker was bound as a second pool. The start hook has one id, so it replaced the first pool, and every other background job would have stopped. There is one pool, and binding another is an error (`TestOnlyOneWorkerPoolPerApp`).
- Insight figures left out voided entries but counted their reversals, so a voided sale showed as negative revenue.
- The AI switch and the dashboard preference saved a stale company or user row and could undo another change, such as an account being disabled.
- `integrity:check --fix` wrote balances computed before its transaction and could overwrite a posting made in between.
- `audit:verify` and `integrity:check` have Laravel's names. A command run again on the same day works again instead of doing nothing.
- Open: the insight card on the dashboard, the durable QuickBooks replay job, and the rest of `integrity:check --fix`.
- For the owner: passkeys (`package.passkeys`), and five commands that only repair data written by older Laravel versions (`backup:repair-encrypted-columns`, `banking:backfill-line-memos`, `banking:backfill-reconciliation-stamps`, `currency:backfill-reversal-memos`, `migration:backfill-contact-links`).

### Contacts, lists, inventory settings and device sessions (2026-11-29)

Details are in the lane's file under `migration/lane-notes/`. The review changed these points:

- A revoked device got back in by leaving out `Bearer` or by changing the part of the token its fingerprint covered. The fingerprint is of the signed session id, and the token is read the way PocketBase reads it.
- Changing the password left the other devices in the list.
- Saving a contact through a client that does not know the new fields cleared them, a change to only a new field was treated as a repeat and ignored, and a contact could be its own ancestor.
- The public API accepted the staff page's `payable_account_name`. It does not.
- The compromised-password check applies to staff and portal passwords.
- Left for the next round: separate customer, vendor and employee pages, opening balance on create, period override, account merge, statement columns, the second invoice layout, and the other items in the lane notes.

### MCP and OAuth row by row, backup references (2026-11-29)

Details, Laravel differences and the review corrections are in `migration/lane-notes/mcp-backup.md`. Restoring recalculated the basis of every calculated pay run, so a stale run became postable; restored saved reports could not be read; and credentials nested in unclassified JSON were not refused. All three are fixed, with tests that fail without the fix. For the owner: `package.passport-device` (Laravel never enables the device grant).

### Bills, banking and tax, second part (2026-11-29)

Details, remaining differences and the review corrections are in `migration/lane-notes/bills-assets-banking.md`. Tax return pages need Reports, and tax agency and code lists need Lists, as in Laravel. Open: the pre-printed cheque coordinates and keeping a manual tax override on invoice, credit memo and sales order lines.

### Insight card, currencies, integrity, coverage lists (2026-11-29)

Details and the review corrections are in `migration/lane-notes/leftovers-b.md`. The lane left items open and lists them; a follow-up round finishes them.

### Contacts pages, account merge, closed-period override, lists and sales layouts (2026-11-29)

Details and the review corrections are in `migration/lane-notes/leftovers-a.md`. Auth change: the closed-period override asks an owner or admin for the password, as in Laravel.

### Cheques at the pre-printed coordinates (2026-11-29)

All three kinds of cheque print at the points of `config/cheque.php`; the tests decode the page and check every field. See `migration/lane-notes/leftovers-c.md`. The sales half of the lane was not merged: Laravel has no tax override on sales lines.

### Owner decisions (2026-11-29)

- Retired: the five commands that repair data written by older Laravel versions, and `package.passport-device`.
- Passkeys are not retired. They are a future feature, done after parity and setup.

### Server tests for rows proven only by Vue tests (2026-11-29)

96 rows have a live-server test each, and the manifest check refuses an implemented row that links only to a Vue test. The work found three defects: the purchase order and vendor credit lists always failed, the asset search read columns that do not exist, and two redirects worked only in the browser. 14 list rows went back to in progress with their difference. `migration/lane-notes/leftovers-e.md` has each row.

### Onboarding, payroll pages, statement preview, override on every form (2026-11-29)

See `migration/lane-notes/leftovers-f.md`. Its leftovers showed features with a table in the schema map that the port does not have (invoice payment requests, automatic customer credits, the company two-factor rule, the duplicate bill warning). `migration/laravel_column_audit.py` lists every Laravel column without a field of that name; a lane resolves each one.

### QuickBooks replay in the job pool, Turnstile, mail, integrity (2026-11-29)

Details and the review corrections (two ways around the challenge, a dropped content security policy) are in `migration/lane-notes/leftovers-d.md`. Auth change: with Turnstile configured, signup, invitation signup, staff login and password reset need its token, as in Laravel.

### Every form, field by field (2026-11-29)

The field tables, the fixes and the review corrections are in `migration/lane-notes/leftovers-g.md`. Opening a stored record and saving it unchanged changes no column, tested for every document type.

### Every list page (2026-11-29)

The list tables and the review corrections are in `migration/lane-notes/leftovers-h.md`. The duplicate bill warning asks the server, because the form no longer loads every bill.

### Every Laravel column (2026-11-29)

Each column without a field of its own name has a decision in `migration/lane-notes/leftovers-i.md`, with the review corrections. Ported: invoice payment schedules, automatic customer credits, the company two-factor rule, void date and user, saved report order, payroll profile fields. Auth change: a company can refuse owners and admins whose account has never completed the password and emailed-code sign-in, as in Laravel. Still open: audit request details, draft create and edit audit rows, the asset source link, stock movement journal and notes, section cleanup when an account changes type, and payroll class and location.

### Payroll forms and contacts created from a form (2026-11-29)

The field tables and the review corrections are in `migration/lane-notes/leftovers-j.md`. A typed customer or vendor is always new, as in Laravel; only the payee picker reuses a name. Calculated pay runs keep the wage account, class and location they were calculated with. A void now reverses class, location and fund too. Auth change: creating a contact from a document needs a staff session, so API keys and AI apps can't.

### Audit request details, draft audit rows, asset sources, stock movement details (2026-11-29)

The sources, the review corrections and the differences that remain are in `migration/lane-notes/leftovers-k.md`. Rows written before this still verify, and older signed archives still restore. Auth change: saving a cheque can update the payee's address, after the person confirms it, only for staff who may edit that contact.

### Parity check 1 fixes: sales, customers, inventory (2026-11-29)

The check is `migration/lane-notes/parity-check-1.md`; each fix, its test and the review corrections are in `migration/lane-notes/parity-fixes-1.md`. Deposits can pick customer receipts, stock adjustments have Laravel's reasons and keep class and location, and inventory costs in the order and with the rounding Laravel uses.

### Parity check 3 fixes: payroll, reports, insights (2026-11-29)

The check is `migration/lane-notes/parity-check-3.md`; each fix, its test and the review corrections are in `migration/lane-notes/parity-fixes-3.md`. Full checks passed on the merged code; the race run is shared with the 2A and 2B fixes and follows them. Auth change: the payroll register PDF needs the Payroll section; assigning unattributed A/R and recognizing deferred contributions need the Reports section, staff only, as in Laravel.

### Parity check 2A fixes: accounts, checks, assets, bank memos (2026-11-29)

The check is `migration/lane-notes/parity-check-2.md`; the fixes and review corrections are in `migration/lane-notes/parity-fixes-2a.md`. Auth change: the bank register needs Banking instead of Accounting, and other account types need both; check number suggestions need Banking; asset archive, restore, delete and attachments need Accounting.

### Parity check 2B fixes: route permissions, recurring documents, statement files (2026-11-29)

The check is `migration/lane-notes/parity-check-2.md`; the fixes and review corrections are in `migration/lane-notes/parity-fixes-2b.md`. Auth change, approved by the user: admins can change company settings and manage invitations, Settings members can read the settings, Customers or Vendors can manage both kinds of recurring document, Other names needs Lists. Members, company deletion and the AI-write switch stay owner-only.

### Parity check 5 fixes: budgets, tax payments, list filters, PDFs (2026-11-29)

The check is `migration/lane-notes/parity-check-5.md`; the fixes and review corrections are in `migration/lane-notes/parity-fixes-5.md`. The internal memo no longer reaches customers or vendors through a PDF or the portal API.

### Parity check 6 fixes, part A (2026-11-29)

The check is `migration/lane-notes/parity-check-6.md`; the fixes and review corrections are in `migration/lane-notes/parity-fixes-6a.md`. Access: Reports members can attach files to tax returns, and the attachment list shows each document's number or name, as in Laravel.

### Parity check 7 fixes: API v1 and AI tools (2026-11-29)

The check is `migration/lane-notes/parity-check-7.md`; the fixes are in `migration/lane-notes/parity-fixes-7.md`. No change to what an API key or AI app may call. Difference: AI app access tokens last 15 minutes, where Laravel's last 15 days.

### Parity check 6 fixes, part B (2026-11-29)

The fixes and review corrections are in `migration/lane-notes/parity-fixes-6b.md`. No access changes. The nightly integrity email stays one per company.

### Parity check 4 fixes: sign-in, accounts, QuickBooks, skipped rows (2026-11-29)

The check is `migration/lane-notes/parity-check-4.md`; the fixes and review corrections are in `migration/lane-notes/parity-fixes-4.md`. Auth change: durable sign-in, code, registration and reset limits; password screening on by default in production; staff can delete their own account; wrong two-factor codes are logged. QuickBooks import needs both Settings and Accounting, decided by the owner (Laravel needs only Settings).

### Lists and the deposit picker (2026-11-29)

The fixes and review corrections are in `migration/lane-notes/parity-fixes-lists.md`. Auth change, approved by the owner: the item, item-category and asset-category editors need Lists, as in Laravel, instead of Inventory or Accounting. Lists also gains both CSV imports and account pickers without balances. Customers and Vendors gain the active-item picker, and Banking gains the undeposited-receipt export. A member with Lists alone does not see the average cost.

### Closing audit and fixes (2026-11-30)

Four closing audits (`migration/lane-notes/closing-audit-A.md` to `-D.md`) rechecked all 84 findings of parity checks 1 to 7 and found none open. They found pages that loaded shared data through another section's route, and smaller differences; the fixes are in `migration/lane-notes/closing-fixes-pickers.md` and `closing-fixes-forms.md`. Auth change, approved by the owner on 2026-11-30: each form's options are served under its own section, without balances; Banking can look up one chosen payee's billing address and account number for a check; `/reference-lists` reads need Lists; controls Laravel's forms do not have are removed. A sole owner of a deleted company can delete their account, as in Laravel. Every company page is tested with the real router and only its own section.

### Interface in the Laravel look: shell and dashboard (2026-11-30)

The notes are in `migration/lane-notes/ui-shell.md`. The app has Laravel's sidebar, colors, font, shared components, dashboard and page frames. Auth change, approved by the owner on 2026-11-30: Banking sees six months of cash movement totals; Employees see posted reimbursements in Recent transactions; members see their current company's branding, their own unread support count and, with Reports, their own favorites; the QuickBooks resume banner needs Settings and Accounting.

### Printed reports and inspection fixes (2026-11-30)

The notes are in `migration/lane-notes/ui-reports.md`; the visual inspection that found the problems is summarized there. Report addresses open directly, report and document PDFs follow the Blade layouts, filters use pickers, and a page of a section the member does not have says so. Auth change, approved by the owner on 2026-11-30: `/me` returns the member's own sections and the disabled ones; report readers get option names for their filters. Still generic: the combined income statement, balance sheet and cash flow PDFs.

### Page interiors, first pass (2026-11-30)

Sales, purchases and banking pages follow their Blade views; notes in `migration/lane-notes/ui-pages-*.md`, remaining differences listed there and assigned to a second pass. Auth: no section or route widened. Existing responses gained figures for members who already have the section: cleared marks and ledger/cleared balances (Banking register), entry totals (Accounting journal list), pay run of a check (Payroll), line counts (Inventory adjustments). `comboSearch.ts` ports Laravel's account picker order. 93 screen breaks on the moved controls: 47 caught, 46 open for the second pass, listed in `migration/lane-notes/ui-pages-review.md`.

### Settings, sign-in, portals, support and reports, first pass (2026-11-30)

Notes in `migration/lane-notes/ui-pages-settings.md`, including what is still different. Auth: no change. Combined statement PDFs follow the Blade sections with a column per company; aging PDFs keep names whole; combined reports are stamped in UTC as in Laravel, single-company ones in the company's timezone.


### Second UI pass and independent inspection (2026-12-03)

The four second-pass changesets are `1be59851`, `ccb798b7`, `7f56ef41`, and
`0c164d35`. The [banking](lane-notes/ui-pages-banking-2.md),
[sales](lane-notes/ui-pages-sales-2.md), [purchasing](lane-notes/ui-pages-purchases-2.md),
and [settings](lane-notes/ui-pages-settings-2.md) notes provide their coverage,
response additions and remaining differences. The combined build passed the
Go suite, targeted race checks, 1,000 Vue tests and embedded startup.

The final desktop-first inspection covered 70 states at 1440×900 and 1280×900,
plus mobile and dark samples. No tested page failed or overflowed at desktop
widths. Three findings were fixed in `4b0def00`: purchase-order actions now
collapse into a menu, empty combined report sections are suppressed, and
mobile sales editors hide the clipped desktop table header. After the fixes,
1,002 Vue tests and the production build passed. The 70-state live inspection
preceded that fix commit.

### Fresh-install schema baseline (2026-12-03)

Commit `7da56808` replaced 145 development migrations with
[one Go baseline](../migrations/1795700000_baseline.go). On separate disposable
volumes the two install paths produced equivalent collection metadata and
rules, 557 SQLite objects, storage constraints and default records. Auth
and OAuth secrets are generated for each installation. The Go suite,
`go vet`, structural schema checks and a fresh-install CLI run passed.
A second `migrate up` did no work. Baseline rollback is refused.

### Release evidence checkpoint (2026-12-04)

The structural checker reports 676 rows. The strict gate still reports 624
implementation rows awaiting verification and 13 referenced fixture families
planned. The 625th release-blocking row has an approved retirement. The real
first-company QuickBooks rehearsal (case 65), clean-host deployment, restore
drill and signed approvals are outstanding.

The documented local setup passed on a disposable volume with Go 1.27.4
and Node 24.22.1. The smoke test applied the baseline, ran bootstrap and
first-admin provisioning, checked readiness and the SPA and OpenAPI routes,
completed staff password plus OTP using a loopback SMTP capture, accepted
legal documents, and created a US company. The Vue suite passed 1,006 tests
and the production asset build passed. Caddy validation and Compose
configuration parsing passed. The container runtime was unavailable for an
image smoke test, and production SMTP and staging remain unverified.
