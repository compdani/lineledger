# LineLedger migration to PocketBase

This plan replaces the Laravel, PHP, Blade, Livewire, and MySQL runtime with an extended PocketBase binary and a web frontend. The baseline is LineLedger 1.4.4 at `cac5fce077f8c0001ad62010844f95acdd2cbe89`. The [Laravel/PHP functionality inventory](laravel-php-functionality-inventory.md) is the scope register. Use its route, domain, schedule, schema, and test indexes as implementation checklists. Update those checklists for any later source changes before closing the release scope. **Deployment starts with an empty PocketBase volume. QuickBooks exports are the sole source of historical business data.** Laravel and MySQL can run disposable synthetic fixtures as a behavior reference during development.

The PocketBase product targets US companies and uses English. Canada, Québec, the UK and French are out of scope (see `pocketbase-ca-uk`). Multi-currency accounting and generic payroll stay in scope. US federal and state withholding, FICA and W-2 work follow parity.

- [Implementation status](#implementation-status)
- [Architecture and compatibility decisions](#1-architecture-and-compatibility-decisions)
- [Implementation phases and release gates](#2-delivery-sequence-and-gates)
- [QuickBooks onboarding and reconciliation](#phase-5--import-and-reconcile-quickbooks)
- [QuickBooks Desktop backup import](#quickbooks-backup-recovery-in-go)
- [First production launch and recovery](#phase-7--launch-the-first-production-company)
- [Required implementation verification](#3-required-implementation-verification)

## Implementation status

**December 4, 2026.** The Go/PocketBase and Vue candidate is assembled. Its
fresh-install baseline, local setup, business workflows, both QuickBooks
import modes, and the UI parity passes are in the migration branch. The strict
release evidence gate, clean-host deployment, timed restore, first-company
reconciliation and identity sign-offs remain open.

The [current release checklist](pocketbase-parity-checklist.md) is the status
record for implemented scope, owner decisions and next work. The work items
below are the delivery design and cutover procedure. The
[release evidence](../migration/release-evidence.md) preserves the earlier
implementation checkpoints.

## 1. Architecture and compatibility decisions

| Area | Decision |
|---|---|
| Backend | Embed `ganigeorgiev.com/pocketbase/pocketbase` **v0.42.3** in a Go binary. Start with Go **1.27.4**, commit the module and checksums, and pin the build image digest. Upgrade PocketBase deliberately after rehearsing its migrations on a restored copy. |
| Frontend | Vue 3, TypeScript, Vite, Vue Router, the official PocketBase JS SDK, and Tailwind. Use Vue I18n for the US-English release. Use the same origin and serve embedded build assets from the PocketBase binary. Preserve workflows and accessible print/download behavior. Replace Blade, Flux, Alpine, and Livewire screens as each workflow is ported. |
| Data | PocketBase base/auth collections on its bundled SQLite database. Start from one fresh-install baseline. Add ordered Go migrations for later changes and use collection validation, indexes, and the Record API. Use transactions and parameter-bound SQL for multi-record writes and ledger reads respectively. |
| API | Preserve REST `/api/v1`, including integer IDs, error envelopes, scopes, lifecycle actions, and both update methods. Same-origin UI commands use `/api/lineledger`. Both call the same Go services. |
| Identity | PocketBase auth collections and native login, verification, reset, and email-change APIs. Staff use password plus email OTP. Customer and employee portals use separate auth collections. Customers use email OTP; the employee portal also supports company-scoped passwords when configured. Enroll the operator, staff, and eligible portal contacts on the new installation. |
| Public contracts | Keep URL patterns for tenant, portal, and webhook routes, signed document behavior, outbound file formats, native tenant bundle restore, and both MCP servers. Preserve explicit redirects for replaced app pages. |
| Deployment | One writable PocketBase instance per installation, one persistent volume, one canonical public origin. Serve HTTPS directly with PocketBase or use a reverse proxy when the host needs edge controls. Use PocketBase backups to a separate S3-compatible backup bucket. Keep live uploaded files on the volume for the first release. |
| First launch | Create a fresh PocketBase installation. Ship both QuickBooks import modes with the full existing LineLedger compatibility before release. Rehearse the selected mode with the first company’s actual exports. |

PocketBase is pre-1.0 and upstream warns that production-critical users must be able to handle compatibility changes and manual migrations. Treat the version pin, tested restore, deployment gate, and single-writer design as release requirements. PocketBase's supported embedded database is SQLite. [PocketBase introduction](https://pocketbase.io/docs/), [Pinned Go module](https://pkg.go.dev/ganigeorgiev.com/pocketbase/pocketbase@v0.42.3), [Go module definition](https://proxy.golang.org/ganigeorgiev.com/pocketbase/pocketbase/@v/v0.42.3.mod), [PocketBase FAQ](https://pocketbase.io/faq/)

### 1.1 Native feature allocation

| Use PocketBase directly | Add LineLedger behavior at the boundary |
|---|---|
| Auth collections, password hashing, emailed OTP/MFA, verification, password reset, email change, login alerts, token validation | Invitation redemption, portal contact linking, role and section checks, mandatory verification and step-up on privileged actions, application logout-all |
| Record and relation fields, filters, list pagination, indexes, API Rules | Tenant-aware authorization, field-level write restrictions, lifecycle transitions, scoped access to sensitive records |
| Go migrations, record validation and saves, `RunInTransaction` | Exact-money arithmetic, posting and reversals, audit history, idempotency, cross-record constraints, reporting queries |
| File fields, protected file tokens, storage API, MailClient, request logs, rate limiter | Record-specific attachment access, imports and document rendering, domain mail templates, audit and alert policies |
| `app.Cron()`, CLI, backups, operator Dashboard | Durable jobs/outbox, tenant ZIPs and restore, app admin UI, OAuth issuer for MCP compatibility |
| Native static serving and auth middleware | Vue route fallback, health readiness, webhooks, API v1 adapters, CSP and trusted ingress |

Expose native collection CRUD only when the collection has a complete declarative policy. A rule is an access predicate and a row filter on the native API. Go service calls need their own authorization. PocketBase superusers bypass collection rules and are reserved for operators. [PocketBase collections](https://pocketbase.io/docs/collections/), [API rules](https://pocketbase.io/docs/api-rules-and-filters/), [Go routing and middleware](https://pocketbase.io/docs/go-routing/), [Record operations](https://pocketbase.io/docs/go-records/)

## 2. Delivery sequence and gates

Merge each phase into a staging PocketBase deployment. Launch the first production company in work item 83. Within a phase, complete each work item in order and attach the tests and output indicated by its gate.

| Phase | Work items | Required evidence |
|---|---|---|
| 0. Baseline | 00–03 | Supported contract manifest, representative fixtures, target workload and scale, identity/SQLite proof |
| 1. Platform and identity | 10–16 | Fresh install, native login journeys, access matrix, protected-file checks, repeatable deploy and restore |
| 2. Data and ledger core | 20–27 | Exact-money and transaction tests, balanced and reconciled fixture ledger, posting retry tests |
| 3. Workflows | 30–40 | Feature parity and golden outputs across all inventory domains, including regional workflows |
| 4. Integrations and jobs | 50–56 | v1 parity, MCP connection and authorization, job recovery, webhook retry and duplicate processing tests |
| 5. QuickBooks onboarding | 60–67 | Both modes and every accepted input, option and accounting behavior pass parity, first company rehearsal reconciled |
| 6. Production readiness | 70–74 | Operational rehearsal, load and access checks, signed release record |
| 7. First launch and recovery | 80–85 | Source posting boundary, approved opening balances or history, verified integrations and backup |
| 8. Retirement | 90–92 | Acceptance record, tested first PocketBase restore and upgrade, PHP-free install and runtime |

### Phase 0 — Capture the baseline

**00. Freeze scope.** Create `migration/parity-manifest.yaml`. Seed it from the inventory and runtime route list. Assign each active first-party route, API operation, MCP capability, feature, job and export a stable key, target handler/page, test fixture and status. Assign automatic redirects to equivalent UI paths and retire package routes with their replacement listed. Preserve GET/HEAD semantics, write methods, auth audiences, and public integration paths. Keep Laravel OpenAPI as the v1 reference and record intentional changes only for UI, account enrollment, and approved authentication changes. Add a CI check that rejects unassigned entries and requires tests for all release-blocking rows. [Inventory](laravel-php-functionality-inventory.md), [Web routes](../old/routes/web.php), [API routes](../old/routes/api.php), [MCP routes](../old/routes/ai.php)

**01. Generate oracles.** Run the Laravel baseline on the **actual supported MySQL configuration** and run the existing SQLite CI suite for comparison. Export normalized JSON/CSV snapshots of report cells, journal lines, cash-basis results, tax boxes, AR/AP applications, balances, stock movements, payroll and filing artifacts. Create production-shaped US synthetic fixtures, including mixed-currency books, generic payroll, sales tax and 1099. Add restricted-fund and cross-company report fixtures, one large QuickBooks import, and users with every role and portal audience. Measure elapsed time, peak RSS, DB/file sizes and row counts on representative synthetic data and on the secured QuickBooks rehearsal in item 66. Fixtures committed to git must use synthetic identity, financial and payroll data.

**02. Prove the riskiest primitives first.** In a Go test app use the pinned module to prove password+OTP, portal OTP, native verification/reset, token-key rotation, rule enforcement on list/view/expand/protected files, an interrupted posting transaction, and a representative ledger scan and write contention workload. Prove mutual exclusion of writers, tenant filtering through relation rules, and that a rolled-back command leaves neither a journal nor an outbox event. Record the validated field and query limits. Validate that built-in auth kit matches the mandated flow before building the rest of the UI. [PocketBase authentication](https://pocketbase.io/docs/authentication/), [Go database transactions](https://pocketbase.io/docs/go-database/)

**03. Define release thresholds and security change.** Default to zero unexplained ledger or reconciliation differences, zero tenant access failures, RPO at most one hour, RTO at most four hours, and at most two hours between final QuickBooks export and opening LineLedger for normal posting. Run restores and load rehearsals with those targets. The new sign-in factors are password and mailbox access. The new self-service recovery also uses email. Record product and security approval of the chosen factors before launch, including operator controls for PocketBase superusers. [Current Fortify configuration](../old/config/fortify.php), [PocketBase MFA](https://pocketbase.io/docs/authentication/#multi-factor-authentication-mfa)

### Phase 1 — Build the platform and identity

**10. Establish the project layout.** Add root `go.mod` with module `github.com/compdani/lineledger`, `cmd/lineledger`, `internal/{access,auth,ledger,store,web,integrations,jobs,qbimport}`, `migrations/`, `web/`, and `migration/`. Keep the Laravel source available to generate disposable parity fixtures through release acceptance. Build PocketBase with explicit Go migrations, automigrate generation off in production, and a production build embedding `web/dist`. Put business endpoints under `/api/lineledger` and reserve `/api/collections`, `/api/files`, `/api/health`, and `/_/` for PocketBase. Exclude all API and static asset paths from the SPA fallback. Keep current public, portal, print, download, and company-entry URLs. Use existing first-party screen URLs for equivalent Vue screens. When the redesigned UI combines screens, use an explicit GET/HEAD redirect to the equivalent Vue route and preserve any supported tenant/record parameters. Publish distinct liveness and readiness checks; readiness checks schema and data version and reports whether the install can serve traffic. [Go overview](https://pocketbase.io/docs/go-overview/), [Go routing](https://pocketbase.io/docs/go-routing/), [Go migrations](https://pocketbase.io/docs/go-migrations/)

**11. Create the account and policy collections.**

- Use `users` for staff with verified unique email, active flag and display name. Keep `site_admin`, policy state, token keys, every role, and all portal eligibility server-controlled. Use a separate `user_preferences` collection for personal editable settings. Native self-service user record update and manage rules stay locked. Use native request/confirm email change instead of a general record patch.
- Use `companies` and `company_members` for tenant root, active membership, role and section-qualified permissions. Index unique `(company, user)`. Define roles from the existing enum and policy, including custom section sets. Establish tenant eligibility on every request from live membership, not from claims carried in the JWT. A role change or tenant removal affects the next authorization check.
- Use `customer_portal_accounts` and `employee_portal_accounts` as separate OTP-only collections with server-controlled create/update. For each audience, use one PocketBase identity per normalized email and an internal active link to each eligible tenant/contact. Enforce unique tenant + account per audience; put ambiguous same-tenant emails into reconciliation for explicit resolution before granting portal access. Mailbox verification never grants access to contacts without links. Provision links through explicit staff enrollment for eligible contacts, including those created by the QuickBooks import. Importing a contact never sends an invite or grants portal access. Revoke the prior link immediately on any address or eligibility change, and rotate its token key if the identity has no remaining valid links. Resolve every requested tenant slug and contact on the server.
- Use separate internal records for invitations, legal acceptances, security events and audit rows. Redeem an invitation once in a transaction, using constant-time comparison of a hashed token and the verified receiving email. Provision initial site admin via an operator-only command after SMTP is configured. Disable public registration by default using the site flag; enable it after setup when the operator explicitly opens registration. [Company roles](../old/app/Enums/CompanyRole.php), [Company permissions](../old/app/Support/CompanyPermissions.php), [Fortify registration](../old/app/Actions/Fortify/CreateNewUser.php), [PocketBase auth collection configuration](https://pocketbase.io/docs/api-collections/)

**12. Implement native staff and portal sign-in.**

1. Enable password and OTP for staff with unconditional MFA, five-minute OTP/MFA windows, and verified/active eligibility. Disable other staff methods. Start with `authWithPassword(email, password)`, retain the MFA challenge in page memory, then call native `requestOTP` and `authWithOTP(otpId, code, {mfaId})`. Treat missing or expired challenges as a restart. Bind the native OTP verification request hook. After PocketBase validates the OTP and before native token issuance, recheck eligibility and require a live password-first MFA challenge bound to the same staff record and collection. Reserve the OTP ID and, for staff, the MFA challenge ID atomically in a locked app collection with unique keys on each identifier, then allow PocketBase to finish native verification and issue the token. Reject already reserved identifiers and require a fresh challenge if native completion fails after reservation. Apply the OTP-only reservation to both portal collections as well. Expire reservations only after the underlying native challenges have expired. Release tests must prove that simultaneous completions can issue at most one token for a given OTP or staff challenge. The pinned PocketBase proof observed more than one successful completion of the same staff challenge without this guard. Native verification must happen before password sign-in. Preserve safe resend and error responses; bind server-side signup validation and Turnstile when configured to the native create request hook. [Native auth proof](../internal/pbproof/README.md)
2. Use native `requestVerification` and `confirmVerification`, `requestPasswordReset` and `confirmPasswordReset`, and `requestEmailChange` and `confirmEmailChange`. Set email templates to the canonical HTTPS origin and Vue continuation pages. Use request hooks to apply registration and eligibility policy and retain account security events. Ensure all paths are usable with JavaScript keyboard navigation, including screen-reader announcements and one-time-code autofill.
3. For portals call the same native OTP request/verify endpoints on the correct collection with no staff challenge. Return the same response for unknown/ineligible emails and never auto-create identities on sign-in. Display the active tenant/portal context and require explicit switching. Store staff and each portal audience in distinct SDK auth stores, with a custom `BaseAuthStore` backed by `sessionStorage` and no session tokens in URLs. Read verification, reset and email-change tokens from URL fragments, then strip the fragments from the address bar and keep them out of telemetry and referrers. Reload with a server-validated `/me` call. Disable app-user `authRefresh` at its request hook so a token's age is bounded. Staff tokens last eight hours; portal tokens one hour. Clear state on logout or an authentication failure. Provide staff logout-all and administrative revocation using PocketBase token-key rotation. Membership revocation and deactivation must also block existing tokens at access time.
4. For key issuance/revocation, company purge, admin privilege changes, encrypted payroll exports and OAuth consent, require a normal verified staff token minted in the last ten minutes. Use PocketBase-verified tokens only. In the pinned version derive the issue time from the signed expiry minus the fixed token lifetime; the native token does not include `iat`. Disallow refreshed and impersonation/static tokens in this path, and rotate collections' auth secrets when changing their lifetimes. Re-enter native password+OTP when the token is too old. Exercise password reset, account suspension, login alerts, retry/rate limits and concurrent MFA completion in the test suite. [Native auth and MFA](https://pocketbase.io/docs/authentication/), [Records API](https://pocketbase.io/docs/api-records/), [Event hooks](https://pocketbase.io/docs/go-event-hooks/), [Pinned PocketBase token implementation](https://pkg.go.dev/ganigeorgiev.com/pocketbase/pocketbase@v0.42.3/core#Record.NewAuthToken)

**13. Establish access policy before exposing data.** Start every new collection with all rules locked. Permit native list/view for low-risk scoped lookups based on an explicit collection access manifest. Start with own preferences, company navigation summaries, and eligible payment terms/methods, item categories, classes, and locations. Use restricted projections for reference rows with private fields. Gate native rules on active, verified staff and active allowed membership, and mirror applicable setup, legal and feature gates. Keep full base collections locked when those predicates cannot be expressed on a native projection. Permit native writes for self-owned preferences with an allowlist on body fields, ownership checks on create/update/delete, and server-managed user/tenant keys. Finance, sensitive fields, membership, cross-company reports, API keys, OAuth, jobs and audit collections remain locked. Keep authenticated file access subject to the file row's View rule or the custom download route. Create a Go `Principal` for staff, customer, employee, key, integration, or worker with explicit actor and company. Every custom route calls the access service before record lookup and reloads authorization in mutating transactions. Verify constituent companies and requested sections before combined-report aggregation. Deny cross-tenant and unauthorized IDs without leaking existence. Test direct PB API, `expand`, search, filter, files, token collection confusion, writes, and endpoints in the role/section matrix. Disable native batch for this release. Leave application subscriptions disabled for sensitive records. [Tenant policies](../old/app/Policies), [Section mapping](../old/app/Enums/Section.php), [PocketBase filtering semantics](https://pocketbase.io/docs/api-rules-and-filters/)

**14. Build the app shell and onboarding.** Implement auth and recovery, company picker/setup, legal acceptance, dashboard shell, org switching, profile/security, navigation and grid preferences, and a route-to-feature guard. Preserve state or region, fiscal year, currencies, optional sibling deployment links, and legal acceptance versions. Seed US and organization-type defaults atomically through a company creation command. A restored company bypasses fresh-company seeding. A QuickBooks onboarding company seeds US defaults and opens the selected import wizard. Update portal entry links to the corresponding OTP sign-in. Preserve application site-admin screens separately from the PocketBase Dashboard. [Company creation](../old/app/Actions/Companies/CreateCompany.php), [App configuration](../old/config/app.php), [Settings routes](../old/routes/settings.php)

**15. Configure built-in files, mail, and operations.** Set PocketBase SMTP, metadata URL/from address, request logs, and rate limits in a repeatable operator bootstrap using secrets from the deployment environment. Set `--encryptionEnv` for PocketBase settings and use a separate managed key for field-level application encryption. Enable superuser MFA and keep superusers out of app roles. Use PocketBase’s optional native IP allowlist for deployments that restrict superuser access by source IP. Use the socket peer address by default. If a deployment needs to hide the Dashboard path or apply other edge policies, configure an optional proxy to keep the backend private, redact credential logs, and replace the forwarded client address. Keep CORS same-origin and apply CSP to the SPA. Store logos and low-risk files in native file fields. Use protected fields with short-lived file tokens only where the complete view policy is expressible; sensitive transaction attachments, payroll and backup downloads use Go checks and stream through the built-in filesystem, reauthorizing each request. [Production setup](https://pocketbase.io/docs/going-to-production/), [Protected files](https://pocketbase.io/docs/files-handling/), [Mail client](https://pocketbase.io/docs/go-sending-emails/)

**16. Gate platform readiness.** From a clean VM, install, configure SMTP and restore a backup in a separate instance. Sign in as each audience, test invited/unverified, disabled/revoked, deleted tenant, portal contact collisions, direct-record access, credential reset, and admin reauthentication. Verify clean shutdown with PocketBase’s built-in scheduler running to close the upstream race noted in item 02. Fail the gate if a native endpoint admits a flow that bypasses the intended UX, if a tenant can enter another tenant's protected assets, or if mail cannot support recovery.

### Phase 2 — Build the data model and posting kernel

**20. Generate the schema contract.** Derive target collections from business workflows, source migrations, model casts, relationships, and file formats. Record each source model’s target or retirement in `migration/schema-map.yaml` as a design checklist. Use one base collection per persistent business entity by default. Omit Laravel framework storage and derive tenant relations from the owning parent on creation. Use typed relations, join collections with role/amount/state, stable enum values, natural unique keys and an `ll_` prefix for operational collections where needed. Specify nullable-versus-empty, size, timezone and precision. Test that target migrations create expected indexes, relation targets and locked rules. For circular relations, create collections first and their relationship fields in a second ordered migration. [Current schema](../old/database/migrations), [Collection operations](https://pocketbase.io/docs/go-collections/)

**21. Define canonical types and keys.**

- PocketBase record ID is an opaque string used for relations and the new UI. Assign independently indexed, immutable public numeric IDs from global per-resource transactional sequences initialized on first install. Keep QuickBooks source references in run provenance and dedupe keys. Use the numeric IDs for v1 and document URLs. Resolve these IDs under the authorized company. Reuse the contact ID across customer/vendor/employee resource views. Keep document numbering separate from record IDs and preserve repeated cheque numbers where supported.
- Persist cents as PocketBase Number fields with `OnlyInt` and bounds of ±9,007,199,254,740,991 where signed values are legal. PocketBase's NumberField uses float64 at its record boundary. Decode writes with typed integers or `json.Number`, validate before converting, and do math with checked Go integers and exact decimal arithmetic using math/big for intermediate multiply/divide and explicit rounding helpers. Render cents in TypeScript as integers and never perform accounting calculations in the browser. Choose currency-specific rounding, document-level rounding, FX plugs, and pass-through arithmetic from current behavior. Guard aggregates and conversion overflow. Use exact decimal text for rates and quantities at the source field scale, date-only validated ISO text for fiscal/transaction dates, and UTC timestamps for instants. Keep explicit presence fields for nullable scalar values whose absence has meaning. Preserve null separately from zero.
- Use single relations for ordinary foreign keys and a closed resource-kind enum plus mapped target ID for polymorphic references. Validate target collection, tenant and lifecycle in Go. Keep deletion policies explicit and test parent/child cleanup; use native cascades only for disposable child fields whose deletion semantics match. Retain posted records and references needed to reconstruct audit and regulatory outputs. [Pinned NumberField API](https://pkg.go.dev/ganigeorgiev.com/pocketbase/pocketbase@v0.42.3/core#NumberField), [PocketBase relations](https://pocketbase.io/docs/working-with-relations/)

**22. Implement the command contract.** Use `/api/lineledger/companies/{slug}/{resource}` for authorized UI lists and record projections and `/{resource}/{id}/actions/{action}` for lifecycle actions. Share Go command handlers with v1, jobs and MCP. Accept an explicit record revision or edit-lease token for edits. Recheck membership, record ownership, revision, feature flag, and domain guards in the write transaction. Use `Idempotency-Key` for browser commands and event/source identifiers for jobs. For v1, preserve behavior for older clients without an idempotency header; when the header is supplied, bind it to actor, company, operation, and canonical request hash. Replay the stored result, reject reuse with a different payload, and keep current lifecycle conflict status codes. Store side effects as outbox intents in the same transaction. Perform network calls, file rendering, and SMTP after commit.

**23. Port posting as one transaction.** Begin with manual draft journal, post, authorized update, reversal and void. Use `app.RunInTransaction` and only its `txApp` for writes and dependent reads. First resolve company, account IDs and required state. Recheck period/filing/reconciliation locks, compare revisions, allocate sequence, save header/lines and source links, update stock or applications as required, refresh affected caches, append the audit row, and persist the outbox intent before returning. Add unique constraints for one active posting per source where the source owns a single entry; void and reverse through linked entries. For controlled reposts use the same journal identity and reverse/reapply dependent effects according to the Laravel action. Keep existing period warning overrides interactive and auditable. Tests must prove rollback after a failure at each write boundary and concurrent post, refund and settlement attempts. [Journal poster](../old/app/Services/Posting/JournalPoster.php), [Posting services](../old/app/Services/Posting), [PocketBase transaction behavior](https://pocketbase.io/docs/go-database/#transaction)

**24. Build immutable history and integrity.** Start a new auditable chain for each PocketBase company. Record QuickBooks import and finalization events with the importing actor, run ID, source fingerprints and date boundaries. Version new audit payloads, preserve the exact bytes used for hashing, and verify chain order and integrity. Add SQLite protections for append-only audit history and ordered per-company sequences. Permit audited tenant purge through a dedicated tested path that handles retention and attached files. Check imbalance, audit gaps, invalid references, AR/AP applications and caches, reconciled states, inventory caches, currency memo reversals and scheduled job discrepancies. Repairs run only on explicit command with a recorded diff. [Audit recorder](../old/app/Services/Audit/AccountingAuditRecorder.php), [Current integrity command](../old/app/Console/Commands/CheckLedgerIntegrity.php)

**25. Port reference data and policy-sensitive writes.** Implement accounts/tree/system protections, tax agencies and codes, terms, methods, classes, locations, funds, item categories, assets categories, contacts and roles, operation-safe merges, linked documents, and retirement/activation. Use PB validators and indexes; keep shared mutation commands where related references change. Reconcile the source reference registries for merges and account deletion. Implement edit-lease acquire/heartbeat/release/takeover, enforce membership/ownership at each step, and preserve 423 and Retry-After on v1 lockable resources.

**26. Build query and export primitives.** Use PocketBase native filters for simple projections and parameter-bound SQL through its Go DB interface for ledger joins and aggregations. Require company or authorized company set at the query boundary. Pin fiscal/timezone rules, stable output ordering, deterministic pagination and comparison periods. Build a Go report DTO with exact amounts and separate presentation settings. Render CSV via `encoding/csv`, XLSX with Excelize streaming, application PDFs from Go HTML templates with pinned headless Chromium, payroll official form overlays via pdfcpu on verified compatible templates, and DOCX via checked-in OOXML templates populated with Go XML/ZIP code. Port official PDF coordinate maps, preserve font/locale, and compare semantic output plus visual page tolerances. Reject missing official templates explicitly according to the source workflow; do not synthesize a lookalike filing. [Statutory reports](../old/app/Services/Reporting), [Payroll slip rendering](../old/app/Services/Pdf/Slips), [pdfcpu stamping](https://pdfcpu.io/core/stamp/), [Excelize streaming](https://xuri.me/excelize/en/stream.html)

**27. Gate the kernel.** Apply all Go migrations to empty and restored instances. Re-run the migrator on each and confirm it applies no duplicate work and leaves the same schema. Create the fixture's manual journals through the Go commands, reconcile all debits and credits in home cents, and run balances/audit/transaction failure and retry tests. Run race and duplicate command tests before any posting UI consumes the kernel.

### Phase 3 — Port workflows in dependency order

For each work item implement command and query services first, build the corresponding Vue screens second, then update parity manifest entries and exercise both start-fresh and QuickBooks-imported companies. The staff UI uses existing business labels and actionable validation messages. Enable one workflow in the staging build only after its API and concurrency tests pass.

| Work item | Implementation steps in order | Acceptance evidence |
|---|---|---|
| **30. Contacts and master data** | Ship company settings, users/invitations/sections, legal, reference lists, contact role changes, safe account/contact merges, file and preferences UI. Finish dashboard and section-aware global search. Add site-admin tenant lifecycle, restrictions, mail and support interfaces. | Regional seeding, contact merge references, membership revocation, permissions and site-admin workflows. |
| **31. Accounts and opening balances** | Ship chart hierarchy, manual journals, account history, journal templates, recurring journal drafts, opening-balance targets and AR/AP documents, outstanding cheques and deposits. Add signed print/download links where applicable. | Target trial balance reproduced exactly, edit/repost keeps journal identity, opening documents retain dates, balances and source links. |
| **32. Inventory foundations** | Ship item types, packages/components, product account defaults, FIFO and weighted average, stock layers/movements, adjustment posting/void, and the valuation/history queries later used by sales and purchases. | Multi-layer consumption/reversal, shortages, same-day ordering, stock-to-ledger reconciliation and remaining layer valuation. |
| **33. Sales and AR** | Ship estimates, conversion, sales orders, fulfillment/cancel, invoices/templates, sales receipts, credit memos, customer receipts and application, refunds, recurring invoices, statements, reminders, invoice layout and share/print/email. Reuse inventory and tax primitives. Implement card refunds as existing accounting events and preserve cheque refund handling. | Source and target post/repost/void output together, duplicate and concurrent refunds, partial/overpayment, credit reallocation, stale locks, multi-currency rounding and delivery history. |
| **34. Purchasing and AP** | Ship purchase orders and receipt/bill conversion, bills, vendor credits, bill payments, expenses, reimbursements, recurring bills, vendor activity and payment/cheque output. Preserve receipt costing, partial applications, paid and voided state. | Ledger and stock traces by document, line tax/recoverability, signed application amounts, no orphaned invoice/bill payment links. |
| **35. Banking and currency** | Ship account register, transfers, deposits, cheques, import profiles/rules, CSV/XLSX/OFX/QFX/QBO/PDF statements and For Review flow, split/match/categorize/add/undo, reconciliation worksheets and completed-period locks. Keep poppler tooling for PDF ingestion. Build per-currency controls, realized/unrealized FX, revaluation, and rate health. | Statement fixtures and duplicate import checks, signed deposits, repeated cheque numbers, cheque stock calibration, original statement and bank balances, reconciliation adjustment edits/reversals, and FX memo parity. |
| **36. Assets, budgets and nonprofit** | Ship asset categories/records, book depreciation and disposal, budgeting/actuals, fund and restricted accounting, grants and recognition, donations, dues billing and membership reports. | Asset-month idempotency, budget golden outputs, fund balances and membership invoice trace. |
| **37. Payroll and employee portal** | Ship schedules, profiles and recurring items, time off and accruals, pay runs/post/void, payroll checks and pay stubs. Port the employee portal record permission matrix and self-service actions. Keep employee tax IDs encrypted and out of logs. | Verify earnings, explicit deductions, YTD, accrual and liability postings and portal isolation. US withholding, FICA and W-2 follow parity. |
| **38. Tax and statutory** | Ship sales tax agency settings, prepared and filed returns, exclusions, adjustments, payments, refunds, overlap checks, posting locks and reversal. Port US 1099. | Verify agency and secondary tax buckets, locked-period edit failures and 1099 thresholds. |
| **39. Reports and documents** | Ship report catalog, sales/purchases/GL/aging/cash-flow/budget/inventory/payroll/statutory reports, comparisons/filters/cash and accrual modes, memorized/favorites/group and management packages, consolidated groups, scheduled reports, CSV/XLSX/PDF and drill-through. Ship folders/attachments, inbox OCR/review/promotion and proof downloads; keep manifest views from triggering proof jobs. | Report cell and drill-through parity, file/section access, calendar boundaries, layouts and hyperlinks, exports that match their filtered source, multi-company access revoked after creation. |
| **40. Public pages and completion** | Ship customer portal invoices/statements/payments, employee pay history, onboarding/help/manuals, English notification copy, support tickets and settings. Wire company setup into the QuickBooks wizard from Phase 5. Keep the manual opening-balance workspace for fresh companies and document the redesigned flows. | Every first-party route has a replacement, a supported redirect, or an approved account/package retirement. Verify email links, portal payment flow, disabled features, and every QuickBooks parity row in Phase 5. |

Use the grouped [feature tests](../old/tests/Feature), [support code](../old/app/Support), [report catalog](../old/app/Support/Reporting/ReportCatalog.php), [posting services](../old/app/Services/Posting), [data import services](../old/app/Services/Migration), [API guide](api-v1.md), and [manuals](../old/docs/manuals/README.md) to derive the acceptance cases. Generate fresh proof ZIPs with the new Go CLI.

### Phase 4 — Port integrations and asynchronous work

**50. Implement the v1 adapter.** Translate numeric IDs and relation inputs through the per-resource map under the key's tenant. Read incoming numeric amounts as integers without a float intermediary. Preserve 25 resources, 18 lifecycle actions and the public OpenAPI document. Match query/body/field defaults, list sorting/pagination, 201/204/401/404/409/422/423/429, Retry-After, and safe error JSON; match release-specific details such as invoice `customer_po`. Issue new `ll_live` keys through the app, persist their hashes and policy metadata, and preserve expiry, ability implications, revocation and throttles. Keep key records locked and exclude live key hashes from tenant ZIPs. [API routes](../old/routes/api.php), [API key model](../old/app/Models/CompanyApiKey.php), [OpenAPI contract](../api/openapi.yaml)

**51. Implement both MCP transports and authorization.** Port the Q&A tools/resources/prompts and write propose/confirm service using the same Go read and command contracts. Retain all four paths, discovery metadata, and API-key authorization. Keep writes disabled unless both operator and company enable them. Proposals carry tenant, actor, canonical payload, expiry and stable result; only a valid confirm transaction can create records. Use Go Fosite for MCP OAuth authorization code, S256 PKCE, short-lived opaque access tokens, rotating refresh and revocation persisted in locked collections. Add the compatible client registration endpoint with validated redirect metadata and rate limits. Staff consent starts with PocketBase sign-in and requires live tenant membership; the connector receives a scoped OAuth credential, never a PocketBase user token. Verify the token audience/resource matches the requested tenant path on every call. Document setup for Claude and other supported clients. Retire unused Passport device-flow routes and sessions with the route disposition in item 00. Verify actual discovery and registration for each supported client in staging. [Existing MCP servers](../old/app/Mcp/Servers), [PocketBase auth API](https://pocketbase.io/docs/authentication/), [Fosite authorization interfaces](https://github.com/ory/fosite/blob/master/oauth2.go), [Go connector setup](pocketbase-mcp.md)

**52. Build durable jobs and outbox.** Add locked `ll_jobs`, `ll_job_runs`, `ll_outbox`, and `ll_ingress_events` collections. Use unique per-operation dedupe keys, availability time, attempt limit, lease deadline, state and last sanitized error. Register schedules in `app.Cron()` with the baseline UTC cadence. On boot recheck missed windows using stored last-success markers and each job’s existing catch-up rules. Use a supervised internal worker loop with bounded concurrency and transactional claims, lease recovery and explicit replay. Each lease has an ownership token. Completion checks that token, so a timed-out worker cannot mark a replacement’s work complete. Renew long active leases and treat provider-side success as a separate receipt. Business mutations, idempotency records and outbox rows commit together. Send mail/render/call providers outside that transaction; use provider idempotency where available. For SMTP, record send attempts and surface ambiguous sends for manual resolution instead of silently assuming exactly-once delivery. Operators can see failed/stuck jobs and retry only after the domain-specific safety check. [Laravel schedule](../old/routes/console.php), [Laravel jobs](../old/app/Jobs), [PocketBase Go cron](https://pocketbase.io/docs/go-jobs-scheduling/)

| Baseline schedule (UTC) | Required PocketBase execution behavior |
|---|---|
| 00:00 tenant backups and edit-lock pruning | Enforce expiration and cleanup rules in dedicated jobs. PocketBase's site backup cron is separate. |
| 01:00 time-off accrual | Enqueue per-company accrual by policy and local cycle key; retry without duplicating grants. |
| 02:00 recurring documents | Enqueue each eligible schedule; enforce original occurrence uniqueness and posting-mode rules. |
| 02:30 depreciation drafts | Draft one missing asset-month according to existing limits and lock rules. |
| 04:00 integrity | Execute reconciliations read-only and raise an alert for any unexplained failure. |
| 05:00 insights | Compute at most once per company-day; preserve deterministic fallback when AI is off or fails. |
| 06:00 rate fetch and 08:30 health | Store unique date/pair rates and preserve staleness detection, provider fallback and health signal. |
| 07:00 scheduled reports and 07:30 payment reminders | Recheck authorization and eligibility at send time, retain send history, preserve schedule dedupe/anchor behavior. |
| Hourly security and failed jobs | Alert by stable time window and event/job identifiers with sanitized context. |

**53. Port Stripe and inbound mail.** Keep webhook URLs, bounded request limits, provider signature verification on the original body, timestamp rules and canonical connection lookup. Store verified event receipts durably before acknowledgment; then record effects via idempotent jobs. For Stripe implement Connect onboarding, OAuth state validation, eligibility, PaymentIntent/charge IDs, fees, receipts and invoice applications. Derive amounts and destination account server-side. Compare sandbox intent/receipt linkage against the provider in rehearsal. Inbound email checks organization token and active sender allowlist and promotes validated attachments through the inbox. Issue a new token for each configured company ingress alias. Never use a public webhook to write directly to a general PocketBase collection. [Stripe controllers](../old/app/Http/Controllers/Stripe), [Inbound email controller](../old/app/Http/Controllers/Inbound/InboundEmailController.php)

**54. Port remaining providers and mail.** Use PocketBase MailClient for product and operator notifications and auth email; preserve subjects, locale, canonical links, attachments and relevant dedupe. SMTP replaces any direct Resend API transport, using Resend's SMTP endpoint where already configured for that service. Port rate fetch, Turnstile, and separately opted-in OCR, bank classification and insight generation. Timeout and bound provider calls, and use the existing offline fallbacks. Implement report email permission rechecks, reminder suppression, and broken Stripe connection notices. Run provider sandbox fixtures and a deliberate mail failure drill. [Existing notifications](../old/app/Notifications), [Integration configuration](../old/config/services.php), [PocketBase mail](https://pocketbase.io/docs/go-sending-emails/)

**55. Port operational command coverage.** Keep an operator CLI on the same binary for tenant export/import, integrity, audit verification, controlled repairs, proof generation, payroll constants/calculations/slip verification, rate/health work, and manual job replay. Use PocketBase migrations for deploy-time schema updates and separate the QuickBooks importer and tenant restore commands. Map all 28 Artisan command classes to a Go command, a scheduler action, or a documented retirement in the scope manifest. Cover storage health and restore cleanup. Preserve evidence and incident alerts in the app admin UI. [Artisan inventory](laravel-php-functionality-inventory.md#8-commands-schedules-jobs-events-and-listeners), [PocketBase Go console commands](https://pocketbase.io/docs/go-console-commands/)

**56. Gate contracts and retries.** Require the v1 operation matrix, black-box response comparison, MCP client discovery, consent and token renewal, provider sandbox tests, duplicate deliveries, out-of-order event account checks, deliberate worker termination before and after claim/commit, and SMTP ambiguity drills. Every event must end in processed, intentionally ignored with reason, or visible failed status.

### Phase 5 — Import and reconcile QuickBooks

**60. Freeze the existing QuickBooks import contract.** Both `opening_balance` and `full_history` are mandatory for the first PocketBase release. Opening balances remains the wizard’s initial selection. Full transaction history is selectable in onboarding and via the existing standalone mode selection. Port every accepted input and behavior in the current code and tests. Create `migration/quickbooks-parity.yaml` with one row per step, input variant, wizard option, accounting effect, and error or recovery case below. Record current fixtures, expected output and the corresponding Go and browser tests. Execute the current Laravel importers on a synthetic company to capture fixtures that include source bytes and expected normalized records, journals, audit-relevant provenance, diagnostics, and reconciled reports. For the first company also record the QuickBooks edition, country/locale, home currency, fiscal year, source dates and available exports. Existing file-based support defines the release contract. Route QuickBooks Online exports through an existing accepted layout when they match it or through the existing CSV templates when they require conversion. Bank-feed QBO files continue through the bank-statement importer. [QuickBooks import guide](../old/resources/views/pages/docs/⚡migration.blade.php), [Wizard implementation](../old/resources/views/pages/migration/⚡import.blade.php), [Exact mode step sequences](../old/app/Enums/DataMigrationMode.php)

**61. Port the resumable wizard and template contract.**

1. Offer Start fresh or Import from QuickBooks at company creation and let the user select either mode. Keep the company-scoped `/import-from-quickbooks` entry (including the existing `mode` query selector), the dashboard resume banner and in-progress Settings link. Preserve Finish later, navigation to earlier steps, optional skips, progress and revisit after reload. Persist results by step key. Allow mode changes only before a step beyond Setup is committed or skipped. Keep native PocketBase auth and verify company membership and applicable app gates in every custom request, including template download and worker status.
2. Port `/import-from-quickbooks/templates/{step}` for all ten upload steps across both modes. Preserve existing step keys, CSV headers and order, example rows and `qb-import-{step}-template.csv` filenames. Leave the manual opening-balance workspace available separately.
3. Use locked PocketBase records and protected file storage for runs, step state, uploads and validation results. Preview can stage inputs but leaves business records and ledger unchanged. Show up to 200 sample rows and 100 issues plus counts and totals for the previewed file. For a multi-file journal upload, preview the first file as Laravel does and label that scope before committing the full set. Bind the commit to company, run, step revision, file SHA-256 and parsing settings. Preserve partial success for chart, customers, vendors, items, open invoices and open bills when row errors can be skipped. Keep failed steps open so corrected rejected rows can be submitted. Preserve step-level rollback for fatal errors, including duplicate invoice/bill numbers, and all-or-nothing behavior for inventory on hand, fixed assets and trial balance. Show actual committed, skipped, rejected and rolled-back counts. Replaying the same committed request returns its stored outcome.
4. Preserve abandonment by mode. Opening balances keeps committed steps and ends the run. Full history, while the company is unlocked, removes replayed journals, reconstructed documents and their applications and refreshes affected account balances. Scope every deletion to records created by the run and preserve unrelated journals and separately imported lists and open documents. Fence the worker before cleanup, record an audit event and verify rerunning cleanup is safe. A user can resume after Finish later or start again through the standalone path where the current wizard permits it.
5. Preserve normal wizard behavior for general use. For the first production company, hold external integrations and ordinary production posting through the launch controls in Phase 7. Keep source bytes and diagnostics private, exclude raw personal data from logs, and clean up temporary uploads after processing under the deployment retention policy. [Wizard implementation](../old/resources/views/pages/migration/⚡import.blade.php), [Template controller](../old/app/Http/Controllers/Migration/MigrationTemplateController.php), [Run service and rollback](../old/app/Services/Migration/QuickBooksMigrationService.php), [Wizard tests](../old/tests/Feature/Migration)

**62. Port Opening balances with its existing 12 steps.** Implement the sequence as specified below. Use the shared Go posting and inventory services.

| Step | Required compatibility |
|---|---|
| 1. Setup | Default to the most recent fiscal year-end. Allow changing the conversion date and independently preserving invoice and bill original dates or using the conversion date. |
| 2. Chart of accounts | Accept the LineLedger template and native QuickBooks Account Listing CSV. Handle report preambles, padding, BOM and Windows-1252 according to the source reader; handle numbered and numberless accounts, `NUMBER · NAME` labels, hierarchy by full path and duplicate names under different parents. Preserve existing account type/subtype mapping, generated codes, duplicate skips and parent validation. Extend the seeded chart. |
| 3. Confirm control accounts | Keep seeded choices or remap AR, AP, Undeposited Funds, Sales Tax Payable, Employee Reimbursements Payable, Inventory Asset, Cost of Goods Sold, Retained Earnings and Opening Balance Equity. Preserve promotion/retyping, default and tax-agency updates, duplicate-role guards and repeat-safe mapping. |
| 4–5. Customers and vendors | Accept each LineLedger template and native Customer List and Vendor List exports, including native column and address aliases, encoding, preamble and padding handling. Match contact names and merge the role on an existing contact when applicable. |
| 6. Items | Accept the existing items template, including product/service, SKU and inventory/account links; preserve duplicate handling. |
| 7. Open invoices | Accept the existing template and native QuickBooks Open Invoices CSV. For the native report match `Type` and `Open Balance`, create missing customers where currently supported, and net credits against that customer’s invoices oldest first. The template requires the customer to exist. Keep original references and dates according to the chosen strategy. Post only to AR and Opening Balance Equity. |
| 8. Open bills | Accept the existing template; keep vendor, reference, outstanding amount and date behavior. Post only to AP and Opening Balance Equity. |
| 9. Inventory on hand | Accept the existing template, keep quantity/cost validation and stock adjustments with the opening-balance reason. |
| 10. Fixed assets | Accept the existing template, preserve asset register entries and cost/accumulated depreciation against Opening Balance Equity. |
| 11. Trial balance | Accept existing `account_code,debit,credit` inputs. Post one conversion-dated journal for the remaining balances. Skip zero rows, preserve the Opening Balance Equity plug and exclude subsidiary controls and accumulated depreciation handled by dedicated steps. Surface the plug and require a source-based explanation for the first production company. |
| 12. Review & finish | Link the trial balance, AR Aging and AP Aging as of conversion. Preserve Finalize & lock through the conversion date and audit the result. |

For the first production company, also collect bank opening/statement balances and outstanding cheques and deposits through the existing opening-balance workspace where applicable. Reconcile all posted controls and record any continuity work needed for payroll YTD, tax filings and FX. [Importer implementations](../old/app/Services/Migration/Importers), [Importer tests](../old/tests/Feature/Migration/ImportersTest.php), [Native Open Invoices tests](../old/tests/Feature/Migration/OpenInvoicesQuickBooksTest.php), [Control mapping tests](../old/tests/Feature/Migration/SystemAccountMapperTest.php)

**63. Port Full transaction history with its existing nine steps.**

1. **Setup through Vendors (steps 1–5).** Keep optional history start date, Auto-create accounts (off by default), Link contact names (on), Reconstruct documents (off) and an optional book lock at finish (off). Reuse the chart, control and contact steps from item 62. History start date is the date of the optional lock. Warn when reconstruction is selected after skipping the typed chart.
2. **Transaction history (step 6).** Accept multiple Journal CSV or native IIF files per replay, up to 100 MB each at the existing 102,400 KiB validation limit, with an optional CSV Account Listing up to 10,240 KiB for account type hints when auto-create is enabled. Configure the proxy and upload routes accordingly; upload one file per bounded request and submit them together for replay. Preserve Journal CSV header aliases, preambles, encodings, transaction grouping by `Trans #` or Type/Date block starts, debit/credit and supported signed-amount layout. Recognize IIF `TRNS`, `SPL`, `ENDTRNS`, and account type declarations. Return the existing actionable diagnostic for the account-grouped General Ledger report. Preserve split lines, source references, date/memo/name fields, full-path and account-number resolution, and chronological merge with overlap deduplication. Implement the existing deterministic transaction fingerprint from the source group key, type, number, raw date and sorted account/amount signature, scoped to company. Carry original files and normalized row references in staging for reproducible diagnostics.
3. **Replay processing.** Use the Go worker and PocketBase storage with incremental progress, bounded preview, file-wide aggregates and restart-safe checkpoints. Match the current per-transaction outcomes: skip zero-dollar transactions, reject larger imbalances, and post differences up to two cents to Conversion Rounding Variance. Preserve best-effort name linking, unmatched-name diagnostics and the account behavior for all options: reject unknown accounts when auto-create is off, otherwise type from IIF or the attached Account Listing and fall back to Other Asset when the current CSV mode lacks a match. Preserve streamed progress and failure recovery after leaving the page. When replay saves transactions and encounters recoverable row errors, complete the step with warnings. When it saves none and reports errors, leave the step failed. An otherwise clean duplicate-only replay completes without new postings. Reject replay into a locked company.
4. **Optional document reconstruction.** Rebuild invoices, credit memos, customer receipts, bills, bill payments, cheques and deposits from supported journal types and link them to the existing journals without reposting. Preserve matching/creation of customer and vendor contacts where supported, general cheque payees, customer associations on deposit split lines, date/number handling and disambiguation of duplicate document numbers. Preserve plain journal fallback for unsupported types and failed reconstruction. With reconstruction enabled, apply reconstructed customer receipts and bill payments oldest first as the existing heuristic and label those links accordingly. Backfill missing AR/AP control-line contacts from the linked documents while preserving existing assignments. For reconciliation, retain the distinction between reconstructed application and original QuickBooks linkage.
5. **Open invoices and Open bills (steps 7–8).** Keep both steps and their skip option. Preserve the same template/native ingestion and posting behavior as item 62. Keep the existing instruction to exclude the same transactions from journal replay when loading them independently through these steps. Report overlapping documents and control balance differences during the first production reconciliation.
6. **Review & finish (step 9).** Keep report links and the AR/AP comparison panel that displays replay controls alongside open-document totals. Preserve standard finish with books open and the ability to lock through the supplied history start date. For the first production company separately reconcile the closing boundary, opening/period movement and open items before switching normal posting. Compare inventory layers and asset, payroll and filing continuity where applicable using supporting records and the established LineLedger workflows. [Journal CSV/IIF reader](../old/app/Services/Migration/Csv/StreamingGeneralLedgerReader.php), [Replay job](../old/app/Jobs/ReplayGeneralLedgerImport.php), [Replay importer](../old/app/Services/Migration/Importers/GeneralLedgerReplayImporter.php), [Reconstruction](../old/app/Services/Migration/QuickBooksDocumentReconstructor.php), [Full-history flow tests](../old/tests/Feature/Migration/FullHistoryMigrationFlowTest.php)

**64. Produce the first production sign-off report.** Compare each account’s as-of balance, total debits and credits, GL/trial balance, AR/AP controls and aging, bank register and reconciled statement balances, and inventory and asset values where applicable. For history compare period movement and counts by source transaction type, and verify that accepted rounding variance and reconstructed application differences are individually explained. Use the same currency, date and basis on each comparison, with base and foreign amounts checked separately where relevant. Document coverage and separately record source-only detail used for historical reference. Unexplained cent, quantity, aging or reconciliation differences block production activation. This operational sign-off applies in addition to preserving both modes’ existing product controls in items 61–63.

**65. Keep backup and restore PocketBase-native.** Use PocketBase site backups for installation recovery. Keep the company-facing export/restore workflow with one versioned PocketBase-era tenant format for this release. Use the native filesystem with role-checked download links and expiration; exclude credentials and encrypt sensitive stored content. Restore into an isolated company until ownership, user mapping, relationships, attachments and ledger checks pass. Test new-to-new tenant round trips and cleanup after interruption. [Current backup workflows](../old/app/Services/Backup), [PocketBase backups](https://pocketbase.io/docs/api-backups/)

**66. Rehearse the first company import once end to end before launch.** Use a securely stored copy of the actual QuickBooks exports, a clean isolated volume and the exact release image. Disable live integrations, deliveries and invitations. Run Phase 5 including interrupted-job resume, operator sign-off and site backup/restore. Record elapsed time, peak disk, reconciliation, any format transformations and exact commands. Add synthetic fixtures for both modes and failure cases to CI. Repeat the actual-source rehearsal if the edition, format, conversion scope, or importer changes materially before launch.

**67. Gate onboarding.** Require every QuickBooks parity row to have passing coverage before release. Run the Go importers against the same input fixtures used for the Laravel baseline. Compare acceptance, normalized rows, preview and commit counts, control mappings, journal splits and cents, linked documents, FIFO applications, control-line contact backfills, retry outcomes and final lock state. Exercise both wizard modes in the browser, including templates, resume, partial success, full-history abandon, and signed-in access to the wrong company. Run a representative multi-file Journal CSV case and a native IIF case and drill interruption mid-replay. Require a clean rehearsal of the first company’s selected mode, duplicate-safe retries and finance sign-off on balances, continuity work and the posting boundary. [Replay tests](../old/tests/Feature/Migration/GeneralLedgerReplayImporterTest.php), [Reconstruction tests](../old/tests/Feature/Migration/DocumentReconstructionTest.php), [QuickBooks journal proof](../old/tests/Feature/Proof/Test3QuickBooksJournalTest.php)

#### QuickBooks backup recovery in Go

**Goal.** Add **QuickBooks Desktop backup (.qbb)** as a source in the existing
wizard. Read as much relevant company data as the source and verified
decoders allow. Feed verified records from `internal/quickbooks/backup` into
the existing Go import services. Use native QuickBooks reports and list
exports to complete gaps and to reconcile the result. The first-company
cutover in item 66 continues to use the verified export workflow.

**Current implementation.** Setup accepts a `.qbb` and shows restore coverage.
For the observed MAUI format, the Chart of Accounts step loads the complete
staged chart within the job's size limits. Users choose accounts, preview the
creates and skips in their destination company, and explicitly approve
creating the selected accounts as active. The reader preserves native IDs,
numbers, types and parent links. Unverified active status is disclosed, and
nonposting or unsupported account types are excluded. Destination code,
type or hierarchy conflicts must be resolved in the preview. The worker
removes the source backup after processing. The protected report and staged
chart expire 24 hours after upload. Setup also restores supported standard
payment terms and explicitly classified payment methods. Other data classes
still require verified decoders for direct restore.

##### Initial import coverage

| Data to bring forward | Opening balances | Full transaction history |
|---|---|---|
| Company and accounting setup | Source company identity, business details, fiscal year and currency. Confirm the destination company and any changes to its settings. Restore the chart and control accounts, payment terms, payment methods, tax codes and rates, and classes where supported. | Same foundation, including inactive accounts referenced in the selected history. Preserve dates on time-dependent mappings and class links on transaction splits where the source supplies them. |
| Customers, jobs, vendors, payees and items | Source IDs, roles, company and contact details, parent relationships, payment terms and currencies where supported. Preserve other-name payees independently of vendor and customer roles. Include products and services, SKUs, pricing, units and the accounts they use. | Same lists, including historical references. Preserve links between transactions, contacts, payees, jobs and items where the source provides them. |
| Receivables and payables | Open invoices and bills, credits, unapplied receipts and payments, as-of amounts, original references, dates and currencies. Carry application detail when it is available. | Invoices, bills, payments, credit memos, discounts and their actual application links. Carry open items at the start boundary and reconcile open items remaining at cutover. |
| Banking and financials | Bank and card balances, last reconciled statements, outstanding cheques and deposits in transit, and a trial balance at the cutover. | Journal entries and complete splits, including checks, deposits, transfers, adjustments and refunds. Preserve transaction IDs, dates, memos, currencies, exchange rates and reconciliation evidence. |
| Inventory and fixed assets | Item quantities and cost basis or supported layers, fixed asset cost, dates, accumulated depreciation and related control balances. | Inventory movements, cost and value history, asset acquisitions, depreciation and disposals where recoverable. Reconcile the closing stock and asset registers. |
| Open work and continuity | Open estimates, sales orders and purchase orders where used. Carry relevant payroll YTD, outstanding payroll and tax liabilities, filing history, and linked documents through supported workflows or protected reference material. | Same continuity records plus relevant historical documents, source reports, and attachments when they can be matched to their original transactions. |

Open work and reference records have their own purpose and never create an
opening journal by themselves. When the importer already posts a subledger
balance, use the trial balance only for the residual. When full-history replay
already covers a transaction, link any imported document or payment application
to that posting. Reconcile both modes using the same source snapshot, dates,
reporting basis and currencies. [Intuit list exports](https://quickbooks.intuit.com/learn-support/en-us/help-article/import-export-data-files/export-import-edit-iif-files/L56LT9Z0Q_US_en_US) ·
[Intuit reports for Mac](https://quickbooks.intuit.com/learn-support/en-us/help-article/report-management/create-reports-quickbooks-desktop-mac/L1QKJ48yN_US_en_US)

The existing wizard covers the core chart, controls, contacts, opening invoices
and bills, items, inventory, fixed assets, trial balance, and history replay
through its current modes and templates. Its full-history mode has no separate
item, inventory or fixed-asset steps. Track those gaps alongside tax and payroll
continuity, original applications, open work, and document linkage as part of
the migration. Keep a per-run record of what was imported from the backup,
what was completed from exports, what was retained for reference, and which
relevant records still need attention. Count imported and excluded records
and retain source references so changing sources or resuming a run cannot
duplicate the import. [Wizard steps](../internal/ledger/quickbooks_wizard.go) ·
[Opening-balance import services](../internal/ledger/quickbooks_subledgers.go) ·
[Journal replay](../internal/ledger/quickbooks_replay.go)

**Direct backup restore.** Carry the staged `.qbb` source from Setup into
each supported wizard step, from company details and lists through transaction
history and open balances. Show planned changes before each explicit import.
For example, the chart preview should show accounts, hierarchy and planned
creates or skips. Where source active status remains unverified, show that
state and let the user confirm which accounts to create as active. Show
unverified or unsupported data classes in the restore coverage so users can
tell which parts of a backup the wizard can apply. Keep QuickBooks user
accounts, credentials and permissions outside the restore.

##### Research findings

- **The sample is a binary QBB exported by QuickBooks for Mac.** The source
  was **File → Export → To QuickBooks for Windows**. `Sample Service.qbb` is
  22,827,728 bytes and starts with `45 86 00 00 06 00`, which matches PRONOM
  `fmt/1354`. The pinned
  OpenQBW QBB reader looks for an OLE Compound File header, then requires
  `/Compression_Header` with `Deflate_ZLIB` and `/file_COMPANY_FILE`. The
  supplied backup fails that container check. [Intuit's Windows export procedure](https://quickbooks.intuit.com/learn-support/en-us/help-article/data-security/convert-quickbooks-mac-file-quickbooks-windows/L8uZd4Zry_US_en_US) ·
  [PRONOM binary QBB signature](https://pronom.nationalarchives.gov.uk/fmt/1354) ·
  [OpenQBW backup reader at `3648fd8`](https://github.com/Sigilweaver/OpenQBW/blob/3648fd82f48d6e2a0d72742ed39ad837de7a5729/crates/openqbw/src/qbb.rs)
- **The wrapper expands to a legacy QBW candidate.** A read-only local probe
  parsed five leading records as eight-byte headers followed by their declared
  payloads.
  Starting at `0x67`, treating `77 F0` as a literal block and `F0 F0` and
  `FF F0` as zero and `FF` runs, each with a little-endian 16-bit count,
  consumed all 175,668 blocks through exact EOF. It produced a 39,010,304-byte
  candidate with `MAUI` at offset `0x60`. The count at offset `0x34` gives
  exactly that length using the documented 1,024-byte block size. The QuickBooks
  edition, fill byte semantics across fixtures, and agreement with a Desktop
  restore remain unverified. The probe stopped at payload validation.
  [Legacy QBW header reference](https://www.file-recovery.com/qbw-signature-format.htm)
- **The embedded database needs a legacy reader.** The candidate lacks the
  SQL Anywhere magic at `0x14` required by OpenQBW. For modern files that pass
  those checks, OpenQBW and OpenSQLAnywhere provide useful page validation,
  catalog and diagnostic references. OpenQBW's transaction output has open
  questions about table attribution, date conversion and whether a decoded
  value is a posted amount. Its IIF export can insert a balancing line with placeholder
  AR. Keep any port limited to proven routines and carry forward the applicable
  Apache-2.0 license and notices for adapted code or fixtures.
  [OpenQBW file checks](https://github.com/Sigilweaver/OpenQBW/blob/3648fd82f48d6e2a0d72742ed39ad837de7a5729/crates/openqbw/src/open.rs) ·
  [OpenSQLAnywhere](https://github.com/Sigilweaver/OpenSQLAnywhere) ·
  [OpenQBW export behavior](https://github.com/Sigilweaver/OpenQBW/blob/3648fd82f48d6e2a0d72742ed39ad837de7a5729/docs/docs/cli.md) ·
  [OpenQBW notices](https://github.com/Sigilweaver/OpenQBW/blob/3648fd82f48d6e2a0d72742ed39ad837de7a5729/NOTICE)

##### Legacy chart investigation

The recovered sample contains a variable-length record layout on some
1,024-byte blocks. An offline probe tested a candidate layout with an
18-byte block header, a little-endian record count at byte 14, and a
little-endian free-byte count at byte 16. Each candidate record starts with
a length byte (stored length plus one gives the record span) and a tag. On
38,080 of the sample's 38,096 blocks, advancing by those spans consumed
exactly the declared record count and stopped at the start of free space.
In 8,494 blocks the third byte of every record is `0x80`. The remaining
framed blocks need separate interpretation.

Tag `0x01` includes NUL-terminated text, including recognizable names such
as Accounts Receivable and Retained Earnings. It also includes other text
that QuickBooks stores. The same four bytes at offsets 3 through 6 of
selected name records recur in tag `0x0e` records at consistent positions.
Use those links to narrow the search for account records. Their presence
establishes cross-references within this sample. The type, hierarchy,
active status, and completeness of the chart still need independent evidence.

The accompanying Mac export `chat.iif` contains 105 distinct `ACCNT` rows, with
46 subaccount paths, 85 account numbers and two `NONPOSTING` entries. In the
legacy file, 72 of the 105 names match a complete tag `0x01` text entry
exactly after case folding, including 32 full subaccount paths. Another 12
occur as substrings only. In the 72 exact matches the IIF `REFNUM` never
equals the candidate 16-bit key in the legacy text entry. This comparison
identifies overlapping chart names and gives us native types and numbers
for those index entries. A second scan of tag `0x01` records with a third byte
other than `0x80` found no additional exact account-name matches. These
records occur on 29,516 blocks where every record meets that description.
The accompanying `.qb2024`
starts with `QBMac` and lacks the legacy MAUI header. It is a separate
container and cannot serve as a byte-for-byte extraction reference.
[QuickBooks Mac Plus 2024 User Guide](https://http-download.intuit.com/http.intuit/Downloads/2024/Latest/QuickBooksMac2024_UserGuide.pdf#page=271)

The original backup and its continuation with three new accounts isolate a
separate set of account records. They have the `01 80` record header and the
`02 00 00` marker at byte 7. The four bytes at byte 3 give the account ID.
For this profile, XORing each payload byte with its offset from byte 9
recovers tagged fields. Fields `0`, `1`, `7`, and `8` carry the account
number, leaf name, parent ID, and account options. The low five option bits
agree with the IIF account type for all 105 original accounts. The default
value of zero is confirmed by the four bank rows that omit the options field.
Two nameless slots in the original have an exact placeholder payload. Their
IDs are reused by two of the new accounts. The third new account links to one
of those IDs as its parent.

The [read-only Go account reader](../internal/quickbooks/backup/maui_accounts.go)
returned 105 accounts from the original and 108 from the continuation. All
105 original IDs, full paths, numbers and type codes match `chat.iif` in both
backups. The IIF contains no explicit active-status column. The two snapshots
come from the same source company and export path. A separate company fixture
and a controlled inactive-account change would extend automatic chart restore
coverage. The current wizard requires an explicit choice to create the selected
accounts as active.

Use an Account Listing CSV or a Chart of Accounts IIF export from the same
restored snapshot to verify the mapping. Include inactive accounts, account
types, numbers and full subaccount paths. A companion QBW restored from the
same backup can verify extraction. If QuickBooks upgrades the file during
restore, record the original and restore editions separately and use the
native list to validate accounting fields. For a controlled comparison, make
one chart change in a disposable Mac company and export the IIF and Windows
QBB before and after that change. Start with a unique numbered account, then
vary its type, parent and active status independently to isolate each field.
[Intuit backup restoration](https://quickbooks.intuit.com/learn-support/en-us/help-article/back-data/restore-backup-company-file/L2FptZyV1_US_en_US) ·
[Intuit list export](https://quickbooks.intuit.com/learn-support/en-us/help-article/import-export-data-files/export-import-edit-iif-files/L56LT9Z0Q_US_en_US)

##### Discovery beyond the chart

Both supplied backups contain 19 candidate groups with the same `01 80`
record framing and decoded `FF FF` terminator as the chart. Only the chart
group changed in that scan. Group 5 contains seven records with terms such as
Net 30 and Due on Receipt. Group 9 contains eight records with payment-method
labels such as Cash and Check. Other groups have readable name and item-like
fields, and record tag `0x0e` repeatedly references keys from the text index.
These observations identify where to compare native lists and transaction
reports. They give candidate record counts rather than authoritative entity
counts because records can span frames and several groups serve as indexes.

Setup previews all seven standard payment terms and seven named payment
methods found in each supplied backup. The terms preview reads days until due
and the observed whole-percent early-payment discount and deadline. The
payment-method preview shows names. It omits one candidate without a name.
Setup can restore four standard terms from either supplied backup, and named
payment methods after the user selects their destination classification.
The other three terms carry early-payment discounts and remain visible for
review. Carrying those discounts requires a model and workflow that can
preserve their behavior. Source hashes and IDs identify already linked
settings when the same backup is uploaded again.

The complete native IIF identifies MAUI group 1 as the shared names directory
and group 4 as the class list. Both QBBs matched all 45 customers, 20 jobs,
37 vendors, seven other-name payees, and four classes by native ID and full
name. All 20 job paths matched. Some names span two fragments. Reassembly
uses the continuous XOR offset, checks the terminal marker, and rejects
ambiguous continuations. Setup provides a directory preview and a restore
selection that requires approval to create active records in the named
company. The Customers and Vendors steps preview their corresponding source
records. The restore preserves job parents, matches compatible destination
records, and reports conflicts before commit. Both QBBs restored all 113
records in isolated test companies with zero journal entries. The IIF served
as verification data.

The native Journal workbook covers December 1–15, 2023. It has 86
transactions across 12 types and 290 debit or credit rows, including 53
zero-amount rows. Both QBBs yielded 871 candidate transaction groups and
3,856 split records. The 86 report transactions each matched one group by
date and exact integer-cent debits and credits aggregated by native account
ID. Of those, 61 also matched a reference number or memo. Two same-day
payments shared the same accounts and amounts. The reference identified one
payment and the remaining group matched the other.

- Tag `0x31` split records in these fixtures have a payload at byte 8 XORed
  with `0x80 | (offset & 0x7f)`. The decoded fields include the group ID
  (`0x01`), posting date (`0x02`), account ID (`0x04`), amount (`0x07`),
  reference (`0x08`), next split ID (`0x09`), and memo (`0x0a`).
  Walking the next-split references from group ID plus one accounted for
  all 871 chains in the continuation. Some chains link to a split whose ID
  is out of numeric order.
- The six-byte posting amount contains a sign or zero flag, a fractional
  cents byte, and a four-byte little-endian whole-dollar integer. In these
  fixtures `0x00` is debit, `0x02` is credit, and `0x10` is zero. Summing
  account-bearing rows balanced all candidate groups. Some invoice rows
  with no account reference carry item subtotals or sales tax summaries.
  The report balances use their underlying postings.
- Tag `0x0d` records keyed by split ID carry additional amounts at byte 26.
  For seven invoices, those values exactly explained the extra inventory
  asset credits and cost of goods sold debits on the report. The comparison
  used the account pair verified in this company's report. A production
  decoder needs to resolve the accounts from native item and inventory data.

This comparison validates the accounting totals for the workbook's date
window. The report aggregates some native splits. Tag `0x08` links a unique
Journal transaction number to a validated group and posting date. All 871
numbers match across these backups and all 86 report rows with a transaction
number match their groups. The independent file reuses numbers, so they
identify transactions within a company. The head split's field `0x13` gives
the document kind, and the invoice and bill settlement bit agrees with their
open status. Some native codes still lack a report label. The chart-only
changes between snapshots left the 55,956 tag
`0x0e` frames unchanged. Their role remains open.

The trial balance export is dated November 25, 2026, which is the last
posting date found in these fixtures. Both backups match all 71 account
balances and the report's debit and credit totals to the cent. The comparison
excluded 11 groups that post against the same native NONPOSTING account.
Excluding only the NONPOSTING split would overstate five posting accounts.
The comparison also included the inventory asset and cost-of-goods-sold pairs
derived from tag `0x0d`.

Both backups reproduce the open balance of every document in the aging
exports. The 33 receivable invoices include five partial payments, and the
44 payable documents include 43 bills and one item receipt. All 76 due dates
present in the files match tag `0x31` field `0x10`. The aging CSV headers
omit their report dates, so these comparisons validate the balances and
applications in the supplied snapshot without establishing a historical
aging cutoff.

- Tag `0x07` has 1,394 45-byte application and related link records in
  each fixture. Every record has one reciprocal partner. The records store
  the two group IDs at bytes 7 and 19, their split IDs at bytes 11 and 15, a
  six-byte amount at byte 23, the application date at byte 29, the reciprocal
  record ID at byte 33, a kind at byte 37, and a direction at byte 38. The
  reciprocal partner reverses the two sides. Consume each pair once.
- For the report comparison, kind 4, direction 0 gives applications to
  receivable invoices. Kind 6, direction 0 gives applications to payable
  documents. Kind 8, direction 0 accounts for a vendor credit that settled
  one otherwise partly open bill. All three use signed amounts. Including the
  vendor credit and counting each application once reconciles all open
  documents with no residual. Contextual link classification also accounts
  for the remaining 120 reciprocal pairs without altering open balances:
  98 undeposited-funds pairs (kind 137), 20 item-quantity links including
  non-inventory items (kind 143), 1 intra-group offset (kind 17), and 1
  vendor-credit companion (kind 72). The 99 15-byte tag `0x07` frames remain
  opaque.

Inventory Valuation Detail covers eight items and 100 movement rows. The
decoder matched every movement by item, date, reference, whole-unit quantity,
and asset change. The native item list adds one item with zero stock and no
movement. Native IDs identify the income, inventory asset, and cost of goods
sold accounts for all nine items. The protected inventory preview reconciles
all nine closing quantities and values, with 65 supplemental cost entries
and $6,937.08 in closing assets. Preview totals remain provisional: item
32001 has no Group 3 record (leaving 32 unknown-item companions), the 810
opaque tag `0x31` frames (800 12-byte flag `0x80` records and 10 flag `0x81`
tails) are not safe to drop from posting completeness, two of the three
amount-less groups lack report corroboration, and fractional inventory
quantities still need verification.

The legacy inspection report shows a read-only transaction and application
preview in Setup and General Ledger History. It counts complete physical
chains and keeps bounded samples in native split order. Groups referencing
a native NONPOSTING account are labeled separately. Posting candidates have
known account types and balanced account-bearing splits with a nonzero amount.
Native Journal numbers match all 871 groups on both backups, with verified
document types and invoice or bill settlement status exposed where proven
(59 groups carry document kinds without a verified label). Applications for
kinds 4, 6, and 8 show the signed amount, date and both source split
references from direction zero after reciprocal and endpoint validation.
Both backups produced 871 groups, 3,856 splits, and 697 reciprocal pairs in
the inspection API. The preview classified 426 receivable payment splits,
150 payable payment splits, one vendor-credit application, and 120
supplemental link pairs, leaving zero unclassified pairs.

The same inspection now shows provisional open receivables and payables in
Setup, Customers, Vendors, Open Invoices, and Open Bills. It calculates the
snapshot balances over all validated chains and links, using native AR and AP
account types. A debit increases receivables and a credit increases payables.
The signed direction-zero application amount is added to either document
balance. Positive links can reverse part of an application. The opposite
delta is applied to its source payment or credit to track unapplied value.
Verified links join the document group to the related group's control split
within the same account and party. Tag `0x31` field `0x06` identifies the
party on the chain head or control split, and field `0x10` carries the
control split's due date. The preview shows native group and split IDs,
source contact IDs, and names when the directory resolves them.

On both backups the Go preview matches the aging document counts and totals
to the cent, including the five partially paid invoices and the bill settled
by a vendor credit. Classifying the 120 supplemental links clears both prior
open-payable link warnings without changing any open or unapplied balance;
all calculated totals remain labeled provisional. The preview reports
rejected chains, opaque frames, non-posting groups, ambiguous control or
party context, and inconsistent residuals. Unapplied payments and credits are
shown as signed residuals. The protected report keeps up to 50 open documents
and 12 unapplied entries per side in group ID order. Totals and diagnostics
survive sample truncation. Cents are serialized as decimal strings to preserve
precision in the wizard.

Setup and Trial Balance also show a read-only trial balance projection from
the validated MAUI scan. It aggregates exact debit/credit nets by native
account across all supported groups, excludes verified NONPOSTING groups in
full, and applies each supplemental inventory cost pair once to the item
asset and COGS accounts without double-counting direct asset lines. On both
verified backups the projection covers 2019-12-10 through 2026-11-25 with no
date cutoff, balances at $352,637.19 in debits and credits across 66 nonzero
accounts (matching all 71 reference accounts including 5 zero-balance rows),
excludes 11 NONPOSTING groups, and applies 65 supplemental cost pairs. The
projection stays marked incomplete while 810 opaque tag `0x31` frames and
549 account splits without an amount field remain. Other tested backups stop
before a trial balance due to an incomplete chart record, an unsupported
embedded company-file format, or non-legacy backup metadata.

Verify document types, posting rules, currencies, inventory and
cost-of-goods-sold mappings, and payment and credit application variants
across independent companies before enabling posting.

##### Implementation sequence

1. **Prove legacy extraction in Go.** Detect the wrapper by content, expand
   the verified record and run types into a private temporary file with bounded
   reads, expansion and cancellation, and classify the recovered payload
   independently. Check record boundaries and corroborate the output against a
   verified QuickBooks Desktop restore of the sample and a second backup in the
   same format. Compare bytes where the restore preserves them and account for
   any Desktop rewrite before calling the extraction verified. Use synthetic
   fixtures for ordinary CI and keep the source and extracted bytes private.
   Leave compound-file QBB for a separate fixture-driven change using the
   existing [`mscfb` dependency](../go.mod) and Go's `compress/zlib`.
2. **Decode the chart of accounts first.** Obtain the restored QBW, the
   Desktop edition and region, and an Account Listing from the same snapshot.
   Use that pair to locate live account records and validate source identity,
   numbers, names, types, hierarchy and active status. Map verified active
   accounts into `quickbooks.Chart` for existing chart preview and commit.
   Where source activity is unknown, allow a reviewed selection with explicit
   approval to create those accounts as active. Exclude unsupported account
   types and resolve allocation or hierarchy conflicts before committing.
   Continue with contacts and payees as soon as identity, roles and
   completeness can be established against native lists.
   [Chart parser contract](../internal/quickbooks/chart.go) ·
   [Chart import service](../internal/ledger/quickbooks_chart.go)
3. **Add the wizard source and inspection.** Place the choice in Setup and
   store it separately from the existing CSV/IIF transaction replay format.
   Stage one backup using the existing protected upload records, which currently
   allow up to 100 MiB per file. Run read-only inspection through the durable
   job runner. Bind the upload and report to the current company, migration
   run, source SHA-256 and decoder version. Show detected format, available
   steps, row counts and
   actionable diagnostics on return to the wizard. Feed supported steps into
   their normal preview and explicit commit. Offer CSV/IIF for incomplete
   steps and a Desktop restore/export path if the database is unsupported.
   Commit only against the inspected input and current run state. Use private
   temporary output, explicit upload and expanded-byte limits, cleanup on
   failure or cancellation, and an expiry for the staged backup and derived data.
   [Wizard view](../web/src/views/QuickBooksImportView.vue) ·
   [Tenant upload routes](../internal/web/quickbooks_wizard.go) ·
   [Replay worker](../internal/ledger/quickbooks_worker.go) ·
   [Intuit's backup restore instructions](https://quickbooks.intuit.com/learn-support/en-us/help-article/back-data/restore-backup-company-file/L2FptZyV1_US_en_US)
4. **Enable balances and history by verified format.** Before opening balance
   imports, reconcile the trial balance and AR/AP aging to Desktop reports as of
   the same date. Require matching source transaction IDs or references, account
   identities, dates, currencies, exact debit/credit amounts and complete splits
   before adapting records to the existing `QuickBooksTransactionStream` and
   durable replay. Reconcile period movements and affected subledgers under
   item 64. Retain source references and check duplicate-safe retry, including
   overlap when a user switches between backup and exports. Block financial
   posting on unresolved or missing records. Add recovery of linked attachments,
   payroll and tax continuity, and supported open work as their data and
   mappings are verified. Use protected source reports or files to fill gaps.
   [Replay interface and posting service](../internal/ledger/quickbooks_replay.go)

**Release checks.** Cover valid, malformed, truncated, oversized, protected
and unsupported inputs, including an unsupported embedded QBW inside a known
wrapper. Verify tenant/run isolation, cancellation and cleanup, resume and
duplicate-safe commit through the wizard. A successful upload or extraction
allows inspection. Only verified data classes appear as importable. If the
legacy chart cannot be matched to native output, ship format identification
and restore/export guidance as an inspection flow and defer direct import for
that variant.

### Phase 6 — Prepare the production deployment

**70. Build and publish reproducibly.** Build multi-arch containers with Go build and Node asset stages, a non-root runtime, and only the necessary pinned printing/parsing tools and fonts. Publish Linux amd64 and arm64 images. Preserve a `next` release channel. Install on VM-backed Compose with a local persistent volume owned by the app user. Configure resource limits, disk monitoring, private operator access, reverse-proxy header policy, graceful worker drain, and restart on failure. Deploy to staging using the exact release image digest and record config names and secret references. Publish a fresh VM-based install guide and an upgrade guide for later PocketBase releases.

**71. Set operational targets and test backups.** Take hourly native backups to the separate backup bucket, retain the most recent 48 hourly snapshots and retain one daily copy for 30 days under the bucket policy. Use the site backup retention setting plus bucket rules/copy automation for daily copies. Verify that data, local file storage, manifest and encrypted settings survive restore with controlled access to keys. Record restore of the versioned binary, files and secrets on a new VM under the target RTO. Page on missing or stale backups, disk threshold breaches, integrity errors, job backlog, SQLite busy/lock rates, payment and email failures, and rate staleness. Do not let the scheduler or webhook dispatcher run in restored rehearsals. [PocketBase production and backup behavior](https://pocketbase.io/docs/going-to-production/)

**72. Load-test the target.** Run a 30-minute mixed workload at twice the expected first-company peak write rate and at the expected peak report and read concurrency, based on the owner’s expected usage and rehearsal, with one large import, scheduler tick and backup event in the test. Require zero lost writes, duplicate postings, partial transactions and user-visible busy/locked DB errors. Default p95 budgets are 2 seconds for ordinary API commands and 10 seconds for synchronous reports at the fixture scale. Move heavy exports/imports to bounded jobs and fix contention hotspots if needed. Time the QuickBooks import and sign-off separately. If the rehearsal misses the target, revise the workflow or agree on a longer QuickBooks posting pause before scheduling production onboarding.

**73. Run independent acceptance.** Have accounting compare the reconciled results and files, security exercise the auth/tenant/native API matrix, integrations owners connect MCP and confirm Stripe/mail fixtures, support test recovery plus bilingual communications, and operations restore from backup. Document exactly which user URLs change and how to provision new credentials. Collect explicit acceptance of the email-based second factor. Capture manifests, test outputs, image digests, timed recovery, and owners in `migration/release-evidence.md`.

**74. Stage first-launch controls.** Route the production origin directly to PocketBase. Default the first production deployment to operator-only bootstrap, then restrict it to the import team through sign-off. Keep provider callbacks unregistered or gated until item 83. Use existing durable receipt processing once a provider is activated and verify documented retry semantics when returning a retryable response. Test activation, deactivation, redirects, and backups using the same proxy and image digest.

### Phase 7 — Launch the first production company

1. **80. Install the fresh production instance.** Verify image digest, TLS, empty persistent volume, applied migrations, SMTP, backup bucket and disk headroom. Enable operator access and enroll the initial admin, then enroll the company owner through native PocketBase auth. Restrict the production origin to the import team during the first load and reconciliation. Confirm integrations are inactive and take an initial PocketBase backup.
2. **81. Capture the final QuickBooks source.** At the agreed posting boundary finish in-flight work and export the reports and files listed in the rehearsal runbook. Record date, locale, currencies, accounting basis and the last included source transactions. Pause source posting at the boundary. Record late receipts and corrections in a single controlled register until ownership of posting is decided. If the source changes after export, regenerate the affected evidence and revalidate before approving the run.
3. **82. Import and verify.** Start from the newly provisioned company and execute the rehearsed mode, checking run IDs, hashes and step totals. Complete the sign-off report, verify restricted access and capture a post-import PocketBase backup. If validation fails, leave the company gated. Correct the source/mapping and retry only valid checkpoints or start a new candidate. QuickBooks remains the accounting system of record until sign-off, with new posting paused as in item 81.
4. **83. Activate LineLedger.** Obtain owner approval of the signed reconciliation and record the QuickBooks last posting date and LineLedger first posting date. Finalize and open the company. Queue any approved late items exactly once. Invite staff and explicitly enroll required portal contacts. Issue new API keys and configure Stripe, inbound mail, and MCP on the production origin as needed. Enable each integration after an end-to-end check, then enable the relevant schedulers. Keep QuickBooks available for historical reference.
5. **84. Verify after activation.** Check the first normal journal, first bank opening/statement reconciliation, AR/AP aging, portal access, scheduled job status, deduplicated provider receipts and the next backup. Review the opening balances again before the first month-end close and record owner approval.
6. **85. Recover from launch failures.** Before the first LineLedger business write, keep the candidate gated, preserve evidence, and resume accounting in QuickBooks if needed. Refresh the exports before retrying a deferred launch. After the first write, fence PocketBase, preserve DB/WAL/files and receipts, and recover forward or restore the latest PocketBase backup. Reconcile operations after the restore point using preserved evidence. Assign one accounting system to record new transactions at a time. Any subsequent switch back to QuickBooks requires finance to reconcile and enter all intervening transactions with an explicit posting boundary.

### Phase 8 — Retire the legacy runtime

**90. Close stabilization.** Verify first month-end outputs, the first bank reconciliation, integrity checks, native account recovery and backup restore. Retain QuickBooks reports/exports and the approved reconciliation under the company retention policy. Hand off support escalation and native PocketBase recovery steps.

**91. Remove legacy runtime dependencies.** Remove PHP-serving images, Laravel queue and schedule roles, the Livewire build, Fortify/Passport runtime and MySQL production configuration from supported deployments. Preserve the source in Git and keep any selected test oracles as fixtures. Prove normal installs and upgrades use the Go binary and PocketBase.

**92. Close the scope register.** Link every retired or migrated surface to a passing test, redirect, artifact, or approved contract change. Publish operational runbooks for onboarding, credential recovery, rate and mail health, backup/restore, receipt/cheque printing, tenant export, external provider reconnection, and forward-compatible PocketBase upgrades. Run a final fresh install and an upgrade from a restored first-release PocketBase snapshot.

## 3. Required implementation verification

| Area | Test requirements |
|---|---|
| Native auth | Signup open/closed, verification, reset, email change, two distinct factors, challenge/OTP replay and expiry, staff/portal separation, token refresh block, rotation and disabled actor, superuser isolation. |
| Direct native access | Test each published rule with guest, role, custom section, original/other tenant, portal audience and revoked membership. Cover select/filter/expand, view, file tokens, uploads, body field injection and disabled batch. |
| Ledger and history | Match Laravel fixture movements, lines and reports, verify fresh PocketBase audit chains, and match QuickBooks import reconciliation. Inject failures at transaction boundaries and race posts, application, reversal, export, and retry. |
| Compatibility | Replay all REST resources and actions and both update methods. Confirm OpenAPI schema, numeric IDs and same status/envelope. Exercise both MCP auth paths, clients and consent. Confirm permanent URLs, file semantics and bilingual journeys. |
| Import and files | Full clean run, interrupted resume, both modes and all QuickBooks CSV/IIF variants, mismatched dates/amounts, duplicate or missing references, rejected rows, double posting, and evidence checksums. Verify the PocketBase tenant bundle round trip and protected file access. |
| Region and outputs | Exact accounting values, date and ID semantics, PDF print alignment (especially cheques and statutory forms), XLSX/CSV matrices, DOCX structure and headers. |
| Deploy and recover | PocketBase backup/restore, protected keys, worker leases, clocks/DST, fresh launch, pre-write abort, post-write restore and provider event replay. Exercise on the exact target image and real QuickBooks export formats. |

Use `go test ./...`, race tests for access/ledger/jobs, native endpoint and v1 Go integration tests, Vue unit tests, and Chromium browser journeys. Run the Laravel baseline suite and fixture generator through the first release. Treat the repository's financial, access and export fixtures as the expected product behavior. [Existing feature tests](../old/tests/Feature), [PHP test configuration](../old/phpunit.xml), [Source CI](../.github/workflows/tests.yml)
