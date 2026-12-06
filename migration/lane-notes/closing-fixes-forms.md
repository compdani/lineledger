# Closing forms, lists and cleanup

## Access

Staff can delete their own account when every company they solely own is soft-deleted. The sole-owner guard still applies when `deleted_at` is empty. Account deletion removes the departing user's memberships. The Go site-admin Restore action clears `deleted_at` and makes surviving memberships usable again without assigning a replacement owner, so restoring a company after its sole owner deletes their account can leave it ownerless. Laravel's `app/Actions/Companies/RestoreCompany.php` also restores the company without creating memberships. The Go admin detail warns about a deleted ownerless company before Restore.

Staff with existing access to the uncapped lists can now see eligible records that were previously past the cutoff. The recurring picker also exposes the selected contact's two default IDs to staff who already have access to the recurring form options. The inventory page uses the Inventory section, and the all-item cursor retains the existing Inventory or Lists rules and cost redaction.

## Tax defaults and document labels

| Finding | Laravel source | Change and evidence |
| --- | --- | --- |
| C NEW-2, purchases | `app/Models/TaxCode.php` (`defaultsForPurchases`, `usableDefaults`) and the Bills, Purchase Orders, Vendor Credits and recurring Blade forms | Active purchase-only or both codes qualify. A usable secondary moves to primary. Choosing an item replaces both tax codes, including an empty pair. Bill contact defaults fill blank primary slots only. Purchase order and vendor credit contact defaults already used the purchase rule. Cheque account defaults already used it. `BillsView.test.ts` drives vendor and item changes, checks a second distinct usable default cannot override a chosen tax on contact change, and checks the saved payload. |
| C NEW-2, sales | `app/Models/TaxCode.php` (`defaultsForSales`), invoice Blade `lineHasPrice`, and estimate, sales order, credit memo, and sales receipt Blade forms | Apply the sales-side rule to contact and account defaults and to item pairs. Invoices keep an existing nonzero price and pair. Estimates, orders, credit memos and sales receipts replace the pair on item change. Sales receipts apply it to bundle components as well. `salesLineDefaults.test.ts` covers promotion, clearing and preserving priced lines. |
| C NEW-3 | `resources/views/pages/journal/⚡form.blade.php`, `lineAccountChanged` | Journal account defaults fill a blank tax without filtering it. `JournalEntriesView.test.ts` asserts a sale-only default is used and an existing different valid journal tax is preserved. |
| C NEW-4 | `resources/views/pages/recurring/⚡form.blade.php`, `applyContactDefaults` and inline contact creation | Existing contacts apply default terms and usable primary tax to blank lines. The server adds only the two default IDs to the contact projection. The inline creation path applies the returned record's defaults before saving, which normally keeps the choice because a name-only new contact has neither default. `RecurringDocumentsView.test.ts` exercises both kinds and preserves an explicit tax. `TestRecurringDocumentOptionsAreCompleteAndCompanyScoped` checks the scoped options projection. |
| C NEW-5 | Bill, tax return, reimbursement, invoice, credit memo and pay run Blade views and document status enums | Use Draft and Void on the applicable pages and badges. Laravel uses Voided for journals, generated journals and stock adjustments, so those labels retain that wording. The shared financial document PDF has no document status badge. Its payment schedule has its own milestone statuses. Both pay stubs use a preview notice, and the retired donation-receipt PDF is outside US scope. Existing rendered Vue status assertions cover the changed bill, invoice, deposit, tax and payroll labels. |

## Inventory, reconciliation and row limits

- D N-01 and N-02. The Laravel inventory index filters tracked items, searches name and SKU, treats an unset or equal reorder point as outside the Low filter, and totals the rounded values of all tracked items. The adjustment index searches adjustment number and notes and sorts by date then ID descending. The Vue pages request 25-row server pages by passing `page` on the staff routes. The all-item cursor still serves the catalog and adjustment pickers. The inventory HTTP test covers filtering, two pages, ordering, totals and tenant isolation. The API v1 and AI inventory callers continue to use their own route and list implementations.
- D N-04. `app/Models/BankReconciliation.php` is the only Laravel model with an attachment purge in its `deleting` hook. `SecurityLog`, `AccountingAuditLog` and `GuardsPostedDeletion` have deletion guards. The reconciliation delete transaction clears the file field and deletes the attachment row. PocketBase removes the file on successful commit, and rollback preserves it. A generic attachment upload rechecks that the parent exists in the write transaction so a concurrent cancel or undo cannot leave a new orphan. `TestBankReconciliationCancelAndUndoPurgeAttachments` proves rows and protected files are removed and that a failed deletion preserves both.
- A N-04. Laravel's bill-payment form loads every open bill, and its credit panel sums that apply table. `TestWebBillPaymentOptionsIncludeMoreThan500OpenBills` checks the full 501-row list and its exact open balance.
- Other silent read caps removed from staff bill-payment options and applications, sales and receipt options, reimbursement options, shared reference rows, other names, asset categories, attachment lists, payroll profiles, nonprofit options, tax lists/options/payments, currencies, bank statement review, and employee portal time entries used for daily and monthly totals. The portal only returns the signed-in employee’s entries, as in Laravel. Company-scoped relation filters replace capped contact and agency ID expansion for document search. The count query uses the same joins as row loading, and a test covers 1,001 matching payee names. Removed caps on the ledger readers used for bill, invoice and credit memo posting; receipt and bill-payment applications used for posting, void, refund, repost and document projection; and document line loading for display and repost.
- Remaining 200/500/1000 bounds are the positive caller-specified estimate page limit (the staff route requests every result before paging), expense page size, QuickBooks preview/file size caps, stored bank import diagnosis and match history bounds, explicit write limits (document lines, items in batch actions, bundle components, memo/description lengths), integrity batching, sequence retry loops, and transaction retries. These are explicit limits or concern history and previews rather than silently truncating a picker, total or posting. The currency settings cap was removed even though the supported currency set fits under 500.

## Identity, password screening and manifest

- B N-4. The Laravel profile modal simply deletes the user. Go retains its live-company owner guard and excludes only rows with a deletion timestamp. `TestProfileDeletionIgnoresSoftDeletedCompanies` uses a signed-in owner with step-up, verifies the live refusal, and retries successfully after soft-deleting the company.
- B unconfirmed. `TestPasswordScreeningSendsOnlyPaddedPrefix` checks that the provider request sends the generic `pwned-passwords-client` User-Agent along with padding and just the hash prefix. `TestPasswordScreeningRefusesRedirects` checks that a 302 produces only one request against the local transport stub. No provider call was made.
- D N-05 and N-06. The manifest checker validates the path before the optional fragment on every effective `go:` or `web:` target. Web paths are relative to `web/`. The initial check reported 301 nonexistent paths including older Vue placeholders, the moved API package, and feature/package targets. All reported rows now point to repository paths. The integrations-mail feature links `internal/maintenance/notification_parity_test.go`.

## Verification

All final checks use the requested build cache and the existing worktree. The initial web run found two expectations with old status text. After updating them, all 133 Vitest files passed with 778 tests. The initial attachment test found that a stock PocketBase record deletion left the file behind. The file-field change and rollback proof passed after that correction.

| Deliberate change | Expected regression and exit |
| --- | --- |
| Restore unfiltered bill item defaults or the raw vendor default, independently | Bill form tax-default test failed each run, exit 1 each. |
| Restore an unfiltered sales item pair | Sales item promotion/clearing test failed, exit 1. |
| Filter journal account defaults to the purchase side | Journal default test failed, exit 1. |
| Skip recurring terms or overwrite a chosen recurring tax, independently | Recurring invoice and bill contact tests failed, exit 1 each. |
| Suppress recurring contact terms in the options payload, or skip defaults on inline creation | Options projection or inline creation assertion failed, exit 1 each. |
| Show Prepared on draft returns or Voided on bills, independently | The corresponding Vue status test failed, exit 1 each. |
| Include untracked inventory rows, ignore SKU search, use an inclusive low-stock threshold, or sum the filtered inventory | Matching inventory assertions failed, exit 1 each. |
| Drop adjustment date ordering or order by ascending ID | Both would misorder rows and both tests failed, exit 1 each. |
| Delete attachment rows without clearing the file field | Both cancel and undo left the protected file behind in the test, exit 1. |
| Set a 500 limit on open bills | Apply options dropped to 500 and the credit summary dropped to 50,000 cents, exit 1. |
| Set a 500 limit on the employee time list | May disappeared after 500 newer June entries, exit 1. |
| Count payments without the relation join | The payee search returned HTTP 500 while counting matching rows, exit 1. |
| Count a deleted company in the sole-owner guard | The eligible account deletion returned 409, exit 1. |
| Send an empty User-Agent or remove the redirect refusal | Header and redirect tests failed separately, exit 1 each. |
| Invent a nonexistent `go:` or `web:` manifest path | Each scheme produced a missing-target error, exit 1 each. |

The deliberate break variants were temporary. The Vue and manifest mutations were restored in place and the Go mutations used compilation overlays.

| Required command | Exit |
| --- | --- |
| `gofmt -l cmd internal migrations` | 0, no files listed |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `npm ci` | 0 |
| `npm test` | 0, 778 tests |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `git diff --check` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |

The worktree remains at base `771232a3`. No migrations were needed.
