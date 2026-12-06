// Package bankstatement implements bank statement import parsing for
// LineLedger / Juniper Tally: deterministic parsing, normalization, column
// mapping detection, metadata extraction, fingerprinting, and diagnostics for
// CSV, OOXML XLSX, legacy BIFF XLS, PDF, and the OFX bank-feed family (OFX,
// QFX, QBO).
//
// # Scope of this slice
//
//   - Format taxonomy mirroring App\Enums\BankStatementFormat, including upload
//     extension and content-sniff alias rules.
//   - CSV statement sniffing and parsing: delimiter sniffing (comma, semicolon,
//     tab, pipe), header normalization and SHA-1 header signatures, synonym-based
//     column mapping detection, date format guessing with ambiguity reporting,
//     decimal separator detection (Anglo and EU), running-balance sign-flip
//     detection, exact integer cents parsing, and row-level skip diagnostics.
//   - OOXML .xlsx sniffing and parsing of the first worksheet only, using the
//     Go standard library (archive/zip and encoding/xml) with the same header
//     normalization and ColumnMapping path as CSV. Excel date serials (1900
//     and 1904 date systems) become YYYY-MM-DD, numeric cells keep four
//     decimal places of precision the way OpenSpout's stringifyCell does, and
//     omitted cells stay aligned so blank columns survive. Decompressed XML
//     is capped at eight times Limits.MaxBytes, and at 64 MiB.
//   - Legacy binary .xls (BIFF8) workbooks through the same first-sheet and
//     column-mapping path. The Compound File container is read with
//     github.com/richardlehane/mscfb (already an Excelize dependency) and a
//     bounded BIFF8 decoder; no separate spreadsheet library is added.
//   - PDF statements: poppler's `pdftotext -layout -nopgbrk` extracts the text
//     layer behind a small injectable interface with a timeout and bounded
//     output, then Laravel's PdfTextStructurer balance-delta and trailing-
//     amount rules produce normalized transactions.
//   - OFX 1.x (SGML), OFX 2.x (XML), QFX (Quicken), and QBO (QuickBooks Web
//     Connect) statement sniffing and parsing for both bank (<STMTRS>) and credit
//     card (<CCSTMTRS>) feeds, preserving stable <FITID> identifiers, statement
//     date range, ledger/available balances, currency, and institution metadata.
//   - File encoding normalization (UTF-8, UTF-8 BOM, UTF-16 LE/BE BOM,
//     Windows-1252, ISO-8859-1, CRLF/LF/CR line endings, binary/NUL rejection)
//     and strict resource bounds (max bytes, rows, columns, cell bytes,
//     transactions) so oversized inputs fail explicitly instead of truncating.
//   - Deterministic SHA-1 line fingerprinting matching Laravel's
//     StatementFingerprint and DescriptionNormalizer, plus deterministic
//     transaction pagination and date-range windowing over parsed statements.
//
// # Deferred
//
//   - Password-protected Excel workbooks. Laravel's OpenSpout reader has no
//     password option, so the port refuses encrypted OOXML and BIFF workbooks
//     with ErrEncryptedWorkbook instead of accepting a password.
//   - BIFF5 and older binary workbooks (ErrLegacyXLS).
//   - Worksheets after the first, formulas that have no cached result,
//     pivot caches, charts, and locale-specific built-in number formats
//     outside the standard date ids 14–22 and 45–47.
//   - Excel's fictional 1900-02-29 leap day: serials before 1900-03-01 use
//     the 1899-12-30 epoch and are not separately corrected. Time-of-day on
//     a date cell is dropped when the cell is rendered as YYYY-MM-DD.
//   - PDF layouts that need the optional AI fallback. Scanned image PDFs,
//     true user-password PDFs, and layouts the deterministic rules cannot read
//     return Laravel's CSV/OFX guidance.
//   - Database persistence, import profile storage, and cross-import dedupe.
//   - Ledger/bill/transfer matching, rule suggestions, AI inference, and commit
//     into bank reconciliations.
//   - Background job scheduling and UI screens.
//
// All operations in this package are pure and isolated from live data,
// PocketBase storage, and external network/AI providers.
package bankstatement
