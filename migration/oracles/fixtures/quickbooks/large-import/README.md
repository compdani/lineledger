# Production-scale QuickBooks import and interrupted retry

The 2,001-transaction snapshot in `migration/oracles/golden/quickbooks-large-import.json`
is the golden smoke case. The production-scale/interrupted-retry fixture is
generated deterministically by
`internal/ledger/quickbooks_worker_test.go#buildScaleQuickBooksCSV` and exercised
by `TestQuickBooksLargeImportProductionScaleAndInterruptedRetry` and
`TestQuickBooksRunningReplayCancelLeavesResumableState`:

- 12,000 unique journal transactions split across three files, plus the opening
  deposit, with the last fifty transactions repeated to exercise overlap
  deduplication.
- The first worker's real durable lease is expired after 1,000 committed rows;
  a replacement lease resumes and the final book has one entry per unique
  fingerprint.
- A running operator cancel stops before the next commit, keeps the staged files
  and the in-progress run, and a fresh attempt with the same files finishes the
  book without double posting.
