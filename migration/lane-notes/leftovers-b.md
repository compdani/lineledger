# Lane notes: last parts (leftovers B)

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-e17190ad-a0b42fa184404d17`
Base: `5e257a84 feat(pocketbase): MCP and OAuth row by row, backup references`.
Uncommitted, as requested. Only this worktree was edited.

US-only, English-only. No Canada, UK, French, donation receipts. This lane did
not touch passkeys, `package.passport-device`, the five owner-decided commands,
or the contacts, accounts, lists, inventory, sales, edit-lock, period-override,
onboarding, bills, payments, assets, banking-review/import-job, transfers, tax
return and payroll-cheque areas, except where a new integrity check exposed a
deliberately tampered fixture in an existing test (noted below).

## 1. Daily insight card and detector figures

Laravel: `resources/views/components/⚡daily-insight.blade.php` renders today's
or yesterday's stored row, never generates on the request path; a per-user
`users.show_daily_insights` switch hides it; dismissal is a browser-local
`insight-dismissed-{company}-{insight_date}` key; the CTA comes from the
detector catalogue; an `AI` badge appears only when `source = ai`.

Done:
- `web/src/views/StaffHomeView.vue` now fetches `GET .../insights/today`, shows
  the card above the QuickBooks banner with the same label/body/AI badge, the
  detector CTA, a `Past insights` link and a per-day dismiss button. The
  preference is still the per-user server switch; the card hides when
  `enabled` is false, when the stored row is older than yesterday, or when the
  local dismissal key is set. `en-GB`/French copy was not added.
- `internal/web/postingtest/insights_test.go` now proves the card's yesterday
  fallback, the older-than-yesterday hide, per-user preference isolation and
  the existing cross-tenant/owner-only AI switch rules.
- `internal/insights/detector_figures_test.go` adds exact-number assertions for
  every non-payroll detector: overdue receivables (sign, partial and reconciled
  balances, void/draft/paid exclusion, 10,000-cent threshold, 90+ bucket,
  scoring, wording), bills due soon (7-day window, vendor-only, FX conversion,
  score, wording), unmatched bank lines (10-line threshold, suggested split,
  oldest date), sales tax set aside (filed-return since date, net sign,
  threshold), recurring paused (both schedule kinds), stale drafts (14-day
  cutoff, two-draft threshold, FX), record revenue month (23-month trimmed
  window, six positive history months, previous best), fiscal-YTD pace,
  average days to paid (90/180-day windows, final receipt, five-invoice
  threshold, prior-quarter delta), receivables concentration (contact totals,
  rounding, thresholds), expense-category shift (month windows, 30% and
  $100/200 gates, ranking), cash trend (30-day prior balance, $500/10% gates),
  same month last year, donations YTD, and the runway/shortfall pair.
- Cashflow runway and shortfall now call `reporting.ForecastSummaryFor`, which
  runs the same 13-week forecaster as the staff cash-flow forecast report
  (collection delay, doubtful receivables, post-dated movements, week-end
  breach date). This replaces the earlier local 7-day-bucket approximation.

Remaining differences:
- `PayrollRemittanceDueDetector` stays omitted: the US-only port has no CRA
  remittance frequency or PD7A table, and Laravel's detector is Canadian.
- Overdue receivables' `total_ar_cents` is the sum of open invoice balances.
  Laravel takes it from `OpenDocumentAgingBuilder`, which also folds GL
  reconciling rows into the total. The overdue and 90+ amounts are unaffected
  (adjustments land in `current`), and this port has no equivalent per-contact
  AR control reconciler in the insight path.
- The card is a Vue SPA component, not Livewire. The server endpoint is still
  the source of the row and preference.

## 2. Durable QuickBooks general-ledger replay

Laravel: `App\Jobs\ReplayGeneralLedgerImport` is a 3600-second queued job with
staged files on the backups disk, per-run progress in `step_results`, cleanup on
success/failure, contact backfill after reconstruction, no posting on a clean
duplicate-only replay, and failure only when nothing committed and errors exist.

State found: the port already had protected staged uploads
(`ll_quickbooks_uploads`), a fenced `ll_jobs` row per replay, progress fields,
retry-on-kill via per-transaction fingerprints, and a staff-triggered
`/general-ledger/jobs/{id}/run` executor. It is **not** driven by the one
`internal/jobs` pool; it is a second worker path over the same table.

Done:
- Added `POST .../general-ledger/jobs/{id}/cancel` with settings wizard
  authorization. A completed/canceled job is returned unchanged. The running
  worker now rechecks the job's status inside every posting transaction, so a
  cancelled replay stops before the next commit; a dead worker's lease/attempt
  remains fenced by the run's `fencing_token`.
- Tests cover anonymous, foreign-company, completed-job and queued-job cancel,
  and that a cancelled job cannot be run.

Remaining differences (not done):
- The replay still executes through `RunQuickBooksReplayJob`/the `/run` route
  rather than a handler registered with `internal/jobs`. Moving it into the
  pool needs the existing fenced claim replaced by the pool lease; I did not
  make that change, so the row remains `planned`.
- No run-level `quickbooks.replay_committed` audit event was added. Individual
  `journal_entry.posted` audit rows are written per posted replay transaction.
- The company-creation wizard already offers Start fresh / Import from
  QuickBooks / Restore from a backup, collects the opening-balance vs
  full-history mode, and routes an import company into the QuickBooks wizard
  (`CompanySetupView.vue`, `internal/companies`, `web/companies.setup`). No
  change was needed in this lane. The manifest row
  `feature.imports-opening-balances` remains `in_progress`; its remaining gaps
  were not changed here.

## 3. Integrity, payment/stock/bank-reconciliation and retention

Laravel `CheckLedgerIntegrity` has six checks and `--fix` repairs the account
balance cache and invoice/bill paid caches through the posters. The port already
had journal/application/lease/account-cache checks.

Done:
- `internal/ledger/integrity_domains.go` adds:
  - `payment_cache_mismatch`: `invoices.amount_paid_cents` and
    `bills.amount_paid_cents` versus the sum of posted applications, capped at
    the document total, with expected/actual cents.
  - `payment_over_applied`: live applications above the document total.
  - `stock_quantity_mismatch`: tracked item `qty_on_hand` versus
    `stock_movements.qty_change`, layer remaining versus movements, and negative
    on-hand. Opening-balance quantities with no movements/layers are not
    flagged (the opening import sets quantity without ledger movements).
  - `stock_layer_invalid`: remaining quantity below zero or above initial.
  - `bank_reconciliation_line_invalid`: every completed reconciliation's
    marked line public id resolves to a same-company, same-account line linked
    back to that reconciliation. Public ids are used because the JSON stores
    them, not record ids.
- `integrity:check --fix` now also repairs paid caches in the same
  re-read/check/write transaction, recomputes `posted`/`partial`/`paid`, and
  appends `integrity.payment_cache_repaired` with invoice/bill public id,
  expected and actual cents. The action and its new payload keys are classified
  in `internal/backup/audit_actions_test.go`; `invoice_id`/`bill_id` already
  have reference rules.
- Backup restore now prefers the specific AR/AP control or settlement refusal
  when a paid-cache mismatch is what it would otherwise report, so the restore
  reader gets Laravel's actionable reason. No restore behavior was weakened.
- Tests: `TestIntegrityFindsPaymentCacheStockAndReconciliationDrift` (one
  mismatched and one correctly linked reconciliation, exact drift messages),
  `TestIntegrityCheckFixRepairsPaymentCacheWithAudit`, and the existing backup
  refusal matrix. One existing bills fixture that deliberately tampers a paid
  cache now repairs it before its final healthy-book assertion; the tampering
  and its stale-cache guard are unchanged.

Remaining differences (not done):
- Audited retention and purge was not implemented. `ll_audit_rows` stays
  append-only and the admin company purge still refuses a company with audit
  rows. A dedicated archive/purge path with retention metadata and attached
  files remains open (checklist item 24).
- The stock check is quantity/layer based. It does not revalue FIFO layers or
  compare average cost to the inventory control account; the existing backup
  `checkControls` does the control-account comparison.
- The bank reconciliation check verifies line links, not the cleared-balance
  arithmetic; the import/commit tests already prove that arithmetic.

## 4. FX staff management, revaluation and posters

Laravel `settings/currencies` has enable/deactivate, manual rates with quote =
home, a period-end revaluation form, and the last 12 revaluations (as-of, rate
snapshot, entry number).

Done:
- `GET .../currencies` now returns `revaluations` (last 12, newest first, with
  the journal entry number and reversal public id).
- New `POST .../currencies/{id}/deactivate` (Settings section, staff only)
  refuses the home currency and another company's row, sets `is_active=false`,
  and lets existing documents keep their amounts.
- `CurrencySettingsView.vue` adds the deactivate action, the revaluation form
  (default end of current month), the history table, and the missing copy. It
  refreshes after both actions. The existing manual-rate and provider-rate
  tables remain.
- Server test `TestCompanyCurrencyDeactivateRoute` covers anonymous,
  accountant refusal, foreign-company row, unknown id, home currency, success,
  settings projection and revaluation history. The Vue test covers the
  deactivate button and a posted revaluation.
- No provider call was added or executed. Provider sync/health already existed
  in `internal/maintenance` and `internal/ledger`; the page only reads stored
  rates.

Remaining differences:
- Laravel deactivates through a Livewire action; this port uses an explicit
  route with the same rule.
- Third-currency funding inputs were not added to staff forms. Laravel's staff
  forms do not carry `funding_*` fields either — the fields exist only in the
  REST v1 request/response and are already accepted by the Go bill-payment and
  receipt services. Adding them would be a product addition, not parity.
- The remaining document posters were audited only by running their existing
  FX suites; no new poster code was needed in this lane.

## 5. Product mail and Turnstile

Mail inventory (Laravel `app/Notifications`, 19 classes; no `app/Mail` classes
exist):
- `Companies/CompanyInvitation` -> `internal/auth/membership.go` invitation send.
- `Companies/StripeConnectionBrokenNotification` -> `internal/maintenance/stripe.go`.
- `ExchangeRateHealthAlert` -> `internal/maintenance/monitor.go` / `cli_operator.go`.
- `FailedJobsAlert` -> `internal/maintenance/monitor.go`.
- `LedgerIntegrityAlert` -> `internal/ledger/integrity.go` and `cmd/lineledger` alert queue.
- `NewDeviceLoginNotification` -> `internal/auth` staff-session alert.
- `Payroll/TimeOffRequestSubmitted`, `TimeOffRequestAwaitingConfirmation`,
  `Portal/TimeOffRequestDecided` -> `internal/maintenance/time_off_mail.go`.
- `Portal/EmployeePortalLoginLinkNotification`, `PortalLoginLinkNotification`
  -> `internal/web/employee_portal_staff.go`, `internal/web/portal_staff.go`.
- `Portal/PortalPaymentReceiptNotification` -> `internal/maintenance/stripe.go`.
- `Reports/ReportEmailNotification` -> `internal/maintenance/report_email.go`.
- `Sales/CustomerStatementNotification`, `InvoiceReminderNotification`,
  `InvoiceSharedNotification` -> `internal/salesmail/salesmail.go`.
- `ScheduledTaskFailedAlert` -> scheduler failure path (`internal/scheduler`).
- `SecurityAnomalyAlert` -> `internal/maintenance/monitor.go`.
- `Support/SupportTicketActivityNotification`, `SupportTicketReplyNotification`
  -> `internal/admin/support.go`.

All product sends use `app.NewMailClient().Send` or the durable outbox that
calls the same PocketBase mail client. Operator alert subjects were aligned to
Laravel's exact strings (`LineLedger: exchange rates are stale`,
`LineLedger: queued jobs failed`, `LineLedger: security anomalies detected`).
SMTP ambiguity stays a failed `ll_outbox` delivery with an
`ambiguous` attempt and no retry (`TestOutboxExpiryPreservesDeliveryReceiptsAndQuarantinesAmbiguity`).

Remaining differences:
- Turnstile remains **not wired in production**. The verifier hook exists for
  public staff signup only; login and password reset would need the widget and
  header/token plumbing in the Vue client, and the current `auth.Options` has
  no login/reset fail-open policy. I did not claim this row complete.
- Several subjects/bodies are English-only port copy rather than Laravel's
  translation keys; US English is the only locale.

## 6. Public docs, welcome, CSP and Laravel route coverage

Done:
- `cmd/lineledger/route_coverage_test.go` walks `routes/{web,settings,admin,docs}.php`,
  resolves named-route groups, and fails when a Laravel named route has no
  `web.*` manifest row or a non-retired row has neither target nor replacement.
  It also matches `Route::redirect` sources to `redirect.*` rows and permits a
  retired redirect that no longer exists in source (`/welcome`).
- `internal/web/routes_integration_test.go` now reads `routes/docs.php` and
  requires all 36 documentation pages plus `/welcome` to return the SPA shell.
  A removed Laravel docs page fails the test.
- The 34 `web.docs.*` implemented rows now link to that server test instead of
  only `DocsView.test.ts`; the Vue content tests remain for rendering.
- `web.csp-report` already had `internal/web/csp_report_test.go`; no change.

Remaining differences:
- Documentation content is still a Vue SPA; the Go test proves route mounting,
  not that each page's prose matches Laravel's Blade text. The generated
  `web/src/docs/content.ts` and `DocsView.test.ts` remain the content proof.
- `/welcome` is client-rendered; the server test proves the shell, while
  `internal/web/postingtest/company_modules_test.go` owns the creation rules.

## 7. Commands, schedules, queued jobs and drills

Done:
- `cmd/lineledger/jobs_coverage_test.go` parses
  `app/Console/Commands/*.php`, `routes/console.php` and `app/Jobs/**` and
  requires exactly Laravel's 28 commands, 13 schedules and 10
  `ShouldQueue` classes, each with a `jobs.*` manifest row and a non-empty
  source/cadence/behavior. A new Laravel command, schedule or queued class
  fails until the manifest is updated.
- `internal/jobs/jobs_test.go` adds provider-event drills: duplicate receive
  returns the original receipt, an out-of-order event is accepted under its own
  key, and a worker killed after claiming is replaced after lease expiry while
  the dead lease cannot finish. The existing lease/retry and ambiguous-outbox
  tests remain.
- The 28/13/10 comparison was re-run with the source audit in
  `migration/check_parity_manifest.py`; no signature, count or cadence drift was
  found. Command option/time/retry comparisons are recorded per row in the
  manifest and in `migration/lane-notes/insights-proof-commands.md`.

Remaining differences:
- `onOneServer()` and per-company `onOneServer` semantics are inherent to the
  single Go process rather than a distributed lock.
- The queued-job coverage test identifies jobs by `implements ... ShouldQueue`;
  a Laravel job that uses the trait only (`Queueable`) without the interface is
  not counted. All 10 current classes implement it.

## 8. Vue-only test links

The current manifest has **96** implemented/verified rows whose `tests.link`
is still a `web/` Vue test, after moving the 34 docs rows to the server route
test. They are listed in the appendix below. I could not prove all 97 with a
real server test in this lane; doing so needs a fixture and route-specific
setup for each screen. Rows added/changed in this lane now have server tests:
`web.docs.*` (route mount), `web.insights.index` (already), and the new FX
cancel/deactivate/job-cancel routes. No other `tests.link` values were changed.

## Authentication and authorization changes

- New `POST /api/lineledger/companies/{slug}/currencies/{id}/deactivate`:
  staff bearer, live micro-company membership, setup and legal gates via
  `authorizeSectionRoute(SectionSettings)`. Same-company row required; home
  currency refused. No new role grant.
- New `POST /api/lineledger/companies/{slug}/import-from-quickbooks/general-ledger/jobs/{id}/cancel`:
  the existing QuickBooks wizard authorization (staff/worker, Settings section,
  company match). It can only cancel that company's job.
- No authentication or authorization was weakened. API keys and AI approval
  still require the PASSWORD; no emailed code was accepted in its place.
- The insight card and FX page remain staff-only and use the existing
  session/legal/section gates. Dismissal is client-local, as Laravel's is.

## New fields, collections and migrations

- No new migration. `currency_revaluations` and its `rate_snapshot` JSON already
  existed; the GET projection only adds `revaluations` to the response.
- New audit action `integrity.payment_cache_repaired` with payload keys
  `expected_cents`, `actual_cents` and the existing `invoice_id`/`bill_id`
  references. Classification added in `internal/backup/audit_actions_test.go`.

## Mutation checks (copy at `/tmp/ll-mutation-b`, outside the worktree)

Each mutation was applied alone and restored; the named test failed:

- FX home-currency guard removed -> `TestCompanyCurrencyDeactivateRoute`.
- Payment-cache mismatch report disabled -> `TestIntegrityFindsPaymentCacheStockAndReconciliationDrift`.
- Stock movement comparison disabled -> same test (quantity finding).
- Bank reconciliation line lookup changed from `public_id` to record `id` ->
  same test (a valid reconciliation then reports a false issue).
- A new named Laravel route with no manifest row -> `TestEveryLaravelNamedRouteHasAManifestReplacement`.
- A docs page removed from `routes/docs.php` -> `TestRoutesRespectPocketBaseReservations`.
- Two provider events deduplicated as one -> `TestProviderEventDrillsDuplicateOutOfOrderAndKilledWorker`.
- An extra Laravel command with no manifest row -> `TestEveryLaravelCommandAndScheduleIsInTheManifest`.
- Insight local dismissal ignored -> `StaffHomeView.test.ts`.
- Insight request failure allowed to blank the dashboard -> the new
  "keeps the dashboard when the insight card request fails" case.
- Cashflow summary forced to zero -> `TestCashflowDetectorsUseTheReportForecaster`.
- Repair audit action renamed -> `TestIntegrityCheckFixRepairsPaymentCacheWithAudit`.
- Backup specific control message removed -> `TestBackupRestoreRejectsForgedAndInvalidRows`.
- Revaluation history projection forced empty -> `TestCompanyCurrencyDeactivateRoute`.

A mutant that did not compile (balance/layer branch removed with an unused
variable, or a redeclared error) was replaced with a compiling mutation; only
the compiling runs above count.

## Checks run (all from this worktree)

- `gofmt -l cmd internal migrations` -> empty.
- `go vet ./...` -> exit 0.
- `go test ./... -count=1 -timeout=60m` -> exit 0 (log `/tmp/ll-full-final.log`).
- `go test -race ./internal/ledger ./internal/web ./internal/web/postingtest ./internal/maintenance -count=1 -timeout=45m` -> exit 0.
- `go test -race ./internal/insights ./internal/reporting ./internal/jobs ./internal/backup ./cmd/lineledger -count=1 -timeout=30m` -> exit 0.
- `cd web && npm test` -> 125 files / 648 tests, exit 0.
- `cd web && npm run typecheck` -> exit 0.
- `cd web && npm run build` -> exit 0 (chunk-size warning only).
- `python3 migration/check_parity_manifest.py` -> PASS (676 rows, 28 commands, 13 schedules, 10 queued jobs).
- `python3 migration/check_schema_map.py` -> “Schema map valid: 158 tables, 144 models, 63 mapped posting columns.”
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` -> “No vulnerabilities found.”
- `git diff --check` -> exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` -> exit 0.

## Appendix: implemented/verified rows still linked only to a Vue test

These 96 rows were not converted to server tests in this lane. Most need a
route-specific fixture (valid document id, store state or POST body) that the
existing Vue test mocks. Treat them as item 0/8 open work, not as proof.

- `web.companies.picker` — `web/src/views/CompanyPickerView.test.ts`
- `web.home` — `web/src/views/HomeRedirectView.test.ts`
- `web.invitations.accept` — `web/src/views/InvitationAcceptView.test.ts`
- `web.accounts.index` — `web/src/views/ChartOfAccountsView.test.ts`
- `web.assets.index` — `web/src/views/FixedAssetsView.test.ts`
- `web.banking.import` — `web/src/views/BankStatementImportsView.test.ts`
- `web.banking.register` — `web/src/views/BankingView.test.ts`
- `web.banking.rules` — `web/src/views/BankRulesView.test.ts`
- `web.bills.index` — `web/src/views/BillsView.test.ts`
- `web.budgets.create` — `web/src/views/BudgetsView.test.ts`
- `web.budgets.edit` — `web/src/views/BudgetsView.test.ts`
- `web.budgets.index` — `web/src/views/BudgetsView.test.ts`
- `web.cheques.create` — `web/src/views/ChequesView.test.ts`
- `web.cheques.edit` — `web/src/views/ChequesView.test.ts`
- `web.cheques.index` — `web/src/views/ChequesView.test.ts`
- `web.cheques.show` — `web/src/views/ChequesView.test.ts`
- `web.credit-memos.create` — `web/src/views/CreditMemosView.test.ts`
- `web.credit-memos.edit` — `web/src/views/CreditMemosView.test.ts`
- `web.credit-memos.index` — `web/src/views/CreditMemosView.test.ts`
- `web.credit-memos.show` — `web/src/views/CreditMemosView.test.ts`
- `web.customers.statement` — `web/src/views/CustomerStatementView.test.ts`
- `web.deposits.create` — `web/src/views/DepositsView.test.ts`
- `web.deposits.edit` — `web/src/views/DepositsView.test.ts`
- `web.deposits.index` — `web/src/views/DepositsView.test.ts`
- `web.deposits.show` — `web/src/views/DepositsView.test.ts`
- `web.estimates.create` — `web/src/views/EstimatesView.test.ts`
- `web.estimates.edit` — `web/src/views/EstimatesView.test.ts`
- `web.estimates.index` — `web/src/views/EstimatesView.test.ts`
- `web.estimates.show` — `web/src/views/EstimatesView.test.ts`
- `web.expenses.create` — `web/src/views/ExpensesView.test.ts`
- `web.expenses.edit` — `web/src/views/ExpensesView.test.ts`
- `web.expenses.index` — `web/src/views/ExpensesView.test.ts`
- `web.expenses.show` — `web/src/views/ExpensesView.test.ts`
- `web.invoices.create` — `web/src/views/InvoicesView.test.ts`
- `web.invoices.edit` — `web/src/views/InvoicesView.test.ts`
- `web.invoices.index` — `web/src/views/InvoicesView.test.ts`
- `web.invoices.show` — `web/src/views/InvoicesView.test.ts`
- `web.journal.create` — `web/src/views/JournalEntriesView.test.ts`
- `web.journal.edit` — `web/src/views/JournalEntriesView.test.ts`
- `web.journal.index` — `web/src/views/JournalEntriesView.test.ts`
- `web.journal.show` — `web/src/views/JournalEntriesView.test.ts`
- `web.journal-entry-templates.create` — `web/src/views/JournalEntryTemplatesView.test.ts`
- `web.journal-entry-templates.edit` — `web/src/views/JournalEntryTemplatesView.test.ts`
- `web.journal-entry-templates.index` — `web/src/views/JournalEntryTemplatesView.test.ts`
- `web.lists.payment-terms` — `web/src/views/SettingsListsView.test.ts`
- `web.migration.import` — `web/src/views/QuickBooksImportView.test.ts`
- `web.pay-runs.create` — `web/src/views/PayRunsView.test.ts`
- `web.pay-runs.edit` — `web/src/views/PayRunsView.test.ts`
- `web.pay-runs.index` — `web/src/views/PayRunsView.test.ts`
- `web.pay-runs.show` — `web/src/views/PayRunsView.test.ts`
- `web.payroll.employees.index` — `web/src/views/PayrollEmployeesView.test.ts`
- `web.payroll.employees.setup` — `web/src/views/PayrollEmployeesView.test.ts`
- `web.payroll.index` — `web/src/views/PayrollView.test.ts`
- `web.portal.login` — `web/src/auth/portal-flow.test.ts`
- `web.portal.logout` — `web/src/views/PortalSelfService.test.ts`
- `web.portal.statement` — `web/src/portal/PortalStatementView.test.ts`
- `web.purchase-orders.create` — `web/src/views/PurchasingViews.test.ts`
- `web.purchase-orders.edit` — `web/src/views/PurchasingViews.test.ts`
- `web.purchase-orders.index` — `web/src/views/PurchasingViews.test.ts`
- `web.purchase-orders.show` — `web/src/views/PurchasingViews.test.ts`
- `web.receipts.create` — `web/src/views/ReceiptsView.test.ts`
- `web.receipts.edit` — `web/src/views/ReceiptsView.test.ts`
- `web.receipts.index` — `web/src/views/ReceiptsView.test.ts`
- `web.receipts.show` — `web/src/views/ReceiptsView.test.ts`
- `web.recurring.create` — `web/src/views/RecurringDocumentsView.test.ts`
- `web.recurring.edit` — `web/src/views/RecurringDocumentsView.test.ts`
- `web.recurring.index` — `web/src/views/RecurringDocumentsView.test.ts`
- `web.recurring.show` — `web/src/views/RecurringDocumentsView.test.ts`
- `web.recurring-journal.create` — `web/src/views/RecurringJournalsView.test.ts`
- `web.recurring-journal.edit` — `web/src/views/RecurringJournalsView.test.ts`
- `web.recurring-journal.index` — `web/src/views/RecurringJournalsView.test.ts`
- `web.recurring-journal.show` — `web/src/views/RecurringJournalsView.test.ts`
- `web.reimbursements.create` — `web/src/views/ReimbursementsView.test.ts`
- `web.reimbursements.edit` — `web/src/views/ReimbursementsView.test.ts`
- `web.reimbursements.index` — `web/src/views/ReimbursementsView.test.ts`
- `web.reimbursements.show` — `web/src/views/ReimbursementsView.test.ts`
- `web.report-groups.edit` — `web/src/views/ReportGroupsView.test.ts`
- `web.report-groups.index` — `web/src/views/ReportGroupsView.test.ts`
- `web.reports.index` — `web/src/views/StaffReportsView.test.ts`
- `web.reports.memorized` — `web/src/views/SavedReportsView.test.ts`
- `web.reports.trial-balance` — `web/src/views/TrialBalanceView.test.ts`
- `web.sales-orders.create` — `web/src/views/SalesOrdersView.test.ts`
- `web.sales-orders.edit` — `web/src/views/SalesOrdersView.test.ts`
- `web.sales-orders.index` — `web/src/views/SalesOrdersView.test.ts`
- `web.sales-orders.show` — `web/src/views/SalesOrdersView.test.ts`
- `web.tax-returns.index` — `web/src/views/TaxReturnsView.test.ts`
- `web.transfers.create` — `web/src/views/TransfersView.test.ts`
- `web.transfers.edit` — `web/src/views/TransfersView.test.ts`
- `web.transfers.index` — `web/src/views/TransfersView.test.ts`
- `web.vendor-credits.create` — `web/src/views/PurchasingViews.test.ts`
- `web.vendor-credits.edit` — `web/src/views/PurchasingViews.test.ts`
- `web.vendor-credits.index` — `web/src/views/PurchasingViews.test.ts`
- `web.vendor-credits.show` — `web/src/views/PurchasingViews.test.ts`
- `redirect.docs-to-getting-started` — `web/src/router/routes.test.ts`
- `redirect.settings-to-profile` — `web/src/router/routes.test.ts`
- `package.redirects-health` — `web/src/router/routes.test.ts`

## Review corrections

- The stock and bank-reconciliation integrity checks were removed. Laravel has neither; they compared decimal quantities with binary floats and treated opening quantities as drift, and any finding blocks a restore.
- The paid-cache repair uses the posting code's own status rule. It ignored the reconciled amount, so a settled document could be marked partial.
- Cancelling changes only a queued or running replay.
- Still open, in the next round: the replay in the one job pool, retention and purge, Turnstile, AR total of the overdue insight, Laravel's control-account tax check, and real server tests for the rows in the appendix.
