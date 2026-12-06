# Lane J — last payroll form fields, round trips and type-to-create pickers

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-db317d54-6214bc2aee840bd4`.
Base: `c4194fde feat(pocketbase): every list page, customer statement section, duplicate bill check`.
Uncommitted, as requested. No commits, pushes, stash or reset. No live services.

Laravel is the spec. US-only: every Canadian statutory field is marked **skipped**
(`TD1`, `CPP`, `EI`, `QPIP`, `WCB`, `ROE`, `T4`, `RL-1`, `SIN`, and provincial
vacation rules). Generic payroll is implemented.

## Waits for lane I (storage owned by the other worker)

These Laravel payroll-profile / assignment columns do not exist in this checkout,
so their form fields are deliberately not added here. The exact names to wire
when lane I lands the columns:

- `employee_payroll_profiles.payroll_schedule_id` — Pay schedule select.
- `employee_payroll_profiles.wage_expense_account_id` — Wage expense account.
- `employee_payroll_profiles.class_id` — Class picker (gated by `features_classes`).
- `employee_payroll_profiles.location_id` — Location picker (gated by `features_locations`).
- `employee_payroll_profiles.termination_date` — Termination date / ROE.
- `employee_time_off_policies.effective_date` — Policy effective date.
- `employee_time_off_policies.rate_override_hours` — Policy hours override.
- `employee_time_off_policies.rate_override_bp` — Policy percentage override.

Everything else on the employee form is either implemented or explicitly
Canadian and skipped.

## 1. Employee payroll profile (`resources/views/pages/payroll/employees/⚡form.blade.php`)

`SaveEmployeePayrollProfile` rules and defaults are copied into
`internal/ledger/payroll.go`; the form is `PayrollEmployeesView.vue`; the read
projection is `GET /payroll/profiles/{contact}`.

| Laravel field / action | Rule, default, condition | Vue | Go route | Stored column |
| --- | --- | --- | --- | --- |
| Social Insurance Number | `nullable,string,max:20`, SIN check digit; blank keeps the current value; `000 000 000` clears | Tax ID password input; blank keeps, hint shows on file | `tax_id` only when typed; AES-GCM | `tax_id_encrypted` |
| Date of birth | `nullable,date` | Yes (`profile-date-of-birth`) | Yes | `date_of_birth` |
| Hire date | `nullable,date` | Yes | Yes | `hire_date` |
| Termination date | `nullable,date`; used by ROE | **waits for lane I** | no column | `termination_date` |
| Province of employment | required, Canadian province list; QC switches QPP/QPIP | **skipped (Canadian)** | n/a | `province_of_employment` (skipped) |
| Pay schedule | `nullable, exists company`; active schedules by name | **waits for lane I** | no column | `payroll_schedule_id` |
| Pay frequency | **not in the Laravel form** (derived from the schedule) | required select, kept because the pay-run engine and existing API need it until lane I wires the schedule | required, one of the four frequencies | `pay_frequency` |
| Pay basis | `required,in:salary,hourly,commission`; live conditional fields | select; commission note shown | accepted and validated | `pay_type` (commission was already in the select field) |
| Annual salary | `required_if:pay_basis,salary`, `MoneyString`; null when hourly | conditional input | `annual_salary_cents`; rate_cents mirrors the active amount | `annual_salary_cents` (new 1795702050) |
| Hourly rate | `required_if:pay_basis,hourly`, `MoneyString`; null when salary | conditional input | `hourly_rate_cents`; rate_cents mirrors | `hourly_rate_cents` (new) |
| Default hours per period | `nullable,numeric,min:0`; only shown for hourly | conditional input | accepted (decimal, zero or greater) | `default_hours_per_period` (new) |
| Federal claim amount / code | required `MoneyString` / nullable max 2 | **skipped (TD1)** | n/a | skipped |
| Provincial claim amount / code | required `MoneyString` / nullable max 2; QC label | **skipped (TD1)** | n/a | skipped |
| Additional tax per pay | nullable `MoneyString`, default 0 | **skipped (Canadian withholding)** | n/a | skipped |
| Authorized annual deductions | nullable `MoneyString`, default 0 | **skipped (CRA/RQ)** | n/a | skipped |
| Dental benefits (T4 box 45) | nullable in 1–5; organization default | **skipped (T4)** | n/a | skipped |
| CPT30 election date | nullable date, hidden in QC | **skipped (CPP)** | n/a | skipped |
| CPP / EI / QPIP exempt | booleans; QPIP only in QC | **skipped (statutory)** | n/a | skipped |
| Income tax exempt / Indian Act exempt | booleans | **skipped (Canadian income tax)** | n/a | skipped |
| Workers’ comp exempt / rate | boolean + numeric min 0; hidden in QC | **skipped (WCB/WSIB)** | n/a | skipped |
| Vacation policy | `required,in:accrue,pay_each_cheque` | select mapped to `accrue_vacation` | boolean | `accrue_vacation` |
| Vacation rate (%) | `numeric,min:0,max:100` | Yes; server now enforces 0–100 (was 0–25) | `vacation_rate_bps` 0–10000 | `vacation_rate_bps` |
| Banked overtime enabled | boolean, gated by province in Laravel | switch (provider rules skipped) | boolean | `banked_overtime_enabled` |
| Banked overtime agreement date | nullable date; required where the province requires an agreement | date input shown when enabled | inline in `banked_overtime_agreement_date` (no extra agreement-required gate) | `banked_overtime_agreement_date` |
| Banked overtime multiplier | nullable in `,10000,15000,20000` | select (default/1.0/1.5/2.0×) | nullable basis points | `banked_overtime_multiplier_bp` |
| Time-off approver | nullable integer `exists:users,id` + company member | select from profile options | member must be an active company member | `approver` |
| Wage expense account | nullable, company expense account | **waits for lane I** | no column | `wage_expense_account_id` |
| Active for payroll | boolean | checkbox | boolean | `is_active` |
| Opening YTD switch / as-of date / statutory amounts | `has_opening_balances`, date required when on; Canadian accumulators | **skipped (Canadian statutory)**; the generic opening gross/tax/net columns exist but are not exposed by this Laravel screen | n/a | `opening_*` (pre-existing) |
| Recurring item kind | required `earning,deduction,contribution,accrual` | kind select, four add buttons | validated | JSON `kind` |
| Recurring item Type | nullable max 60; changing Type reseeds flags from the catalogue | type select with the generic catalogue list (Canadian `wcb_top_up` omitted) | stored | JSON `type` |
| Code / Name | required max 40 / max 255; code lower-case, digits, `_`/`-` | yes | validates `^[a-z0-9][a-z0-9_-]{0,39}$` | JSON `code`, `name` |
| Calculation basis (accrual) | `hours,dollars,units,miles,percent_of_earnings,cents_per_hour,percent_of_hours` | yes | validated | JSON `calc_basis` |
| Calculation (fixed / % of gross) | required `fixed,percent_of_gross`; accrual derives amount/percent from basis | yes | validated | JSON `calc_type` |
| Amount / percent | `MoneyString` / numeric 0–100; percent stored bp | yes | non-negative; percent ≤ 100000 bp | JSON `amount_cents`, `percent_bp` |
| Annual maximum | nullable `MoneyString` | shown for deduction/benefit | stored | JSON `annual_maximum_cents` |
| Expense account | nullable company expense account; earning/benefit/accrual | picker | company account | JSON `expense_account_id` |
| Liability account | nullable company liability account; deduction/benefit/accrual | picker | company account | JSON `liability_account_id` |
| T4 box | nullable max 10; earning/deduction/benefit | **skipped (T4)** | stored in the JSON shape but not exposed | JSON `t4_box` |
| Taxable — Federal / Provincial | booleans; earnings and benefits | two checkboxes; unset legacy values stay null | stored; engine treats either true as taxable | JSON `taxable_federal`, `taxable_provincial` |
| Pre-tax — Federal / Provincial | booleans; deductions | two checkboxes | stored; either true reduces taxable | JSON `pre_tax_federal`, `pre_tax_provincial` |
| CPP/QPP, QPIP, EI insurable earnings/hours, WCB eligible | Canadian flags | **skipped** | n/a | JSON keys retained if already stored |
| Tax as bonus, primary earnings, stat holiday eligible/payout | Canadian tax/employment-standard flags | **skipped** | n/a | JSON keys retained if already stored |
| Add to net pay only / Subtract from salary | booleans, earning only | checkboxes | stored and used by the engine | JSON `add_to_net_pay_only`, `subtract_from_salary` |
| Recurring item Active | boolean, default true | checkbox | stored | JSON `active` |
| Assign time-off policy | nullable company policy; opening balance numeric min 0 in the policy unit | select + opening input | same; deactivated on removal | `employee_time_off_policies` |
| Policy effective date / hours / percentage override | nullable date / numeric / numeric | **waits for lane I** | no column | `effective_date`, `rate_override_hours`, `rate_override_bp` |
| Current balances table | reads `EmployeeAccrualBalance`; dollars when any dollar field is set or the code is vacation, else hours | read-only table on the profile | `time_off_balances` on the profile projection | `employee_accrual_balances` |
| Save | redirects to the employee list | `POST /payroll/profiles`, then `PUT …/recurring-items` | transaction; profile + assignments + recurring audit | all above |
| Send portal invite | only with email + active profile | button, same endpoint | same rule | n/a |
| Terminate & issue ROE | stamps termination, deactivates, opens ROE | **skipped (ROE/Canadian)** | n/a | `termination_date` (lane I) |

Defaults: a new profile starts salary with blank amount, 4.00% vacation, active,
not accruing; the server defaults unknown vacation to 400 bp only when the caller
omits it. Pay basis validates `salary|hourly|commission`; the money matching the
basis is stored, the other amount is cleared.

## 2. Pay runs (`pay-runs/⚡form.blade.php`, `pay-runs/⚡show.blade.php`)

| Laravel field / action | Rule, default, condition | Vue | Go route | Stored column |
| --- | --- | --- | --- | --- |
| Pay schedule | required, company schedule | select; date auto-fill | schedule relation validated | `payroll_schedule` |
| Pay from bank account | nullable, company bank; defaults first active | select; defaults first active bank | company account | `bank_account` |
| Period start / end | required dates, end ≥ start | yes | yes | `period_start`, `period_end` |
| Pay date | required date | yes | yes | `pay_date` |
| Schedule date auto-fill / Reset to schedule | new run only | schedule watcher fills dates | `GET …/schedules/{id}/next-period` | n/a |
| Employee selected | at least one | checkbox | at least one item | `pay_run_items` |
| Hours (hourly only) | numeric, blank for salaried; prefill `default_hours_per_period` | hourly rows prefill profile default; hidden for salary/commission | numeric 0–744 | `pay_run_items.hours` |
| Pay basis / default hours | read from the current profile when the form opens | returned per line and used to prefill the edit form | `pay_basis`, `default_hours_per_period` on the item projection | profile `pay_type`, `default_hours_per_period` |
| Manual earning code / value | catalogue run-time list; hours for overtime/stat, amount otherwise; amount `MoneyString` | add/remove earning rows on create and edit | resolved and snapshotted | `pay_run_items.manual_earnings` |
| Pull hours from time entries | persists then pulls approved unpaid entries | action on the stored run detail | `POST …/actions/pull-time-entries` | time entries + generated earnings |
| Save draft | persists without calculating | **not a separate button**; the ported create calculates immediately (the calculated run is editable) | `POST /payroll/pay-runs` | `pay_runs` |
| Calculate | persists then calculates | create button | same | `pay_runs`, `pay_run_items` |
| Edit | draft/calculated only | `Edit` opens the same form populated from the run | `POST …/actions/recalculate` | same |
| Recalculate | editable only | detail action | same | same |
| Post pay run | calculated only, one balanced journal | posting form | `POST …/actions/post` | `journal_entry`, status |
| Write cheques | posted only; one per positive net; sequential numbers | bank + starting number form | `POST …/actions/issue-cheques`; run becomes `paid` when all net is covered | `payroll_cheques` |
| Void pay run | posted/paid; reverses journal and releases time | button | `POST …/actions/void` | status, `voided_at` |
| Adjust deductions (CPP/CPP2/EI/federal/provincial/additional) | override modal | **skipped (Canadian payroll tax)** | n/a | skipped |
| Pay stub | after draft; PDF | download button | existing pay-stub PDF route | n/a |
| Bank account on the loaded run | displayed via the bank select | yes | `bank_account_id` returned | `bank_account` |

Server: a run stores only operator manual earnings; pulled rows are owned by the
pull, survive a recalculate, and a blank bank on an existing run no longer clears
the stored account. The Vue payload builder is
`web/src/payroll/forms.ts::payRunWritePayloadFromDetail`.

## 3. Pay schedules (`payroll/schedules/⚡index.blade.php`)

| Laravel | Rule/default | Vue | Go | Column |
| --- | --- | --- | --- | --- |
| Name | required max 255 | yes | yes | `name` |
| Frequency | required weekly/biweekly/semi_monthly/monthly | yes | yes; periods per year derived | `frequency` |
| Anchor period end | required date | yes; defaults today | yes | `anchor_period_end_date` |
| Pay date offset | integer 0–60, default 5 | yes | yes | `default_pay_offset_days` |
| Active | boolean, default true | yes | yes | `is_active` |
| Edit lease | `edit_locks` payroll_schedules | existing staff lease | existing | n/a |
| Next period preview | derived | yes (extra) | `GET …/next-period` | n/a |

## 4. Time entries (`payroll/time-entries/⚡index.blade.php`)

| Laravel | Rule/default | Vue | Go | Column |
| --- | --- | --- | --- | --- |
| Employee | required integer | select | company contact | `contact` |
| Date | required `Y-m-d`, default today | yes | yes | `date_worked` |
| Hours | required numeric 0–24 | yes | yes (2 decimals) | `hours` |
| Pay type | required from the wage + active time-off-policy catalogue | select | same option set; banked overtime only when the employee may bank | `pay_code` |
| Description | nullable max 1000 | textarea | 1000 runes | `description` |
| Class / project | nullable | select | company classification | `class` |
| Location | **not in the Laravel form** | not shown; the builder preserves an existing `location_id` | column exists | `location` |
| Billable to a customer | boolean; conditional customer/item/rate | switch + conditional fields | only kept when billable | `billable`, `customer`, `item`, `billable_rate_cents` |
| Customer / service item / rate | nullable integers / numeric min 0 | yes | company refs | same |
| Approve / reject / approve selected | pending, unpaid, unbilled only | yes | `POST …/status`, audit rows | `status` |
| Create invoice from time | approved billable unbilled for the filtered customer | button | `POST …/bill` | invoice link |
| History panel | last 20 audit rows | yes | `GET …/{id}/history` | audit rows |

## 5. Time-off policies (`payroll/time-off-policies/⚡index.blade.php`)

| Laravel | Rule/default | Vue | Go | Column |
| --- | --- | --- | --- | --- |
| Name | required max 255 | yes | yes | `name` |
| Code | nullable max 40 `^[a-z0-9_]*$`; auto from name | yes | auto, reserved codes refused | `code` |
| Category | required vacation/sick/personal/bereavement/other/unpaid, default sick | yes | yes | `category` |
| Unit | required hours/dollars, default hours | yes | yes | `unit` |
| Accrual method | required manual/beginning_of_year/anniversary/per_pay_period/per_hour_worked, default per_pay_period | yes | yes | `accrual_method` |
| Rate | numeric min 0; meaning depends on unit/method; hidden for manual | context label | stored in the existing hundredths column | `rate_hundredths` |
| Annual cap | nullable numeric min 0; hours or dollars | yes | yes | `annual_cap_*` |
| Carryover max | nullable numeric min 0 | yes | yes | `carryover_max_*` |
| Paid time off | boolean, default true | yes | yes | `paid` |
| Use for new employees | boolean, default false | yes | yes | `is_default` |
| Active | boolean, default true | yes | yes | `is_active` |
| Expense / liability account | **not in the Laravel form**; the port has columns | not shown | kept on save | `expense_account`, `liability_account` |
| Edit lease | `edit_locks` time_off_policies | existing | existing | n/a |

## 6. Time-off requests (`payroll/time-off-requests/⚡index.blade.php`)

| Laravel | Rule/default | Vue | Go | Column |
| --- | --- | --- | --- | --- |
| Employee | required active employee of the company | select | same | `contact` |
| Time-off type | required active policy | select | same | `policy` |
| First / last day | required `Y-m-d`, end ≥ start, at most one year | date inputs | same, one-year cap | `start_date`, `end_date` |
| Hours per day | required numeric 0.25–24, default 8 | input; client validates 0.25–24 | server now enforces 0.25–24 (was >0) | `hours_per_day` |
| Note | nullable max 1000 | textarea | same | `employee_note` |
| Total hours | computed working days × hours | shown | same | `total_hours` |
| Open pipeline filter | pending + manager-approved + approved | yes | same order/rank | `status` |
| Employee filter | nullable | yes | yes | n/a |
| Manager approve / approve + confirm pay / deny / cancel | two-step, note, optional generated entries | modal buttons | existing decision service, audit | `status`, `manager_*`, `decision_*` |
| Balance check | skipped for dollar policies; counts own hours while open | projection panel | existing projection endpoint | n/a |
| Edit an open request | `SaveTimeOffRequest` supports it | Edit button for pending/manager-approved (added) | same endpoint, resets a manager decision on substantive change | same |

## 7. Payroll settings (`resources/views/pages/settings/⚡payroll.blade.php`)

| Laravel | Rule/default | Vue | Go | Column |
| --- | --- | --- | --- | --- |
| Standard annual hours | required integer 1–8760, default 2080 | yes | yes | `payroll_standard_annual_hours` |
| Weekly overtime threshold | nullable numeric 0–168; blank = none | yes | yes | `payroll_overtime_weekly_threshold_hours` |
| Post banked overtime as a liability | boolean | yes | yes | `payroll_banked_overtime_liability` |
| Team time-off calendar | boolean, default true | yes | yes; migration defaulted on | `portal_team_calendar` |
| Payroll contact name/email/phone | nullable max 255 / email max 255 / 10-digit phone with optional extension | yes | email parsed; phone parser added | `payroll_contact_*` |
| Work location | nullable max 500 | yes | yes | `payroll_work_location` |
| Business Number / RP account / RepID / dental / remittance frequency / RQ numbers / WC rates / federally regulated / pay-statement toggles | CRA/RQ/WSIB and Canadian pay-statement law | **skipped (Canadian)** | n/a | skipped |

## 8. Pay stub and employee portal

Pay-stub PDF and the employee portal (`dashboard`, `time`, `time-off`,
`edit-info`, `pay`) are existing routes. The portal edit-info screen keeps the
employee's address and password; its TD1 block is Canadian and skipped. No
storage change was needed. Pay stubs are generated from the stored pay-run item
and the portal only reads them.

## 9. Type-to-create pickers (item 3)

The Laravel components are `contact-combo`, `line-contact-combo`, `payee-combo`
and `statement-contact-combo`. A create happens on save, not on selection:

| Picker | Laravel rule | Vue | Go |
| --- | --- | --- | --- |
| Bills vendor | label **vendor**; name `required,string,max:255`; `Contact::create(display_name,is_vendor:true,is_active:true)` | `bill-new-vendor` sends `contact_id:0` + `new_contact_name` | `BillInput.new_contact_name`; created in the bill transaction; role `is_vendor`; creates a new active vendor; `contact.created` audit |
| Invoice customer | label **customer**; `is_customer:true` | `invoice-new-customer` | `InvoiceInput` same |
| Credit memo customer | `is_customer:true` | `credit-memo-new-customer` | `CreditMemoInput` same |
| Estimate customer | `is_customer:true` | `estimate-new-customer` | `EstimateInput` same |
| Sales order customer | `is_customer:true` | `sales-order-new-customer` | `SalesOrderInput` same |
| Sales receipt customer | `is_customer:true` | `sales-receipt-new-customer` | `SalesReceiptInput` same |
| Customer receipt customer | `is_customer:true` | `receipt-new-customer` | `CustomerReceiptInput` same |
| Purchase order vendor | `is_vendor:true` | `purchase-order-new-vendor` | `PurchaseOrderInput` same |
| Vendor credit vendor | `is_vendor:true` | `vendor-credit-new-vendor` | `VendorCreditInput` same |
| Recurring document customer/vendor | role follows the schedule kind | `recurring-new-contact` | `recurringDocumentContent.new_contact_name`, created before the template is stored and then cleared so it cannot fire again |
| Cheque payee | payee combo quick-adds an **Other name** after an exact-name lookup across payable roles | `cheque-new-payee` | `ChequeInput.new_payee_name`; reuses an exact payable contact, else creates `is_other_name` |
| Expense payee | same Other-name rule | `expense-new-payee` | `ExpenseInput.new_payee_name` |
| Cheque line contact | only on an AR/AP control line with an amount; role from the account subtype | `cheque-line-new-contact` | `BankingLineInput.new_contact_name`; customer on AR, vendor on AP |
| Journal line contact | only on an AR/AP control line with an amount | `journal-line-new-contact` | `LineInput.new_contact_name` on the staff journal command and `V1JournalLineInput`; customer on AR, vendor on AP |

Nothing else in `resources/views` creates a record from a picker. `line-item-combo`
searches items only; tax codes, classes and locations are selection-only. The
statement combo on banking review can create a customer/vendor, but banking
review is explicitly out of scope for this lane, so it is listed here and not
changed.

Rules shared by every Go path (`internal/ledger/document_contacts.go`): trimmed
names are required after trimming, limited to 255 characters, and cannot contain
embedded CR, LF, or NUL. Each document contact inserts a row with its role flag
and `is_active:true`. The insert and its `contact.created` audit row run inside the
document's transaction, after the document's own section authorization, so a
failed save rolls both back. Another company's `contact_id` is still refused by
the existing company-scoped lookup. The public API golden/OpenAPI surface is
unchanged: API decoders build these ledger structs from their own payload types.

## Lane J verification before review corrections

Run from the original lane worktree:

- `gofmt -l cmd internal migrations` → no output.
- `go vet ./...` → exit 0.
- `go test ./... -count=1 -timeout=60m` → exit 0 (every package).
- `go test -race ./internal/ledger ./internal/web ./internal/web/postingtest ./internal/companies ./migrations -count=1 -timeout=60m` → exit 0.
- `cd web && npm test` → 130 files, 693 tests, exit 0.
- `cd web && npm run typecheck` → exit 0.
- `cd web && npm run build` → exit 0.
- `python3 migration/check_parity_manifest.py` → PASS.
- `python3 migration/check_schema_map.py` → PASS (158 tables, 144 models, 63 posting columns).
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` → no vulnerabilities, exit 0.
- `git diff --check` → exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` → exit 0.

## Mutation checks (copy outside the worktree)

Copy: `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/lineledger-mut-j`
(rsync of the final tree, `.git` and `node_modules` excluded; the web tests used
a symlink to the worktree's `web/node_modules`). Each change was applied alone,
the named test was run, and the file was restored from the worktree before the
next mutant. Every mutant compiled and ran against the same passing baseline.

| Safeguard mutated | Named test that failed |
| --- | --- |
| Annual salary no longer stored | `TestPayrollEmployeeProfileRoundTripPreservesEveryColumn` |
| Federal tax-treatment flag not persisted in the recurring JSON | `TestPayrollEmployeeProfileRoundTripPreservesEveryColumn` |
| New contact role flag not set | `TestEveryTypeToCreatePayrollLaneDocumentPicker/bills_vendor` |
| `contact.created` replaced by another audit action | `TestEveryTypeToCreatePayrollLaneDocumentPicker/bills_vendor` |
| Pre-review duplicate-name rule changed | Historical test replaced by `TestPayrollPickerCreatesDuplicateDocumentContactsAndRecurringTemplateDropsTheName` |
| Recurring template keeps the typed name | Now covered by `TestPayrollPickerCreatesDuplicateDocumentContactsAndRecurringTemplateDropsTheName` |
| Time-off minimum lowered from 0.25 to >0 | `TestTimeOffRequestHoursMustBeBetweenQuarterAndTwentyFour` |
| Phone parser removed | `TestPayrollContactPhoneUsesTheLaravelTenDigitRule` |
| Vacation cap turned back into 25% | `TestPayrollProfileAcceptsCommissionAndFullVacationRate` |
| Pay-run bank account no longer stored | `TestPayRunRoundTripPreservesEveryColumn` |
| Staff journal line contact not created | `TestEveryTypeToCreatePayrollLaneDocumentPicker/journal_line_customer` |
| Expense payee not created | `TestEveryTypeToCreatePayrollLaneDocumentPicker/expense_payee` |
| Cheque payee not created (V1 staff path) | `TestEveryTypeToCreatePayrollLaneDocumentPicker/cheque_payee_and_line_contact` |
| Cheque line contact not created (V1 staff path) | `TestEveryTypeToCreatePayrollLaneDocumentPicker/cheque_payee_and_line_contact` |
| Overlong typed name accepted by the helper | `TestPayrollPickerRejectsAnOverlongTypedName` |
| Bill contact created outside the bill transaction (commit before the failed save) | `TestEveryTypeToCreatePayrollLaneDocumentPicker/bills_vendor` |
| Vue pay-run builder keeps pulled (time-entry) earnings | `forms.test.ts` — `sends the loaded run back without the pulled rows` |
| Vue recurring builder drops the federal tax flag | `forms.test.ts` — `sends every loaded field back unchanged` |
| Vue profile builder sends both annual and hourly amounts | `forms.test.ts` — `clears the amount that does not match the pay basis` |

The collection-level `contacts.display_name` max was also raised alone as a
defense-in-depth probe; it did not fail because the explicit 255-character helper
check is the behavioural guard, whose own mutant above does fail. That probe is
not counted.

## Review corrections

1. Inline customer/vendor picks now insert a fresh contact with the document role, even when the directory already has the same name. Cheque and expense payees use the separate quick-add rule.
2. The payee lookup compares names with Unicode case folding across the company's active, undeleted contacts in the four payable roles. It uses literal names and searches the whole payable set.
3. Contact creation follows idempotency lookup. The journal command, bill and expense canonical hashes retain the name exactly as received. The v1 journal, sales order, purchase order, vendor credit and customer receipt use their input in the replay check before resolving the picker. Staff leases, stale journal revisions and the sales receipt version are checked before contact creation on their edit paths. The contact, audit event and document save share the transaction.
4. Inline creation and payee quick-add require a verified staff tenant in the shared ledger code. Document section checks still apply to every write. Tests exercise a verified API key, AI app, staff without the document section and another company's contact.
5. The Vue editor opens an explicit create mode and clears it when the user selects a contact. AR/AP lines expose role-specific picks. The server rejects a selected ID combined with a typed name. Fresh document contacts have empty terms and tax defaults. Cheque and expense payees display their roles and offer directory links for accessible roles, with inline creation limited to Other names. A reused payee supplies the account-number memo and, on cheques, the billing address and eligible AR/AP line defaults.
6. Payroll contact phone validation runs once before the company is changed. It accepts a ten-digit North American number, optional leading 1, Laravel's permitted separators, and a marked one-to-five-digit extension. The field limit is 50 characters.
7. Pay-run edit can clear the bank and retain an inactive employee already on the run. Operator earning metadata survives editing, and an omitted manual-earnings field retains existing rows. Explicit empty arrays remove operator rows while retaining pulled ones. Staff time-off changes require the Payroll section and a staff session. Pending and manager-approved requests are editable, and substantive changes reset a manager's decision.
8. Default hours use two decimal places, matching Laravel's decimal scale. Blank hours still calculate zero regular hourly pay. The creation form uses profile hours and the employee portal suggests a daily amount based on schedule periods. Laravel's other calculation use is Canadian insurable-hours reporting.
9. The employee form round-trips the schedule, wage account, class, location, termination date, assignment effective date and assignment override. Overrides display hours or a percent and convert back to the policy's stored unit. Class and location visibility follows the feature switches. Previously selected inactive options, including recurring earning and deduction accounts, stay available.
10. Migration 1795702150 adds payroll item snapshots for pay basis and the wage account, class and location shared by an employee's calculated earnings. Posting groups wage legs by account within each employee and dimension pair and void reverses each tagged leg in cents. Backup restore remaps snapshot relations and supplies defaults for signed bundles without the new payroll columns. Older items fall back to the run or company wage account. The selected run schedule supplies the annual period count and the accrual calculator uses each assignment's override. The termination date round-trips and the active flag determines enrollment, including the final-pay exception for employees already on an edited run.
11. The invoice creation manifest note now includes lane I's discount coverage and lane J's picker coverage under the same key. Document notes describe fresh contact creation and retain their Go test links.
12. The additional audit found the expense and bill canonical hashes, cheque payee defaults, retained manual earning metadata, the portal hours suggestion and the migration rollback ordering defect. Focused coverage includes approval-state behavior, chronological replay, exact wage amounts, tagged reversal, backup restore and profile reads.

The isolated copy passed the Go and Vue tests selected for mutation checks.
Each of the 52 distinct safeguards was changed alone and restored before the
next trial. Every final mutant exited 1 with a named test failure. The
rollback fixture now gets past the empty-lines guard and fails inside the save
transaction. The pay-run fixture decodes the final response into a fresh value
so omitted JSON fields cannot be mistaken for saved data.

Review verification

- `gofmt -l cmd internal migrations` exited 0 with no files listed.
- `go vet ./...` and `go test ./... -count=1 -timeout=60m` exited 0.
- `npm test`, `npm run typecheck`, and `npm run build` under `web/` exited 0.
  Vitest ran 695 tests in 130 files.
- Both migration manifest checkers and `git diff --check` exited 0.
- `govulncheck@v1.10.0 ./cmd/lineledger` exited 0 and reported zero vulnerabilities.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` exited 0.
- The race check for `internal/ledger`, `internal/web/postingtest`,
  `internal/companies`, `internal/apiv1`, and `internal/mcp` exited 0
  with `-count=1 -timeout=60m`. The focused rollback and pay-run edit race
  check also exited 0.
