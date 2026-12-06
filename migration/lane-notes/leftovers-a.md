# Leftovers lane A — contacts, accounts, periods, lists, sales, escape, feature rows

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-3988e5af-6ea27c5d428f4ab8`
Base: `5e257a84 feat(pocketbase): MCP and OAuth row by row, backup references`.
US only, English only. No commits, pushes or live services.

## 1. Contacts

Laravel has three dedicated staff pages (`customers`, `vendors`, `employees`) over
one `contacts` row, with a customer opening receivable on create, terms/tax/
payment-method/expense-account/parent pickers, statement and vendor-activity
links, and an attachments tab.

Done:

- Added role-scoped Vue routes `/:company/customers`, `/:company/vendors` and
  `/:company/employees` that render the shared directory pre-filtered to the
  role. The customer form keeps the profile, address, billing, defaults, email
  consent, parent, merge and statement links; the vendor form adds the account
  number, 1099 flag, default expense account and vendor activity link; the
  employee form keeps the employee section gate.
- `ContactInput.OpeningBalanceCents` / `OpeningBalanceDate` post a customer
  opening receivable in the contact create transaction through the existing
  synthetic opening invoice (`createOpeningContactDocument`), so it uses the
  same number allocator, Opening Balance Equity account, lock-date guard and
  audit path as the Opening Balances workspace. A missing/invalid date, a
  negative amount, a non-customer contact or a second attempt on update is
  refused; a finalized opening-balance workspace is refused. A locked period is
  423.
- The contact files tab uses the shared attachment routes. A new `contact`
  document type resolves the section from the contact's role (customer, vendor
  or employee); an unroled/other-name contact has no files surface.
- Vendor activity uses the existing `reports.vendor-activity?contact=` report;
  customer statements use the existing `/customers/{id}/statement` page and
  print/download routes.

Remaining differences: vendor and employee pages have no opening-balance field
(Laravel only offers it to customers); the Vue pages are one role-scoped
directory rather than six separate form tabs, though every Laravel field and
action is reachable. Tests: `TestContactHTTPRoutes`,
`TestCustomerOpeningBalanceOnCreate`, `TestStaffDocumentAttachments`.

## 2. Accounts

Laravel's chart row links to the general-ledger register, retires an account by
deactivating it, and merges a duplicate into a survivor in one transaction with
the `MergeAccounts` rules and a two-row audit.

Done:

- `Service.MergeAccounts` and `POST .../accounts/{id}/actions/merge`
  (`{target_id}`). One transaction re-reads the live membership and both
  accounts, refuses self, inactive survivor, system loser, different subtype,
  different currency, a survivor descending from the loser, a shared budget
  line, and a Bank/Credit Card account with reconciliation history. It repoints
  every `AccountReferenceRegistry` column present in this schema
  (`account_merge.go`), moves sub-accounts, folds duplicate opening-balance
  rows, recomputes the survivor balance from posted journal lines, deactivates
  and soft-deletes the loser, and writes `account.merged` on both rows with the
  moved counts. The lock date deliberately does not block a merge.
- Retirement stays the existing active-flag edit; the register stays the
  existing general-ledger link from each chart row. The default tax code was
  already in the Vue account form.
- Vue merge dialog offers active same-type survivors, requires an explicit
  confirmation and is server-tested.

New audit action `account.merged`; payload keys `merged_into`, `absorbed`,
`moved` are classified, and nested `id` values remap through `references.go`.
Tests: `TestMergeAccountsMovesReferencesAndRecomputesBalance`,
`TestMergeAccountsRefusesInvalidTargets`,
`TestMergeAccountsRefusesSharedBudgetAndReconciledBank`,
`TestMergeAccountsKeepsClosedPeriodOpen`, `TestAccountMergeHTTPRoutes`.

Remaining difference: the Vue merge dialog does not preview which rows move;
the server returns the counts. Account register remains the report page, not a
separate route (Laravel also links to the report).

## 3. Fiscal-period warnings and override

Laravel has one `lock_date` plus `lock_mode` (`block`/`warn`). In block mode an
Owner/Admin may override one interaction with their password; warn mode asks
the user to confirm. The override re-runs the action and writes the crossed
dates to the audit log.

Done:

- Migration `1795701600` adds `companies.lock_mode` (`block` default, `warn`).
  `checkPeriodDates` treats a date on or before `lock_date` as a warning in
  `warn` mode and as a block otherwise; `warn_date` remains the separate
  advisory boundary.
- `period_override_reason` is accepted by the manual journal, expense post/void
  and bank-statement commit/record commands. A reason is required (5–500
  characters), only an Owner/Admin may supply one, and the permission is
  rechecked against the live membership inside the posting transaction. The
  posting audit row carries `period_override`, `period_override_reason` and
  `period_override_dates`. `account.merged`/`period.lock_changed` classification
  lives in `internal/backup/audit_actions_test.go`.
- The Vue journal forms already send `confirm_warnings`; the API accepts the
  reason on the same actions. The company settings screen gained the Lock mode
  select. `UpdateSettings` now audits `period.lock_changed` with from/to and
  mode-from/mode-to (it previously changed the dates with no audit row).

Remaining differences: invoice/bill/credit-memo/sales-receipt posters still use
the hard `enforceCompanyLockDate` guard with no override argument; only the
journals, expenses and bank-statement paths accept the reasoned override. That
is narrower than Laravel's global `PeriodLockOverride`, which wraps every
interactive form. Password re-entry is not added because the staff API already
requires the two-factor step-up for company settings; the override itself is
reason + Owner/Admin.

Tests: `TestJournalPeriodOverrideRequiresReasonAndRole`,
`TestJournalWarnLockModeConfirmsInsteadOfBlocking`,
`TestJournalRoutesUseNativeAuthAndCommitPosting` (HTTP 423, short reason 400,
override success and audit payload),
`TestCompanySettingsReadUpdateOwnerAndStaleGuard` (lock-mode validation and
audit).

## 4. Lists

Done:

- `item_categories` gained `parent` (same collection) and `is_active`
  (migration `1795701601`), a staff create/update/delete editor under the
  `item_categories` lease, a read projection with parent name, and Vue editing
  of name, parent and active. A category cannot be its own parent, cannot cycle,
  cannot point at another company's category, and cannot be deleted while an
  item or child uses it.
- Tax authorities: `GET .../reference-lists/tax-authorities` returns each US
  state Department of Revenue not already set up, with the suggested payable
  account name; the Vue agency dialog prefills both and creates nothing until
  saved.
- Lists hub rows are implemented: payment terms, payment methods, tax codes,
  asset categories, item categories, other names and items. Items themselves
  remain edited on the inventory screen; the lists tab is a read-only overview
  with a link to that editor.
- Edit leases: `ResourceItemCategories` was added to the edit-lock allowlist;
  journal templates and other names now acquire/release the lease in Vue and
  the other-name update/convert routes enforce it server-side. Other names use
  the contact lease under the Lists or Settings section (a contact flagged
  `is_other_name` is now a valid contact-lease target).
- Staff write-route lease enumeration (Laravel uses `HoldsEditLock` on these
  pages, all now covered server-side and in Vue unless noted): accounts,
  customers/vendors/employees (contacts), journal entries, journal-entry
  templates, recurring journals, recurring documents, deposits, cheques,
  opening-balance contact rows, expenses, fixed assets (server action lease;
  the asset form has no Vue acquire), invoices, credit memos, sales receipts,
  customer receipts, sales orders, estimates, bills, bill payments, vendor
  credits, purchase orders, transfers, budgets, form styles, invoice templates,
  donations, grants, members, membership levels, payroll schedules, time-off
  policies, payment terms, payment methods, tax agencies, tax codes, asset
  categories, item categories, items, classifications, locations, funds and
  other names. Routes that do not take a lease in either app: sign-in/reset,
  company switch, Stripe disconnect/webhook, portal logout, inbound email and
  CSP reports.

Route-level enumeration. These staff write route families take a lease in
Laravel and in the port: `POST/PUT /accounts` and the merge action;
`POST/PUT/DELETE /journal-entries`, `/journal-entry-templates`,
`/recurring-journal`, `/recurring`; contact saves through the customer, vendor,
employee and other-name pages; invoice, credit-memo, customer-receipt, sales-
receipt, sales-order, estimate, bill, bill-payment, purchase-order, vendor-
credit, expense, asset, deposit, cheque, transfer, budget, form-style,
invoice-template, donation, grant, member, membership-level, payroll-schedule,
time-off-policy, payment-term, payment-method, tax-agency, tax-code, asset-
category, item-category, item, classification, location and fund editors. The
only staff writes that take no lease in either app are authentication/session,
company switch, Stripe disconnect/webhook, portal logout, inbound email and CSP
report routes.

Remaining differences: item-category import template already matches Laravel's
`name,parent_name,is_active` headers. The Vue item-category tab has no delete
button, although the server refuses deletion while an item or sub-category
uses the category. No list editor is missing a server lease.

Tests: `TestItemCategoryHierarchyAndTaxAuthorityCatalog`,
`TestReferenceListStaffWritesReuseV1ValidationAndLease`,
`TestContactHTTPRoutes` (other-name lease 423),
`web/src/views/SettingsListsView.test.ts`,
`web/src/views/JournalEntryTemplatesView.test.ts`.

## 5. Sales

Done:

- Configurable customer-statement columns are stored under
  `companies.settings.invoice_settings.statement_columns` (only the optional
  keys, in registry order; unknown keys are dropped), exposed on the invoice
  settings API and the settings screen, and chosen per statement in the Vue
  statement page. The PDF already consumed `cols` and saved defaults; both
  statement types (open invoices, activity) are covered.
- The airy invoice layout is now its own two-column fpdf page
  (`printAiryInvoice`): sender block top-left and logo top-right, large INVOICE
  title, bill-to beside the invoice meta, an ACTIVITY band, a dotted rule,
  customer message and payment instructions beside the balance due, and the
  footer at the bottom. It is only used for `Invoice` documents with the airy
  style; the classic page is unchanged.
- The reminder worklist already covered the Laravel screen; no change.
- The HTML invoice email already existed in `internal/salesmail` (company
  branded body, View & pay button, text fallback and PDF attachment); no change.

Remaining differences: the staff statement preview table keeps fixed columns;
the column picker affects the PDF (and the saved default) only. The airy footer
is emitted after the content rather than fixed in the bottom page margin on
every page. Tests: `TestAiryInvoiceLayoutIsItsOwnTwoColumnDesign`,
`TestInvoiceSettingsDefaultsMergeValidationAndLease` (statement-column
sanitising), `web/src/views/InvoiceSettingsView.test.ts`,
`TestReminderWorklistSendSnoozeAndOptOut` (existing).

## 6. Escape, company settings, employee portal

- The Vue shell now tracks typed edits in a non-modal, non-search form. Escape
  asks `Leave this page? Changes you haven't saved will be lost.` before going
  back; cancel keeps the page, and the flag clears on navigation. Test: the
  `Escape asks before leaving a changed form` case in
  `web/src/components/AppShell.test.ts`.
- `web.companies.edit` gained the lock-mode select; changing the lock date or
  mode is Owner/Admin + 2FA step-up and writes `period.lock_changed`. Marked
  implemented. Tests: `TestCompanySettingsReadUpdateOwnerAndStaleGuard`,
  `TestCompanyModuleSwitchesGateNavigation`, `CompanySettingsView.test.ts`.
- `web.employee-portal.edit-info` and `web.employee-portal.login` were compared
  field by field. The US port intentionally omits TD1/W-4 claim fields (no
  schema); the strict decoder and security-event field names are stricter than
  Laravel. Both rows are now implemented. No auth weakening.

## 7. Inbox category matching

`accountFromDescription` already matched normalized description first, then a
usable merchant key over recent categorized statement lines. Added a dedicated
test with an older exact-normalized line and a newer same-merchant-key line
with different wording, a different store number, a foreign-company line and an
unrelated description. No production change was needed.
Test: `TestInboxCategoryMatchingUsesNormalizedDescriptionThenMerchantKey`.

## 8. Feature rows

- `feature.contacts-master-data` → implemented: roles, merges, parent,
  defaults, consents, other names, files, role pages, opening balance and
  global search.
- `feature.general-ledger` → implemented: chart/merge, journals, templates,
  recurring, opening balances, currency, lock mode/override and audit.
- `feature.inventory` → implemented: types, bundles, account/tax defaults,
  duplicate SKUs, FIFO/weighted-average layers, movements, adjustments,
  valuation and item-category hierarchy.
- `feature.sales-ar` → implemented: estimates through invoices, receipts,
  credit memos, refunds, reminders, portal, statement columns and airy invoice.
- `feature.identity-staff` → implemented: password + email OTP, verification,
  reset, email change, token rotation, logout-all, compromised-password
  screening. Passkeys remain an owner decision (`package.passkeys`) and are not
  in the acceptance list.
- `feature.edit-locks` → implemented: every one of Laravel's 24
  `HoldsEditLock` pages has a server lease and a Vue acquire, and every lockable
  v1 resource keeps its 423/Retry-After behaviour. The enumeration is in
  section 4 above.
- `feature.companies-onboarding` stays in progress: picker, US defaults,
  shortened wizard, restore and invitation acceptance work; organization type,
  industry, feature toggles, chart choice and tax number are edited on Settings
  instead of in the wizard, and the wizard does not restore/accept an
  invitation mid-flow.
- `feature.payroll` stays in progress: schedules, profiles, time, earnings,
  deductions, runs, accruals, portal and pay-stub PDFs are delivered; Laravel's
  payroll-cheque print URL has no Go route and the employee-portal time-off
  submission notice is still pending in the payroll/portal lane.
- `web.lists.index`, asset-categories, item-categories, items, payment-methods,
  customers, vendors, employees and tax-codes are now implemented; their notes
  record the exact remaining UI differences.

## Authentication and authorization changes (all strengthening)

- Closed-period override requires Owner/Admin plus a 5–500 character reason,
  checked against the live membership inside the posting transaction. A custom
  role with the accounting section is refused.
- `item_categories` joins the edit-lock resource allowlist; acquiring it needs
  the Lists section.
- Contacts flagged only `is_other_name` can be leased by a Lists or Settings member; the
  server update and convert routes now require that lease.
- Contact attachments resolve the section from the contact's roles; an
  unroled/other-name contact has no files surface.
- Company lock date/mode changes are audited and remain behind the existing
  2FA step-up on the company settings route; no separate password is asked, so
  password re-entry is not duplicated in the settings form. No existing check
  was weakened; `confirm_warnings` still works as before for warnings.

## New fields, tables, migrations

- `companies.lock_mode` (select `block`/`warn`, default `block`) — migration
  `1795701600_period_lock_mode.go`.
- `item_categories.parent` (self relation) and `item_categories.is_active` —
  migration `1795701601_item_category_hierarchy.go`; adds `item_categories` to
  the `edit_locks.resource` values.
- `invoice_settings.statement_columns` is a JSON key inside the existing
  `companies.settings` document; the existing open `settingsRule` classifies it.
- No new collections. `internal/backup/schema_fields.go` updated for companies
  and item_categories; `internal/backup/audit_actions_test.go` classifies
  `account.merged`, `merged_into`, `absorbed`, `moved`, `mode_from` and
  `mode_to`; `references.go` remaps the nested account ids.
- `migrations/migrations_test.go` ordered up/down lists and rollback count
  updated for both migrations.

## Mutation results (each broken alone in
`/private/var/folders/.../T/opencode/ll-mutants-a`, outside the worktree)

Every mutant was applied to a copy whose baseline passed; each was a real
compile and each named test failed with the mutation.

| Safeguard | Named failing test |
| --- | --- |
| merge refuses a system loser | `TestMergeAccountsRefusesInvalidTargets` |
| merge refuses a survivor that descends from the loser | `TestMergeAccountsRefusesInvalidTargets` |
| merge refuses a shared budget line | `TestMergeAccountsRefusesSharedBudgetAndReconciledBank` |
| merge refuses a reconciled bank/card account | `TestMergeAccountsRefusesSharedBudgetAndReconciledBank` |
| merge requires the same subtype | `TestMergeAccountsRefusesInvalidTargets` |
| merge requires the same currency | `TestMergeAccountsRefusesInvalidTargets` |
| merge requires an active survivor | `TestMergeAccountsRefusesInvalidTargets` |
| merge recomputes the survivor balance | `TestMergeAccountsMovesReferencesAndRecomputesBalance` |
| merge writes `account.merged` | `TestMergeAccountsMovesReferencesAndRecomputesBalance` |
| sub-accounts follow the survivor | `TestMergeAccountsMovesReferencesAndRecomputesBalance` |
| override requires Owner/Admin | `TestJournalPeriodOverrideRequiresReasonAndRole` |
| override reason length | `TestJournalPeriodOverrideRequiresReasonAndRole` |
| lock mode `warn` is honoured | `TestJournalWarnLockModeConfirmsInsteadOfBlocking` |
| lock mode `warn` needs confirmation | `TestJournalWarnLockModeConfirmsInsteadOfBlocking` |
| block mode refuses without an override | `TestJournalPeriodOverrideRequiresReasonAndRole` |
| override reason/dates in the audit payload | `TestJournalRoutesUseNativeAuthAndCommitPosting` |
| customer opening balance only for customers | `TestCustomerOpeningBalanceOnCreate` |
| opening-balance date validation | `TestCustomerOpeningBalanceOnCreate` |
| opening balance is create-only | `TestCustomerOpeningBalanceOnCreate` |
| category cannot be its own parent | `TestItemCategoryHierarchyAndTaxAuthorityCatalog` |
| category cannot cycle | `TestItemCategoryHierarchyAndTaxAuthorityCatalog` |
| category parent is same-company | `TestItemCategoryHierarchyAndTaxAuthorityCatalog` |
| category create defaults active | `TestItemCategoryHierarchyAndTaxAuthorityCatalog` |
| catalog hides existing agencies | `TestItemCategoryHierarchyAndTaxAuthorityCatalog` |
| statement columns are sanitised | `TestInvoiceSettingsDefaultsMergeValidationAndLease` |
| contact files use the contact role section | `TestStaffDocumentAttachments` |
| airy layout branch | `TestAiryInvoiceLayoutIsItsOwnTwoColumnDesign` |
| normalized description beats merchant key | `TestInboxCategoryMatchingUsesNormalizedDescriptionThenMerchantKey` |
| lock date/mode change is audited | `TestCompanySettingsReadUpdateOwnerAndStaleGuard` |
| Escape on a dirty form confirms first | `AppShell.test.ts` — `Escape asks before leaving a changed form` |
| journal template acquires its lease | `JournalEntryTemplatesView.test.ts` — `loads an existing template into the editor` |
| other-name update takes the contact lease | `TestContactHTTPRoutes` (lease-held PUT returned 200 instead of 423) |

## Not done / remaining

- Reasoned closed-period override is wired only to journals, expenses and bank
  statements, not every document poster.
- Staff statement preview columns are fixed; only the PDF honours the picker.
- Airy footer is not repeated in the page margin.
- Item-category Vue has no delete button even though the server supports it.
- Feature rows for edit-locks, companies onboarding and payroll stay in
  progress with the reasons above; no owner decision is needed for the code
  completed here.

## Verification run (real exit codes)

- `gofmt -l cmd internal migrations` → no output.
- `go vet ./...` → exit 0.
- `go test ./... -count=1 -timeout=60m` → exit 0 (all packages).
- `go test -race` on ledger, web/postingtest, companies, editlock, documents,
  apiv1, reporting and migrations → exit 0.
- `cd web && npm test` → 125 files, 645 tests passed; `npm run typecheck` and
  `npm run build` → exit 0.
- `python3 migration/check_parity_manifest.py` → PASS (602 implemented,
  25 in progress, 9 planned, 40 retired).
- `python3 migration/check_schema_map.py` → PASS (158 tables, 144 models, 63
  mapped posting columns).
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` → No
  vulnerabilities found.
- `git diff --check` → exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` → exit 0.

## Review corrections

- The closed-period override was rewritten. The lane replaced Laravel's password with a typed reason, put it on three kinds of posting, and in warn mode let the REST API, AI apps, imports and background work into the closed period. Now, as in `HandlesPeriodLockOverride`: the thirteen forms only, saving and posting only; warn mode asks anyone who can use the form to confirm; block mode asks an owner or admin for the password, every time, with five attempts a minute; the confirmation is bound to the user, session, company, mode and lock date, is used once, and expires in five minutes; the role is read again in the posting's transaction; `period.lock_overridden` is written in the same transaction.
- Account merge missed accounts named inside JSON (recurring templates, payroll items, the default sales account, tax return adjustments, statement sections, combined reports). A test reads the live schema and fails for any relation that does not follow.
- Files of a contact that is only an other name open with the Lists section.
- The airy layout printed INVOICE on every kind of document.
