# Sales UI second pass

## Access changes

The existing Customers-authorized sales receipt detail includes the labels of its referenced company account, payment method and tax codes, including saved selections that are now inactive. No new routes or section permissions. The statement uses the existing Customers-authorized contact lookup. Statement defaults and invoice field visibility still require the Settings section, company-update permission and the company edit lease.

## First-pass survivors

The clean focused Vue run passed 42 tests across nine files. Each handler below was then removed individually, produced an assertion failure and exit 1, and was restored. See `survivor-breaks.tsv` in the lane output folder.

| Page | Behavior tested |
| --- | --- |
| Customers | Escape dismisses the customer form, portal and merge dialogs. The customer and merge forms reopen and merge cancellation writes nothing. |
| Credit memo, receipt and invoice | Escape dismisses the refund dialogs without submitting. The original refund tests still submit successfully after reopening. |
| Grant | Escape dismisses recognition without recording it. |
| Invoice | Escape dismisses Receive payment and Send invoice. The email dialog can reopen and send. |
| Invoice templates | Selecting an item fills its description, price, account and tax. A different description survives save. |
| Other names | Escape dismisses the create form without writing. |
| Sales receipts | Escape from Void leaves the posted receipt intact. The original test then confirms the void. |
| Customer statement | Focus leaving the column picker closes it. Escape closes the email dialog, which can reopen and send. |

## Pages and remaining differences

| Page | Blade source | Change and remaining difference |
| --- | --- | --- |
| Customers and contact detail | `customers/⚡index.blade.php` | The customer search now debounces on input, and billing/shipping/merge labels use US wording (`State`, `ZIP code`, `Checks`, `Check lines`). The existing contact detail route, role filter, three status choices, portal panel, and customer PDF and dual-role menu entries remain available. The port edits active status inside the editor. |
| Customer statement | `customers/⚡statement.blade.php` | Adds the qualified customer name, billing address, date or period, total, opening and aging rows, and company default-column save. Keeps the native date and statement type inputs and authenticated PDF controls. The reply-to address belongs to invoice settings and is not read by this Customers page. |
| Invoices and credit memos | `invoices/⚡form.blade.php`, `credit-memos/⚡form.blade.php`, their index and show views | The Fields menu separates header and line choices and saves through the company lease. The form uses the Blade line column order, including the visibility-dependent service date, account, quantity, amounts, discount, markup and dimensions. Uncoded tax stays available under Tax details and the invoice retains its Fund control. The port keeps Paid and Post/Receive/Void on the invoice list, and the inline entry flow in the Receive payment dialog. The port also keeps its installment editor, draft/post actions and authenticated print affordances. |
| Estimates and sales orders | `estimates/⚡form.blade.php`, `sales-orders/⚡form.blade.php`, their index and show views | Service date, discount and enabled dimensions are in the main row. Memo and customer message follow the header grid. The fulfillment panel, links and authenticated print remain. The Estimate picker does not gain access to the employee roster. |
| Sales receipts | `sales-receipts/⚡form.blade.php`, `⚡show.blade.php` | Uses the Blade line order. The port keeps Class, Location and Fund below the primary row and exposes secondary tax under Tax. The detail shows deposit account, payment method, line account and tax labels. Per-code tax rows with rate labels and the GL entry number are not added. |
| Customer receipts | `receipts/⚡form.blade.php`, `⚡show.blade.php` | Form uses the two-column payment header, separate Memo, and a quick pick for recent posted or partly paid invoices on create. Retains the saved deposit account and the existing posted-edit application handling. The credit-summary panel and linked refund-origin invoice number are not available from the existing receipt response. |
| Invoice templates | `invoice-templates/⚡form.blade.php`, `⚡index.blade.php` | Adds the line heading, quantity/price/discount/markup/tax amounts, resizing and keyboard row addition, and retains delete confirmation and draft item defaults. The compact footer combines tax amounts. |
| Recurring documents | `recurring/⚡form.blade.php`, `⚡show.blade.php`, `⚡index.blade.php` | Uses the schedule and line section labels, Blade line order, resizable columns and keyboard row addition. Generated-document links and existing schedule controls remain. Tax details retain the two separately searchable codes. |
| Other names | `settings/lists/⚡other-names.blade.php` | Existing table, create/edit and conversion confirmation behavior retained. |
| Reminders | `reminders/⚡index.blade.php` | Already reacts to the opted-out checkbox through the view’s live watcher and preserves send, skip and mute. Last sent remains in the port. |
| Members, donations and grants | Respective `⚡index.blade.php`, `⚡form.blade.php` and `⚡show.blade.php` | Live search and status filtering, Blade form help, member contact modes and Address and Dues invoices sections, grant Revenue recognized heading, and shared detail badges. Native conditional controls remain. Donation receipt issuance on save needs a transaction that links the receipt and donation. |

Invoice and credit memo attachments already follow the document and payment/refund material, matching the Blade views. The port keeps supplemental attachments at the end of estimates, sales orders, sales receipts and customer receipts. The listed Blade detail views contain no audit panel. Existing audit writes and journal links remain, and this lane does not add access to the Accounting or Reports audit endpoints.

Column widths use the same resize implementation as Blade, with browser-local storage keyed by company and form. Description has a larger minimum on the Vue pages. When all optional columns are shown, the line table itself can scroll within its card. Tax details use the port's existing searchable tax controls. Blade groups the codes in one Flux picker.

The additional display fields left for server work are the statement email reply-to setting, Estimate sales-rep choices, GL entry numbers and audit metadata, the invoice/customer-receipt credit summaries, and the linked refund-origin invoice number. The current Sales section routes do not provide all of these fields. The donation form’s “Create an official donation receipt” and its correction note also require linked receipt data and a transactional save. This pass leaves these tracked in the notes.

## Second-pass verification

- The focused tests first passed in a clean worktree. The second-pass mutation log (`second-pass-breaks.tsv`) shows exit 1 for all 20 deliberate changes. These checks cover the statement address, as-of rule, opening balance, aging, save button, preservation of the other statement type, company role and both Settings gates, statement column-picker Escape, invoice field changes and menu Escape, line Tab, Shift+Tab and new-line focus, template taxes, receipt quick pick and account labels, live customer search, and member contact modes.
- US wording cleanup replaced the remaining `Draft refund cheque recorded.` notices (invoices, credit memos, receipts) with `Draft refund check recorded.` and updated customer form/merge labels to `State`, `ZIP code`, `Checks`, and `Check lines`.
- The Go sales receipt test checks deposit name, payment method name and line account/tax labels through a sign-in that has only Customers. An isolated overlay removing the account label made this assertion fail with exit 1.
- The existing two page-request contracts cover the new contact lookup. Account Activity fetches aging from the same Customers statement route, using the open-invoices variant for the same date.
- The Playwright loopback fixture was backed up from the synthetic source and seeded with a billing address and the document states used by the captures. The first two visual runs found page overflow caused by absolutely positioned labels in wide line tables. The line card now contains that positioning and horizontal table scrolling. The final capture (`results.json`, 141 checks; `results-extra.json`, 4 checks) reported 0 overflows, 0 page errors, 0 path errors, and 0 outside requests. The separate statement interaction test observed the company lease POST, invoice settings PUT and lease release returned 200, 200 and 204.
- Final verification commands and real exit codes:
  - `gofmt -l cmd internal migrations` (empty output): `0`
  - `go vet ./...`: `0`
  - `go test ./... -count=1 -timeout=60m`: `0`
  - `go test ./cmd/lineledger -run TestServeStarts -count=1`: `0`
  - `web`: `npm ci` (`0`), `npm test` (`0`, 153 test files / 918 tests passed), `npm run typecheck` (`0`), `npm run build` (`0`, reports existing large-bundle warning; host Node prints engine warnings during `npm ci`)
  - `node --test tests/js/resizable-columns.test.js`: `0`
  - `python3 migration/check_parity_manifest.py`: `0`
  - `python3 migration/check_schema_map.py`: `0`
  - `git diff --check`: `0`
