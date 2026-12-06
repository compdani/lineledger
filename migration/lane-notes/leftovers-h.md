# Lane notes H — remaining list rows, customer statement section and the list audit

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-4753bd3c-edcb2c3492b8648a`.
Base: `168ecc49 test(pocketbase): server proof for every implemented row, list and redirect fixes`.
Uncommitted, as requested. Only this worktree and the mutation copy at
`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/llmut-h/run` were edited.
No commits, pushes, stash, reset or live services.

## 1. The fourteen `parity_difference` rows

All fourteen rows are `implemented` again and their `parity_difference` is gone; each
row now has one `note` in `migration/parity-manifest.yaml`. Server behaviour and the
live-server proof:

| Row | Laravel rule now implemented | Proof |
| --- | --- | --- |
| `web.accounts.index` | Whole chart in code order; `q` matches code or name; inactive rows hidden unless `inactive=1`; no pagination (Laravel does not paginate). | `TestParityRowsAccountsIndex` |
| `web.assets.index` | 25-row pages with meta; `q` on asset #, name and serial; status, category and inactive filters; asset_no/name/acquired_date/cost/status sorts both ways; id tie-break; category id scoped to the company. | `TestParityRowsAssetsIndex` |
| `web.cheques.index` | Hand-written and payroll cheques merged while payroll is on; `q` on cheque # or payee; cheque date then id descending; 25-row pages with meta. | `TestParityRowsCheques` |
| `web.customers.statement` | Statement data, print, download and email all authorize Customers; the same report stays under Reports and neither section can use the other's route. | `TestParityRowsCustomerStatement` |
| `web.deposits.index` | Deposit date then id descending; `q` on deposit number only; 25-row pages with meta. | `TestParityRowsDeposits` |
| `web.expenses.index` | Expense date then id descending; `q` on reference or payee; payment-method filter; 25-row pages with meta. | `TestParityRowsExpenses` |
| `web.journal.index` | Entry date then id descending; draft/posted/voided filter; `q` on entry number or memo; 25-row pages with meta. | `TestParityRowsJournal` |
| `web.journal-entry-templates.index` | Active first then name; 25-row pages with meta; no search or filter, as Laravel. | `TestParityRowsJournalTemplates` |
| `web.pay-runs.index` | Pay date then id descending; status filter; 25-row pages with meta; employee/line count; payroll switch still 404s. | `TestParityRowsPayroll` |
| `web.purchase-orders.index` | Effective open/partial/closed/cancelled filter; `q` on PO number or vendor; PO date then id descending; 25-row pages with meta. | `TestParityRowsPurchaseOrders` |
| `web.recurring.index` | One merged invoice + bill schedule list; type filter; active first then next run date; 25-row pages with meta; Customers or Vendors may open it. | `TestParityRowsRecurringDocuments` |
| `web.recurring-journal.index` | Active first then next run date; 25-row pages with meta; no search or filter, as Laravel. | `TestParityRowsRecurringJournals` |
| `web.reimbursements.index` | Bill date then id descending; status filter; `q` on reimbursement number or employee (memo is not a Laravel column); 25-row pages with meta. | `TestParityRowsReimbursements` |
| `web.vendor-credits.index` | Credit date then id descending; draft/posted/void filter; `q` on credit number or vendor; 25-row pages with meta. | `TestParityRowsVendorCredits` |

Existing callers that need every row still do: the pickers keep their cursor/options
endpoints, and `web/src/listAll.ts` still walks every page of a paginated response.
No rows are hidden past page one for those callers.

## 2. Customer statement section

- Added `GET /companies/{slug}/customers/{id}/statement` under **Customers**. It runs the
  same `reports.contact-statement` builder as the report but authorizes the Customers
  section. The Vue `CustomerStatementView` now calls it instead of the Reports endpoint.
- Print, download and email were already Customers routes; the test now proves
  Customers succeeds and Reports is refused on all four routes.
- `GET /reports/contact-statement/{contact}` remains Reports-only, so the report screen
  keeps its own section. No statement-column or period-override code was touched.

## 3. Rows linked to the page's actual call

`web.customers.index`, `web.vendors.index`, `web.employees.index` and
`web.lists.tax-codes` now link to `internal/web/postingtest/parity_rows_contact_lists_test.go`.
That test calls exactly the directory calls those pages make
(`GET /contacts?role=…&page=…&per_page=25&sort=name|open_balance&dir=…&active=…&q=…`)
and `GET /reference-lists/tax-codes`. It covers name/company/email search, the phone not
being a search column, active/inactive, role gates for both a role clerk and an owner,
open-balance sort both ways, page 2 and past the end, another company's slug, and the
tax-code code order.

## 4. Lists beyond the fourteen

Server lists fixed or verified in this lane:

- `invoices`, `bills`, `credit-memos`: search is now exactly the Laravel columns
  (invoice no + customer; bill no + vendor reference + vendor; credit memo no + customer),
  with the memo no longer searched; date/id order and 25-row meta unchanged.
- `estimates`, `sales-orders`, `sales-receipts`, `bill-payments`: page windows with meta;
  estimates/sales orders/sales receipts use `q` with Laravel's search columns; bill
  payments no longer applies status/contact/reference/memo filters.
- `transfers`: search on transfer number or memo; 25-row pages with meta.
- `contacts`: page mode order `display_name` (or the AR/AP open balance), active switch,
  `q` on display name/company/email, 25-row pages with meta; the legacy cursor remains
  ordered by public id for pickers.
- `members`, `donations`, `grants`: 25-row pages with meta over their existing search and
  status filters.
- `reference-lists/tax-codes` now orders by code; `payment-terms` by days (funds already
  ordered default-first).
- `sales-receipts` and `reimbursements` count relation-filtered rows in Go because
  PocketBase cannot count through `contact.display_name`; every row is still considered.

Vue list changes: search boxes, status/type filters, sortable headers where Laravel has
sorts, and Previous/Next page controls with the state in the route query for accounts,
assets, cheques, deposits, expenses, journal, templates, pay runs, purchase orders,
recurring, recurring journals, reimbursements, vendor credits, customers/vendors/
employees, invoices, bills, credit memos, receipts, sales receipts, estimates, sales
orders, bill payments, transfers, tax returns, members, donations and grants.

## 5. List inventory (Laravel is the spec)

Columns are the Laravel desktop table; “page” is the Laravel page size. “Vue” and “Go”
say whether the port has the list; parenthetical gaps are called out in section 6.

| List | Columns | Default order / sorts | Filters, search, page | Empty state, actions, totals | Vue | Go |
| --- | --- | --- | --- | --- | --- | --- |
| Accounts | Code, Name, optional subtype/description/GIFI/currency/balance/account id | code asc; no sort | show inactive; code/name search; no page | “No accounts match your search.”; ledger, edit, deactivate/activate, merge; no totals | Yes (flat, not grouped) | Yes |
| Fixed assets | Asset #, Name, Category, Acquired, Cost, Status | asset_no asc, id desc; five sorts | status, category, inactive; asset #/name/serial; 25 | “No assets yet.”; open/depreciate/dispose; no totals | Yes | Yes |
| Cheques | Date, #, Payee, Pay run (when payroll), Bank, Amount, Status, duplicate | cheque date desc, id desc | cheque #/payee; 25 | “No cheques yet.”; open, duplicate an expense cheque; no totals | Yes (no duplicate) | Yes |
| Deposits | Date, #, Bank, Amount, Status | deposit date desc, id desc | deposit #; 25 | “No deposits yet.”; open; no totals | Yes | Yes |
| Expenses | Date, reference, payee, method, account, amount, status | expense date desc, id desc | payment method; reference/payee; 25 | “No expenses yet.”; open; no totals | Yes (extra filters) | Yes |
| Journal | Entry #, date, memo, status, amounts, actions | entry date desc, id desc | draft/posted/voided; entry #/memo; 25 | “No journal entries match your search.”; view/post/void/reverse; debit=credit | Yes | Yes |
| Journal templates | Name, lines, status, created, actions | active desc, name asc | none; 25 | “No templates yet.”; edit/delete/create draft | Yes | Yes |
| Pay runs | Run #, pay date, period, employees, gross, net, status | pay date desc, id desc | status; 25 | “No pay runs yet.”; open/void | Yes | Yes |
| Purchase orders | PO #, vendor, PO date, expected, status, total | PO date desc, id desc | open/partial/closed/cancelled; PO #/vendor; 25 | “No purchase orders yet.”; open/receive/cancel/delete | Yes | Yes |
| Recurring | Name, type, contact, frequency, next run, generated, status | active desc, next run asc | invoice/bill; 25 | “No recurring schedules yet.”; open/generate/pause | Yes | Yes |
| Recurring journal | Name, frequency, next run, generated, status | active desc, next run asc | none; 25 | “No memorized journal entries yet.”; open/generate/pause | Yes | Yes |
| Reimbursements | Date, #, employee, due, total, balance, status | bill date desc, id desc | status; #/employee; 25 | “No reimbursements match your search.”; open/edit/pay/void | Yes | Yes |
| Vendor credits | #, vendor, date, status, total | credit date desc, id desc | draft/posted/void; #/vendor; 25 | “No vendor credits yet.”; open/post/void | Yes | Yes |
| Invoices | #, customer, date, due, status, total, paid, balance, actions | invoice date desc, id desc | status; #/customer; 25 | “No invoices found.”; open/post/void/refund | Yes | Yes |
| Bills | #, vendor ref, date, due, status, total, paid, balance, actions | bill date desc, id desc | status; #/vendor ref/vendor; 25 | “No bills yet.”; open/edit/post/void/pay | Yes | Yes |
| Credit memos | #, customer, date, status, total, actions | credit memo date desc, id desc | status; #/customer; 25 | “No credit memos found.”; open/post/void/refund | Yes | Yes |
| Receipts | Date, #, customer, amount, method, status | receipt date desc, id desc | #/customer; 25 | “No receipts found.”; open/edit/post/void/refund | Yes | Yes |
| Sales receipts | #, date, customer, status, total | receipt date desc, id desc | #/customer; 25 | “No sales receipts found.”; open/edit/post/void | Yes | Yes |
| Estimates | #, customer, date, expires, total, status | estimate date desc, id desc | pending/accepted/rejected/converted/expired; #/customer; 25 | “No estimates yet.”; open/accept/reject/convert | Yes | Yes |
| Sales orders | Date, #, customer, expected, total, status | order date desc, id desc | open/partial/closed/cancelled; #/customer; 25 | “No sales orders yet.”; open/fulfil/cancel | Yes | Yes |
| Bill payments | Date, #, payee, paid from, amount, status | payment date desc, id desc | #/payee; 25 | “No payments yet.”; open/edit/post/void | Yes | Yes |
| Transfers | Date, #, from, to, amount, status | transfer date desc, id desc | #/memo; 25 | “No transfers yet.”; open/edit/post/void | Yes | Yes |
| Tax returns | #, agency, period start/end, net, status | period end desc, id desc | draft/filed/void; #/agency; 25 | “No tax returns yet.”; open/pay/void | Yes | Yes |
| Attachments | File, source, description, size, uploaded | uploaded desc | file name; 25 | “No files yet.”; download/edit description | Yes | Yes |
| Reminders | Invoice, customer, due, days, balance, tier, actions | due worklist | show reminders-off customers | “Nothing due.”; send/snooze/disable | Yes | Yes |
| Inbox | File, vendor, date, total, status, actions | newest | none (Laravel has no paging) | “Nothing in the inbox.”; open/promote/dismiss | Yes | Yes |
| Documents | Folder, files, viewers | folder name | none (Laravel lists folders whole) | “No folders yet.”; open/rename/share | Yes | Yes |
| Members | #, name, level, joined, expires, status, dues | member_no asc | active switch; #/name; 25 | “No members yet.”; open/edit/bill dues/renew | Yes | Yes |
| Donations | #, donor, date, amount, restriction, status | donation date desc, id desc | draft/posted/void; #/donor; 25 | “No donations yet.”; open/post/void | Yes | Yes |
| Grants | #, name, funder, award, recognized, balance, status | id desc | status; #/name; 25 | “No grants yet.”; open/post/recognize/void | Yes | Yes |
| Budgets | Name, fiscal year, scope, accounts, actions | fiscal year desc, name asc | none; no page | “No budgets yet.”; edit/duplicate/compare | Yes | Yes |
| Time entries | Employee, customer, date, hours, pay code, status, actions | date desc, id desc | status/employee/customer/pay code; no page | “No time entries.”; approve/bill/edit | Yes | Yes |
| Time-off requests | Employee, policy, dates, status, actions | pending/manager-approved/approved rank, start asc, id desc | status/employee; no page | “No requests.”; approve/reject | Yes | Yes |
| Settings lists | Name/code/rate/days/flags/status/actions | per list (code, name, days, default first) | none; no page | “No … yet.”; create/edit/deactivate | Yes | Yes |
| Admin users | Name, email, roles, status, last seen, actions | name asc | status; name/email; 25 | “No users.”; edit/verify/reset/disable | Yes | Yes |
| Admin companies | Name, slug, owner, members, status, actions | name asc | active/deleted; name/slug/legal; 25 | “No companies.”; open/delete/restore/purge | Yes | Yes |
| Admin security | Time, event, user, company, IP, email | id desc | event/company; IP/email; 50 | “No events.”; none | Yes | Yes |
| Admin support | Status, subject, owner, company, last activity, unread | open first, last activity desc | status; subject/owner; 25 | “No tickets.”; open/reply/resolve | Yes | Yes |
| Inventory | Item, SKU, category, quantity, value, status | name | low stock; name/SKU; 25 | “No items.”; open/adjust/history | Yes | Yes |
| Inventory adjustments | Date, item, account, quantity, cost, status | date desc, id desc | search; 25 | “No adjustments.”; open | Yes | Yes |
| Item history | Date, type, quantity, balance | date desc, id desc | item-scoped; 50 | “No movements.” | Yes | Yes |
| Reports (general ledger, transactions, audit log, vendor activity, memorized) | Report-specific | report-specific | report-specific; 25/50 or list | report empty text | Yes | Yes |

Reports keep their existing builders and are outside the list rewrite; their tests
(`internal/web/postingtest/reporting_test.go`, `parity_rows_reports_test.go`) still pass.

## 6. Differences left

- The cheque list does not show Laravel's **Duplicate** action. Duplicating needs the
  cheque form to accept `?from=` and is form work, which this lane was told not to touch;
  the list itself (merge, order, search, pages) matches.
- The chart of accounts is a flat table with Type/Status columns rather than Laravel's
  per-type groups and Columns picker. The row data, code order and search match; the
  grouping/column-picker layout is a presentation difference.
- Expenses keeps its pre-existing status, payment-account, payee and date-range controls
  in addition to Laravel's search and payment-method filter. Laravel has only the latter
  two; those extra controls were not added by this lane and removing them would break
  existing screens/tests outside the list mandate.
- Pay-run and time-entry/time-off pages are payroll surfaces owned by the payroll lane;
  this lane only touched the pay-run list required by its row.
- The report screens keep their own tables and pagination; no report builder was rewritten.
- The mutation harness is outside the worktree and is not part of the diff.

## 7. Mutation evidence

Copy: `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/llmut-h/run`.
Baseline in the copy: `go test ./internal/web/postingtest -run 'TestParityRows(...)$' -count=1`
passed before each run. Every mutant below compiled and the named test failed; no mutant
was run against a failing baseline. First-pass survivors were fixed in the tests before
being counted: order tests now use dates opposite to ids, the asset category test uses two
categories, the contacts role test also checks an owner token, and the contact/deposit
page tests pin the page slice. Each was mutated again and failed.

| Mutant | Test that failed |
| --- | --- |
| accounts code order → public id | `TestParityRowsAccountsIndex` |
| accounts code/name search → code only | `TestParityRowsAccountsIndex` |
| accounts inactive filter removed | `TestParityRowsAccountsIndex` |
| accounts company filter inverted | `TestParityRowsAccountsIndex` |
| accounts section check weakened | `TestParityRowsAccountsIndex` |
| assets inactive filter removed | `TestParityRowsAssetsIndex` |
| assets category filter removed | `TestParityRowsAssetsIndex` |
| assets serial search removed | `TestParityRowsAssetsIndex` |
| assets cost sort mapped to public id | `TestParityRowsAssetsIndex` |
| assets status filter removed | `TestParityRowsAssetsIndex` |
| shared page size 25 → 24 (assets, journal, templates, pay runs, POs, recurring, recurring journal, reimbursements, vendor credits) | the matching `TestParityRows…` for each |
| cheque payroll merge disabled | `TestParityRowsCheques` |
| cheque payroll switch ignored | `TestParityRowsCheques` |
| cheque date order → id order | `TestParityRowsCheques` |
| cheque search includes memo | `TestParityRowsCheques` |
| cheque page slice 25 → 100 | `TestParityRowsCheques` |
| deposit date order → id order | `TestParityRowsDeposits` |
| deposit search includes memo | `TestParityRowsDeposits` |
| deposit page slice widened | `TestParityRowsDeposits` |
| expense date order → id order | `TestParityRowsExpenses` |
| expense payee search removed | `TestParityRowsExpenses` |
| expense method filter removed | `TestParityRowsExpenses` |
| expense page limit widened | `TestParityRowsExpenses` |
| journal date order → id order | `TestParityRowsJournal` |
| journal draft filter removed | `TestParityRowsJournal` |
| journal memo search removed | `TestParityRowsJournal` |
| template active/name order → public id | `TestParityRowsJournalTemplates` |
| pay-run pay-date order → id order | `TestParityRowsPayroll` |
| pay-run status filter removed | `TestParityRowsPayroll` |
| pay-run line count zeroed | `TestParityRowsPayroll` |
| payroll feature switch ignored | `TestParityRowsPayroll` |
| PO effective status filter removed | `TestParityRowsPurchaseOrders` |
| PO vendor search removed | `TestParityRowsPurchaseOrders` |
| PO date order → id order | `TestParityRowsPurchaseOrders` |
| recurring type filter removed | `TestParityRowsRecurringDocuments` |
| recurring active/run-date order → public id | `TestParityRowsRecurringDocuments` |
| recurring Customers-or-Vendors auth → Customers only | `TestParityRowsRecurringDocuments` |
| recurring-journal active/run-date order → public id | `TestParityRowsRecurringJournals` |
| reimbursement memo search added | `TestParityRowsReimbursements` |
| reimbursement date order → id order | `TestParityRowsReimbursements` |
| reimbursement status filter removed | `TestParityRowsReimbursements` |
| vendor-credit status filter removed | `TestParityRowsVendorCredits` |
| vendor-credit vendor search removed | `TestParityRowsVendorCredits` |
| vendor-credit date order → id order | `TestParityRowsVendorCredits` |
| statement section Customers → Reports | `TestParityRowsCustomerStatement` |
| contact page order name → public id | `TestParityRowsContactLists` |
| contact customer role filter removed | `TestParityRowsContactLists` |
| contact active filter removed | `TestParityRowsContactLists` |
| contact AR balance sort → AP | `TestParityRowsContactLists` |
| contact vendor-role gate removed | `TestParityRowsContactLists` |
| contact page limit widened | `TestParityRowsContactLists` |
| tax-code code order → name order | `TestParityRowsContactLists` |
| tax-code Lists section widened to Customers | `TestParityRowsContactLists` |

## 8. Checks (real exit codes)

- `gofmt -l cmd internal migrations` — empty.
- `go vet ./...` — exit 0.
- `go test ./... -count=1 -timeout=60m` — exit 0.
- `go test -race ./internal/web/postingtest -run Parity -count=1 -timeout=30m` — exit 0 (382.607s).
- `cd web && npm test` — exit 0, 127 files / 654 tests.
- `cd web && npm run typecheck` — exit 0.
- `cd web && npm run build` — exit 0 (only the existing chunk-size warning).
- `python3 migration/check_parity_manifest.py` — PASS, exit 0.
- `python3 migration/check_schema_map.py` — exit 0, “Schema map valid: 158 tables, 144 models, 63 mapped posting columns.”
- `python3 migration/list_unproven_rows.py` — exit 0, “0 implemented/verified row(s) without a server proof”.
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` — exit 0, “No vulnerabilities found.”
- `git diff --check` — exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` — exit 0.

## 9. Authentication and authorization changes

- The customer statement data route is new and authorizes **Customers**, matching
  Laravel's `customers.*` route prefix. Print, download and email were already Customers
  routes. The Reports-only `/reports/contact-statement/{contact}` is unchanged.
- The merged recurring-document list authorizes **Customers or Vendors**, matching
  Laravel's `Section::forRouteName('recurring')`; it does not grant either section's edit
  routes. The per-kind show/write routes keep their existing single-section checks.
- No other route's audience, section or scopes changed, and no check was weakened.

No migration was added: the changes are ordering, filters, projections and page windows
over existing columns and indexes, so the 1795701900–1795701949 index range was not used.

## Review corrections

- Bill payments were oldest first. Laravel lists the newest first.
- Purchase orders, vendor credits, estimates, donations, grants, members and membership levels stopped at 500 rows, so later rows could not be reached on any page.
- Every form lost inactive accounts because the shared loader used the chart page's default. Only the chart page hides them.
