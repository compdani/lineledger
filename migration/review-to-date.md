# LineLedger PocketBase Migration — Review to Date

This report is the November 26 snapshot. See [review remediation](release-evidence.md#review-remediation) for fixes and the [current release checklist](../docs/pocketbase-parity-checklist.md) for open gates. Deleted migration source from this era is available in Git, for example with `git show bb106087:migrations/1795700001_phase1_identity_collections.go`. Laravel paths in prose (`app/…`, `tests/…`) now live under [`old/`](../old/README.md).

- **Reviewer:** Antigravity Gemini 4 Neon (defensive review sub-agent)
- **Date:** 2026-11-26
- **Baseline commit:** `cac5fce077f8c0001ad62010844f95acdd2cbe89` (`feat(api): invoices take and return customer_po (#254)`)
- **Reviewed tree:** Shared working tree at `/Volumes/mini512/Go Projects/lineledger` (including all untracked Phase 0 and partial Phase 1 files; only tracked diff is [.gitignore](../.gitignore) adding `/pb_data/`)
- **Contract sources:** [docs/laravel-php-functionality-inventory.md](../docs/laravel-php-functionality-inventory.md), [docs/pocketbase-migration-plan.md](../docs/pocketbase-migration-plan.md), and the live Laravel/PHP codebase at `cac5fce`

---

## 1. Executive Summary

The migration foundation completed so far—Phase 0 items `00–03` and initial Phase 1 items `10–12`—is disciplined, well-isolated from the Laravel runtime, and backed by substantial executable checks in Go and structural verification on the parity manifest. The atomic OTP/MFA single-use reservation design in `internal/auth`, the fail-closed collection defaults in `migrations/`, and the synthetic isolation of `migration/oracles/` and `internal/pbproof/` are strong engineering foundations.

However, critical source review and independent test execution identified **17 confirmed findings** (**5 High**, **8 Medium**, **4 Low**), including several defects in the auth/schema slice previously authored and an interaction defect between `internal/web` and `migrations/`:

1. **Every staff email confirmation link (verification, password reset, email change) will hard-404 on the Vue SPA** because PocketBase JWT `{TOKEN}` path segments contain dots and trigger `internal/web/spa.go`'s static-asset heuristic (`path.Ext(path.Base(name)) != ""`) (**F-01**, High).
2. **Customer portal email templates point to `/portal` instead of the canonical `/pay/{company}` contract, and portal verification endpoints are unguarded**—allowing unauthenticated verification emails/confirmations on inactive/unlinked portal accounts and unintended `RefreshTokenKey()` side effects on passwordless accounts (**F-02**, High).
3. **PocketBase's default `users.avatar` field remains unprotected and accepts `image/svg+xml`**, creating an unauthenticated public SVG upload surface once `registrations_enabled` is opened (**F-03**, High).
4. **Closed-signup telemetry and 403 handling in `registerSignupHooks` are unreachable dead code** on native `POST /api/collections/users/records` because PocketBase evaluates `CreateRule` (returning `400`) before `OnRecordCreateRequest` runs—masked by a permissive `400 || 403` assertion in `auth_test.go` (**F-04**, High).
5. **Portal contact-link reconciliation state machine bugs** allow duplicate `reconciliation` rows, leave orphaned `reconciliation` rows on resolution/email change, and can trip unique index conflicts (**F-05**, High).
6. **Independent `go test -race` failed in `internal/auth`** (`TestSuperuserSeparationAndLockedCollections`) due to the upstream PocketBase `v0.42.3` `tools/cron` race (`cron.go:172` vs `cron.go:208`) whenever a test spans a wall-clock minute boundary—showing this race is not confined to `internal/pbproof` (**F-09**, Medium).
7. **Other notable defects:** weak default 8-char password policy vs Laravel's 12-char complex policy (**F-06**); non-unique `legal_acceptances` index and non-atomic/silent signup legal recording (**F-07**); untested `DataVersionCheck` with missing nil-app guard and brittle JSON string matching (**F-08**); invitation parity gaps for already-active members (**F-10**); incomplete `1795700001` `Down()` rollback and invalid `0` default on `companies.fiscal_year_start_month` (**F-11**); CI workflow gaps omitting Go checks and `cmd/`/`migrations/`/`go.mod` paths (**F-12**); and QuickBooks oracle coverage gaps relative to Laravel's full importer surface (**F-13**).

> **Important distinction — Reference fixtures vs. finished target importer:**
> The six scenarios under `migration/oracles/` are **Laravel-side reference snapshots** capturing current PHP behavior on synthetic inputs. **No Go QuickBooks importer exists yet** (Phase 5 items `60–63` are intentionally pending). Passing oracle snapshots establish a partial baseline contract—not target Go compatibility.

> **Observed vs. unverified boundary:**
> All Go checks (`gofmt`, `go vet`, `go test`, `go test -race`) and Python parity manifest checks (structural + `--release` rejection) were executed directly and independently. **PHP/Pest oracle execution could not be independently re-run in this checkout** because `vendor/autoload.php` is absent (`composer install` was not run, honoring the no-modification constraint). PHP oracle findings below are therefore based on direct source inspection of `migration/oracles/`, `tests/Feature/MigrationOracle/`, `migration/oracles/golden/*.json`, and `app/Services/Migration/`, and are explicitly labeled as source-observed vs. runtime-unverified.

---

## 2. Phase & Work-Item Traceability Matrix

| Phase / Item | Plan Requirement | Current Artifacts Reviewed | Status vs. Plan | Key Confirmed Issues |
|---|---|---|---|---|
| **00** Parity Manifest & CI | Machine-readable scope register covering routes, API, MCP, features, commands, schedules, jobs, exports, redirects, packages; CI structural + release gate | [parity-manifest.yaml](../migration/parity-manifest.yaml), [check_parity_manifest.py](../migration/check_parity_manifest.py), [migration-parity.yml](../.github/workflows/migration-parity.yml) | Structural gate passes (`675` rows, `663` release-blocking); `--release` fails as expected (`679` errors) | **F-12** (CI skips Go tests/paths; checker only audits web route names, not URIs/methods; fixture statuses need clarity) |
| **01** Laravel Oracle Suite | Executable synthetic fixtures & normalized goldens for QB modes, large import, and representative ledger; isolated disposable DB | [migration/oracles/](../migration/oracles/README.md), [OracleSnapshotTest.php](../old/tests/Feature/MigrationOracle/OracleSnapshotTest.php), 6 goldens | 6 scenarios + goldens committed; runner DB isolation is strong (source-observed; PHP execution blocked locally by missing `vendor/`) | **F-13**, **F-17** (no `preview()`, no IIF reconstruction, bypasses queued job, missing parser/TB edge cases, `SIGINT` MySQL cleanup, 2,000 vs 2,001 doc wording) |
| **02** PocketBase Primitive Proofs | Disposable integration tests on pinned Go + PocketBase for auth, tenant rules, files, transactions, limits, scan benchmark | [go.mod](../go.mod), [go.sum](../go.sum), [internal/pbproof/](../internal/pbproof/README.md) | `go test ./internal/pbproof` passes (`3.365s`); gaps candidly documented | **F-09** (upstream `tools/cron` race also impacts `internal/auth`, not only `pbproof`) |
| **03** Release Evidence Register | Thresholds, evidence register, identity approval table | [release-evidence.md](../migration/release-evidence.md) | Register defined; approvals properly marked `Pending` | **F-08**, **F-09**, **F-17** (manual `data_version` check lacks automated test; cron race scope understated; PHP test count not re-executable without `vendor/`) |
| **10** Go Command Scaffold & Web Boundary | Embed PocketBase, explicit Go migrations (`Automigrate: false`), anonymous live/ready probes, strict SPA handler coexisting with `/api/*` and `/_/*` | [cmd/lineledger/](../cmd/lineledger/main.go), [internal/web/](../internal/web/README.md) | Compiles & tests pass; `os.OpenRoot` confines static assets cleanly | **F-01** (SPA heuristic breaks JWT email links), **F-08** (`DataVersionCheck` untested / nil panic / brittle JSON match), **F-14** (Dashboard `/_/` coexistence not tested against live `ui.DistDirFS`; `405` doc mismatch) |
| **11** Identity, Company & Policy Migrations | Ordered reversible Go migrations for `site_settings`, `users`, separate portal auth collections, `companies`, `company_members`, `user_preferences`, internal auth/audit tables; batch disabled; signup closed by default | `migrations/`, [migrations_test.go](../migrations/migrations_test.go) | Applies cleanly on fresh DB, idempotent `Up()`, all business/policy collections locked (`nil`) | **F-02** (`/portal` route mismatch), **F-03** (`users.avatar` SVG field left open), **F-06** (8-char password min), **F-07** (non-unique `legal_acceptances`), **F-11** (incomplete `Down()` + `fiscal_year_start_month` allows `0`) |
| **12** Native Auth Hooks & Services (Partial) | Staff password-first MFA + OTP, atomic single-use reservation, portal OTP-only + link lifecycle, token lifetimes/rotation/step-up, invitations, logout-all, suspension | [internal/auth/](../internal/auth/register.go), [service.go](../internal/auth/service.go), [auth_test.go](../internal/auth/auth_test.go) | Core OTP/MFA single-use guard, staff/portal separation, token rotation & step-up pass `go test` (`12.020s`) | **F-02** (portal verification unguarded), **F-04** (dead closed-signup hook/telemetry), **F-05** (reconciliation state bugs), **F-07** (non-atomic/silent legal recording), **F-09** (`-race` failure via PB cron), **F-10** (invitation active-member gap), **F-15** (case-only self email change), **F-16** (direct Dashboard edits don't rotate `tokenKey` for system auth tables) |

---

## 3. Confirmed Findings

### High Severity

#### F-01 (High): SPA static-asset heuristic hard-404s all JWT-bearing auth confirmation links
- **Evidence (source-observed):**
  - [internal/web/spa.go:93-96](../internal/web/spa.go:93-96), [internal/web/spa.go:217-233](../internal/web/spa.go:217-233)
  - `migrations/1795700001_phase1_identity_collections.go:255`, `migrations/1795700001_phase1_identity_collections.go:262`, `migrations/1795700001_phase1_identity_collections.go:269`, `migrations/1795700001_phase1_identity_collections.go:360`
- **Expected vs. actual consequence:**
  - **Expected:** Clicking a verification, password-reset, or email-change link from email opens the Vue SPA (`index.html`), which reads the token and posts it to PocketBase's native confirm endpoint.
  - **Actual:** The configured email templates embed PocketBase's `{TOKEN}` as the final URL path segment (`/auth/confirm-verification/{TOKEN}`, `/auth/confirm-password-reset/{TOKEN}`, `/auth/confirm-email-change/{TOKEN}`). PocketBase auth action tokens are 3-segment JWTs containing dots (`header.payload.signature`, matched in [internal/auth/auth_test.go:37](../internal/auth/auth_test.go:37)). When the browser requests that URL, `web.RegisterSPA` routes it to `spaHandler.ServeHTTP`, which runs `isStaticAssetPath(name)` -> `path.Ext(path.Base(name)) != ""`. Because the JWT contains `.`, `path.Ext` returns `".<signature>"`, causing **every verification, password-reset, and email-change link to fail with HTTP `404 Not found.`** once the Vue SPA is present.
  - **False confidence in tests:** [internal/web/spa_test.go](../internal/web/spa_test.go) only tests extensionless SPA paths, and [internal/auth/auth_test.go:1215-1293](../internal/auth/auth_test.go:1215-1293) extracts tokens from mail HTML and POSTs directly to `/api/collections/users/confirm-*` without requesting the email URL through `web.RegisterSPA`.
- **Remediation:**
  1. Prefer passing `{TOKEN}` in the URL fragment (`#token={TOKEN}`) or query string (`?token={TOKEN}`, e.g. `/auth/confirm-verification?token={TOKEN}`) in an ordered migration updating the templates—this both resolves the `path.Ext` collision and avoids leaking action tokens in path-based access logs (and, for fragments, `Referer` headers).
  2. Independently, tighten `isStaticAssetPath` in `internal/web/spa.go` to match an explicit allowlist of static asset extensions (or exempt SPA route prefixes) rather than treating any dot in the final path segment as a static file.
- **Relevant verification:** Add an integration test combining `migrations`, `auth.Register`, and `web.RegisterSPA` that extracts the `href` from each generated staff email template and verifies `GET <href path>` returns `200 text/html` (`index.html`), while missing `.js`/`.css`/`.png` files still return `404`.

---

#### F-02 (High): Customer portal templates emit `/portal` instead of canonical `/pay/{company}`, and portal verification endpoints are unguarded
- **Evidence (source-observed):**
  - `migrations/1795700001_phase1_identity_collections.go:38`, `migrations/1795700001_phase1_identity_collections.go:356-365`
  - [internal/auth/register.go:500-524](../internal/auth/register.go:500-524)
  - [internal/auth/auth_test.go:1068-1075](../internal/auth/auth_test.go:1068-1075)
  - Contract sources: [routes/web.php:550-569](../old/routes/web.php:550-569), [docs/pocketbase-migration-plan.md:20](../docs/pocketbase-migration-plan.md:20), [migration/parity-manifest.yaml:379-387](../migration/parity-manifest.yaml:379-387) (`disposition: retain`, `/pay/{company}`)
  - PocketBase v0.42.3 source: `apis/record_auth_verification_confirm.go:45-58`
- **Expected vs. actual consequence:**
  - **Expected:** Customer portal URLs preserve `/pay/{company}` (not `/portal`), and OTP-only portal accounts must not expose unauthenticated verification mail/confirmation flows that bypass link eligibility or mutate account state.
  - **Actual:**
    1. `createPortalAuthCollection(txApp, "customer_portal_accounts", "/portal")` hardcodes `/portal`, contradicting the retained `/pay/{company}` customer portal URL contract. (And bare `/my-pay/confirm-verification/{TOKEN}` also lacks `{company}` tenant routing.)
    2. `registerAccountLifecycleHooks` binds `OnRecordRequestVerificationRequest` and `OnRecordConfirmVerificationRequest` **only** to `CollectionUsers`, omitting `customer_portal_accounts` and `employee_portal_accounts`. Consequently, unauthenticated callers can trigger `POST /api/collections/{portal}/request-verification` for inactive, revoked, or unlinked portal accounts (emitting broken `/portal/...` emails), and `confirm-verification` succeeds with `204` on unlinked/revoked portal accounts (explicitly exercised in `auth_test.go:1072-1075`).
    3. In PocketBase v0.42.3 (`apis/record_auth_verification_confirm.go:51-53`), whenever `PasswordAuth.Enabled` is `false` (true for both portal collections), `confirm-verification` calls `e.Record.SetRandomPassword()`, which unconditionally calls `RefreshTokenKey()` (`core/record_model_auth.go:65`)—meaning an unauthenticated replay/confirmation of a previously issued verification token can unexpectedly invalidate an enrolled portal user's active session.
- **Remediation:**
  1. Update `customer_portal_accounts` email templates via an ordered migration to reference `/pay` (or a canonical portal sign-in instruction without broken `/portal/...` links).
  2. Bind `OnRecordRequestVerificationRequest` and `OnRecordConfirmVerificationRequest` for `CollectionCustomerPortal` and `CollectionEmployeePortal` to block self-service verification (enumeration-safe `204` no-op on request, `403` on confirm), since portal accounts are OTP-only and PocketBase marks them verified on their first eligible OTP authentication.
- **Relevant verification:** Add tests in `internal/auth/auth_test.go` asserting that `request-verification` on both portal collections sends `0` emails (for unknown, unlinked, revoked, and active accounts) and `confirm-verification` returns `403` without flipping `verified` or rotating `tokenKey`.

---

#### F-03 (High): PocketBase's default `users.avatar` field stays public and accepts `image/svg+xml`
- **Evidence (source-observed):**
  - `migrations/1795700001_phase1_identity_collections.go:150-295`
  - [internal/auth/register.go:403-411](../internal/auth/register.go:403-411) (`forbiddenSignupBodyFields` does not block `avatar`)
  - PocketBase v0.42.3 system migration: `migrations/1640988000_init.go:329-333` seeds `users` with `FileField{Name: "avatar", MaxSelect: 1, MimeTypes: []string{"image/jpeg", "image/png", "image/svg+xml", "image/gif", "image/webp"}, Protected: false}`.
- **Expected vs. actual consequence:**
  - **Expected:** Unused default PocketBase file fields—especially unprotected public file fields accepting active content (`image/svg+xml`)—should not remain exposed on the staff auth collection. LineLedger's Laravel `users` table has no avatar upload feature.
  - **Actual:** `configureUsersCollection` modifies PocketBase's pre-seeded `users` collection without removing `avatar`. When public signup is opened (`registrations_enabled = true`), an unauthenticated `multipart/form-data` signup request can upload an SVG file into `users.avatar`, which PocketBase stores and serves without authentication or a file token at `/api/files/_pb_users_auth_/{recordId}/{filename}`.
- **Remediation:** Remove the `avatar` field from `users` (`users.Fields.RemoveByName("avatar")`) and clear `users.OAuth2.MappedFields.AvatarURL = ""` in a new ordered migration (or update `1795700001` before release). If avatars are ever introduced later, restrict MIME types strictly to raster formats (`image/jpeg`, `image/png`, `image/webp`) and enforce explicit size caps and CSP/sandbox headers.
- **Relevant verification:** Add an assertion in `migrations/migrations_test.go` that `users.Fields.GetByName("avatar") == nil`, and verify multipart signup with an `avatar` upload stores no file.

---

#### F-04 (High): Closed-signup hook is unreachable on native API requests, dropping `signup_blocked` telemetry
- **Evidence (source-observed):**
  - `migrations/1795700001_phase1_identity_collections.go:281-290`
  - [internal/auth/register.go:414-432](../internal/auth/register.go:414-432)
  - [internal/auth/auth_test.go:1336-1338](../internal/auth/auth_test.go:1336-1338), [internal/auth/auth_test.go:1435-1437](../internal/auth/auth_test.go:1435-1437)
  - PocketBase v0.42.3 source: `apis/record_crud.go:308-329` evaluates `CreateRule` and returns HTTP `400` *before* triggering `OnRecordCreateRequest` at `apis/record_crud.go:346`.
- **Expected vs. actual consequence:**
  - **Note on declarative rule correctness (verified):** Direct inspection of PocketBase's `core/record_field_resolver_runner.go:157-198` and `tools/search/filter.go:222` confirms that `@collection.site_settings.key ?= 'registrations_enabled' && @collection.site_settings.enabled ?= true` reuses the single join alias `__collection_site_settings` and therefore **does** evaluate against the same row (confirmed by `migrations/migrations_test.go:211-238` passing with `maintenance_mode = true`). Signup is genuinely closed by default.
  - **Actual defect:** Because `CreateRule` fails first at `apis/record_crud.go:327` with HTTP `400`, `OnRecordCreateRequest` at `internal/auth/register.go:414` **never executes** when `registrations_enabled = false`. As a result, `register.go:420-432` is dead code on native signup: blocked attempts never return `403 "Registration is currently closed."` and **never write `EventSignupBlocked` (`reason: "registrations_closed"`) to `security_events`**.
  - **False confidence in tests:** `TestSignupClosedByDefaultAndControlledOpen` masks this by accepting `res.status != 400 && res.status != 403` and never querying `security_events` for `signup_blocked`.
- **Remediation:** Either (a) keep the fail-closed `CreateRule` as defense-in-depth and emit `EventSignupBlocked` from a request middleware / custom signup endpoint before PocketBase's `CreateRule` executes, or (b) remove the unreachable `403`/telemetry branch from `OnRecordCreateRequest` if declarative `400` without security-log telemetry is the intended design. Update `auth_test.go` to assert exact status code and exact `security_events` rows.
- **Relevant verification:** Assert exact status (`403` if middleware/endpoint handles it, or `400` if declarative-only) and assert the presence (and metadata `reason=registrations_closed`) of the `security_events` record in `TestSignupClosedByDefaultAndControlledOpen`.

---

#### F-05 (High): Portal contact-link reconciliation state machine creates duplicate rows and orphans state on email change or resolution
- **Evidence (source-observed):**
  - [internal/auth/service.go:743-795](../internal/auth/service.go:743-795) (`EnrollPortalContact` only queries `status = 'active'` for the contact's prior link)
  - [internal/auth/service.go:799-870](../internal/auth/service.go:799-870) (`EnrollPortalContact` checks `contact_ref != {:contact}` and unconditionally inserts a new `reconciliation` link)
  - [internal/auth/service.go:1040-1069](../internal/auth/service.go:1040-1069) (`ResolvePortalLinkAmbiguity` overwrites `chosen` in a loop without revoking earlier duplicate rows for `chosenContactRef`, ignores prior active links for `chosenContactRef` under another email, and does not ensure `account.active = true`)
  - `migrations/1795700003_phase1_internal_identity_records.go:208-221` (unique partial indexes only cover `status = 'active'`, not `status = 'reconciliation'`)
- **Expected vs. actual consequence:**
  1. **Duplicate reconciliation rows:** Calling `EnrollPortalContact` repeatedly for a contact already in `reconciliation` under the same `(audience, company, email)` creates a brand-new `reconciliation` row on every call.
  2. **Stuck reconciliation rows after resolution:** When `ResolvePortalLinkAmbiguity` runs after duplicates exist, `for _, link := range links` sets `chosen = link` on each matching row (`service.go:1042-1044`) and only updates the final `chosen` row to `active`, leaving earlier duplicate row(s) permanently in `reconciliation` status.
  3. **Orphaned reconciliation after contact email change:** If a contact in `reconciliation` under email `A` is updated to email `B` via `EnrollPortalContact`, line 745 only searches `status = 'active'`, so the old `reconciliation` row under email `A` is never revoked—keeping email `A` wedged in reconciliation.
  4. **Unique-constraint failure on resolution:** If `chosenContactRef` already holds an `active` link under a different email in the same company, `ResolvePortalLinkAmbiguity` attempts to save `chosen` as `active` without revoking the other active link, failing on `idx_portal_links_active_contact`.
- **Remediation:**
  1. Add a unique partial index (or explicit transaction check) preventing multiple non-revoked rows for the same `(audience, company, contact_ref, account_id)`.
  2. In `EnrollPortalContact`, search prior links for `contact_ref` with `status != 'revoked'` so moving a contact out of a conflicted email revokes its old `reconciliation` row and re-evaluates whether the remaining contact is still ambiguous; if already in `reconciliation` for the same `account_id`, return idempotently instead of inserting a duplicate.
  3. In `ResolvePortalLinkAmbiguity`, revoke *all* other non-revoked links for `chosenContactRef` (including duplicates matching `chosenContactRef` and any active link under a different email) and ensure `account.Set("active", true)` when activating.
- **Relevant verification:** Add unit/integration tests in `internal/auth/auth_test.go` for: (a) idempotent re-enrollment while in `reconciliation`, (b) moving a conflicted contact to a new email, and (c) resolving ambiguity when `chosenContactRef` previously held another active link.

---

### Medium Severity

#### F-06 (Medium): Staff password policy downgrades from Laravel's production contract (`min(8)` vs. `min(12)` + complexity)
- **Evidence (source-observed):**
  - `migrations/1795700001_phase1_identity_collections.go:150-295` leaves PocketBase's default `PasswordField` unchanged (`Min: 8`, no complexity checks in PocketBase `core/field_password.go`).
  - Laravel contract: [app/Providers/AppServiceProvider.php:189-197](../old/app/Providers/AppServiceProvider.php:189-197) enforces `Password::min(12)->mixedCase()->letters()->numbers()->symbols()->uncompromised()` in production; documented in [docs/laravel-php-functionality-inventory.md](../docs/laravel-php-functionality-inventory.md) §4.1.
- **Expected vs. actual consequence:** Public signup and password reset accept weak 8-character single-class passwords (e.g. `12345678`), weakening credential strength relative to the Laravel production contract.
- **Remediation:** Configure `PasswordField.Min = 12` on `users` via an ordered migration, and enforce mixed-case + letter + number + symbol validation in `OnRecordValidate(CollectionUsers)` / password-reset confirmation hooks (with production-only compromised-password check wired alongside item 54 integrations).
- **Relevant verification:** Add negative tests in `internal/auth/auth_test.go` rejecting short (<12) and low-complexity passwords on both signup and password reset.

---

#### F-07 (Medium): `legal_acceptances` index is non-unique, and signup legal persistence is non-atomic and can silently write zero rows
- **Evidence (source-observed):**
  - `migrations/1795700003_phase1_internal_identity_records.go:347` (`col.AddIndex("idx_legal_acceptances_user_doc", false, ...)` — `unique=false`).
  - Laravel contract: [database/migrations/2026_06_07_140000_create_legal_acceptances_table.php:24](../old/database/migrations/2026_06_07_140000_create_legal_acceptances_table.php:24) (`$table->unique(['user_id', 'document_key', 'version'], 'legal_acceptances_unique')`).
  - [internal/auth/register.go:465-486](../internal/auth/register.go:465-486) calls `recordSignupLegalAcceptances` *after* `e.Next()` completes, logs errors only at `Warn`, and writes zero rows if `RequireLegalAcceptance: true` is used with empty `LegalTermsVersion`/`LegalPrivacyVersion`.
- **Expected vs. actual consequence:** Duplicate acceptance rows can be persisted for the same `(user, document_key, version)`. During public signup, if legal persistence fails (or versions are misconfigured empty), the user record is still committed and HTTP `200` is returned with missing legal evidence.
- **Remediation:** Replace `idx_legal_acceptances_user_doc` with a `unique=true` index in an ordered migration, fail closed when `RequireLegalAcceptance` is true without configured versions, and record signup legal acceptances inside the same transaction (or return an error rather than swallowing with `Warn`).
- **Relevant verification:** Add tests verifying duplicate `(user, document_key, version)` rejection, fail-closed behavior when `RequireLegalAcceptance: true` has blank versions, and atomicity on simulated legal-record write failure.

---

#### F-08 (Medium): `DataVersionCheck` lacks nil-app protection, compares raw JSON text rigidly, and has zero automated tests
- **Evidence (source-observed):**
  - [internal/web/readiness_pocketbase.go:49-64](../internal/web/readiness_pocketbase.go:49-64)
  - [cmd/lineledger/main.go:72-73](../cmd/lineledger/main.go:72-73)
  - [internal/web/readiness_pocketbase_test.go:1-79](../internal/web/readiness_pocketbase_test.go:1-79) and [cmd/lineledger/main_test.go](../cmd/lineledger/main_test.go) (grep confirms zero test references to `DataVersionCheck`)
- **Expected vs. actual consequence:**
  1. Unlike `DatabaseReadiness` (`readiness_pocketbase.go:70`) and `MigrationReadiness` (`readiness_pocketbase.go:94`), `DataVersionCheck(nil, 1)` panics with a nil-pointer dereference on `app.DB()`.
  2. `site_settings.value` is a PocketBase `JSONField` (`1795700001_phase1_identity_collections.go:106-109`). `DataVersionCheck` compares raw SQL text `version != strconv.Itoa(expected)`. If `data_version.value` is ever saved as a JSON string (`"1"` -> `"\"1\""` in SQLite) or with JSON whitespace via Dashboard/API, `/api/lineledger/health/ready` fails closed with `503` even though the version matches.
  3. Despite [migration/release-evidence.md:15](../migration/release-evidence.md:15) citing a manual `503` check for an incompatible marker, there is no automated test covering `DataVersionCheck` or `cmd/lineledger`'s readiness probe after applying migrations.
- **Remediation:** Guard `if app == nil`, decode `value` as JSON (accepting integer `expected`), and add automated tests in `internal/web/readiness_pocketbase_test.go` covering nil app, missing row, disabled row, mismatched version, malformed JSON, and matching version after `RunAppMigrations()`.
- **Relevant verification:** `go test ./internal/web ./cmd/lineledger -count=1` covering all `DataVersionCheck` branches.

---

#### F-09 (Medium): Upstream PocketBase `v0.42.3` `tools/cron` data race breaks `go test -race ./internal/auth` (wall-clock dependent) and poses shutdown risk
- **Evidence (runtime-observed + source-observed):**
  - Direct run of `go test -race ./cmd/lineledger ./internal/web ./internal/auth ./migrations -count=1` failed in `internal/auth` (`TestSuperuserSeparationAndLockedCollections`, `121.416s`) with:
    - `Write` in `ganigeorgiev.com/pocketbase/pocketbase/tools/cron.(*Cron).Stop()` at `tools/cron/cron.go:172` (`c.ticker = nil`), called from `internal/auth/auth_test.go:88` -> `ClearBootstrap()` -> `core/base.go:1445`
    - `Previous read` in `tools/cron.(*Cron).Start.func1.1()` at `tools/cron/cron.go:208` (`case t := <-c.ticker.C:`)
  - Root cause in PocketBase v0.42.3: `tools/cron/cron.go:42` creates `tickerDone` with buffer size `1`, so `c.tickerDone <- struct{}{}` (`cron.go:170`) does not synchronize with the ticker goroutine exiting before `c.ticker = nil` (`cron.go:172`).
  - Meanwhile, `go test -race ./internal/pbproof -count=1` passed (`41.343s`) in this run simply because none of its sub-apps happened to cross a `:00` wall-clock minute boundary between `OnServe()` and `Cleanup()`.
- **Expected vs. actual consequence:**
  - Any test suite calling `OnServe()` + `ClearBootstrap()` (`internal/auth`, `internal/pbproof`, `internal/web`, future Phase 2–6 suites) will intermittently fail under `-race` whenever execution crosses a `:00` minute mark—blocking reliable `-race` CI enforcement.
  - In production, calling `Cron.Stop()` / `ClearBootstrap()` (or restarting cron via `Cron.Start()`) while the ticker goroutine is active exhibits an unsynchronized write to `c.ticker = nil` while `c.ticker.C` is read, risking a shutdown/restart race or nil-pointer dereference panic.
- **Remediation:**
  1. Track an upstream PocketBase fix/upgrade beyond `v0.42.3` as a platform readiness gate before production launch (and check if newer `v0.42.x` / `v0.43.x` fixes `tools/cron` by capturing `ticker` as a local variable in `Start.func1`).
  2. In test helpers that do not test cron execution (`internal/auth/auth_test.go`, `internal/pbproof/harness_test.go`, `internal/web/routes_integration_test.go`), unbind `__pbCronStart__` (or avoid starting wall-clock cron during unit tests) so `go test -race ./...` can run deterministically in CI while still tracking the upstream fix.
  3. Update [migration/release-evidence.md:11](../migration/release-evidence.md:11) to reflect that the race affects `internal/auth` and all `OnServe()` tests, not only `internal/pbproof`.
- **Relevant verification:** Run `go test -race ./... -count=1` across minute boundaries once mitigated/upgraded.

---

#### F-10 (Medium): Company invitation flow allows inviting already-active members and logs spurious `company_member_joined` events
- **Evidence (source-observed):**
  - [internal/auth/service.go:409-513](../internal/auth/service.go:409-513) (`CreateInvitation` never checks if `normEmail` already has an active membership in `company_members`)
  - [internal/auth/service.go:636-660](../internal/auth/service.go:636-660) (`RedeemInvitation` keeps the existing active membership unchanged—silently dropping the invitation's role/sections—yet still marks `accepted_at` and logs `EventCompanyMemberJoined`)
  - Laravel contract: [app/Rules/UniqueCompanyInvitation.php:25-33](../old/app/Rules/UniqueCompanyInvitation.php:25-33) rejects inviting an existing member; [resources/views/pages/companies/⚡accept-invitation.blade.php:50-55](../old/resources/views/pages/companies/⚡accept-invitation.blade.php:50-55) only logs `CompanyMemberJoined` when `$membership?->wasRecentlyCreated`.
- **Expected vs. actual consequence:** Existing company members can be invited again; if they redeem the link, the invitation is consumed without applying the invited role/sections while emitting a false `company_member_joined` security audit entry.
- **Remediation:** In `CreateInvitation`, check whether an active `company_members` row already exists for `in.CompanyID` and any `users` record matching `normEmail`, returning a typed error (e.g. `ErrAlreadyMember`). In `RedeemInvitation`, only emit `EventCompanyMemberJoined` when a membership is newly created or reactivated from an inactive/revoked state.
- **Relevant verification:** Add tests in `internal/auth/auth_test.go` asserting `CreateInvitation` rejects active members and `RedeemInvitation` on an already-active member (e.g. invited before being added directly) does not emit a duplicate `company_member_joined` event.

---

#### F-11 (Medium): Migration `1795700001` `Down()` rollback is incomplete, and `companies.fiscal_year_start_month` allows invalid `0`
- **Evidence (source-observed):**
  - `migrations/1795700001_phase1_identity_collections.go:56-91`
  - `migrations/1795700002_phase1_company_and_policy_collections.go:114-119`
  - PocketBase v0.42.3 `core/field_number.go:149-156`: when `val == 0` and `f.Required == false`, `ValidateValue` returns `nil` without checking `Min`/`Max`.
  - [migrations/migrations_test.go:240-265](../migrations/migrations_test.go:240-265)
- **Expected vs. actual consequence:**
  1. Running `Down()` on `1795700001` deletes new collections and drops the 5 custom fields on `users`, but leaves `idx_users_email_nocase`, `name.Required = true`, custom token durations, `AuthAlert.Enabled = true`, custom email templates, and `settings.Batch.Enabled = false` mutated. `TestPhase1MigrationsFreshInstallIdempotentAndReversible` does not assert that `users` and settings are cleanly restored.
  2. Creating a `companies` record without setting `fiscal_year_start_month` (as `auth_test.go:205-218` already does) silently persists `0`, bypassing `Min: 1, Max: 12`. If future accounting/reporting code reads `fiscal_year_start_month` assuming `1..12`, `0` causes silent fiscal-year miscalculation or panics.
- **Remediation:** Restore `users` settings/indexes/templates cleanly in `1795700001`'s `Down()` (and assert restoration in `migrations_test.go`). For `companies.fiscal_year_start_month`, either make the field `Required: true` (defaulting to `1` in company creation hooks/services) or explicitly validate/default `0 -> 1` in a `companies` create hook before Phase 2 company creation lands.
- **Relevant verification:** Extend `migrations/migrations_test.go` to verify `Down()` restores `users` defaults and that `companies` rejects or defaults invalid `fiscal_year_start_month = 0`.

---

#### F-12 (Medium): CI omits Go verification and backend paths; parity checker only audits web route names (not URIs/methods)
- **Evidence (source-observed):**
  - [.github/workflows/migration-parity.yml:8-53](../.github/workflows/migration-parity.yml:8-53): `paths` triggers include `internal/**` but exclude `cmd/**`, `migrations/**`, `go.mod`, and `go.sum`. The workflow runs the Python manifest checker and has no Go checks.
  - [migration/check_parity_manifest.py:424-560](../migration/check_parity_manifest.py:424-560): `source_audit()` parses web route files using `->name('...')` only; it does not cross-check web route URIs, HTTP methods, middleware, or unnamed `Route::redirect(...)` declarations (`routes/docs.php:6`, `routes/settings.php:8`) against `parity-manifest.yaml`.
  - [migration/parity-manifest.yaml:140-144](../migration/parity-manifest.yaml:140-144): `fixtures.qb-full-history` is marked `status: available` even though IIF reconstruction is still open (per `release-evidence.md:9`), while `fixtures.large-qb-import` and `fixtures.reports-golden` remain `status: planned, path: null` despite `quickbooks-large-import.json` and `representative-ledger.json` existing in `migration/oracles/golden/`.
- **Expected vs. actual consequence:** Go backend regressions (`go vet`, `go test`, `gofmt`) are completely unguarded in CI, and URI/method drift on Laravel web routes goes undetected by the parity checker. Marking `fixtures.qb-full-history` `available` while leaving `fixtures.large-qb-import` `planned` can confuse release-readiness tracking unless the boundary (smoke vs. production-scale and CSV vs. IIF reconstruction) is explicit.
- **Remediation:**
  1. Add a Go CI job running `gofmt -l`, `go vet ./...`, and `go test ./... -count=1` on PRs touching `cmd/**`, `internal/**`, `migrations/**`, `go.mod`, `go.sum`.
  2. Strengthen `check_parity_manifest.py` (or add a CI step against Laravel's `route:list --json`) to audit web URIs, HTTP methods, and redirects, not just route names.
  3. Clarify in `parity-manifest.yaml` fixture descriptions/notes why `fixtures.large-qb-import` and `fixtures.reports-golden` remain `planned` (pending full scale rehearsal / full report-calculator catalog) and note that `fixtures.qb-full-history` still needs an IIF reconstruction scenario before Phase 5 sign-off.
- **Relevant verification:** Run both CI commands locally (`python3 migration/check_parity_manifest.py` + Go vet/test) and confirm PR path coverage.

---

#### F-13 (Medium): QuickBooks oracle suite omits key Laravel import paths and edge cases, creating false-confidence risk if treated as complete QuickBooks parity
- **Evidence (source-observed):**
  - [migration/oracles/src/ScenarioRunner.php:370-620](../migration/oracles/src/ScenarioRunner.php:370-620), [ScenarioRunner.php:2262-2279](../migration/oracles/src/ScenarioRunner.php:2262-2279)
  - [migration/oracles/bin/run.php:292-298](../migration/oracles/bin/run.php:292-298)
  - Laravel source: [app/Jobs/ReplayGeneralLedgerImport.php](../old/app/Jobs/ReplayGeneralLedgerImport.php), [app/Services/Migration/Importers/TrialBalanceImporter.php](../old/app/Services/Migration/Importers/TrialBalanceImporter.php), [app/Services/Migration/Importers/OpenInvoicesImporter.php:225-229](../old/app/Services/Migration/Importers/OpenInvoicesImporter.php:225-229), [app/Services/Migration/QuickBooksMigrationService.php:177-187](../old/app/Services/Migration/QuickBooksMigrationService.php:177-187), [app/Services/Migration/Csv/StreamingGeneralLedgerReader.php](../old/app/Services/Migration/Csv/StreamingGeneralLedgerReader.php), [app/Services/Migration/QuickBooksDocumentReconstructor.php](../old/app/Services/Migration/QuickBooksDocumentReconstructor.php)
- **Expected vs. actual consequence:** See Section 4 for the full matrix. In brief:
  1. None of the 6 oracle scenarios exercise `preview()` (dry-run validation, 200-row cap, zero DB mutation).
  2. Full-history scenarios invoke `GeneralLedgerReplayImporter::commit()` directly and call `ContactLinkBackfiller::backfill()` manually, bypassing `ReplayGeneralLedgerImport` (queued execution, `step_results` progress writes, Account Listing attachment, and uploaded-file cleanup).
  3. IIF document reconstruction is not yet covered (`quickbooks-full-history-iif` runs with `reconstructDocuments: false`).
  4. Fixtures do not cover Windows-1252/BOM QuickBooks Desktop exports, Journal CSVs without `Trans #`, duplicate document-number disambiguation, negative deposit lines, `useOriginalDates: false`, or `TrialBalanceImporter` control-account rejections (AR/AP/Inventory/Accumulated Depreciation).
  5. `ScenarioRunner::quantity()` / `decimal()` (`ScenarioRunner.php:2262-2279`) cast decimal strings through `(float)` before formatting, which risks precision loss on very large numbers.
  6. `migration/oracles/bin/run.php:292-298` only drops disposable MySQL schemas via `register_shutdown_function`, which does not fire on `SIGINT`/`SIGTERM` (an interrupted MySQL run leaves an orphaned schema).
- **Remediation:** Add companion oracle scenarios/fixtures covering `preview()`, IIF reconstruction, `ReplayGeneralLedgerImport` job execution, Windows-1252/no-`Trans #`/negative-deposit/duplicate-doc-number inputs, `TrialBalanceImporter` rejections, and `useOriginalDates: false`; format `quantity()`/`decimal()` with string/bcmath logic instead of `(float)`; and add `pcntl_signal` cleanup (when `pcntl` is available) in `run.php`.
- **Relevant verification:** Run `php migration/oracles/bin/run.php --driver=sqlite --verify` and `--driver=mysql --verify` in an environment with Composer dependencies installed.

---

### Low Severity

#### F-14 (Low): `routes_integration_test.go` does not mount PocketBase's `/_/` Dashboard, and `internal/web/README.md` overstates `405` on PocketBase's router
- **Evidence (source-observed):**
  - [internal/web/routes_integration_test.go:24-56](../internal/web/routes_integration_test.go:24-56), [routes_integration_test.go:140-148](../internal/web/routes_integration_test.go:140-148)
  - [internal/web/README.md:74](../internal/web/README.md:74) vs. PocketBase v0.42.3 `apis/serve.go:84` and `tools/router/router.go:68-72`
- **Expected vs. actual consequence:** `TestRoutesRespectPocketBaseReservations` builds `apis.NewRouter(app)` without `apis.Serve`'s `/_/{path...}` Dashboard route, so `/_/collections` only tests the SPA's own `404` exclusion rather than true coexistence with the live Dashboard handler. Separately, `internal/web/README.md:74` documents `405` with `Allow: GET, HEAD` for non-GET/HEAD requests, which holds for standalone `NewSPAHandler`, whereas through `web.RegisterSPA` (`r.GET("/{path...}", ...)`) PocketBase's method-less `/` fallback handles non-GET requests with JSON `404`.
- **Remediation:** Register a `/_/{path...}` handler (matching `apis/serve.go:84`) in `routes_integration_test.go` to prove the Dashboard serves `200` alongside `RegisterSPA`, and clarify standalone vs. PocketBase-router non-GET status in `internal/web/README.md`.
- **Relevant verification:** `go test ./internal/web -count=1`.

---

#### F-15 (Low): Case-only self email change passes validation and sends a redundant confirmation email
- **Evidence (source-observed):**
  - [internal/auth/register.go:560-577](../internal/auth/register.go:560-577)
  - PocketBase v0.42.3 `apis/record_auth_email_change_request.go:74` validates `newEmail` with case-sensitive `validation.NotIn(record.Email())` prior to `OnRecordRequestEmailChangeRequest`.
- **Expected vs. actual consequence:** Requesting an email change from `alice@example.test` to `ALICE@EXAMPLE.TEST` bypasses PocketBase's `NotIn` check, gets lowercased in the hook, sends a confirmation email to the same address, and writes a noisy `email_change_requested` event.
- **Remediation:** In `OnRecordRequestEmailChangeRequest(CollectionUsers)`, compare `NormalizeEmail(e.NewEmail) == NormalizeEmail(e.Record.Email())` and return `400 Bad Request` before `e.Next()`.
- **Relevant verification:** Add a test case in `TestNativeVerificationPasswordResetAndEmailChange` rejecting a case-only self email change with `400` and `0` emails sent.

---

#### F-16 (Low): Direct Dashboard deactivation (without `tokenKey` rotation) leaves PocketBase system auth collections (`_authOrigins`, `_mfas`, `_otps`) accessible to existing tokens
- **Evidence (source-observed):**
  - PocketBase v0.42.3 `migrations/1640988000_init.go:124-126, 163-165, 209-212`: `_mfas`, `_otps`, and `_authOrigins` use `ownerRule := "@request.auth.id != '' && recordRef = @request.auth.id && collectionRef = @request.auth.collectionId"` (including `DeleteRule` on `_authOrigins`), with no `@request.auth.active = true` check.
  - [internal/auth/service.go:198-229](../internal/auth/service.go:198-229) (`SuspendStaff` properly rotates `tokenKey` and clears challenges, mitigating tokens whenever Go service helpers are used, but direct PocketBase Dashboard edits to `users.active` or `disabled_at` do not).
- **Expected vs. actual consequence:** If an operator disables a staff or portal record directly via the PocketBase Dashboard without manually rotating `tokenKey`, `users` List/View rules block immediately, yet existing tokens can still list `_mfas`/`_otps`/`_authOrigins` or delete `_authOrigins` until token expiry.
- **Remediation:** Add an `OnRecordUpdate` hook on `users`, `customer_portal_accounts`, and `employee_portal_accounts` that automatically rotates `tokenKey` and deletes pending MFAs/OTPs whenever `active` becomes `false`, `disabled_at` becomes non-empty, or `has_active_link` becomes `false`.
- **Relevant verification:** Add a test updating `users.active = false` directly via `app.Save` (simulating a Dashboard edit) and asserting prior tokens immediately receive `401` on `/api/collections/_authOrigins/records`.

---

#### F-17 (Low): Minor status/documentation discrepancies against source
- **Evidence (source-observed + runtime-observed):**
  1. [migration/oracles/src/ScenarioRunner.php:118](../migration/oracles/src/ScenarioRunner.php:118) and [migration/oracles/golden/quickbooks-large-import.json](../migration/oracles/golden/quickbooks-large-import.json) describe the scenario as `"2,000-transaction"`, whereas `buildLargeQuickBooksCsv()` (`ScenarioRunner.php:799-805`) generates and snapshots **2,001** transactions (`L-000000` opening deposit + `L-000001..L-002000`; `release-evidence.md:9` correctly says `2,001`).
  2. [migration/release-evidence.md:11](../migration/release-evidence.md:11) attributes the upstream cron race only to `internal/pbproof`, whereas our run observed it failing `internal/auth` (**F-09**).
  3. [migration/release-evidence.md:15](../migration/release-evidence.md:15) states an incompatible `data_version` returned `503` (manual run), without noting that `DataVersionCheck` has zero automated tests (**F-08**).
  4. [migration/release-evidence.md:9](../migration/release-evidence.md:9) cites `102 tests and 529 assertions` passing for the targeted migration/oracle/proof suite. By source inspection, `tests/Feature/Migration/` (12 files), `tests/Feature/MigrationOracle/` (1 file), and `tests/Feature/Proof/` (5 files) contain `106` `test()`/`it()` definitions total (consistent with `102` when running the 3 ledger proof calculator tests instead of all 5 files in `tests/Feature/Proof/`), but this could not be runtime-verified in this checkout due to missing `vendor/`.
- **Remediation:** Align the `2,000` vs. `2,001` description, update `release-evidence.md` for `F-08`/`F-09`, and record the exact Pest command/filter used for the `102 tests / 529 assertions` evidence line.

---

## 4. QuickBooks Compatibility & Oracle Comparison

### Reference Fixtures vs. Target Importer Boundary
- **Current state:** All QuickBooks import code in the repository is **Laravel/PHP** (`app/Services/Migration/*`, `app/Jobs/ReplayGeneralLedgerImport.php`, `resources/views/pages/migration/⚡import.blade.php`). The six scenarios in `migration/oracles/` are **reference oracle snapshots** of that Laravel behavior. **Zero Go QuickBooks importer code (`internal/qbimport`) exists yet** (intentionally pending Phase 5 items `60–63`).

### Fixture Coverage vs. Actual Laravel Behavior vs. Phase 5 Mandate (Items 60–67)

| Capability / Behavior | Current Laravel Source | Covered by 6 Oracle Fixtures? | Phase 5 Mandate (Plan Items 60–67) |
|---|---|---|---|
| **Opening-balance 12-step wizard** (CoA, control mapping, customers, vendors, items, open invoices, open bills, inventory opening, fixed assets, trial balance, review & lock) | [QuickBooksMigrationService.php](../old/app/Services/Migration/QuickBooksMigrationService.php), `Importers/*`, [⚡import.blade.php](../old/resources/views/pages/migration/⚡import.blade.php) | **Partial:** `quickbooks-opening-balance` exercises commit of all 9 steps + control remap + final lock (`trial_balance` balanced at `4578750` cents). **Missing:** `preview()`, `TrialBalanceImporter` rejection of AR/AP/Inventory/AccumDep, `useOriginalDates: false`, error-abort rollback. | Full parity across both modes; exact cent/quantity/aging match (items 60–62). |
| **Native QuickBooks exports** (Account Listing with `·` codes & `:` sub-accounts, Customer/Vendor Contact List, Open Invoices report) | `ChartOfAccountsImporter`, `AbstractContactImporter`, `OpenInvoicesImporter`, `QuickBooksAccountLabel` | **Yes (happy path):** `quickbooks-opening-balance` & `quickbooks-full-history-reconstruction` use native Account Listing, Customer/Vendor, and Open Invoices formats. **Note Laravel quirk:** `OpenInvoicesImporter.php:225-229` mutates `$this->autoCreateMissingCustomers = true` without resetting across calls on a shared instance—Go must keep per-run state immutable. | Must accept real QuickBooks native formats + template CSVs without regressions (item 60–62). |
| **Full-history Journal CSV replay** (multi-file chronological sort, dedupe, 1–2¢ rounding tolerance, zero-dollar skip, lock-date rejection, diagnostics) | `GeneralLedgerReplayImporter`, `StreamingGeneralLedgerReader`, `AccountResolver` | **Partial:** `quickbooks-full-history-journal-csv` covers multi-file, overlap dedupe, 1¢ rounding, zero-dollar skip, diagnostics, and locked-company rejection. **Missing:** `preview()`, Windows-1252/BOM input, CSV without `Trans #` column, Account Listing type hints attached at replay time. | Full streaming parity, durable progress, interruption/resume (items 60–63). |
| **Full-history IIF replay** (`!ACCNT` types, `TRNS/SPL/ENDTRNS`) | `StreamingGeneralLedgerReader` (`FORMAT_IIF`), `GeneralLedgerReplayImporter` | **Partial:** `quickbooks-full-history-iif` covers journal-only replay (`reconstructDocuments: false`). **Missing:** IIF document reconstruction (explicitly listed as open in `release-evidence.md:9`). | Both Journal CSV and IIF full compatibility including reconstruction (item 61). |
| **Document reconstruction** (7 types: Invoice, Credit Memo, Receipt, Bill, Bill Payment, Deposit, Cheque; oldest-first application; contact backfill; fallback to JE) | `QuickBooksDocumentReconstructor`, `ContactLinkBackfiller` | **Strong for CSV happy path:** `quickbooks-full-history-reconstruction` covers all 7 document types (`19` reconstructed + `4` fallback JEs), oldest-first applications, contact backfill, independent open invoices/bills, duplicate replay idempotency, rollback + re-import, and both lock choices. **Missing:** IIF reconstruction, duplicate doc-number disambiguation, negative deposit lines, multi-line tax/discount edge cases. | Full parity across all 7 document types + oldest-first application + fallback diagnostics (item 61). |
| **Queued job execution, progress polling & upload cleanup** | `ReplayGeneralLedgerImport` (100 MB/file upload limit, backups disk storage, `step_results` progress, temp file delete) | **Not covered:** Oracle runner calls `GeneralLedgerReplayImporter::commit()` directly and runs `ContactLinkBackfiller` manually. | Durable Go job runner with progress, resumability, and cleanup (items 52, 60, 61.3). |
| **Full-history rollback & audit trail** | `QuickBooksMigrationService::rollbackFullHistory()` (`QuickBooksMigrationService.php:177-187`) deletes *all* company entries with `source_external_id IS NOT NULL` under `AuditMute::silence` (not scoped to `run_id`, no audit log!). | `quickbooks-full-history-reconstruction` snapshots Laravel's current rollback (which leaves open invoices/bills intact because they lack `source_external_id`). | **Intentional improvement mandated by plan item 61.4:** Go rollback MUST be scoped to records created by the specific `run_id` and MUST record an audit event—do **not** clone Laravel's unscoped/muted rollback bug. |
| **Scale / large QuickBooks import** | Same streaming importer | **Smoke only:** `quickbooks-large-import` generates 2,001 synthetic transactions (~331 KB CSV, journal-only, `reconstructDocuments: false`). | Production-shaped multi-year, 100 MB / 10k+ transaction rehearsal with interruption & retry (items 01, 63, 66). |

---

## 5. Verification of Status & Test Claims + Commands Run

All commands below were executed on `/Volumes/mini512/Go Projects/lineledger` on `2026-11-26` (Go `1.27.3` darwin/arm64, PocketBase `v0.42.3`, PHP `8.5.9`) without touching any live DB, accounts, or code.

| Check / Command | Exit Code | Observed Result |
|---|---|---|
| `gofmt -l cmd internal migrations` | `0` | Empty output (all Go files properly formatted). |
| `go vet ./...` | `0` | Clean, zero diagnostics. |
| `go test ./... -count=1` | `0` | **All 5 packages PASS:** `cmd/lineledger` (`0.283s`), `internal/auth` (`12.020s`), `internal/pbproof` (`3.365s`), `internal/web` (`0.292s`), `migrations` (`0.431s`). |
| `go test -race ./cmd/lineledger ./internal/web ./internal/auth ./migrations -count=1` | `1` | `cmd/lineledger` PASS (`1.287s`), `internal/web` PASS (`1.376s`), `migrations` PASS (`3.434s`), **`internal/auth` FAIL (`121.416s`)** in `TestSuperuserSeparationAndLockedCollections` (`WARNING: DATA RACE` in upstream PocketBase `tools/cron/cron.go:172` vs `:208` triggered during `ClearBootstrap()` at `internal/auth/auth_test.go:88`). |
| `go test -race ./internal/pbproof -count=1` | `0` | PASS (`41.343s`) on this run (wall-clock minute boundary not crossed during individual sub-app lifetimes; race remains latent per **F-09**). |
| `python3 migration/check_parity_manifest.py --manifest migration/parity-manifest.yaml` | `0` | **PASS** — `web_routes 363/363`, `api_operations 143/143`, `api_public_documents 1/1`, `mcp_*` all match, `features 26/26`, `commands 28/28`, `scheduled_tasks 13/13`, `queued_jobs 10/10`, `exports 39/39`, `redirects 3/3`, `package_registrations 79/79`; `Rows: planned=675; release_blockers=663; unique_keys=675; planned_tests=675; fixtures=18`. |
| `python3 migration/check_parity_manifest.py --manifest migration/parity-manifest.yaml --release` | `1` | **FAIL (expected):** `679 error(s)` (`663` release-blocking rows still `planned` + `16` referenced fixtures still `planned`; `fixtures.qb-opening-balance` and `fixtures.qb-full-history` are `available`). |
| `php migration/oracles/bin/run.php --driver=sqlite --verify` | `2` | **Not runnable in this checkout:** `vendor/autoload.php is missing. Install the Laravel dependencies first (composer install).` (Honored read-only constraint; did not install `vendor/`.) |
| `DB_CONNECTION=sqlite DB_DATABASE=:memory: ./vendor/bin/pest tests/Feature/MigrationOracle` | `127` | **Not runnable in this checkout:** `./vendor/bin/pest` absent because `vendor/` is not installed. |
| `git status --short` | `0` | Verified working tree untouched prior to creating this report. |

---

## 6. Known Missing Plan Items (Intentionally Pending — Not Defects)

The following items from [docs/pocketbase-migration-plan.md](../docs/pocketbase-migration-plan.md) are intentionally unimplemented at the current Phase 0 / partial Phase 1 checkpoint and are **not** counted as defects above:

- **Phase 0 open oracle families (Item 01):** IIF document reconstruction snapshot; regional/payroll/tax fixtures (`quebec-payroll`, `us-1099`, `uk-vat-statutory`); `restricted-funds-cross-company`; `role-matrix`, `identity`, `portal-customer`, `api-v1`, `mcp`, `jobs`, `files-inbox`, `tenant-bundle`, `public-smoke`, full `reports-golden` catalog, and production-scale `large-qb-import` rehearsal.
- **Phase 0/1 sign-offs (Item 03):** Product/security identity approvals, first-company reconciliation & posting-boundary sign-off, and backup/restore rehearsal (all properly marked `Pending` in `release-evidence.md`).
- **Phase 1 remaining items:**
  - **Item 12 (remaining HTTP/UI & config seams):** Application HTTP endpoints for step-up actions, invitation create/accept/cancel, logout-all, portal enrollment/reconciliation UI/API; wiring `auth.Options` (`TurnstileVerifier`, `RequireLegalAcceptance`, legal versions) in `cmd/lineledger/main.go` alongside items `14`/`54`; operator site-admin bootstrap command (`cmd/lineledger`).
  - **Item 13:** Access Policy Manifest, tenant/section/role authorization middleware, native `user_preferences` self-owned rules and field allowlists, and `internal/access` principal resolver.
  - **Item 14:** Company picker/setup wizard, jurisdiction defaults, soft-delete/restore, legal acceptance gate & endpoints, invitations UI/mail delivery.
  - **Item 15–16:** SMTP/mail configuration & templates beyond initial auth stubs, production deployment packaging, TLS/reverse-proxy/operator network allowlist, and platform backup/restore rehearsal.
- **Phase 2–6 (Items 20–67):** Accounting core, ledger/journals/posting engine, edit locks, sales/purchases/banking/inventory/assets/payroll/tax/nonprofit/reporting/documents/inbox, Vue 3 SPA (`web/`), REST API v1, MCP servers & Fosite OAuth, durable jobs/outbox, Stripe/FX/Turnstile/AI/inbound-email integrations, Go QuickBooks importers (`internal/qbimport`), tenant backup bundle, and cutover rehearsal.

---

## 7. Usability & Maintainability Improvements

1. **Test ergonomics for `-race` (`internal/auth/auth_test.go`):** Even apart from the PocketBase `tools/cron` race (**F-09**), `internal/auth` takes `~121s` under `-race` because `createStaff` runs default-cost bcrypt inside 55 concurrent race trials over pure-Go `modernc.org/sqlite`. Reducing password-hashing cost in test-only helpers (or reusing fewer pre-hashed staff records across non-rate-limited trials) and disabling `__pbCronStart__` in non-cron tests will cut `-race` runtime dramatically and make local/CI race checks practical.
2. **Explicit `cmd/lineledger` startup & readiness test:** Extract `newApp(webDir string)` from `cmd/lineledger/main.go:run()` so `cmd/lineledger/main_test.go` can run an in-process integration test booting migrations + `auth.Register` + `web.RegisterHealthRoutes` + `DataVersionCheck` + `web.RegisterSPA` without spawning a subprocess.
3. **Share auth-collection constants between `migrations/` and `internal/auth/`:** Collection names (`users`, `customer_portal_accounts`, `employee_portal_accounts`, `site_settings`, etc.), role lists, section lists, and token lifetimes are currently duplicated across `migrations/1795700001..3` and `internal/auth/constants.go`. Extracting a small shared schema constants package (or adding a cross-package parity test) prevents silent drift as Phase 2+ collections are added.
4. **Clearer operator error detail in readiness logs:** `internal/web/health.go:96-99` intentionally hides check errors from HTTP callers (good security practice), but currently discards `err` without logging it server-side. Logging failed readiness check errors at `Warn` level makes `503` debugging during deployments/migrations far easier without leaking details in the HTTP response.
5. **Oracle runner UX:** Add a `--check-deps` or clearer early note in `migration/oracles/README.md` reminding reviewers on fresh checkouts that `vendor/` is required for PHP execution, and support `SIGTERM`/`SIGINT` cleanup hooks in `migration/oracles/bin/run.php` for disposable MySQL schemas.
