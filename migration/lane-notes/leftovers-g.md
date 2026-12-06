# Lane notes: leftover form parity (leftovers-g)

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-fb1aaa76-1a3daab2fa338db4`
Branch: `t3/complete-laravel-form-parity` (uncommitted, as requested)
Base commit: `03959845 feat(pocketbase): cheques at the pre-printed coordinates`

Scope: bills and reimbursements (form + `bill_lines` overrides), then every Vue
form with a Laravel counterpart under `resources/views/pages`: purchase orders,
vendor credits, expenses, bill payments, cheques, deposits, transfers, receipts,
sales receipts, invoices, credit memos, estimates, sales orders, recurring
documents, recurring journals, journal, journal templates, assets, asset
categories, budgets, donations, grants, members, time entries, pay runs,
payroll profiles and the settings pages.

Other lanes own QuickBooks replay, retention, mail/Turnstile, company onboarding,
payroll pages, statement preview and period override. Their files were not
changed except where a shared model/route needed a field (never a payroll page).
Gaps left in those areas are listed at the end instead of being edited.

US/English only. Laravel is the spec; no tax override was added to sales lines.

---

## 1. Bills and employee reimbursements

### 1.1 Fields

`resources/views/pages/bills/⚡form.blade.php` was compared field by field with
`web/src/views/BillsView.vue`, `internal/ledger/purchasing_ap.go` and
`internal/web/subledger_docs.go`.

| Laravel field / action | Rule, default, condition | Vue before | Vue after | Go before | Go after |
|---|---|---|---|---|---|
| Vendor combo (search/type-new) | required, exists contacts company + `is_vendor`; type-new trims name and creates active vendor | plain select of vendors, no new-vendor path | plain select; same API-created vendors; new-vendor path remains a gap | required vendor | required vendor |
| Bill # | required max 40 unique per company; prefilled `BILL-`/`REIM-`; duplicate warning when company preference and same vendor/reference | text, blank | text, blank (server assigns when blank) | required, generated when blank | same |
| Vendor reference | nullable max 100; duplicate-number guard uses it | text | text | `vendor_reference` | same |
| Terms | nullable exists; change recalculates due date from bill date | absent | select; change recalculates due date | `terms` | `terms_id` returned |
| Bill date | required date; default company today | required date | same | required | same |
| Due date | required date; default today + 30, or term's due date | required date, default today | required date, default today + 30 | required | same |
| Memo | nullable | text | text | text | same |
| Line item | nullable exists; choosing an item fills account, description, price and both default tax codes | absent | item select, fills the four defaults | `item` stored | same |
| Line account | required exists; active expense/asset/liability accounts plus referenced inactive accounts | select | same | required | same |
| Description | nullable | text | text | stored | same |
| Quantity | required numeric min 0 | text, > 0 in Vue | same | `decimalQuantityPattern`, > 0 | same |
| Unit cost | required `MoneyString` (2 decimals) | text | same | cents | same |
| Discount % | nullable numeric 0–100; line amount is gross − discount | text | text; preview uses the same half-away rounding | `line_discount_pct` | same |
| Primary tax code | nullable exists; items/accounts/contact defaults fill it; `purchase_only`/`both` only | absent (typed tax amount only) | select, filtered to purchase codes | `tax_code` | same |
| Secondary tax code | nullable exists; same defaults | absent | select | `secondary_tax_code` | same |
| Manual tax per code | nullable money string; pruned when its code is unticked; stays with the code if it changes slot | absent | one override input per selected code, keyed by code id | **not stored** (`tax_override_cents` existed only on input) | stored in `bill_lines` with `has_tax_override`/`has_secondary_tax_override` |
| Class | nullable exists; only when `features_classes` | select | same | `class` | same |
| Location | nullable exists; only when `features_locations` | select | same | `location` | same |
| Fund | not in the Blade form, but `bill_lines.fund_id` exists and the API accepts it | select | select (kept) | `fund` | same |
| Attachments | up to 10 MB, pdf/image/Office, queued before save or uploaded after | only on show/list | create queues files and uploads them after the bill is created; edit shows the panel | attachments routes | same |
| Save draft | draft only, redirects to edit | submit always saved | separate Draft button | SaveBill | same |
| Post bill | persists then posts; posted bills use Save changes and repost in place | **no post from form** | Post bill button; posted bills get Save changes | PostBill repost | same |
| Duplicate | show → `bills.create?from=id` prefills contact/terms/memo/lines | absent | Duplicate button on show; opens prefilled create | prefill is client-side | same |
| Duplicate bill-number warning | company preference, per vendor+reference, confirm modal | absent | confirm block using `warn_duplicate_bill_no` from bill options | `companies.warn_duplicate_bill_no` added in migration 1854 | same plus flag returned |
| Void/pay/print/reconcile | show actions | present | present | present | same |

Reimbursement form (`resources/views/pages/reimbursements/⚡form.blade.php`)
differs from bills: employee select (required, `is_employee`), no item, no
discount, no class/location/fund, no terms/vendor reference, and the same two
tax codes plus per-code override map.

| Laravel field | Vue before | Vue after | Go before | Go after |
|---|---|---|---|---|
| Employee | select | same | required employee | same |
| Reimbursement # | blank / generated | blank / generated | required/generated | same |
| Expense date / Pay by | default today / today | same | required | same |
| Memo | text | text | text | same |
| Description, account, qty, unit price | present | present | present | same |
| Primary/secondary tax code | present | present | present | same |
| Manual tax per code | **absent** | one input per selected code | input only | stored/returned/reposted |
| Attachments | Blade form has none | none | n/a | n/a |

### 1.2 Override lifecycle

- `migrations/1795701850_bill_line_tax_overrides.go` adds
  `has_tax_override`, `tax_override_cents`, `has_secondary_tax_override`,
  `secondary_tax_override_cents` to `bill_lines`. PocketBase numbers are not
  nullable, so the `has_` flags carry Laravel's nullable columns. The down step
  removes only those four fields. Migration 1795701854 adds
  `companies.warn_duplicate_bill_no` (bool, true for every existing company),
  backed by the bill options and the duplicate confirmation block.
- `prepareBillTaxes` records the override on the validated line only when the
  code is present, and the override wins over the calculated tax. A code removed
  from the line therefore has no amount to store.
- `saveDocLinesInTx` writes the flags/amounts when the line collection has the
  fields. `projectDocumentLine` reads them back, so reopening shows the typed
  amount instead of the calculated one.
- SaveBill deletes and recreates lines exactly like Laravel; the overrides are
  part of the new row, and a repost reads the stored `line_tax_cents`.
- `web/src/documents/purchaseDocumentForm.ts` is shared by the bill,
  reimbursement, purchase-order and vendor-credit views. It maps a stored line
  back to the form, prunes overrides for removed codes, computes the preview and
  sends the body. `purchaseDocumentForm.test.ts` imports the same functions.
- Copies/conversions Laravel carries them on: the bill Duplicate action
  (`purchaseLineFromResult`), purchase order → bill (purchase orders have no
  manual override fields, so there is nothing to carry), recurring documents
  (no overrides), and inbox promotion (uses the same `DocumentLineInput`
  override fields; the inbox lane owns its promotion screen). Bill duplicate is
  covered by the same round-trip test, and the override survives edit/repost.

### 1.3 Migration and backup classification

`bill_lines` gained four fields in backup `tableFields`:
`has_tax_override:bool tax_override_cents:number has_secondary_tax_override:bool
secondary_tax_override_cents:number`. No existing field was removed by any new
down migration.

---

## 2. Field tables for the other forms

Legend: **V** = Vue form, **G** = Go route/service, **OK** = present and
round-trip tested. "fixed" means this lane added it. Common document line fields
are listed once per form.

### 2.1 Purchase orders (`pages/purchase-orders/⚡form.blade.php`)

| Field/action | Rule/default/condition | V before | V after | G |
|---|---|---|---|---|
| Vendor | required, vendor | OK | OK | OK |
| PO # | required max 40, unique, generated when blank | OK | OK | OK |
| PO date / expected | required date / nullable date | OK | OK | OK |
| Terms | nullable exists | OK | OK | OK |
| Ship to | nullable max 120 | OK | OK | OK |
| Memo / vendor message | nullable | OK | OK | OK |
| Line item | nullable; fills account/desc/price/tax | select only | fixed: fills defaults | OK |
| Account / description / qty / unit price | required / nullable / numeric min 0 / money | OK | OK | OK |
| Discount % | nullable 0–100 | input, preview ignored it | fixed preview uses shared calculation | stored |
| Primary tax | nullable purchase code | OK | OK | OK |
| Secondary tax | nullable purchase code | **absent** | fixed select | OK |
| Class / location / fund | nullable, feature-gated | OK | OK | OK |
| Save / cancel / receive / cancel order / delete | form and show actions | OK | OK | OK |
| Line result fields | discounts/classes were not returned | - | - | fixed: result now returns discount and dimensions |

### 2.2 Vendor credits (`pages/vendor-credits/⚡form.blade.php`)

Same header as a vendor bill minus terms/date defaults; line has item, service
date, discount, two tax codes, class/location/fund.

| Field/action | V before | V after | G |
|---|---|---|---|
| Vendor, credit #, date, memo, vendor message | OK | OK | OK |
| Line item | select only | fixed defaults | OK |
| Account, description, qty, unit price | OK | OK | OK |
| Service date | **absent** | fixed date input | stored |
| Discount % | **absent** | fixed input + shared preview | stored |
| Primary/secondary tax | primary only | fixed second select | OK |
| Class/location/fund | OK | OK | OK |
| Post/void/delete/print | OK | OK | OK |
| Result line fields | service date/tax/item only | - | fixed dimensions + discount returned |

### 2.3 Expenses (`pages/expenses/⚡form.blade.php`)

Pay-now expense header: payment account/method, reference, expense date, payee
combo/name, memo; FX rate when the payment account is foreign; lines: account,
description, amount incl. tax, primary/secondary code, per-code manual tax,
class/location/fund. Reimbursement/1099/approval are separate lanes.

| Field/action | V | G |
|---|---|---|
| Payment account/method, reference/date/payee/memo | OK | OK |
| FX rate | OK when foreign | OK |
| Line amount, tax codes, overrides, dimensions | OK (`expenses/draft.ts` builder) | OK |
| Save draft / post / void / delete / attachments | OK; attachments panel added to edit form | OK |

This form already had the correct shared-builder pattern; it was used as the
template for `purchaseDocumentForm.ts`.

### 2.4 Bill payments (`pages/bill-payments/⚡form.blade.php`)

| Field/action | Rule/condition | V | G |
|---|---|---|---|
| Vendor/employee toggle | vendor or employee role | OK | OK |
| Contact | required, role match | OK | OK |
| Payment # | required max 40 unique | OK | OK |
| Date | required | OK | OK |
| Pay from | required, `BillPaymentSource` | OK | OK |
| Method | nullable | OK | OK |
| Reference | required when the method is a cheque | OK | OK |
| Memo | nullable; defaults to vendor account number | OK | fixed: vendor change fills an empty memo from `account_no` |
| Apply table | server-built; only Apply is editable; positive amounts only | OK | OK |
| Save/pay/print/void/delete | posts and reposts as one transaction | OK | OK |
| **Edit route** | Laravel edits drafts | Vue called `PUT /bill-payments/{id}` | **fixed: PUT route added** with the same Vendors gate and edit lease |

### 2.5 Cheques (`pages/cheques/⚡form.blade.php`)

| Field/action | Rule/condition | V before | V after | G |
|---|---|---|---|---|
| Bank account | required, bank subtype | OK | OK | OK |
| Cheque # / date | required / required | OK | OK | OK |
| Payee contact/name | contact nullable; name required | OK | OK | OK |
| Payee address line1/2, city, region, postal, country | nullable; address snapshotted; blanks fall back to contact billing | **absent** | fixed six inputs; sent as `payee_address` | fixed payload/response |
| Memo | nullable | OK | OK | OK |
| Line account/contact/description/amount | required/…/required money | OK | OK | OK |
| Primary/secondary tax code | nullable | primary/secondary present | OK | OK |
| Manual tax per code | nullable; dropped for AR/AP lines | **absent** | fixed per-code inputs | stored/returned |
| Class/location/fund | nullable feature-gated | OK | OK | OK |
| Save draft / save and post / edit / post / void / delete / print | present | OK | OK | OK |
| Attachments | upload rules | show only | edit form panel added | OK |

### 2.6 Deposits (`pages/deposits/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Bank account, deposit #, date, memo | OK | OK |
| Undeposited receipt rows with include checkbox | OK | OK |
| Other line account/amount/description/class/location | OK | OK |
| Fund (collection supports it; Blade other-lines do not show it) | present | OK |
| Save/post/void/delete | OK | OK |

### 2.7 Transfers (`pages/transfers/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| From/to account | OK | OK |
| Transfer # / date / memo | OK | OK |
| From amount | OK | OK |
| To amount (required when cross-currency) | OK only cross-currency | OK |
| Save/post/void/delete | OK | OK |

### 2.8 Customer receipts (`pages/receipts/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Customer, receipt #, date | OK | OK |
| Deposit-to account | OK | OK |
| Payment method, reference, memo | OK | OK |
| Amount + invoice applications (server balance checks) | OK | OK |
| Recent-invoice selector | open-invoice rows | OK |
| Post/void/refund/print | OK | OK |

### 2.9 Sales receipts (`pages/sales-receipts/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Customer (optional), receipt #, date, deposit-to, method, reference, memo | OK | OK |
| Line item/account/description/qty/unit price | OK | OK |
| Discount % | OK | OK |
| Primary/secondary tax code | OK | OK |
| Class/location/fund | OK | OK |
| Service date (line model supports it; Blade has none) | present | stored |
| Save/post/void/delete/print | OK | OK |

### 2.10 Invoices (`pages/invoices/⚡form.blade.php`)

| Field/action | Rule/condition | V before | V after | G before | G after |
|---|---|---|---|---|---|
| Customer | required customer | OK | OK | OK | OK |
| Invoice #, date, due date | required/unique/generated | OK | OK | OK | OK |
| Terms, sales rep | nullable exists; terms recalculates due date | OK | OK | OK | OK |
| Form style | nullable exists | OK | OK | OK | OK |
| Customer PO / ship date / ship via / FOB / tracking | nullable/max | OK | OK; clearing now sends empty | OK | OK |
| Customer message / memo | nullable | OK | OK | OK | OK |
| Field visibility toggles | session/company setting | **absent** | fixed Fields menu (sales rep/memo/message/item/qty/tax/service date/account) | n/a | n/a |
| **Document discount %** | nullable numeric 0–100, clamped to subtotal; posts to Sales Discounts | **absent** | fixed input and totals row | **absent** | fixed columns/input/result/posting |
| Line item/account/description/service date | nullable/required/nullable/date | OK | OK | OK | OK |
| Qty/unit price/discount/markup | numeric/money/0–100/min 0 | OK | OK | OK | OK |
| Primary/secondary tax | nullable sale codes | OK | OK | OK | OK |
| Class/location/fund | nullable feature-gated | OK | OK | OK | OK |
| Field visibility toggles, template picker | session/Livewire conditional display; persisted to invoice settings | template picker only | fixed: Fields menu persists each toggle through the invoice-settings API and hides the field | n/a | n/a |
| Save draft/post/print/send/pay/refund/void | present | OK | OK | OK | OK |

Migration `1795701851_invoice_document_discount.go` adds
`document_discount_cents`/`document_discount_pct`; the down step removes only
those. The poster writes a debit to a "Sales Discounts" income account (created
at the first free 49xx code) like `InvoicePoster::salesDiscountsAccount`.

### 2.11 Credit memos (`pages/credit-memos/⚡form.blade.php`)

| Field/action | V before | V after | G before | G after |
|---|---|---|---|---|
| Customer, credit #, date, sales rep, memo | OK | OK | OK | OK |
| **Customer message** | **absent** | fixed input | **absent** | fixed column/input/result |
| Line item/account/description | OK | OK | OK | OK |
| Service date | **absent** | fixed date input | stored | OK |
| Qty/unit price/discount | OK | OK | OK | OK |
| Primary/secondary tax | OK | OK | OK | OK |
| Class/location/fund | OK | OK | OK | OK |
| Post/void/refund/print | OK | OK | OK | OK |

Migration `1795701852_credit_memo_customer_message.go` adds only that column.

### 2.12 Estimates (`pages/estimates/⚡form.blade.php`)

| Field/action | V before | V after | G |
|---|---|---|---|
| Customer, estimate #, date, expiry | OK | OK | OK |
| **Terms** | **absent** | fixed select | OK |
| Sales rep, customer PO | OK | OK | OK |
| Memo, customer message | OK | OK | OK |
| Line item/account/description/service date/qty/price/discount | OK | OK | OK |
| Primary/secondary tax | OK | OK | OK |
| Class/location/fund | OK | OK | OK |
| Accept/reject/convert/print/delete | OK | OK | OK |

### 2.13 Sales orders (`pages/sales-orders/⚡form.blade.php`)

| Field/action | V before | V after | G before | G after |
|---|---|---|---|---|
| Customer, order #, date, expected | OK | OK | OK | OK |
| Terms, sales rep | OK | OK | OK | OK |
| **Customer PO** | **absent** | fixed input | **absent** | fixed column/result |
| **Ship date / ship via / FOB / tracking** | **absent** | fixed inputs; clearing sends empty | **absent** | fixed columns/result/web projection |
| Memo, customer message | OK | OK | OK | OK |
| Line item/account/description | OK | OK | OK | OK |
| **Service date** | **absent** | fixed input | DB field existed | fixed result/row projection |
| Qty/price/discount | OK | OK | OK | OK |
| Primary/secondary tax | OK | OK | OK | OK |
| Class/location/fund | OK | OK | OK | OK |
| Cancel/fulfil/print/delete | OK | OK | OK | OK |

Migration `1795701853_sales_order_shipping_fields.go` adds only
`customer_po`, `ship_date`, `ship_via`, `fob`, `tracking_no`; `sales_rep` and
`terms` already existed from `1795700204`, so the down step does not touch them.

### 2.14 Recurring documents (`pages/recurring/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Document type (invoice/bill) | derived from route | OK |
| Automation mode, name, contact, vendor reference, terms, memo | OK | OK |
| Frequency, start, day anchor/day of month, end type/date/max occurrences | OK | OK |
| Line item/account/description/qty/price/tax codes | OK | OK |
| Generate now/pause/resume/delete | OK | OK |
| Drafts generated from the template carry the stored codes/overrides fields where the source has them | n/a | OK |

### 2.15 Recurring journals (`pages/recurring-journal/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Name, memo, journal template | template picker is in the template screen; schedule form has name/memo | OK |
| Frequency/start/day anchor/end | OK | OK |
| Line account/debit/credit/memo/class/location/fund | OK | OK |
| Generate/pause/resume/delete | OK | OK |

### 2.16 Journal (`pages/journal/⚡form.blade.php`)

| Field/action | Rule/condition | V before | V after | G |
|---|---|---|---|---|
| Entry #/date/memo | required/max/date/nullable | OK | OK | OK |
| Template picker | fills lines when creating | **absent** | fixed picker + "save as template" | templates route |
| Line account | required, active | OK | OK | OK |
| Contact | nullable, AR/AP role rules | **absent** | fixed select | stored |
| Tax code | nullable exists | **absent** | fixed select | stored |
| Debit/credit | exactly one side, balances | OK | OK | OK |
| Line memo | nullable | OK | OK | OK |
| Class/location/fund | nullable feature-gated | OK | OK | OK |
| Foreign currency/rate/foreign debit+credit | shown when the account currency differs; positive rate required | **absent** | conditional block; positive-rate validation before send | stored; server validates currency + rate + one foreign side |
| Save draft/post/void/reverse | present | OK | OK | OK |
| Attachments | none in Blade journal form | n/a | n/a | n/a |

`journal_read.go` now projects `tax_code_id`, `currency_code`, `fx_rate`,
`foreign_debit_cents`, `foreign_credit_cents`; the legacy command line input
(`ledger.LineInput`) carries them through the same transaction.

### 2.17 Journal entry templates (`pages/journal-entry-templates/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Name, active | OK | OK |
| Line account/debit/credit/memo/class/location/fund | OK | OK |
| Save/delete/create draft from template | OK | OK |

### 2.18 Assets (`pages/assets/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Asset #, name, description, category, serial, location | OK | OK |
| Asset/accumulated/depreciation accounts | OK | OK |
| Acquired/in-service dates, cost, salvage, life | OK | OK |
| Auto-depreciate conditional required accounts/dates/life | OK | OK |
| Status/disposal date conditional/disposal notes/notes/active | OK | OK |
| Depreciate now/dispose/print | OK | OK |

### 2.19 Asset categories (`pages/settings/lists/⚡asset-categories.blade.php`)

| Field/action | V | G |
|---|---|---|
| Name, description, default asset/accumulated/depreciation accounts, useful life, active | OK (`SettingsListsView`, `referenceListsApi`) | OK |
| CCA class | Canada-only; US build has no field | n/a |

### 2.20 Budgets (`pages/budgets/form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Name, fiscal year, class, location, notes | OK | OK |
| Seed blank / actuals / copy existing | OK | OK |
| Twelve month columns per account | OK | OK |
| Save/delete/duplicate | OK | OK |

### 2.21 Donations (`pages/donations/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Contact, gift type, date, amount | OK | OK |
| Deposit-to, revenue, deferred account | OK | OK |
| Restricted flag/fund/restriction note | OK | OK |
| Notes | OK | OK |
| Post/void/receipt | post/void in Vue; receipt is the donation-receipts screen | OK |

### 2.22 Grants (`pages/grants/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Funder, name, award, restricted, fund | OK | OK |
| Period start/end, receivable on award | OK | OK |
| Deposit/deferred/revenue accounts | OK | OK |
| Recognition method, notes | OK | OK |
| Post/recognize/void | OK | OK |

### 2.23 Members (`pages/members/⚡form.blade.php`)

| Field/action | V | G |
|---|---|---|
| Existing contact or new contact/company/display name/email/phone/billing address | OK | OK |
| Level, joined/started/expires, dues, auto-renew, notes, active | OK | OK |
| Bill dues/print/cancel | OK | OK |

### 2.24 Time entries (`pages/payroll/time-entries/⚡index.blade.php`)

| Field/action | V | G |
|---|---|---|
| Employee, date, hours, pay code, description | OK | OK |
| Billable, customer, service item, rate, class | OK | OK |
| Approve/reject/bill time | OK | OK |
| Location | Go supports it; Blade does not show it | stored |

### 2.25 Settings pages

Spot-checked against their Blade forms: profile (English-only locale is
intentionally fixed), security, appearance (calculator mode + Escape), navigation,
company details/modules/branding, invoice settings, inventory settings,
currencies, backup/export, legal, inbox email and the list editors. No missing
settings field was found. Payroll settings belongs to the payroll lane.

---

## 3. Fixes made in this lane

1. `bill_lines` tax-override storage/read/repost and the bill/reimbursement UI.
2. Bill form: item defaults, both tax codes, per-code manual tax, terms, post
   button for a new bill, Save changes for a posted bill, duplicate action,
   edit-form attachments.
3. Purchase orders: secondary tax, item defaults, discount preview, result
   dimensions/discount.
4. Vendor credits: service date, discount, secondary tax, item defaults, result
   dimensions/discount.
5. Cheques: payee address, per-code overrides, edit-form attachments.
6. Bill payments: the missing `PUT /bill-payments/{id}` edit route (same
   Vendors section and edit-lease checks as create/actions).
7. Invoices: document-level discount in schema, save, totals, posting and UI.
8. Credit memos: customer message in schema/save/result/UI and line service date.
9. Estimates: terms selector.
10. Sales orders: customer PO and the five shipping fields in schema, save,
    result, web projection and UI; line service date in the result/projection;
    clearing a field now sends an empty string instead of preserving the old
    value.
11. Journal: line contact, tax code, dimensions and foreign currency/rate/amounts
    in the legacy command path, detail projection, and the form; template picker
    and save-as-template.
12. Reference list `items` now returns description, income/expense account,
    default price and both default tax codes so the bill/PO/vendor-credit item
    pickers can apply the same defaults Laravel's do.

## 4. Remaining differences (owned elsewhere)

Payroll pages are owned by the payroll lane. They were not edited. Fields the
Vue pages do not yet expose:

- `PayRunsView`: pay-from bank account; add/edit/remove manual earnings per
  employee (it preserves existing manual earnings from the server but cannot
  create or change them).
- `PayrollEmployeesView` (payroll profile): pay basis, annual salary/hourly
  rate, default hours per period, province of employment, payroll schedule,
  TD1 federal/provincial codes and claims, additional tax per period,
  authorized annual deductions, CPT30 election date, income-tax/Indian Act/
  workers-comp exemptions, workers-comp rate, vacation policy and rate,
  banked-overtime agreement/multiplier, wage expense account, opening balances
  and as-of date, recurring earnings/deductions/contributions/accruals, time-off
  policy opening balances, and ROE termination fields.
- Payroll settings pages: the payroll lane owns them.

The bill vendor picker is a plain select; it does not type-to-create a new
vendor inline (Laravel's combo does), so a new vendor must be added on the
Contacts page first. The bill duplicate-number warning is client-side like
Laravel's Livewire guard;
the server still relies on the unique bill-number index for `bill_no` itself.
New bills queue attachments in the form and upload them immediately after the
create call, so a failed create cannot leave orphan files.

The inbox promotion screen is owned by the documents/inbox lane; its bill input
already carries the override fields this lane made storable.

## 5. Tests

Added live-server round-trip tests under `internal/web/postingtest` (real
PocketBase app + HTTP router, real stored rows; no mocks):

- `form_roundtrip_test.go`
  - `TestBillAndReimbursementRoundTripPreservesEveryColumn`: creates a bill with
    item, both codes, both overrides, discount, dimensions and terms; GETs it;
    PUTs exactly the Vue body; compares every `bills`/`bill_lines` column (line
    identity/autodate excluded); posts and repeats; then does the reimbursement
    equivalent.
  - `TestBillOverrideDroppedWithCode`: removing the code drops the override.
  - `TestBillLineSafeguardsRefuseDuplicateCodesAndOrphanOverrides`: duplicate
    code refused; another company's tax code refused.
- `form_roundtrip_banking_test.go`
  - `TestPurchaseOrderAndVendorCreditRoundTrip` (including secondary code, item,
    service date, discount and dimensions).
  - `TestExpenseChequeDepositTransferRoundTrip` (overrides, payee address,
    dimensions).
  - `TestBillPaymentRoundTrip` (all header fields + application; anonymous 401,
    custom member without Vendors 403, other company slug 404).
- `form_roundtrip_sales_test.go`: `TestSalesDocumentRoundTrip` for invoice
  (document discount, shipping, line markup/tax/dimensions), credit memo
  (customer message/service date), estimate (terms), sales order (shipping,
  customer PO, result fields), sales receipt and customer receipt applications;
  also refuses a 150% document discount, proves clearing the discount stores
  zero, and proves clearing every sales-order shipping field stores empty.
- `form_roundtrip_journal_nonprofit_test.go`
  - `TestJournalAndTemplateRoundTrip` (tax/contact/foreign fields; invalid
    foreign rate refused; template dimensions).
  - `TestRecurringDocumentAndJournalRoundTrip`.
  - `TestAssetBudgetDonationGrantMemberRoundTrip`.
  - `TestTimeEntryRoundTrip`.
- `web/src/documents/purchaseDocumentForm.test.ts`: imports the same builder the
  bill/reimbursement/PO/vendor-credit views use and proves both codes, both
  per-code amounts, pruning, preview, reimbursement shape, duplicate-code and
  invalid-override refusal.

Existing Vue view tests were updated only where the form intentionally changed
(draft button, +30 due date, empty payee address, empty shipping strings).

## 6. Safeguards and mutation results

Each mutant was applied alone in a copy outside this worktree
(`/private/var/folders/.../lineledger-mutants2-*`), after the same targeted
tests passed on the unmutated copy. Named tests that failed:

| Mutant | File | Failing test |
|---|---|---|
| Duplicate tax-code guard removed (`if false`) | `internal/ledger/bill_taxes.go` | `TestBillLineSafeguardsRefuseDuplicateCodesAndOrphanOverrides` |
| Invoice discount upper clamp and subtotal clamp removed | `internal/ledger/sales_ar.go` | `TestSalesDocumentRoundTrip` |
| Bill-payment PUT route renamed away | `internal/web/subledger_docs.go` | `TestBillPaymentRoundTrip` |
| Journal foreign-rate validation removed | `internal/ledger/service.go` | `TestJournalAndTemplateRoundTrip` |
| Sales-order `customer_po` not persisted | `internal/ledger/sales_orders.go` | `TestSalesDocumentRoundTrip` |
| Invoice `document_discount_cents` not persisted | `internal/ledger/sales_ar.go` | `TestSalesDocumentRoundTrip` |
| Credit memo customer message not persisted | `internal/ledger/sales_ar.go` | `TestSalesDocumentRoundTrip` |
| Cheque `payee_address` decode removed | `internal/web/banking_documents.go` | `TestExpenseChequeDepositTransferRoundTrip` |
| Journal line tax code not persisted | `internal/ledger/service.go` | `TestJournalAndTemplateRoundTrip` |
| Vendor-credit class projection removed | `internal/ledger/vendor_credits.go` | `TestPurchaseOrderAndVendorCreditRoundTrip` |
| Bill line override flag/value not stored | `internal/ledger/sales_ar.go` | `TestBillAndReimbursementRoundTripPreservesEveryColumn` |
| Sales-order web projection dropped shipping values | `internal/web/sales_orders.go` | `TestSalesDocumentRoundTrip` |
| Invoice discount clearing disabled | `internal/ledger/sales_ar.go` | `TestSalesDocumentRoundTrip` |
| Sales-order customer PO never cleared when empty | `internal/ledger/sales_orders.go` | `TestSalesDocumentRoundTrip` |
| `prunePurchaseOverrides` returned the line unchanged | `web/src/documents/purchaseDocumentForm.ts` | `purchaseDocumentForm.test.ts > prunes an override when its code is removed…` |

## 7. Authentication / authorization

No authentication or authorization rule was weakened. The only route change is
the missing `PUT /api/lineledger/companies/{slug}/bill-payments/{id}`: it uses
`authorizeSectionRoute(..., SectionVendors)`, the same audience as create, and
`runStaffLedgerAction` for the edit lease, then `SaveBillPayment`. The test
proves anonymous 401, a custom member without Vendors 403, and another company's
slug 404. Reference-list item reads are still behind the existing settings list
authorization; journal detail still requires Accounting. The only shared
creation-path edit is one line in `internal/companies/service.go` that saves
`warn_duplicate_bill_no = true` on a new company, matching Laravel's column
default; it does not change onboarding behaviour or access.

## 8. Checks run

All run after the implementation was complete:

- `gofmt -l cmd internal migrations` — no output.
- `go vet ./...` — no output.
- `go test ./... -count=1 -timeout=60m` — every package `ok`, no `FAIL`.
- `go test -race ./internal/ledger ./internal/web ./internal/web/postingtest
  ./internal/companies ./internal/backup ./migrations -count=1` — every package
  `ok`.
- `cd web && npm test` — 128 files, 661 tests passed.
- `cd web && npx vue-tsc --noEmit` — exit 0.
- `cd web && npm run build` — exit 0 (Vite only prints its usual >500 kB chunk
  advisory).
- `python3 migration/check_parity_manifest.py` — PASS.
- `python3 migration/check_schema_map.py` — valid (158 tables, 144 models, 63
  posting columns).
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` — no
  vulnerabilities.
- `git diff --check` — exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` — ok.

## Review corrections

- The journal form accepted any currency, rate and amounts that had the right shape. It uses the REST API's port of `ForeignJournalLines`: the account's currency, the same side, and an amount that agrees at the rate.
- A document discount larger than the subtotal is clamped, as in `SaveInvoice`; a percentage over 100 stays refused, as in the form.
