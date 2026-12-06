# Banking pages, second pass

## Access changes

QuickBooks continues to require both Settings and Accounting, a deliberate difference from Laravel.

## Access changes to the register

The existing `GET /accounts/{id}/register` response gains these fields for the account the caller is already permitted to see.

- `entries[].unsettled_void` marks both legs of a void when neither leg on that account has cleared or been stamped to a reconciliation.
- `account_currency.code` and `account_currency.home_code` identify the statement and company currencies of a foreign account.
- `account_currency.opening_balance_cents`, `closing_balance_cents`, `ledger_balance_cents` and `cleared_balance_cents` hold statement-currency balances.
- `entries[].account_amounts.signed_cents`, `running_balance_cents` and `missing` hold the statement amount, chronological balance and missing-amount flag.

The existing Banking gate, membership check, account company filter and Accounting requirement for nonbank and non-credit-card accounts still apply. The same HTTP test reads a foreign bank account as a Banking-only member and receives 404 for an existing income account. The register retains its home-currency fields. Credit-card balances now use debits minus credits in both currencies, so an amount owed appears as a negative balance, as in Laravel.

## Shared pickers and row menus

The clean component suite passed before testing the survivors from `ui-pass1-survivors.txt`. The ranking tests exercise numeric-only prefix priority, word starts and accent folding. The picker tests exercise disabled choice rejection, arrow wrap, focus restoration, typed-name emission and Escape propagation. The row-menu tests exercise Escape propagation and a focus transition out of the page.

All 11 deliberate breaks returned exit 1. The original numeric-prefix test passed the mutation. Its corrected fixture uses an alphanumeric code so it exercises the numeric query guard itself.

`UiCombo.vue` accepts one `value` / `label` option shape. The Account, Contact, Item and Tax wrappers use that implementation. The migrated purchase and banking-rule call sites retain the clear button, type-to-create, secondary option text and their existing actions. The existing sales callers already used the canonical shape. The option list is a viewport-positioned manual popover in the browser top layer. It stays in the dialog's DOM and consumes Escape before the dialog sees it.

## Sources and implementation

| Area | Blade source and change | Evidence |
| --- | --- | --- |
| Journal | `journal/{form,index,show}`. Account, tax, debit, credit and memo are in the main grid, with contact creation under the account and dimensions below. The main amounts align with the totals. The template name opens in a dialog. The existing entry URL displays the detail, attachment and audit controls on their own screen. | `JournalEntriesView.test.ts` drives the detail URL and back link, account picks, default tax, new contact, template dialog, and draft save with and without tax. The earlier screenshot fixture had an empty `journal_lines.tax_code` for both lines. A native empty-string option now represents the empty tax code and is converted back to null on change. When a saved ID is absent from the active choices, the line shows the saved ID and keeps it on submit. |
| Checks and deposits | `cheques/{form,show}` and `deposits/{form,show}`. The checks use searchable payees and line accounts and contacts, including creation, and a collapsible mailing address. Deposit other lines use the shared account picker. The detail headers group identity, status and document actions above the lines. | `ChequesView.test.ts`, `FormDefaults.test.ts` and `DepositsView.test.ts` drive choices through the actual pickers and check the resulting amount, defaults and payload. The address test changes the text and checks the collapsed summary. |
| Transfers | `transfers/{form,show}`. The form groups accounts and dates before sent and received amounts and memo. The detail uses a From/To amount table, cross-currency home value, status and memo. | `TransfersView.test.ts` continues to exercise create, edit, post, and cross-currency amounts. |
| Templates and recurring journals | `journal-entry-templates/form`, `recurring-journal/form`. Searchable account choices, with dimensions below the main line fields and space for the memo. Recurring entries retain the existing AR/AP contact behavior in a searchable picker. | The template and recurring view tests choose accounts and contacts and assert submitted journal lines. Chromium selects an account from the popup inside the scrollable template table. |
| Fixed assets | `assets/form`. Identification, Acquisition, GL accounts, Details, Depreciation and Status follow Blade's grouping. Status controls show disposal fields when relevant. | The existing `FixedAssetsView.test.ts` form and detail tests ran with the original test IDs, category defaults and lease. |
| Opening balances | `opening-balances/index`. The overview groups trial balance and unexplained balance, parallel receivables and payables cards, and statement-side calculations in a bank table. Step links use the existing routes. | Opening-balance displays were captured with the real service. Existing Go tests cover each opening-balance workflow. |
| QuickBooks | `migration/import`. Mode descriptions precede the steps, completed steps have a marker, and the migration actions are below the step list. Abandon opens a mode-specific confirmation dialog. | `QuickBooksImportView.test.ts` drives both modes, step selection, Finish later, cancel and confirmed abandonment. Each wizard capture verifies the active step. |
| Register | `banking/register`, `JournalLine::scopeUnsettledVoids`, and `AccountCurrencyAmounts`. Added Blade's six independent sorts, 50-row client pages, and account-currency amounts with a warning for historical lines missing them. Register rows keep their chronological balances while sorted. | `TestWebRegisterForeignAmountsAndUnsettledVoids` distinguishes home from foreign figures, statement-figure fallback, missing amounts, running balances through filters and settled from unsettled voids. `BankingView.test.ts` drives sorting, staff filters and pagination. |
| Chart of accounts | `accounts/index`. Optional Subtype, Description, Currency for multicurrency companies, Balance, and API account ID. Parent rows add the visible descendants' balances and search results are flat. | `ChartOfAccountsView.test.ts` checks column checkbox behavior, saved choices, multilevel totals and suppression during search. |

## Remaining differences

- Journal editing stays on the existing create and edit controls and still saves a draft before posting through detail. The foreign-currency editor keeps the port's explicit currency and rate inputs. A posted line retains the port's edit, audit and attachment behavior. Journal status and date labels retain current wording outside the adjusted form.
- Checks and deposits retain port-specific address updates, draft actions and attachment paths. Their line grids do not include Blade's resizable columns or tab-to-add behavior. Checks retain the manual payee name and secondary tax overrides. Deposits retain receipt export and selectable receipt workflow. List filters retain their existing explicit search action.
- Transfers retain the editable transfer number, existing save/post controls and desktop draft shortcuts. The Blade form uses a read-only number on edit. Fixed assets keep the additional register columns and the separate depreciation/disposal workflows. The grouped editor uses the port lifecycle handlers.
- Chart column preferences are per browser, user and company. Laravel saves them on the server. The US chart has no GIFI column. The account register retains its port tab, source and date filters, and opening and closing totals. Its sort and page apply to the rows returned by these filters.
- Opening balances retains the existing inline and modal editors, staged CSV preview, retry and finalization controls. The overview has the Blade's grouped figures and links. The individual step layouts and import entry points remain in the port's workspace. The QuickBooks wizard retains replay job status, the existing step body and file preview controls, and Finish later.
- Reconciliation and statement import still use the workspace order recorded in the first pass. Bank review still uses its bulk and inline actions. Documents/inbox retain the existing download and confirmation flows. Budgets retain the horizontal month editor, and tax/insights retain their port settings and ledger tools. These layouts were captured again. This pass focused on the requested banking document forms, journal, register, chart and import changes.

## Deliberate breaks

After clean focused runs, 18 Vue page breaks and four Go register breaks each exited 1. The Vue breaks cover the tax placeholder, handler and saved-code fallback, journal navigation, account defaulting, template dialog, check payee/account handlers and address disclosure, deposit/template/recurring account bindings, chart columns and rollup, register sort/page/void filter, and QuickBooks dialog cancellation. The Go breaks substitute home cents for the foreign memo, suppress missing-amount flags, invert the settled-pair flag, or substitute the current amount for the running balance. All source replacements were restored. Logs and per-break exits are in the screenshot output folder.


## Journal tax diagnosis

The earlier screenshot's copied draft, JE-000009, had empty tax relations on both lines. When run against that same copied draft, the checked-in original and the updated production build both displayed No tax in Chromium. The exact trigger for the historical empty-code screenshot could not be confirmed. The updated control has a native empty-string option instead of relying on Vue's private option value for null.

The original production form reproduced a blank picker when the saved tax code was inactive and absent from the choices. The Accounting form-options route filters the list to active codes independently of the journal detail's saved ID. Chromium reported `selectedIndex = -1` on that line and selected No tax on the other. The updated build displayed Saved tax code #9973 and No tax, respectively. The seeded inactive code and temporary line edit were removed from the disposable fixture after that check. The fresh unit test also checks that saving keeps the inactive ID.

## Already satisfied

- Transfer account pickers and fixed-asset GL account pickers match the native choices in their Blade forms. See `TransfersView.vue:385` and `FixedAssetsView.vue:837`.
- Chart rows link to the existing account-filtered General Ledger. See `ChartOfAccountsView.vue:907`. This route belongs to the Reports lane.
- The QuickBooks section rule is enforced through `authorizeQuickBooksRoute` in `internal/web/quickbooks_control_accounts.go:70`. Both Settings and Accounting are required.

## Command exits

| Check | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (no files listed) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `npm ci` | 0 |
| `npm test` (920 tests in 150 files) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |

The existing build emits the large chunk warning. The Go and Vue suites include the page section checks. The browser evidence is indexed under `/Volumes/mini512/lineledger-worktree-patches/ui-pages-banking-2/`.

## Browser verification

Chromium captured 188 screenshots at 1440×900 light and dark, 1280×900 light, and 390×844 light. The final capture report recorded zero failed captures, browser errors, HTTP errors or page-level horizontal overflow. Some phone tables scroll inside their own containers. The run exercised pointer selection and keyboard selection in the table picker, top-layer behavior and Escape in the rule dialog, the journal's empty and unavailable tax selections, both QuickBooks modes, and the Chart of Accounts link to General Ledger. The initial extra General Ledger capture timed out on navigation. The retry followed the chart link and captured the report after its heading appeared.

The fixture used a SQLite backup from visual inspection and ran on loopback port 8155. Chromium and the listener were stopped, and the temporary staff session was removed.
