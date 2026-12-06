# UI reports, print and section routes

## Access

No section grant or API authorization was broadened. Staff session bootstrap includes the caller's effective section grants and disabled sections for their live companies. Report definitions include tenant-scoped option IDs and labels under the existing report authorization. Reports-only staff can see these minimal picker projections for dimensions their reports support. Customer and employee portal session responses do not receive staff section metadata.

## Sources and fixes

- **B1** — The Vue routes and the Go staff report registry agree on dotted report keys. The real SPA handler matches those keys only inside the company reports viewer or print route. Invitation token dots precede the fixed /accept segment. The staff authentication links put JWTs in the fragment. Combined report IDs precede a fixed statement or edit segment. Company and docs slugs are generated without dots. Attachment filenames stay on the API file/download routes. Test: the SPA handler serves real dotted keys and rejects invalid keys, dotfiles and missing scripts, styles and images.
- **W2** — The Blade pay-run detail uses the actual PayRunStatus badge and conditional actions. Vue no longer assigns the void note to calculated or paid runs. The draft note no longer claims calculation has already occurred. Other status-sensitive view branches were inspected with the corresponding templates.
- **W3** — Report PDF layout follows the portrait Letter default in PdfExporter and the Blade report layout. Financial statements use labeled account sections, subtotals and comparison columns. Human-readable metric labels also feed the report tables and exports; the underlying metric identifiers and cent values are still available in the API. CSV remains plain decimal, and XLSX carries the exact values with the requested negative display style. The print layout follows the report-specific period and local generated stamp where available. The list of contents still uses actual PDF page starts.
- **W4** — Both dashboard introductions follow their respective Blade templates. The employee pay statement download label no longer says invoice.
- **W5** — The staff router uses the section map shared with the page request audit and the live section metadata from the same session bootstrap. Section-restricted pages do not mount before access is decided. Disabled sections resolve to the not-found screen. The no-company welcome route and the Settings-plus-Accounting QuickBooks rule stay in effect.
- **U4** — Report definitions return the minimal options used by the existing filter controls. Report filters fetch their labels from their own route, including classes, locations, funds, accounts, contacts, budgets, tax agencies and inventory item selectors. The query continues to carry public IDs and handles a selected ID that falls outside the current options.
- **U5** — Exact amounts remain present in search responses. The formatted search display field and human-readable status metadata are available to the shell. Report and list displays use labels and grouped values. Shell rendering is owned by the parallel shell lane.
- **M4** — The unchanged baseline authorized-apps endpoint returned 200 with the canonical loopback host and Origin and 403 with a mismatched Origin. The existing rule is in internal/oauth/service.go at ValidRequestSite. No OAuth code change.

## Local verification

- Baseline and working-tree binaries served the same synthetic PocketBase data on 127.0.0.1:18123. The inspection seed scripts were copied to the throwaway directory and additional synthetic records filled the package, combined reports, payroll checks, 1099, bill-payment check and reconciliation cases. PHP is present, but this checkout has no Laravel vendor dependencies. The comparison used the Blade markup, CSS and controllers. Both captures contain 57 PDFs. The page PNGs are in `/Volumes/mini512/lineledger-worktree-patches/ui-reports/{before,after}`, with the file-by-file index at `/Volumes/mini512/lineledger-worktree-patches/ui-reports/images.md`. The loopback server was stopped after capture.
- The US tax-filing detail has no PDF action in the Laravel Blade. The Sales Tax report and separate tax-detail PDF were captured. Canada/UK-only tax and slip templates remain outside this US lane. The general-ledger page offers CSV and XLSX. Report configs which predate the patch and contain dimension IDs continue to resolve through the same queries. Blank or stale named options do not overwrite a selection.
- Reconciliation now follows Blade's Summary, Deposits and Other Credits, and Checks and Payments tables, including the generated stamp. Customer PDFs use the split company/document header. Customer statements omit the internal memo even when the staff preview has it, according to the outgoing-document rule in the common brief. Sales-receipt and check memo behavior is covered by the same handler test. Pay statements use the same rendering from staff or the portal.
- Insights' whole-dollar formatting already follows Laravel's `FormatsInsightFacts` in `internal/insights/types.go`. Banking's grouped amount format agrees with the Blade number formatting. Search response status text is visible in the current shell. Search amount display is ready as `SearchResult.amount_display`; the shell still uses its legacy fixed-point expression in `web/src/components/AppShell.vue`. That file is reserved for the shell lane. The report and document layouts were compared against source and inspected visually, but this is not a pixel-level comparison with rendered Laravel PDFs.

## Breaks tried

All mutations were restored.

| Finding | Deliberate break | Exit |
| --- | --- | ---: |
| B1 | Remove the dotted SPA report exception | 1 |
| B1 | Let missing extension-bearing assets fall through | 1 |
| W2 | Restore the void-note fallthrough | 1 |
| W3 | Remove the thousands grouping | 1 |
| W3 | Restore the raw net_income export label | 1 |
| W3 | Restore customer statement activity memo output | 1 |
| W4 | Restore the customer wording on the employee home | 1 |
| W5 | Permit the company section page to mount for a forbidden member | 1 |
| W5 | Let a switched-off section mount | 1 |
| U4 | Include an existing class in a second company | 1 |
| U4 | Overwrite the second class selection with the initial selection | 1 |
| U5 | Remove grouping from search display amounts | 1 |
| U5 | Show search document status as the enum | 1 |
| U5 | Show the purchase-order status as the enum | 1 |
| U5 | Remove the currency symbol from payroll amount text | 1 |

The first customer-statement mutation command exited 0 because the test selector was wrong. It ran no tests. The retry selected `TestStaffDocumentPDFContentAndAccess` and failed the activity statement specifically. The individual mutation logs and recorded exit codes are in the same artifact directory.

## Final command results

All required final checks exited 0. This includes `gofmt -l cmd internal migrations` with empty output, `go vet ./...`, `go test ./... -count=1 -timeout=60m`, `npm ci` in offline mode with audit disabled, `npm test` with 840 passing tests, `npm run typecheck`, `npm run build`, both migration validation scripts, `git diff --check`, and `go test ./cmd/lineledger -run TestServeStarts -count=1`. The real route smoke and final PDF capture also exited 0. Earlier runs caught stale frontend expectations, an additive profit-insights label in the calculation assertion, and a statement email balance regression. The final run passed after those were corrected. The first dependency install used npm's default audit settings.

The baseline capture has 65 page PNGs and the final capture has 64. Both have the same 57 PDFs. The transaction report was re-rendered and inspected after fixing a line break inside a large amount. Local route smoke found 404 before and 200 after for the dotted viewer and print paths, plus 404 for missing assets on both builds. The restricted staff token still received 403 from the Banking API and had just its Customers section in the session projection.

## Review corrections

- The report screen dropped the minus sign on amounts under 50 cents when numbers were shown to the cent.
- Search results use the server's formatted amount.
- In review, 33 deliberate server breaks and 15 of 24 screen breaks went unnoticed. `print_tables_test.go`, `presentation_test.go` (web), `pageSections.test.ts` and additions to the `/me`, filter option, combined report, search and report viewer tests now catch them.
- Open, for the settings lane: combined income statement, balance sheet and cash flow PDFs still use the generic layout; a long customer name breaks mid-word on the aging PDF; the "Generated" time of combined PDFs uses the server's timezone.
