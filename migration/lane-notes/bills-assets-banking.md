# Bills, payments, assets, banking, transfers and sales tax — lane notes

Compared the Laravel Livewire pages, controllers, actions, posters, jobs and exports with the Go services, HTTP handlers and Vue screens. Money stays in integer cents, posting goes through the ledger services, edit leases and company dates, and every page test drives a live `httptest` server through the page HTTP routes.

## Manifest rows (all marked implemented only with their own test)

- web.bills.index — compared `pages/bills/index` with `BillsView` and `GET /bills`; now paginates 25 rows, supports status/open/search filters and Laravel sort fields. `TestWebBillsIndexRow` proves pages 1–2, status, search, sort and section isolation. Laravel also renders a per-row print link; the Go list exposes the same print route.
- web.bills.show — compared the detail, lines, totals and post/pay controls; `TestWebBillsShowRow` proves draft/posted/partial/paid money, the two journal legs and exact balances.
- web.bills.create — compared vendor, number, reference, dates, memo and every line field; `TestWebBillsCreateRow` proves the reloaded document, period lock at post and duplicate/empty validation.
- web.bills.edit — `TestWebBillsEditRow` proves the editor's lease refusal (423) and the holder's token path, then reloads the exact new total.
- web.bill-payments.index — `TestWebBillPaymentsIndexRow` proves 25-row pagination, search, sort, open-bill options and the Vendors section gate.
- web.bill-payments.create — `TestWebBillPaymentsCreateRow` proves create-and-post, exact payable/bank legs, aging, employee-reimbursement payment through the Vendors page (as Laravel does) and a non-vendor refusal.
- web.bill-payments.edit — `TestWebBillPaymentsEditRow` proves the payment lease, in-place repost and void reopening the bill.
- web.bill-payments.show — `TestWebBillPaymentsShowRow` proves applications, exact amounts and the printable cheque PDF.
- web.bill-payments.batch — `TestWebBillPaymentsBatchRow` proves one payment per supplier and two concurrent batches over one bill sharing one payment entry.
- web.assets.create — `TestWebAssetsCreateRow` proves description, serial, location, category, dates, cost, life, auto-depreciation, status, notes, active flag and validation.
- web.assets.edit — `TestWebAssetsEditRow` proves the asset lease and that accumulated depreciation is never rewritten by an edit.
- web.assets.show — `TestWebAssetsShowRow` proves detail, idempotent monthly depreciation, lock-date refusal and disposal with proceeds/gain.
- web.transfers.index — `TestWebTransfersIndexRow` proves search, sort, 25-row pagination and Banking isolation.
- web.transfers.create — `TestWebTransfersCreateRow` proves both legs, cross-currency amounts, same-account/unequal refusals and lock date at post.
- web.transfers.edit — `TestWebTransfersEditRow` proves the draft lease and that a posted transfer cannot be edited.
- web.transfers.show — `TestWebTransfersShowRow` proves the detail and another company's 404. Laravel still uses the list row and editor as its show surface; the Go detail panel is an addition, not a difference in data.
- web.banking.register — `TestWebBankingRegisterRow` proves source filters, from/to opening and closing balances, running balances and section isolation.
- web.banking.review — `TestWebBankingReviewRow` proves the committed review queue, rule-covered badges, exclude/restore, bulk exclude/include, bulk categorize, the tax-coded expense split and the deposit split, the pay-bills picker and suggestion write, staged-import exclusion and the review lease. `TestFeatureBankingRow` covers transfer pairing: both legs, void, already matched, excluded, staged, same account, unequal amounts, other currency, other company, date gap, lock date. Laravel's split dialog caps a part's tax to purchase codes; the Go path does the same. Differences: Laravel's rule badge is a Livewire computed property on every render; Go returns `covered_rule_name` from the queue read, which is the same data.
- web.tax-returns.index — `TestWebTaxReturnsIndexRow` proves 25-row pagination, search, status and the Laravel Reports gate. Authentication change: these routes now require Reports, not Accounting.
- web.tax-returns.create — `TestWebTaxReturnsCreateRow` proves number, reference, exclusions and adjustments save in one request; excluded lines remain listed and flagged on reload; adjustment accounts are the agency payable first with “(no ledger entry)”, then other accounts with control/other-agency payables removed; duplicate numbers are refused.
- web.tax-returns.edit — `TestWebTaxReturnsEditRow` proves the return lease, a saved draft keeps its exclusions, and a filed return refuses further edits.
- web.tax-returns.show — `TestWebTaxReturnsShowRow` proves draft/filed/void states, the filed snapshot, void reason and two concurrent files of one return leaving exactly one filed.
- web.tax-returns.payments.create — `TestWebTaxReturnsPaymentsCreateRow` proves every field (number, method, reference, notes, net, interest/penalty/commission and each account) and the exact 675-cent journal, plus the missing-account, direction, zero-amount and unfiled-return messages.
- web.tax-returns.payments.show — `TestWebTaxReturnsPaymentsShowRow` proves detail, the payment lease on update/post/void, posted and void states, and a payment nested under another return answering 404.
- web.customers.statement — `TestWebCustomerStatementRow` proves the open-invoice preview (invoices, balance-forward row, adjustment, total due and aging tie-out) and the activity preview, print and isolation.
- web.payroll-cheques.print — `TestWebPayrollChequesPrintRow` proves a real PDF for the company and 404 for another company/missing cheque.
- export.document-payroll-cheque-pdf — `TestExportPayrollChequePDFRow` proves the single renderer and cheque-number filename.
- feature.banking — covered by `TestFeatureBankingRow`: pairing, reconciliation CSV/XLSX/PDF exports and the saved last-account preference. The Laravel “last bank account” was a per-user cache; Go stores the same preference in `user_preferences` (`banking.last_account`).
- feature.fixed-assets — `TestFeatureFixedAssetsRow` proves categories, register, monthly depreciation drafts (idempotent), disposal and lock dates.
- feature.purchases-ap — `TestFeaturePurchasesAPRow` proves purchase orders, bills, payments, pay-now expenses, vendor credits, employee reimbursements and the US 1099 summary.
- feature.tax-statutory — `TestFeatureTaxStatutoryRow` proves filing locks the agency period for later bills and the 1099 summary still renders.
- job.queued.process-bank-statement-import — `TestJobProcessBankStatementImportRow` proves `?async=1` stores the upload and answers 202 at once, the fenced worker parses/matches off the request (CSV auto-mapping), a malformed upload reaches visible `failed` with `error_message`, and a committed import is never posted a second time. The worker is retry-safe (dedupe key and lease) and bounded by the statement parser limits. Difference: the Vue import screen still calls the synchronous upload path; the durable path is available on the same route with `?async=1`.

## Authentication changes

- Tax return page routes moved from Accounting to Reports, matching `Section::forRouteName('tax-returns')`; tax agency/code writes moved from Accounting to Lists, matching the settings-list screens, while their read projections accept either Lists or Reports so a Reports-only filer can still open the return form. `TaxFiling`/`TaxPayment` service authorization follows Reports for staff and remains scope-gated for API keys; the legacy prepare/file/void return service follows the same Reports gate.
- New edit-lease resources `bank_statement_imports` and `tax_return_payments` were added to `edit_locks.resource` and `internal/editlock`. No route gained access: the review writes and tax payments now refuse a lease held by another member (423) and accept the holder's token like the other staff pages.
- No other permission was weakened. Bill payment, purchase, asset, transfer, register and statement routes keep their Laravel sections.

## New fields

- `cheque_lines`: `has_tax_override`, `tax_override_cents`, `has_secondary_tax_override`, `secondary_tax_override_cents`.
- `invoice_lines`, `credit_memo_lines`, `sales_order_lines`: the same four tax-override fields (the backup registry already classified them; the migration closes that gap).
- `companies`: `cheque_offset_x`, `cheque_offset_y` for cheque-stock calibration (points, -72 to 72), saved from Company settings and applied by the cheque PDF renderer.
- All are classified in `internal/backup/schema_fields.go`. No new table.

## Remaining Laravel differences and limits

- The Go cheque PDF is a voucher layout drawn by the shared document renderer, not Laravel's TCPDF pre-printed coordinate file; the calibration offsets move the voucher text but do not reproduce every Laravel field coordinate.
- Laravel's synchronous upload UI polls the job; the Go Vue import wizard still uses the synchronous path. Both accept the same file, and the durable path is the async query.
- Laravel's review screen loads every row; Go caps the review read at 1000 rows (the queue is a working set, and the other lists now paginate as Laravel does).
- The Go review pay-bills picker records the chosen allocations through the normal accept path instead of only storing a suggestion until a second accept; the stored suggestion is also written, so a reload shows the same choice.
- Excluded lines are kept in the draft preview with an `excluded` flag (Laravel keeps the same rows for the form) but are filtered out of the filed snapshot on read, so the API returns exactly the included lines.

## Mutation checks (copy outside the worktree, each compiled)

- Split total check inverted (`total != target` -> `total == target`): `TestWebBankingReviewRow` failed on the valid split.
- Bulk categorize count removed: `TestWebBankingReviewRow` failed (count 0, want 2).
- Review write lease removed: `TestBillingPagesEditLeasesRow` failed (200, want 423).
- Job failure marker removed from the worker: `TestJobProcessBankStatementImportRow` failed (no visible failed status).
- Accumulated-depreciation guard removed in `SaveAsset`: `TestWebAssetsEditRow` failed (accumulated rewound to 0).
- Transfer committed-import guard removed: `TestFeatureBankingRow` failed (staged pair returned 201).
- Excluded-line total guard removed: `TestWebTaxReturnsCreateRow` failed (collected included the excluded line).
- Tax filed-edit state rule removed: `TestWebTaxReturnsEditRow` failed (200, want 409).
- Tax payment total skipped the penalty: `TestWebTaxReturnsPaymentsCreateRow` failed (total 575, want 675).
- Tax payment component-account requirement removed: the same test failed (500/created instead of 400).
- Tax return section gate changed back to Accounting: `TestWebTaxReturnsIndexRow` failed (Reports-only member forbidden).
- List page size changed from 25: `TestWebBillsIndexRow` failed (10 items).
- Last-account preference read disabled: `TestFeatureBankingRow` failed (default account).
- Statement balance-forward row disabled: `TestWebCustomerStatementRow` failed (one row, want two).
- Review rule badge assignment removed: `TestWebBankingReviewRow` failed.
- Cheque calibration fields ignored in the PDF loader: `TestWebBillPaymentsShowRow` failed because the rendered PDF stopped changing with the offsets.
- The same-account and equal-leg pairing checks are redundant with `saveTransferInTx`; removing either one alone still left the downstream refusal. Removing both produced a posted same-account transfer and `TestFeatureBankingRow` failed. They remain as early, clearer errors and are exercised by `TestFeatureBankingRow`.
- Job failure marking was mutated on its own and later in the worker path; the worker mutation made `TestJobProcessBankStatementImportRow` fail with no visible failed status.

## Review corrections (finish-and-prove round)

- The `?async=1` import job was removed. Laravel dispatches `ProcessBankStatementImport` with `dispatchSync` at both call sites. The job parsed inside the write lock, could replace lines someone had already matched, lost the import if the server stopped before queueing, and ignored the mapping and profile.
- A Reports-only member could open a tax return but not get its edit lease.
- Bulk categorize and bulk exclude skip lines that are no longer in review, as Laravel does, instead of refusing the batch.
- Transfer pairing and the bulk actions check and finish the lease of every import they touch.
- A split expense takes the payee's name, does not invent a payee, and refuses a third-currency category on inflows too. The dialog has the tax code.
- Cheque offsets are points, allow Laravel's range, move the whole cheque, and apply to every cheque.
- A remembered bank account that was later retired locked the reconciliation page. A read no longer stores an account that does not exist.
- Lists return 25 rows a page but the screens had no pager, so older rows could not be reached. The screens read every page.
- Migration 1552 added four columns to invoice, credit memo and sales order lines that nothing wrote. It was removed; keeping a manual tax override on those lines is open.
