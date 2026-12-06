# Closing parity audit, part A — checks 1 and 2

- **Reviewer role:** read-only review sub-agent. Only this file was written.
- **Worktree:** `/Users/dani/.t3/worktrees/lineledger/t3-8c16a50a-2954ee3370cc0a37`, HEAD `771232a3` (`feat(pocketbase): parity fixes for Lists, CSV imports and the deposit picker`).
- **Inputs reviewed:** `migration/lane-notes/parity-check-1.md`, `parity-check-2.md`, `parity-fixes-1.md`, `parity-fixes-2a.md`, `parity-fixes-2b.md`; plus `parity-fixes-lists.md`, `parity-fixes-6b.md` and `git log -p 2e80360b..HEAD` for the cross-lane pass.
- **Method:** for each finding I read the Laravel Livewire page/action/service it names, then the current Go handler/service, then the Vue screen and its API client. I followed the same rule through the staff API, API v1, `internal/mcp`, the portal, CSV/PDF/Excel exports, recurring jobs and the Vue screen where the finding touches them. Where a later lane changed a file, I read the later diff as well as the current code.
- **Not run:** no Laravel `vendor/` and no live PHP; no Go binary, SMTP, Stripe or browser session. All verdicts are source-read. Runtime-looking statements (403s, page load failures) are traced from the Vue call through the route gate; they are not observed in a browser. That is the only material limitation and is repeated under “UNCONFIRMED”.
- **Totals:** 30 numbered findings (15 in check 1, 15 in check 2) + the rejected F-04 candidate. **30 FIXED, 0 STILL OPEN, 0 REGRESSED**, with PA-01 carrying one deliberate sub-difference. **4 new problems** (2 high, 2 medium) — all are section-gating gaps in the Vue/API contract, not the numbered findings themselves.

---

## 1. Verdict table

Verdicts: **FIXED** = the Laravel behaviour is present in the current Go/Vue code. **DELIBERATE** = fixed, but the note records an intentional divergence. **STILL OPEN** / **REGRESSED** = not present / present then broken. File:line citations are current unless marked “Laravel”.

| # | Finding (short) | Verdict | Laravel evidence | Current Go / Vue evidence |
|---|---|---|---|---|
| F-01 | Deposits include customer receipts | **FIXED** | `resources/views/pages/deposits/⚡form.blade.php:174-250`; `app/Actions/Banking/SaveDeposit.php:104-116,146-158`; `app/Services/Posting/DepositPoster.php:241-320` | `internal/web/banking_documents.go:41-63` (`GET /deposits/undeposited-receipts`); `internal/ledger/sales_receipt_deposits.go:105-181` (both sources, Ref, `included`, company scope); `web/src/views/DepositsView.vue:320-348,532-535`; `web/src/views/BankingView.vue:321-331,384` |
| F-02 | Stock-adjustment reasons | **FIXED** | `app/Enums/StockAdjustmentReason.php:6-12`; `resources/views/pages/inventory/⚡adjustments.blade.php:29,59`; `app/Http/Requests/Api/V1/StoreStockAdjustmentRequest.php:34` | `internal/ledger/inventory.go:629-630,1847-1852`; `migrations/1795702250_inventory_types_and_reasons.go:12,23-24`; `internal/apiv1/stock_adjustments.go:171-184`; `web/src/views/InventoryView.vue:86-93,600` |
| F-03 | Statement defaults / open-invoice lower bound | **FIXED** | `resources/views/pages/customers/⚡statement.blade.php:76-80,90-97,230-250,298-317` | `internal/reporting/customer_statement_pdf.go:124-162` (company timezone, fiscal start, `all` → no lower bound); `internal/reporting/engine.go:222-228`; `web/src/views/CustomerStatementView.vue:31-47,249-251,327-336` |
| F-04 | Estimate orphan recovery (candidate, rejected) | **NOT A FINDING (confirmed)** | `resources/views/pages/estimates/⚡show.blade.php:39-51,78-114`; soft delete at `app/Http/Controllers/Api/V1/InvoiceController.php:113-122` | No hard-delete path reaches the difference; no Go counterpart needed. The original rejection still holds. |
| F-05 | New receipt defaults to Undeposited Funds | **FIXED** | `resources/views/pages/receipts/⚡form.blade.php:112-116`; `resources/views/pages/sales-receipts/⚡form.blade.php:106-110` | `web/src/views/ReceiptsView.vue:185-191` (active `undeposited_funds`, then bank); sales receipt already at `SalesReceiptsView.vue:136-137` |
| F-06 | `other_charge` item type / Service default | **FIXED** | `app/Enums/ItemType.php:10-16`; `resources/views/pages/settings/lists/⚡items.blade.php:81,183` | `internal/ledger/inventory.go:1838-1845`; `internal/ledger/quickbooks_subledgers.go:47,887-901`; `web/src/views/InventoryView.vue:85,347` |
| F-07 | Dimensions on stock-adjustment lines | **FIXED** | `resources/views/pages/inventory/⚡adjustments.blade.php:35,47,79-80,289-308`; `app/Actions/Inventory/SaveStockAdjustment.php:82-94` | `internal/ledger/inventory.go:179-193` (line input/result), `:684` (company-scoped resolve), `:2085-2086`; `web/src/views/InventoryView.vue:556-568,652-653,1333-1340` |
| F-08 | Item-category parent / active | **FIXED** | `app/Actions/MasterData/SaveItemCategory.php:12-39`; `resources/views/pages/settings/lists/⚡item-categories.blade.php:24-30,81-101,169-176` | `internal/ledger/inventory.go:97-109,401-455`; `internal/web/reference_lists.go:146-155`; `web/src/views/SettingsListsView.vue:163-167,444-445,523,851-863` |
| F-09 | Receipt paging + “Deposited to” | **FIXED** | `resources/views/pages/receipts/⚡index.blade.php:24-35,84`; `resources/views/pages/sales-receipts/⚡index.blade.php:75-84` | `internal/web/subledger_docs.go:278-318` (paging, meta, receipt/customer search); `internal/web/sales_receipts.go:59-76`; `web/src/views/ReceiptsView.vue:478,499-502`; `web/src/views/SalesReceiptsView.vue:355,361` |
| F-10 | Emailed statement columns / CC-self | **FIXED** | `resources/views/pages/customers/⚡statement.blade.php:331-362`; `app/Actions/Sales/SendCustomerStatement.php:38-79` | `internal/web/portal_staff.go:43-52` (`cols`,`cc_self`), `:333-377` (CC append, columns to PDF); `web/src/views/CustomerStatementView.vue:188-189,402` |
| F-11 | Preferred payment method | **FIXED** | `resources/views/pages/receipts/⚡form.blade.php:147-162` | `internal/web/sales_options.go:34-40`; `web/src/views/ReceiptsView.vue:166-172` |
| F-12 | Reminder worklist placeholders | **FIXED** | `resources/views/pages/reminders/⚡index.blade.php:152`; `app/Models/ReminderTier.php:75-97` | `internal/web/reminders.go:105-110`; `internal/maintenance/customer_mail.go:96-101`; `web/src/views/RemindersView.vue:167` |
| F-13 | Refund cheque address snapshot | **FIXED** | `app/Actions/Banking/SaveCheque.php:160-183`; `app/Actions/Sales/RecordCustomerRefund.php:132-147` | `internal/ledger/document_refund.go:327-345` (`applyChequePayeeAddress`, `NextChequeNumber`); `internal/ledger/v1_banking.go:1136-1160` |
| F-14 | Duplicate deposit | **FIXED** | `resources/views/pages/deposits/⚡show.blade.php:115-123`; `⚡form.blade.php:57,126-171` | `web/src/views/DepositsView.vue:423-429` (`?from=`), `:499-505` (manual lines only), `:871` (Duplicate) |
| F-15 | `email_cc_self` | **FIXED** | `app/Actions/Sales/SendInvoiceReminder.php:66-67`; `resources/views/pages/invoices/⚡show.blade.php:106-110` | `internal/maintenance/customer_mail.go:81`; `internal/companies/invoice_settings.go:536`; `internal/web/sales_options.go:163`; `web/src/views/InvoicesView.vue:629-655` |
| F-16 | Inactive invoice templates | **FIXED** | `resources/views/pages/invoices/⚡form.blade.php:643-650` | `internal/web/sales_options.go:190-198` (`is_active = true`); `web/src/views/InvoicesView.vue:186` |
| PA-01 | Bank register gate (Banking, not Accounting) | **FIXED — DELIBERATE sub-difference** | `app/Enums/Section.php:109`; `routes/web.php:302`; `app/Http/Middleware/EnsureSectionAccess.php:24-32` | `internal/web/banking_assets_reports.go:163-211` (Banking route + Banking picker); `internal/ledger/banking.go:689-708` (non-bank also needs Accounting). The note is `parity-fixes-2a.md` “Review corrections”; the brief also lists “bank register restricted by section” as decided. |
| PA-02 | Fixed-asset attachments | **FIXED** | `resources/views/pages/assets/⚡show.blade.php:69-91,337-364`; `app/Support/Attachments/AttachmentAccess.php:59,78-89` | `internal/web/attachments.go:79` (`asset` → Accounting; Documents download fallback at `:280`); `web/src/views/FixedAssetsView.vue:1168` |
| PA-03 | Foreign-currency Bank/Card from the chart | **FIXED** | `resources/views/pages/accounts/⚡index.blade.php:65,229,748-756,812-816`; `app/Actions/Accounting/SaveAccount.php:126-152` | `internal/ledger/accounts.go:70,350-385` (normalize/validate/lock); `internal/web/accounts.go:200-212`; `web/src/views/ChartOfAccountsView.vue:140,704,819` |
| PA-04 | Transfer/expense opt-ins + cash-flow override | **FIXED** | `resources/views/pages/accounts/⚡index.blade.php:69-71,223-232,266-269,1132,1220-1226`; `app/Models/Account.php:166-204`; `SaveAccount.php:88-108` | `internal/ledger/accounts.go:74-75,400-412`; `internal/ledger/transfers.go:371-384`; `internal/ledger/expenses.go:1733-1750`; `web/src/views/ChartOfAccountsView.vue:412-414,500-502`; `web/src/views/TransfersView.vue:84-90` |
| PA-05 | New-account opening balance / as-of | **FIXED** | `resources/views/pages/accounts/⚡index.blade.php:73-75,233-241,244-278,764-798`; `app/Actions/Accounting/PostAccountOpeningBalance.php` | `internal/ledger/accounts.go:77-78,380-390,415-445`; `internal/web/accounts.go:132` (423 + rollback); `web/src/views/ChartOfAccountsView.vue:730` |
| PA-06 | Asset Archive / Restore / Delete | **FIXED** | `resources/views/pages/assets/⚡show.blade.php:47-67,168-179`; `app/Models/Asset.php:32` | `internal/web/banking_assets_reports.go:385-393,536-590`; `web/src/views/FixedAssetsView.vue:518-530,1163` |
| PA-07 | Cheque number suggestion / duplicate warning | **FIXED** | `resources/views/pages/cheques/⚡form.blade.php:146,200,221-223,236-260`; `app/Services/Posting/DocumentNumberGenerator.php:190-226` | `internal/ledger/cheque_number.go:30-75`; `internal/ledger/banking.go:480-487`; `internal/ledger/document_refund.go:325-330`; `internal/web/banking_documents.go:174`; `web/src/views/ChequesView.vue:436,820` |
| PA-08 | Cheque Duplicate + payee address write-back | **FIXED** | `resources/views/pages/cheques/⚡show.blade.php:191-193`; `⚡index.blade.php:197-207`; `⚡form.blade.php:181-235,661-669` | `web/src/views/ChequesView.vue:367-370,778,877-878`; `internal/web/banking_documents.go:925,992`; `internal/ledger/v1_banking.go:442-459,1136-1160` |
| PA-09 | Deposit picker lists customer receipts | **FIXED** | Same as F-01: `⚡form.blade.php:209-250`; `DepositPoster.php:241-320` | Same as F-01: `internal/web/banking_documents.go:41-63`; `internal/ledger/sales_receipt_deposits.go:105-181`; `web/src/views/DepositsView.vue:320-348` |
| PA-10 | Deposit picker Export / sorting / Ref | **FIXED** | `resources/views/pages/deposits/⚡form.blade.php:262-293,316-444,790-798,806-814` | `internal/web/deposit_receipt_exports.go:24-170` (CSV/XLSX/PDF, selection, total, company scope); `web/src/views/DepositsView.vue:154-194,745-780`; `internal/ledger/sales_receipt_deposits.go:107-110` (Ref) |
| PA-11 | Dropped statement / in-progress attachment | **FIXED** | `resources/views/pages/banking/⚡reconcile.blade.php:381-424,470-490,626-665` | `internal/web/bank_reconciliation_statement.go:51`; `internal/web/bank_reconciliation.go:286-326`; `web/src/views/BankReconciliationsView.vue:447-448,1120,1380` |
| PA-12 | Bill-payment vendor credit panel | **FIXED** | `resources/views/pages/bill-payments/⚡form.blade.php:343-382,423-447` | `internal/web/bill_payments.go:275-305` (GL AP/open-bills formula); `web/src/views/BillPaymentsView.vue:96,599-611` |
| PA-13 | Vendor column / Type column | **FIXED** | `resources/views/pages/bills/⚡index.blade.php:100-121`; `resources/views/pages/bill-payments/⚡index.blade.php:88-107` | `web/src/views/BillsView.vue:1515,1538` (Vendor); `internal/web/subledger_docs.go:842-864`; `web/src/views/BillPaymentsView.vue:469,490`; `internal/web/bill_payments.go:314-327` |
| PA-14 | Recurring documents accept either section | **FIXED** | `app/Enums/Section.php:104`; `app/Http/Middleware/EnsureSectionAccess.php:24-32`; `resources/views/pages/recurring/⚡form.blade.php` (no per-kind section check) | `internal/web/recurring_documents.go:56-66,192-210` (Customers or Vendors, both enabled); generation wrappers `internal/ledger/recurring_documents.go`; `web/src/views/RecurringDocumentsView.vue` options path |
| PA-15 | Bank-side memo composition | **FIXED** | `app/Support/Banking/BankLineMemo.php:35-50`; posters `BillPaymentPoster.php:571,635`, `ChequePoster.php:355`, `DepositPoster.php:451`, `TransferPoster.php:178,187` | `internal/ledger/expenses.go:1800-1809`; `v1_deposit_fx.go:46`; `v1_cheque_fx.go:26`; `transfers.go:188`; `bill_payment_fx.go:307,348`; `sales_currency.go:253`; `sales_receipts.go:607`; `tax_payments.go:329-331`; `payroll_cheques.go:137` (no detail by design, matching Laravel's `PayrollChequePoster`) |

### Note on the verdicts

All thirty checks are answered by code that does what the Laravel source does. The two “hard” ones I re-derived independently:

- **PA-07/PA-08**: the cheque number helper is now one function (`internal/ledger/cheque_number.go`) used by the staff save, the refund path and the `GET /cheques/number` endpoint; it starts at 1001, continues the latest number on the bank’s own format, probes payroll and soft-deleted cheques, and the Vue only warns on a duplicate.
- **PA-15**: every bank leg named in the finding now calls `composeBankLineMemo`; the home and foreign bill-payment paths both compose, and payroll cheques remain intentionally detail-free as Laravel’s `PayrollChequePoster` does.

I found **no** still-open or regressed numbered finding. The remaining risk is not in the findings but in the surrounding screens, which is Part 2.

---

## 2. New problems

These are not in checks 1–2. They are current code, not proposals. Ordered by severity. All are section/delegation gaps: the Go staff API is split by section, but several Vue screens still read shared master data through the Accounting/Lists endpoints instead of through the consuming page’s own section. The Laravel pages query those models directly inside the page, so Laravel’s section rule is the page’s section.

### N-01 (High) — Custom Banking/Vendors members cannot use cheques, deposits, transfers, bills, purchase orders or vendor credits

**Scenario.** Create a custom member with only **Vendors**. Open `/…/bills/create`: `BillsView.loadInitial()` calls `ledger.listAllAccounts()`, which is `GET /accounts`. `listAccounts` is gated on `SectionAccounting` and returns `403`. `Promise.all` in `BillsView.vue:323-330` rejects, `loadError` is set, and the page is unusable; the same happens on `PurchaseOrdersView.vue:236-240` and `VendorCreditsView.vue:229-234`. Create a custom member with only **Banking**: `/banking` loads `ledger.listAllAccounts()` for its deposits/cheques tabs (`BankingView.vue:289-297`), and the cheques/deposits/transfers **create** pages call it at `ChequesView.vue:293-301`, `DepositsView.vue:280-287`, `TransfersView.vue:167-175`; every one fails at 403. Only the register tab survives because it deliberately skips the chart read.

**Laravel.** The page is owned by the document section and queries the chart inside the component: bills `resources/views/pages/bills/⚡form.blade.php:679-688`; deposits `resources/views/pages/deposits/⚡form.blade.php:678-682`; transfers `resources/views/pages/transfers/⚡form.blade.php:91-100`. Section mapping: `app/Enums/Section.php:100-104` (`bills`/`purchase-orders`/`vendor-credits` → Vendors; `banking`/`cheques`/`deposits`/`transfers` → Banking). `EnsureSectionAccess` only checks that section, not Accounting.

**Go/Vue.** Route/gate: `internal/web/accounts.go:21-23` (`GET /accounts`), `:162-166` (`authorizeAccountingRoute`); `internal/web/journal_read.go:18-29` (`authorizeAccountingRoute` is `SectionAccounting` only). Consuming calls: `web/src/views/BillsView.vue:323-330`, `web/src/views/PurchaseOrdersView.vue:236-240`, `web/src/views/VendorCreditsView.vue:229-234`, `web/src/views/ChequesView.vue:293-301`, `web/src/views/DepositsView.vue:280-287`, `web/src/views/TransfersView.vue:167-175`, `web/src/views/BankingView.vue:289-297`.

**Why this is not a decided difference.** It is not the bank register restriction (PA-01): it affects cheques/deposits/transfers and purchasing screens, not the register. It is not the QuickBooks Settings+Accounting rule. No note records it. The 2a lane fixed exactly this class of problem for the register (`/banking/register/accounts` with Banking), which shows the intended design; the same treatment was not applied to the other screens.

**Fix direction (for the record).** Give the consuming section a scoped account picker, as the lists lane did with `/settings/lists/items/account-options`, or let `GET /accounts` accept the section that reads it while still returning only the fields the form needs (id/code/name/type/subtype/active).

### N-02 (High) — Tax codes, payment terms and dimensions are hidden from the document owner; a Reports-only member cannot open Budgets

**Scenario A (sales orders).** A custom **Customers-only** member opens a sales order. `SalesOrdersView.loadDirectory()` catches the `/accounts` failure but also catches the reference-list failures at `web/src/views/SalesOrdersView.vue:319-323`; the tax-code and payment-term selects come back empty because `GET /reference-lists/tax-codes` and `/payment-terms` are gated to Lists/Settings/Accounting/Inventory (`internal/web/reference_lists.go:81-86,100`). The member can save an order with **no tax code and no terms**, while Laravel’s form offers both; tax is not applied to the order.

**Scenario B (bills).** A custom **Vendors + Accounting** member can open a bill (the chart read succeeds), but `BillsView.vue:388-396` catches the same 403 and leaves `taxCodeOptions` empty. The bill line tax selector at `BillsView.vue:1139` has nothing to choose, so a purchase bill can be posted without its purchase tax; Laravel offers `TaxCode::offeredForPurchases()` (`resources/views/pages/bills/⚡form.blade.php:694-697`).

**Scenario C (budgets).** A custom **Reports-only** member opens `/budgets`. `BudgetsView.load()` (`web/src/views/BudgetsView.vue:183-189`) puts `references.get('classifications')` and `references.get('locations')` inside an uncaught `Promise.all`; both 403, so the whole page shows `loadError` and no budgets at all. Laravel’s budget form queries `Classification` and `Location` directly (`resources/views/pages/budgets/form.blade.php:119-131`) and needs only the Reports section.

**Laravel.** `resources/views/pages/estimates/⚡form.blade.php:450-453` (`TaxCode::query()`), `resources/views/pages/bills/⚡form.blade.php:694-697` (`TaxCode::offeredForPurchases`), `resources/views/pages/budgets/form.blade.php:119-131` (class/location). Section mapping: `app/Enums/Section.php:100-104` (`estimates`/`sales-orders` → Customers, `bills` → Vendors, `budgets` → Reports).

**Go/Vue.** `internal/web/reference_lists.go:81-86,100` (only Lists/Settings/Accounting/Inventory; `items` is specially widened at `:92-94`, but tax codes/terms/classes/locations/funds are not); `web/src/views/SalesOrdersView.vue:319-323`; `web/src/views/BillsView.vue:388-396`; `web/src/views/BudgetsView.vue:183-189`; `web/src/views/ExpensesView.vue:628-647` (dimensions silently emptied for Vendors-only); `web/src/views/DepositsView.vue:283-287` (dimensions silently emptied for Banking-only).

**Why this is not a decided difference.** “Stricter validation marked deliberate” does not cover a missing picker. The lists note (`parity-fixes-lists.md:39`) explicitly says a Lists-only member should not need the Accounting chart read — the same principle applies here: the document page should not need Lists. The 2b gate table records only route gates, not these reads, so this was missed.

### N-03 (Medium) — Estimates still read the item catalog through the Lists/Inventory-only `GET /items`

**Scenario.** A custom member with **Customers + Accounting** (so the account read succeeds) opens `/estimates/create`. `EstimatesView.loadDirectory()` (`web/src/views/EstimatesView.vue:326-331`) calls `catalog.listAllItems()`, i.e. `GET /items`, which is gated to Inventory or Lists (`internal/web/inventory.go:342,448-452`). The 403 makes the uncaught `Promise.all` reject and the estimate form is unusable. Laravel’s estimate page queries `Item::query()` inside the Customers page (`resources/views/pages/estimates/⚡form.blade.php:425-428`).

**Laravel.** `app/Enums/Section.php:100` (`estimates` → Customers); `resources/views/pages/estimates/⚡form.blade.php:425-428`.

**Go/Vue.** `internal/web/inventory.go:36` (`GET /items`), `:341-344` (Inventory or Lists), `:448-452` (`inventoryPage`); `web/src/views/EstimatesView.vue:326-331`. Note the inconsistency with `SalesOrdersView.vue:315-318`, which correctly uses `/reference-lists/items` (Customers allowed), and with `InvoicesView`/`SalesReceiptsView`, which use their own options payloads. This is the “rule applied in one caller but not another” case in its purest form.

### N-04 (Medium) — Bill-payment apply table and credit panel stop at 500 open bills

**Scenario.** A vendor has 501 open bills. `openBillsForPaymentPage` calls `FindRecordsByFilter(..., 500, 0, …)` (`internal/web/bill_payments.go:414`), so the apply table receives only the first 500; bill #501 cannot be selected or paid from the form. The same capped slice feeds `loadBillPaymentCreditSummary` (`:281-305`), so the green “Open bills / Available credit / Net balance” panel understates the vendor’s balance by the omitted bill. Laravel’s form loads every posted/partial bill for the contact with no limit (`resources/views/pages/bill-payments/⚡form.blade.php:144-157`) and computes `creditSummary()` from that full `applyTable`.

**Laravel.** `resources/views/pages/bill-payments/⚡form.blade.php:144-157` (Bill query, no limit); `:343-382` (credit summary over `applyTable`).

**Go/Vue.** `internal/web/bill_payments.go:414` (hard 500); `:281-305` (summary from the capped slice); `web/src/views/BillPaymentsView.vue:599-611` (panel; no indication that the list is truncated).

**Severity note.** It needs >500 open bills for one payee (or for the unfiltered options payload) before it bites, so I rate it medium rather than high. It is in the code introduced for PA-12, which is why it belongs in this audit.

---

## 3. Cross-lane review (git log -p 2e80360b..HEAD)

Files touched by more than one lane: `internal/web/banking_assets_reports.go` (2a, 6b, lists), `internal/ledger/transfers.go` (2a, 6b), `internal/web/subledger_docs.go` (check 1, 5, 6b), `internal/web/banking_documents.go` (2a, lists), `internal/ledger/assets.go` (2a, lists), `internal/web/attachments.go` (2a, check 6), `internal/web/inventory.go` (check 1, lists), `web/src/views/BillsView.vue` (2a, 5, 6b), `web/src/views/ChequesView.vue` (2a, 6b), `web/src/views/FixedAssetsView.vue` (2a, 6b), `web/src/views/TransfersView.vue` (2a, 6b), `web/src/views/PayRunsView.vue` (check 3, 5, 6).

What I checked and found consistent:

- **List status names.** The later lane changed `BillsView`, `PayRunsView`, `ReimbursementsView`, `InvoicesView`, `CreditMemosView` and `TaxReturnsView` to Laravel’s `void` filter name. The mapping is applied in `web/list_status.go` and is used by `listSubledgerDocs` (`internal/web/subledger_docs.go:750`), `listPayRuns` (`payroll.go:213`), `reimbursements` (`reimbursements.go:36`) and `taxPortal` (`tax_portal.go:276`). Vendor credits, expenses, donations and grants store `void` already, so their raw filter is correct. No list sends `void` to an unmapped `voided` store.
- **Bills Vendor/Type columns.** `BillsView.vue:1515,1538` and `BillPaymentsView.vue:469,490` survive the later list-filter change; the Go projections return `contact_name` (`subledger_docs.go:842-864`) and `payment_type` (`bill_payments.go:314-327`). PA-13 still holds.
- **Bank memo.** The later transfer projection (`banking_assets_reports.go:500-545`) and the 6b transfer changes did not remove the `composeBankLineMemo` call at `transfers.go:188`; both legs still get `Transfer <no>: memo`. PA-15 still holds.
- **Assets.** The later status change (`assets.go:195-206`, `:486`) maps `active`/`fully_depreciated` to `in-service`, matching `app/Enums/AssetStatus.php:7` and the Vue’s In-service filter; archive/restore/delete still use `is_active`/`deleted_at`. PA-06 PC6-01/02 hold.
- **Deposit picker.** The lists lane’s export reuses `DepositReceiptOptions` and the same company scope; the earlier customer-receipt fix is not bypassed (`internal/web/deposit_receipt_exports.go:88-103`; `internal/ledger/sales_receipt_deposits.go:128-181`).
- **Counts.** `GET /deposits`, `GET /cheques`, `GET /transfers` and the bill-payment lists all keep the company filter (`banking_documents.go:70-90`; `banking_assets_reports.go:475-490`; `bill_payments.go:392-414`). I found no new query without a company predicate in the diff.

What the cross-lane pass did expose is the section/data-endpoint mismatch above (N-01/N-02/N-03). It is not a query bug and not a loosened route; it is the client calling a route owned by a different section.

### Earlier deliberate differences checked, not reported

- Bank register: Banking alone opens only bank/card; other accounts also need Accounting (`banking.go:703-708`; note “Review corrections” in `parity-fixes-2a.md`; brief decision “bank register restricted by section”).
- QuickBooks import: Settings **and** Accounting (`quickbooks_wizard.go:87-97`), matching the brief.
- Reminder amounts: keep the invoice currency (`customer_mail.go:96-101`), deliberate per `parity-fixes-1.md:265`.
- Item prices non-negative, stricter list-import rollback, US-only payroll/tax, English-only, passkeys and live rehearsals: not reported.
- Nightly integrity email: one per company/night (`parity-fixes-6b.md:67`), a decided difference; not reported.
- The 500-row bill-payment cap in N-04 is **not** a deliberate difference; it is a silent truncation of a screen Laravel does not truncate.

---

## 4. UNCONFIRMED

- **No live Laravel/Go/browser run.** No `vendor/`, no running binary, no SMTP/Stripe, no browser. The 403/page-failure scenarios in N-01–N-03 are traced from the Vue fetch to the Go route gate; the code path is unambiguous, but I did not observe the rendered error. If a harness injects a permissive account API into the Vue (`props.accounts`), a test can mask the failure; production uses `accountingApi`.
- **N-04 threshold.** I read the 500 limit; I did not build a 501-bill dataset. The credit-summary arithmetic after truncation is read from the code, not exercised.
- **PDF/XLSX pixel/layout parity.** Not compared visually; only fields, totals, filenames and scope were read.
- **API v1 and MCP rows outside checks 1–2.** I followed the rows the fixes touch (stock adjustments, items, deposits, cheques, bills, transfers, tax payments, refunds), but not every v1 resource field-by-field.
- **Backup/restore of the new fields.** The fix notes cite schema/restore support; I read the call sites, not an actual export/import cycle.

---

## 5. Counts

- Numbered findings: **30** (F-01–F-16 except the rejected F-04, plus PA-01–PA-15).
- **FIXED:** 30.
- **STILL OPEN:** 0.
- **REGRESSED by a later lane:** 0.
- **DELIBERATE:** 1 sub-item (PA-01’s restriction of non-bank accounts to Banking+Accounting); all other deviations are the decided list in the brief/fix notes and are not findings.
- **New problems:** 4 — N-01 (high), N-02 (high), N-03 (medium), N-04 (medium).
- **Rejected candidate:** F-04, still not a user-reachable difference.
