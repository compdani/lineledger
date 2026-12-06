# API v1 and AI tool parity fixes

No change grants a key, app, role, or company member additional access. The password step-up and owner-only AI write switch were preserved.

## P7-01 — AI document currency and rate

- **Laravel source** — The invoice and bill proposal tools stage the contact and document fields without a currency override. `ConfirmProposalTool::commitInvoice` and `commitBill` run `SaveInvoice::resolveCurrencyCode` and `SaveBill::resolveCurrencyCode` with the live contact. `InvoicePoster::lockRate` and `BillPoster::lockRate` resolve as of the document date on posting. The save/post actions respect a configured foreign contact even when the multi-currency UI toggle is off.
- **Fix** — Removed the explicit home-currency override and passed the invoice customer message through the same save call. The preview shows document currency and, for a foreign posting, the rate and converted total from the same company-scoped stored-rate lookup as the posters. Drafts leave the rate unlocked. Missing rates remain visible in the preview and a posting fails atomically if a rate is still missing. Laravel can fetch from its rate provider and confirms against live data. Go uses stored rates and keeps its existing fresh-approval rule when the live preview changes. Expense and journal proposals both hand off the same date, memo, debit/credit lines and post flag they preview, as in Laravel. A proposed bill is specifically a vendor bill in both implementations.
- **Tests** — `TestDocumentProposalsUseContactCurrencyAndPostingRate` covers invoice and bill drafts and postings, a different tenant's rate, a missing rate, and changes to the contact currency and posting rate before confirmation. `TestWriteToolsUseScopedAccountsAndPostingLocks` covers cross-company references for all proposal types.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).

## P7-02 — Bill type on update

- **Laravel source** — `UpdateBillRequest::rules` derives the required contact role from the route-bound bill. `SaveBill::handle` sets the type only when it creates a bill.
- **Fix** — PUT and PATCH use the company-scoped stored type for the ledger save and its contact-role check. The request's `bill_type` has no effect on an existing bill.
- **Tests** — `TestBillUpdatePreservesReimbursementTypeAndContactRole` covers an omitted or conflicting type, a vendor-only contact, and another company's employee.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).

## P7-03 — Create-only fields on update

- **Laravel source** — The Store and Update requests below supply `validated()` to their resource controllers. The table lists every pair, including nested rules.
- **Fix** — Invoice, bill, bill payment, and credit memo updates discard their create-only number and post flag before type validation. Bill and bill payment updates also discard the create-only type. Transfers retain their editable number and ignore the create-only post flag.
- **Tests** — `TestDocumentUpdateIgnoresCreateOnlyFields` exercises PATCH and PUT, including wrong types for excluded fields. `TestBillUpdatePreservesReimbursementTypeAndContactRole` covers company and contact scope.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).

| Store/Update pair | Both | Store only | Update only | Go comparison |
| --- | --- | --- | --- | --- |
| Account | `cash_flow_activity` `code` `currency_code` `default_tax_code_id` `description` `is_active` `name` `parent_id` `subtype` | — | — | Matches both Go write field sets. |
| AssetCategory | `default_accumulated_depreciation_account_id` `default_asset_account_id` `default_depreciation_expense_account_id` `default_useful_life_months` `description` `is_active` `name` | — | — | Matches both. |
| Asset | `accumulated_depreciation_account_id` `acquired_date` `asset_account_id` `asset_category_id` `cost_cents` `depreciation_expense_account_id` `description` `disposal_notes` `disposed_at` `in_service_date` `is_active` `location` `name` `notes` `salvage_value_cents` `serial_number` `status` `useful_life_months` | `asset_no` | — | Go already ignores asset_no on update. |
| BankReconciliation | — | `account_id` `ending_balance_cents` `interest_earned` `interest_earned.account_id` `interest_earned.cents` `interest_earned.date` `service_charge` `service_charge.account_id` `service_charge.cents` `service_charge.date` `statement_date` | `marked_line_ids` `marked_line_ids.*` | Matches separate begin and update bodies. |
| BillPayment | `amount_cents` `applications` `applications.*.amount_cents` `applications.*.bill_id` `contact_id` `memo` `paid_from_account_id` `payment_date` `payment_method_id` `reference` | `payment_no` `payment_type` `post` | — | Ignored create-only fields on update. Go also exposes spec-declared currency_code, fx_rate, funding_amount_cents on both. |
| Bill | `bill_date` `contact_id` `due_date` `lines` `lines.*.account_id` `lines.*.description` `lines.*.item_id` `lines.*.quantity` `lines.*.secondary_tax_code_id` `lines.*.tax_code_id` `lines.*.unit_price_cents` `memo` `terms_id` `vendor_reference` | `bill_no` `bill_type` `post` | — | Ignored create-only fields on update and used the stored type. |
| Cheque | `bank_account_id` `cheque_date` `cheque_no` `lines` `lines.*.account_id` `lines.*.amount_cents` `lines.*.contact_id` `lines.*.description` `lines.*.secondary_tax_code_id` `lines.*.tax_code_id` `memo` `payee_address` `payee_address.city` `payee_address.country` `payee_address.line1` `payee_address.line2` `payee_address.postal_code` `payee_address.region` `payee_contact_id` `payee_name` | `post` | — | Same field set. Go already reads post only on create. The committed handler requires cheque_no on both create and update. |
| Contact | `account_no` `billing_address` `billing_address.city` `billing_address.country` `billing_address.line1` `billing_address.line2` `billing_address.postal_code` `billing_address.region` `company_name` `default_expense_account_id` `default_income_account_id` `default_tax_code_id` `default_terms_id` `display_name` `email` `first_name` `invoice_emails_enabled` `is_active` `last_name` `notes` `phone` `reminder_emails_enabled` `shipping_address` `shipping_address.city` `shipping_address.country` `shipping_address.line1` `shipping_address.line2` `shipping_address.postal_code` `shipping_address.region` `tax_number` | — | — | Matches both across all three roles. |
| CreditMemo | `contact_id` `credit_memo_date` `lines` `lines.*.account_id` `lines.*.description` `lines.*.item_id` `lines.*.quantity` `lines.*.secondary_tax_code_id` `lines.*.tax_code_id` `lines.*.unit_price_cents` `memo` `sales_rep_id` | `credit_memo_no` `post` | — | Ignored create-only fields on update. |
| Deposit | `bank_account_id` `deposit_date` `deposit_no` `lines` `lines.*.account_id` `lines.*.amount_cents` `lines.*.contact_id` `lines.*.customer_receipt_id` `lines.*.description` `memo` | `post` | — | Matches both. Go already reads post only on create. |
| Invoice | `contact_id` `customer_po` `due_date` `form_style_id` `invoice_date` `lines` `lines.*.account_id` `lines.*.description` `lines.*.item_id` `lines.*.quantity` `lines.*.secondary_tax_code_id` `lines.*.tax_code_id` `lines.*.unit_price_cents` `memo` `sales_rep_id` `terms_id` | `invoice_no` `post` | — | Ignored create-only fields on update. |
| Item | `cogs_account_id` `default_price_cents` `default_secondary_tax_code_id` `default_tax_code_id` `description` `expense_account_id` `income_account_id` `inventory_asset_account_id` `is_active` `name` `opening_cost_cents` `opening_qty` `reorder_point` `sku` `track_inventory` | — | — | Matches both. Opening balances are applied by the existing item service. |
| JournalEntry | `entry_date` `entry_no` `lines` `lines.*.account_id` `lines.*.contact_id` `lines.*.credit_cents` `lines.*.currency_code` `lines.*.debit_cents` `lines.*.foreign_credit_cents` `lines.*.foreign_debit_cents` `lines.*.fx_rate` `lines.*.memo` `lines.*.tax_code_id` `memo` | `post` | — | Matches both. Go already reads post only on create. |
| PaymentMethod | `is_active` `is_card` `is_cheque` `name` | — | — | Matches both. |
| PaymentTerm | `days` `is_active` `name` | — | — | Matches both. |
| Receipt | `amount_cents` `applications` `applications.*.amount_cents` `applications.*.invoice_id` `contact_id` `deposit_to_account_id` `memo` `payment_method_id` `receipt_date` `reference` | `post` `receipt_no` | — | Go now ignores receipt_no and post on update. Go also exposes spec-declared currency_code, fx_rate, funding_amount_cents on both. |
| SalesOrder | `contact_id` `customer_message` `expected_date` `lines` `lines.*.account_id` `lines.*.description` `lines.*.item_id` `lines.*.quantity` `lines.*.secondary_tax_code_id` `lines.*.tax_code_id` `lines.*.unit_price_cents` `memo` `order_date` `terms_id` | — | — | Matches both. |
| StockAdjustment | `adjustment_date` `lines` `lines.*.item_id` `lines.*.notes` `lines.*.qty_change` `lines.*.unit_cost_cents` `notes` `reason` | `adjustment_no` `post` | — | The committed stock adjustment handler validates adjustment_no and post only on create. |
| TaxAgency | `is_active` `name` `payable_account_id` `registration_number` | — | — | Matches both. |
| TaxCode | `agency_id` `applies_to` `code` `is_active` `is_recoverable` `name` `rate_basis_points` | — | — | Matches both. |
| TaxReturnPayment | `bank_account_id` `commission_account_id` `commission_cents` `direction` `interest_account_id` `interest_cents` `net_amount_cents` `notes` `payment_date` `payment_method_id` `penalty_account_id` `penalty_cents` `reference` | `payment_no` `post` `tax_return_id` | — | Go already preserves the number on update. The API now ignores tax_return_id and post on update. |
| TaxReturn | `adjustments` `adjustments.*.account_id` `adjustments.*.amount_cents` `adjustments.*.kind` `adjustments.*.memo` `excluded_journal_line_ids` `excluded_journal_line_ids.*` `filing_reference` `notes` `period_end` `period_start` `tax_agency_id` | `tax_return_no` | — | Go already preserves the number. The shared filing DTO also accepts input adjustment ids, which the service overwrites. |
| Transfer | `from_account_id` `from_amount_cents` `memo` `to_account_id` `to_amount_cents` `transfer_date` `transfer_no` | `post` | — | Ignored post on update. transfer_no remains writable under both requests. |

## P7-04 — Unvalidated request fields

- **Laravel source** — The API invoice, bill, journal, tax return, receipt and stock adjustment controllers pass FormRequest `validated()` data to their save actions. Each request enumerates the writable fields.
- **Fix** — API v1 decodes only exact declared JSON field names from the existing request DTOs. It validates the entire object before filtering, including unknown objects and create-only fields, so repeated keys, trailing values, wrong types on accepted fields and oversized bodies still fail. Tax adjustment input has an explicit field set that omits server-assigned adjustment IDs. Staff API-key provisioning keeps strict unknown-field handling.
- **Tests** — `TestDocumentBodyIgnoresUnvalidatedFields` checks ignored read-only, internal, nested, and cross-company fields. `TestDocumentBodyRejectsInvalidJSON` checks duplicates (including escaped names and ignored objects), trailing data, wrong types and size. `TestDocumentUpdateIgnoresCreateOnlyFields` covers operation-specific filtering.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).

## P7-05 — Quantity bounds and formatting

- **Laravel source** — The invoice, bill, and sales-order Store and Update requests require numeric quantities greater than zero and at most 1,000,000. The invoice and bill line models cast quantity to `decimal:4`. The tax calculator uses the quantity rounded to four decimal places for cents arithmetic.
- **Fix** — Invoice, bill and sales-order requests accept a JSON number or decimal string, validate the bound before rounding, and use the same four-place decimal representation for storage and line totals. The invoice and bill projections also format legacy stored quantities.
- **Tests** — `TestInvoiceAndBillQuantityMatchesLaravel` covers zero, a negative numeric quantity, a value just over the upper bound, a wrong type, rounding, and the maximum on update.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).

## P7-06 — Sales document line account

- **Laravel source** — `StoreInvoiceRequest`, `UpdateInvoiceRequest`, `StoreCreditMemoRequest` and `UpdateCreditMemoRequest` all require `lines.*.account_id` even when `item_id` is present. OpenAPI lists the same field as required.
- **Fix** — Both API document families validate the line account unconditionally. The API also requires unit_price_cents, preserves an explicit zero, and leaves catalog defaults available to existing native callers.
- **Tests** — `TestSalesDocumentsRequireAccountWithItem` rejects a line naming a valid item without an account, then accepts the same item with an explicit account. `TestV1BodyIDsAnswerExactlyLikeMissingIDs` checks foreign references.
- **Mutations** — Done in the continuation run: each rule below was broken in turn and its named test failed, then the code was restored (see the mutation table at the end of this file).


## P7-07 — Bank reconciliation completer

- **Laravel source** — `BankReconciliationController.php:113` calls `BankReconciliationService::complete` with the reconciliation. The optional user defaults to null at `app/Services/Reconciliation/BankReconciliationService.php:128` and supplies the nullable ID at line 173.
- **Result** — The Go v1 result already matches API-key completion in `internal/apiv1/bank_reconciliations.go:148`. Staff still stamp their PocketBase user ID in `internal/ledger/bank_reconciliation.go:981`. The v1 schema expects a numeric Laravel user ID and the Go staff collection uses string IDs, so staff-completed records also project null. This change adds no synthetic ID mapping.
- **Test** — `TestBankReconciliationsV1LifecycleAndParity` checks that the API completion timestamp is present and the user is null.

## P7-08 — Validation field keys and messages

- **Laravel source** — The invoice, credit memo, bill and receipt FormRequests constrain body IDs to the current company. The document requests require line quantities and prices, and the framework includes the first validation message and the remaining count.
- **Fix** — Validate body references in the authorized transaction and return field keys for the specific contact, terms, form style, account, item or tax code that failed. Foreign and missing IDs yield the same rejection. Document dates and ordering errors identify their request field. A response shows a field message and the additional error count. Map-backed Go validations choose the first message in deterministic key order. Where Laravel orders rule declarations differently, the summary may pick a different message when several fields fail.
- **Tests** — `TestInvoiceValidationNamesCompanyScopedReferences` checks the exact summary and error map for one and two invalid IDs in a populated second company. `TestV1BodyIDsAnswerExactlyLikeMissingIDs` compares foreign and nonexistent IDs.

## P7-09 — Served OpenAPI description

- **Laravel source** — `resources/api/openapi.yaml` contains the original description. Go filters the embedded spec before serving it.
- **Fix** — The Go-served description uses explicit resource abilities and describes its actual Retry-After header. The create-only document numbers are enforced by P7-03.
- **Test** — `TestOpenAPIServesOnlyMountedV1Operations` checks the rendered description. `TestOpenAPIRequestFieldsMatchHandlers` covers the decoded field sets.

## P7-10 — OAuth lifetime

- **Laravel source** — `app/Providers/AppServiceProvider.php:158` configures 15-day access tokens.
- **Result** — `internal/oauth/service.go:57` retains the documented Go security policy of five-minute codes, 15-minute access tokens and 30-day rotating refresh tokens. Extending bearer-token usability to 15 days would weaken authentication, which the shared brief prohibits.
- **Test** — `TestOAuthCredentialLifetimesAndDiscovery` asserts the configured lifetimes against issued credentials.

## P7-11 — MCP currency formatting

- **Laravel source** — `app/Support/Money.php:125` formats currency through the US-English ICU formatter.
- **Fix** — MCP uses the US-English currency symbol and currency precision while keeping the cents arithmetic integral. The formatter serves both read tools and proposal previews.
- **Test** — `TestMoneyUsesUSCurrencyPresentation` covers USD, CAD, EUR, GBP and JPY, including sign, grouping and zero-decimal rounding.

## P7-12 — MCP company profile filing details

- **Laravel source** — `app/Support/Mcp/CompanyProfilePresenter.php:109` presents the contribution method for nonprofit organization types and the no-CRA-return line for US companies.
- **Fix** — The shared tool and resource presenter shows both details as applicable.
- **Tests** — `TestCompanyProfileShowsUSFilingAndContributionMethod` covers restricted fund, deferral, default deferral and a for-profit entity. `TestReferenceResourcesMatchTools` checks that the resource uses the same presentation.

## P7-13 — Signed invoice discounts in MCP

- **Laravel source** — `app/Mcp/Tools/Write/ProposeInvoiceTool.php:67` parses a signed unit price via `ProposesWrites` and `Money::tryFromString`.
- **Fix** — An invoice proposal accepts a negative price line and still requires a positive invoice total. The existing bill price validation applies to bill proposals.
- **Test** — `TestInvoiceProposalAcceptsDiscountLines` confirms and verifies the posted total for a $100 line and a $10 discount. It also rejects a net credit.

## Additional API rows reviewed

- **Cheques (six)** — `StoreChequeRequest`, `UpdateChequeRequest`, `ChequeResource`, `ChequeController`, and `SaveCheque`. The committed decoder requires a cheque number, and `internal/ledger/v1_banking.go:289` already soft-deletes drafts. The shared number generator remains in place. The decoder now rejects an explicit null payee address. `TestChequesV1LifecycleTaxAndControls` covers the required input shape and lifecycle.
- **Deposits (six)** — `StoreDepositRequest`, `UpdateDepositRequest`, `DepositResource`, `DepositController`, and `SaveDeposit`. The v1 FormRequests expose customer receipts. The sales receipt picker remains a staff feature. Receipt lines now validate optional account and contact IDs and omit both manual fields when recording the receipt, as `SaveDeposit` does. `TestDepositsV1LifecycleFiltersAndRollback` uses an actual foreign account and a second submission with a valid account and contact.
- **Items (five)** — `StoreItemRequest`, `UpdateItemRequest`, `ItemResource`, `ItemController`, and `SaveItem`. Type derives from tracking and the opening adjustment remains one-time when tracking first starts. The API rounds reorder and opening quantities to the stored four places and refuses fraction syntax in numeric inputs. `TestItemValidationTenantScopesAndServerManagedFields` and `TestItemOpeningBalancePostsStockAndJournal` cover the validation and posting path.
- **Receipts (six)** — `StoreReceiptRequest`, `UpdateReceiptRequest`, `ReceiptResource`, `ReceiptController`, and `SaveCustomerReceipt`. An update ignores the receipt number and post flag. Create applications require posted or partial invoices belonging to the customer, and update also allows paid invoices. The amount of each application is bounded before summing. The existing documented currency and funding fields stay available. `TestDocumentUpdateIgnoresCreateOnlyFields` and `TestDocumentValidationErrorsAreKeyedLikeLaravel` cover these paths.
- **Tax return payments (six)** — `StoreTaxReturnPaymentRequest`, `UpdateTaxReturnPaymentRequest`, `TaxReturnPaymentResource`, `TaxReturnPaymentController`, and `SaveTaxReturnPayment`. The API requires the net amount including when it is explicitly zero and validates the company and subtype of the bank plus supplied relation IDs. Updates ignore a replacement return, number and post flag. `TestTaxReturnPaymentV1DirectionAccountsAndBounds` checks the exact ledger amounts and submits a different valid filed return in the same company.
- **Committed stock adjustments** — `internal/apiv1/stock_adjustments.go` was taken from efdd4b1b after applying the earlier patch. It already disregards create-only fields on update and picks up the shared body decoder. Its reasons and line representation were retained.

## Continuation run (efdd4b1b + check7b patch)

- Reviewed the patch against Laravel again: `Store/UpdateReceiptRequest` (create allows posted/partial applications, update also paid, same-customer check), `SaveDeposit.php:82-94` (a receipt line stores only the receipt, description and receipt amount, so clearing the manual account/contact matches), `Store/UpdateTaxReturnPaymentRequest` (net amount required including zero, filed return and bank subtype on create, create-only return/number/post on update, penalty/commission outgoing-only), `CompanyProfilePresenter.php:109-141` and `ContributionMethod::label()` (contribution labels and the no-CRA-return line), and `BankReconciliationController::complete` (it passes no user, so an API-key completion leaves `completed_by_user_id` null in Laravel too; P7-07 is therefore already satisfied for the v1 path and no synthetic staff ID was added).
- Retained committed behaviour since 4978d339 was confirmed present and untouched by this patch: stock adjustment reasons/class/location in `internal/apiv1/stock_adjustments.go`, either-section recurring documents in `internal/web/recurring_documents.go`, the shared `ledger.NextChequeNumber` in `internal/ledger/cheque_number.go` (used by `banking.go` and `document_refund.go`), soft-deleted draft cheques in `internal/ledger/v1_banking.go`, and the account/PDF changes (no files from those commits are modified by this patch except the API cheque decoder's explicit-null payee address rejection).
- No API key ability or AI app scope was widened: the patch does not touch `internal/access`, `internal/apiv1/keys.go` or `internal/oauth`; staff API-key provisioning still decodes strictly (`internal/apiv1/routes.go`, key creation).

## Mutation results (continuation run)

Each break was applied alone, the named test run, and the file restored; every test failed under its break and passed after restore. 15 of 15 caught, no survivors.

| Break | Test that failed |
| --- | --- |
| MCP invoice saved with the home currency again | `TestDocumentProposalsUseContactCurrencyAndPostingRate` |
| Bill update decodes the type from the body again | `TestBillUpdatePreservesReimbursementTypeAndContactRole` |
| `invoice_no` accepted on invoice update again | `TestDocumentUpdateIgnoresCreateOnlyFields` |
| Unknown JSON fields rejected again | `TestDocumentBodyIgnoresUnvalidatedFields` |
| Zero document quantity allowed again | `TestInvoiceAndBillQuantityMatchesLaravel` |
| Invoice line with only an item allowed again | `TestSalesDocumentsRequireAccountWithItem` |
| Company-scoped reference validation skipped | `TestInvoiceValidationNamesCompanyScopedReferences` |
| Receipt creation accepts a paid invoice again | `TestDocumentValidationErrorsAreKeyedLikeLaravel` |
| Deposit receipt line keeps its manual account/contact | `TestDepositsV1LifecycleFiltersAndRollback` |
| Item quantity over four decimals rejected instead of rounded | `TestItemValidationTenantScopesAndServerManagedFields` |
| `tax_return_id` accepted on tax payment update again | `TestTaxReturnPaymentV1DirectionAccountsAndBounds` |
| MCP money falls back to the currency code prefix | `TestMoneyUsesUSCurrencyPresentation` |
| Company profile CRA filing line dropped | `TestCompanyProfileShowsUSFilingAndContributionMethod` |
| MCP invoice proposals reject negative prices again | `TestInvoiceProposalAcceptsDiscountLines` |
| Served OpenAPI description left uncorrected | `TestOpenAPIServesOnlyMountedV1Operations` |

## Verification (continuation run, all exit 0)

`gofmt -l cmd internal migrations` (no output), `go vet ./...`, `go test ./... -count=1 -timeout=60m` (no failures), focused `go test ./internal/apiv1/ ./internal/mcp/ ./internal/oauth/ -count=1`, in `web`: `npm ci`, `npm test` (740 passed), `npm run typecheck`, `npm run build`, `python3 migration/check_parity_manifest.py` (PASS, 143/143 API operations), `python3 migration/check_schema_map.py` (valid), `git diff --check`, `go test ./cmd/lineledger -run TestServeStarts -count=1`. No migration was needed, so no number in 1795702550–1795702599 was used. Nothing unfinished in the P7 scope; P7-07 and P7-10 are recorded above as already-matching / deliberate and unchanged.

## Review corrections

- 25 of the reviewer's 59 deliberate breaks survived and six did not compile: the customer, vendor, employee, item, tax and payment method references, date order, limits, create-only fields on transfers and bill payments, and the AI bill line. Tests are in `document_references_test.go`, `tax_return_payments_test.go`, `tax_returns_test.go`, `actions_test.go` and `mcp_currency_test.go`. Two still change nothing: the deposit line's contact is checked again by the ledger with the same field name, and a body that is not an object is refused again when it is decoded.
