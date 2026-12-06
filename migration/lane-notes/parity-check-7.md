# Parity check 7 — API v1 and AI tools (MCP / OAuth)

**Worktree:** `/Users/dani/.t3/worktrees/lineledger/t3-7ed1eb1a-ad989817122af09a`
**HEAD verified:** `4978d339c56eb2eaf2d19b2520b57ebd496c322a` (`feat(pocketbase): audit request details, draft audit rows, asset sources, stock movement details`)
**Report written:** `migration/lane-notes/parity-check-7.md` only. No other worktree edits, commits, pushes, stash or reset.

## Scope and method

This review compares **every `api.v1.*` row in `migration/parity-manifest.yaml` (143 unique endpoint rows)** with the Laravel controller/request/resource/action and with the Go handler/service. The Laravel side is read from `app/Http/Controllers/Api/V1`, `app/Http/Requests/Api/V1`, `app/Http/Resources/Api/V1`, `app/Http/Middleware`, `routes/api.php`, `resources/api/openapi.yaml`, `app/Mcp`, `routes/ai.php`, `config/mcp.php` and the actions/posters those controllers call. The Go side is read from `internal/apiv1`, `internal/mcp`, `internal/oauth`, `internal/access` and `internal/ledger`. I compared handlers, not the Go tests; existing tests were used only to confirm a finding or to understand intended behaviour.

Runtime proofs were made in a **copy outside the worktree**:
`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/parity7`
(the `zz_parity7_*_test.go` files there are throwaway probes). The worktree itself was not modified except for this report.

Already-reported differences in `parity-check-{1,2,3,4,5,6}.md` are not repeated. The following are also out of scope and were not judged: Canada/UK features, French/other languages, donation receipts, passkeys, stock adjustments (reasons/lines/validation), items, deposits, receipts, accounts' currency and opt-in flags, cheque numbers, and tax-payment fields.

Two further deliberate decisions are not findings: API keys and AI-app approval always need the password step-up; an API key with no abilities is refused. Where those decisions conflict with the served OpenAPI document, the documentation mismatch is reported as P7-09.

---

## Part 1 — API v1, resource by resource

### 1. Customers, vendors and employees (`api.v1.{customers,vendors,employees}.*`)

Shared `AbstractContactController` / `AppliesApiListFilters` vs `internal/apiv1/contacts.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | `search` over `display_name`, `company_name`, `email`; `sort` over `display_name`, `created_at`, `id`; default `display_name asc`; `page`/`per_page` (25 default, 100 cap); no `status` filter, so inactive contacts stay; role filter; soft-deleted rows excluded; response collection + `links`/`meta` | matches |
| `.show` | role mismatch → 404; response keys `id, display_name, company_name, first_name, last_name, email, phone, tax_number, is_customer, is_vendor, is_employee, invoice_emails_enabled, reminder_emails_enabled, billing_address, shipping_address, default_terms_id, default_tax_code_id, default_income_account_id, notes, created_at`; `account_no`, `is_active`, `default_expense_account_id` accepted but not returned | matches |
| `.store` | required `display_name` max 255; nullable strings; `email`; booleans; address objects with `country` size 2; company-scoped active payment term, active tax code, active Income/Expense account; role flag set without clearing other roles; defaults `is_active=true`, both email preferences false | matches (Go trims before length/required; Laravel `TrimStrings` does the same) |
| `.update` | `PUT`/`PATCH` full-replacement semantics: required `display_name`; omitted scalar/address/relation fields clear, omitted `is_active` and email preferences keep stored values; role flag only ever set | matches |
| `.destroy` | soft delete, 204; update/delete take the shared contact lease (423 while staff edits) | matches |

No finding in this resource.

### 2. Sales orders (`api.v1.sales-orders.*`)

`SalesOrderController` + `Store/UpdateSalesOrderRequest` + `SalesOrderResource` vs `internal/apiv1/sales_orders.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | `from`/`to` on `order_date`; `status` filters the **stored** status, not derived `partial`/`closed`; search `order_no`/`memo`; sorts `order_date`, `expected_date`, `order_no`, `total_cents`, `id`; default `id desc`; page size 25/100 | matches |
| `.show` | derived status (`open`, `partial`, `closed`, `cancelled`); lines with `qty_ordered`, `qty_invoiced`, `qty_backordered` all 4-decimal strings; per-line tax totals; no `form_style` etc. | matches |
| `.store` | customer contact required; `order_date`; `expected_date >= order_date`; terms; memo/customer message; lines 1..1000; qty `gt:0,max:1000000`; unit price `0..999999999999`; account required; item/tax codes company-scoped | matches on values (Go uses `canonicalPositiveQty`); **P7-04** for strict unknown fields |
| `.update` | only while effective status is editable (409 once partial/closed/cancelled); `order_no` not accepted; line replacement | matches |
| `.fulfill` | body `lines` keyed by sales-order-line id; positive numeric <= 1,000,000; over-fulfilment/unknown ids → 409/422; creates a **draft** invoice; returns 201 invoice | matches |
| `.cancel` | already cancelled → 409; fully invoiced → 409; returns 200 order | matches |
| `.destroy` | partial/closed → 409; open/cancelled delete; 204; edit lock | matches |

No resource-specific finding; the cross-cutting strict-decoder rule is P7-04.

### 3. Invoices (`api.v1.invoices.*`)

`InvoiceController` + `Store/UpdateInvoiceRequest` + `InvoiceLineRules` + `InvoiceResource` vs `internal/apiv1/invoices.go` and `internal/ledger/sales_ar.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | `from`/`to` on `invoice_date`; `status` (`draft/posted/partial/paid/void`); search `invoice_no`/`memo`; sorts `invoice_date`, `due_date`, `invoice_no`, `total_cents`, `id`; default `id desc`; 25/100; lines loaded | matches |
| `.show` | response keys including `sales_order_id`, `balance_cents = total − paid − reconciled`, `posted_at`, `journal_entry_id`, 4-decimal lines with both tax figures | matches |
| `.store` | `post` default true; `invoice_no` nullable max 50 unique; customer required; sales rep employee; dates; terms/form style; `customer_po` max 100; lines 1..1000; qty `gt:0,max:1000000`; unit price can be negative; account required; positive pre-tax total; poster failures roll back the whole create | **P7-04, P7-05, P7-06** |
| `.update` | voided → 409; posted → repost; `invoice_no` is **not** in `UpdateInvoiceRequest`; lines/prices/etc. full replacement | **P7-03** |
| `.post` | draft → post; posted → repost; voided → 409 | matches |
| `.refund` | only posted/partial/paid; receipt must belong to company and not be deleted; deposit account must be bank/undeposited; refund receipt 201; edit locks on invoice and payment | matches |
| `.destroy` | voided → 409; posted → void + 200 resource; draft → delete 204; reconciled lines → 422 | matches |

### 4. Receipts (`api.v1.receipts.*`) — partly checked

The receipt **fields** are being changed by another lane, so I did not treat field-level differences as findings. I compared the envelope, statuses, paging, sort/filter names, posting/voiding, edit locks and response relation shape; these match. Go additionally exposes `currency_code`, `fx_rate`, funding fields and `home_amount_cents` only on foreign receipts; the OpenAPI document already declares these additive fields. The receipt store/update decoder is strict about unknown fields (**P7-04**), but its field rules were not judged here.

No resource-specific finding; the cross-cutting strict-decoder rule is P7-04.

### 5. Credit memos (`api.v1.credit-memos.*`)

`CreditMemoController` + requests + `CreditMemoResource` vs `internal/apiv1/credit_memos.go` / `internal/ledger/sales_ar.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | date `credit_memo_date`; status; search; sorts; 25/100 | matches |
| `.show` | status, totals, memo, posted_at, JE id, 4-decimal lines | matches |
| `.store` | customer required; sales rep employee; date; number nullable max 50 unique; lines 1..1000; quantity allowed negative but not zero and within ±1,000,000; unit price `0..max`; positive credit total; post default true | matches on values; **P7-04** for strict unknown fields |
| `.update` | voided → 409; posted → repost; `credit_memo_no` is **not** in `UpdateCreditMemoRequest` | **P7-03** |
| `.post` | draft/repost; voided → 409 | matches |
| `.refund` | only posted; amount ≤ remaining refundable (422 with `amount_cents`); deposit account bank/undeposited; returns 201 receipt | matches |
| `.destroy` | voided → 409; posted → void 200; draft → 204; edit lock | matches |

### 6. Bills (`api.v1.bills.*`)

`BillController` + `Store/UpdateBillRequest` + `BillResource` vs `internal/apiv1/bills.go` / `internal/ledger/purchasing_ap.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | date `bill_date`; status; `bill_type` filter; search `bill_no`/`vendor_reference`/`memo`; sorts; 25/100 | matches (Go maps `reimbursement` to stored `employee_reimbursement`) |
| `.show` | `bill_type` maps back to `reimbursement`; totals, paid, memo, lines | matches |
| `.store` | contact role follows `bill_type` (vendor vs employee); no `bill_type` → vendor; number nullable max 40; dates; terms; lines; qty bounds | **P7-04** for strict unknown fields; otherwise matches |
| `.update` | voided → 409; posted → repost; **contact role follows the bound bill's stored type**; `bill_no`/`bill_type` are not accepted | **P7-02, P7-03, P7-05** |
| `.post` | draft/repost; voided → 409 | matches |
| `.destroy` | voided → 409; posted → void 200; draft → 204; edit lock | matches |

### 7. Bill payments (`api.v1.bill-payments.*`)

`BillPaymentController` + requests + resource vs `internal/apiv1/bill_payments.go` / `internal/ledger/purchasing_ap.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | date `payment_date`; status; search; sorts; 25/100; applications loaded | matches |
| `.show` | type mapping, totals, applications, posted/JE fields | matches |
| `.store` | contact role follows `payment_type`; source account rule; applications; over-application 422; post default true | **P7-04** for strict unknown fields; otherwise matches |
| `.update` | voided → 409; posted → repost; **`payment_type` is preserved from the stored payment** on draft edit (matches Laravel `SaveBillPayment`); `payment_no` is not in `UpdateBillPaymentRequest` | **P7-03** |
| `.post` | draft/repost; voided → 409 | matches |
| `.destroy` | voided → 409; posted → void 200; draft → 204 | matches |

### 8. Cheques (`api.v1.cheques.*`) — partly checked

Cheque **numbers** are out of scope. I compared bank-account subtype, payee/address snapshot, line accounts/contacts/amounts/tax codes, auto-number-on-omit, post/repost/void, filter/sort/paging, statuses and response shape. Those match. Go's `cheque_no` is not required (it invents a `CHQ-` number) whereas Laravel requires it; this is part of the out-of-scope cheque-number lane and is not counted.

No finding in this resource.

### 9. Deposits (`api.v1.deposits.*`) — partly checked

Deposit fields and the customer-receipt picker are being changed by another lane. I compared the response envelope, paging, statuses, posting/voiding, line arithmetic and the edit lock; these match. The API accepts both `sales_receipt_id` and `customer_receipt_id` lines, as Laravel does.

No finding in this resource.

### 10. Transfers (`api.v1.transfers.*`)

`TransferController` + requests + `TransferResource` vs `internal/apiv1/transfers.go` / `internal/ledger/transfers.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | date `transfer_date`; status; search; sorts `transfer_date`, `transfer_no`, `from_amount_cents`, `id`; 25/100 | matches |
| `.show` | both accounts, both amounts, `from/to_currency_code`, `from/to_fx_rate`, nullable `home_amount_cents`, status, JE id | matches |
| `.store` | from/to required, different; `TransferAccount` rule (active, opt-in, non-control); amounts 1..max; date; `post` default true | **P7-04** for strict unknown fields; otherwise matches |
| `.update` | voided → 409; posted → 409 (no repost); draft only; `transfer_no` accepted (Laravel also accepts it) | matches |
| `.post` | voided → 409; already posted → 409; draft only | matches |
| `.destroy` | voided → 409; posted → void 200; draft → 204; edit lock | matches |

No resource-specific finding; the cross-cutting strict-decoder rule is P7-04.

### 11. Bank reconciliations (`api.v1.bank-reconciliations.*`)

`BankReconciliationController` + requests + resource vs `internal/apiv1/bank_reconciliations.go` / `internal/ledger/bank_reconciliation.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | `from`/`to` on `statement_date`; `status`; `account_id`; sort `statement_date`, `completed_at`, `id`; default `statement_date desc`; 25/100 | matches |
| `.show` | balance figures, service-charge/interest fields and entry ids, `marked_line_ids`, status, `completed_at`, `completed_by_user_id` | **P7-07** |
| `.store` | bank/credit-card account; statement date; signed ending balance; optional service charge/interest with positive cents, date default statement date, company account | matches |
| `.update` | only in-progress; `marked_line_ids` present array max 100,000, every id on the reconciliation's account | matches |
| `.complete` | only in-progress; balance must be zero after marked lines; 200; no edit lock | matches |
| `.destroy` | in-progress cancel or latest completed undo; 204; no edit lock | matches |

Both contacts and bank-reconciliation routes pass through `resourceRouteInSection` in Go, so a platform-wide section kill switch makes these v1 endpoints return 404, whereas Laravel's API-key routes do not consult sections. I treated this as a deliberate production kill-switch behaviour (the comments say so) and did not count it, but it is a difference: every other v1 resource is ability-only.

### 12. Accounts (`api.v1.accounts.*`)

`AccountController` + requests + `AccountResource` vs `internal/apiv1/accounts.go` / `internal/ledger/accounts.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | search `code`/`name`; sorts `code`, `name`, `balance_cents`, `id`; default `code asc`; 25/100; no status filter | matches |
| `.show` | `type`, `subtype`, `normal_balance`, currency, parent, default tax code, description, cash-flow activity, system/active flags, balance, created_at | matches |
| `.store` | `code` max 20 unique per company; `name`; enum subtype; parent belongs to company and is a valid parent for the subtype; default tax code company-scoped; currency must be an enabled non-home code; cash-flow enum; `is_active` default true | matches |
| `.update` | full replacement; system account subtype change → 422; account with journal lines subtype change → 422; code uniqueness excluding self; currency/activity only when eligible | matches |
| `.destroy` | journal lines → 409 "Account has transactions; deactivate instead."; otherwise soft delete 204; edit lock | matches |

### 13. Journal entries (`api.v1.journal-entries.*`)

`JournalEntryController` + requests + `JournalEntryResource` vs `internal/apiv1/journals.go` / `internal/ledger` journal service.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | `from`/`to` on `entry_date`; no status filter (Laravel `status_column=null`); search `entry_no`/`memo`; sorts `entry_date`, `entry_no`, `id`; default `entry_date desc`; 25/100 | matches |
| `.show` | `is_posted`, `status` (`draft`/`posted`/`void`), debit/credit totals, posted/voided stamps, reversal links, line contact/tax, foreign amount/rate | matches |
| `.store` | at least 2 lines, max 1000; each debit/credit 0..max; contact required on AR/AP control lines; tax code company-scoped; foreign triple; balanced; post default true; idempotency optional (Go-only) | matches |
| `.update` | voided → 409; source-linked → 409; posted entry editable in place (balanced, old/new date out of locked period, no reconciled lines); draft normal save; edit lock | matches |
| `.post` | voided → 409; already posted → 409; draft only | matches |
| `.destroy` | voided → 409; posted → void 200; draft delete 204; idempotent replay of delete/post (Go-only) | matches |

### 14. Items (`api.v1.items.*`) — partly checked

Item fields are being changed by another lane. I compared route/ability, list filters/sorts/paging, response envelope and status codes only; item field rules were not judged. The Go handlers are present and respond with the expected shapes.

No finding in this resource.

### 15. Tax codes (`api.v1.tax-codes.*`)

`TaxCodeController` + requests + `TaxCodeResource` vs `internal/apiv1/tax_codes.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | search `code`/`name`; sorts `code`, `name`, `rate_basis_points`, `id`; default `code asc`; 25/100; no status filter | matches |
| `.show` | `rate_basis_points` integer when whole, decimal when fractional; agency; applies-to; recoverable/active flags; created_at | matches |
| `.store` | code max 20 unique; name max 255; rate 0..100000 (3 decimals); agency company-scoped; applies-to enum; defaults | matches |
| `.update` | same shape; code uniqueness excluding self; agency can be cleared | matches |
| `.destroy` | hard delete (Laravel `TaxCode` has no SoftDeletes); 204; referenced-by check in Go is stricter than Laravel but only blocks a delete that would leave dangling references | matches / deliberate strictness |

### 16. Tax agencies (`api.v1.tax-agencies.*`)

Name max 255; registration max 50; payable account company-scoped; active default; response `id, name, registration_number, payable_account_id, is_active, created_at`; list search name, sort name/id, 25/100; update/delete. All match.

### 17. Payment terms and payment methods (`api.v1.payment-terms.*`, `api.v1.payment-methods.*`)

Terms: `name` max 255, `days` 0..365, active default, search name, sort `name`/`days`/`id`, default `days asc`. Methods: `name`, `is_cheque`, `is_card`, active default, search name, sort `name`/`id`. Both hard-delete with 204. All match.

### 18. Tax returns (`api.v1.tax-returns.*`)

`TaxReturnController` + requests + `TaxReturnResource` vs `internal/apiv1/tax_returns.go` / `internal/ledger/tax_filing.go`.

| Endpoint | What I compared | Result |
|---|---|---|
| `.index` | date `period_end`; status (Go maps `draft`→`prepared`, `void`→`voided`); search `tax_return_no`/`filing_reference`; sorts; default `id desc`; 25/100 | matches |
| `.show` | totals, reconciliation, filing reference/notes, filed/voided stamps, snapshot lines and adjustments | matches |
| `.store` | agency required; dates; `period_end >= period_start`; number optional unique; notes 2000; filing reference 120; excluded ids; adjustments kind/account/nonzero amount/memo 255; draft only | matches |
| `.update` | only draft (409 otherwise); number is **not** accepted on update in Laravel and Go only sets it on create | matches |
| `.file` | only draft; `accepted_difference_cents` nullable; exact difference rule; 200 or 422; edit lock | matches |
| `.void` | only filed; reason default "Voided via API"; 200; edit lock | matches |
| `.destroy` | only draft; 204; edit lock | matches |

One shape difference: Laravel's `lines`/`adjustments` use `whenLoaded`, so the **index omits** those keys; Go's list projection includes them as empty arrays. This is additive, not a data difference; noted but not counted.

### 19. Tax return payments (`api.v1.tax-return-payments.*`) — partly checked

Tax-payment fields are out of scope. I compared list filters/sorts/paging, status codes, draft-only edit, post/void, and response envelope; those match. The status filter uses Go's `draft`/`posted`/`voided` mapping.

No finding in this resource.

### 20. Assets and asset categories (`api.v1.assets.*`, `api.v1.asset-categories.*`)

Assets: name, description, category, fixed-asset account rule, accumulated/depreciation accounts, serial/location, acquired/in-service dates, cost/salvage bounds, life 1..1200, status enum, disposal fields; response includes source pointers; update correctly **ignores `asset_no`** (matching `UpdateAssetRequest`); delete soft. Asset categories: name unique excluding deleted, description, default asset/accumulated accounts restricted to fixed assets, expense account restricted to Expense, life 1..1200, active default; update/delete; response shape. All match apart from the already-reported extra native asset statuses (PC6-02), which the API maps back to `in-service` where Laravel has no such status.

### 21. Stock adjustments (`api.v1.stock-adjustments.*`)

Not checked. Reasons, lines and validation are explicitly under active change in another lane, so every one of the six rows is left “not checked” rather than partially skimmed.

### 22. Cross-cutting API behaviour

**Pagination.** Default 25, cap 100, `page`/`per_page`, `data`/`links`/`meta`; Go builds the Laravel page window and echoes only whitelisted query keys into next/prev links. Path is absolute only when `AppURL` is configured (Laravel's `path` is always the request URL). Matches for a configured deployment; not counted.

**Rate limits.** 120/min per IP and 60/min per key, before authentication; 429 + `Retry-After`. Matches Laravel's `RateLimiter::for('api')`. **P7-09** covers the missing `X-RateLimit-*` headers promised by the spec.

**Status codes.** 401 missing/invalid/expired/revoked key; 403 insufficient ability; 404 missing or cross-tenant record; 409 lifecycle conflicts; 422 validation/posting/locked-period/filed-tax/reconciled-line; 423 edit lock with `Retry-After`; 429 rate limit. These match the Laravel renderers in `bootstrap/app.php:169-238` except for the validation-envelope details in **P7-08**.

**Abilities.** Go's `HasScope` implements the same write-implies-read and domain-implies-resource rules as `CompanyApiKey::hasAbility`. Contact resources are role-scoped; assets/asset-categories/accounts/tax use accounting/tax abilities; the ability strings match `app/Enums/ApiResource.php`.

**Audit.** Every Go write appends an audit row with actor, company, action, resource and payload; the existing tests assert the raw key/token never appears. I did not diff every API-v1 audit action name and payload key against Laravel's observer/action audit rows, so audit-name parity is only partly checked. No missing audit row was found on the write paths I traced.

**Idempotency.** Laravel v1 has no `Idempotency-Key` support. Go adds it on bill, bill-payment, receipt, sales-order, transfer and journal writes, with replay and payload-conflict handling. This is additive; no parity defect found.

---

## Part 2 — AI tools (MCP) and OAuth

### 2.1 Catalogue

Go registers the same 20 read tools, 5 write tools, 6 live resources (GIFI intentionally absent for US) and 4 prompts under the same names as Laravel (`FinancialSummaryTool` → `financial-summary-tool`, `MonthEndCloseReviewPrompt` → `month-end-close-review-prompt`, etc.). Server names/versions match; Go instructions are paraphrased (already recorded in the MCP lane note).

### 2.2 Authorization matrix

| Tool | Ability (API key) | Section (OAuth member) | Match |
|---|---|---|---|
| financial-summary, profit-and-loss, balance-sheet, cash-flow, trial-balance | `accounting:read` | Reports | yes |
| accounts-receivable | `sales:read` | Reports | yes |
| accounts-payable | `purchases:read` | Reports | yes |
| account-balance, chart-of-accounts | `accounting:read` | Accounting | yes |
| sales-report | `sales:read` | Reports | yes |
| inventory-status | `inventory:read` | Inventory | yes |
| find-contact | `sales:read` OR `purchases:read` | Customers OR Vendors | yes |
| list-invoices | `sales:read` | Customers | yes |
| sales-tax | `tax:read` | Reports | yes |
| form1099 | `purchases:read` | Reports | yes |
| company-profile | `accounting:read` | Settings | yes |
| items-catalog | `inventory:read` | Lists OR Inventory | yes |
| tax-codes | `tax:read` | Lists OR Reports | yes |
| contacts-directory | `sales:read` OR `purchases:read` | Customers OR Vendors | yes |
| payment-methods | `settings:read` | Lists | yes |
| propose-invoice | `invoices:write` | Customers | yes |
| propose-bill | `bills:write` | Vendors | yes |
| propose-expense | `journal-entries:write` | Accounting | yes |
| propose-journal-entry | `journal-entries:write` | Accounting | yes |
| confirm-proposal | none (token + stored tool gate) | stored tool's section | yes |

The API-key path is ability-only, as in Laravel (sections are a no-op there). The OAuth path applies the section gate on the live membership on every call; Go also re-checks the user, membership, role, token key and company on every request, which is stricter but not a missing feature.

### 2.3 Read tools — output and figures

| Tool | Arguments and limits | Figures verified | Result |
|---|---|---|---|
| financial-summary | `period`, `start`, `end`; default ytd | income, expenses including COGS, period net, fiscal-YTD net, bank cash, AR/AP | matches source (`MCPProfitAndLoss`, `MCPBalanceSheet`, `CashOnHand`, aging) |
| profit-and-loss | period fields | income/expense by account, totals, net | matches; Go appends COGS accounts at the end instead of in code order — cosmetic, not counted |
| balance-sheet | `as_of` | assets, liabilities, posted equity, prior retained earnings, current-year net, total equity, equation | matches |
| cash-flow | period fields | operating/investing/financing rows, net income, totals, beginning/ending cash | matches |
| trial-balance | `as_of` | fiscal trial balance, debit/credit column by normal balance/sign, totals, in-balance message | matches |
| accounts-receivable | `limit` 1..100 default 25 | customer rows largest first, total | matches; Go adds an “(Unattributed AR — no customer)” row when the GL control has unassigned lines — additive |
| accounts-payable | same | vendor rows, total, “doesn’t owe” text | matches |
| account-balance | `account`, period fields | exact code or partial name, ambiguity list, balance, opening/closing, last 10 lines | matches |
| sales-report | period, `group_by` customer/item/rep, `limit` default 10 | top rows, total, quantity, rep excludes pay-now receipts | matches |
| inventory-status | `low_only` | on-hand, reorder point, unit cost, reorder flag, counts | matches |
| find-contact | `name` required | one/many matches, AR/AP balances, short statements | matches |
| list-invoices | status/customer/rep/start/end/limit 25/100 | invoice no, customer, date, status, total, rep | matches; Go prints “Voided” for a void invoice where Laravel prints “Void” — cosmetic, not counted |
| sales-tax | period fields | collected/paid/net per agency, totals | matches |
| form1099 | `year` default current | threshold, published-year note, vendor totals, meets/below marker | matches |
| company-profile | none | identity, location, currency, fiscal year, features | **P7-12** (missing filing/contribution lines) |
| chart-of-accounts | none | code/name/subtype/flags/API id/balance | matches |
| items-catalog | none | name/SKU/price/inactive/inventory qty/API id | matches |
| tax-codes | none | agencies, codes, rate, applies-to, recoverable/active, API ids | matches |
| contacts-directory | none | customer/vendor rows, roles, email, inactive, API id | matches; Go can add “Other name” to a mixed role — cosmetic |
| payment-methods | none | name, cheque/inactive, API id | matches; Go says “check” where Laravel says “cheque” — cosmetic |

The API-id notes, “prefer the tool” text and money formatting are all present. The **money format** is the exception in P7-11.

**Worked examples for the computed read figures** (same arithmetic in both implementations):

- **financial-summary / profit-and-loss.** Income 100,000c, COGS 20,000c, other expenses 30,000c: income `1,000.00`, expenses `500.00`, profit `500.00`; the fiscal-YTD line is the balance-sheet current-year net for the same cutoff. Go sums `TotalExpenses + TotalCOGS`, which is the same set Laravel's `totalForType(Expense)` returns.
- **balance-sheet.** Assets 100,000c, liabilities 40,000c, posted equity 40,000c, prior retained earnings 10,000c, current-year net 10,000c: total equity `60,000c`; liabilities + equity `100,000c`; the equation line prints `1,000.00 = 400.00 + 600.00`.
- **cash-flow.** Net income 10,000c; operating adjustments +5,000c; investing −2,000c; financing +1,000c: operating `15,000c`, net change `14,000c`; beginning cash 20,000c → ending 34,000c. Both implementations take beginning cash from bank-account activity before the period.
- **accounts-receivable / accounts-payable.** Customer A 600c, customer B 400c → total `1,000c`; `limit:1` prints A and “1 more customer(s) with smaller balances”. AR excludes negative customer balances (credits) in both.
- **sales-tax.** Agency X collected 1,300c, paid 300c → net `1,000c`; the totals row sums every agency, and a refundable agency contributes a negative net.
- **form1099.** Vendor with 70,000c of reportable payments in 2025 is “meets threshold” ($600); 50,000c is “below threshold”; card/payment-app payments are excluded in both.

I verified these formulas by reading the shared ledger/reporting functions the tools call, not by re-running every fixture.

### 2.4 Write tools — proposal, preview, approval, commit

All five are registered on the Business Actions server, and each tool is refused unless **operator** `MCP_WRITE_ENABLED` and per-company `settings.mcp.agentic_writes` are both on. Confirm re-applies both.

| Tool | Inputs | Proposal/preview | Commit |
|---|---|---|---|
| propose-invoice | customer/contact_id, invoice_date, due_date, customer_message, lines (account/account_id, description, quantity, unit_price/unit_price_cents, tax_code_id), memo, post | resolves customer/accounts; rejects control accounts (AR/AP/undeposited/retained earnings); line preview; subtotal/tax/total; lock warning | SaveInvoice + optional PostInvoice |
| propose-bill | vendor/contact_id, bill_date, due_date, vendor_reference, lines, memo, post | vendor required, control accounts rejected, preview totals, lock warning | SaveBill + optional PostBill, always `bill_type=vendor` |
| propose-expense | date, expense_account/id, paid_from/id, amount/amount_cents, memo, post | positive amount, distinct accounts, control accounts rejected, paid-from eligibility checked | two-line journal entry, optional post |
| propose-journal-entry | entry_date, lines (account, debit/credit in dollars or cents, memo), memo, post | at least 2 lines, one positive debit or credit per line, balanced, control accounts rejected | journal entry, optional post |
| confirm-proposal | token | returns “already confirmed” result on replay, before expiry/opt-in/ability gates | transaction: revalidate accounts, compare preview, lock/filed-tax check, commit, store result, audit |

Handshake details:

- **Token:** 43-char base64 of 32 random bytes; stored only as a SHA-256 digest. Laravel stores a ULID in plaintext.
- **Expiry:** 24 hours; expired proposals refuse and write nothing. Matches Laravel.
- **One-time / replay:** a stored result makes a second confirm a no-op that returns the original result. A different API key, OAuth grant or company gets “No proposal was found”. Laravel only scopes by company, so Go is stricter.
- **What changes between proposal and approval:** Go stores a canonical payload and preview, and on confirm recomputes the preview; if the account names/rates/amounts now render differently, it refuses and asks for a new proposal. Laravel does not re-compare. This is stricter, not a missing parity feature, but it means a benign rename (e.g. an account name) can invalidate a pending proposal.
- **Idempotency / audit:** proposal creation and confirmation write `mcp.proposal_created` / `mcp.proposal_confirmed` audit rows; the token is never in the audit text. Laravel relies on the Save action’s audit only.
- **Kill switches:** both flags are re-read at propose and confirm; a confirmed proposal stays replayable after opt-out, matching Laravel.

**P7-01** is here: proposals pass the company’s home currency into SaveInvoice/SaveBill instead of leaving it to the action’s contact-currency resolution.

### 2.5 Resources and prompts

All 6 resource URIs, MIME types, titles and body sources match (`lineledger://company/profile`, `/accounts/chart`, `/tax/codes`, `/items/catalog`, `/contacts/directory`, `/lists/payment-methods`); each uses its companion tool’s ability/section. `resources/read` returns `{contents:[{uri,mimeType,text}]}`.

All 4 prompt names, titles, descriptions, one-argument schemas and fallbacks match. Go’s rendered text is a US-only paraphrase (the year-end prompt has no CRA/GIFI material, which is the intended US scope). One small difference: a **provided empty-string argument** falls back to the default in Go, while Laravel’s `??` keeps the empty string; not counted.

### 2.6 OAuth app flow

| Step | Laravel (Passport + `Mcp::oauthRoutes`) | Go | Result |
|---|---|---|---|
| Discovery | authorization-server + protected-resource metadata | same two documents plus per-resource metadata | matches in shape; Go advertises `mcp:read`/`mcp:write`, Laravel `mcp:use` (deliberate, recorded) |
| Registration | dynamic client registration, redirect domains from `config/mcp.php` (Claude + APP_URL) | `/oauth/register`, 20/min per IP, 300/min total, HTTPS/HTTP origins from `MCP_REDIRECT_DOMAINS`, 8 redirect URIs, public clients only | matches core flow; Go omits APP_URL from the allowed origins (deliberate log-safety) and rejects confidential clients |
| Authorization | Blade consent page, staff session, approve/deny | `/oauth/authorize` → SPA consent fragment; consent API; password step-up for approval; deny redirects with `access_denied` | matches outcome; Go adds the required password |
| Scopes | one `mcp:use` | read scope for Q&A path, write scope for actions path; scope must match the resource path | deliberate difference |
| Code / access / refresh | 10-minute code, 15-day access, 30-day refresh | 5-minute code, **15-minute access**, 30-day refresh | **P7-10** |
| Refresh | rotation + reuse handling | rotation with family revocation on reuse | stricter |
| Revocation | revoke token/app; access token dies | `/oauth/revoke`, authorized-apps list/delete, live token/session checks | matches |
| Company binding | `{company}` slug + membership | slug + live company/membership/role/token-key checks; token resource bound to the exact path | stricter, no gap found |

The consent page requests exactly one scope (the path-derived read or write), so a Q&A connector cannot be approved for write scope and an actions connector cannot be approved for read-only scope. I tried to disprove this and could not.

---

## Findings

### P7-01 — MCP-proposed invoices and bills are created in the home currency instead of the contact's currency

**Severity: wrong money or data.** Confidence: high; runtime-proven.

**Laravel.** `app/Mcp/Tools/Write/ProposeInvoiceTool.php:93-101` and `ProposeBillTool.php:91-100` stage a payload with **no `currency_code`**. `app/Actions/Sales/SaveInvoice.php:185-194` and `app/Actions/Purchasing/SaveBill.php:163-172` resolve the document currency from `$data['currency_code'] ?? Contact::find($contact_id)?->currency_code`. A EUR customer therefore produces a EUR invoice; a GBP vendor produces a GBP bill.

**Go.** `internal/mcp/action_payload.go:281-285` (invoice) and `:307-311` (bill) call `SaveInvoice`/`SaveBill` with `CurrencyCode: tenant.Company.GetString("currency_code")`. `assignSalesCurrency` sees an explicit non-empty home code and clears it (`internal/ledger/sales_currency.go:45-47`), so the contact's currency is never consulted. The resulting document has `currency_code=""` (home).

**Concrete request.** Company home USD and multi-currency enabled; customer `public_id 3001` with `currency_code="EUR"`; MCP `tools/call name=propose-invoice-tool`:

```json
{"contact_id":3001,"invoice_date":"2026-11-29","post":false,
 "lines":[{"account_id":3002,"unit_price":35.50}]}
```

then `confirm-proposal-tool {"token":"…"}`.

- Laravel: `invoices.currency_code = "EUR"`, line value 35.50 EUR, AR in the EUR control account.
- Go: `invoices.currency_code = ""`, line value 35.50 **USD**, AR in the home control account.

Probe output (copy outside the worktree):

```
=== RUN   TestZZParityMCPInvoiceUsesContactCurrency
    zz_parity7_test.go:42: MCP invoice currency = "", want EUR
--- FAIL
```

The same code path is used for bills (`action_payload.go:310`), so a GBP vendor bill is likewise posted in USD. This is not the REST API bug: `POST /api/v1/invoices` omits `currency_code` and correctly resolves the contact currency (existing `TestSalesOrderFulfillmentInvoiceUsesCustomerCurrency` asserts the same rule for sales-order fulfilment).

---

### P7-02 — A bill PATCH without `bill_type` reclassifies a reimbursement as a vendor bill (or rejects the update)

**Severity: wrong money or data.** Confidence: high; runtime-proven.

**Laravel.** `app/Http/Requests/Api/V1/UpdateBillRequest.php:28-45` derives the expected contact role from the **bound bill's** stored type (`$bill?->bill_type`), falling back to a supplied `bill_type` only when the route model is missing, then to vendor. `bill_type` is not in the rules, so `SaveBill` never receives it and the stored type is unchanged. Patching an employee reimbursement with its employee contact is accepted.

**Go.** `internal/apiv1/bills.go:477` decodes `billType := storedBillType(body.BillType)`; `storedBillType("")` is `"vendor"` (`internal/apiv1/document_errors.go:101-110`). `internal/ledger/purchasing_ap.go:387` writes `rec.Set("bill_type", billType)` unconditionally — unlike bill payments, which preserve the stored type at `purchasing_ap.go:964-965`. The update path therefore changes the type, or fails the contact check first.

**Concrete request.** `PATCH /api/v1/bills/1`:

```json
{"bill_no":"REIM-1","contact_id":901,"bill_date":"2026-05-01","memo":"changed",
 "lines":[{"account_id":5000,"quantity":"1","unit_price_cents":5000}]}
```

The bill was created with `"bill_type":"reimbursement"`.

- Employee contact 901 is employee-only:
  - Laravel: `200`, `bill_type:"reimbursement"`.
  - Go: `422 {"message":"The given data was invalid.","errors":{"document":["contact 901 is not a vendor"]}}` — probe `TestZZParityPatchBillDefaultsTypeToVendor`.
- Contact 902 is both employee and vendor:
  - Laravel: `200`, `bill_type:"reimbursement"`.
  - Go: `200`, **`bill_type:"vendor"`** — probe `TestZZParityPatchReimbursementBecomesVendor`. A repost then moves the balance from Employee Reimbursements Payable to Accounts Payable and changes every bill-type report.

This is the same class of bug the existing `UpdateBillPaymentRequest` explicitly avoids; bills lost that protection.

---

### P7-03 — Create-only document numbers are writable on PATCH

**Severity: missing rule.** Confidence: high; runtime-proven for invoices, source-read for the others.

**Laravel.** `UpdateInvoiceRequest`, `UpdateCreditMemoRequest`, `UpdateBillRequest` and `UpdateBillPaymentRequest` do not contain `invoice_no`, `credit_memo_no`, `bill_no` or `payment_no`. `$request->validated()` therefore omits them and the Save actions keep the stored number. The OpenAPI contract marks all four “Create only” (`resources/api/openapi.yaml:1058, 1153, 1210, 1256`).

**Go.** The shared store decoders are reused for update:
- `internal/apiv1/invoices.go:552` passes `InvoiceNo`;
- `internal/apiv1/credit_memos.go:518` passes `CreditMemoNo`;
- `internal/apiv1/bills.go:544` passes `BillNo`;
- `internal/apiv1/bill_payments.go:517` passes `PaymentNo`.

The ledger writers then set them on update: `internal/ledger/sales_ar.go:458` (`invoice_no`), `sales_ar.go:884` (`credit_memo_no`), `internal/ledger/purchasing_ap.go:388` (`bill_no`), `purchasing_ap.go:1039` (`payment_no`).

**Concrete request.** `PATCH /api/v1/invoices/1` with `"invoice_no":"INV-REWRITTEN"` and the other required invoice fields.

- Laravel: `200`, `invoice_no:"INV-ORIGINAL"` (the key is not in the validated data).
- Go: `200`, `invoice_no:"INV-REWRITTEN"` — probe `TestZZParityPatchInvoiceRewritesNumber`.

Assets already do this correctly: `internal/apiv1/assets.go:395-399` ignores `asset_no` on update because `UpdateAssetRequest` has no rule. Bills, invoices, credit memos and bill payments need the same guard.

---

### P7-04 — Unknown request fields are rejected instead of ignored

**Severity: missing rule (client compatibility).** Confidence: high; runtime-proven.

**Laravel.** A `FormRequest` validates only the keys it declares; extra keys are ignored by `validated()`. Sending a read-only field back (for example the `id` from a GET, or a future field) is harmless. This is standard Laravel `FormRequest` behaviour; the request classes declare their fields at `app/Http/Requests/Api/V1/StoreInvoiceRequest.php:18-60` and do not reject extras.

**Go.** `internal/apiv1/routes.go:276-287` sets `decoder.DisallowUnknownFields()` whenever `strict` is true. The strict document decoders are invoices (`internal/apiv1/invoices.go:483`), bills (`bills.go:471`), credit memos (`credit_memos.go:433`), bill payments (`bill_payments.go:450`), receipts (`receipts.go:557`), sales orders (`sales_orders.go:473`) and transfers (`transfers.go:372`). The decode failure becomes `422 {"errors":{"body":["Submit one valid invoice."]}}` (or the resource-specific body message), not a 201/200. Cheques, deposits, journal entries, accounts, contacts, assets/categories, tax, terms and methods decode non-strictly, so the API is inconsistent: the same “send the object back” pattern fails on the main document families and succeeds on the rest.

**Concrete request.** `POST /api/v1/invoices`:

```json
{"id":999,"post":false,"contact_id":501,"invoice_date":"2026-05-01",
 "lines":[{"account_id":4000,"quantity":"1","unit_price_cents":10000}]}
```

- Laravel: `201` — `id` is not a rule and is discarded.
- Go: `422 {"message":"The given data was invalid.","errors":{"body":["Submit one valid invoice."]}}` — probe `TestZZParityUnknownFieldRejected`.

Contacts, asset categories and tax agencies use `strict=false`, so the behaviour is inconsistent inside the API as well.

---

### P7-05 — Invoice/bill quantity accepts zero and values above 1,000,000; invoice/bill line quantity is not normalized to four decimals

**Severity: missing rule / minor response-format difference.** Confidence: high; runtime-proven.

**Laravel.** `StoreInvoiceRequest.php:54`, `StoreBillRequest.php:50` and `StoreSalesOrderRequest.php:42` require `numeric|gt:0|max:1000000`. The `InvoiceLine`/`BillLine` `quantity` is cast `decimal:4`, so the resource returns `"1.0000"`, `"0.5000"`, etc.

**Go.** Invoice/bill lines go through `internal/ledger/sales_ar.go:2170-2175`, which validates only `positiveQtyPattern` (`internal/ledger/quickbooks_subledgers.go:50`). That pattern allows `"0"`, 12 integer digits and up to four decimals; there is no `> 0` or `<= 1,000,000` check. The same raw string is stored and returned, so the response can be `"1"` or `"0"` rather than Laravel's four-decimal string. Sales orders use `canonicalPositiveQty` and are unaffected.

**Concrete request.** `POST /api/v1/invoices` with two lines, the first `"quantity":"0","unit_price_cents":10000` and the second a normal `"1"`.

- Laravel: `422`, `errors.lines.0.quantity` (“must be greater than 0”).
- Go: `201`; the first line is stored and returned as `"quantity":"0"`, `"line_subtotal_cents":0` — probe `TestZZParityInvoiceAcceptsZeroQuantity`.

A quantity of `"2000000"` is likewise accepted by Go and refused by Laravel. This is not wrong money by itself (the total guard still applies), but it is a missing validation rule and a line-format difference.

---

### P7-06 — An invoice/credit-memo line may omit `account_id` when it names an item

**Severity: missing rule.** Confidence: high (source-read).

**Laravel.** `StoreInvoiceRequest.php:56` and `StoreCreditMemoRequest.php:52` require `lines.*.account_id`; the item is optional. There is no “resolve the account from the item” path in the request.

**Go.** `internal/apiv1/invoices.go:521` and `internal/apiv1/credit_memos.go:463` only require an account when the line has no `item_id`. `internal/ledger/sales_line_tax.go:51-57` then fills the line account from the item's income account. A request with `item_id` and no `account_id` is therefore 201/200 in Go and 422 in Laravel. It is a permissive difference, but it is not the documented contract.

---

### P7-07 — `completed_by_user_id` is always null on a bank reconciliation

**Severity: missing field.** Confidence: high (source-read).

**Laravel.** `app/Http/Resources/Api/V1/BankReconciliationResource.php:36` returns `$this->completed_by_user_id`; the reconciliation service stamps the completing user, so a completed reconciliation shows the numeric user id.

**Go.** `internal/apiv1/bank_reconciliations.go:86` declares the field and `:147` hard-codes `CompletedByUserID: nil` in `projectBankReconciliationResult`. The detail/list SQL does not select a completing user either. Every response therefore says `"completed_by_user_id": null`, even when `completed_at` is set and the ledger result carries `CompletedByUser` (`internal/ledger/bank_reconciliation.go:167`).

**Concrete request.** Create a reconciliation with `POST /api/v1/bank-reconciliations`, complete it with `POST /api/v1/bank-reconciliations/{id}/complete`, then `GET` it.
- Laravel: `200`, `completed_by_user_id` = the staff user's id.
- Go: `200`, `completed_by_user_id: null`.

The OpenAPI `BankReconciliation` schema declares the field (`resources/api/openapi.yaml`, `components.schemas.BankReconciliation`); a client cannot identify the completer.

---

### P7-08 — 422 validation errors lose Laravel's field key and message

**Severity: missing field (error contract).** Confidence: high; runtime-proven.

**Laravel.** A `Rule::exists(...company)` failure returns `422` with the error keyed to the request field and the message naming that field, for example:

```json
{"message":"The selected contact id is invalid.",
 "errors":{"contact_id":["The selected contact id is invalid."]}}
```

With several errors the message is the first error plus “(and N more errors)”.

**Go.** `internal/apiv1/routes.go:215-219` makes every `validationError` message the fixed `"The given data was invalid."`; `internal/apiv1/invoices.go:670-677` collapses any `ErrInvalidDocument` that does not match a short sentence list to `{"invoice":["The given data was invalid."]}`. Bills use `{"document": …}`, and quantity/account errors that originate in the ledger use the same generic bucket. The `errors` map therefore does not name `contact_id`, `lines.0.account_id`, etc.

**Concrete request.** `POST /api/v1/invoices` with `contact_id` = a customer belonging to another company.

- Laravel: `422` with `errors.contact_id` and the field-specific message.
- Go: `422 {"message":"The given data was invalid.","errors":{"invoice":["The given data was invalid."]}}` — probe `TestZZParityForeignContactIs404` (the status is 422, despite the test's original name).

A client that displays `message` or switches on `errors` keys sees a different contract. The existing decoder-level errors (missing display name, bad email, etc.) do use the correct key names, so this is specifically the ledger/reference-error path.

---

### P7-09 — The served OpenAPI document disagrees with the server on three points

**Severity: minor (documentation).** Confidence: high (source-read).

`GET /api/v1/openapi.json` serves `resources/api/openapi.yaml` after inlining and filtering paths. Three statements are false for the Go server:

1. `resources/api/openapi.yaml:13-15` says “A key with no scopes has full access.” Go's `validatedAbilities` (`internal/apiv1/keys.go:246-251`) refuses an empty list at issue time, and `AuthenticateAPIKey` (`keys.go:170-172`) refuses an empty stored list. The brief says the refusal is by design; the **document** still promises the Laravel behaviour.
2. `resources/api/openapi.yaml:24-26` promises “standard `Retry-After` and `X-RateLimit-*` headers.” Go sets `Retry-After` (`internal/apiv1/routes.go:88-91`) but never sets `X-RateLimit-Limit`, `X-RateLimit-Remaining` or `X-RateLimit-Reset`; a search of `internal/apiv1` finds only test references.
3. The request schemas mark `invoice_no`, `credit_memo_no`, `bill_no` and `payment_no` “Create only” (lines 1058, 1153, 1210, 1256), but the Go update decoders accept and rewrite them (P7-03).

The document's request-field sets do match the Go structs; `TestOpenAPIRequestFieldsMatchHandlers` covers that. The semantic claims above are not covered by that test.

---

### P7-10 — OAuth access tokens expire after 15 minutes, not Laravel's 15 days

**Severity: minor (deliberate tighter lifetime).** Confidence: high.

**Laravel.** `app/Providers/AppServiceProvider.php:158-159`: `Passport::tokensExpireIn(now()->addDays(15))`, refresh 30 days. The authorization code lifetime is the package's ten-minute default.

**Go.** `internal/oauth/service.go:57`: `AuthorizeCodeLifespan: 5 * time.Minute, AccessTokenLifespan: 15 * time.Minute, RefreshTokenLifespan: 30 * 24 * time.Hour`.

The refresh token makes this operational rather than fatal, but an MCP client that does not refresh promptly loses its connection 60 times sooner than under Laravel, and a consent/proposal workflow cannot rely on the access token outliving a lunch break. The port's own lane note calls this a deliberate tightening; it is recorded here because it is a real lifetime difference.

---

### P7-11 — MCP money text uses a currency-code prefix instead of Laravel's locale currency symbol

**Severity: minor (presentation).** Confidence: high (source-read).

**Laravel.** `app/Support/Money.php:125-137` formats with `NumberFormatter(..., CURRENCY)` in the active locale. For an `en_US` UI: USD `$1,234.56`, CAD `CA$1,234.56`, EUR `€1,234.56`, GBP `£1,234.56`.

**Go.** `internal/mcp/read.go:207-217` hard-codes `$` for USD and `<CODE> ` for every other currency: EUR `EUR 1,234.56`, CAD `CAD 1,234.56`. This is used by every tool, prompt-independent figure and preview.

**Worked example.** An EUR company, income 123,456 cents:
- Laravel `financial-summary-tool`: `• Income: €1,234.56`
- Go: `• Income: EUR 1,234.56`

The number is right; the text is not. No figure is wrong.

---

### P7-12 — The MCP company profile drops the filing and contribution lines

**Severity: missing field.** Confidence: high (source-read).

**Laravel.** `app/Support/Mcp/CompanyProfilePresenter.php:109-141` adds `Contribution method: …` for a nonprofit and always emits a `CRA filing`/`CRA filing profile` block (for a US company, `CRA filing: none (non-Canadian, or an organization type with no CRA return).`), plus a VAT line where applicable.

**Go.** `internal/mcp/reference.go:58-61` ends the “Tax & filing” block after `tax_number` and `charity_registration_number`; there is no contribution method and no filing line. For a US nonprofit, Laravel states the contribution method and that no CRA return applies; Go's profile states neither.

This is a missing presentation field, not a wrong figure.

---

### P7-13 — MCP invoice proposals reject negative discount lines that the REST API and Laravel accept

**Severity: missing feature (minor).** Confidence: high (source-read).

**Laravel.** `app/Mcp/Concerns/ProposesWrites.php:186-196` parses `unit_price` through `Money::tryFromString`, whose regex accepts a leading `-` (`app/Support/Money.php:52-70`). For an invoice, a discount line is stored as a negative `unit_price_cents`; `SaveInvoice` accepts it as long as the pre-tax total stays positive (`InvoiceLineRules::validatePositiveTotal`). The same is true of the invoice REST API request rule (`min:-999999999999`). The bill MCP tool would also parse a negative line, but the bill REST rule is `min:0`, so the remainder of this finding is scoped to invoices.

**Go.** `internal/mcp/action_payload.go:95` rejects `price < 0` with “Line N: invalid quantity, unit price, or tax code.” A proposal with a `-$10.00` discount line and a `$100.00` line is therefore refused before it can be previewed; the REST API would create it. The same guard also applies to bills, but there the v1 bill rule itself is `min:0`, so only the invoice half is a clear API-parity gap.

---

## Candidates I checked and disproved

These were investigated and are **not** findings:

- **OAuth refresh invalidating a pending proposal.** I suspected the confirm lookup was bound to the access-token id. Probe `TestZZParityProposalSurvivesOAuthRefresh` proposes a journal entry, refreshes the token, and confirms with the new access token: it **passes**, because the stored credential is the grant id and refresh preserves it. A *new authorization* (new grant) still cannot confirm the old token, which is a deliberate tightening.
- **Bill-payment PATCH silently converting a reimbursement.** `internal/ledger/purchasing_ap.go:964-965` explicitly preserves the stored `payment_type` on draft edit, matching `SaveBillPayment`. Only bills lost that guard (P7-02).
- **Account code reuse after deletion.** Go's uniqueness check includes soft-deleted rows, but Laravel's `accounts` table has a DB unique index on `(company_id, code)` without `deleted_at` (`database/migrations/2026_05_20_020336_create_accounts_table.php:27`), so Laravel cannot reuse the code either. Not a user-visible difference.
- **Invoice/bill due date `null`.** Laravel `SaveInvoice`/`SaveBill` and Go both default an omitted due date to the invoice/bill date (or the term), so the response is non-null in both. No difference.
- **Sales-order quantity formatting.** Go's `canonicalPositiveQty`/`formatQty4` returns four decimals like Laravel's `decimal:4`; only invoice/bill lines are raw (P7-05).
- **Tax-code list showing deleted rows.** Laravel's `TaxCode`/`TaxAgency`/`PaymentTerm`/`PaymentMethod` models have no `SoftDeletes`; deletion is hard, so no deleted row exists to leak.
- **Section kill switches on contacts and bank reconciliations.** Go does apply the platform section gate on those two v1 resources while Laravel's API-key routes do not. The comments state this is intentional; I note it in the resource section but do not count it as a defect.
- **Contact currency write on update.** Both APIs deliberately do not expose `currency_code` on the contact request; the staff screen owns it.

---

## Severity summary

| Severity | Count | Findings |
|---|---:|---|
| Security | 0 | — |
| Wrong money or data | 2 | P7-01, P7-02 |
| Missing feature | 1 | P7-13 |
| Missing rule | 4 | P7-03, P7-04, P7-05, P7-06 |
| Missing field | 3 | P7-07, P7-08, P7-12 |
| Minor | 3 | P7-09, P7-10, P7-11 |
| **Total** | **13** | |

---

## Coverage table — every `api.v1` row

`checked` = request fields, response keys, filters/sorts/paging, statuses and the called service were compared against Laravel. `partly` = the row's fields are under active change or only the envelope/status path was compared. `not checked` = not reviewed.

| Row | Coverage |
|---|---|
| `api.v1.accounts.index` | checked |
| `api.v1.accounts.show` | checked |
| `api.v1.accounts.store` | checked |
| `api.v1.accounts.update` | checked |
| `api.v1.accounts.destroy` | checked |
| `api.v1.asset-categories.index` | checked |
| `api.v1.asset-categories.show` | checked |
| `api.v1.asset-categories.store` | checked |
| `api.v1.asset-categories.update` | checked |
| `api.v1.asset-categories.destroy` | checked |
| `api.v1.assets.index` | checked |
| `api.v1.assets.show` | checked |
| `api.v1.assets.store` | checked |
| `api.v1.assets.update` | checked |
| `api.v1.assets.destroy` | checked |
| `api.v1.bank-reconciliations.index` | checked |
| `api.v1.bank-reconciliations.show` | checked |
| `api.v1.bank-reconciliations.store` | checked |
| `api.v1.bank-reconciliations.update` | checked |
| `api.v1.bank-reconciliations.complete` | checked |
| `api.v1.bank-reconciliations.destroy` | checked |
| `api.v1.bill-payments.index` | checked |
| `api.v1.bill-payments.show` | checked |
| `api.v1.bill-payments.store` | checked |
| `api.v1.bill-payments.update` | checked |
| `api.v1.bill-payments.post` | checked |
| `api.v1.bill-payments.destroy` | checked |
| `api.v1.bills.index` | checked |
| `api.v1.bills.show` | checked |
| `api.v1.bills.store` | checked |
| `api.v1.bills.update` | checked |
| `api.v1.bills.post` | checked |
| `api.v1.bills.destroy` | checked |
| `api.v1.cheques.index` | partly — numbers out of scope |
| `api.v1.cheques.show` | partly — numbers out of scope |
| `api.v1.cheques.store` | partly — numbers out of scope |
| `api.v1.cheques.update` | partly — numbers out of scope |
| `api.v1.cheques.post` | partly — numbers out of scope |
| `api.v1.cheques.destroy` | partly — numbers out of scope |
| `api.v1.credit-memos.index` | checked |
| `api.v1.credit-memos.show` | checked |
| `api.v1.credit-memos.store` | checked |
| `api.v1.credit-memos.update` | checked |
| `api.v1.credit-memos.post` | checked |
| `api.v1.credit-memos.refund` | checked |
| `api.v1.credit-memos.destroy` | checked |
| `api.v1.customers.index` | checked |
| `api.v1.customers.show` | checked |
| `api.v1.customers.store` | checked |
| `api.v1.customers.update` | checked |
| `api.v1.customers.destroy` | checked |
| `api.v1.deposits.index` | partly — fields under change |
| `api.v1.deposits.show` | partly — fields under change |
| `api.v1.deposits.store` | partly — fields under change |
| `api.v1.deposits.update` | partly — fields under change |
| `api.v1.deposits.post` | partly — fields under change |
| `api.v1.deposits.destroy` | partly — fields under change |
| `api.v1.employees.index` | checked |
| `api.v1.employees.show` | checked |
| `api.v1.employees.store` | checked |
| `api.v1.employees.update` | checked |
| `api.v1.employees.destroy` | checked |
| `api.v1.invoices.index` | checked |
| `api.v1.invoices.show` | checked |
| `api.v1.invoices.store` | checked |
| `api.v1.invoices.update` | checked |
| `api.v1.invoices.post` | checked |
| `api.v1.invoices.refund` | checked |
| `api.v1.invoices.destroy` | checked |
| `api.v1.items.index` | partly — fields under change |
| `api.v1.items.show` | partly — fields under change |
| `api.v1.items.store` | partly — fields under change |
| `api.v1.items.update` | partly — fields under change |
| `api.v1.items.destroy` | partly — fields under change |
| `api.v1.journal-entries.index` | checked |
| `api.v1.journal-entries.show` | checked |
| `api.v1.journal-entries.store` | checked |
| `api.v1.journal-entries.update` | checked |
| `api.v1.journal-entries.post` | checked |
| `api.v1.journal-entries.destroy` | checked |
| `api.v1.payment-methods.index` | checked |
| `api.v1.payment-methods.show` | checked |
| `api.v1.payment-methods.store` | checked |
| `api.v1.payment-methods.update` | checked |
| `api.v1.payment-methods.destroy` | checked |
| `api.v1.payment-terms.index` | checked |
| `api.v1.payment-terms.show` | checked |
| `api.v1.payment-terms.store` | checked |
| `api.v1.payment-terms.update` | checked |
| `api.v1.payment-terms.destroy` | checked |
| `api.v1.receipts.index` | partly — fields under change |
| `api.v1.receipts.show` | partly — fields under change |
| `api.v1.receipts.store` | partly — fields under change |
| `api.v1.receipts.update` | partly — fields under change |
| `api.v1.receipts.post` | partly — fields under change |
| `api.v1.receipts.destroy` | partly — fields under change |
| `api.v1.sales-orders.index` | checked |
| `api.v1.sales-orders.show` | checked |
| `api.v1.sales-orders.store` | checked |
| `api.v1.sales-orders.update` | checked |
| `api.v1.sales-orders.fulfill` | checked |
| `api.v1.sales-orders.cancel` | checked |
| `api.v1.sales-orders.destroy` | checked |
| `api.v1.stock-adjustments.index` | not checked — out of scope |
| `api.v1.stock-adjustments.show` | not checked — out of scope |
| `api.v1.stock-adjustments.store` | not checked — out of scope |
| `api.v1.stock-adjustments.update` | not checked — out of scope |
| `api.v1.stock-adjustments.post` | not checked — out of scope |
| `api.v1.stock-adjustments.destroy` | not checked — out of scope |
| `api.v1.tax-agencies.index` | checked |
| `api.v1.tax-agencies.show` | checked |
| `api.v1.tax-agencies.store` | checked |
| `api.v1.tax-agencies.update` | checked |
| `api.v1.tax-agencies.destroy` | checked |
| `api.v1.tax-codes.index` | checked |
| `api.v1.tax-codes.show` | checked |
| `api.v1.tax-codes.store` | checked |
| `api.v1.tax-codes.update` | checked |
| `api.v1.tax-codes.destroy` | checked |
| `api.v1.tax-return-payments.index` | partly — fields under change |
| `api.v1.tax-return-payments.show` | partly — fields under change |
| `api.v1.tax-return-payments.store` | partly — fields under change |
| `api.v1.tax-return-payments.update` | partly — fields under change |
| `api.v1.tax-return-payments.post` | partly — fields under change |
| `api.v1.tax-return-payments.destroy` | partly — fields under change |
| `api.v1.tax-returns.index` | checked |
| `api.v1.tax-returns.show` | checked |
| `api.v1.tax-returns.store` | checked |
| `api.v1.tax-returns.update` | checked |
| `api.v1.tax-returns.file` | checked |
| `api.v1.tax-returns.void` | checked |
| `api.v1.tax-returns.destroy` | checked |
| `api.v1.transfers.index` | checked |
| `api.v1.transfers.show` | checked |
| `api.v1.transfers.store` | checked |
| `api.v1.transfers.update` | checked |
| `api.v1.transfers.post` | checked |
| `api.v1.transfers.destroy` | checked |
| `api.v1.vendors.index` | checked |
| `api.v1.vendors.show` | checked |
| `api.v1.vendors.store` | checked |
| `api.v1.vendors.update` | checked |
| `api.v1.vendors.destroy` | checked |

**Totals:** 143 rows; **108 checked**, **29 partly** (cheques 6, deposits 6, items 5, receipts 6, tax-return-payments 6), **6 not checked** (stock adjustments) — 108 + 29 + 6 = 143.

## Coverage table — AI tools, resources, prompts and OAuth

| Item | Coverage |
|---|---|
| `financial-summary-tool` | checked field by field (source; money format issue P7-11) |
| `profit-and-loss-tool` | checked field by field |
| `balance-sheet-tool` | checked field by field |
| `cash-flow-tool` | checked field by field |
| `trial-balance-tool` | checked field by field |
| `accounts-receivable-tool` | checked field by field |
| `accounts-payable-tool` | checked field by field |
| `account-balance-tool` | checked field by field |
| `sales-report-tool` | checked field by field |
| `inventory-status-tool` | checked field by field |
| `find-contact-tool` | checked field by field |
| `list-invoices-tool` | checked field by field |
| `sales-tax-tool` | checked field by field |
| `form1099-tool` | checked field by field |
| `company-profile-tool` | checked; P7-12 |
| `chart-of-accounts-tool` | checked field by field |
| `items-catalog-tool` | checked field by field |
| `tax-codes-tool` | checked field by field |
| `contacts-directory-tool` | checked field by field |
| `payment-methods-tool` | checked field by field |
| `propose-invoice-tool` | checked; P7-01, P7-13 |
| `propose-bill-tool` | checked; P7-01 |
| `propose-expense-tool` | checked field by field |
| `propose-journal-entry-tool` | checked field by field |
| `confirm-proposal-tool` | checked; handshake/expiry/replay/audit verified |
| `company-profile-resource` | checked |
| `chart-of-accounts-resource` | checked |
| `tax-codes-resource` | checked |
| `items-resource` | checked |
| `contacts-resource` | checked |
| `payment-methods-resource` | checked |
| `month-end-close-review-prompt` | checked (US paraphrase) |
| `ar-collections-prompt` | checked (US paraphrase) |
| `sales-tax-filing-prep-prompt` | checked (US paraphrase) |
| `year-end-tax-prep-checklist-prompt` | checked (US-only; no CRA material) |
| OAuth registration | checked |
| OAuth authorize/consent | checked |
| OAuth scopes | checked (deliberate mcp:read/write) |
| Token lifetimes / refresh | checked; P7-10 |
| Revocation / authorized apps | checked |
| Company binding | checked |
| MCP transport (API key and OAuth paths) | checked |

## What I did not check

- **Stock adjustments** (6 rows): explicitly out of scope; not reviewed at all.
- **Item, deposit, receipt and tax-payment field rules**: under active change; only the envelope/status side was reviewed.
- **Canada/UK, French, donation receipts, passkeys**: out of scope.
- **Every worked example for every read tool at runtime**: figures were compared by reading the same reporting/ledger functions the tools call. Runtime probes were used for the findings that could be reproduced cheaply (MCP contact currency, bill type, invoice number, zero quantity, unknown field, foreign contact, OAuth refresh). The cash-flow/sales-tax/1099/AR/AP tools were not exercised against seeded fixtures in this review.
- **OpenAPI examples**: the schema property sets and the request-field sets were compared; each example body was not rendered and diffed.
- **Laravel tests**: not used as evidence except to understand intended behaviour; the comparison is controller/action/request/resource vs Go handler/service.

## Verification notes

Probes run in `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/parity7` (outside the worktree):

```
go test ./internal/mcp -run 'TestZZParity(MCPInvoiceUsesContactCurrency|ProposalSurvivesOAuthRefresh)' -count=1
go test ./internal/apiv1 -run 'TestZZParity(PatchBillDefaultsTypeToVendor|PatchReimbursementBecomesVendor|PatchInvoiceRewritesNumber|UnknownFieldRejected|InvoiceAcceptsZeroQuantity|ForeignContactIs404)' -count=1
```

Failures/passes are quoted in the findings. The copy was not committed, and the worktree remains at `4978d339` with only this report added.
