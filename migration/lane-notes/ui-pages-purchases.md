# Purchases, Inventory, and Payroll page layouts

## Access changes

- Inventory members with Inventory enabled now see **Adjustments** in the Inventory group and can open the existing adjustment workflow directly at `/{company}/inventory/adjustments`. The stock page still links to that workflow, and the sidebar visibility uses the same feature and section gates as Stock on hand. The stock adjustment list adds a same-company line count to its existing Inventory-only response.
- The existing Payroll-only check list now includes each check’s same-company public pay run ID. Pay run detail uses it to display its checks. The company-wide list is still available from Pay runs.
- The Stock on hand **Manage items** link points to the existing Lists page, which retains its own authorization. No new service or route permissions were granted. There are no collection or migration changes.

## Implementation

| Pages | Changes and checks |
| --- | --- |
| Purchase orders, bills, vendor credits | Blade-style list headings, filters, column order, badges, mobile cards and form line tables. Searchable vendor, item, account and tax pickers use each form’s existing options. Bill quick actions use a row menu and its duplicate, payment and void confirmations use dialogs. Existing defaults, dimensions, tax overrides, attachments and posting flows remain in the page tests. |
| Bill payments | Blade headings for list, form, batch and detail. The list has mobile cards. Detail has an Actions dropdown and applied amounts. Create and batch continue using the existing payment rule and options. |
| Expenses and reimbursements | Shared controls, status labels, mobile cards and searchable selectors. Expense lines stack at small widths. Confirmation and reimbursement payment use a modal. The tests cover foreign amounts, taxes, warnings, retries and edit leases. |
| Inventory | Stock has the Blade columns, a linked mobile card list, and the totals in the heading. History has readable source names. Adjustments uses the dedicated route, badge colors, line count and dialogs. The existing valuation reconciliation remains available under Inventory. |
| Payroll | Overview has task cards and US setup steps. Employee setup groups Identity, Pay and Vacation & posting. Pay runs include their checks and show the correct calculated-status description. Schedules, time logs, time-off entry/review and calendar day detail use dialogs. Payroll and payment UI uses US check wording. |
| Shared controls | The contact, account, item and tax selectors share a single keyboard-accessible implementation. `UiPurchaseControls.test.ts` covers filtering, selection, typed creation, Escape, clearing and menu focus. Existing defaults tests verify that a second usable choice does not replace an explicitly selected default. |

See the screenshot index for each page, the specific Blade source, and differences remaining.

## Verification

The isolated PocketBase server used a SQLite backup of the invented fixture. Added examples cover tracked stock, adjustment draft/post, staff schedules, time entries, leave, and a posted payroll run with a check. The original fixture remained read-only. A fresh session was minted for the copied fixture after the stored token expired.

The [screenshot index](/Volumes/mini512/lineledger-worktree-patches/ui-pages-purchases/index.md) links each page or state to its Blade source and captures. The browser pass indexed 78 screenshots across 58 desktop states, 15 mobile lists and five dark samples. All desktop states were also checked at 1280×900. The combined run recorded zero browser errors, failed HTTP responses, outside-origin requests or page-level horizontal overflow. The browser and loopback server were stopped.

| Check | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `npm ci` with Node 24.22.1 | 0 |
| `npm test` | 0 (855 tests in 140 files) |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| Targeted Go page-section, navigation, inventory and payroll-check tests | 0 |
| Playwright capture and browser assertions, including final updated layouts | 0 |

The Vite build reports the large-bundle warning. The Vue page request snapshot and `TestPageRequestsNeedOnlyThePageSection` passed. Earlier browser runs found a narrow Expense filter overflow and an Escape-test timeout while the focused combo was still open. The final runs included the width fix and verified that Escape closes the combo before the dialog.

## Deliberate breaks

| Rule | Test evidence | Broken exit |
| --- | --- | ---: |
| Combo arrow direction, typed create | `UiPurchaseControls.test.ts` catches reversed arrows with three matching options and a substituted viable vendor name. The first reversed-arrow experiment passed with two options, then the corrected test failed. | 1 each |
| Menu focus and dialog cancel | `UiPurchaseControls.test.ts` catches losing trigger focus and dropping the native dialog’s cancel handler. A Chromium check verifies focus returns to New adjustment after Escape. | 1 each |
| Adjustments route and icon | `InventoryPages.test.ts` catches a link that stays on Stock on hand. `TestNavigationMatchesLaravelCatalog` catches an incorrect sidebar icon and checks the catalog order and section visibility. | 1 each |
| Stock-adjustment line count | `TestInventoryHTTPRoutes` catches a zeroed line count on a one-line draft. | 1 |
| Purchasing pagination and defaults | `PurchasingViews.test.ts` catches resetting each paging request to the first page. `BillsView.test.ts` catches overwriting an explicit usable tax with another account default. | 1 each |
| Payroll checks and run association | `PayRunsView.test.ts` catches displaying another run’s check. `TestPayrollChequeListIsNotCapped` catches projecting the check ID in place of its pay run ID. | 1 each |

## Remaining Blade differences

- Native dialogs, selects and fixed-width columns replace Flux. The document line tables still use Add line. Blade column resizing and tab-to-add behavior are pending.
- Purchase order detail retains the Vue receive flow. The related Bills table, bills’ applied-payment breakdown, and exact detail audit placement are pending.
- Stock adjustments retain Save draft followed by a separate Post step with an offset account. This preserves the port’s existing draft workflow.
- The Inventory valuation tab retains reconciliation totals and FIFO layers. The standalone Reports view belongs to the reports lane.
- Payroll uses the existing US profiles and calculation workflow. Exact overview counts, the overdue banked-time summary, and the Blade adjust-deductions flyout are pending. The all-runs check list, time-entry audit controls, and schedule preview remain available.
