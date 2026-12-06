# Parity check 6 — the 73 rows left by parity-check-5

- **Reviewer role:** review sub-agent (read-only; this file is the only write).
- **Baseline:** `4978d339c56eb2eaf2d19b2520b57ebd496c322a` — `feat(pocketbase): audit request details, draft audit rows, asset sources, stock movement details`. Confirmed with `git log -1`; the worktree was clean when the review started.
- **Scope:** the exact 73 manifest rows that parity-check-5 left `not checked`, checked group by group below: assets; banking reconcile/review/rules; bill payments, bills and cheques; expenses; purchase orders; vendor credits; transfers; journal entries/templates; recurring journals; documents/inbox; employee-portal authentication; customer portal login/pay; payroll employee setup; report sections, forecast, management, memorized, sales-by-rep detail and trial balance; then the remaining web and job rows.
- **Method:** read the Laravel page/controller/command/job first, then the Go service/handler, then the Vue screen and its API client. Every candidate was searched for under another route, component, service or API before being written. Canada/UK features, French/other languages, donation receipts, US payroll tax engines, passkeys, migration squashing, accounting-basis default, visual styling, route section/role gates and all findings already recorded in parity-check-1 to 5 are out of scope. No Laravel runtime is available in this checkout (`vendor/` absent) and no live Go/SMTP/Stripe run was made.
- **Executable proofs (outside the worktree):** two throwaway tests in a copy at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/pc6-copy` proved PC6-11 (the payroll contact request returns `400 The limit must be between 1 and 100.`) and PC6-13 (a trial-balance request with `type=asset` still returns the income account). No worktree file other than this report was changed.
- **Totals:** 15 findings — 1 wrong money/data, 3 missing feature, 4 missing rule, 3 missing field, 4 minor. All 73 rows were checked.

## Exact 73-row handover list

| Row | parity-check-5 status |
|---|---|
| `job.command.payroll.backfill-accounts` | not checked |
| `job.command.reports.send-scheduled` | not checked |
| `job.schedule.integrity.check` | not checked |
| `job.schedule.reports.send-scheduled` | not checked |
| `job.queued.send-scheduled-report-emails-for-company` | not checked |
| `job.queued.replay-general-ledger-import` | not checked |
| `job.queued.process-inbox-item` | not checked |
| `web.assets.create` | not checked |
| `web.assets.edit` | not checked |
| `web.assets.index` | not checked |
| `web.banking.reconcile` | not checked |
| `web.banking.reconciliations.show` | not checked |
| `web.banking.review` | not checked |
| `web.banking.rules` | not checked |
| `web.bill-payments.batch` | not checked |
| `web.bill-payments.edit` | not checked |
| `web.bill-payments.index` | not checked |
| `web.bill-payments.print` | not checked |
| `web.bill-payments.print-cheque` | not checked |
| `web.bill-payments.show` | not checked |
| `web.bills.edit` | not checked |
| `web.bills.print` | not checked |
| `web.cheques.edit` | not checked |
| `web.cheques.print` | not checked |
| `web.documents.attached-index` | not checked |
| `web.documents.index` | not checked |
| `web.documents.show` | not checked |
| `web.employee-portal.edit-info` | not checked |
| `web.employee-portal.login` | not checked |
| `web.employee-portal.login.consume` | not checked |
| `web.employee-portal.logout` | not checked |
| `web.employees.index` | not checked |
| `web.expenses.create` | not checked |
| `web.expenses.edit` | not checked |
| `web.expenses.index` | not checked |
| `web.expenses.show` | not checked |
| `web.inbound-email.ingest` | not checked |
| `web.inbox.index` | not checked |
| `web.inbox.show` | not checked |
| `web.inventory.item-history` | not checked |
| `web.journal.create` | not checked |
| `web.journal.edit` | not checked |
| `web.journal.index` | not checked |
| `web.journal-entry-templates.create` | not checked |
| `web.journal-entry-templates.edit` | not checked |
| `web.journal-entry-templates.index` | not checked |
| `web.payroll.employees.index` | not checked |
| `web.portal.login.consume` | not checked |
| `web.portal.pay` | not checked |
| `web.purchase-orders.edit` | not checked |
| `web.purchase-orders.index` | not checked |
| `web.purchase-orders.print` | not checked |
| `web.recurring-journal.create` | not checked |
| `web.recurring-journal.edit` | not checked |
| `web.recurring-journal.index` | not checked |
| `web.recurring-journal.show` | not checked |
| `web.reports.balance-sheet.sections` | not checked |
| `web.reports.cash-flow-forecast` | not checked |
| `web.reports.cash-flow.sections` | not checked |
| `web.reports.income-statement.sections` | not checked |
| `web.reports.management` | not checked |
| `web.reports.memorized` | not checked |
| `web.reports.sales-by-rep-detail` | not checked |
| `web.reports.trial-balance` | not checked |
| `web.transfers.create` | not checked |
| `web.transfers.edit` | not checked |
| `web.transfers.index` | not checked |
| `web.transfers.show` | not checked |
| `web.vendor-credits.create` | not checked |
| `web.vendor-credits.edit` | not checked |
| `web.vendor-credits.index` | not checked |
| `web.vendor-credits.print` | not checked |
| `web.vendor-credits.show` | not checked |

---

## 1. Assets pages (3 rows)

| Row | Status | Finding |
|---|---|---|
| `web.assets.create` | checked | PC6-01, PC6-02 |
| `web.assets.edit` | checked | PC6-01, PC6-02 |
| `web.assets.index` | checked | PC6-02 |

**What was read.** Laravel `resources/views/pages/assets/⚡form.blade.php` (`mount`, `updatedAssetCategoryId`, `save`, account/category computed lists) and Laravel `⚡index.blade.php` (search, status/category/inactive filters, five sortable columns, 25-row paging). Go `internal/web/banking_assets_reports.go` (`/assets`, `/assets/{id}`, `/assets/source-prefill`, create/update/depreciate/dispose), `internal/ledger/assets.go` (`SaveAsset`, `GetAsset`, `projectAssetRecord`, depreciation/disposal) and `web/src/views/FixedAssetsView.vue` (list filters/sort/paging, create/edit form, depreciation and disposal dialogs). Status, category, edit-lock, source-prefill, numbering, depreciation-validation, closed-period and disposal rules were followed into the ledger service; exports/prints do not exist for this register.

### PC6-01 — A new asset ignores every default on the selected asset category

- **Severity:** minor (missing rule; wrong accounts can be saved without the user noticing).
- **Laravel:** `resources/views/pages/assets/⚡form.blade.php:135-161` (`updatedAssetCategoryId`) copies the category's default asset account, accumulated-depreciation account, depreciation-expense account and useful life into any blank field as soon as the category is chosen. The new form starts those fields blank (`:29-58`), so the category is the intended source.
- **Go/Vue:** `web/src/views/FixedAssetsView.vue:833-842` binds the category with `v-model.number` only; there is no change handler, and `openCreate()` (`:363-385`) instead pre-fills the first fixed-asset account into **both** the asset account and the accumulated-depreciation account, and the first expense account into the depreciation account. Selecting a category afterwards changes only `formCategory`.
- **Concrete input:** category “Vehicles” with defaults asset 1500, accumulated depreciation 1510, depreciation expense 6100, life 60 months. New asset, choose Vehicles, leave the rest as opened.
  - Laravel: Asset account 1500, accumulated depreciation 1510, expense 6100, life 60.
  - Go: Asset account 1500, accumulated depreciation **1500** (the same asset account), expense = first expense account, life blank. Saving is accepted; depreciation then credits a fixed-asset account instead of the accumulated-depreciation account.
- **Confidence:** high.

### PC6-02 — New assets get a non-Laravel status and an invented in-service date

- **Severity:** minor (missing field/data divergence; the In-service filter and asset lifecycle diverge).
- **Laravel:** `resources/views/pages/assets/⚡form.blade.php:60` defaults `status = 'in-service'`; `app/Enums/AssetStatus.php:5-10` has only `in-service`, `disposed`, `sold`, `lost`. `in_service_date` is nullable unless automatic depreciation is on (`⚡form.blade.php:190-207`), so a new asset saved without a date keeps `NULL`.
- **Go/Vue:** `web/src/views/FixedAssetsView.vue:381` defaults the form to `active` and offers `active`/`fully_depreciated` in addition to Laravel's four statuses (`:851-858`); `internal/ledger/assets.go:197-204` accepts those extra statuses and defaults an empty status to `active`. `internal/ledger/assets.go:229-232` replaces a blank in-service date with the acquired date.
- **Concrete input:** create an asset with acquired date 2026-01-15, no status choice, no in-service date.
  - Laravel stores `status='in-service'`, `in_service_date=NULL`; the register's In-service filter includes it.
  - Go stores `status='active'`, `in_service_date='2026-01-15'`; the In-service filter (`status='in-service'`) does **not** include it, and the asset now has a depreciation start date the user never entered.
- **Confidence:** high.

## 2. Banking: reconcile, reconciliation detail, review and rules (4 rows)

| Row | Status | Finding |
|---|---|---|
| `web.banking.reconcile` | checked | — |
| `web.banking.reconciliations.show` | checked | — |
| `web.banking.review` | checked | PC6-03 |
| `web.banking.rules` | checked | — |

**What was read.** Laravel reconcile page (`mount`, account switching, last-account recall, statement-date/service-charge/interest defaults, Begin/Edit details, toggle/mark-all, complete/cancel/undo, payment-method labelling, line sorting, account-currency amounts, history, attachments), reconciliation-show (cleared totals, difference, CSV/XLSX/PDF exports), review (review queue, contact/tax/bill pickers, accept, split, pay-bills, bulk actions, transfer pairs, create rule, excluded lines) and rules (CRUD fields, priority/active, match types, vendor/contact, edit lock). Go `bank_reconciliation.go`, `bank_reconciliation_exports.go`, `banking_review.go`, `bank_rules.go`, the matching ledger services, and `BankReconciliationsView.vue`, `BankingReviewView.vue`, `BankRulesView.vue`. The reconcile/detail/rules paths matched for actions, fields, defaults, equations, sorting, currency amounts, undo and exports; the existing PA-11 finding covers reading/attaching a dropped statement and is not repeated.

### PC6-03 — “For Review” records a categorized transaction without its tax code

- **Severity:** wrong money/data.
- **Laravel:** `resources/views/pages/banking/⚡review.blade.php:605-615` reads the row's selected purchase-tax codes and passes `taxCodeId`/`secondaryTaxCodeId` into `RecordStatementLine`; `:836-849` renders the tax picker on every outflow row, and `app/Livewire/Concerns/ManagesStatementLineTax.php` pre-fills it from the suggestion/contact default. The resulting expense is split into pre-tax expense plus recoverable ITC.
- **Go/Vue:** `web/src/views/BankingReviewView.vue:135-145` (`add`) posts only `account_id` and `contact_id`; the main review row has no tax control at all (the only tax selects are inside the split panel, `:383-415`). The API does accept `tax_code_id`/`secondary_tax_code_id` (`web/src/banking/statementImportApi.ts:270-275`; `internal/ledger/bank_statement_record.go:115-116`), so this is a UI omission, not a backend limitation.
- **Concrete input:** imported outflow of `-$113.00` from a vendor whose default purchase tax is 13% HST, with the imported line's suggested tax code set to HST. Choose the category and press Add.
  - Laravel: records an expense of $100.00 plus $13.00 recoverable HST; the bank line is $113.00, P&L expense $100.00, tax return shows a $13.00 ITC.
  - Go: records an expense of $113.00 with no tax; P&L expense is $13.00 too high and the tax return loses the ITC.
- **Confidence:** high.

## 3. Bill payments, bills and cheques (10 rows)

| Row | Status | Finding |
|---|---|---|
| `web.bill-payments.batch` | checked | — |
| `web.bill-payments.edit` | checked | PC6-04 |
| `web.bill-payments.index` | checked | — (PA-13 covers the missing Type column) |
| `web.bill-payments.print` | checked | — |
| `web.bill-payments.print-cheque` | checked | — |
| `web.bill-payments.show` | checked | — |
| `web.bills.edit` | checked | PC6-05 |
| `web.bills.print` | checked | — |
| `web.cheques.edit` | checked | PC6-05 |
| `web.cheques.print` | checked | — |

**What was read.** Laravel bill-payment index/form/batch/show (role toggle, contact-scoped open bills, memo from account number, cheque-reference requirement, save-and-print, posting/reposting, payment source, batch grouping by vendor), bill form (vendor creation, duplicate bill-number guard, terms, item defaults, account/tax/item defaults, per-line class/location, repost), cheque form (payee/address snapshot and write-back, duplicate number warning, per-line contact for AR/AP, tax, class/location, posting), and all four print controllers/PDF views. Go `bill_payments.go`, `subledger_docs.go` bill-payment handlers, `purchasing_ap.go` save/post, `v1_cheque*`, `document_print.go`, plus `BillPaymentsView.vue`, `BillsView.vue` and `ChequesView.vue`. PA-12/PA-13/PA-07/PA-08 are existing findings and are not repeated.

### PC6-04 — “Type: Employee” in Pay bills cannot record an employee reimbursement payment

- **Severity:** missing feature (the offered employee-reimbursement payment path cannot complete).
- **Laravel:** `resources/views/pages/bill-payments/⚡form.blade.php:77` stores `contactRole` (`vendor|employee`); `:221` selects `BillType::Reimbursement` for the employee role and `:230` sends it as `payment_type`; the form validates the contact against `is_employee` (`:178-181`) and posts/reposts through `BillPaymentPoster`.
- **Go/Vue:** `web/src/views/BillPaymentsView.vue:301-308` builds the payment body with `contact_id`, date, account, amount, applications and `post`, but **no `payment_type`**; the Type selector exists at `:503-512` and is used only to filter the contact list and refetch options. On the server an absent type normalizes to `vendor` (`internal/ledger/purchasing_ap.go:1462-1466`), and a vendor payment refuses a non-vendor contact (`:928-930`) or a reimbursement bill (`:1206-1207`).
- **Concrete input:** employee-only contact “Alex Employee” with a posted $50 reimbursement bill; choose Type = Employee, payee Alex, Apply $50, Save (post).
  - Laravel: creates `payment_type=employee_reimbursement`, debits Employee Reimbursements Payable, credits the bank, and the bill shows paid.
  - Go: the request carries no type, is treated as a vendor payment, and returns `contact … is not a vendor`; if the contact is also marked vendor, the posting step returns `bill … cannot be paid by payment type "vendor"`. No employee payment is recorded from this form.
- **Confidence:** high.

### PC6-05 — Selecting a line account does not apply the account's default purchase tax

- **Severity:** missing rule (tax and totals differ whenever the user relies on the account default).
- **Laravel:** the account-change handler fills a blank tax code from `accounts.default_tax_code_id` (purchase-usable only) on bills (`resources/views/pages/bills/⚡form.blade.php:265-270`), purchase orders (`⚡purchase-orders/⚡form.blade.php:172-177`), vendor credits (`⚡vendor-credits/⚡form.blade.php:201-206`), cheques (`⚡cheques/⚡form.blade.php:443-453`) and journal lines (`⚡journal/⚡form.blade.php:656-663`).
- **Go/Vue:** the corresponding account selects are plain `v-model` bindings with no change handler: `web/src/views/BillsView.vue:1079-1089`, `PurchaseOrdersView.vue:629-639`, `VendorCreditsView.vue:536-546`, `ChequesView.vue:827-833` and `JournalEntriesView.vue:467-477` (`chooseLineAccount` only resets contact/FX state). The Go account list already returns `default_tax_code_id` (`internal/web/accounts.go:147,180`; `web/src/accounting/api.ts:34`), so the data is available; only the form behaviour is missing.
- **Concrete input:** expense account “Office supplies” has default tax “HST 13%”; enter a bill line of $100.00 and pick that account.
  - Laravel: tax code becomes HST, line tax $13.00, bill total $113.00.
  - Go: tax code stays blank, line tax $0.00, bill total $100.00. The same omission makes a journal line lose its tax tag, a cheque/vendor-credit line untaxed, and a PO total lower than Laravel's.
- **Confidence:** high.

## 4. Expenses (4 rows)

| Row | Status | Finding |
|---|---|---|
| `web.expenses.create` | checked | — |
| `web.expenses.edit` | checked | — |
| `web.expenses.index` | checked | — |
| `web.expenses.show` | checked | — |

**What was read.** Laravel expense index (search by reference/payee, method filter, 25-row paging, payee links), form (`mount`, last-bank default, payee memo, per-line tax/class/location, draft-only editing, post/void), show (lines, tax breakdown, attachments, GL link, void). Go `expenses.go`, `expense_options.go`, `expense_service.go`, attachment routes and `ExpensesView.vue`. Fields, validation, draft/edit rules, posting/voiding, totals, filters and attachments matched. The only difference noted is a convenience default (Laravel remembers the last bank account; Go opens on the first home-currency expense-payment account) and was not counted because the selected account is visible before save.

## 5. Purchase orders (3 rows)

| Row | Status | Finding |
|---|---|---|
| `web.purchase-orders.edit` | checked | PC6-06 |
| `web.purchase-orders.index` | checked | — |
| `web.purchase-orders.print` | checked | — (PA5-09 is the existing print finding) |

**What was read.** Laravel PO form (vendor creation, terms/tax defaults, ship-to, item/account defaults, discount, class/location, editable-only-while-open), index (status tabs implemented with derived open/partial/closed subqueries, search, 25-row paging) and print. Go `purchase_orders.go`, `internal/ledger/purchase_orders.go` (save/edit gate, receive, cancel, delete) and `PurchaseOrdersView.vue`. Fields, status derivation, receive/cancel/delete guards and paging matched.

### PC6-06 — Choosing a vendor on a purchase order or vendor credit does not apply the vendor's defaults

- **Severity:** missing rule (terms and purchase tax are not defaulted; totals and printed terms differ).
- **Laravel:** purchase-order `selectContact` calls `applyContactDefaults` (`resources/views/pages/purchase-orders/⚡form.blade.php:201-209,230-251`), which sets the vendor's default payment terms and fills blank line taxes from the vendor's default purchase tax. Vendor credits do the same for tax (`⚡vendor-credits/⚡form.blade.php:229-236,257-274`).
- **Go/Vue:** the vendor selects have no change handler: `web/src/views/PurchaseOrdersView.vue:514-520` and `web/src/views/VendorCreditsView.vue:453-463` bind only `formVendor`. There is no watcher on `formVendor` in either file.
- **Concrete input:** vendor “Northwind” has default terms Net 30 and default purchase tax HST 13%; create a PO for one $100 line.
  - Laravel: Terms = Net 30, tax code HST, line tax $13, PO total $113; the printed PO shows “Terms: Net 30”.
  - Go: Terms blank, tax blank, line tax $0, PO total $100. A vendor credit for the same vendor is likewise $100 instead of $113, understating the AP credit.
- **Confidence:** high.

## 6. Vendor credits (5 rows)

| Row | Status | Finding |
|---|---|---|
| `web.vendor-credits.create` | checked | PC6-06 |
| `web.vendor-credits.edit` | checked | PC6-06 |
| `web.vendor-credits.index` | checked | — |
| `web.vendor-credits.print` | checked | — |
| `web.vendor-credits.show` | checked | — |

**What was read.** Laravel vendor-credit form (vendor creation, item/account/service-date/discount, tax and dimensions, post/repost, draft-only save), index (status/search/paging) and show (post/void/edit/print/attachments). Go `purchase_orders.go` vendor-credit routes, `internal/ledger/vendor_credits.go` save/post/void, `document_print` and `VendorCreditsView.vue`. Fields, posting, void, list/search/paging and print matched; PC6-06 is the vendor-default gap.

## 7. Transfers (4 rows)

| Row | Status | Finding |
|---|---|---|
| `web.transfers.create` | checked | — (PA-04 covers opted-in accounts) |
| `web.transfers.edit` | checked | — (PA-04 covers opted-in accounts) |
| `web.transfers.index` | checked | PC6-07 |
| `web.transfers.show` | checked | PC6-07 |

**What was read.** Laravel transfer form (last-bank default, from/to accounts including `use_in_transfers` accounts, cross-currency amount-received field, draft-edit/post rules, period/reconciliation locks), index (search by number/memo, From/To names, amount/status, paging) and show (from/to code/name, both amounts and currencies, home value, GL entry link, void). Go `listTransfers`, `internal/ledger/transfers.go` save/post/void and `TransfersView.vue`. Save/post/void guards, cross-currency amount validation and search matched; PA-04 already covers the UI's bank/card-only account filter and the missing account opt-in switches.

### PC6-07 — Transfer list and detail lose the account identity and cross-currency values

- **Severity:** missing field.
- **Laravel:** the index renders From and To account names (`resources/views/pages/transfers/⚡index.blade.php:78-93`); the show page renders each account's code and name, both amounts with their currencies, the home value for a cross-currency transfer, and the linked GL entry (`⚡show.blade.php:56-108`).
- **Go/Vue:** `internal/web/banking_assets_reports.go:474-486` returns only `from_account_id` and `to_account_id`, no names, currencies or `home_amount_cents`; `web/src/views/TransfersView.vue:494-514` renders only number/date/amount/status, and the detail (`:466-475`) resolves names through the form's account list (falling back to the numeric public ID) and shows no home value or journal-entry link.
- **Concrete input:** transfer T-000004 from 1010 Chequing to 2100 Visa, USD 500 out / CAD 690 in (home USD value 500).
  - Laravel list: `1010 Chequing`, `2100 Visa`; detail: both names, USD 500.00 / CAD 690.00, home value 500.00 USD, GL entry link.
  - Go list: no From/To columns at all. Go detail: “Chequing”/“Visa” only if those accounts happen to be in the bank/card filter; otherwise “1010”/“2100”; no CAD currency label, no home value and no GL link.
- **Confidence:** high.

## 8. Journal entries and journal-entry templates (6 rows)

| Row | Status | Finding |
|---|---|---|
| `web.journal.create` | checked | PC6-05 |
| `web.journal.edit` | checked | PC6-05 |
| `web.journal.index` | checked | — |
| `web.journal-entry-templates.create` | checked | — |
| `web.journal-entry-templates.edit` | checked | — |
| `web.journal-entry-templates.index` | checked | — |

**What was read.** Laravel journal index (status/search/paging), form (new/edit/duplicate, suggested number, source-linked header-only entries, template application and save-as-template, line contacts for AR/AP, foreign-currency debit/credit and rate handling, tax/class/location/fund, backdate warnings, save/post/void/reverse), template index/form (name, active, lines with debit/credit/memo/class/location/fund). Go `journal.go`, `journal_read.go`, `v1_journal.go`, `journal_templates.go`, the journal template collections and `JournalEntriesView.vue`/`JournalEntryTemplatesView.vue`. Index filters, paging, revision checks, locked-source entries, foreign lines, backdate confirmation, posting/void/reversal and template CRUD matched. PC6-05 is the account-default tax gap; applying a template also drops the template/account tax tag for the same reason.

## 9. Recurring journals (4 rows)

| Row | Status | Finding |
|---|---|---|
| `web.recurring-journal.create` | checked | PC6-08 |
| `web.recurring-journal.edit` | checked | PC6-08 |
| `web.recurring-journal.index` | checked | — |
| `web.recurring-journal.show` | checked | — |

**What was read.** Laravel recurring-journal index (frequency/next run/generated/status, 25-row paging), form (name/memo/frequency/day anchor/end rule, balanced lines with contact, class/location, memorize-from-entry), show (pause/resume/generate-now/delete, generated entries). Go `recurring_journals.go`, the schedule/generation service and `RecurringJournalsView.vue`. Frequency/anchor/end-rule validation, balancing, pause/resume, generate-now, delete, generated list and paging matched.

### PC6-08 — A recurring journal line cannot carry a customer or vendor

- **Severity:** missing field (AR/AP lines cannot be saved).
- **Laravel:** each recurring line has `contact_id` (`resources/views/pages/recurring-journal/⚡form.blade.php:34-60,175-210`), the page renders a contact picker, and `save()` sends it into the line (`:198-205`). The model/service stores it so generated entries keep the AR/AP subledger link.
- **Go/Vue:** `web/src/views/RecurringJournalsView.vue` has no contact property on `LineState` (`:120-129,152-153`) and `buildPayload` sends only account, debit, credit, memo, class, location and fund (`:475-483`). The server explicitly requires a contact for `accounts_receivable`/`accounts_payable` lines (`internal/web/recurring_journals.go:515-521`), so the omission is rejected.
- **Concrete input:** recurring monthly entry: debit `1200 Accounts Receivable` $100 for customer Acme, credit `4000 Sales` $100.
  - Laravel: saves the schedule with the customer on the AR line; generated drafts carry the customer.
  - Go: no contact control exists. The save payload has `contact_id` absent, and the API returns `422 Select a valid contact for the journal line.`; an existing recurring entry with an AR/AP contact cannot be re-saved from the Vue editor either.
- **Confidence:** high.

## 10. Documents and inbox (5 rows)

| Row | Status | Finding |
|---|---|---|
| `web.documents.attached-index` | checked | PC6-09 |
| `web.documents.index` | checked | — |
| `web.documents.show` | checked | — |
| `web.inbox.index` | checked | PC6-10 |
| `web.inbox.show` | checked | — |

**What was read.** Laravel documents index (root folders, child/file counts, shared badge, create folder), folder detail (breadcrumb visibility, uploads/document limits, rename file, remove file, subfolder, rename, sharing, delete), attachment index (search, 25-row paging, source label/link, uploader, size, edit description) and inbox (stage uploads, OCR queue, polling, dismiss; show review form with document type, vendor/contact, payment account or bank line, lines/tax, promote). Go `documents.go`, `internal/documents` (folders, inbox, OCR, promote), `inbound_email.go`, plus `DocumentsView.vue`, `DocumentFolderView.vue`, `AttachmentIndexView.vue`, `InboxView.vue`, `InboxItemView.vue`. Folder permissions/sharing, counts, uploads, file metadata, promotion targets/validation and OCR gating matched.

### PC6-09 — Attachment index shows record IDs instead of document numbers and loses asset/tax-return links

- **Severity:** minor (missing field/link).
- **Laravel:** `resources/views/pages/documents/⚡attached-index.blade.php:82-95` maps the source to its document number/name and a deep link: invoice number, bill number, credit-memo number, vendor-credit number, fixed-asset name, tax-return link; unknown sources fall back to the model's display name.
- **Go/Vue:** `web/src/views/AttachmentIndexView.vue:80-91` links only invoice, bill, credit memo, vendor credit, expense and inbox item, and the template prints `#<document_id>` (`:180-189`). The label map includes asset/tax-return names (`:93-105`) but `sourceTarget` has no asset or tax-return route, so those rows are unlinked; every linked row shows a public ID, not the document number/name.
- **Concrete input:** `warranty.pdf` attached to fixed asset A-0007, and `invoice.pdf` attached to INV-000042.
  - Laravel: “Fixed asset · A-0007” linked to the asset; “Invoice · INV-000042” linked to the invoice.
  - Go: “Fixed assets #7” with no link; “Invoices #42” linked by numeric public ID.
- **Confidence:** high.

### PC6-10 — Inbox does not refresh while OCR is processing

- **Severity:** minor (missing live status; the user must reload).
- **Laravel:** `resources/views/pages/inbox/⚡index.blade.php:93` adds `wire:poll.3s` while any item is Pending/Processing, so the row moves to Needs review without user action.
- **Go/Vue:** `web/src/views/InboxView.vue` loads once on mount (`:90`) and has no timer, polling or refresh control; after `upload()` it calls `load()` immediately (`:45-56`), while the item is still `pending`, and then never updates. The row stays Pending until the user navigates away and back.
- **Concrete input:** drop a receipt; OCR takes eight seconds.
  - Laravel: the list changes to “Needs review” after the next 3-second poll.
  - Go: the list shows “Pending” indefinitely on that page; the Review button does not appear until a manual reload.
- **Confidence:** high.

## 11. Employee-portal authentication (4 rows)

| Row | Status | Finding |
|---|---|---|
| `web.employee-portal.edit-info` | checked | — |
| `web.employee-portal.login` | checked | — |
| `web.employee-portal.login.consume` | checked | — |
| `web.employee-portal.logout` | checked | — |

**What was read.** Laravel employee login (password sign-in, enumeration-safe failures, rate limiting, emailed magic link, `EmployeePortalSessionController::consume/destroy`), edit-info (identity, mailing address, password set/change) and Go `employee_portal.go`, `ledger` portal password service and `EmployeeInfoView.vue`/`PortalView.vue`. Rate limits, generic refusals, per-company password binding, 72-byte limit, session rotation, address validation and logout matched. The port uses an emailed one-time **code** instead of Laravel's magic-link URL; the same mailbox-proof sign-in and password reset outcome is reached, so it is recorded as a deliberate interaction difference rather than a finding.

## 12. Customer portal login and pay (2 rows)

| Row | Status | Finding |
|---|---|---|
| `web.portal.login.consume` | checked | — |
| `web.portal.pay` | checked | — |

**What was read.** Laravel `Portal\SessionController::consume/destroy`, portal pay page (`openInvoices`, total due, Stripe PaymentIntent, payment instructions), Go `portal.go` (customer context, invoice list/detail, total due/payable, Stripe service, PDFs) and `PortalView.vue`/`PortalPay.vue`. Portal scoping to the signed-in customer, open-invoice filter, balance arithmetic, Stripe availability, company currency and payment instructions matched; the port uses an emailed code and Stripe Checkout redirect instead of a magic link and embedded Payment Element. Those are different interaction surfaces with the same authenticated-payment outcome, not a parity finding.

## 13. Payroll employee setup (1 row)

| Row | Status | Finding |
|---|---|---|
| `web.payroll.employees.index` | checked | PC6-11 |

**What was read.** Laravel payroll employee index (active employees only, search by display name, “only not enrolled”, enrolled status/province/pay basis/rate, 25-row paging) and Go `PayrollEmployeesView.vue` + `contacts.go` directory. The profile/setup editor itself is out of this row; the list request is the issue.

### PC6-11 — The payroll employee-setup list cannot load at all

- **Severity:** missing feature (page unusable).
- **Laravel:** `resources/views/pages/payroll/employees/⚡index.blade.php:28-34` lists `is_employee`, active employees, 25 per page, with search and the “only not enrolled” filter.
- **Go/Vue:** `web/src/views/PayrollEmployeesView.vue:150-157` calls `directory.listContacts(slug, { role: 'employee', limit: 200 })`. The contacts API rejects any `limit` above 100 (`internal/web/contacts.go:213-216`, “The limit must be between 1 and 100.”), so `loadList()` throws and `loadError` is shown instead of the employee table. The page also does no server paging and does not pass `active=true`, so even with a legal limit it would include inactive employees and stop at the first page.
- **Concrete input:** open Payroll → Employees for any company.
  - Laravel: the active employee list renders (25/page).
  - Go: `GET /api/lineledger/companies/<slug>/contacts?role=employee&limit=200` returns `400 {"message":"The limit must be between 1 and 100."}`; the page shows the error and no employees. Proven in the copy: `limit=200 -> 400`, `limit=100 -> 200`.
- **Confidence:** high (executed).

## 14. Reports: sections, forecast, management, memorized, sales-rep detail, trial balance (8 rows)

| Row | Status | Finding |
|---|---|---|
| `web.reports.balance-sheet.sections` | checked | PC6-12 |
| `web.reports.cash-flow-forecast` | checked | — |
| `web.reports.cash-flow.sections` | checked | PC6-12 |
| `web.reports.income-statement.sections` | checked | PC6-12 |
| `web.reports.management` | checked | — |
| `web.reports.memorized` | checked | — |
| `web.reports.sales-by-rep-detail` | checked | — |
| `web.reports.trial-balance` | checked | PC6-13 |

**What was read.** Laravel section pages and `app/Concerns/ManagesReportSections.php` (create/edit/delete, move account, move section up/down, cash-flow activity override, account assignment); cash-flow forecast (weekly/monthly, floor, doubtful-days, opening/lowest/run-rate tiles, low-cash alert, chart, period table, item and doubtful tables); management package builder (presets, comparison, cover/logo/TOC, items/order, PDF); memorized page (groups, ungrouped, run/delete, email schedules, history, group ZIP); sales-by-rep detail (documents/accounts views, comparison, CSV); trial balance (as-of, account-type filter, normal-balance debit/credit projection, totals, out-of-balance warning, GL drill links, CSV/XLSX/PDF). Go `report_sections.go`, `reporting/cash_forecast.go`, `reporting/legacy.go`, `report_view.go`, `report_bundle.go`, `report_email.go`, `saved_reports.go`, `reporting/sales.go`, `trial_balance.go` and the Vue `ReportSectionsView.vue`, `ReportViewer.vue`, `ManagementReportsView.vue`, `SavedReportsView.vue`, `ItemHistoryView.vue`. Forecast parameters/tables, package settings/order/PDF, saved-report groups/schedules/history and sales-rep detail rows matched.

### PC6-12 — Report section pages cannot rename a section or change its order

- **Severity:** missing feature.
- **Laravel:** `app/Concerns/ManagesReportSections.php:101-135` opens an edit form and updates a section's `name`/`group_key`; `:178-215` swaps `sort_order` with the neighbour, and `resources/views/partials/reports/sections-group.blade.php:17-19` renders the up/down/pencil buttons. The section order controls the subtotal order on the statement.
- **Go/Vue:** `web/src/views/ReportSectionsView.vue` only creates sections (`:145-158`), removes them (`:160-163`), moves accounts between them (`:165-174`) and saves the whole list (`:184-197`); the template renders the section name as text with only a Remove button (`:280-290`). There is no rename input, no edit action, and no up/down control or `sort_order` in the payload.
- **Concrete input:** three custom balance-sheet sections “Current”, “Payroll costs”, “Long-term”; rename “Payroll costs” to “Salaries” and move “Long-term” above “Current”.
  - Laravel: pencil edits the name; chevrons reorder; the balance sheet subtotals change order.
  - Go: renaming requires deleting the section (which unassigns its accounts) and recreating it; ordering cannot be changed at all, so the statement keeps insertion order. The same gap exists on all three section pages.
- **Confidence:** high.

### PC6-13 — Trial balance ignores the account-type filter (and drops the GL drill links)

- **Severity:** missing rule (filtered request returns the wrong rows/totals).
- **Laravel:** `resources/views/pages/reports/⚡trial-balance.blade.php:71-98` skips accounts whose type does not match `accountType`, and recomputes the debit/credit totals from the surviving rows; `:152-157` offers All types/Asset/Liability/Equity/Income/Expense; `:166-180` links each code/name to the General Ledger for the fiscal-year start through the as-of date.
- **Go/Vue:** the only `type` filter offered is “Balance type” with `fiscal`/`cumulative` (`web/src/reports/filters.ts:52`). `internal/reporting/engine.go:373-374` assigns that value to `p.View`, and the trial-balance builder uses `p.View` only to choose cumulative vs fiscal (`internal/reporting/legacy.go:36-41`); it never filters `value.Accounts` by account type. The resulting table also has no row drills (`legacy.go:48-52`).
- **Concrete input:** post a journal debiting bank 1000 $1,250 and crediting income 4000 $1,250; open the trial balance as of 2026-10-31 and choose Type = Asset.
  - Laravel: one row (1000 Asset, debit $1,250); totals debit $1,250, credit $0.
  - Go: the browser does not offer Asset (only Fiscal/Cumulative). A direct request `GET .../reports/view/reports.trial-balance?as_of=2026-10-31&type=asset` returned **both** rows — `1000 asset` and `4000 income` — with totals debit $1,250/credit $1,250. Proven in the copy.
- **Confidence:** high (executed).

## 15. Everything else: employees, inbound email, inventory history and jobs (10 rows)

| Row | Status | Finding |
|---|---|---|
| `web.employees.index` | checked | — |
| `web.inbound-email.ingest` | checked | — |
| `web.inventory.item-history` | checked | PC6-14 |
| `job.command.payroll.backfill-accounts` | checked | — (Canadian payroll; out of scope) |
| `job.command.reports.send-scheduled` | checked | — |
| `job.schedule.integrity.check` | checked | PC6-15 |
| `job.schedule.reports.send-scheduled` | checked | — |
| `job.queued.send-scheduled-report-emails-for-company` | checked | — |
| `job.queued.replay-general-ledger-import` | checked | — |
| `job.queued.process-inbox-item` | checked | — |

**What was read.** Laravel employees index and the shared contacts screen; inbound-email controller (token, sender membership, attachments, staging); item-history page (`StockMovement` rows, source/reversal, 50-row paging); payroll backfill command; scheduled-report command/job (owner re-authorization, renderable targets, pause reasons, one send per missed run, end rules, per-company timezone); integrity command (audit chain, double-entry, balance/payment caches, tax on control-account cheque lines, foreign units, alert email); QuickBooks replay job; inbox OCR job. Go `employees` directory via `ContactsView.vue`, `inbound_email.go`, `internal/documents/ocr.go`, `internal/maintenance/report_email.go` and CLI, `internal/ledger/quickbooks_worker.go`, `internal/scheduler/schedule.go`, `cmd/lineledger/operator_commands.go` and the report/inventory services. Report scheduling, replay fencing/progress/cleanup, inbox OCR gating/suggestions and inbound-email authentication matched; the two gaps below are new.

### PC6-14 — Item history loses the source document and reversal marker (and ignores paging)

- **Severity:** missing field.
- **Laravel:** `resources/views/pages/inventory/⚡item-history.blade.php:26-30` paginates 50 movements newest-first; `:61-81` renders Date, **Source** (`Bill #12` / `Sale #34` / `Manual`), the **Reversal** badge, quantity change, unit cost, value and notes.
- **Go/Vue:** `internal/reporting/legacy.go:79-87` builds only Date, Type (movement kind), quantity change/after, unit cost/value/after and notes; `web/src/views/ItemHistoryView.vue:84-106` displays exactly those columns. `StockHistory` returns `SourceKind`/`SourceID` and `JournalEntryID` (`internal/ledger/stock_history.go:72-77`) but the table projection drops them. The API also returns every movement (no limit/page), so the Laravel 50-row paging is absent.
- **Concrete input:** item Widget has a purchase of 10 from Bill BILL-000012 and a later reversal of 2.
  - Laravel: rows “Bill #12”, quantity +10 and “Bill #12” with a Reversal badge, quantity -2, 50 per page.
  - Go: rows say only “purchase”/“adjustment”/etc.; the bill number and reversal badge are gone, and the page contains every movement.
- **Confidence:** high.

### PC6-15 — The 04:00 integrity schedule never emails the alert

- **Severity:** missing rule (notification).
- **Laravel:** `app/Console/Commands/CheckLedgerIntegrity.php:495-507` emails `LedgerIntegrityAlert` to the configured recipients (or site admins) when issues are found; `routes/console.php:47-48` runs it daily at 04:00 with `SchedulerFailureAlert`.
- **Go/Vue:** the durable scheduler that owns the 04:00 company check states “This package does not send mail, call providers, or write ll_jobs” (`internal/scheduler/schedule.go:1-7`) and its anomaly branch only logs (`:259-268`). The operator `integrity:check` command does queue an alert (`cmd/lineledger/operator_commands.go:166-172`), but the scheduled path calls `ledger.CheckIntegrity`/`audit.Verify` through `runHeld` and never enqueues an email.
- **Concrete input:** tamper with one accounting-audit row. The 04:00 run records `status=anomaly` and logs “company integrity discrepancy”.
  - Laravel: the next `integrity:check` fails and sends the alert email to the ledger-integrity recipients.
  - Go: the scheduled run writes the anomaly and log only; no email is sent unless an operator separately runs the CLI command.
- **Confidence:** high.

---

## Coverage table

All 73 handover rows were read at the level described above.

| Row | Status |
|---|---|
| `job.command.payroll.backfill-accounts` | checked (Canadian payroll; out of scope) |
| `job.command.reports.send-scheduled` | checked |
| `job.schedule.integrity.check` | checked — PC6-15 |
| `job.schedule.reports.send-scheduled` | checked |
| `job.queued.send-scheduled-report-emails-for-company` | checked |
| `job.queued.replay-general-ledger-import` | checked |
| `job.queued.process-inbox-item` | checked |
| `web.assets.create` | checked — PC6-01, PC6-02 |
| `web.assets.edit` | checked — PC6-01, PC6-02 |
| `web.assets.index` | checked — PC6-02 |
| `web.banking.reconcile` | checked |
| `web.banking.reconciliations.show` | checked |
| `web.banking.review` | checked — PC6-03 |
| `web.banking.rules` | checked |
| `web.bill-payments.batch` | checked |
| `web.bill-payments.edit` | checked — PC6-04 |
| `web.bill-payments.index` | checked |
| `web.bill-payments.print` | checked |
| `web.bill-payments.print-cheque` | checked |
| `web.bill-payments.show` | checked |
| `web.bills.edit` | checked — PC6-05 |
| `web.bills.print` | checked |
| `web.cheques.edit` | checked — PC6-05 |
| `web.cheques.print` | checked |
| `web.documents.attached-index` | checked — PC6-09 |
| `web.documents.index` | checked |
| `web.documents.show` | checked |
| `web.employee-portal.edit-info` | checked |
| `web.employee-portal.login` | checked |
| `web.employee-portal.login.consume` | checked |
| `web.employee-portal.logout` | checked |
| `web.employees.index` | checked |
| `web.expenses.create` | checked |
| `web.expenses.edit` | checked |
| `web.expenses.index` | checked |
| `web.expenses.show` | checked |
| `web.inbound-email.ingest` | checked |
| `web.inbox.index` | checked — PC6-10 |
| `web.inbox.show` | checked |
| `web.inventory.item-history` | checked — PC6-14 |
| `web.journal.create` | checked — PC6-05 |
| `web.journal.edit` | checked — PC6-05 |
| `web.journal.index` | checked |
| `web.journal-entry-templates.create` | checked |
| `web.journal-entry-templates.edit` | checked |
| `web.journal-entry-templates.index` | checked |
| `web.payroll.employees.index` | checked — PC6-11 |
| `web.portal.login.consume` | checked |
| `web.portal.pay` | checked |
| `web.purchase-orders.edit` | checked — PC6-06 |
| `web.purchase-orders.index` | checked |
| `web.purchase-orders.print` | checked |
| `web.recurring-journal.create` | checked — PC6-08 |
| `web.recurring-journal.edit` | checked — PC6-08 |
| `web.recurring-journal.index` | checked |
| `web.recurring-journal.show` | checked |
| `web.reports.balance-sheet.sections` | checked — PC6-12 |
| `web.reports.cash-flow-forecast` | checked |
| `web.reports.cash-flow.sections` | checked — PC6-12 |
| `web.reports.income-statement.sections` | checked — PC6-12 |
| `web.reports.management` | checked |
| `web.reports.memorized` | checked |
| `web.reports.sales-by-rep-detail` | checked |
| `web.reports.trial-balance` | checked — PC6-13 |
| `web.transfers.create` | checked |
| `web.transfers.edit` | checked |
| `web.transfers.index` | checked — PC6-07 |
| `web.transfers.show` | checked — PC6-07 |
| `web.vendor-credits.create` | checked — PC6-06 |
| `web.vendor-credits.edit` | checked — PC6-06 |
| `web.vendor-credits.index` | checked |
| `web.vendor-credits.print` | checked |
| `web.vendor-credits.show` | checked |

**Rows not checked: none.** Every row in the handover list was reviewed. The review did not re-audit the in-scope areas already reported as findings in parity-check-1 to 5; those remain with their original owners.
