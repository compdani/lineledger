# Parity check 4 — auth, companies, admin/support, docs, platform jobs, backups, QuickBooks, OAuth and the leftovers-k work

- **Reviewer role:** review sub-agent (read-only; this file is the only write).
- **Baseline:** `4978d339c56eb2eaf2d19b2520b57ebd496c322a` — `feat(pocketbase): audit request details, draft audit rows, asset sources, stock movement details`. Confirmed with `git log -1`; the worktree was clean when the review started.
- **Scope:** every web/job/command/feature/package/export row not marked `checked` (or `deep`) by parity-check-1, -2, -3, -5 and -6, excluding API v1 and MCP (another reviewer), retired rows, and the brief's out-of-scope list. This is the 134-row list below. Where the row's implementation lives in a lane note (leftovers-k), I checked the code rather than the note.
- **Method:** read the Laravel page/controller/command/action first, then the Go service/handler and the Vue screen or API client. I treated manifest notes and existing tests as claims to disprove. Three probe tests were run in a copy outside the worktree at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/parity4-copy` (probe file `internal/web/postingtest/zz_parity4_probe_test.go`): PC4-04 and PC4-05 quote their failing output, and the third (the new-company payroll default) is recorded under "Candidates checked and not reported". No Laravel runtime is available in this checkout (`vendor/` absent), and no live SMTP, Stripe or PocketBase service was used.
- **Totals:** 7 findings — 2 security, 1 missing feature, 2 missing rule, 1 minor missing feature, 1 minor missing field/rule. No wrong-money or data-corruption finding was proved in this area.

---

## Exact uncovered list (134 rows)

This is the set left after removing rows marked `checked`/`deep` by the five earlier reports, manifest-retired rows, `package.passkeys` (owner-deferred) and API v1/MCP rows.

### Companies and onboarding (7)

- `web.companies.edit`
- `web.companies.index`
- `web.companies.picker`
- `web.companies.restore`
- `web.companies.setup`
- `web.companies.switch`
- `web.welcome.create-company`

### Staff identity, legal, settings and public shell (20)

- `web.health.fx`
- `web.home`
- `web.invitations.accept`
- `web.legal.accept`
- `web.legal.edit`
- `web.appearance.edit`
- `web.profile.edit`
- `web.security.edit`
- `web.two-factor.reconfirm`
- `web.two-factor.reconfirm.store`
- `web.edit-locks.heartbeat`
- `web.edit-locks.release`
- `web.navigation.edit`
- `web.csp-report`
- `web.verification`
- `web.verification.download`
- `web.support.index`
- `web.support.show`
- `web.settings.currencies`
- `web.settings.inventory`

### Site admin (9)

- `web.admin.companies`
- `web.admin.companies.show`
- `web.admin.dashboard`
- `web.admin.mail`
- `web.admin.security`
- `web.admin.settings`
- `web.admin.support`
- `web.admin.support.show`
- `web.admin.users`

### Docs (34)

`web.docs.accounting`, `.api`, `.banking`, `.budgets`, `.creating-a-company`, `.customer-portal`, `.customers`, `.dashboard`, `.documents`, `.employee-portal`, `.employees`, `.estimates`, `.fixed-assets`, `.fundraising`, `.getting-started`, `.inbox`, `.insights`, `.inventory`, `.lists`, `.members`, `.migration`, `.multi-currency`, `.opening-balances`, `.payroll`, `.purchase-orders`, `.recurring`, `.reports`, `.sales-orders`, `.sales-receipts`, `.self-hosting`, `.settings`, `.site-administration`, `.tax-returns`, `.vendors`.

### Combined report groups (9)

- `web.report-groups.index`
- `web.report-groups.edit`
- `web.report-groups.income-statement`
- `web.report-groups.income-statement.sections`
- `web.report-groups.balance-sheet`
- `web.report-groups.balance-sheet.sections`
- `web.report-groups.cash-flow`
- `web.report-groups.cash-flow.sections`
- `web.report-groups.trial-balance`

### Backup/export, Stripe and migration (11)

- `web.settings.backup-and-export`
- `web.settings.backup.download`
- `web.settings.stripe.connect`
- `web.settings.stripe.disconnect`
- `web.stripe.connect.callback`
- `web.stripe.webhook`
- `web.migration.import`
- `web.migration.template`
- `export.tenant-backup-zip`
- `export.tenant-restore`
- `export.proof-evidence-zip`

### Feature rows (24)

`feature.identity-staff`, `feature.identity-portal`, `feature.roles-sections`, `feature.edit-locks`, `feature.companies-onboarding`, `feature.legal-acceptance`, `feature.contacts-master-data`, `feature.general-ledger`, `feature.sales-ar`, `feature.document-reconciliation`, `feature.purchases-ap`, `feature.banking`, `feature.inventory`, `feature.fixed-assets`, `feature.payroll`, `feature.tax-statutory`, `feature.nonprofit-membership-fundraising`, `feature.documents-inbox`, `feature.imports-opening-balances`, `feature.backup-restore-export`, `feature.admin-support-operations`, `feature.integrations-mail`, `feature.public-docs-verification`, `feature.jobs-outbox`.

### Jobs and commands (16)

`job.command.app.upgrade`, `job.command.audit.verify`, `job.command.backup.export`, `job.command.backup.import`, `job.command.backups.prune-expired`, `job.command.edit-locks.prune`, `job.command.ops.monitor-failed-jobs`, `job.command.proof.generate`, `job.command.security.monitor`, `job.command.storage.check`, `job.schedule.backups.prune-expired`, `job.schedule.edit-locks.prune`, `job.schedule.security.monitor`, `job.schedule.ops.monitor-failed-jobs`, `job.queued.export-company-data-job`, `job.queued.restore-company-data-job`.

### Package rows (4)

`package.redirects-health`, `package.fortify-auth`, `package.passport-oauth`, `package.livewire-flux`.

---

## Findings

### PC4-01 — Staff login and registration throttles are far weaker than Laravel's

**Severity: security.**

**Laravel.** `app/Providers/FortifyServiceProvider.php:148-159` defines two login buckets: 5 per minute per email **and client IP**, plus 10 per minute per email across all IPs (so a botnet cannot spread guesses against one account). `app/Actions/Fortify/CreateNewUser.php:95-115` limits public registration to 5 attempts per IP per 10 minutes and counts every attempt, successful or not (`config/fortify.php:100-103`).

**Go.** `internal/ops/settings.go:199-237` installs PocketBase's native rules: `*:auth` 10 requests per **10 seconds** per IP and `*:create` 20 requests per **5 seconds** per IP. There is no per-email or account-wide bucket, no 5-per-minute login limit, and no 5-per-10-minute registration limit. `internal/auth/register.go:520-640` adds gates for registration-closed, Turnstile, legal acceptance and password policy but no throttle of its own. PocketBase rate-limits by IP, not by submitted identity.

**Concrete input and results.** From one IP, submit six wrong passwords for `owner@example.com` in one minute. Laravel accepts five and returns 429 on the sixth (`Retry-After` from the login limiter). Go's `*:auth` bucket still has budget: it allows up to 60 attempts in that minute from the same IP, so the sixth is evaluated normally. From one IP, submit 20 registrations in five seconds: Laravel refuses attempt 6 with "Too many registration attempts"; Go's `*:create` bucket allows all 20 (and 240 per minute), each sending a verification email when mail is configured.

**Confidence:** high on the configuration and the absence of a custom staff throttle. The only possible mitigation is an external proxy, which no manifest row or deploy file claims.

### PC4-02 — Compromised-password screening is off in the default production configuration

**Severity: security.**

**Laravel.** `app/Providers/AppServiceProvider.php:189-196` makes `Password::min(12)->mixedCase()->letters()->numbers()->symbols()->uncompromised()` the production default. `uncompromised()` is part of the policy unless an operator changes the code, so a HIBP-listed password is rejected on registration, reset, invitation registration and password change.

**Go.** `internal/auth/password_screen.go:42-54` enables the screen only when `PWNED_PASSWORDS_URL` is set, or `PWNED_PASSWORDS_ENABLED=true`. `.env.example:204-209` ships both commented out and explicitly says "OFF unless ..."; `deploy/pocketbase/README.md` does not require either. With the shipped defaults `configuredPasswordScreener` is nil, and `ValidateNewStaffPassword` (`internal/auth/password_screen.go:91-104`) never checks the provider. The manifest note for `feature.identity-staff` says screening runs "when a provider is configured", which is exactly the difference: Laravel's production policy configures one; the port's default does not.

**Concrete input and results.** Register or reset with a 12-character mixed password such as `Password1234` that the Have I Been Pwned range API lists. Laravel's production validator rejects it with "The password has appeared in a data leak. Please choose a different password." Go accepts it because no screener is configured. The same applies to invitation registration and the Security settings password change.

**Confidence:** high on the configuration gap; the specific password's presence in HIBP was not queried live.

### PC4-03 — A staff user cannot delete their own account

**Severity: missing feature.**

**Laravel.** `resources/views/pages/settings/⚡profile.blade.php:141-147` includes `livewire:pages::settings.delete-user-form`; `resources/views/pages/settings/⚡delete-user-modal.blade.php:16-25` validates the current password and deletes the authenticated user, then redirects to `/`. The delete form is shown once the email is verified (`profile.blade.php:62-67`).

**Go/Vue.** `internal/web/personal_settings.go:21-48` mounts only `GET`/`PUT /api/lineledger/settings/profile` (name and `locale`); there is no `DELETE`. `web/src/views/ProfileView.vue` has name, language, email-change and "sign out other sessions" forms only; a repository search for `delete account`/`deleteAccount` outside account-ledger code finds nothing. `internal/admin/users.go` offers disable/enable, not deletion, so there is no other staff path.

**Concrete input and results.** Settings → Profile. Laravel shows "Delete account", asks for the password and permanently deletes the user and their resources. Go shows no control; `DELETE /api/lineledger/settings/profile` returns 405/404 depending on the router, and the user must ask a site admin (who can only disable them) or leave the account in place.

**Confidence:** high.

### PC4-04 — Enabling Inventory or Fundraising on an existing company does not create the accounts Laravel backfills

**Severity: missing rule (the module is switched on without the accounts Laravel creates; inventory cannot post, fundraising falls back to the first income account).**

**Laravel.** `resources/views/pages/companies/⚡edit.blade.php:408-425` calls `EnsureFundraisingAccounts` when fundraising is enabled and `EnsureInventoryAccounts` when inventory is enabled (and `EnsurePayrollAccounts` for Canada). `app/Actions/Inventory/EnsureInventoryAccounts.php` creates the Inventory Asset and COGS accounts and wires the company defaults; `app/Actions/Fundraising/EnsureFundraisingAccounts.php` creates the donation/grant revenue and deferred-liability accounts.

**Go.** `internal/companies/service.go:1238-1306` (`applyModules`) validates the switches, writes the booleans, and then only seeds the default General Fund when `features_funds` is turned on. It never calls `EnsureInventoryAccounts`, `EnsureFundraisingAccounts` or any inventory-account helper. The Go `EnsureFundraisingAccounts` exists at `internal/ledger/fundraising.go:1152-1180` but has **no caller** in `internal/` or `cmd/`. Inventory accounts are gated out at creation: `internal/companies/chart.go:104-117,144-149` omits code 1400 (Inventory Asset) and 5000 (COGS) when `features["inventory"]` is false. Once enabled later, `resolveInventoryAssetAccount` (`internal/ledger/inventory.go:1577-1612`) finds no inventory account and returns `no inventory asset account is configured`.

**Concrete input and results (runtime-proven).** Create a company with `features_inventory:false` (the wizard's Inventory checkbox off), then turn Inventory on under Company settings. Laravel's save creates 1400 Inventory Asset and 5000 Cost of Goods Sold, sets `default_inventory_asset_account` and `default_cogs_account`, and a later inventory sale posts. Go saves the switch but the company still has zero inventory/COGS accounts; the probe failed with:

```
enabling inventory created no Inventory Asset/COGS accounts; Laravel EnsureInventoryAccounts backfills them
```

The same applies to fundraising: enabling Donations & grants on a company whose chart lacks 4900/4910/2500 never invokes the port's `EnsureFundraisingAccounts`. Donation/grant posting then falls back to the first income account (`defaultDonationRevenueAccount`, `internal/ledger/fundraising.go:1265-1290`) instead of the dedicated donation/grant revenue account, and the deferred-liability account is absent, so the chart and reports Laravel creates are not reproduced.

**Confidence:** high; inventory was reproduced.

### PC4-05 — Combined report groups accept one company and up to 50, where Laravel requires 2–10

**Severity: missing rule.**

**Laravel.** `resources/views/pages/report-groups/⚡index.blade.php:29-36` validates `f_companies` with `required|array|min:2|max:10` and shows "Pick at least two companies to combine." / "A group can combine at most ten companies." `resources/views/pages/report-groups/⚡edit.blade.php:62-67` refuses adding an 11th company to an existing group.

**Go.** `internal/web/report_groups.go:118-123` accepts any name with `len(values) != 0` and `len(values) <= 50`; no minimum of two and no maximum of ten. The Vue form (`web/src/views/ReportGroupsView.vue:112-114`) enforces only the minimum of two client-side, so a direct API call (or a script) bypasses both rules, and the edit form can add an 11th+ company because there is no cap. The existing Go test `internal/web/postingtest/parity_rows_reports_test.go:162-168` explicitly creates a group with one company and expects 201, so the divergence is currently asserted as correct.

**Concrete input and results (runtime-proven).** `POST /api/lineledger/settings/report-groups` with `{"name":"One Co","companies":["<one company id>"]}`. Laravel's form rejects it before creating anything; Go returns 201 and the group renders a combined statement for one company. The probe failed with:

```
Go accepted a one-company report group; Laravel requires min:2
```

**Confidence:** high; reproduced.

### PC4-06 — Company settings cannot re-arm the getting-started tips

**Severity: minor (missing feature).**

**Laravel.** `resources/views/pages/companies/⚡edit.blade.php:439-446` implements `restartOnboarding()` by writing `settings.onboarding = {enabled:true, completed:[], dismissed:false}`; the "Getting-started tips / Show tips" card is at `:846-865`.

**Go/Vue.** `web/src/views/CompanySettingsView.vue` has no "Show tips"/onboarding card and no restart action; `internal/companies/service.go:169-215` (`UpdateInput`) has no onboarding field, and a repository search for `restartOnboarding`/`restart-onboarding` finds no Go or Vue implementation. `internal/companies/service.go:607-613` writes the onboarding state only at company creation.

**Concrete input and results.** Dismiss every dashboard tip, then open Company settings. Laravel's "Show tips" re-enables the tour and clears completion. Go has no control and no endpoint; the only way to see the tips again is to create a new company or edit the PocketBase row directly.

**Confidence:** high.

### PC4-07 — Inventory settings hide an inactive account that is still the saved default

**Severity: minor (missing field/visibility).**

**Laravel.** `resources/views/pages/settings/⚡inventory.blade.php:62-88` lists active Inventory/COGS/expense accounts **plus the currently selected account even when it is inactive** (`orWhere('id', $this->f_default_*)`). The saved value therefore stays visible and re-selectable.

**Go/Vue.** `internal/web/inventory_settings.go:125-139` returns the saved account ID and name without an active check, but `web/src/views/InventorySettingsView.vue:37-44` builds the options from `row.active` only. If the saved account was deactivated in the chart, the select has no option with that value.

**Concrete input and results.** Set the default inventory asset account to 1400, then deactivate 1400 on the Chart of Accounts. In Laravel the Inventory settings select still shows "1400 — Inventory Asset" selected; the user can keep it or choose another. In Go the select falls back to the first option/None visually, the inactive account cannot be selected again, and choosing another account makes the original default unrecoverable from this screen.

**Confidence:** high on the filter difference; medium on the exact browser rendering of a select value with no matching option.

---

## Candidates checked and not reported

- **First user becomes site admin.** Laravel's `CreateNewUser` promotes the first registrant (`app/Actions/Fortify/CreateNewUser.php:42-70`); the port pins `site_admin=false` on public signup (`internal/auth/register.go:580`) and provisions the first admin only through `lineledger admin:provision` (`internal/admin/cli.go:28-109`). This is a deliberate security hardening (lane note `admin-support.md`) and the operator command exists; I did not count it as a parity defect. It is a deployment-documentation gap only in that `deploy/pocketbase/README.md` does not mention the command.
- **Legal settings lists only Terms and Privacy.** Laravel's `config/legal.php` registers five documents, but DPA/Security/Sub-processors are reference-only and the fork's manifest note explicitly says they are not published. Not a new finding.
- **New companies start with Payroll enabled.** Laravel's migration default is `false` (`database/migrations/2026_06_05_040000_add_features_payroll_to_companies_table.php:12-14`) and the wizard does not ask; Go's `defaultModuleFeatures` sets `features_payroll:true` (`internal/companies/modules.go:47-63`) and the wizard catalog omits payroll, so every new company gets it. The lane note `contacts-lists-inventory.md:134` records "on by default, backfilled" as a deliberate port choice, so I left it out of the findings; it remains a default difference if the owner expected Laravel's opt-in. The probe output was `new company features_payroll=true; Laravel's migration default is false`.
- **Security headers only on the Caddy path.** Laravel sets `X-Frame-Options`, `nosniff`, `Referrer-Policy`, `Permissions-Policy` and HSTS in middleware (`app/Http/Middleware/SecurityHeaders.php:41-70`). The Go SPA handler sets only CSP (`internal/web/spa.go:105-110`); the headers come from `deploy/pocketbase/Caddyfile:73-77`. Because the documented production boundary is Caddy and the CSP already carries `frame-ancestors 'none'`, I did not call the direct-binary case a finding; a deployment that exposes `lineledger serve` without Caddy would be missing them.
- **Docs content.** All 34 implemented docs routes have a page in `web/src/docs/content.ts`; only the two retired pages (languages, United Kingdom) are absent. The content is generated from the Laravel Blade pages by `migration/build_docs.py`. I did not diff every paragraph.
- **Notification catalogue.** `internal/maintenance/notification_parity_test.go:24-190` enumerates all 20 Laravel notification classes and compares subject/recipients/link/queue rule; the senders are literal in `internal/maintenance`, `internal/salesmail`, `internal/auth` and `internal/admin`. No new mail gap was found beyond the already-reported PC6-15 (integrity schedule alert).
- **Backup table coverage.** `internal/backup/schema.go:20-90` refuses to build if a company relation or field is unclassified; `excludedTables` documents every deliberate exclusion (users, API keys, invitations, support tickets, sessions, jobs). The schema is stricter than the Laravel exporter, not a missing-data path.
- **Company picker personal company.** Laravel has `is_personal` companies (`app/Models/Company.php:55,910`; `HasCompanies::personalCompany`), but `CreateCompany` never sets it in normal onboarding and the port has no personal companies. I found no normal user path that creates one.

---

## Coverage table

`checked` means I read the Laravel implementation and the Go/Vue counterpart at the level of the row's actions, fields, rules and the called service. `not checked` means I did not review it beyond the manifest note/route. Findings are the ids above. Docs rows were checked for page presence and generation source, not paragraph-by-paragraph equality.

### Companies and onboarding (7)

| Row | Status | Findings |
|---|---|---|
| `web.companies.edit` | checked | PC4-04, PC4-06 |
| `web.companies.index` | checked | — |
| `web.companies.picker` | not checked | — |
| `web.companies.restore` | not checked | — |
| `web.companies.setup` | checked | PC4-04 |
| `web.companies.switch` | checked | — |
| `web.welcome.create-company` | checked | — |

### Staff identity, legal, settings and public shell (20)

| Row | Status | Findings |
|---|---|---|
| `web.health.fx` | checked | — |
| `web.home` | checked | — |
| `web.invitations.accept` | checked | — |
| `web.legal.accept` | checked | — |
| `web.legal.edit` | checked | — (five-document gap is documented) |
| `web.appearance.edit` | checked | — |
| `web.profile.edit` | checked | PC4-03 |
| `web.security.edit` | checked | PC4-01, PC4-02 |
| `web.two-factor.reconfirm` | checked | — (emailed code by design) |
| `web.two-factor.reconfirm.store` | checked | — |
| `web.edit-locks.heartbeat` | checked | — |
| `web.edit-locks.release` | checked | — |
| `web.navigation.edit` | not checked | — |
| `web.csp-report` | checked | — |
| `web.verification` | not checked | — |
| `web.verification.download` | not checked | — |
| `web.support.index` | checked | — |
| `web.support.show` | checked | — |
| `web.settings.currencies` | checked | — |
| `web.settings.inventory` | checked | PC4-07 |

### Site admin (9)

| Row | Status | Findings |
|---|---|---|
| `web.admin.companies` | not checked | — |
| `web.admin.companies.show` | not checked | — |
| `web.admin.dashboard` | not checked | — |
| `web.admin.mail` | not checked | — |
| `web.admin.security` | not checked | — |
| `web.admin.settings` | not checked | — |
| `web.admin.support` | checked | — |
| `web.admin.support.show` | checked | — |
| `web.admin.users` | checked | — |

### Docs (34) — checked for presence/generation only

| Row | Status |
|---|---|
| `web.docs.accounting` | checked |
| `web.docs.api` | checked |
| `web.docs.banking` | checked |
| `web.docs.budgets` | checked |
| `web.docs.creating-a-company` | checked |
| `web.docs.customer-portal` | checked |
| `web.docs.customers` | checked |
| `web.docs.dashboard` | checked |
| `web.docs.documents` | checked |
| `web.docs.employee-portal` | checked |
| `web.docs.employees` | checked |
| `web.docs.estimates` | checked |
| `web.docs.fixed-assets` | checked |
| `web.docs.fundraising` | checked |
| `web.docs.getting-started` | checked |
| `web.docs.inbox` | checked |
| `web.docs.insights` | checked |
| `web.docs.inventory` | checked |
| `web.docs.lists` | checked |
| `web.docs.members` | checked |
| `web.docs.migration` | checked |
| `web.docs.multi-currency` | checked |
| `web.docs.opening-balances` | checked |
| `web.docs.payroll` | checked |
| `web.docs.purchase-orders` | checked |
| `web.docs.recurring` | checked |
| `web.docs.reports` | checked |
| `web.docs.sales-orders` | checked |
| `web.docs.sales-receipts` | checked |
| `web.docs.self-hosting` | checked |
| `web.docs.settings` | checked |
| `web.docs.site-administration` | checked |
| `web.docs.tax-returns` | checked |
| `web.docs.vendors` | checked |

### Combined report groups (9)

| Row | Status | Findings |
|---|---|---|
| `web.report-groups.index` | checked | PC4-05 |
| `web.report-groups.edit` | checked | PC4-05 |
| `web.report-groups.income-statement` | not checked | — |
| `web.report-groups.income-statement.sections` | not checked | — |
| `web.report-groups.balance-sheet` | not checked | — |
| `web.report-groups.balance-sheet.sections` | not checked | — |
| `web.report-groups.cash-flow` | not checked | — |
| `web.report-groups.cash-flow.sections` | not checked | — |
| `web.report-groups.trial-balance` | not checked | — |

### Backup/export, Stripe and migration (11)

| Row | Status | Findings |
|---|---|---|
| `web.settings.backup-and-export` | checked | — |
| `web.settings.backup.download` | checked | — |
| `web.settings.stripe.connect` | checked | — |
| `web.settings.stripe.disconnect` | checked | — |
| `web.stripe.connect.callback` | checked | — |
| `web.stripe.webhook` | checked | — |
| `web.migration.import` | not checked | — (route/step map read, not every mapping) |
| `web.migration.template` | checked | — |
| `export.tenant-backup-zip` | checked | — |
| `export.tenant-restore` | checked | — |
| `export.proof-evidence-zip` | not checked | — |

### Feature rows (24)

| Row | Status | Findings |
|---|---|---|
| `feature.identity-staff` | checked | PC4-01, PC4-02 |
| `feature.identity-portal` | not checked | — |
| `feature.roles-sections` | not checked | — |
| `feature.edit-locks` | checked | — |
| `feature.companies-onboarding` | checked | PC4-04 |
| `feature.legal-acceptance` | checked | — |
| `feature.contacts-master-data` | not checked | — |
| `feature.general-ledger` | not checked | — |
| `feature.sales-ar` | not checked | — |
| `feature.document-reconciliation` | not checked | — |
| `feature.purchases-ap` | not checked | — |
| `feature.banking` | not checked | — |
| `feature.inventory` | checked | PC4-04, PC4-07 |
| `feature.fixed-assets` | not checked | — |
| `feature.payroll` | not checked | — |
| `feature.tax-statutory` | not checked | — |
| `feature.nonprofit-membership-fundraising` | not checked | — |
| `feature.documents-inbox` | not checked | — |
| `feature.imports-opening-balances` | not checked | — |
| `feature.backup-restore-export` | checked | — |
| `feature.admin-support-operations` | checked | — |
| `feature.integrations-mail` | checked | — |
| `feature.public-docs-verification` | checked | — |
| `feature.jobs-outbox` | checked | — |

### Jobs and commands (16)

| Row | Status | Findings |
|---|---|---|
| `job.command.app.upgrade` | checked | — |
| `job.command.audit.verify` | checked | — |
| `job.command.backup.export` | checked | — |
| `job.command.backup.import` | checked | — |
| `job.command.backups.prune-expired` | checked | — |
| `job.command.edit-locks.prune` | checked | — |
| `job.command.ops.monitor-failed-jobs` | checked | — |
| `job.command.proof.generate` | not checked | — |
| `job.command.security.monitor` | checked | — |
| `job.command.storage.check` | not checked | — |
| `job.schedule.backups.prune-expired` | checked | — |
| `job.schedule.edit-locks.prune` | checked | — |
| `job.schedule.security.monitor` | checked | — |
| `job.schedule.ops.monitor-failed-jobs` | checked | — |
| `job.queued.export-company-data-job` | checked | — |
| `job.queued.restore-company-data-job` | checked | — |

### Package rows (4)

| Row | Status | Findings |
|---|---|---|
| `package.redirects-health` | checked | — |
| `package.fortify-auth` | checked | PC4-01, PC4-02 |
| `package.passport-oauth` | checked | — |
| `package.livewire-flux` | checked | — |

**Rows left not checked (36):** `web.companies.picker`, `web.companies.restore`, `web.navigation.edit`, `web.verification`, `web.verification.download`, `web.admin.companies`, `web.admin.companies.show`, `web.admin.dashboard`, `web.admin.mail`, `web.admin.security`, `web.admin.settings`, `web.report-groups.income-statement`, `web.report-groups.income-statement.sections`, `web.report-groups.balance-sheet`, `web.report-groups.balance-sheet.sections`, `web.report-groups.cash-flow`, `web.report-groups.cash-flow.sections`, `web.report-groups.trial-balance`, `web.migration.import`, `export.proof-evidence-zip`, `feature.identity-portal`, `feature.roles-sections`, `feature.contacts-master-data`, `feature.general-ledger`, `feature.sales-ar`, `feature.document-reconciliation`, `feature.purchases-ap`, `feature.banking`, `feature.fixed-assets`, `feature.payroll`, `feature.tax-statutory`, `feature.nonprofit-membership-fundraising`, `feature.documents-inbox`, `feature.imports-opening-balances`, `job.command.proof.generate`, `job.command.storage.check`. The three rows `feature.api-v1`, `feature.mcp` and `package.mcp-transport-paths` are out of scope for the API/MCP reviewer, not checked here.

---

## What I did not check

- **No Laravel execution.** `vendor/` is absent; all Laravel statements are source-read. The three Go probes were run in the copy above, not in the worktree.
- **QuickBooks import end to end.** I read the mode/step maps, setup input, upload staging, preview/commit route shape and template controller, but not every column mapping, duplicate rule, resume step, rollback or undo case across `internal/quickbooks` and the Vue wizard. `web.migration.import` is therefore honestly not checked.
- **Site-admin company lifecycle, mail settings and security dashboard** beyond the users/support pages; those JSON endpoints and exact filters/trends were not compared.
- **Combined report arithmetic.** I checked group creation/edit limits and route wiring, not the combined income statement/balance sheet/cash flow/trial balance totals, section editing or PDF/CSV exports.
- **Stripe webhook payment posting.** I read signature verification, state handling, event names and `EnsureStripeAccounts`, but did not exercise a Checkout/PaymentIntent lifecycle or compare every fee/receipt posting.
- **Every docs paragraph.** Presence and generation source were checked; content drift after regeneration was not diffed.
- **Every notification body/link.** The parity test compares subjects/recipients/links by literal and the senders were read, but I did not render all 20 emails or compare every paragraph.
- **Backup restore of every table.** The registry enforces classification and the CLI tests round-trip a company, but I did not restore a full-production bundle or compare every remapped relation.
- **Audit/draft-audit/asset-source/stock-movement/report-section leftovers-k work** was checked against its mutation claims at the points touched by this area (company/settings/jobs), not re-audited end to end; the earlier PC6 findings on item history and report-section rename/order stand.
