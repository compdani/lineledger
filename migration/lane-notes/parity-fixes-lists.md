# Lists and deposit picker parity

Staff API paths are relative to `/api/lineledger/companies/{slug}`. Laravel sections come from `Section::forRouteName` (`app/Enums/Section.php:92-121`): `lists.*` is Lists, `inventory.*` is Inventory, `assets.*`/`accounts.*` is Accounting, `deposits.*`/`banking.*` is Banking, sales documents are Customers and purchase documents are Vendors. **Owner review: every gain in the right-hand column is a member who can now reach data or an action they could not reach at efdd4b1b.**

| Route / action | Section at efdd4b1b | Laravel section | Who gains / loses |
| --- | --- | --- | --- |
| Settings Lists Items tab: read, create, edit items | Lists tab read-only; editor under Inventory | Lists (`lists.items`) | Lists without Inventory gains create/edit; Inventory without Lists loses those writes |
| `GET /items`, `GET /items/{id}` | Inventory | Lists (Lists page) and Inventory (stock catalog/history) | Lists gains the full item projection; Inventory keeps it; no loss |
| `POST /items`, `PUT /items/{id}` | Inventory | Lists | Lists gains both writes; Inventory without Lists loses create/update |
| `GET /inventory/items/{id}/history`, Inventory list and adjustments pickers | Inventory | Inventory (`inventory.*`) | No change |
| `GET /item-categories` | Inventory | Inventory stock display and Lists picker | Lists gains this picker read; Inventory keeps it |
| `POST /item-categories` | Inventory | Lists (`lists.item-categories`) | Lists gains; Inventory without Lists loses |
| `GET /reference-lists/item-categories` | Lists, Settings, Accounting or Inventory | Lists | Lists keeps; Settings/Accounting/Inventory without Lists lose this Settings projection (their own workspace pickers keep working) |
| `POST/PUT/DELETE /reference-lists/item-categories/{id}` | Lists | Lists | No change |
| `GET /asset-categories` | Accounting | Accounting (`assets.*` reads categories and defaults) | No change |
| `POST /asset-categories` | Accounting | Lists (`lists.asset-categories`) | Lists gains; Accounting without Lists loses this legacy create route (Settings writes already required Lists) |
| `GET /reference-lists/asset-categories` | Lists, Settings, Accounting or Inventory | Lists | Lists keeps; Settings/Accounting/Inventory without Lists lose this Settings projection; Fixed Assets keeps `GET /asset-categories` |
| `POST/PUT/DELETE /reference-lists/asset-categories/{id}` | Lists | Lists | No change |
| `POST /edit-locks` plus heartbeat/takeover/release for items, item categories, asset categories | Lists | Lists | No change; already correct at `internal/editlock/editlock.go:422-425` |
| `GET /reference-lists/items` (document item picker) | Lists, Settings, Accounting or Inventory | Lists, or the consuming page's section: Customers for sales documents, Vendors for purchase documents, either for recurring | Customers/Vendors without any of the old four gain the active-item picker (id, SKU, name, description, account and tax defaults, price; no stock quantities, costs or movements); Settings/Accounting/Inventory without Lists/Customers/Vendors lose it |
| Invoice, estimate, sales-order, sales-receipt, credit-memo, invoice-template, customer-receipt option routes | Customers | Customers | No change |
| Bill, purchase-order, vendor-credit and bills option routes | Vendors (plus scoped Employees for reimbursements) | Vendors (Employees for reimbursements) | No change |
| Recurring document form and its item picker | Customers for invoice kind, Vendors for bill kind | Customers or Vendors for the shared page | The shared picker now accepts either; dedicated recurring routes were already fixed by another lane and are untouched here |
| Payroll time-entry and employee-portal time-entry item options | Payroll; linked Employee | Payroll; linked Employee | No change |
| Inbox, reports and other item reads | Their own sections | Their own sections | No change; they do not use `/reference-lists/items` |
| `GET /settings/lists/items/account-options` | No dedicated route; editor used the Accounting chart of accounts read | Lists (item form `accountOptions`, `inventoryAssetAccounts`, `cogsAccounts` in `⚡items.blade.php:288-338`) | Lists gains a picker returning only `id, code, name, type, subtype, active` for Laravel's selectable accounts (types asset/liability/income/expense, excluding AR/AP/Undeposited Funds); no balances. Accounting loses nothing |
| `GET /settings/lists/asset-categories/account-options` | No dedicated route; editor used the Accounting chart read | Lists (asset-category form `fixedAssetAccountOptions`, `expenseAccountOptions` in `⚡asset-categories.blade.php:130-149`) | Lists gains a picker with the same field subset, limited to fixed-asset-subtype or expense-type accounts; no balances |
| `GET /settings/lists/{items\|item-categories}/template` | Lists | Lists (`lists.template`) | No change |
| `POST /settings/lists/{items\|item-categories}/import/{preview\|commit}` | Missing | Lists (the `ImportsCsvList` trait on both Lists pages) | Every Lists member gains both CSV import workflows |
| `GET /deposits/undeposited-receipts` | Banking | Banking (`deposits.*`) | No change; already lists both customer and sales receipts at efdd4b1b |
| `POST /deposits/undeposited-receipts/export/{csv\|xlsx\|pdf}` | Missing | Banking | Every Banking member gains the picker export for both receipt sources |

## A. Catalog access

The item, item-category and asset-category master-data forms live under `resources/views/pages/settings/lists`. Stock on hand and its adjustments pick items in `resources/views/pages/inventory`. Fixed Assets resolves category defaults in `resources/views/pages/assets/⚡form.blade.php:135` and lists categories in `⚡index.blade.php:99`. Dedicated item picker sources include the Laravel invoice, credit memo, estimate, sales order, sales receipt, invoice template, vendor credit, purchase order, bill, recurring, and payroll time-entry forms.

The Settings item editor reuses the existing Vue catalog form. The Inventory workspace renders the read-only catalog. Catalog writes reauthorize Lists inside the ledger transaction. The staff item update checks the company record and lease inside that transaction, and items have no delete route. The existing Locks resource mapping required no change. No migration is needed.

The account picker was rechecked against Laravel: the items endpoint implements `selectableForItemAccount` (`app/Models/Account.php:232-244`) and the Vue Lists form splits it into Laravel's three sets (all selectable accounts for income and expense, subtype `inventory` for the inventory asset field, subtypes `cost_of_goods_sold`/`expense` for COGS); the asset-category endpoint unions subtype `fixed_asset` with type `expense`. Responses carry only `id, code, name, type, subtype, active` — no `balance_cents` or journal data — and both endpoints require Lists, so a Lists-only member never needs the Accounting chart read.

Coverage: `TestListsSectionCatalogWritesAndPickerReads` (including exact picker fields, Laravel account types, Lists-only gates for both pickers, lease-guarded update, and cross-company category deletion), the existing reference-list rules tests, and `InventoryView.test.ts` (`offers Laravel account sets in the Lists item form`).

## B. CSV import

Sources: Laravel `ImportsCsvList.php:50`, `CsvParser.php`, `ItemsImporter.php` and `ItemCategoriesImporter.php`. The existing CSV template route is already Lists-scoped and verified by `TestImportTemplateRoutes`. The new upload endpoints share the item CSV reader and QuickBooks item persistence. The Lists item import looks up the company's tax code, revalidates in the write transaction, skips exact existing/in-file nonblank SKUs and auto-creates case-insensitive item categories. Category import skips names case-insensitively, honors parent-before-child order, and rolls back the full attempt for row errors. Both upload endpoints use Laravel's 2 MiB file limit and the existing Go importer limit of 65,536 data rows. Native Go quantity and money field constraints continue to apply.

Coverage: `TestListsCSVPreviewCommitDuplicatesAndLimits` exercises permissions, required headers, both limits, parent relations, active flags, duplicate non-overwrite, tax lookup, and all-or-nothing commits.

## C. Deposit picker (PA-10)

Laravel `resources/views/pages/deposits/⚡form.blade.php:262` defines sorting and `:316–444` defines exports. The earlier committed `DepositReceiptOptions` already selects both posted receipt sources and projects Ref (`internal/ledger/sales_receipt_deposits.go:126–181`). The Vue picker sorts all six columns, keeps checkbox state attached to each receipt, and exports the visible order and selection. The Banking API re-reads eligible receipt rows by company and source/ID. The CSV, workbook and PDF mark each row Yes/No and total all rows as Laravel does. The workbook and PDF also include the selected subtotal and optional bank account. Spreadsheet text escaping uses the existing CSV neutralization rule; signed amounts remain numeric.

Coverage: `TestDepositReceiptExportsSelectionTotalAndTenant` checks the Banking gate, a real foreign receipt, same numeric ID in both sources, ordered CSV and Excel rows, four spreadsheet prefixes, PDF generation and all-row totals. `DepositsView.test.ts` checks sort directions, Ref and the exported selection.

## Verification

Deliberate breaks, each restored after the named test failed: (1) item account filter widened to equity and AR/AP — `TestListsSectionCatalogWritesAndPickerReads` failed on the exposed Accounts receivable row; (2) `saveItem` gate changed Lists to Inventory — the same test failed with 403 on the Lists create; (3) category-import rollback removed (`errListImportValidation` not returned) — `TestListsCSVPreviewCommitDuplicatesAndLimits` failed with one row created by the invalid commit; (4) CSV `SpreadsheetSafeText` removed from `ExportCSV` — `TestDepositReceiptExportsSelectionTotalAndTenant` failed with unprefixed `+Refund`/`=Sale` cells; (5) deposit export gate changed Banking to Customers — the same test failed on the Banking export.

One existing test was updated for the new contract: `TestParityRowsAssetsIndex` created its asset categories with the Accounting token under the old gate; it now uses the owner token (its asset assertions are unchanged), because category creation is Lists while the Fixed Assets register stays Accounting.

Gates, all exit 0: `gofmt -l cmd internal migrations` (no files), `go vet ./...`, `go test ./... -count=1 -timeout=60m`, `npm ci`, `npm test` (131 files, 741 tests), `npm run typecheck`, `npm run build`, `python3 migration/check_parity_manifest.py`, `python3 migration/check_schema_map.py`, `git diff --check`, `go test ./cmd/lineledger -run TestServeStarts -count=1`. No migration was needed (no new fields), so the 1795702600–1795702649 range is unused.

## Review corrections

- No delete for items or asset categories: Laravel's Lists pages create, edit and deactivate only. The brief had asked for it by mistake.
- The average cost is left out for a member who reaches items through Lists alone. Laravel's list shows the quantity on hand, the category and the default price.
- A negative default price in an item CSV is a row error in the preview. The merged code accepted it there and then aborted the whole commit, because item prices cannot be negative in this schema (Laravel's API has the same rule; its CSV importer does not check).
- A record the database refuses during a Lists import is reported as "Import aborted: ...", as in Laravel, for categories too. Categories had returned a server error.
- The review's deliberate breaks found few page tests and few import and export tests. `internal/web/postingtest/parity_fixes_lists_review_test.go`, `web/src/reference/ListCsvImport.test.ts` and additions to five page tests cover them. Page breaks left alone only repeat a rule: a hidden Delete button, a disabled Preview button, and account options the editor loads again.
- An API key or AI app still writes items and categories under the Inventory rule; `TestItemScopesTenantIsolationAndDisabledSection` covers it with Lists switched off.
