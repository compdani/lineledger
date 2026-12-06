# Leftovers lane F — onboarding, payroll, statements, Airy pages and period override

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-f437a2eb-5227bc8ac2bac99a`
Branch: `t3/port-onboarding-payroll-prints`
Base commit: `d3d99208 feat(pocketbase): contact pages, account merge, closed-period override, lists and sales layouts`
No commits, pushes, stash or resets. US only, English only. Only this worktree was edited.

## 1. Companies onboarding (`feature.companies-onboarding`)

Compared Laravel's eight-step `welcome.setup-wizard` with `web/src/views/CompanySetupView.vue` and `internal/companies`: organization info, organization type and contribution method, industry plus standard/copy/minimal chart mode, industry-recommended feature toggles, sales tax and tax number, fresh/QuickBooks import/restore, live chart review and confirm, plus the picker, restore, invitation acceptance and owner settings pages.

Delivered before this lane and verified here: the complete eight-step wizard, US-only region/currency/fiscal/timezone options, ownership of a copied source restricted to live memberships, the one-transaction company creation with US chart and lookups, creator owner membership and current-company switch, legal-acceptance and verified-staff onboarding gates, restore ownership, and invitation rules (accepted/expired/cancelled/wrong email/role/sections).

Gaps closed here:

- Completed step chips are buttons that jump back exactly like Laravel's `jumpTo`; forward movement still goes through validation. The wizard validates the name/region, chart-source and tax-number steps before advancing, as the native selects and date input already constrain the remaining answers. The mutation that enables forward chips fails `CompanySetupView.test.ts` — `jumps back to a completed step but never forward`.
- The sales-tax step validates the tax number length before advancing, matching Laravel's per-step `rulesForStep`; the start date and import mode are already native constrained inputs and are revalidated by the server. The tax-number mutation fails `validates the tax number before leaving the sales tax step`.
- Creation now wires the system Inventory Asset and Cost of Goods Sold accounts onto `companies.default_inventory_asset_account` / `default_cogs_account`, as `CompanyObserver::setInventoryDefaults` does. Without it a new company could not post inventory by its company-default columns. Test `TestUSCompanyCreationSeedsLaravelGoldenDefaults` fails when the wiring is mutated away.
- Restore still hands off to `/companies/restore` and invitation acceptance remains its own page, exactly where Laravel redirects; no mid-wizard restore or invitation path was invented.

Remaining differences outside the onboarding acceptance: the company settings screen does not yet expose Laravel's `auto_apply_customer_credits`, `warn_duplicate_bill_no`, `require_two_factor`, locale, company registration number or AI-narration switch; the Airy payment schedule is absent because the port has no payment-request collection. These are settings/reporting backlog rows, not first-run setup.

## 2. Generic payroll (`feature.payroll`)

Compared every Laravel payroll page (`payroll.index`, employees index/form, pay-runs index/form/show, schedules, time entries, time-off policies/requests, staff calendar, payroll settings and the register report) with the Go services and Vue screens. Pay-stub PDF, payroll cheque issue/void, the payroll cheque print route and all three time-off notifications were already present on this base:

- `TimeOffRequestSubmitted` is queued by `SubmitOwnTimeOffRequest` in the same transaction, deduped per request/recipient, sent to the designated approver or every active Payroll member, and rechecked at send. Tests `TestEmployeePortalTimeOffBalancesSubmissionAndNotice`, `TestEmployeePortalLifecycleAndNoApproverFallback` and `TestTimeOffSubmittedNoticeUsesLaravelText`.
- `GET /api/lineledger/companies/{slug}/payroll-cheques/{id}/print` renders the shared reporting cheque document. Test `TestWebPayrollChequesPrintRow`.

Gap closed here: the pay-run detail did not expose Laravel's **Write cheques** action even though the Go `issue-cheques` action existed. Added `issuePayrollCheques` to the payroll client, a starting-number + bank-account form on `PayRunsView`, and the reload of the run and cheque list. Tests `PayRunsView.test.ts` — `writes cheques for a posted pay run from the chosen bank account` — and `payroll/api.test.ts` — `issues payroll cheques from a starting number and bank account`. Mutating the endpoint or hiding the form fails those named tests.

Remaining difference: Laravel's line-level CPP/EI/federal/provincial tax overrides are Canadian payroll tax and stay out of the US generic scope.

## 3. Customer statement preview, item category delete and Airy invoice

- `CustomerStatementView` now renders the on-screen table from Laravel's `StatementColumns` registry: fixed columns always show, the Columns picker adds/removes optional columns in registry order for both open-invoices and activity statements, summary rows keep their label and balance, and the footer says Total due/Balance due/Credit balance. The picker previously changed only the PDF. Mutation showing every column fails `CustomerStatementView.test.ts` — `changes the on-screen table when the column picker changes`.
- Item categories gain a Delete button in the editor, sending the item_categories lease to the existing `DELETE /reference-lists/item-categories/{id}` route. The server's Laravel rule stays: an item or sub-category in use refuses the delete, another company's id is 404, and a non-Lists section is 403. Tests `TestItemCategoryHierarchyAndTaxAuthorityCatalog` and `SettingsListsView.test.ts` — `deletes an unused item category under the editor lease`; mutating the button handler fails that test.
- Airy invoice (`printAiryInvoice`) now prints the same sections as `pdf/invoices/airy.blade.php`: invoice-to and ship-to, invoice meta (due date, terms, P.O. #, rep), the shipping band, Activity lines with the item above its description, the customer message and payment instructions, the tax number and the balance-led totals breakdown. The footer is reserved in the bottom page margin and repeated on every page, and the totals move to a new page as one block. Test `TestAiryFooterPrintsInEveryPageMarginAndTotalsStayTogether`; mutating the footer reservation, the page-break check or the ship-to block each fails that test.

## 4. Closed-period override on all thirteen Laravel forms

Laravel's `HandlesPeriodLockOverride` wraps: bill-payments, bills, cheques, credit-memos, deposits, expenses, invoices, journal, customer receipts, reimbursements, sales receipts, transfers and vendor credits. The Go path pattern already matched every one of the thirteen **post** actions and the combined save actions.

Tests added, against the live `httptest` server with stored results:

- `TestPeriodOverrideSavesAndPostsEveryLaravelForm` creates a draft for each of the thirteen forms, locks the books in warn mode, proves each post is refused without the override, accepted with the one-use grant, and writes exactly one `period.lock_overridden` audit row whose payload carries that form's path and date. A void remains refused because it is not a save/post action.
- `TestPeriodOverrideSaveActions` does the same for the save buttons that post in Laravel: bill payments, deposits and cheques.
- `TestPeriodOverrideJournalSaveChanges` covers Laravel's journal **save changes**, a `PATCH` of a posted entry. It was the one form whose path the method guard did not match. The guard now accepts PATCH for `/journal-entries/{id}` only; the password/warn rules, one-use grant, expiry, company/session/mode/lock-date binding, role recheck and audit rule are unchanged. Mutating either the PATCH method branch or its form check fails this named test.

No form remains unmatched. The existing `TestPeriodOverrideNeedsThePasswordAndIsAudited` still proves block-mode password, member refusal, one-use, company isolation and non-interactive service refusal.

## Authentication and authorization

- No authentication or authorization rule was weakened. The only access change is that the existing closed-period middleware now also considers PATCH for the journal save path; it still requires the same one-use grant and rechecks the live role in the posting transaction.
- Item-category delete uses the existing Lists-section gate, same-company lookup and item_categories edit lease.
- Payroll write cheques uses the existing Payroll-section gate and ledger service.

## Migrations, backups and audit

No migration was needed. No collection, field or backup classification changed. No new audit action or payload key was added; the tests exercise the existing `period.lock_overridden` action with its existing `mode`, `lock_date`, `dates`, `form`, `action` and `confirmation` keys.

## Manifest rows edited

`feature.companies-onboarding`, `feature.payroll`, `web.companies.setup`, `web.pay-runs.show`, `web.customers.statement`, `web.lists.item-categories`, `web.invoices.print` and `feature.general-ledger`. Each received one `note`; no other row was changed.

## Verification (real exit codes)

- `gofmt -l cmd internal migrations` → no output.
- `go vet ./...` → exit 0.
- `go test ./... -count=1 -timeout=60m` → exit 0 (all packages).
- `go test -race ./internal/reporting ./internal/companies ./internal/web ./internal/web/postingtest -count=1 -timeout=60m` → exit 0.
- `cd web && npm test` → 127 files, 659 tests passed; `npm run typecheck` and `npm run build` → exit 0.
- `python3 migration/check_parity_manifest.py` → PASS (626 implemented, 2 in progress, 8 planned, 40 retired).
- `python3 migration/check_schema_map.py` → PASS (158 tables, 144 models, 63 mapped posting columns).
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` → No vulnerabilities found.
- `git diff --check` → exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` → exit 0.

## Mutation checks (copy outside the worktree)

Each mutation was applied alone in `/private/var/folders/.../opencode/lineledger-mutants`, the named test was run, and the file was restored before the next mutation. No mutant failed to compile and every one ran against the passing baseline.

| Safeguard mutated | Named test that failed |
| --- | --- |
| Airy footer no longer reserved/drawn | `TestAiryFooterPrintsInEveryPageMarginAndTotalsStayTogether` |
| Airy totals page-break disabled | `TestAiryFooterPrintsInEveryPageMarginAndTotalsStayTogether` |
| Airy ship-to block hidden | `TestAiryFooterPrintsInEveryPageMarginAndTotalsStayTogether` |
| Inventory/COGS defaults not saved on create | `TestUSCompanyCreationSeedsLaravelGoldenDefaults` |
| Closed-period PATCH method removed | `TestPeriodOverrideJournalSaveChanges` |
| Closed-period journal-save form check removed | `TestPeriodOverrideJournalSaveChanges` |
| Statement preview column filter removed | `CustomerStatementView.test.ts` — `changes the on-screen table when the column picker changes` |
| Item-category Delete click disabled | `SettingsListsView.test.ts` — `deletes an unused item category under the editor lease` |
| Payroll issue-cheques URL changed | `payroll/api.test.ts` — `issues payroll cheques from a starting number and bank account` |
| Payroll write-cheques form hidden | `PayRunsView.test.ts` — `writes cheques for a posted pay run from the chosen bank account` |
| Wizard forward step chip enabled | `CompanySetupView.test.ts` — `jumps back to a completed step but never forward` |
| Wizard tax-number validation removed | `CompanySetupView.test.ts` — `validates the tax number before leaving the sales tax step` |

## Not done / remaining

- Company settings backlog: `auto_apply_customer_credits`, `warn_duplicate_bill_no`, `require_two_factor`, locale, company registration number and AI-narration switch are not exposed in the port's company settings screen.
- Airy payment schedule is not printed because the port has no invoice payment-request collection.
- Payroll line-level tax overrides remain Canadian-only and out of scope.
