# Parity fixes 6B

## Authorization

No section changes. Laravel's `app/Enums/Section.php:102–105` places reimbursement bills in Employees and bill payments in Vendors, including employee reimbursement payments. Its reimbursement detail opens the Vendors Pay bills form with the reimbursement ID (`resources/views/pages/reimbursements/⚡show.blade.php:96`).

## PC6-01 and PC6-02

Laravel's asset form fills blank category-dependent fields when the category changes. It defaults to In service and leaves an optional in-service date blank. The Vue form and Go save now follow those defaults. Legacy active and fully depreciated records remain included by the In service filter.

## PC6-04

The Pay bills form now sends the employee reimbursement payment type with an employee payee. The existing company-scoped posting path uses the reimbursement payable account.

## PC6-05

The Bills and Cheques line account selectors now use the shared purchase-tax default validator. An existing line tax takes precedence. Cheque AR/AP lines use the contact picker and clear tax, following the Laravel cheque form.

## PC6-07

Laravel's transfer index and show page read names from the related accounts and amounts and currency codes from the transfer. The staff API adds account labels and stored currency codes to both responses. The Vue list shows both legs. The detail also shows a cross-currency home value and links the posted journal. The API v1 response is outside this change.

## PC6-13

Laravel's trial balance filters accounts by their type, sums the rows that remain and opens the general ledger from fiscal-year start through the as-of date. The shared staff report builder now supplies the filtered rows and totals and drills for both code and name. Existing fiscal and cumulative queries still work, and the form exposes the balance calculation mode separately.

## PC6-14

`internal/web/item_history.go` already paged at 50, sorted by movement date and public ID descending, and returned the reversal flag and source public ID. `web/src/views/ItemHistoryView.vue` already displayed reversal badges and requested the next page. The page now links bill, reimbursement, invoice, credit memo and sales receipt sources. When a source lacks its own page, the movement's company-scoped journal entry provides the link when available.

## PA5-06

Laravel's `TaxReturnFigures::ledgerOnlyLines` excludes both collected/paid buckets and keeps the payable-account effect on payments, opening entries and earlier adjustments. `PreviewTaxFiling` returns that separate live list from the same calculation as the reconciliation. The create/edit preview and draft detail render it below the return lines. Filed returns continue to display their stored figures, as Laravel's detail only supplies this list for a draft.

## PC6-03 remaining interaction

Laravel's `OpenBillMatcher::forLines` offers outflow candidates with an exact open balance for the selected payee. The row's Record as select uses the existing Banking open-bill endpoint for role, company, status, currency and live balance, then offers exact matches. Add submits the selected bill or an existing suggested allocation to the statement recording endpoint. The separate Pay bills panel still supports manual allocations.

## PC6-15

Laravel's `CheckLedgerIntegrity` gathers issues by company and sends one alert. The Go scheduler now enrolls each night's company runs in one transaction. A lease holder saves pending findings with its terminal anomaly outcome. A later tick can resume a partially processed window and finalizes its digest after remaining leases/retries settle. Enqueueing the per-recipient copies and removing the pending findings share one transaction. A window-wide outbox key prevents duplicate digests, including after a recipient change. The existing 04:00 UTC and startup cadence remains. A retryable failed company run can defer dispatch until the next tick. A company enrolled after a digest was queued can still be checked, but the original digest remains final.

## Regression checks and deliberate breaks

- PC6-01 and PC6-02. `FixedAssetsView.test.ts` selects a category and then a second category with four different usable defaults. Removing the category handler failed the new form test. `TestParityRowsAssetsIndex` verifies the new empty date and default status and includes a stored legacy active row in the In service filter.
- PC6-04. Removing `payment_type` from the form failed the employee payment test. The existing staff HTTP test in `billing_pages_rows_test.go` independently posts this payment type to a real employee reimbursement.
- PC6-05. Removing the keep-existing-tax rule in either form failed its Vue test when a second account offered a different eligible tax.
- PC6-07. Removing the detail's recorded foreign currency code failed `TransfersView.test.ts`. `TestParityRowsTransfers` checks both staff responses against a transfer with stored USD and CAD amounts.
- PC6-13. The filtered report test checks the sole surviving row and debit and credit totals, both GL drill parameters, a CSV link, XLSX hyperlinks loaded back out of the workbook, and the PDF URI annotation.
- PC6-14. Disabling source links failed `ItemHistoryView.test.ts`. Existing reversal and next-page assertions continued to pass.
- PA5-06. Removing the ledger-only component from draft detail failed `TaxReturnsView.test.ts`. `TestWebTaxPaymentJournalLines` checks a posted remittance appears in the subsequent draft period with its journal ID and signed payable effect.
- PC6-03. Removing the exact match filter failed the inline selector test because an open bill for a different amount appeared.
- PC6-15. `TestNightlyIntegrityDigestWaitsForRetryAndIncludesBothCompanies` checks a first failed attempt, both sets of issues in one recovery digest, a second tick and the next night. `TestIntegrityDigestGoesToEveryAdminOnce` checks one copy per recipient and a repeat enqueue.

## Review of the previous run (this run)

- Applied `check6b-sol.patch` on `efdd4b1b` with `git apply` (clean) and read every change against Laravel before building on it.
- PC6-04 payment type: Laravel sends `BillType::Reimbursement` (`'reimbursement'`); the Go staff path stores the same concept as `employee_reimbursement` (see `normalizedBillType` callers in `internal/ledger/purchasing_ap.go`), and `BillPaymentsView.vue` now posts `employee_reimbursement` for Type Employee and `vendor` otherwise. Editing keeps the type because the form seeds `contactRole` from the stored `payment_type`. The section stays Vendors for the form, with the reimbursement payable account used at posting. Deliberate break: deleting the `payment_type` line from `buildPayload` fails `posts the reimbursement payment type when paying an employee`; restoring passes.
- PC6-07 currencies: Laravel stores `from_currency_code`/`to_currency_code` as the foreign code or null for home currency (`TransferPoster::buildTransferLines`), and the show page falls back to the company currency. Go stores the same way (`foreignTransferCode` in `internal/ledger/transfer_currency.go`), and the staff projection in `projectStaffTransfer` fills the home code when the stored code is empty, so the list and detail show the recorded codes. Deliberate break: forcing the projection to the home code fails `TestParityRowsTransfers/staff cross-currency transfer projection` (ToCode becomes USD instead of CAD); restoring passes.
- PC6-13 export links: the page drill uses fiscal-year start through the as-of date (`fiscalStart` matches Laravel's `fiscalYearStartFor`). Exports carry the drill as a CSV `text (url)` cell, an XLSX hyperlink and a PDF URI annotation, as this task requires. Deliberate break: blanking `Drill.ExportURL` fails `TestParityRowsReports` on the CSV link; restoring passes.
- Tax return ledger-only lines: Laravel's `ledgerOnlyLines` holds only the payment, adjustment and opening buckets, and a line its classifier cannot place (both a debit and a credit) is dropped before the list is built. The previous run also listed those unclassified lines; `calculateFiling` now skips bucket `""` for the ledger-only list. The draft detail already routes through `PreviewTaxFiling`, so the saved-draft page shows the live list.
- PC6-15 retry hold-back: `flushIntegrityDigests` only finalizes a window when no enrolled run for it is queued, failed-but-unfinished, or running with attempts left or a live lease, so a company that will be retried holds the digest back without silencing the others once it settles. Added `TestNightlyIntegrityDigestSurvivesTerminalFailure`: a company that fails with no attempts left has no findings and does not block the digest for the others. Deliberate break: removing `'failed'` from the unfinished statuses makes the first tick send the digest early and fails `TestNightlyIntegrityDigestWaitsForRetryAndIncludesBothCompanies` (`outbox before retry = 1, want 0`); restoring passes.
- A company enrolled for a window after that window's digest was already queued keeps the original digest as that night's single email; its run is still checked and logged. This is the one deliberate difference from a literal read of Laravel's single run, kept because the dedupe key is window-wide and a second email would break the once-per-night guarantee.

## Review corrections

- The nightly digest is taken out. The scheduler ticks only at 04:00 and at startup, so one company whose check has to be retried would hold every other company's alert for a day, and the findings of a company enrolled after the digest was queued would be dropped without an email. The committed email per company and night stays; Laravel sends one for all companies.
- Trial balance links are on the page only. Laravel's CSV, Excel and PDF files have none.
- `ledger_only_lines` is not an input field of a tax return.
- 23 of the reviewer's 53 deliberate breaks survived and two did not compile. Tests are in `parity_fixes_6b_review_test.go` and the page tests. Three still change nothing: a journal line with both a debit and a credit cannot be saved, the pay-a-bill choice is cleared twice, and the asset form sets its status again when it opens.
