# Contacts, lists, inventory, home, profile and remaining ledger items

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-3e8ca1c0-53393352de534ad0`
(branch `pocketbase-migration`, based on `3ce8b7e documents, inbox and inbound email`).
Work is uncommitted. US-only, English-only. Live rehearsals were postponed.

## Manifest rows

- `web.customers.index` — compared Laravel's customers page and `ContactsView` route. Added
  job title, mobile, credit limit, document locale, parent customer, invoice/reminder email
  consent and the existing payment defaults to the contact save/list/view API and the Vue
  form. Server test: `internal/web/postingtest/contacts_test.go`. Still different: one generic
  directory screen instead of Laravel's dedicated customer page with its six form tabs, opening
  balance on create, default terms/tax/payment-method pickers, attachments tab and statement
  links. Row stays `in_progress`.
- `web.vendors.index` — compared vendor fields. Account number, 1099 flag, default terms/tax
  and default expense account are stored by the API; the generic directory edits account number,
  job title, mobile and email consent. Still different: no vendor activity/statement links,
  attachment panel, default-account pickers or dedicated page. `in_progress`.
- `web.employees.index` — compared employee page. The shared directory honours the Employees
  section and employee role; payroll-specific setup lives on the payroll screens. `in_progress`.
- `web.lists.index` — compared the hub. It lists the reference collections and counts; Other
  names is now a real contact flag rather than a blocked row. Server coverage in
  `reference_and_template_test.go`. `in_progress` (the hub itself has no dedicated Go route).
- `web.lists.item-categories` — create/list only, matching the port's schema; Laravel's parent
  and active category fields do not exist yet. Server test `inventory_test.go`. `in_progress`.
- `web.lists.items` — compared Laravel's items page. Go supports service/non-inventory/inventory/
  bundle types, bundle components, income/expense/inventory/COGS accounts, primary and secondary
  tax defaults, price, reorder point, opening quantity/cost and active flag; duplicate SKUs are
  now allowed, exactly like Laravel. Vue item editor now has bundle components and opening
  quantity/cost. Test `inventory_test.go` plus `InventoryView.test.ts`. `in_progress` because the
  Settings lists tab is read-only and points to the inventory editor instead of embedding the
  form.
- `web.lists.asset-categories` — compared editor; accounts, useful life, description and active
  flag are saved with the staff lease. Server test `reference_and_template_test.go`. `in_progress`.
- `web.lists.payment-methods` — compared editor; name, cheque and card flags and active flag with
  lease and tenant refusal. Server test `reference_and_template_test.go`. `in_progress`.
- `web.lists.tax-codes` — compared editor; five-decimal rates, recoverable/applies-to and agency.
  Added Laravel's auto-created Tax Payable account when a staff-created agency leaves the payable
  account blank (22xx band, suggested account name). Still missing: the US authority catalog
  prefill in the Vue agency dialog. Server test `reference_and_template_test.go`. `in_progress`.
- `web.lists.other-names` — blocker was only missing work. Added `contacts.is_other_name`, list,
  create, rename, deactivate, duplicate-name warning and one-way conversion to vendor/customer/
  employee with the destination section rechecked. Vue screen at
  `/:company/settings/lists/other-names`. Test `contacts_test.go`. Marked `implemented`.
- `web.inventory.index` — item catalog, types, account/tax defaults, duplicate SKUs and valuation
  compared; test `inventory_test.go`. `implemented`.
- `web.inventory.adjustments.index` — draft lines, post through the offset account, void, lock
  date and valuation compared; test `inventory_test.go`. `implemented`.
- `web.inventory.item-history` — another lane's row; not touched.
- `web.settings.inventory` — ported Laravel's page: costing method with the stock-movement lock,
  default inventory asset and COGS accounts, Settings-section gate. New columns
  `companies.default_inventory_asset_account`, `companies.default_cogs_account`; new Vue screen
  `/:company/settings/inventory`. Test `inventory_test.go`. `implemented`.
- `web.companies.edit` — compared settings page. Added the missing `features_payroll` switch to
  the settings projection, save, defaults and Vue Features fieldset. Test
  `company_modules_test.go`. `in_progress` because other remaining differences on that page are
  another lane's rows.
- `web.home` — `/me` already carried `users.current_company`; the Vue home sends a multi-company
  member there and only falls back to the picker when the company is no longer live. Company
  switch test records the choice. Marked `implemented` (Vue test
  `HomeRedirectView.test.ts`).
- `web.profile.edit` — added GET/PUT `/api/lineledger/settings/profile` for name (and English-only
  locale), wired into `ProfileView`. Email change stays on the verified email-change flow. The
  Laravel delete-account form is not offered; staff deletion is operator-controlled. Test
  `setup_and_settings_test.go`. `implemented`.
- `web.security.edit` — added a `staff_sessions` registry keyed by a one-way token fingerprint,
  per-sign-in random `sid` claim (so two devices signing in in the same second do not share a
  token), GET/DELETE session endpoints, and a global guard that rejects a revoked token on every
  route. Revoking another user's session is 404; revoking the current session is refused. Password
  change rotates the continuing session row. Vue security page lists devices and revokes one.
  Test `setup_and_settings_test.go` plus `TestStaffSignInMintsDistinctSessionTokens`. `implemented`.
- `web.appearance.edit` — calculator and Escape preferences now affect the shell: a calculator
  dialog with standard/adding-machine behaviour (Total only in adding-machine mode) and an
  Escape-to-go-back handler that skips open dialogs and search fields. Test `AppShell.test.ts`.
  `implemented`.
- `feature.identity-staff` — compared; added Laravel's `uncompromised()` password screen to staff
  signup, password reset, invitation registration and password change. Off unless
  `PWNED_PASSWORDS_URL` (or `PWNED_PASSWORDS_ENABLED=true`) is configured; only the five-character
  SHA-1 prefix leaves the server; provider errors fail open. Tested against a local fake server in
  `internal/auth/password_screen_test.go`. `in_progress` (other acceptance items belong to other
  lanes).
- `feature.edit-locks` — inspected existing leases for contacts, reference lists, items and
  documents; added payroll switch interactions and left other editors' Vue leases to their lanes.
  `in_progress`.
- `feature.companies-onboarding`, `feature.contacts-master-data`, `feature.general-ledger`,
  `feature.sales-ar`, `feature.payroll`, `feature.imports-opening-balances` — compared the parts in
  this lane. Added contact fields/other names, duplicate SKUs, payroll switch, invoice service
  date, time-billing service date, source-linked journal header editing and the sales-receipt
  sequence allocator. Remaining lane gaps are listed below; statuses stay `in_progress`.

## Checklist items

- Section 0, airy invoice layout — compared `resources/views/pdf/invoices/airy.blade.php` with
  `internal/reporting/document_pdf.go`. The Go PDF still uses one column with larger title
  spacing; Laravel's sender/logo split, bill-to versus meta block, shaded activity band, dotted
  balance rule and payment instructions beside the total are not ported. Not done.
- Section 0, server tests beside Vue tests — added real Go HTTP tests for contacts, other names,
  inventory, item settings, profile and sessions; manifest links updated. Ongoing for rows owned
  by other lanes.
- Section 1, calculator and Escape shell effect — done (see `web.appearance.edit`).
- Section 1, list and revoke individual sessions — done (see `web.security.edit`).
- Section 1, compromised-password screening — done (see `feature.identity-staff`).
- Section 2, shared sequence allocator — sales receipts and opening-balance document numbers now
  allocate through `NextSequenceAtLeast` (a custom-format-aware shared sequence), with collision
  retries; invoice, bill, credit memo, estimate, sales order, receipt, journal, payroll and stock
  numbers already used `NextSequence`. Sales-receipt previews no longer consume a number. Assets
  keep `NextSequence` plus a free-number check. Remaining document families outside this lane
  were not re-audited.
- Section 2, period warnings and override — warnings (`warn_date` confirmation) already existed on
  journal and bank-statement paths. The permission-checked, reasoned, audited period override
  across staff document forms is not implemented in this lane; nothing was weakened.
- Section 2, source-linked edit — implemented Laravel's header-only edit for bank-reconciliation
  service-charge/interest entries: date, number and memo can change; lines and balances stay;
  locked periods and completed reconciliations still refuse; the reconciliation's adjustment date
  follows. Test in `bank_reconciliation_test.go`.
- Section 2, integrity checks, account merge/retirement — existing integrity checks were not
  changed. Account merge/retirement remains unported in this lane.
- Section 2, Vue leases in remaining editors — contacts, items, reference lists, inventory
  adjustments and the new screens use the existing lease API. Journal-template and other editors
  belong to other lanes.
- Section 3, account history/register — the existing general-ledger report is reachable from each
  chart-of-accounts row (new ledger links); no separate register page was added.
- Section 4, item types, packages/components, product account defaults, tax defaults — item types,
  components, account defaults and both tax defaults are supported and now editable in Vue; the
  opening quantity/cost fields are in the item form. Duplicate SKUs now match Laravel (allowed).
- Section 5, reminder worklist — the existing worklist lists due tiers, opted-out contacts, send
  now, mute and contact disable; no change needed beyond audit.
- Section 5, statement columns — Laravel's configurable statement columns are not ported to the
  Vue statement/report screens in this lane.
- Section 9, invoice-line service date — added `service_date` to invoice, credit-memo and sales-
  order lines, to `DocumentLineInput`/results, to the Vue invoice line editor and detail table,
  and time billing now copies the entry's `date_worked`. Test `payroll_billing_test.go`.
- Section 9, payroll module switch — added `companies.features_payroll` (on by default, backfilled),
  included in company settings/features and gated `SectionPayroll` with the uniform 404. Test
  `company_modules_test.go`.
- Inbox category matching — `accountFromDescription` now matches the normalized description
  first, then the same merchant key, over recent categorized statement lines, instead of a raw
  substring query. No dedicated test was added; existing inbox tests still pass.

## Auth changes (all strengthening, none weakening)

- Staff auth tokens now carry a random `sid` claim and the session registry records a SHA-256
  token fingerprint. Tokens minted before this change still work; sessions appear after their next
  sign-in.
- A global request guard rejects a revoked session fingerprint with 401 on every route, including
  native collection routes. It never inspects or revokes another user's row.
- Password change, logout-all and session revocation keep the caller's continuation token and
  rotate the others. Individual revocation does not rotate the token key, so other devices stay
  signed in.
- Staff signup, reset, invitation registration and password change run Laravel's uncompromised
  check when configured. The check is fail-open; an emailed code is still never accepted as a
  password.

## New fields and tables

- `staff_sessions` (internal/backup: excluded as installation-local).
- `companies.features_payroll`, `companies.default_inventory_asset_account`,
  `companies.default_cogs_account` (backup registry updated).
- `contacts.is_other_name`, `contacts.job_title`, `contacts.mobile`, `contacts.locale`,
  `contacts.credit_limit_cents`, `contacts.preferred_payment_method`, `contacts.parent`
  (backup registry updated).
- `invoice_lines.service_date`, `credit_memo_lines.service_date`,
  `sales_order_lines.service_date` (backup registry updated).
- Migrations added: 1795701450 staff sessions, 1795701451 invoice-line service date,
  1795701452 payroll switch, 1795701453 inventory default accounts, 1795701454 other names,
  1795701455 contact profile fields. `migrations_test.go` updated for both directions.

## Mutation results (each broken in a copy outside the worktree)

Copy: `/private/var/folders/.../T/opencode/ll-mutants` (rsync of the worktree, no `.git`).

- Password screening: `ValidateNewStaffPassword` returned nil before the screener.
  `TestStaffSignupRejectsCompromisedPassword` failed (compromised signup returned 200, want 400).
- Session revocation: `StaffSessionRevocationGuard` returned `e.Next()` immediately.
  `TestStaffSessionListAndSingleSessionRevocation` failed (the revoked token still reached a
  protected route with 200, want 401).
- Per-sign-in token uniqueness: the `sid` claim was made a constant. Two sign-ins in the same
  second produced identical tokens and `TestStaffSignInMintsDistinctSessionTokens` failed.
- Duplicate SKU: a create-time SKU lookup was re-added. `TestInventoryHTTPRoutes` failed with 409
  where Laravel allows the save (want 201).
- Source-linked edit: the header-only branch was removed. `TestBankReconciliation...` failed with
  "at least 2 journal lines are required" on the header edit.
- Shared sequence allocator: `NextSequenceAtLeast` was changed to return `minimum+1` without
  persisting. `TestNextSequenceAtLeastNeverRepeatsAValue` failed with 41, 41.
- Payroll section switch: the `features_payroll` check was removed from `SectionEnabled`.
  `TestCompanyModuleSwitchesGateNavigation` failed because the payroll navigation returned after
  the switch was turned off.
