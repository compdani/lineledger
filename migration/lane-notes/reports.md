# Reports lane notes

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-a9e89c27-73baf8548e00f269` (branch
`t3/finish-report-parity`, based on `pocketbase-migration`, which includes
`documents, inbox and inbound email`). Work is uncommitted.

## Rows

- `web.csp-report`: compared Laravel `CspReportController` (16 KiB cap, allowlisted/truncated
  fields, legacy `csp-report` and Reporting API array shapes, always 204) with
  `internal/web/csp_report.go`; added no route change (already mounted in `cmd/lineledger/main.go`),
  linked `internal/web/csp_report_test.go` (real router, malformed/oversized/legacy/array/reporting
  cases, per-IP limit) and marked implemented. Differences: Go has no `security.csp.reporting`
  switch or `report_sample` sampling and always logs when under the 10/minute in-process limiter;
  Laravel relies on route throttle plus config.
- `web.inventory.item-history`: compared Laravel `pages/inventory/item-history` (item name/SKU,
  qty on hand, unit cost, movements newest first, 50/page) with `reports.inventory-movement`
  (Date, Type, Quantity Change, Quantity After, Unit Cost, Value, Value After) and added
  `GET /companies/{slug}/inventory/items/{id}` coverage with a hand-worked 12 qty / 87.00 value
  movement, plus the Vue `ItemHistoryView` at `/:company/inventory/items/:id`. Differences:
  Laravel's Source document label, Notes column, reversal badge and 50-row pagination are not in
  the Go report (Go lists movement type and every row).
- `web.report-groups.balance-sheet`: compared Laravel combined balance sheet (as-of, by-company,
  sections, CSV/XLSX/PDF) with `RunCombinedReport` and the new `CombinedReportView`; added
  per-company + total columns, section subtotals, CSV/XLSX/PDF downloads, and Go/Vue tests with
  hand-worked 123 + 156 = 279 cents. Differences: Go has no currency/fiscal warning banner (it
  computes each member's YTD net income on its own fiscal year and never mixes currencies at
  save), and its CSV/XLSX are the generic table layout rather than Laravel's section-oriented
  columns.
- `web.report-groups.balance-sheet.sections`: compared Laravel `ManagesReportGroupSections`
  (new/edit/delete sections, move lines, per-line activity) with
  `GET/PUT /report-groups/{group}/balance-sheet/sections` and added `CombinedSectionsView`;
  server revalidates every line index, bucket and live company membership. Differences: the
  Vue editor adds/removes/reorders by grouping existing combined lines but has no line
  rename/retype/account-map editor (that remains the group edit screen's API), and does not
  expose the Laravel "new section" edit-name dialog.
- `web.report-groups.cash-flow`: compared Laravel combined cash flow (dates, by-company,
  operating/investing/financing, net income, beginning/ending cash, reconciliation, sections,
  CSV/XLSX/PDF) with `RunCombinedReport`; added section subtotals, reconciliation warning and
  export/PDF coverage. Differences: generic renderer/CSV layout, no fiscal warning, and line
  activity is editable only from the combined sections screen (which saves the full settings).
- `web.report-groups.cash-flow.sections`: compared Laravel combined cash-flow sections (group
  lines under activities, per-line activity override, section subtotal) and added the same
  sections API use plus a per-line activity select that removes a line from its old section and
  saves the full validated settings. Differences: no separate line edit dialog; generic
  presentation.
- `web.report-groups.income-statement`: compared Laravel combined income statement (calendar
  year-to-date defaults, by-company, prior-period comparison, sections, gross profit/net income,
  CSV/XLSX/PDF) with `RunCombinedReport`; added the Laravel calendar-year default in
  `report_groups.go`, section/bucket subtotals, prior totals in the API and the Vue screen.
  Differences: generic CSV/XLSX layout (Go includes each member column), no fiscal warning.
- `web.report-groups.income-statement.sections`: same comparison and screen as the balance-sheet
  sections row; server validates every line index/bucket against the live member charts.
  Difference: no rename-line UI.
- `web.report-groups.trial-balance`: compared Laravel combined trial balance (as-of, one table
  per company, debit/credit subtotals, grand totals, CSV/XLSX/PDF) with
  `combinedTrialBalance`; added totals, exports and Vue coverage. Differences: no currency
  warning; CSV is the generic two-column group layout rather than Laravel's per-company section
  CSV.
- `web.reports.audit-log`: compared Laravel audit page (owner-only, accounting/security views,
  date range defaulting to the company-local last 30 days, action/event/search filters, 50/page,
  verify chain) with `reporting.AuditLog`, `GET /audit-log/verify` and `ReportViewer`'s verify
  button; added actor name/API-key label and security user/IP/user-agent columns, and linked the
  HTTP owner-gate/filter/verify test. Differences: `ll_audit_rows` stores no actor IP or user
  agent, so the accounting table cannot show Laravel's IP column; payload is shown as raw JSON in
  the generic table rather than a details drawer.
- `web.reports.balance-sheet.sections`: compared Laravel `ManagesReportSections` (sections per
  anchor, account moves, ordering, cash-flow activity) with `SaveStatementSections`,
  `GET/PUT /reports/balance-sheet/sections` and the new `ReportSectionsView`; server validates
  names, anchors, account ownership and duplicate assignment. Differences: the Vue editor
  creates/removes/moves but does not rename or reorder existing sections.
- `web.reports.cash-flow.sections`: same comparison; additionally added
  `PUT /reports/cash-flow/activity` (Reports section, live re-auth, company-owned
  non-bank balance-sheet account only, clears the old section, audit row) and the per-account
  activity dropdown. Differences: no rename/reorder UI; activity changes clear the section
  instead of preserving it under the new activity, matching Laravel.
- `web.reports.income-statement.sections`: same comparison; the Go editor lists income/cogs/
  expense anchors, moves accounts, and saves the complete section list through the existing
  bulk endpoint. Difference: no rename/reorder UI.
- `web.reports.management`: compared Laravel management package page (per-user packages, 20-item
  cap, PDF-only report picker, completed/to-date presets, comparison, cover/logo/TOC, preliminary
  and end notes, re-resolve at download, re-check every item) with `report_packages`,
  `saved_reports.go` and the new `ManagementReportsView`; added preset normalization, printable
  picker filtering, hand-worked PDF page/money test, package access refusal and a foreign-company
  package test. Differences: the period label is ISO rather than "Oct 1, 2026"; the cover is the
  generic renderer's typography, not Laravel's Blade cover; no live toasts (inline status text).
- `web.reports.open-purchase-orders`: compared Laravel open-purchase-orders page/source query
  (open + partial effective status, vendor, PO date, expected, status, total, CSV only) with
  `OpenPurchaseOrders`; fixed the Go query to derive the effective status per order (so fully
  received "closed" orders no longer appear), removed the non-Laravel totals row, added the
  hand-worked 100,000 + 8,000 = 108,000 cent CSV test, effective-status/empty/access tests and
  the shared Vue viewer. Differences: the Go screen also offers XLSX/PDF through the generic
  viewer and its empty text is the generic "No matching records.".
- `feature.reporting-exports`: reviewed the catalog/calculators and the shared CSV/XLSX/PDF
  engine; added the company-level management PDF and memorized-group ZIP using the single
  `internal/reporting` renderer, section/bucket totals, and hand-worked income CSV/XLSX
  (2,150.00) and formula-neutralisation assertions. Differences: XLSX sheets use the generic
  table layout (Laravel's combined and statement XLSX have styled headers/merged sections);
  payroll/portal PDF types and templated PDFs remain outside this row.
- `job.command.reports.send-scheduled`: compared Laravel `SendScheduledReportEmails`
  (`--sync`, company argument, live owner access, one send per due schedule, advance once,
  pause on lost access) with the Go command and service; added `--sync` and
  `Service.SendDueReportEmailsNow`, which renders and sends inline, re-checks owner/report access
  in the rendering transaction and again before the SMTP body, and advances the schedule once.
  Added a real SMTP test for inline sending, CSV+XLSX attachments, reply-to, one advance and no
  second send; the queued path test already covers delivery receipts/revocation. Differences:
  Go records no per-send history row for the synchronous path (Laravel's sync path also skips
  the queued history), and the command prints "sent N report email(s)".
- `export.report-xlsx`: compared Laravel `XlsxExporter` money/text rules with `ExportXLSX`
  (cents stored as numeric cells, >15-digit exact amounts kept as text, bold header, formula-safe
  strings) and added the hand-computed 2,150.00 cell test. Difference: generic sheet names/
  layout rather than per-report styled workbooks.
- `export.report-csv`: compared Laravel `CsvExporter` (cents strings, formula neutralisation)
  with `ExportCSV`, added the 2,150.00 amount and existing `=1+1` neutralisation tests.
  Difference: generic section labels vs Laravel's report-specific CSV layouts for combined/
  statement pages.
- `export.management-package-pdf`: unblocked because `internal/reporting` already had the single
  Okapi/fpdf table renderer; added `PrintPackagePDF` (cover with optional logo, preliminary page,
  one-page TOC with two-pass page numbers, each report rendered through the same renderer, end
  notes) and `GET /reports/management/{id}/export/pdf` with live item re-authorization, company
  local period re-resolution and filename `slug-start-end.pdf`. No second renderer or heavy
  dependency was added. Differences: generic page typography vs Laravel's cover/TOC Blade
  templates; no per-report styled PDF templates.
- `export.memorized-group-zip`: unblocked the same way; added `GET
  /reports/memorized-groups/{id}/export/zip`, which renders each PDF-capable report with its saved
  settings through the same renderer, skips non-printable/unavailable/unauthorized reports, names
  files with the report name/date and disambiguates duplicates, and refuses an empty archive.
  Difference: PDFs are the generic report renderer's output, not Laravel's per-report styled
  PDFs.

## Auth changes

- New `PUT /companies/{slug}/reports/cash-flow/activity`: staff audience + Reports section,
  re-authorized inside the transaction, company-scoped account lookup, only non-bank
  balance-sheet accounts, and the same section is required to read the account list. No existing
  gate was weakened.
- New management PDF and memorized-group ZIP downloads reuse the existing Reports section,
  saved-record ownership/company filter, and per-item live engine authorization; the ZIP skips
  items that left the caller's catalog/access (Laravel behaviour), while the package refuses the
  whole download (Laravel behaviour).
- Catalog responses gained an informational `printable` flag; group responses gained `can_edit`.
  Account list projections gained the already-stored `cash_flow_activity` value. No access
  manifest, two-factor or section gate changed.
- `documentAPIError` now maps `ledger.ErrItemNotFound` to 404 instead of 500 (an error-status fix,
  not an authorization change).

## Mutation results

Ran in a copy outside the worktree (pristine copy restored before each mutation; focused HTTP
tests). All 16 mutations were caught:

1. package preset validation removed → package bad-preset test failed.
2. package item access recheck turned into skip → download returned 200 instead of 403.
3. ZIP non-printable skip removed → ZIP held 3 files instead of 2.
4. cash-flow activity bank/P&L guard changed → bank/expense test failed.
5. open-PO closed filter removed → closed order remained listed.
6. combined member authorization error ignored → revoked member got a report instead of 404.
7. CSV formula neutralisation removed → `=1+1` test failed.
8. section anchor validation removed → cross-anchor section PUT was accepted.
9. audit owner gate opened → owner-gate test failed.
10. item-history inventory section gate changed to Reports → reports-only member was allowed.
11. package PDF report loop emptied → package had 3 pages, not at least 5.
12. combined table totals removed → combined income totals assertion failed.
13. statement section subtotals removed → section subtotal test failed.
14. CSV money formatting zeroed → 2,150.00 export test failed.
15. open-PO total column changed to subtotal → 1,080.00 CSV test failed.
16. audit total count incremented → audit count test failed.

## Checks

Final run in this worktree (exit codes read directly; logs outside the worktree):

- `gofmt -l cmd internal migrations`: exit 0, no files listed.
- `go vet ./...`: exit 0.
- `go test ./... -count=1 -timeout=60m`: exit 0 (all packages, including `internal/web/postingtest`
  57.3s, `migrations` 39.1s, `internal/maintenance`).
- `cd web && npm test`: exit 0, 118 files / 611 tests passed.
- `cd web && npm run typecheck`: exit 0.
- `cd web && npm run build`: exit 0 (one existing >500 kB chunk warning).
- `python3 migration/check_parity_manifest.py`: exit 0, PASS.
- `python3 migration/check_schema_map.py`: exit 0, "Schema map valid: 158 tables, 144 models,
  63 mapped posting columns."
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger`: exit 0, no vulnerabilities.
- `git diff --check`: exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1`: exit 0.
- `go test -race ./internal/web/postingtest -run 'TestStaff(ManagementPackage|MemorizedGroupZip|OpenPurchaseOrders|InventoryItemHistory|Combined|CashFlowActivity|Audit|ReportExports)' -count=1`:
  exit 0 (188.3s).
- Mutation copy outside the worktree: 16/16 mutations caught (list above); pristine restore
  before each run.
