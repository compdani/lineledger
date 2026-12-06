# LineLedger Laravel/PHP Functionality Inventory

This inventory is the frozen Laravel/PHP source contract. The Laravel app now lives in [`old/`](../old/README.md); source paths below such as `app/…`, `routes/…` and `tests/…` are relative to that folder. See the [current release checklist](pocketbase-parity-checklist.md) for the PocketBase implementation and remaining evidence.

**Baseline commit:** `cac5fce077f8c0001ad62010844f95acdd2cbe89` (`feat(api): invoices take and return customer_po (#254)`, 2026-11-20).
**Inventory date:** 2026-11-26.
**Repository version:** `1.4.4` ([VERSION](../old/VERSION), [config/version.php](../old/config/version.php)).

---

## 1. Method and evidence standard

The review used tracked source, migrations, configuration, routes, views, and tests. Runtime checks used an isolated copy of the baseline with locked Composer dependencies, a clean SQLite database, and test configuration.

Validation performed:

- Parsed all first-party route registrations from [routes/web.php](../old/routes/web.php), [routes/settings.php](../old/routes/settings.php), [routes/admin.php](../old/routes/admin.php), [routes/docs.php](../old/routes/docs.php), and [routes/api.php](../old/routes/api.php): **363 web/UI/controller route names** plus **143 generated `/api/v1` routes** (125 CRUD + 18 lifecycle actions) and the public OpenAPI route.
- Resolved every `Route::livewire(...)` component alias against `resources/views/pages/**` (Livewire 4 single-file components): **285 unique routed aliases, 0 unresolved**.
- Cross-checked **28 registered Artisan commands**, **13 schedule entries**, and **10 queued jobs**; every scheduled command exists and every command signature is unique.
- Counted **314 migrations**, **158 SQLite tables**, including Laravel’s `migrations` bookkeeping table, and **144 Eloquent models**.
- Counted **664 feature test files**, **39 unit test files**, and **6 JS test files**; cited representative frontline tests in each domain.
- Checked route-name→section coverage against [app/Enums/Section.php](../old/app/Enums/Section.php) and the repository's own guard test [tests/Feature/Security/RouteSectionCoverageTest.php](../old/tests/Feature/Security/RouteSectionCoverageTest.php).

The runtime registered **586 routes**, including **79** unnamed, framework or package registrations beyond the 363 named web and 144 API entries. The complete route index spans §11 and §12. Validation details and limits are in §16–17.

---

## 2. Executive architecture

LineLedger is a server-rendered Laravel 13 / PHP 8.5 accounting application built around:

- **Livewire 4 single-file components** for nearly all staff and portal UI, with **Flux 2** components and Alpine.js. `Route::livewire()` maps page aliases to files under `resources/views/pages`.
- **Thin HTTP controllers** for print/PDF/download endpoints, external ingress, health, and the REST API.
- **Action classes** (`app/Actions`) that build or mutate documents, shared by Livewire, the REST API, recurring jobs, inbox promotion, imports, and tests.
- **Posting services** (`app/Services/Posting`) enforce double-entry, period and tax locks, reconciliation locks, account ownership, stock availability, and audit recording. Manual journals, reconciliation, and fundraising also create journal entries through their own actions and services.
- **A global company scope** plus request-bound `current_company` for tenant isolation, with tenant binding ordered before route-model binding and re-applied on every Livewire request.
- **A hash-chained accounting audit log** and a separate security event log.
- **Per-company backup/restore** of a complete tenant as a per-table checksummed JSONL/attachment ZIP bundle.
- **A company-scoped REST API**, **two MCP servers** (read-only Q&A and opt-in propose/confirm writes), a **customer payment portal** (Stripe Connect), and an **employee self-service portal**.
- **Canada / United States / United Kingdom** jurisdictional behavior: regional charts of accounts and taxes, Canadian payroll, US 1099 reporting, UK VAT and statutory accounts, and English/French UI and document locales.

The application is intentionally **integer-cents end-to-end** for money and uses decimal strings for quantities/rates. Reports recompute from posted journal lines rather than trusting cached balances.

---

## 3. Runtime and request pipeline

### 3.1 Bootstrap and route loading

[bootstrap/app.php](../old/bootstrap/app.php) configures:

- Web routes: `routes/web.php`
- API routes: `routes/api.php`, prefix `api`
- Console routes: `routes/console.php`
- Health endpoint: `/up`
- Global web middleware: `RecordRequestStart` prepended; then `SecurityHeaders`, `CheckSiteMaintenance`, `EnsureUserIsActive`, `EnsureLegalAcceptance`, `EnsureUserHasCompany`, `SetCompanyUrlDefaults`, `SetLocale`, `VerifyTurnstile`.
- Trusted hosts narrowed to `APP_URL` + `TRUSTED_HOSTS` outside local/testing; the `/up` health probe is exempt.
- Trusted proxies configurable; only `X-Forwarded-For`, `-Port`, and `-Proto` are honored, never `X-Forwarded-Host`.
- CSRF exemptions: `stripe/webhook`, `inbound-email/*`, `csp-report`.
- API error policy: only `ClientSafeException` messages, validation messages, and authored HTTP messages reach API clients; other exceptions become a generic 500. `AlreadyPosted` maps to 409, edit locks to 423 with `Retry-After`, other safe posting failures to 422.
- Guest redirects for `pay/*` and `my-pay/*` go to the relevant portal login rather than staff login.

Provider registration is in [bootstrap/providers.php](../old/bootstrap/providers.php): `AppServiceProvider`, `BankingServiceProvider`, `ClassificationServiceProvider`, `FortifyServiceProvider`, `InboxServiceProvider`, `InsightServiceProvider`, `InventoryServiceProvider`.

### 3.2 Route registration beyond the route files

- [routes/web.php](../old/routes/web.php) ends by requiring `routes/settings.php` and `routes/admin.php`.
- [routes/web.php](../old/routes/web.php) also requires `routes/docs.php` near the top.
- [routes/ai.php](../old/routes/ai.php) registers four MCP paths. Each path has a POST transport and package handlers that return 405 for GET and DELETE after origin validation. OAuth discovery/client registration is registered later in `AppServiceProvider::configurePassport()` via `Mcp::oauthRoutes()` so Passport's own routes exist first.
- `/api/v1` resources are registered by a **dynamic closure** in [routes/api.php](../old/routes/api.php), producing five standard endpoints per resource plus named lifecycle actions.
- **Fortify** registers login/logout/register/password-reset/email-verification/two-factor/passkey routes from [config/fortify.php](../old/config/fortify.php). Its views and actions are customized in [app/Providers/FortifyServiceProvider.php](../old/app/Providers/FortifyServiceProvider.php).
- **Passport** registers OAuth authorization/token routes; the consent view is `mcp.authorize`.
- **Livewire** registers its asset/update endpoint, including a hashed prefix; tenant gates are re-run on updates through `Livewire::addPersistentMiddleware(...)`.
- `Route::redirect('settings', 'settings/profile')` and `Route::redirect('docs', 'docs/getting-started')` are unnamed conveniences.

### 3.3 Middleware catalogue

All first-party middleware lives in [app/Http/Middleware](../old/app/Http/Middleware):

| Middleware | Role |
|---|---|
| `RecordRequestStart` | Stamps request start time before model binding, for edit-lock freshness checks. |
| `SecurityHeaders` | `nosniff`, `DENY` framing, referrer policy, permissions policy, HSTS over HTTPS, CSP nonce and report-only/enforce policy. |
| `CheckSiteMaintenance` | Site-admin maintenance flag; 503 for everyone except site admins and auth/Livewire/health paths. |
| `EnsureUserIsActive` | Logs out disabled staff users on every web request; API-key users are handled by key revocation instead. |
| `EnsureLegalAcceptance` | Forces acceptance of current legal document versions; exempts auth, Livewire, and edit-lock beacon routes. |
| `EnsureUserHasCompany` | Redirects authenticated users with no company to the onboarding wizard; exempts restore/invitation/legal/auth routes. |
| `SetCompanyUrlDefaults` | Seeds `company` URL default from the user's current company outside tenant URLs. |
| `SetLocale` | Resolves locale: query `lang`, portal visitor/contact/company, staff user, cookie, then default. |
| `VerifyTurnstile` | Cloudflare Turnstile on POST to configured auth routes; inert without keys. |
| `EnsureCompanyMembership` | Verifies membership, optional minimum role, binds `current_company`, sets URL defaults, updates MRU company on non-Livewire page loads. |
| `EnsureSectionEnabled` | Platform and per-company section kill switch; 404s disabled sections. |
| `EnsureSectionAccess` | Per-role/custom section authorization via `Section::forRouteName()`. |
| `EnforceTwoFactor` | Bounces owners/admins of a company requiring 2FA to security settings until enrolled. |
| `RequireTwoFactorConfirmation` (`2fa.confirm`) | Step-up 2FA for sensitive settings; password confirmation fallback when 2FA is off. |
| `ResolvePortalCompany` | Binds `current_company` from portal URL without staff membership check. |
| `EnsurePortalAudience` | Customer vs employee portal membership; employee portal requires payroll-capable jurisdiction. |
| `AuthenticateApiKey` (`auth.api_key`) | Resolves a hashed company API key, binds company and key, updates usage. |
| `EnsureApiAbility` (`api.ability`) | Enforces `{resource}:{action}` / domain ability, with write implying read and domain superset. |
| `RejectEditLockedRecords` (`api.edit_lock`) | Refuses API writes to records with a live web edit lock (423), then bumps the lock version. |
| `EnsureSiteAdmin` | Site-admin-only portal, requires 2FA; non-admins get 404. |
| `EnsureSupportEnabled` | 404s user support pages when `SUPPORT_ENABLED=false`, while route names stay resolvable. |
| `BindMcpCompany` (`mcp.company`) | Resolves `{company}` for OAuth MCP requests after Passport auth and verifies membership. |

### 3.4 Tenant binding and isolation

- Every company-owned model uses [app/Concerns/BelongsToCompany.php](../old/app/Concerns/BelongsToCompany.php), which adds [app/Scopes/CompanyScope.php](../old/app/Scopes/CompanyScope.php) and forces `company_id` from `current_company` on create.
- `CompanyScope` is inert when `current_company` is unbound (console, seeders, tests, queued work that binds explicitly). This is deliberate but means background code must scope explicitly; backup/restore and report builders do so.
- Tenant middleware is prepended before `SubstituteBindings` for web, API, and portal requests, preventing cross-tenant IDOR through route-model binding.
- On Livewire updates, persistent middleware re-authorizes membership, sections, 2FA, portal audience, and site admin; [app/Livewire/Hooks/BindCurrentCompanyHook.php](../old/app/Livewire/Hooks/BindCurrentCompanyHook.php) re-binds the component's company and re-checks the snapshot's company against the original page route.
- `tests/Feature/Security/TenantIsolationTest.php`, `CrossTenantLivewireReadTest.php`, `CrossTenantLivewireActionTest.php`, `CrossTenantPrintAndDownloadTest.php`, and `LivewireReplayAfterDeprovisioningTest.php` are the frontline regressions.

---

## 4. Identity, authentication, authorization, and account security

### 4.1 Staff authentication

Implemented by Fortify plus application actions:

- Registration: [app/Actions/Fortify/CreateNewUser.php](../old/app/Actions/Fortify/CreateNewUser.php). The first registered user becomes `site_admin`; later registration can be closed in site settings; registration is rate-limited by `REGISTER_RATE_LIMIT` / `REGISTER_RATE_DECAY`; terms and privacy acceptance are recorded per document.
- Login pipeline: [app/Providers/FortifyServiceProvider.php](../old/app/Providers/FortifyServiceProvider.php) restates Fortify's pipeline and inserts `EnsureUserIsNotDisabled`, plus the app's remember-device-aware 2FA gate.
- Password reset, email verification, 2FA challenge, password confirmation, and passkey login use Fortify views under `resources/views/pages/auth`.
- Passkeys are enabled (`Features::passkeys`, relying party from `APP_URL`) with rate limiting.
- Password defaults: production requires 12+ characters, mixed case, letters, numbers, symbols, and an uncompromised password ([AppServiceProvider](../old/app/Providers/AppServiceProvider.php)).
- Email links for password reset and verification are built on `APP_URL` through [app/Support/Http/CanonicalUrl.php](../old/app/Support/Http/CanonicalUrl.php), not the request host.
- Rate limits: login per email+IP and per account-global; two-factor per login session; passkeys per credential/IP; registration per IP.

### 4.2 Two-factor, passkeys, devices, lockout

- `users` carries Fortify 2FA columns, passkeys, `site_admin`, `current_company_id`, and `disabled_at`.
- `EnforceTwoFactor` forces owner/admin enrollment when a company opts in.
- `RequireTwoFactorConfirmation` provides a default 15-minute step-up for sensitive settings.
- Remembered 2FA devices are rows in `two_factor_remembered_devices`; new-device detection uses `login_devices`.
- Disabling a user via the site admin portal logs them out, revokes Passport tokens, revokes all API keys they minted, and pauses their report schedules ([app/Services/Security/AccessRevoker.php](../old/app/Services/Security/AccessRevoker.php)).
- Removing or downgrading a member revokes sessions/API keys as appropriate, clears leave-approver references, and repoints `current_company_id`.
- Security events are recorded by [app/Listeners/Security/SecurityLogListener.php](../old/app/Listeners/Security/SecurityLogListener.php) and [app/Listeners/Security/NotifyNewDeviceLogin.php](../old/app/Listeners/Security/NotifyNewDeviceLogin.php) into `security_logs`.

### 4.3 Company roles, permissions, and sections

Defined in [app/Enums/CompanyRole.php](../old/app/Enums/CompanyRole.php), [app/Enums/CompanyPermission.php](../old/app/Enums/CompanyPermission.php), and [app/Enums/Section.php](../old/app/Enums/Section.php):

- Roles: **Owner** (level 4), **Admin** (3), **Accountant** (2), **Custom** (1).
- Owner: every section and every company/member permission.
- Admin: every section; can update company and manage invitations, but not delete company or manage members.
- Accountant: every section except Settings.
- Custom: only the sections stored on the `company_members.sections` pivot.
- Sections: Customers, Vendors, Employees, Payroll, Inventory, Accounting, Banking, Inbox, Fundraising, Reports, Lists, Documents, Settings.
- `Section::forRouteName()` maps route-name prefixes to sections; recurring routes require either Customers or Vendors; dashboard/insights and attachment downloads are deliberately ungated (attachments check the underlying record).
- Policies: [CompanyPolicy](../old/app/Policies/CompanyPolicy.php), [DocumentFolderPolicy](../old/app/Policies/DocumentFolderPolicy.php), [ReportGroupPolicy](../old/app/Policies/ReportGroupPolicy.php).
- Owner-only UI surfaces: audit log report, opening balances, Stripe connect/disconnect.
- Tenant route coverage is enforced by `tests/Feature/Security/RouteSectionCoverageTest.php`, which fails if a tenant route is neither section-mapped nor explicitly reviewed.

### 4.4 Edit locks

[app/Services/EditLocks/EditLockManager.php](../old/app/Services/EditLocks/EditLockManager.php) implements one-editor-at-a-time leases:

- Lease token, random version, expiry, last activity, holder.
- Acquire/takeover is compare-and-set; Owner/Admin only may take over.
- Heartbeat and release endpoints are outside the `{company}` prefix so background tabs do not change the user's current company.
- Writes from show pages, list rows, API, and portal are guarded by `guardWrite()`; a holder's save requires both its token and the version it acquired.
- API writes answer 423 with `Retry-After` while another user holds a lock.
- `edit-locks:prune` deletes old released rows.
- UI: [resources/js/edit-lock.js](../old/resources/js/edit-lock.js), `app/Livewire/Concerns/HoldsEditLock.php`, `GuardsEditLockedForm.php`, `ShowsEditLock.php`, attributes `GuardsEditLock`/`LockedRows`.

---

## 5. Surface and route inventory

### 5.1 Route groups and access boundaries

| Surface | Registration | Access | Notes |
|---|---|---|---|
| Public home / health / proof | `routes/web.php` | Public | `/`, `health/fx`, `/verification`, proof downloads. |
| Docs | `routes/docs.php` | `auth` | 36 in-app manual pages. |
| Onboarding | `routes/web.php` | `auth` + `verified` | Company picker, setup wizard, restore, invitation acceptance. |
| Legal acceptance | `routes/web.php` | `auth` | Ungated by company so users can clear outstanding documents. |
| Edit-lock beacons | `routes/web.php` | `auth` + throttle | `/edit-locks/heartbeat`, `/edit-locks/release`. |
| Company switcher | `routes/web.php` | `auth` + `verified` | POST `/companies/{company}/switch`; controller re-checks membership. |
| Support | `routes/web.php` | `auth` + `verified` + support flag | User tickets; mount guards enforce ownership. |
| Tenant app | `routes/web.php` | `auth`, `verified`, membership, section-enabled, section-access, 2FA | `{company}` prefix; 233 Livewire page routes plus print/download/action routes and owner-only subroutes (261 named tenant routes). |
| Settings (account-level) | `routes/settings.php` | `auth` / `auth`+`verified` | Profile, legal, navigation, appearance, security, companies, inbox email, report groups. |
| Site admin | `routes/admin.php` | `auth` + `verified` + `EnsureSiteAdmin` + password confirm | Cross-tenant operator screens, including trashed companies. |
| Customer portal | `routes/web.php` | `portal.company`; then `auth:customer` + audience | `/pay/{company}` magic-link portal, PDFs, pay, logout. |
| Employee portal | `routes/web.php` | `portal.company`; then `auth:customer` + employee audience | `/my-pay/{company}` info, time, time off, pay stubs, T4/RL1 PDFs. |
| REST API | `routes/api.php` | throttle + API key + ability | `/api/v1`; company implied by key; 25 resources. |
| MCP | `routes/ai.php` | API key or Passport OAuth | `/mcp/business`, `/mcp/business/{company}`, `/mcp/business-actions`, `/mcp/business-actions/{company}`. |
| Stripe ingress | `routes/web.php` | callback `auth`; webhook signature | Connect callback and webhook. |
| Inbound email | `routes/web.php` | HMAC + tenant token + sender allow-list | `/inbound-email/{token}`. |
| CSP reports | `routes/web.php` | public, throttle | `/csp-report`, always 204. |

### 5.2 Print, PDF, download, and template endpoints

Non-Livewire GET endpoints are not just decorative; they are part of the contract:

- **Document print/PDF:** invoice, estimate, sales order, credit memo, receipt, sales receipt, bill, bill payment, cheque (bill-payment and banking variants), purchase order, vendor credit, reimbursement, payroll cheque, pay stub, donation receipt. Each loads the company-scoped document and renders a PDF with company branding and document settings.
- **Statements:** customer statement print/download (both PDF) and portal statement PDF; contact statement report page also exists under Reports.
- **Report output:** inline PDF for any renderable report (`reports.print`), statutory-accounts PDF, and per-page PDF/XLSX/CSV exports from Livewire.
- **Templates:** chart-of-accounts template, list import templates (items/item categories), QuickBooks migration step templates, opening-balance step templates. Each validates the step/list name and returns a CSV.
- **Backups/proof:** signed company backup download; public proof evidence ZIPs restricted to `test-1`, `test-2`, `test-3`.
- **Attachment download:** single route for all record types, with folder policy or per-record section authorization and inline/download content-disposition rules.

### 5.3 UI surfaces and behavior gating

The staff UI is organized around the sidebar catalog in [app/Support/Navigation/SidebarNavCatalog.php](../old/app/Support/Navigation/SidebarNavCatalog.php), which is also the source of truth for hide/show preferences:

- Banking: register, cheques, deposits, transfers, reconciliation, import, review, rules.
- Sales: customers, members, estimates, sales orders, invoices, invoice templates, sales receipts, credit memos, recurring, receipts, reminders.
- Purchases: vendors, purchase orders, bills, vendor credits, bill payments, expenses, recurring bills.
- Employees: employees, reimbursements.
- Payroll: overview, employee setup, staff calendar, pay runs, time entries, time off, payroll reports.
- Inventory: stock on hand, adjustments, item history.
- Fundraising: donations, grants, donation receipts (charity only).
- Reports: report center, financial statements, aging/open items, sales/purchase/inventory, payroll reports, tax/CRA/UK reports, membership/fundraising, memorized reports, management packages, audit log.
- Lists: items, item categories, tax codes, payment terms, payment methods, other names, asset categories, classifications, locations, funds, membership levels, form styles.
- Documents: repository, attached-document index.
- Settings: inventory, invoices, payroll, tax & filing, currencies, backup/export, lists, Stripe.

Pages generally self-gate feature flags in `mount()` in addition to route section access (e.g. members, fundraising, inventory, purchase orders, payroll, UK/US-only reports). This is a **second gate**, not a replacement for the route middleware.

Livewire page components are single-file: class plus Blade in `resources/views/pages/**/⚡*.blade.php` (a few files omit the ⚡ prefix, e.g. budgets). Embedded modal components (invite member, remove member, API keys, authorized apps, 2FA setup, delete-user) are **not routable** and are loaded from their parent pages.

### 5.4 JavaScript dependencies

[resources/js/app.js](../old/resources/js/app.js) wires:

- Chart.js report/dashboard charts and PNG/PDF capture ([charts.js](../old/resources/js/charts.js)).
- Amount-expression calculator and adding-machine calculator.
- Edit-lock keeper/blocked poller ([edit-lock.js](../old/resources/js/edit-lock.js)).
- Account combo search/ranking ([account-combo.js](../old/resources/js/account-combo.js)).
- Date picker, escape-goes-back, resizable columns.
- Guest country-switcher banner.
- Passkey client ([passkeys.js](../old/resources/js/passkeys.js)).
- Shared JS tests under `tests/js` (6 files).

---

## 6. Functional domains and accounting behavior

The central posting invariant is in [app/Services/Posting/JournalPoster.php](../old/app/Services/Posting/JournalPoster.php):

- Posting is a DB transaction.
- An entry may be posted only once (`journal_entry_id` / `is_posted` guard → `AlreadyPostedException`).
- Debits must equal credits exactly in integer cents (`isBalanced()` → `UnbalancedJournalException`).
- The entry date must not be in the company's closed period unless a scoped override is active.
- Every line's account must belong to the same company (SQL `whereNotExists` on `accounts.company_id`).
- Posting sets `is_posted`, `posted_at`, `posted_by_user_id`, stamps reversal links, recomputes affected account balances, and records an audit row.
- Voiding posts a mirror-image reversing entry (including foreign-currency memo), stamps both entries, refuses when any line was claimed by a **completed** bank reconciliation, and refuses a locked void date.

Cross-cutting posting rules:

- **Period lock:** `Company::isLockedFor()` with `lock_date` and `lock_mode` (`block` / `warn`). Interactive forms may open a one-action `PeriodLockOverride`; API/MCP/jobs never do. Overrides are audited with the crossed dates.
- **Filed tax period:** [app/Services/Tax/TaxPeriodLockGuard.php](../old/app/Services/Tax/TaxPeriodLockGuard.php) refuses new/changed postings whose tax code belongs to an agency with a filed return covering the date.
- **Completed reconciliation:** [app/Services/Reconciliation/BankReconciliationLockGuard.php](../old/app/Services/Reconciliation/BankReconciliationLockGuard.php) refuses rewriting/voiding lines already ticked by a completed reconciliation. New backdated postings are allowed; they appear as uncleared.
- **Account ownership:** enforced at posting, including lines added after an entry was loaded.
- **Foreign currency:** amounts are home cents with locked `fx_rate` and foreign debit/credit memo columns; independent leg rounding is plugged onto the largest leg ([PlugsForeignRounding](../old/app/Services/Posting/Concerns/PlugsForeignRounding.php)).
- **Line tax:** up to two taxes per line (e.g. GST + PST/QST), each to its own agency payable account; non-recoverable purchase tax is grossed into the expense ([SplitsLineTax](../old/app/Services/Posting/Concerns/SplitsLineTax.php), [TaxCalculator](../old/app/Services/Posting/TaxCalculator.php)).
- **Dimensions:** class and location are carried onto grouped journal legs; funds are used for non-profit restricted accounting.
- **Posted documents cannot be deleted:** [GuardsPostedDeletion](../old/app/Concerns/GuardsPostedDeletion.php) throws for any model with `journal_entry_id`. Posted documents are voided; drafts are hard-deleted.
- **Balances:** `accounts.balance_cents`, `contacts.ar_balance_cents/ap_balance_cents`, and invoice/bill `amount_paid_cents` are denormalized caches. Reports ignore account caches; nightly integrity checks detect drift, and `--fix` heals.
- **Audit:** [app/Services/Audit/AccountingAuditRecorder.php](../old/app/Services/Audit/AccountingAuditRecorder.php) writes a per-company monotonic sequence with `previous_hash`, canonical JSON, and `row_hash`; `audit:verify` and `integrity:check` verify the chain. MySQL triggers make accounting-audit rows insert-only; legal acceptance rows are protected by a uniqueness constraint rather than a trigger.

### 6.1 Companies, onboarding, and organization settings

- [CreateCompany](../old/app/Actions/Companies/CreateCompany.php) creates the company, owner membership, switches the user's current company, seeds onboarding state, and pre-hides sales nav for non-profits.
- [CompanyObserver](../old/app/Observers/CompanyObserver.php) seeds the jurisdiction chart of accounts, payment terms, payment methods, tax agency/codes, and inventory defaults. The chart derives from [app/Support/Defaults](../old/app/Support/Defaults) with organization-type adjustments (net assets, partnership capital, club accounts).
- Company country is immutable after creation; timezone, locale, fiscal year, currency, branding, tax numbers, payroll identifiers, lock date/mode, feature flags, Stripe connection, and integration switches are editable.
- Setup wizard reviews/trims the seeded chart. Restore-from-backup creates the company through the restore path instead.
- Company lifecycle: soft delete, restore, and site-admin-only permanent purge. Purge walks tables in reverse dependency order, preserves security/restore/support history, deletes attachment/backup/logo files, and deletes audit rows only via FK cascade (the trigger permits that, direct deletes are blocked).
- Invitations are company-scoped, email-matched, expirable, and recorded in security logs.

### 6.2 Contacts

One `Contact` model carries `is_customer`, `is_vendor`, `is_employee`, and `is_other_name`; the API exposes role-filtered `customers`, `vendors`, and `employees` resources over the same model.

- Customers: billing/shipping addresses, terms, default tax/income/expense accounts, currency, locale, AR balance, email/reminder opt-in, portal eligibility.
- Vendors: AP balance, default expense account, 1099/T4A flags, vendor account number, currency.
- Employees: employee number, payroll profile, T4/T4A boxes, portal eligibility; employee setup is linked from payroll.
- Other names: lightweight payee directory entries, convertible to full contacts.
- Merge tools move references via `AccountReferenceRegistry` / `ContactReferenceRegistry`; conversion and address updates are separate actions.
- AR/AP balances are recomputed after documents and payments.

### 6.3 Sales cycle (AR)

Shared save actions build documents; posters post them. Livewire, API, recurring generation, and imports all use the same actions.

| Document | Build | Post / state | Key behavior |
|---|---|---|---|
| Estimate | `SaveEstimate` | Statuses via `EstimateStatus`; convert to invoice or sales order | Conversion is a draft; no GL. |
| Sales order | `SaveSalesOrder` | `SalesOrderStatus`; fulfill/cancel | Fulfillment generates invoice; cancel is terminal. |
| Invoice | `SaveInvoice` | `InvoicePoster::post/repost/void` | DR AR, CR income/tax; optional COGS/inventory; auto-apply credits. |
| Customer receipt | `SaveReceipt` | `ReceiptPoster::post/repost/void` | DR deposit account, CR AR; applies to posted invoices; excess stays as credit. |
| Credit memo | `SaveCreditMemo` | `CreditMemoPoster::post/repost/void` | DR income/tax, CR AR; can refund by cheque/card. |
| Sales receipt | `SaveSalesReceipt` | `SalesReceiptPoster::post/repost/void` | Pay-now sale: DR cash, CR income/tax, plus COGS/inventory. |
| Recurring invoice/bill | `SaveRecurringDocument` | `RecurringDocumentGenerator` | Draft by default; optional auto-post/email; catch-up capped. |
| Invoice template | `SaveInvoiceTemplate` | No GL | Reusable line/header defaults. |
| Invoice payment request | `SaveInvoicePaymentRequests` | Requested/cancelled; paid derived | Deposit/progress milestones. |
| Refund | `RecordCustomerRefund` | Cheque draft or posted negative receipt | Source-locked; capped at remaining credit; linked to source/invoice. |

Invoice posting detail ([InvoicePoster](../old/app/Services/Posting/InvoicePoster.php)):

- Preconditions: not already posted, invoice date outside lock, tax codes not in a filed period, non-empty lines, total > 0, stock preflight.
- Header totals recalculated from lines.
- AR debit for the full total (converted at locked rate for foreign).
- Document-level discount debits a `Sales Discounts` contra-revenue account, auto-created with a free code if needed.
- Revenue credits grouped by (account, class, location); tax credits grouped by agency payable account.
- Tracked items consume inventory (weighted average or FIFO) and write COGS/inventory lines.
- Posting sets status Posted and `journal_entry_id`; auto-applies oldest unapplied posted receipts when the company setting is on; recomputes customer AR; writes audit.
- Repost rewrites the existing journal entry in place, reverses and re-applies stock movements, checks both old/new dates against locks and filed tax periods, refuses lines claimed by completed reconciliations, refuses totals below applied receipts, and recomputes old+new account balances.
- Void refuses if any payment is applied; reverses stock and journal; marks Void and recomputes AR.
- Receipt posting rejects applications to non-posted, wrong-customer, wrong-company, or over-paid invoices; reassignment recomputes the previously applied invoices; refunded credit cannot be applied twice.
- Credit memo posting mirrors an invoice; refund cap is enforced; voiding a refunded memo is refused.
- Sales receipts have no AR leg and no payment lifecycle.

Recurring generation ([app/Services/Recurring](../old/app/Services/Recurring)):

- Due occurrences generated up to today, max 60 catch-up iterations, row-locked and re-read for concurrency.
- Blocking references pause the schedule with a reason.
- A locked period degrades auto-post to draft rather than failing the run.
- Only the most recent catch-up invoice is auto-emailed.
- Bills always draft; journal schedules generate draft journal entries through `SaveJournalEntry`.
- `NextRunDateCalculator` supports daily/weekly/monthly/yearly, day anchor, end date/max occurrences.

Reminders ([app/Services/Reminders/DueReminderResolver.php](../old/app/Services/Reminders/DueReminderResolver.php)):

- Open invoices with balance, reminders enabled, customer opted in, customer email.
- Highest reached tier only; unique `(invoice, tier)` log makes sending idempotent.
- Manual "send now" can bypass opt-in; scheduled run never does.
- Email carries a one-time portal magic link and PDF.

Customer portal and Stripe:

- `/pay/{company}` with passwordless one-time hashed tokens (15-minute TTL), customer guard on `Contact`, audience gate.
- Dashboard, statement, invoice detail/PDF, statement PDF, pay page, logout.
- Stripe Connect OAuth per company; PaymentIntents created on the connected account for server-computed invoice balances; two-decimal currencies only.
- Webhook verifies Stripe signature, resolves company by connected account, and records payment idempotently on PaymentIntent id. Records receipt, applications, fee journal entry, notification.
- Deauthorization clears the Stripe account link; failed charges mark the connection broken and notify the owner once.
- Portal tenant isolation, audience, payment, and broken-connection tests exist under `tests/Feature/Portal`.

### 6.4 Purchases cycle (AP)

| Document | Build | Post / state | Key behavior |
|---|---|---|---|
| Purchase order | `SavePurchaseOrder` | `PurchaseOrderStatus`; fulfill | Receiving creates a draft bill and draws down ordered qty; no GL/inventory until bill posts. |
| Bill | `SaveBill` | `BillPoster::post/repost/void` | DR expense/tax, CR AP or reimbursements payable; stock receipts for tracked items. |
| Bill payment | `SaveBillPayment` | `BillPaymentPoster::post/repost/void` | DR AP, CR bank; applies to posted bills of same payee/type; excess stays on account. |
| Batch bill payment | `pages::bill-payments.batch` | Uses same save/poster | Cross-vendor batch; registered before `{payment}` to avoid capture. |
| Expense | `SaveExpense` | `ExpensePoster::post/void` | Pay-now spend: DR expense/tax, CR bank/card/loan; no repost. |
| Vendor credit | `SaveVendorCredit` | `VendorCreditPoster::post/repost/void` | DR AP, CR expense/tax; GL-netted, no per-bill application. |
| Reimbursement | `SaveBill` with `bill_type=reimbursement` | `BillPoster` | Credits Employee Reimbursements Payable instead of AP. |

Bill posting detail ([BillPoster](../old/app/Services/Posting/BillPoster.php)):

- Control account selected by bill type (AP vs Employee Reimbursements Payable).
- Recoverable tax splits to tax payable; non-recoverable tax grosses into expense.
- Tracked items create stock receipts/layers; repost reverses prior movements first.
- Payment applications are validated against posted bills of the same payee and type; reassignments recompute old bills.
- `BillReconciler` / `InvoiceReconciler` reconcile document balances to GL control-account activity when journal entries affect AR/AP directly.

1099/T4A:

- US vendors can be flagged for 1099 tracking; `Form1099Calculator` and the 1099 summary report use payment data and thresholds ([app/Support/Tax/Form1099Threshold.php](../old/app/Support/Tax/Form1099Threshold.php), [Form1099Calculator](../old/app/Services/Reporting/Form1099Calculator.php)).
- Canadian vendors can be flagged for T4A tracking; T4A slip/report support exists alongside T4.

### 6.5 Banking

| Feature | Implementation | Behavior |
|---|---|---|
| Cheques | `SaveCheque`, `ChequePoster` | Direct-expense cheque (no bill linkage): DR expense/tax, CR bank. Supports AR/AP control lines with contact, payee address, duplicate cheque numbers, print. Drafts are rebuilt in place; a posted cheque is reposted through `ChequePoster::repost()`; a voided cheque is frozen. |
| Deposits | `SaveDeposit`, `DepositPoster` | DR bank, CR undeposited funds/receipt lines; negative lines allowed (fees/refunds); validates receipts are still held by Undeposited Funds. |
| Transfers | `SaveTransfer`, `TransferPoster` | Two-account transfer, supports different currencies and locked rates, realized FX gain/loss on difference. |
| Bank register | `pages::banking.register` | Posted journal lines on bank/credit-card accounts, filters, balance, cleared state, drill-through. |
| Reconciliation | `BankReconciliationService` | Begin (beginning balance = prior ending; optional service charge/interest entries), mark lines, complete (validate difference zero, stamp `cleared_at` + reconciliation id), undo latest completed, cancel, update details. |
| Statement import | `ProcessBankStatementImport` + `StatementImportProcessor` | CSV/XLSX/OFX/QFX/QBO/PDF; mapping for tabular; dedup by FITID or fingerprint; staged lines. |
| Suggestions | `StatementSuggestionPipeline` | Bank rules → history → open bill match → contact default → optional AI; suggest-only. |
| Review/record | `RecordStatementLine`, `AddStatementLineEntry`, `SplitStatementLine`, `BulkCategorize...` | Posts the categorized line or creates/pays a bill/expense; validates allocation and open balances. |
| Bank rules | `BankRuleEngine`, `SaveBankRule`, `CreateBankRuleFromLine` | Match description/amount/contact and suggest account/contact/tax/action. |
| Reconciliation lock | `BankReconciliationLockGuard` | Protects completed reconciliation lines from edits/voids. |

Foreign bank accounts track both home and account-currency amounts ([AccountCurrencyAmounts](../old/app/Services/Banking/AccountCurrencyAmounts.php)); reconciliation figures stay in the account's currency, while posted service charges use home value plus foreign memo.

### 6.6 General ledger and accounting

- Chart of accounts: hierarchical (`parent_id`), code/name/type/subtype/normal balance, system flag, active flag, description, cached balance, GIFI code, report section, statutory mapping. System accounts cannot be deleted or have code/subtype changed.
- Journal entries: entry number, date, memo, source polymorphic, posted/voided audit columns, reversal links, `source_external_id` for imports. Lines carry account, cents debit/credit, memo, contact, tax code, class, location, fund, order, and denormalized posting state/date.
- Manual journal entry: `SaveJournalEntry`, `UpdateJournalEntryHeader`, `DeleteDraftJournalEntry`, `ReverseJournalEntry`; the journal editor accepts manual entries and bank reconciliation adjustments. A source-linked reconciliation adjustment permits header edits while keeping its lines, with period and reconciliation checks on date changes. Other source-linked entries are handled through their originating documents.
- Journal entry templates: reusable header+lines; apply creates a draft.
- Recurring journal entries: schedule model and generator; generated entries are drafts.
- Opening balances: owner-only workspace with trial balance, AR, AP, cheques, deposits. The maintained opening-balance entry nets each target account to the target, excludes AR/AP/inventory/foreign accounts, and is reposted in place (not voided/recreated). Opening documents satisfy AR/AP; inventory flows through the stock sub-ledger.
- Currency: per-company enabled currencies, per-currency AR/AP control accounts, daily rates, locked document rates, realized FX on settlement/transfers, period-end unrealized revaluation (`CurrencyRevaluationService`), home-currency adjustment action.
- Reports: all read posted lines; account caches are advisory. Fiscal-year handling rolls prior P&L into retained earnings dynamically, with no closing entries.
- Audit: immutable hash-chained `accounting_audit_logs`, checkpoints, master-data observer, `audit:verify`, `integrity:check`.

### 6.7 Inventory

- Items: type (Service, Non-inventory, Other charge, Inventory, Bundle), SKU, category, unit, price/cost, income/expense/COGS/inventory asset accounts, reorder point, tax defaults, track-inventory flag, cached qty/unit cost.
- Item components support assembled/bundle items.
- Costing: weighted average and FIFO selected per company; `InventoryCostingFactory` binds the service. Receipts create movements/layers; issues consume; reversals replay/restore.
- Stock adjustments: draft header+lines, post to inventory/counter account (or opening-balance equity), write movements; void reverses; reason codes.
- Reports: stock status, valuation, item history.
- Sell/buy documents preflight available stock and post COGS/inventory legs; reposts reverse prior movements inside the transaction.

### 6.8 Fixed assets

- Asset categories define asset/accumulated depreciation/depreciation expense accounts, useful life, CCA class.
- Assets: number, category, accounts, acquisition/in-service dates, cost, salvage, useful life, status, disposal, source (manual/import), auto-depreciate flag.
- Depreciation schedule: straight-line monthly book depreciation; `DepreciationGenerator` creates one draft journal entry per company per uncovered month, idempotent per asset-month, skips unfinished months, locked months, disposal month onward, and already-covered/voided months; max 60 catch-up months.
- CCA: `CcaCalculator` computes CRA capital cost allowance pools/schedules for T2/T2125; `cca_pools` stores class pools.

### 6.9 Payroll (Canada only)

Payroll is gated by jurisdiction + `features_payroll` (or site-admin override) and a Payroll section. Quebec has separate QPP/QPP2/QPIP/QHSF/CNESST handling.

Core:

- Pay schedules: frequency, periods/year, pay date rules, province.
- Employee payroll profile: pay basis (salary/hourly/commission), rates, province of employment, TD1 federal/provincial claims, CPP/EI/QPIP exemptions, wage expense account, vacation policy, approval routing, banking/cheque defaults, SIN encrypted, T4/T4A boxes, recurring items.
- Recurring items: earnings/deductions/contributions, taxable/pensionable/insurable flags, QPIP flag, net-pay-only, bases-only, subtract-from-salary, bonus method, caps, expense/liability accounts.
- Pay run: draft → calculated → posted → paid / void. Lines snapshot province, basis, hours, rates, earnings, deductions, contributions, accruals, YTD fields, net.
- `CalculatePayRun` aggregates regular pay, recurring items, run-time earnings (overtime/bonus/commission/time-off), statutory deductions via CPP/EI/IncomeTax/QPIP calculators, employer contributions, vacation/banked-time accruals, workers comp, and manual overrides.
- `PayRunPoster` posts one balanced journal entry on the pay date: wages/employer expense, statutory liabilities, net pay clearing, accruals; void reverses and reverses accrual balances.
- Payroll cheques: individual cash disbursement from net pay clearing; posting/voiding recomputes run status; print pay stubs.
- Remittances: source-deduction remittances by agency/period; posting/voiding; PD7A and Revenu Québec remittance reports; remittance history.
- Year-end: T4/T4A slips and summaries, RL-1 slips/summary/XML, ROE XML, slip filing snapshots, official PDF templates via FPDI/TCPDF, CRA XML schema validation, readiness checks.
- Time: time entries (draft/approved/paid, pay codes), time-off policies/requests/balances, accrual service (`payroll:accrue-time-off`), staff calendar, employee portal time entry and time-off request.
- Workers comp: per-province settings/rates, calculator, remittance report.
- Verification: `payroll:verify-calculations` against a reference matrix; `payroll:verify-constants`; `payroll:verify-slip-templates`; in-app verification report.
- Known v1 approximation in source: Ontario provincial factor S (surtax/dependant credit) is not modelled, slightly over-withholding; BC low-income reduction is implemented.

### 6.10 Tax and statutory reporting

- Tax agencies and codes: rate in basis points (fractional allowed, e.g. QST 9.975%), applies-to (sales/purchases/both), recoverable flag, payable account, registration number, filing profile.
- Provincial sales tax: BC PST 7%, SK PST 6%, MB RST 7%, QC QST 9.975% (QST recoverable), seeded as a secondary tax code where applicable.
- Tax returns: draft → filed → void; period, agency, included/excluded journal lines, adjustments, collected/paid/net, reconciliation snapshot, filing reference; filing checks overlap and ledger difference (explicit accepted difference required); filing snapshots lines and posts adjustments; void reverses adjustments.
- Tax return payments: outgoing/incoming, penalty/interest/commission splits, posted/void; no repost.
- VAT (UK): nine HMRC boxes, net sales/purchases from source documents, filed snapshot.
- CRA: GIFI statement and `.gfi` export; T2/T5013/T2125/T3010 reports; T4/T4A XML; RL-1 XML; ROE XML; CCA; T1044 guidance.
- US: 1099 summary and threshold logic.
- UK: FRS 102 1A / FRS 105 statutory accounts; PDF and DOCX (PHPWord); Companies House-style directors report/notes.
- Filing locks prevent postings into a filed agency period.

### 6.11 Non-profit, membership, and fundraising

- Organization type drives net-asset labels and nonprofit statements; funds/classes/locations support restricted accounting.
- Fundraising: donations (cash/in-kind, restricted/unrestricted, fund, deferral vs restricted-fund method), grants (award, receivable/deposit, deferral, recognition), grant recognitions, interfund transfers.
- Donation receipts: official charity receipts, numbering, issue/void/synchronize, PDF; receipt is record-only and never re-posts the gift.
- Membership: levels (dues, revenue account, terms, tax), members, statuses, dues billing through ordinary invoices, membership roster/revenue reports.
- T3010 calculator and report for registered charities.
- Combined reports across multiple companies via user-owned report groups.

### 6.12 Reporting and exports

The report center catalog is [app/Support/Reporting/ReportCatalog.php](../old/app/Support/Reporting/ReportCatalog.php); gating combines feature flags, jurisdiction capabilities, organization type, and owner-only rules.

Report families:

- Financial statements: balance sheet, income statement, cash flow, trial balance, general ledger, transactions, profit insights, cash on hand, cash-flow forecast.
- Budgets: budget vs actual, budget overview, by month.
- AR/AP: aging, open invoices/bills, unattributed AR, vendor activity, customer/vendor statements, 1099 summary.
- Sales/purchases/inventory: by customer/detail, by item, by rep/detail, purchases by vendor/item, open POs, stock status, valuation.
- Payroll: register, PD7A, Revenu Québec, workers comp, remittances, T4, T4A, RL-1, ROE, verification.
- Tax/statutory: sales tax, VAT return, statutory accounts, GIFI, T5013, T2125, T3010, audit log.
- Non-profit/membership/fundraising: financial position, operations, changes in net assets, membership roster/revenue, donations by donor/fund, grants summary.
- Lists: account list, customer/vendor contact lists.
- Memorized reports, memorized groups, report packages, report favorites, scheduled emails.

Output paths:

- PDF via dompdf (`PdfExporter`, `InvoicePdfRenderer`, document print controllers); official slips via FPDI/TCPDF; UK DOCX via PHPWord.
- XLSX via OpenSpout with numeric cells, money formats, formulas (`XlsxExporter`).
- CSV streaming with formula-injection neutralization (`CsvExporter`).
- GIFI `.gfi`, CRA T4/T4A XML, RL-1 XML, ROE XML.
- Management report package PDF with cover/TOC/notes; memorized group ZIP of per-report artifacts.
- All report rendering can be driven outside Livewire through `ReportRenderer`, which mounts the real report component and calls its export methods, so emailed/printed artifacts match the page.

### 6.13 Documents, inbox, and attachments

- Attachments are polymorphic (`attachable_type/id`), stored on role-resolved disks (private `attachments`, public `logos`, private `backups` by default), with original name, MIME, size, uploader, disk, and path. Private disks are not exposed by a `/storage` route; downloads go through authorization-checked controllers.
- Allowed transaction attachments: PDF, images, Word, Excel; document repository also allows CSV/TXT/PPT/ODT/ODS. 10 MB cap.
- Download route checks company, folder policy or `AttachmentAccess` based on the underlying record's section(s); safe types can inline, everything else downloads with `nosniff`.
- Document folders are private by default; Owner/Admin or creator can manage; viewers are explicit member ids; Documents section required for non-admins.
- Inbox: drag-drop/email items staged as `InboxItem` + `Attachment`; OCR job extracts vendor/amount/date/currency/lines/taxes; deterministic category suggestions from history; review screen; promotion to draft bill/expense/reimbursement re-points the attachment and never posts.
- Email ingest: tenant token, HMAC body signature, active-member sender allow-list, extension allow-list, then same OCR job.
- AI OCR/classification are operator-opt-in and per-company opt-in; Null implementations keep the app offline/unkeyed.

### 6.14 Imports, opening balances, and migration

- QuickBooks-style CSV import wizard ([app/Services/Migration](../old/app/Services/Migration)): chart of accounts, customers, vendors, items/categories, fixed assets, open invoices/bills, inventory opening balances, trial balance, general-ledger replay.
- Importers support preview/dry-run, per-row errors, idempotency via source external IDs, account/contact resolution, and reconstruction of documents from GL history where requested.
- General-ledger replay preserves transaction dates, dedupes overlapping files, posts through the ledger pipeline, and applies FIFO payment linking.
- `DataMigrationRun` tracks step status/mode/results; full-history rollback deletes reconstructed documents and imported entries.
- Opening balances workspace: continuously editable post-setup trial balance plus AR/AP/cheque/deposit sub-ledgers; syncs maintained journal entry and sub-ledger documents; finalization locks further edits.
- Templates for every import step are downloadable; template controller validates step names.

### 6.15 Backup, restore, export, and purge

Backup:

- `CompanyExporter` writes a ZIP containing `manifest.json`, per-table JSONL, attachments, and referenced users.
- [BackupTableRegistry](../old/app/Services/Backup/BackupTableRegistry.php) is the authoritative dependency-ordered table list; coverage tests guard registry/reference coverage.
- Manifest: schema version, app version, GIFI revision, export time/user, company identity, per-table row count/sha256/bytes/encrypted-column metadata, file counts/bytes, users hash, exclusions, import hints.
- Encrypted columns are exported with plaintext plus encoding metadata; unreadable ciphertext is counted, not silently dropped.
- Jobs: `ExportCompanyDataJob` (30-min timeout, one try) wraps the exporter; CLI `backup:export` can run sync.
- Downloads are signed URLs from the settings page.

Restore:

- `CompanyImporter` extracts to a temp dir, validates manifest/schema/hashes, remaps users by email, creates a company shell inside one transaction, replays tables in registry order with ID/FK/polymorphic remapping, re-encrypts encrypted columns with the target APP_KEY, rebuilds the audit chain, imports attachments/logo, verifies counts, and inserts the owner membership last.
- On failure the transaction rolls back, the restore row becomes Failed, and the uploaded ZIP is retained.
- `BundleInspector`, `JsonlTableReader`, `RowTransformer`, `IdMapper`, `EncryptedColumnRepairer`; CLI `backup:import`.
- `app:upgrade` includes encrypted-column repair for old restores.
- Purge is irreversible, site-admin-only, behind exact-name confirmation.

### 6.16 REST API v1

Entry points: [routes/api.php](../old/routes/api.php), [app/Http/Controllers/Api/V1](../old/app/Http/Controllers/Api/V1), [app/Http/Requests/Api/V1](../old/app/Http/Requests/Api/V1), [app/Http/Resources/Api/V1](../old/app/Http/Resources/Api/V1), [resources/api/openapi.yaml](../old/resources/api/openapi.yaml), and the narrative [docs/api-v1.md](api-v1.md).

- Auth: `Authorization: Bearer ll_live_…` or `X-Api-Key`; SHA-256 hash stored, prefix/last4 displayed; revoked/expired keys 401.
- Scopes: seven domains (`sales`, `purchases`, `banking`, `accounting`, `inventory`, `tax`, `settings`) plus resource scopes; empty abilities = full access; write implies read; domain is superset.
- Rate limits: 120/min/IP and 60/min/key, applied before key lookup.
- 25 resources; 5 CRUD endpoints each plus lifecycle actions:
  - `sales-orders`: fulfill, cancel
  - `invoices`: post, refund
  - `receipts`: post
  - `credit-memos`: post, refund
  - `bills`: post
  - `bill-payments`: post
  - `cheques`: post
  - `deposits`: post
  - `transfers`: post
  - `bank-reconciliations`: complete
  - `journal-entries`: post
  - `tax-returns`: file, void
  - `tax-return-payments`: post
  - `stock-adjustments`: post
- Create defaults to **posting** (`post: false` leaves a draft); create+post is one transaction.
- PATCH on a posted document reposts where supported; otherwise 409. DELETE voids a posted document or hard-deletes a draft.
- 423 on writes to a record locked in the web UI; 409 for lifecycle conflicts; 422 for client-safe posting/validation failures; generic 500 for internal errors.
- Lists share pagination (default 25, max 100) and resource-specific filters. The shared helper supports status, from/to dates, search, and allowlisted sort fields with asc/desc direction.
- The public OpenAPI document describes the resource operations. All 25 update routes accept PUT as an alias for PATCH. The spec lists PATCH and the parity test normalizes PUT to PATCH.

### 6.17 MCP servers

- **Business Q&A** (`mcp/business`, `mcp/business/{company}`): 20 read-only tools covering financial summary, P&L, balance sheet, cash flow, trial balance, AR/AP, account balances, sales, inventory, contacts, invoices, sales tax, 1099, company profile, chart of accounts, items, tax codes, contacts, payment methods. Seven resources and four prompts (month-end close, AR collections, sales-tax prep, year-end tax prep).
- **Business actions** (`mcp/business-actions`): propose/confirm tools for bill, expense, invoice, journal entry. Doubly opt-in: operator `MCP_WRITE_ENABLED` and per-company `settings.mcp.agentic_writes`; per-tool ability and section checks; proposals persisted in `mcp_write_proposals`.
- Auth: company API key (static) or Passport OAuth authorization-code + PKCE for a staff user, with `mcp.company` verifying membership and binding the tenant.
- Per-tool authorization is necessary because one route cannot vary middleware per tool.
- Tokens expire in 15 days, refresh in 30.

### 6.18 Site administration, support, and operations UI

- `/admin`: dashboard, security dashboard, site settings (registration, section kill switches, maintenance), mail settings, users, support tickets, companies (including trashed).
- Site admin requires `site_admin` + 2FA, plus password confirmation when Fortify has that option enabled.
- Mail settings saved in DB override `MAIL_*`; with neither, mail logs instead of failing and the first account can sign in unverified.
- Maintenance mode is a custom flag (not `artisan down`) so admins and auth/Livewire/health remain reachable.
- Support tickets are platform-level, user-owned, with replies, read state, and admin notification. `SUPPORT_ENABLED=false` removes the user surface but preserves history.
- Global search is section-aware and company-scoped; results link to records the viewer can open.
- In-app docs are a 36-page authenticated manual.
- The public proof page reads pre-generated manifests and offers their evidence ZIPs. The `proof:generate` command runs deterministic accounting scenarios, validates the results, and writes the artifacts. [Verification page](../old/resources/views/pages/verification/⚡index.blade.php), [ProofGenerateCommand](../old/app/Console/Commands/ProofGenerateCommand.php)

### 6.19 Integrations, notifications, and mail

Integrations:

- Stripe Connect (OAuth, PaymentIntents, webhook, fees, broken-connection handling).
- Inbound email provider webhook (Postmark/Mailgun-style JSON, HMAC, tenant token).
- Anthropic Claude APIs for optional OCR, transaction classification, and insight narration; all are operator + tenant opt-in with deterministic/Null fallbacks.
- Frankfurter exchange-rate API (or Null driver); daily fetch + health probe.
- AWS S3-compatible object storage for attachments/logos/backups (optional).
- MCP clients via API key or OAuth.
- Cloudflare Turnstile (optional).
- Laravel mail supports SMTP, log, array, and Resend transports; the admin mail page selects/overrides SMTP at runtime.

Mail notifications come from [app/Notifications](../old/app/Notifications).

- Company invitation, Stripe connection broken.
- New device login.
- Portal login link, employee portal login link, portal payment receipt.
- Invoice shared, invoice reminder, customer statement.
- Time-off submitted, awaiting payroll confirmation, decided.
- Report email, support ticket activity/reply.
- Ops: scheduled task failed, failed jobs, ledger integrity, exchange-rate health, security anomalies.
- Mail copy/translation helpers live in `app/Support/Translation`; email views under `resources/views/emails`.

---

## 7. Data model, schema, and invariants

### 7.1 Core schema shape

- **Tenant root:** `companies`, with `company_members` (role + custom sections), invitations, API keys, currencies, backups/restores, settings JSON, branding, payroll/tax identifiers, Stripe ids, feature flags, lock date/mode.
- **Identity/platform:** `users`, `password_reset_tokens`, `sessions`, `passkeys`, `two_factor_remembered_devices`, `login_devices`, `legal_acceptances`, `user_preferences`, `nav_preferences`, `grid_preferences`, `site_settings`, `support_tickets`/messages, `security_logs`, `accounting_audit_logs`, `audit_chain_checkpoints`, `edit_locks`, `daily_insights`, OAuth tables.
- **General ledger:** `accounts`, `journal_entries`, `journal_lines`, journal templates/lines, recurring journal entries/lines, opening balance state/rows, `exchange_rates`, `company_currencies`, `currency_revaluations`, `report_sections`, `classifications`, `locations`, `funds`, `partners`, `cca_pools`, `form_styles`.
- **Sales/AR:** `contacts`, `payment_terms`, `tax_agencies`, `tax_codes`, `items`, `item_categories`, `item_components`, `invoices`/lines, `invoice_settings`, `invoice_templates`/lines, `invoice_payment_requests`, `invoice_reminder_logs`, `reminder_tiers`, `customer_receipts`, `receipt_applications`, `credit_memos`/lines, `estimates`/lines, `sales_orders`/lines, `sales_receipts`/lines, `recurring_documents`/lines, `members`, `membership_levels`, `donations`, `donation_receipts`, `grants`, `grant_recognitions`.
- **Purchases/AP:** `bills`/lines, `bill_payments`, `bill_payment_applications`, `purchase_orders`/lines, `vendor_credits`/lines, `expenses`/lines.
- **Banking:** `cheques`/lines, `deposits`/lines, `transfers`, `bank_reconciliations`, `bank_rules`, `bank_import_profiles`, `bank_statement_imports`/lines.
- **Inventory:** `stock_movements`, `stock_layers`, `stock_adjustments`/lines.
- **Fixed assets:** `asset_categories`, `assets`, `asset_depreciation_entries`.
- **Payroll:** `payroll_schedules`, `employee_payroll_profiles`, `employee_recurring_items`, `pay_runs`, `pay_run_lines`, earnings/deductions/contributions/accruals/manual earnings, `employee_accrual_balances`, `payroll_cheques`, `payroll_remittances`, `workers_comp_settings`, `payroll_slip_filings`/lines, `time_entries`, `time_off_policies`, `employee_time_off_policies`, `time_off_requests`.
- **Tax:** `tax_returns`/lines/payments/adjustments.
- **Reporting:** `report_groups`, group companies/lines/account maps/sections, `report_favorites`, `memorized_report_groups`, `memorized_reports`, `report_email_schedules`, `report_packages`/items.
- **Documents/inbox:** `attachments`, `document_folders`, `inbox_items`.
- **Imports:** `data_migration_runs`; `exchange_rates` are global while most rates/settings are tenant rows.

The complete alphabetical table list is in §14.

### 7.2 Key relationships and referential behavior

- Almost every business table has `company_id` → `companies.id`, usually cascade-on-delete. Line tables (`invoice_lines`, `journal_lines`, `cheque_lines`, etc.) scope through their parent; `journal_lines` deliberately has no `company_id`, so account ownership must be checked at posting.
- A financial document owns one `journal_entry_id` (nullable until posted). `journal_entries` has polymorphic `source_type/source_id` back to the document and `reverses_entry_id`/`reversed_by_entry_id` for voids and accrual reversals.
- `receipt_applications` links receipts to invoices; `bill_payment_applications` links payments to bills. The save/post layers validate remaining balances and recompute prior documents on reassignment; the base migrations do not show a per-row unique constraint on these application tables.
- `stock_movements` links item, source (document/line), and journal entry; FIFO consumes `stock_layers` and records consumed layers as JSON.
- Payroll hierarchy: `pay_runs` → `pay_run_lines` → earning/deduction/contribution/accrual rows; `payroll_cheques` link to pay-run lines; remittances link to pay runs/agencies.
- `tax_returns` → lines (snapshot of journal lines), payments, adjustments; filing stores a reconciliation JSON and optional UK VAT boxes.
- `donations` → optional donation receipt; `grants` → recognitions; both can carry fund/restriction.
- Attachments are polymorphic; document folders are a separate private sharing model.
- `report_groups` intentionally does **not** use `BelongsToCompany` because it spans companies; access is checked per member company.

### 7.3 Migrations, backfills, and schema evolution

There are **314 migrations**. Important patterns/backfills:

- Initial accounting schema, then incremental feature tables (estimates, sales orders, POs, recurring, budgets, payroll, donations, inventory, assets, reports, inbox, edit locks, openings).
- Data migrations:
  - inventory accounts added to existing companies;
  - posting state denormalized onto journal lines;
  - reconciled cents on invoices and reconciliation stamps;
  - contact links backfilled onto AR/AP journal lines;
  - bank line memos appended from source documents;
  - reversal foreign memos copied and affected foreign credits reopened;
  - encrypted SIN repair for pre-encryption restores;
  - GIFI code corrections;
  - BC/Yukon timezone corrections.
- `app:upgrade` sequences migrations and these idempotent backfills, with `--dry-run`, `--company`, and `--verify`.
- Unique/index coverage is broad: per-company document numbers, daily insights `(company, day)`, recurring schedules, asset-month depreciation, edit locks, accounting audit `(company, sequence)`, and exchange-rate pair uniqueness. Tax-return overlap is checked in application code rather than by a database constraint.
- Audit immutability: migrations create DB triggers/history protections on `accounting_audit_logs`; purge relies on FK cascades because triggers do not fire for cascades.
- Encrypted columns (notably employee SIN) use Laravel `encrypted` casts; backups export plaintext plus metadata and restores re-encrypt with the target key.

### 7.4 Accounting invariants checklist

Use this as the migration parity checklist:

1. Every posted journal entry balances exactly in home cents.
2. No entry posts twice; no document holds two active journal entries.
3. Posted documents are immutable by deletion; corrections are voids/reversals or controlled reposts.
4. Locked periods, filed tax periods, and completed reconciliation lines block edits, with audited interactive overrides only.
5. All journal lines use accounts in the same company.
6. AR/AP control accounts are resolved per currency (home system account or per-currency system account).
7. Recoverable purchase tax is a separate receivable/payable leg; non-recoverable tax is grossed into cost.
8. Sales tax credits the correct agency payable per line; secondary tax never merges into primary.
9. Foreign amounts retain a locked rate and foreign memo; voids mirror them; revaluation uses remaining foreign units.
10. Inventory quantities/costs and stock layers reconcile to COGS/inventory journal legs.
11. Invoice/bill paid caches and contact AR/AP caches match live applications/GL; nightly checks detect drift.
12. Tax return filing snapshots source lines and reconciles to the agency payable; overlap is refused.
13. Payroll YTD, statutory maxima, employer contributions, accruals, and remittances reconcile to the pay-run entry and liability accounts.
14. Every posted/voided/reposted financial action writes an audit row in the company's hash chain.
15. Numbering rules depend on the document type. Sequences are organization-scoped where used. Cheque numbers intentionally allow duplicates, including EFT and DD references.
16. Tenant scoping applies to every query and route-model binding; background code scopes explicitly.
17. Backup/restore round-trips every registered table, file, encrypted column, and audit chain.

---

## 8. Commands, schedules, jobs, events, and listeners

### 8.1 Artisan commands (28)

| Command | Purpose |
|---|---|
| `app:upgrade` | Run migrations + all post-release backfills, optional integrity verification. |
| `audit:verify` | Verify accounting audit hash chain (incremental or full). |
| `backup:export` | Queue/synchronously export one company ZIP. |
| `backup:import` | Restore a backup ZIP into a new company. |
| `backup:repair-encrypted-columns` | Encrypt plaintext SINs from old restores; report unreadable values. |
| `backups:prune-expired` | Delete expired backup ZIPs and mark rows Expired. |
| `banking:backfill-line-memos` | Append source document memos to bank journal lines. |
| `banking:backfill-reconciliation-stamps` | Fix service-charge/interest cleared stamps. |
| `currency:backfill-reversal-memos` | Copy foreign memos onto void/reversal lines; reopen affected documents. |
| `depreciation:generate` | Generate draft monthly depreciation entries. |
| `edit-locks:prune` | Delete old released edit-lock rows. |
| `insights:generate` | Generate daily insights per company. |
| `integrity:check` | Audit chain, GL balance, balance/paid caches, control-account tax, void foreign units. |
| `migration:backfill-contact-links` | Backfill contact ids onto AR/AP lines. |
| `ops:monitor-failed-jobs` | Alert on recently failed queued jobs. |
| `payroll:accrue-time-off` | Grant/roll time-off balances. |
| `payroll:backfill-accounts` | Create payroll system accounts on existing companies. |
| `payroll:verify-calculations` | Verify payroll engine against reference matrix. |
| `payroll:verify-constants` | Verify CRA/Quebec constants internally. |
| `payroll:verify-slip-templates` | Verify official slip templates import/render. |
| `proof:generate` | Generate public verification artifacts. |
| `rates:fetch` | Fetch daily FX rates. |
| `rates:health` | Check rate freshness; alert if stale. |
| `recurring:generate` | Generate due recurring invoices/bills/journal entries. |
| `reminders:send` | Send due invoice reminders. |
| `reports:send-scheduled` | Send due scheduled report emails. |
| `security:monitor` | Scan security log for anomalies and alert. |
| `storage:check` | Verify attachment/logo/backup storage configuration and disk writes. |

### 8.2 Scheduled tasks (13)

From [routes/console.php](../old/routes/console.php), all with `SchedulerFailureAlert`:

| Command | App time (UTC) | Prevent overlap | Single server |
|---|---|---|---|
| `payroll:accrue-time-off` | Daily 01:00 | Yes | Yes |
| `recurring:generate` | Daily 02:00 | Yes | — |
| `depreciation:generate` | Daily 02:30 | Yes | — |
| `integrity:check` | Daily 04:00 | Yes | Yes |
| `insights:generate` | Daily 05:00 | Yes | Yes |
| `rates:fetch` | Daily 06:00 | Yes | — |
| `reports:send-scheduled` | Daily 07:00 | Yes | Yes |
| `reminders:send` | Daily 07:30 | Yes | Yes |
| `rates:health` | Daily 08:30 | Yes | Yes |
| `backups:prune-expired` | Daily 00:00 | — | Yes |
| `edit-locks:prune` | Daily 00:00 | — | Yes |
| `security:monitor` | Hourly | Yes | Yes |
| `ops:monitor-failed-jobs` | Hourly | Yes | Yes |

Company-specific jobs use the company’s timezone for local day and period decisions. The scheduler runs in the application timezone.

### 8.3 Queued jobs (10)

| Job | Behavior |
|---|---|
| `ExportCompanyDataJob` | 30-min timeout, one try; exporter; failure status. |
| `RestoreCompanyDataJob` | 30-min timeout, one try; importer owns transaction/tempdir/audit mute. |
| `GenerateRecurringDocumentsForCompany` | Per-company isolation; company-local today. |
| `GenerateDepreciationForCompany` | Per-company isolation; company-local month end. |
| `GenerateDailyInsightForCompany` | Per-company isolation; company-local day. |
| `SendPaymentRemindersForCompany` | Per-company isolation; idempotent. |
| `SendScheduledReportEmailsForCompany` | Per-company; missed runs send once, not catch-up N times. |
| `ProcessBankStatementImport` | 10-min timeout; parse/match off request cycle. |
| `ReplayGeneralLedgerImport` | 60-min timeout; staged files, progress, idempotent. |
| `ProcessInboxItem` | 5-min timeout, one try; OCR + suggestions; OCR errors leave the item reviewable. |

### 8.4 Events and listeners

- `Event::subscribe(SecurityLogListener::class)` records login success/failure/lockout/logout, password reset events, email verification, 2FA events, recovery-code use, and other Fortify events.
- `Event::listen(Login::class, NotifyNewDeviceLogin::class)` records login devices and emails a new-device alert.
- Company observer seeds defaults; `AuditableObserver` is attached to every auditable model listed in its `ACTIONS` map.
- Notifications use Laravel mail; classes implementing `ShouldQueue` are queued, the rest send inline.

---

## 9. Configuration, localization, regional, and runtime behavior

### 9.1 Configuration domains

Config files: `app`, `auth`, `banking`, `brand`, `cache`, `cheque`, `classification`, `cors`, `database`, `edit_locks`, `filesystems`, `fortify`, `inbox`, `insights`, `legal`, `livewire`, `logging`, `mail`, `mcp`, `payroll`, `queue`, `security`, `services`, `session`, `support`, `trustedproxy`, `turnstile`, `version`.

Important environment families (from `.env.example`):

- App: `APP_NAME`, `APP_ENV`, `APP_KEY`, `APP_DEBUG`, `APP_URL`, `APP_REGION`, sibling/marketing URLs, locales, maintenance.
- Database/session/queue/cache.
- Mail and AWS/S3.
- Stripe keys/client id/webhook secret.
- Turnstile.
- Registration throttle.
- Operational alert recipients and thresholds in `services.php`.
- AI: `ANTHROPIC_*`, inbox OCR toggles, insights narration toggles.
- Payroll CRA/RQ transmitter/preparer identifiers.
- Storage role disks.

### 9.2 Locale and document language

- UI locales: `en`, `fr` (`config/app.php`).
- Locale priority: `?lang` → portal cookie/contact/company → staff user → cookie → default.
- Customer/vendor documents use contact locale, then company locale, then default ([Locales::forDocument](../old/app/Support/Locales.php)).
- Translation JSON lives at `lang/fr.json`; translation support classes extract/translate chart/GIFI/mail/payment/report/statutory/tax copy.
- Company timezone drives all "today", fiscal year, due dates, schedules, and report generated-at timestamps. Default timezone depends on country + region.

### 9.3 Jurisdictional behavior

- **Country** (CA/US/GB) is immutable after company creation and drives default currency, timezone, terminology (cheque/check, postal/zip, province/state/nation), seeded chart/taxes/payment methods, and legal links.
- **Organization/legal structure** drives equity labels, nonprofit net assets, and which CRA return applies.
- **Canada:** GST/HST + provincial PST/RST/QST; payroll/CPP/EI/T4127; T4/T4A/RL-1/ROE; PD7A; workers comp; T2/T5013/T2125/T3010; GIFI; CCA; donation receipts.
- **United States:** USD, state sales tax modeled as tax codes, 1099-NEC tracking/summary, no payroll module.
- **United Kingdom:** GBP, VAT nine-box return, FRS 102 1A / FRS 105 statutory accounts, Companies House-style reports, Isle of Man VAT agency naming.
- **Sibling deployments** are optional cross-install links configured by region. Within one installation, the organization’s country controls ledger defaults and country-specific features. [App configuration](../old/config/app.php), [CreateCompany](../old/app/Actions/Companies/CreateCompany.php)

### 9.4 Runtime/deployment/tooling

- PHP 8.5, Laravel 13, Livewire 4, Flux 2, Alpine, Chart.js, Vite, Tailwind 4.
- MySQL 8.4 primary; tests default to MySQL in `phpunit.xml` but CI overrides to SQLite in-memory.
- Queue/session/cache default to database in Docker examples; S3 optional; local private storage by default.
- Docker: multi-stage PHP/Node build, FrankenPHP runtime, non-root user, `poppler-utils` for PDF bank statements, healthcheck `/up`.
- Container roles: `app`, `queue`, `scheduler`; app boot runs `app:upgrade` (unless `MIGRATE_ON_BOOT=false`), `storage:link`, Passport keys if missing, then config/route/view caches.
- Compose stack: app, queue, scheduler, MySQL, optional Mailpit/backup.
- CI: PHPUnit/Pest + JS tests, Pint, PHPStan/Larastan (baseline), Composer/npm audit, gitleaks, Semgrep, Docker build/publish.
- Local scripts: `composer dev`, `composer test`, `composer lint`, `npm test`, `npm run build`.

---

## 10. Cross-surface dependency map

These couplings matter for a migration because a change in one surface is observable in another:

- **Save actions + posters** are shared by Livewire, API, recurring jobs, inbox promotion, imports, and proof scenarios. Behavior must remain identical across all callers.
- **Reports** are rendered by Livewire pages, print controller, scheduled email, management packages, memorized-group ZIPs, portal statements, and MCP read tools. They share `ReportCalculator`/builders and `ReportCatalog` gating.
- **Document PDFs** are used by print routes, email attachments, portal downloads, and pay stubs/slips. They share renderers and company branding.
- **Contact roles** tie sales, purchases, payroll, membership, fundraising, portals, and attachments to one record.
- **Accounts/items/tax codes** are referenced by documents, journal lines, inventory, assets, payroll, and reports; deactivation and system flags change picker eligibility.
- **Company settings/feature flags** affect routes, sidebar, report catalog, API behavior, portal, MCP, AI, and storage.
- **Audit/security logs** are written by web, API, portal, MCP writes, admin actions, and console commands; attribution differs (user vs API key vs portal contact).
- **Edit locks** couple web pages, API writes, portal writes, list actions, and background derived writes (version bumps).
- **Backups** depend on the table registry, filesystem roles, encryption, audit-chain format, and report/attachment files.
- **Tax filing** freezes both the return snapshot and a posting lock over the agency period, affecting later invoices/bills/credit memos.
- **Reconciliation** freezes claimed journal lines, affecting voids/reposts and period close.
- **Payroll** couples employee contacts, time entries, accruals, GL liability accounts, remittances, year-end slips, and employee portal documents.

---

## 11. Coverage index A — first-party web routes

Generated from the route files at the baseline commit. Each row is `route name` — `METHOD /uri`. URIs are **full application paths**: tenant routes include `/{company}`, admin routes `/admin`, and portals `/pay/{company}` or `/my-pay/{company}`. See §12 for the generated API routes. The framework and package registrations appear at the end of this section.


### `companies` routes (6)

| Route | Method | URI | Handler |
|---|---|---|---|
| `companies.edit` | GET | `/settings/companies/{company}` | `pages::companies.edit` |
| `companies.index` | GET | `/settings/companies` | `pages::companies.index` |
| `companies.picker` | GET | `/companies` | `pages::companies.picker` |
| `companies.restore` | GET | `/companies/restore` | `pages::companies.restore` |
| `companies.setup` | GET | `/companies/new` | `pages::welcome.setup-wizard` |
| `companies.switch` | POST | `/companies/{company}/switch` | `SwitchCompanyController` |

### `dashboard` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `dashboard` | GET | `/{company}/dashboard` | `pages::dashboard.index` |

### `health` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `health.fx` | GET | `/health/fx` | `ExchangeRateHealthController` |

### `home` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `home` | GET | `/` | `HomeController` |

### `insights` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `insights.index` | GET | `/{company}/insights` | `pages::insights.index` |

### `invitations` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `invitations.accept` | GET | `/invitations/{invitation}/accept` | `pages::companies.accept-invitation` |

### `legal` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `legal.accept` | GET | `/legal/accept` | `pages::legal.accept` |
| `legal.edit` | GET | `/settings/legal` | `pages::settings.legal` |

### `support` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `support.index` | GET | `/support` | `pages::support.index` |
| `support.show` | GET | `/support/{ticket}` | `pages::support.show` |

### `verification` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `verification` | GET | `/verification` | `pages::verification.index` |
| `verification.download` | GET | `/verification/download/{test}` | `VerificationDownloadController` |

### `welcome` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `welcome.create-company` | GET | `/welcome` | `pages::welcome.setup-wizard` |

### `accounts` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `accounts.index` | GET | `/{company}/accounts` | `pages::accounts.index` |
| `accounts.template` | GET | `/{company}/accounts/template` | `ChartOfAccountsTemplateController` |

### `admin` routes (9)

| Route | Method | URI | Handler |
|---|---|---|---|
| `admin.companies` | GET | `/admin/companies` | `pages::admin.companies` |
| `admin.companies.show` | GET | `/admin/companies/{company}` | `pages::admin.company-show` |
| `admin.dashboard` | GET | `/admin` | `pages::admin.dashboard` |
| `admin.mail` | GET | `/admin/mail` | `pages::admin.mail` |
| `admin.security` | GET | `/admin/security` | `pages::admin.security` |
| `admin.settings` | GET | `/admin/settings` | `pages::admin.settings` |
| `admin.support` | GET | `/admin/support` | `pages::admin.support-tickets` |
| `admin.support.show` | GET | `/admin/support/{ticket}` | `pages::admin.support-ticket-show` |
| `admin.users` | GET | `/admin/users` | `pages::admin.users` |

### `appearance` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `appearance.edit` | GET | `/settings/appearance` | `pages::settings.appearance` |

### `assets` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `assets.create` | GET | `/{company}/assets/create` | `pages::assets.form` |
| `assets.edit` | GET | `/{company}/assets/{asset}/edit` | `pages::assets.form` |
| `assets.index` | GET | `/{company}/assets` | `pages::assets.index` |
| `assets.show` | GET | `/{company}/assets/{asset}` | `pages::assets.show` |

### `attachments` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `attachments.download` | GET | `/{company}/attachments/{attachment}/download` | closure (company/attachment checks, `AttachmentAccess`) |

### `banking` routes (6)

| Route | Method | URI | Handler |
|---|---|---|---|
| `banking.import` | GET | `/{company}/banking/import` | `pages::banking.import` |
| `banking.reconcile` | GET | `/{company}/banking/reconcile` | `pages::banking.reconcile` |
| `banking.reconciliations.show` | GET | `/{company}/banking/reconciliations/{reconciliation}` | `pages::banking.reconciliation-show` |
| `banking.register` | GET | `/{company}/banking/register` | `pages::banking.register` |
| `banking.review` | GET | `/{company}/banking/review` | `pages::banking.review` |
| `banking.rules` | GET | `/{company}/banking/rules` | `pages::banking.rules` |

### `bill-payments` routes (7)

| Route | Method | URI | Handler |
|---|---|---|---|
| `bill-payments.batch` | GET | `/{company}/bill-payments/batch` | `pages::bill-payments.batch` |
| `bill-payments.create` | GET | `/{company}/bill-payments/create` | `pages::bill-payments.form` |
| `bill-payments.edit` | GET | `/{company}/bill-payments/{payment}/edit` | `pages::bill-payments.form` |
| `bill-payments.index` | GET | `/{company}/bill-payments` | `pages::bill-payments.index` |
| `bill-payments.print` | GET | `/{company}/bill-payments/{payment}/print` | `PrintBillPaymentController` |
| `bill-payments.print-cheque` | GET | `/{company}/bill-payments/{payment}/print-cheque` | `PrintChequeController` |
| `bill-payments.show` | GET | `/{company}/bill-payments/{payment}` | `pages::bill-payments.show` |

### `bills` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `bills.create` | GET | `/{company}/bills/create` | `pages::bills.form` |
| `bills.edit` | GET | `/{company}/bills/{bill}/edit` | `pages::bills.form` |
| `bills.index` | GET | `/{company}/bills` | `pages::bills.index` |
| `bills.print` | GET | `/{company}/bills/{bill}/print` | `PrintBillController` |
| `bills.show` | GET | `/{company}/bills/{bill}` | `pages::bills.show` |

### `budgets` routes (3)

| Route | Method | URI | Handler |
|---|---|---|---|
| `budgets.create` | GET | `/{company}/budgets/create` | `pages::budgets.form` |
| `budgets.edit` | GET | `/{company}/budgets/{budget}/edit` | `pages::budgets.form` |
| `budgets.index` | GET | `/{company}/budgets` | `pages::budgets.index` |

### `cheques` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `cheques.create` | GET | `/{company}/cheques/create` | `pages::cheques.form` |
| `cheques.edit` | GET | `/{company}/cheques/{cheque}/edit` | `pages::cheques.form` |
| `cheques.index` | GET | `/{company}/cheques` | `pages::cheques.index` |
| `cheques.print` | GET | `/{company}/cheques/{cheque}/print` | `ChequesPrintChequeController` |
| `cheques.show` | GET | `/{company}/cheques/{cheque}` | `pages::cheques.show` |

### `credit-memos` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `credit-memos.create` | GET | `/{company}/credit-memos/create` | `pages::credit-memos.form` |
| `credit-memos.edit` | GET | `/{company}/credit-memos/{credit_memo}/edit` | `pages::credit-memos.form` |
| `credit-memos.index` | GET | `/{company}/credit-memos` | `pages::credit-memos.index` |
| `credit-memos.print` | GET | `/{company}/credit-memos/{credit_memo}/print` | `PrintCreditMemoController` |
| `credit-memos.show` | GET | `/{company}/credit-memos/{credit_memo}` | `pages::credit-memos.show` |

### `csp-report` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `csp-report` | POST | `/csp-report` | `CspReportController` |

### `customers` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `customers.index` | GET | `/{company}/customers` | `pages::customers.index` |
| `customers.statement` | GET | `/{company}/customers/{contact}/statement` | `pages::customers.statement` |
| `customers.statement.download` | GET | `/{company}/customers/{contact}/statement/download` | `CustomerStatementController::download` |
| `customers.statement.print` | GET | `/{company}/customers/{contact}/statement/print` | `CustomerStatementController::print` |

### `deposits` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `deposits.create` | GET | `/{company}/deposits/create` | `pages::deposits.form` |
| `deposits.edit` | GET | `/{company}/deposits/{deposit}/edit` | `pages::deposits.form` |
| `deposits.index` | GET | `/{company}/deposits` | `pages::deposits.index` |
| `deposits.show` | GET | `/{company}/deposits/{deposit}` | `pages::deposits.show` |

### `docs` routes (36)

| Route | Method | URI | Handler |
|---|---|---|---|
| `docs.accounting` | GET | `/docs/accounting` | `pages::docs.accounting` |
| `docs.api` | GET | `/docs/api` | `pages::docs.api` |
| `docs.banking` | GET | `/docs/banking` | `pages::docs.banking` |
| `docs.budgets` | GET | `/docs/budgets` | `pages::docs.budgets` |
| `docs.creating-a-company` | GET | `/docs/creating-a-company` | `pages::docs.creating-a-company` |
| `docs.customer-portal` | GET | `/docs/customer-portal` | `pages::docs.customer-portal` |
| `docs.customers` | GET | `/docs/customers` | `pages::docs.customers` |
| `docs.dashboard` | GET | `/docs/dashboard` | `pages::docs.dashboard` |
| `docs.documents` | GET | `/docs/documents` | `pages::docs.documents` |
| `docs.employee-portal` | GET | `/docs/employee-portal` | `pages::docs.employee-portal` |
| `docs.employees` | GET | `/docs/employees` | `pages::docs.employees` |
| `docs.estimates` | GET | `/docs/estimates` | `pages::docs.estimates` |
| `docs.fixed-assets` | GET | `/docs/fixed-assets` | `pages::docs.fixed-assets` |
| `docs.fundraising` | GET | `/docs/fundraising` | `pages::docs.fundraising` |
| `docs.getting-started` | GET | `/docs/getting-started` | `pages::docs.getting-started` |
| `docs.inbox` | GET | `/docs/inbox` | `pages::docs.inbox` |
| `docs.insights` | GET | `/docs/insights` | `pages::docs.insights` |
| `docs.inventory` | GET | `/docs/inventory` | `pages::docs.inventory` |
| `docs.languages` | GET | `/docs/languages` | `pages::docs.languages` |
| `docs.lists` | GET | `/docs/lists` | `pages::docs.lists` |
| `docs.members` | GET | `/docs/members` | `pages::docs.members` |
| `docs.migration` | GET | `/docs/migration` | `pages::docs.migration` |
| `docs.multi-currency` | GET | `/docs/multi-currency` | `pages::docs.multi-currency` |
| `docs.opening-balances` | GET | `/docs/opening-balances` | `pages::docs.opening-balances` |
| `docs.payroll` | GET | `/docs/payroll` | `pages::docs.payroll` |
| `docs.purchase-orders` | GET | `/docs/purchase-orders` | `pages::docs.purchase-orders` |
| `docs.recurring` | GET | `/docs/recurring` | `pages::docs.recurring` |
| `docs.reports` | GET | `/docs/reports` | `pages::docs.reports` |
| `docs.sales-orders` | GET | `/docs/sales-orders` | `pages::docs.sales-orders` |
| `docs.sales-receipts` | GET | `/docs/sales-receipts` | `pages::docs.sales-receipts` |
| `docs.self-hosting` | GET | `/docs/self-hosting` | `pages::docs.self-hosting` |
| `docs.settings` | GET | `/docs/settings` | `pages::docs.settings` |
| `docs.site-administration` | GET | `/docs/site-administration` | `pages::docs.site-administration` |
| `docs.tax-returns` | GET | `/docs/tax-returns` | `pages::docs.tax-returns` |
| `docs.united-kingdom` | GET | `/docs/united-kingdom` | `pages::docs.united-kingdom` |
| `docs.vendors` | GET | `/docs/vendors` | `pages::docs.vendors` |

### `documents` routes (3)

| Route | Method | URI | Handler |
|---|---|---|---|
| `documents.attached-index` | GET | `/{company}/documents/attached` | `pages::documents.attached-index` |
| `documents.index` | GET | `/{company}/documents` | `pages::documents.index` |
| `documents.show` | GET | `/{company}/documents/folders/{folder}` | `pages::documents.show` |

### `donation-receipts` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `donation-receipts.create` | GET | `/{company}/donation-receipts/create` | `pages::donation-receipts.form` |
| `donation-receipts.edit` | GET | `/{company}/donation-receipts/{donationReceipt}/edit` | `pages::donation-receipts.form` |
| `donation-receipts.index` | GET | `/{company}/donation-receipts` | `pages::donation-receipts.index` |
| `donation-receipts.print` | GET | `/{company}/donation-receipts/{donationReceipt}/print` | `PrintDonationReceiptController` |
| `donation-receipts.show` | GET | `/{company}/donation-receipts/{donationReceipt}` | `pages::donation-receipts.show` |

### `donations` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `donations.create` | GET | `/{company}/donations/create` | `pages::donations.form` |
| `donations.edit` | GET | `/{company}/donations/{donation}/edit` | `pages::donations.form` |
| `donations.index` | GET | `/{company}/donations` | `pages::donations.index` |
| `donations.show` | GET | `/{company}/donations/{donation}` | `pages::donations.show` |

### `employee-portal` routes (10)

| Route | Method | URI | Handler |
|---|---|---|---|
| `employee-portal.dashboard` | GET | `/my-pay/{company}` | `pages::employee-portal.dashboard` |
| `employee-portal.edit-info` | GET | `/my-pay/{company}/info` | `pages::employee-portal.edit-info` |
| `employee-portal.login` | GET | `/my-pay/{company}/login` | `pages::employee-portal.login` |
| `employee-portal.login.consume` | GET | `/my-pay/{company}/login/{token}` | `EmployeePortalSessionController::consume` |
| `employee-portal.logout` | POST | `/my-pay/{company}/logout` | `EmployeePortalSessionController::destroy` |
| `employee-portal.pay-stub.pdf` | GET | `/my-pay/{company}/pay-statements/{payRunLine}/pdf` | `EmployeePortalDocumentController::payStub` |
| `employee-portal.rl1.pdf` | GET | `/my-pay/{company}/rl1/{year}/pdf` | `EmployeePortalDocumentController::rl1` |
| `employee-portal.t4.pdf` | GET | `/my-pay/{company}/t4/{year}/pdf` | `EmployeePortalDocumentController::t4` |
| `employee-portal.time` | GET | `/my-pay/{company}/time` | `pages::employee-portal.time` |
| `employee-portal.time-off` | GET | `/my-pay/{company}/time-off` | `pages::employee-portal.time-off` |

### `employees` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `employees.index` | GET | `/{company}/employees` | `pages::employees.index` |

### `estimates` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `estimates.create` | GET | `/{company}/estimates/create` | `pages::estimates.form` |
| `estimates.edit` | GET | `/{company}/estimates/{estimate}/edit` | `pages::estimates.form` |
| `estimates.index` | GET | `/{company}/estimates` | `pages::estimates.index` |
| `estimates.print` | GET | `/{company}/estimates/{estimate}/print` | `PrintEstimateController` |
| `estimates.show` | GET | `/{company}/estimates/{estimate}` | `pages::estimates.show` |

### `expenses` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `expenses.create` | GET | `/{company}/expenses/create` | `pages::expenses.form` |
| `expenses.edit` | GET | `/{company}/expenses/{expense}/edit` | `pages::expenses.form` |
| `expenses.index` | GET | `/{company}/expenses` | `pages::expenses.index` |
| `expenses.show` | GET | `/{company}/expenses/{expense}` | `pages::expenses.show` |

### `grants` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `grants.create` | GET | `/{company}/grants/create` | `pages::grants.form` |
| `grants.edit` | GET | `/{company}/grants/{grant}/edit` | `pages::grants.form` |
| `grants.index` | GET | `/{company}/grants` | `pages::grants.index` |
| `grants.show` | GET | `/{company}/grants/{grant}` | `pages::grants.show` |

### `edit-locks` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `edit-locks.heartbeat` | POST | `/edit-locks/heartbeat` | `EditLockController::heartbeat` |
| `edit-locks.release` | POST | `/edit-locks/release` | `EditLockController::release` |

### `inbound-email` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `inbound-email.ingest` | POST | `/inbound-email/{token}` | `InboundEmailController` |

### `inbox` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `inbox.index` | GET | `/{company}/inbox` | `pages::inbox.index` |
| `inbox.show` | GET | `/{company}/inbox/{item}` | `pages::inbox.show` |

### `inbox-email` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `inbox-email.edit` | GET | `/settings/inbox-email` | `pages::settings.inbox-email` |

### `inventory` routes (3)

| Route | Method | URI | Handler |
|---|---|---|---|
| `inventory.adjustments.index` | GET | `/{company}/inventory/adjustments` | `pages::inventory.adjustments` |
| `inventory.index` | GET | `/{company}/inventory` | `pages::inventory.index` |
| `inventory.item-history` | GET | `/{company}/inventory/items/{item}` | `pages::inventory.item-history` |

### `invoice-templates` routes (3)

| Route | Method | URI | Handler |
|---|---|---|---|
| `invoice-templates.create` | GET | `/{company}/invoice-templates/create` | `pages::invoice-templates.form` |
| `invoice-templates.edit` | GET | `/{company}/invoice-templates/{invoiceTemplate}/edit` | `pages::invoice-templates.form` |
| `invoice-templates.index` | GET | `/{company}/invoice-templates` | `pages::invoice-templates.index` |

### `invoices` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `invoices.create` | GET | `/{company}/invoices/create` | `pages::invoices.form` |
| `invoices.edit` | GET | `/{company}/invoices/{invoice}/edit` | `pages::invoices.form` |
| `invoices.index` | GET | `/{company}/invoices` | `pages::invoices.index` |
| `invoices.print` | GET | `/{company}/invoices/{invoice}/print` | `PrintInvoiceController` |
| `invoices.show` | GET | `/{company}/invoices/{invoice}` | `pages::invoices.show` |

### `journal` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `journal.create` | GET | `/{company}/journal/create` | `pages::journal.form` |
| `journal.edit` | GET | `/{company}/journal/{entry}/edit` | `pages::journal.form` |
| `journal.index` | GET | `/{company}/journal` | `pages::journal.index` |
| `journal.show` | GET | `/{company}/journal/{entry}` | `pages::journal.show` |

### `journal-entry-templates` routes (3)

| Route | Method | URI | Handler |
|---|---|---|---|
| `journal-entry-templates.create` | GET | `/{company}/journal-entry-templates/create` | `pages::journal-entry-templates.form` |
| `journal-entry-templates.edit` | GET | `/{company}/journal-entry-templates/{journalEntryTemplate}/edit` | `pages::journal-entry-templates.form` |
| `journal-entry-templates.index` | GET | `/{company}/journal-entry-templates` | `pages::journal-entry-templates.index` |

### `lists` routes (14)

| Route | Method | URI | Handler |
|---|---|---|---|
| `lists.asset-categories` | GET | `/{company}/settings/lists/asset-categories` | `pages::settings.lists.asset-categories` |
| `lists.classifications` | GET | `/{company}/settings/lists/classifications` | `pages::settings.lists.classifications` |
| `lists.form-styles` | GET | `/{company}/settings/lists/form-styles` | `pages::settings.lists.form-styles` |
| `lists.funds` | GET | `/{company}/settings/lists/funds` | `pages::settings.lists.funds` |
| `lists.index` | GET | `/{company}/settings/lists` | `pages::settings.lists.index` |
| `lists.item-categories` | GET | `/{company}/settings/lists/item-categories` | `pages::settings.lists.item-categories` |
| `lists.items` | GET | `/{company}/settings/lists/items` | `pages::settings.lists.items` |
| `lists.locations` | GET | `/{company}/settings/lists/locations` | `pages::settings.lists.locations` |
| `lists.membership-levels` | GET | `/{company}/settings/lists/membership-levels` | `pages::settings.lists.membership-levels` |
| `lists.other-names` | GET | `/{company}/settings/lists/other-names` | `pages::settings.lists.other-names` |
| `lists.payment-methods` | GET | `/{company}/settings/lists/payment-methods` | `pages::settings.lists.payment-methods` |
| `lists.payment-terms` | GET | `/{company}/settings/lists/payment-terms` | `pages::settings.lists.payment-terms` |
| `lists.tax-codes` | GET | `/{company}/settings/lists/tax-codes` | `pages::settings.lists.tax-codes` |
| `lists.template` | GET | `/{company}/settings/lists/{list}/template` | `ListImportTemplateController` |

### `members` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `members.create` | GET | `/{company}/members/create` | `pages::members.form` |
| `members.edit` | GET | `/{company}/members/{member}/edit` | `pages::members.form` |
| `members.index` | GET | `/{company}/members` | `pages::members.index` |
| `members.show` | GET | `/{company}/members/{member}` | `pages::members.show` |

### `migration` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `migration.import` | GET | `/{company}/import-from-quickbooks` | `pages::migration.import` |
| `migration.template` | GET | `/{company}/import-from-quickbooks/templates/{step}` | `MigrationTemplateController` |

### `navigation` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `navigation.edit` | GET | `/settings/navigation` | `pages::settings.navigation` |

### `opening-balances` routes (7)

| Route | Method | URI | Handler |
|---|---|---|---|
| `opening-balances.cheques` | GET | `/{company}/opening-balances/cheques` | `pages::opening-balances.cheques` |
| `opening-balances.deposits` | GET | `/{company}/opening-balances/deposits` | `pages::opening-balances.deposits` |
| `opening-balances.index` | GET | `/{company}/opening-balances` | `pages::opening-balances.index` |
| `opening-balances.payables` | GET | `/{company}/opening-balances/payables` | `pages::opening-balances.payables` |
| `opening-balances.receivables` | GET | `/{company}/opening-balances/receivables` | `pages::opening-balances.receivables` |
| `opening-balances.template` | GET | `/{company}/opening-balances/templates/{step}` | `OpeningBalanceTemplateController` |
| `opening-balances.trial-balance` | GET | `/{company}/opening-balances/trial-balance` | `pages::opening-balances.trial-balance` |

### `pay-runs` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `pay-runs.create` | GET | `/{company}/pay-runs/create` | `pages::payroll.pay-runs.form` |
| `pay-runs.edit` | GET | `/{company}/pay-runs/{payRun}/edit` | `pages::payroll.pay-runs.form` |
| `pay-runs.index` | GET | `/{company}/pay-runs` | `pages::payroll.pay-runs.index` |
| `pay-runs.show` | GET | `/{company}/pay-runs/{payRun}` | `pages::payroll.pay-runs.show` |

### `payroll` routes (15)

| Route | Method | URI | Handler |
|---|---|---|---|
| `payroll.employees.index` | GET | `/{company}/payroll/employees` | `pages::payroll.employees.index` |
| `payroll.employees.setup` | GET | `/{company}/payroll/employees/{contact}/setup` | `pages::payroll.employees.form` |
| `payroll.index` | GET | `/{company}/payroll` | `pages::payroll.index` |
| `payroll.pay-stub.preview` | GET | `/{company}/pay-runs/lines/{payRunLine}/stub` | `PrintPayStubController` |
| `payroll.reports.pd7a` | GET | `/{company}/payroll/reports/pd7a` | `pages::payroll.reports.pd7a` |
| `payroll.reports.register` | GET | `/{company}/payroll/reports/register` | `pages::payroll.reports.register` |
| `payroll.reports.remittances` | GET | `/{company}/payroll/reports/remittances` | `pages::payroll.reports.remittances` |
| `payroll.reports.revenu-quebec` | GET | `/{company}/payroll/reports/revenu-quebec` | `pages::payroll.reports.revenu-quebec` |
| `payroll.reports.rl1` | GET | `/{company}/payroll/reports/rl1` | `pages::payroll.reports.rl1` |
| `payroll.reports.roe` | GET | `/{company}/payroll/reports/roe` | `pages::payroll.reports.roe` |
| `payroll.reports.t4` | GET | `/{company}/payroll/reports/t4` | `pages::payroll.reports.t4` |
| `payroll.reports.t4a` | GET | `/{company}/payroll/reports/t4a` | `pages::payroll.reports.t4a` |
| `payroll.reports.verification` | GET | `/{company}/payroll/reports/verification` | `pages::payroll.reports.verification` |
| `payroll.reports.workers-comp` | GET | `/{company}/payroll/reports/workers-comp` | `pages::payroll.reports.workers-comp` |
| `payroll.staff-calendar` | GET | `/{company}/payroll/staff-calendar` | `pages::payroll.staff-calendar` |

### `payroll-cheques` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `payroll-cheques.print` | GET | `/{company}/payroll-cheques/{payrollCheque}/print` | `PrintPayrollChequeController` |

### `payroll-schedules` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `payroll-schedules.index` | GET | `/{company}/payroll-schedules` | `pages::payroll.schedules.index` |

### `portal` routes (9)

| Route | Method | URI | Handler |
|---|---|---|---|
| `portal.dashboard` | GET | `/pay/{company}` | `pages::portal.dashboard` |
| `portal.invoices.pdf` | GET | `/pay/{company}/invoices/{invoice}/pdf` | `PortalDocumentController::invoice` |
| `portal.invoices.show` | GET | `/pay/{company}/invoices/{invoice}` | `pages::portal.invoice` |
| `portal.login` | GET | `/pay/{company}/login` | `pages::portal.login` |
| `portal.login.consume` | GET | `/pay/{company}/login/{token}` | `PortalSessionController::consume` |
| `portal.logout` | POST | `/pay/{company}/logout` | `PortalSessionController::destroy` |
| `portal.pay` | GET | `/pay/{company}/pay` | `pages::portal.pay` |
| `portal.statement` | GET | `/pay/{company}/statement` | `pages::portal.statement` |
| `portal.statement.pdf` | GET | `/pay/{company}/statement/pdf` | `PortalDocumentController::statement` |

### `profile` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `profile.edit` | GET | `/settings/profile` | `pages::settings.profile` |

### `purchase-orders` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `purchase-orders.create` | GET | `/{company}/purchase-orders/create` | `pages::purchase-orders.form` |
| `purchase-orders.edit` | GET | `/{company}/purchase-orders/{purchaseOrder}/edit` | `pages::purchase-orders.form` |
| `purchase-orders.index` | GET | `/{company}/purchase-orders` | `pages::purchase-orders.index` |
| `purchase-orders.print` | GET | `/{company}/purchase-orders/{purchaseOrder}/print` | `PrintPurchaseOrderController` |
| `purchase-orders.show` | GET | `/{company}/purchase-orders/{purchaseOrder}` | `pages::purchase-orders.show` |

### `receipts` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `receipts.create` | GET | `/{company}/receipts/create` | `pages::receipts.form` |
| `receipts.edit` | GET | `/{company}/receipts/{receipt}/edit` | `pages::receipts.form` |
| `receipts.index` | GET | `/{company}/receipts` | `pages::receipts.index` |
| `receipts.print` | GET | `/{company}/receipts/{receipt}/print` | `PrintReceiptController` |
| `receipts.show` | GET | `/{company}/receipts/{receipt}` | `pages::receipts.show` |

### `recurring` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `recurring.create` | GET | `/{company}/recurring/create` | `pages::recurring.form` |
| `recurring.edit` | GET | `/{company}/recurring/{recurring}/edit` | `pages::recurring.form` |
| `recurring.index` | GET | `/{company}/recurring` | `pages::recurring.index` |
| `recurring.show` | GET | `/{company}/recurring/{recurring}` | `pages::recurring.show` |

### `recurring-journal` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `recurring-journal.create` | GET | `/{company}/recurring-journal/create` | `pages::recurring-journal.form` |
| `recurring-journal.edit` | GET | `/{company}/recurring-journal/{recurring}/edit` | `pages::recurring-journal.form` |
| `recurring-journal.index` | GET | `/{company}/recurring-journal` | `pages::recurring-journal.index` |
| `recurring-journal.show` | GET | `/{company}/recurring-journal/{recurring}` | `pages::recurring-journal.show` |

### `reimbursements` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `reimbursements.create` | GET | `/{company}/reimbursements/create` | `pages::reimbursements.form` |
| `reimbursements.edit` | GET | `/{company}/reimbursements/{bill}/edit` | `pages::reimbursements.form` |
| `reimbursements.index` | GET | `/{company}/reimbursements` | `pages::reimbursements.index` |
| `reimbursements.print` | GET | `/{company}/reimbursements/{bill}/print` | `PrintBillController` |
| `reimbursements.show` | GET | `/{company}/reimbursements/{bill}` | `pages::reimbursements.show` |

### `reminders` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `reminders.index` | GET | `/{company}/reminders` | `pages::reminders.index` |

### `report-groups` routes (9)

| Route | Method | URI | Handler |
|---|---|---|---|
| `report-groups.balance-sheet` | GET | `/report-groups/{reportGroup}/balance-sheet` | `pages::report-groups.balance-sheet` |
| `report-groups.balance-sheet.sections` | GET | `/report-groups/{reportGroup}/balance-sheet/sections` | `pages::report-groups.balance-sheet-sections` |
| `report-groups.cash-flow` | GET | `/report-groups/{reportGroup}/cash-flow` | `pages::report-groups.cash-flow` |
| `report-groups.cash-flow.sections` | GET | `/report-groups/{reportGroup}/cash-flow/sections` | `pages::report-groups.cash-flow-sections` |
| `report-groups.edit` | GET | `/settings/report-groups/{reportGroup}/edit` | `pages::report-groups.edit` |
| `report-groups.income-statement` | GET | `/report-groups/{reportGroup}/income-statement` | `pages::report-groups.income-statement` |
| `report-groups.income-statement.sections` | GET | `/report-groups/{reportGroup}/income-statement/sections` | `pages::report-groups.income-statement-sections` |
| `report-groups.index` | GET | `/settings/report-groups` | `pages::report-groups.index` |
| `report-groups.trial-balance` | GET | `/report-groups/{reportGroup}/trial-balance` | `pages::report-groups.trial-balance` |

### `reports` routes (57)

| Route | Method | URI | Handler |
|---|---|---|---|
| `reports.account-list` | GET | `/{company}/reports/account-list` | `pages::reports.account-list` |
| `reports.ap-aging` | GET | `/{company}/reports/ap-aging` | `pages::reports.ap-aging` |
| `reports.ar-aging` | GET | `/{company}/reports/ar-aging` | `pages::reports.ar-aging` |
| `reports.audit-log` | GET | `/{company}/reports/audit-log` | `pages::reports.audit-log` |
| `reports.balance-sheet` | GET | `/{company}/reports/balance-sheet` | `pages::reports.balance-sheet` |
| `reports.balance-sheet.sections` | GET | `/{company}/reports/balance-sheet/sections` | `pages::reports.balance-sheet-sections` |
| `reports.budget-overview` | GET | `/{company}/reports/budget-overview` | `pages::reports.budget-overview` |
| `reports.budget-vs-actual` | GET | `/{company}/reports/budget-vs-actual` | `pages::reports.budget-vs-actual` |
| `reports.budget-vs-actual-by-month` | GET | `/{company}/reports/budget-vs-actual-by-month` | `pages::reports.budget-vs-actual-by-month` |
| `reports.cash-flow` | GET | `/{company}/reports/cash-flow` | `pages::reports.cash-flow` |
| `reports.cash-flow-forecast` | GET | `/{company}/reports/cash-flow-forecast` | `pages::reports.cash-flow-forecast` |
| `reports.cash-flow.sections` | GET | `/{company}/reports/cash-flow/sections` | `pages::reports.cash-flow-sections` |
| `reports.cash-on-hand` | GET | `/{company}/reports/cash-on-hand` | `pages::reports.cash-on-hand` |
| `reports.contact-statement` | GET | `/{company}/reports/contact-statement/{contact}` | `pages::reports.contact-statement` |
| `reports.customer-contact-list` | GET | `/{company}/reports/customer-contact-list` | `pages::reports.customer-contact-list` |
| `reports.donations-by-donor` | GET | `/{company}/reports/donations-by-donor` | `pages::reports.donations-by-donor` |
| `reports.donations-by-fund` | GET | `/{company}/reports/donations-by-fund` | `pages::reports.donations-by-fund` |
| `reports.form-1099` | GET | `/{company}/reports/1099-summary` | `pages::reports.form-1099` |
| `reports.general-ledger` | GET | `/{company}/reports/general-ledger` | `pages::reports.general-ledger` |
| `reports.gifi` | GET | `/{company}/reports/gifi` | `pages::reports.gifi` |
| `reports.grants-summary` | GET | `/{company}/reports/grants-summary` | `pages::reports.grants-summary` |
| `reports.income-statement` | GET | `/{company}/reports/income-statement` | `pages::reports.income-statement` |
| `reports.income-statement.sections` | GET | `/{company}/reports/income-statement/sections` | `pages::reports.income-statement-sections` |
| `reports.index` | GET | `/{company}/reports` | `pages::reports.index` |
| `reports.inventory-stock-status` | GET | `/{company}/reports/inventory-stock-status` | `pages::reports.inventory-stock-status` |
| `reports.inventory-valuation` | GET | `/{company}/reports/inventory-valuation` | `pages::reports.inventory-valuation` |
| `reports.management` | GET | `/{company}/reports/management` | `pages::reports.management` |
| `reports.membership-revenue-by-level` | GET | `/{company}/reports/membership-revenue-by-level` | `pages::reports.membership-revenue-by-level` |
| `reports.membership-roster` | GET | `/{company}/reports/membership-roster` | `pages::reports.membership-roster` |
| `reports.memorized` | GET | `/{company}/reports/memorized` | `pages::reports.memorized` |
| `reports.open-bills` | GET | `/{company}/reports/open-bills` | `pages::reports.open-bills` |
| `reports.open-invoices` | GET | `/{company}/reports/open-invoices` | `pages::reports.open-invoices` |
| `reports.open-purchase-orders` | GET | `/{company}/reports/open-purchase-orders` | `pages::reports.open-purchase-orders` |
| `reports.print` | GET | `/{company}/reports/print/{reportKey}` | `PrintReportController` |
| `reports.profit-insights` | GET | `/{company}/reports/profit-insights` | `pages::reports.profit-insights` |
| `reports.purchases-by-item` | GET | `/{company}/reports/purchases-by-item` | `pages::reports.purchases-by-item` |
| `reports.purchases-by-vendor` | GET | `/{company}/reports/purchases-by-vendor` | `pages::reports.purchases-by-vendor` |
| `reports.sales-by-customer` | GET | `/{company}/reports/sales-by-customer` | `pages::reports.sales-by-customer` |
| `reports.sales-by-customer-detail` | GET | `/{company}/reports/sales-by-customer-detail` | `pages::reports.sales-by-customer-detail` |
| `reports.sales-by-item` | GET | `/{company}/reports/sales-by-item` | `pages::reports.sales-by-item` |
| `reports.sales-by-rep` | GET | `/{company}/reports/sales-by-rep` | `pages::reports.sales-by-rep` |
| `reports.sales-by-rep-detail` | GET | `/{company}/reports/sales-by-rep/{rep}` | `pages::reports.sales-by-rep-detail` |
| `reports.sales-tax` | GET | `/{company}/reports/sales-tax` | `pages::reports.sales-tax` |
| `reports.statement-of-changes-in-net-assets` | GET | `/{company}/reports/statement-of-changes-in-net-assets` | `pages::reports.statement-of-changes-in-net-assets` |
| `reports.statement-of-financial-position` | GET | `/{company}/reports/statement-of-financial-position` | `pages::reports.statement-of-financial-position` |
| `reports.statement-of-operations` | GET | `/{company}/reports/statement-of-operations` | `pages::reports.statement-of-operations` |
| `reports.statutory-accounts` | GET | `/{company}/reports/statutory-accounts` | `pages::reports.statutory-accounts` |
| `reports.statutory-accounts.pdf` | GET | `/{company}/reports/statutory-accounts/pdf` | `StatutoryAccountsPdfController` |
| `reports.t2125` | GET | `/{company}/reports/t2125` | `pages::reports.t2125` |
| `reports.t3010` | GET | `/{company}/reports/t3010` | `pages::reports.t3010` |
| `reports.t5013` | GET | `/{company}/reports/t5013` | `pages::reports.t5013` |
| `reports.transactions` | GET | `/{company}/reports/transactions` | `pages::reports.transactions` |
| `reports.trial-balance` | GET | `/{company}/reports/trial-balance` | `pages::reports.trial-balance` |
| `reports.unattributed-ar` | GET | `/{company}/reports/unattributed-ar` | `pages::reports.unattributed-ar` |
| `reports.vat-return` | GET | `/{company}/reports/vat-return` | `pages::reports.vat-return` |
| `reports.vendor-activity` | GET | `/{company}/reports/vendor-activity` | `pages::reports.vendor-activity` |
| `reports.vendor-contact-list` | GET | `/{company}/reports/vendor-contact-list` | `pages::reports.vendor-contact-list` |

### `sales-orders` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `sales-orders.create` | GET | `/{company}/sales-orders/create` | `pages::sales-orders.form` |
| `sales-orders.edit` | GET | `/{company}/sales-orders/{salesOrder}/edit` | `pages::sales-orders.form` |
| `sales-orders.index` | GET | `/{company}/sales-orders` | `pages::sales-orders.index` |
| `sales-orders.print` | GET | `/{company}/sales-orders/{salesOrder}/print` | `PrintSalesOrderController` |
| `sales-orders.show` | GET | `/{company}/sales-orders/{salesOrder}` | `pages::sales-orders.show` |

### `sales-receipts` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `sales-receipts.create` | GET | `/{company}/sales-receipts/create` | `pages::sales-receipts.form` |
| `sales-receipts.edit` | GET | `/{company}/sales-receipts/{receipt}/edit` | `pages::sales-receipts.form` |
| `sales-receipts.index` | GET | `/{company}/sales-receipts` | `pages::sales-receipts.index` |
| `sales-receipts.print` | GET | `/{company}/sales-receipts/{receipt}/print` | `PrintSalesReceiptController` |
| `sales-receipts.show` | GET | `/{company}/sales-receipts/{receipt}` | `pages::sales-receipts.show` |

### `security` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `security.edit` | GET | `/settings/security` | `pages::settings.security` |

### `settings` routes (9)

| Route | Method | URI | Handler |
|---|---|---|---|
| `settings.backup-and-export` | GET | `/{company}/settings/backup-and-export` | `pages::settings.backup-and-export` |
| `settings.backup.download` | GET | `/{company}/settings/backup-and-export/{backup}/download` | `CompanyBackupDownloadController` |
| `settings.currencies` | GET | `/{company}/settings/currencies` | `pages::settings.currencies` |
| `settings.inventory` | GET | `/{company}/settings/inventory` | `pages::settings.inventory` |
| `settings.invoices` | GET | `/{company}/settings/invoices` | `pages::settings.invoices` |
| `settings.payroll` | GET | `/{company}/settings/payroll` | `pages::settings.payroll` |
| `settings.stripe.connect` | GET | `/{company}/settings/stripe/connect` | `ConnectController::redirect` |
| `settings.stripe.disconnect` | DELETE | `/{company}/settings/stripe/disconnect` | `ConnectController::disconnect` |
| `settings.tax-and-filing` | GET | `/{company}/settings/tax-and-filing` | `pages::settings.tax-and-filing` |

### `stripe` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `stripe.connect.callback` | GET | `/stripe/connect/callback` | `ConnectController::callback` |
| `stripe.webhook` | POST | `/stripe/webhook` | `StripeWebhookController` |

### `tax-returns` routes (6)

| Route | Method | URI | Handler |
|---|---|---|---|
| `tax-returns.create` | GET | `/{company}/tax-returns/create` | `pages::tax-returns.form` |
| `tax-returns.edit` | GET | `/{company}/tax-returns/{tax_return}/edit` | `pages::tax-returns.form` |
| `tax-returns.index` | GET | `/{company}/tax-returns` | `pages::tax-returns.index` |
| `tax-returns.payments.create` | GET | `/{company}/tax-returns/{tax_return}/payments/create` | `pages::tax-returns.payment-form` |
| `tax-returns.payments.show` | GET | `/{company}/tax-returns/{tax_return}/payments/{payment}` | `pages::tax-returns.payment-show` |
| `tax-returns.show` | GET | `/{company}/tax-returns/{tax_return}` | `pages::tax-returns.show` |

### `time-entries` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `time-entries.index` | GET | `/{company}/time-entries` | `pages::payroll.time-entries.index` |

### `time-off-policies` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `time-off-policies.index` | GET | `/{company}/time-off-policies` | `pages::payroll.time-off-policies.index` |

### `time-off-requests` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `time-off-requests.index` | GET | `/{company}/time-off-requests` | `pages::payroll.time-off-requests.index` |

### `transfers` routes (4)

| Route | Method | URI | Handler |
|---|---|---|---|
| `transfers.create` | GET | `/{company}/transfers/create` | `pages::transfers.form` |
| `transfers.edit` | GET | `/{company}/transfers/{transfer}/edit` | `pages::transfers.form` |
| `transfers.index` | GET | `/{company}/transfers` | `pages::transfers.index` |
| `transfers.show` | GET | `/{company}/transfers/{transfer}` | `pages::transfers.show` |

### `two-factor` routes (2)

| Route | Method | URI | Handler |
|---|---|---|---|
| `two-factor.reconfirm` | GET | `/two-factor-confirm` | `TwoFactorConfirmationController::show` |
| `two-factor.reconfirm.store` | POST | `/two-factor-confirm` | `TwoFactorConfirmationController::store` |

### `vendor-credits` routes (5)

| Route | Method | URI | Handler |
|---|---|---|---|
| `vendor-credits.create` | GET | `/{company}/vendor-credits/create` | `pages::vendor-credits.form` |
| `vendor-credits.edit` | GET | `/{company}/vendor-credits/{vendor_credit}/edit` | `pages::vendor-credits.form` |
| `vendor-credits.index` | GET | `/{company}/vendor-credits` | `pages::vendor-credits.index` |
| `vendor-credits.print` | GET | `/{company}/vendor-credits/{vendor_credit}/print` | `PrintVendorCreditController` |
| `vendor-credits.show` | GET | `/{company}/vendor-credits/{vendor_credit}` | `pages::vendor-credits.show` |

### `vendors` routes (1)

| Route | Method | URI | Handler |
|---|---|---|---|
| `vendors.index` | GET | `/{company}/vendors` | `pages::vendors.index` |

### Framework and package registrations

These 79 registrations complete the runtime route index. The table shows the methods registered by Laravel, including implicit HEAD. The Livewire prefix uses `{asset-hash}` because it is generated by the package. The authenticated `/docs` and `/settings` redirects lead to `/docs/getting-started` and `/settings/profile` respectively. The `/up` route serves the framework health check.

#### Redirects and health (3)

| Methods | URI | Route name |
|---|---|---|
| GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS, QUERY | `/docs` | — |
| GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS, QUERY | `/settings` | — |
| GET, HEAD | `/up` | — |

#### Fortify and passkeys (31)

| Methods | URI | Route name |
|---|---|---|
| POST | `/email/verification-notification` | `verification.send` |
| GET, HEAD | `/email/verify` | `verification.notice` |
| GET, HEAD | `/email/verify/{id}/{hash}` | `verification.verify` |
| GET, HEAD | `/forgot-password` | `password.request` |
| POST | `/forgot-password` | `password.email` |
| GET, HEAD | `/login` | `login` |
| POST | `/login` | `login.store` |
| POST | `/logout` | `logout` |
| POST | `/passkeys/confirm` | `passkey.confirm` |
| GET, HEAD | `/passkeys/confirm/options` | `passkey.confirm-options` |
| POST | `/passkeys/login` | `passkey.login` |
| GET, HEAD | `/passkeys/login/options` | `passkey.login-options` |
| GET, HEAD | `/register` | `register` |
| POST | `/register` | `register.store` |
| POST | `/reset-password` | `password.update` |
| GET, HEAD | `/reset-password/{token}` | `password.reset` |
| GET, HEAD | `/two-factor-challenge` | `two-factor.login` |
| POST | `/two-factor-challenge` | `two-factor.login.store` |
| GET, HEAD | `/user/confirm-password` | `password.confirm` |
| POST | `/user/confirm-password` | `password.confirm.store` |
| GET, HEAD | `/user/confirmed-password-status` | `password.confirmation` |
| POST | `/user/confirmed-two-factor-authentication` | `two-factor.confirm` |
| POST | `/user/passkeys` | `passkey.store` |
| GET, HEAD | `/user/passkeys/options` | `passkey.registration-options` |
| DELETE | `/user/passkeys/{passkey}` | `passkey.destroy` |
| POST | `/user/two-factor-authentication` | `two-factor.enable` |
| DELETE | `/user/two-factor-authentication` | `two-factor.disable` |
| GET, HEAD | `/user/two-factor-qr-code` | `two-factor.qr-code` |
| GET, HEAD | `/user/two-factor-recovery-codes` | `two-factor.recovery-codes` |
| POST | `/user/two-factor-recovery-codes` | `two-factor.regenerate-recovery-codes` |
| GET, HEAD | `/user/two-factor-secret-key` | `two-factor.secret-key` |

#### MCP and Passport (27)

| Methods | URI | Route name |
|---|---|---|
| GET, HEAD | `/.well-known/oauth-authorization-server` | `mcp.oauth.authorization-server` |
| GET, HEAD | `/.well-known/oauth-authorization-server/{path}` | `mcp.oauth.authorization-server.nested` |
| GET, HEAD | `/.well-known/oauth-protected-resource` | `mcp.oauth.protected-resource` |
| GET, HEAD | `/.well-known/oauth-protected-resource/{path}` | `mcp.oauth.protected-resource.nested` |
| GET, HEAD | `/mcp/business` | — |
| DELETE | `/mcp/business` | — |
| POST | `/mcp/business` | — |
| GET, HEAD | `/mcp/business-actions` | — |
| DELETE | `/mcp/business-actions` | — |
| POST | `/mcp/business-actions` | — |
| GET, HEAD | `/mcp/business-actions/{company}` | — |
| DELETE | `/mcp/business-actions/{company}` | — |
| POST | `/mcp/business-actions/{company}` | — |
| GET, HEAD | `/mcp/business/{company}` | — |
| DELETE | `/mcp/business/{company}` | — |
| POST | `/mcp/business/{company}` | — |
| GET, HEAD | `/oauth/authorize` | `passport.authorizations.authorize` |
| POST | `/oauth/authorize` | `passport.authorizations.approve` |
| DELETE | `/oauth/authorize` | `passport.authorizations.deny` |
| GET, HEAD | `/oauth/device` | `passport.device` |
| GET, HEAD | `/oauth/device/authorize` | `passport.device.authorizations.authorize` |
| POST | `/oauth/device/authorize` | `passport.device.authorizations.approve` |
| DELETE | `/oauth/device/authorize` | `passport.device.authorizations.deny` |
| POST | `/oauth/device/code` | `passport.device.code` |
| POST | `/oauth/register` | `mcp.oauth.register` |
| POST | `/oauth/token` | `passport.token` |
| POST | `/oauth/token/refresh` | `passport.token.refresh` |

#### Livewire and Flux (18)

| Methods | URI | Route name |
|---|---|---|
| GET, HEAD | `/flux/editor.css` | — |
| GET, HEAD | `/flux/editor.js` | — |
| GET, HEAD | `/flux/editor.min.js` | — |
| GET, HEAD | `/flux/flags/{country}` | `__flux.flag` |
| GET, HEAD | `/flux/flux.js` | — |
| GET, HEAD | `/flux/flux.min.js` | — |
| GET, HEAD | `/flux/phone-utils.js` | — |
| GET, HEAD | `/flux/phone.js` | — |
| GET, HEAD | `/flux/phone.min.js` | — |
| GET, HEAD | `/livewire-{asset-hash}/css/{component}.css` | — |
| GET, HEAD | `/livewire-{asset-hash}/css/{component}.global.css` | — |
| GET, HEAD | `/livewire-{asset-hash}/js/{component}.js` | — |
| GET, HEAD | `/livewire-{asset-hash}/livewire.csp.min.js.map` | — |
| GET, HEAD | `/livewire-{asset-hash}/livewire.min.js` | — |
| GET, HEAD | `/livewire-{asset-hash}/livewire.min.js.map` | — |
| GET, HEAD | `/livewire-{asset-hash}/preview-file/{filename}` | `livewire.preview-file` |
| POST | `/livewire-{asset-hash}/update` | `default-livewire.update` |
| POST | `/livewire-{asset-hash}/upload-file` | `livewire.upload-file` |

---

## 12. Coverage index B — REST API v1

All paths are under `/api/v1`. The public `GET /api/v1/openapi.json` is not a resource operation. Standard operations are `GET /{resource}`, `GET /{resource}/{param}`, `POST /{resource}`, `PATCH|PUT /{resource}/{param}`, `DELETE /{resource}/{param}`. The parameter name is shown because it is the route-model binding key; contact resources share `{contact}`.

| Resource | Domain | Param | Extra actions | Notes |
|---|---|---|---|---|
| `customers` | sales | `contact` | — | Role-filtered contacts (`is_customer`). |
| `sales-orders` | sales | `salesOrder` | `fulfill`, `cancel` | Fulfill creates invoice; cancel terminal. |
| `invoices` | sales | `invoice` | `post`, `refund` | Create posts by default; refund is by card. |
| `receipts` | sales | `receipt` | `post` | Applications to posted invoices. |
| `credit-memos` | sales | `creditMemo` | `post`, `refund` | The API records a card refund as a negative customer receipt. |
| `vendors` | purchases | `contact` | — | Role-filtered contacts (`is_vendor`). |
| `employees` | purchases | `contact` | — | Role-filtered contacts (`is_employee`). |
| `bills` | purchases | `bill` | `post` | Vendor or reimbursement bill. |
| `bill-payments` | purchases | `billPayment` | `post` | Applications to posted bills. |
| `cheques` | banking | `cheque` | `post` | Direct-expense cheque; AR/AP lines need contact. |
| `deposits` | banking | `deposit` | `post` | Negative lines allowed. |
| `transfers` | banking | `transfer` | `post` | Cross-currency supported. |
| `bank-reconciliations` | banking | `bankReconciliation` | `complete` | No edit-lock 423. |
| `accounts` | accounting | `account` | — | Chart of accounts. |
| `journal-entries` | accounting | `journalEntry` | `post` | Draft/posted/void. |
| `items` | inventory | `item` | — | Item catalogue. |
| `stock-adjustments` | inventory | `stockAdjustment` | `post` | No edit-lock 423. |
| `tax-codes` | tax | `taxCode` | — | Sales/purchase tax codes. |
| `tax-agencies` | tax | `taxAgency` | — | Agency + payable account. |
| `tax-returns` | tax | `taxReturn` | `file`, `void` | Filing can require accepted difference. |
| `tax-return-payments` | tax | `taxReturnPayment` | `post` | No edit-lock 423. |
| `assets` | accounting | `asset` | — | Fixed assets. |
| `asset-categories` | accounting | `assetCategory` | — | Depreciation/CCA defaults. |
| `payment-terms` | settings | `paymentTerm` | — | Per-company terms. |
| `payment-methods` | settings | `paymentMethod` | — | Per-company methods. |

Route-name pattern: every standard operation is `api.v1.{resource}.{index|show|store|update|destroy}`; every extra action is `api.v1.{resource}.{action}` (for example `api.v1.invoices.post`, `api.v1.tax-returns.file`). The table covers every resource and lifecycle action. The OpenAPI document describes request and response schemas.

Coverage arithmetic: **25 resources × 5 standard operations = 125**, plus **18 named lifecycle actions = 143 protected routes**, plus the public spec route = **144 `/api/v1` routes**. The runtime registered 168 resource method/path pairs excluding implicit HEAD, counting PUT and PATCH separately. The spec lists 143 operations. All paths and operations match after applying the PUT-to-PATCH normalization used by the [OpenAPI parity test](../old/tests/Feature/Api/V1/OpenApiSpecTest.php).

Supporting API implementation:

- Shared base: [ApiController](../old/app/Http/Controllers/Api/V1/ApiController.php) — transaction wrapper, draft opt-out, safe exception mapping.
- List behavior: [AppliesApiListFilters](../old/app/Http/Concerns/AppliesApiListFilters.php).
- Request validation: [app/Http/Requests/Api/V1](../old/app/Http/Requests/Api/V1) with company-scoped `exists` rules and line-level invariants (`InvoiceLineRules`, `CreditMemoLineRules`, `ControlAccountLineRules`).
- Response shape: [app/Http/Resources/Api/V1](../old/app/Http/Resources/Api/V1); money is integer cents, quantities are strings, balances/`unapplied` are server-computed.
- Auth/scopes: [AuthenticateApiKey](../old/app/Http/Middleware/AuthenticateApiKey.php), [EnsureApiAbility](../old/app/Http/Middleware/EnsureApiAbility.php), [CompanyApiKey](../old/app/Models/CompanyApiKey.php), [ApiAbility](../old/app/Enums/ApiAbility.php), [ApiResource](../old/app/Enums/ApiResource.php).
- Lifecycle semantics and worked examples: [docs/api-v1.md](api-v1.md).

---

## 13. Coverage index C — CLI, scheduled, and background entry points

**Reconciliation:** 28 command classes were found; 13 are scheduled in `routes/console.php`; 10 queued jobs exist. Every scheduled command name resolves to a command class. The 15 unscheduled command classes are operational and manual entry points. A separate `inspire` closure in [routes/console.php](../old/routes/console.php) prints a quote.

- Release/upgrade: `app:upgrade`, `backup:repair-encrypted-columns`
- Verification: `audit:verify`, `payroll:verify-calculations`, `payroll:verify-constants`, `payroll:verify-slip-templates`, `storage:check`
- Manual data/export: `backup:export`, `backup:import`, `proof:generate`
- One-time backfills: `banking:backfill-line-memos`, `banking:backfill-reconciliation-stamps`, `currency:backfill-reversal-memos`, `migration:backfill-contact-links`, `payroll:backfill-accounts`

**Background entry points by trigger:**

| Trigger | Entry point | Isolation/idempotency |
|---|---|---|
| Scheduler | 13 commands above | `withoutOverlapping`/`onOneServer` where appropriate; failure alert per command. |
| Queue | 10 jobs | Per-company jobs isolate tenants; backup/restore one try; OCR one try; imports bounded by timeout. |
| Web request | Synchronous save/post actions | DB transactions; duplicate guards; edit locks; audit. |
| Webhook | Stripe and inbound email | Signature/HMAC verification; idempotency keys/unique rows. |
| CLI/manual | Backup/export/import, proof, verification, backfills | `app:upgrade` idempotent; proof deterministic; backfills re-runnable. |
| Tests | Pest + Node test runner | SQLite/MySQL test database; no external AI/Stripe/mail. |



---

## 14. Coverage index D — schema

All 314 migrations applied to a clean SQLite database and produced **158 tables**, including Laravel’s `migrations` bookkeeping table. The source contains 144 Eloquent models. Framework tables (`cache`, `cache_locks`, `jobs`, `job_batches`, `failed_jobs`, `sessions`, `password_reset_tokens`, OAuth tables) are included because they are part of the runtime data model a migration must account for.

The authoritative per-company export list, dependency order, and exclusions live in [app/Services/Backup/BackupTableRegistry.php](../old/app/Services/Backup/BackupTableRegistry.php). Key domains and relationships are described in §7.

### Complete table list

| Table | Table | Table | Table |
|---|---|---|---|
| `accounting_audit_logs` | `accounts` | `asset_categories` | `asset_depreciation_entries` |
| `assets` | `attachments` | `audit_chain_checkpoints` | `bank_import_profiles` |
| `bank_reconciliations` | `bank_rules` | `bank_statement_imports` | `bank_statement_lines` |
| `bill_lines` | `bill_payment_applications` | `bill_payments` | `bills` |
| `budget_lines` | `budgets` | `cache` | `cache_locks` |
| `cca_pools` | `cheque_lines` | `cheques` | `classifications` |
| `companies` | `company_api_keys` | `company_backups` | `company_currencies` |
| `company_invitations` | `company_members` | `company_restores` | `contacts` |
| `credit_memo_lines` | `credit_memos` | `currency_revaluations` | `customer_receipts` |
| `daily_insights` | `data_migration_runs` | `deposit_lines` | `deposits` |
| `document_folders` | `donation_receipts` | `donations` | `edit_locks` |
| `employee_accrual_balances` | `employee_payroll_profiles` | `employee_recurring_items` | `employee_time_off_policies` |
| `estimate_lines` | `estimates` | `exchange_rates` | `expense_lines` |
| `expenses` | `failed_jobs` | `form_styles` | `funds` |
| `grant_recognitions` | `grants` | `grid_preferences` | `inbox_items` |
| `invoice_lines` | `invoice_payment_requests` | `invoice_reminder_logs` | `invoice_settings` |
| `invoice_template_lines` | `invoice_templates` | `invoices` | `item_categories` |
| `item_components` | `items` | `job_batches` | `jobs` |
| `journal_entries` | `journal_entry_template_lines` | `journal_entry_templates` | `journal_lines` |
| `legal_acceptances` | `locations` | `login_devices` | `mcp_write_proposals` |
| `members` | `membership_levels` | `memorized_report_groups` | `memorized_reports` |
| `migrations` | `nav_preferences` | `oauth_access_tokens` | `oauth_auth_codes` |
| `oauth_clients` | `oauth_device_codes` | `oauth_refresh_tokens` | `opening_balance_rows` |
| `opening_balance_states` | `partners` | `passkeys` | `password_reset_tokens` |
| `pay_run_line_accruals` | `pay_run_line_contributions` | `pay_run_line_deductions` | `pay_run_line_earnings` |
| `pay_run_line_manual_earnings` | `pay_run_lines` | `pay_runs` | `payment_methods` |
| `payment_terms` | `payroll_cheques` | `payroll_remittances` | `payroll_schedules` |
| `payroll_slip_filing_lines` | `payroll_slip_filings` | `portal_login_links` | `purchase_order_lines` |
| `purchase_orders` | `receipt_applications` | `recurring_document_lines` | `recurring_documents` |
| `recurring_journal_entries` | `recurring_journal_entry_lines` | `reminder_tiers` | `report_email_schedules` |
| `report_favorites` | `report_group_account_maps` | `report_group_companies` | `report_group_lines` |
| `report_group_sections` | `report_groups` | `report_package_items` | `report_packages` |
| `report_sections` | `sales_order_lines` | `sales_orders` | `sales_receipt_lines` |
| `sales_receipts` | `security_logs` | `sessions` | `site_settings` |
| `stock_adjustment_lines` | `stock_adjustments` | `stock_layers` | `stock_movements` |
| `support_ticket_messages` | `support_tickets` | `tax_agencies` | `tax_codes` |
| `tax_return_adjustments` | `tax_return_lines` | `tax_return_payments` | `tax_returns` |
| `time_entries` | `time_off_policies` | `time_off_requests` | `transfers` |
| `two_factor_remembered_devices` | `user_preferences` | `users` | `vendor_credit_lines` |
| `vendor_credits` | `workers_comp_settings` |  |  |

---

## 15. Coverage index E — tests

**Counts:** 664 feature PHP test files, 39 unit PHP test files, 6 JS test files (`account-combo`, `amount-expression`, `date-picker`, `edit-lock`, `escape-back`, `resizable-columns`). Tests use Pest with Laravel's test helpers; feature tests cover routes, Livewire components, posting, tenancy, portal, API, payroll, reports, backup/restore, and security. JS tests cover pure client helpers (ranking, expression parsing, date/escape behavior, edit-lock decisions, column sizing).

### Test files by area

| Area | Files | Area | Files |
|---|---|---|---|

| Accounting | 56 | Accounts | 1 |
| Admin | 10 | Advisory | 3 |
| Api | 35 | Assets | 5 |
| Audit | 5 | Auth | 15 |
| Backup | 7 | Banking | 31 |
| BillPayments | 2 | Bills | 4 |
| Budgeting | 5 | Calculator | 1 |
| Charity | 1 | Cheques | 16 |
| Classification | 2 | Companies | 19 |
| Console | 10 | Contacts | 2 |
| CreditMemos | 2 | Currency | 12 |
| Customers | 5 | Dashboard | 1 |
| Docs | 1 | Documents | 5 |
| EditLocks | 19 | Expenses | 3 |
| Fundraising | 6 | Funds | 1 |
| I18n | 4 | Inbox | 4 |
| Insights | 8 | Inventory | 7 |
| Invoices | 11 | Items | 5 |
| Journal | 7 | Jurisdiction | 1 |
| Legal | 2 | ListManagement | 4 |
| MasterData | 1 | Mcp | 22 |
| Membership | 4 | Merge | 3 |
| Migration | 12 | Onboarding | 4 |
| OpeningBalances | 4 | Pagination | 1 |
| Payroll | 51 | Portal | 9 |
| Posting | 3 | Preferences | 1 |
| Proof | 5 | Purchasing | 4 |
| Receipts | 4 | Recurring | 5 |
| Reimbursements | 1 | Reminders | 1 |
| Reporting | 66 | Reports | 4 |
| Restore | 14 | Sales | 14 |
| SalesReceipts | 4 | Security | 27 |
| Settings | 21 | Storage | 5 |
| Stripe | 1 | Support | 1 |
| Tax | 3 | UnitedKingdom | 5 |
| Vendors | 1 | Feature (root) | 25 |
| Unit/Assets | 1 | Unit/Backup | 2 |
| Unit/Banking | 7 | Unit/Classification | 2 |
| Unit/Insights | 1 | Unit/Merge | 1 |
| Unit/Payroll | 9 | Unit/Reporting | 2 |
| Unit/Support | 6 | Unit (root) | 8 |

### Frontline tests by domain

| Domain | Representative tests |
|---|---|
| Ledger/posting | [JournalPostingTest](../old/tests/Feature/Accounting/JournalPostingTest.php), [InvoicePostingTest](../old/tests/Feature/Accounting/InvoicePostingTest.php), [RepostTest](../old/tests/Feature/Accounting/RepostTest.php), [PostedDocumentDeletionGuardTest](../old/tests/Feature/Accounting/PostedDocumentDeletionGuardTest.php), [PaymentApplicationConcurrencyTest](../old/tests/Feature/Accounting/PaymentApplicationConcurrencyTest.php) |
| AR | [EstimateConversionTest](../old/tests/Feature/Sales/EstimateConversionTest.php), [RecordCustomerRefundTest](../old/tests/Feature/Sales/RecordCustomerRefundTest.php), [ReceiptRefundTest](../old/tests/Feature/Sales/ReceiptRefundTest.php), [InvoicePaymentRequestTest](../old/tests/Feature/Sales/InvoicePaymentRequestTest.php) |
| AP | [BillPostingTest](../old/tests/Feature/Accounting/BillPostingTest.php), [BillPaymentReassignRecomputesOldBillTest](../old/tests/Feature/Purchasing/BillPaymentReassignRecomputesOldBillTest.php), [FulfillPurchaseOrderTest](../old/tests/Feature/Purchasing/FulfillPurchaseOrderTest.php), [PerTaxLineOverridesTest](../old/tests/Feature/Purchasing/PerTaxLineOverridesTest.php) |
| Banking | [BankReconciliationTest](../old/tests/Feature/Banking/BankReconciliationTest.php), [ReconciliationLockTest](../old/tests/Feature/Banking/ReconciliationLockTest.php), [BankStatementImportTest](../old/tests/Feature/Banking/BankStatementImportTest.php), [StatementCategorizationTest](../old/tests/Feature/Banking/StatementCategorizationTest.php) |
| Payroll | [PayRunPostingTest](../old/tests/Feature/Payroll/PayRunPostingTest.php), [CalculatePayRunTest](../old/tests/Feature/Payroll/CalculatePayRunTest.php), [CraSlipXmlTest](../old/tests/Feature/Payroll/CraSlipXmlTest.php), [PayrollVerificationTest](../old/tests/Feature/Payroll/PayrollVerificationTest.php), [TimeOffAccrualTest](../old/tests/Feature/Payroll/TimeOffAccrualTest.php) |
| Reports | [ReportRendererTest](../old/tests/Feature/Reporting/ReportRendererTest.php), [CashBasisIncomeStatementTest](../old/tests/Feature/Reporting/CashBasisIncomeStatementTest.php), [UkStatutoryAccountsTest](../old/tests/Feature/Reporting/UkStatutoryAccountsTest.php), [GifiFileExportTest](../old/tests/Feature/Reporting/GifiFileExportTest.php), [QuickZoomTest](../old/tests/Feature/Reporting/QuickZoomTest.php) |
| Tenancy/authorization | [TenantIsolationTest](../old/tests/Feature/Security/TenantIsolationTest.php), [CrossTenantLivewireReadTest](../old/tests/Feature/Security/CrossTenantLivewireReadTest.php), [RouteSectionCoverageTest](../old/tests/Feature/Security/RouteSectionCoverageTest.php), [LivewireReplayAfterDeprovisioningTest](../old/tests/Feature/Security/LivewireReplayAfterDeprovisioningTest.php) |
| API | [OpenApiSpecTest](../old/tests/Feature/Api/V1/OpenApiSpecTest.php), [ErrorMessageHardeningTest](../old/tests/Feature/Api/V1/ErrorMessageHardeningTest.php), [ResourceScopeTest](../old/tests/Feature/Api/V1/ResourceScopeTest.php), [EditLockTest](../old/tests/Feature/Api/V1/EditLockTest.php), [InvoiceLifecycleTest](../old/tests/Feature/Api/V1/InvoiceLifecycleTest.php) |
| Auth/2FA/passkeys | [AuthenticationTest](../old/tests/Feature/Auth/AuthenticationTest.php), [TwoFactorChallengeTest](../old/tests/Feature/Auth/TwoFactorChallengeTest.php), [TwoFactorRememberDeviceTest](../old/tests/Feature/Auth/TwoFactorRememberDeviceTest.php), [LoginThrottleTest](../old/tests/Feature/Auth/LoginThrottleTest.php) |
| Edit locks | [EditLocks](../old/tests/Feature/EditLocks) (19 files, including rollout) |
| Backup/restore | [CompanyExportEndToEndTest](../old/tests/Feature/Backup/CompanyExportEndToEndTest.php), [RoundTripTest](../old/tests/Feature/Restore/RoundTripTest.php), [PayrollRoundTripTest](../old/tests/Feature/Restore/PayrollRoundTripTest.php), [ImportCompanyCommandTest](../old/tests/Feature/Restore/ImportCompanyCommandTest.php) |
| Portals/Stripe | [PortalTenantIsolationTest](../old/tests/Feature/Portal/PortalTenantIsolationTest.php), [PortalPaymentTest](../old/tests/Feature/Portal/PortalPaymentTest.php), [EmployeePortalTest](../old/tests/Feature/Portal/EmployeePortalTest.php), [StripeConnectionBrokenTest](../old/tests/Feature/Portal/StripeConnectionBrokenTest.php) |
| Inbox/classification | [Inbox](../old/tests/Feature/Inbox) (4 files), [Classification](../old/tests/Feature/Classification) (2 files), [Banking/ImportWizardSuggestionsTest](../old/tests/Feature/Banking/ImportWizardSuggestionsTest.php) |
| Imports/opening balances | [Migration](../old/tests/Feature/Migration) (12 files), [OpeningBalances](../old/tests/Feature/OpeningBalances) (4 files) |
| Assets/inventory | [DepreciationGenerationTest](../old/tests/Feature/Assets/DepreciationGenerationTest.php), [Inventory](../old/tests/Feature/Inventory) (7 files), [CcaCalculatorTest](../old/tests/Feature/Tax/CcaCalculatorTest.php) |
| Non-profit/fundraising | [Fundraising](../old/tests/Feature/Fundraising) (6 files), [DonationReceiptTest](../old/tests/Feature/Charity/DonationReceiptTest.php), [Membership](../old/tests/Feature/Membership) (4 files) |
| UK/CA tax | [UnitedKingdom](../old/tests/Feature/UnitedKingdom) (5 files), [Tax](../old/tests/Feature/Tax) (3 files), [Reporting/T2125StatementTest](../old/tests/Feature/Reporting/T2125StatementTest.php), [Reporting/T5013StatementTest](../old/tests/Feature/Reporting/T5013StatementTest.php) |
| MCP | [Mcp](../old/tests/Feature/Mcp) (22 files) |
| Console/ops | [Console](../old/tests/Feature/Console) (10 files), including [CheckLedgerIntegrityTest](../old/tests/Feature/Console/CheckLedgerIntegrityTest.php), [OpsAlertingTest](../old/tests/Feature/Console/OpsAlertingTest.php) |
| Admin/support/settings | [Admin](../old/tests/Feature/Admin) (10 files), [Settings](../old/tests/Feature/Settings) (21 files), [Support/SupportTicketTest](../old/tests/Feature/Support/SupportTicketTest.php) |
| Security hardening | [Security](../old/tests/Feature/Security) (27 files), including [SpreadsheetFormulaInjectionTest](../old/tests/Feature/Security/SpreadsheetFormulaInjectionTest.php), [TrustedHostsTest](../old/tests/Feature/Security/TrustedHostsTest.php), [CspReportEndpointTest](../old/tests/Feature/Security/CspReportEndpointTest.php) |


---

## 16. Validation limits and unresolved questions

1. **Runtime route metadata.** Laravel booted and enumerated the registered methods, paths, and middleware in a clean test configuration. Request-time middleware execution across feature flags and package configurations remains outside this check.
2. **Database differences.** All migrations applied to clean SQLite. Production MySQL behavior, upgrade paths for existing data, and whether trigger actions fire under production conditions were not exercised.
3. **Verification scope.** Section 17 records the runtime and source checks. It does not represent a full regression or PHPStan run.
4. **Feature-flag combinations are not exhaustively exercised.** The route inventory lists registered routes; a given tenant sees only the subset allowed by jurisdiction, organization type, feature flags, section kill switches, role/custom sections, and page-level `mount()` guards. No combination matrix was run.
5. **External integrations were not contacted.** Stripe OAuth/webhooks/fees, Anthropic OCR/classification/insights, inbound-email providers, Frankfurter FX, S3, SMTP/Resend, Turnstile, and MCP clients were reviewed from code and tests only.
6. **Queues/workers/scheduler were not run.** Job idempotency and failure handling are read from code and test names; no live retry/dead-letter behavior was observed.
7. **Accounting formulas are summarized, not re-derived line-by-line.** Source comments document deliberate v1 approximations:
   - Cash-basis reports recognize credit memos/vendor credits at document date and do not synthesize an "unapplied cash income" row (`app/Services/Reporting/CashBasisCalculator.php`).
   - Ontario provincial factor S (surtax/dependant credit) is not modelled; the engine slightly over-withholds (`app/Services/Payroll/Calculators/IncomeTaxCalculator.php`).
   - Payroll constants are year/period tables; the verification commands check internal consistency and a reference matrix, but this review did not independently audit CRA/HMRC/IRS figures.
   - Report display rounding, foreign rounding plugs, and exact tax allocation are implemented in shared services; individual report pages may add presentation-specific rounding.
8. **Posting boundaries.** Donation receipts document an existing gift. Vendor credits net against AP in the ledger. A posted expense can be voided, while a posted cheque supports controlled reposting in the staff UI and API.
9. **Test coverage.** The test-file index identifies behavioral checks by domain. Section 17 records the targeted tests executed during verification.
10. **Runtime data.** The SQLite check inspected schema metadata and Laravel’s migration ledger in the isolated database. Existing tenant data, backups, and production services were outside the review.

### Explicit unresolved questions for the migration team

- Whether the target must preserve Laravel's package-owned Fortify/Passport/Livewire route names and URLs exactly, or only the application-level route names indexed here.
- Whether database triggers/constraints (audit immutability, unique indexes, FK actions) are in scope for parity or will be reimplemented at the application layer.
- Whether queued-job retry/timeout semantics and scheduler overlap behavior are parity requirements.
- Whether exact PDF byte layout, official CRA/RQ slip templates, and XLSX formulas are parity requirements, or only the underlying figures/files.
- Whether the two MCP servers, Stripe Connect, and inbound-email ingress are in the first migration phase.
- Whether per-tenant backup/restore bundles must remain importable by the current Laravel instance after migration (round-trip compatibility), not just exportable from it.
- Whether French UI/document copy and company-timezone date semantics are phase-one requirements.

---

## 17. Validation summary

| Check | Result |
|---|---|
| Baseline commit recorded | `cac5fce077f8c0001ad62010844f95acdd2cbe89` |
| Named first-party web routes | 363 names, methods, and full paths reconciled with the runtime route list |
| Remaining framework and package routes | 79 registrations indexed in §11 |
| Total registered routes | 586, counting a route with multiple methods once |
| Livewire page aliases resolved | 285 unique routed aliases; 0 unresolved against `resources/views/pages/**` |
| API routes | 25 resources × 5 = 125; 18 actions; 143 protected + 1 public spec = 144 |
| OpenAPI parity | All 143 documented resource operations match the runtime after normalizing the 25 PUT aliases |
| Commands | 28 application command classes and the `inspire` closure registered. All 13 scheduled tasks resolve. |
| Jobs | 10 queued job classes |
| Migrations | All 314 applied on clean SQLite |
| Tables | 158 non-internal SQLite tables, including Laravel’s `migrations` table |
| Models | 144 |
| Tests | 664 feature, 39 unit, 6 JS files |
| AGENTS.md | None found |
| Runtime commands executed | `artisan route:list --json`, `artisan list --raw`, `artisan schedule:list`, `artisan migrate` in an isolated test copy |
| Focused regression tests | OpenAPI and route-section coverage on SQLite. 13 passed, 349 assertions. |
| Files edited | This document only |

### Validation commands/scripts used

- `git rev-parse HEAD`, `git log -1`, `git status --short`.
- Static route regex extraction from the five route files; duplicate-name elimination; group/count reconciliation.
- Livewire alias→file resolution across `resources/views/pages` (including ⚡-prefixed and non-prefixed single-file components).
- Command signature extraction from `app/Console/Commands`; schedule name extraction from `routes/console.php`; set comparison.
- SQLite catalog comparison against the schema index after migrations. Source counts for models and test files.
- Cross-check of `Section::forRouteName()` mappings and the repository's own `RouteSectionCoverageTest` reviewed list.
- Manual source review of providers, middleware, posting services, actions, models, migrations, config, views, and exemplary tests.

---

## 18. Quick orientation for a PocketBase migration reader

If you only read one path per area, use these:

| Concern | Start here |
|---|---|
| Request/tenant pipeline | [bootstrap/app.php](../old/bootstrap/app.php), [app/Http/Middleware/EnsureCompanyMembership.php](../old/app/Http/Middleware/EnsureCompanyMembership.php), [app/Scopes/CompanyScope.php](../old/app/Scopes/CompanyScope.php) |
| Posting invariants | [app/Services/Posting/JournalPoster.php](../old/app/Services/Posting/JournalPoster.php), [app/Services/Posting/InvoicePoster.php](../old/app/Services/Posting/InvoicePoster.php), [app/Services/Posting/BillPoster.php](../old/app/Services/Posting/BillPoster.php) |
| Shared document build | [app/Actions/Sales/SaveInvoice.php](../old/app/Actions/Sales/SaveInvoice.php), [app/Actions/Purchasing/SaveBill.php](../old/app/Actions/Purchasing/SaveBill.php), [app/Actions/Sales/SaveReceipt.php](../old/app/Actions/Sales/SaveReceipt.php) |
| Authorization model | [app/Enums/CompanyRole.php](../old/app/Enums/CompanyRole.php), [app/Enums/Section.php](../old/app/Enums/Section.php), [app/Policies](../old/app/Policies) |
| API contract | [routes/api.php](../old/routes/api.php), [resources/api/openapi.yaml](../old/resources/api/openapi.yaml), [docs/api-v1.md](api-v1.md) |
| Payroll | [app/Services/Payroll/CalculatePayRun.php](../old/app/Services/Payroll/CalculatePayRun.php), [app/Services/Posting/PayRunPoster.php](../old/app/Services/Posting/PayRunPoster.php), [app/Support/Payroll](../old/app/Support/Payroll) |
| Reports | [app/Support/Reporting/ReportCatalog.php](../old/app/Support/Reporting/ReportCatalog.php), [app/Services/Reporting](../old/app/Services/Reporting) |
| Backup/restore | [app/Services/Backup/BackupTableRegistry.php](../old/app/Services/Backup/BackupTableRegistry.php), [app/Services/Restore/CompanyImporter.php](../old/app/Services/Restore/CompanyImporter.php) |
| Operations | [routes/console.php](../old/routes/console.php), [app/Console/Commands](../old/app/Console/Commands), [app/Jobs](../old/app/Jobs) |
| Schema | [database/migrations](../old/database/migrations), [app/Models](../old/app/Models) |
| Security | [app/Http/Middleware/SecurityHeaders.php](../old/app/Http/Middleware/SecurityHeaders.php), [app/Services/Security/AccessRevoker.php](../old/app/Services/Security/AccessRevoker.php), [app/Services/Audit/AccountingAuditRecorder.php](../old/app/Services/Audit/AccountingAuditRecorder.php) |
