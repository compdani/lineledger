// Package quickbooks parses the chart-of-accounts CSV formats accepted by
// LineLedger's QuickBooks onboarding and standalone chart import.
//
// # Accepted input
//
//   - LineLedger template: code, name, subtype with optional parent_code and
//     description. The first header found wins, headers are case-insensitive,
//     and duplicate header names keep their first column.
//   - Native QuickBooks Desktop "Account Listing": Account and Type with
//     optional Accnt. #, Description, and report padding columns. Account
//     numbers may also appear in the label as "NUMBER · NAME". Numberless
//     accounts and colon-separated sub-account paths are preserved.
//
// Report preambles, blank rows, BOMs, Windows-1252 cells, padding columns and
// variable field counts are tolerated. QuickBooks account types are mapped to
// LineLedger subtypes (including the other_asset fallback and the Undeposited
// Funds name override). A row's Path and ParentLabel never contain account
// numbers, matching QuickBooksAccountLabel in the Laravel application.
//
// # Scope
//
// ParseChart is parse-only: it reads no tenant data and writes nothing. The
// importer behavior built on its rows lives in internal/ledger
// (PreviewQuickBooksChart and CommitQuickBooksChart): existing-code skipping,
// numberless code generation, parent resolution, preview rows, created IDs and
// transactional commit. ParseTypeHints builds the lower-cased code, leaf-name
// and full-path type-hint maps used by Journal CSV replay, and JournalCSVReader
// groups native Journal CSV exports into transactions for that replay.
//
// Row-local diagnostics that require no chart are returned in Chart.Diagnostics:
// missing code/name/subtype (with the template's code requirement differing
// from a numberless QuickBooks path) and an unknown template subtype. No header
// returns ErrNoHeader, matching the Laravel file-level error at row 0.
//
// Row numbers follow the Laravel importer: the first data row is row 2 and a
// preamble before the header does not change it.
package quickbooks
