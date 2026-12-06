# Lane notes: last parts (leftovers D)

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-716a61b4-106006f80fbc7ce2`
Base: `2000365e feat(pocketbase): insight card, currency page, paid-cache integrity, coverage lists`
Uncommitted, as requested. Only this worktree was edited.

US-only, English-only. Nothing in this lane touched `feature.identity-staff`,
contacts, lists, sales, edit locks, period override, cheques, tax overrides, or
the site-admin company purge in `internal/admin`.

## 1. Durable QuickBooks general-ledger replay and the import feature

Laravel: `App\Jobs\ReplayGeneralLedgerImport` is a 3600-second `ShouldQueue` job.
It stages source files on the backups disk, copies them locally for the run,
writes progress into `step_results['general_ledger']`, resumes safely after a
worker dies, deletes the staged files when it finishes, backfills contact links
after reconstruction, and fails only when nothing committed and errors exist.
It is only ever executed by the queue worker.

Done:
- `internal/ledger/quickbooks_worker.go` is now one handler registered by
  `QuickBooksHandlers()` and bound into the single `internal/jobs` pool from
  `cmd/lineledger/main.go`. `POST .../general-ledger/jobs/{id}/run` is gone;
  there is no second worker over `ll_jobs`.
- `EnqueueQuickBooksReplayJob` saves the visible QuickBooks job, the queued
  `general_ledger` step status, the started audit row and the durable
  `jobs.Enqueue(txApp, jobs.Job, ...)` intent in one transaction. The durable
  intent is a separate `ll_jobs` row of kind `quickbooks.replay`, so the item
  the wizard polls is not confused with the worker lease.
- The handler marks the item running, reads and parses staged files outside
  every write transaction, and passes a `CheckFence` into
  `CommitQuickBooksReplay`. Inside each posting transaction the fence rechecks
  the durable pool lease, the migration run status/fencing token and the item
  status. A killed worker therefore stops before its next commit and the next
  pool lease resumes from the per-transaction source fingerprints.
- Retry is the pool's normal 3-attempt rule. `quickbooks.replay_started`,
  `quickbooks.replay_completed`, `quickbooks.replay_failed` and
  `quickbooks.replay_canceled` audit rows are written in the same transaction
  as the state change.
- Cancellation (`CancelQuickBooksReplayJob`) marks a queued/running item
  canceled. A queued intent never executes; a running worker stops before its
  next commit. The migration run stays `in_progress`, the staged uploads stay in
  place and the `general_ledger` step is `canceled`, so the user can start again.
- `POST .../general-ledger/commit` now stages all files and enqueues this job
  instead of posting in the request. Preview stays synchronous because it
  writes nothing.
- `QuickBooksImportView.vue` starts the replay, polls it, shows processed rows,
  cancels it, retries a failed one and resumes polling from the run's stored
  `general_ledger.job_id` after a reload.
- Tests: `TestQuickBooksLargeImport2001TransactionsMatchesGoldenOracle`,
  `TestQuickBooksLargeImportProductionScaleAndInterruptedRetry` (12,000 unique
  transactions in three overlapping files; the real durable lease is expired
  after 1,000 commits, a replacement lease resumes, one entry per fingerprint
  and a completed audit chain), and
  `TestQuickBooksRunningReplayCancelLeavesResumableState` (running cancel, run
  and uploads remain, restart finishes without double posting). HTTP enqueue,
  poll, tenant isolation and queued-cancel/no-run are covered by
  `TestQuickBooksReplayJobsRoutesEnqueueRunFenceAndAuthorize`; the commit route
  is covered by `TestQuickBooksReplayAndTrialBalanceRoutes`.
- `migration/quickbooks-parity.yaml` now points `history.queued_retry` at the
  pool test and has a `history.queued_cancel` row.

Remaining differences:
- Laravel deletes staged files after any failure; this port keeps them after a
  failure and after a cancel so the operator can retry without re-uploading.
  Success still deletes them, matching Laravel's cleanup.
- The item's `progress_done` is "rows processed" (committed plus duplicate
  skipped), matching Laravel's progress callback; it is not a count of rows
  committed by the latest attempt.

## 2. Audited retention and purge

Laravel has exactly these custom retention/purge paths:

| Laravel path | Schedule/config | Go state |
| --- | --- | --- |
| `backups:prune-expired` (`PruneExpiredBackupsCommand`) | daily 00:00 UTC in `routes/console.php`; seven-day `expires_at` set by the queued exporter | already ported in `internal/backup/operations.go`; registered in `cmd/lineledger/main.go` |
| `edit-locks:prune` (`PruneEditLocksCommand`) | daily 00:00 UTC; `edit_locks.prune_after_days`, default 7 (`EDIT_LOCKS_PRUNE_AFTER_DAYS`) | already ported in `internal/editlock` |
| `PurgeCompany` action | site-admin company purge | already ported in `internal/admin`; not changed |

No Laravel prune/retention command was missing. What was missing was proof:
- `TestExpiredBackupRetentionKeepsRowAndDeletesArchive` drives a real archive
  file and rows through `Operations.Prune`: the expired file is deleted, the row
  becomes `expired` with `archive`/`archive_sha256` cleared and is kept as the
  request trail; an unexpired archive and a repeat sweep are untouched.
- `TestRetentionInventoryMatchesLaravel` pins the command name and seven-day
  retention.
- `TestRetentionConfigMatchesLaravelDefaultsAndOverrides` pins the seven-day
  edit-lock default, the environment override and the midnight job/expression.
- The audit chain and `ll_audit_rows` are append-only and are not pruned, as
  Laravel's chain is not pruned.

Remaining difference: Laravel's backup prune also accepts rows already marked
`Expired`; the Go sweep selects `ready`, `preview` and `failed` rows by expiry,
which covers the installs this port creates.

## 3. Mail parity, Turnstile and notification rules

### Turnstile

Laravel `config/turnstile.php` protects exactly three POST routes:
`register.store` fail-closed, `login.store` fail-open and `password.email`
fail-open. It is inert unless `TURNSTILE_ENABLED` is true and both keys are
present, uses `PUBLIC_TURNSTILE_SITE_KEY` as a site-key fallback, posts to
Cloudflare's siteverify endpoint with `TURNSTILE_TIMEOUT` (default 5 seconds),
and fails closed when Cloudflare is unreachable unless the route is fail-open.
A token Cloudflare actively rejects always fails. Portal forms are not in
Laravel's protected list, so they are not protected here either.

Done:
- `internal/auth/turnstile.go` implements that configuration, the three form
  policies, a bounded form POST local fake verifier test, and inert behaviour
  when either key is missing or `TURNSTILE_ENABLED=false`. A blank token always
  fails; only a transport error or 5xx can fail open.
- The signup and staff login hooks call it before their write transactions. The
  password-reset token is checked by a route middleware before PocketBase looks
  up the email, because PocketBase otherwise answers an unknown address with
  204 before its request hook and a missing token would become an existence
  oracle. The site key is published by
  `GET /api/lineledger/public-config` only while Turnstile is active.
- `web/src/components/TurnstileWidget.vue` renders only when the server
  publishes a site key; register, login and forgot-password send
  `turnstileToken` in the same request. Tests cover the token body and the
  disabled/inert case.
- The SPA CSP is emitted by the Go server. Turnstile's
  `https://challenges.cloudflare.com` is added to `script-src`, `frame-src` and
  `connect-src` only when active. The Caddy example no longer duplicates the
  header (two policies intersect).
- Tests: `TestTurnstilePolicyConfigurationFailOpenAndHTTPVerifier`,
  `TestTurnstileGatesLoginAndPasswordResetWithLaravelPolicy`,
  `TestSignupClosedByDefaultAndControlledOpen`,
  `TestPublicConfigOnlyPublishesConfiguredTurnstileSiteKey`,
  `TestContentSecurityPolicyAddsTurnstileOnlyWhenConfigured`,
  `TestSPAShellCarriesTheConfiguredCSP`,
  `TestPublicConfigRouteIsAnonymousAndNoStore`,
  `web/src/auth/public-config.test.ts` and the auth-view/API tests.

Authentication change: when Turnstile is configured, staff login and password
reset now require a valid token before the password/reset step. This is a new
requirement, not a weakening. API keys and AI approval still require the
PASSWORD; no emailed code replaced one.

### Notifications

`internal/maintenance/notification_parity_test.go` parses all 20 Laravel
notification classes and compares each with the Go sender: exact subject
template, Laravel queue/inline class, recipient routing evidence and the link
fragment. The same file's execution neighbours drive the actual mail paths
(operator alerts, support, Stripe, time off, reports, sales).

Differences found and fixed:
- `LedgerIntegrityAlert` subject is now Laravel's exact
  `LineLedger: ledger integrity check failed`; recipients use
  `LEDGER_INTEGRITY_ALERT_EMAIL`, then the exchange-rate address, then active
  site admins; it is one inline attempt (`MaxAttempts: 1`).
- `ExchangeRateHealthAlert` now includes the `/health/fx` link and one attempt.
- `FailedJobsAlert` and `SecurityAnomalyAlert` use one attempt, matching
  Laravel's deliberately unqueued infrastructure alarms.
- `ScheduledTaskFailedAlert` was missing: `internal/jobs` now calls a terminal
  failure observer registered by `internal/maintenance`. A `cron:` job that
  reaches terminal failure queues `LineLedger: scheduled task failed — <command>`
  to the ops address/site-admin fallback with one attempt. It does not fire for
  user-facing queued jobs.
- `StripeConnectionBrokenNotification` linked to the wrong page; it now links
  `/settings/companies/{slug}`.
- `NewDeviceLoginNotification` now links `/settings/security` through a new
  collection-template migration (subject was already exact).
- Report email's default subject is `{report} from {company}`.
- Invoice reminders link to the portal invoice, not just the portal root.
- Support activity subjects use Laravel's `#<ticket>`/`— <subject>` shape.
- Inline alerts now complete their fan-out job successfully after queueing the
  durable alert; returning a permanent failure there would have wrongly tripped
  the new scheduled-task alarm.

Remaining differences:
- Portal sign-in links are native email OTP codes, not Laravel magic-link
  tokens. The employee/customer messages use the portal login URL and the OTP
  arrives from PocketBase. The subject is the Laravel subject; the body cannot
  carry a single-use link the port does not issue.
- The support ticket URL and subject use the port's opaque record id where
  Laravel used a numeric id. The path shape and recipient rule are the same.
- `NewDeviceLoginNotification` is PocketBase's auth alert (sent inline) rather
  than a queued Laravel notification; the template now carries Laravel's link.
- Staff-triggered invitation, invoice and statement sends (and the PocketBase
  portal invitation/OTP messages) are delivered inline rather than through
  Laravel's queued notification. A send failure is returned/logged to the
  caller; the durable outbox and its retries cover the operator alerts, support
  mail, Stripe mail, time-off mail, report mail and invoice reminders. Moving the
  remaining staff-triggered sends onto the outbox would change the immediate
  "sent" response contract and their existing route tests, so it was not done
  in this lane.

## 4. Insight: overdue receivables total AR

Laravel's detector takes `total_ar_cents` from
`OpenDocumentAgingBuilder::summary(... owingOnly: true)['totals']['total']`, not
from a raw invoice sum. That total includes each contact's GL reconciling amount
in Current and the positive unattributed catch-all.

Done:
- `reporting.OpenDocumentAgingTotals` runs the same aging arithmetic as the AR
  report. The overdue detector now takes `overdue_cents`, `over90_cents` and
  `total_ar_cents` from it, so foreign-document conversion and reconciling rows
  are included. Headline and facts use the aging overdue amount.
- While adding the test I found that the report's unattributed catch-all used
  contact id `0`, the same key as open documents with no contact, and could
  overwrite them. It now uses a distinct `-1` sentinel; the aging summary only
  links real contact ids to drills.
- `TestOverdueReceivablesTotalIncludesGLReconcilingRows` has a 65,000 overdue
  invoice against a 70,000 contact GL balance (the 5,000 adjustment is Current),
  a 20,000 no-contact invoice and enough control balance to make the
  unattributed row negative. The expected total is 90,000, which only the
  reconciling-aware summary produces.

## 5. `integrity:check` against Laravel's six checks

| Laravel check | Go state |
| --- | --- |
| audit hash chain | added to `integrity:check` and `app:upgrade --verify` through `audit.Verify`; failure is `audit_hash_chain_invalid` |
| posted GL debits/credits balance | existing `ledger.CheckIntegrity` |
| account-balance cache | existing, with `--fix` in the same re-read/check/write transaction |
| paid caches and over-applications | existing |
| over-refunded receipts | added: `receipt_over_refunded`, applied + refunded above a receipt's amount |
| sales tax on AR/AP cheque lines | added: `control_account_tax`, live cheques only |
| voided entry/reversal foreign units | existing `IssueReversalForeignBalance` |

No new integrity categories beyond Laravel's six were added. The pre-existing
posting-kernel checks (applications, work leases, document reconciliation,
cross-tenant references) were already present and are not changed by this lane.

Tests: `TestIntegrityFindsControlAccountTaxAndOverRefundedReceipts`,
`TestIntegrityCheckIncludesTheAuditHashChain`, and the existing
`TestIntegrityCheckFixRepairsBalanceCache` /
`TestIntegrityCheckFixRepairsPaymentCacheWithAudit`.

## 6. Not touched

`feature.identity-staff`, contacts, lists, sales, edit locks, period override,
cheques and tax overrides were not changed. The site-admin company purge in
`internal/admin` was not changed.

## New fields, collections, migrations and audit actions

- Migration `1795701750_new_device_login_link.go` updates
  `users.AuthAlert.EmailTemplate` to Laravel's copy plus the
  `/settings/security` link. It has a reversible down migration. No new table or
  field; no backup classification change.
- Audit actions `quickbooks.replay_started`, `.replay_completed`,
  `.replay_failed` and `.replay_canceled`, with payload keys `job_id`,
  `status`, `attempts`, `committed`, `skipped`, `error` and `reason`.
  `job_id` is a literal reference rule because `ll_jobs` is installation-local
  and never restored.
- `fixtures.large-qb-import` is now available at
  `migration/oracles/fixtures/quickbooks/large-import` and documents the
  generated 12,000-transaction/interrupted-retry fixture.

## Mutation checks (copies under `/private/var/folders/.../ll-mutation-d*`, outside the worktree)

Each mutation was applied alone to a fresh copy, the named test was run, and the
file was restored. Only compiling mutations are listed; earlier attempts that
failed to compile were replaced and are not counted. All rows below are
`MUTANT-FAILED-AS-EXPECTED`.

| # | Mutation | Named test |
| --- | --- | --- |
| M1 | replay durable kind renamed, so the pool never claims it | `TestQuickBooksLargeImport2001TransactionsMatchesGoldenOracle` |
| M2 | `lease.Check` removed from the per-transaction fence | `TestQuickBooksLargeImportProductionScaleAndInterruptedRetry` |
| M3 | item `status == running` removed from the fence | `TestQuickBooksRunningReplayCancelLeavesResumableState` |
| M4 | completed replay audit action renamed | `TestQuickBooksLargeImportProductionScaleAndInterruptedRetry` |
| M5 | 3600-second timeout changed to one nanosecond | `TestQuickBooksLargeImport2001TransactionsMatchesGoldenOracle` |
| M6 | login Turnstile check removed | `TestTurnstileGatesLoginAndPasswordResetWithLaravelPolicy` |
| M7 | password-reset route middleware not bound | same test (unknown address returned 204) |
| M8 | registration made fail-open | `TestSignupClosedByDefaultAndControlledOpen` |
| M9 | CSP challenge origin added unconditionally | `TestContentSecurityPolicyAddsTurnstileOnlyWhenConfigured` |
| M10 | Turnstile `Enabled` gate removed from `Active()` | `TestPublicConfigOnlyPublishesConfiguredTurnstileSiteKey` |
| M11 | terminal-failure observer not registered | `TestScheduledTaskFailureEmailsOpsInlineWithoutRetry` |
| M12 | Stripe reconnect link reverted | `TestStripeMailDeliversOwnerNoticeAndPaymentReceipt` |
| M13 | report default subject drops `from {company}` | `TestEveryLaravelNotificationHasTheSameSubjectRecipientsLinkAndRetryRule` |
| M14 | reminder link reverted to portal root | same test |
| M15 | support activity subject loses `#id` | same test |
| M16 | insight total AR taken from overdue buckets only | `TestOverdueReceivablesTotalIncludesGLReconcilingRows` |
| M17 | unattributed aging row keyed as contact `0` | same test |
| M18 | control-account subtype clause changed | `TestIntegrityFindsControlAccountTaxAndOverRefundedReceipts` |
| M19 | over-refund comparison multiplied by 1,000 | same test |
| M20 | `integrity:check` audit-chain result ignored | `TestIntegrityCheckIncludesTheAuditHashChain` |
| M21 | prune deletes a different archive name | `TestExpiredBackupRetentionKeepsRowAndDeletesArchive` |
| M22 | prune leaves a stale `archive` value | same test |
| M23 | scheduled-task alert retry rule changed to 3 | `TestScheduledTaskFailureEmailsOpsInlineWithoutRetry` |
| M24 | new-device alert link removed | `TestEveryLaravelNotificationHasTheSameSubjectRecipientsLinkAndRetryRule` |

A further mutation replacing `jobs.Enqueue(txApp, ...)` with the root app made
the replay enqueue open a separate transaction and the golden test hang until
its 10-minute timeout; it was not counted as a clean mutation result.

## Checks run (real exit codes)

- `gofmt -l cmd internal migrations` -> empty.
- `go vet ./...` -> exit 0.
- `go test ./... -count=1 -timeout=60m` -> exit 0 (`/tmp/ll-full-final2.log`).
- `go test -race ./internal/ledger ./internal/jobs ./internal/insights ./internal/reporting ./internal/maintenance ./internal/backup ./internal/auth ./internal/web ./internal/admin ./internal/editlock ./migrations ./cmd/lineledger -count=1 -timeout=45m` -> exit 0 (`/tmp/ll-race.log`), plus `go test -race ./internal/auth` after the password-reset middleware split -> exit 0 (`/tmp/ll-race-auth.log`).
- `cd web && npm test` -> 127 files / 656 tests, exit 0.
- `cd web && npm run typecheck` -> exit 0.
- `cd web && npm run build` -> exit 0 (chunk-size warning only).
- `python3 migration/check_parity_manifest.py` -> PASS (676 rows).
- `python3 migration/check_schema_map.py` -> “Schema map valid: 158 tables, 144 models, 63 mapped posting columns.”
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` -> “No vulnerabilities found.”
- `git diff --check` -> exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` -> exit 0.

## Review corrections

- The password-reset challenge matched one path. PocketBase also takes the collection's ID, which skipped it. The middleware resolves the collection.
- Signing up from an invitation skipped the challenge. It is a registration and fails closed.
- Removing Caddy's content security policy left every response but the SPA page without one, attachments included. Caddy sets it when the server did not.
