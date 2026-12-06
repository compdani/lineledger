# Closing parity audit, part B

**Reviewer:** parity review sub-agent (read-only).
**Baseline:** `771232a3` (`feat(pocketbase): parity fixes for Lists, CSV imports and the deposit picker`), worktree `/Users/dani/.t3/worktrees/lineledger/t3-3c6d549f-41eedab58214789c`.
**Inputs:** `migration/lane-notes/parity-check-3.md`, `parity-check-4.md`, `parity-fixes-3.md`, `parity-fixes-4.md`, `parity-fixes-lists.md`.
**Mode:** review only. No source, test, migration, manifest or commit was changed. No test was run and no network service was called. The only file written is this report.

---

## 1. Verdicts for every numbered finding

Status meanings: **FIXED** = the current Go/Vue code implements the Laravel rule on every caller I could trace; **STILL OPEN** = the original defect is still present; **REGRESSED** = a later lane undid a fix; **DELIBERATE** = the difference is one of the owner-decided exceptions and the note says so.

| # | Finding | Verdict | Laravel evidence | Go/Vue evidence as it is now |
|---|---|---|---|---|
| F-01 | Salaried/commission pulled paid leave and pulled stat holiday were paid twice | **FIXED** | `app/Services/Payroll/CalculatePayRun.php:174-226` (pulled policy row pays only when paid and hourly or operator-entered; pulled non-hourly stat row zero) | `internal/ledger/payroll_earnings.go:175-186` sets `pulledNonHourly`, zeroes the amount and clears the stat expense account; `internal/ledger/payroll.go:932-950` uses those amounts. Pull rows still carry `Source` (`internal/ledger/payroll_time_pull.go:236-249`), so the branch is reachable on a real pull. |
| F-02 | Class/location/fund filters dropped pay-now sales receipts | **FIXED** | `app/Services/Reporting/SalesPurchaseReportBuilder.php:42-53` (receipts added for contact/item) and `:212-220` (same line filters) | `internal/reporting/sales.go:78-88` adds `payNowSales`; `:112-114` clears `p.Fund`; `:139-147` filters receipt and invoice lines with the same class/location predicates. `SalesRepDetail` still uses only invoices + credit memos (`:371-506`), matching Laravel. MCP `sales-report` calls `SalesSummary` (`internal/mcp/operations.go:29`), so it inherits the fix. |
| F-03 | Payroll gross included net-pay-only reimbursements | **FIXED** | `app/Models/PayRunLine.php:288-300` (reportable gross rejects `add_to_net_pay_only` and `add_to_bases_only`; net uses cash earnings) | `internal/ledger/payroll_earnings.go:192-205` excludes `NetPayOnly` from gross and cash-inclusive `BasesOnly` handling; `internal/ledger/payroll.go:932-982` stores that gross; `internal/ledger/payroll_wages.go:38-58` reconstructs journal cash as `net + employee_deductions`, so old and new runs balance. |
| F-04 | Insights financial health used all assets/liabilities and a different runway | **FIXED** | `app/Services/Reporting/FinancialMetrics.php:41-55` (current asset/liability subtypes), `:115-135` (three-month series including current month); `app/Services/Reporting/FinancialRatios.php:66-72,140-150` (ratio/runway guards) | `internal/insights/service.go:367-376` uses the same subtype sets; `:433-455` builds the current-month-ending series; `:458-475` uses net burn, “Not burning cash” and plural months; `:477-499` implements the same guards/formatting. |
| F-05 | Unattributed AR had no assign-to-customer action | **FIXED** | `resources/views/pages/reports/⚡unattributed-ar.blade.php:187-213` (validate customer, update only posted AR null-contact lines) and `:288` (visible action) | `internal/ledger/report_actions.go:22-68` checks company/customer/line/account/header scope; `internal/web/report_actions.go:25-59` exposes customer search and assign; `web/src/views/ReportViewer.vue:433-480` renders selection, total and assignment. |
| F-06 | Statement of Operations had no recognize-deferred-contribution action | **FIXED** | `resources/views/pages/reports/⚡statement-of-operations.blade.php:102-132`; `app/Actions/Accounting/RecognizeDeferredContribution.php:30-60` (positive amount, company liability/income types, balance cap, normal poster) | `internal/ledger/report_actions.go:80-169` mirrors the method/type/balance rules, posts through `handleCreateDraft` + `handlePost`, and is idempotent; `internal/web/report_actions.go:60-103` exposes options and POST; `web/src/views/ReportViewer.vue:131-160,404` shows the modal only when `definition.recognize_deferred` is set. |
| F-07 | Page-level PDF export missing for 15 reports | **FIXED** | Page `exportPdf()` actions named in check 3 (sales-by-customer, sales-by-item, purchases-by-vendor, purchases-by-item, open-invoices, open-bills, sales-tax, 1099, contact-statement, vendor-activity, statement-of-operations, statement-of-financial-position, statement-of-changes-in-net-assets, sales-by-rep, payroll register) | `internal/reporting/print.go:31-44` adds the 27-key `PagePrintable` list (the 12 package keys plus the 15 page keys); `internal/reporting/catalog.go:70` projects it into `ViewDefinition`; `internal/web/report_print.go:18-25` accepts it; `web/src/views/ReportViewer.vue:365` renders Print PDF. `Printable` remains the 12-key package/email allowlist. |
| F-08 | Pay-run list filter lacked Calculated and Paid | **FIXED** | `resources/views/pages/payroll/pay-runs/⚡index.blade.php:68-73` (all `PayRunStatus::cases()`) | `web/src/views/PayRunsView.vue:861-866` now offers draft, calculated, posted, paid, void; `internal/web/payroll.go:210-214` already accepted any status. |
| PC4-01 | Staff login/registration throttles far weaker than Laravel | **FIXED** | `app/Providers/FortifyServiceProvider.php:148-159` (5/min email+IP, 10/min email); `app/Actions/Fortify/CreateNewUser.php:95-115` (5/10 min per IP, every attempt) | `internal/auth/staff_limits.go:104-155` uses the same 5/min email+IP and 10/min email buckets; `:220-240` limits registration (native and invitation aliases) 5/10 min per IP; `:161-218` limits OTP 5/min per account; `:92-101` limits step-up 5/min per user. Buckets are checked and charged in one transaction (`:34-73`). |
| PC4-02 | Compromised-password screening off in default production | **FIXED** | `app/Providers/AppServiceProvider.php:189-196` (`Password::uncompromised()` in production) | `internal/auth/password_screen.go:45-54` defaults the provider to production (or an explicit URL), `:69-120` uses the SHA-1 prefix with `Add-Padding`, and `internal/auth/register.go:56` installs it; `ValidateNewStaffPassword` is used by signup, invitation, reset, profile password change, operator and CLI paths (`internal/auth/register.go:520,569,614-640`, `internal/admin/cli.go:42`). |
| PC4-03 | Staff user could not delete their own account | **FIXED** | `resources/views/pages/settings/⚡profile.blade.php:141-147` (delete form after verification); `resources/views/pages/settings/⚡delete-user-modal.blade.php:16-25` (password + delete) | `internal/web/personal_settings.go:49-52` mounts DELETE and `:149-181` validates; `internal/auth/delete_account.go:24-125` verifies a live verified staff account, current password, sole-owner/last-admin guards, removes credentials/user-owned rows and preserves company API keys; `web/src/views/ProfileView.vue:101-107,187` shows the form only when verified and signs out on success. |
| PC4-04 | Enabling Inventory/Fundraising did not create Laravel’s accounts | **FIXED** | `resources/views/pages/companies/⚡edit.blade.php:403-425`; `app/Actions/Inventory/EnsureInventoryAccounts.php:22-72`; `app/Actions/Fundraising/EnsureFundraisingAccounts.php:20-65` | `internal/companies/service.go:1002-1010` calls `ensureModuleAccounts` in the settings transaction; `internal/companies/module_accounts.go:16-75` seeds inventory 1400/5000 and sets defaults only when empty, calls `EnsureFundraisingAccounts` and conditional default fund, and audits the change. US payroll accounts are intentionally not created (deliberate US-only scope). |
| PC4-05 | Report groups accepted one company and up to 50 | **FIXED** | `resources/views/pages/report-groups/⚡index.blade.php:29-36` (`min:2|max:10`); `⚡edit.blade.php:62-67` (11th rejected) | `internal/web/report_groups.go:129-145` enforces 2..10 on create and edit, distinct authorized companies and currency; `web/src/views/ReportGroupsView.vue:112-118` shows both limits. |
| PC4-06 | Cannot re-arm getting-started tips | **FIXED** | `resources/views/pages/companies/⚡edit.blade.php:439-446` (reset onboarding state) | `internal/web/companies.go:177-179` mounts restart; `internal/web/onboarding.go:118-148` uses settings write + two-factor + edit lease; `internal/companies/onboarding.go:11-40` resets only onboarding; `web/src/views/CompanySettingsView.vue:407-414,1049-1053` has Show tips. |
| PC4-07 | Inventory settings hid an inactive saved default | **FIXED** | `resources/views/pages/settings/⚡inventory.blade.php:59-89` (`orWhere` the selected account in both selectors) | `web/src/views/InventorySettingsView.vue:36-47` keeps `settings.default_inventory_asset_account_id` / `default_cogs_account_id` as options and filters only other inactive accounts; `internal/web/inventory_settings.go:125-139` returns the saved id/name. |

**Surface coverage.** F-01/F-03 are in the shared ledger/payroll services; the employee portal pay stub and YTD read the stored totals, and the payroll accrual job reads the same items. F-02 is the staff report engine; MCP `sales-report` calls the same `SalesSummary` (`internal/mcp/operations.go:29`), while API v1 has no report route. F-04 is the Insights page only. F-05/F-06 are staff report actions; neither Laravel nor the port exposes them through API v1 or MCP. F-07 is the staff print/export route. F-08 is the staff pay-run list API and Vue. PC4-01/02 are staff native auth (the portal has its own limits), PC4-03 is the staff profile, and PC4-04/05/06/07 are staff settings surfaces.

**Verdict totals for the 15 numbered findings:** 15 FIXED, 0 STILL OPEN, 0 REGRESSED, 0 DELIBERATE-without-fix. The decided differences listed in the brief (US-only, English-only, US tax engine, QuickBooks Settings+Accounting, item prices non-negative, etc.) were excluded from findings as instructed.

---

## 2. Re-checks required by the brief

### 2.1 Sign-in limits

- **Laravel:** `app/Providers/FortifyServiceProvider.php:148-159` installs a 5/min email+IP login bucket and a 10/min email-wide bucket; `app/Actions/Fortify/CreateNewUser.php:95-115` installs a 5/10-minute per-IP registration budget counted on every attempt.
- **Go:** `internal/auth/staff_limits.go:130-144` checks/charges both login buckets before PocketBase validates credentials; `:220-240` charges registration before the native create hook; `:161-218` uses a 5/min account budget for OTP after a password-first challenge; `:92-101` uses 5/min for step-up. The buckets are in a locked table and are checked before any is incremented (`:34-73`), matching Laravel’s two-bucket semantics. Invitation registration (`:109-115`) and the native `users/records` alias (`:125-129`) share the same registration bucket.
- **Result:** fixed. Six wrong passwords for one address from one IP now hit the 5/min bucket; 20 registrations in five seconds hit the 5/10-minute IP bucket. The only non-security divergence is response shape: Laravel returns a 422 validation error for a registration throttle, Go returns 429. Not counted.
- **Portal:** employee/customer portal logins use their own PocketBase/native limits (`internal/auth/portal_otp_limit.go`, `portal_password_limit.go`); the staff limiter is not a bypass for them and the staff limits are not weakened by them.

### 2.2 Account deletion

- **Laravel:** `resources/views/pages/settings/⚡delete-user-modal.blade.php:16-25` validates the current password and deletes the user; the form is visible after verification (`⚡profile.blade.php:141-147`).
- **Go:** `internal/web/personal_settings.go:49-52,149-181` exposes and validates `DELETE /settings/profile`; `internal/auth/delete_account.go:24-125` requires a verified, active staff record, the current password, refuses the only owner/last active site admin, preserves company API keys, removes user-owned rows and revoked OAuth state, and records the security event. Tests named in the fix note cover password, owner/admin and company-key preservation.
- **Result:** the finding is fixed. A new edge defect is reported as N-4 below: the sole-owner query does not restrict itself to live companies, so deleting a company leaves the membership in place and blocks the user’s later account deletion.

### 2.3 Lists access

- A member with **Lists only** can now use Settings → Lists → Items: the page mounts `InventoryView catalog-only` (`web/src/views/SettingsListsView.vue:976`), which reads `/items` and `/item-categories` (both accept Lists: `internal/web/inventory.go:312-368`) and uses the Lists-scoped `account-options` endpoint (`web/src/views/InventoryView.vue:281-284`, `internal/web/reference_lists.go:346-374`). Create/update go through `saveItem` and `saveItemInTx`, both Lists-gated for staff (`internal/web/inventory.go:137-146`, `internal/ledger/inventory.go:83-99,453-459`). Item-category writes and both CSV imports are Lists-gated (`internal/ledger/list_imports.go:16-24,48-57`). Asset categories use the Lists account picker (`SettingsListsView.vue:268-276`).
- **Tax agencies are the exception:** that tab still calls `accountsApi.listAllAccounts` (Accounting) and defaults the payable account to the first active liability, which is normally 2000 Accounts Payable. See N-3.
- Other non-Accounting pages still load Accounting-gated `/accounts` and `/contacts`; see N-1 and N-2.

### 2.4 The two CSV imports

- **Items:** `POST /settings/lists/items/import/{preview|commit}` (`internal/web/list_imports.go:18-75`) requires Lists, enforces 2 MiB and the importer row cap, parses the same headers as Laravel (`internal/quickbooks/items.go:101-169`), skips existing/in-file non-blank SKUs, resolves account/tax codes from the company, auto-creates categories on commit, and rolls back the whole commit on any row error (`internal/ledger/list_imports.go:23-24`, `internal/ledger/quickbooks_subledgers.go:692-884`). The commit path runs a full pre-pass first (`:706-716`), so a commit containing an error creates nothing.
- **Item categories:** `POST /settings/lists/item-categories/import/{preview|commit}` (`internal/web/list_imports.go:60-64`) skips existing names case-insensitively, requires parent-before-child on preview and commit, reserves names against in-file duplicates, and wraps the whole commit in one transaction with `errListImportValidation` rollback (`internal/ledger/list_imports.go:48-123`). This matches `app/Services/Migration/Importers/ItemCategoriesImporter.php:57-141` and `ItemsImporter.php:73-215`.
- **Result:** both imports work for normal data, including duplicate handling, parent order, per-row diagnostics and all-or-nothing commit. One edge remains (soft-deleted account codes; not counted, see §5).

---

## 3. New problems, sorted by severity

### N-1 — High — Non-Accounting pages still load the Accounting-gated chart, and non-contact pages the contact-gated directory; a custom role with exactly the Laravel section cannot use the page

**What Laravel does.** `app/Enums/Section.php:100-119` gives each page its own section: bills/purchase orders/vendor credits are Vendors (`:102`), estimates/sales orders are Customers (`:101`), cheques/deposits/transfers are Banking (`:109`), pay-runs are Payroll (`:106`), budgets/tax returns are Reports (`:111`), inventory is Inventory (`:107`), and settings is Settings (`:119`). Those Laravel pages read accounts and contacts directly with no Accounting/Customers dependency; examples: `resources/views/pages/bills/⚡form.blade.php:679` (account options), `resources/views/pages/deposits/⚡form.blade.php:680,699` (bank/deposit accounts), `resources/views/pages/payroll/pay-runs/⚡form.blade.php:63,248` (bank/expense accounts), `resources/views/pages/settings/⚡inventory.blade.php:62-88` (inventory/COGS accounts).

**What the port does.** `/accounts` authorizes only Accounting (`internal/web/accounts.go:21-23` → `internal/web/journal_read.go:18-28`), and `/contacts` authorizes only Customers, Vendors or Employees (`internal/web/contacts.go:24-28,187-202`). These Vue pages call them on mount without a fallback:

| Screen | Laravel section | Call that fails for that role |
|---|---|---|
| Bills (list/create/edit) | Vendors | `/accounts` at `web/src/views/BillsView.vue:326` |
| Purchase orders | Vendors | `/accounts` at `web/src/views/PurchaseOrdersView.vue:239` |
| Vendor credits | Vendors | `/accounts` at `web/src/views/VendorCreditsView.vue:232` |
| Estimates | Customers | `/accounts` at `web/src/views/EstimatesView.vue:328` |
| Sales orders | Customers | `/accounts` at `web/src/views/SalesOrdersView.vue:314` (caught; account picker empty, a line cannot be given a revenue account) |
| Transfers | Banking | `/accounts` at `web/src/views/TransfersView.vue:170` |
| Cheques (create/edit) | Banking | `/accounts` and `/contacts` at `web/src/views/ChequesView.vue:293-300` |
| Deposits (create/edit) | Banking | `/accounts` and `/contacts` at `web/src/views/DepositsView.vue:280-287` |
| Bank register (deposits/cheques tabs) | Banking | `/accounts` at `web/src/views/BankingView.vue:290-293` |
| Bank review | Banking | `/accounts` at `web/src/views/BankingReviewView.vue:144-151` |
| Pay runs (list/create/show/edit) | Payroll | `/accounts` at `web/src/views/PayRunsView.vue:206-210`; the list and forms also call `/contacts?role=employee` at `:178-183,232` |
| Budgets | Reports | `/accounts` at `web/src/views/BudgetsView.vue:183-188` |
| Tax returns (index/detail/form) | Reports | `/accounts` at `web/src/views/TaxReturnsView.vue:282,295` |
| Report sections | Reports | `/accounts` at `web/src/views/ReportSectionsView.vue:290-293` |
| Inventory settings | Settings | `/accounts` at `web/src/views/InventorySettingsView.vue:54-64` |
| Inventory adjustments | Inventory | `/accounts` caught at `web/src/views/InventoryView.vue:277-289`; posting then has no offset account (`:695-706`) |

**Concrete failing scenario.** A company member is assigned the preset/custom sections `["vendors"]` (Laravel allows this; `app/Enums/Section.php:102` makes Bills a Vendors page). They open `/acme/purchases/bills`. `BillsView.loadInitial` runs `Promise.all([loadVendors(), ledger.listAllAccounts(), api.getBillOptions()])`: `/api/lineledger/companies/acme/accounts` returns 403 because `authorizeAccountingRoute` requires Accounting, the promise rejects, and `loadError` is set (`BillsView.vue:319-364`). No bills render. The same pattern blocks a Banking-only member on Transfers/Cheques/Deposits/Bank review, a Payroll-only member on PayRuns, a Reports-only member on Budgets/Tax returns/Report sections, and a Settings-only member on Settings → Inventory. A `["customers"]` member can load the Sales Orders list but cannot pick a line account.

**Why this was not caught.** Page tests inject `props.accounts` stubs (e.g. `web/src/views/BillsView.test.ts`), and API tests use the owner token; no page test mounts the real Accounting API with a one-section token.

**Confidence:** high (section gates and unguarded `Promise.all` calls read).

**Origin:** current gap predates `2e80360b..HEAD`; the closing audit still needs it before release.

---

### N-2 — High — Document pickers for tax codes, terms and dimensions are gated by Lists/Settings/Accounting/Inventory, so a Customers/Vendors/Banking member silently loses tax and dimensions

**What Laravel does.** Sales documents are Customers and purchase documents are Vendors (`app/Enums/Section.php:101-102`). The bill form reads purchase tax codes directly (`resources/views/pages/bills/⚡form.blade.php:696`), the estimate form reads sales tax codes directly (`resources/views/pages/estimates/⚡form.blade.php:452`), and the Banking cheque form does the same (`resources/views/pages/cheques/⚡form.blade.php:854`); the recurring form accepts either section (`Section.php:104`).

**What the port does.** `listReferenceList` starts from `referenceListSections` = Lists, Settings, Accounting, Inventory (`internal/web/reference_lists.go:78-86`). Only `items` is widened to Customers/Vendors (`:91-94`); `tax-codes`, `payment-terms`, `payment-methods`, `classifications`, `locations` and `funds` still go through the default list and return 403 for a Customers/Vendors/Banking-only member. The Vue forms catch the 403 and leave the picker empty:

- Bills: tax codes and terms at `web/src/views/BillsView.vue:388,404`; classes/locations/funds at `:370-386`.
- Sales orders: tax, terms, classes, locations, funds at `web/src/views/SalesOrdersView.vue:319-323`.
- Estimates: tax and terms at `web/src/views/EstimatesView.vue:330-331`; the uncaught tax call rejects the whole `Promise.all`, so customers, accounts and items are not assigned either.
- Purchase orders / vendor credits: tax, terms, classes, locations, funds at `web/src/views/PurchaseOrdersView.vue:246-251` and `web/src/views/VendorCreditsView.vue:239-243`.
- Cheques: tax, classes, locations, funds at `web/src/views/ChequesView.vue:297-300`; deposits: classes, locations, funds at `web/src/views/DepositsView.vue:284-286`.

**Concrete failing scenario.** A `["vendors"]` member opens a new bill after N-1 is fixed (or opens a purchase order/vendor credit today). The tax-code picker is empty because `GET /reference-lists/tax-codes` is 403; the line defaults to “No tax”; the bill posts without purchase tax and the vendor’s tax is understated. A `["customers"]` member has the same result on an estimate or sales order. In Laravel the same member sees the tax codes and can tax the line.

**Confidence:** high (route sections and the catch/empty assignment read). The affected calls are visible in source; no browser run was made, but the 403 is deterministic for a one-section custom role.

**Origin:** pre-existing on these pages; the Lists lane widened only `items`.

---

### N-3 — Medium — Settings → Lists → Tax agencies still depends on Accounting and defaults a new agency’s payable account to Accounts Payable

**What Laravel does.** The tax-code/agency page is a Lists page (`app/Enums/Section.php:117`). Its payable-account options are active tax-payable accounts plus the account already assigned (`resources/views/pages/settings/lists/⚡tax-codes.blade.php:248-262`). On create, a blank payable id makes `SaveTaxAgency` create a tax-payable account named for the agency (`app/Actions/MasterData/SaveTaxAgency.php:61-66,78-89`).

**What the port does.** `web/src/views/SettingsListsView.vue:268-276` still calls `accountsApi.listAllAccounts` for the tax-agencies tab; that endpoint is Accounting-gated (`internal/web/accounts.go:21-23`). A Lists-only member gets a 403, the catch at `:276-278` leaves `accounts` empty, and the payable picker has only “None”. Worse, when the account list does load, `resetForm` preselects `liabilityAccounts[0]` (`SettingsListsView.vue:359`), which is normally code 2000 Accounts Payable, and the select renders `activeAccounts` (all active accounts) at `:832-842`, not just liabilities/tax-payable. The server adapter accepts any non-deleted company account (`internal/apiv1/tax_agencies.go:374-398`), so the wrong default saves.

**Concrete failing scenario.** The owner opens Settings → Lists → Tax agencies → New, types “State Department of Revenue”, and saves without touching “Payable account”. Go sends `payable_account_id` = the first active liability (2000 Accounts Payable) and stores the agency against AP. Laravel leaves the picker blank and auto-creates a “State Department of Revenue Payable” tax-payable account. Sales tax collected for that agency is then posted to AP instead of a tax-payable account. A Lists-only member can create with “None” (the adapter auto-creates), but cannot choose an existing tax-payable account. The same picker also drops an agency’s saved payable account when that account has since been deactivated; Laravel’s `payableAccountOptions` keeps the selected account (`⚡tax-codes.blade.php:252-258`).

**Confidence:** high on the code path; the exact account a company has at the first liability position depends on its chart, but the US core chart seeds 2000 AP before any other liability (`internal/companies/chart.go:151-161`), so this is the normal case.

**Origin:** the Accounting dependency and the AP default predate the Lists lane; the lane touched this function and left both.

---

### N-4 — Medium — Account deletion is blocked by ownership of a soft-deleted or inactive company

**What the fix does.** `internal/auth/delete_account.go:77-90` treats the user as a sole owner when `company_members` has an active owner membership and no other active/verified owner, without filtering the `companies` row by `active` or `deleted_at`.

**Why that is wrong.** `internal/companies/personal.go:276-278` deliberately keeps membership rows when a company is soft-deleted; `:331-336` sets `companies.deleted_at` and leaves the memberships intact. The delete-company comment says the rows stay so Restore can rebuild the company.

**Concrete failing scenario.** A user creates a company, is its only owner, then deletes the company (Settings → Organization → Delete). Later they open Settings → Profile → Delete account and enter their password. `checkStaffDeletion` still finds the active owner membership in the deleted company and returns 409 “You are the only active owner of X. Transfer ownership before deleting your account.” The company is gone; there is no one to transfer to unless the user restores it first. Laravel’s delete modal simply deletes the user (`resources/views/pages/settings/⚡delete-user-modal.blade.php:16-25`); the port’s decided sole-owner guard should apply only to live companies.

**Confidence:** high (SQL and soft-delete comment read).

**Origin:** introduced by `b31f7ffa` (the PC4-03 fix), so this is a new defect in this audit range, not a pre-existing page gap.

---

### N-5 — Low — The Lists item editor added by `771232a3` does not show a saved inactive income/expense/inventory/COGS account

**What Laravel does.** The Settings → Lists item form’s `accountOptions` includes active selectable accounts **plus** the item’s saved income/expense account even when it is inactive (`resources/views/pages/settings/lists/⚡items.blade.php:288-310`); `inventoryAssetAccounts` and `cogsAccounts` do the same for their saved ids (`:315-338`).

**What the port does now.** The Lists item editor reaches accounts only through `referenceListsApi.accountOptions('items')` (`web/src/views/InventoryView.vue:277-284`, mounted at `SettingsListsView.vue:976`). That endpoint selects `is_active = true` only (`internal/web/reference_lists.go:369-374`). If the item’s saved account was deactivated, it is not in the response; the `<select>` has no matching option and renders blank.

**Concrete failing scenario.** Deactivate an item’s income account 4000 on the Chart of Accounts, then open the item in Settings → Lists → Items. Laravel still shows “4000 — Sales” selected because of the `orWhere('id', $this->f_income_account_id)`; Go shows a blank income-account select. The saved id is still in the form model, so an unrelated save retains it, but the screen misrepresents the item and the user cannot re-select the inactive account after changing it.

**Origin:** the embedded Lists item editor is new in `771232a3`; the older Settings → Lists page only linked to the Inventory editor, which used `/accounts?inactive=1`. This is therefore a gap in a newly added screen, not a regression of an earlier Lists screen.

**Confidence:** high on the option mismatch; the exact browser rendering of a `v-model` select without a matching option was not exercised.

---

## 4. Unconfirmed

- **Password-screening provider User-Agent.** `internal/auth/password_screen.go:92` sends `User-Agent: ""`. The Have I Been Pwned (HIBP) Pwned Passwords range endpoint may reject requests without a usable User-Agent; the screener treats any non-200 response as “not compromised” (`:99-105`), so if the provider rejects the empty UA, production screening is silently off and PC4-02 is effectively still open. No network call was made in this review, so this is **UNCONFIRMED**, not counted as a finding. The add-padding and prefix-only behavior otherwise matches the note and tests.

---

## 5. Checked and not counted

- **`/reports/print/{key}` is broader than Laravel’s generic print controller.** Laravel’s `PrintReportController` only renders `RenderableReports` (12 keys) (`app/Http/Controllers/Reports/PrintReportController.php:20-45`, `app/Support/Reporting/RenderableReports.php:20-80`); Go’s `report_print.go` now accepts the 27 `PagePrintable` keys. Every added key also has a Laravel page-level `exportPdf()` for the same user, so there is no additional data access; the difference is route shape, not a permission widening. Not a finding.
- **Registration throttle response shape.** Laravel throws a 422 validation error for the registration budget (`app/Actions/Fortify/CreateNewUser.php:106-111`); Go returns 429 (`internal/auth/staff_limits.go:74-89`). Strength is the same; only the status/message differs. Not counted.
- **Item CSV account-code resolution for soft-deleted accounts.** Laravel’s Lists importer loads `Account::withoutGlobalScopes()` by code (`app/Services/Migration/Importers/ItemsImporter.php:87-91`), which includes soft-deleted accounts; Go’s `loadCompanyActiveAccountsByCode` filters `deleted_at = ''` (`internal/ledger/quickbooks_trial_balance.go:507-527`). A CSV referring to a merged/deleted account aborts in Go but resolves in Laravel. Go’s behavior is safer and the case is an edge; not counted as a new problem.
- **`reports.membership-roster` / package allowlist.** `Printable` remains 12 and `SavedReportsView.groupExportable` uses it (`web/src/views/SavedReportsView.vue:91-96`), matching Laravel’s `RenderableReports` package/email list. Not a finding.
- **F-04 `period['days']`.** The Go `financialHealthView.Period` map omits `days`; the Insights screen uses only the ratio display strings and does not read it (`web/src/views/InsightsView.vue:201-205`). Not a user-visible difference.
- **Tax agency API v1 account requirement.** Laravel’s `StoreTaxAgencyRequest`/`UpdateTaxAgencyRequest` require `payable_account_id`; Go’s API v1 adapter requires it for non-staff (`internal/apiv1/tax_agencies.go:221,374-398`). Matches.

---

## 6. Counts

- **Numbered findings reviewed:** 15 — **FIXED 15**, **STILL OPEN 0**, **REGRESSED 0**, **DELIBERATE-not-fixed 0**.
- **New problems:** 5 — **High 2** (N-1, N-2), **Medium 2** (N-3, N-4), **Low 1** (N-5, a gap in the Lists item editor added by `771232a3`).
- **Unconfirmed:** 1 (password-provider User-Agent; not counted).

**STILL OPEN:** none of the 15 numbered findings.

**REGRESSED:** none of the 15 numbered findings.

**New problems:**
1. N-1 (High) — non-Accounting pages load Accounting-gated `/accounts` and contact-gated `/contacts`; 16 screens either fail to load or lose required data for custom roles with exactly the Laravel section.
2. N-2 (High) — tax codes, payment terms, classes, locations and funds are gated by Lists/Settings/Accounting/Inventory, so Customers/Vendors/Banking-only members silently create untaxed/undimensioned documents.
3. N-3 (Medium) — Settings → Lists → Tax agencies still uses the Accounting chart, defaults new agencies to Accounts Payable instead of auto-creating a tax-payable account, and offers all active accounts.
4. N-4 (Medium) — account deletion is blocked forever by ownership of a soft-deleted or inactive company.
5. N-5 (Low) — the Lists item editor added by `771232a3` drops a saved inactive income/expense/inventory/COGS account from its select, which Laravel keeps visible.
