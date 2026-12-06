# MCP, OAuth and backup lane notes

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-53ac0af5-5364f48374500a42`
(base `pocketbase-migration`, uncommitted).

## Slice A — MCP and OAuth

Laravel sources compared: `routes/ai.php`, `app/Mcp/**`, `app/Support/Mcp/**`,
`config/mcp.php`, `app/Providers/AppServiceProvider.php::configurePassport`,
`tests/Feature/Mcp/**`, `tests/Feature/Security/AuthorizedAppsTest.php`, and
vendor snapshots of `laravel/mcp` v1.2.0 and `laravel/passport` v13.10.0.

- `feature.mcp` — compared all 20 read tools, 5 propose/confirm tools, 6 live
  resources (GIFI retired), 4 prompts, both transports and consent. Added
  `internal/mcp/authorization_test.go` (per-tool/per-resource/per-prompt
  section gate, live membership/company/user/grant changes, foreign ids in
  every write argument, catalog description/schema assertions). Implemented.
  Differences: Go OAuth scopes are `mcp:read`/`mcp:write` per server; Laravel
  issues one `mcp:use` scope and gates tools by ability/section. Go approval
  requires a password step-up; Laravel's Blade consent does not. Go write
  consent additionally requires the member to hold Accounting, Customers or
  Vendors. Go refuses an API key with no abilities (owner decision); Laravel
  treats it as full access. Tool descriptions are shorter; write schemas also
  advertise the integer `contact_id`/`account_id` alternatives Laravel accepted
  but did not list.
- `package.mcp-transport-paths` — compared the four POST paths and their
  GET/DELETE 405 probes. Existing `internal/mcp/transport_test.go` covers host
  and Origin checks, media/size bounds, API-key authentication and the OAuth
  tenant path. Implemented.
- `package.passport-oauth` — compared discovery, authorize, token, register,
  revoke, consent, authorized-apps and refresh rotation. Added lifetime and
  discovery assertions plus registration/redirect tests in
  `internal/mcp/authorization_test.go`. Implemented.
  Differences: Go adds `/oauth/revoke`, `/api/lineledger/oauth/consent`,
  `/api/lineledger/oauth/apps`, and hashed one-time credentials; Laravel
  Passport keeps plaintext OAuth rows and has no reuse-family revocation. Go
  uses public clients with `token_endpoint_auth_method=none` only; Laravel
  advertises `none`, `client_secret_basic` and `client_secret_post`. Go
  metadata advertises `mcp:read`/`mcp:write`; Laravel advertises `mcp:use`.
- `package.passport-device` — left `planned` and not retired. Laravel Passport
  v13.10 registers `/oauth/device`, `/oauth/device/code` and
  `/oauth/device/authorize` by default (`Passport::$deviceCodeGrantEnabled =
  true`), but LineLedger never issues a device-code grant: its only
  registration path (`OAuthRegisterController`) passes `enableDeviceFlow:
  false`, and no client or app route enables it. Recommendation: retire only
  with owner approval; the row stays planned until then.
- `mcp.server.business-qa` — compared server name/version/instructions,
  20 tools, 6 resources and 4 prompts. Existing tests cover the catalog and
  tenant isolation; new tests cover gates and live revocation. Implemented.
  Differences: instructions and resource descriptions are paraphrased; US-only
  profile and no GIFI resource.
- `mcp.server.business-actions` — compared the five tools, opt-in checks,
  preview/confirm handshake, system-account rejection, lock warnings,
  idempotent replay and token hashing. Existing `actions_test.go` covers the
  gate and replay; replay now stays a no-op after opt-out, matching Laravel.
  Implemented. Differences: proposals store a hashed token and a snapshot
  preview; Go has no `rejected` status because it exposes no reject tool.
- `mcp.transport.business-qa-api-key` / `business-actions-api-key` — compared
  Bearer handling, company-scoped key binding and `POST`-only behavior.
  Existing transport tests pass. Implemented. Difference: empty ability lists
  are refused (owner decision).
- `mcp.transport.business-qa-oauth` / `business-actions-oauth` — compared
  `{company}` routing, live membership/role/token-key checks, scope binding,
  resource metadata challenge and wrong-company 401s. Existing OAuth tests plus
  new per-tool gate tests pass. Implemented.
- Every read tool (`financial-summary-tool`, `profit-and-loss-tool`,
  `balance-sheet-tool`, `cash-flow-tool`, `trial-balance-tool`,
  `accounts-receivable-tool`, `accounts-payable-tool`, `account-balance-tool`,
  `sales-report-tool`, `inventory-status-tool`, `find-contact-tool`,
  `list-invoices-tool`, `sales-tax-tool`, `form1099-tool`,
  `company-profile-tool`, `chart-of-accounts-tool`, `items-catalog-tool`,
  `tax-codes-tool`, `contacts-directory-tool`, `payment-methods-tool`) —
  compared ability, section, arguments, output headings and tenant scoping.
  Existing `read_test.go` covers output and foreign/deleted-company data; new
  `TestOAuthSectionGatePerToolResourceAndPrompt` covers every section refusal
  and restore, and `TestOAuthLiveStateChangesAreIsolated` covers revoked
  membership, suspended company, disabled user and revoked grant. Implemented.
  Differences: prose descriptions are shorter; US-only profile/1099 wording;
  error text for contact ability refusals is the shared permission sentence.
- Every write tool (`propose-invoice-tool`, `propose-bill-tool`,
  `propose-expense-tool`, `propose-journal-entry-tool`,
  `confirm-proposal-tool`) — compared schemas, ability/section gates, operator
  + company opt-in, preview fields, lock/filed-return refusals, system-account
  rejection and idempotent confirmation. New
  `TestWriteToolsRejectForeignIDsInEveryArgument` covers every id-bearing
  argument; `TestOAuthWriteToolSectionGatePerTool` covers each section gate.
  Implemented. Differences: schemas advertise integer id alternatives; Go
  uses cents internally and a 43-character hashed capability token.
- Every resource (`company-profile-resource`, `chart-of-accounts-resource`,
  `tax-codes-resource`, `items-resource`, `contacts-resource`,
  `payment-methods-resource`) — compared URI, MIME type, title, section gate
  and body source. Existing `catalog_test.go` checks parity with the companion
  tool; new gate tests cover every section. Implemented. Difference:
  descriptions reuse the shorter tool description.
- Every prompt (`month-end-close-review-prompt`, `ar-collections-prompt`,
  `sales-tax-filing-prep-prompt`, `year-end-tax-prep-checklist-prompt`) —
  compared argument name/fallback/max length, section gate and rendered
  company/period text. Existing `catalog_test.go` plus new gate test pass.
  Implemented. Difference: the year-end prompt is US-only and has no CRA
  material.

Auth changes:
- No OAuth lifetime was lengthened. The port keeps its existing five-minute
  authorization code and fifteen-minute access token instead of Laravel
  Passport's ten-minute code and fifteen-day access token
  (`Passport::tokensExpireIn(now()->addDays(15))`), because matching those
  windows would weaken an existing safeguard. Refresh stays at Passport's
  thirty days. This is a deliberate tighter lifetime, not a missing port.
- Confirmed-proposal replay is now checked before the opt-in and ability gates,
  matching Laravel: it still writes nothing and returns only the stored result
  to the same actor, credential and company. No other auth change was made and
  no gate was weakened. Refresh rotation,
  family reuse revocation, hashed credentials and the consent password step-up
  remain stricter than Laravel.

## Slice B — backup and restore

- Every exported JSON column was enumerated from the writing code:
  `companies.settings`, `document_folders.viewer_members`,
  `inbox_items.extracted`, `ll_audit_rows.payload` (all audit actions),
  `tax_returns.excluded_journal_lines`/`return_adjustments`/
  `return_line_snapshot`/`return_reconciliation`, `pay_run_items.*`,
  `bank_reconciliations.marked_line_ids`, `recurring_documents.template`,
  `recurring_journal_entries.template`, `memorized_reports.settings`,
  `report_packages.settings`, `report_sections.settings`,
  `bank_statement_lines.suggested_bill_allocations`,
  `employee_recurring_items.data`, and the explicitly opaque mapping/raw/
  parse-meta/rate-snapshot/recipient/step-result columns.
- `internal/backup/references.go` now rewrites only keys that the registry names
  as references. Object keys, memos, names, codes, amounts, years, counts and
  arbitrary free text are never compared with the record-ID map. The previous
  `allIDs` key/value rewrite was removed. `data_migration_runs.step_results`
  still drops installation-local `job_id` keys.
- `TestBackupJSONReferencesMapTheNamedTableAndLeaveEverythingElse` is the
  table-driven bundle-shaped test: the same old public id `7` exists in every
  table, and each key must land on that table's distinct new id (accounts 701,
  contacts 703, tax codes 705, and so on); non-id values and ID-looking free
  text stay byte-identical. `TestBackupOpaqueJSONIsNeverRewritten` covers the
  opaque columns. `TestEveryAuditActionAndPayloadKeyIsClassified` scans every
  `audit.Append`/`writeDocumentAuditRow`/`auditAction*` writer and fails on a
  new action or payload key without a registry entry.
- `ledger.RecalculateRestoredPayrollYTDFingerprints` runs inside the restore
  transaction after all rows are inserted. It rebuilds each
  `pay_run_items.ytd_basis_hash` from restored amounts and recurring-history
  JSON. `TestBackupRestoresCalculatedPayRunYTDFingerprint` posts the same
  calculated run in the source and restored companies and compares the full
  result; it asserts the canonical JSON and digest changed, so removing the
  recompute fails the post.
- `TestBackupFullFeatureRoundTripAndContinuation` uses opening balances, every
  posted/partly-paid/voided document family, FX with revaluation, FIFO plus
  weighted-average inventory, fixed-asset depreciation, posted and draft
  payroll, a filed tax return, a completed bank reconciliation, recurring
  documents/journals/occurrences, folders and inbox, budgets and funds. It
  compares trial balance, aging, bank register, stock valuation, tax report,
  payroll YTD and a valid audit chain; then it posts, voids, reconciles and
  posts payroll in the restored company and proves a fresh source export is
  byte-identical to the pre-continuation export.
- Remaining Laravel differences: PocketBase bundles are still not Laravel
  backup files (the importer explicitly rejects them); an unresolved historical
  audit public id is now written as `0` instead of leaving a number that could
  name another table's row; the remapper is deliberately conservative and
  leaves unreferenced JSON keys untouched. `feature.backup-restore-export` and
  `export.tenant-restore` are marked implemented because both original gaps are
  closed and tested; the two conservative behaviours above are recorded
  differences, not missing coverage.
- No new table or field was added, so `internal/backup/schema_fields.go` needed
  no classification change and no migration number was used.

## Mutation results (copy outside the worktree)

Each safeguard was broken alone in
`/private/var/folders/.../T/opencode/mutation`; all mutations made the named
test fail:

1. Staff section gate in `mcp.allowed` -> `TestOAuthSectionGatePerToolResourceAndPrompt` failed.
2. Company filter in `records` -> `TestWriteToolsRejectForeignIDsInEveryArgument` failed.
3. Live-membership filter -> `TestOAuthLiveStateChangesAreIsolated/revoked_member` failed.
4. Company active check -> `/suspended_company` failed.
5. Staff eligibility check -> `/disabled_user` failed.
6. Access-token inactive check -> `/revoked_grant` failed.
7. Access-token lifetime lengthened to fifteen days -> `TestOAuthCredentialLifetimesAndDiscovery` failed.
8. Redirect origin allow-list -> `TestOAuthRegistrationAndRedirectRules` failed.
9. S256-only check -> `TestOAuthDiscoveryPKCEAndCodeReplay` failed.
10. Refresh-family revocation -> `TestOAuthRefreshReuseRevocationAndLiveTenant` failed.
11. Consent password step-up -> `TestOAuthApprovalRequiresPasswordConfirmation` failed.
12. Generic ID rewriting in `walk` -> `TestBackupJSONReferencesMapTheNamedTableAndLeaveEverythingElse` failed.
13. `journal_entry_id` remapped to invoices -> same JSON test failed.
14. Removed `invoice.posted` from the audit action registry -> `TestEveryAuditActionAndPayloadKeyIsClassified` failed.
15. Removed payroll YTD recompute -> `TestBackupRestoresCalculatedPayRunYTDFingerprint` failed.
16. Recurring template contact remapped to accounts -> `TestBackupFullFeatureRoundTripAndContinuation` failed.

## Checks already run

`gofmt -l cmd internal migrations` (clean), `go vet ./...` (0),
`go test ./... -count=1 -timeout=60m` (0), `go test -race ./internal/mcp
./internal/oauth ./internal/backup` (0), `go test ./cmd/lineledger -run
TestServeStarts` (0), `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
./cmd/lineledger` (no vulnerabilities), `python3
migration/check_parity_manifest.py` (PASS), `python3
migration/check_schema_map.py` (valid), `git diff --check` (0). Web files were
not touched, so no npm run was needed.

## Review corrections

- Rebuilding every payroll digest on restore made a stale calculated run postable. The digest itself now ignores account ids and JSON formatting; nothing is recomputed on restore.
- Saved report settings became numbers, so a restored saved report could not be read. Query-string ids stay text.
- Credential-shaped keys were only refused along classified paths. They are refused at any depth, and an unclassified JSON field stops the restore.
