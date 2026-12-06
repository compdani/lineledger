# Banking page interiors

## Access changes

- The existing Banking account-register response includes a cleared flag per returned row and ledger and cleared balances for the authorized account. Totals use posted lines across the account before date and source filters. The existing Accounting check for accounts outside Banking's bank and credit-card set still applies.
- The existing Accounting journal index returns the summed debit amount for each entry already on the authorized page. The amount query takes the same company and the current page's record IDs.
- QuickBooks imports still require both Settings and Accounting. No memberships, section routes, or user grants changed.

## Sources and changes

| Pages | Blade source | Changes and remaining differences |
| --- | --- | --- |
| Banking hub and register | `banking/register`; the hub is port-specific | Actions menu, cleared balances and row markers, cleared filter, payment and deposit columns, readable source names. The register retains the port's tabs, date and source filters, opening and closing balances, and home-currency calculation. Blade's independent column sorting, void marker and account-currency amounts are still different. |
| Checks and deposits | `cheques/{index,form,show}`, `deposits/{index,form,show}` | Shared fields, buttons, tables, draft and posted badges, mobile cards and document headings. Existing attachments, print, duplicate, and lease actions remain in their previous order or location on some screens. Some line entry layouts and native field pickers remain. |
| Transfers | `transfers/{index,form,show}` | Date-first table, amount column, mobile cards and form/detail titles. Existing draft edit/post and posted void shortcuts remain on desktop. Foreign target amount remains visible in its account column. |
| Reconciliation and statement imports | `banking/{reconcile,reconciliation-show,import}` | Shared tables and controls and native Begin and Edit Details dialogs. Statement preview and history remain in the port's workspace. Source and candidate panels retain their existing order. |
| Bank rules and For Review | `banking/{rules,review}` | Rule, split and pay-bills dialogs. Rules use searchable account and contact choices, including a removable contact and inactive saved options. Review retains existing bulk actions and some inline row actions and native pickers. |
| Accounts | `accounts/index`; the existing General Ledger link serves the account view | Full-width account groups, row actions menu, and separate account form, merge and CSV import dialogs. Active and system badges and General Ledger links remain. Blade also offers column selection and rollup figures. |
| Journal entries, templates and recurring | `journal/{index,form,show}`, `journal-entry-templates/{index,form}`, `recurring-journal/{index,form,show}` | Journal index now has dates, linked entry buttons, memo, amount and status, with mobile cards. Entry detail still opens in the same page above the list, and audit stays in the existing detail. Templates and recurring forms use shared styles and retain some existing field grouping and native pickers. |
| Fixed assets | `assets/{index,form,show}` | Shared register, editor controls and detail cards. Extra depreciation, net book value and action columns remain. Form sections and several lifecycle actions differ from Blade. |
| Opening balances | `opening-balances/{index,trial-balance,receivables,payables,cheques,deposits}` | Responsive step tabs, narrower tables and modal editors for bank items. The port's inline balance saves, retry apply, finalization and CSV preview remain. Blade presents the overview cards and some per-step controls differently. |
| QuickBooks | `migration/import` | Mode control above the step list and card navigation across both modes. The button copy, step content, replay job status, Finish Later and abandonment confirmation retain port details. |
| Documents and inbox | `documents/{index,show,attached-index}`, `inbox/{index,show}` | Folder icons, repository/description and management dialogs, folder action menu, shared tables and review controls. Existing confirmation and download workflows remain in use. |
| Budgets, tax and insights | `budgets/{index,form}`, `tax-returns/{index,form,show,payment-form,payment-show}`, `insights/index` | Shared controls and table treatments. Tax list leads with period end, and detail and payments use document titles. The port retains its agency and code maintenance tab and tax ledger controls. Budget editor retains native horizontal month scrolling within the table. |

## Verification

Capture index and logs are in `/Volumes/mini512/lineledger-worktree-patches/ui-pages-banking/`. The fixture uses a SQLite backup of the visual-inspection databases. The owner session and seed records are limited to the loopback test server.

`TestWebBankingRegisterRow` checks the unchanged filters and authorization, cleared marker on exactly the selected line, cleared and ledger totals independent of the date window, and different debit totals on two journals. Mutations substituting a false marker, the ledger balance for the cleared balance, and debits plus credits for the journal amount were each caught with exit 1.

The combobox tests check searchable sublabels, keyboard and pointer choice, Escape, returned focus, creation and preservation of the prior selection. The page tests cover selecting rule options and preserving inactive values, and the menu tests exercise keyboard focus and action dispatch. The capture runner also checks focus on open and after Escape in Chromium.

### Command exits

| Command | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (no files listed) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `go test ./internal/web/postingtest -run '^(TestWebBankingRegisterRow\|TestPageRequestsNeedOnlyThePageSection)$' -count=1` | 0 |
| `npm ci` | 0 |
| `npm test` (852 tests across 141 files, including `pageRequests.test.ts`) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |

### Deliberate test breaks

| Substitution | Detecting test | Exit |
| --- | --- | ---: |
| Register rows always return an uncleared marker | `TestWebBankingRegisterRow` | 1 |
| Cleared balance returns the entire ledger balance | `TestWebBankingRegisterRow` | 1 |
| Journal amount adds both debits and credits | `TestWebBankingRegisterRow` | 1 |
| Combobox search ignores the sublabel | `UiOptionCombo.test.ts` | 1 |
| Combobox choice emits the prior selected ID | `UiOptionCombo.test.ts` | 1 |
| Escape leaves a combobox expanded | `UiOptionCombo.test.ts` | 1 |
| Closing the actions menu blurs the trigger | `BankingActionsMenu.test.ts` | 1 |
| Dialog ignores native cancellation | `BankRulesView.test.ts` | 1 |
| Show cleared toggle keeps the cleared row | `BankingView.test.ts` | 1 |

The working tree contains the restored implementations. Intermediate capture attempts recorded the expired fixture token and a journal editor test-ID typo. The capture runner uses a fresh fixture session, checks the active QuickBooks step before every wizard screenshot, and verifies the rule dialog's native focus and Escape behavior. The build emits the existing large-bundle warning.

### Browser results

The screenshot index lists 180 frames across 1440px light and dark, 1280px light, and 390px light. The final capture set includes the 12 opening-balance import steps and nine full-history steps, all six opening-balance routes, chart-to-General-Ledger navigation, and the seeded edit/detail states. Navigation timeouts from an earlier parallel run were captured again with a longer timeout. I checked the image sets and corrected the wizard mode capture, journal detail placement, and narrow-table column compression. Each indexed capture reported zero page-level horizontal overflow and no browser or HTTP errors. Some tables still scroll horizontally within their containers on phones.

The final browser runs exited 0. The Chromium contexts and listener on 127.0.0.1:8153 are closed. The disposable session token was removed.
