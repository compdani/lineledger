# Parity check 5 — remaining web, job and export rows

- **Reviewer role:** review sub-agent. This is the only file written in the worktree.
- **Baseline:** `ffa45c366383baee6556010155a42c2f3a185616` (`feat(pocketbase): payroll forms field by field, contacts created from forms, wage snapshots`), confirmed with `git log -1`.
- **Mode:** review only. No commits, pushes, stashes, resets, source edits or live services. No subagents.
- **Method:** read the Laravel page/controller/action/service first, then the Go service/handler and the Vue screen that answers it, and followed the calls into the ledger, reporting, bank-statement and quickbooks packages. Manifest notes and existing tests were treated as claims to disprove, not as evidence.
- **Probe copy:** `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/ll-parity5` (outside the worktree). One throwaway Go test was run there; its path and output are quoted in PA5-01.
- **Coverage rule used:** a row is "done" if any earlier review marked it `checked` or `deep`; `partial`, `spot-checked`, `no` and `not checked` are not done. The list below is the exact set of web, job and export rows left after removing API v1, admin/auth/company/legal/security/settings (except Settings > Lists and inbox-email settings), platform jobs (backup/restore/proof/security/ops/storage/app-upgrade/audit/edit-lock prune) and retired rows.
- **Result:** 11 findings: 3 wrong money/data, 1 missing feature, 1 missing rule, 2 missing field, 4 minor. I checked 79 of the 152 rows; the remaining 73 are listed honestly as not checked in the coverage table.

## Uncovered rows (the exact list reviewed, by area)

### Budgets (forms and reports) (5)

- `web.budgets.create`
- `web.budgets.edit`
- `web.reports.budget-overview`
- `web.reports.budget-vs-actual`
- `web.reports.budget-vs-actual-by-month`

### Donations, grants, members and their reports (17)

- `web.donations.create`
- `web.donations.edit`
- `web.donations.index`
- `web.donations.show`
- `web.grants.create`
- `web.grants.edit`
- `web.grants.index`
- `web.grants.show`
- `web.members.create`
- `web.members.edit`
- `web.members.index`
- `web.members.show`
- `web.reports.donations-by-donor`
- `web.reports.donations-by-fund`
- `web.reports.grants-summary`
- `web.reports.membership-revenue-by-level`
- `web.reports.membership-roster`

### Opening balances (steps, imports, templates) (6)

- `web.opening-balances.cheques`
- `web.opening-balances.deposits`
- `web.opening-balances.payables`
- `web.opening-balances.receivables`
- `web.opening-balances.template`
- `web.opening-balances.trial-balance`

### Tax returns and payments (5)

- `web.tax-returns.create`
- `web.tax-returns.edit`
- `web.tax-returns.index`
- `web.tax-returns.payments.create`
- `web.tax-returns.payments.show`

### Reimbursements (5)

- `web.reimbursements.create`
- `web.reimbursements.edit`
- `web.reimbursements.index`
- `web.reimbursements.print`
- `web.reimbursements.show`

### Inventory and purchase reports (3)

- `web.reports.inventory-stock-status`
- `web.reports.inventory-valuation`
- `web.reports.open-purchase-orders`

### Contact/vendor activity report (1)

- `web.reports.vendor-activity`

### Nonprofit statements (1)

- `web.reports.statement-of-changes-in-net-assets`

### Settings > Lists (11)

- `web.lists.asset-categories`
- `web.lists.classifications`
- `web.lists.funds`
- `web.lists.index`
- `web.lists.locations`
- `web.lists.membership-levels`
- `web.lists.other-names`
- `web.lists.payment-methods`
- `web.lists.payment-terms`
- `web.lists.tax-codes`
- `web.lists.template`

### Staff calendar and inbox email settings (2)

- `web.inbox-email.edit`
- `web.payroll.staff-calendar`

### Bank statement import (2)

- `web.banking.import`
- `job.queued.process-bank-statement-import`

### Scheduled rates, depreciation, insight and other jobs (17)

- `job.command.depreciation.generate`
- `job.command.insights.generate`
- `job.command.payroll.backfill-accounts`
- `job.command.rates.fetch`
- `job.command.rates.health`
- `job.command.reports.send-scheduled`
- `job.schedule.depreciation.generate`
- `job.schedule.integrity.check`
- `job.schedule.insights.generate`
- `job.schedule.rates.fetch`
- `job.schedule.reports.send-scheduled`
- `job.schedule.rates.health`
- `job.queued.generate-depreciation-for-company`
- `job.queued.generate-daily-insight-for-company`
- `job.queued.send-scheduled-report-emails-for-company`
- `job.queued.replay-general-ledger-import`
- `job.queued.process-inbox-item`

### Document/report PDFs and templates (10)

- `export.document-bill-pdf`
- `export.document-reimbursement-pdf`
- `export.document-bill-payment-pdf`
- `export.document-bill-payment-cheque-pdf`
- `export.document-cheque-pdf`
- `export.document-purchase-order-pdf`
- `export.document-vendor-credit-pdf`
- `export.management-package-pdf`
- `export.memorized-group-zip`
- `export.import-template-csv`

### Other uncovered web rows (67)

- `web.accounts.template`
- `web.assets.create`
- `web.assets.edit`
- `web.assets.index`
- `web.banking.reconcile`
- `web.banking.reconciliations.show`
- `web.banking.review`
- `web.banking.rules`
- `web.bill-payments.batch`
- `web.bill-payments.edit`
- `web.bill-payments.index`
- `web.bill-payments.print`
- `web.bill-payments.print-cheque`
- `web.bill-payments.show`
- `web.bills.edit`
- `web.bills.print`
- `web.cheques.edit`
- `web.cheques.print`
- `web.documents.attached-index`
- `web.documents.index`
- `web.documents.show`
- `web.employee-portal.edit-info`
- `web.employee-portal.login`
- `web.employee-portal.login.consume`
- `web.employee-portal.logout`
- `web.employees.index`
- `web.expenses.create`
- `web.expenses.edit`
- `web.expenses.index`
- `web.expenses.show`
- `web.inbound-email.ingest`
- `web.inbox.index`
- `web.inbox.show`
- `web.inventory.item-history`
- `web.journal.create`
- `web.journal.edit`
- `web.journal.index`
- `web.journal-entry-templates.create`
- `web.journal-entry-templates.edit`
- `web.journal-entry-templates.index`
- `web.payroll.employees.index`
- `web.portal.login.consume`
- `web.portal.pay`
- `web.purchase-orders.edit`
- `web.purchase-orders.index`
- `web.purchase-orders.print`
- `web.recurring-journal.create`
- `web.recurring-journal.edit`
- `web.recurring-journal.index`
- `web.recurring-journal.show`
- `web.reports.balance-sheet.sections`
- `web.reports.cash-flow-forecast`
- `web.reports.cash-flow.sections`
- `web.reports.income-statement.sections`
- `web.reports.management`
- `web.reports.memorized`
- `web.reports.sales-by-rep-detail`
- `web.reports.trial-balance`
- `web.transfers.create`
- `web.transfers.edit`
- `web.transfers.index`
- `web.transfers.show`
- `web.vendor-credits.create`
- `web.vendor-credits.edit`
- `web.vendor-credits.index`
- `web.vendor-credits.print`
- `web.vendor-credits.show`

## Group results (in the requested order)

| Group | Rows checked / on list | Result |
|---|---|---|
| Budgets (forms and reports) | 5 / 5 | PA5-02 (form month labels/default fiscal year); report maths matched. |
| Donations, pledges, grants, members and reports | 17 / 17 | No finding. Forms, lists, posting hand-off, roster/revenue/donor/fund/grant maths and grant recognition/defaults matched. |
| Opening balances (every step, import, template) | 6 / 6 (+ index re-read) | PA5-11 on the index (outside the list because parity-check-2 marked it deep). Importers/templates matched. |
| Tax returns and payments (forms, filing, payments) | 5 / 5 (+ show re-read) | PA5-04 (Void filter), PA5-05 (payment defaults), PA5-06 (missing list/detail columns; also affects show). |
| Reimbursements and print | 5 / 5 | PA5-08 (PDF labels/terms). Form, list, posting and payment matched. |
| Inventory and purchase reports | 3 / 3 | PA5-01 (FIFO costing order) is the relevant money defect; the three report builders otherwise matched. |
| Contact/vendor/customer list and activity reports | 1 / 1 | PA5-07 (Vendor Credit type/number/memo). |
| Nonprofit statements | 1 / 1 | No finding; the net-asset roll-forward matched. |
| Settings > Lists (including CSV import/templates) | 11 / 11 (+ items/item-categories re-read) | PA5-03: items and item-categories CSV import missing (those two rows were marked checked by parity-check-1 for fields only, so they are outside the list). Templates and the other list editors matched. |
| Staff calendar | 1 / 1 | No finding; grid range, weekday chips, filters, approve/deny actions matched. |
| Inbox email settings | 1 / 1 | No finding; enable/token/rotate/OCR and owner/admin gate matched. |
| Bank statement parsing (CSV/OFX/QFX/PDF) and duplicate detection | 2 / 2 | No finding; formats, parsers, fingerprints and duplicate checks matched. |
| Scheduled rates, depreciation, recurring and insight jobs | 10 / 17 | Rates, depreciation and insight command/schedule/queued paths checked; the other seven job rows were left not checked (see table). Recurring was already checked by parity-check-1. |
| PDF contents of documents and reports | 10 / 10 | PA5-08, PA5-09; other checked document PDFs and package/bundle PDFs matched. |
| Other uncovered web rows | 1 / 67 | `web.accounts.template` matched; the other 66 were left not checked. |

## Findings

### PA5-01 — FIFO stock-adjustment issues consume layers by date instead of receipt order (wrong money)

- **Laravel:** `app/Services/Inventory/FifoCostingService.php:83-88` consumes `StockLayer` rows ordered by `id` (`orderBy('id')`), i.e. the order the receipts were created, explicitly even when a receipt is backdated.
- **Go:** `internal/ledger/inventory.go:1509-1517` loads layers ordered `layer_date,sequence_order,public_id`, and `internal/ledger/inventory.go:1120-1125` re-sorts by `sequence_order` only for `invoice`/`sales_receipt`. A stock adjustment goes through `applyOutboundStock` (`:1109-1110`, `:838`) with `sourceKind` `adjustment`, so it keeps date order.
- **Concrete input and results:** company on FIFO. Enter receipt R1: 10 units @ 100c dated 2026-11-10 (layer id 1). Enter later receipt R2: 10 units @ 300c dated 2026-11-05 (layer id 2, backdated). Post a damage adjustment of -5 dated 2026-11-20.
  - Laravel: consumes layer id 1, issue value **500c**; remaining layers 5 @ 100c and 10 @ 300c.
  - Go: consumes the 2026-11-05 layer first, issue value **1,500c**; remaining layers 10 @ 100c and 5 @ 300c.
  - Total remaining inventory value is 3,500c both ways, but the adjustment expense/COGS and every later issue differ by 1,000c.
- **Proof:** throwaway test `TestZZParityFIFOBackdatedLayerOrder` in the copy above failed with `FIFO issue value = -1500, want -500 (Laravel consumes the first-entered layer id 1 @ 100)`.
- **Confidence:** high; runtime-proven. `web.inventory.adjustments.index` was marked checked by parity-check-1, but that review compared the page/fields, not the FIFO layer-consumption order; this is an additional gap found while checking the explicit inventory-costing requirement.

### PA5-02 — Budget form labels fiscal months as Jan–Dec and defaults to the calendar year (wrong money/data)

- **Laravel:** `resources/views/pages/budgets/form.blade.php:79-85` derives the default fiscal year from `company.fiscal_year_start_month`, and `:154-161` anchors the twelve grid labels to that month (a July fiscal year shows Jul…Jun).
- **Go/Vue:** `web/src/views/BudgetsView.vue:89-96` hard-codes `['Jan', …, 'Dec']` and `new Date().getUTCFullYear()`. The stored `month_1_cents` is still interpreted as the fiscal start month by `internal/reporting/budget.go:51-57`.
- **Concrete input and results:** company fiscal year starts July. Create a budget for FY 2026.
  - Laravel: columns Jul 2026 … Jun 2027; entering 1,000.00 in the first column stores July 2026.
  - Go: columns Jan … Dec 2026; entering 1,000.00 in the “Jan” column stores 1,000 in July 2026 (`month_1_cents`), so January actuals show 0 and July shows 1,000. In February 2026 Laravel defaults the fiscal year to 2025; Go defaults to 2026.
- **Confidence:** high (source-read; the persistence mapping is in the Go report loader).

### PA5-03 — Settings > Lists Items and Item Categories have no CSV import (missing feature)

- **Laravel:** items: `resources/views/pages/settings/lists/⚡items.blade.php:60-72` returns `ItemsImporter`, `:361` renders Import and `:568-582` the modal. Item categories: `⚡item-categories.blade.php:37-49` returns `ItemCategoriesImporter`, `:130` renders Import and `:183-197` the modal. Both preview, validate and commit the downloaded template.
- **Go/Vue:** `web/src/views/SettingsListsView.vue:324` makes the items tab non-editable, `:957-962` only links to the inventory editor, and the file has no import button, file input or import API call. `internal/web/reference_lists.go:29-37` exposes only list/save/delete for reference lists; there is no `items/import` or `item-categories/import` route. The QuickBooks migration importer in `internal/quickbooks/items.go` accepts the same item headers, but it is only reachable through the QuickBooks wizard, not Settings > Lists.
- **Concrete input and results:** download Laravel’s `items-import-template.csv`, add `WIDGET-001,Widget,Standard widget,inventory,Hardware,yes,4000,,1400,5000,49.99,TAX,10`, click Import → Preview → Import: Laravel creates the item and auto-creates “Hardware”. Go’s Settings > Lists > Items has no Import control or endpoint; the same row must be typed one at a time. For `Caskets,,"yes"` and `Wood Caskets,Caskets,yes`, Laravel creates the parent/child category tree; Go has no bulk path.
- **Confidence:** high. Note: `web.lists.items` and `web.lists.item-categories` were marked checked by parity-check-1 for their item fields (F-06/F-08), but that review did not check CSV import; the brief explicitly asks for the import on each Settings > Lists page, so this is reported as an additional gap. `web.accounts.index` (deep in parity-check-2) does have the generic chart import: `internal/quickbooks/chart.go:16-20` accepts the same `code, name, subtype[, parent_code, description]` template.

### PA5-04 — Tax return Void filter returns no rows (missing rule)

- **Laravel:** `app/Enums/TaxReturnStatus.php:9` stores `void`; `resources/views/pages/tax-returns/⚡index.blade.php:31` applies the selected status exactly, and `:57-61` offers `draft`, `filed`, `void`.
- **Go/Vue:** the Go record stores `voided` (`internal/ledger/tax.go:30`). `internal/web/tax_portal.go:274-280` translates the UI’s `draft` to the stored `prepared` but leaves `void` unchanged, so it queries `status = 'void'`. The Vue option is `value="void"` (`web/src/views/TaxReturnsView.vue:664`).
- **Concrete input and results:** file return TR-000001, then void it. Select Void in the Tax returns list: Laravel shows TR-000001; Go returns `{"items":[]}`. The All filter still shows it.
- **Confidence:** high.

### PA5-05 — Tax payment form defaults refunds to outgoing and offers expense accounts for refund interest (wrong money/data)

- **Laravel:** `resources/views/pages/tax-returns/⚡payment-form.blade.php:63-71` sets the direction from `taxReturn.net_cents` and prefills `net_amount` with `abs(net)`; `:120-128` and `:321-329` use **income** accounts for an incoming refund’s interest.
- **Go/Vue:** `web/src/views/TaxReturnsView.vue:244-251` always initialises `direction: 'outgoing'`, `net_amount_cents: 0`; `:996` always populates the interest-account select from `expenseAccounts`.
- **Concrete input and results:** a filed return with net **-250.00** (refund).
  - Laravel: heading “Record tax refund”, direction Incoming, amount 250.00, interest-account list shows income accounts.
  - Go: heading “Record tax payment”, direction Outgoing, amount 0.00, interest-account list shows expense accounts. A user who types 250.00 and saves posts an outgoing payment instead of an incoming refund.
- **Confidence:** high.

### PA5-06 — Tax return/payment list and detail omit ledger and audit columns (missing field)

- **Laravel:** the index shows Collected and Paid as well as Net (`resources/views/pages/tax-returns/⚡index.blade.php:95-98,110-112`). The show page renders the adjustments table and its posted entry (`⚡show.blade.php:305-344`), the ledger reconciliation (`:346-356`) and filing reference/notes (`:358-366`). The payment show page renders net, penalty, interest, commission, their account codes and the total (`⚡payment-show.blade.php:108-141`).
- **Go/Vue:** the index shows only Net (`web/src/views/TaxReturnsView.vue:675-690`). The filed/draft detail shows the tiles and snapshot lines only (`:918-970`); there is no adjustments table, reconciliation, filing reference or notes. The payment detail shows only date, direction, total and status (`:1002-1030`); net, penalty, interest, commission and account codes are absent. The API does return the data (`internal/ledger/tax_filing.go:396-415` for adjustments; the payment fields are in `TaxPayment`).
- **Concrete input and results:** file a return with a 50.00 “other” adjustment coded to a fee account and a 100.00 payment with 10.00 penalty and 5.00 interest. Laravel’s pages show the 50.00 adjustment, its fee account and the posted adjustment entry, and the payment’s 100.00 + 10.00 + 5.00 breakdown with account codes. Go shows collected/paid/other/net tiles plus snapshot lines on the return, and date/direction/115.00 total/status on the payment; the user cannot audit which adjustment or account produced the figure.
- **Confidence:** high. Note: `web.tax-returns.show` was marked `deep` by parity-check-2, but that report did not list this omission; `web.tax-returns.index` and `web.tax-returns.payments.show` are on the uncovered list.

### PA5-07 — Vendor Activity report loses the Vendor Credit type, number and memo (missing field)

- **Laravel:** `app/Services/Reporting/VendorActivityBuilder.php:47-57` includes `VendorCredit::class` with table `vendor_credits`, number `vendor_credit_no`, and hydrates that document’s memo (`:117-146`).
- **Go:** `internal/reporting/vendor_activity.go:15-24` has no `vendor_credit` entry in `vendorDocuments`. `vendorDocument` (`:94-106`) therefore falls back to `"Journal entry"`, uses the journal entry number rather than the credit number, and keeps the entry memo rather than the vendor credit memo.
- **Concrete input and results:** post vendor credit VC-000007 for 100.00 with memo “Returned goods”. Laravel’s Vendor Activity row is Type “Vendor Credit”, No. “VC-000007”, Memo “Returned goods”. Go’s row is Type “Journal entry”, No. the journal entry number, Memo the entry memo or blank.
- **Confidence:** high.

### PA5-08 — Reimbursement PDF labels the payee “Employee” and prints Terms/Due Date Laravel hides (minor)

- **Laravel:** `resources/views/pdf/bills/bill.blade.php:8-10` uses “Pay To” for a reimbursement, and `:100-117` omits the Terms/Due Date block for reimbursements.
- **Go:** `internal/reporting/document_load.go:86-90` sets the recipient label from the section, which for reimbursements is “Employee”; `:138` adds “Due Date” for every document that has the field, and `:148-158` adds “Terms” whenever a payment term is linked.
- **Concrete input and results:** reimbursement with terms “Net 30” and pay-by 2026-12-15. Laravel’s PDF says “Pay To” and shows neither Terms nor Due Date; Go’s PDF says “Employee”, “Terms Net 30”, “Due Date 12/15/2026”.
- **Confidence:** high.

### PA5-09 — Purchase order PDF drops the company address when `ship_to` is set (minor)

- **Laravel:** `resources/views/pdf/purchase-orders/purchase-order.blade.php:50-54` always builds the Ship To block from `ship_to` **plus** the company’s address line 1 and locality lines.
- **Go:** `internal/reporting/document_load.go:166-171` sets `doc.ShipTo` from `ship_to` when present, and only falls back to the company address when `ship_to` is empty.
- **Concrete input and results:** PO with Ship To “Warehouse 5” and company address “123 Main St, Austin, TX 78701”. Laravel’s PDF prints all three lines; Go prints only “Warehouse 5”.
- **Confidence:** high.

### PA5-10 — Member edit cannot change the linked contact (minor)

- **Laravel:** `resources/views/pages/members/⚡form.blade.php:223-229` renders the Contact select for an existing member; `:146-148` validates the submitted contact and `:171-184` saves it after the one-membership-per-contact check.
- **Go/Vue:** `web/src/views/MembersView.vue:340-345` binds `:disabled="isEdit"` on the contact select, and `payload()` (`:134-144`) sends the unchanged `form.contact_id`. The Go service would accept a different contact (`internal/ledger/membership.go:327-336` sets it), so this is a Vue-only missing control.
- **Concrete input and results:** member MEM-000001 is linked to contact Alice. Edit it and link Bob (who has no membership). Laravel saves the member against Bob; Go’s select is disabled, so the user must delete and recreate the member.
- **Confidence:** high.

### PA5-11 — Finalizing opening balances never moves the lock date backwards (minor)

- **Laravel:** `resources/views/pages/opening-balances/⚡index.blade.php:75-79` sets `company.lock_date` to the opening-balance as-of date unconditionally.
- **Go:** `internal/ledger/opening_balances.go:176-198` uses `max(oldLock, state.as_of_date)` and only moves the lock forward; the comment acknowledges Laravel writes the as-of date even over a later lock.
- **Concrete input and results:** current `lock_date` 2026-06-30, opening-balance as-of 2025-12-31. Laravel finalizes and sets `lock_date` to 2025-12-31, reopening Jan–Jun 2026 for editing; Go finalizes the workspace but leaves `lock_date` at 2026-06-30. This is a deliberate safety deviation, but it is a parity difference.
- **Confidence:** high.

## Candidates checked and not reported

- **Bank statement parsing:** Go supports CSV, XLS/XLSX, OFX/QFX/QBO and PDF with the same format enum, extension/sniff aliases, header synonym sets, fingerprint formula (`account|fitid|…` / `account|date|amount|normalized description`) and per-account committed-fingerprint duplicate checks as `app/Services/Banking/Import`. No divergence found in `internal/bankstatement` or `internal/ledger/bank_statement_import.go`.
- **Depreciation:** the Go schedule uses `net/life` with the final month absorbing the remainder, and skips unfinished months, disposal months, locked months, zero months and >60 catch-up months exactly like `app/Services/Assets/DepreciationSchedule.php` and `DepreciationGenerator.php`. The command/schedule/queued timings also match.
- **Rates:** `rates:fetch` and `rates:health` enumerate the same active foreign pairs, fetch the same date, store the same `source=api` rows and apply the same 26-hour staleness rule. The only metadata difference is that Go hard-codes `provider="frankfurter"` in `ledger.UpsertSharedProviderExchangeRate` (`internal/maintenance/cli_operator.go:120`, `internal/maintenance/rates.go:137`) while Laravel stores the configured driver; the provider is not displayed by the staff currency screen, so I did not count it.
- **Insights:** the US detector set matches one-for-one (the missing `PayrollRemittanceDueDetector` is CRA/PD7A, excluded Canada); the generator’s 21-day lookback, yesterday-category suppression, AI opt-in and idempotency match `DailyInsightGenerator`.
- **Opening-balance importers/templates:** all seven template header sets and examples match the Laravel importers; trial-balance full replacement, duplicate contact/account rejection, cheque-number skipping and the extra inventory/fixed-asset imports are present. The only opening-balance difference is PA5-11.
- **Nonprofit roll-forward:** `internal/reporting/net_assets.go` maps equity subtypes, folds accumulated surplus into unrestricted and computes excess as the change in surplus, matching `ReportCalculator::netAssetRollForward`.
- **Donations/grants/members reports:** the SQL group-bys, posted-status filters, signed amounts and deferred balance formula (`max(0, award − recognized)`) match `FundraisingReportCalculator` and `Member`/`Grant`.
- **Budget report maths:** grouping, budget-period intersection, variance percentage and favourable sign match `budget-vs-actual`/`by-month`; the defect is confined to the form’s month labels (PA5-02).
- **Inventory valuation for weighted-average companies:** Laravel’s report reads `stock_layers`, which the weighted-average service never writes, so Laravel shows zero; Go derives the value from movements. Go’s figure is the correct weighted-average value. I treated this as correcting a Laravel defect rather than a port regression and did not report it.
- **Open purchase orders:** Go derives effective open/partial/closed status, Laravel renders the stored status; on data produced by either app the stored status is only open/cancelled, so the report sets agree.
- **PDFs already checked by parity-check-1** (invoices, estimates, sales orders, credit memos, receipts, sales receipts, customer/portal statements) were not re-opened except where a shared Go path (document loader) was needed for PA5-08/09.

## Coverage

Every row from the list above. `checked` means I read the Laravel page/action/service and the Go/Vue counterpart at the level of routes, actions, fields, lists and the called service; `not checked` means I did not review it beyond the manifest note. Findings are the ids above.

Two findings also touch rows that are not in the uncovered list because earlier reviews marked them `deep`: PA5-06 additionally covers `web.tax-returns.show` (parity-check-2 deep) and PA5-11 is on `web.opening-balances.index` (parity-check-2 deep). I re-read those pages while checking the payment/step pages; the omissions were not in the earlier reports.


### Budgets (forms and reports)

| Row | Status | Findings |
|---|---|---|
| `web.budgets.create` | checked | PA5-02 |
| `web.budgets.edit` | checked | PA5-02 |
| `web.reports.budget-overview` | checked | — |
| `web.reports.budget-vs-actual` | checked | — |
| `web.reports.budget-vs-actual-by-month` | checked | — |

### Donations, grants, members and reports

| Row | Status | Findings |
|---|---|---|
| `web.donations.create` | checked | — |
| `web.donations.edit` | checked | — |
| `web.donations.index` | checked | — |
| `web.donations.show` | checked | — |
| `web.grants.create` | checked | — |
| `web.grants.edit` | checked | — |
| `web.grants.index` | checked | — |
| `web.grants.show` | checked | — |
| `web.members.create` | checked | — |
| `web.members.edit` | checked | PA5-10 |
| `web.members.index` | checked | — |
| `web.members.show` | checked | — |
| `web.reports.donations-by-donor` | checked | — |
| `web.reports.donations-by-fund` | checked | — |
| `web.reports.grants-summary` | checked | — |
| `web.reports.membership-revenue-by-level` | checked | — |
| `web.reports.membership-roster` | checked | — |

### Opening balances

| Row | Status | Findings |
|---|---|---|
| `web.opening-balances.cheques` | checked | — |
| `web.opening-balances.deposits` | checked | — |
| `web.opening-balances.payables` | checked | — |
| `web.opening-balances.receivables` | checked | — |
| `web.opening-balances.template` | checked | — |
| `web.opening-balances.trial-balance` | checked | — |

### Tax returns and payments

| Row | Status | Findings |
|---|---|---|
| `web.tax-returns.create` | checked | — |
| `web.tax-returns.edit` | checked | — |
| `web.tax-returns.index` | checked | PA5-04, PA5-06 |
| `web.tax-returns.payments.create` | checked | PA5-05 |
| `web.tax-returns.payments.show` | checked | PA5-06 |

### Reimbursements

| Row | Status | Findings |
|---|---|---|
| `web.reimbursements.create` | checked | — |
| `web.reimbursements.edit` | checked | — |
| `web.reimbursements.index` | checked | — |
| `web.reimbursements.print` | checked | PA5-08 |
| `web.reimbursements.show` | checked | — |

### Inventory and purchase reports

| Row | Status | Findings |
|---|---|---|
| `web.reports.inventory-stock-status` | checked | — |
| `web.reports.inventory-valuation` | checked | — |
| `web.reports.open-purchase-orders` | checked | — |

### Contact/vendor activity

| Row | Status | Findings |
|---|---|---|
| `web.reports.vendor-activity` | checked | PA5-07 |

### Nonprofit statements

| Row | Status | Findings |
|---|---|---|
| `web.reports.statement-of-changes-in-net-assets` | checked | — |

### Settings > Lists

| Row | Status | Findings |
|---|---|---|
| `web.lists.asset-categories` | checked | — |
| `web.lists.classifications` | checked | — |
| `web.lists.funds` | checked | — |
| `web.lists.index` | checked | — |
| `web.lists.locations` | checked | — |
| `web.lists.membership-levels` | checked | — |
| `web.lists.other-names` | checked | — |
| `web.lists.payment-methods` | checked | — |
| `web.lists.payment-terms` | checked | — |
| `web.lists.tax-codes` | checked | — |
| `web.lists.template` | checked | — |

### Staff calendar and inbox email

| Row | Status | Findings |
|---|---|---|
| `web.inbox-email.edit` | checked | — |
| `web.payroll.staff-calendar` | checked | — |

### Bank statement import

| Row | Status | Findings |
|---|---|---|
| `web.banking.import` | checked | — |
| `job.queued.process-bank-statement-import` | checked | — |

### Jobs

| Row | Status | Findings |
|---|---|---|
| `job.command.depreciation.generate` | checked | — |
| `job.command.insights.generate` | checked | — |
| `job.command.payroll.backfill-accounts` | not checked | — |
| `job.command.rates.fetch` | checked | — |
| `job.command.rates.health` | checked | — |
| `job.command.reports.send-scheduled` | not checked | — |
| `job.schedule.depreciation.generate` | checked | — |
| `job.schedule.integrity.check` | not checked | — |
| `job.schedule.insights.generate` | checked | — |
| `job.schedule.rates.fetch` | checked | — |
| `job.schedule.reports.send-scheduled` | not checked | — |
| `job.schedule.rates.health` | checked | — |
| `job.queued.generate-depreciation-for-company` | checked | — |
| `job.queued.generate-daily-insight-for-company` | checked | — |
| `job.queued.send-scheduled-report-emails-for-company` | not checked | — |
| `job.queued.replay-general-ledger-import` | not checked | — |
| `job.queued.process-inbox-item` | not checked | — |

### Exports/PDFs

| Row | Status | Findings |
|---|---|---|
| `export.document-bill-pdf` | checked | — |
| `export.document-reimbursement-pdf` | checked | PA5-08 |
| `export.document-bill-payment-pdf` | checked | — |
| `export.document-bill-payment-cheque-pdf` | checked | — |
| `export.document-cheque-pdf` | checked | — |
| `export.document-purchase-order-pdf` | checked | PA5-09 |
| `export.document-vendor-credit-pdf` | checked | — |
| `export.management-package-pdf` | checked | — |
| `export.memorized-group-zip` | checked | — |
| `export.import-template-csv` | checked | — |

### Other web rows

| Row | Status | Findings |
|---|---|---|
| `web.accounts.template` | checked | — |
| `web.assets.create` | not checked | — |
| `web.assets.edit` | not checked | — |
| `web.assets.index` | not checked | — |
| `web.banking.reconcile` | not checked | — |
| `web.banking.reconciliations.show` | not checked | — |
| `web.banking.review` | not checked | — |
| `web.banking.rules` | not checked | — |
| `web.bill-payments.batch` | not checked | — |
| `web.bill-payments.edit` | not checked | — |
| `web.bill-payments.index` | not checked | — |
| `web.bill-payments.print` | not checked | — |
| `web.bill-payments.print-cheque` | not checked | — |
| `web.bill-payments.show` | not checked | — |
| `web.bills.edit` | not checked | — |
| `web.bills.print` | not checked | — |
| `web.cheques.edit` | not checked | — |
| `web.cheques.print` | not checked | — |
| `web.documents.attached-index` | not checked | — |
| `web.documents.index` | not checked | — |
| `web.documents.show` | not checked | — |
| `web.employee-portal.edit-info` | not checked | — |
| `web.employee-portal.login` | not checked | — |
| `web.employee-portal.login.consume` | not checked | — |
| `web.employee-portal.logout` | not checked | — |
| `web.employees.index` | not checked | — |
| `web.expenses.create` | not checked | — |
| `web.expenses.edit` | not checked | — |
| `web.expenses.index` | not checked | — |
| `web.expenses.show` | not checked | — |
| `web.inbound-email.ingest` | not checked | — |
| `web.inbox.index` | not checked | — |
| `web.inbox.show` | not checked | — |
| `web.inventory.item-history` | not checked | — |
| `web.journal.create` | not checked | — |
| `web.journal.edit` | not checked | — |
| `web.journal.index` | not checked | — |
| `web.journal-entry-templates.create` | not checked | — |
| `web.journal-entry-templates.edit` | not checked | — |
| `web.journal-entry-templates.index` | not checked | — |
| `web.payroll.employees.index` | not checked | — |
| `web.portal.login.consume` | not checked | — |
| `web.portal.pay` | not checked | — |
| `web.purchase-orders.edit` | not checked | — |
| `web.purchase-orders.index` | not checked | — |
| `web.purchase-orders.print` | not checked | — |
| `web.recurring-journal.create` | not checked | — |
| `web.recurring-journal.edit` | not checked | — |
| `web.recurring-journal.index` | not checked | — |
| `web.recurring-journal.show` | not checked | — |
| `web.reports.balance-sheet.sections` | not checked | — |
| `web.reports.cash-flow-forecast` | not checked | — |
| `web.reports.cash-flow.sections` | not checked | — |
| `web.reports.income-statement.sections` | not checked | — |
| `web.reports.management` | not checked | — |
| `web.reports.memorized` | not checked | — |
| `web.reports.sales-by-rep-detail` | not checked | — |
| `web.reports.trial-balance` | not checked | — |
| `web.transfers.create` | not checked | — |
| `web.transfers.edit` | not checked | — |
| `web.transfers.index` | not checked | — |
| `web.transfers.show` | not checked | — |
| `web.vendor-credits.create` | not checked | — |
| `web.vendor-credits.edit` | not checked | — |
| `web.vendor-credits.index` | not checked | — |
| `web.vendor-credits.print` | not checked | — |
| `web.vendor-credits.show` | not checked | — |
