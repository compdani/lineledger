# UI shell and dashboard

## Access changes

- Banking members receive the six-month posted cash movement aggregate on the existing company dashboard. It contains monthly inflow and outflow totals in cents. Banking, the platform section gate and live company membership are required.
- Staff with Employees access receive their company's posted reimbursement bills in Recent transactions, with links to the existing Employees-authorized detail route. The Vendors section still governs vendor bills and payments.
- Staff can see their current company's workspace branding and their own unread admin-reply count in navigation. Favorites are scoped to the current company and authenticated user, require Reports, and are filtered by report availability and visibility. Logo bytes already had a membership-scoped download route.
- The QuickBooks resume banner and dismissal now require both Settings and Accounting. A user with only one of those sections cannot read or dismiss the banner.

## Shell and layouts

- Sources include `resources/views/layouts/app/sidebar.blade.php`, `app/Support/Navigation/SidebarNavCatalog.php`, and the Blade company switcher, global search, desktop user menu, report favorites, and calculator.
- `AppShell.vue` provides the independently scrollable sidebar, desktop and mobile account menus, company switcher, keyboard search, calculator, skip link, and responsive drawer. Group disclosure persists under `lineledger.sidebar-groups`. Routes still own authorization, and a failed or stale navigation lookup cannot replace the active company's links.
- The server supplies item icon keys, brand information, favorites and the support badge in the existing navigation response. Saved hide keys remain stable, including the previous Documents hide preference that also hid Inbox. The sidebar keeps the port's existing report shortcuts, which extend the reference image's Reports group.
- `SettingsLayout` pairs the existing settings nav with page contents. `AdminLayout` and `DocsView` use the shared two-column layout. `AuthLayout` follows the Laravel simple auth layout. `OnboardingLayout` hosts setup and restore. `PortalView` provides the customer and employee header and container.
- The browser-local theme still resolves to `data-theme="light"` or `data-theme="dark"` and updates when the OS changes with System selected. Instrument Sans, Heroicons, Chart.js and PDF generation are local bundles. Licenses are under `web/public/licenses`. The existing CSP already permits same-origin font files and data images.
- Ordinary body and muted text use the Tidewater colors. The Laravel light teal accent used for white-filled buttons and selected small link text, and some colored trend indicators, is reproduced for visual parity. See the contrast measurements below.

## Dashboard

- `resources/views/pages/dashboard/⚡index.blade.php` defines the QuickBooks reminder, onboarding tips, daily insight, KPI tiles, chart panels and recent transactions. `app/Support/Reporting/ReportChartBuilder.php` and `resources/js/charts.js` define the chart series, palette and options.
- New cash movement uses one company-scoped query for six calendar months, netting each posted entry's cash lines before splitting inflow and outflow. Transfers between bank and undeposited funds cancel out. The profit tiles and chart use natural-balance activity for income and expense, including COGS. The dashboard endpoint keeps integer cents throughout.
- The existing API's Banking, Customers, Vendors and Reports gates determine the available KPI and chart data. A partial financial position chart shows only authorized components. Insights and tips use their existing preferences and routes. The Go dashboard wire format still carries its previous balance and shortcut properties for existing clients.
- The cash-flow and snapshot panes include accessible chart data tables and locally generated PNG, PDF and Print. The lightweight print window uses the rendered chart image. Empty cash-flow months remain in the series. Zero-only profit and position panels are omitted as in Blade.

## Shared UI for later lanes

- Import `UiPageHeader` for the title, optional above-title subtitle and action slot. Use `ui-button` with `ui-button-primary`, `ui-button-outline`, `ui-button-ghost`, or `ui-button-danger`. Add `ui-button-sm` or `ui-button-icon` for size.
- Use `ui-field` for full-width input, select, and textarea controls. Base styles cover native fields and checkboxes. Use `ui-card` on an existing container and `ui-table` on a native table, inside an overflow container when needed.
- Use `UiBadge` with `neutral`, `positive`, `warning`, or `danger`; use `ui-tab` with native buttons or links and the corresponding ARIA state.
- Use `UiDropdown` with controlled `open`, a trigger slot, and a list of `ui-menu-item` links or buttons. Use `UiModal` with an accessible label, controlled `open`, and `close` for native modal focus and Escape. Existing `Notice` imports resolve to `UiNotice`.
- Use `UiEmptyState`, `UiPagination`, and `UiIcon` (local Heroicon name) for empty copy, paging, and decoration. `UiChartPanel` takes integer-cent series with labels and colors.

## Page interiors

Only the dashboard and shared layouts were restyled. The contents of the remaining ledger, settings, admin, auth, portal, onboarding and docs pages still use their current Vue forms, tables and copy. The app's Juniper Tally brand mark remains on authentication, onboarding and the mobile staff header. The portals use the authorized company name in their shared header. Company logo imagery in portal headers and the admin-wide open-ticket badge remain outside this layout pass. The current settings sidebar displays company-specific navigation on company-scoped settings routes.

## Evidence

### Browser comparison

The loopback Playwright run used a SQLite backup of the made-up visual-inspection fixture and seeded the copy with a small balanced journal. The source data directory and server stayed untouched. The screenshots include both alerts, four tiles, the cash-flow chart, and a separate scrolled view of the lower widgets. Browser logs recorded zero requests to another origin, zero uncaught page errors and no horizontal overflow at the requested viewports. Playwright verified the same-origin Instrument Sans load, PNG/PDF file signatures, print view image, shortcut and Escape behavior, real company switching, and theme changes after an OS appearance change and reload.

Compared with the owner reference, the page uses the same full-width content, sidebar rhythm, alert colors and sequence, tile layout, and Chart.js chart treatment. The company and user, fixture cash/profit amounts and trends, responsive crop, additional report shortcuts, native checkbox, and some icon shapes differ. The site demo bar is absent. The company switch remains in the current tab to preserve the port's sessionStorage authentication flow. The existing Juniper Tally project footer remains; the dashboard and onboarding show their own compact footer label.

The light foreground/background contrast is 16.47:1 and muted text/cards 4.78:1. Dark mode measures 15.40:1 and 6.01:1 respectively. Laravel's light filled primary button and selected sidebar accent retain their reference colors at 2.82:1 and 2.71:1. These light small-text combinations are below AA. The corresponding dark combinations measure 9.40:1 and 9.75:1.

Captures and reproducible helpers live in `/Volumes/mini512/lineledger-worktree-patches/ui-shell/`. The browser was closed and the loopback test server stopped.

### Regression and break checks

| Finding | Evidence and deliberate break |
| --- | --- |
| Collapsible groups and active state | `AppShell.test.ts` detects wrong saved state and a missing active ARIA marker. `TestNavigationPreferencesFilterTheSidebarAndStayPerUser` detects disabled group hiding. The original group assertion passed that break, so it now inspects the decoded group key. |
| Search, account and mobile shell | `AppShell.test.ts` detects a missing Meta shortcut and Down-key selection, minimum query-length regression, wrong company-switch arguments, missing unread count, site-admin visibility bypass, skipped logout, and broken drawer Escape. Browser tests cover native keyboard and drawer focus behavior, switching against the real API, and display on mobile. |
| Calculator and theme | Shell tests detect a wrong adding-machine total and wrong field placement. Theme tests detect applying OS changes in explicit light mode. Browser tests exercise live System-to-Dark and reload persistence. |
| Dashboard visuals and customization | `StaffHomeView.test.ts` detects a hidden-series leak, wrong position amount, disabled tip paging and the retention of fractional dollars on KPI tiles. A substring assertion initially passed the rounding break and was replaced with an exact amount assertion. |
| Figures and section access | `TestWorkspaceDashboardExactChartAndKPINumbers` detects incorrect entry netting, loss of company or posted scope, wrong cash outflow, loss of Banking access checks, missing expense totals, wrong bill window, and missing invoice count. |
| Banner, favorites and support | Workspace HTTP tests detect weakening either QuickBooks banner gate, cross-company or other-user favorites and an owner-only report visibility bypass. Admin HTTP tests detect other-user support reply counts and advertising a disabled desk. |
| Request boundaries | `web/src/router/pageRequests.test.ts` and `TestPageRequestsNeedOnlyThePageSection` passed without adding page requests to the contract. |

### Final command exits

| Check | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (no files listed) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `go test ./internal/web/postingtest -run TestNavigationPreferencesFilterTheSidebarAndStayPerUser -count=1` | 0 |
| `npm ci` | 0 |
| `npm test` (845 tests across 138 files) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |
| Playwright capture and browser checks | 0 |

Sixteen Go breaks and seventeen Vue breaks each returned exit 1 after the strengthened assertions. The two original surviving breaks, hidden group selection and KPI rounding, returned exit 0 before the assertion corrections. The production build reports its large-bundle warning. Browser verification used cached Chromium and the loopback server. The browser and the listener on 127.0.0.1:8137 were stopped.

The worktree remains on base `3c303f18` with uncommitted changes.

## Review corrections (2026-11-30)

The owner approved the access changes above on 2026-11-30.

- Recent transactions looked for bill type `reimbursement`; the stored type is `employee_reimbursement`, so Employees never saw any. Fixed, with `TestDashboardRecentBillsFollowTheirSection`.
- The menu is `SidebarNavCatalog`'s, in its order (`TestNavigationMatchesLaravelCatalog`). Payment reminders, Memorized, Aging, Financial statements and Trial balance are no longer in it; reminders has Laravel's button on Invoices and the reports are on All Reports. Not yet there: Inventory > Adjustments, which Laravel has as its own page.
- "Show all sections / Show fewer", kept per browser; the server never shows another section.
- An unknown icon name draws nothing and fails `UiIcon.test.ts`, which reads the menu, the report catalog and every screen.
