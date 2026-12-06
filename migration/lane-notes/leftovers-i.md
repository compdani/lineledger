# Lane notes: leftovers (leftovers-i)

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-dc78e2e9-7325acc60f02450f`
Base: `feat(pocketbase): onboarding, payroll pages, statement preview, override on every form`
Uncommitted, as requested. Only this worktree was edited.

Legend: **RENAMED** means the Go field has a different name but the same
meaning (the code that reads and writes it is named); **JSON** means the value
is stored under the named key of the named JSON field; **REPLACED** means
another mechanism now carries the rule/data; **CANADA/UK** means the field is
out of the US-only scope; **UNUSED** means Laravel never reads or writes it
outside the migration; **MISSING** means the port has no counterpart.
**PRESENT** covers an audit row printed only because the collection is absent
from `internal/backup/schema_fields.go` (installation-local or excluded).

## 1. `python3 migration/laravel_column_audit.py` — every printed row

### accounting_audit_logs -> ll_audit_rows
- `accounting_audit_logs.actor_ip` — MISSING. The Go audit envelope has no request metadata; auth IPs live in `security_events.ip_address`.
- `accounting_audit_logs.actor_user_agent` — MISSING. Same; `security_events.user_agent` carries request agents for auth events.
- `accounting_audit_logs.actor_user_id` — RENAMED `ll_audit_rows.actor_id` (`internal/audit/audit.go` `Event.ActorID`, written by every `audit.Append`).
- `accounting_audit_logs.api_key_id` — MISSING. `actor_collection` + `actor_id` identify the API key in the Go envelope.
- `accounting_audit_logs.auditable_id` — RENAMED `ll_audit_rows.resource_id`.
- `accounting_audit_logs.auditable_type` — RENAMED `ll_audit_rows.resource_type`.
- `accounting_audit_logs.hash_input` — PRESENT (`ll_audit_rows.hash_input`, read by `audit.Verify` and written in `Append`).
- `accounting_audit_logs.journal_entry_id` — JSON `ll_audit_rows.payload.journal_id` / `journal_entry_id` (written by `writeDocumentAuditRow` payloads; the entry relation is not a column).
- `accounting_audit_logs.previous_hash` — PRESENT (`ll_audit_rows.previous_hash`, chained in `audit.Append`).
- `accounting_audit_logs.recorded_at` — RENAMED `ll_audit_rows.occurred_at`.
- `accounting_audit_logs.row_hash` — PRESENT (`ll_audit_rows.row_hash`, verified by `audit.Verify`).

### accounts -> accounts
- `accounts.gifi_code` — CANADA (GIFI statement / CRA only).
- `accounts.report_section_id` — REPLACED by `report_sections.settings[].accounts` (`internal/reporting/sections.go` `StatementSection.Accounts`); the account is addressed by public id inside the JSON.

### asset_categories -> asset_categories
- `asset_categories.cca_class` — CANADA (CCA).
- `asset_categories.default_accumulated_depreciation_account_id` — RENAMED `accum_depreciation_account` (`internal/ledger/assets.go` save/read).
- `asset_categories.default_asset_account_id` — RENAMED `asset_account` (`internal/ledger/assets.go`).
- `asset_categories.default_depreciation_expense_account_id` — RENAMED `depreciation_expense_account` (`internal/ledger/assets.go`).

### assets -> assets
- `assets.accumulated_depreciation_account_id` — RENAMED `accum_depreciation_account` (`internal/ledger/assets.go`).
- `assets.source` (Laravel `morphs('source')` → source_type/source_id) — MISSING. Go assets store no originating bill/cheque/journal line; `AssetSourcePrefiller` has no counterpart.

### attachments -> attachments
- `attachments.attachable` (type + id) — RENAMED `attachable_type` + `attachable_id` (`internal/web/attachments.go`, `internal/documents/*`), kept in step by promotion.
- `attachments.path` — RENAMED `file` (PocketBase protected file); `original_filename`, `size_bytes`, `mime_type` keep the source metadata.

### TABLE audit_chain_checkpoints — REPLACED
Laravel caches a verified watermark (`last_verified_sequence/row_hash/verified_at`). Go re-verifies the complete chain from genesis on every `audit.VerifySnapshot`; `cmd/lineledger/operator_commands.go` records that the CLI deliberately walks from genesis. There is no persistent watermark to drift, so the table is not stored and its three columns have no Go row.

### bank_statement_imports -> bank_statement_imports
- `bank_statement_imports.attachment_id` — REPLACED by the import's own protected `file` + `original_filename`/`source_sha256` (the import owns the uploaded statement blob).

### bill_lines -> bill_lines
- `bill_lines.secondary_tax_override_cents` — RENAMED `has_secondary_tax_override` + `secondary_tax_override_cents` (presence flag distinguishes an explicit zero; written by `saveDocLinesInTx`, applied by `prepareBillTaxes`).
- `bill_lines.tax_override_cents` — RENAMED `has_tax_override` + `tax_override_cents` (same; `internal/ledger/bill_taxes.go`).

### bills -> bills
- `bills.voided_at` — ADDED `voided_at`; `VoidBill` calls `stampDocumentVoid`.
- `bills.voided_by_user_id` — RENAMED `voided_by_user` relation; `stampDocumentVoid` writes the staff user.

### cheques -> cheques
- `cheques.voided_at` — ADDED; `VoidCheque`/`VoidChequeOn` stamp it.
- `cheques.voided_by_user_id` — RENAMED `voided_by_user` relation; stamped for staff voids.

### companies -> companies
- `companies.address_city` — JSON `companies.settings.address_city` (read by `internal/reporting/document_pdf.go`, written by `applyDetails`).
- `companies.address_line1` — JSON `companies.settings.address_line1` (same).
- `companies.address_line2` — JSON `companies.settings.address_line2` (read by the PDF renderer; Laravel's own settings form does not write it either).
- `companies.address_postal_code` — JSON `companies.settings.address_postal_code` (read by the PDF renderer; no staff form in Laravel).
- `companies.auto_apply_customer_credits` — ADDED `companies.auto_apply_customer_credits`; `postDraftInvoiceInTx` auto-applies receipts when true.
- `companies.charity_registration_number` — CANADA (CRA charity registration).
- `companies.cnesst_rate_bp` — CANADA (CNESST).
- `companies.company_registration_number` — UK (company registry number; Laravel returns no label for US).
- `companies.costing_method` — RENAMED `inventory_costing_method` (`internal/web/inventory_settings.go`, `internal/ledger/inventory.go`).
- `companies.document_logo_path` — RENAMED `document_logo` protected file (`internal/companies/branding.go`).
- `companies.inbound_email_enabled` — PRESENT but excluded from backup: `inbound_email_enabled` (installation credential; `inbox_email_settings.go`).
- `companies.inbound_email_token` — PRESENT but excluded from backup: `inbound_email_token` (credential; `inbox_email_settings.go`).
- `companies.is_personal` — UNUSED in Laravel production paths: only `CreateCompany`'s default-false parameter and the delete-policy check use it, and no caller passes true; Go `internal/companies/personal.go` reports false and does not store the flag.
- `companies.legal_structure` — CANADA (CRA legal structure / charity).
- `companies.locale` — MISSING as stored data; the US-only UI is fixed to English (`internal/web/personal_settings.go` accepts only `en`).
- `companies.logo_path` — RENAMED `logo` protected file.
- `companies.payroll_admin_enabled_at` — PRESENT but excluded from backup (`payroll_admin_enabled_at`; `internal/admin/companies.go`).
- `companies.payroll_admin_enabled_by` — PRESENT but excluded from backup.
- `companies.payroll_business_number` — CANADA (CRA RP business number).
- `companies.payroll_cra_rep_id` — CANADA (CRA representative).
- `companies.payroll_dental_benefits_code` — CANADA (T4 dental code).
- `companies.payroll_federally_regulated` — CANADA (federal payroll rules).
- `companies.payroll_remittance_frequency` — CANADA (CRA remittance).
- `companies.payroll_rp_account` — CANADA (RP account).
- `companies.payroll_rq_file_number` — CANADA (Revenu Québec).
- `companies.payroll_rq_identification_number` — CANADA (Revenu Québec).
- `companies.qhsf_rate_bp` — CANADA (Québec health services fund).
- `companies.require_two_factor` — ADDED `companies.require_two_factor`; `authorizeStaffCompany` refuses owners/admins whose account has not completed native two-factor enrollment.
- `companies.stripe_account_id` — PRESENT but excluded from backup: `stripe_account_id` (`migrations/1795700700_stripe_connect.go`).
- `companies.stripe_connected_at` — PRESENT but excluded from backup.
- `companies.stripe_disconnected_at` — PRESENT but excluded from backup.
- `companies.warn_duplicate_bill_no` — ADDED `companies.warn_duplicate_bill_no`; `saveBill` calls `duplicateBillNoExists`.
- `companies.wsdrf_applicable` — CANADA (WSDRF).

### company_api_keys -> company_api_keys
- `company_api_keys.abilities` — PRESENT but excluded from backup (installation-local credential; `internal/apiv1/keys.go`).
- `company_api_keys.created_by_user_id` — PRESENT/excluded; renamed `created_by_user` in the collection.
- `company_api_keys.expires_at` — PRESENT/excluded.
- `company_api_keys.label` — PRESENT/excluded.
- `company_api_keys.last_four` — PRESENT/excluded (key fingerprint).
- `company_api_keys.last_used_at` — PRESENT/excluded.
- `company_api_keys.prefix` — PRESENT/excluded.
- `company_api_keys.revoked_at` — PRESENT/excluded.
- `company_api_keys.token_hash` — PRESENT/excluded.

### TABLE company_backups — REPLACED
Laravel's per-company export/restore queue rows are replaced by `ll_backup_operations` (`internal/backup/operations.go`): kind export/restore, state, archive, sha256, expiry, capability and the one durable `ll_jobs` lease. The old `status/file_path/disk/error_message/row_counts/app_version/schema_version/expires_at` columns have equivalents there or in the archive manifest.

### company_invitations -> company_invitations
- `company_invitations.accepted_at` — PRESENT/excluded: `accepted_at`.
- `company_invitations.code` — REPLACED by a hashed single-use token (`token_hash`; never stored plaintext).
- `company_invitations.email` — PRESENT/excluded.
- `company_invitations.expires_at` — PRESENT/excluded.
- `company_invitations.invited_by` — PRESENT/excluded.
- `company_invitations.role` — PRESENT/excluded.
- `company_invitations.sections` — PRESENT/excluded.

### TABLE company_restores — REPLACED
Restore requests are `ll_backup_operations` rows with `kind=restore`, plus the archive manifest and per-step results (`internal/backup/restore.go`). Laravel's `step_results/manifest_data/file_path/disk/sha256/status` are the operation's preview/archive columns or manifest JSON.

### contacts -> contacts
- `contacts.ap_balance_cents` — REPLACED by live open-bill aggregation (`internal/ledger/aging.go`, `documentOpenCents`); the vendor balance is never cached.
- `contacts.ar_balance_cents` — REPLACED by live open-invoice aggregation (same).
- `contacts.donor_type` — CANADA (donation receipts / CRA).
- `contacts.employee_id` — RENAMED `employee_payroll_profiles.employee_id` (the employer payroll reference moved to the profile).
- `contacts.portal_password` — REPLACED by the portal auth collections and `ll_portal_password_sessions` (`internal/auth/portal_password.go`).
- `contacts.preferred_delivery_method` — UNUSED in Laravel (only the migration and an unused fillable entry).
- `contacts.reminders_muted` — UNUSED in Laravel (only a cast entry on `Contact`).
- `contacts.track_t4a` — CANADA (T4A).

### credit_memos -> credit_memos
- `credit_memos.customer_message` — ADDED `customer_message`; `SaveCreditMemo` writes, `loadCreditMemoResultInTx` reads, `CreditMemosView.vue` edits.
- `credit_memos.voided_at` — ADDED; `VoidCreditMemo` stamps it.
- `credit_memos.voided_by_user_id` — RENAMED `voided_by_user`; stamped for staff voids.

### customer_receipts -> customer_receipts
- `customer_receipts.stripe_payment_intent_id` — PRESENT but excluded from backup (`migrations/1795700700_stripe_connect.go`; provider identity).
- `customer_receipts.voided_at` — ADDED; `VoidCustomerReceipt` stamps it.
- `customer_receipts.voided_by_user_id` — RENAMED `voided_by_user`; stamped for staff voids.

### deposits -> deposits
- `deposits.voided_at` — ADDED; `VoidDeposit` stamps it.
- `deposits.voided_by_user_id` — RENAMED `voided_by_user`.

### document_folders -> document_folders
- `document_folders.viewer_member_ids` — RENAMED `viewer_members` JSON (`internal/documents/folders.go` validates each member id).

### donations -> donations
- `donations.donation_receipt_id` — CANADA (official donation receipts).

### edit_locks -> edit_locks
- `edit_locks.acquired_at_ms` — PRESENT/excluded (live lease credential).
- `edit_locks.changed_at_ms` — PRESENT/excluded.
- `edit_locks.expires_at_ms` — PRESENT/excluded.
- `edit_locks.last_active_at_ms` — PRESENT/excluded.
- `edit_locks.lockable_id` — RENAMED `record_id`.
- `edit_locks.lockable_type` — RENAMED `resource`.
- `edit_locks.token` — PRESENT/excluded.
- `edit_locks.user_id` — RENAMED `holder`.
- `edit_locks.version` — PRESENT/excluded.

### employee_accrual_balances -> employee_accrual_balances
- `employee_accrual_balances.accrued_ytd_hours` — RENAMED `accrued_ytd_hundredths` (hundredths of an hour; `internal/ledger/payroll_accruals.go`).
- `employee_accrual_balances.balance_hours` — RENAMED `balance_hundredths`.
- `employee_accrual_balances.employee_payroll_profile_id` — RENAMED `profile`.
- `employee_accrual_balances.used_ytd_hours` — RENAMED `used_ytd_hundredths`.

### employee_payroll_profiles -> employee_payroll_profiles
- `employee_payroll_profiles.additional_tax_per_period_cents` — CANADA (TD1 additional withholding).
- `employee_payroll_profiles.annual_salary_cents` — RENAMED `rate_cents` with `pay_type=salary` (`internal/ledger/payroll.go`).
- `employee_payroll_profiles.approver_user_id` — RENAMED `approver` relation.
- `employee_payroll_profiles.authorized_annual_deductions_cents` — CANADA (CRA authorization).
- `employee_payroll_profiles.class_id` — ADDED `class` relation.
- `employee_payroll_profiles.cpp_exempt` — CANADA (CPP).
- `employee_payroll_profiles.cpt30_election_date` — CANADA (CPT30).
- `employee_payroll_profiles.default_hours_per_period` — CANADA payroll only in Laravel: its sole use is `CalculatePayRun::insurableHours` (EI). Not stored.
- `employee_payroll_profiles.dental_benefits_code` — CANADA (T4).
- `employee_payroll_profiles.ei_exempt` — CANADA (EI).
- `employee_payroll_profiles.hourly_rate_cents` — RENAMED `rate_cents` with `pay_type=hourly`.
- `employee_payroll_profiles.income_tax_exempt` — CANADA (tax exemption).
- `employee_payroll_profiles.indian_act_exempt` — CANADA (Indian Act exemption).
- `employee_payroll_profiles.location_id` — ADDED `location` relation.
- `employee_payroll_profiles.opening_cpp2_employee_cents` — CANADA (CPP2).
- `employee_payroll_profiles.opening_cpp_employee_cents` — CANADA (CPP).
- `employee_payroll_profiles.opening_ei_employee_cents` — CANADA (EI).
- `employee_payroll_profiles.opening_insurable_cents` — CANADA (EI insurable).
- `employee_payroll_profiles.opening_pensionable_cents` — CANADA (CPP pensionable).
- `employee_payroll_profiles.opening_qpip_employee_cents` — CANADA (QPIP).
- `employee_payroll_profiles.opening_qpip_insurable_cents` — CANADA (QPIP).
- `employee_payroll_profiles.opening_qpp2_employee_cents` — CANADA (QPP2).
- `employee_payroll_profiles.opening_qpp_employee_cents` — CANADA (QPP).
- `employee_payroll_profiles.pay_basis` — RENAMED `pay_type` (`salary|hourly|commission`).
- `employee_payroll_profiles.payroll_schedule_id` — ADDED `payroll_schedule` relation.
- `employee_payroll_profiles.province_of_employment` — CANADA (provincial payroll tax).
- `employee_payroll_profiles.qpip_exempt` — CANADA (QPIP).
- `employee_payroll_profiles.sin_encrypted` — RENAMED `tax_id_encrypted` (generic AES-GCM encrypted payroll tax id; `SaveEmployeePayrollProfile`).
- `employee_payroll_profiles.sin_last4` — REPLACED by the encrypted tax id presence flag (`has_tax_id`); no plaintext last four is stored.
- `employee_payroll_profiles.td1_federal_claim_cents` — CANADA (TD1).
- `employee_payroll_profiles.td1_federal_code` — CANADA (TD1).
- `employee_payroll_profiles.td1_provincial_claim_cents` — CANADA (TD1 provincial).
- `employee_payroll_profiles.td1_provincial_code` — CANADA (TD1 provincial).
- `employee_payroll_profiles.termination_date` — ADDED `termination_date`.
- `employee_payroll_profiles.vacation_balance_cents` — REPLACED by `employee_accrual_balances` (`policy code vacation`), not a profile column.
- `employee_payroll_profiles.vacation_policy` — REPLACED by `accrue_vacation` boolean (Laravel `Accrue` vs `PayEachCheque`).
- `employee_payroll_profiles.vacation_rate_bp` — RENAMED `vacation_rate_bps` (same basis points).
- `employee_payroll_profiles.wage_expense_account_id` — ADDED `wage_expense_account` relation; posting now groups each employee's regular wages to it.
- `employee_payroll_profiles.workers_comp_exempt` — CANADA (workers' compensation).
- `employee_payroll_profiles.workers_comp_rate_bp` — CANADA (workers' compensation).

### employee_recurring_items -> employee_recurring_items
All the Laravel columns live in `employee_recurring_items.data` (`PayrollRecurringItem` in `internal/ledger/payroll_recurring.go`) with the same key names where the rule is generic. Canada-only flags are skipped.
- `employee_recurring_items.add_to_bases_only` — JSON `data.add_to_bases_only`.
- `employee_recurring_items.add_to_net_pay_only` — JSON `data.add_to_net_pay_only`.
- `employee_recurring_items.amount_cents` — JSON `data.amount_cents`.
- `employee_recurring_items.annual_maximum_cents` — JSON `data.annual_maximum_cents`.
- `employee_recurring_items.calc_basis` — JSON `data.calc_basis`.
- `employee_recurring_items.calc_type` — JSON `data.calc_type`.
- `employee_recurring_items.cpp_qpp` — CANADA (CPP/QPP base flag).
- `employee_recurring_items.ei_insurable_earnings` — CANADA (EI).
- `employee_recurring_items.ei_insurable_hours` — CANADA (EI).
- `employee_recurring_items.employee_payroll_profile_id` — RENAMED `employee_recurring_items.profile`.
- `employee_recurring_items.expense_account_id` — JSON `data.expense_account_id` (remapped by the backup `payrollAmountRule`).
- `employee_recurring_items.liability_account_id` — JSON `data.liability_account_id` (same rule).
- `employee_recurring_items.line_order` — JSON array order in `data` (no separate key).
- `employee_recurring_items.name` — top-level `employee_recurring_items.name`.
- `employee_recurring_items.percent_bp` — JSON `data.percent_bp`.
- `employee_recurring_items.pre_tax_federal` — CANADA (federal tax base).
- `employee_recurring_items.pre_tax_provincial` — CANADA (provincial tax base).
- `employee_recurring_items.primary_earnings` — CANADA payroll engine flag.
- `employee_recurring_items.qpip` — CANADA (QPIP).
- `employee_recurring_items.reduces_taxable` — JSON `data.reduces_taxable` / `data.pre_tax`.
- `employee_recurring_items.stat_holiday_eligible` — CANADA (statutory holiday).
- `employee_recurring_items.stat_holiday_payout` — CANADA (statutory holiday).
- `employee_recurring_items.subtract_from_salary` — JSON `data.subtract_from_salary`.
- `employee_recurring_items.t4_box` — CANADA (T4 box).
- `employee_recurring_items.tax_as_bonus` — CANADA (bonus tax method).
- `employee_recurring_items.taxable_federal` — CANADA (federal taxability).
- `employee_recurring_items.taxable_provincial` — CANADA (provincial taxability).
- `employee_recurring_items.type` — JSON `data.type`.
- `employee_recurring_items.wcb_eligible` — CANADA (workers' compensation).

### employee_time_off_policies -> employee_time_off_policies
- `employee_time_off_policies.effective_date` — ADDED `effective_date`; written by `syncEmployeeTimeOffPolicies` from the profile assignment.
- `employee_time_off_policies.employee_payroll_profile_id` — RENAMED `profile`.
- `employee_time_off_policies.opening_balance_cents` — RENAMED `opening_balance_hundredths` when the policy unit is dollars (one amount column holds both units).
- `employee_time_off_policies.opening_balance_hours` — RENAMED `opening_balance_hundredths` when the policy unit is hours.
- `employee_time_off_policies.rate_override_bp` — RENAMED `rate_override_hundredths` for dollars/per-hour policies (written by `syncEmployeeTimeOffPolicies`).
- `employee_time_off_policies.rate_override_hours` — RENAMED `rate_override_hundredths` for hour policies.
- `employee_time_off_policies.time_off_policy_id` — RENAMED `policy` relation.

### TABLE invoice_payment_requests — ADDED
New collection `invoice_payment_requests` (migration 1795701950): public_id, company, invoice, label, request_type, percent, amount_cents, due_date, status (requested/cancelled), sort_order, deleted_at. Paid is derived at read time by `loadInvoicePaymentSchedule`; the collection is locked in the access manifest and backed up.

### TABLE invoice_reminder_logs — REPLACED
Laravel's unique `(invoice_id, reminder_tier_id)` reminder log is the Go `ll_outbox` dedupe key `invoice-reminder:{invoice}:{tier}` (`internal/maintenance/reminders.go`). `sent_at` is `ll_outbox.created/terminal_at`, `sent_to` is the contact email resolved at delivery. No second table.

### TABLE invoice_settings — JSON
Stored under `companies.settings.invoice_settings` (`internal/companies/invoice_settings.go` merges without dropping other keys; PDF/portal read the same document). Laravel columns map to keys:
- show_logo, show_company_info, show_tax_number, show_item_column, show_qty_column, show_tax_column, footer_message, email_from_address, email_from_name, email_default_message, email_cc_self, show_terms, show_sales_rep, show_customer_po, show_ship_date, show_ship_via, show_fob, show_tracking_no, show_memo, show_customer_message, show_service_date_column, show_account_column, show_unit_column, show_template, show_discount_column, show_markup_column, show_document_discount, show_payment_schedule, show_class_column, show_location_column, hide_zero_qty_lines, default_sales_account_id, payment_instructions, statement_columns, show_company_name, show_legal_name, show_company_address, show_company_phone, show_company_email, show_company_website — each is the same-named key of `companies.settings.invoice_settings`.
- `invoice_settings.company_id` — the owning `companies` record id (JSON lives on that row; `id` is PocketBase's opaque id).
- `invoice_settings.id` — no separate row; the JSON document is unique per company.
- `invoice_settings.created_at`/`updated_at` — `companies.created/updated`.

### invoices -> invoices
- `invoices.document_discount_cents` — ADDED; computed from the percentage (or fixed cents) in `SaveInvoice`, clamped to subtotal.
- `invoices.document_discount_pct` — ADDED; stored exactly as typed after range validation.
- `invoices.reminders_enabled` — ADDED (default true); reminder queries require it and the worklist Skip turns it off.
- `invoices.voided_at` — ADDED; `VoidInvoice` stamps it.
- `invoices.voided_by_user_id` — RENAMED `voided_by_user`; stamped for staff voids.

### items -> items
- `items.qty_on_hand_cached` — RENAMED `qty_on_hand` (`internal/ledger/inventory.go`; recomputed from stock movements).
- `items.unit_cost_cents_cached` — RENAMED `avg_cost_cents` (weighted-average/FIFO layer cost; `internal/ledger/inventory.go`).

### journal_entries -> journal_entries
- `journal_entries.source_id` — RENAMED `source_public_id` with `has_source_public_id` (`postSubledgerJournalWithSourceInTx`).
- `journal_entries.source_type` — RENAMED `source_kind` (validated against `posting_source_kinds`).

### journal_entry_template_lines -> journal_entry_template_lines
- `journal_entry_template_lines.journal_entry_template_id` — RENAMED `template`.
- `journal_entry_template_lines.tax_code_id` — ADDED `tax_code` relation; written/read by `internal/web/journal_templates.go`.

### TABLE legal_acceptances — PRESENT (exists-unbacked)
Created in Phase 1 (`legal_acceptances` collection) and enforced by `access.checkStaffLegal`; deliberately not tenant-backed up because it is staff identity state. Columns: user/document_key/version/accepted_at map to `user`, `document_key`, `version`, `accepted_at`.

### mcp_write_proposals -> mcp_write_proposals
Installation-local, excluded from backup.
- `company_api_key_id` — RENAMED `credential` (actor credential reference).
- `confirmed_journal_entry_id` — REPLACED by the proposal result (`result` JSON / confirmed_at).
- `expires_at` — PRESENT `expires_at`.
- `idempotency_key` — REPLACED by `token_hash` (one-use confirmation token) + `payload_hash`.
- `payload` — PRESENT `payload`.
- `preview` — PRESENT `preview`.
- `status` — DERIVED from `confirmed_at`/`expires_at`/`result` (no stored status).
- `tool` — RENAMED `action` inside the payload/result; the collection stores the proposal kind in `result`.
- `user_id` — RENAMED `actor` (staff user id).

### memorized_report_groups -> memorized_report_groups
- `memorized_report_groups.sort_order` — ADDED `sort_order`; new groups receive max+1 and lists order by it.

### memorized_reports -> memorized_reports
- `memorized_reports.memorized_report_group_id` — RENAMED `group`.
- `memorized_reports.sort_order` — ADDED `sort_order`; new reports receive max+1 and lists order by it.

### TABLE partners — CANADA
Used only by the T5013 partnership return (`Partner::share_bps`, CRA business number). US-only scope; not ported.

### pay_run_line_accruals -> pay_run_line_accruals
- `pay_run_line_accruals.calc_basis` — JSON `pay_run_items.accrual_takes[].calc_basis`.
- `pay_run_line_accruals.hours` — RENAMED `hours_hundredths` (hundredths of an hour).
- `pay_run_line_accruals.line_order` — JSON array order in `accrual_takes`.
- `pay_run_line_accruals.pay_run_line_id` — RENAMED `pay_run_item`.

### TABLE pay_run_line_contributions — JSON
Stored as `pay_run_items.recurring_contributions` (`PayrollRecurringAmount`): code, name, amount_cents, expense/liability account ids. Laravel's per-line contribution rows are replaced by this JSON array.

### TABLE pay_run_line_deductions — JSON
Stored as `pay_run_items.recurring_deductions`: code, name, amount_cents, reduces_taxable, liability account. Canada-only t4/cpp/ei/qpip boxes are not stored.

### TABLE pay_run_line_earnings — JSON
Stored as `pay_run_items.recurring_earnings` and `pay_run_items.manual_earnings`: code, name, amount_cents, hours, expense_account_id, source, multiplier. `is_override/is_pensionable/is_insurable/is_taxable` map to the generic `Taxable`/`PreTax`/`BasesOnly` flags; Canada-only T4/pension/insurable flags are skipped.

### TABLE pay_run_line_manual_earnings — JSON
Stored as `pay_run_items.manual_earnings` (`PayrollManualEarningInput`): code, name, calc_kind, hours, multiplier_bp, amount_cents, expense_account_id, source.

### TABLE pay_run_lines — RENAMED `pay_run_items`
Laravel's employee line table is the Go `pay_run_items` collection: pay_run_id→pay_run, contact_id→contact, gross/net/tax/employee deductions/employer contributions, hours, vacation pay/accrued, YTD fingerprint. The split earning/deduction/contribution child tables are the JSON arrays above.

### pay_runs -> pay_runs
- `pay_runs.period_end_date` — RENAMED `period_end`.
- `pay_runs.period_start_date` — RENAMED `period_start`.
- `pay_runs.run_no` — RENAMED `pay_run_no`.
- `pay_runs.total_deductions_cents` — RENAMED `employee_deductions_cents` (`CalculatePayRun` sums deductions).
- `pay_runs.total_employer_cost_cents` — REPLACED by `employer_contributions_cents` plus each item's `vacation_accrued_cents`; the projection is derived, not stored as a third total.
- `pay_runs.voided_by_user_id` — ADDED `voided_by_user`; `VoidPayRun` stamps it.

### payroll_cheques -> payroll_cheques
- `payroll_cheques.pay_run_line_id` — RENAMED `pay_run_item`.
- `payroll_cheques.posted_by_user_id` — ADDED `posted_by_user`; issuance writes the staff actor.
- `payroll_cheques.voided_by_user_id` — ADDED `voided_by_user`; `VoidPayrollCheque` stamps it.

### TABLE recurring_document_lines — PRESENT (exists-unbacked)
Created by migration 1795700126-related recurring schema; the columns live inside `recurring_documents.template.lines` JSON (`DocumentTemplateRule`) and the collection itself is the `recurring_document_lines` collection created for compatibility. The columns (account/item/description/quantity/price/discount/tax/dimensions/line_order) are the same-named keys of each `template.lines[]` object.

### recurring_documents -> recurring_documents
- `recurring_documents.bill_type` — JSON `template.bill_type` (`internal/web/recurring_documents.go`).
- `recurring_documents.contact_id` — JSON `template.contact_id`.
- `recurring_documents.document_type` — RENAMED top-level `document_kind` (select) and `template.document_type`.
- `recurring_documents.memo` — JSON `template.memo`.
- `recurring_documents.vendor_reference` — JSON `template.vendor_reference`.

### recurring_journal_entries -> recurring_journal_entries
- `recurring_journal_entries.memo` — JSON `template.memo` (`internal/web/recurring_journals.go`).

### TABLE recurring_journal_entry_lines — PRESENT (exists-unbacked)
Same as recurring document lines: the per-line columns are the same-named keys of `recurring_journal_entries.template.lines[]` (account, debit, credit, memo, class, location, fund, line_order). The collection exists for restore compatibility but templates own the JSON.

### report_email_schedules -> report_email_schedules
- `report_email_schedules.last_sent_at` — ADDED; `advanceReportEmailSchedule` stamps the run date.
- `report_email_schedules.memorized_report_group_id` — RENAMED `group` (the MemorizedReportGroup record id as text).
- `report_email_schedules.memorized_report_id` — RENAMED `report` (the MemorizedReport record id as text).

### TABLE report_group_account_maps — JSON
Combined-report account membership is `report_groups.settings.lines[].accounts[]` (`CombinedLine.Accounts`, company + account public id).

### TABLE report_group_companies — JSON
The constituent companies are the `report_groups.companies` multi-relation (native PocketBase relation, not a join table).

### TABLE report_group_lines — JSON
`report_groups.settings.lines[]` (`CombinedLine`): name, type, subtype, cash_flow_activity, accounts[]. The line order is array order.

### TABLE report_group_sections — JSON
`report_groups.settings.sections` (`map[bucket][]CombinedSection`): name, bucket, line indexes. Section order is array order.

### report_groups -> report_groups
Excluded from backup because it links companies.
- `report_groups.currency_code` — PRESENT `currency_code`.
- `report_groups.name` — PRESENT `name`.
- `report_groups.user_id` — RENAMED `user`.

### TABLE report_package_items — JSON
`report_packages.settings.items[]` (`packageReport`): report_key, label, query. Item order is array order.

### report_packages -> report_packages
- `report_packages.comparison_basis` — JSON `settings.comparison_basis`.
- `report_packages.end_notes` — JSON `settings.end_notes`.
- `report_packages.period_preset` — JSON `settings.period_preset`.
- `report_packages.preliminary_text` — JSON `settings.preliminary_text`.
- `report_packages.show_cover` — JSON `settings.show_cover`.
- `report_packages.show_logo` — JSON `settings.show_logo`.
- `report_packages.show_toc` — JSON `settings.show_toc`.
- `report_packages.subtitle` — JSON `settings.subtitle`.
- `report_packages.title` — JSON `settings.title`.

### report_sections -> report_sections
- `report_sections.group_key` — JSON `settings[].group_key` (read/validated by `internal/reporting/sections.go`).
- `report_sections.name` — JSON `settings[].name`.
- `report_sections.sort_order` — JSON array order of `settings[]` (no key).

### sales_orders -> sales_orders
- `sales_orders.customer_po` — ADDED `customer_po` (input/result/PDF/API).
- `sales_orders.fob` — ADDED `fob`.
- `sales_orders.ship_date` — ADDED `ship_date`.
- `sales_orders.ship_via` — ADDED `ship_via`.
- `sales_orders.tracking_no` — ADDED `tracking_no`.

### security_logs -> security_events
Installation-local, excluded from backup. All fields are present in `security_events` except `user_id`, which is the native `user` relation.
- `security_logs.attempted_email` — PRESENT `attempted_email`.
- `security_logs.event` — PRESENT `event`.
- `security_logs.ip_address` — PRESENT `ip_address`.
- `security_logs.metadata` — PRESENT `metadata` JSON.
- `security_logs.recorded_at` — PRESENT `recorded_at`.
- `security_logs.user_agent` — PRESENT `user_agent`.
- `security_logs.user_id` — RENAMED `user`.

### TABLE site_settings — PRESENT (exists-unbacked)
Native `site_settings` key/value collection created in Phase 1; installation-local and not backed up. Columns key/enabled/value map exactly.

### stock_adjustments -> stock_adjustments
- `stock_adjustments.voided_by_user_id` — ADDED `voided_by_user`; `VoidStockAdjustment` stamps it.

### stock_layers -> stock_layers
- `stock_layers.stock_movement_id` — REPLACED by the reverse `stock_movements.stock_layer` relation; a layer is created by its movement and does not point back separately.

### stock_movements -> stock_movements
- `stock_movements.consumed_layers` — REPLACED by one movement row per consumed layer, each with `stock_movements.stock_layer` (`recordStockMovement`); the FIFO consumption list is reconstructed by reading those rows.
- `stock_movements.journal_entry_id` — MISSING. The posting is reachable through the source document's journal entry, but the movement row does not store it.
- `stock_movements.notes` — MISSING on movements; notes live on `stock_adjustment_lines.notes` for adjustments.
- `stock_movements.source_line_id` — RENAMED `source_id` (the source row id; `source_kind` names the table).
- `stock_movements.source_type` — RENAMED `source_kind`.
- `stock_movements.total_cost_cents` — RENAMED `value_cents` (signed total cost).

### TABLE support_ticket_messages — PRESENT (exists-unbacked)
Installation-local support collection created in 1795701200; excluded from backup.

### support_tickets -> support_tickets
Installation-local, excluded from backup.
- `support_tickets.last_activity_at` — PRESENT.
- `support_tickets.status` — PRESENT (validated against the Go support status map).
- `support_tickets.subject` — PRESENT.
- `support_tickets.type` — PRESENT (validated against the Go support type map).
- `support_tickets.user_id` — RENAMED `user`.

### tax_agencies -> tax_agencies
- `tax_agencies.payable_account_id` — RENAMED `liability_account` (`internal/ledger/bill_taxes.go` reads it for the payable leg).

### tax_codes -> tax_codes
- `tax_codes.agency_id` — RENAMED `tax_agency`.
- `tax_codes.rate_basis_points` — RENAMED `rate` text percent (`5` = 500 bp; `parseTaxCodePercentRat`).

### TABLE tax_return_adjustments — JSON
Stored as `tax_returns.return_adjustments[]` (`internal/ledger/tax_filing.go`): kind, account_id, amount_cents, memo, line_order. Account references are remapped by `account_merge.go`.

### TABLE tax_return_lines — JSON
Stored as `tax_returns.return_line_snapshot[]` plus `excluded_journal_lines`: journal_line_id, journal_entry_id, bucket, amount_cents, entry_no, entry_date, source_type/source_id, doc_label, is_reversal, line_order. The snapshot is the filed return's frozen copy.

### tax_return_payments -> tax_return_payments
- `tax_return_payments.posted_by_user_id` — ADDED `posted_by_user`; posting writes the staff actor.
- `tax_return_payments.voided_by_user_id` — ADDED `voided_by_user`; `voidTaxPayment` stamps it.

### tax_returns -> tax_returns
- `tax_returns.adjustment_journal_entry_id` — JSON `return_reconciliation.adjustment_journal_entry_id` (written by `tax_filing.go`).
- `tax_returns.collected_cents` — JSON `return_line_snapshot[].amount_cents` where bucket=collected.
- `tax_returns.excluded_journal_line_ids` — PRESENT `excluded_journal_lines` JSON (renamed).
- `tax_returns.net_cents` — RENAMED `net_tax_cents`.
- `tax_returns.other_adjustments_cents` — JSON `return_reconciliation.other_adjustments_cents`.
- `tax_returns.paid_cents` — JSON `return_reconciliation.paid_cents` (sum of posted payments).
- `tax_returns.reconciliation` — RENAMED `return_reconciliation` JSON.
- `tax_returns.vat_boxes` — CANADA/UK (VAT boxes; the US return uses the snapshot buckets).
- `tax_returns.voided_by_user_id` — ADDED `voided_by_user`; `voidTaxReturnInTx` stamps it.

### time_off_policies -> time_off_policies
- `time_off_policies.annual_cap_hours` — RENAMED `annual_cap_hundredths` (hours, hundredths).
- `time_off_policies.carryover_max_hours` — RENAMED `carryover_max_hundredths`.
- `time_off_policies.rate_bp` — RENAMED `rate_hundredths` for dollar/per-hour policies.
- `time_off_policies.rate_hours` — RENAMED `rate_hundredths` for hour policies.

### time_off_requests -> time_off_requests
- `time_off_requests.time_off_policy_id` — RENAMED `policy`.

### transfers -> transfers
- `transfers.voided_at` — ADDED; `VoidTransfer` stamps it.
- `transfers.voided_by_user_id` — RENAMED `voided_by_user`.

### user_preferences -> user_preferences
Installation-local, excluded from backup.
- `user_preferences.pref_key` — PRESENT.
- `user_preferences.user_id` — RENAMED `user`.
- `user_preferences.value` — PRESENT JSON.

### users -> users
Staff identity, installation-local and excluded from backup.
- `users.calculator_mode` — PRESENT.
- `users.current_company_id` — RENAMED `current_company` relation.
- `users.disabled_at` — PRESENT.
- `users.disabled_by` — PRESENT.
- `users.disabled_reason` — PRESENT.
- `users.email` — PRESENT (native auth collection).
- `users.email_verified_at` — REPLACED by native `verified` plus auth verification.
- `users.escape_goes_back` — PRESENT.
- `users.locale` — REPLACED by the English-only fixed locale (`internal/access/me.go` returns `en`); no per-user column is stored.
- `users.name` — PRESENT.
- `users.password` — PRESENT (native auth).
- `users.show_daily_insights` — PRESENT.
- `users.site_admin` — PRESENT.
- `users.two_factor_confirmed_at` — REPLACED by native password+email-OTP MFA; `users.two_factor_enrolled_at` records the first completed OTP sign-in, which `companies.require_two_factor` checks. No TOTP enrollment fields.
- `users.two_factor_recovery_codes` — REPLACED by native MFA (no recovery codes; the emailed code is the second factor).
- `users.two_factor_secret` — REPLACED by native MFA.

## 2. Reverse blind spots (present in both, or Laravel rules with no Go counterpart)

Shared columns the Go side never reads or writes:
- `accounts.statutory_line` — UK statutory accounts only; stored for restore but never read or written by any Go route (`grep '"statutory_line"' internal` has no hit outside schema_fields).
- `accounts.statutory_label` — same (UK statutory caption).

Shared behavior where Laravel has a rule the Go side lacks:
- `AuditableObserver` emits `invoice.created/updated/deleted`, `bill.created/updated/deleted`, `credit_memo.*`, `customer_receipt.*`, `bill_payment.*`, `cheque.*`, `deposit.*`, `journal_entry.*`, `journal_line.*` and `contact/account.*` on every model save. Go writes post/void/repost/delete and account/contact/journal-entry create events, but `SaveInvoice`, `SaveBill`, `SaveCreditMemo`, `SaveCustomerReceipt` do not emit the `created`/`updated` rows while drafting. `internal/backup/audit_actions_test.go` lists the allowed actions; the missing ones are the draft-save events.
- `AccountObserver::updated` clears `accounts.report_section_id` when a re-typed account no longer matches its section. Go stores section membership in `report_sections.settings` and does not prune an account from that JSON when its type/subtype changes.
- `ReportGroupLineObserver::updated` clears `report_group_sections` when a combined line's type/subtype/cash-flow activity changes. Go keeps the combined line in `report_groups.settings` and does not prune it on a re-type.
- Laravel `EnforceTwoFactor` is now ported; the exemption list is lower roles, exactly Laravel's admin-or-above check.
- Laravel `NotifyNewDeviceLogin` records `login_from_new_device` and emails the user. Go records sign-in sessions and revocation but has no new-device security event/notification.
- Laravel `CalculatePayRun` tags every employee earning with the profile's `class_id` and `location_id`. Go stores both profile fields and their UI/API, but the pay-run posting path does not yet tag payroll journal lines with those dimensions.
- Laravel `CalculatePayRun` uses the profile's `wage_expense_account_id` for regular and default earnings. Go now groups regular wages to that account when set (posting change in `PostPayRun`), but manual/recurring earning defaults still fall back to the run's wages account unless the earning carries its own.
- Laravel `InvoicePoster` applies customer credits after every posting, gated by `auto_apply_customer_credits`; Go now does the same in `postDraftInvoiceInTx`.
- Laravel's bill form warns on a duplicate supplier reference; Go now returns `duplicate_bill_reference` until acknowledged.
- Laravel's `Contact` has no credit-limit enforcement (only a stored limit), so Go storing it without a rule is parity.

## 3. Laravel model/observer/cast/scope/accessor/event/listener/policy/middleware/request/enum/config inventory with no counterpart

Observers:
- `App\Observers\AccountObserver` — `creating` GIFI default is Canada-only (skip); `updated` report-section cleanup has no Go counterpart (above).
- `App\Observers\ReportGroupLineObserver` — section cleanup on re-type has no Go counterpart (above).
- `App\Observers\CompanyObserver` — Go `companies.Create`/`saveCompany` seeds chart, payment terms, payment methods, tax agency/codes and inventory defaults. The `updated` Isle-of-Man agency rename is UK-only and has no counterpart.
- `App\Observers\Audit\AuditableObserver` — see draft-save events above.

Casts/accessors with a rule:
- `MoneyCast`, `MoneyString` — Go uses exact `Cents` and `parseNonNegativeDecimal`/`MultiplyDecimal`; counterpart.
- `EncryptedValueState` / SIN cast — Canada payroll; the generic tax id is AES-GCM encrypted in Go (`internal/ledger/payroll.go`).
- `Company::isLockedFor`, `Invoice::recalculateTotals`, `Invoice::settledCents`, `Bill::recalculateTotals`, `Contact::recomputeArBalance`/`recomputeApBalance`, `PayRun::recalculateTotals` — Go counterparts exist in the ledger (live balances instead of cached contact balances).
- `Invoice::scopeOpenWithBalance`, `Bill::scopeOpenWithBalance` — Go inline open-balance SQL (`documentOpenCents`, aging).
- `Account::scopeUsableForSales/Purchases`, `Item::scopeOfferedForSales/Purchases` — Go tax/item selection filters (`usableSalesDefaultIDs`, `isPurchaseUsableTaxCode`).
- `DocumentFolder::scopePortalEligible` — Go `internal/documents/folders.go` viewer checks.
- `Contact::scopePortalEligible`/`EmployeePortalEligible` — Go portal link eligibility (`auth.IsPortalAccountEligible`).
- Any remaining scope in `app/Models` is a query helper; the SQL filters are reproduced inline by the corresponding Go list/detail handler.

Events/listeners:
- `App\Listeners\Security\SecurityLogListener` — Go `internal/auth/register.go` records login succeeded/failed, logout/revocation, password changed, OTP/MFA events in `security_events`.
- `App\Listeners\Security\NotifyNewDeviceLogin` — MISSING (no Go new-device event/email).
- Fortify events for TOTP enable/disable/recovery codes — replaced by native email OTP; no counterpart.

Policies:
- `CompanyPolicy` (view/update/add/remove/invite/cancel/delete, owner-only) — Go `requireCompanyTwoFactor` + `companySettingsAuthOptions` (owner) and member-route role checks cover it.
- `DocumentFolderPolicy` — Go `internal/documents/folders.go` checks ownership/viewer membership.
- `ReportGroupPolicy` — Go `internal/web/report_groups.go` checks `user` ownership and every constituent company.

Middleware:
- `EnforceTwoFactor` — ported (`companies.require_two_factor` + `authorizeStaffCompany` + `users.two_factor_enrolled_at`).
- `EnsureCompanyMembership`, `EnsureSectionAccess`, `EnsureSectionEnabled`, `EnsureLegalAcceptance`, `EnsureUserIsActive`, `CheckSiteMaintenance`, `EnsureSiteAdmin`, `EnsureSupportEnabled` — ported in `internal/access`.
- `RecordRequestStart`, `RejectEditLockedRecords`, `RequireTwoFactorConfirmation`, `SetCompanyUrlDefaults`, `SetLocale`, `SecurityHeaders`, `VerifyTurnstile`, `AuthenticateApiKey`, `EnsureApiAbility`, `BindMcpCompany`, `EnsurePortalAudience`, `ResolvePortalCompany`, `EnsureUserHasCompany` — ported in `internal/editlock`, `internal/web`, `internal/auth`, `internal/apiv1`, `internal/mcp`; `SetLocale` is fixed to English.

Form requests (52 under `app/Http/Requests/Api/V1`):
- `Store/Update` account, asset, asset-category, bill, bill-payment, cheque, contact, credit-memo, deposit, invoice, item, journal-entry, payment-method, payment-term, receipt, sales-order, stock-adjustment, tax-agency, tax-code, tax-return, tax-return-payment, transfer — every resource registered in `routes/api.php` has a corresponding `internal/apiv1` handler and the field allowlists/rules are reproduced there (golden field lists in `internal/apiv1/golden_test.go`). `StoreExpenseRequest` has no Laravel API route and no Go API route (expenses are staff-page only), so it is unused in both.
- `InvoiceLineRules`, `CreditMemoLineRules`, `ControlAccountLineRules` — Go `validateDocLinesInTx`/`validateCreditMemoLinesInTx`/`validateJournalLines`.
- `RefundInvoiceRequest`, `RefundCreditMemoRequest`, `FulfillSalesOrderRequest` — Go `RefundCustomerCredit` and `FulfillSalesOrder` inputs.
- Canada-only rules (SIN, TD1, provincial tax, QPIP) are not ported by scope.

Enum cases:
- Ported with a counterpart: AccountType/Subtype/NormalBalance, Invoice/Bill/CreditMemo/Receipt/Deposit/Cheque/Transfer/StockAdjustment/Asset/Estimate/PurchaseOrder/SalesOrder/Expense/TaxReturn/TaxReturnPayment/PayRun/PayrollCheque statuses, AuditAction, ApiAbility/ApiResource, InboxItemSource/Status, EditLockState, Section, SecurityEvent, TimeOffCategory/Unit/AccrualMethod/RequestStatus, PaymentRequestType/Status, RecurrenceFrequency/DayAnchor/EndType, RecurringAutomationMode/RecurringDocumentType, ReportStatement, TaxForm (US 1099 subset), OrganizationType (US subset), Industry, LegalStructure (stored but Canada), ContributionMethod, FundType, CashFlowActivity, InsightSource/Category, McpProposalStatus, MembershipStatus, SupportTicketStatus/Type.
- No counterpart (Canada/UK/retired): CcaClass, DentalBenefitsCode, GifiStatement, JurisdictionCapability, PayrollAccount, RemittanceAgency/Frequency/Status, RoeReason, SlipType, DonationReceiptStatus, GiftType, Country (US fixed), CalculatorMode's Laravel variants beyond standard/adding_machine, Passkey/PasskeyAuditEvent, and the Fortify two-factor event enums.

Config keys:
- Ported: `config/cheque.php` offsets, `config/brand.php`, `config/classification.php`, `config/inbox.php`, `config/insights.php`, `config/legal.php`, `config/mcp.php`, `config/security.php`, `config/support.php`, `config/turnstile.php`, `config/version.php`, `config/auth.php` step-up window, `config/edit_locks.php`.
- No counterpart: `config/payroll.php` Canadian statutory rates/provinces (EI/CPP/QPIP/QPP/workers' comp), `config/fortify.php` TOTP/recovery/passkey features (native email OTP replaces them), and framework/infrastructure configs (cache, session, queue, logging, database, livewire, filesystems, cors, trustedproxy) that PocketBase owns.

## 4. Implemented port work in this lane

- Invoice payment requests: collection, `SaveInvoicePaymentRequests`, `PaymentRequestScheduleStatus` derivation, staff detail + `PUT /invoices/{id}/payment-schedule` (invoice lease), Vue schedule editor, portal schedule, invoice PDF schedule behind `show_payment_schedule`.
- Automatic customer credits on invoice posting (`auto_apply_customer_credits`) with oldest-first receipts, refunds excluded, exact cents, remainder left as credit.
- `require_two_factor`: company switch/enforcement for owners/admins, native two-factor enrollment proof (first password+emailed-code sign-in), lower roles exempt; company settings form.
- Duplicate supplier reference warning (`warn_duplicate_bill_no`) with acknowledge flag and Vue confirm; tax overrides on bill lines (storage + posting + result).
- Document-level invoice discount percentage/cents: saved, clamped, posted to Sales Discounts, shown in Vue and PDF; `document_discount_cents` no longer reaches reporting from a missing column.
- `invoices.reminders_enabled`: default on, snooze writes it off, both scheduler and manual reminder paths require it.
- Sales order customer PO/shipping fields; credit memo customer message; journal template line tax code; memorized report/group sort order; report schedule last-sent date.
- Employee payroll profile class/location/pay schedule/wage expense account/termination date, with profile posting to the wage account; time-off assignment effective date and rate override.
- Void dates and staff actor on bills, cheques, credit memos, customer receipts, deposits, transfers, stock adjustments, tax returns, pay runs and payroll cheques; posted-by actor on payroll cheques and tax-return payments.

## 5. Tests added

- `internal/web/postingtest/leftovers_i_test.go`: payment schedule save/validation/rounding/derived status/cross-company/role/kill-switch, auto-apply credits on/off, invoice discount posting.
- `internal/web/postingtest/leftovers_ii_test.go`: two-factor company gate and exemptions, duplicate bill warning/acknowledge/off, void stamps (bill/invoice), sales order headers, credit memo message, payroll profile generic fields and time-off overrides, bill line tax override storage/posting.
- `internal/web/postingtest/document_print_test.go` `TestInvoicePDFPrintsPaymentSchedule`.
- `internal/web/postingtest/reference_and_template_test.go` `TestJournalTemplateLineTaxCode`.
- `internal/web/postingtest/saved_reports_test.go` `TestMemorizedReportOrderPersists`.
- `internal/web/postingtest/workspace_test.go` extended the existing reminder test with `reminders_enabled=false` after Skip.
- `internal/ledger/payroll_test.go` `TestPayRunPostsEmployeeWagesToProfileAccount`.
- `internal/web/postingtest/leftovers_ii_test.go` `TestCreditMemoCustomerMessageLength`.
- `migrations/migrations_test.go` field checks for every new collection/field and both migration order lists.

## 6. Not done / known limits

- Canada/UK-only fields and features listed above were deliberately not ported: GIFI/CCA, charity/donation receipts, T4/T4A/RL-1/EI/CPP/QPP/QPIP, CRA/Revenu Québec company identifiers, provincial/UK registration, VAT boxes, statutory UK accounts, partners/T5013, French and non-English locales, passkeys.
- `assets.source` (originating bill/cheque/journal line) is not stored; there is no asset prefill route.
- Stock movements do not store `journal_entry_id` or `notes`; `consumed_layers` is represented by multiple movement rows.
- Audit request metadata (`actor_ip`, `actor_user_agent`, `api_key_id`) is not in the Go audit envelope; security events carry it for authentication.
- Draft-save `created`/`updated` audit rows for the AuditableObserver models are absent (post/void/repost/delete rows exist).
- New-device login notification/event is absent.
- Payroll journal lines are not dimension-tagged with the employee's class/location, and a manual/recurring earning without its own expense account uses the run's wages account rather than the profile's.

## 7. Mutation results

Copied the worktree to
`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/mutant`
and broke one safeguard at a time there (never in this worktree). Each run was
against the real test binary; a compile failure was rejected and retried.

- M1 payment-request percentage range: `percent > 100` → `percent > 1000` → `TestInvoicePaymentRequestsMilestones` failed (percentage-range refusal returned 200).
- M2 payment-request over-total guard: `sum > total` → `sum > total*2` → `TestInvoicePaymentRequestsMilestones` failed (9001 accepted on a 9000 invoice).
- M15 derived milestone status: `running <= settled` → always false → `TestInvoicePaymentRequestsMilestones` failed (first milestone not Paid after the receipt).
- M3 automatic customer credits: company switch forced off → `TestAutoApplyCustomerCreditsOnInvoicePost` failed (amount paid 0, balance 9000).
- M4 company two-factor gate: condition forced false → `TestCompanyRequiresTwoFactorForPrivilegedStaff` failed (owner without MFA got 200).
- M5 duplicate bill warning: guard forced off → `TestDuplicateBillReferenceWarning` failed (second bill returned 201, not 409).
- M6 document discount: resolved cents forced to 0 → `TestInvoiceDocumentDiscountPostsToSalesDiscounts` failed (Sales Discounts debit 0).
- M7 invoice void stamp: `stampDocumentVoid` removed → `TestDocumentVoidStamps` failed (`voided_at`/`voided_by_user` empty).
- M8 reminder snooze: `reminders_enabled=false` changed to true → `TestReminderWorklistSendSnoozeAndOptOut` failed (`reminders_muted/enabled = true/true`).
- M9 bill-line tax override flag: always false → `TestBillLineTaxOverrideStoresAndPosts` failed (`HasTaxOverride:false`, override 12).
- M10 employee wage expense: profile account ignored → `TestPayRunPostsEmployeeWagesToProfileAccount` failed (default wages balance 200000, want 0).
- M11 time-off rate override: stored value changed from 350 to 3500 → `TestPayrollProfileGenericFields` failed (`RateOverride:35`, want 3.5).
- M12 sales-order shipping: `ship_via` not written → `TestSalesOrderAndCreditMemoHeaderFields` failed (`ShipVia` empty).
- M13 journal-template tax code: tax-code dimension removed → `TestJournalTemplateLineTaxCode` failed (`TaxCodeID:0`).
- M14 memorized report order: `sort_order` always 0 → `TestMemorizedReportOrderPersists` failed (second report returned 0).
- M16 milestone negative amount: `cents < 0` guard forced false → `TestInvoicePaymentRequestsMilestones` failed (the negative row reached storage and returned a schema 500 instead of the 400 milestone refusal).
- M17 milestone type: `percent|fixed` check forced false → `TestInvoicePaymentRequestsMilestones` failed (an unknown type was accepted as a fixed amount).
- M18 milestone due date: date parse removed → `TestInvoicePaymentRequestsMilestones` failed (`due_date:"soon"` reached storage instead of the 400 refusal).
- M19 invoice discount range: `pct > 100` → `pct > 1000` → `TestInvoicePaymentRequestsMilestones` failed (101% saved).
- M20 credit-memo message length: the 4000-rune check disabled → `TestCreditMemoCustomerMessageLength` failed (500 from the schema max instead of the 400 validation).
- M21 two-factor role exemption: `role >= admin` → all roles → `TestCompanyRequiresTwoFactorForPrivilegedStaff` failed (accountant refused).

## 8. Review corrections (at merge, 2026-11-29)

- The document discount was posted twice after the merge with lane G; G's posting, migrations and form fields stay and this lane's copies were removed (bill tax overrides, sales order header, credit memo message, duplicate bill warning). Where the text above names `reminders_enabled`, `duplicate_bill_reference` or migrations 1795701957/952/954 under their old names, that work was not merged.
- `reminders_enabled` was not merged: `reminders_muted` already carries Laravel's switch (inverted). A second flag that defaults to false would silently stop reminders for every invoice restored from an older backup.
- The two-factor refusal wrote its own response and returned nil, which callers read as success with no tenant. It is now a 403 error.
- The payment schedule form turned 50% into 5% and 100% into 1%, saved an unreadable fixed amount as $0, and sent no edit lease.
- `voided_by_user_id` was always 0 in responses (users have no public id); removed from the responses, still stored.
- The enrollment backfill stored its time in a format PocketBase date filters cannot compare.
- The new-device sign-in email is not missing: it was ported in lane D (`internal/maintenance/notification_parity_test.go`).
- Payroll class/location tags and the wage account on other earnings wait for lane J's payroll work.
