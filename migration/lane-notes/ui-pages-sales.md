# Sales page UI

## Access changes

None. The changes are in the Vue app and the parity manifest. The pages use the existing section-scoped routes, pickers and edit leases. The reminder invoice link and the customer detail link navigate to existing authorized pages. The recurring invoice and bill links carry their type so they can use the correct existing endpoint immediately. Bookmarks without a type still use the existing fallback.

## Pages

| Page | Blade source | Vue work |
| --- | --- | --- |
| Customers and merge | `customers/⚡index.blade.php` | Five-column table and mobile cards, sortable name and balance, the existing detail route, customer form and merge dialogs, and row actions. The customer portal panel opens in a dialog and retains the existing provisioning, revocation and statement controls. |
| Customer statement | `customers/⚡statement.blade.php` | Statement toolbar, back link, column dropdown, authenticated print and download controls, preview table and email dialog. |
| Other names | `settings/lists/⚡other-names.blade.php` | Shared table and actions menu, create and edit dialog, and a lease-guarded conversion confirmation. |
| Estimates | `estimates/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Date-first list, status badges, responsive line editor, detail heading and actions menu. |
| Sales orders | `sales-orders/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Desktop table and cards, selectable lines, detail actions and fulfillment panel. |
| Invoices | `invoices/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Reminder link, list badges and actions, line editor, detail actions, receive-payment, refund and email dialogs. Installment and other existing detail controls remain. |
| Invoice templates | `invoice-templates/⚡index.blade.php`, `⚡form.blade.php` | Desktop table, mobile rows and searchable, responsive line editor. |
| Sales receipts | `sales-receipts/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Date-first list, status badges, line editor, detail actions and confirmation dialog. |
| Credit memos | `credit-memos/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Desktop table and cards, line editor, detail actions and refund dialog. |
| Customer receipts | `receipts/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Table and cards, searchable customer and deposit account, detail actions and refund dialog. The saved deposit account remains available when the active picker omits it. |
| Recurring invoices and bills | `recurring/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Combined table with type badges and cards, both kinds of searchable editors, and detail actions. |
| Payment reminders | `reminders/⚡index.blade.php` | Shared heading, back link and table, with invoice detail links and the existing send, skip and mute actions. |
| Members | `members/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Status badges, Blade date format, member contact picker and detail actions. |
| Donations | `donations/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Donor and account pickers, date and restriction badges, and detail actions. |
| Grants | `grants/⚡index.blade.php`, `⚡form.blade.php`, `⚡show.blade.php` | Funder and account pickers, status badges, detail actions and revenue recognition dialog. |

The shared controls are the `UiContactCombo`, `UiAccountCombo` and `UiItemCombo` TypeScript entry points in `web/src/components/ui/`. All three export the generic `UiCombo.vue` implementation. Use `v-model` and options with `value`, `label` and optional `search` and `disabled`. For contact creation, pass a blank-value option, `create-label` and `v-model:new-name`. Choosing the creation row only drafts the name in the form. The existing document save still creates the contact in its transaction. The Blade references are `resources/views/components/contact-combo.blade.php`, `account-combo.blade.php` and `line-item-combo.blade.php`.

## Remaining differences

- The customer name uses the port’s contact detail, and the open balance links to the Customers-authorized statement. The customer menu retains the port’s portal, print, download and dual-role vendor activity actions. Active status is editable in the customer form. The list retains its status choices and a collapsed role filter.
- Statement dates use the existing range and date inputs. The preview uses the report response’s rows and totals. The Blade statement address and period summary cards and save-default-columns action are absent. Print and Download use the existing authenticated PDF control.
- Line editors use a primary row with an additional row for secondary tax, discounts, dimensions and other less frequently edited fields. Blade’s configurable column widths, the exact form sections and some detail headings differ. Existing payment, template, field visibility and posting controls remain available.
- Invoice lists retain Paid and row-level Post, Receive and Void shortcuts. Invoice detail retains the port’s inline entry flow inside a receive-payment dialog. Draft save, post and several print buttons remain directly accessible. The sales receipt detail has quantity, price, tax and amount. Its response has no account display name for that line.
- Recurring editors retain their existing schedule controls and generated-document links. Some long detail tables, attachments and audit layouts remain in the port’s format. Nonprofit edit forms retain their current control order and conditional fields. Some list filters and confirmations still use native controls with different positioning from Flux.

## Verification

The browser used a SQLite backup of the made-up visual fixture. The original credential had expired, so a fresh test credential was generated against the copy. Invoice template, recurring bill, Other names, posted credit memo, partly applied receipt and deferral-method grant records were seeded through the loopback app. The browser opened the additional refund and grant-recognition dialogs without submitting them. Browser requests were restricted to the local origin.

The automated capture verified keyboard selection and focus in the invoice contact picker and native focus and Escape behavior in the customer dialog. The screenshot index records 70 light states at 1440×900, four dark states, 14 mobile lists and 51 checks at 1280×900. It links each screenshot to its Blade source and remaining differences. A focused loopback run verified that View PDF and Download return authenticated PDF bytes. Earlier runs found an estimate detail without an H1, an unnecessary invoice lookup on typed recurring bill links, and a port collision between consecutive capture jobs. The estimate heading and typed links were corrected, and later runs used the port sequentially. The first additional-dialog run captured three states and returned 1 because the grant fixture could not use the deferral method. Setting the copied company’s organization type to charity made the recognition state available. The retry returned 0. The last primary run returned 1 for one invoice-template create navigation that timed out at 1280 pixels. The focused rerun rendered that form without sideways overflow and returned 0. The PDF capture also returned 0 after rerunning against the completed build and correcting a syntax error in the capture script.

The deliberate breaks failed with exit 1 in each case. The code was restored after every run.

| Break | Assertion |
| --- | --- |
| Remove account-code search | The account picker must show Rent for code 5100. |
| Include the disabled row in keyboard navigation | ArrowDown must land on Consulting. |
| Ignore the customer, item or account model update | The keyboard-picked account must be numeric ID 4 and displayed as Rent. |
| Offer Add for an existing contact name | A case-insensitive exact match must only show the existing contact. |
| Leave the combo open on Escape | Escape must close the list and preserve the selected item. |
| Omit action-menu focus restoration | Escape and selection must return focus to the menu trigger. |
| Ignore the native dialog cancel event | Cancel must emit a close request. |
| Convert to the wrong role | Other names must acquire the existing lease and convert to the role the user picked. |

### Check results

| Command | Exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (empty output) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `go test ./internal/web/postingtest -run '^TestPageRequestsNeedOnlyThePageSection$' -count=1` | 0 |
| `npm ci` | 0 |
| `npm test` (854 tests, including the Vue page request contract) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |

The build reports the existing large-chunk warning. Final capture results and exit codes are in `/Volumes/mini512/lineledger-worktree-patches/ui-pages-sales/index.md`.
