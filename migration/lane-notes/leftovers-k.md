# Leftovers K

Base commit `e96376f1`. Changes are in this worktree. No commit, push, stash, or reset was made.

## 1. Accounting audit request details

- Laravel source. `app/Services/Audit/AccountingAuditRecorder.php` reads the request IP, truncates the user agent at 512 characters, and gets the key ID from the authenticated `current_api_key` container binding. It assigns a user ID only when the actor is a staff User. It returns null request attributes when the request is absent or is the wrong type. The three fields are top-level hash inputs. The display surfaces are `resources/views/components/⚡audit-trail.blade.php` and `resources/views/pages/reports/⚡audit-log.blade.php`.
- Go. Migration 1795702100 adds the three attributes. The staff and portal principal resolver, API v1 resource wrapper, and API-key/OAuth MCP authentication populate metadata after authenticating. The staff reload copies it into the tenant principal. Job and CLI principals start with empty request metadata. Request-controlled addresses are read through PocketBase's `RealIP()`. The immutable envelope adds fields when populated and verifies them against the columns. Older envelopes still have exactly the same hash input. Existing Go portal and machine actor attribution remains in the envelope. API keys contribute only an internal ID. The owner accounting audit report and same-company journal detail show IP. Journal detail matches direct rows and recognizable journal references in source-document payloads.
- Backup. Audit metadata is exported and hashed into the destination chain. API key IDs are historical text. Active keys, key tokens, and integration actor references follow the existing backup exclusions. Pre-migration columns are optional on read and default to blank.
- Tests. `TestDraftInvoiceAuditCapturesRequestAndDirtyFields`, `TestAccountingAuditRecordsAuthenticatedAPIKey`, `TestVerifyMultiTenantTamperAndGapDetection/request_IP_column_tampered`, `TestAuditRequestDetailsRestoreWithLegacyRows`, and `TestStaffAuditReportOwnerGateAndFilters`.
- Limits. The journal trail recognizes Go's existing journal-reference payload keys. Some historical source-document events have no journal reference and cannot be recovered for that trail.

## 2. Draft accounting audit events

Laravel's `app/Observers/Audit/AuditableObserver.php` registers created, updated, and deleted for the fourteen models in this table. Create and delete snapshot attributes. Update captures changed values as `changes[field].from` and `changes[field].to`. It excludes timestamps, hidden properties, cached account/contact balances, and contact remember tokens. Model events in posting services can be suppressed with `AuditMute`.

| Laravel model | Before this lane in Go | Work in this lane |
| --- | --- | --- |
| Invoice | Posted, voided, reposted, and draft delete with invoice number | Draft create/update/delete with attributes or diff. Sales order fulfillment draft included. |
| SalesOrder | No model events in the sales order service | Save, cancel, and draft delete. |
| CreditMemo | Posted, voided, reposted, and draft delete with memo number | Draft create/update/delete with attributes or diff. |
| Bill | Posted, voided, reposted | Draft create/update/delete, including reimbursement save and purchase-order receipt draft creation. |
| CustomerReceipt | Posted, voided, reposted | Draft create/update/delete. |
| BillPayment | Posted, voided, reposted | Draft create/update/delete. |
| Cheque | Posted, voided, reposted. API v1 draft saved/updated summary and delete | Draft create/update/delete through staff and API v1 paths. |
| Deposit | Posted, voided, reposted. API v1 draft saved/updated summary and delete | Draft create/update/delete through staff and API v1 paths. |
| JournalEntry | Created/updated snapshots, draft delete snapshot, posting/reversal events | Added draft attributes and changed fields to existing snapshots. Header no-op omits its update event. |
| JournalLine | Draft deletion already recorded | Draft line creation on manual journal create/replace. Added attributes to individual draft deletions. Laravel's bulk replacement delete does not fire observers. Ordinary journal editing replaces line records. |
| TaxReturn | Go filing service had save/delete and file/void action summaries | Draft create/update/delete in the filing service. |
| TaxReturnPayment | Save/delete and post summaries | Draft create/update/delete. A save-and-post records the draft before the posting step. |
| Account | Create/update, API v1 delete, and merge events | Added observer attributes and changed fields to existing create/update events. API v1 delete captures attributes. |
| Contact | Create/update, API v1 delete, and merge events | Added observer attributes and changed fields to create/update, including API v1. API v1 delete captures attributes. |

- Go. `internal/ledger/model_audit.go` computes snapshots from stored model fields and skips hidden/provider identity fields. Every audited save and delete shown above uses the existing mutation transaction. Posted-document edits continue to use their dedicated repost event. Journal replacements during posting do not emit draft line events. Existing consumer-facing snapshot properties on master data and journals are kept in their rows.
- Backup. `audit_actions_test.go` classifies actions. `references.go` derives observer relation rules from the backup schema, including before/after references, and classifies tax return snapshot references.
- Tests. `TestDraftInvoiceAuditCapturesRequestAndDirtyFields`, `TestLedgerJournalLifecycleProducesVerifiableAuditChain`, `TestObservedAuditSnapshotsRemapAttributeReferences`, existing document lifecycle tests, and the audit action classifier.
- Original lane differences, superseded in part by Review corrections. A Go save records the final header once. Laravel sometimes gives the initial header and subsequent recalculated totals separate rows. The Go work is explicit at draft mutation sites. It does not replay every Eloquent model event from import, seeding, direct system writes, document contact creation, or cache refresh paths. The older tax portal prepare path still emits its existing `tax_return.prepared` summary. Tax and banking posting action names continue to follow their existing Go paths.

## 3. Fixed asset sources

- Laravel source. `app/Services/Assets/AssetSourcePrefiller.php`, the asset form and detail templates, and bill, cheque, and journal detail templates. The source pair stores the parent document. Line resolution checks the parent company and the fixed-asset account company and subtype. Cost uses bill line subtotal, check line amount, or journal debit.
- Go. Migration 1795702102 stores the source kind and public ID. The staff asset form resolves a source line at `GET /assets/source-prefill`. Creation re-resolves the line in the write transaction. The linked parent stays on the asset during edits. Source links are on the form and detail pages, and API v1 returns the pair from its existing source fields. Vue detail views link eligible lines to the create page. Go storage uses the existing resource names. API v1 projects the Laravel class names. The one-line bill detail change is in `web/src/views/BillsView.vue` on the line-description cell. There were no edits to the bill form controls.
- Backup. Remaps the parent's public ID inside the right table. Clears the pair if the source is absent. Older exports receive blank source fields.
- Tests. `TestAssetSourcePrefillScopeAndPersistence`, `TestAssetSourceRemapsItsOriginatingTable`, and the staff route isolation suite.

## 4. Stock movement details

- Laravel source. `app/Services/Inventory/{FifoCostingService,WeightedAverageCostingService,MovementContext}.php`, the document and stock adjustment posters, and `resources/views/pages/inventory/⚡item-history.blade.php`. The costing services carry source line, journal, and notes. Reversals inherit the original journal and source line and apply the reversal note. Stock adjustments supply a void note.
- Go. Migration 1795702103 adds the three fields and backfills journal and notes where an old movement has a resolvable source. Bills can specify the journal at receipt time. In other posting paths the journal linkage is applied to new movement rows in the same transaction. Item history includes notes. Source and journal matching use the company.
- FIFO representation. One Laravel issue stores its consumed layers as an array of layer IDs, quantities, and costs. Go stores one negative row per consumed layer, keyed by company, item, source line, and stock layer. The rows preserve layer quantities and exact allocated cents. Each reversal references the corresponding negative row and restores its layer quantity. The regression fixture consumes five units at 100 cents and one unit at 300 cents, checks both layer IDs under one source line and journal, and proves both quantities are restored on void. Weighted average has no Laravel consumed-layer array. It keeps the existing Go replay representation.
- Backup. The journal is a remapped relation. Source-line IDs are remapped according to source kind. Prior archives omit these optional fields. Legacy movements without a source-line identifier remain ambiguous if several lines use the same item.
- Tests. `TestInventoryFIFOLayersVoidAndShortage`, `TestInventoryWeightedAverageAndValuation`, and `TestStaffInventoryItemHistoryUsesItemAndMovements`.

## 5. Report section cleanup

- Laravel source. `app/Observers/{AccountObserver,ReportGroupLineObserver}.php`, `app/Models/{ReportSection,ReportGroupSection}.php`, and the income and cash-flow bucket helpers. A reclassified account or combined line leaves a section if it no longer matches the anchor.
- Go. Migration 1795702101 prunes account memberships in the same SQLite write as a type, subtype, or cash-flow activity change. It covers the normal web, API v1, AI, and import paths, including writes through raw SQL. The report editor no longer runs a second unconditional cleanup. Account merge removes an incompatible cash-flow membership before repointing memberships to the surviving same-subtype account. Combined edits prune affected line assignments before validation and save. The original implementation used line positions and broad Assets, Liabilities, and Equity buckets. Review corrections below describe the narrower anchors and compatibility migration.
- Tests. `TestAccountSectionPruningIsScopedAndAtomic`, `TestMergeAccountsPrunesIncompatibleCashFlowMembership`, `TestCombinedReportPrunesRetypedLine`, `TestStaffCashFlowActivityReclassificationMovesSections`, and `TestStaffCombinedReportsRecheckEveryCompany`.

## 6. Review of leftovers I sections 2, 3, 6, and 8

| Claim | Finding and disposition |
| --- | --- |
| New-device mail and event | `NotifyNewDeviceLogin` calls `LoginDeviceTracker`, writes a distinct `login_from_new_device` event, and sends mail after the first device. The existing Go/PocketBase mail already worked as section 8 notes. The new implementation records the distinct event at the staff-only native alert hook and uses the native alert's origin details. `TestStaffPasswordFirstMFAAndLifecycle` verifies the first login and a later alert. PocketBase retains its IP-plus-user-agent fingerprint and its bounded list of origins. Laravel strips browser version digits and excludes IP. |
| Employee class and location, and wage account for other earnings | `app/Services/Payroll/CalculatePayRun.php` has real rules for profile-based class/location and earnings account fallback. This lane left them with the payroll worker explicitly assigned to the overlapping files. |
| UK statutory fields and Isle of Man tax agency renaming | `CompanyObserver` and the UK statutory report are jurisdiction-specific. US-only scope excludes them. |
| GIFI, CCA, Canadian statutory payroll and slip items, Canada/UK charity and VAT items | The named paths are Canadian or UK jurisdiction features. US-only scope excludes them. |
| Calculator mode and gift type | `app/Enums/CalculatorMode.php` only declares `standard` and `adding_machine`. Both are implemented in the Go appearance preference and Vue calculator. `GiftType.php` declares `cash` and `in_kind`. Go validates both for donations in `internal/ledger/fundraising.go`. Official Canadian donation receipts remain outside the US scope. |
| Jurisdiction capability enum | `app/Enums/JurisdictionCapability.php` collects regional feature names. The US 1099 and vendor 1099 rules have Go paths. The Canada and UK capability branches are out of scope. |
| Locale and country | `SetLocale` selects translated Laravel data and labels. The port's English/US behavior is intentional. |
| Fortify TOTP and recovery events, and passkeys | The existing email OTP flow supplies the application's second factor. Passkeys were excluded by request. No authentication mechanism changed here. |
| Invoice credits, duplicate supplier references, and credit limit | `InvoicePoster` and the bill save form behavior have existing Go counterparts. Laravel stores the contact credit limit without enforcing it at invoice save. No additional guard was added. |
| Invoice reminders | Section 8 is correct. The existing Go `reminders_muted` field carries the inverted switch. No second field was added. |
| Money/SIN casts, invoice/bill balances, payment/portal/document scopes | The named US document rules already run in the Go ledger, query paths, and access helpers. SIN and related pay profile fields are Canadian. |
| API expense request, middleware, Laravel framework configs | The expense form request does not have an API v1 route in Laravel. The listed company, edit lease, section, legal, account and role requirements already have Go access paths. PocketBase owns its service framework configuration. |

The original lane left payroll and document-contact files untouched. The review corrections include their audit writers. Authentication and permission logic continue to use the existing staff, portal, API key, OAuth, company, role, and section checks. A new staff endpoint uses the existing asset accounting section gate, and the journal audit projection uses the existing journal accounting section gate. The new-device hook records attribution using the signed-in staff record's persisted current company. It does not change sign-in eligibility, event delivery, or notification decisions.

## Verification and mutations

A full copy at `/tmp/lineledger-k-mutations.dIEakt/repo` passed the complete Go baseline suite. The later full copy at `/tmp/lineledger-k-final-mutations.dCKklq/repo` passed the named regression baseline and a final full Go baseline after syncing the last changes. The new-device, API asset source, and JSON-shape retests each passed their baseline in the first copy before their code was changed. Each valid mutant below was applied alone and reversed before the next mutation. Each named test failed with process exit 1 and a runtime assertion.

| Safeguard removed or altered | Named failing test |
| --- | --- |
| Read forwarded IP directly instead of using trusted proxy configuration | `TestDraftInvoiceAuditCapturesRequestAndDirtyFields` |
| Allow a 513-character user agent | `TestDraftInvoiceAuditCapturesRequestAndDirtyFields` |
| Drop the authenticated API key ID | `TestAccountingAuditRecordsAuthenticatedAPIKey` |
| Skip IP column/hash comparison | `TestVerifyMultiTenantTamperAndGapDetection/request_IP_column_tampered` |
| Emit an update after an unchanged draft save | `TestDraftInvoiceAuditCapturesRequestAndDirtyFields` |
| Leave the before-value foreign key untouched on restore | `TestObservedAuditSnapshotsRemapAttributeReferences` |
| Make the audit IP column required for legacy archives | `TestAuditRequestDetailsRestoreWithLegacyRows` |
| Omit the asset source company check | `TestAssetSourcePrefillScopeAndPersistence` |
| Omit the fixed-asset subtype check | `TestAssetSourcePrefillScopeAndPersistence` |
| Resolve asset source IDs in the wrong backup table | `TestAssetSourceRemapsItsOriginatingTable` |
| Return an internal asset source kind from API v1 | `TestAssetsCRUDMatchesV1Shape` |
| Omit stock movement source-line identity | `TestInventoryFIFOLayersVoidAndShortage` |
| Lose the journal ID on pending stock movements | `TestInventoryFIFOLayersVoidAndShortage` |
| Change the stock adjustment reversal message | `TestInventoryFIFOLayersVoidAndShortage` |
| Omit company from the account pruning trigger | `TestAccountSectionPruningIsScopedAndAtomic` |
| Lose the JSON array subtype while replacing section accounts | `TestAccountSectionPruningIsScopedAndAtomic` |
| Keep the incompatible section during account merge | `TestMergeAccountsPrunesIncompatibleCashFlowMembership` |
| Keep the incompatible combined line in its old section | `TestCombinedReportPrunesRetypedLine` |
| Disconnect the new-device event hook | `TestStaffPasswordFirstMFAAndLifecycle` |

The first JSON mutation was a SQLite no-op and exited 0. Removing the array wrapper reproduced the actual corrupt shape and exited 1. That second result is the one counted above.

| Verification on the worktree | Process exit |
| --- | ---: |
| `gofmt -l cmd internal migrations` (empty output) | 0 |
| `go vet ./...` | 0 |
| `go test ./... -count=1 -timeout=60m` | 0 |
| `npm ci` | 0 |
| `npm test` (675 tests) | 0 |
| `npm run typecheck` | 0 |
| `npm run build` | 0 |
| `python3 migration/check_parity_manifest.py` | 0 |
| `python3 migration/check_schema_map.py` | 0 |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` (no findings) | 0 |
| `git diff --check` | 0 |
| `go test ./cmd/lineledger -run TestServeStarts -count=1` | 0 |
| `go test -race ./internal/auth -count=1 -timeout=60m` | 0 |
| Focused race tests in `internal/ledger`, `internal/web/postingtest`, `internal/backup`, and `internal/audit` | 0 |
| Race tests for asset response and API key attribution in `internal/apiv1` | 0 |
| Broad `go test -race` on access, API v1, audit, backup, companies, documents, ledger, MCP, OAuth, reporting, web, web integration, and migrations with `-timeout=60m` | 0 |

The broad race run started before the final focused revisions. The focused race runs above cover the late audit, backup, asset API, inventory, section, and authentication changes. The ledger package completed its broad race run in 3,065.733 seconds.

## Review corrections

- Draft save coverage now exercises create attributes, a changed save, an unchanged save, a refused save, and deletion through staff and API v1 routes where exposed by the fixtures. The API document lifecycle cases also check posting, reposting, and voiding for duplicate observer rows. Manual journal edits replace their line records. The tests expect line creation on replacement, the header to remain quiet when unchanged, and individual line deletion rows when deleting the draft. The tests also exercise a hidden contact field, the Stripe intent exclusion and fee change, actor and trusted request attribution, and company isolation.
- Combined balance-sheet sections now use each line's subtype or, when absent, its type. Existing broad sections are split into subtype sections with the same name and existing line memberships. Reordering and removing lines preserves submitted valid memberships. A simultaneous rename and reclassification with an incompatible retained assignment is refused because the submitted settings carry positions and names but no stable line IDs.
- Inline document contacts now carry creation attributes. Other-name conversion and saves carry changed attributes. The QuickBooks contact, open-item, trial balance, general-ledger, and reconstruction paths now carry the corresponding observer rows. Chart imports already use the observed account creation command. The company wizard records account creation. Its second-pass parent update follows Laravel's query-builder update. Recurring generation observes its link stamps and runs the one-off generation in a transaction. Opening-document and bank item saves, recorded bank statement journals, refund drafts, and the older tax prepare route now record their observer rows. Tax payment action rows carry the journal reference and use the posted and voided action names. Existing audit action names remain readable and restorable.
- Estimate conversions reuse the observed invoice or sales-order save. Sales-order fulfilment and purchase-order receiving already call the observed draft helper. For saves that assemble a header and recalculate its totals, Go records the final values once. Quiet balance recalculations, reminder opt-outs issued through the query builder, the opening trial balance synchronizer's muted model writes, bank review's quiet vendor-default update, and the muted QuickBooks undo do not gain observer rows.
- A single legacy column-default path now handles both static and row-derived defaults. Scheduled payroll migration defaults and lane I's settings and actor fields are recognized. The duplicate-bill warning defaults to enabled on old archives. The additive invoice payment requests table may be absent. Unknown or required missing data still fails validation. The restore test removes the supported additions from a signed archive, restores it, and verifies the destination audit chain.
- Stock reversal preserves both linked and unlinked source movements. It dates the inventory reversals and reversal journal from the same company-local instant. The test also supplies the original journal's internal source key to exercise the reversal guard with a populated source.
- Journal detail now uses company-scoped expression indexes for historical payload references and a compound resource index for direct and recognized legacy lifecycle events. The migration changes neither signed row payloads nor existing hash inputs. Journal links on new source lifecycle rows are restorable public journal IDs. Go may still lack links for historical rows which have neither a recognizable payload reference nor a matching indexed source posting.
- Cheque payee address write-back now requires explicit staff confirmation and uses the existing cheque authorization, the payee directory's write permission, and the payee's contact edit lease. A contact held by another editor keeps its address while the cheque retains its own address. Employee portal address edits keep their existing ownership and edit-lease checks and add accounting changes alongside the established security event. The accounting row carries changed values, while the security event carries field names only. The API v1 decoder never activates the staff write-back option.
- Subledger voids now record the original journal's void and the reversal journal's posting as dedicated events. Source documents that run Laravel's JournalPoster now also record the dedicated journal posting where that event was missing, including stock adjustments. A subledger reversal refuses a draft or previously voided original.
