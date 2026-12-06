# Parity check 1 — implemented fixes

Worktree baseline `ffa45c366383baee6556010155a42c2f3a185616`; this file records each
finding from `parity-check-1.md`, the Laravel source it mirrors, what changed, the
test that proves it, and the mutation used to confirm the test fails without the
fix. Mutations were run in a full copy outside the worktree
(`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/check1-mut`);
the baseline passed first, every mutant compiled, and every named test failed.

## F-01 — deposits include customer receipts

- Laravel: `resources/views/pages/deposits/⚡form.blade.php:174-250` lists
  posted **CustomerReceipt** and **SalesReceipt** rows received into the active
  Undeposited Funds account, excludes receipts already on another draft/posted
  deposit, keeps this deposit's own receipts selected, and shows the Ref column.
- Fix: `GET /deposits/undeposited-receipts` (`internal/web/banking_documents.go`)
  backed by `ledger.DepositReceiptOptions`
  (`internal/ledger/sales_receipt_deposits.go`). The SQL is company-scoped,
  combines both receipt tables, converts foreign receipts to home cents, returns
  `reference`, `included`, and excludes receipts on any other live draft/posted
  deposit. `DepositsView.vue` and the Banking deposit panel show Ref, send
  `customer_receipt_id`/`sales_receipt_id`, keep `included` rows checked, and
  allow Laravel's negative (refund) deposit totals.
- Tests: `TestDepositPickerCustomerReceiptAndCompanyScope`,
  `TestDepositPickerIncludesSalesAndRefundReceiptsWithReference`
  (`internal/web/postingtest/parity_fixes_sales_test.go`); Vue tests
  “sends a selected customer receipt…” and “allows a refund receipt to make the
  deposit total negative like Laravel”.
- Mutations: customer-receipt branch disabled (`AND 1 = 0`) → both Go tests fail;
  `formTotal.value === 0` restored to `<= 0` → the refund Vue test fails.

## F-02 — stock-adjustment reasons

- Laravel: `app/Enums/StockAdjustmentReason.php` = opening_balance, shrinkage,
  damage, recount, write_off, other; the page defaults to recount
  (`resources/views/pages/inventory/⚡adjustments.blade.php:29,59`); the API
  accepts the enum (`StoreStockAdjustmentRequest.php:34`).
- Fix: `validStockAdjustmentReason` and the reason label/memo in
  `internal/ledger/inventory.go`; collection select widened in
  `migrations/1795702250_inventory_types_and_reasons.go`, whose up migration maps
  stored `count_correction` rows to `recount`; `internal/backup/restore.go` maps
  the same value when restoring older bundles (the audit chain is untouched).
  Vue offers/relabels the Laravel list and defaults to Recount.
- Tests: `TestStockAdjustmentsV1CostingAndVoiding` (write_off accepted,
  count_correction refused), `TestPhase1MigrationsFreshInstallIdempotentAndReversible`
  (select values), `TestRestoreRemapsLegacyStockAdjustmentReason`, and the Vue
  default-reason assertion in `InventoryView.test.ts`.
- Mutations: reason switch reverted to `count_correction` → API test fails;
  migration select reverted → migrations test fails; Vue default reverted to
  `opening_balance` → InventoryView tests fail.

## F-03 — statement defaults and open-invoice lower bound

- Laravel: `resources/views/pages/customers/⚡statement.blade.php:76-80,90-97`
  defaults open invoices to `all` and activity to `this_fiscal_year_to_date`;
  `openInvoicesStart()` (`:230-250`) supplies a lower bound and `pdfParams()`
  (`:298-317`) passes it to print/download/email.
- Fix: `reporting.CustomerStatementPeriod` is now the one date resolver used by
  preview (`ParseParameters`), print/download (`CustomerStatementDocument`) and
  the staff email endpoint. It uses the company timezone (not the browser) and
  the fiscal-year start; open invoices default to no lower bound. Vue replaced
  its fixed last-365-days values with the Laravel preset list and sends
  `range`/`start`/`end`.
- Tests: `TestCustomerStatementPresetsUseCompanyDate`
  (`internal/reporting/engine_test.go`), plus the Vue default-range/email test.
- Mutations: activity default changed to `all` → Go test fails; Vue open default
  changed to `this_month` → Vue test fails.

## F-05 — new receipts default to Undeposited Funds

- Laravel: `resources/views/pages/receipts/⚡form.blade.php:112-116` (and
  sales-receipts form `:106-110`) selects the active Undeposited Funds account,
  falling back to the first active bank account.
- Fix: `ReceiptsView.vue` `loadForm` prefers the active `undeposited_funds`
  account, then an active bank.
- Test: ReceiptsView “applies one payment across two invoices and posts it”
  asserts the select value is the undeposited account.
- Mutation: remove the undeposited lookup → Vue test fails.

## F-06 — `other_charge` item type and service default

- Laravel: `app/Enums/ItemType.php:10-16`; items page defaults `f_type` to
  `service` (`resources/views/pages/settings/lists/⚡items.blade.php:81`).
- Fix: `validItemType`, QuickBooks item validator and the collection select now
  include `other_charge`; the Vue type list uses Laravel's order and a new item
  starts as Service. (The v1 API deliberately still derives type from
  `track_inventory`, exactly as Laravel's `SaveItem` does.)
- Tests: `TestInventoryCategoriesAndItems` creates an Other charge item; Vue
  test asserts the default and the option label.
- Mutations: `other_charge` removed from `validItemType` → Go test fails; Vue
  reset default changed to Inventory → Vue test fails.

## F-07 — class and location on adjustment lines

- Laravel: `resources/views/pages/inventory/⚡adjustments.blade.php:35,47,79-80,289-308`
  stores per-line `class_id`/`location_id`; `StockAdjustmentPoster` groups journal
  lines by asset/counter/class/location and copies both onto both legs.
- Fix: `StockAdjustmentLineInput/Result`, company-scoped dimension resolution,
  storage on `stock_adjustment_lines`, and the posting pair key + journal lines
  in `internal/ledger/inventory.go`; reversal lines inherit both (already copied
  by `createReversingLines`). Vue shows the two selects only under the company
  feature switches and sends them.
- Tests: `TestStockAdjustmentDimensionsSurvivePostingAndReversal` (draft round
  trip, foreign class refused, 4 posted legs / 2 tagged, reversal tagged); Vue
  “sends class and location…”.
- Mutations: remove line `class`/`location` writes → Go test fails; omit
  dimensions from the Vue payload → Vue test fails.

## F-08 — item-category parent and active

- Laravel: `app/Actions/MasterData/SaveItemCategory.php:12-39` saves `parent_id`
  and `is_active`; the page validates a company parent, refuses self-parenting
  and lists active parents (`⚡item-categories.blade.php:24-30,81-101,169-176`);
  the item form only offers active categories.
- Fix: `ItemCategoryInput/Result` and `saveItemCategoryInTx` set and validate the
  company parent and active flag; the Inventory category form sends both and the
  item picker filters inactive categories. API v1 item categories already
  exposed `parent_id`/`is_active`; QuickBooks category creation already stores
  `is_active = true`. `schema_fields.go`, references, account merge and
  `schema-map.yaml` already included these fields from the hierarchy migration.
- Tests: `TestInventoryCategoriesHonourParentAndActive` (stored parent/inactive,
  cross-company parent refused), existing v1 category hierarchy test, Vue
  “saves a category with its parent and active flag”.
- Mutations: parent write replaced with empty (with `_ = parent` so it compiles)
  → Go test fails; omit `is_active` from the Vue payload → Vue test fails.

## F-09 — receipt paging, meta and Deposited to

- Laravel: `resources/views/pages/receipts/⚡index.blade.php:24-35,84`
  paginates 25 and prints a “Deposited to” column; sales-receipts index
  `:75-84` has the same column.
- Fix: the customer-receipt list uses `parseListPage`, counts with
  `countRecordsByFilter`, returns `meta`, and searches only receipt number or
  customer name (Laravel's fields). Both receipt list projections include
  `deposit_account_name`, shown on both Vue lists.
- Tests: `TestStaffCustomerReceiptPaginationBeyondFiveHundred` (page 21 of 525,
  meta, account name), and the sales-receipt list assertion in
  `TestSalesReceiptHTTPFormAndPosting`.
- Mutation: handler reverted to `500, 0` → pagination test fails.

## F-10 — emailed statement columns and CC-self

- Laravel: `resources/views/pages/customers/⚡statement.blade.php:331-362`
  passes `StatementColumns::sanitize($this->columns)` and CCs the signed-in user
  when ticked; `SendCustomerStatement.php:38-79` forwards columns to the PDF.
- Fix: `portalStatementSendInput` accepts `cols`/`cc_self`; the email endpoint
  passes `cols` into `CustomerStatementDocument`, which already honors the
  selection, and appends the staff email to CC. Vue sends the visible column
  keys and the CC-self checkbox.
- Test: `TestPortalStaffEnrollmentInvitationAndDocumentEmail` sends
  `type=open&cols=po`, reads the attached PDF and requires the invoice's PO
  value `PO-COLUMNS`; Vue email test asserts `cols`/`cc_self`.
- Mutation: drop `"cols"` from the email query → the PDF assertion fails.

## F-11 — preferred payment method

- Laravel: `resources/views/pages/receipts/⚡form.blade.php:147-162`
  `applyContactPaymentDefault()` preselects `preferred_payment_method_id`.
- Fix: `salesCustomerOption` exposes the preferred method and
  `ReceiptsView.vue` applies it when a new receipt's customer (or linked
  invoice's customer) is chosen.
- Test: ReceiptsView apply/pay test starts with the preferred Visa selected.
- Mutation: disable `applyPreferredPaymentMethod` → Vue test fails.

## F-12 — reminder worklist placeholders

- Laravel: `resources/views/pages/reminders/⚡index.blade.php:152` renders
  `$item['tier']->renderSubject($invoice)` using `ReminderTier::fillPlaceholders`.
- Fix: `maintenance.ReminderPlaceholders` is shared by the scheduled sender and
  the worklist, using the company brand, currency and due date. The worklist
  renders both subject and body.
- Test: `TestReminderWorklistSendSnoozeAndOptOut` requires the invoice number in
  the subject and no `:invoice` in the body.
- Mutation: worklist subject reverted to the raw template → test fails.

## F-13 — refund cheque snapshot and SaveCheque defaults

- Laravel: `app/Actions/Banking/SaveCheque.php:160-183` snapshots the payee
  contact's billing address; `RecordCustomerRefund::byCheque` passes only
  `payee_contact_id`; the cheque number defaults from the bank account
  (`DocumentNumberGenerator::nextChequeNumber`).
- Fix: the refund cheque path copies name and billing address through
  `applyChequePayeeAddress` and numbers from the latest cheque on that bank
  (`1001…`, payroll numbers included in the taken check). Country is uppercased
  without dropping longer values, matching Laravel.
- Test: `TestReceiptRefundsCardChequeAndDuplicate` asserts cheque `1001` and the
  stored line/city/country snapshot.
- Mutations: remove the address call → test fails; restore `CHQ-%06d` numbering
  → test fails.

## F-14 — duplicate deposit

- Laravel: `resources/views/pages/deposits/⚡show.blade.php:115-123` links to
  `deposits.create?from={id}`; the form copies bank, memo and non-receipt lines
  (`⚡form.blade.php:57,126-171`).
- Fix: `DepositsView.vue` adds Duplicate, reads `?from=`, copies bank/memo/manual
  lines only, and keeps a fresh date/number.
- Test: DepositsView “duplicates only manual lines, with a fresh date and
  number”.
- Mutation: remove the Duplicate link → Vue test fails.

## F-15 — `email_cc_self`

- Laravel: `SendInvoiceReminder.php:66-67` CCs `email_from_address` when the
  setting is true; `resources/views/pages/invoices/⚡show.blade.php:106-110`
  seeds the send modal's CC-self checkbox.
- Fix: `salesmail.InvoiceSettings` exposes `EmailCcSelf`; reminders add the CC;
  invoice options expose it and the invoice show form pre-fills the contact
  email plus the CC-self checkbox (the send request carries the CC).
- Tests: `TestReminderTiersUseCompanyDayAndRecheckCustomerConsent` (CC address)
  and the InvoicesView show-page send test (checked checkbox and recipient).
- Mutations: drop the reminder CC → maintenance test fails; force the Vue
  checkbox false → InvoicesView test fails.

## F-16 — inactive invoice templates

- Laravel: `resources/views/pages/invoices/⚡form.blade.php:643-650` offers only
  `InvoiceTemplate::where('is_active', true)`.
- Fix: the invoice options query filters `is_active = true`; Vue derives its
  picker from active templates and refuses to apply any other row.
- Tests: `TestStaffInvoiceTemplatesCRUDLeaseAndAccess` (inactive template stays
  manageable but options carry `invoice_templates:[]`), Vue “hides inactive
  templates…”.
- Mutations: remove the server active filter → Go test fails; remove the Vue
  filter → Vue test fails.

## Additional unfinished-work areas

- **Item history**: `web.inventory.item-history` now uses a dedicated, paged
  `/inventory/items/{id}/history` endpoint (Laravel `paginate(50)`, newest
  movement first, source class name + id, notes, reversal flag) instead of the
  generic movement report. Tests: `TestInventoryHTTPRoutes` (empty page,
  adjustment row, reversal row, foreign company 404) and the rewritten
  `ItemHistoryView` test.
- **Inventory settings**: the API now saves only when Settings is authorized,
  clears accounts when zero is sent, ignores an invalid/missing costing method
  when movements exist (Laravel excludes the rule), and reports the Laravel
  default `weighted_average`. Tests: `TestInventoryHTTPRoutes` settings block and
  `TestInventoryDefaultsToWeightedAverageCosting`.
- **API stock-adjustment index**: Laravel eager-loads `lines` on index, so the
  Go list project uses the full resource (the old list projection without lines
  was removed). Test: `TestStockAdjustmentsV1CostingAndVoiding` asserts the
  listed row carries its line and canonical `-3.0000` quantity.
- **Costing order**: FIFO layers are consumed in insertion sequence (not
  `layer_date`), matching Laravel's `orderBy('id')`; weighted-average caches use
  the movement value and keep the average at zero quantity as Laravel does.
  Tests: `TestCostingUsesFIFOReceiptOrderAndWeightedFractionalCost`,
  `TestInventoryWeightedAverageAndValuation`.

## Verification commands

Final verification is run from the worktree after the last edit:
`gofmt -l cmd internal migrations`, `go vet ./...`, `go test ./... -count=1
-timeout=60m`, `npm ci`, `npm test`, `npm run typecheck`, `npm run build`,
`python3 migration/check_parity_manifest.py`, `python3 migration/check_schema_map.py`,
`go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger`,
`git diff --check`, `go test ./cmd/lineledger -run TestServeStarts -count=1`, and
the race run over ledger/web/postingtest/apiv1/reporting/maintenance.

## Review corrections (at merge on 4978d339)

- Costing method: an unset method meant FIFO and now means weighted average, so migration 1795702250 writes FIFO for a company with stock history, new companies store weighted average, and an archive without a method restores as FIFO.
- `applyChequePayeeAddress` keeps dropping a country that isn't a two-letter code; without it a contact with a country name could not save a cheque.
- Item history reads the movement's own notes, which lane K stores.
- Reminder amounts keep the invoice's currency code. Laravel prints the company's code even for a foreign invoice, which tells the customer the wrong currency; kept as a deliberate difference.
- Lane K's dating and notes of adjustment voids were kept; the separate helper here was removed.
- Not impossible, as written above, but missing: CSV import of items and item categories in Settings > Lists. Open.
