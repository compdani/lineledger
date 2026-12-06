# PocketBase migration status and release checklist

**Updated December 4, 2026.** This is the current handoff for Juniper Tally on
`pocketbase-migration`. The implementation checkpoint is `7da56808`. The
candidate runs locally on a fresh PocketBase volume. Production acceptance
and the first-company cutover are still open.

[Local setup](../cmd/lineledger/README.md#local-setup) ·
[Deployment](../deploy/pocketbase/README.md) ·
[Operator runbooks](operator-runbooks.md) ·
[Migration plan](pocketbase-migration-plan.md) ·
[Historical evidence](../migration/release-evidence.md)

## What ships in the candidate

| Area | Current state |
| --- | --- |
| Runtime and schema | A Go binary, PocketBase/SQLite, and Vue. The production container embeds the Vue build. One application baseline installs 142 collection definitions, triggers and seed settings, with independent secrets per installation. The 145 development migrations were flattened before any PocketBase database was deployed. The baseline is for a fresh volume and rejects rollback. |
| Setup and identity | Operator bootstrap and first staff site-admin provisioning, staff password plus email code, separate customer and employee identities, legal acceptance, invitations, recovery, device sessions, and an eight-step US company setup wizard. Public signup starts closed. |
| Bookkeeping | Staff Accounting, Banking and reconciliation, Sales, Purchases, Inventory, assets, budgets, fundraising, generic payroll, sales tax and 1099 reports, customer and employee portals, administration, support, documents and inbox. Go command tests and Vue page tests cover core flows and section boundaries. |
| Reports and integration | Staff and combined reports, saved reports, print and exports, REST v1, MCP read/proposal flows, Stripe Connect and Checkout, inbound mail, durable jobs and schedules, protected files, signed tenant backup and restore. A live provider rehearsal remains separate from implementation evidence. |
| QuickBooks | Both opening-balance and full-history paths, including Journal CSV and IIF, are implemented. The [QuickBooks matrix](../migration/quickbooks-parity.yaml) has 64 of 65 cases verified. The remaining case is the first-company rehearsal with actual exports. The 2,001-transaction case is a synthetic smoke test. |
| Interface | Laravel-style shell, dashboard, document forms, settings, reports and PDFs. An independent desktop-first review covered 70 states across desktop, mobile spot checks, and dark samples. It found three layout defects, fixed in `4b0def00`. The fixes passed 1,002 Vue tests and the production build. The post-fix check used automated tests. |

The [parity manifest](../migration/parity-manifest.yaml) inventories **676** rows:
**629 implemented, 46 retired, one planned**. The structural check passes,
including 363 Laravel web routes, 143 v1 operations plus OpenAPI, 39 exports,
28 commands, 13 scheduled tasks, and 10 queued jobs. Coverage counts describe
the source contract. The strict release check currently reports **624
release-blocking rows awaiting verified status** and **13 referenced fixture
families still planned**. The 625th release-blocking row has an approved
retirement. The one planned implementation row is the deferred passkeys
package, which is outside the first-release gate.

## Decisions that govern the port

| Decision | Consequence and source |
| --- | --- |
| US companies and English UI | Canada, Québec, the UK and French remain on `pocketbase-ca-uk`. Foreign-currency accounting and generic payroll remain in scope. Payroll accepts explicit deductions and contributions. Automatic US withholding, FICA and W-2 are follow-up work. See the [scope decision](../migration/release-evidence.md#us-only-scope-change) and [manifest retirements](../migration/parity-manifest.yaml). |
| Fresh PocketBase volume and QuickBooks history | Laravel/MySQL remains a disposable parity reference. QuickBooks Desktop exports supply the historical books. There is no in-place Laravel upgrade. The first-release baseline is forward-only; a recovery uses a backup and the matching image and keys. |
| Deployment and persistent storage | PocketBase serves the app and embedded Vue build in one container. On Railway, mount one persistent volume at `/pb/pb_data` for a fresh service. The image starts PocketBase against the service's mount path. Railway provides HTTPS and runs one writable replica. [Railway setup](../deploy/pocketbase/README.md#railway-single-container-deployment) |
| Identity and signing | Staff use password plus email OTP and email-based recovery. Customer and employee portal audiences stay separate; the employee portal supports its configured password flow. Operator superusers are separate and production requires MFA. The operator IP allowlist is optional. The first staff site admin is provisioned at the console. Passkeys are deferred until after parity and setup. The owner retired Passport device flow and five Laravel-only data repair commands. See the [owner record](../migration/release-evidence.md#owner-decisions-2026-11-29). |
| QuickBooks and shared choice permissions | QuickBooks requires **Settings and Accounting**. Lists owns item, item-category and asset-category editors and CSV imports. Form pickers return choices under the form's own section and omit balances; average item cost remains Inventory-only. Banking can look up the chosen check payee's billing details and read the bank register; nonbank account registers additionally require Accounting. See [QuickBooks access](../migration/lane-notes/parity-fixes-4.md), [Lists](../migration/lane-notes/parity-fixes-lists.md), and [form option rules](../migration/lane-notes/closing-fixes-pickers.md). |
| Company management and dashboard access | Settings members can read settings; eligible admins can edit company settings and manage invitations. Membership changes, company deletion and the AI-write switch remain owner-only. Approved shell projections return the current company's branding, a member's own sections and notices, and figures under the corresponding Banking, Employees, or Reports section. See [route decisions](../migration/lane-notes/parity-fixes-2b.md), [shell](../migration/lane-notes/ui-shell.md), and [reports](../migration/lane-notes/ui-reports.md). |
| Integration behavior | MCP API-key and OAuth access remains tenant-scoped. OAuth consent requires password confirmation, access tokens last 15 minutes, and writes need both the server and company switches plus explicit proposal confirmation. Stripe uses hosted Checkout for supported USD portal payments; a recorded refund also needs the connected Stripe account's refund procedure. See [MCP setup](pocketbase-mcp.md) and [Stripe setup](../deploy/pocketbase/README.md#stripe-connect). |

## What is missing before release

- [ ] **Close the strict parity gate.** Publish the 13 missing fixture families
  and tie each release-blocking row to existing passing tests and checked-in
  evidence before changing it to `verified`. Group the fixture work into
  public and identity journeys; the role/section matrix; mixed-currency US
  and payroll; restricted funds and combined reports; customer portal and
  Stripe; a production-scale QuickBooks import; tenant bundles; v1 and MCP;
  jobs; and files/inbox. Keep fixture data synthetic.
- [ ] **Resolve remaining behavior and UI differences.** Triage the second-pass
  notes for [banking](../migration/lane-notes/ui-pages-banking-2.md),
  [sales](../migration/lane-notes/ui-pages-sales-2.md),
  [purchases and payroll](../migration/lane-notes/ui-pages-purchases-2.md), and
  [settings and reports](../migration/lane-notes/ui-pages-settings-2.md).
  Examples include check and purchase editor column resizing, chart column
  preferences stored per browser, some statement and sales detail fields,
  immediate report email, report charts and footer notes, and portal branding.
  The generic US payroll has no per-run withholding override contract. Record
  owner disposition for each material difference before treating its row as
  verified.
- [ ] **Exercise the deployment on a clean host.** Build the release image from
  the selected commit and record its digest. Verify canonical HTTPS,
  operator network restrictions and any configured proxy, settings and payroll
  keys, protected downloads,
  first staff onboarding and recovery, and real SMTP delivery. Exercise Stripe,
  MCP, FX and inbound email on staging before enabling them for a company.
  The Railway path still needs a staging rehearsal covering fresh-volume setup,
  persistence across redeploys, and enforcement of any configured operator IP restrictions.
- [ ] **Close the scheduler gate.** The executable has a local managed-clock
  mitigation for the pinned PocketBase cron shutdown race. Verify the upstream
  fix and the version change in a production-shaped start, tick and shutdown
  drill. Record the test evidence.
- [ ] **Rehearse restore and upgrades.** Restore the database, files and keys on
  a separate host and validate a signed tenant bundle independently. Meet the
  **one-hour recovery point** and **four-hour recovery time**. Verify readiness,
  protected files, audit hashes, journal integrity and provider replay.
- [ ] **Rehearse the first company and sign off.** Run its chosen import mode
  with actual exports. Reconcile trial balance, control accounts and AR/AP
  aging, banks, inventory, assets and other applicable records to zero
  unexplained differences. Record the last QuickBooks and first Juniper Tally
  posting dates and prove a posting pause of **two hours or less**. Obtain
  product and security identity approval and accounting/owner reconciliation
  approval. [Thresholds and sign-off record](../migration/release-evidence.md#release-checks)
- [ ] **Cut over and retire the reference.** Enable people and integrations only
  after the first-company gates pass. Keep the source exports, QuickBooks
  reference, and previous application artifacts through acceptance. Remove
  the Laravel runtime and its packaging in [`old/`](../old/README.md) only
  after the cutover and restore are accepted. [Cutover and rollback plan](pocketbase-migration-plan.md#phase-7--launch-the-first-production-company)

Post-parity work includes passkeys, automatic US payroll tax calculations and
filings, and recapturing the remaining Laravel-source help images for the
PocketBase UI. [Documentation generator](../migration/build_docs.py)

## Repeatable checks

From the repository root, with the pinned Go/Node versions and PyYAML 6.0.2 in
the active Python environment:

```sh
go test ./... -timeout=20m
go vet ./...
(cd web && npm ci && npm test && npm run build)
python3 migration/check_schema_map.py
python3 migration/check_parity_manifest.py
python3 migration/check_parity_manifest.py --release
```

The [CI workflow](../.github/workflows/migration-parity.yml) also runs Go tests
with the race detector in four shards and runs dependency vulnerability
analysis. Its release mode is explicit. Record the exact commit and output
from the release check before promotion.
