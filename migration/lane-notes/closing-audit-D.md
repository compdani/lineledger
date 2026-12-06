# Closing parity audit, part D — API v1, AI tools, and an independent surface/completeness pass

**Worktree:** `/Users/dani/.t3/worktrees/lineledger/t3-05f59a72-3be6c3a569c6ae8f`
**HEAD verified:** `771232a3` — `feat(pocketbase): parity fixes for Lists, CSV imports and the deposit picker`
**Inputs:** `migration/lane-notes/parity-check-7.md`, `migration/lane-notes/parity-fixes-7.md`, `migration/parity-manifest.yaml`.
**Mode:** read-only review. Nothing in the worktree was changed, committed, pushed or stashed. No network service was called. The only write is this report, outside the worktree.
**Method:** check 7 was re-tested against the *current* Go code and the Laravel source; the fix note was treated as a claim, not evidence. Completeness was enumerated from Laravel source (`routes/*.php`, `routes/console.php`, `bootstrap/app.php`, `app/Console/Commands`, `app/Jobs`, `app/Mail`, `app/Notifications`, `app/Mcp`, `app/Observers`, `app/Listeners`, model `booted()` hooks, `app/Providers/AppServiceProvider.php`), not from the manifest. Task 3 compares 40 implemented rows that no check file actually examined (see the scope note below).

All paths are repository-relative. Line numbers are current at `771232a3`. “Vue” means `web/src`.

---

## Task 1 — every finding in parity-check 7

| Finding | Decision | Laravel source now | Go source now | Why |
|---|---|---|---|---|
| **P7-01** MCP invoice/bill currency | **FIXED** | `app/Mcp/Tools/Write/ProposeInvoiceTool.php:93-101`, `ProposeBillTool.php:91-100` stage no `currency_code`; `app/Actions/Sales/SaveInvoice.php:185-194` and `app/Actions/Purchasing/SaveBill.php:163-172` resolve it from the contact. | `internal/mcp/action_payload.go:304-307` and `:320-323` now call `SaveInvoice`/`SaveBill` with no `CurrencyCode`; `internal/ledger/sales_currency.go:21-27` resolves a blank currency from the contact. | The old `CurrencyCode: tenant.Company.GetString("currency_code")` override is gone. `TestDocumentProposalsUseContactCurrencyAndPostingRate` passes. |
| **P7-02** Bill PATCH reclassifies a reimbursement | **FIXED** | `app/Http/Requests/Api/V1/UpdateBillRequest.php:28-45` derives the role from the bound bill's stored type. | `internal/apiv1/bills.go:279` passes `existing.GetString("bill_type")`; `bills.go:490` excludes `bill_type` from update bodies; `internal/ledger/purchasing_ap.go:387` therefore writes the stored type. | Both the employee-contact case and the employee+vendor case now preserve `employee_reimbursement`. `TestBillUpdatePreservesReimbursementTypeAndContactRole` passes. |
| **P7-03** Create-only document numbers writable on PATCH | **FIXED** | `UpdateInvoiceRequest`, `UpdateCreditMemoRequest`, `UpdateBillRequest`, `UpdateBillPaymentRequest` omit the numbers; OpenAPI marks them “Create only” (`resources/api/openapi.yaml:1058,1153,1210,1256`). | `internal/apiv1/routes.go:348-353`; exclusions at `invoices.go:498`, `credit_memos.go:443`, `bills.go:490`, `bill_payments.go:450`. | The ledger projections preserve the stored number when the input is blank (`internal/ledger/sales_ar.go:431-433`, `purchasing_ap.go:283-285`). `TestDocumentUpdateIgnoresCreateOnlyFields` passes. |
| **P7-04** Unknown request fields rejected | **FIXED** | A `FormRequest` ignores undeclared keys; `app/Http/Requests/Api/V1/StoreInvoiceRequest.php:18-60`. | `internal/apiv1/routes.go:301-346` decodes document bodies non-strictly; `routes.go:349-353` only strips create-only keys on PUT/PATCH. | Unknown read-only/future fields are ignored, while duplicate keys, trailing data, wrong types and oversized bodies still fail (`TestDocumentBodyIgnoresUnvalidatedFields`, `TestDocumentBodyRejectsInvalidJSON`). |
| **P7-05** Invoice/bill quantity zero, over-max, and line format | **FIXED** | `StoreInvoiceRequest.php:54`, `StoreBillRequest.php:50`, `StoreSalesOrderRequest.php:42`: `gt:0`, `max:1000000`. | `internal/apiv1/document_quantities.go:11-32` validates `>0` and `<=1000000` and returns `FloatString(4)`; used at `invoices.go:545` and `bills.go:533`. | Stored and returned quantities are four-decimal strings. `TestInvoiceAndBillQuantityMatchesLaravel` passes. |
| **P7-06** Invoice/credit-memo line may omit the account | **FIXED** | `StoreInvoiceRequest.php:56`, `StoreCreditMemoRequest.php:52` require `lines.*.account_id`. | `internal/apiv1/invoices.go:541-544` and `credit_memos.go:470-473` require the account unconditionally. | `TestSalesDocumentsRequireAccountWithItem` passes. |
| **P7-07** `completed_by_user_id` always null | **DELIBERATE** (documented limitation) | API controller `app/Http/Controllers/Api/V1/BankReconciliationController.php:113-121` calls `$this->service->complete($bankReconciliation)` with no user; the service writes `$user?->id` (`app/Services/Reconciliation/BankReconciliationService.php:128,173`). | `internal/apiv1/bank_reconciliations.go:146` still projects `nil` in `projectBankReconciliationResult`. | For an **API-key completion**, Laravel also stores null, so the check's concrete request was a false positive. A reconciliation completed in the Laravel staff UI and then read through the API does return the staff numeric id; Go still returns null because its staff users have string ids. `migration/lane-notes/parity-fixes-7.md:74-78` records that limitation deliberately. Not counted as open. |
| **P7-08** Validation loses the field key/message | **FIXED** (reference/date path) | Laravel returns `errors.contact_id`, `errors.lines.0.account_id`, etc.; envelope at `bootstrap/app.php:226-238`. | `internal/apiv1/document_validation.go:15-50` keys contact, terms, form style, account, item and tax references; `validateDocumentDate` keys dates; `internal/apiv1/routes.go:200-240` builds the single-message + “(and N more errors)” summary. | `TestInvoiceValidationNamesCompanyScopedReferences` passes with the exact `contact_id` + `lines.0.account_id` keys. Posting-time ledger errors that are still not a declared FormRequest rule can land in `lines`/`document`; that is narrower than the check-7 claim and no longer loses the cited reference keys. |
| **P7-09** Served OpenAPI disagrees with the server | **FIXED** | `resources/api/openapi.yaml:13-15,24-26` (old ability and header text). | `internal/apiv1/openapi.go:108-113` rewrites the ability and `Retry-After` prose; `internal/apiv1/routes.go:88-94` still sets `Retry-After`; P7-03 now enforces the “Create only” numbers. | `TestOpenAPIServesOnlyMountedV1Operations` asserts the rewritten description. |
| **P7-10** OAuth access tokens 15 minutes, not 15 days | **DELIBERATE** | `app/Providers/AppServiceProvider.php:158-159` sets 15-day tokens. | `internal/oauth/service.go:57` keeps 5-minute codes, 15-minute access, 30-day refresh. | Explicitly in the decided-differences list (“AI app tokens last 15 minutes”); `parity-fixes-7.md:92-96` records the security rationale. Not counted as a problem. |
| **P7-11** MCP money text uses a code prefix | **FIXED** | `app/Support/Money.php:125-137` uses the locale currency formatter. | `internal/mcp/read.go:216-258` uses `currency.Symbol` with the American-English printer, including sign/grouping and zero-decimal currencies. | `TestMoneyUsesUSCurrencyPresentation` covers USD/CAD/EUR/GBP/JPY. |
| **P7-12** MCP profile drops filing/contribution lines | **FIXED** | `app/Support/Mcp/CompanyProfilePresenter.php:109-141`. | `internal/mcp/reference.go:58-74` adds the contribution method for nonprofit types and the no-CRA-return line. | `TestCompanyProfileShowsUSFilingAndContributionMethod` and `TestReferenceResourcesMatchTools` pass. |
| **P7-13** MCP rejects negative invoice discount lines | **FIXED** | `app/Mcp/Tools/Write/ProposeInvoiceTool.php:67-70`, `app/Mcp/Concerns/ProposesWrites.php:217`, `app/Support/Money.php:52-70` accept a signed price. | `internal/mcp/action_payload.go:95-96` rejects a negative price only for bills; the invoice total guard remains in `internal/ledger/sales_ar.go:2255-2262`. | `TestInvoiceProposalAcceptsDiscountLines` confirms and posts the $100 − $10 invoice. |

**Task 1 result:** 13 findings — **11 FIXED, 2 DELIBERATE, 0 STILL OPEN, 0 REGRESSED.** No later lane (`91673a93`, `b31f7ffa`, `771232a3`) changed the API/MCP paths above except the non-behavioural `internal/apiv1/items_test.go`; the focused tests still pass.

---

## Task 2 — Laravel surface counted from source

### 2.1 Routes

| Source | Count | Manifest match | Missing |
|---|---:|---|---|
| `routes/web.php`, `settings.php`, `admin.php`, `docs.php` named leaves | 363 | 363 rows (337 implemented + 26 retired) | None. Every current named route resolves to a row; the two `edit-locks.heartbeat/release` rows use the group prefix of the source names. |
| `routes/api.php` | 143 operations + `api.v1.openapi` | 144 rows (25 resources × 5 + 18 lifecycle actions + spec) | None. |
| `routes/ai.php` transports | 4 (`/mcp/business`, `/mcp/business-actions` × API key/OAuth) | 4 transport rows + 2 server rows | None. |
| `Route::redirect` and unnamed routes | `settings→settings/profile`, `docs→docs/getting-started`, `attachments/{attachment}/download` | `redirect.settings-to-profile`, `redirect.docs-to-getting-started`, `web.attachments.download` | None. |

The 28 current Laravel route leaves that are **retired** rather than ported are the intended scope retirements: GIFI/statutory accounts, T2125/T3010/T5013/VAT, the Canadian payroll report set (T4/T4A/RL-1/PD7A/ROE/remittances/Revenu Québec/workers’ comp/verification), donation receipts, `settings.tax-and-filing`, `docs.languages` and `docs.united-kingdom`. Each has a retired manifest row and a recorded replacement (`Preserved on branch pocketbase-ca-uk`, or the US/English scope). They are not completeness gaps.

### 2.2 Commands, schedules and queued jobs

| Laravel source | Count | Manifest | Missing |
|---|---:|---|---|
| `app/Console/Commands/*.php` | 28 | 28 `job.command.*` rows: 20 implemented, 8 retired (repair/backfills and payroll proof commands) | None. `routes/console.php` also defines the framework demo `inspire` closure; it is not a product command and has no row. |
| `routes/console.php` schedules | 13 | 13 `job.schedule.*` rows | None; cadence, `withoutOverlapping` and `onOneServer` match the manifest. |
| `app/Jobs/*.php` (including `Inbox/ProcessInboxItem`) | 10 | 10 `job.queued.*` rows | None. `ProcessBankStatementImport` is a Laravel `dispatchSync` job, so the Go synchronous parse is behaviourally equivalent (`parity-manifest.yaml:836`). |

### 2.3 Mail and notifications

`app/Mail` does not exist in Laravel; there are no Mailable classes. `app/Notifications` has **20** classes. All 20 are claimed by `feature.integrations-mail` (`parity-manifest.yaml:773`) and are enumerated by `internal/maintenance/notification_parity_test.go:24-190` against literal subjects, recipients, links and retry rules. The senders are:

`CompanyInvitation` → `internal/auth/membership.go`; `StripeConnectionBrokenNotification` and `PortalPaymentReceiptNotification` → `internal/maintenance/stripe.go`; `ExchangeRateHealthAlert`, `FailedJobsAlert`, `ScheduledTaskFailedAlert` and `SecurityAnomalyAlert` → `internal/maintenance/monitor.go`; `LedgerIntegrityAlert` → `internal/maintenance/integrity_alert.go`; `NewDeviceLoginNotification` → PocketBase’s auth alert plus `migrations/1795701750_new_device_login_link.go`; the three payroll time-off notices → `internal/maintenance/time_off_mail.go`; both portal login-link notices → `internal/web/portal_staff.go` / `employee_portal_staff.go`; `ReportEmailNotification` → `internal/maintenance/report_email.go`; `CustomerStatementNotification` and `InvoiceSharedNotification` → `internal/salesmail/salesmail.go`; `InvoiceReminderNotification` → `internal/maintenance/customer_mail.go`; the two support notices → `internal/admin/support.go`. No notification class is missing.

### 2.4 MCP catalogue

| Surface | Count | Manifest/Go |
|---|---:|---|
| Servers | 2 | `business-qa`, `business-actions` |
| Tools | 25 (20 read + 5 propose/confirm) | 25 implemented rows; the read tools are declared in `internal/mcp/read.go:41` and the write tools in `internal/mcp/actions.go` |
| Resources | 7 (GIFI retired for US) | 6 implemented, 1 retired |
| Prompts | 4 | 4 implemented |

### 2.5 Model observers, model hooks and event listeners

| Laravel event surface | Go implementation | Missing |
|---|---|---|
| `app/Observers/Audit/AuditableObserver.php` (Invoice, SalesOrder, CreditMemo, Bill, CustomerReceipt, BillPayment, Cheque, Deposit, JournalEntry, JournalLine, TaxReturn, TaxReturnPayment, Account, Contact audit actions) | `internal/ledger/model_audit.go`, `internal/audit`, the write paths in `internal/ledger`; `leftovers_k` asserts the line actions | None found; audit actions are covered by `internal/audit/audit_test.go:1016-1020` and `internal/apiv1/draft_audit_test.go:159`. |
| `app/Observers/AccountObserver.php` (GIFI default; drop a report-section assignment when an account is retyped) | GIFI is out of US scope; report sections are stored as account ids in `report_sections.settings` and `internal/reporting/sections.go:50-109` validates anchors at save/render, so a stale id is not rendered under the wrong section | No user-visible gap; the stored JSON is not pruned, unlike Laravel’s `saveQuietly` cleanup. |
| `app/Observers/CompanyObserver.php` (seed chart, terms, methods, tax, inventory defaults; region rename) | `internal/companies` onboarding/defaults (`feature.companies-onboarding`); the region rename branch is UK-only and retired | None in US scope. |
| `app/Observers/ReportGroupLineObserver.php` | Combined lines/sections are stored in `report_groups.settings`; `internal/reporting/combined.go` and `internal/web/report_groups.go` recompute/route at render | No equivalent per-line stored `report_section_id`; no divergence found. |
| `app/Models/JournalEntry::booted` saved hook (propagate posted state/date to lines) and `JournalLine::booted` creating hook | The Go journal write/post paths set line `is_posted`/`entry_date` directly (`internal/ledger/v1_journal.go`, `internal/ledger/model_audit.go`); tests assert line state | None found. |
| `app/Models/Company::boot` (slug, country defaults, currency, fiscal year, timezone) and `CompanyInvitation::boot` (code) | `internal/companies` and `internal/auth` create paths | None found. |
| `app/Models/AccountingAuditLog`, `app/Models/SecurityLog` immutable hooks | Locked PocketBase collections in `internal/access/manifest.go:378-391`; server-only writes | None. |
| `app/Models/Company`/`CompanyInvitation` lifecycle | `internal/auth/register.go`, `internal/auth/membership.go` | None. |
| `app/Listeners/Security/SecurityLogListener.php` (Login, Failed, Lockout, Logout, PasswordReset, Verified, 2FA events) | `internal/auth/register.go` and `internal/auth` security-event writers; `internal/admin/security.go` projects them | None found. |
| `app/Listeners/Security/NotifyNewDeviceLogin.php` | `registerNewDeviceSecurityEvent` in `internal/auth/register.go:79-100`, plus PocketBase’s auth alert | None. |
| **`app/Models/BankReconciliation::booted` deleting hook** (purge attachment rows + blobs) | **No equivalent.** `internal/ledger/bank_reconciliation.go:1095-1097` deletes only the reconciliation; `internal/web/attachments.go:96` allows `bank_reconciliation` attachments and `web/src/views/BankReconciliationsView.vue:985` exposes the panel. | **Missing.** See N-04. |

### 2.6 Manifest rows whose target/test evidence is defective

- **64 `api.v1.*` rows point at `go:internal/api/v1#…`, which is not a directory in this repository.** 80 other API rows point at the real `go:internal/apiv1#…` (e.g. `parity-manifest.yaml:544,551,658` are stale; `:539` is correct). The handlers exist under `internal/apiv1`; the manifest path is inconsistent and the checker does not validate `target`.
- Five feature rows point at packages that do not exist: `feature.legal-acceptance` → `go:internal/legal` (line 754), `feature.tax-statutory` → `go:internal/tax` (764), `feature.reporting-exports` → `go:internal/reports` (766), `feature.api-v1` → `go:internal/api/v1` (770), `feature.integrations-mail` → `go:internal/integrations` (773). The implementations exist under `internal/auth`/`internal/access`, `internal/ledger`/`internal/reporting`, `internal/apiv1` and `internal/maintenance`, so this is manifest hygiene, not missing code.
- **`feature.integrations-mail` links `internal/auth/turnstile_test.go` (manifest line 773), which contains only three Turnstile tests (`turnstile_test.go:16,93,164`).** It tests none of the 20 notifications, Stripe, FX, inbound mail or AI fallbacks promised by that row. The real notification parity test (`internal/maintenance/notification_parity_test.go`) exists but is not the linked test.
- All other `tests.link` files exist and have `status: passing`; row-level test-name checks are not possible because the manifest stores only a file link.

---

## Task 3 — 40 implemented rows that no parity check actually examined

**Selection note.** Every implemented row is *mentioned* somewhere in the check-2/5/6 coverage tables, so a literal “no check file names it” set is empty. I treated “no parity check names it” as “no check examined the behaviour I compared”. The pool was the **111 implemented rows absent from every coverage table**, the **12 rows check-2 marked `no`** that check-5/6 never picked up, and a small number of rows whose only mention was a different lane’s field-level check. I state those exceptions in the row (inventory was checked by check-1 for item types/defaults, not its list filters; vendor activity by check-6 for vendor-credit row fields, not paging). The table is exactly 40 rows.

`Match` means I compared the Laravel page/controller/service or request/action with the Go handler/service and Vue screen for that row: filters, sort, paging, permissions, company scope, totals/validation, and emails where applicable.

| # | Section | Manifest row | What was compared | Result |
|---:|---|---|---|---|
| 1 | Sales documents | `web.credit-memos.index` | `status`/`q`, date desc/id desc, 25-row pages, Customers section; `⚡index.blade.php:15-38` vs `internal/web/subledger_docs.go:160-162,733-850`, Vue `CreditMemosView.vue:130-145` | Match |
| 2 | Sales documents | `web.credit-memos.show` | detail totals/lines/status, company scope; Go `loadCreditMemoDetail` via `subledger_docs.go:163-177` | Match |
| 3 | Sales documents | `web.credit-memos.create` | contact/sales rep/date/number/memo/customer message/lines (item, account, qty, price, tax, class, location, discount, service date), totals; `⚡form.blade.php:42-58,756-905` vs `internal/web/subledger_docs.go:178-198`, `internal/ledger/sales_ar.go` | Match. Staff form keeps the number editable like Laravel’s `SaveCreditMemo::handle`; the v1 API deliberately ignores it (P7-03). |
| 4 | Sales documents | `web.credit-memos.edit` | PUT semantics, voided 409, draft/posted edit, lease; `subledger_docs.go:199-220` | Match |
| 5 | Invoices | `web.invoices.index` | status/`q`, invoice_date desc/id desc, 25 pages, company scope; `⚡index.blade.php:15-38` vs `subledger_docs.go:41-43,824-828` | Match |
| 6 | Invoices | `web.invoices.show` | lines/totals/paid/balance/posting links; `subledger_docs.go:44-58` | Match |
| 7 | Invoices | `web.invoices.create` | full form and positive-total rule; `subledger_docs.go:59-80` | Match |
| 8 | Invoices | `web.invoices.edit` | PUT, repost, number preserved on v1, editable on staff form; `subledger_docs.go:81-105` | Match |
| 9 | Sales orders | `web.sales-orders.index` | derived open/partial/closed/cancelled, `q` number/customer, order_date desc/id desc, 25 pages; `⚡index.blade.php:17-40` vs `internal/web/sales_orders.go:276-327` | Match |
| 10 | Sales orders | `web.sales-orders.show` | lines, fulfilled/invoiced quantities, linked invoices; `sales_orders.go:330-353` | Match |
| 11 | Sales orders | `web.sales-orders.create` | contact/date/expected date/terms/memo/message/lines; `sales_orders.go:355+`, ledger `SaveSalesOrder` | Match |
| 12 | Sales orders | `web.sales-orders.edit` | editable-only lifecycle, line replacement, lease; Go PUT route | Match |
| 13 | Receipts | `web.receipts.index` | `q` receipt/customer only, receipt_date desc/id desc, 25 pages; `⚡index.blade.php:15-34` vs `subledger_docs.go:278-330` | Match |
| 14 | Receipts | `web.receipts.show` | applications/unapplied/refunded/status; Go receipt detail | Match |
| 15 | Receipts | `web.receipts.create` | customer/date/deposit account/method/reference/amount/applications, sum/role/status checks; `StoreReceiptRequest` vs `internal/apiv1/receipts.go:562-700` | Match |
| 16 | Receipts | `web.receipts.edit` | draft/posted repost, paid invoice allowed on update, number/post ignored; `UpdateReceiptRequest` vs `receipts.go` | Match |
| 17 | Sales receipts | `web.sales-receipts.index` | `q` number/customer, receipt_date desc/id desc, 25 pages; `⚡index.blade.php:15-34` vs `internal/web/sales_receipts.go:35-75` | Match |
| 18 | Sales receipts | `web.sales-receipts.show` | detail lines/payment method/deposit account; `sales_receipts.go:107-128` | Match |
| 19 | Sales receipts | `web.sales-receipts.create` | customer/lines/accounts/tax/deposit account/post; `sales_receipts.go:77-105` | Match |
| 20 | Sales receipts | `web.sales-receipts.edit` | PUT/lease/voided refusal; `sales_receipts.go:129-150` | Match |
| 21 | Customers | `web.customers.index` | `q` name/company/email, active switch, sort name/open balance, 25 pages, company scope; `⚡index.blade.php:573-587` vs `internal/web/contacts.go:187-330` | Match. Go also supports cursor mode for pickers. |
| 22 | Customers | `web.customers.statement` | default open `all` / activity fiscal-YTD, start/end bounds, totals; `resources/views/pages/customers/⚡statement.blade.php:76-97` vs `internal/reporting/customer_statement_report.go` and `web/src/views/CustomerStatementView.vue:41-51` | Match after F-03 fix (`parity-fixes-1.md:52-64`) |
| 23 | Estimates | `web.estimates.index` | derived `expired`, status, `q` number/customer, estimate_date desc/id desc, 25 pages; `⚡index.blade.php:35-47` vs `internal/ledger/estimates.go:498-535`, `internal/web/estimates.go:41-58` | Match |
| 24 | Estimates | `web.estimates.show` | lines/totals/status/convert; Go GET | Match |
| 25 | Inventory | `web.inventory.index` | Laravel filters `track_inventory`, `q` name/SKU, low-stock toggle, name order, 25 pages (`⚡index.blade.php:30-43`) vs Go `listItems` cursor by `public_id`, no `q`/`low`/tracked filter, Vue no search (`InventoryView.vue:248,1136-1170`) | **DIFFERENT — N-01** |
| 26 | Inventory | `web.inventory.adjustments.index` | Laravel `q` number/notes, adjustment_date desc/id desc, 25 pages (`⚡adjustments.blade.php:122-129`) vs Go `listStockAdjustments` public_id cursor, no search (`internal/web/inventory.go:389-420`), Vue no search (`InventoryView.vue:252,1435-1470`) | **DIFFERENT — N-02** |
| 27 | Settings | `web.invoice-templates.index` | active-first/name order, fields, Customer gate; Laravel `paginate(25)` (`⚡index.blade.php:22-29`) vs `internal/ledger/invoice_templates.go:275-277` | Match on fields/order; Go returns all rows (no 25-row page). Cosmetic for normal template counts. |
| 28 | Settings | `web.settings.invoices` | header toggles, default sales account, line columns, tax/footer, email sender/message, payment instructions; `⚡invoices.blade.php:18-184` vs `companies.InvoiceSettingsInput` | Match |
| 29 | Lists | `web.lists.form-styles` | name/layout/logo/accent/footer/default/active, name order, Lists gate; `⚡form-styles.blade.php:108` vs `internal/ledger/form_styles.go:206-224`, Lists route | Match |
| 30 | Lists | `web.lists.payment-terms` | name/days/active CRUD, days order, Lists section; `⚡payment-terms.blade.php:83` vs `internal/web/reference_lists.go:106-120` | **DIFFERENT — N-03** (read gate wider; Go tie-breaks equal days by name) |
| 31 | Portal | `web.portal.login` | one-time email code, no password, portal audience | Deliberate difference recorded in `feature.identity-portal`/`web.portal.login.consume`; not a gap |
| 32 | Portal | `web.portal.invoices.show` | contact/company scoping, posted/partial/paid visibility, lines/totals/schedule/USD pay link; `portal.go:238-300` | Match; Go additionally hides draft/void invoices (stricter, and the API/PDF use the same scoped loader) |
| 33 | Portal | `web.portal.statement` | Jan 1 → today default, explicit range validation, contact-scoped AR activity; `⚡statement.blade.php:26-45` vs `portal.go:446-469` | Match |
| 34 | Admin | `web.admin.settings` | registrations, maintenance, disabled sections (Settings excluded), persistence; `⚡settings.blade.php:10-65` vs `internal/admin/settings.go` | Match |
| 35 | Admin | `web.admin.mail` | host/port/username/password write-only/from/test email/status; `⚡mail.blade.php:12-114` vs `internal/admin/mail.go` | Match |
| 36 | Reports | `web.reports.account-list` | inactive switch, code/name/type/balance sorts, fiscal-YTD P&L balances, company scope; `⚡account-list.blade.php:66-100` vs `internal/reporting/account_list.go:17-70` | Match |
| 37 | Reports | `web.reports.open-invoices` | as-of, posted-open invoices, credit rows floored per customer, totals tie to AR aging, invoice_no/name/date/due/total/paid/balance sorts; `⚡open-invoices.blade.php:57-207` vs `internal/reporting/receivables.go:124-189` | Match |
| 38 | Reports | `web.reports.general-ledger` | account all/single, start/end, class/location, 25/50/100/250 per page, running balance/opening; `⚡general-ledger.blade.php:32-95` vs `internal/reporting/engine.go:333-346`, `journal.go:152-256` | Match except a crafted invalid `per=7` is clamped to 25 by Laravel (`⚡general-ledger.blade.php:90-93`) and rejected 422 by Go (`engine.go:340-346`); no user impact through the Vue control. |
| 39 | Reports | `web.reports.vendor-activity` | vendor/contact/date filters, posted lines, void pair suppression, vendor→date order, 50-row pages; `⚡vendor-activity.blade.php:77-80` vs `internal/reporting/vendor_activity.go:66-130`, `catalog.go:214-215` (page allowed; `engine.go:333-338` defaults to page 1 / 50 rows) | Match |
| 40 | Jobs | `job.command.recurring.generate` | `[company]`/`--sync`, active companies only, company-local date, documents+journals, occurrence idempotency; `app/Console/Commands/GenerateRecurringDocuments.php` vs `internal/maintenance/cli_operator.go:164-218`, `recurring.go:283-390` | Match. Go caps one catch-up run at 60 occurrences; the remaining occurrences are generated by the next daily run, so nothing is lost. |

**Task 3 result:** 40 distinct implemented rows; **37 match, 3 differ** (inventory index, inventory adjustments, payment-terms read gate). The general-ledger invalid `per` difference is noted in its row but is a crafted-input edge case, not a row-level difference. No wrong-money or wrong-total difference was found in the 40. `open-invoices`, `account-list` and the sales-document families agree on filters, sort, paging, scope, totals and section permissions.

---

## Problems found

### N-01 — The Inventory list lost Laravel’s search, low-stock filter, name order and paging

**Severity: missing feature (medium — the main inventory workflow cannot be filtered).**

**Laravel:** `resources/views/pages/inventory/⚡index.blade.php:30-43` restricts the list to `track_inventory = true`, filters by `q` over `name`/`sku`, has a `low` toggle (`reorder_point IS NOT NULL AND qty_on_hand_cached < reorder_point`), orders by `name`, and paginates 25. The page renders the search box and low-stock switch at `:76-80`.

**Go/Vue:** `internal/web/inventory.go:341-367` (`listItems`) ignores `q`, `low` and `track_inventory`, walks `public_id` ascending with a 50-row cursor, and the Vue client loops that cursor (`web/src/inventory/api.ts:439-441`) so every item is shown. `web/src/views/InventoryView.vue:248` loads `listAllItems(slug)` and `:1136-1170` renders the table; there is no search input, low-stock control or pager in the component (the only `search`-like strings in the file are unrelated account filters).

**Concrete scenario:** a company has 300 items; “Widget X” is the 287th by `public_id` but alphabetically first. On Laravel, type “Widget X” (or switch Low stock) and the row is on page 1. In Go, the Vue page has no search or low-stock control at all, so the user must scroll the full 300-row table to find it; there is no way to see only items at/below their reorder point, and Service/non-inventory items appear on the Inventory tab even though Laravel hides them (if the unified catalog is intentional, the search/low-stock/paging gaps still remain). `migration/lane-notes/leftovers-h.md:130` claims “low stock; name/SKU; 25”, but the code does not implement it.

### N-02 — The stock-adjustment list lost Laravel’s search, date order and paging

**Severity: missing feature (minor).**

**Laravel:** `resources/views/pages/inventory/⚡adjustments.blade.php:122-129` searches `adjustment_no`/`notes`, orders `adjustment_date DESC, id DESC`, and paginates 25; the search box is at `:207`.

**Go/Vue:** `internal/web/inventory.go:389-420` (`listStockAdjustments`) has no search/date filter and walks `public_id` ascending; `web/src/views/InventoryView.vue:252,1435-1470` loads all rows and renders no search or pager.

**Concrete scenario:** 80 adjustments, the one containing “cycle count shrinkage” is 20th by `public_id` but has the newest `adjustment_date`. Laravel finds it by “shrinkage” on page 1 and lists newest first; Go returns creation order with no search and no pager. `leftovers-h.md:131` claims “search; 25”, which is not in the code.

### N-03 — `reference-lists` read is open to Lists, Settings, Accounting or Inventory, not just Lists

**Severity: permission widening (minor, read-only).**

**Laravel:** `app/Enums/Section.php:100-121` maps `lists.*` to `[Section::Lists]` only. The routes live inside the `{company}` group with `EnsureSectionAccess` (`routes/web.php:121-126,513-529`), so a custom member with Accounting but not Lists gets 403 on `/settings/lists/payment-terms` and `/settings/lists/payment-methods`.

**Go:** `internal/web/reference_lists.go:78-90` authorizes any of `Lists`, `Settings`, `Accounting`, `Inventory` for the shared `GET .../reference-lists/{kind}` (the `payment-terms` branch is at `:106-120`). Writes remain Lists-only (`reference_lists.go:347`).

**Concrete scenario:** custom role with only Accounting enabled. `GET /api/lineledger/companies/acme/reference-lists/payment-terms` returns 200 and the terms rows in Go; the same user opening Laravel’s `/acme/settings/lists/payment-terms` gets 403. The widening is not recorded in `parity-fixes-lists.md` (that note narrowed item/category/asset-category reads; it does not mention terms/methods/tax codes). **Intent: UNCONFIRMED** — the behaviour is confirmed from code, but no note records whether the wider shared-picker read is deliberate. Unless the owner accepts it as a picker compromise, it is an unreported permission grant.

### N-04 — Cancelling/undoing a bank reconciliation leaves its attachment rows and files

**Severity: data retention / storage hygiene (minor).**

**Laravel:** `app/Models/BankReconciliation.php:39-48` hard-deletes each attachment row and its blob when the reconciliation is deleted (the cancel/undo path hard-deletes the row). Attachments are a first-class reconciliation feature (`resources/views/pages/banking/⚡reconcile.blade.php:42,483-486`).

**Go:** `internal/ledger/bank_reconciliation.go:1095-1097` deletes only the reconciliation record after un-stamping lines; there is no attachment cleanup anywhere in `internal/ledger/bank_reconciliation.go` or `internal/web/bank_reconciliation.go`. Attachments are supported for the same document (`internal/web/attachments.go:96` maps `bank_reconciliation`, and `web/src/views/BankReconciliationsView.vue:985` renders `AttachmentsPanel`).

**Concrete scenario:** start a reconciliation, upload the statement PDF, then Cancel. Laravel removes the attachment row and the protected file; Go leaves both in `attachments` and the file store. The orphan is not downloadable (the parent lookup 404s), but it remains in backups/exports, consumes storage, and keeps the statement text after the user deleted the reconciliation.

### N-05 — 64 API manifest targets point at a non-existent path (and five feature targets do too)

**Severity: minor (manifest accuracy; code exists elsewhere).**

`migration/parity-manifest.yaml:544,551,658` and 61 other rows use `target: 'go:internal/api/v1#…'`; there is no `internal/api/v1` directory. The implementation is `internal/apiv1` (the other 80 API rows use the correct path, e.g. `:539`). Likewise `feature.legal-acceptance` (`:754`, `internal/legal`), `feature.tax-statutory` (`:764`, `internal/tax`), `feature.reporting-exports` (`:766`, `internal/reports`), `feature.api-v1` (`:770`, `internal/api/v1`) and `feature.integrations-mail` (`:773`, `internal/integrations`) point at packages that do not exist. The code is under `internal/auth`/`internal/access`, `internal/ledger`/`internal/reporting`, `internal/apiv1` and `internal/maintenance`. `migration/check_parity_manifest.py` validates that `tests.link` exists but never validates `target`, so `python3 migration/check_parity_manifest.py` still passes.

**Concrete scenario:** an operator following the manifest for `api.v1.invoices.index` tries to open `internal/api/v1/invoices.go` and finds nothing; a release checklist that treats the target as a file path cannot locate the handler. No runtime behaviour is affected.

### N-06 — `feature.integrations-mail`’s linked test does not test the row

**Severity: minor (evidence).**

`migration/parity-manifest.yaml:773` marks the row implemented with `tests.link: internal/auth/turnstile_test.go`. That file contains only `TestTurnstilePolicyConfigurationFailOpenAndHTTPVerifier`, `TestTurnstileGatesLoginAndPasswordResetWithLaravelPolicy` and `TestTurnstileGatesInvitationRegistration` (`internal/auth/turnstile_test.go:16,93,164`). It does not exercise the 20 notifications, Stripe Connect/webhooks, FX health, inbound mail or AI fallbacks that the row’s acceptance text and note claim. The actual notification evidence is `internal/maintenance/notification_parity_test.go` (which is not linked anywhere in that row); Stripe and inbound mail have their own tests.

**Concrete scenario:** a reviewer applying the manifest’s own `proof_policy` (“implemented: tests.link must name an existing repository test file and tests.status must be passing”) opens the link and can verify only Turnstile; the claimed notification parity is unverified by the linked test. This does not mean the code is missing — it means the manifest’s evidence link is the wrong file.

---

## Task 2 completeness result

**Routes:** 363/363 current named web routes and 143/143 API operations plus the spec are represented; no first-party route lacks a manifest row. API, print and download rows resolve to Go handlers; SPA rows resolve to Vue screens. The 28 Canadian/UK/statutory/donation-receipt routes are deliberate retirements with recorded replacements.

**Scheduled commands:** 13/13 `routes/console.php` schedules have rows and Go registrations (`internal/maintenance/service.go:84-95`, plus `internal/scheduler`, `internal/insights` and `internal/editlock`).

**Console commands:** 28/28 `app/Console/Commands` classes have rows (20 implemented, 8 retired).

**Queued jobs:** 10/10 `app/Jobs` classes have rows and Go equivalents.

**Mail:** no `app/Mail` classes exist.

**Notifications:** 20/20 classes have a Go sender and a parity entry.

**MCP:** 2 servers, 4 transports, 25 tools, 6 live resources (GIFI retired), 4 prompts — all accounted for.

**Observers/listeners:** all four observers, both listeners and the six model `booted()` hooks have Go equivalents except the `BankReconciliation` attachment purge (N-04). No observer/listener is wholly unported.

**Manifest accuracy:** 64 API target strings and five feature target strings do not resolve (N-05); one feature row links a test that does not test it (N-06).

---

## Counts

| Area | Result |
|---|---:|
| Check-7 findings reviewed | 13 |
| FIXED | 11 (P7-01…P7-06, P7-08, P7-09, P7-11…P7-13) |
| DELIBERATE | 2 (P7-07, P7-10) |
| STILL OPEN from check 7 | 0 |
| REGRESSED from check 7 | 0 |
| Task-3 rows compared | 40 |
| Task-3 rows matching | 37 |
| Task-3 rows differing | 3 (inventory index, inventory adjustments, payment-terms read gate) |
| New problems | 6 (N-01…N-06) |
| Missing Laravel surface (routes/commands/jobs/MCP/mail/notifications/observers) | 0; one missing observer side-effect (N-04) |
| UNCONFIRMED items | 0 material; the only source-read-only conclusions are the UI/paging comparisons and the exact PDF label cosmetics. |

### STILL OPEN

None from check 7. The three Task-3 differences are listed below.

### REGRESSED

None identified. `771232a3`, `91673a93` and `b31f7ffa` did not alter the check-7 fixes; the focused tests pass.

### Missing

- `BankReconciliation` delete attachment purge (N-04).
- No missing route, command, schedule, queued job, MCP tool/resource/prompt, notification class or observer port.

### New problems

1. **N-01** Inventory list missing tracked-item filter, search, low-stock filter, name order and paging (missing feature, medium).
2. **N-02** Inventory adjustments list missing search, date order and paging (missing feature, minor).
3. **N-03** `reference-lists` read permits Settings/Accounting/Inventory without Lists (permission widening, minor).
4. **N-04** Reconciliation cancel/undo leaves attachment rows/files (data retention, minor).
5. **N-05** 64 API and 5 feature manifest targets do not resolve (manifest accuracy, minor).
6. **N-06** `feature.integrations-mail` links a Turnstile-only test (evidence, minor).
