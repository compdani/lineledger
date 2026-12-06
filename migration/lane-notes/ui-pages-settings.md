# Settings, access pages, and reports

## Access changes

None. The PDF renderer uses data already authorized and projected by the report engines. The Vue changes preserve the existing route guards, API clients, step-up rules, and tenant scopes. The list directory itself no longer makes the Payment terms request before that list is opened. QuickBooks import retains the existing Settings and Accounting requirement.

## Report PDFs

| Finding | Source and implementation | Verification |
| --- | --- | --- |
| Combined income statement | `resources/views/pdf/reports/combined-income-statement.blade.php` and `_combined-layout.blade.php`. The print projection shows income, COGS, gross profit, expenses, and net income in order. It omits empty buckets and shows named sections, indented detail, and subtotals. | Hand-computed two-company example in `TestPrintedCombinedIncomeStatementFollowsBlade`. The intact test passed. Removing the report dispatch failed. |
| Combined balance sheet | `combined-balance-sheet.blade.php`. Asset, liability, and equity tables group rows by subtype with sections and subtotals. Equity includes prior earnings and year-to-date income per company. The final total and out-of-balance message follow Blade. | `TestPrintedCombinedBalanceSheetFollowsBlade` independently checks a $5.00 imbalance, a nested subtotal, an empty category and an adjusted equity total. The intact test passed. Reinstating generic tables failed. |
| Combined cash flow | `combined-cash-flow.blade.php`. Operating, investing, and financing blocks lead into net change and opening and closing balances. | `TestPrintedCombinedCashFlowFollowsBlade` uses two company balances, a negative movement and an empty financing block. The intact test passed. Printing the opening balance in place of the closing balance failed. |
| AR/AP aging name | `aging.blade.php` and `aging-detail.blade.php` give space to customer/vendor names and protect numeric columns. The aging-specific column allocation gives the name a larger share, while wrapping at spaces and keeping amounts on one line. | `TestPrintedAgingLeavesRoomForWholeWords` uses the live PDF font and page width for both reports and both views. The intact test passed. Restoring the generic weight failed. |
| Generated stamp | `app/Support/Reporting/GeneratedAt.php`, `app/Models/Company.php`, `config/app.php`, and combined pages in `routes/settings.php`. Single-company reports already resolved the authorized company's IANA timezone in `Engine.RunAuthorized`. Unbound combined routes fall back to Laravel's UTC app timezone. | `TestPrintedGeneratedTimeMatchesLaravel` uses the same instant on a UTC+3 host, for a Pacific company on the previous day and for an unbound group in UTC. The intact test passed. Forcing the company stamp to UTC and using the host clock for the unbound stamp failed independently. |

Combined PDF differences are deliberate: the three statements show one column for each company and Total, where the Blade PDFs show a single Amount column. The prior-period snapshot remains available when requested through the existing Go report parameters. The PDF engine uses the Go font, with its pagination and numeric cell sizing.

## UI implementation and outstanding differences

- The Settings frame uses Blade's Settings heading, subtitle, separator and two-column layout. The existing Settings navigation still has the port's personal and company link set. The forms keep the port's overall field groups, help text and input types unless specifically listed here.
- The All lists page now opens the reference lists from a directory instead of showing Payment terms immediately. The list-specific editors still use shared tabs and the current inline editor, with the existing lease and section rules. The directory does not show Blade's cross-section counts or its external-section shortcuts. Form styles and Membership levels use the Settings frame.
- The organization picker uses compact organization cards with roles and the primary creation action below them. The port's Account settings link and membership-dependent home destination remain. The Personal field is absent from the membership response and the badge is absent. Company settings, editing and onboarding remain the port's forms.
- The report catalog includes Blade's search placement, icon cards and pinned Favorites section. Combined reports keeps its extra shortcut, and unavailable reports remain listed when the existing catalog provides them. The combined viewer uses Download with CSV, Excel and PDF. The explicit Run action and Edit mapping link remain. The viewer's tables and the dedicated report section editors remain mostly as they were.
- The combined report group index uses a Settings frame and creation modal. The edit page keeps the port's group name and company form. Blade's per-line mapping editor and group-edit view of the company list remain different.
- Support now opens the new-ticket form in a native modal from both Blade entry points. The API form, error handling and ticket navigation are retained. The staff list currently uses ISO dates for activity; Blade uses relative times.
- Sign-in and password reset use Blade's copy and the shared branded auth frame. The port retains email OTP, its existing registration link and its verification prompt. Blade's remember-me, passkey, password reveal, authenticator and recovery-code controls differ from the PocketBase authentication flow. The 403 view follows Laravel's standalone two-part error screen. The public Vue route still serves through the SPA; this is a presentation change.
- Remaining unported or partially restyled page interiors and controls include admin, auth continuation and legal pages, support detail, report viewer/sections/saved reports and management packages, employee and customer portal interiors, and list editors. Existing port behavior stays in these views. This list describes outstanding work, not complete page parity.

## Evidence

Browser artifacts and command logs from this lane belong in `/Volumes/mini512/lineledger-worktree-patches/ui-pages-settings/`. Do not infer a pass from a command with no exit entry.

### Page details still different

| Surface | Remaining differences |
| --- | --- |
| Company settings and organization management | General, Members, Invitations and Branding are port tabs. The layout and membership editor keep the port's combined form, inline invitation and removal confirmations, organization metadata and AI-write control. Blade uses more dedicated sections and dialogs. The organization list still has inline company creation. |
| Appearance, Navigation, Profile, Security and Legal | Theme is browser-local. The port has its existing calculator and Escape preferences, sidebar switch groups, separate name and email-confirmation forms, a disabled English selector, and inline account deletion. Security represents PocketBase OTP and sessions. The password and authorized-app actions keep their existing confirmations. Legal settings shows only published US terms and privacy records. |
| Currency, Inventory, Invoice, Payroll and Inbox email settings | These screens retain the existing forms and account selectors. Currency enable, rates and revaluation are inline. Inventory retains the costing lock. Invoice retains the form-style link and the port's card grouping. Payroll shows only supported US settings. Inbox email still uses the port's enable/rotate controls and native confirmation. |
| Backup and restore | The port lists staged jobs and signed PocketBase backups. Blade's export controls and metadata display differ. Upload uses a native file chooser inside the restore card. Blade also handles drag-and-drop and uses a separate preview layout. |
| Reference lists | All lists uses a linked directory. It lacks Blade counts, which would require a company-scoped aggregate projection, and the neighboring-section links. Detail states use shared tabs, list-specific columns from the existing API, inline editors and the current feature gating. Form styles now uses the Blade-style modal with edit lease and list columns. Other Names retains its inline form and separate conversion buttons. Membership levels keeps the port's list and editor. |
| Admin and support | The shared Site Admin frame, compact headings, table styling and Users 2FA and Joined columns reflect Blade. Admin still has inline account-action buttons, disable reason, and edit panels. The admin nav lacks the global open-ticket count. The staff support list uses calendar dates and a narrower badge palette. The staff thread has the Blade-style back action and reply panel. |
| Setup and auth | The wizard uses a side step list and form card. Steps and validation reflect the US port, including its existing QuickBooks entry and completion path. Registration and continuation screens retain PocketBase fields and branding. Single input OTP and the absence of authenticator and recovery codes are known authentication differences. Unauthenticated reset and verification links show the port continuation pages. Static legal documents retain their published content. |
| Customer and employee portals | The port's portal shell, header branding, filters, inline self-service forms and OTP/password flow remain. Several tables use shared styling. Blade's company logo, date formatting and modal/flyout variants remain different. Online payment requires the existing integration and a payable balance. |
| Docs | The generated documentation already uses Blade content with US adaptations. The Vue article shows generated paragraph, heading, list, table, figure and callout blocks. Some Blade callout treatments, links in generated prose and the article-local footer differ. |
| Single report catalog and viewer | The catalog presents search and favorites with Blade-style cards. The viewer uses a Download menu, PDF print link and shared report actions while keeping explicit Run report. Individual report charts, automatic filter execution, custom title, Memorize/email controls in the viewer, and detailed report-specific sections/columns remain different. Memorized reports and management report packages retain their current inline layouts and service actions. |
| Report sections and combined groups | Sections retain their port ordering and save model with shared action styling. The combined group editor retains the name and companies form. The comparison, displayed summary tables, account map editor, and per-line company controls still differ. Combined report downloads now use the shared dropdown. |
| Go report exports | Combined PDFs intentionally include company columns and Total, while Blade has one amount column. Go uses its own font and pagination. Aging headers retain the port's longer bucket labels, and detail subtotal labels can wrap within the document-number column. |

### Verification results

| Check | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (no files listed) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `npm ci` | 0 |
| `npm test` (888 tests in 142 files) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |
| Playwright final capture and targeted recheck | 0 |
| Playwright keyboard and focus | 0 |
| Loopback PDF export, rasterization, and extracted-text assertions | 0 |

Both request-boundary tests passed. The Vue snapshot visits the list directory and a detail state so the existing Payment terms request is still checked. The Vite bundle-size warning remains.

The Go baseline and all six deliberate breaks are recorded in `go-mutations.tsv`. The Vue baselines and 36 deliberate breaks are recorded in `vue-mutations.tsv`. The broken runs cover download formats and parent export handlers, menu open/keyboard/Escape/focus, ticket open/reply/submit/cancel, report group open/selection/submit/cancel, form style create/edit/submit/cancel/lease release, organization links, favorites, list navigation, and setup navigation and submit. Chromium independently confirmed native modal initial focus and restoration for support, form styles and group creation.

The final index records 384 captures from the throwaway fixture at 1440 and 1280 wide, with mobile list and dark samples. It records zero page-level horizontal overflow, zero uncaught browser errors and zero outside-origin browser requests. The first capture run failed to reach the listener. The next full run encountered rate limits and missing fixture step-up state. Preparing those states and recapturing exposed one narrow-screen overflow on Admin Users, which was corrected and recaptured. The legal-acceptance attempt still landed on the session error page. Authorized Apps, 1099 Summary, Donations by Fund, and the three nonprofit statements showed 403 responses under the test fixture. These captures do not establish the intended screen parity for those states. The screenshot index names the routes, Blade references and known differences. This pass did not exhaust every edit, error and interaction state.

Seven live PDF outputs were opened from the local server for the three combined statements and both summary/detail aging pairs. The synthetic second-company activity makes the company and total columns distinguishable. The extracted PDFs verify section order, COGS and gross profit, whole long customer and vendor words, and the different Pacific and UTC clock labels. The generated PDFs and rendering images are under the lane output folder's `pdf/` directory.

The loopback listener was stopped. The work remains in the worktree on base `45738cc2`.

## Review corrections

- The combined PDFs' placement of accounts under Assets, Liabilities and Equity is now tested through the real route, with and without configured sections; prior period, zero rows, sign of the difference and repeated printing are tested directly.
- Sign-in, password reset, backup upload, taking over a form style and closing the download menu had no test; they do now. 28 screen breaks and the PDF breaks are caught, except the UTC fallback for a company with an invalid timezone.
- This pass is partial; the list above is the second pass's work.
