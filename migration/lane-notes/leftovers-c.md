# Leftovers C: pre-printed cheques and manual sales tax overrides

## 1. Cheque printing at the pre-printed stock coordinates

### What Laravel does

- `app/Services/Printing/ChequePdfRenderer.php` renders a QuickBooks-style
  voucher cheque on Letter stock with TCPDF in points: cheque on top, two
  identical 252 pt stubs below.
- `config/cheque.php` is the geometry: every field is `[x, baseline]`,
  Helvetica, top-left origin. The date comb is eight digits on an 11.142 pt
  pitch with a `Y Y Y Y M M D D` legend; the PAY line is five stars plus the
  amount in words; amounts are right-aligned at x 568; stub columns are hard
  truncated (no ellipsis) at 186/266/104/213 pt.
- `ChequePdfRenderer::dataFor` chooses the data per kind:
  - cheque: date, payee (or free-text payee name), memo, bank account name,
    payee address snapshot/contact fallback, lines = `code · name`,
    description, `amount_cents + tax_cents`;
  - bill payment: contact name, payment memo, paid-from account name, stub
    lines = bill number, bill memo, application amount, no address;
  - payroll cheque: employee name, `Net pay <run>`, bank account name, no
    address, stub lines = earnings, CPP/EI/federal/provincial deductions and
    voluntary deductions.
- Per-company `cheque_offset_x/y` replace `config('cheque.offset_x/y')`; both
  are applied to every field. `draw_static_labels` can leave DATE, MEMO and
  the comb legend to the stock.
- `Money::toWords` returns title-cased words plus ` and NN/100` (no
  "Dollars").

### What this port does

- `internal/reporting/document_pdf.go` now renders cheques in a separate
  points-based fpdf document using the standard Helvetica core font, so the
  content stream is single-byte WinAnsi and the coordinates are the Laravel
  ones. `printChequeVoucher` places every field with fpdf's baseline `Text`.
- `ChequeStockOffsetX/Y` (env `CHEQUE_OFFSET_X`, `CHEQUE_OFFSET_Y`) are the
  operator's global points. `ChequeDrawStaticLabels` (env
  `CHEQUE_DRAW_STATIC_LABELS`) and `ChequeDateCombFormat` mirror the other
  config knobs. A company offset replaces the global offset, as in Laravel.
- The middle dot in an account label is emitted as WinAnsi 0xB7, and common
  typographic characters are transcoded; the words line no longer appends
  "Dollars".
- `LoadDocument` sets the ISO cheque date, the bank/paid-from account name and
  the payee snapshot, and clears the address for bill-payment cheques.
  `PayrollChequeDocument` loads the pay-run item and builds the earnings /
  federal tax / deduction stub rows, memo `Net pay <run_no>`.
- `chequeWords` keeps the US title-case spelling but now matches Laravel's
  `Money::toWords` text.

### Tests

- `internal/reporting/cheque_layout_test.go` inflates the PDF streams and
  asserts the exact point coordinate and text of every field: DATE and the
  eight digits, legend, PAY words, numeric amount, payee, address, MEMO, and
  both vouchers' payee/date/detail/summary rows. Further tests move every
  field by the company offset (+12/+8), by the operator global offset
  (-3/+4), check all four font sizes, mid-word clipping, the address and row
  caps, `draw_static_labels`, the configured date order and the WinAnsi dot.
- `internal/web/postingtest/document_print_test.go` decodes a real
  bill-payment cheque PDF in single-byte text and checks the payee/date
  coordinates; `billing_pages_rows_test.go` does the same for a payroll cheque
  and still proves calibration changes the rendered bytes.

### Tests for the sales overrides

- `internal/ledger/sales_line_tax_override_test.go` stores, reopens, edits,
  clears, refuses negative/out-of-range and cross-company input, posts the
  invoice and credit-memo agency legs, proves both slots, splits a sales-order
  override across two partial fulfilments (250 + 250 and 56 + 55), and posts
  the first fulfilment's exact tax.
- `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` proves the second
  slot stays with its own agency.
- `TestForeignInvoiceTaxOverrideConvertsAtPosting` proves the override is
  document-currency cents and the home tax leg converts at the locked rate.
- `internal/web/postingtest/billing_pages_rows_test.go` and
  `sales_order_override_test.go` drive the staff HTTP API for invoice, credit
  memo, sales order and the sales-tax report, including a second company's
  ids.
- `InvoicesView.test.ts`, `CreditMemosView.test.ts` and
  `SalesOrdersView.test.ts` prove the editors send and reload the value.

### Remaining differences

- The operator's global offsets are environment variables
  (`CHEQUE_OFFSET_X/Y`), not a PHP config file.
- PocketBase stores an unset number as 0, so an explicitly saved company
  offset of exactly 0/0 falls back to the global offset. Laravel distinguishes
  null from 0. There is no setting in the UI for the global offset; it is an
  operator/deployment value.
- Cheque number, company name and the signature line are not drawn, because
  Laravel's renderer does not draw them either; the cheque number remains in
  the PDF title metadata.
- Cheque amount words are US English only, as required. Laravel can also print
  French words for a French-locale payee; that path is out of scope.

## 2. Manual tax overrides on sales document lines

### What Laravel does

- Laravel stores overrides as two nullable slots per purchase line:
  `tax_override_cents` for the primary code and
  `secondary_tax_override_cents` for the secondary code (bill, cheque and
  expense lines, plus inbox promotion). `App\Support\Tax\LineTaxOverrides`
  keeps an override only while its code is selected, treats blank as "use the
  calculated tax", and refuses nothing in the store because the form validates
  the money string.
- Laravel has **no** override columns or form inputs on invoice, credit memo,
  sales order, estimate, sales receipt, purchase order or vendor-credit lines.
  The only posting purchase documents with the fields are bills, cheques and
  expenses; bills and cheques were already ported.

### What this port does

- Migration `1795701700_sales_line_tax_overrides.go` adds
  `has_tax_override`, `tax_override_cents`, `has_secondary_tax_override` and
  `secondary_tax_override_cents` to `invoice_lines`, `credit_memo_lines` and
  `sales_order_lines`. The `has_*` bools distinguish an exact 0 from "no
  override" the way the existing cheque/expense lines do. Migration down
  removes only these four fields.
- `prepareSalesLines` applies an override only when its code is present,
  rejects a negative or out-of-range amount (`ErrInvalidDocument`), and keeps
  the computed amount otherwise. Removing the code drops the slot; both codes
  are independent and neither is compounded.
- `saveDocLinesInTx` persists the effective amount in the normal
  `line_tax_cents`/`secondary_tax_cents` slots plus the override markers;
  `projectDocumentLine` returns the pointers only when the marker is set, so a
  reopened invoice/credit memo shows the operator's amount. Sales orders use
  their own staff projection, which now selects the same markers.
- The posted journal uses the effective `line_tax_cents`/`secondary_tax_cents`
  per agency, so the override reaches the GL and therefore the GL-driven sales
  tax return. A foreign invoice keeps the override in document currency and
  converts the tax leg at the locked rate.
- Sales-order fulfilment carries the override: a partial shipment prorates
  the remaining override by quantity (half away from zero), and the final
  shipment takes the remainder so split shipments sum exactly.
- The Vue invoice, credit memo and sales-order editors load the stored amount
  into a per-slot input, show it in the line total, resend it on save, clear it
  when the code changes or is removed, and the credit-memo "from invoice" copy
  carries the invoice line's override.
- REST v1 is unchanged: its request/resource DTOs do not carry these fields,
  matching Laravel's API. Only the staff (`/api/lineledger`) writes and reads
  them.

### Remaining differences

- Estimates, sales receipts, purchase orders and vendor credits do not get
  override columns or inputs because Laravel has none on those models; an
  estimate therefore converts with the calculated tax, not an override.
- The staff editors expose two inputs (primary and secondary) rather than
  Laravel's tax-code-keyed map. The stored shape and the prune/clear rules are
  the same; changing the picker clears that slot's typed amount.
- The existing purchase-side overrides (bills, cheques, expenses) are
  unchanged.

## New fields

- `invoice_lines`, `credit_memo_lines`, `sales_order_lines`:
  `has_tax_override` (bool), `tax_override_cents` (number),
  `has_secondary_tax_override` (bool), `secondary_tax_override_cents`
  (number). All classified in `internal/backup/schema_fields.go`.
- No other collection changed. `companies.cheque_offset_x/y` already existed
  and are now honoured by the point-based cheque renderer.

## Mutation checks (one at a time, copy outside the worktree)

Every mutant compiled; each was killed by the named test.

| Mutation | Test that failed |
| --- | --- |
| Company cheque offsets ignored | `TestChequeEveryFieldMovesByTheCompanyCalibration` |
| Operator global offsets ignored | `TestChequeEveryFieldMovesByTheOperatorGlobalOffset` |
| Date comb pitch 11.142 -> 11.0 | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Right alignment removed | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Stub truncation removed | `TestChequeClipsStubColumnsWithoutAnEllipsis` |
| Static labels always drawn | `TestChequeCanLeaveLabelsToPrePrintedStock` |
| Date comb order fixed to Ymd | `TestChequeDateCombFollowsItsConfiguredOrder` |
| Address 4-line cap removed | `TestChequeCapsTheAddressAtFourLines` |
| Voucher 10-row cap removed | `TestChequeCapsVoucherDetailRowsAtTen` |
| Middle dot emitted as `?` | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Voucher band pitch 252 -> 250 | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Primary sales override ignored | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| Secondary sales override ignored | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |
| Negative-override check removed | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| `has_tax_override` never persisted | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| Override never projected on reopen | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| Sales-order primary override ignored | `TestCreditMemoAndSalesOrderCarryManualTaxOverrides` |
| Fulfilment ignores stored override | `TestCreditMemoAndSalesOrderCarryManualTaxOverrides` |
| Staff sales-order projection drops override | `TestWebSalesOrderOverrideRow` |
| Secondary `has_*` always persisted | `TestCreditMemoAndSalesOrderCarryManualTaxOverrides` |
| Fulfilment proration removed | `TestCreditMemoAndSalesOrderCarryManualTaxOverrides` |
| `line_tax_cents` override dropped before posting | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| Cheque memo baseline moved | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Comb legend drop changed | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| PAY line stars 5 -> 4 | `TestChequePrintsEveryFieldAtIntuitCoordinates` |
| Address face 9 -> 10 pt | `TestChequeSetsEachBandInItsOwnFace` |
| Bill-payment voucher description column changed | `TestStaffDocumentPDFContentAndAccess` |
| Secondary negative/range check removed | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |
| Secondary `has_*` flag never persisted | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |
| Prior carried override sum ignored | `TestCreditMemoAndSalesOrderCarryManualTaxOverrides` |
| Secondary tax not assigned to the line | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |
| Stored override cents forced to 0 | `TestSalesLineTaxOverridePersistsPostsAndClears` |
| Staff sales-order secondary projection dropped | `TestWebSalesOrderOverrideRow` |
| Stray primary override applied without a primary code | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |
| Stray secondary override applied without a secondary code | `TestInvoiceSecondaryTaxOverridePostsItsOwnAgencyLeg` |

## Checks run

All from the worktree, with the repository's own commands:

- `gofmt -l cmd internal migrations` — no output (exit 0).
- `go vet ./...` — exit 0.
- `go test ./... -count=1 -timeout=60m` — exit 0.
- `go test -race ./internal/reporting ./internal/ledger ./internal/web/postingtest ./internal/web ./migrations ./internal/backup -count=1 -timeout=60m` — exit 0.
- `cd web && npm test` — 126 files / 646 tests passed, exit 0.
- `cd web && npm run typecheck` — exit 0.
- `cd web && npm run build` — exit 0.
- `python3 migration/check_parity_manifest.py` — PASS, exit 0.
- `python3 migration/check_schema_map.py` — "Schema map valid", exit 0.
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` — "No vulnerabilities found", exit 0.
- `git diff --check` — exit 0.
- `go test ./cmd/lineledger -run TestServeStarts -count=1` — ok, exit 0.

`internal/apiv1` golden and OpenAPI tests pass unchanged; the REST v1 request
and response DTOs were not touched.

## Review corrections

- The second part was not merged. Laravel stores a manual tax override on bill, cheque and expense lines only (`SaveBill`, `SaveCheque`, `SaveExpense`), never on sales lines. The checklist item was wrong.
- Found instead: `bill_lines` does not keep the override, and the bill form has no tax codes. The next round does both.
