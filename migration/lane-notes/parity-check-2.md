# Parity check 2 — vendors, purchasing, banking, accounting, nonprofit, tax

Reviewer: parity sub-agent
Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-7de91c97-30880eccdf4ec7b9`
Base commit: `ffa45c366383baee6556010155a42c2f3a185616` (verified with `git log -1`)
Scope: the staff pages, routes, services, jobs and commands for vendors, purchase orders, bills, vendor credits, bill payments, expenses, reimbursements, recurring bills, cheques, deposits, transfers, bank feeds/imports, banking review/rules, reconciliation, currencies/exchange/revaluation, chart of accounts/account merge, journal entries/templates, opening balances, closed periods/override, fixed assets/depreciation, budgets, classes/locations/funds, nonprofit donations/grants/members, sales tax codes/agencies/returns/filings/payments, and the integrity check.

Only file written: this report. No edits, commits, stashes or resets. The two executable proofs were run in a copy at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/lineledger-parity-review`, not in the worktree.

---

## Method

For each row I read the Laravel Livewire single-file page (the component class is at the top of `resources/views/pages/**/⚡*.blade.php`), then the action/service/model/poster it calls, then the Go handler/service and the Vue view. I tried to disprove every candidate by searching for another route, component, flag or service before writing it. Two findings (PA-01, PA-14) were reproduced with a failing Go test in a throwaway copy; the others are static comparisons with exact file:line.

The implementation is genuinely substantial. Most posting paths I followed matched Laravel exactly, including the unusual ones: bill posting's filed-tax guard, the old-and-new lock-date check on repost, the reconciliation lock on rewritten lines, non-recoverable tax gross-up, rounding plugs, foreign-currency AP clearing at each bill's locked rate, realized FX gain/loss, vendor-credit void releasing over-reconciliation, deposit negative lines, and the full integrity check. The findings below are the places where the page still does less than Laravel. I list eleven candidates I checked and disproved at the end.

Counts: **1 security, 7 missing feature, 3 missing rule, 3 missing field, 1 minor — 15 findings.**

---

## Findings, ordered by severity

### PA-01 — Bank register is gated by Accounting, not Banking (cross-section read and blocked staff)

**Severity: security**

Laravel: `app/Enums/Section.php:109` maps every `banking.*`, `cheques.*`, `deposits.*` and `transfers.*` route to `Section::Banking`. `routes/web.php:302` defines `banking.register`; `app/Http/Middleware/EnsureSectionAccess.php:24-32` grants access when the user can reach any mapped section. A Banking-only custom member can open the register; an Accounting-only member cannot.

Go: `internal/web/banking_assets_reports.go:162-164` authorizes the endpoint the Vue bank register calls with `auth.SectionAccounting`:

```go
r.GET(base+"/accounts/{id}/register", func(e *core.RequestEvent) error {
    tenant, err := authorizeSectionRoute(e, policy, auth.SectionAccounting)
```

The Vue page calls exactly this endpoint (`web/src/reports/api.ts:521`).

Concrete result, proven in the copy with `TestRegisterSectionMatchesLaravel`: a custom member with only `Banking` gets `403 {"message":"You are not authorized to perform this action."}` from `GET /api/lineledger/companies/juniper-co/accounts/7001/register`; a custom member with only `Accounting` gets `200` and the full register (entries, balances). Laravel must do the opposite. So a user with no Banking section can read every bank account's transactions and running balance by calling the API, and the intended Banking-only user cannot use the page at all.

The existing `TestWebBankingRegisterRow` checks `owner` and a Customers-only refusal, but never a Banking-only or Accounting-only member (`internal/web/postingtest/billing_pages_rows_test.go:985-1028`).

Confidence: high; reproduced.

---

### PA-02 — Fixed assets cannot carry attachments

**Severity: missing feature**

Laravel: `resources/views/pages/assets/⚡show.blade.php:69-91` uploads/removes attachments and `:337-364` renders the attachment list and dropzone, using `AttachmentService::upload($this->asset, ...)`.

Go: `internal/web/attachments.go:78-97` is a closed whitelist of document types; there is no `asset` or `fixed_asset` entry. A request with `document_type=asset` fails in `attachmentDocumentTarget` with `"Choose a supported document type."` (`internal/web/attachments.go:370-377`). The Vue fixed-asset detail (`web/src/views/FixedAssetsView.vue:1049-1090`) has no `AttachmentsPanel` at all, unlike bills, cheques, expenses, reconciliations and contacts.

Concrete: attach `warranty.pdf` to asset `A-0001`. Laravel stores it, lists it on the asset page, downloads and deletes it. Go returns `400` for the upload and has no panel to start one.

Confidence: high.

---

### PA-03 — Chart of accounts cannot create a foreign-currency Bank / Credit Card account

**Severity: missing feature**

Laravel: `resources/views/pages/accounts/⚡index.blade.php:65` has `form_currency_code`; `:748-756` shows the field only for Bank/Credit Card when multi-currency is enabled; `:229` validates it against the enabled currencies; `:266` saves it. Once the account has activity the field is locked (`:812-816`).

Go: `internal/ledger/accounts.go:65-76` (`AccountInput`) has no `currency_code`; the staff save route decodes strictly (`internal/web/accounts.go:88-97`) and returns `400 "Submit one valid account without a body ID."` for the unknown field. The Vue account form (`web/src/views/ChartOfAccountsView.vue:336-348` and `:431-439`) has no currency control.

Concrete: USD home company, EUR enabled. Create a Bank account "EUR Operating" with currency EUR. Laravel saves `currency_code = EUR`, shows it in the grid, uses it in cheques/expenses/transfers and in FX posting. Go either rejects the request (400) or, with the field omitted, creates a USD account with the same name. No staff UI can create the foreign bank/card account that the rest of the multi-currency feature needs.

The v1 API does support currency on an account (`internal/apiv1/accounts.go:140,271-285`), so this is specifically the staff page/route that regressed.

Confidence: high.

---

### PA-04 — Account opt-in switches and cash-flow override are missing; loan/LOC accounts cannot be used for transfers or expenses

**Severity: missing rule**

Laravel: `resources/views/pages/accounts/⚡index.blade.php:69-71` has `form_use_in_transfers`, `form_use_for_expenses` and `form_cash_flow_activity`; `:231-232`, `:223`, `:266-269`, `:1132` validate and save them. `:1220-1226` renders "Include in transfers" and "Use to pay expenses". `Account::scopeTransferAccounts` (`app/Models/Account.php:194-204`) admits any active account with `use_in_transfers` (except AR/AP); `scopeExpensePaymentSources` (`:166-183`) admits an opted-in liability with `use_for_expenses`, excluding system accounts.

Go: `internal/ledger/accounts.go:65-76` has none of the three fields, and `internal/web/accounts.go:88-97` rejects them. `internal/ledger/transfers.go:371-384` correctly requires `use_in_transfers` for non-bank accounts, and `internal/ledger/expenses.go:1733-1750` correctly requires `use_for_expenses`, but there is no way to set either flag from the staff UI/API. The Vue transfer form additionally filters `subtype === 'bank' || 'credit_card'` (`web/src/views/TransfersView.vue:84-85`), so an opted-in line of credit would be excluded even if the flag existed.

Concrete: create a current-liability "Shareholder Loan" and switch on both opt-ins. Laravel offers it under "Paid from" on an expense and under From/To on a transfer. Go: the switches are absent, the API rejects the fields, and the transfer select is bank/card only. An owner-paid expense or a draw on a line of credit cannot be recorded through these pages.

The cash-flow override is a smaller part of the same omission: `form_cash_flow_activity` (Laravel `:59,223,260,1132`) has no staff-form counterpart in Vue/Go; only the v1 API accepts it (`internal/apiv1/accounts.go:141`). So the Statement of Cash Flows section cannot be changed from the chart screen.

Confidence: high for the switches; high that no other staff route sets them (searched `use_for_expenses`/`use_in_transfers` across `internal/` and `web/src/`; only reads and tests).

---

### PA-05 — New-account opening balance and "as of" are missing

**Severity: missing field**

Laravel: `resources/views/pages/accounts/⚡index.blade.php:73-75`, `:233-241`, `:244-278`; the New account dialog offers "Opening balance (optional)" and "As of" (`:1184-1207`). `PostAccountOpeningBalance` posts one journal entry: the account on its normal side and Opening Balance Equity on the other, with the opening amount positive-only, home-currency only, create-only, and only for balance-sheet subtypes other than AR/AP/Inventory (`:764-798`). The account and the entry are one transaction, so a locked date or missing OBE account rolls both back.

Go: no opening fields in `AccountInput` (`internal/ledger/accounts.go:65-76`), no `PostAccountOpeningBalance` equivalent, no fields in `ChartOfAccountsView.vue` (`:336-348`). Creating the account just saves a zero-balance row.

Concrete: create "Equipment" for 5,000.00 as of 2026-01-01. Laravel creates the account and posts `DR Equipment 5,000.00 / CR Opening Balance Equity 5,000.00`. Go creates the account with `balance_cents = 0` and no journal entry; the user must know to post a manual journal or use the separate Opening Balances workspace.

Confidence: high.

---

### PA-06 — Fixed-asset Archive, Restore and Delete actions are missing

**Severity: missing feature**

Laravel: `resources/views/pages/assets/⚡show.blade.php:47-67` implements archive (`is_active = false`), restore and hard delete; `:168-179` exposes them in the Actions menu, with a delete confirmation.

Go: `internal/web/banking_assets_reports.go:231-380` registers only list, draft list, show, create, update, depreciate and dispose. There is no `DELETE /assets/{id}` and no archive/restore action. Vue `FixedAssetsView.vue:1070-1090` offers only Edit, Post depreciation and Dispose. The Active switch in the edit form can imitate archive/restore, but there is no delete path anywhere.

Concrete: an asset was created twice. Laravel: Actions → Delete removes the row. Go: no control; deactivating leaves it in the register (behind "Show inactive") and in every export.

Confidence: high.

---

### PA-07 — Cheque number is not prefilled and duplicate numbers are not warned

**Severity: missing rule**

Laravel: the New cheque form sets `cheque_no = nextChequeNumber()` (`resources/views/pages/cheques/⚡form.blade.php:146`, `:200`, `:221-223`). `DocumentNumberGenerator::nextChequeNumber` (`app/Services/Posting/DocumentNumberGenerator.php:190-226`) starts at `1001`, continues the last number on that bank account, and probes past numbers already used by cheques or payroll cheques, including voided/deleted ones. `duplicateChequeNoWarning` (`form:236-260`) returns an amber "Already used on this account…" message, counting payroll cheques and trashed cheques; it warns but does not block, because `DD`/`EFT`/`e-transfer` are legitimate repeats.

Go: `internal/ledger/banking.go:480-487` only invents `CHQ-%06d` when the request omits a number. There is no duplicate lookup anywhere in `internal/ledger/banking.go`, `internal/ledger/v1_banking.go`, `internal/web/banking_documents.go` or `web/src/views/ChequesView.vue` (`grep -i duplicate` returns nothing). Vue `resetForm` leaves the number blank (`ChequesView.vue:398-399`) and `buildPayload` refuses to save without one (`:506-509`), so the user must invent a number and gets no collision advice.

Concrete: last cheque on the account was `1002`. Laravel opens the form with `1003`; type `1002` and an amber note appears. Go opens a blank field; type `1002` and the cheque saves silently. If the API omits the number it gets `CHQ-000001`, which is not Laravel's `1001`-style per-account series.

Confidence: high.

---

### PA-08 — Cheque Duplicate and payee-address write-back are missing

**Severity: missing feature**

Laravel: the cheque page has Actions → Duplicate (`resources/views/pages/cheques/⚡show.blade.php:191-193`) and the list has a duplicate icon (`⚡index.blade.php:197-207`). `prefillFrom` (`⚡form.blade.php:181-235`) copies bank, payee, address, memo and lines, dates the new cheque today and assigns the next number for that account. `confirmAddressWriteBack` (`:661-669`) asks whether to update the payee's contact record when the cheque address differs, and calls `UpdateContactAddress`.

Go: `web/src/views/ChequesView.vue` has no `?from` handling, no duplicate button and no address-writeback prompt. `applyChequePayeeAddress` only snapshots the address onto the cheque (`internal/ledger/v1_banking.go:1077-1100`); it never updates the contact.

Concrete: re-issue a voided cheque. Laravel: Actions → Duplicate opens a fresh draft with everything but date/number. Go: no action. Enter a corrected mailing address: Laravel asks "Update the payee's record too?" and can write it back; Go keeps the new address only on that cheque.

Confidence: high.

---

### PA-09 — Deposit picker lists only sales receipts, never customer receipts

**Severity: missing feature**

Laravel: `resources/views/pages/deposits/⚡form.blade.php:209-250` builds the picker from both `CustomerReceipt` and `SalesReceipt` rows whose `deposit_to_account_id` is Undeposited Funds, not already on a deposit, and posted. Each row has `source` `customer`/`sales`, its own number, contact, payment method, reference and amount.

Go: the only picker endpoint is `GET /deposits/undeposited-sales-receipts` (`internal/web/banking_documents.go:28-37`), which calls `UndepositedSalesReceipts`; that query reads only `sales_receipts` (`internal/ledger/sales_receipt_deposits.go:105-123`). The Vue form calls only that endpoint (`web/src/views/DepositsView.vue:259`). The deposit save does accept `customer_receipt_id` lines and an existing deposit's customer lines display (`DepositsView.vue:267-301`, `:447`), but there is no way to add one from the picker.

Concrete: record customer payment `R-1042` into Undeposited Funds. Laravel's Make deposit picker shows `R-1042`; tick it and the deposit clears Undeposited Funds. Go's picker does not list it; the only ways are a raw API call with `customer_receipt_id`, or editing the receipt to point at a bank account, which bypasses the deposit workflow. The Undeposited Funds balance can therefore be left permanently unclearable from the UI.

Confidence: high.

---

### PA-10 — Deposit receipt picker has no Export, no sorting and no Ref column

**Severity: missing feature**

Laravel: the picker sorts on Date/Receipt #/From/Payment type/Ref/Amount (`resources/views/pages/deposits/⚡form.blade.php:262-293`) and has an Export menu with PDF/CSV/Excel (`:790-798`), implemented at `:366-444`. The file records which rows are ticked plus a TOTAL. The table includes a Ref column (`:806-814`).

Go/Vue: `web/src/views/DepositsView.vue:664-669` has Date/Receipt #/From/Payment/Amount and no Ref, no sort buttons and no export control. The server's `UndepositedSalesReceipt` projection does not select `reference` (`internal/ledger/sales_receipt_deposits.go:107-110`), so adding the column needs a server change too.

Concrete: three undeposited receipts; Laravel Export → CSV downloads `undeposited-receipts-YYYY-MM-DD.csv` with Selected/Date/Receipt #/From/Payment type/Ref/Amount and a TOTAL row. Go has no control and the Ref data is not in the response.

Confidence: high.

---

### PA-11 — Reconciliation cannot read a dropped statement or attach it while working

**Severity: missing feature**

Laravel: the Begin form accepts a dropped PDF/OFX/QFX, extracts the ending balance and statement date, leaves any value the user typed in place, and carries the file onto the new reconciliation (`resources/views/pages/banking/⚡reconcile.blade.php:381-424`, `:470-490`). Attachments can be added while the reconciliation is in progress (`:626-665`).

Go: `BankReconciliationBeginInput` has only account/date/ending balance/service charge/interest (`internal/ledger/bank_reconciliation.go:127-134`); there is no file field and no metadata call. `web/src/views/BankReconciliationsView.vue:1049-1060` has only date and balance inputs. The `AttachmentsPanel` exists only on the completed detail branch (`:929`), not in the in-progress workspace.

Concrete: drop `statement.pdf` with closing balance 12,345.67 and date 2026-11-30. Laravel fills both fields and attaches the PDF to the session. Go requires both numbers to be typed and offers no attachment until the reconciliation is completed (and then only on the finished record).

Confidence: high.

---

### PA-12 — Bill-payment form has no vendor available-credit summary or AP statement link

**Severity: missing field**

Laravel: `resources/views/pages/bill-payments/⚡form.blade.php:343-382` computes the vendor's available credit as `max(0, open bills − max(0, GL AP))`, and `:423-447` renders a green panel with the credit, open-bills total, net balance and a link to the AP statement. It explains that credits reduce the vendor's overall balance, not a single bill.

Go: `BillPaymentResult` (`internal/ledger/purchasing_ap.go:159-182`) has no credit fields; the staff detail projection (`internal/web/bill_payments.go:300-318`) adds no summary; `web/src/views/BillPaymentsView.vue` has no panel (the only "credit" reference is the payment method `credit_card`). No `credit_summary`/`available_credit` field exists anywhere in the Go/Vue bill-payment path.

Concrete: vendor has one open bill of 100.00 and a posted vendor credit of 30.00. Laravel's form shows "This vendor has 30.00 in available credit", Open bills 100.00, net 70.00, and the AP statement link. Go shows only the bill's 100.00 balance with no explanation of why the vendor's true balance is lower.

Confidence: high.

---

### PA-13 — Bills list omits the Vendor column (and bill payments omit Type)

**Severity: missing field**

Laravel: the bills list has Date, Bill #, **Vendor**, Ref, Due, Total, Balance, Status (`resources/views/pages/bills/⚡index.blade.php:100-121`), and the search covers vendor name (`:32-37`). The bill-payments list has a **Type** column (Vendor vs employee reimbursement) (`resources/views/pages/bill-payments/⚡index.blade.php:88-107`).

Go/Vue: `web/src/views/BillsView.vue:1500-1545` renders Number, Vendor ref, Date, Due, Status, Total, Paid, Balance, Actions; there is no vendor cell, although the API returns `contact_name` (`internal/web/subledger_docs.go:844-848`). `BillPaymentsView.vue:455-480` renders Date, Number, Payee, Paid from, Amount, Status; no Type, although the API returns `payment_type`.

Concrete: two bills from different vendors; the Vue list cannot tell which vendor either belongs to without opening it. A vendor payment and an employee reimbursement are indistinguishable in the bill-payments list.

Confidence: high.

---

### PA-14 — Recurring documents are gated by document type instead of by either section

**Severity: missing rule**

Laravel: `app/Enums/Section.php:104` maps the shared `recurring.*` routes to `[Customers, Vendors]`; `EnsureSectionAccess` grants when the user can reach either. The page lets the same user create an invoice or a bill schedule (the contact role follows `document_type`).

Go: `authorizeRecurringDocument` (`internal/web/recurring_documents.go:155-169`) requires `Customers` for `invoice` and `Vendors` for `bill`, on every create/read/update/delete/detail route. Only the merged list uses `authorizeAnySectionRoute` (`:121`).

Concrete, proven in the copy: a custom Vendors-only member opens `/recurring` and sees the invoice schedules (`200`; the existing `TestParityRowsRecurringDocuments` also asserts this), but opening one returns `403` ("You are not authorized to perform this action"), and creating an invoice schedule returns `403` (the same test asserts this). Laravel allows both. Symmetrically, a Customers-only member cannot open or create a bill schedule shown in the same list.

Confidence: high; reproduced with `TestRecurringKindSectionMatchesLaravel`.

---

### PA-15 — Bank-side journal memos drop the document's own memo

**Severity: minor (data)**

Laravel: `App\Support\Banking\BankLineMemo::compose` joins the label and the operator memo as `Label: memo` (`app/Support/Banking/BankLineMemo.php:35-50`), and every bank poster uses it: bill payment `app/Services/Posting/BillPaymentPoster.php:571,635`, cheque `:355`, deposit `:451`, transfer `:178,187`. The bank register shows this line memo.

Go: the bank leg is written with only the label plus the number: `internal/ledger/v1_banking.go:1381-1385` ("Deposit <no>"), `internal/ledger/v1_cheque_fx.go:159` ("Cheque <no>"), `internal/ledger/transfers.go:185` ("Transfer <no>"), and the home-currency bill payment path `internal/ledger/bill_payment_fx.go:300-313` ("Bill Payment <no>"). Only the foreign bill-payment path composes the memo (`:353`). The register reads the line memo, falling back to the entry memo (`internal/ledger/banking.go:757`).

Concrete: a deposit `D-000001` with memo "August Interac". Laravel's bank register row reads "Deposit: August Interac"; Go's reads "Deposit D-000001". Same for "Cheque 1023: <memo>" vs "Cheque 1023", "Transfer T-…: <memo>" vs "Transfer T-…", and "Payment: <memo>" vs "Bill Payment PAY-…".

Confidence: high; the money on the lines is identical, only the memo text differs.

---

## Coverage

`deep` = read the Laravel page/action, the service/poster it calls and the Go/Vue counterpart for the row's main actions, fields and lists. `partial` = read the route and one side of the main path, not every field/list. `no` = only the manifest note; not examined. Findings counts are per row; the same cross-cutting finding (PA-15) is counted once, on the register.

### Web rows

| Row | Depth | Findings |
|---|---|---|
| `web.accounts.index` | deep | 3 |
| `web.accounts.template` | no | 0 |
| `web.assets.create` | no | 0 |
| `web.assets.edit` | no | 0 |
| `web.assets.index` | partial | 0 |
| `web.assets.show` | deep | 2 |
| `web.banking.import` | partial | 0 |
| `web.banking.reconcile` | partial | 1 |
| `web.banking.reconciliations.show` | partial | 0 |
| `web.banking.register` | deep | 2 |
| `web.banking.review` | partial | 0 |
| `web.banking.rules` | partial | 0 |
| `web.bill-payments.batch` | partial | 0 |
| `web.bill-payments.create` | deep | 1 |
| `web.bill-payments.edit` | partial | 0 |
| `web.bill-payments.index` | partial | 0 |
| `web.bill-payments.print` | partial | 0 |
| `web.bill-payments.print-cheque` | partial | 0 |
| `web.bill-payments.show` | partial | 0 |
| `web.bills.create` | deep | 0 |
| `web.bills.edit` | partial | 0 |
| `web.bills.index` | deep | 1 |
| `web.bills.print` | partial | 0 |
| `web.bills.show` | deep | 0 |
| `web.budgets.create` | no | 0 |
| `web.budgets.edit` | no | 0 |
| `web.budgets.index` | deep | 0 |
| `web.cheques.create` | deep | 1 |
| `web.cheques.edit` | partial | 0 |
| `web.cheques.index` | deep | 1 |
| `web.cheques.print` | partial | 0 |
| `web.cheques.show` | deep | 1 |
| `web.deposits.create` | deep | 2 |
| `web.deposits.edit` | partial | 0 |
| `web.deposits.index` | partial | 0 |
| `web.deposits.show` | partial | 0 |
| `web.donations.create` | no | 0 |
| `web.donations.edit` | no | 0 |
| `web.donations.index` | partial | 0 |
| `web.donations.show` | no | 0 |
| `web.expenses.create` | partial | 0 |
| `web.expenses.edit` | partial | 0 |
| `web.expenses.index` | partial | 0 |
| `web.expenses.show` | partial | 0 |
| `web.grants.create` | no | 0 |
| `web.grants.edit` | no | 0 |
| `web.grants.index` | partial | 0 |
| `web.grants.show` | no | 0 |
| `web.journal.create` | partial | 0 |
| `web.journal.edit` | partial | 0 |
| `web.journal.index` | partial | 0 |
| `web.journal.show` | deep | 0 |
| `web.journal-entry-templates.create` | partial | 0 |
| `web.journal-entry-templates.edit` | partial | 0 |
| `web.journal-entry-templates.index` | partial | 0 |
| `web.lists.asset-categories` | partial | 0 |
| `web.lists.classifications` | partial | 0 |
| `web.lists.funds` | partial | 0 |
| `web.lists.locations` | partial | 0 |
| `web.lists.membership-levels` | partial | 0 |
| `web.lists.tax-codes` | partial | 0 |
| `web.members.create` | no | 0 |
| `web.members.edit` | no | 0 |
| `web.members.index` | partial | 0 |
| `web.members.show` | no | 0 |
| `web.opening-balances.cheques` | no | 0 |
| `web.opening-balances.deposits` | no | 0 |
| `web.opening-balances.index` | deep | 0 |
| `web.opening-balances.payables` | no | 0 |
| `web.opening-balances.receivables` | no | 0 |
| `web.opening-balances.template` | no | 0 |
| `web.opening-balances.trial-balance` | no | 0 |
| `web.purchase-orders.create` | deep | 0 |
| `web.purchase-orders.edit` | partial | 0 |
| `web.purchase-orders.index` | partial | 0 |
| `web.purchase-orders.print` | partial | 0 |
| `web.purchase-orders.show` | deep | 0 |
| `web.recurring.create` | deep | 1 |
| `web.recurring.edit` | partial | 1 |
| `web.recurring.index` | deep | 1 |
| `web.recurring.show` | deep | 1 |
| `web.recurring-journal.create` | partial | 0 |
| `web.recurring-journal.edit` | partial | 0 |
| `web.recurring-journal.index` | partial | 0 |
| `web.recurring-journal.show` | partial | 0 |
| `web.reimbursements.create` | partial | 0 |
| `web.reimbursements.edit` | partial | 0 |
| `web.reimbursements.index` | partial | 0 |
| `web.reimbursements.print` | partial | 0 |
| `web.reimbursements.show` | partial | 0 |
| `web.tax-returns.create` | no | 0 |
| `web.tax-returns.edit` | no | 0 |
| `web.tax-returns.index` | partial | 0 |
| `web.tax-returns.payments.create` | no | 0 |
| `web.tax-returns.payments.show` | no | 0 |
| `web.tax-returns.show` | deep | 0 |
| `web.transfers.create` | partial | 0 |
| `web.transfers.edit` | partial | 0 |
| `web.transfers.index` | partial | 0 |
| `web.transfers.show` | partial | 0 |
| `web.vendor-credits.create` | partial | 0 |
| `web.vendor-credits.edit` | partial | 0 |
| `web.vendor-credits.index` | partial | 0 |
| `web.vendor-credits.print` | partial | 0 |
| `web.vendor-credits.show` | partial | 0 |
| `web.vendors.index` | deep | 0 |

Adjacent report rows in the area. These overlap the reports lane; I read their manifest notes and routes only.

| Row | Depth | Findings |
|---|---|---|
| `web.reports.account-list` | no | 0 |
| `web.reports.budget-overview` | no | 0 |
| `web.reports.budget-vs-actual` | no | 0 |
| `web.reports.budget-vs-actual-by-month` | no | 0 |
| `web.reports.open-bills` | no | 0 |
| `web.reports.open-purchase-orders` | no | 0 |
| `web.reports.purchases-by-item` | no | 0 |
| `web.reports.purchases-by-vendor` | no | 0 |
| `web.reports.vendor-activity` | no | 0 |
| `web.reports.vendor-contact-list` | no | 0 |
| `web.reports.donations-by-donor` | no | 0 |
| `web.reports.donations-by-fund` | no | 0 |
| `web.reports.grants-summary` | no | 0 |
| `web.reports.membership-revenue-by-level` | no | 0 |
| `web.reports.membership-roster` | no | 0 |
| `web.reports.statement-of-changes-in-net-assets` | no | 0 |
| `web.reports.statement-of-financial-position` | no | 0 |
| `web.reports.statement-of-operations` | no | 0 |

### API v1 rows

I read the shared ledger services for most of these, but not each v1 controller request/response field by field. No API-only finding is claimed; the staff-page findings above can still affect how the Vue uses these services.

| Rows | Depth | Findings |
|---|---|---|
| `api.v1.accounts.index` `show` `store` `update` `destroy` | partial | 0 |
| `api.v1.vendors.index` `show` `store` `update` `destroy` | partial | 0 |
| `api.v1.bills.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.bill-payments.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.cheques.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.deposits.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.transfers.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.journal-entries.index` `show` `store` `update` `destroy` `post` | partial | 0 |
| `api.v1.assets.index` `show` `store` `update` `destroy` | partial | 0 |
| `api.v1.asset-categories.index` `show` `store` `update` `destroy` | no | 0 |
| `api.v1.bank-reconciliations.index` `show` `store` `update` `destroy` `complete` | no | 0 |
| `api.v1.tax-codes.index` `show` `store` `update` `destroy` | no | 0 |
| `api.v1.tax-agencies.index` `show` `store` `update` `destroy` | no | 0 |
| `api.v1.tax-returns.index` `show` `store` `update` `destroy` `file` `void` | no | 0 |
| `api.v1.tax-return-payments.index` `show` `store` `update` `destroy` `post` | no | 0 |
| `api.v1.payment-terms.index` `show` `store` `update` `destroy` | no | 0 |
| `api.v1.payment-methods.index` `show` `store` `update` `destroy` | no | 0 |

### Jobs, commands, exports, features

| Row | Depth | Findings |
|---|---|---|
| `job.command.integrity.check` | deep | 0 |
| `job.command.depreciation.generate` | partial | 0 |
| `job.command.rates.fetch` | no | 0 |
| `job.command.rates.health` | no | 0 |
| `job.command.recurring.generate` | no | 0 |
| `job.command.app.upgrade` | no | 0 |
| `job.schedule.integrity.check` | partial | 0 |
| `job.schedule.depreciation.generate` | no | 0 |
| `job.schedule.rates.fetch` | no | 0 |
| `job.schedule.rates.health` | no | 0 |
| `job.schedule.recurring.generate` | no | 0 |
| `job.queued.process-bank-statement-import` | partial | 0 |
| `job.queued.generate-depreciation-for-company` | no | 0 |
| `job.queued.generate-recurring-documents-for-company` | no | 0 |
| `export.document-bill-pdf` | partial | 0 |
| `export.document-reimbursement-pdf` | partial | 0 |
| `export.document-bill-payment-pdf` | partial | 0 |
| `export.document-bill-payment-cheque-pdf` | partial | 0 |
| `export.document-cheque-pdf` | partial | 0 |
| `export.document-purchase-order-pdf` | partial | 0 |
| `export.document-vendor-credit-pdf` | partial | 0 |
| `export.attachment-download` | deep | 1 (PA-02) |
| `export.import-template-csv` | partial | 0 |
| `export.report-pdf` `xlsx` `csv` | no | 0 |
| `feature.purchases-ap` | partial | 0 |
| `feature.banking` | partial | 0 |
| `feature.fixed-assets` | partial | 0 |
| `feature.document-reconciliation` | partial | 0 |
| `feature.tax-statutory` | no | 0 |
| `feature.nonprofit-membership-fundraising` | partial | 0 |

---

## Candidate findings I disproved (not reported)

- **Bill edit/repost ignoring the old entry date lock.** Laravel checks the original and new dates (`BillPoster::repost`), and I initially thought Go only checked the new one. `rebuildSubledgerJournalInTx` checks both (`internal/ledger/v1_banking.go:1531-1540`), and `repostSubledgerJournal` checks filed tax for both (`internal/ledger/document_repost.go:43-65`). Not a finding.
- **Vendor credit void not releasing a "Close settled balance" reconciliation.** Go calls `billReconciliation.releaseInTx` after void (`internal/ledger/vendor_credits.go:667`). Matches `VendorCreditPoster::void`.
- **Bill void with applied payments.** Go refuses both the cached `amount_paid_cents` and the live application sum (`internal/ledger/purchasing_ap.go:651-670`), matching Laravel's rule.
- **Print cheque allowing a non-cheque method.** `internal/reporting/document_load.go:127-131` enforces `payment_methods.is_cheque` plus a non-empty reference, returning 404, matching `PrintChequeController`.
- **Foreign deposit batching Undeposited Funds receipts.** Go rejects it with the same message (`internal/ledger/v1_deposit_fx.go:81`).
- **Account merge missing validations.** Go covers self, cross-company, active survivor, system loser, subtype, currency, descendant, shared budget lines, bank reconciliation history, opening-balance folding and audit (`internal/ledger/account_merge.go:179-330`).
- **Integrity check missing Laravel's checks.** Go implements the audit chain, posted balance, balance cache, document paid caches, control-account tax, void foreign units, plus link/balance/lease/subledger checks (`internal/ledger/integrity*.go`, `cmd/lineledger/operator_commands.go:105-180`).
- **Tax return filing overlap / accepted difference / void reversal.** Go covers the overlap lock, the accepted difference, the adjustment entry, and the void reversing it (`internal/ledger/tax_filing.go:236-263, 158-230`).
- **Deposit and cheque negative/positive line sides.** Go flips negative lines exactly as Laravel does (`internal/ledger/v1_banking.go:1377-1416`).
- **Fixed-asset generator rounding.** The scheduled generator uses Laravel's floor-and-final-month-remainder schedule (`internal/ledger/depreciation_drafts.go:120-150`), so the generator is at parity. The Vue-only per-month "Post depreciation" button uses a rounded monthly amount (`internal/ledger/assets.go:467-476`), but Laravel has no such user action; I did not count it as a parity finding.
- **Contacts AP balance cache drift after changing a posted payment's payee.** Go does not use the stale cache; the staff list computes AP from the GL at read time (`internal/web/contacts.go:275-290`).

## What I did not check

- API v1 request/response parity for every resource: I read the shared ledger services and several controllers, but not every field, error envelope or ability matrix. The API rows above are `partial`/`no`.
- Rendering of every PDF: I checked the route, section, document loader, cheque method/reference guard and filename, not the layout, fonts, logos or coordinate placement.
- QuickBooks import/replay, the migration wizard, backup/restore and MCP rows; they are outside this area or belong to other lanes.
- Scheduled exchange-rate fetching and health alerting, recurring-document generation internals, and payroll-adjacent commands.
- The reports in the adjacent table (budget, vendor activity, open bills/POs, purchases, nonprofit statements); they overlap the reports lane and I only read their routes/manifest notes.
- Nonprofit posting internals for donations/grants/members beyond the forms/lists and options: deferred recognition, grant receivable/recognition method, member dues/renewal postings. The pages are wired and the fields exist, but I did not follow every journal line.
- Opening-balance importers (trial balance, AP/AR, cheques/deposits, inventory/assets), the finalize/unfinalize lock interaction and the trial-balance variance maths beyond the index page.
- Print/email side effects: no vendor/bill emails exist in Laravel to compare; the integrity and rate-health alert emails were not exercised.
- Bank statement import parsing/mapping/dedupe internals; I checked the route, mapping/profile surface and commit guards only.
- Full tax-return calculations (collected/paid/adjustments/VAT boxes) and every tax-return payment direction; I checked the filing/void lifecycle and the page fields.
