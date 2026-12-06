# Parity fixes 6a — PC6-11, 03, 06, 05, 08, 09, 10, 12, 15

- **Baseline:** `4978d339c56eb2eaf2d19b2520b57ebd496c322a` (confirmed with `git log -1` before editing; the worktree was clean).
- **Scope:** only the nine confirmed findings assigned to this lane, in the requested order. Files owned by other workers (BillsView, BillPaymentsView, ChequesView, FixedAssetsView, TransfersView, ChartOfAccountsView, InvoicesView, InventoryView, ItemHistoryView, DepositsView, ReceiptsView, ReportViewer, TaxReturnsView, BudgetsView, MembersView, RecurringDocumentsView, CompanySettingsView and their Go code) were not edited. One sweep defect lands in `RecurringDocumentsView.vue` and is listed, not fixed.
- **No commits, pushes, stashes, resets, live services or subagents.** Money stays int64 cents; every touched read/write remains company-scoped. No authentication or permission rule was weakened; no API key or AI-app scope gained access.
- **Test style:** Vue tests drive the real form (the API is injected); Go tests drive the real HTTP route and PocketBase collections.

---

## PC6-11 — payroll employee list refused `limit=200`, and the contact pickers silently stopped at one page

**Laravel source.** `resources/views/pages/payroll/employees/⚡index.blade.php:28-34` lists active `is_employee` contacts, 25 per page, with search and the “only not enrolled” filter. The journal, purchase and vendor-credit forms use the same active contact directory without a size cap of their own.

**Fix.**

- `web/src/contacts/api.ts:325` adds `listAllContacts(api, slug, options)`, which requests `limit=100` (the server's maximum) and follows `next_after` until the cursor is empty, guarding against a repeated cursor.
- `web/src/views/PayrollEmployeesView.vue:152` and `web/src/views/PayRunsView.vue:180` now call it with `{ role: 'employee', active: true }` instead of `limit: 200`; inactive employees are no longer listed and every page is reachable.
- `web/src/views/JournalEntriesView.vue:312` now walks all active contacts instead of stopping after its single `limit=100` page.
- `web/src/views/PurchaseOrdersView.vue:235` and `web/src/views/VendorCreditsView.vue:228` now walk `{ role: 'vendor', active: true }`; previously they sent no limit, so the route's default 50-row page silently hid the rest.
- `internal/web/payroll.go:271-274` returns every payroll cheque for a run (Laravel's pay-run page has no pager), instead of silently stopping at 100.

**Sweep — every size a Vue API client sends, what the Go route does, and whether the rest is reached.**

| Vue client (all under `web/src`) | What it sends | Go route | Paged through the rest? |
|---|---|---|---|
| `contacts/api.ts` `listContacts` (ContactsView index) | `page`/`per_page=25` | `internal/web/contacts.go:187` (`limit` 1-100 in cursor mode; page mode 25, `per_page` clipped to 100) | Yes — Previous/Next on `meta.total_pages` |
| ContactsView merge picker | `limit=100&after=` loop | same | Yes |
| BillsView vendor picker | `role=vendor&active=true&limit=100&after=` loop | same | Yes |
| ChequesView contact picker | `active=true&limit=100&after=` loop | same | Yes |
| DepositsView contact picker | `active=true&limit=100&after=` loop | same | Yes |
| EstimatesView customer picker | `role=customer&active=true&limit=100&after=` loop | same | Yes |
| SalesOrdersView contact picker | `active=true&limit=100&after=` loop | same | Yes |
| JournalEntriesView contact picker | `active=true&limit=100&after=` loop | same | **Fixed** (was one 100-row page) |
| PayrollEmployeesView | `role=employee&active=true&limit=100&after=` loop | same | **Fixed** (was `limit=200`, refused 400) |
| PayRunsView employee picker | `role=employee&active=true&limit=100&after=` loop | same | **Fixed** (was `limit=200`, refused 400) |
| PurchaseOrdersView vendor picker | `role=vendor&active=true&limit=100&after=` loop | same | **Fixed** (was default 50, one page) |
| VendorCreditsView vendor picker | `role=vendor&active=true&limit=100&after=` loop | same | **Fixed** (was default 50, one page) |
| RecurringDocumentsView customer/vendor picker | `role=…&active=true&limit=100` (no cursor) | same | **Not fixed — file owned by another worker.** `web/src/views/RecurringDocumentsView.vue:417-434` stops at 100. |
| `inventory/api.ts` item/category/adjustment `listAll*` | `limit=100&after=` loop | `internal/web/inventory.go:424` (1-100) | Yes |
| `accounting/api.ts` journals | `page`/`per_page=25` | `internal/web/journal.go` `parseListPage` | Yes |
| `banking/api.ts` cheques/deposits | `page`/`per_page=25` | `internal/web/banking_documents.go:531` (25-row meta) | Yes |
| `documents/api.ts` invoice/bill/credit/vendor-credit/PO/receipt/reimbursement lists | `page`/`per_page=25` | each route's `parseListPage` | Yes, each list page has Previous/Next |
| `documents/foldersApi.ts` attachment index | `page`; fixed `per_page=25` | `internal/web/documents.go:156` (per_page 1-100) | Yes |
| `estimates/api.ts` estimates | `page`/`per_page=25` | `internal/web/estimates.go:48` | Yes |
| `expenses/api.ts` expenses | `page`/`per_page=25` | `internal/web/expenses.go:54` | Yes |
| `journalTemplates/api.ts` templates | `page` (route's 25) | `internal/web/journal_templates.go` | Yes |
| `payroll/api.ts` pay runs/tax returns | `page`/`per_page=25` | `internal/web/payroll.go:215`, tax-return route | Yes |
| `reports/api.ts` transfers | `page`/`per_page=25` | `internal/web/banking_assets_reports.go:449` | Yes |
| `admin/api.ts` users/companies/security/tickets | `page` only (server default 25) | `internal/admin` | Yes, the admin screens page |
| `insights/api.ts` history | server `per_page` echoed; no size sent | insights route | Yes (InsightsView pages) |

The payroll cheque list is not a client-sent size, but it was a server-side first-100 window on an unpaged Laravel relation: `internal/web/payroll.go:271-274` now returns every row (tested by `TestPayrollChequeListIsNotCapped`; restoring the 100 cap yields 100 rows).

No remaining client request is refused for its size. The only remaining silent first-page drop is the documented recurring-documents picker (it asks for a legal 100 rows but never follows the cursor). Other server-side caps that are not client-sent sizes: reference lists 500 (`internal/web/reference_lists.go:268`), attachments per source 500 (`internal/web/attachments.go:165`), bill-payment open bills 500 (`internal/web/bill_payments.go:371`); these are not first-page windows and were left alone.

**Tests.**

- `web/src/views/PayrollEmployeesView.test.ts` — `loads active employee pages with a legal limit and follows the cursor` asserts the exact `{ role: 'employee', active: true, limit: 100 }` and `{ …, after: 22 }` calls and that the second page's employee renders.
- `internal/web/postingtest/parity_fix6_lists_test.go` — `TestParityFix6PayrollEmployeeListRequests` seeds 130 employees and 105 vendors, then walks exactly the queries the clients send and reaches every row (131 employees, 106 vendors). It also proves `limit=200` is still refused 400, so the client cannot regress to the old shape silently. `TestPayrollChequeListIsNotCapped` creates 101 payroll cheques and asserts the pay-run list returns 101.

**Mutations verified outside the worktree** (full copy at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/pc6a-copy`, baseline green first). (1) Raising the helper's `limit` to 200 fails `loads active employee pages with a legal limit and follows the cursor` (first call expected `limit: 100`). (2) Dropping `after` from the helper fails the same test (only page 1 loads). (3) Raising the contacts route cap from 100 to 200 fails `TestParityFix6PayrollEmployeeListRequests` at its old-shape 400 assertion. (4) A server that returns no `next_after` stops the walk at 100 and fails the 131-employee/106-vendor counts. (5) Restoring the payroll-cheque 100-row cap makes `TestPayrollChequeListIsNotCapped` report `100 rows, want 101`.

---

## PC6-03 — For Review recorded a categorized outflow without its tax

**Laravel source.** `resources/views/pages/banking/⚡review.blade.php:605-615` passes the row's selected `taxCodeId`/`secondaryTaxCodeId` into `RecordStatementLine`; `:836-849` renders the purchase-tax picker on every outflow row; `app/Livewire/Concerns/ManagesStatementLineTax.php` seeds the picker from `suggested_tax_code_id`/`suggested_secondary_tax_code_id`, keeps at most two active purchase-usable codes, and treats the statement amount as tax-inclusive. `resources/views/pages/banking/⚡review.blade.php:852-856` also shows the suggestion reason.

**Fix.** `web/src/views/BankingReviewView.vue:145-186` seeds a per-line two-code tax state from the line's suggested codes (filtered to the loaded purchase codes), renders a primary and secondary picker under the category on every negative (outflow) row (`:514-539`), keeps the secondary list from repeating the primary, and sends `tax_code_id`/`secondary_tax_code_id` in the `POST …/record` body. The split panel now carries the same primary/secondary pair per split row (`:430-445`) and sends both codes. The suggestion reason is rendered for suggested lines (`:548-554`). No server change was needed: `internal/ledger/bank_statement_record.go` already allocates the signed tax-inclusive split.

**Row comparison with `review.blade.php`.** The Vue row now carries the same amounts, category, tax, contact, status, suggestion reason and actions (Accept/Add, Make rule, Split, Pay bills, Exclude/Include) and the same bulk bar (select all/clear, categorize, exclude, include). The one remaining interaction difference is Laravel's inline “Record as <open bill>” select on rows with bill candidates; the port records those bills through the Pay bills panel, which uses the same `bill-suggestion` and `record` endpoints. Fixing the inline select needs a bulk candidate list the API does not expose; it is recorded here rather than invented.

**Test.** `web/src/views/BankingReviewView.test.ts` — `prefills the row tax pickers from the suggestion and sends both codes` and `lets an outflow row pick a primary and then a different secondary tax` assert the exact body `{account_id, tax_code_id, secondary_tax_code_id}`; `offers no tax picker on an inflow row` guards the outflow-only rule; `sends both split-row tax codes with an outflow split` asserts the split payload. On the Go side, `internal/web/postingtest/bank_statement_record_test.go` `TestBankingOnlyStaffCanRecordTaxedExpenseAndRespectFiledPeriod` now reads the posted journal and asserts Laravel's cents for the same UI body on a $113.00 outflow: expense debit 10 000, recoverable ITC debits 500 + 800, bank credit 11 300, four balanced lines.

**Mutation.** Removing the two tax fields from the `recordLine` body fails both tax Vue tests (the call loses both keys); removing the split row's secondary field fails the split test. Removing `seedLineTaxes` fails the prefill test. Forcing `secondaryTax = nil` in the ledger expense branch compiles and fails the Go journal-cents assertion with three recorded lines instead of four.

---

## PC6-06 — purchase orders and vendor credits ignored vendor defaults

**Laravel source.** `resources/views/pages/purchase-orders/⚡form.blade.php:201-209,230-251` (`selectContact` → `applyContactDefaults`) copies the vendor's `default_terms_id` into the terms field and fills only blank line taxes from `TaxCode::defaultForPurchases($contact->default_tax_code_id)`. `resources/views/pages/vendor-credits/⚡form.blade.php:229-236,257-274` does the same tax fill (vendor credits carry no terms field).

**Fix.** `web/src/views/PurchaseOrdersView.vue:304-321` and `web/src/views/VendorCreditsView.vue:292-304` run on the vendor select. Purchase orders set the vendor's default terms and fill blank line taxes; vendor credits fill blank line taxes. `purchaseDefaultTaxCodeId` (`web/src/documents/purchaseDocumentForm.ts:77`) accepts only an active `purchase_only`/`both` code, matching `TaxCode::defaultForPurchases`. Tax overrides are pruned when a default changes.

**Test.** `web/src/views/PurchasingViews.test.ts` — `applies vendor terms and default purchase tax to blank lines` selects a vendor with Net 30 + HST, then asserts the terms value, the line tax and a $113.00 total. `applies the vendor default purchase tax to blank vendor-credit lines` does the same for a credit.

**Mutation.** Removing `@change="selectVendor"` from the purchase-order select fails `applies vendor terms and default purchase tax to blank lines` (terms stay empty, tax blank). Removing the purchase-usable check from `purchaseDefaultTaxCodeId` makes a sale-only/inactive default apply and fails the account-default test below.

---

## PC6-05 — choosing a line account did not apply its purchase-tax default

**Laravel source.** Account-change handlers fill a **blank** line tax from the account's `default_tax_code_id`: purchase orders `⚡purchase-orders/⚡form.blade.php:172-177`, vendor credits `⚡vendor-credits/⚡form.blade.php:201-206`, journal entries `⚡journal/⚡form.blade.php:656-663`. Purchase documents filter through `TaxCode::defaultForPurchases`; the journal line takes the account default only when the line is blank. The instruction for this lane narrows the journal path to the purchase-usable rule as well.

**Fix.** `web/src/views/PurchaseOrdersView.vue:325-334` and `web/src/views/VendorCreditsView.vue:306-315` run on the line account select; `web/src/views/JournalEntriesView.vue:466-477` adds the same fill to `chooseLineAccount`. All three keep an existing tax code and apply only an active purchase-usable default.

**Test.** `web/src/views/PurchasingViews.test.ts` — `fills a blank line tax from the account default only when purchase-usable` proves a purchase default is applied, while a sale-only and an inactive purchase default leave the line blank. `web/src/views/JournalEntriesView.test.ts` — `fills a blank journal line tax from the account purchase default` asserts the account default is selected and a sale-only default is not.

**Mutation.** Removing `@change="selectLineAccount(line)"` fails `fills a blank line tax from the account default only when purchase-usable` (line tax stays "No tax"). Removing the journal fill block fails `fills a blank journal line tax from the account purchase default`. Dropping `is_active`/`applies_to` from `purchaseUsableTaxCodes` makes the sale-only area apply and fails the negative assertions.

---

## PC6-08 — recurring journal lines could not carry a customer or vendor

**Laravel source.** `resources/views/pages/recurring-journal/⚡form.blade.php:34-60` keeps `contact_id` on every line, `:113-140` maps it from a stored line or an entry, `:198-205` sends it on save, and `app/Services/Recurring/RecurringJournalEntryGenerator.php:153` copies it onto the generated draft. The “Memorize” flow is the journal show menu (`resources/views/pages/journal/⚡show.blade.php:237` → `?from=<entry>`); `⚡recurring-journal/⚡form.blade.php:88-105,113-140` prefills the memo and every line, including the AR/AP contact. AR/AP sub-ledger lines require a customer/vendor (`app/Livewire/Concerns/ManagesLineContacts.php:44-60`; `ControlAccountRoles`).

**Fix.** `web/src/views/RecurringJournalsView.vue`: `LineState` carries `contactId` (`:130-140`), the row renders a role-filtered picker only for AR/AP accounts (`:955-975`), `validate()` requires a contact on an amount-bearing AR/AP line (`:507-512`), `buildPayload` sends it (`:536-542`), `fillForm` keeps it from an existing schedule, and `prefillFromJournal` (`:417-444`) implements the `?from=` memorize flow. `web/src/views/JournalEntriesView.vue:1251-1260` adds the Memorize link. The server already validated/stored/generated the contact (`internal/web/recurring_journals.go:515-521`; `internal/maintenance/recurring.go:497-505`); no rule was loosened.

**Test.** `web/src/views/RecurringJournalsView.test.ts` — `requires and sends the customer on an AR line` blocks the save without a contact, then sends `contact_id: 7`; `memorizes an entry through ?from, keeping its memo, lines and AR customer` asserts the prefill and saved payload; `shows the stored customer when editing an AR schedule` proves the picker is populated for an existing schedule, not only after a fresh load. `internal/web/postingtest/parity_rows_journal_test.go` `web.recurring-journal.contact` creates an AR schedule, asserts the contact is stored and echoed, refuses a missing contact, a wrong-role contact and a contact owned by another company, generates a draft and asserts the generated AR journal line points at the customer.

**Mutation.** Removing `contact_id` from `buildPayload` fails the Vue AR save and memorize tests. Not calling `prefillFromJournal` fails only the memorize test. Zeroing `input.Lines[i].ContactID` before `V1CreateJournalEntry` in `generateRecurringJournal` compiles and fails the Go subtest at `generated line contact`.

---

## PC6-09 — attachment index showed public IDs and lost asset/tax-return links

**Laravel source.** `resources/views/pages/documents/⚡attached-index.blade.php:82-95` resolves each source to a type, a human label (invoice number, bill number, credit-memo number, vendor-credit number, fixed-asset name, `#id` for a tax return, display name otherwise) and a deep link (invoice, bill, credit memo, vendor credit, asset, tax return). `app/Support/Attachments/AttachmentAccess.php:53-55` maps assets to Accounting and tax returns to Reports.

**Fix.** `internal/documents/folders.go:36-48,662-690` returns a computed `document_label` from the source record (invoice/bill/credit/vendor-credit number, asset name, contact display name; bill falls back to `vendor_reference`). `internal/web/attachments.go:91-92` adds `asset` and `tax_return` attachment targets under the existing Accounting/Reports sections, so the index's links are real and uploads follow Laravel's access map. `web/src/views/AttachmentIndexView.vue:80-97,193-195` renders the label (falling back to `#<public id>`) and links assets to `accounting-assets-show` and tax returns to `tax-returns-show`.

**Test.** `web/src/views/AttachmentIndexView.test.ts` — `shows source document numbers and links assets and tax returns` asserts `INV-000042`, `A-0007`, `#3` and the three hrefs. `internal/web/postingtest/attachment_index_test.go` `TestAttachmentIndexSourceLabels` inserts an invoice and a fixed asset, asserts their labels in the HTTP index, uploads a file to the asset (201) proving the new target is the Accounting section rather than an unguarded collection, and inserts another company's invoice with public id 701 to prove the label lookup never crosses the tenant boundary.

**Mutation.** Removing the `DocumentLabel` assignment fails the Go label test (`invoice label = ""`). Removing the `asset`/`tax_return` entries from `sourceTarget` fails the Vue href assertions; removing `asset` from `attachmentDocuments` makes the asset upload return 422 "Choose a supported document type" and fails the Go test.

---

## PC6-10 — the inbox did not refresh while OCR was processing

**Laravel source.** `resources/views/pages/inbox/⚡index.blade.php:93` adds `wire:poll.3s` while any item is Pending/Processing, so the row becomes Needs review without a reload.

**Fix.** `web/src/views/InboxView.vue:22-63` schedules a 3-second refresh only while an item is `pending` or `processing`, stops when none remain, skips the loading state (and the error banner) on a background poll, and clears the timer on unmount. Manual loads and uploads still schedule the next poll.

**Test.** `web/src/views/InboxView.test.ts` — `refreshes every three seconds while OCR is processing, then stops` starts with a processing row (`Reading…`), advances 3 s, asserts a second list call and the Review link, then advances 9 s and asserts no further calls.

**Mutation.** Removing `schedulePoll()` from `load` fails the test at the Review-link assertion (the row stays processing). Skipping the status check would keep calling `list` after it settles, failing the “no further calls” assertion.

---

## PC6-12 — report sections could not be renamed or reordered

**Laravel source.** `app/Concerns/ManagesReportSections.php:101-135` edits a section's name (required, max 255; the group is read-only when editing, per `resources/views/partials/reports/section-form-modal.blade.php`); `:178-215` swaps `sort_order` with the neighbouring section **inside the same group**; `resources/views/partials/reports/sections-group.blade.php:17-19` renders the up/down/pencil controls. Section order is the subtotal order on statements.

**Fix.** `web/src/views/ReportSectionsView.vue:170-233` adds inline rename (trimmed, required, ≤255, no duplicate name in the group), up/down reorder within the section's anchor group, and disables the arrows at the ends. The existing save writes the array in display order to `PUT …/sections`, which is the order `internal/reporting/sections.go` reads, so this works for all three statements (income statement, balance sheet, cash flow) through the shared component. No server change was needed and no new sort field was invented.

**Test.** `web/src/views/ReportSectionsView.test.ts` — `renames a section and reorders it within its anchor group` renames “Payroll costs” to “Salaries”, moves “Long-term” above it, saves, and asserts the exact ordered payload; `rejects a blank or duplicate renamed section name` covers the edit rules.

**Mutation.** Removing the rename controls/handler fails the rename test. Replacing the swap with a no-op (or sorting by name before save) fails the saved order assertion. Removing the blank/duplicate checks fails the validation test.

---

## PC6-15 — the 04:00 integrity schedule never emailed the alert

**Laravel source.** `app/Console/Commands/CheckLedgerIntegrity.php:495-507` emails `LedgerIntegrityAlert` to `AlertRecipients::for('services.ledger_integrity.alert_email')` — the dedicated address, then the FX alert address, then active site admins — once per run, inline, with the failing companies and each issue. `app/Notifications/LedgerIntegrityAlert.php` fixes the subject, greeting and body, and is deliberately not queued. `routes/console.php:47-48` runs it daily at 04:00 with `SchedulerFailureAlert`.

**Fix.** `internal/maintenance/integrity_alert.go` adds `IntegrityAlertRecipients` (same address → FX address → active/verified site-admin fallback) and `QueueIntegrityAlert`, which writes Laravel's subject/body and one outbox message per recipient. The dedupe key includes the run window and company, so a retried tick or repeated enqueue emails once per night and the next night emails again; `MaxAttempts: 1` matches “send inline, do not retry through the queue”. `internal/scheduler/schedule.go:249-275` collects the concrete `code: message` lines from the ledger/audit reports and, after the run is completed as `anomaly`, queues the alert. Because the durable schedule executes one company window at a time, each anomaly queues its own alert instead of Laravel's single multi-company digest; subject, recipients and per-issue body are the same. A queue failure is logged and does not rewrite the run's outcome; no recipients is logged as a warning. `cmd/lineledger/operator_commands.go:235` now uses the same recipient helper, so the CLI and the schedule cannot drift. Nothing is sent inline: the durable outbox delivers it (and logs it when SMTP is unconfigured), so tests never touch live mail.

**Test.** `internal/scheduler/alert_test.go` — `TestAnomalyQueuesIntegrityAlert` forces a balance-cache anomaly at the 04:00 window and asserts exactly one outbox row with `ops@example.test`, Laravel's subject, the company id and `balance_cache_mismatch` in the body, `MaxAttempts: 1`; a repeat tick and a repeat enqueue for the same window add nothing, while the next window adds one. `internal/maintenance/integrity_alert_test.go` — `TestIntegrityAlertRecipients` locks dedicated → FX → active/verified site-admin order. The existing scheduler suite also keeps its `ll_jobs` assertion for a clean run, so a completed check still sends nothing.

**Mutation.** Removing the `QueueIntegrityAlert` call from `Tick` fails the test with 0 outbox rows. Removing `windowOn` from the dedupe key makes the repeat enqueue add a second row and fails the idempotence assertion. Dropping `MaxAttempts: 1` fails the payload assertion.

---

## Authentication / authorization changes

None. Every touched route keeps its existing section/audience/API-key gate. The only surface added is `asset`/`tax_return` as attachment targets, gated by the already-existing Accounting and Reports sections (Laravel's own `AttachmentAccess` map); no new actor, scope or unauthenticated path was added.

## Incomplete / handed off

- `web/src/views/RecurringDocumentsView.vue:417-434` still loads one 100-row contact page for its customer/vendor picker and cannot reach contacts past 100. The file belongs to another worker, so it is listed here instead of edited.
- The For Review row still lacks Laravel's inline “Record as <open bill>” select (the Pay bills panel performs the same record-through-bill path). Supplying the inline select needs a bulk bill-candidate endpoint; no API was invented.

## Review corrections

- The attachment list names a source only while it is not deleted.
- The inbox kept refreshing after the page was left if a refresh was still loading, and a refresh cleared the message of a failed upload.
- Purchase orders, vendor credits and pay runs load archived people too, so an existing document keeps the name; only active people are offered.
- Difference: the nightly integrity email is one per company, where Laravel sends one for all companies.
- 11 of the reviewer's 51 deliberate breaks survived (labels, repeated alert emails, keeping a chosen tax, blank section names, retired tax codes). Each now has a test.
