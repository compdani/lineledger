# Parity check 2a — bank register, chart of accounts, assets, cheques, bill payments, bills, bank-line memos

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-8d240beb-810ee144d66bb2cd`
Base commit: `ffa45c366383baee6556010155a42c2f3a185616` (checked with `git log -1`).
Scope: PA-01 … PA-15 from `migration/lane-notes/parity-check-2.md`, in the order requested.

Each finding records the Laravel source, the fix, the named Go/Vue test, and the mutation used
to prove the test fails without the fix. Mutations are run in a full copy outside the worktree
(`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/lineledger-2a-mutation`), never in the
worktree.

---

## PA-01 — bank register belongs to Banking

Laravel source:
- `app/Enums/Section.php:109` — `banking`, `cheques`, `deposits`, `transfers` → `Section::Banking`.
- `routes/web.php:302` — `banking.register`.
- `app/Http/Middleware/EnsureSectionAccess.php:24-32` — access when the user can reach any mapped section.
- `resources/views/pages/banking/⚡register.blade.php:41-118` — `?account=` resolves any company account
  (`companyAccount()`), while the account select (`bankAccounts()`, `:270-277`) lists only active
  Bank/Credit Card accounts.

Fix:
- `internal/web/banking_assets_reports.go` — `GET /accounts/{id}/register` now authorizes
  `auth.SectionBanking`; a new `GET /banking/register/accounts` (also Banking) returns the active
  bank/credit-card picker the Vue page needs. The register still accepts any company account by id,
  exactly like `companyAccount()`.
- `internal/ledger/banking.go` — `AccountRegister` re-authorizes inside the transaction for staff
  with `SectionBanking` instead of the posting audience (API key/integration/worker and Accounting).
- `web/src/views/BankingView.vue`, `web/src/reports/api.ts` — the register tab loads the Banking
  picker instead of the chart list; deposit/cheque tabs still load the chart on demand.

Test: `TestParityRowsBankingRegister` (`internal/web/postingtest/parity_rows_banking_test.go`).
It now signs in an Accounting-only custom member and a Banking-only custom member and requires:
Banking 200 on the register and on the picker, Accounting 403 on both, Customers 403, another
company's slug 404, and a non-bank company account (`4000`) still readable by a Banking member.

Mutation: point the register route and `AccountRegister` back at `auth.SectionAccounting` →
Banking-only gets 403 on `GET /accounts/1000/register` (test fails at the first register request);
point only one of the two back and it still fails, so both gates are covered.

---

## PA-03 — account currency on the staff form

Laravel source:
- `resources/views/pages/accounts/⚡index.blade.php:65` — `form_currency_code`.
- `:229` — `Rule::in($this->currencyOptions->all())`.
- `:686-701` — only active, non-home currencies when multi-currency is on.
- `:752-756` — the select shows only for Bank / Credit Card.
- `:812-816` — `currencyLocked` disables the picker once the account has journal lines.
- `app/Actions/Accounting/SaveAccount.php:126-152` — `currencyEligible` (multi-currency + Bank/Credit Card
  + no journal lines) and `normalizeCurrency` (trim, upper-case; home is not a foreign code).

Fix:
- `internal/ledger/accounts.go` — `AccountInput` gains `currency_code`; the save normalizes it, rejects
  the home currency, requires multi-currency and an active non-home `company_currencies` row, clears it
  for non-Bank/Credit-Card accounts, and drops it once the account has any `journal_lines` row.
  `AccountResult`/the list projection return `currency_code` and `has_activity`.
- `internal/web/accounts.go` — the list response carries `multicurrency_enabled`, `currency_options`
  (active non-home codes) and `home_currency_code`.
- `web/src/views/ChartOfAccountsView.vue`, `web/src/accounting/api.ts` — the currency select appears for
  Bank/Credit Card when multi-currency is on, is disabled when `has_activity`, the chart shows the
  Currency column, and the form opens with the Laravel blank subtype.

Test: `TestParityRowsAccountsCurrency` (`internal/web/postingtest/parity_rows_settings_test.go`) and the
ChartOfAccountsView Vue test "offers an enabled foreign currency on Bank / Credit Card and locks it
after activity". The Go test covers EUR on Bank and GBP on Credit Card, a lower-case code normalized to
upper case, home/inactive/unknown codes refused, a non-bank account ignoring the field, the enabled
currency options in the list response, and a draft journal line locking the stored EUR against a GBP
update. The Vue test covers the select visibility, options and disabled state.

Mutation (copy outside the worktree): remove `hasActivity` from the currency filter → the account's
currency changes to GBP after activity (test fails); make `validateAccountCurrency` return nil → home,
inactive and multi-currency-off creates return 201 (test fails). Both mutants compile.

---

## PA-04 — transfer / expense opt-ins and cash-flow override

Laravel source:
- `resources/views/pages/accounts/⚡index.blade.php:69-71` — `form_use_in_transfers`,
  `form_use_for_expenses`, `form_cash_flow_activity`.
- `:223-232`, `:266-269` — validation and save.
- `:1132`, `:1220-1226` — the switches, and their subtype/system visibility.
- `app/Models/Account.php:166-204` — `scopeExpensePaymentSources` and `scopeTransferAccounts`.
- `app/Actions/Accounting/SaveAccount.php:88-108` — `use_for_expenses` only on current/long-term/other
  liabilities and current assets, never on a system account; `cash_flow_activity` only where
  `CashFlowBucket::forValues()` has an activity (not Bank, not P&L).
- `resources/views/pages/transfers/⚡form.blade.php:93` and `resources/views/pages/expenses/⚡form.blade.php:393`
  — both pickers use those scopes.

Fix:
- `internal/ledger/accounts.go` — `AccountInput` gains `use_in_transfers`, `use_for_expenses` and
  `cash_flow_activity`; `filterOptions` applies Laravel's effective-subtype/system/type rules and the
  stored values are returned by `AccountResult` and the list projection.
- `web/src/views/TransfersView.vue` — the From/To picker admits active accounts with `use_in_transfers`
  (except AR/AP), not only bank/card.
- The expense "Paid from" picker already used `isExpensePaymentSourceAccount`; it now has a way to set
  the flag.

Test: `TestParityRowsAccountOptIns` and the TransfersView Vue test "offers opted-in liability accounts
and never AR or AP". The Go test creates a current-liability loan (both flags stay), a current-asset
petty cash (expense flag stays), an expense account (expense flag clears, transfer flag stays), and
edits the system AP account (expense flag stays off); it then reads `GET /expenses/options` and proves
the loan/petty-cash accounts are and are not offered after clearing the flag. The Vue test proves the
transfer select includes the opted-in liability and excludes AR/AP.

Mutation: replace the `filterOptions` use_for_expenses switch with the raw input → the expense account
and system AP gain the flag (Go test fails).

---

## PA-05 — account opening balance and as-of

Laravel source:
- `resources/views/pages/accounts/⚡index.blade.php:73-75`, `:233-241`, `:244-278` — create-only fields
  and one `DB::transaction`.
- `:789-798` — `openingBalanceEligible` (not income/expense, not AR/AP/Inventory, create only).
- `:764-798` — `showOpeningBalanceFields` is home-currency only.
- `app/Actions/Accounting/PostAccountOpeningBalance.php` — positive magnitude only, normal-balance side,
  `Opening Balance Equity` on the other line, `SaveJournalEntry` + `JournalPoster`; a missing OBE or a
  locked/as-of date rejects the whole create (the page catches `PeriodLockedException` and does not
  offer an override).

Fix:
- `internal/ledger/accounts.go` — `AccountInput` gains `opening_balance_cents` and
  `opening_balance_as_of`; `createAccount` posts one balanced entry inside the same transaction
  (`enforceCompanyLockDate`, OBE resolver, normal side, exact memos), and `SaveAccount`'s normalize
  step ignores the fields on edit, for income/expense, AR/AP/Inventory and foreign accounts.
- `internal/web/accounts.go` — a period lock returns 423 with Laravel's message.
- `web/src/views/ChartOfAccountsView.vue` — the create form shows Opening balance and As of (home
  currency only), defaulting As of to the server's company today, and hides them on edit/foreign.
- `internal/web/accounts.go` list response carries `today` so the browser does not use its own clock.

Test: `TestParityRowsAccountOpeningBalance` and the ChartOfAccountsView Vue test "posts an opening
balance in the same save, using company today". Go covers missing OBE rollback, negative amount,
missing date, debit-normal asset and credit-normal liability sides with exact line memos/amounts,
income/AR-style ineligibility, edit ignoring the fields, a closed period returning 423 with the
account rolled back, the day after the lock succeeding, and role/company isolation. The Vue test
covers the fields, server today and payload.

Mutation: remove the lock check in `postNewAccountOpeningBalance` → the closed-period create returns
201 (test fails); drop income/expense from the eligibility condition → the income account posts 1000
(test fails); swallow the opening-post error → the missing-OBE create returns 201 and leaves the
account (test fails).

---

## PA-06 — fixed-asset archive, restore and delete

Laravel source:
- `resources/views/pages/assets/⚡show.blade.php:47-67` — `archive()` sets `is_active = false`, `restore()`
  sets it true, `delete()` calls Eloquent `delete()`.
- `:168-179` — the Actions menu exposes Archive/Restore and Delete with a confirmation.
- `app/Models/Asset.php:32` — `SoftDeletes`; the depreciation entries (`depreciationEntries()`) and
  journal links stay on the row after deletion.
- The register and generator queries (`pages/assets/⚡index.blade.php`, the depreciation job) operate on
  non-deleted rows.

Fix:
- `internal/web/banking_assets_reports.go` — `POST /assets/{id}/actions/archive`,
  `POST /assets/{id}/actions/restore` and `DELETE /assets/{id}`. The staff action lease is released
  before the soft delete (the lease guard rejects a row whose `deleted_at` is already set), then
  `deleted_at` is stamped; archive/restore only flip `is_active`.
- `web/src/views/FixedAssetsView.vue` — Archive/Restore and Delete buttons on the asset detail,
  with a confirmation for Delete and a redirect to the register.
- Existing reads already exclude `deleted_at`: the list (`listSubledgerDocs`), `GetAsset`, the
  depreciation generator and the v1 asset controller. No schema change was needed (`assets.deleted_at`
  is already in the migration, backup schema and references).

Test: `TestBankingAssetsAndStatementsRoutes` (lifecycle section at the end) and the backup round-trip
assertion `FA-DELETED`. The HTTP test archives a live asset (register hides it unless `inactive=1`, the
generator makes no entry), restores it (generator posts February), deletes it (404 on GET/depreciate/
restore, `deleted_at` set, depreciation rows and journal link count unchanged, March run still adds
nothing, the show-inactive list hides it). The backup test exports and restores a company containing a
soft-deleted asset and requires `deleted_at` to survive.

Mutation: replace the soft delete with `tx.Delete(record)` → the deleted asset's row and depreciation
entries are gone (HTTP test fails); remove `deleted_at = ''` from the depreciation generator query →
the deleted asset posts a March entry (test fails); remove `is_active = true` from the same query →
the archived asset posts a February entry (test fails); add `deleted_at = ''` to the backup table
scope → the restored `FA-DELETED` assertion fails.

---

## PA-02 — fixed-asset attachments

Laravel source:
- `resources/views/pages/assets/⚡show.blade.php:69-91` — `uploadAttachments()` via
  `AttachmentService::upload($this->asset, ...)` and `removeAttachment()`.
- `:337-364` — the attachment list and dropzone.
- `app/Support/Attachments/AttachmentAccess.php:59` — `Asset::class => [Section::Accounting]`
  (plus Documents for downloads).
- `app/Support/Attachments/AttachmentAccess.php:78-89` — a soft-deleted/foreign record is refused.

Fix:
- `internal/web/attachments.go` — `asset` is a supported document type: collection `assets`, section
  `Accounting`. Upload/list/download/delete therefore inherit the existing company scope, parent
  soft-delete check, section check, extension/content checks and Documents download fallback.
- `web/src/attachments/api.ts` — the `asset` document type.
- `web/src/views/FixedAssetsView.vue` — the asset detail renders `AttachmentsPanel` with
  `document-type="asset"`.

Test: `TestStaffDocumentAttachments` (asset section) and the FixedAssetsView Vue test "shows the
asset attachment panel for this record". The Go test uploads `warranty.pdf` as the Accounting member,
lists it, downloads it as a Documents member, refuses Employees for upload and download, refuses a
Documents upload, returns 404 for another company's asset id, deletes it with Accounting, and after the
asset is soft-deleted returns 404 for list/upload/download. The Vue test checks the panel is mounted on
the detail with `documentType=asset` and the record id.

Mutation: delete the `"asset"` entry from `attachmentDocuments` → every asset upload/list is 400/404
(test fails); set its section to Employees → the Employees member's upload is 201 and the Documents
download becomes 403 (test fails).

---

## PA-07 — cheque number suggestion and duplicate warning

Laravel source:
- `resources/views/pages/cheques/⚡form.blade.php:146`, `:200`, `:221-223` — the form prefills
  `nextChequeNumber()`; `:268` re-suggests when the bank changes.
- `app/Services/Posting/DocumentNumberGenerator.php:190-226` — starts at 1001, continues the latest
  number on that bank in its own format, skips payroll cheques and deleted rows, 50 recent / 1000 probes.
- `⚡form.blade.php:236-260` — `duplicateChequeNoWarning` counts payroll and trashed cheques and only
  warns.
- `app/Http/Requests/Api/V1/StoreChequeRequest.php:37` — v1 still requires `cheque_no`.

Fix:
- `internal/ledger/cheque_number.go` — `NextChequeNumber`/`ChequeNumberTaken` port the generator:
  latest non-deleted/voided cheque on the bank, increment in its own format, step over any cheque or
  payroll cheque on that account, include deleted rows, exclude only the cheque being edited.
- `internal/ledger/banking.go` — the legacy staff save's blank number uses that suggestion instead of
  a `CHQ-%06d` company sequence.
- `internal/ledger/document_refund.go` — refund cheques use the same per-account suggestion.
- `internal/ledger/v1_banking.go` — deleting a draft cheque now soft-deletes it (Laravel `SoftDeletes`),
  so its number stays spent; posted cheques still void.
- `internal/web/banking_documents.go` — `GET /cheques/number` returns the suggestion and the duplicate
  flag (bank account, number, optional cheque id to exclude). `web/src/views/ChequesView.vue` uses it on
  open, on bank change and on number blur, and shows the amber warning without blocking the save.

Test: `TestParityRowsCheques/web.cheques.form` and the ChequesView Vue test "suggests the next cheque
number and warns about a used one without blocking". Go uses a dedicated company: 1001/1002 posted on
the bank, payroll 1003 on the same account, then requires 1004, duplicate true for 1002 and 1003,
false for an unused number and for another bank account, soft-deletes 1004 and requires both the
duplicate warning and 1005 next, excludes the cheque being edited, refuses a non-bank account and a
Customers-only member, and returns 404 for another tenant. The v1 guard is in
`TestV1BankingForeignDepositRateAndChequeGuard` (missing number → 422 "The cheque no field is
required."). The Vue test covers the prefill, the warning and the warning clearing on edit.

Mutation: remove the payroll branch from `ChequeNumberTaken` → 1003 is not flagged (Go test fails);
hard-delete the draft cheque instead of soft-deleting → 1004 is not flagged and 1004 is suggested
again (Go test fails); drop the `?from` branch in `ChequesView.vue` → the duplicate Vue test loses the
source payee/bank/number and fails.

---

## PA-08 — duplicate a cheque

Laravel source:
- `resources/views/pages/cheques/⚡show.blade.php:191-193` — Actions → Duplicate.
- `⚡index.blade.php:197-207` — the list's duplicate icon (hand-written cheques only; payroll rows have
  no duplicate href, `:79`).
- `⚡form.blade.php:181-235` — `prefillFrom()` copies bank, payee/address, memo and lines, dates the
  copy today and takes the next number for that account; a void source is allowed.

Fix:
- `web/src/views/ChequesView.vue` — `?from=<id>` loads the source through `getCheque`, fills the form with
  `populateForm`, resets the date to today and clears the number before `checkChequeNumber(true)`
  suggests the source bank's next number. Duplicate links on the list row and the detail page for
  non-payroll cheques. `resetForm` also clears a stale new-payee name.
- The payee-address write-back prompt was implemented by the other worker; this finding does not touch it.

Test: the ChequesView Vue test "duplicates a cheque into a fresh draft with the source bank, payee,
memo and lines" (source id 9 → bank 1, payee Hydro One, memo Utilities, suggested number 1001, not the
source's CHQ-000009).

Mutation: remove the `?from` prefill block from `ChequesView.vue` → the duplicate test sees a blank
payee/memo and no source bank (Vue test fails).

---

## PA-12 — bill payment vendor credit panel

Laravel source:
- `resources/views/pages/bill-payments/⚡form.blade.php:343-382` — `creditSummary()`: open bills for the
  selected payee minus `max(0, GL AP for that contact)`, floored at zero, null when not positive.
- `:423-447` — the green panel with the available credit, open-bills total, net balance and the AP
  statement link (`reports.contact-statement` with `kind=ap`).

Fix:
- `internal/web/bill_payments.go` — `GET /bill-payments/options` sums the contact's posted AP lines from
  the GL, subtracts them from the open-bill balances and returns `credit_summary` (or null), all
  company-scoped.
- `web/src/documents/api.ts`, `web/src/views/BillPaymentsView.vue` — the panel uses the same wording
  and three figures, links to the AP statement, and is keyed to the selected payee so a stale response
  cannot show another vendor's credit.

Test: `TestWebBillPaymentCreditSummaryRow` and the BillPaymentsView Vue test "shows the vendor
available-credit panel and the AP statement link". Go posts a 100.00 bill and a 30.00 vendor credit,
requires 30.00 / 100.00 / 70.00 in `/bill-payments/options`, requires null for a vendor with no open
bills/AP, and keeps the tenant filter. The Vue test selects the payee and checks the three amounts and
the `/reports/contact-statement/4?kind=ap` link.

Mutation: drop the `credit_summary` key from the options response → the Go test decodes nil (fails);
remove the panel markup → the Vue test cannot find it (fails).

---

## PA-13 — Vendor and Type columns, then the rest of both lists

Laravel source:
- `resources/views/pages/bills/⚡index.blade.php:100-121` — Date, Bill #, Vendor, Ref, Due, Total,
  Balance, Status.
- `:32-37` — search bill #, vendor reference or contact display name; `:104-107` order bill date then id
  descending.
- `resources/views/pages/bill-payments/⚡index.blade.php:88-107` — Date, Payment #, Payee, Type, Paid
  from, Amount, Status; `:24-33` search payment # or payee, payment date then id descending.

Fix:
- `web/src/views/BillsView.vue` — the Vendor column is rendered from `contact_name` in Laravel's column
  order (Date, Bill #, Vendor, Ref, Due, Total, Paid, Balance, Status, Actions).
- `web/src/views/BillPaymentsView.vue` — the Type column (Bill / Reimbursement) after Payee.
- The Go list projections and queries already returned `contact_name`/`payment_type` and used the same
  search/sort columns; tests now pin them.

Test: `TestParityRowsBillsIndex` (asserts the `contact_name` projection and vendor search/sort) and
`TestWebBillPaymentsIndexRow` (asserts `payment_type`, payee search, order and page size), plus the Vue
tests "lists bills ..." and "lists bills and reimbursements with their type, payee, account and amount".

Mutation: drop `contact_name` from `listSubledgerDocs` → the Go bills-column assertion fails; remove
the `payment_type` mapping in `billPaymentRowForList` → the Go Type assertion fails; remove the Type
header/cell → the Vue test fails.

---

## PA-15 — BankLineMemo::compose on every bank poster

Laravel source: `app/Support/Banking/BankLineMemo.php` — `compose()` flattens the detail to one line and
clips it at 200 runes with `…`; `labelFor()`/`detailFor()` give:
Deposit + memo, Cheque <no> + memo, Expense <ref> + memo, Transfer <no> + memo,
CustomerReceipt negative → Refund else Deposit + memo, SalesReceipt → Deposit + memo,
BillPayment → Payment + memo, TaxReturnPayment → Tax payment/refund + notes,
PayrollRemittance → Remittance payment + notes, PayrollCheque → Payroll cheque <no> (no detail).
Posters: `BillPaymentPoster.php:571,635`, `ChequePoster.php:355`, `DepositPoster.php:451`,
`ExpensePoster.php:207`, `PayrollChequePoster.php:81`, `PayrollRemittancePoster.php:96`,
`ReceiptPoster.php:806,849`, `SalesReceiptPoster.php:302`, `TaxReturnPaymentPoster.php:122,131`,
`TransferPoster.php:178,187`.

Fix:
- `internal/ledger/v1_deposit_fx.go` (home + foreign), `v1_cheque_fx.go` (home, foreign and refund),
  `transfers.go` (both legs), `bill_payment_fx.go` (home and foreign), `sales_currency.go` /
  `document_repost.go` (customer receipts and refunds; deposit/refund label), `sales_receipts.go`
  (already correct), `payroll_cheques.go`, `tax_payments.go` (outgoing and incoming) and the existing
  `expenses.go` helper all use `composeBankLineMemo(label, detail)`; void reversals keep copying the
  original line memo.
- No backfill: existing journals stay untouched, as requested.

Test: `TestBankingAssetsAndFinancialStatements` (deposit post/repost, cheque post/repost, transfer on
both legs), `TestInvoiceAndBillLineDiscountsAndDimensions` (sales receipt), `TestForeignReceivables...`
(customer receipt and negative refund receipt), `TestWebTaxReturnsPaymentsShowRow` (tax payment and
refund), `TestPayrollRoutesCalculatePostVoidAndAuthorize` (payroll cheque), `expense_service_test.go`
(expense), `bill_currency_test.go` (home bill payment and void copy), and
`TestV1BankingForeignDepositRateAndChequeGuard` (foreign deposit and cheque bank legs).

Mutation (each in the outside copy): bare "Deposit" in the deposit builder → the deposit/repost
assertion fails; bare "Cheque <no>" in the cheque builder → the cheque/repost assertion fails; the
uncomposed transfer memo → the both-legs assertion fails; the home bill-payment plan's bare
"Bill Payment <no>" → the "Payment: February rent" assertion fails; the tax-payment bank line's entry
memo → the "Tax payment: Q2 sales tax" assertion fails; the customer-receipt Refund label → the
"Refund: …" assertion fails; the sales-receipt label → "Deposit: Front counter" fails; the payroll
cheque's detail-free label → the payroll bank memo fails; `createReversingLines` writing an empty
memo → the bill-payment void-copies assertion fails.

## Review corrections

- Bank register: Banking alone opens only bank and credit-card accounts; any other account also needs Accounting. Laravel opens any account of the company there. This is a deliberate difference, enforced in `ledger.AccountRegister`.
- One check number function (`internal/ledger/cheque_number.go`); the copy added by the check 1 fixes for refund checks is removed.
- The opening balance entry of a new account writes its journal audit row. Deleting a draft check keeps the audit row with the record's attributes.
- 14 of the reviewer's 37 deliberate breaks survived the first run, and two did not compile. `internal/web/postingtest/parity_fixes_2a_test.go` covers them. Two remain that change nothing on their own: the company filter in `ChequeNumberTaken` (the bank account record already belongs to one company) and the company filter of the asset actions (the edit lease checks the company again).
