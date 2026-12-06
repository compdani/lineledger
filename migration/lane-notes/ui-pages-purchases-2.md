# Purchases, Inventory, and Payroll second pass

## Access changes

- The existing Vendors-only purchase-order detail returns `bills`, a list of same-company live vendor bills with public ID, number, date, total and status.
- The existing Vendors-only bill detail returns `applied_payments`, a list of same-company live vendor payments with public ID, number, date and applied cents. Voided payments are excluded.
- The Payroll-only overview read delivers active employee count, enrolled employee count and active schedule count. The same Payroll feature, platform and company membership checks apply.
- The bill-payment detail application projection now verifies the linked bill belongs to the authorized company. No role, membership, schema or ledger-write rule changed.

## Findings

| Finding and Blade source | Evidence |
| --- | --- |
| Typed vendor and payee, memo defaults, discarded tax overrides, reconcile and void, modal dismissal | The corresponding purchase, expense and payroll pages and their form/show Blade views. The new Vue tests exercise the page controls through their native events. A clean targeted run passed 92 tests. Removing each of the 24 previously surviving handler instances individually returned exit 1. The mutation log lists each handler. |
| Purchase-order related bills | `resources/views/pages/purchase-orders/⚡show.blade.php`. The detail response and view return and render the four Blade columns with a link. The receive workflow remains in place. `TestStaffPurchaseOrderReceiveConvertAndReport` and `PurchasingViews.test.ts` check the exact linked record and amount. |
| Bill detail payments | `resources/views/pages/bills/⚡show.blade.php`. The detail places Payments applied below line totals, followed by memo and attachments. `TestWebBillPaymentsShowRow` checks the exact payment ID, date, amount and exclusion after void. `BillsView.test.ts` checks the rendered payment link and amount. `TestPurchaseDetailRelationshipScopes` uses actual records in two companies, including inconsistent imported relationships, to prove both endpoints scope related rows. |
| The fixture's $888.88 bill payment | The original visual seed `visual-inspection/seed-api2.mjs` created `PAY-1` without an applications array. Read-only SQLite inspection found one matching posted payment and zero application records. The staff detail already returned stored applications in `internal/web/bill_payments.go:337` under Vendors. `TestWebBillPaymentsShowRow` and `BillPaymentsView.test.ts` now distinguish two payments of exactly 88888 cents, one applied and one unapplied. Payment edit now includes fully paid bills again and restores the payment’s own application to the editable balance. Void uses the Blade confirmation and shows action or lease failures inside the dialog. |
| Line forms | The Blade bill, purchase order, vendor credit, expense and reimbursement forms use inline tables and tab-to-add. The three vendor document editors now allow more description room with independent dimension widths. Expense dimension headers and cells now align with the body and total. The shared line-editor keyboard handler adds a row only for forward Tab from the final editable field on the last row. Tests exercise the keyboard behavior in all five editors and verify focus moves into the first field of the new row. |
| Payroll overview | `resources/views/pages/payroll/⚡index.blade.php`. The overview counts match Blade's separate active-employee, enrolled-employee and active-schedule scopes. `TestParityRowsPayroll/web.payroll.index` and `PayrollView.test.ts` check values and the server's Payroll authorization. |
| Time-entry audit placement | Already in the editor below the fields and before the action buttons in `web/src/views/TimeEntriesView.vue:373`, matching Blade `resources/views/pages/payroll/time-entries/⚡index.blade.php:556`. `PayrollTimeViews.test.ts` exercises the history and the modal cancellation. |
| Live filtering | The list Blade files debounce search. The second pass uses a shared debounce in bills, orders, credits, expenses, inventory and reimbursements. Expense payment method applies on change. The list tests assert the actual request after input without submitting. |
| Pay run detail | `resources/views/pages/payroll/pay-runs/⚡show.blade.php`. The detail puts the run number and status together above the pay date and period. The overview tiles display existing Go values. The edit and detail screens keep a single Pay runs back link. |

## Remaining differences

- Blade's overdue banked-time summary uses Canadian employment-province deadlines from `app/Services/Payroll/BankedTimeAging.php` and `app/Support/Payroll/BankedOvertimeRules.php`. The US port has banked-time accounting but no US deadline policy. A numeric overdue alert would require a US rule and a defined source for the cutoff.
- Blade's Adjust deductions modal changes Canadian calculated tax components and reruns payroll. The US-generic port accepts fixed/profile and recurring deductions and has no stored per-run withholding override or adjustment write API. The lane brief allows new response fields only. Continuing this feature requires a separately authorized US deduction contract and recalculation change.
- Inventory retains the Inventory-only valuation and the existing draft/offset-account posting workflow, as in the first pass. The standalone valuation report is in the Reports lane.
- The form tables use fixed responsive widths and retain an explicit Add line action alongside Tab. Blade's saved drag-to-resize widths still need a Vue-compatible version of the shared column-resize directive. The existing Alpine/Livewire directive sits outside the standalone Go frontend build. This pass keeps one implementation and leaves the shared UI component directory untouched.
- The document totals group subtotal, tax and total in the table footer. Combined tax is shown in the purchasing totals. Expense totals keep their existing per-tax breakdown.

## Deliberate breaks

The per-handler logs are under the lane output folder. All breaks were made after the targeted suite passed cleanly and were restored.

- The 24 first-pass survivors each returned test exit 1 on their own. The two purchase tax slots on Bills and Reimbursements were each broken separately.
- Second-pass Vue breaks cover tab-to-add on each editor, live search and the expense payment-method change, action-menu handlers, payment void open/cancel/confirm, related rows and the overview counts. They also cover reopening a fully paid bill row while editing a payment and applying a selected vendor's memo default.
- Go breaks cover omission of related and applied rows, voided payments remaining visible, the purchase-order company filter and the linked bill/payment company checks, active versus inactive schedules and the payroll enrollment count.

## Screenshots and verification

The [screenshot index](/Volumes/mini512/lineledger-worktree-patches/ui-pages-purchases-2/index.md) identifies each Blade view and lists 85 captures. The real server ran on loopback port 8157 against a SQLite backup of the invented fixture. The source fixture stayed read-only. The copy includes the original unapplied payment, a separate $888.88 payment applied to `BILL-/2`, and a draft bill received from a purchase order. The browser and server were stopped.

The final combined run checked 65 desktop states at each of 1440×900 and 1280×900, 15 mobile lists and five dark samples. It recorded no browser errors, failed responses, outside-origin requests, desktop table overflow or page-level overflow. The bill editor's description column measured 223 px at 1440 and 143 px at 1280. The browser exercised Tab and focus placement on both widths, the payment dialog options, both $888.88 details and the fully paid bill edit row. The first retry was required after the server startup exceeded the initial wait. One time-off policy edit state required a longer wait for its edit lease and passed on recapture.

The Vue suite passed 940 tests across 150 files. All 24 original handler breaks, 27 second-pass Vue breaks and eight Go breaks produced exit 1, with their source restored before the final checks. The bundle build emitted its size warning.

| Command | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (no files listed) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `npm ci` (Node 24.22.1) | 0 |
| `npm test` | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |
| `TestPageRequestsNeedOnlyThePageSection` in the targeted Go run | 0 |
| Final combined Playwright capture validation | 0 |
