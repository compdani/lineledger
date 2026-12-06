# Parity fixes 3 — staff payroll, time, employee portal, reports, documents, dashboard

**Worktree:** `/Users/dani/.t3/worktrees/lineledger/t3-9905cd57-f92384ce4a79141f`
**Base commit:** `ffa45c36` (`feat(pocketbase): payroll forms field by field, contacts created from forms, wage snapshots`)
**Source findings:** `migration/lane-notes/parity-check-3.md`, F-01 to F-08.
**Scope:** the eight findings only. No new table or column was needed; `migrations/` and `internal/backup/schema_fields.go` are unchanged. Retired Canada/UK payroll rows were not touched.

The sections below are written in finding order. Each names the tests that fail when the fix is removed; the mutation run is recorded in the final hand-back.

---

## F-01 — pulled paid leave and stat holiday for a non-hourly employee

### Laravel and Go, branch by branch

`app/Services/Payroll/CalculatePayRun.php` prices each earning row from the employee's `pay_basis`, the row's `source` and the time-off policy's `paid` flag. `internal/ledger/payroll_earnings.go` (`resolvePayrollManualEarnings`) and `internal/ledger/payroll.go` (`calculatePayRunInTx`) now follow the same branches. Every example is in cents.

| # | Branch | Laravel | Go | Worked example |
|---|---|---|---|---|
| 1 | Regular salary | `round(annual_salary_cents / periods)` | `(rate + periods/2) / periods` in `calculatePayRunInTx` | 2,600,000 / 26 = **100,000** |
| 2 | Regular hourly | `round(hourly_rate_cents × hours_worked)` | `Cents.MultiplyDecimal(hours, half-away)` | 2,000 × 10 = **20,000** |
| 3 | Commission base | 0; commission arrives as an earning row | `payrollHourlyRate` returns 0 and no regular row | 0 base, **0** |
| 4 | Recurring earning | `itemAmount()` flat or `round(base × percent_bp / 10000)` | `recurringPayrollAmount()` with the same half-away rounding; base is `payrollCompensationBase` | 10% of 100,000 = **10,000** |
| 5 | Banked overtime | hours × multiplier go to the banked balance; `amount_cents = 0` | `bankedOvertimeEarning` / `saveBankedOvertimeAccrual`; the displayed row keeps the hours at **0** cash | 2.00 h × 1.5 = 3.00 banked hours, **0** paid |
| 6 | Overtime 1.5× / 2× | `round(effective_rate × multiplier_bp / 10000 × hours)` | same in `resolvePayrollManualEarnings`; the code supplies 15,000 or 20,000 bp | 2,000 × 1.5 × 2 h = **6,000**; 2,000 × 2 × 2 h = **8,000** |
| 7 | Unpaid leave | policy `paid = false` ⇒ `amount_cents = 0`, hours kept | `taxable = policy.paid && !pulledNonHourly`, then `AmountCents = 0` when a policy or stat row is not paid | operator 9,000 entered, policy unpaid ⇒ **0**; 8.00 h kept |
| 8 | Stat holiday, pulled, non-hourly | `source = time_entries` and basis ≠ hourly ⇒ **0**, hours kept, no expense account | `pulledNonHourly` branch zeroes the amount, clears `Taxable` and `ExpenseAccountID` | salary 8 h pulled ⇒ **0**, gross remains **100,000** |
| 9 | Stat holiday, operator, non-hourly | operator row still pays (`paysCash` is not restricted to hourly) | the same branch is skipped when `Source == ""` | salary 1 h operator ⇒ 1,250 × 1 = **1,250**, gross **101,250** |
| 10 | Paid leave, pulled, non-hourly | `paid && (basis == hourly || source != time_entries)` ⇒ false ⇒ **0**, hours kept | `taxable = paid && !pulledNonHourly` ⇒ **0** | salary 8 h vacation pulled ⇒ **0**, gross **100,000** |
| 11 | Paid leave, pulled, hourly | pays `effective_rate × hours` | policy forces `MultiplierBP = 10000`, then rate × hours | 2,000 × 8 h = **16,000**; gross **36,000** with 10 regular hours |
| 12 | Paid policy, operator, amount kind | pays the entered `amount_cents` | amount kind leaves `AmountCents` intact; policy rows are taxable when paid | operator 5,000 vacation payout ⇒ **5,000** |
| 13 | Paid policy, operator, hours kind | pays `effective_rate × hours` | hours kind recomputes before the taxable gate | salary 1 h operator stat ⇒ **1,250** |
| 14 | Accrued settlement | a $0 paid-leave earning whose hours draw a dollar balance is worth `hours × effective_rate`; the liability is debited and wage expense credited | `payrollAccrualTakeLines` computes the same relief against `employee_accrual_balances` | salary 8 h vacation_pay, 100.00 opening ⇒ DR vacation payable **10,000**, CR wages **10,000**; gross **100,000** |
| 15 | Bases-only earning | excluded from gross and net; included in taxable/pensionable/insurable bases | `payrollEarningsTotals` skips it in gross and cash, keeps it in taxable; `payrollWageJournalLines` skips its journal leg | 7,000 benefit; gross **104,000**, net **113,800**, taxable base includes **7,000** |
| 16 | Net-pay-only earning | excluded from gross; included in net (cash) | same split in `payrollEarningsTotals`; journal shifts the amount to its expense account | 15,000 reimbursement; gross **104,000**, net **113,800** |
| 17 | Multipliers | code multiplier applies to hours rows; a time-off policy row uses no multiplier | `timeEntryEarningMultiplier` / catalogue defaults; policy forces 10,000 bp | overtime 2 h at 2,000 × 1.5 = **6,000** |
| 18 | Effective hourly rate | line hourly rate, else `round(annual_salary / (company.payroll_standard_annual_hours ?: 2080))` | `payrollHourlyRate` uses the same company setting and integer half-away division | 2,600,000 / 2,080 = **1,250**; with the company set to 2,000 hours = **1,300** |

### What changed

- `internal/ledger/payroll_earnings.go`: `resolvePayrollManualEarnings` now checks `Source == PullTimeEntriesSource` and the profile's `pay_type`. A pulled policy row for a non-hourly employee is zero cash but keeps its hours; a pulled stat-holiday row for a non-hourly employee is zero cash, keeps its hours and clears the expense account. Operator rows and amount-kind paid policy rows still pay. The old `reimbursement` flag is no longer used to zero unpaid policy rows only.
- `internal/ledger/payroll.go`: `payrollEarningsTotals` (was `payrollEarningsBases`) returns reportable gross, cash and taxable separately; the tax input receives cash (Laravel's aggregator gross) rather than reportable gross.

### Tests

- `internal/ledger/payroll_parity_test.go`
  - `TestPulledTimeOffCashDependsOnPayBasisAndSource` — salary, hourly and commission subtests; manual amount rows, manual hour rows, pulled vacation, pulled stat holiday, pulled unpaid leave, hours preserved, gross/net, cross-company pull rejected.
  - `TestPayrollRegularEarningsFollowPayBasis`
  - `TestPayrollOvertimeMultipliers`
  - `TestPayrollBankedOvertimePaysNoCash`
  - `TestPayrollUnpaidLeavePaysNothing`
  - `TestPayrollStatHolidayOperatorAndPulledSalary`
  - `TestPayrollEffectiveHourlyRateUsesCompanyStandardHours`
  - `TestPulledSalariedLeaveSettlesAccruedDollarsAtZeroCash`

Removing the `pulledNonHourly` gate, the stat-holiday branch, the policy-paid check, or the amount-kind preservation makes at least one of these tests fail.

---

## F-02 — sales by dimension with class/location/fund filters

Laravel's `app/Services/Reporting/SalesPurchaseReportBuilder.php` has **no fund filter**: `salesByDimension()` takes class, location and contact only. Pay-now sales receipts are added for the contact and item groupings and skipped for `sales_rep`; the same class/location predicates are applied to `sales_receipt_lines`. The Profit Insights customer movers call the same method. Entries whose class/location belong to another company resolve to no row and the report must reject them.

### What changed

- `internal/reporting/sales.go`: removed the `payNowSales` skip when a class, location or fund is set. `groupDocumentLines` now clears `p.Fund` so the Fund dimension is ignored exactly where Laravel has no fund parameter (sales and purchases by dimension). Sales by Rep keeps using only invoices and credit memos.
- `lineDimensions` maps a missing or foreign class/location/fund record to `ledger.ErrInvalidCommand` instead of leaking a not-found error, so a cross-company filter is a 400.

### Reports and drills that use this code

| Surface | Sources | Class/location | Receipts | Fund |
|---|---|---|---|---|
| `reports.sales-by-customer` | invoices + receipts − credit memos | applied to both document line tables | included | ignored (Laravel has none) |
| `reports.sales-by-item` | invoices + receipts − credit memos | applied | included | ignored |
| `reports.sales-by-rep` | invoices − credit memos | applied | **excluded** (no rep on a receipt) | ignored |
| `reports.sales-by-rep-detail` | invoices − credit memos | applied | **excluded** | ignored |
| `reports.profit-insights` customer movers | `salesByDimension("contact")` | applied | included | ignored |
| `reports.purchases-by-vendor` / `-item` | bills + (vendor expenses) − vendor credits | applied | n/a | ignored |
| `reports.sales-by-customer-detail` | invoices + receipts − credit memos | not filtered (Laravel only filters dates on this page) | included | n/a |

### Test

`internal/web/postingtest/sales_report_dimensions_test.go` — `TestSalesReceiptReportDimensionsFootToProfitInsights`: one 50.00 receipt line in class 21/location 31 and one 70.00 line in class 22. It asserts customer and item totals with class, location and fund filters; the unfiltered detail total (120.00) foots to the unfiltered summary; class 23 from another company is a 400; Sales by Rep stays at 0; Profit Insights customer movers show the 50.00 receipt line. Removing the receipt inclusion or re-adding the fund skip fails it.

---

## F-03 — reportable gross versus cash

`app/Models/PayRunLine::recalculateTotals()` computes:

- `gross_cents` = earnings that are neither `add_to_net_pay_only` nor `add_to_bases_only`;
- `net_cents` = all cash earnings (net-pay-only included, bases-only excluded) − deductions.

`app/Services/Payroll/CalculatePayRun.php` uses the same split for vacation and percent-of-gross (`reportableEarnings`). The Go port now does the same in `payrollEarningsTotals`, while the wage journal derives cash from the stored net + deductions so posted historical runs and new runs both balance.

### Every Go read of `gross_cents` / `payrollEarningsBases`

| Place | Old read | Correct read | Why |
|---|---|---|---|
| `internal/ledger/payroll.go` tax input | reportable gross was passed to `TaxInput.GrossCents` | **cash** (stored net + deductions at calculation time) | Laravel's `EarningsAggregator::grossCents` includes net-pay-only and excludes bases-only; tax uses taxableCents separately |
| `internal/ledger/payroll.go` item/run/result writes | reportable gross after totals | reportable gross | `PayRunLine::recalculateTotals` |
| `internal/ledger/payroll.go` post audit/result | item `gross_cents` | stored reportable gross | the audit and API report the same number as the line |
| `internal/ledger/payroll_run_read.go` detail | stored line/run gross | stored reportable gross | no recalculation on read |
| `internal/ledger/payroll_ytd.go` year-to-date | stored line gross | stored reportable gross | Laravel `PayrollYtdService` sums the stored `gross_cents` |
| `internal/ledger/employee_portal.go` stub and YTD | stored line gross | stored reportable gross | staff and portal share `employeePayStubProjection` |
| `internal/reporting/payroll.go` register | stored line gross | stored reportable gross | Laravel `PayrollRegisterCalculator` |
| `internal/reporting/pay_stub.go` | stub gross | stored reportable gross | same projection |
| `internal/web/payroll.go` list | stored run gross | stored reportable gross | no recalculation on read |
| `internal/ledger/payroll_wages.go` wage journal | stored `gross_cents` | **cash = net_pay_cents + employee_deductions_cents** | net-pay-only is cash but not reportable; bases-only is neither; this reconstructs both old and new runs |
| `internal/ledger/payroll_recurring.go` compensation base | excluded both | unchanged | vacation/percent base |
| `internal/ledger/payroll_accrual_settlements.go` | excludes `NetPayOnly` and `BasesOnly` from takes | unchanged | a reimbursement or benefit never draws leave |

### Stored runs

A pre-fix run stores gross including net-pay-only. Posting and voiding use the stored `net_pay_cents` and `employee_deductions_cents`, so the journal is exact and balanced; `assertPayrollYTD` recomputes the same stored totals and accepts the later run. The journal debits the reimbursement's own expense account and leaves the rest in wages.

### Tests

- `internal/ledger/payroll_parity_test.go` — `TestPayrollReportableGrossAndCashJournal`: 100,000 salary + 4,000 vacation, 15,000 net-only reimbursement, 7,000 bases-only benefit, 5,200 union deduction. Gross **104,000**, net **113,800**, tax input gross **119,000**, taxable **111,000**. Posting debits 6200 **104,000**, 6250 **15,000**; credits 2440 **113,800**, 2470 **5,200**. Staff pay stub and payroll register show **104,000 / 113,800**; void returns every account to zero.
- `internal/ledger/payroll_parity_test.go` — `TestLegacyStoredGrossStillPostsAndYTDChecksAcceptIt`: rewrites a calculated line/run gross to the old 115,000 (net-only included), posts it, checks 6200/6250/2440, calculates and posts a second run (YTD fingerprint accepts the stored legacy row), voids both and checks every account is zero.
- `internal/web/postingtest/payroll_review_wages_test.go` — `TestPayRunListAndDetailReportGrossWithoutReimbursements`: the pay-run list and detail show gross **100,000** / net **115,000** for a salary plus 15,000 reimbursement.

Reverting the `NetPayOnly` exclusion, the `payrollWages` cash reconstruction, or the tax-input cash change fails these tests.

---

## F-04 — Financial health figures, ratios, windows, guards and formats

Compared with `app/Services/Reporting/FinancialMetrics.php` and `app/Services/Reporting/FinancialRatios.php`.

### Period figures (fiscal-year-to-date, posted GL only, company scoped)

| Key | Definition | Guard/format |
|---|---|---|
| `revenue` | income accounts, fiscal start → today | natural balance; whole-dollar display |
| `cogs` | `cost_of_goods_sold` subtype, same window | natural balance |
| `gross_profit` | revenue − cogs | |
| `operating_expense` | total expense − cogs | |
| `net_income` | revenue − total expense | |
| `cash` | bank + undeposited funds, as of today | |
| `ar` / `ap` | accounts receivable / payable, as of today | |
| `inventory` | inventory subtype, as of today | |
| `current_assets` | bank + undeposited funds + AR + inventory + current asset | fixed and other assets excluded |
| `current_liabilities` | AP + credit card + tax payable + current liability | long-term liabilities excluded |

All queries join `journal_entries` and `accounts` on the same company, require both header and line posted, and sum in the account's natural balance (debit-normal or credit-normal).

### Ratios

| Key | Formula | Window | Guard | Display |
|---|---|---|---|---|
| `current_ratio` | current assets / current liabilities | today | liabilities ≤ 0 → `—` | 2 decimals + `×`, thousands separated |
| `quick_ratio` | (current assets − inventory) / current liabilities | today | same | same |
| `gross_margin` | gross profit / revenue | FYTD | revenue ≤ 0 → `—` | whole percent, `-140%` |
| `net_margin` | net income / revenue | FYTD | revenue ≤ 0 → `—` | whole percent |
| `dso_days` | AR × days / revenue | FYTD days, min 1 | revenue ≤ 0 → `—` | rounded whole `day`/`days` |
| `dpo_days` | AP × days / (COGS, else operating expense) | FYTD days | basis ≤ 0 → `—` | rounded whole `day`/`days` |
| `cash_runway_months` | cash / average monthly net burn | trailing 3 months **including the current month** | empty series → `—`; net ≥ 0 → `Not burning cash`; never negative | one decimal + `month`/`months` |

`HasData` is revenue ≠ 0 or cash ≠ 0 or current assets ≠ 0 or current liabilities ≠ 0, exactly the Laravel view guard.

### What changed

- `internal/insights/service.go`: `financialHealth` uses subtype sets for cash/AR/AP/inventory/current assets/current liabilities instead of "all assets except fixed" and "all liabilities"; computes COGS, gross profit and operating expense; adds quick ratio and DPO; computes the three-month series including the current month and runway from **net** burn; implements the `—`, `Not burning cash` and plural guards; formats percentages, multiples, days and months like `FinancialRatios`.
- `internal/insights/detectors.go`: the shared cumulative subtype/type helpers stay natural-balance and now join company on both the header and the account; the revenue-month detector's cumulative windows use the same helper.

### Tests

`internal/insights/financial_health_test.go`
- `TestFinancialHealthUsesNaturalGLBalancesAndNetBurn`: current ratio **7.30×**, quick **6.50×**, margins **60% / -140%**, DSO **30 days**, DPO **150 days**, runway **25.7 months**; fixed assets and long-term debt excluded; cross-company line/header/account rows ignored; monthly series is Sep +500.00, Oct −500.00, Nov −3,500.00; empty company shows `—` and `Not burning cash`.
- `TestFinancialHealthUsesOnlyCurrentSubtypesAndFallsBackForDPO`: bank + undeposited + current asset + AR + inventory are current; fixed/other are not; AP + card + tax + current liability are current; long-term debt is not; ratio **1.40×**, quick **0.90×**, DPO falls back to operating expense and shows **181 days**.

Reverting any subtype set, the current-month series, the net-burn runway, the guards or the display formatting fails these tests.

---

## F-05 — Unattributed AR assign-to-customer

Laravel `⚡unattributed-ar.blade.php` lists posted, non-voided AR control lines with a null contact, offers search, select-all/clear and a selected total, validates that the chosen contact is a customer of the company, and updates `journal_lines.contact_id` only for selected lines on this company's AR accounts where the contact is null. Amounts are untouched.

### What changed

- `internal/ledger/report_actions.go` — `AssignUnattributedAR`: Reports-section staff authorization before any lookup; 1–500 positive line ids; target must be a live customer of the same company; one UPDATE scoped by company, line `is_posted`, posted/non-voided header, AR subtype and `contact = ''`; returns rows affected. Cross-company line ids, accounts or headers change nothing.
- `internal/web/report_actions.go` — `GET /reports/unattributed-ar/customers` (active customers of the company, 25, search) and `POST /reports/unattributed-ar/assign`.
- `web/src/views/ReportViewer.vue` — checkboxes, Select all/Clear selection, selected total, customer search and “Assign to customer”; refreshes the report after the update.
- `internal/ledger/payroll_wages.go` is unrelated; no change.

### Test

`internal/web/postingtest/report_actions_test.go` — `TestUnattributedARAssignmentScope`: posts with Accounting-only is 403, anonymous is 401, a Reports member succeeds; a vendor or foreign customer is 400; only the one eligible 500.00 line changes; retry updates 0; the report total goes 500.00 → 0; every other line (draft, voided, non-AR, already assigned, foreign account/header, mismatched line/header posted state) is byte-for-byte unchanged. `internal/ledger/report_actions_test.go` — `TestReportActionsAuthorizeBeforeLookingUpData` covers missing section, foreign company, API key and AI app (audience forbidden).

---

## F-06 — Recognize deferred contribution

Laravel `⚡statement-of-operations.blade.php` shows the action only when `$company->usesDeferralMethod()`: a non-profit/club/charity whose contribution method is not `restricted_fund`. `RecognizeDeferredContribution` requires a positive amount, resolves a liability and an income account **of this company** (type checked), refuses more than the liability balance as of the recognition date, and posts a balanced Dr liability / Cr revenue entry through the normal journal poster, so period-lock and backdated-entry warnings apply. There is no period-lock override on this action.

### What changed

- `internal/ledger/report_actions.go` — `CanRecognizeDeferredContribution` mirrors `usesDeferralMethod` (including a null method = deferral). `RecognizeDeferredContribution`: Reports-section staff authorization; company/type checks on both accounts; balance query scoped by company and account with posted lines up to the date; positive amount and 255-character memo; creates a draft and posts it with the normal `handlePost` guards; idempotent per actor/company/operation/key; retries the whole transaction on a busy/unique race so a double submit returns the same result.
- `internal/web/report_actions.go` — `GET`/`POST /reports/statement-of-operations/recognize-deferred`; the GET returns active liability and income options, the company-local date and `warn_date`; usage denied for non-deferral companies. `POST` returns 409 for the backdated warning until the user confirms.
- `internal/reporting/catalog.go` — `ViewDefinition.RecognizeDeferred` so the Vue page only offers the button where Laravel does.
- `web/src/views/ReportViewer.vue` / `web/src/reports/staff.ts` — modal with liability, revenue, amount, date, memo and the warning confirmation; the request key is reused for an unchanged payload.

### Tests

`internal/web/postingtest/report_actions_test.go` — `TestDeferredContributionRecognizesOnceAndUsesPostingGuards`: non-deferral and restricted-fund companies are 403; Reports-only succeeds where Accounting-only is 403 and anonymous is 401; options exclude foreign and inactive-type accounts; 0, above-balance and wrong/foreign account ids are 400; a locked date is 423; an unconfirmed warning is 409; two concurrent identical submits both return 200 and identical bodies; the same key with a different memo is 409; exactly one posted two-line entry exists (DR liability 400.00 / CR revenue 400.00). `internal/ledger/report_actions_test.go` covers the service authorization and machine-principal rejection.

---

## F-07 — PDF/CSV/XLSX export on report pages

Laravel's page-level `exportPdf()` actions are separate from the 12-report package/email allowlist. The Go `Printable()` list is exactly that package allowlist and stays unchanged; `PagePrintable()` is the page-level list. The 27 US page exports are:

| Report page | Laravel exports | Go before | Go now |
|---|---|---|---|
| Account List | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| AP Aging | PDF/XLSX | CSV/XLSX | + PDF |
| AR Aging | PDF/XLSX | CSV/XLSX | + PDF |
| Balance Sheet | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Cash Flow | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Cash on Hand | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Contact Statement | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Customer Contact List | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Form 1099 | PDF/CSV/XLSX | CSV/XLSX | + PDF, `1099-summary-YYYY.pdf` |
| Income Statement | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Membership Roster | PDF/XLSX | CSV/XLSX | + PDF |
| Open Bills | PDF/XLSX | CSV/XLSX | + PDF |
| Open Invoices | PDF/XLSX | CSV/XLSX | + PDF |
| Purchases by Item | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Purchases by Vendor | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Sales by Customer | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Sales by Item | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Sales by Rep | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Sales Tax | PDF/CSV/XLSX (plus drill CSV) | CSV/XLSX | + page PDF and tax-detail PDF |
| Statement of Changes in Net Assets | PDF/CSV | CSV/XLSX | + PDF |
| Statement of Financial Position | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Statement of Operations | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Transactions | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Trial Balance | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Vendor Activity | PDF/CSV/XLSX | CSV/XLSX | + PDF |
| Vendor Contact List | PDF/CSV/XLSX | PDF/CSV/XLSX | same |
| Payroll Register | PDF/CSV/XLSX | CSV/XLSX (Payroll route) | + PDF, `payroll-register-from-to.pdf` |

Pages with no Laravel PDF (Profit Insights, budgets, donation/grants reports, inventory reports, management, memorized, audit log, unattributed AR, purchase orders, the detail and sections pages) stay PDF-less; the generic viewer's CSV/XLSX remains a superset where Laravel has no export.

### What changed

- `internal/reporting/print.go` — `PagePrintable` with the 27 page keys; `printPeriod` renders the 1099 year.
- `internal/reporting/catalog.go` — `DescribeView.Printable` uses `PagePrintable`; package/email code keeps `Printable`.
- `internal/web/report_print.go` — authorizes with `reporting.SectionFor(key)` (Payroll register uses Payroll, everything else Reports), accepts `PagePrintable`, names the register, 1099 and sales-tax detail PDFs as Laravel does, and safely builds the sales-tax drill PDF.
- `web/src/views/ReportPrintView.vue` — offers Download PDF as well as Open PDF.

### Test

`internal/web/postingtest/report_export_test.go` — `TestPagePDFsAndPackageAllowlist`: loops every `StaffBuilders` key and asserts page PDF eligibility against the 27 and package eligibility against the 12; requests all 26 report PDFs plus the register and checks `%PDF` and filenames; 403 for Reports-only on the register, 200 for Payroll, 404 for another company. `internal/web/postingtest/report_actions_test.go` covers the Sales Tax detail PDF and its foreign-agency 404.

---

## F-08 — all five pay-run statuses in the list filter

Laravel's index renders every `PayRunStatus::cases()`: draft, calculated, posted, paid, void. The Go API already accepted every status; only the Vue `<select>` was missing Calculated and Paid.

### What changed

- `web/src/views/PayRunsView.vue`: added `calculated` and `paid` options using the existing `payrollStatusCalculated` / `payrollStatusPaid` translations.
- `web/src/views/PayRunsView.test.ts`: asserts the full option order and that each of Calculated and Paid reaches `listPayRuns`.

### Test

`web/src/views/PayRunsView.test.ts` — the status-filter test fails if either option is removed. The server filter is covered by `internal/web/postingtest/parity_rows_payroll_test.go` (`web.pay-runs.index`).

---

## Review corrections

No code changed in review. Deliberate breaks run by the reviewer: each rule below is enforced twice, so breaking one copy changes nothing and the tests fail only when both are broken.

- Unattributed A/R assignment: the line, the account and the journal entry must each belong to the company. With all three company filters removed, `TestUnattributedARAssignmentScope` fails.
- Taxable pay: a line added to net pay only is never taxable, in `recurringPayrollEarnings` and again in `payrollEarningsTotals`. With both removed, `TestPayrollReportableGrossAndCashJournal` fails.
- Report PDFs: an unknown report is refused by the printable list and again by `engine.Available`. Removing the printable list check fails `TestStaffReportPrintUsesFiltersAndLiveAccess`; removing only `engine.Available` changes nothing.
