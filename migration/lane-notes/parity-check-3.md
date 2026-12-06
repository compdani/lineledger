# Parity check 3 — staff payroll, time, employee portal, reports, documents, dashboard

**Reviewer:** parity review sub-agent
**Worktree:** `/Users/dani/.t3/worktrees/lineledger/t3-5a42ee8d-ec3c924fc80cc035`
**Commit under review:** `ffa45c366383baee6556010155a42c2f3a185616` (`feat(pocketbase): payroll forms field by field, contacts created from forms, wage snapshots`)
**Date:** 2026-11-29
**Mode:** review only. One file was written, this report. No source, test, migration, manifest, commit, push, stash or reset was made in the worktree.

## Scope and method

I read the Laravel page/controller/action/service/model first, then the Go service, handler and Vue screen that answers it, and followed the calls into the ledger, reporting, documents and insights packages. I treated the manifest notes and existing tests only as claims to disprove. I also copied the repository outside the worktree (`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/ll-parity-copy`) and wrote throwaway probes there for four of the findings; the worktree was not touched.

The probes were run with:

- `go test ./internal/ledger -run 'TestZZParityReimbursementGross|TestZZParitySalariedPulledLeavePay' -count=1 -v`
- `go test ./internal/web/postingtest -run TestZZParitySalesReceiptClassFilter -count=1 -v`
- `go test ./internal/insights -run TestZZParityHealthCurrentRatio -count=1 -v`

The probe files and outputs live only in that copy. Their observed output is quoted in each finding.

## Result

8 findings: **3 High**, **4 Medium**, **1 Minor**. No security finding was confirmed in the area I checked. The most serious are two payroll over/understatements (salaried pulled leave paid twice; gross includes reimbursements) and a revenue report that drops every pay-now sales receipt whenever a class, location or fund filter is used.

## Findings, ordered by severity

### F-01 — High — Salaried employee's pulled paid leave and pulled stat holiday are paid a second time

**Expected (Laravel).** `app/Services/Payroll/CalculatePayRun.php:174-201`: a manual earning whose code matches an active time-off policy is priced only when the policy is paid **and** the employee is hourly **or** the row was operator-entered. A pulled row (`source = time_entries`) for a salaried/commission employee gets `amount_cents = 0`; the row only carries hours so the balance is drawn down. `CalculatePayRun.php:206-226` does the same for a pulled `stat_holiday` for a non-hourly employee: zero cash, only hours.

**Actual (Go).** `internal/ledger/payroll_earnings.go:101-108` recognises the policy and sets a `reimbursement` flag from `paid`, then `:144-179` prices every hours row at the employee's effective rate. The only zeroing is `:176-177` for an **unpaid** policy. `input.Source` is never consulted, and there is no non-hourly check. `internal/ledger/payroll.go:902-932` feeds those amounts straight into `gross`, tax, net and the stored `gross_cents`.

**Worked example.** Annual salary 2,600,000c (biweekly 1,000.00), one approved 8-hour `vacation` time entry pulled into the run. Effective salary rate is 1,250c/h, so the leave row is 10,000c.

- Laravel: gross 100,000c = **1,000.00**, net 1,000.00, leave draws 8h.
- Go: gross 110,000c = **1,100.00**, net 1,100.00, leave draws 8h and pays 100.00 again.

Probe output (copy only):

```
gross=110000 net=110000 manual=[{... Code:vacation ... Hours:8.00 AmountCents:10000 Source:time_entries}]
want 100000: a salaried employee's base pay already covers pulled leave
```

The same path prices a pulled `stat_holiday` for salary, so a pulled holiday is also paid on top of salary. This is real cash overpayment, and it propagates to the register, pay stub, portal YTD and the run totals.

**Confidence:** high; runtime-proven.

**Rows affected:** `web.pay-runs.create`, `.edit`, `.show`; `web.time-entries.index` (approve then pull); `web.employee-portal.time-off`; `web.payroll.reports.register`; `web.payroll.pay-stub.preview`; `web.employee-portal.dashboard`; `web.employee-portal.pay-stub.pdf`; `export.document-pay-stub-pdf`.

---

### F-02 — High — Class/location/fund filters drop every pay-now sales receipt from Sales by Customer, Sales by Item and Profit Insights

**Expected (Laravel).** `app/Services/Reporting/SalesPurchaseReportBuilder.php:42-53` adds `sales_receipts`/`sales_receipt_lines` to the invoice aggregate for the contact and item groupings. `:212-220` applies the same `line.class_id` / `line.location_id` filters to both invoice and sales-receipt lines. `⚡profit-insights.blade.php:125-132` calls the same `salesByDimension()` for customer movers.

**Actual (Go).** `internal/reporting/sales.go:112-117` explicitly skips `payNowSales` whenever `p.Class`, `p.Location` or `p.Fund` is non-zero:

```go
if source == payNowSales && (p.Class != 0 || p.Location != 0 || p.Fund != 0) {
    continue
}
```

`internal/reporting/sales.go:97-99` includes the same source when no dimension is set. The line collections do carry the dimensions (`migrations/1795700210_reporting_dimensions.go:31,53` lists `sales_receipt_lines` for class/location and fund). The Vue filter bar exposes these parameters (`web/src/reports/filters.ts:35-37`), so a normal user can hit it.

**Worked example.** One posted invoice for 100.00 and one posted sales receipt for 50.00, both on the same customer and both lines in class 1:

- Laravel `GET /reports/sales-by-customer?start=2025-01-01&end=2025-12-31&class=1` returns 150.00.
- Go returns 100.00.

Probe output (copy only):

```
rows=[map[amount_cents:10000 key:1 label:Parity Customer qty:1]] totals=map[amount_cents:10000 qty:1]
class-filtered sales total = 10000, want 15000
```

The same omission affects Sales by Item and the Profit Insights customer/vendor movers (the vendor side does not have pay-now receipts, so the customer side is the visible loss). The underlying query is otherwise correct; only the dimension branch drops the receipts.

**Confidence:** high; runtime-proven.

**Rows affected:** `web.reports.sales-by-customer`, `web.reports.sales-by-item`, `web.reports.profit-insights`.

---

### F-03 — High — Payroll gross includes net-pay-only reimbursement earnings

**Expected (Laravel).** `app/Models/PayRunLine.php:288-300`: reportable gross rejects both `add_to_net_pay_only` and `add_to_bases_only`; net uses cash earnings, so a reimbursement is paid in net but not gross. `app/Services/Payroll/CalculatePayRun.php:247-255` uses the same rule for the vacation/percentage base.

**Actual (Go).** `internal/ledger/payroll_earnings.go:184-194` only excludes `BasesOnly`:

```go
if !line.BasesOnly {
    gross += int64(line.AmountCents)
}
```

`NetPayOnly` is ignored when computing `gross` (though `payrollCompensationBase` does exclude it for vacation). `internal/ledger/payroll.go:932` stores that gross, and `:950` nets the reimbursement correctly. The stored `gross_cents` is what the pay-run list, register, pay stub and employee-portal year-to-date display.

**Worked example.** Salary 1,000.00 plus a recurring `expense_advance` (reimbursement) of 150.00 in the period, no deductions:

- Laravel: gross 1,000.00, net 1,150.00.
- Go: gross **1,150.00**, net 1,150.00.

Probe output (copy only):

```
gross=115000 net=115000 regular=100000 recurring=[{Code:reimbursement ... AmountCents:15000 NetPayOnly:true}]
want 100000
```

This is not a ledger imbalance: the cash paid is right. It is a wrong reported gross on every gross-derived screen, and it makes a reimbursement look like employment income.

**Confidence:** high; runtime-proven.

**Rows affected:** `web.pay-runs.index`, `web.pay-runs.show`, `web.payroll.reports.register`, `web.payroll.pay-stub.preview`, `web.employee-portal.dashboard`, `web.employee-portal.pay-stub.pdf`, `export.document-pay-stub-pdf`; also `feature.payroll`.

---

### F-04 — Medium — Insights "Financial health" uses all assets/liabilities for the current ratio and a different runway definition

**Expected (Laravel).** `app/Services/Reporting/FinancialMetrics.php:41-55` defines current assets as bank, AR, undeposited funds, inventory and current asset only, and current liabilities as AP, credit card, tax payable and current liability only. `FinancialRatios.php:66-72` divides those. `FinancialMetrics.php:115-135` builds the three-month series including the current month, and `FinancialRatios.php:140-150` divides cash by the average monthly **net** (income − expense), returning "Not burning cash" when net is non-negative.

**Actual (Go).** `internal/insights/service.go:369-376` computes current assets as **all asset accounts except `fixed_asset`**, and current liabilities as **all liability accounts**, including long-term debt and other assets. `:400-414` computes runway from the average **expense** of the three months *before* the current month (the loop starts at `monthStart - 1 day`), never subtracts income, and never returns "not burning cash".

**Worked example (ratio).** Bank 20,000; long-term investment 10,000; AP 5,000; long-term note 25,000.

- Laravel: current assets 20,000, current liabilities 5,000, ratio **4.00**.
- Go: current assets 30,000, current liabilities 30,000, ratio **1.00**.

Probe output (copy only):

```
current_assets=3000000 current_liabilities=3000000 current_ratio=1
current ratio = 1, want 4.0
```

**Worked example (runway).** Cash 30,000; November expenses 3,000; no prior months and no revenue. Laravel's three-month average net is -1,000, so runway = 30 months. Go averages August–October (all zero), so `monthlyExpense == 0` and runway displays **0.0**. With any long-term debt the current ratio can be arbitrarily wrong.

**Confidence:** high on the ratio (runtime-proven); high on the runway (source-read; the loop clearly skips the current month and uses expense only).

**Row affected:** `web.insights.index` (the Financial health panel; the same view is linked from the dashboard).

---

### F-05 — Medium — Unattributed AR has no assign-to-customer action

**Expected (Laravel).** `resources/views/pages/reports/⚡unattributed-ar.blade.php:187-213` validates that the selected contact is a customer of this company, then updates `journal_lines.contact_id` only for selected lines on this company's AR accounts where the contact is null; `:288` is the visible "Assign to customer" button. The page also offers select-all/clear-selection and a selected total.

**Actual (Go).** `internal/reporting/receivables.go:520-562` is a read-only builder: it returns lines, totals and a drill to the journal entry. `internal/web/report_view.go` exposes only view/definition/export for report keys; there is no `unattributed-ar` mutation route, and the Vue `ReportViewer` has no selection or assignment UI. A repository search for `unattributed` outside the reporting builder and docs finds nothing.

**Worked example.** A posted 500.00 AR control line has an empty contact. In Laravel the owner selects it, picks "Acme Customer", and the line is attributed; the AR aging and customer statement then include it. In Go the line can only be viewed/drilled; the user must open and re-save a posted journal entry (or cannot, if posted entries are immutable), and the report never clears.

**Confidence:** high source inspection; no runtime probe.

**Row affected:** `web.reports.unattributed-ar`.

---

### F-06 — Medium — Statement of Operations has no "Recognize deferred contribution" action

**Expected (Laravel).** `resources/views/pages/reports/⚡statement-of-operations.blade.php:102-132` opens a modal and calls `RecognizeDeferredContribution`. `app/Actions/Accounting/RecognizeDeferredContribution.php:30-60` requires a positive amount, resolves a liability account of type Liability and an income account of type Income for the company, refuses an amount above the liability's balance as of the date, and posts a balanced journal entry (Dr deferred liability / Cr revenue) through the normal poster and period lock.

**Actual (Go).** `internal/reporting/staff.go:21` registers `reports.statement-of-operations` as a read-only builder (`StatementOfOperations`), and the Vue route is the generic `ReportViewer`. There is no `RecognizeDeferred`/`recognize-deferred` route, action or UI anywhere in `internal` or `web/src` (search for `recogniz` finds only the grant-specific recognition path in `web/src/nonprofit/api.ts`, which posts against a grant, not arbitrary liability/revenue accounts).

**Worked example.** A $1,000 deferred-liability balance; the accountant wants to recognize $400 as revenue. Laravel posts Dr 2500 Deferred Revenue 400 / Cr 4100 Revenue 400 (and refuses 1,200). Go can only print the statement; the user must create a manual journal entry and cannot use the report's type/balance checks.

**Confidence:** high source inspection.

**Row affected:** `web.reports.statement-of-operations`.

---

### F-07 — Medium — Page-level PDF export is missing for 15 in-scope reports

**Expected (Laravel).** The report pages each have an `exportPdf()` action: Sales by Customer (`⚡sales-by-customer.blade.php:159`), Sales by Item (`:142`), Purchases by Vendor (`⚡purchases-by-vendor.blade.php:159`), Purchases by Item (`⚡purchases-by-item.blade.php`), Open Invoices (`⚡open-invoices.blade.php:235`), Open Bills (`⚡open-bills.blade.php:232`), Sales Tax (`⚡sales-tax.blade.php:167`), 1099 (`⚡form-1099.blade.php:97`), Contact Statement (`⚡contact-statement.blade.php:155`), Vendor Activity (`⚡vendor-activity.blade.php:174`), Statement of Operations (`:365`), Statement of Financial Position (`⚡statement-of-financial-position.blade.php`), Statement of Changes in Net Assets (`⚡statement-of-changes-in-net-assets.blade.php`), Sales by Rep (`⚡sales-by-rep.blade.php`), and Payroll Register (`⚡register.blade.php:93`).

**Actual (Go).** `internal/reporting/print.go:18-27` only allows 12 keys; `internal/reporting/catalog.go:68` turns that into `Printable`, and `web/src/views/ReportViewer.vue:230-234` only renders "Print PDF" when `definition.printable` is true. The generic report viewer therefore offers CSV/XLSX but no PDF for every key outside the allowlist. The allowlist is correct for Laravel's **RenderableReports** (the package/scheduled-email subset), but it is also being used as the page-level print list, which Laravel did not do.

**Worked example.** Sales by Customer for 2025: Laravel's "Download → PDF" returns `sales-by-customer-2025-01-01-2025-12-31.pdf`; Go has only "Export CSV" and "Export XLSX" and no PDF link or route. Payroll Register is the same: Laravel `exportPdf()`; Go's `Printable("payroll.reports.register")` is false. The effect is 15 page rows; a user cannot produce the PDF from the web app.

**Confidence:** high source inspection (allowlist, catalog projection and Vue conditional all read).

**Rows affected:** `web.reports.sales-by-customer`, `web.reports.sales-by-item`, `web.reports.purchases-by-vendor`, `web.reports.purchases-by-item`, `web.reports.open-invoices`, `web.reports.open-bills`, `web.reports.sales-tax`, `web.reports.form-1099`, `web.reports.contact-statement`, `web.reports.vendor-activity`, `web.reports.statement-of-operations`, `web.reports.statement-of-financial-position`, `web.reports.statement-of-changes-in-net-assets`, `web.reports.sales-by-rep`, `web.payroll.reports.register`, plus `web.reports.print` and `export.report-pdf` as the shared mechanism.

---

### F-08 — Minor — Pay run list cannot filter Calculated or Paid

**Expected (Laravel).** `resources/views/pages/payroll/pay-runs/⚡index.blade.php:68-73` renders an option for every `PayRunStatus::cases()` value: draft, calculated, posted, paid, void.

**Actual (Go/Vue).** `web/src/views/PayRunsView.vue:860-862` renders only `draft`, `posted`, `voided`. The API (`internal/web/payroll.go:211-215`) accepts any status, so only the UI is missing the options. A user who recalculates a run cannot filter to "Calculated", and a fully paid run cannot be filtered to "Paid".

**Worked example.** After "Recalculate", the run is Calculated; the status filter has no "Calculated" choice, so the user sees it only in the unfiltered list.

**Confidence:** high source inspection.

**Row affected:** `web.pay-runs.index`.

---

## Checks that did not become findings

I tried to disprove these and am recording them so the coverage is clear:

- **Payroll register "total deductions" including tax.** Go stores tax in `employee_deductions_cents`, unlike Laravel's voluntary-only register column, but the default US engine is `payroll.NoWithholding` (`internal/payroll/engine.go`), so tax withheld is always zero in this port. With the shipped engine the figures agree; a future tax engine would make this wrong, but that is outside this review's US tax-engine scope.
- **Audit log owner gate.** Although `report_view.go` authorizes only the Reports section, `reporting.visibleReport()` (`internal/reporting/catalog.go:121-122`) requires `RoleOwner` for `reports.audit-log`, and the engine calls it before running or preparing the report. Not a finding.
- **1099 foreign-currency cheques.** Laravel sums `home_amount_cents` for cheques; Go sums `amount_cents`. Go's cheque schema has no currency/`home_amount_cents` fields, so a Go cheque cannot be foreign-currency and the 1099 figure is the home amount. No divergence in this port.
- **Document-folder download permissions.** `internal/web/attachments.go:463-522` checks the owning document type, folder creator/viewer list and Documents section before download; the generic `attachments/download` route is not a bypass.
- **Dollar-unit time-off projection.** Both Laravel's `TimeOffBalanceProjection` and Go's staff projection read the hours column for dollar policies; Go is not less correct than the spec here.
- **Payroll register PDF via `Printable`.** The missing page-level PDF is real, but the 12-key list is exactly Laravel's package/email allowlist, so I did not call package scheduling a regression.

## Coverage

Status meanings: **checked** = I read the Laravel page/action/service and the Go/Vue counterpart and either confirmed the main behaviour or recorded a finding; **partial** = I read one side or only the high-risk part; **not checked** = not reviewed in this pass; **retired** = manifest says retired and the brief excludes it.

### Web rows in the area

| Manifest row | Status | Findings |
|---|---|---|
| `web.dashboard` | checked | 0 |
| `web.insights.index` | checked | F-04 |
| `web.attachments.download` | checked | 0 |
| `web.budgets.create` | not checked | 0 |
| `web.budgets.edit` | not checked | 0 |
| `web.budgets.index` | not checked | 0 |
| `web.documents.attached-index` | partial | 0 |
| `web.documents.index` | partial | 0 |
| `web.documents.show` | partial | 0 |
| `web.employee-portal.dashboard` | checked | F-01, F-03 |
| `web.employee-portal.edit-info` | partial | 0 |
| `web.employee-portal.login` | partial | 0 |
| `web.employee-portal.login.consume` | partial | 0 |
| `web.employee-portal.logout` | partial | 0 |
| `web.employee-portal.pay-stub.pdf` | checked | F-01, F-03 |
| `web.employee-portal.rl1.pdf` | retired (not in scope) | 0 |
| `web.employee-portal.t4.pdf` | retired (not in scope) | 0 |
| `web.employee-portal.time` | checked | 0 |
| `web.employee-portal.time-off` | checked | F-01 |
| `web.employees.index` | partial | 0 |
| `web.inbound-email.ingest` | partial | 0 |
| `web.inbox.index` | partial | 0 |
| `web.inbox.show` | partial | 0 |
| `web.inbox-email.edit` | not checked | 0 |
| `web.pay-runs.create` | checked | F-01 |
| `web.pay-runs.edit` | checked | F-01 |
| `web.pay-runs.index` | checked | F-03, F-08 |
| `web.pay-runs.show` | checked | F-01, F-03 |
| `web.payroll.employees.index` | partial | 0 |
| `web.payroll.employees.setup` | checked | 0 |
| `web.payroll.index` | checked | 0 |
| `web.payroll.pay-stub.preview` | checked | F-01, F-03 |
| `web.payroll.reports.pd7a` | retired (not in scope) | 0 |
| `web.payroll.reports.register` | checked | F-01, F-03, F-07 |
| `web.payroll.reports.remittances` | retired (not in scope) | 0 |
| `web.payroll.reports.revenu-quebec` | retired (not in scope) | 0 |
| `web.payroll.reports.rl1` | retired (not in scope) | 0 |
| `web.payroll.reports.roe` | retired (not in scope) | 0 |
| `web.payroll.reports.t4` | retired (not in scope) | 0 |
| `web.payroll.reports.t4a` | retired (not in scope) | 0 |
| `web.payroll.reports.verification` | retired (not in scope) | 0 |
| `web.payroll.reports.workers-comp` | retired (not in scope) | 0 |
| `web.payroll.staff-calendar` | not checked | 0 |
| `web.payroll-cheques.print` | checked | 0 |
| `web.payroll-schedules.index` | checked | 0 |
| `web.reimbursements.create` | not checked | 0 |
| `web.reimbursements.edit` | not checked | 0 |
| `web.reimbursements.index` | partial | 0 |
| `web.reimbursements.print` | not checked | 0 |
| `web.reimbursements.show` | not checked | 0 |
| `web.reports.account-list` | checked | 0 |
| `web.reports.ap-aging` | checked | 0 |
| `web.reports.ar-aging` | checked | 0 |
| `web.reports.audit-log` | checked | 0 |
| `web.reports.balance-sheet` | checked | 0 |
| `web.reports.balance-sheet.sections` | partial | 0 |
| `web.reports.budget-overview` | not checked | 0 |
| `web.reports.budget-vs-actual` | not checked | 0 |
| `web.reports.budget-vs-actual-by-month` | not checked | 0 |
| `web.reports.cash-flow` | checked | 0 |
| `web.reports.cash-flow-forecast` | partial | 0 |
| `web.reports.cash-flow.sections` | partial | 0 |
| `web.reports.cash-on-hand` | checked | 0 |
| `web.reports.contact-statement` | checked | F-07 |
| `web.reports.customer-contact-list` | checked | 0 |
| `web.reports.donations-by-donor` | not checked | 0 |
| `web.reports.donations-by-fund` | not checked | 0 |
| `web.reports.form-1099` | checked | F-07 |
| `web.reports.general-ledger` | checked | 0 |
| `web.reports.gifi` | retired (not in scope) | 0 |
| `web.reports.grants-summary` | not checked | 0 |
| `web.reports.income-statement` | checked | 0 |
| `web.reports.income-statement.sections` | partial | 0 |
| `web.reports.index` | checked | 0 |
| `web.reports.inventory-stock-status` | not checked | 0 |
| `web.reports.inventory-valuation` | not checked | 0 |
| `web.reports.management` | partial | 0 |
| `web.reports.membership-revenue-by-level` | not checked | 0 |
| `web.reports.membership-roster` | not checked | 0 |
| `web.reports.memorized` | partial | 0 |
| `web.reports.open-bills` | checked | F-07 |
| `web.reports.open-invoices` | checked | F-07 |
| `web.reports.open-purchase-orders` | partial | 0 |
| `web.reports.print` | checked | F-07 |
| `web.reports.profit-insights` | checked | F-02 |
| `web.reports.purchases-by-item` | checked | F-07 |
| `web.reports.purchases-by-vendor` | checked | F-07 |
| `web.reports.sales-by-customer` | checked | F-02, F-07 |
| `web.reports.sales-by-customer-detail` | checked | 0 |
| `web.reports.sales-by-item` | checked | F-02, F-07 |
| `web.reports.sales-by-rep` | checked | F-07 |
| `web.reports.sales-by-rep-detail` | partial | 0 |
| `web.reports.sales-tax` | checked | F-07 |
| `web.reports.statement-of-changes-in-net-assets` | partial | F-07 |
| `web.reports.statement-of-financial-position` | checked | F-07 |
| `web.reports.statement-of-operations` | checked | F-06, F-07 |
| `web.reports.statutory-accounts` | retired (not in scope) | 0 |
| `web.reports.statutory-accounts.pdf` | retired (not in scope) | 0 |
| `web.reports.t2125` | retired (not in scope) | 0 |
| `web.reports.t3010` | retired (not in scope) | 0 |
| `web.reports.t5013` | retired (not in scope) | 0 |
| `web.reports.transactions` | checked | 0 |
| `web.reports.trial-balance` | partial | 0 |
| `web.reports.unattributed-ar` | checked | F-05 |
| `web.reports.vat-return` | retired (not in scope) | 0 |
| `web.reports.vendor-activity` | partial | F-07 |
| `web.reports.vendor-contact-list` | checked | 0 |
| `web.settings.payroll` | checked | 0 |
| `web.tax-returns.create` | not checked | 0 |
| `web.tax-returns.edit` | not checked | 0 |
| `web.tax-returns.index` | not checked | 0 |
| `web.tax-returns.payments.create` | not checked | 0 |
| `web.tax-returns.payments.show` | not checked | 0 |
| `web.tax-returns.show` | not checked | 0 |
| `web.time-entries.index` | checked | F-01 |
| `web.time-off-policies.index` | checked | 0 |
| `web.time-off-requests.index` | checked | 0 |

### API, feature, job and export rows in the area

| Manifest row | Status | Findings |
|---|---|---|
| `api.v1.employees.index` | not checked | 0 |
| `api.v1.employees.show` | not checked | 0 |
| `api.v1.employees.store` | not checked | 0 |
| `api.v1.employees.update` | not checked | 0 |
| `api.v1.employees.destroy` | not checked | 0 |
| `feature.payroll` | partial | F-01, F-02, F-03 |
| `feature.reporting-exports` | checked | F-02, F-07 |
| `feature.documents-inbox` | partial | 0 |
| `job.command.insights.generate` | not checked | 0 |
| `job.command.payroll.accrue-time-off` | checked | 0 |
| `job.command.payroll.backfill-accounts` | partial | 0 |
| `job.command.reports.send-scheduled` | partial | 0 |
| `job.schedule.payroll.accrue-time-off` | checked | 0 |
| `job.schedule.insights.generate` | not checked | 0 |
| `job.schedule.reports.send-scheduled` | partial | 0 |
| `job.queued.generate-daily-insight-for-company` | not checked | 0 |
| `job.queued.send-scheduled-report-emails-for-company` | partial | 0 |
| `job.queued.process-inbox-item` | partial | 0 |
| `export.document-payroll-cheque-pdf` | checked | 0 |
| `export.document-pay-stub-pdf` | checked | F-01, F-03 |
| `export.report-pdf` | checked | F-07 |
| `export.report-xlsx` | checked | 0 |
| `export.report-csv` | checked | 0 |
| `export.employee-portal-pay-stub-pdf` | checked | F-01, F-03 |
| `export.management-package-pdf` | partial | 0 |
| `export.memorized-group-zip` | partial | 0 |
| `export.document-reimbursement-pdf` | not checked | 0 |

## What I did not check

- The full 66-report catalog arithmetic. I checked the report builders and formulas called out above, the shared statement/sales/purchases/aging/sales-tax/1099 paths, and the Vue report shell. I did not recompute every budget, donation, membership, inventory, tax-return or report-section variant with a hand-worked example.
- The complete report PDF/XLSX/CSV layout for every page; I checked the export mechanism and the missing-PDF set, not each report's column styling.
- The employee-portal password/login path in depth. I read the portal dashboard, PDF, time, time-off and edit-info paths and relied on the existing `employee-portal-password.md` lane for the password/OTP internals; I did not rerun its probes.
- The full documents/inbox/OCR/inbound-email flow. I read the attachment/folder access checks and the promotion wrappers, but did not exercise OCR classification, inbound HMAC, or every folder move/share edge.
- Payroll tax engines and statutory Canada/UK features (excluded by the brief): CPP/EI/QPP/QPIP, T4/RL-1/ROE, TD1, PD7A, workers' comp and Quebec remittances.
- Payroll `Adjust` statutory overrides on the pay-run screen, because they are all CPP/EI/tax fields and US tax engines are out of scope.
- The complete employee-profile validation matrix (SIN, TD1 defaults, banked-overtime province rules) beyond the generic fields and US-relevant rules.
- The reimbursements pages (`web.reimbursements.*`) beyond the list note; they are employee bills but use the shared bill print/posting path.
- Dashboard and insights visual widgets beyond the financial-health numbers and the daily-insight preference.

## Verification notes

- Worktree remained clean apart from this report; `git status --short` before writing showed no changes, and `git log -1` is `ffa45c36`.
- Probe copy: `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/ll-parity-copy`. Probe files: `internal/ledger/zz_parity_probe_test.go`, `internal/web/postingtest/zz_parity_probe_test.go`, `internal/insights/zz_parity_probe_test.go`.
- Probe failures quoted above are the expected failures proving the parity gap; they are not failures of the worktree.
