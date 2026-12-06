# Parity fixes 5 — PA5-05, 02, 04, 06, 07, 08, 09, 10

Baseline `4978d339c56eb2eaf2d19b2520b57ebd496c322a`, confirmed with `git log -1`. Worktree-only edits, no commits, no live services. Findings fixed in the requested order; other workers' areas (inventory, deposits, receipts, statements, reminders, accounts, cheques, assets, bank memos, payroll, sales reports, insights, report exports) are not touched except where a fix below says so.

## PA5-05 — tax payment form direction, defaults, account lists and posting

**Laravel source.** `resources/views/pages/tax-returns/⚡payment-form.blade.php`:
`mount()` (`:44-67`) sets `direction` from `taxReturn.net_cents >= 0 ? Outgoing : Incoming`,
`payment_date` from `company->currentDateTime()->toDateString()`, `payment_no` from
`DocumentNumberGenerator` (`TRP`), `net_amount` from `Money::fromCents(abs(net_cents))` and
the default bank from the first active bank account ordered by code. The heading (`:194-199`)
is “Record tax payment”/“Record tax refund”; the amount label (`:254-258`) is “Net tax
payment”/“Net tax refund”; penalty and commission inputs exist only for outgoing
(`:260-297`); the interest label is “Interest paid”/“Interest received” and its account list is
`expenseAccounts` for outgoing and `incomeAccounts` for incoming (`:299-329`). The total
(`:95-103`) is net + interest for a refund and net + penalty + interest + commission for a
payment. `save()` validates the number (unique per company, max 40), date, bank account
(subtype `bank` in the company), optional payment method, money strings, component accounts
required when their amount is positive, and lengths (`:112-199`). `TaxReturnPaymentPoster`
(`app/Services/Posting/TaxReturnPaymentPoster.php:21-34`, `:79-152`) posts outgoing as DR tax
payable + penalty + interest + commission / CR bank and incoming as DR bank / CR tax payable
and interest income, and refuses penalty/commission on a refund. The API v1 rules are
`StoreTaxReturnPaymentRequest`/`UpdateTaxReturnPaymentRequest` (direction required, bank
subtype, 0..999999999999 cents, component accounts required when set, penalty/commission
outgoing-only).

**Fix.**
- `internal/web/tax_returns_page.go`: the tax options payload now carries `today` from
  `ledger.CompanyToday(tenant.Company)`, so the payment form's default date is the company's
  date, not the browser's.
- `web/src/views/TaxReturnsView.vue`: the payment form initialises the direction from the
  filed return's `net_cents`, the net amount from `abs(net_cents)`, the number/date/bank from
  the options, and switches headings, net/interest labels, the interest account list
  (expense for outgoing, income for incoming), the penalty/commission visibility, the account
  placeholders and the submit button per direction. It shows the Laravel “Total moving through
  bank” total, clears outgoing-only accounts when the direction flips, requires each component
  account when its amount is set, refuses negative/out-of-range components and a zero total,
  and sends penalty/commission as zero on a refund.
- `web/src/payroll/api.ts`: `TaxReturnOptions.today` added.
- `web/src/i18n/en.ts`: the direction-specific labels and validation messages.
- Detail/payment pages now load the company chart (`listAllAccounts`) so the account lists are
  populated outside the index tab.
- `internal/ledger/tax_payments.go` already refused a non-bank bank account, incoming
  penalty/commission, missing component accounts and amounts outside `0..999999999999`; the
  new API and page tests pin those refusals, so no server rule was weakened or invented.
  Component accounts stay any in-company account, exactly as Laravel's request rules allow.

**Test.**
- `web/src/views/TaxReturnsView.test.ts` →
  `mounts a refund in the incoming direction with the absolute net and income interest accounts`
  (heading, incoming direction, 250.00 prefill, company date 2026-04-15, no penalty/commission,
  income account list) and
  `records a payment with penalty, interest and commission against expense accounts`
  (100.00 + 10.00 + 5.00 + 2.50 = 117.50 and the payload sends 10000/1000/500/250 cents with
  the three expense accounts).
- `internal/web/postingtest/tax_payment_lines_test.go` → `TestWebTaxPaymentJournalLines`
  posts an outgoing payment and a refund through the staff routes and compares every journal
  line in cents: outgoing 500 DR tax payable, 100 DR penalty, 50 DR interest, 25 DR commission,
  675 CR bank; refund 300 DR bank, 250 CR tax payable, 50 CR interest income. It also proves
  the page refuses an incoming penalty, an outgoing penalty without its account and a non-bank
  bank account. `TestWebTaxReturnsPaymentsCreateRow` continues to cover the field-level save
  and now asserts the options `today` is `ledger.CompanyToday`.
- `internal/apiv1/tax_return_payments_test.go` →
  `TestTaxReturnPaymentV1DirectionAccountsAndBounds` proves API v1 totals (675 outgoing, 300
  refund), the exact posted legs, and 422 refusals for incoming penalty/commission,
  missing component accounts, a non-bank bank account, negative net, net over
  999999999999 and an unknown direction. The existing golden/lifecycle tests still cover the
  field set and the posted/voided states.

**Mutation.** Confirmed in the full copy `/private/var/.../opencode/ll-parity5-fix` (baseline
passing): seeding every payment as `outgoing`, using `net` instead of `abs(net)`, leaving the
interest list on `expenseAccounts`, deleting the incoming penalty/commission guard, deleting
the `bank` subtype check in `saveTaxPaymentFields`, deleting the component-account requirement,
and removing the options `today` each failed a named test (the refund/prefill Vue tests,
`TestWebTaxPaymentJournalLines` and `TestWebTaxReturnsPaymentsCreateRow`). The guard and
subtype mutants are exercised with `post:false`, so the save path itself is the refusal being
tested rather than the poster.

## PA5-02 — budget fiscal month labels and default fiscal year

**Laravel source.** `resources/views/pages/budgets/form.blade.php`:
`currentFiscalYear()` (`:76-82`) parses `company->currentDateTime()` and returns
`now.year` when `now.month >= fiscal_year_start_month`, else `now.year - 1`. `monthLabels()`
(`:152-161`) builds the twelve short labels from `CarbonImmutable::create($fiscal_year,
$startMonth, 1)->addMonths($m - 1)`, so a July year reads Jul…Jun. The grid binds column `m`
to `month_{m}_cents` (`:330-343`), and the report loader in Go already treats
`month_1_cents` as the fiscal start month (`internal/reporting/budget.go:51-57`,
`:178-186`, `BudgetSeed` `:304-322`).

**Fix.**
- `internal/web/report_budgets.go`: new `GET /companies/{slug}/budgets/options`, behind the
  same Reports section gate as the rest of the budget route, returning
  `fiscal_year_start_month`, `today` from `ledger.CompanyToday` and
  `default_fiscal_year` computed exactly like Laravel's `currentFiscalYear()`.
- `web/src/budgets/api.ts`: `BudgetOptions` and `options(slug)`.
- `web/src/views/BudgetsView.vue`: loads the options with the form, defaults a new budget's
  `fiscal_year` to `default_fiscal_year`, and builds the twelve headers by rotating the short
  month names from `fiscal_year_start_month` (no browser date, no hard-coded Jan…Dec). Column
  `m` still writes `months[m]` → `month_{m+1}_cents`, so stored budgets keep meaning month 1 =
  fiscal start. Copy-from and the edit hydrate keep the stored month array untouched; the
  list shows no months; the budget reports, print and CSV already derive their labels and
  buckets from `fiscal_year_start_month` (`internal/reporting/budget.go`), which the new test
  pins.

**Test.**
- `web/src/views/BudgetsView.test.ts` →
  `anchors the month grid and the default year to the company fiscal year`: July fiscal year,
  company today 2026-02-15 → default year 2025; headers Jul…Jun; a 1,000.00 first-column entry
  saves as `months[0] = 100000`.
- `internal/web/report_budgets_test.go` → `TestBudgetDefaultFiscalYear` pins the rollback with
  fixed dates: 2026-02-15 with a July start → 2025, 2026-07-01 → 2026, 2026-11-29 with a
  December start → 2025.
- `internal/web/postingtest/budgets_test.go` →
  `TestBudgetsOptionsUseCompanyFiscalAnchor`: `/budgets/options` returns the company's July
  start and `ledger.CompanyToday`; `/budget-overview` prints Jul…Jun labels for the same
  company; `/companies/other-parity/budgets/options` is 404 for a member of another company.

**Mutation.** Confirmed: removing the `year--` rollback failed
`TestBudgetDefaultFiscalYear`, hard-coding `fiscal_year_start_month` to 1 failed
`TestBudgetsOptionsUseCompanyFiscalAnchor`, and restoring the fixed Jan…Dec labels or the
chosen default year each failed the `BudgetsView` anchor test. The rollback is unit-tested with
fixed dates (2026-02-15/July → 2025) so it does not depend on the day the suite runs.

## PA5-04 — Laravel-named status filters on every list

**Laravel source.** `app/Enums/TaxReturnStatus.php:9` stores `void` and `:4` `draft`; the tax
return index (`resources/views/pages/tax-returns/⚡index.blade.php:27-34`, `:57-61`) filters by
those exact values. The same naming mismatch exists wherever the port stores `voided`: bills
(`⚡index.blade.php:60-65`, `BillStatus::Void`), invoices (`:61-67`), credit memos
(`:57-60`), reimbursements (`:58-63`) and pay runs (`PayRunStatus::Void`, nine statuses
including `calculated` and `paid`). Journal entries already name the filter `voided`
(Laravel `⚡index.blade.php:60-63` and the port's `is_posted`/`voided_at` switch); vendor
credits, expenses, donations, grants and purchases/sales orders already store the Laravel
names. A full sweep of every list Vue with a status select found no other mismatch:
`BillsView`, `InvoicesView`, `CreditMemosView`, `ReimbursementsView`, `PayRunsView`,
`TaxReturnsView`, `JournalEntriesView`, `VendorCreditsView`, `ExpensesView`,
`DonationsView`, `GrantsView`, `EstimatesView`, `SalesOrdersView`, `PurchaseOrdersView`,
`FixedAssetsView`, `TimeEntriesView`, `TimeOffRequestsView`.

**Fix.**
- New `internal/web/list_status.go`: `laravelListStatus(collection, status)` maps the names
  Laravel offers to the stored values — `tax_returns`: `draft → prepared`, `void → voided`;
  `pay_runs`, `bills`, `invoices`, `credit_memos`: `void → voided`; everything else is
  unchanged, and the stored name still passes through for old links.
- `internal/web/tax_portal.go`, `internal/web/payroll.go`,
  `internal/web/subledger_docs.go` and `internal/web/reimbursements.go` call it on their
  list filters.
- Vue selects now submit Laravel's names: `BillsView`, `InvoicesView`, `CreditMemosView`,
  `ReimbursementsView` use `void`; `PayRunsView` uses `void` and adds Laravel's `calculated`
  and `paid` options; `TaxReturnsView` already used `void` and its badge now says “Void”.
  New i18n labels `documentStatusVoid` and `payrollStatusVoid`.
- API v1 already translated `draft`/`void` (`internal/apiv1/tax_returns.go:190-197`), so the
  staff pages now match it.

**Test.** `internal/web/postingtest/list_status_filters_test.go` →
`TestLaravelNamedVoidListFilters`, one named subtest per list: `tax returns` (`status=draft`
and `status=void` each return the one matching row), `bills`, `invoices`, `credit memos`,
`reimbursements`, `pay runs` (`calculated`, `paid` and `void` filters). Every subtest also
keeps `status=voided` working, and the tax subtest proves another company's list is 404.

**Mutation.** Confirmed: deleting the tax-return `void → voided` case, the `pay_runs` case,
the bills/invoices/credit-memos case, and the reimbursements helper call each failed the
matching named subtest in `TestLaravelNamedVoidListFilters`.

## PA5-06 — tax return/payment list and detail columns

**Laravel source.** `resources/views/pages/tax-returns/⚡index.blade.php:95-112` prints
Collected, Paid and Net beside each return. `⚡show.blade.php:305-344` prints the adjustment
table (type, account code/name, memo, “No ledger entry” versus “Posted on filing”, amount) and
the posted adjustment entry (`:339-344`), `:346-356` prints the reconciliation component,
`:358-366` prints the filing reference and notes, and `:368-410` prints payments with date,
payment #, direction, net, add-ons and total. `⚡payment-show.blade.php:24-45` heads the page
“Tax payment”/“Tax refund” with the return number, agency, date, status, GL entry and
reference; `:80-140` prints the bank/method/direction cards and the net, penalty, interest and
commission rows with their account codes plus “Total through bank”; `:142-157` prints notes and
the posted/voided stamps.

**Fix.** `web/src/views/TaxReturnsView.vue`:
- Index: new Collected and Paid columns beside Net (Laravel order).
- Return detail: filing-reference badge and filed date in the header; the lines table gains
  the document label and links the entry number to the journal entry; a new adjustments table
  (type, account label, memo, ledger status against the agency payable account, amount) with
  the posted adjustment entry link; a new two-column reconciliation block using the same
  return/ledger rows and difference keys Laravel builds (`return_collected_cents`,
  `return_itc_cents`, `return_other_cents`, `opening_cents`, `opening_entries_cents`,
  `payments_cents`, `collected_cents`, `itc_cents`, `excluded_cents`,
  `prior_adjustments_cents`, `unclassified_cents`, `closing_cents`, `to_post_cents`,
  `projected_cents`, `difference_cents`, `accepted_difference_cents`); the return notes; and
  the payments table with direction, net, add-ons and total.
- Payment detail: direction-specific heading, return/agency/date line, status, GL-entry link,
  reference badge, bank and payment-method cards, direction, and the net/penalty/interest/
  commission/total table with each component’s account code, plus notes and posted/voided
  stamps.
- `web/src/payroll/api.ts`: `TaxFiling.adjustment_journal_entry_id` added (the server already
  returns it under that key).
- Detail and payment pages now load the chart, so account codes resolve. No server payload
  changed: `internal/ledger/tax_filing.go:396-415` already returned adjustments, the snapshot
  and reconciliation, and `ReadTaxPayment` already returned every component and account id.
  The reconciliation's optional “also on this account, not part of the return” line list is
  not rendered: the Go `TaxFiling` payload does not carry `ledgerOnlyLines`, only the
  `unclassified_cents` total that the rendered ledger column shows. Everything else in the
  Blade component (both columns, the difference band and the accepted-difference note) is
  present.

**Test.** `web/src/views/TaxReturnsView.test.ts` →
`shows the filing reference, adjustments, posted entry, reconciliation and notes` (REF badge,
notes, adjustment kind/account/memo/ledger status/amount, posted entry #44, reconciliation
heading and signed payment row, document label on the line) and
`shows the payment net, add-ons, account codes and GL entry` (Tax payment heading, net
1,000.00, penalty 10.00 with 5000 code, interest, commission, total 1,017.50, bank “1000 —
Chequing”, method, GL entry #77, reference and notes).

**Mutation.** Confirmed: removing the Collected/Paid cells failed the list test; hiding the
adjustments block failed the detail test; blanking the penalty account code failed the payment
detail's per-row `tax-payment-penalty-code` assertion; and emptying the reconciliation ledger
rows list failed the detail test's “Payments and refunds” assertion.

## PA5-07 — vendor activity vendor credits, types, numbers, memos, voids and links

**Laravel source.** `app/Services/Reporting/VendorActivityBuilder.php:40-56` lists nine
document types, including `VendorCredit::class => ['label' => 'Vendor Credit', 'table' =>
'vendor_credits', 'number' => 'vendor_credit_no']`; `hydrate()` (`:117-146`) substitutes the
document's number and memo over the entry's, flags `voided_at`, drops the entry that reversed
a void (`:77-84`), computes the amount as `max(SUM(debit), SUM(credit))` over the vendor's
lines and drills to the source document through `SourceLinkResolver::urlFor`
(`:72-107`, `:127-130`). `ContactStatementBuilder::DOCUMENT_META` (`:38-48`) is the narrower
customer/contact equivalent: invoice, receipt, credit memo, cheque, deposit, bill and payment
(with the payment label “Payment”), and bills/credits reach it through the A/P control account.

**Fix.**
- `internal/reporting/vendor_activity.go`: the document map is now
  `vendorActivityDocuments` with the missing `vendor_credit → Vendor Credit /
  vendor_credits / vendor_credit_no` row. A new `vendorActivityDrill` links the document
  itself (bills, bill payments, cheques, expenses, vendor credits, deposits, invoices,
  receipts, credit memos) and falls back to the journal entry for a manual entry, matching
  `SourceLinkResolver::ROUTES`.
- `internal/reporting/contact_statement.go`: the shared map was split into
  `contactStatementDocuments`, exactly Laravel's seven types (no expense, no vendor credit),
  with the “Payment” label for a bill payment and document drill targets; a vendor credit on
  the A/P account therefore stays a journal row there, as it does in Laravel.
- The existing row maths is unchanged and verified by the test: amount = max(vendor debit,
  vendor credit) in cents, `is_void` from the entry's `voided_at`, one row per vendor/entry,
  the voiding reversal excluded. The oracle report test `TestReportingFixture` continues to
  compare the whole table against Laravel's fixture.

**Test.** `internal/web/postingtest/vendor_activity_test.go` →
`TestVendorActivityVendorCreditRow` posts VC-000007 “Returned goods” and VC-000008 “Voided
goods”, voids the second, and asserts two rows: the live row is type “Vendor Credit”, No.
“VC-000007”, memo “Returned goods”, 100.00, not void, drilled to
`/companies/parity-co/vendor-credits/{id}`; the voided row carries its own memo and `void: true`;
the reversal pair does not add rows. It then proves the contact statement keeps the vendor
credit as a “Journal” row (Laravel's narrower map) while still numbering it.

**Mutation.** Confirmed: removing the vendor-credit map row, forcing the journal drill,
adding vendor credit to the contact-statement map, and changing the amount to the debit side
each failed `TestVendorActivityVendorCreditRow`.

## PA5-08 — reimbursement PDF label, terms/due date, reference and memo

**Laravel source.** `resources/views/pdf/bills/bill.blade.php:8-10` chooses the title
“Reimbursement”, the number label “Reimbursement #” and the party label “Pay To” for a
reimbursement; `:100-117` wraps the Terms and Due Date table and the vendor-reference box in
`@unless ($isReimbursement)`. The rest of the bill view prints the company header, date/number,
vendor box, qty/item/description/tax/price/amount table, Subtotal, each tax, Total, and Paid
and Balance Due only when `amount_paid_cents > 0`; it prints no memo or vendor message.

**Fix.** `internal/reporting/document_load.go`:
- A reimbursements document uses the “Pay To” party label.
- The reimbursement skips the Due Date detail, the Terms link and the vendor-reference box.
- Bill and reimbursement PDFs no longer print the memo/vendor message, a line discount or
  markup, or a document-discount total, and line taxes show the tax code's label (name + rate)
  like `taxCode->label()`.
- Bill and reimbursement totals show Paid and Balance Due only when `amount_paid_cents > 0`,
  with the balance folding in reconciled cents and no separate Reconciled line. Invoice PDFs
  keep their existing Airy/standard totals.
- Bills and purchase orders no longer print an unrelated “Payment Method” line.
- The vendor-reference label is now “Reference” (the Blade's heading).

**Test.** `internal/web/postingtest/bill_po_pdf_fields_test.go` →
`TestBillReimbursementAndPurchaseOrderPDFFields`: a vendor bill prints “Vendor”, “Terms Net
30”, “Due Date 12/15/2026” and “Reference REF-9” but not its memo; a reimbursement with the
same terms/due/reference/memo prints “Pay To” and none of Terms, Due Date, Reference, its memo
or “Employee”; the PO checks are in PA5-09's section.

**Mutation.** Confirmed: restoring the “Employee” label, re-enabling the Due Date detail,
re-enabling the Terms link, and letting the bill branch print Paid/Balance Due at zero paid
each failed `TestBillReimbursementAndPurchaseOrderPDFFields`.

## PA5-09 — purchase order PDF ship-to block

**Laravel source.** `resources/views/pdf/purchase-orders/purchase-order.blade.php:50-54` builds
`$shipLines` from `ship_to`, `company.address_line1` and
`AddressLines::locality(address_city, address_region, address_postal_code, address_country,
company)` — `ship_to` does not replace the company address. `:105-115` prints the Terms/Expected
meta with the label “Expected”.

**Fix.** `internal/reporting/document_load.go`: the PO ship-to block is `ship_to` (split on
newlines) followed by the company's address line 1 and locality line, always, rather than
falling back to the company address only when `ship_to` is empty. The expected-date detail for
a PO or sales order is labelled “Expected”, the Blade's heading. Other PO fields already
matched (vendor box, date/PO number, terms, qty/item/description/tax/price/amount, subtotal,
tax lines, total, vendor message, footer).

**Test.** The same `TestBillReimbursementAndPurchaseOrderPDFFields` creates a PO with
`ship_to = "Warehouse 5"` and company “123 Main St, Austin, TX 78701”, then asserts the PDF
prints all three lines plus “Expected” and “Terms Net 30”.

**Mutation.** Confirmed: reverting `doc.ShipTo` to the ship_to-only line failed the Ship To
block assertion (the block is sliced after the “Ship To” heading so the separate company
header cannot satisfy it), and restoring the “Expected Date” label failed the expected-date
assertion.

## PA5-10 — change a member's linked contact

**Laravel source.** `resources/views/pages/members/⚡form.blade.php:223-229` renders the Contact
select for an existing member (not disabled); `:146-148` validates `contact_id` exists in the
company; `:171-184` refuses a contact that already has a membership (excluding the member
being edited) with “This contact already has a membership.”, then `SaveMember` saves the new
contact.

**Fix.** `web/src/views/MembersView.vue`: removed `:disabled="isEdit"` from the Contact select,
so an edit submits the chosen contact. The Go service already handled the change
(`internal/ledger/membership.go:360-400` writes `contact` on update) and the unique
`(company, contact)` index plus `isUniqueConstraintError` maps a duplicate to
`ErrDocumentConflict`; the new test pins the Laravel rule instead of changing it.

**Test.**
- `web/src/views/NonprofitViews.test.ts` → `edits the linked contact of an existing member`:
  the edit page's contact select is not disabled, changing 5 → 6 and submitting sends
  `contact_id: 6`.
- `internal/web/postingtest/nonprofit_test.go` →
  `TestMembershipRoutesSectionsFeatureAndLifecycle`: an existing member is repointed to a free
  contact (200, the member's `contact_id` changes), then repointed to a contact that already
  has a second membership (409). The cross-company read/create/update checks already in that
  test still pass.

**Mutation.** Confirmed: restoring `:disabled="isEdit"` failed the Vue edit test, and deleting
the unique-constraint mapping in `saveMemberInTx` failed the lifecycle test's 409 assertion.

## Review corrections

- The memo is an internal note. The shared PDF code printed it on invoices, estimates, sales orders, credit memos, vendor credits, purchase orders, receipts and payments, and the receipt and payment PDFs also listed the memo of each invoice or bill. Laravel prints only the customer or vendor message, the memo on a sales receipt, and the memo on a cheque and its stub. `TestStaffDocumentPDFContentAndAccess` checks every document type.
- The customer portal's invoice API sent the memo, which neither page showed. It no longer does.
- Remaining: the list of ledger lines that are not part of a tax return.
- 13 of the reviewer's 35 deliberate breaks survived, one did not compile and one changed nothing. Tests added in `bill_po_pdf_fields_test.go`, `document_print_test.go`, `vendor_activity_test.go` and `budgets_test.go`. Three still change nothing: bills have no message, document discount or payment method field, so those conditions cannot apply.
