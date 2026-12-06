# Parity check 1 — customers, sales documents, inventory and the customer portal

- **Reviewer role:** review sub-agent (read-only; this file is the only write).
- **Baseline:** `ffa45c366383baee6556010155a42c2f3a185616` — `feat(pocketbase): payroll forms field by field, contacts created from forms, wage snapshots`. Confirmed with `git log -1`.
- **Scope:** staff pages, routes, actions, services, models, jobs, mail and commands for customers/contacts, estimates, sales orders, invoices, sales receipts, credit memos, customer receipts and refunds, deposits of receipts, customer statements, reminders, recurring sales documents, invoice templates/styles/settings and their PDFs, items/categories/pricing/inventory/stock adjustments, and the customer portal (login, pages, payments) and public links.
- **Method:** read the Laravel Livewire page/controller first, then the Go service/handler, then the Vue screen and its API client. Every candidate below was searched for under another route, component or service before being written. No Laravel runtime is available in this checkout (`vendor/` absent), and no live Go/SMTP/Stripe run was made; findings are source-read and cross-checked against the existing tests where relevant.
- **Totals:** 2 missing feature, 2 missing rule, 5 missing field, 6 minor. No wrong-money, data-corruption or security finding was proved.

---

## Findings

### F-01 — A deposit cannot include customer receipts (only pay-now sales receipts)

- **Severity:** missing feature (financial workflow blocked; money parked in Undeposited Funds cannot be cleared through the app).
- **Laravel:** `resources/views/pages/deposits/⚡form.blade.php:174-190` builds `availableReceipts` from **CustomerReceipt** (Receive Payment) *and* **SalesReceipt**; `app/Actions/Banking/SaveDeposit.php:104-116,146-158` accepts `customer_receipt_id` and `sales_receipt_id` deposit lines. `app/Services/Posting/DepositPoster.php:241-320` validates both sources.
- **Go/Vue:** the only picker endpoint is `GET /deposits/undeposited-sales-receipts` (`internal/web/banking_documents.go:28-38`), which reads `ledger.UndepositedSalesReceipts` (`internal/ledger/sales_receipt_deposits.go:105-123`) — that SQL selects only `FROM sales_receipts`. `web/src/views/DepositsView.vue:254-265` loads only that picker; customer-receipt lines are shown only when they were already on the deposit (`:266-279`). The general `BankingView.vue` deposit panel similarly loads only `undepositedSales` (`web/src/views/BankingView.vue:88,314-319,789`). The Go write path does support `customer_receipt_id` (`internal/ledger/v1_banking.go:583-632`), so only the staff UI/picker is missing.
- **Concrete example:** post a customer receipt of $500.00 into Undeposited Funds. Laravel's New deposit screen lists "REC-000001 · customer · $500.00" and can put it on the bank deposit. The Go New deposit screen lists no customer receipt; the receipt can never be added, and a manual "other" line to Undeposited Funds would not link or release the receipt.
- **Confidence:** high.

### F-02 — Stock-adjustment reasons do not match Laravel (Recount/Write-off missing, Count correction invented)

- **Severity:** missing feature (the UI and API cannot express two Laravel reasons; one non-Laravel reason is offered).
- **Laravel:** `app/Enums/StockAdjustmentReason.php:6-12` has `opening_balance`, `shrinkage`, `damage`, `recount`, `write_off`, `other`; the page defaults to `recount` (`resources/views/pages/inventory/⚡adjustments.blade.php:29,59`); API `app/Http/Requests/Api/V1/StoreStockAdjustmentRequest.php:34` accepts any enum case. `resources/api/openapi.yaml:1730` documents `recount` and `write_off`.
- **Go/Vue:** `internal/ledger/inventory.go:1802-1808` accepts only `opening_balance`, `count_correction`, `damage`, `shrinkage`, `other`; the collection's select is the same list (`migrations/1795700008_phase5_subledgers.go:69-75`); the Vue picker offers `count_correction` and no `recount`/`write_off` (`web/src/views/InventoryView.vue:77-83`); the form defaults to `opening_balance` (`web/src/views/InventoryView.vue:563-565`), not Laravel's `recount`.
- **Concrete example:** `POST /api/v1/stock-adjustments` with `"reason":"write_off"` is accepted by Laravel (`Rule::enum`) and by the Laravel staff form; the Go API returns a 422/400 invalid-reason response and the Go Vue dropdown has no such option. The Go docs themselves tell users to pick a "recount" or "write-off" (`web/src/docs/content.ts:5943,5945`).
- **Confidence:** high.

### F-03 — Customer-statement defaults and the open-invoice period filter differ

- **Severity:** missing rule (statement content/totals differ without the user asking).
- **Laravel:** `resources/views/pages/customers/⚡statement.blade.php:76-80,90-97` defaults open invoices to `all` and account activity to `this_fiscal_year_to_date`; `:230-250,298-317` lets an open-invoice statement have a lower bound (`openInvoicesStart()`), which is passed to both the preview and the PDF.
- **Go/Vue:** `web/src/views/CustomerStatementView.vue:31-33` initialises both types to the last 365 days (`isoToday(-365)`), and for open invoices always sends `start:''` (`:114-122,131-137`) while the start date input is disabled (`:285-288`). So an open-invoice statement can never be period-limited, and an activity statement defaults to a rolling year instead of fiscal-year-to-date.
- **Concrete example:** company fiscal year begins 1 July, today 29 Nov 2026. Laravel's activity statement defaults 2026-07-01 – 2026-11-29; the Vue statement defaults 2025-11-29 – 2026-11-29. On an open-invoice statement Laravel can show only invoices from 2026-01-01 with a balance-forward row; the Vue screen cannot.
- **Confidence:** high.

### F-05 — New customer receipts default to the first bank account, not Undeposited Funds

- **Severity:** missing rule (the receipt posts to the bank immediately instead of the undeposited clearing account Laravel uses).
- **Laravel:** `resources/views/pages/receipts/⚡form.blade.php:112-116` picks the active **Undeposited Funds** account first, falling back to the first bank account only when there is none; the sales-receipt form does the same (`resources/views/pages/sales-receipts/⚡form.blade.php:106-110`).
- **Go/Vue:** the options endpoint returns `deposit_accounts` in account-code order (`internal/web/sales_options.go:235-247`), and the customer-receipt form simply takes element zero (`web/src/views/ReceiptsView.vue:185-192`, `deposit.value = value?.deposit_to_account_id ?? opts.deposit_accounts[0]?.id`). On the seeded chart that is `1010 Savings` (bank), before `1200 Undeposited Funds` (`internal/companies/chart.go:154,458`). The sales-receipt form was already fixed to prefer undeposited (`web/src/views/SalesReceiptsView.vue:136-137`); the customer-receipt form was not.
- **Concrete example:** open Receive payment on a fresh company and choose an invoice; Laravel's Deposit to is 1200 Undeposited Funds, the Go form's is 1010 Savings. Saving without noticing changes the bank ledger and bypasses the deposit workflow (see F-01).
- **Confidence:** high.

### F-06 — Item type `other_charge` is missing and the new-item default is Inventory, not Service

- **Severity:** missing field (one Laravel item type cannot be selected/stored; the default also creates tracked items unintentionally).
- **Laravel:** `app/Enums/ItemType.php:10-16` includes `other_charge`; the item page requires an enum type (`resources/views/pages/settings/lists/⚡items.blade.php:81,183`) and defaults a new item to `service` (`:81`). The Go docs promise "Other charge" (`web/src/docs/content.ts:5927,6278`).
- **Go/Vue:** `validItemType` accepts only `inventory`, `non_inventory`, `service`, `bundle` (`internal/ledger/inventory.go:1793-1800`; error at `:1750-1751`); the collection select has the same four values (`migrations/1795700008_phase5_subledgers.go:11-16`); the Vue list has the same four (`web/src/views/InventoryView.vue:76`) and `resetItemForm()` defaults a new item to `inventory` (`:316-321`).
- **Concrete example:** create an item in Laravel with Type "Other charge"; Go's item editor has no such value and rejects `type:"other_charge"`. Open New item in Go: the type starts at Inventory (tracks stock and exposes asset/COGS fields), while Laravel starts at Service.
- **Confidence:** high.

### F-07 — Stock-adjustment lines lose the class/location dimensions

- **Severity:** missing field (the source document cannot record reporting dimensions, so its journal lines cannot be tagged).
- **Laravel:** `resources/views/pages/inventory/⚡adjustments.blade.php:35,47,79-80,289-308` has `class_id`/`location_id` per line and sends them to `app/Actions/Inventory/SaveStockAdjustment.php:82-94`, which stores both.
- **Go/Vue:** `StockAdjustmentLineInput` has only item, quantity, cost and notes (`internal/ledger/inventory.go:164-171`); `StockAdjustmentLineResult` returns no dimensions (`:184-193`); the Vue adjustment line form builds only `item_id`, `qty_change` and `unit_cost_cents` (`web/src/views/InventoryView.vue:604-638`) and its template has no class/location fields. The collection columns exist (`migrations/1795700210_reporting_dimensions.go:20-40`), but no write path fills them.
- **Concrete example:** a company that tracks classes posts a damage adjustment on "Warehouse" class in Laravel; the Go adjustment has no class field, so the resulting P&L line is unclassified and class reports omit it.
- **Confidence:** high.

### F-08 — Item categories have no parent and no active flag

- **Severity:** missing field (two Laravel category fields cannot be stored, shown or restored).
- **Laravel:** `app/Actions/MasterData/SaveItemCategory.php:12-39` saves `parent_id` and `is_active`; the page exposes both, validates the parent belongs to the company and refuses self-parenting (`resources/views/pages/settings/lists/⚡item-categories.blade.php:24-30,81-101,169-176`).
- **Go/Vue:** `ItemCategoryInput`/`Result` carry only `name` (`internal/ledger/inventory.go:88-100`); the collection has only name and timestamps (`migrations/1795700008_phase5_subledgers.go:283-291`); the Vue category form has only a name (`web/src/views/InventoryView.vue:313-314,520-528,1073-1100`) and the list renders only names (`:1108-1114`).
- **Concrete example:** Laravel's "Wholesale" parent with active/inactive children (e.g. "Discontinued") cannot be represented; a restored/imported category loses its parent and inactive state, and the Go picker offers every category as active.
- **Confidence:** high.

### F-09 — Customer-receipt list ignores paging (500-row cap) and both receipt lists omit "Deposited to"

- **Severity:** missing field (list paging makes page 2+ unreachable; one Laravel column missing on both lists).
- **Laravel:** `resources/views/pages/receipts/⚡index.blade.php:24-35` paginates 25 and prints `links()`; its table has a "Deposited to" column (`:84`). `resources/views/pages/sales-receipts/⚡index.blade.php:75-84` likewise has "Deposited to".
- **Go/Vue:** the staff handler reads a fixed `500` and starts at offset 0, never calling `parseListPage`, and returns `{"items": ...}` with no `meta` (`internal/web/subledger_docs.go:278-306`, query call at `:294`). `web/src/views/ReceiptsView.vue:89-96` sends `page`/`per_page` and reads `meta`, but the handler ignores both, so `listMeta` stays null and the pager `v-if="listMeta && ..."` (`:488`) never renders; the table has no "Deposited to" column (`:466-476`). The sales-receipts table also omits "Deposited to" (`web/src/views/SalesReceiptsView.vue:354-355`).
- **Concrete example:** with 600 receipts, Laravel shows 25 per page and reaches all 600; Go returns only the newest 500 and shows no pager, so the oldest 100 can never be reached. Neither Go list tells the user which account received the money.
- **Confidence:** high.

### F-10 — Emailed statements ignore the on-screen column selection and have no "CC my business email"

- **Severity:** missing field (attachment content and recipients differ from what the user chose).
- **Laravel:** `resources/views/pages/customers/⚡statement.blade.php:331-362` passes `StatementColumns::sanitize(..., $this->columns)` and appends the signed-in user to CC when `$this->ccSelf` is ticked; `app/Actions/Sales/SendCustomerStatement.php:38-79` forwards the columns to the PDF.
- **Go/Vue:** `portalStatementSendInput` has only to/cc/bcc/message/start/end/type (`internal/web/portal_staff.go:43-52`), and the statement PDF is built without a `cols` value (`:358-370`), so the emailed PDF uses the saved/default columns, not `activeColumnKeys`. The Vue send form has only To, CC and Message (`web/src/views/CustomerStatementView.vue:355-363`) and its POST body has no `cols`/CC-self (`:158-168`).
- **Concrete example:** untick "PO #" and tick "Terms" on the statement preview, then Email. Laravel's attached PDF reflects the visible columns and CCs the user when requested; Go emails the saved/default column set and has no CC-self control.
- **Confidence:** high.

### F-11 — A new customer receipt does not adopt the customer's preferred payment method

- **Severity:** minor (default field only; user can still choose manually).
- **Laravel:** `resources/views/pages/receipts/⚡form.blade.php:147-162` loads `contacts.preferred_payment_method_id` when a customer is selected and preselects it.
- **Go/Vue:** `salesCustomerOption` has no preferred-payment field (`internal/web/sales_options.go:34-39`), and `chooseCustomer()` only rebuilds applications and auto-applies (`web/src/views/ReceiptsView.vue:164-169`); `loadForm` sets `method` to null for a new receipt (`:185-193`).
- **Concrete example:** a customer whose profile says "Cheque" gets Cheque preselected in Laravel; Go leaves Payment method blank.
- **Confidence:** high.

### F-12 — The reminder worklist shows raw `:invoice`/`:amount`/`:due` placeholders

- **Severity:** minor (display-only; the scheduled email renders correctly).
- **Laravel:** `resources/views/pages/reminders/⚡index.blade.php:152` renders `$item['tier']->renderSubject($invoice)`, which replaces the placeholders (`app/Models/ReminderTier.php:75-97`).
- **Go/Vue:** the list handler copies the raw stored subject (`internal/web/reminders.go:101-106`, `Subject: row.Subject` from `t.subject` at `:146-166`); `web/src/views/RemindersView.vue:167` prints `item.subject`. The scheduled sender does render the body (`internal/maintenance/customer_mail.go:75-80`), so only the worklist preview is wrong.
- **Concrete example:** the Reminders page shows "Invoice :invoice is due soon"; Laravel shows "Invoice INV-000123 is due soon".
- **Confidence:** high.

### F-13 — A cheque created from a customer refund has no payee mailing address snapshot

- **Severity:** minor (printed cheque detail).
- **Laravel:** refund-by-cheque goes through `SaveCheque`, whose `payeeAddress()` copies the payee contact's billing address when no explicit address is passed (`app/Actions/Banking/SaveCheque.php:160-183`); `RecordCustomerRefund::byCheque` passes only `payee_contact_id` (`app/Actions/Sales/RecordCustomerRefund.php:132-147`).
- **Go:** the normal cheque path does snapshot the address (`internal/ledger/v1_banking.go:1094-1099`), but the refund path sets only `payee_contact`, `payee_name`, amount and memo (`internal/ledger/document_refund.go:327-345`). The printed refund cheque therefore has no address lines.
- **Concrete example:** refund a credit memo by cheque for a customer with a billing address; Laravel's draft cheque prints the name and address, Go's prints only the name.
- **Confidence:** high.

### F-14 — "Duplicate deposit" is missing from the Go deposit screen

- **Severity:** minor (missing action; the user can retype the deposit).
- **Laravel:** `resources/views/pages/deposits/⚡show.blade.php:115-123` links to `deposits.create?from={id}`; the form copies bank, memo and non-receipt lines (`resources/views/pages/deposits/⚡form.blade.php:57,126-127,146-171`).
- **Go/Vue:** `web/src/views/DepositsView.vue` has no duplicate control or `from` handling (only create/edit/show query parameters, `:57-59`); the Go deposit handlers have no duplicate/prefill route (`internal/web/banking_documents.go:25-120`).
- **Concrete example:** a monthly cash deposit with three "other" lines has to be retyped in Go; Laravel offers Duplicate.
- **Confidence:** high.

### F-15 — `invoice_settings.email_cc_self` is stored but never used

- **Severity:** minor (only affects installs where the setting was set outside the UI or restored; neither page exposes a checkbox).
- **Laravel:** `app/Actions/Sales/SendInvoiceReminder.php:66-67` CCs `email_from_address` when `email_cc_self` is true; `resources/views/pages/invoices/⚡show.blade.php:106-110` seeds the send modal's CC-self checkbox from the same setting.
- **Go:** `internal/companies/invoice_settings.go:91,149,199,485,536` stores and returns the field, but `internal/maintenance/customer_mail.go:55-81` builds a reminder with no CC, and `web/src/views/InvoicesView.vue:622-632` hard-codes `sendCcSelf.value = false` and `sendTo.value = ''` instead of using the setting/contact email.
- **Concrete example:** with `email_cc_self=true` and an `email_from_address`, Laravel copies the business address on reminder and staff invoice emails; Go sends only to the customer.
- **Confidence:** high (code), low impact.

### F-16 — Inactive invoice templates are offered and can be applied to a new invoice

- **Severity:** minor (rule/visibility).
- **Laravel:** `resources/views/pages/invoices/⚡form.blade.php:643-650` lists only `InvoiceTemplate::where('is_active', true)`.
- **Go/Vue:** `loadSalesOptions` lists every non-deleted template, ordered `-is_active,name` (`internal/web/sales_options.go:186-198`), and the Vue template picker renders all of `options.invoice_templates` (`web/src/views/InvoicesView.vue:984-990`).
- **Concrete example:** deactivate "Monthly maintenance" on the templates page; Laravel's New invoice template menu no longer offers it; Go still does, and applying it copies its lines.
- **Confidence:** high.

### F-04 candidate checked and rejected (not a finding)

- **Estimate "orphaned converted document" recovery.** Laravel's page has an `isOrphaned()`/revive path (`resources/views/pages/estimates/⚡show.blade.php:39-51,78-114`), and Go has no equivalent. On inspection this is only reachable when the converted invoice/order row is hard-deleted: Laravel's normal invoice delete is a soft delete (`app/Http/Controllers/Api/V1/InvoiceController.php:113-122`, `Invoice` uses `SoftDeletes`), which leaves `converted_invoice_id` set, so Laravel's own `isOrphaned()` is false too. No normal user path reaches the difference; I therefore did not report it.

---

## Coverage table

Definitions: **checked** = I read the Laravel page/controller/action and the Go/Vue counterpart at the level of routes, actions, fields, lists and the called service; **spot-checked** = route/handler/field surface compared, not every branch or API field; **not checked** = not reviewed beyond a glance. Findings are ids above.

### Web rows (63)

| Manifest row | Status | Findings |
|---|---|---|
| web.credit-memos.create | checked | — |
| web.credit-memos.edit | checked | — |
| web.credit-memos.index | checked | — |
| web.credit-memos.print | checked | — |
| web.credit-memos.show | checked | F-13 |
| web.customers.index | checked | — |
| web.customers.statement | checked | F-03, F-10 |
| web.customers.statement.download | checked | F-03 |
| web.customers.statement.print | checked | F-03 |
| web.deposits.create | checked | F-01 |
| web.deposits.edit | checked | F-01 |
| web.deposits.index | checked | — |
| web.deposits.show | checked | F-14 |
| web.estimates.create | checked | — |
| web.estimates.edit | checked | — |
| web.estimates.index | checked | — |
| web.estimates.print | checked | — |
| web.estimates.show | checked | — (orphan candidate rejected) |
| web.inventory.adjustments.index | checked | F-02, F-07 |
| web.inventory.index | checked | F-06, F-08 |
| web.inventory.item-history | not checked | — |
| web.invoice-templates.create | checked | — |
| web.invoice-templates.edit | checked | — |
| web.invoice-templates.index | checked | — |
| web.invoices.create | checked | F-16 |
| web.invoices.edit | checked | F-16 |
| web.invoices.index | checked | — |
| web.invoices.print | checked | — |
| web.invoices.show | checked | F-13, F-15 |
| web.lists.form-styles | checked | — |
| web.lists.item-categories | checked | F-08 |
| web.lists.items | checked | F-06 |
| web.portal.dashboard | checked | — |
| web.portal.invoices.pdf | checked | — |
| web.portal.invoices.show | checked | — |
| web.portal.login | checked | — |
| web.portal.login.consume | spot-checked | — |
| web.portal.logout | checked | — |
| web.portal.pay | spot-checked | — |
| web.portal.statement | checked | — |
| web.portal.statement.pdf | checked | — |
| web.receipts.create | checked | F-05, F-11 |
| web.receipts.edit | checked | F-05 |
| web.receipts.index | checked | F-09 |
| web.receipts.print | checked | — |
| web.receipts.show | checked | F-13 |
| web.recurring.create | checked | — |
| web.recurring.edit | checked | — |
| web.recurring.index | checked | — |
| web.recurring.show | checked | — |
| web.reminders.index | checked | F-12 |
| web.sales-orders.create | checked | — |
| web.sales-orders.edit | checked | — |
| web.sales-orders.index | checked | — |
| web.sales-orders.print | checked | — |
| web.sales-orders.show | checked | — |
| web.sales-receipts.create | checked | — |
| web.sales-receipts.edit | checked | — |
| web.sales-receipts.index | checked | F-09 |
| web.sales-receipts.print | checked | — |
| web.sales-receipts.show | checked | — |
| web.settings.inventory | not checked | — |
| web.settings.invoices | checked | — |

Note: the item type and category editors live inside `web.inventory.index` (F-06/F-08); the stock-adjustment-specific findings are on `web.inventory.adjustments.index` (F-02/F-07).

### API rows (43)

All were spot-checked against the Laravel controller/request and the Go `internal/apiv1` handler plus the existing golden/ability tests. No full field-by-field comparison was made.

| Manifest row | Status | Findings |
|---|---|---|
| api.v1.customers.index | spot-checked | — |
| api.v1.customers.show | spot-checked | — |
| api.v1.customers.store | spot-checked | — |
| api.v1.customers.update | spot-checked | — |
| api.v1.customers.destroy | spot-checked | — |
| api.v1.sales-orders.index | spot-checked | — |
| api.v1.sales-orders.show | spot-checked | — |
| api.v1.sales-orders.store | spot-checked | — |
| api.v1.sales-orders.update | spot-checked | — |
| api.v1.sales-orders.destroy | spot-checked | — |
| api.v1.sales-orders.fulfill | spot-checked | — |
| api.v1.sales-orders.cancel | spot-checked | — |
| api.v1.invoices.index | spot-checked | — |
| api.v1.invoices.show | spot-checked | — |
| api.v1.invoices.store | spot-checked | — |
| api.v1.invoices.update | spot-checked | — |
| api.v1.invoices.destroy | spot-checked | — |
| api.v1.invoices.post | spot-checked | — |
| api.v1.invoices.refund | spot-checked | F-13 |
| api.v1.receipts.index | spot-checked | — |
| api.v1.receipts.show | spot-checked | — |
| api.v1.receipts.store | spot-checked | — |
| api.v1.receipts.update | spot-checked | — |
| api.v1.receipts.destroy | spot-checked | — |
| api.v1.receipts.post | spot-checked | — |
| api.v1.credit-memos.index | spot-checked | — |
| api.v1.credit-memos.show | spot-checked | — |
| api.v1.credit-memos.store | spot-checked | — |
| api.v1.credit-memos.update | spot-checked | — |
| api.v1.credit-memos.destroy | spot-checked | — |
| api.v1.credit-memos.post | spot-checked | — |
| api.v1.credit-memos.refund | spot-checked | F-13 |
| api.v1.items.index | spot-checked | — |
| api.v1.items.show | spot-checked | — |
| api.v1.items.store | spot-checked | — |
| api.v1.items.update | spot-checked | — |
| api.v1.items.destroy | spot-checked | — |
| api.v1.stock-adjustments.index | spot-checked | F-02 |
| api.v1.stock-adjustments.show | spot-checked | F-02 |
| api.v1.stock-adjustments.store | spot-checked | F-02 |
| api.v1.stock-adjustments.update | spot-checked | F-02 |
| api.v1.stock-adjustments.destroy | spot-checked | — |
| api.v1.stock-adjustments.post | spot-checked | — |

### Jobs (6)

| Manifest row | Status | Findings |
|---|---|---|
| job.command.recurring.generate | checked | — |
| job.command.reminders.send | checked | F-15 |
| job.schedule.recurring.generate | checked | — |
| job.schedule.reminders.send | checked | F-15 |
| job.queued.generate-recurring-documents-for-company | checked | — |
| job.queued.send-payment-reminders-for-company | checked | F-15 |

### Exports (10)

| Manifest row | Status | Findings |
|---|---|---|
| export.document-invoice-pdf | checked | — |
| export.document-estimate-pdf | checked | — |
| export.document-sales-order-pdf | checked | — |
| export.document-credit-memo-pdf | checked | — |
| export.document-receipt-pdf | checked | — |
| export.document-sales-receipt-pdf | checked | — |
| export.statement-customer-print-pdf | checked | F-03 |
| export.statement-customer-download-pdf | checked | F-03 |
| export.statement-portal-pdf | checked | — |
| export.document-portal-invoice-pdf | checked | — |

---

## What I did not check

- **No Laravel execution.** `vendor/` is absent, so I could not run the PHP test suite or compare live HTML/PDF output. All Laravel statements are source-read.
- **No live Go/SMTP/Stripe run.** I did not start the binary, send mail, create a Stripe Checkout session or exercise the portal payment flow end to end.
- **`web.inventory.item-history` and `web.settings.inventory`** are the two rows explicitly marked not checked. I read their files and the report/settings plumbing but did not verify the item-movement maths, paging or every settings field.
- **API v1** rows were spot-checked, not field-by-field. I did not diff every request rule/response key for all 43 rows; the existing golden/ability tests are the main evidence for the ones without findings.
- **Money maths deep-dive limited to the paths read:** I compared line/tax/discount/markup formulas, invoice/credit-memo/receipt posting and refund caps. I did not independently recompute FIFO/weighted-average inventory valuation, foreign-currency conversion for every posting, or tax-filing/reconciliation interactions.
- **PDFs** were reviewed for content fields and logic (schedule, payment instructions, tax summary, ship fields, statements), not compared byte-for-byte or pixel-for-pixel. Visual styling is out of scope.
- **Backup/restore from a Laravel database** was not run. The enum/schema findings are source-based; an attempted restore of Laravel rows using `reason='recount'`, `reason='write_off'`, `type='other_charge'` or item-category `parent_id`/`is_active` would be the practical confirmation but was not executed.
- **Audit, notification and job side effects** were read where relevant (reminders/recurring), but I did not test delivery, retries or the audit chain.
- Out-of-scope items were not reported: Canada/UK features, languages, donation receipts, payroll tax engines, passkeys, migration squashing, accounting-basis default, retired rows, visual styling, accounting-audit request metadata, draft-create audit rows, asset source links, stock-movement notes/journal and report-section pruning.
