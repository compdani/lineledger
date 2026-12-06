# Parity fixes 2b — route gates, recurring documents, reconciliation statements

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-ac5bdf3c-51fccee5f58f80c4`
Base commit: `ffa45c366383baee6556010155a42c2f3a185616` (verified with `git log -1`).
Findings: `/Users/dani/.t3/worktrees/lineledger/t3-7de91c97-30880eccdf4ec7b9/migration/lane-notes/parity-check-2.md` (PA-14 for item 2, PA-11 for item 3).
Scope: the three items in the brief. Other workers own the bank register, accounts, cheques, assets, bill payments (check 2 fixes A), sales/receipts/deposits/items (check 1 fixes), payroll/reports (check 3 fixes) and audit rows (lane K); edits in those areas are limited to the route table and the two named lane notes below.

---

## 1. The gate table

### How the Go side was produced and why it is complete

The Go column is generated, not read off by hand:

1. `go test ./cmd/lineledger -run TestZZDumpRoutes` (a temporary test, removed before handback) constructs the real migrated PocketBase app, runs the production `OnServe` registration sequence from `cmd/lineledger/main.go:155-236`, then reflects the live `router.RouterGroup` children and prints `method`, concatenated `path` and the Go runtime name of every registered action. That dump contains **977 routes**: **923 application routes** (580 staff company routes, 21 portal, 27 site-admin, 169 API v1, 52 MCP/OAuth, 74 public/account-level) and **54 PocketBase-native routes**.
2. A second program (`go/ast` over every non-test file under `cmd/` and `internal/`) resolves each action's function/closures and follows local calls to the authorization helper. It prints the guard evidence used in the table. Where an option struct or a section is passed through a helper, the table's Go gate was checked against the helper body (`bankStatementRoute`, `authorizeRecurringDocumentTenant`, `authorizeCompany`, `authorizeMembership`, `registerDocumentPrintRoutes`, the report handlers, and the API v1 `resourceRouteInSection` scope map).
3. Completeness is by construction: the runtime router is the same object the server serves, so a package that mounts a route without appearing here is impossible; the static pass only adds the guard, never the route. The count breakdown above reconciles with the 977 reflected routes.

The Laravel column comes from `migration/parity-manifest.yaml` (`web.entries[].route`, `sections`, `audience`, `role_gate`, and `api.entries[].scope`) plus `app/Enums/Section.php::forRouteName`, `routes/web.php`'s `{company}` middleware group and the page-level `Gate::authorize` / `abort_unless` calls cited in the findings file. **Verdicts:** `same` = Go grants exactly the Laravel audience/section/role; `fixed` = this lane changed Go to match Laravel; `looser` / `stricter` = still different, with the reason below.

### Every registered route

The following tables include every application route the Go router registers. Staff company routes use `/api/lineledger/companies/{slug}` as the company prefix. PocketBase-native routes are listed at the end; they are framework routes, not application routes, and the collection rules behind them are the locked access manifest.

### Staff company routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| DELETE | `/api/lineledger/companies/{slug}` | staff; Settings; role Owner; setup+legal + 2FA step-up | companies.switch (member of the target company) | same |
| GET | `/api/lineledger/companies/{slug}/accounts` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/accounts` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/accounts/template` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | same |
| PUT | `/api/lineledger/companies/{slug}/accounts/{id}` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/accounts/{id}/actions/merge` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/accounts/{id}/register` | staff; Accounting; role member; setup+legal | accounts.* (Accounting) | looser (skipped — bank register lane) |
| GET | `/api/lineledger/companies/{slug}/api-keys` | staff; role Admin/Owner; setup+legal | api.v1 key management (no Laravel web page) (Admin + company membership; no Settings section) | same |
| POST | `/api/lineledger/companies/{slug}/api-keys` | staff; role Admin/Owner; setup+legal | api.v1 key management (no Laravel web page) (Admin + company membership; no Settings section) | same |
| DELETE | `/api/lineledger/companies/{slug}/api-keys/{id}` | staff; role Admin/Owner; setup+legal | api.v1 key management (no Laravel web page) (Admin + company membership; no Settings section) | same |
| GET | `/api/lineledger/companies/{slug}/asset-categories` | staff; Accounting; setup+legal | lists.asset-categories (Lists (Go uses Accounting)) | looser |
| POST | `/api/lineledger/companies/{slug}/asset-categories` | staff; Accounting; setup+legal | lists.asset-categories (Lists (Go uses Accounting)) | looser |
| GET | `/api/lineledger/companies/{slug}/assets` | staff; Accounting; role member; setup+legal | assets.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/assets` | staff; Accounting; role member; setup+legal | assets.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/assets/depreciation-drafts` | staff; Accounting; role member; setup+legal | assets.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/assets/{id}` | staff; Accounting; role member; setup+legal | assets.* (Accounting) | same |
| PUT | `/api/lineledger/companies/{slug}/assets/{id}` | staff; Accounting; role member; setup+legal + edit lease | assets.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/assets/{id}/actions/depreciate` | staff; Accounting; role member; setup+legal + edit lease | assets.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/assets/{id}/actions/dispose` | staff; Accounting; role member; setup+legal + edit lease | assets.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/attachments` | staff; parent document section (Documents for the repository); setup+legal | attachments.download + every document page (parent document section (Documents for the repository)) | same |
| POST | `/api/lineledger/companies/{slug}/attachments` | staff; parent document section (Documents for the repository); setup+legal | attachments.download + every document page (parent document section (Documents for the repository)) | same |
| DELETE | `/api/lineledger/companies/{slug}/attachments/{id}` | staff; parent document section (Documents for the repository); setup+legal | attachments.download + every document page (parent document section (Documents for the repository)) | same |
| GET | `/api/lineledger/companies/{slug}/attachments/{id}/download` | staff; parent document section (Documents for the repository); setup+legal | attachments.download + every document page (parent document section (Documents for the repository)) | same |
| GET | `/api/lineledger/companies/{slug}/backups` | staff; Settings; role member; setup+legal + 2FA step-up | settings.backup-and-export (Settings + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/backups` | staff; Settings; role member; setup+legal + 2FA step-up | settings.backup-and-export (Settings + Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/backups/{id}` | staff; Settings; role member; setup+legal + 2FA step-up | settings.backup-and-export (Settings + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/backups/{id}/download` | staff; Settings; role member; setup+legal + 2FA step-up | settings.backup-and-export (Settings + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/bank-reconciliations` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-reconciliations` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-reconciliations/statement-metadata` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-reconciliations/{id}` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-reconciliations/{id}/actions/{action}` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/bank-reconciliations/{id}/details` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-reconciliations/{id}/export/{format}` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/bank-reconciliations/{id}/marked-lines` | staff; Banking; setup+legal | banking.reconcile / banking.reconciliations.show (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-rules` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-rules` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-rules/from-statement-line` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-rules/options` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| DELETE | `/api/lineledger/companies/{slug}/bank-rules/{id}` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-rules/{id}` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/bank-rules/{id}` | staff; Banking; setup+legal | banking.rules (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-imports` | staff; Banking; setup+legal | banking.import (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-imports` | staff; Banking; setup+legal | banking.import (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}` | staff; Banking; setup+legal | banking.import (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/commit` | staff; Banking; setup+legal | banking.import (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/mapping` | staff; Banking; setup+legal | banking.import (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/matches` | staff; Banking; setup+legal | banking.import (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/matches` | staff; Banking; setup+legal | banking.import (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/matches/confirm` | staff; Banking; setup+legal | banking.import (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/original` | staff; Banking; setup+legal | banking.import (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-imports/{id}/unconfirmed-suggestions` | staff; Banking; setup+legal | banking.import (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-lines/actions/bulk-categorize` | staff; Banking; setup+legal | banking.review (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-lines/actions/bulk-excluded` | staff; Banking; setup+legal | banking.review (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-lines/{id}/actions/exclude` | staff; Banking; setup+legal | banking.review (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/bank-statement-lines/{id}/bill-suggestion` | staff; Banking; setup+legal | banking.review (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-lines/{id}/open-bills` | staff; Banking; setup+legal | banking.review (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-lines/{id}/record` | staff; Banking; setup+legal | banking.review (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-lines/{id}/split` | staff; Banking; setup+legal | banking.review (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-review` | staff; Banking; setup+legal | banking.review (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bank-statement-review/transfer-pairs` | staff; Banking; setup+legal | banking.review (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/bank-statement-review/transfer-pairs` | staff; Banking; setup+legal | banking.review (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/banking/last-account` | staff; Banking; setup+legal | banking.* (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/banking/last-account` | staff; Banking; setup+legal | banking.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/bill-payments` | staff; Vendors; role member; setup+legal | bill-payments.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/bill-payments` | staff; Vendors; role member; setup+legal + edit lease | bill-payments.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/bill-payments/batch` | staff; Vendors; role member; setup+legal | bill-payments.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bill-payments/options` | staff; Vendors; role member; setup+legal | bill-payments.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bill-payments/{id}` | staff; Vendors; role member; setup+legal | bill-payments.* (Vendors) | same |
| PUT | `/api/lineledger/companies/{slug}/bill-payments/{id}` | staff; Vendors; role member; setup+legal + edit lease | bill-payments.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/bill-payments/{id}/actions/{action}` | staff; Vendors; role member; setup+legal + edit lease | bill-payments.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bill-payments/{id}/print` | staff; Vendors; setup+legal | bill-payments.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bill-payments/{id}/print-cheque` | staff; Vendors; setup+legal | bill-payments.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bills` | staff; Vendors; role member; setup+legal | bills.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/bills` | staff; Vendors; role member; setup+legal | bills.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bills/duplicate` | staff; Vendors; role member; setup+legal | bills.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bills/options` | staff; Vendors; role member; setup+legal | bills.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bills/{id}` | staff; Vendors; role member; setup+legal | bills.* (Vendors) | same |
| PUT | `/api/lineledger/companies/{slug}/bills/{id}` | staff; Vendors; role member; setup+legal + edit lease | bills.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/bills/{id}/actions/{action}` | staff; Vendors; role member; setup+legal + edit lease | bills.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/bills/{id}/print` | staff; Vendors; setup+legal | bills.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/branding` | staff; Settings; role member; setup+legal + 2FA step-up | companies.edit (branding tab) (Settings; view any Settings; save Owner/Admin; step-up) | same |
| PUT | `/api/lineledger/companies/{slug}/branding` | staff; Settings; role Owner/Admin (company:update); setup+legal + 2FA step-up + edit lease | companies.edit (branding tab) (Settings; view any Settings; save Owner/Admin; step-up) | same |
| DELETE | `/api/lineledger/companies/{slug}/branding/logo/{kind}` | staff; Settings; role Owner/Admin (company:update); setup+legal + 2FA step-up + edit lease | companies.edit (branding tab) (Settings; view any Settings; save Owner/Admin; step-up) | same |
| GET | `/api/lineledger/companies/{slug}/branding/logo/{kind}` | staff; Settings; role member; setup+legal (setup optional) | companies.edit (branding tab) (Settings; view any Settings; save Owner/Admin; step-up) | same |
| POST | `/api/lineledger/companies/{slug}/branding/logo/{kind}` | staff; Settings; role Owner/Admin (company:update); setup+legal + 2FA step-up + edit lease | companies.edit (branding tab) (Settings; view any Settings; save Owner/Admin; step-up) | same |
| GET | `/api/lineledger/companies/{slug}/budgets` | staff; Reports; role member; setup+legal + edit lease | budgets.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/budgets` | staff; Reports; role member; setup+legal + edit lease | budgets.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/budgets/seed` | staff; Reports; role member; setup+legal | budgets.* (Reports) | same |
| DELETE | `/api/lineledger/companies/{slug}/budgets/{budget}` | staff; Reports; role member; setup+legal + edit lease | budgets.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/budgets/{budget}` | staff; Reports; role member; setup+legal + edit lease | budgets.* (Reports) | same |
| PUT | `/api/lineledger/companies/{slug}/budgets/{budget}` | staff; Reports; role member; setup+legal + edit lease | budgets.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/budgets/{budget}/duplicate` | staff; Reports; role member; setup+legal | budgets.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/cheques` | staff; Banking; role member; setup+legal | cheques.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/cheques` | staff; Banking; role member; setup+legal | cheques.* (Banking) | same |
| DELETE | `/api/lineledger/companies/{slug}/cheques/{id}` | staff; Banking; role member; setup+legal + edit lease | cheques.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/cheques/{id}` | staff; Banking; role member; setup+legal | cheques.* (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/cheques/{id}` | staff; Banking; role member; setup+legal + edit lease | cheques.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/cheques/{id}/actions/{action}` | staff; Banking; role member; setup+legal + edit lease | cheques.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/cheques/{id}/print` | staff; Banking; setup+legal | cheques.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/contacts` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| POST | `/api/lineledger/companies/{slug}/contacts` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| GET | `/api/lineledger/companies/{slug}/contacts/{id}` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| PUT | `/api/lineledger/companies/{slug}/contacts/{id}` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| POST | `/api/lineledger/companies/{slug}/contacts/{id}/actions/merge` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| DELETE | `/api/lineledger/companies/{slug}/contacts/{id}/portal` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| GET | `/api/lineledger/companies/{slug}/contacts/{id}/portal` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| POST | `/api/lineledger/companies/{slug}/contacts/{id}/portal/invite` | staff; Customers OR Vendors OR Employees; writes need the role sections; setup+legal | customers.index / vendors.index / employees.index (Customers, Vendors or Employees; writes need the role sections) | same |
| GET | `/api/lineledger/companies/{slug}/credit-memos` | staff; Customers; role member; setup+legal | credit-memos.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/credit-memos` | staff; Customers; role member; setup+legal + edit lease | credit-memos.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/credit-memos/options` | staff; Customers; role member; setup+legal | credit-memos.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/credit-memos/{id}` | staff; Customers; role member; setup+legal + edit lease | credit-memos.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/credit-memos/{id}` | staff; Customers; role member; setup+legal | credit-memos.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/credit-memos/{id}` | staff; Customers; role member; setup+legal + edit lease | credit-memos.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/credit-memos/{id}/actions/{action}` | staff; Customers; role member; setup+legal + edit lease | credit-memos.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/credit-memos/{id}/print` | staff; Customers; setup+legal | credit-memos.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/currencies` | staff; Settings; role member; setup+legal | settings.currencies (Settings) | same |
| POST | `/api/lineledger/companies/{slug}/currencies` | staff; Settings; role member; setup+legal | settings.currencies (Settings) | same |
| POST | `/api/lineledger/companies/{slug}/currencies/rates` | staff; Settings; role member; setup+legal | settings.currencies (Settings) | same |
| POST | `/api/lineledger/companies/{slug}/currencies/revaluations` | staff; Settings; role member; setup+legal | settings.currencies (Settings) | same |
| POST | `/api/lineledger/companies/{slug}/currencies/{id}/deactivate` | staff; Settings; role member; setup+legal | settings.currencies (Settings) | same |
| GET | `/api/lineledger/companies/{slug}/customer-receipts` | staff; Customers; role member; setup+legal | receipts.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/customer-receipts` | staff; Customers; role member; setup+legal + edit lease | receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customer-receipts/options` | staff; Customers; role member; setup+legal | receipts.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/customer-receipts/{id}` | staff; Customers; role member; setup+legal + edit lease | receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customer-receipts/{id}` | staff; Customers; role member; setup+legal | receipts.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/customer-receipts/{id}` | staff; Customers; role member; setup+legal + edit lease | receipts.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/customer-receipts/{id}/actions/{action}` | staff; Customers; role member; setup+legal + edit lease | receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customer-receipts/{id}/print` | staff; Customers; setup+legal | receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customers/{id}/statement` | staff; Customers; setup+legal | customers.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customers/{id}/statement/download` | staff; Customers; setup+legal | customers.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/customers/{id}/statement/email` | staff; Customers; setup+legal | customers.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/customers/{id}/statement/print` | staff; Customers; setup+legal | customers.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/dashboard` | staff; ungated; setup+legal | dashboard (ungated staff) | same |
| POST | `/api/lineledger/companies/{slug}/dashboard/actions/dismiss-import-banner` | staff; ungated; setup+legal | dashboard (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/deposits` | staff; Banking; role member; setup+legal | deposits.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/deposits` | staff; Banking; role member; setup+legal | deposits.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/deposits/undeposited-sales-receipts` | staff; Banking; role member; setup+legal | deposits.* (Banking) | same |
| DELETE | `/api/lineledger/companies/{slug}/deposits/{id}` | staff; Banking; role member; setup+legal + edit lease | deposits.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/deposits/{id}` | staff; Banking; role member; setup+legal | deposits.* (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/deposits/{id}` | staff; Banking; role member; setup+legal + edit lease | deposits.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/deposits/{id}/actions/{action}` | staff; Banking; role member; setup+legal + edit lease | deposits.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/documents` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| GET | `/api/lineledger/companies/{slug}/documents/attached` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| PUT | `/api/lineledger/companies/{slug}/documents/attachments/{id}` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| POST | `/api/lineledger/companies/{slug}/documents/folders` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| DELETE | `/api/lineledger/companies/{slug}/documents/folders/{id}` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| GET | `/api/lineledger/companies/{slug}/documents/folders/{id}` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| PUT | `/api/lineledger/companies/{slug}/documents/folders/{id}` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| PUT | `/api/lineledger/companies/{slug}/documents/folders/{id}/files/{attachmentId}` | staff; Documents; role member; setup+legal | documents.* (Documents) | same |
| GET | `/api/lineledger/companies/{slug}/donations` | staff; Fundraising; role member; setup+legal | donations.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/donations` | staff; Fundraising; role member; setup+legal | donations.* (Fundraising) | same |
| GET | `/api/lineledger/companies/{slug}/donations/options` | staff; Fundraising; role member; setup+legal | donations.* (Fundraising) | same |
| GET | `/api/lineledger/companies/{slug}/donations/{id}` | staff; Fundraising; role member; setup+legal | donations.* (Fundraising) | same |
| PUT | `/api/lineledger/companies/{slug}/donations/{id}` | staff; Fundraising; role member; setup+legal + edit lease | donations.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/donations/{id}/actions/post` | staff; Fundraising; role member; setup+legal + edit lease | donations.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/donations/{id}/actions/void` | staff; Fundraising; role member; setup+legal + edit lease | donations.* (Fundraising) | same |
| GET | `/api/lineledger/companies/{slug}/estimates` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/estimates` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/estimates/{id}` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/estimates/{id}` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/estimates/{id}` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/estimates/{id}/actions/{action}` | staff; Customers; role member; setup+legal | estimates.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/estimates/{id}/print` | staff; Customers; setup+legal | estimates.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/expenses` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/expenses` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/expenses/options` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| DELETE | `/api/lineledger/companies/{slug}/expenses/{id}` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/expenses/{id}` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| PUT | `/api/lineledger/companies/{slug}/expenses/{id}` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/expenses/{id}/actions/post` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/expenses/{id}/actions/void` | staff; Vendors; role member; setup+legal | expenses.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/features` | staff; ungated; setup+legal | companies.edit (modules) (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/form-styles` | staff; Lists; role member; setup+legal | lists.form-styles (Lists) | same |
| POST | `/api/lineledger/companies/{slug}/form-styles` | staff; Lists; role member; setup+legal | lists.form-styles (Lists) | same |
| PUT | `/api/lineledger/companies/{slug}/form-styles/{id}` | staff; Lists; role member; setup+legal + edit lease | lists.form-styles (Lists) | same |
| GET | `/api/lineledger/companies/{slug}/grants` | staff; Fundraising; role member; setup+legal | grants.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/grants` | staff; Fundraising; role member; setup+legal | grants.* (Fundraising) | same |
| GET | `/api/lineledger/companies/{slug}/grants/options` | staff; Fundraising; role member; setup+legal | grants.* (Fundraising) | same |
| GET | `/api/lineledger/companies/{slug}/grants/{id}` | staff; Fundraising; role member; setup+legal | grants.* (Fundraising) | same |
| PUT | `/api/lineledger/companies/{slug}/grants/{id}` | staff; Fundraising; role member; setup+legal + edit lease | grants.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/grants/{id}/actions/post` | staff; Fundraising; role member; setup+legal + edit lease | grants.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/grants/{id}/actions/recognize` | staff; Fundraising; role member; setup+legal + edit lease | grants.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/grants/{id}/actions/void` | staff; Fundraising; role member; setup+legal + edit lease | grants.* (Fundraising) | same |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/backfill-control-contacts` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/chart/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/control-accounts` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| PUT | `/api/lineledger/companies/{slug}/import-from-quickbooks/control-accounts` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/customers/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/fixed-assets/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/fixed_assets/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/general-ledger/jobs` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/general-ledger/jobs/{id}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/general-ledger/jobs/{id}/cancel` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/general-ledger/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/inventory-opening/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/inventory_opening_balance/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/items/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/open-bills/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/open-invoices/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/open_bills/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/open_invoices/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/run` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/abandon` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/finalize` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/rollback` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| PATCH | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/setup` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/skip` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/run/step` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/templates/{step}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/trial-balance/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/uploads` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/uploads` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/import-from-quickbooks/uploads/{id}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| POST | `/api/lineledger/companies/{slug}/import-from-quickbooks/vendors/{mode}` | staff; Settings; role member; setup+legal (setup optional) | migration.* (Settings) | differs — see mismatches |
| GET | `/api/lineledger/companies/{slug}/inbox` | staff; Inbox; role member; setup+legal | inbox.* (Inbox) | same |
| POST | `/api/lineledger/companies/{slug}/inbox` | staff; Inbox; role member; setup+legal | inbox.* (Inbox) | same |
| GET | `/api/lineledger/companies/{slug}/inbox/{id}` | staff; Inbox; role member; setup+legal | inbox.* (Inbox) | same |
| POST | `/api/lineledger/companies/{slug}/inbox/{id}/dismiss` | staff; Inbox; role member; setup+legal | inbox.* (Inbox) | same |
| POST | `/api/lineledger/companies/{slug}/inbox/{id}/promote` | staff; Inbox; role member; setup+legal | inbox.* (Inbox) | same |
| GET | `/api/lineledger/companies/{slug}/insights` | staff; ungated; setup+legal | insights.index (ungated staff) | same |
| PUT | `/api/lineledger/companies/{slug}/insights/ai-narration` | staff; ungated; setup+legal | insights.index (ungated staff) | same |
| PUT | `/api/lineledger/companies/{slug}/insights/preference` | staff; ungated; setup+legal | insights.index (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/insights/today` | staff; ungated; setup+legal | insights.index (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/inventory/items/{id}` | staff; Inventory; setup+legal | inventory.* (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/inventory/items/{id}/export/{format}` | staff; Inventory; setup+legal | inventory.* (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/inventory/items/{id}/stock-history` | staff; Inventory; setup+legal | inventory.* (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/inventory/items/{id}/stock-history/export/{format}` | staff; Inventory; setup+legal | inventory.* (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/invitations` | staff; Settings; role member; setup+legal + 2FA step-up | companies.edit (invitations tab) (Settings; list any Settings; create/cancel Owner/Admin; step-up) | same |
| POST | `/api/lineledger/companies/{slug}/invitations` | staff; Settings; role Owner/Admin (invitation:create); setup+legal + 2FA step-up + edit lease | companies.edit (invitations tab) (Settings; list any Settings; create/cancel Owner/Admin; step-up) | same |
| DELETE | `/api/lineledger/companies/{slug}/invitations/{id}` | staff; Settings; role Owner/Admin (invitation:cancel); setup+legal + 2FA step-up + edit lease | companies.edit (invitations tab) (Settings; list any Settings; create/cancel Owner/Admin; step-up) | same |
| POST | `/api/lineledger/companies/{slug}/invitations/{id}/resend` | staff; Settings; role Owner/Admin (invitation:create); setup+legal + 2FA step-up + edit lease | companies.edit (invitations tab) (Settings; list any Settings; create/cancel Owner/Admin; step-up) | same |
| GET | `/api/lineledger/companies/{slug}/invoice-settings` | staff; Settings; role member; setup+legal | settings.invoices (Settings; save Owner/Admin) | same |
| PUT | `/api/lineledger/companies/{slug}/invoice-settings` | staff; Settings; role member; setup+legal | settings.invoices (Settings; save Owner/Admin) | same |
| GET | `/api/lineledger/companies/{slug}/invoice-templates` | staff; Customers; role member; setup+legal | invoice-templates.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/invoice-templates` | staff; Customers; role member; setup+legal | invoice-templates.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/invoice-templates/{id}` | staff; Customers; role member; setup+legal + edit lease | invoice-templates.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/invoice-templates/{id}` | staff; Customers; role member; setup+legal | invoice-templates.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/invoice-templates/{id}` | staff; Customers; role member; setup+legal + edit lease | invoice-templates.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/invoices` | staff; Customers; role member; setup+legal | invoices.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/invoices` | staff; Customers; role member; setup+legal | invoices.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/invoices/options` | staff; Customers; role member; setup+legal | invoices.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/invoices/{id}` | staff; Customers; role member; setup+legal | invoices.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/invoices/{id}` | staff; Customers; role member; setup+legal + edit lease | invoices.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/invoices/{id}/actions/send-portal` | staff; Customers; setup+legal | invoices.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/invoices/{id}/actions/{action}` | staff; Customers; role member; setup+legal + edit lease | invoices.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/invoices/{id}/payment-schedule` | staff; Customers; role member; setup+legal + edit lease | invoices.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/invoices/{id}/print` | staff; Customers; setup+legal | invoices.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/item-categories` | staff; Inventory; setup+legal | lists.item-categories (Lists (Go uses Inventory)) | looser |
| POST | `/api/lineledger/companies/{slug}/item-categories` | staff; Inventory; setup+legal | lists.item-categories (Lists (Go uses Inventory)) | looser |
| GET | `/api/lineledger/companies/{slug}/items` | staff; Inventory; setup+legal | lists.items (Lists (Go uses Inventory)) | looser |
| POST | `/api/lineledger/companies/{slug}/items` | staff; Inventory; setup+legal | lists.items (Lists (Go uses Inventory)) | looser |
| GET | `/api/lineledger/companies/{slug}/items/{id}` | staff; Inventory; setup+legal | lists.items (Lists (Go uses Inventory)) | looser |
| PUT | `/api/lineledger/companies/{slug}/items/{id}` | staff; Inventory; setup+legal | lists.items (Lists (Go uses Inventory)) | looser |
| GET | `/api/lineledger/companies/{slug}/journal-entries` | staff; Accounting; role member; setup+legal | journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/journal-entries` | staff; Accounting; role member; setup+legal | journal.* (Accounting) | same |
| DELETE | `/api/lineledger/companies/{slug}/journal-entries/{id}` | staff; Accounting; role member; setup+legal + edit lease | journal.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/journal-entries/{id}` | staff; Accounting; role member; setup+legal | journal.* (Accounting) | same |
| PATCH | `/api/lineledger/companies/{slug}/journal-entries/{id}` | staff; Accounting; role member; setup+legal | journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/journal-entries/{id}/actions/{action}` | staff; Accounting; role member; setup+legal | journal.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/journal-entry-templates` | staff; Accounting; role member; setup+legal | journal-entry-templates.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/journal-entry-templates` | staff; Accounting; role member; setup+legal + edit lease | journal-entry-templates.* (Accounting) | same |
| DELETE | `/api/lineledger/companies/{slug}/journal-entry-templates/{id}` | staff; Accounting; role member; setup+legal + edit lease | journal-entry-templates.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/journal-entry-templates/{id}` | staff; Accounting; role member; setup+legal | journal-entry-templates.* (Accounting) | same |
| PUT | `/api/lineledger/companies/{slug}/journal-entry-templates/{id}` | staff; Accounting; role member; setup+legal + edit lease | journal-entry-templates.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/journal-entry-templates/{id}/journal-drafts` | staff; Accounting; role member; setup+legal | journal-entry-templates.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/ledger/trial-balance` | staff; Reports; setup+legal | reports.trial-balance (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/members` | staff; Settings; role member; setup+legal + 2FA step-up | companies.edit (members tab) (Settings; view any Settings; member writes Owner; step-up) | same |
| DELETE | `/api/lineledger/companies/{slug}/members/{userId}` | staff; Settings; role Owner (member:remove); setup+legal + 2FA step-up + edit lease | companies.edit (members tab) (Settings; view any Settings; member writes Owner; step-up) | same |
| PUT | `/api/lineledger/companies/{slug}/members/{userId}` | staff; Settings; role Owner (member:update); setup+legal + 2FA step-up + edit lease | companies.edit (members tab) (Settings; view any Settings; member writes Owner; step-up) | same |
| GET | `/api/lineledger/companies/{slug}/membership-levels` | staff; Lists; setup+legal | lists.membership-levels (Lists) | same |
| POST | `/api/lineledger/companies/{slug}/membership-levels` | staff; Lists; setup+legal | lists.membership-levels (Lists) | same |
| GET | `/api/lineledger/companies/{slug}/membership-levels/options` | staff; Lists; setup+legal | lists.membership-levels (Lists) | same |
| GET | `/api/lineledger/companies/{slug}/membership-levels/{id}` | staff; Lists; setup+legal | lists.membership-levels (Lists) | same |
| PUT | `/api/lineledger/companies/{slug}/membership-levels/{id}` | staff; Lists; setup+legal | lists.membership-levels (Lists) | same |
| GET | `/api/lineledger/companies/{slug}/membership-members` | staff; Customers; setup+legal | members.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/membership-members` | staff; Customers; setup+legal | members.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/membership-members/options` | staff; Customers; setup+legal | members.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/membership-members/{id}` | staff; Customers; setup+legal | members.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/membership-members/{id}` | staff; Customers; setup+legal | members.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/membership-members/{id}/actions/bill-dues` | staff; Customers; setup+legal | members.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/membership-members/{id}/actions/renew` | staff; Customers; setup+legal | members.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/navigation` | staff; ungated; setup+legal | navigation.edit (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/cheques` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/cheques` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/deposits` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/deposits` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/import/{step}/{mode}` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/payables` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/payables` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/receivables` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/receivables` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/templates/{step}` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/opening-balances/trial-balance` | staff; Accounting / Settings; role Owner; setup+legal | opening-balances.* (Accounting + Owner) | same |
| POST | `/api/lineledger/companies/{slug}/opening-balances/trial-balance` | staff; Accounting / Settings; role Owner; setup+legal + edit lease | opening-balances.* (Accounting + Owner) | same |
| GET | `/api/lineledger/companies/{slug}/other-names` | staff; Lists; setup+legal | lists.other-names (Lists (Go previously also Settings)) | fixed |
| POST | `/api/lineledger/companies/{slug}/other-names` | staff; Lists; setup+legal | lists.other-names (Lists (Go previously also Settings)) | fixed |
| PUT | `/api/lineledger/companies/{slug}/other-names/{id}` | staff; Lists; setup+legal | lists.other-names (Lists (Go previously also Settings)) | fixed |
| POST | `/api/lineledger/companies/{slug}/other-names/{id}/actions/convert` | staff; Lists; setup+legal | lists.other-names (Lists (Go previously also Settings)) | fixed |
| GET | `/api/lineledger/companies/{slug}/pay-runs/lines/{id}/stub` | staff; Payroll; role member; setup+legal | pay-runs.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll-cheques/{id}/print` | staff; Payroll; role member; setup+legal | payroll-cheques.print (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll-settings` | staff; Settings; role member; setup+legal | settings.payroll (Settings) | same |
| PUT | `/api/lineledger/companies/{slug}/payroll-settings` | staff; Settings; role member; setup+legal | settings.payroll (Settings) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/cheques` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/cheques/{id}/actions/void` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/employees/{id}/portal-invite` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/pay-run-earning-types` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/pay-runs` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/pay-runs` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/pay-runs/{id}` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/pay-runs/{id}/actions/{action}` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/profile-options` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/profiles` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/profiles` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/profiles/{contact}` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/profiles/{id}/recurring-items` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| PUT | `/api/lineledger/companies/{slug}/payroll/profiles/{id}/recurring-items` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/reports/register` | staff; Payroll; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/reports/register/export/{format}` | staff; Payroll; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/schedules` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/schedules` | staff; Payroll; role member; setup+legal + edit lease | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/schedules/{id}/next-period` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-entries` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-entries` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-entries/bill` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-entries/status` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-entries/{id}/history` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-entry-options` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-entry-pay-codes` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-off-policies` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-off-policies` | staff; Payroll; role member; setup+legal + edit lease | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-off-requests` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-off-requests` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| GET | `/api/lineledger/companies/{slug}/payroll/time-off-requests/projection` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/payroll/time-off-requests/{id}/actions/{action}` | staff; Payroll; role member; setup+legal | payroll.* (Payroll) | same |
| POST | `/api/lineledger/companies/{slug}/period-override` | staff; ungated; setup+legal | closed-period override action (any staff form; block mode Owner/Admin password) | same |
| GET | `/api/lineledger/companies/{slug}/protected-files/{collection}/{id}` | staff; parent document section; setup optional | attachments.download (parent document section) | same |
| GET | `/api/lineledger/companies/{slug}/purchase-orders` | staff; Vendors; role member; setup+legal | purchase-orders.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/purchase-orders` | staff; Vendors; role member; setup+legal | purchase-orders.* (Vendors) | same |
| DELETE | `/api/lineledger/companies/{slug}/purchase-orders/{id}` | staff; Vendors; role member; setup+legal + edit lease | purchase-orders.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/purchase-orders/{id}` | staff; Vendors; role member; setup+legal | purchase-orders.* (Vendors) | same |
| PUT | `/api/lineledger/companies/{slug}/purchase-orders/{id}` | staff; Vendors; role member; setup+legal + edit lease | purchase-orders.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/purchase-orders/{id}/actions/{action}` | staff; Vendors; role member; setup+legal + edit lease | purchase-orders.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/purchase-orders/{id}/print` | staff; Vendors; setup+legal | purchase-orders.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/receipts/{id}/print` | staff; Customers; setup+legal | receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/recurring-documents` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| GET | `/api/lineledger/companies/{slug}/recurring-documents/options` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| GET | `/api/lineledger/companies/{slug}/recurring-documents/{kind}` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| POST | `/api/lineledger/companies/{slug}/recurring-documents/{kind}` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| DELETE | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| GET | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| PUT | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| POST | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}/generate` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| GET | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}/generated` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| POST | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}/pause` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| POST | `/api/lineledger/companies/{slug}/recurring-documents/{kind}/{id}/resume` | staff; Customers OR Vendors; both sections enabled; setup+legal | recurring.* (Customers OR Vendors; both enabled; save/generate either kind) | fixed |
| GET | `/api/lineledger/companies/{slug}/recurring-journal-entries` | staff; Accounting; role member; setup+legal | recurring-journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/recurring-journal-entries` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| DELETE | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}` | staff; Accounting; role member; setup+legal | recurring-journal.* (Accounting) | same |
| PUT | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}/generate` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}/generated` | staff; Accounting; role member; setup+legal | recurring-journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}/pause` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| POST | `/api/lineledger/companies/{slug}/recurring-journal-entries/{id}/resume` | staff; Accounting; role member; setup+legal + edit lease | recurring-journal.* (Accounting) | same |
| GET | `/api/lineledger/companies/{slug}/reference-lists/{kind}` | staff; Lists; setup+legal | lists.* (Lists) | same |
| POST | `/api/lineledger/companies/{slug}/reference-lists/{kind}` | staff; Lists; setup+legal | lists.* (Lists) | same |
| DELETE | `/api/lineledger/companies/{slug}/reference-lists/{kind}/{id}` | staff; Lists; setup+legal | lists.* (Lists) | same |
| PUT | `/api/lineledger/companies/{slug}/reference-lists/{kind}/{id}` | staff; Lists; setup+legal | lists.* (Lists) | same |
| GET | `/api/lineledger/companies/{slug}/reimbursements` | staff; Employees; role member; setup+legal | reimbursements.* (Employees) | same |
| POST | `/api/lineledger/companies/{slug}/reimbursements` | staff; Employees; role member; setup+legal | reimbursements.* (Employees) | same |
| GET | `/api/lineledger/companies/{slug}/reimbursements/options` | staff; Employees; role member; setup+legal | reimbursements.* (Employees) | same |
| DELETE | `/api/lineledger/companies/{slug}/reimbursements/{id}` | staff; Employees; role member; setup+legal + edit lease | reimbursements.* (Employees) | same |
| GET | `/api/lineledger/companies/{slug}/reimbursements/{id}` | staff; Employees; role member; setup+legal | reimbursements.* (Employees) | same |
| PUT | `/api/lineledger/companies/{slug}/reimbursements/{id}` | staff; Employees; role member; setup+legal + edit lease | reimbursements.* (Employees) | same |
| POST | `/api/lineledger/companies/{slug}/reimbursements/{id}/actions/{action}` | staff; Employees; role member; setup+legal + edit lease | reimbursements.* (Employees) | same |
| POST | `/api/lineledger/companies/{slug}/reimbursements/{id}/payments` | staff; Employees; role member; setup+legal + edit lease | reimbursements.* (Employees) | same |
| GET | `/api/lineledger/companies/{slug}/reimbursements/{id}/print` | staff; Employees; setup+legal | reimbursements.* (Employees) | same |
| GET | `/api/lineledger/companies/{slug}/reminders` | staff; Customers; role member; setup+legal | reminders.index (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/reminders/contacts/{contact}/disable` | staff; Customers; role member; setup+legal + edit lease | reminders.index (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/reminders/{invoice}/send` | staff; Customers; role member; setup+legal | reminders.index (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/reminders/{invoice}/snooze` | staff; Customers; role member; setup+legal | reminders.index (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/reports` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/1099-summary` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/1099-summary/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/account-list` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/account-list/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/aging` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/ap-aging` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/ap-aging/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/ar-aging` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/ar-aging/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/audit-log` | staff; Reports + Owner; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/audit-log/export/{format}` | staff; Reports + Owner; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/audit-log/verify` | staff; Reports + Owner; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/balance-sheet` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/balance-sheet/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/balance-sheet/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/balance-sheet/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-overview` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-overview/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-vs-actual` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-vs-actual-by-month` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-vs-actual-by-month/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/budget-vs-actual/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-flow` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-flow-forecast` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-flow-forecast/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/cash-flow/activity` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-flow/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-flow/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/cash-flow/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-on-hand` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/cash-on-hand/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/contact-statement/{contact}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/contact-statement/{contact}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/customer-contact-list` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/customer-contact-list/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/donations-by-donor` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/donations-by-donor/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/donations-by-fund` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/donations-by-fund/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/email-schedules` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/email-schedules` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/reports/email-schedules/{schedule}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/email-schedules/{schedule}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/email-schedules/{schedule}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/email-schedules/{schedule}/history` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/favorites` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/favorites` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/reports/favorites/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/favorites/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/favorites/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/general-ledger` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/general-ledger/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/grants-summary` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/grants-summary/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/income-statement` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/income-statement/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/income-statement/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/income-statement/sections` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/inventory-stock-status` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/inventory-stock-status/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/inventory-valuation` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/inventory-valuation/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/management` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/management` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/reports/management/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/management/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/management/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/management/{saved}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/management/{saved}/run` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/membership-revenue-by-level` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/membership-revenue-by-level/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/membership-roster` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/membership-roster/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/memorized` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized-groups` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/memorized-groups` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/reports/memorized-groups/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized-groups/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/memorized-groups/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized-groups/{saved}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized-groups/{saved}/run` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| DELETE | `/api/lineledger/companies/{slug}/reports/memorized/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| PUT | `/api/lineledger/companies/{slug}/reports/memorized/{saved}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized/{saved}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/memorized/{saved}/run` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-bills` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-bills/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/open-bills/reconcile` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-invoices` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-invoices/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| POST | `/api/lineledger/companies/{slug}/reports/open-invoices/reconcile` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-purchase-orders` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/open-purchase-orders/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/print/{reportKey}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/profit-and-loss` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/profit-insights` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/profit-insights/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/purchases-by-item` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/purchases-by-item/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/purchases-by-vendor` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/purchases-by-vendor/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-customer` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-customer-detail` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-customer-detail/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-customer/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-item` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-item/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-rep` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-rep/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-rep/{rep}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-by-rep/{rep}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-tax` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/sales-tax/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-changes-in-net-assets` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-changes-in-net-assets/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-financial-position` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-financial-position/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-operations` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/statement-of-operations/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/transactions` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/transactions/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/trial-balance` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/trial-balance/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/unattributed-ar` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/unattributed-ar/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/vendor-activity` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/vendor-activity/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/vendor-contact-list` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/vendor-contact-list/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/view/{reportKey}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/view/{reportKey}/definition` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/reports/view/{reportKey}/export/{format}` | staff; Reports; setup+legal | reports.* (Reports; audit-log additionally Owner) | same |
| GET | `/api/lineledger/companies/{slug}/sales-orders` | staff; Customers; role member; setup+legal | sales-orders.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/sales-orders` | staff; Customers; role member; setup+legal | sales-orders.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/sales-orders/{id}` | staff; Customers; role member; setup+legal + edit lease | sales-orders.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-orders/{id}` | staff; Customers; role member; setup+legal | sales-orders.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/sales-orders/{id}` | staff; Customers; role member; setup+legal + edit lease | sales-orders.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/sales-orders/{id}/cancel` | staff; Customers; role member; setup+legal + edit lease | sales-orders.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/sales-orders/{id}/fulfill` | staff; Customers; role member; setup+legal + edit lease | sales-orders.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-orders/{id}/print` | staff; Customers; setup+legal | sales-orders.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-receipts` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/sales-receipts` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-receipts/options` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| DELETE | `/api/lineledger/companies/{slug}/sales-receipts/{id}` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-receipts/{id}` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| PUT | `/api/lineledger/companies/{slug}/sales-receipts/{id}` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| POST | `/api/lineledger/companies/{slug}/sales-receipts/{id}/actions/{action}` | staff; Customers; role member; setup+legal | sales-receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/sales-receipts/{id}/print` | staff; Customers; setup+legal | sales-receipts.* (Customers) | same |
| GET | `/api/lineledger/companies/{slug}/search` | staff; ungated; setup+legal | global search (ungated staff) | same |
| GET | `/api/lineledger/companies/{slug}/settings` | staff; Settings; role member; setup+legal + 2FA step-up | settings.* (Settings) | same |
| PUT | `/api/lineledger/companies/{slug}/settings` | staff; Settings; role Owner/Admin (company:update); setup+legal + 2FA step-up + edit lease | settings.* (Settings) | same |
| GET | `/api/lineledger/companies/{slug}/settings/inventory` | staff; Settings; setup+legal | settings.* (Settings) | same |
| PUT | `/api/lineledger/companies/{slug}/settings/inventory` | staff; Settings; setup+legal | settings.* (Settings) | same |
| GET | `/api/lineledger/companies/{slug}/settings/lists/{list}/template` | staff; Settings; setup+legal | settings.* (Settings) | same |
| GET | `/api/lineledger/companies/{slug}/stock-adjustments` | staff; Inventory; role member; setup+legal | inventory.adjustments (Inventory) | same |
| POST | `/api/lineledger/companies/{slug}/stock-adjustments` | staff; Inventory; role member; setup+legal | inventory.adjustments (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/stock-adjustments/{id}` | staff; Inventory; role member; setup+legal | inventory.adjustments (Inventory) | same |
| POST | `/api/lineledger/companies/{slug}/stock-adjustments/{id}/actions/post` | staff; Inventory; role member; setup+legal | inventory.adjustments (Inventory) | same |
| POST | `/api/lineledger/companies/{slug}/stock-adjustments/{id}/actions/void` | staff; Inventory; role member; setup+legal | inventory.adjustments (Inventory) | same |
| GET | `/api/lineledger/companies/{slug}/stripe` | staff; Settings; role member; setup+legal | settings.stripe.connect (Settings + Owner + step-up) | same |
| POST | `/api/lineledger/companies/{slug}/switch` | staff; authenticated company member | companies.switch (member of the target company) | same |
| GET | `/api/lineledger/companies/{slug}/tax-agencies` | staff; Lists for writes / Lists OR Reports for reads; setup+legal | lists.tax-codes (agency picker) (Lists; Reports reads support tax returns) | same |
| POST | `/api/lineledger/companies/{slug}/tax-agencies` | staff; Lists for writes / Lists OR Reports for reads; setup+legal | lists.tax-codes (agency picker) (Lists; Reports reads support tax returns) | same |
| GET | `/api/lineledger/companies/{slug}/tax-codes` | staff; Lists for writes / Lists OR Reports for reads; setup+legal | lists.tax-codes (Lists; Reports reads support tax returns) | same |
| POST | `/api/lineledger/companies/{slug}/tax-codes` | staff; Lists for writes / Lists OR Reports for reads; setup+legal | lists.tax-codes (Lists; Reports reads support tax returns) | same |
| GET | `/api/lineledger/companies/{slug}/tax-returns` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/drafts` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/tax-returns/options` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/preview` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/tax-returns/{id}` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| PUT | `/api/lineledger/companies/{slug}/tax-returns/{id}` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/{id}/actions/file` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/{id}/actions/post` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/{id}/actions/void` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/{id}/payments` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| DELETE | `/api/lineledger/companies/{slug}/tax-returns/{id}/payments/{payment}` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/tax-returns/{id}/payments/{payment}` | staff; Reports; role member; setup+legal | tax-returns.* (Reports) | same |
| PUT | `/api/lineledger/companies/{slug}/tax-returns/{id}/payments/{payment}` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| POST | `/api/lineledger/companies/{slug}/tax-returns/{id}/payments/{payment}/actions/post` | staff; Reports; role member; setup+legal + edit lease | tax-returns.* (Reports) | same |
| GET | `/api/lineledger/companies/{slug}/transfers` | staff; Banking; role member; setup+legal | transfers.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/transfers` | staff; Banking; role member; setup+legal | transfers.* (Banking) | same |
| DELETE | `/api/lineledger/companies/{slug}/transfers/{id}` | staff; Banking; role member; setup+legal + edit lease | transfers.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/transfers/{id}` | staff; Banking; role member; setup+legal | transfers.* (Banking) | same |
| PUT | `/api/lineledger/companies/{slug}/transfers/{id}` | staff; Banking; role member; setup+legal + edit lease | transfers.* (Banking) | same |
| POST | `/api/lineledger/companies/{slug}/transfers/{id}/actions/{action}` | staff; Banking; role member; setup+legal + edit lease | transfers.* (Banking) | same |
| GET | `/api/lineledger/companies/{slug}/vendor-credits` | staff; Vendors; role member; setup+legal | vendor-credits.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/vendor-credits` | staff; Vendors; role member; setup+legal | vendor-credits.* (Vendors) | same |
| DELETE | `/api/lineledger/companies/{slug}/vendor-credits/{id}` | staff; Vendors; role member; setup+legal + edit lease | vendor-credits.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/vendor-credits/{id}` | staff; Vendors; role member; setup+legal | vendor-credits.* (Vendors) | same |
| PUT | `/api/lineledger/companies/{slug}/vendor-credits/{id}` | staff; Vendors; role member; setup+legal + edit lease | vendor-credits.* (Vendors) | same |
| POST | `/api/lineledger/companies/{slug}/vendor-credits/{id}/actions/{action}` | staff; Vendors; role member; setup+legal + edit lease | vendor-credits.* (Vendors) | same |
| GET | `/api/lineledger/companies/{slug}/vendor-credits/{id}/print` | staff; Vendors; setup+legal | vendor-credits.* (Vendors) | same |

### Portal routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| GET | `/api/lineledger/portal/customer/{slug}/invoices` | customer session; portal audience; company link | portal.* (customer portal audience) | same |
| GET | `/api/lineledger/portal/customer/{slug}/invoices/{id}` | customer session; portal audience; company link | portal.* (customer portal audience) | same |
| GET | `/api/lineledger/portal/customer/{slug}/invoices/{id}/pdf` | customer session; portal audience; company link | portal.* (customer portal audience) | same |
| GET | `/api/lineledger/portal/customer/{slug}/statement` | customer session; portal audience; company link | portal.* (customer portal audience) | same |
| GET | `/api/lineledger/portal/customer/{slug}/statement/pdf` | customer session; portal audience; company link | portal.* (customer portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/info` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| PUT | `/api/lineledger/portal/employee/{slug}/info` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| POST | `/api/lineledger/portal/employee/{slug}/logout` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| PUT | `/api/lineledger/portal/employee/{slug}/password` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| POST | `/api/lineledger/portal/employee/{slug}/password-sign-in` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/pay-stubs` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/pay-stubs/{id}/pdf` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/time` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| POST | `/api/lineledger/portal/employee/{slug}/time` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/time-off` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| POST | `/api/lineledger/portal/employee/{slug}/time-off` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| POST | `/api/lineledger/portal/employee/{slug}/time-off/{id}/cancel` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| DELETE | `/api/lineledger/portal/employee/{slug}/time/{id}` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| PUT | `/api/lineledger/portal/employee/{slug}/time/{id}` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |
| GET | `/api/lineledger/portal/employee/{slug}/time/{id}/history` | employee session; portal audience; company link | employee-portal.* (employee portal audience) | same |

### Site-admin routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| GET | `/api/lineledger/admin/companies` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/companies/{id}` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/companies/{id}/delete` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/companies/{id}/payroll-override` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/companies/{id}/purge` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/companies/{id}/restore` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/dashboard` | site admin session | admin.* (site admin) | same |
| DELETE | `/api/lineledger/admin/mail` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/mail` | site admin session | admin.* (site admin) | same |
| PUT | `/api/lineledger/admin/mail` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/mail/test` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/security` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/settings` | site admin session | admin.* (site admin) | same |
| PUT | `/api/lineledger/admin/settings` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/support` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/support/{id}` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/support/{id}/reply` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/support/{id}/resolve` | site admin session | admin.* (site admin) | same |
| GET | `/api/lineledger/admin/users` | site admin session | admin.* (site admin) | same |
| PUT | `/api/lineledger/admin/users/{id}` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/disable` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/enable` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/password-reset` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/resend-verification` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/reset-two-factor` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/site-admin` | site admin session | admin.* (site admin) | same |
| POST | `/api/lineledger/admin/users/{id}/verify-email` | site admin session | admin.* (site admin) | same |

### API v1 routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| GET | `/api/v1/accounts` | API key; scope accounts:read; company from key | api.v1.accounts.index (API key scope accounts:read) | same |
| POST | `/api/v1/accounts` | API key; scope accounts:write; company from key | api.v1.accounts.store (API key scope accounts:write) | same |
| DELETE | `/api/v1/accounts/{id}` | API key; scope accounts:write; company from key + edit lease | api.v1.accounts.destroy (API key scope accounts:write + edit lease) | same |
| GET | `/api/v1/accounts/{id}` | API key; scope accounts:read; company from key | api.v1.accounts.show (API key scope accounts:read) | same |
| PATCH | `/api/v1/accounts/{id}` | API key; scope accounts:write; company from key + edit lease | api.v1.accounts.update (API key scope accounts:write + edit lease) | same |
| PUT | `/api/v1/accounts/{id}` | API key; scope accounts:write; company from key + edit lease | api.v1.accounts.update (API key scope accounts:write + edit lease) | same |
| GET | `/api/v1/asset-categories` | API key; scope asset-categories:read; company from key | api.v1.asset-categories.index (API key scope asset-categories:read) | same |
| POST | `/api/v1/asset-categories` | API key; scope asset-categories:write; company from key | api.v1.asset-categories.store (API key scope asset-categories:write) | same |
| DELETE | `/api/v1/asset-categories/{id}` | API key; scope asset-categories:write; company from key + edit lease | api.v1.asset-categories.destroy (API key scope asset-categories:write + edit lease) | same |
| GET | `/api/v1/asset-categories/{id}` | API key; scope asset-categories:read; company from key | api.v1.asset-categories.show (API key scope asset-categories:read) | same |
| PATCH | `/api/v1/asset-categories/{id}` | API key; scope asset-categories:write; company from key + edit lease | api.v1.asset-categories.update (API key scope asset-categories:write + edit lease) | same |
| PUT | `/api/v1/asset-categories/{id}` | API key; scope asset-categories:write; company from key + edit lease | api.v1.asset-categories.update (API key scope asset-categories:write + edit lease) | same |
| GET | `/api/v1/assets` | API key; scope assets:read; company from key | api.v1.assets.index (API key scope assets:read) | same |
| POST | `/api/v1/assets` | API key; scope assets:write; company from key | api.v1.assets.store (API key scope assets:write) | same |
| DELETE | `/api/v1/assets/{id}` | API key; scope assets:write; company from key + edit lease | api.v1.assets.destroy (API key scope assets:write + edit lease) | same |
| GET | `/api/v1/assets/{id}` | API key; scope assets:read; company from key | api.v1.assets.show (API key scope assets:read) | same |
| PATCH | `/api/v1/assets/{id}` | API key; scope assets:write; company from key + edit lease | api.v1.assets.update (API key scope assets:write + edit lease) | same |
| PUT | `/api/v1/assets/{id}` | API key; scope assets:write; company from key + edit lease | api.v1.assets.update (API key scope assets:write + edit lease) | same |
| GET | `/api/v1/bank-reconciliations` | API key; scope bank-reconciliations:read; company from key | api.v1.bank-reconciliations.index (API key scope bank-reconciliations:read) | same |
| POST | `/api/v1/bank-reconciliations` | API key; scope bank-reconciliations:write; company from key | api.v1.bank-reconciliations.store (API key scope bank-reconciliations:write) | same |
| DELETE | `/api/v1/bank-reconciliations/{id}` | API key; scope bank-reconciliations:write; company from key | api.v1.bank-reconciliations.destroy (API key scope bank-reconciliations:write) | same |
| GET | `/api/v1/bank-reconciliations/{id}` | API key; scope bank-reconciliations:read; company from key | api.v1.bank-reconciliations.show (API key scope bank-reconciliations:read) | same |
| PATCH | `/api/v1/bank-reconciliations/{id}` | API key; scope bank-reconciliations:write; company from key | api.v1.bank-reconciliations.update (API key scope bank-reconciliations:write) | same |
| PUT | `/api/v1/bank-reconciliations/{id}` | API key; scope bank-reconciliations:write; company from key | api.v1.bank-reconciliations.update (API key scope bank-reconciliations:write) | same |
| POST | `/api/v1/bank-reconciliations/{id}/complete` | API key; scope bank-reconciliations:write; company from key | api.v1.bank-reconciliations.complete (API key scope bank-reconciliations:write) | same |
| GET | `/api/v1/bill-payments` | API key; scope bill-payments:read; company from key | api.v1.bill-payments.index (API key scope bill-payments:read) | same |
| POST | `/api/v1/bill-payments` | API key; scope bill-payments:write; company from key | api.v1.bill-payments.store (API key scope bill-payments:write) | same |
| DELETE | `/api/v1/bill-payments/{id}` | API key; scope bill-payments:write; company from key + edit lease | api.v1.bill-payments.destroy (API key scope bill-payments:write + edit lease) | same |
| GET | `/api/v1/bill-payments/{id}` | API key; scope bill-payments:read; company from key | api.v1.bill-payments.show (API key scope bill-payments:read) | same |
| PATCH | `/api/v1/bill-payments/{id}` | API key; scope bill-payments:write; company from key + edit lease | api.v1.bill-payments.update (API key scope bill-payments:write + edit lease) | same |
| PUT | `/api/v1/bill-payments/{id}` | API key; scope bill-payments:write; company from key + edit lease | api.v1.bill-payments.update (API key scope bill-payments:write + edit lease) | same |
| POST | `/api/v1/bill-payments/{id}/post` | API key; scope bill-payments:write; company from key + edit lease | api.v1.bill-payments.post (API key scope bill-payments:write + edit lease) | same |
| GET | `/api/v1/bills` | API key; scope bills:read; company from key | api.v1.bills.index (API key scope bills:read) | same |
| POST | `/api/v1/bills` | API key; scope bills:write; company from key | api.v1.bills.store (API key scope bills:write) | same |
| DELETE | `/api/v1/bills/{id}` | API key; scope bills:write; company from key + edit lease | api.v1.bills.destroy (API key scope bills:write + edit lease) | same |
| GET | `/api/v1/bills/{id}` | API key; scope bills:read; company from key | api.v1.bills.show (API key scope bills:read) | same |
| PATCH | `/api/v1/bills/{id}` | API key; scope bills:write; company from key + edit lease | api.v1.bills.update (API key scope bills:write + edit lease) | same |
| PUT | `/api/v1/bills/{id}` | API key; scope bills:write; company from key + edit lease | api.v1.bills.update (API key scope bills:write + edit lease) | same |
| POST | `/api/v1/bills/{id}/post` | API key; scope bills:write; company from key + edit lease | api.v1.bills.post (API key scope bills:write + edit lease) | same |
| GET | `/api/v1/cheques` | API key; scope cheques:read; company from key | api.v1.cheques.index (API key scope cheques:read) | same |
| POST | `/api/v1/cheques` | API key; scope cheques:write; company from key | api.v1.cheques.store (API key scope cheques:write) | same |
| DELETE | `/api/v1/cheques/{id}` | API key; scope cheques:write; company from key + edit lease | api.v1.cheques.destroy (API key scope cheques:write + edit lease) | same |
| GET | `/api/v1/cheques/{id}` | API key; scope cheques:read; company from key | api.v1.cheques.show (API key scope cheques:read) | same |
| PATCH | `/api/v1/cheques/{id}` | API key; scope cheques:write; company from key + edit lease | api.v1.cheques.update (API key scope cheques:write + edit lease) | same |
| PUT | `/api/v1/cheques/{id}` | API key; scope cheques:write; company from key + edit lease | api.v1.cheques.update (API key scope cheques:write + edit lease) | same |
| POST | `/api/v1/cheques/{id}/post` | API key; scope cheques:write; company from key + edit lease | api.v1.cheques.post (API key scope cheques:write + edit lease) | same |
| GET | `/api/v1/credit-memos` | API key; scope credit-memos:read; company from key | api.v1.credit-memos.index (API key scope credit-memos:read) | same |
| POST | `/api/v1/credit-memos` | API key; scope credit-memos:write; company from key | api.v1.credit-memos.store (API key scope credit-memos:write) | same |
| DELETE | `/api/v1/credit-memos/{id}` | API key; scope credit-memos:write; company from key + edit lease | api.v1.credit-memos.destroy (API key scope credit-memos:write + edit lease) | same |
| GET | `/api/v1/credit-memos/{id}` | API key; scope credit-memos:read; company from key | api.v1.credit-memos.show (API key scope credit-memos:read) | same |
| PATCH | `/api/v1/credit-memos/{id}` | API key; scope credit-memos:write; company from key + edit lease | api.v1.credit-memos.update (API key scope credit-memos:write + edit lease) | same |
| PUT | `/api/v1/credit-memos/{id}` | API key; scope credit-memos:write; company from key + edit lease | api.v1.credit-memos.update (API key scope credit-memos:write + edit lease) | same |
| POST | `/api/v1/credit-memos/{id}/post` | API key; scope credit-memos:write; company from key + edit lease | api.v1.credit-memos.post (API key scope credit-memos:write + edit lease) | same |
| POST | `/api/v1/credit-memos/{id}/refund` | API key; scope credit-memos:write; company from key + edit lease | api.v1.credit-memos.refund (API key scope credit-memos:write + edit lease) | same |
| GET | `/api/v1/customers` | API key; scope customers:read; company from key | api.v1.customers.index (API key scope customers:read) | same |
| POST | `/api/v1/customers` | API key; scope customers:write; company from key | api.v1.customers.store (API key scope customers:write) | same |
| DELETE | `/api/v1/customers/{id}` | API key; scope customers:write; company from key + edit lease | api.v1.customers.destroy (API key scope customers:write + edit lease) | same |
| GET | `/api/v1/customers/{id}` | API key; scope customers:read; company from key | api.v1.customers.show (API key scope customers:read) | same |
| PATCH | `/api/v1/customers/{id}` | API key; scope customers:write; company from key + edit lease | api.v1.customers.update (API key scope customers:write + edit lease) | same |
| PUT | `/api/v1/customers/{id}` | API key; scope customers:write; company from key + edit lease | api.v1.customers.update (API key scope customers:write + edit lease) | same |
| GET | `/api/v1/deposits` | API key; scope deposits:read; company from key | api.v1.deposits.index (API key scope deposits:read) | same |
| POST | `/api/v1/deposits` | API key; scope deposits:write; company from key | api.v1.deposits.store (API key scope deposits:write) | same |
| DELETE | `/api/v1/deposits/{id}` | API key; scope deposits:write; company from key + edit lease | api.v1.deposits.destroy (API key scope deposits:write + edit lease) | same |
| GET | `/api/v1/deposits/{id}` | API key; scope deposits:read; company from key | api.v1.deposits.show (API key scope deposits:read) | same |
| PATCH | `/api/v1/deposits/{id}` | API key; scope deposits:write; company from key + edit lease | api.v1.deposits.update (API key scope deposits:write + edit lease) | same |
| PUT | `/api/v1/deposits/{id}` | API key; scope deposits:write; company from key + edit lease | api.v1.deposits.update (API key scope deposits:write + edit lease) | same |
| POST | `/api/v1/deposits/{id}/post` | API key; scope deposits:write; company from key + edit lease | api.v1.deposits.post (API key scope deposits:write + edit lease) | same |
| GET | `/api/v1/employees` | API key; scope employees:read; company from key | api.v1.employees.index (API key scope employees:read) | same |
| POST | `/api/v1/employees` | API key; scope employees:write; company from key | api.v1.employees.store (API key scope employees:write) | same |
| DELETE | `/api/v1/employees/{id}` | API key; scope employees:write; company from key + edit lease | api.v1.employees.destroy (API key scope employees:write + edit lease) | same |
| GET | `/api/v1/employees/{id}` | API key; scope employees:read; company from key | api.v1.employees.show (API key scope employees:read) | same |
| PATCH | `/api/v1/employees/{id}` | API key; scope employees:write; company from key + edit lease | api.v1.employees.update (API key scope employees:write + edit lease) | same |
| PUT | `/api/v1/employees/{id}` | API key; scope employees:write; company from key + edit lease | api.v1.employees.update (API key scope employees:write + edit lease) | same |
| GET | `/api/v1/invoices` | API key; scope invoices:read; company from key | api.v1.invoices.index (API key scope invoices:read) | same |
| POST | `/api/v1/invoices` | API key; scope invoices:write; company from key | api.v1.invoices.store (API key scope invoices:write) | same |
| DELETE | `/api/v1/invoices/{id}` | API key; scope invoices:write; company from key + edit lease | api.v1.invoices.destroy (API key scope invoices:write + edit lease) | same |
| GET | `/api/v1/invoices/{id}` | API key; scope invoices:read; company from key | api.v1.invoices.show (API key scope invoices:read) | same |
| PATCH | `/api/v1/invoices/{id}` | API key; scope invoices:write; company from key + edit lease | api.v1.invoices.update (API key scope invoices:write + edit lease) | same |
| PUT | `/api/v1/invoices/{id}` | API key; scope invoices:write; company from key + edit lease | api.v1.invoices.update (API key scope invoices:write + edit lease) | same |
| POST | `/api/v1/invoices/{id}/post` | API key; scope invoices:write; company from key + edit lease | api.v1.invoices.post (API key scope invoices:write + edit lease) | same |
| POST | `/api/v1/invoices/{id}/refund` | API key; scope invoices:write; company from key + edit lease | api.v1.invoices.refund (API key scope invoices:write + edit lease) | same |
| GET | `/api/v1/items` | API key; scope items:read; company from key | api.v1.items.index (API key scope items:read) | same |
| POST | `/api/v1/items` | API key; scope items:write; company from key | api.v1.items.store (API key scope items:write) | same |
| DELETE | `/api/v1/items/{id}` | API key; scope items:write; company from key + edit lease | api.v1.items.destroy (API key scope items:write + edit lease) | same |
| GET | `/api/v1/items/{id}` | API key; scope items:read; company from key | api.v1.items.show (API key scope items:read) | same |
| PATCH | `/api/v1/items/{id}` | API key; scope items:write; company from key + edit lease | api.v1.items.update (API key scope items:write + edit lease) | same |
| PUT | `/api/v1/items/{id}` | API key; scope items:write; company from key + edit lease | api.v1.items.update (API key scope items:write + edit lease) | same |
| GET | `/api/v1/journal-entries` | API key; scope journal-entries:read; company from key | api.v1.journal-entries.index (API key scope journal-entries:read) | same |
| POST | `/api/v1/journal-entries` | API key; scope journal-entries:write; company from key | api.v1.journal-entries.store (API key scope journal-entries:write) | same |
| DELETE | `/api/v1/journal-entries/{id}` | API key; scope journal-entries:write; company from key + edit lease | api.v1.journal-entries.destroy (API key scope journal-entries:write + edit lease) | same |
| GET | `/api/v1/journal-entries/{id}` | API key; scope journal-entries:read; company from key | api.v1.journal-entries.show (API key scope journal-entries:read) | same |
| PATCH | `/api/v1/journal-entries/{id}` | API key; scope journal-entries:write; company from key + edit lease | api.v1.journal-entries.update (API key scope journal-entries:write + edit lease) | same |
| PUT | `/api/v1/journal-entries/{id}` | API key; scope journal-entries:write; company from key + edit lease | api.v1.journal-entries.update (API key scope journal-entries:write + edit lease) | same |
| POST | `/api/v1/journal-entries/{id}/post` | API key; scope journal-entries:write; company from key + edit lease | api.v1.journal-entries.post (API key scope journal-entries:write + edit lease) | same |
| GET | `/api/v1/openapi.json` | API key; scope public; company from key | api.v1.openapi (API key scope public) | same |
| GET | `/api/v1/payment-methods` | API key; scope payment-methods:read; company from key | api.v1.payment-methods.index (API key scope payment-methods:read) | same |
| POST | `/api/v1/payment-methods` | API key; scope payment-methods:write; company from key | api.v1.payment-methods.store (API key scope payment-methods:write) | same |
| DELETE | `/api/v1/payment-methods/{id}` | API key; scope payment-methods:write; company from key + edit lease | api.v1.payment-methods.destroy (API key scope payment-methods:write + edit lease) | same |
| GET | `/api/v1/payment-methods/{id}` | API key; scope payment-methods:read; company from key | api.v1.payment-methods.show (API key scope payment-methods:read) | same |
| PATCH | `/api/v1/payment-methods/{id}` | API key; scope payment-methods:write; company from key + edit lease | api.v1.payment-methods.update (API key scope payment-methods:write + edit lease) | same |
| PUT | `/api/v1/payment-methods/{id}` | API key; scope payment-methods:write; company from key + edit lease | api.v1.payment-methods.update (API key scope payment-methods:write + edit lease) | same |
| GET | `/api/v1/payment-terms` | API key; scope payment-terms:read; company from key | api.v1.payment-terms.index (API key scope payment-terms:read) | same |
| POST | `/api/v1/payment-terms` | API key; scope payment-terms:write; company from key | api.v1.payment-terms.store (API key scope payment-terms:write) | same |
| DELETE | `/api/v1/payment-terms/{id}` | API key; scope payment-terms:write; company from key + edit lease | api.v1.payment-terms.destroy (API key scope payment-terms:write + edit lease) | same |
| GET | `/api/v1/payment-terms/{id}` | API key; scope payment-terms:read; company from key | api.v1.payment-terms.show (API key scope payment-terms:read) | same |
| PATCH | `/api/v1/payment-terms/{id}` | API key; scope payment-terms:write; company from key + edit lease | api.v1.payment-terms.update (API key scope payment-terms:write + edit lease) | same |
| PUT | `/api/v1/payment-terms/{id}` | API key; scope payment-terms:write; company from key + edit lease | api.v1.payment-terms.update (API key scope payment-terms:write + edit lease) | same |
| GET | `/api/v1/receipts` | API key; scope receipts:read; company from key | api.v1.receipts.index (API key scope receipts:read) | same |
| POST | `/api/v1/receipts` | API key; scope receipts:write; company from key | api.v1.receipts.store (API key scope receipts:write) | same |
| DELETE | `/api/v1/receipts/{id}` | API key; scope receipts:write; company from key + edit lease | api.v1.receipts.destroy (API key scope receipts:write + edit lease) | same |
| GET | `/api/v1/receipts/{id}` | API key; scope receipts:read; company from key | api.v1.receipts.show (API key scope receipts:read) | same |
| PATCH | `/api/v1/receipts/{id}` | API key; scope receipts:write; company from key + edit lease | api.v1.receipts.update (API key scope receipts:write + edit lease) | same |
| PUT | `/api/v1/receipts/{id}` | API key; scope receipts:write; company from key + edit lease | api.v1.receipts.update (API key scope receipts:write + edit lease) | same |
| POST | `/api/v1/receipts/{id}/post` | API key; scope receipts:write; company from key + edit lease | api.v1.receipts.post (API key scope receipts:write + edit lease) | same |
| GET | `/api/v1/sales-orders` | API key; scope sales-orders:read; company from key | api.v1.sales-orders.index (API key scope sales-orders:read) | same |
| POST | `/api/v1/sales-orders` | API key; scope sales-orders:write; company from key | api.v1.sales-orders.store (API key scope sales-orders:write) | same |
| DELETE | `/api/v1/sales-orders/{id}` | API key; scope sales-orders:write; company from key + edit lease | api.v1.sales-orders.destroy (API key scope sales-orders:write + edit lease) | same |
| GET | `/api/v1/sales-orders/{id}` | API key; scope sales-orders:read; company from key | api.v1.sales-orders.show (API key scope sales-orders:read) | same |
| PATCH | `/api/v1/sales-orders/{id}` | API key; scope sales-orders:write; company from key + edit lease | api.v1.sales-orders.update (API key scope sales-orders:write + edit lease) | same |
| PUT | `/api/v1/sales-orders/{id}` | API key; scope sales-orders:write; company from key + edit lease | api.v1.sales-orders.update (API key scope sales-orders:write + edit lease) | same |
| POST | `/api/v1/sales-orders/{id}/cancel` | API key; scope sales-orders:write; company from key + edit lease | api.v1.sales-orders.cancel (API key scope sales-orders:write + edit lease) | same |
| POST | `/api/v1/sales-orders/{id}/fulfill` | API key; scope sales-orders:write; company from key + edit lease | api.v1.sales-orders.fulfill (API key scope sales-orders:write + edit lease) | same |
| GET | `/api/v1/stock-adjustments` | API key; scope stock-adjustments:read; company from key | api.v1.stock-adjustments.index (API key scope stock-adjustments:read) | same |
| POST | `/api/v1/stock-adjustments` | API key; scope stock-adjustments:write; company from key | api.v1.stock-adjustments.store (API key scope stock-adjustments:write) | same |
| DELETE | `/api/v1/stock-adjustments/{id}` | API key; scope stock-adjustments:write; company from key | api.v1.stock-adjustments.destroy (API key scope stock-adjustments:write) | same |
| GET | `/api/v1/stock-adjustments/{id}` | API key; scope stock-adjustments:read; company from key | api.v1.stock-adjustments.show (API key scope stock-adjustments:read) | same |
| PATCH | `/api/v1/stock-adjustments/{id}` | API key; scope stock-adjustments:write; company from key | api.v1.stock-adjustments.update (API key scope stock-adjustments:write) | same |
| PUT | `/api/v1/stock-adjustments/{id}` | API key; scope stock-adjustments:write; company from key | api.v1.stock-adjustments.update (API key scope stock-adjustments:write) | same |
| POST | `/api/v1/stock-adjustments/{id}/post` | API key; scope stock-adjustments:write; company from key | api.v1.stock-adjustments.post (API key scope stock-adjustments:write) | same |
| GET | `/api/v1/tax-agencies` | API key; scope tax-agencies:read; company from key | api.v1.tax-agencies.index (API key scope tax-agencies:read) | same |
| POST | `/api/v1/tax-agencies` | API key; scope tax-agencies:write; company from key | api.v1.tax-agencies.store (API key scope tax-agencies:write) | same |
| DELETE | `/api/v1/tax-agencies/{id}` | API key; scope tax-agencies:write; company from key + edit lease | api.v1.tax-agencies.destroy (API key scope tax-agencies:write + edit lease) | same |
| GET | `/api/v1/tax-agencies/{id}` | API key; scope tax-agencies:read; company from key | api.v1.tax-agencies.show (API key scope tax-agencies:read) | same |
| PATCH | `/api/v1/tax-agencies/{id}` | API key; scope tax-agencies:write; company from key + edit lease | api.v1.tax-agencies.update (API key scope tax-agencies:write + edit lease) | same |
| PUT | `/api/v1/tax-agencies/{id}` | API key; scope tax-agencies:write; company from key + edit lease | api.v1.tax-agencies.update (API key scope tax-agencies:write + edit lease) | same |
| GET | `/api/v1/tax-codes` | API key; scope tax-codes:read; company from key | api.v1.tax-codes.index (API key scope tax-codes:read) | same |
| POST | `/api/v1/tax-codes` | API key; scope tax-codes:write; company from key | api.v1.tax-codes.store (API key scope tax-codes:write) | same |
| DELETE | `/api/v1/tax-codes/{id}` | API key; scope tax-codes:write; company from key + edit lease | api.v1.tax-codes.destroy (API key scope tax-codes:write + edit lease) | same |
| GET | `/api/v1/tax-codes/{id}` | API key; scope tax-codes:read; company from key | api.v1.tax-codes.show (API key scope tax-codes:read) | same |
| PATCH | `/api/v1/tax-codes/{id}` | API key; scope tax-codes:write; company from key + edit lease | api.v1.tax-codes.update (API key scope tax-codes:write + edit lease) | same |
| PUT | `/api/v1/tax-codes/{id}` | API key; scope tax-codes:write; company from key + edit lease | api.v1.tax-codes.update (API key scope tax-codes:write + edit lease) | same |
| GET | `/api/v1/tax-return-payments` | API key; scope tax-return-payments:read; company from key | api.v1.tax-return-payments.index (API key scope tax-return-payments:read) | same |
| POST | `/api/v1/tax-return-payments` | API key; scope tax-return-payments:write; company from key | api.v1.tax-return-payments.store (API key scope tax-return-payments:write) | same |
| DELETE | `/api/v1/tax-return-payments/{id}` | API key; scope tax-return-payments:write; company from key | api.v1.tax-return-payments.destroy (API key scope tax-return-payments:write) | same |
| GET | `/api/v1/tax-return-payments/{id}` | API key; scope tax-return-payments:read; company from key | api.v1.tax-return-payments.show (API key scope tax-return-payments:read) | same |
| PATCH | `/api/v1/tax-return-payments/{id}` | API key; scope tax-return-payments:write; company from key | api.v1.tax-return-payments.update (API key scope tax-return-payments:write) | same |
| PUT | `/api/v1/tax-return-payments/{id}` | API key; scope tax-return-payments:write; company from key | api.v1.tax-return-payments.update (API key scope tax-return-payments:write) | same |
| POST | `/api/v1/tax-return-payments/{id}/post` | API key; scope tax-return-payments:write; company from key | api.v1.tax-return-payments.post (API key scope tax-return-payments:write) | same |
| GET | `/api/v1/tax-returns` | API key; scope tax-returns:read; company from key | api.v1.tax-returns.index (API key scope tax-returns:read) | same |
| POST | `/api/v1/tax-returns` | API key; scope tax-returns:write; company from key | api.v1.tax-returns.store (API key scope tax-returns:write) | same |
| DELETE | `/api/v1/tax-returns/{id}` | API key; scope tax-returns:write; company from key + edit lease | api.v1.tax-returns.destroy (API key scope tax-returns:write + edit lease) | same |
| GET | `/api/v1/tax-returns/{id}` | API key; scope tax-returns:read; company from key | api.v1.tax-returns.show (API key scope tax-returns:read) | same |
| PATCH | `/api/v1/tax-returns/{id}` | API key; scope tax-returns:write; company from key + edit lease | api.v1.tax-returns.update (API key scope tax-returns:write + edit lease) | same |
| PUT | `/api/v1/tax-returns/{id}` | API key; scope tax-returns:write; company from key + edit lease | api.v1.tax-returns.update (API key scope tax-returns:write + edit lease) | same |
| POST | `/api/v1/tax-returns/{id}/file` | API key; scope tax-returns:write; company from key + edit lease | api.v1.tax-returns.file (API key scope tax-returns:write + edit lease) | same |
| POST | `/api/v1/tax-returns/{id}/void` | API key; scope tax-returns:write; company from key + edit lease | api.v1.tax-returns.void (API key scope tax-returns:write + edit lease) | same |
| GET | `/api/v1/transfers` | API key; scope transfers:read; company from key | api.v1.transfers.index (API key scope transfers:read) | same |
| POST | `/api/v1/transfers` | API key; scope transfers:write; company from key | api.v1.transfers.store (API key scope transfers:write) | same |
| DELETE | `/api/v1/transfers/{id}` | API key; scope transfers:write; company from key + edit lease | api.v1.transfers.destroy (API key scope transfers:write + edit lease) | same |
| GET | `/api/v1/transfers/{id}` | API key; scope transfers:read; company from key | api.v1.transfers.show (API key scope transfers:read) | same |
| PATCH | `/api/v1/transfers/{id}` | API key; scope transfers:write; company from key + edit lease | api.v1.transfers.update (API key scope transfers:write + edit lease) | same |
| PUT | `/api/v1/transfers/{id}` | API key; scope transfers:write; company from key + edit lease | api.v1.transfers.update (API key scope transfers:write + edit lease) | same |
| POST | `/api/v1/transfers/{id}/post` | API key; scope transfers:write; company from key + edit lease | api.v1.transfers.post (API key scope transfers:write + edit lease) | same |
| GET | `/api/v1/vendors` | API key; scope vendors:read; company from key | api.v1.vendors.index (API key scope vendors:read) | same |
| POST | `/api/v1/vendors` | API key; scope vendors:write; company from key | api.v1.vendors.store (API key scope vendors:write) | same |
| DELETE | `/api/v1/vendors/{id}` | API key; scope vendors:write; company from key + edit lease | api.v1.vendors.destroy (API key scope vendors:write + edit lease) | same |
| GET | `/api/v1/vendors/{id}` | API key; scope vendors:read; company from key | api.v1.vendors.show (API key scope vendors:read) | same |
| PATCH | `/api/v1/vendors/{id}` | API key; scope vendors:write; company from key + edit lease | api.v1.vendors.update (API key scope vendors:write + edit lease) | same |
| PUT | `/api/v1/vendors/{id}` | API key; scope vendors:write; company from key + edit lease | api.v1.vendors.update (API key scope vendors:write + edit lease) | same |

### MCP and OAuth routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| GET | `/.well-known/oauth-authorization-server` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/.well-known/oauth-protected-resource` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/.well-known/oauth-protected-resource/mcp/business-actions/{company}` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/.well-known/oauth-protected-resource/mcp/business/{company}` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| DELETE | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| GET | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| OPTIONS | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PATCH | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| POST | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PUT | `/mcp/business` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| DELETE | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| GET | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| OPTIONS | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PATCH | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| POST | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PUT | `/mcp/business-actions` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| DELETE | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| GET | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| OPTIONS | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PATCH | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| POST | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PUT | `/mcp/business-actions/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| DELETE | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| GET | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| OPTIONS | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PATCH | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| POST | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| PUT | `/mcp/business/{company}` | OAuth token; scopes; company section | MCP (OAuth token + scopes + section) | same |
| DELETE | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| OPTIONS | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PATCH | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| POST | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PUT | `/oauth/authorize` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| DELETE | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| OPTIONS | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PATCH | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| POST | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PUT | `/oauth/register` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| DELETE | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| OPTIONS | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PATCH | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| POST | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PUT | `/oauth/revoke` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| DELETE | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| GET | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| OPTIONS | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PATCH | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| POST | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |
| PUT | `/oauth/token` | public metadata or client authentication | OAuth (public metadata / token rules) | same |

### Public, files and account-level staff routes

| Method | Path | Go gate | Laravel requirement | Verdict |
|---|---|---|---|---|
| POST | `/api/lineledger/auth/confirm-password` | staff session; own account | auth/session routes (staff session; own account) | same |
| POST | `/api/lineledger/auth/logout-all` | staff session; own account | auth/session routes (staff session; own account) | same |
| POST | `/api/lineledger/auth/two-factor/confirm` | staff session; own account | auth/session routes (staff session; own account) | same |
| GET | `/api/lineledger/auth/two-factor/status` | staff session; own account | auth/session routes (staff session; own account) | same |
| POST | `/api/lineledger/companies` | staff; authenticated | companies.* (staff; verified company member) | same |
| GET | `/api/lineledger/company-restores` | staff; verified; restore owner check | companies.restore (staff; verified; restore ownership) | same |
| POST | `/api/lineledger/company-restores` | staff; verified; restore owner check | companies.restore (staff; verified; restore ownership) | same |
| DELETE | `/api/lineledger/company-restores/{id}` | staff; verified; restore owner check | companies.restore (staff; verified; restore ownership) | same |
| GET | `/api/lineledger/company-restores/{id}` | staff; verified; restore owner check | companies.restore (staff; verified; restore ownership) | same |
| POST | `/api/lineledger/company-restores/{id}/confirm` | staff; verified; restore owner check | companies.restore (staff; verified; restore ownership) | same |
| GET | `/api/lineledger/company-setup` | staff; verified onboarding | companies.setup (staff; verified onboarding) | same |
| POST | `/api/lineledger/company-setup/chart-preview` | staff; verified onboarding | companies.setup (staff; verified onboarding) | same |
| GET | `/api/lineledger/health/live` | public | public (public route) | same |
| GET | `/api/lineledger/health/ready` | public | public (public route) | same |
| GET | `/api/lineledger/invitations/{token}` | public token; registration/legal gates | invitations.accept (preview/register) (public token; registration switch + legal) | same |
| POST | `/api/lineledger/invitations/{token}/accept` | staff session; invitation token | invitations.accept (staff; verified; token membership) | same |
| POST | `/api/lineledger/invitations/{token}/register` | public token; registration/legal gates | invitations.accept (preview/register) (public token; registration switch + legal) | same |
| GET | `/api/lineledger/oauth/apps` | staff session or OAuth client | OAuth app management/consent (staff session) | same |
| DELETE | `/api/lineledger/oauth/apps/{client}` | staff session or OAuth client | OAuth app management/consent (staff session) | same |
| POST | `/api/lineledger/oauth/consent` | staff session or OAuth client | OAuth app management/consent (staff session) | same |
| GET | `/api/lineledger/public-config` | public | public (public route) | same |
| GET | `/api/lineledger/report-groups/{group}/balance-sheet` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/balance-sheet/export/{format}` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/balance-sheet/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| PUT | `/api/lineledger/report-groups/{group}/balance-sheet/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/cash-flow` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/cash-flow/export/{format}` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/cash-flow/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| PUT | `/api/lineledger/report-groups/{group}/cash-flow/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/income-statement` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/income-statement/export/{format}` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/income-statement/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| PUT | `/api/lineledger/report-groups/{group}/income-statement/sections` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/trial-balance` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/report-groups/{group}/trial-balance/export/{format}` | staff; Reports in every constituent company | report-groups.* (staff; Reports in every constituent company) | same |
| GET | `/api/lineledger/settings/appearance` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/appearance` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/companies` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/inbox-email` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/inbox-email/inbound` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/inbox-email/ocr` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| POST | `/api/lineledger/settings/inbox-email/rotate` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/legal` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/navigation` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/navigation` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/profile` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/profile` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/report-groups` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| POST | `/api/lineledger/settings/report-groups` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| DELETE | `/api/lineledger/settings/report-groups/{group}` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/report-groups/{group}/edit` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/report-groups/{group}/edit` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/security` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| PUT | `/api/lineledger/settings/security/password` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/settings/security/sessions` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| DELETE | `/api/lineledger/settings/security/sessions/{id}` | staff session; own settings/company gate | profile/appearance/security/legal/navigation/companies/report-groups (own settings (varies)) | same |
| GET | `/api/lineledger/support` | staff session; own ticket | support.index/show (staff; own tickets) | same |
| POST | `/api/lineledger/support` | staff session; own ticket | support.index/show (staff; own tickets) | same |
| GET | `/api/lineledger/support/{id}` | staff session; own ticket | support.index/show (staff; own tickets) | same |
| POST | `/api/lineledger/support/{id}/reply` | staff session; own ticket | support.index/show (staff; own tickets) | same |
| GET | `/api/lineledger/verification` | public | public (public route) | same |
| POST | `/csp-report` | public | public (public route) | same |
| GET | `/docs` | public | public (public route) | same |
| GET | `/health/fx` | public | public (public route) | same |
| POST | `/inbound-email/{token}` | public | public (public route) | same |
| POST | `/pay/{slug}/pay` | public | public (public route) | same |
| GET | `/settings` | public | public (public route) | same |
| GET | `/stripe/connect/callback` | public | public (public route) | same |
| POST | `/stripe/connect/callback` | public | public (public route) | same |
| POST | `/stripe/webhook` | public | public (public route) | same |
| GET | `/up` | public | public (public route) | same |
| GET | `/verification/download/{test}` | public | public (public route) | same |
| GET | `/{path...}` | public | public (public route) | same |
| DELETE | `/{slug}/settings/stripe/disconnect` | public | public (public route) | same |

### PocketBase native routes

These are mounted by the PocketBase core router, not by application code. Every application collection in the access manifest is `locked` (nil native CRUD rules) or a restricted projection; `access.ValidateSchema` refuses a boot whose rules drift, and `TestServeStartsOnAFreshVolume` boots the real binary. Superuser-only routes are not reachable by a tenant principal.

| Method | Path | Owner |
|---|---|---|
| GET | `/api/backups` | PocketBase superuser / native collection rules |
| POST | `/api/backups` | PocketBase superuser / native collection rules |
| POST | `/api/backups/upload` | PocketBase superuser / native collection rules |
| DELETE | `/api/backups/{key}` | PocketBase superuser / native collection rules |
| GET | `/api/backups/{key}` | PocketBase superuser / native collection rules |
| POST | `/api/backups/{key}/restore` | PocketBase superuser / native collection rules |
| POST | `/api/batch` | PocketBase superuser / native collection rules |
| GET | `/api/collections` | PocketBase superuser / native collection rules |
| POST | `/api/collections` | PocketBase superuser / native collection rules |
| PUT | `/api/collections/import` | PocketBase superuser / native collection rules |
| POST | `/api/collections/meta/dry-run-view` | PocketBase superuser / native collection rules |
| GET | `/api/collections/meta/oauth2-providers` | PocketBase superuser / native collection rules |
| GET | `/api/collections/meta/scaffolds` | PocketBase superuser / native collection rules |
| DELETE | `/api/collections/{collection}` | PocketBase superuser / native collection rules |
| GET | `/api/collections/{collection}` | PocketBase superuser / native collection rules |
| PATCH | `/api/collections/{collection}` | PocketBase superuser / native collection rules |
| GET | `/api/collections/{collection}/auth-methods` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/auth-refresh` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/auth-with-oauth2` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/auth-with-otp` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/auth-with-password` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/confirm-email-change` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/confirm-password-reset` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/confirm-verification` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/impersonate/{id}` | PocketBase superuser / native collection rules |
| GET | `/api/collections/{collection}/records` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/records` | PocketBase superuser / native collection rules |
| DELETE | `/api/collections/{collection}/records/{id}` | PocketBase superuser / native collection rules |
| GET | `/api/collections/{collection}/records/{id}` | PocketBase superuser / native collection rules |
| PATCH | `/api/collections/{collection}/records/{id}` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/request-email-change` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/request-otp` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/request-password-reset` | PocketBase superuser / native collection rules |
| POST | `/api/collections/{collection}/request-verification` | PocketBase superuser / native collection rules |
| DELETE | `/api/collections/{collection}/truncate` | PocketBase superuser / native collection rules |
| GET | `/api/crons` | PocketBase superuser / native collection rules |
| POST | `/api/crons/{id}` | PocketBase superuser / native collection rules |
| POST | `/api/files/token` | PocketBase superuser / native collection rules |
| GET | `/api/files/{collection}/{recordId}/{filename}` | PocketBase superuser / native collection rules |
| GET | `/api/health` | PocketBase superuser / native collection rules |
| DELETE | `/api/logs` | PocketBase superuser / native collection rules |
| GET | `/api/logs` | PocketBase superuser / native collection rules |
| GET | `/api/logs/stats` | PocketBase superuser / native collection rules |
| GET | `/api/logs/{id}` | PocketBase superuser / native collection rules |
| GET | `/api/oauth2-redirect` | PocketBase superuser / native collection rules |
| POST | `/api/oauth2-redirect` | PocketBase superuser / native collection rules |
| GET | `/api/realtime` | PocketBase superuser / native collection rules |
| POST | `/api/realtime` | PocketBase superuser / native collection rules |
| GET | `/api/settings` | PocketBase superuser / native collection rules |
| PATCH | `/api/settings` | PocketBase superuser / native collection rules |
| POST | `/api/settings/apple/generate-client-secret` | PocketBase superuser / native collection rules |
| POST | `/api/settings/test/email` | PocketBase superuser / native collection rules |
| POST | `/api/settings/test/s3` | PocketBase superuser / native collection rules |
| POST | `/api/sql` | PocketBase superuser / native collection rules |

### Mismatches found

Only rows whose Go gate differs from the Laravel requirement are listed. Everything else in the tables above is `same`.

| Row | Difference | Disposition |
|---|---|---|
| `web.recurring.*` | Go required Customers for invoice schedules and Vendors for bills; Laravel maps `recurring.*` to Customers **and** Vendors, grants either, requires both enabled. Go also failed generation when the generated document's own section was missing. | **Fixed** in item 2. Named tests: `TestRecurringDocumentEitherSectionMatchesLaravel`, `TestRecurringDocumentRequiresEveryMappedSectionEnabled`, `TestRecurringDocumentSectionMismatchStillRefused`. |
| `web.companies.edit` (general settings, branding, members, invitations) | Go required Owner for every read and write. Laravel's page route is any Settings member (view), `company:update` is Owner **and** Admin, `member:update/remove` is Owner only, `invitation:create/cancel` is Owner **and** Admin. The Vue page was unusable for an Admin. | **Fixed** by splitting the company-settings/company-member/invitation gates and adding `can_write` to the settings payload. Named tests: `TestCompanySettingsReadUpdateOwnerAndStaleGuard`, `TestCompanySettingsRoutesRequireTwoFactorAfterMembership`. |
| `web.lists.other-names` | Go accepted the Settings section in addition to Lists; Laravel's route name is `lists.other-names` → Lists only. | **Fixed**. Named test: `TestContactHTTPRoutes` (Settings-only token now 403). |
| `web.lists.items`, `web.lists.item-categories` | Go requires Inventory; Laravel requires Lists. An Inventory-only member can manage the item catalog, a Lists-only member cannot. | **Not fixed — items lane** (brief assigns sales/receipts/deposits/items to check 1). Recorded here. |
| `web.lists.asset-categories` | Go requires Accounting; Laravel requires Lists. | **Not fixed — assets lane** (brief assigns assets to check 2 fixes A). Recorded here. |
| `web.banking.register` | Go uses Accounting; Laravel uses Banking (PA-01). | **Skipped** — the brief excludes the bank register (another worker). |
| `web.migration.*` QuickBooks sub-ledger imports (`import-from-quickbooks/{customers,vendors,items,open-invoices,...}`) | The wizard page is Settings, but Go's per-document handlers add the document section (Customers/Vendors/Inventory/Accounting). A Settings-only operator is refused; a section-only operator can write the import. | **Not fixed — outside this lane's three items.** Recorded; the QuickBooks lane should decide whether the wizard should use the Settings gate throughout. |
| `lists.tax-codes` / `tax-agencies` reads | Go lets Reports read tax codes and agencies; Laravel's list page is Lists. The same rows are read server-side by the Reports tax return forms, so this is a supporting read rather than a new data class. | **Not fixed** — intentional support for `reports.sales-tax` / `tax-returns`; no write is granted to Reports. |
| PocketBase-native CRUD | Framework routes. Every application collection is locked/restricted by `internal/access/manifest.go`; `access.ValidateSchema` fails the boot on drift. | No application change. |

**Authorization changes in this item (both directions):**

- Loosened (now matches Laravel): a Settings-section member who is not Owner may read the company settings page (`GET /settings`, `/branding`, `/members`, `/invitations`); an Admin may save general settings/branding (`PUT /settings`, `/branding`, logo) and create/resend/cancel invitations. A custom Settings member sees `can_write: false` and no save/member controls.
- Tightened: `other-names` no longer accepts Settings-only; member update/remove remains Owner-only; company delete remains Owner-only; every company settings route still requires the 2FA step-up and the edit lease on writes.

---

## 2. PA-14 — recurring documents accept either Customers or Vendors

### What Laravel does

`app/Enums/Section.php:104` maps `recurring.*` to `[Customers, Vendors]`. `EnsureSectionAccess` grants when the member can reach **either**; `EnsureSectionEnabled` 404s unless **both** are enabled. The Livewire form (`resources/views/pages/recurring/⚡form.blade.php`) has no component or save-action section check: `contactOptions()` filters by document role, `termsOptions()`/`itemOptions()`/`accountOptions()`/`taxCodeOptions()` query company-scoped models directly, and `save()` validates role/company only. `RecurringDocumentGenerator::generateOne` runs `SaveInvoice`/`SaveBill`/`InvoicePoster` as a company-bound action, not as a section-gated staff request. So a Vendors-only member can create, edit, open, pause, resume, delete and generate an **invoice** schedule (with customer contacts and income accounts), and a Customers-only member can do the same for a **bill** schedule (with vendor contacts and expense accounts).

### What changed

- `internal/web/recurring_documents.go:56` defines `recurringDocumentSections = [Customers, Vendors]`; `authorizeRecurringDocumentTenant` (`:192`) authorizes any of them and then checks every one with `access.SectionEnabled`, returning the same 404 Laravel's `EnsureSectionEnabled` produces when one is off.
- Every read/write/generate/pause/resume/delete route now uses that tenant guard; writes re-authorize with `policy.AuthorizeInTx(..., recurringDocumentAuthOptions())` inside the transaction (`:275`, `:418`, `:455`). The per-kind section is no longer an authorization input.
- `GET /api/lineledger/companies/{slug}/recurring-documents/options?kind=invoice|bill` (`:214`) reproduces the Livewire component's own queries for a one-section member: active customer **and** vendor contacts, all accounts (with `default_tax_code_id`), items (with income/expense accounts, price and default tax codes), tax codes, active and inactive payment terms, classifications, locations and funds. The Vue form loads this endpoint and falls back to the old per-page option APIs only when a test double does not implement it (`web/src/views/RecurringDocumentsView.vue` `loadDocumentOptions`).
- `internal/ledger/recurring_documents.go` adds `SaveRecurringInvoice`, `PostRecurringInvoice`, `SaveRecurringBill`, `PostRecurringBill`. Interactive staff use the either-section scope; API keys, integrations and workers keep the ordinary per-kind machine scope (`salesARAuthOptions` / `purchasingAPAuthOptions`), so API-key and AI-app rules are unchanged. `internal/maintenance/recurring.go:474-492` now calls those wrappers.
- Contract detail: the schedule template still validates the contact's role for the chosen document type (`applyRecurringDocumentInput`), exactly as Laravel's `Rule::exists(...)->where($contactRole, true)` does. Accounts are still company-scoped by public id; the client keeps Laravel's type filters.

### Tests

`internal/web/postingtest/parity_fixes_2b_test.go`:

- `TestRecurringDocumentEitherSectionMatchesLaravel` — for a Vendors-only member creating an invoice schedule and a Customers-only member creating a bill schedule, exercises every route: list, per-kind list, options, detail, generated, update, generate, pause, resume, delete. Asserts the options payload contains the role contact and the expected account (income for invoice, expense for bill).
- `TestRecurringDocumentRequiresEveryMappedSectionEnabled` — disables Customers platform-wide and asserts the Vendors-only member gets 404 from the list and options routes; re-enabling restores 200.
- `TestRecurringDocumentSectionMismatchStillRefused` — an Accounting-only member gets 403 on list, per-kind list, options and detail; a member of another company gets 404.
- `TestRecurringAuthOptionsKeepMachineScopes` (`internal/ledger`) proves API keys, integrations and workers still receive the ordinary `invoices:write`/`bills:write` scopes and never the either-section staff scope.
- `TestParityRowsRecurringDocuments` was updated where it previously asserted Vendors were refused.

**Newly allowed operations:** a Vendors-only member may list/open/create/update/delete invoice schedules, generate a draft or posted invoice from one, pause/resume it, read its generated documents, and read the recurring option lists (customer contacts, accounts, items, tax codes, terms, classes, locations, funds). Symmetrically a Customers-only member may do all of that for bill schedules. No API v1, MCP, AI-app or portal route was changed.

---

## 3. PA-11 — reconciliation statement auto-fill and in-progress attachments

### What Laravel does

`resources/views/pages/banking/⚡reconcile.blade.php:381-424` accepts `.pdf/.ofx/.qfx/.qbo`, rejects other extensions with a warning, calls `StatementMetadataExtractor::extract`, fills the ending balance **only when the field is blank**, always takes the statement's closing date, and queues the file in `newAttachments`. `:470-490` starts the reconciliation and then uploads the queued file. `:626-665` lets attachments be added while the reconciliation is in progress. The extractor is best effort: an unreadable/image PDF or malformed OFX returns nulls and the user types the values.

### What changed

- `POST /api/lineledger/companies/{slug}/bank-reconciliations/statement-metadata` (`internal/web/bank_reconciliation_statement.go:51`) accepts one statement, validates the extension and content shape, parses it with `internal/bankstatement`, and returns `ending_balance_cents`, `statement_date`, `begin_date`, `currency`, `filename`, `read`. Unreadable files return `read:false` and null values (Laravel's warning path); a CSV/XLSX is refused with Laravel's “Drop a PDF or OFX/QFX statement to auto-fill.” message.
- `POST /bank-reconciliations` now accepts either the old JSON body or `multipart/form-data` with a `payload` JSON field and an optional `file`. With a file, `internal/ledger.BeginBankReconciliationInTx` and `storeBankRecStatementInTx` run in **one transaction** (`internal/web/bank_reconciliation.go:286-326`). If the attachment save or audit append fails, the reconciliation, its adjustment entries and the attachment row roll back; `storeBankRecStatementInTx` also deletes the blob PocketBase wrote before the commit, so a failed request leaves no file. A successful request returns the same session JSON as before.
- The Vue Begin form has a file input, reads the metadata, fills the ending balance only when it is blank, takes the statement date, keeps the file, and submits `beginWithStatement`. A `statement-autofill-notice` reports filled/unreadable/unsupported. `AttachmentsPanel` is now mounted in the in-progress workspace (`document-type="bank_reconciliation"`, `document-id=current.id`), not only on a completed detail. The attachment backend already had a `bank_reconciliation` document type and the Banking parent-section check.
- Parsing bounds: 20 MiB per statement (`bankstatement.DefaultMaxBytes`, shared with the import wizard), a 20-second handler context, a 16 MiB extracted-text cap, `pdftotext`'s existing 60-second process timeout, and a **200-page** `pdftotext -l` cap (`internal/bankstatement/pdf_parser.go:24-28,47,100-102`). OFX parsing is streamed with the same byte/field/transaction caps (`MaxBytes`, `MaxCellBytes`, `MaxTransactions`). Files are never handed to a shell.
- Company scope and section: the metadata route authorizes `SectionBanking`, and the begin path re-authorizes inside the transaction through `BeginBankReconciliationInTx` (`internal/ledger/bank_reconciliation.go:530`). A foreign-company account id or record remains a 404/422 through the existing scoped lookups.

### Tests

- `internal/web/postingtest/bank_reconciliation_statement_test.go` `TestBankReconciliationStatementMetadataAndAtomicAttach`:
  - OFX metadata: closing balance 187550 cents, dates 2026-01-01/2026-01-31, currency CAD.
  - Unreadable PDF: 200, `read:false`, null balance/date.
  - CSV: 422.
  - Multipart begin: 201, one attachment row for the new reconciliation, stored blob exists.
  - Invalid begin: 422, reconciliation and attachment counts unchanged.
  - In-progress attachment upload: 201, second row.
  - Accounting-only member: 403 on metadata and begin; a member of another company: 404 on both.
  The `TestParityRows...` route isolation allowlist now includes the new route.
- `internal/bankstatement/pdf_limits_test.go` `TestPdftotextExtractorCapsPages` asserts the `-l 200` argument and a custom cap; `TestPdftotextExtractorHonorsTimeout` proves a hung converter is killed within the timeout.
- `internal/web/bank_reconciliation_statement_test.go` rejects renamed HTML/binaries and enforces the extension and 20 MiB header size.
- `web/src/views/BankReconciliationsView.test.ts` “reads a dropped statement, keeps typed values, and posts the file with Begin” proves the typed ending balance survives auto-fill, a blank one is filled, the statement date is taken, and `beginWithStatement` receives the file.

### Mutation checks

A full copy of the worktree was made at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/2b-copy` (no `.git`, no `node_modules` for the Go runs; the web run used the worktree's `node_modules` through a symlink). The baseline below passed before any mutation and again after every restore:

```
go test ./internal/web/postingtest ./internal/bankstatement ./internal/web -run \
  'TestRecurringDocument|TestCompanySettingsReadUpdateOwnerAndStaleGuard|TestContactHTTPRoutes|TestBankReconciliationStatement|TestPdftotextExtractor|TestValidateBankRec|TestReadBankRec' -count=1
```

| Fix / safeguard | Mutation in the copy | Named test that failed |
|---|---|---|
| Recurring either-section access | `authorizeRecurringDocumentTenant` reverted to `authorizeSectionRoute(..., Customers)` | `TestRecurringDocumentEitherSectionMatchesLaravel` (Vendors invoice POST 403) |
| Recurring requires both sections enabled | removed the `SectionEnabled` loop | `TestRecurringDocumentRequiresEveryMappedSectionEnabled` (200, want 404) |
| Generation under either section | maintenance reverted to `SaveInvoice`/`SaveBill`/`PostInvoice` | `TestRecurringDocumentEitherSectionMatchesLaravel` (generate 403 for both one-section users) |
| Company settings read for any Settings member | `companySettingsReadAuthOptions` re-added `MinRole: Owner` | `TestCompanySettingsReadUpdateOwnerAndStaleGuard` (Admin read 403) |
| Company settings write permission | service `companySettingsWriteAuthOptions` lost `RequiredPermission: PermUpdateCompany` | `TestCompanySettingsReadUpdateOwnerAndStaleGuard` (direct service write reached validation instead of permission denied) |
| Other names owned by Lists | `otherNameTenant` re-accepted Settings | `TestContactHTTPRoutes` (Settings-only GET 200, want 403) |
| PDF page cap | removed `-l <MaxPages>` and the unused import | `TestPdftotextExtractorCapsPages` (args lacked `-l 200`) |
| PDF process timeout | replaced the caller timeout with the 60s default | `TestPdftotextExtractorHonorsTimeout` (succeeded after 2s) |
| Statement attached in the begin transaction | removed the `storeBankRecStatementInTx` call | `TestBankReconciliationStatementMetadataAndAtomicAttach` (0 attachments) |
| Statement content validation | removed the `validateBankRecStatementBytes` call | `TestReadBankRecStatementHeaderEnforcesExtensionAndSize` (renamed HTML accepted) |
| Statement size limit | removed the `header.Size` check | same test (error no longer the 20 MiB refusal) |
| Unreadable statement warning | forced `read:true` | `.../metadata` (unreadable PDF reported read) |
| Never overwrite a typed ending balance | Vue condition changed to always fill | `BankReconciliationsView.test.ts` “keeps typed values” (`400.00` overwrote `999.00`) |

One mutation initially survived and led to a test improvement: the HTML-content check was only unit-tested on the validator, not through `readBankRecStatementHeader`; the test now parses a real multipart part and asserts the header reader rejects it. A second test bug was found while running the copy: the timeout test's shell wrapper kept the stdout pipe open, so it measured 2s despite the 20ms process timeout; the fixture now uses `exec sleep 2`, and the test passes in 20ms.

---

## Verification (after the last edit)

| Command | Exit |
|---|---|
| `gofmt -l cmd internal migrations` | 0 (no output) |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 (29 `ok` packages, 0 failures) |
| `cd web && npm ci` | 0 |
| `cd web && npm test -- --run` | 0 (130 files, 696 tests) |
| `cd web && npm run typecheck` | 0 |
| `cd web && npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` | 0 (no vulnerabilities) |
| `git diff --check` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `go test -race ./internal/web ./internal/web/postingtest ./internal/bankstatement ./internal/companies ./internal/ledger ./internal/maintenance ./cmd/lineledger -count=1 -timeout=90m` | 0 |

No migration was added, so neither `migrations/migrations_test.go` list, `internal/backup/schema_fields.go`, the access manifest, nor `schema-map.yaml` changed.


## Review corrections

- The user approved these permissions on 2026-11-29 ("A"): Laravel's settings, invitation and recurring document rules, except that the AI-write switch stays owner-only. An admin who changes it in either direction gets a 403, in the service, so no route can bypass it.
- Laravel shows `companies.edit` to every member (its route has no section). Here it keeps the Settings section.

## Review corrections

- The edit lock of a recurring document still needed the section of its own kind, so a Vendors member could not open the editor of an invoice schedule (and the reverse). It now follows the same either-section rule, with both sections enabled.
- The recurring form's lists have no row limit (contacts stopped at 500).
- A read-only Settings member no longer takes the company edit lock, and the Save button is disabled for them.
- The statement attachment's audit row carries the request details.
- Decided by the user: the AI-write switch stays owner-only.
- 13 of the reviewer's 38 deliberate breaks survived. Most were permission rules: the tests' admin had not passed the two-factor check, so the refusal they saw was not the permission rule. `TestCompanySettingsPermissionTable` tries every settings route as owner, admin, Settings member, Lists member and accountant, all confirmed. The rules enforced twice (member removal, company deletion, the lock's company check) fail only when both copies are broken. The cleanup after a failed begin runs only when the commit itself fails and has no test.
- `TestFailedJobAlertFallsBackAndRechecksAtSend` failed during the first minute of every hour.
