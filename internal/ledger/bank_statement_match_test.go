package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

// postFXBankJournalEntry inserts a posted journal entry with an explicit
// foreign-currency memo on the bank line (matching Laravel's DepositPoster /
// ExpensePoster shape on foreign bank accounts).
func postFXBankJournalEntry(
	t *testing.T,
	app core.App,
	companyID string,
	bankAcc *core.Record,
	contraAcc *core.Record,
	entryDate string,
	homeSignedCents int64,
	lineCurrency string,
	fxRate string,
	foreignSignedCents int64,
	sourceKind string,
	memo string,
) (*core.Record, *core.Record) {
	t.Helper()

	entriesCol, err := app.FindCollectionByNameOrId(ledger.CollectionJournalEntries)
	if err != nil {
		t.Fatalf("find journal_entries: %v", err)
	}
	linesCol, err := app.FindCollectionByNameOrId(ledger.CollectionJournalLines)
	if err != nil {
		t.Fatalf("find journal_lines: %v", err)
	}

	entryPubID, err := ledger.NextSequence(app, ledger.SequenceScopePublicJournalEntries)
	if err != nil {
		t.Fatalf("next entry seq: %v", err)
	}
	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPubID)
	entry.Set("company", companyID)
	entry.Set("entry_no", "JE-FX-"+strings.TrimPrefix(entryDate, "2026-")+"-"+string(rune('A'+(entryPubID%26)))+time.Now().Format("150405.000000"))
	entry.Set("entry_date", entryDate)
	entry.Set("memo", memo)
	if sourceKind != "" {
		entry.Set("source_kind", sourceKind)
		entry.Set("source_public_id", int64(1))
		entry.Set("has_source_public_id", true)
	}
	entry.Set("is_posted", true)
	entry.Set("posted_at", time.Now().UTC())
	entry.Set("revision", int64(1))
	if err := app.Save(entry); err != nil {
		t.Fatalf("save fx journal entry: %v", err)
	}

	homeAbs := homeSignedCents
	if homeAbs < 0 {
		homeAbs = -homeAbs
	}
	foreignAbs := foreignSignedCents
	if foreignAbs < 0 {
		foreignAbs = -foreignAbs
	}

	bankLinePubID, err := ledger.NextSequence(app, ledger.SequenceScopePublicJournalLines)
	if err != nil {
		t.Fatalf("next bank line seq: %v", err)
	}
	bankLine := core.NewRecord(linesCol)
	bankLine.Set("public_id", bankLinePubID)
	bankLine.Set("company", companyID)
	bankLine.Set("journal_entry", entry.Id)
	bankLine.Set("account", bankAcc.Id)
	bankLine.Set("line_order", 0)
	bankLine.Set("is_posted", true)
	bankLine.Set("entry_date", entryDate)
	bankLine.Set("memo", memo)
	if homeSignedCents >= 0 {
		bankLine.Set("debit_cents", homeAbs)
		bankLine.Set("credit_cents", int64(0))
	} else {
		bankLine.Set("debit_cents", int64(0))
		bankLine.Set("credit_cents", homeAbs)
	}
	if lineCurrency != "" {
		bankLine.Set("currency_code", lineCurrency)
		bankLine.Set("fx_rate", fxRate)
		if foreignSignedCents >= 0 {
			bankLine.Set("foreign_debit_cents", foreignAbs)
			bankLine.Set("foreign_credit_cents", int64(0))
		} else {
			bankLine.Set("foreign_debit_cents", int64(0))
			bankLine.Set("foreign_credit_cents", foreignAbs)
		}
	}
	if err := app.Save(bankLine); err != nil {
		t.Fatalf("save fx bank line: %v", err)
	}

	contraLinePubID, err := ledger.NextSequence(app, ledger.SequenceScopePublicJournalLines)
	if err != nil {
		t.Fatalf("next contra line seq: %v", err)
	}
	contraLine := core.NewRecord(linesCol)
	contraLine.Set("public_id", contraLinePubID)
	contraLine.Set("company", companyID)
	contraLine.Set("journal_entry", entry.Id)
	contraLine.Set("account", contraAcc.Id)
	contraLine.Set("line_order", 1)
	contraLine.Set("is_posted", true)
	contraLine.Set("entry_date", entryDate)
	contraLine.Set("memo", memo)
	if homeSignedCents >= 0 {
		contraLine.Set("debit_cents", int64(0))
		contraLine.Set("credit_cents", homeAbs)
	} else {
		contraLine.Set("debit_cents", homeAbs)
		contraLine.Set("credit_cents", int64(0))
	}
	if err := app.Save(contraLine); err != nil {
		t.Fatalf("save fx contra line: %v", err)
	}

	return entry, bankLine
}

func seedCreatedHistoryLine(
	t *testing.T,
	app core.App,
	companyID string,
	bankAcc *core.Record,
	accountPubID int64,
	txnDate string,
	amountCents int64,
	description string,
	suggestedAccount *core.Record,
	suggestedContact *core.Record,
) *core.Record {
	t.Helper()

	importsCol, err := app.FindCollectionByNameOrId(ledger.CollectionBankStatementImports)
	if err != nil {
		t.Fatalf("find imports col: %v", err)
	}
	linesCol, err := app.FindCollectionByNameOrId(ledger.CollectionBankStatementLines)
	if err != nil {
		t.Fatalf("find lines col: %v", err)
	}

	impPubID, err := ledger.NextSequence(app, ledger.SequenceScopePublicBankStatementImports)
	if err != nil {
		t.Fatalf("next import seq: %v", err)
	}
	imp := core.NewRecord(importsCol)
	imp.Set("public_id", impPubID)
	imp.Set("company", companyID)
	imp.Set("account", bankAcc.Id)
	imp.Set("source_format", string(bankstatement.FormatCSV))
	imp.Set("original_filename", "history.csv")
	imp.Set("status", ledger.BankStatementImportStatusCommitted)
	imp.Set("line_count", 1)
	imp.Set("created_count", 1)
	if err := app.Save(imp); err != nil {
		t.Fatalf("save history import: %v", err)
	}

	linePubID, err := ledger.NextSequence(app, ledger.SequenceScopePublicBankStatementLines)
	if err != nil {
		t.Fatalf("next line seq: %v", err)
	}
	ln := core.NewRecord(linesCol)
	ln.Set("public_id", linePubID)
	ln.Set("company", companyID)
	ln.Set("bank_statement_import", imp.Id)
	ln.Set("account", bankAcc.Id)
	ln.Set("line_order", 0)
	ln.Set("txn_date", txnDate)
	ln.Set("amount_cents", amountCents)
	ln.Set("description", description)
	ln.Set("fingerprint", bankstatement.Fingerprint(accountPubID, txnDate, amountCents, description, ""))
	ln.Set("match_status", ledger.StatementLineMatchStatusCreated)
	if suggestedAccount != nil {
		ln.Set("suggested_account", suggestedAccount.Id)
	}
	if suggestedContact != nil {
		ln.Set("suggested_contact", suggestedContact.Id)
	}
	if err := app.Save(ln); err != nil {
		t.Fatalf("save history line: %v", err)
	}
	return ln
}

func insertMatchTestContact(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	displayName string,
	active bool,
	defaultExpenseAcc *core.Record,
	defaultTaxCode *core.Record,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionContacts)
	if err != nil {
		t.Fatalf("find contacts col: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("display_name", displayName)
	rec.Set("is_vendor", true)
	rec.Set("is_active", active)
	if defaultExpenseAcc != nil {
		rec.Set("default_expense_account", defaultExpenseAcc.Id)
	}
	if defaultTaxCode != nil {
		rec.Set("default_tax_code", defaultTaxCode.Id)
	}
	if err := app.Save(rec); err != nil {
		t.Fatalf("save contact %s: %v", displayName, err)
	}
	return rec
}

func insertMatchTestTaxCode(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	code string,
	appliesTo string,
	active bool,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatalf("find tax_codes col: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("code", code)
	rec.Set("name", code)
	rec.Set("rate", "5.0000")
	rec.Set("applies_to", appliesTo)
	rec.Set("is_recoverable", true)
	rec.Set("is_active", active)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save tax code %s: %v", code, err)
	}
	return rec
}

// TestBankStatementMatchConfidencePassesAndReasons verifies exact parity with
// Laravel StatementMatcher across Pass A (100), Pass B unique (85), Pass B
// multiple nearby (60, unclaimed), Pass C different date (50, unclaimed),
// Unmatched (nil), and Duplicate (nil, committed & within-file).
func TestBankStatementMatchConfidencePassesAndReasons(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9801, "1000", "Operating", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9802, "4000", "Sales", "income", "income", "credit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9803, "6010", "Bank Charges", "expense", "expense", "debit", "CAD")

	// Seed ledger entries:
	// 1) Exact match on 2026-01-05 (+2000.00)
	_, exactLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-05", 9801, 9802, 200000, "Payroll deposit")
	exactBankLineID := exactLines[9801]

	// 2) Unique near-date match: ledger on 2026-01-12 (-120.00), statement on 2026-01-09 (3 days apart <= 4)
	_, nearLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-12", 9803, 9801, 12000, "Hydro bill")
	nearBankLineID := nearLines[9801]

	// 3) Multiple near-date candidates (-25.00): 2026-01-17 (2 days away) and 2026-01-19 (4 days away) for statement 2026-01-15
	_, multiFarLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-19", 9803, 9801, 2500, "Parking far")
	_, multiNearLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-17", 9803, 9801, 2500, "Parking near")
	_ = multiFarLines
	multiNearestBankLineID := multiNearLines[9801]

	// 4) Outside date window (+500.00): ledger on 2026-01-30, statement on 2026-01-10 (20 days apart > 4)
	_, offDateLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-30", 9801, 9802, 50000, "Consulting")
	offDateBankLineID := offDateLines[9801]

	// 5) Prior committed import to exercise committed-fingerprint duplicate detection.
	priorCSV := []byte("Date,Description,Amount\n2026-01-02,OLD FEE,-5.00\n")
	priorImp, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9801,
		OriginalFilename: "prior.csv",
		Data:             priorCSV,
	})
	if err != nil {
		t.Fatalf("stage prior import: %v", err)
	}
	markBankStatementImportCommitted(t, env.app, env.company.Id, priorImp.ID)

	// Stage current statement containing one line for every bucket (plus within-file duplicate).
	stmtCSV := []byte(strings.Join([]string{
		"Date,Description,Amount",
		"2026-01-02,OLD FEE,-5.00",       // committed duplicate
		"2026-01-05,PAYROLL,2000.00",     // Pass A exact (100)
		"2026-01-09,HYDRO,-120.00",       // Pass B unique near (85)
		"2026-01-10,CONSULTING,500.00",   // Pass C off-date (50)
		"2026-01-15,PARKING,-25.00",      // Pass B multiple nearby (60)
		"2026-01-20,BRAND NEW FEE,-7.77", // Unmatched
		"2026-01-20,BRAND NEW FEE,-7.77", // Within-file duplicate
	}, "\n") + "\n")

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9801,
		OriginalFilename: "jan.csv",
		Data:             stmtCSV,
	})
	if err != nil {
		t.Fatalf("stage statement: %v", err)
	}

	jeBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	jlBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id)
	auditBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionAuditRows, env.company.Id)

	// 1. Read-only staff preview MUST NOT mutate import status, lines, audit rows, or books.
	preview, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("preview matches: %v", err)
	}
	if preview.Persisted || preview.Status != ledger.BankStatementImportStatusParsed {
		t.Fatalf("expected non-persisted parsed preview, got persisted=%v status=%q", preview.Persisted, preview.Status)
	}
	if preview.AccountCurrency != "CAD" || preview.CurrencyMismatch || preview.DateToleranceDays != 4 {
		t.Fatalf("unexpected preview header: %+v", preview)
	}
	wantSummary := ledger.BankStatementMatchSummary{Total: 7, Matched: 2, Suggested: 2, Unmatched: 1, Duplicate: 2}
	if preview.Summary != wantSummary {
		t.Fatalf("preview summary = %+v, want %+v", preview.Summary, wantSummary)
	}

	// Verify DB was completely untouched by read-only preview.
	reloadedAfterPreview, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, staged.ID)
	if err != nil {
		t.Fatalf("reload after preview: %v", err)
	}
	if reloadedAfterPreview.Status != ledger.BankStatementImportStatusParsed || reloadedAfterPreview.MatchedCount != 0 {
		t.Fatalf("read-only preview mutated import: status=%q matched=%d", reloadedAfterPreview.Status, reloadedAfterPreview.MatchedCount)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionAuditRows, env.company.Id); got != auditBefore {
		t.Fatalf("read-only preview wrote audit rows: before=%d after=%d", auditBefore, got)
	}

	// 2. Persist staged match verdicts (still zero writes to books).
	matched, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("match import: %v", err)
	}
	if !matched.Persisted || matched.Status != ledger.BankStatementImportStatusReady || matched.Summary != wantSummary {
		t.Fatalf("unexpected persisted match result: persisted=%v status=%q summary=%+v", matched.Persisted, matched.Status, matched.Summary)
	}

	assertLine := func(idx int, wantStatus string, wantConf *int, wantReason string, wantJL *int64) {
		t.Helper()
		lp := matched.Lines[idx]
		if lp.Line.MatchStatus != wantStatus {
			t.Fatalf("line[%d] (%s) status = %q, want %q", idx, lp.Line.Description, lp.Line.MatchStatus, wantStatus)
		}
		if (lp.Line.MatchConfidence == nil) != (wantConf == nil) || (wantConf != nil && *lp.Line.MatchConfidence != *wantConf) {
			t.Fatalf("line[%d] (%s) confidence = %v, want %v", idx, lp.Line.Description, lp.Line.MatchConfidence, wantConf)
		}
		if lp.Line.MatchReason != wantReason {
			t.Fatalf("line[%d] (%s) reason = %q, want %q", idx, lp.Line.Description, lp.Line.MatchReason, wantReason)
		}
		if (lp.Line.MatchedJournalLineID == nil) != (wantJL == nil) || (wantJL != nil && *lp.Line.MatchedJournalLineID != *wantJL) {
			t.Fatalf("line[%d] (%s) matched_journal_line_id = %v, want %v", idx, lp.Line.Description, lp.Line.MatchedJournalLineID, wantJL)
		}
		if wantJL != nil {
			if lp.Candidate == nil || lp.Candidate.JournalLineID != *wantJL {
				t.Fatalf("line[%d] missing or mismatched candidate preview: %+v", idx, lp.Candidate)
			}
		} else if lp.Candidate != nil {
			t.Fatalf("line[%d] unexpected candidate preview: %+v", idx, lp.Candidate)
		}
	}

	assertLine(0, ledger.StatementLineMatchStatusDuplicate, nil, "Already imported in a previous statement.", nil)
	assertLine(1, ledger.StatementLineMatchStatusMatched, intPtr(100), "Exact amount and date.", &exactBankLineID)
	assertLine(2, ledger.StatementLineMatchStatusMatched, intPtr(85), "4-day amount match.", &nearBankLineID)
	assertLine(3, ledger.StatementLineMatchStatusSuggested, intPtr(50), "Amount matches an entry on a different date.", &offDateBankLineID)
	assertLine(4, ledger.StatementLineMatchStatusSuggested, intPtr(60), "Amount matches several nearby entries.", &multiNearestBankLineID)
	assertLine(5, ledger.StatementLineMatchStatusUnmatched, nil, "No matching entry — add it.", nil)
	assertLine(6, ledger.StatementLineMatchStatusDuplicate, nil, "Already imported in a previous statement.", nil)

	// Reload through GetBankStatementImport to verify persisted state & counts.
	reloaded, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, staged.ID)
	if err != nil {
		t.Fatalf("get matched import: %v", err)
	}
	if reloaded.Status != ledger.BankStatementImportStatusReady || reloaded.LineCount != 7 || reloaded.MatchedCount != 2 || reloaded.DuplicateCount != 2 {
		t.Fatalf("reloaded header mismatch: status=%q lines=%d matched=%d dup=%d", reloaded.Status, reloaded.LineCount, reloaded.MatchedCount, reloaded.DuplicateCount)
	}
	if reloaded.Lines[1].MatchedJournalLineID == nil || *reloaded.Lines[1].MatchedJournalLineID != exactBankLineID {
		t.Fatalf("reloaded line 1 matched_journal_line_id = %v, want %d", reloaded.Lines[1].MatchedJournalLineID, exactBankLineID)
	}

	// Custom tolerance override (2 days): the 3-day-apart Hydro line drops from Pass B (85) to Pass C (50).
	tightPreview, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID:          staged.ID,
		DateToleranceDays: intPtr(2),
	})
	if err != nil {
		t.Fatalf("tight tolerance preview: %v", err)
	}
	if tightPreview.Lines[2].Line.MatchStatus != ledger.StatementLineMatchStatusSuggested ||
		tightPreview.Lines[2].Line.MatchConfidence == nil || *tightPreview.Lines[2].Line.MatchConfidence != 50 {
		t.Fatalf("expected 3-day-apart line to fall back to Pass C (50) with 2-day tolerance, got %+v", tightPreview.Lines[2].Line)
	}

	// Zero writes to books!
	if jeAfter := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id); jeAfter != jeBefore {
		t.Fatalf("match mutated journal_entries: before=%d after=%d", jeBefore, jeAfter)
	}
	if jlAfter := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id); jlAfter != jlBefore {
		t.Fatalf("match mutated journal_lines: before=%d after=%d", jlBefore, jlAfter)
	}
	if recs := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, env.company.Id); recs != 0 {
		t.Fatalf("match created %d bank_reconciliations", recs)
	}
	if integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id); err != nil || !integrity.OK {
		t.Fatalf("ledger integrity failed: ok=%v err=%v issues=%+v", integrity.OK, err, integrity.Issues)
	}
	if auditRep, err := audit.Verify(env.app, env.company.Id); err != nil || !auditRep.OK {
		t.Fatalf("audit verify failed: ok=%v err=%v", auditRep.OK, err)
	}
}

// TestBankStatementMatchDeterministicContention verifies one-to-one greedy
// contention across Pass A vs Pass B, same-date Pass A, and Pass B ties.
func TestBankStatementMatchDeterministicContention(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9811, "1000", "Operating", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9812, "4000", "Sales", "income", "income", "credit", "CAD")

	// 1. Pass A (exact) MUST beat Pass B (earlier-dated near line) for ONE candidate.
	_, oneLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-10", 9811, 9812, 10000, "Single 100")
	oneBankLineID := oneLines[9811]

	// 2. Two statement lines with distinct FITIDs on the same date competing for ONE exact candidate.
	_, sameDayLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-15", 9811, 9812, 20000, "Single 200")
	sameDayBankLineID := sameDayLines[9811]

	// 3. Two unresolved near-date statement lines competing for ONE Pass B candidate.
	_, nearOneLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-22", 9811, 9812, 30000, "Single 300")
	nearOneBankLineID := nearOneLines[9811]

	ofx := "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>CAD<BANKTRANLIST><DTSTART>20260201<DTEND>20260228" +
		// Pass B near line comes FIRST in date order, Pass A exact comes SECOND:
		"<STMTTRN><DTPOSTED>20260208<TRNAMT>100.00<FITID>FIT-NEAR-100<NAME>NEAR 100</STMTTRN>" +
		"<STMTTRN><DTPOSTED>20260210<TRNAMT>100.00<FITID>FIT-EXACT-100<NAME>EXACT 100</STMTTRN>" +
		// Two identical-date/amount lines with distinct FITIDs competing for one 200.00 entry:
		"<STMTTRN><DTPOSTED>20260215<TRNAMT>200.00<FITID>FIT-FIRST-200<NAME>SAME DAY A</STMTTRN>" +
		"<STMTTRN><DTPOSTED>20260215<TRNAMT>200.00<FITID>FIT-SECOND-200<NAME>SAME DAY B</STMTTRN>" +
		// Two Pass B lines within 4 days of one 300.00 entry on 2026-02-22:
		"<STMTTRN><DTPOSTED>20260220<TRNAMT>300.00<FITID>FIT-NEAR-300-A<NAME>NEAR 300 A</STMTTRN>" +
		"<STMTTRN><DTPOSTED>20260221<TRNAMT>300.00<FITID>FIT-NEAR-300-B<NAME>NEAR 300 B</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>0.00<DTASOF>20260228</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9811,
		OriginalFilename: "contention.ofx",
		Data:             []byte(ofx),
	})
	if err != nil {
		t.Fatalf("stage contention ofx: %v", err)
	}

	res, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID:           staged.ID,
		IncludeSuggestions: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("preview contention: %v", err)
	}

	// Pass A exact (index 1) wins over earlier Pass B (index 0).
	if res.Lines[0].Line.MatchStatus != ledger.StatementLineMatchStatusUnmatched || res.Lines[0].Line.MatchedJournalLineID != nil {
		t.Fatalf("earlier Pass B line should NOT steal Pass A candidate: %+v", res.Lines[0].Line)
	}
	if res.Lines[1].Line.MatchStatus != ledger.StatementLineMatchStatusMatched || res.Lines[1].Line.MatchedJournalLineID == nil || *res.Lines[1].Line.MatchedJournalLineID != oneBankLineID {
		t.Fatalf("Pass A exact line should win candidate %d: %+v", oneBankLineID, res.Lines[1].Line)
	}

	// Earlier public_id (index 2) wins same-day exact candidate; index 3 stays unmatched.
	if res.Lines[2].Line.MatchStatus != ledger.StatementLineMatchStatusMatched || *res.Lines[2].Line.MatchedJournalLineID != sameDayBankLineID {
		t.Fatalf("first same-day line should win candidate %d: %+v", sameDayBankLineID, res.Lines[2].Line)
	}
	if res.Lines[3].Line.MatchStatus != ledger.StatementLineMatchStatusUnmatched || res.Lines[3].Line.MatchedJournalLineID != nil {
		t.Fatalf("second same-day line must remain unmatched: %+v", res.Lines[3].Line)
	}

	// Earlier txn_date/public_id (index 4) claims unique Pass B candidate; index 5 stays unmatched.
	if res.Lines[4].Line.MatchStatus != ledger.StatementLineMatchStatusMatched || *res.Lines[4].Line.MatchedJournalLineID != nearOneBankLineID || *res.Lines[4].Line.MatchConfidence != 85 {
		t.Fatalf("first Pass B line should claim candidate %d (85): %+v", nearOneBankLineID, res.Lines[4].Line)
	}
	if res.Lines[5].Line.MatchStatus != ledger.StatementLineMatchStatusUnmatched || res.Lines[5].Line.MatchedJournalLineID != nil {
		t.Fatalf("second Pass B line must remain unmatched once candidate claimed: %+v", res.Lines[5].Line)
	}
}

// TestBankStatementMatchExclusionsMarkedReconciledCommittedVoidAndDraft verifies
// every ledger candidate exclusion rule: draft, void + unsettled void reversal,
// settled void reversal kept, non-void reversal kept, legacy cleared, reconciled,
// in-progress marked_line_ids, and committed statement match.
func TestBankStatementMatchExclusionsMarkedReconciledCommittedVoidAndDraft(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9821, "1000", "Operating", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9822, "4000", "Sales", "income", "income", "credit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9823, "6010", "Bank Charges", "expense", "expense", "debit", "CAD")

	// 1. Draft (unposted) entry: +111.00 -> MUST be excluded.
	if _, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      false,
		EntryDate: "2026-03-01",
		Memo:      "Draft deposit",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 9821, DebitCents: 11100},
			{AccountID: 9822, CreditCents: 11100},
		},
	}); err != nil {
		t.Fatalf("create draft entry: %v", err)
	}

	// 2. Unsettled void pair: -222.00 on 2026-03-02, voided -> BOTH original (-222.00) and reversal (+222.00) MUST be excluded.
	voidEntryID, _ := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-02", 9823, 9821, 22200, "Voided cheque")
	if _, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: voidEntryID,
	}); err != nil {
		t.Fatalf("void cheque entry: %v", err)
	}

	// 3. Accrual reversal (non-void reverse): +333.00 original and -333.00 reversal -> BOTH kept!
	accrualID, _ := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-03", 9821, 9822, 33300, "Accrual deposit")
	revRes, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionReverse,
		EntryID:  accrualID,
		Revision: 2,
		Date:     "2026-03-04",
		Memo:     "Accrual reversal",
	})
	if err != nil {
		t.Fatalf("reverse accrual entry: %v", err)
	}
	if _, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  revRes.ReversalID,
		Revision: revRes.Revision,
	}); err != nil {
		t.Fatalf("post accrual reversal: %v", err)
	}
	accrualRevBankLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, revRes.ReversalID)[9821]

	// 3b. Settled void pair: original cheque (-250.00) voided (reversal +250.00) where the original
	// half carries a legacy cleared_at stamp. Because one half of the void pair is settled, the
	// reversal (+250.00) IS kept as a candidate (JournalLine::scopeWithoutUnsettledVoids parity).
	settledVoidID, settledVoidLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-03", 9823, 9821, 25000, "Settled void orig")
	settledVoidRes, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: settledVoidID,
	})
	if err != nil {
		t.Fatalf("void settled cheque: %v", err)
	}
	settledOrigLine := findJournalLineRecord(t, env.app, env.company.Id, settledVoidLines[9821])
	settledOrigLine.Set("cleared_at", time.Now().UTC())
	if err := env.app.Save(settledOrigLine); err != nil {
		t.Fatalf("clear settled void orig: %v", err)
	}
	settledVoidRevLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, settledVoidRes.ReversalID)[9821]

	// 4. Legacy cleared line: +444.00 -> MUST be excluded.
	_, clearedLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-05", 9821, 9822, 44400, "Legacy cleared")
	clearedRec := findJournalLineRecord(t, env.app, env.company.Id, clearedLines[9821])
	clearedRec.Set("cleared_at", time.Now().UTC())
	if err := env.app.Save(clearedRec); err != nil {
		t.Fatalf("stamp cleared_at: %v", err)
	}

	// 5. Completed bank reconciliation line: +555.00 -> MUST be excluded.
	_, recLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-06", 9821, 9822, 55500, "Reconciled deposit")
	recBankLineID := recLines[9821]
	rec1, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          9821,
		StatementDate:      "2026-03-06",
		EndingBalanceCents: 99900, // 44400 (auto-marked legacy) + 55500 = 99900
	})
	if err != nil {
		t.Fatalf("begin rec1: %v", err)
	}
	if _, err := svc.ToggleBankReconciliationMark(ctx, env.actor, env.company.Id, rec1.ID, recBankLineID); err != nil {
		t.Fatalf("mark rec1 line: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, rec1.ID); err != nil {
		t.Fatalf("complete rec1: %v", err)
	}

	// 6. Marked (ticked in an IN-PROGRESS reconciliation, NOT yet completed): +666.00 -> MUST be excluded.
	_, markedLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-07", 9821, 9822, 66600, "Marked in progress")
	markedBankLineID := markedLines[9821]
	rec2, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          9821,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: 166500,
	})
	if err != nil {
		t.Fatalf("begin rec2: %v", err)
	}
	if _, err := svc.ToggleBankReconciliationMark(ctx, env.actor, env.company.Id, rec2.ID, markedBankLineID); err != nil {
		t.Fatalf("mark in-progress line: %v", err)
	}

	// 7. Already matched in a PRIOR COMMITTED statement import (different fingerprint/description so not deduped,
	// testing specifically that matched_journal_line exclusion blocks double-matching!): +777.00 -> MUST be excluded.
	_, committedMatchLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-08", 9821, 9822, 77700, "Committed match")
	priorMatchImp, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9821,
		OriginalFilename: "prior-match.csv",
		Data:             []byte("Date,Description,Amount\n2026-03-08,ORIGINAL DESC,777.00\n"),
	})
	if err != nil {
		t.Fatalf("stage prior match import: %v", err)
	}
	priorMatched, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: priorMatchImp.ID,
	})
	if err != nil || priorMatched.Summary.Matched != 1 || *priorMatched.Lines[0].Line.MatchedJournalLineID != committedMatchLines[9821] {
		t.Fatalf("expected prior import to match 777.00: res=%+v err=%v", priorMatched, err)
	}
	markBankStatementImportCommitted(t, env.app, env.company.Id, priorMatchImp.ID)

	// 8. Control: eligible uncleared entry +888.00 -> MUST match!
	_, eligibleLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-09", 9821, 9822, 88800, "Eligible deposit")
	eligibleBankLineID := eligibleLines[9821]

	// Stage new statement testing all 10 lines (different description for 777.00 so fingerprint is NOT a duplicate).
	settledRevDate := findJournalLineRecord(t, env.app, env.company.Id, settledVoidRevLineID).GetString("entry_date")
	csv := []byte(strings.Join([]string{
		"Date,Description,Amount",
		"2026-03-01,DRAFT,111.00",
		"2026-03-02,VOID ORIG,-222.00",
		"2026-03-02,VOID REV,222.00",
		"2026-03-04,ACCRUAL REV,-333.00",
		"2026-03-05,CLEARED,444.00",
		"2026-03-06,RECONCILED,555.00",
		"2026-03-07,MARKED,666.00",
		"2026-03-08,RENAMED COMMITTED MATCH,777.00",
		"2026-03-09,ELIGIBLE,888.00",
		settledRevDate + ",SETTLED VOID REV,250.00",
	}, "\n") + "\n")

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9821,
		OriginalFilename: "exclusions.csv",
		Data:             csv,
	})
	if err != nil {
		t.Fatalf("stage exclusions csv: %v", err)
	}

	res, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID:           staged.ID,
		IncludeSuggestions: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("preview exclusions: %v", err)
	}

	// Only index 3 (accrual reversal -333.00), index 8 (eligible +888.00), and index 9 (settled void reversal +250.00) should match!
	if res.Summary.Matched != 3 || res.Summary.Unmatched != 7 || res.Summary.Suggested != 0 {
		t.Fatalf("exclusions summary = %+v, want matched=3 unmatched=7 suggested=0", res.Summary)
	}
	for _, idx := range []int{0, 1, 2, 4, 5, 6, 7} {
		if res.Lines[idx].Line.MatchStatus != ledger.StatementLineMatchStatusUnmatched || res.Lines[idx].Line.MatchedJournalLineID != nil {
			t.Fatalf("excluded line[%d] (%s) unexpectedly matched: %+v", idx, res.Lines[idx].Line.Description, res.Lines[idx].Line)
		}
	}
	if *res.Lines[3].Line.MatchedJournalLineID != accrualRevBankLineID {
		t.Fatalf("accrual reversal line matched %v, want %d", res.Lines[3].Line.MatchedJournalLineID, accrualRevBankLineID)
	}
	if *res.Lines[8].Line.MatchedJournalLineID != eligibleBankLineID {
		t.Fatalf("eligible line matched %v, want %d", res.Lines[8].Line.MatchedJournalLineID, eligibleBankLineID)
	}
	if *res.Lines[9].Line.MatchedJournalLineID != settledVoidRevLineID {
		t.Fatalf("settled void reversal line matched %v, want %d", res.Lines[9].Line.MatchedJournalLineID, settledVoidRevLineID)
	}
}

// TestBankStatementMatchForeignCurrencyAndBankIsolation mirrors Laravel
// ForeignAccountReconciliationTest statement-matching cases plus bank/tenant
// isolation and OFX CURDEF mismatch protection.
func TestBankStatementMatchForeignCurrencyAndBankIsolation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Home currency is CAD. Add USD bank, CAD bank, income, expense, and a second company USD bank.
	usdBank := insertBankRecTestAccount(t, env, env.company, 9831, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	cadBank := insertBankRecTestAccount(t, env, env.company, 9832, "1000", "CAD Chequing", "asset", "bank", "debit", "CAD")
	income := insertBankRecTestAccount(t, env, env.company, 9833, "4000", "Sales", "income", "income", "credit", "CAD")
	expense := insertBankRecTestAccount(t, env, env.company, 9834, "6010", "Bank Charges", "expense", "expense", "debit", "CAD")
	otherUSDBank := insertBankRecTestAccount(t, env, env.other, 9835, "1015", "Other Co USD", "asset", "bank", "debit", "USD")
	otherIncome := insertBankRecTestAccount(t, env, env.other, 9836, "4000", "Other Sales", "income", "income", "credit", "CAD")

	// 1. USD deposit: +1,000.00 USD at 1.40 -> +1,400.00 CAD home.
	_, usdDepLine := postFXBankJournalEntry(t, env.app, env.company.Id, usdBank, income, "2026-03-01", 140000, "USD", "1.40", 100000, "deposit", "USD deposit")
	usdDepPubID := int64(usdDepLine.GetFloat("public_id"))

	// 2. USD outflow: -50.00 USD at 1.35 -> -67.50 CAD home.
	_, usdOutLine := postFXBankJournalEntry(t, env.app, env.company.Id, usdBank, expense, "2026-03-05", -6750, "USD", "1.35", -5000, "cheque", "USD wire fee")
	usdOutPubID := int64(usdOutLine.GetFloat("public_id"))

	// 3. Memo-less manual JE on USD bank (+135.00 CAD, no currency_code) -> MUST NOT match!
	postFXBankJournalEntry(t, env.app, env.company.Id, usdBank, income, "2026-03-02", 13500, "", "", 0, "", "Manual no USD memo")

	// 4. Third-currency memo (EUR on USD bank) -> MUST NOT match!
	postFXBankJournalEntry(t, env.app, env.company.Id, usdBank, income, "2026-03-03", 9000, "EUR", "1.50", 6000, "", "Wrong currency EUR")

	// 5. Legacy memo-less bank_statement_import figure (+100.00) on USD bank -> MUST match on home cents!
	_, legacyFeedLine := postFXBankJournalEntry(t, env.app, env.company.Id, usdBank, income, "2026-03-04", 10000, "", "", 0, "bank_statement_import", "Legacy feed line")
	legacyFeedPubID := int64(legacyFeedLine.GetFloat("public_id"))

	// 6. Same-amount deposit on CAD bank (+250.00) and Other Co USD bank (+750.00) -> MUST NOT leak into USD bank!
	postFXBankJournalEntry(t, env.app, env.company.Id, cadBank, income, "2026-03-06", 25000, "", "", 0, "", "CAD deposit")
	postFXBankJournalEntry(t, env.app, env.other.Id, otherUSDBank, otherIncome, "2026-03-07", 105000, "USD", "1.40", 75000, "deposit", "Other tenant USD")

	usdCSV := []byte(strings.Join([]string{
		"Date,Description,Amount",
		"2026-03-01,USD DEPOSIT,1000.00",      // matches usdDepPubID (NOT home 1400.00)
		"2026-03-01,WRONG HOME AMT,1400.00",   // must NOT match home cents
		"2026-03-02,MANUAL NO MEMO,135.00",    // must NOT match memo-less manual JE
		"2026-03-03,EUR MEMO,60.00",           // must NOT match EUR memo on USD account
		"2026-03-04,LEGACY FEED,100.00",       // matches legacyFeedPubID
		"2026-03-05,USD WIRE FEE,-50.00",      // matches usdOutPubID
		"2026-03-06,CAD BANK LEAK,250.00",     // different bank account -> unmatched
		"2026-03-07,OTHER TENANT LEAK,750.00", // different tenant -> unmatched
	}, "\n") + "\n")

	stagedUSD, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9831,
		OriginalFilename: "usd-march.csv",
		Data:             usdCSV,
	})
	if err != nil {
		t.Fatalf("stage usd csv: %v", err)
	}

	usdMatch, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID:           stagedUSD.ID,
		IncludeSuggestions: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("preview usd matches: %v", err)
	}
	if usdMatch.AccountCurrency != "USD" || usdMatch.CurrencyMismatch {
		t.Fatalf("unexpected usd header: %+v", usdMatch)
	}
	if usdMatch.Summary.Matched != 3 || usdMatch.Summary.Unmatched != 5 || usdMatch.Summary.Suggested != 0 {
		t.Fatalf("usd summary = %+v, want matched=3 unmatched=5 suggested=0", usdMatch.Summary)
	}
	if *usdMatch.Lines[0].Line.MatchedJournalLineID != usdDepPubID || usdMatch.Lines[0].Candidate.AmountCents != 100000 || usdMatch.Lines[0].Candidate.CurrencyCode != "USD" {
		t.Fatalf("usd deposit match mismatch: %+v", usdMatch.Lines[0])
	}
	if *usdMatch.Lines[4].Line.MatchedJournalLineID != legacyFeedPubID {
		t.Fatalf("legacy feed line match mismatch: %+v", usdMatch.Lines[4])
	}
	if *usdMatch.Lines[5].Line.MatchedJournalLineID != usdOutPubID {
		t.Fatalf("usd outflow match mismatch: %+v", usdMatch.Lines[5])
	}
	for _, idx := range []int{1, 2, 3, 6, 7} {
		if usdMatch.Lines[idx].Line.MatchStatus != ledger.StatementLineMatchStatusUnmatched {
			t.Fatalf("usd line[%d] (%s) should stay unmatched, got %+v", idx, usdMatch.Lines[idx].Line.Description, usdMatch.Lines[idx].Line)
		}
	}

	// Statement declared currency mismatch: EUR OFX uploaded to USD bank must set CurrencyMismatch=true and produce zero ledger matches.
	eurOFX := strings.ReplaceAll(oneTxnOFXFixture("FIT-EUR-1", "USD DEPOSIT", "1000.00", "20260301", "1000.00"), "<CURDEF>CAD", "<CURDEF>EUR")
	stagedEUR, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9831,
		OriginalFilename: "eur-wrong.ofx",
		Data:             []byte(eurOFX),
	})
	if err != nil {
		t.Fatalf("stage eur ofx: %v", err)
	}
	eurMatch, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: stagedEUR.ID,
	})
	if err != nil {
		t.Fatalf("preview eur mismatch: %v", err)
	}
	if !eurMatch.CurrencyMismatch || eurMatch.StatementCurrency != "EUR" || eurMatch.AccountCurrency != "USD" || eurMatch.Summary.Matched != 0 || eurMatch.Summary.Unmatched != 1 {
		t.Fatalf("expected currency mismatch to suppress auto-match: %+v", eurMatch)
	}
	if !strings.Contains(eurMatch.Lines[0].Line.MatchReason, "currency") {
		t.Fatalf("expected currency mismatch reason, got %q", eurMatch.Lines[0].Line.MatchReason)
	}
}

func TestBankStatementMerchantKeyNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Pre-Authorized Payment, L SOCIO DIGITAL FEE/FRA    ,", "pre authorized payment l socio digital fee fra"},
		{"PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 8812", "pre authorized payment l socio digital fee fra"},
		{"INTERAC E-TRANSFER 20260903 REF 1234", "interac e transfer"},
		{"INTERAC E-TRANSFER TO JOHN SMITH 20260903 REF 9981", "interac e transfer to john smith"},
		{"COFFEE SHOP #1234 CHICAGO IL", "coffee shop chicago il"},
		{"AMZN Mktp US*2K4RT8UJ3 AMAZON.COM", "amzn mktp us amazon com"},
		{"SQ *THE COFFEE BAR Seattle WA", "sq the coffee bar seattle wa"},
		{"ATM WITHDRAWAL $200.00 BRANCH 0421", "atm withdrawal branch"},
		{"PAYROLL DEPOSIT 2026-08-31", "payroll deposit"},
		{"7-ELEVEN 31022 DALLAS TX", "eleven dallas tx"},
		{"Tim Horton's 3 Sep 2026", "tim hortons"},
		{"HYDRO ONE BILL PAYMENT MAR 15, 2026 CONF 77A1B2", "hydro one bill payment"},
		{"CHQ 00123", "chq"},
		{"12345", ""},
		{"", ""},
		{"3 MARINA WAY PARKING", "marina way parking"},
		{"CAFÉ RENÉ #12 DETROIT MI", "café rené detroit mi"},
	}

	for _, tc := range cases {
		got := ledger.BankStatementMerchantKey(tc.in)
		if got != tc.want {
			t.Errorf("BankStatementMerchantKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got != "" && ledger.BankStatementMerchantKey(got) != got {
			t.Errorf("BankStatementMerchantKey not idempotent for %q: %q -> %q", tc.in, got, ledger.BankStatementMerchantKey(got))
		}
	}

	if ledger.IsUsableBankStatementMerchantKey(ledger.BankStatementMerchantKey("CHQ 00123")) {
		t.Fatal("CHQ 00123 key should not be usable")
	}
	if ledger.IsUsableBankStatementMerchantKey(ledger.BankStatementMerchantKey("FEE")) {
		t.Fatal("FEE key should not be usable")
	}
	if !ledger.IsUsableBankStatementMerchantKey(ledger.BankStatementMerchantKey("HYDRO 123")) {
		t.Fatal("HYDRO 123 key should be usable")
	}
}

// TestBankStatementMatchDeterministicSuggestions verifies the separable
// deterministic suggestion layer: exact description history, MerchantKey fuzzy
// history, same-account preference, recency, window cutoff, inactive/control
// account exclusion, active contact retention, contact defaults (category &
// outflow-only purchase tax code), tenant isolation, and idempotency.
func TestBankStatementMatchDeterministicSuggestions(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	bank := insertBankRecTestAccount(t, env, env.company, 9841, "1000", "Operating", "asset", "bank", "debit", "CAD")
	card := insertBankRecTestAccount(t, env, env.company, 9842, "2100", "Visa", "liability", "credit_card", "credit", "CAD")
	expA := insertBankRecTestAccount(t, env, env.company, 9843, "6100", "Meals", "expense", "expense", "debit", "CAD")
	expB := insertBankRecTestAccount(t, env, env.company, 9844, "6200", "Software", "expense", "expense", "debit", "CAD")
	inactiveExp := insertBankRecTestAccount(t, env, env.company, 9845, "6300", "Retired Expense", "expense", "expense", "debit", "CAD")
	inactiveExp.Set("is_active", false)
	if err := env.app.Save(inactiveExp); err != nil {
		t.Fatalf("deactivate exp: %v", err)
	}
	arControl := insertBankRecTestAccount(t, env, env.company, 9846, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "CAD")

	gst := insertMatchTestTaxCode(t, env.app, env.company.Id, 9851, "GST", "both", true)
	saleOnlyTax := insertMatchTestTaxCode(t, env.app, env.company.Id, 9852, "SALE-ONLY", "sale_only", true)

	activeVendor := insertMatchTestContact(t, env.app, env.company.Id, 9861, "Socio Digital", true, expB, gst)
	inactiveVendor := insertMatchTestContact(t, env.app, env.company.Id, 9862, "Closed Vendor", false, expB, gst)
	saleTaxVendor := insertMatchTestContact(t, env.app, env.company.Id, 9863, "SaleTax Vendor", true, expB, saleOnlyTax)

	// Other company history that must NEVER leak.
	otherBank := insertBankRecTestAccount(t, env, env.other, 9847, "1000", "Other Bank", "asset", "bank", "debit", "CAD")
	otherExp := insertBankRecTestAccount(t, env, env.other, 9848, "6100", "Other Exp", "expense", "expense", "debit", "CAD")

	now := time.Now().UTC()
	recent10 := now.AddDate(0, 0, -10).Format(time.DateOnly)
	recent2 := now.AddDate(0, 0, -2).Format(time.DateOnly)
	recent1 := now.AddDate(0, 0, -1).Format(time.DateOnly)
	old400 := now.AddDate(0, 0, -400).Format(time.DateOnly)

	// 1. Exact description history: same-account (older) beats other-account (newer).
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent10, -1500, "NETFLIX", expA, nil)
	seedCreatedHistoryLine(t, env.app, env.company.Id, card, 9842, recent2, -1500, "NETFLIX", expB, nil)

	// 2. Fuzzy MerchantKey history carrying active vendor (with default GST tax code -> outflow gets GST!).
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent10, -252000, "PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 8812", expA, activeVendor)

	// 3. History carrying inactive vendor -> account kept, contact dropped!
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent10, -500, "ACME SUPPLIES", expA, inactiveVendor)

	// 4. Short key history ("CHQ 00123") -> must NOT fuzzy-match "CHQ 00999".
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent10, -1000, "CHQ 00123", expA, nil)

	// 5. History outside 365-day window -> ignored.
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, old400, -1000, "ANCIENT VENDOR", expA, nil)

	// 6. Inactive account & AR control account history -> never suggested.
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent2, -1000, "GHOST ACCOUNT", inactiveExp, nil)
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent2, -1000, "CONTROL ACCOUNT", arControl, nil)

	// 7. Cross-tenant history -> never leaks.
	seedCreatedHistoryLine(t, env.app, env.other.Id, otherBank, 9847, recent2, -1000, "CROSS TENANT CO", otherExp, nil)

	// 8. Inflow with active vendor carrying GST -> tax code MUST stay nil on inflows!
	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9841, recent10, 5000, "SOCIO REFUND", expA, activeVendor)

	csv := []byte(strings.Join([]string{
		"Date,Description,Amount",
		recent1 + ",  netflix  ,-15.00", // 0: exact same-account -> expA
		recent1 + `,"Pre-Authorized Payment, L SOCIO DIGITAL FEE/FRA    ,",-2520.00`, // 1: fuzzy MerchantKey -> expA + activeVendor + GST
		recent1 + ",ACME SUPPLIES,-5.00",                                             // 2: inactive vendor dropped -> expA, contact=nil
		recent1 + ",CHQ 00999,-10.00",                                                // 3: short key -> nil
		recent1 + ",ANCIENT VENDOR,-10.00",                                           // 4: outside 365d -> nil
		recent1 + ",GHOST ACCOUNT,-10.00",                                            // 5: inactive account -> nil
		recent1 + ",CONTROL ACCOUNT,-10.00",                                          // 6: AR control account -> nil
		recent1 + ",CROSS TENANT CO,-10.00",                                          // 7: other company -> nil
		recent1 + ",SOCIO REFUND,50.00",                                              // 8: inflow -> expA + activeVendor, tax=nil
		recent1 + ",UNSEEN PRE-TAGGED VENDOR,-99.00",                                 // 9: pre-tagged contact -> contact_default expB + nil tax (sale_only dropped)
	}, "\n") + "\n")

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9841,
		OriginalFilename: "suggestions.csv",
		Data:             csv,
	})
	if err != nil {
		t.Fatalf("stage suggestions csv: %v", err)
	}

	// Pre-tag line 9 with saleTaxVendor (no account) to test ContactDefault filling account while rejecting sale_only tax code.
	line9Rec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, staged.Lines[9].RecordID)
	if err != nil {
		t.Fatalf("find line 9: %v", err)
	}
	line9Rec.Set("suggested_contact", saleTaxVendor.Id)
	if err := env.app.Save(line9Rec); err != nil {
		t.Fatalf("pre-tag line 9 contact: %v", err)
	}

	// Verify IncludeSuggestions=false cleanly skips suggestions (separability).
	noSug, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID:           staged.ID,
		IncludeSuggestions: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("preview without suggestions: %v", err)
	}
	if noSug.Lines[0].Line.SuggestedAccountID != nil || noSug.Lines[1].Line.SuggestedAccountID != nil {
		t.Fatalf("IncludeSuggestions=false should not fill suggestions: %+v / %+v", noSug.Lines[0].Line, noSug.Lines[1].Line)
	}

	// Run persisted match with suggestions enabled.
	res, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("match with suggestions: %v", err)
	}

	// Line 0: exact same-account wins -> expA (9843)
	if l := res.Lines[0].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9843 || l.SuggestionSource != ledger.StatementSuggestionSourceHistory || !strings.Contains(l.MatchReason, "categorized") {
		t.Fatalf("line 0 exact same-account suggestion mismatch: %+v", l)
	}
	// Line 1: fuzzy MerchantKey -> expA (9843) + activeVendor (9861) + GST (9851)
	if l := res.Lines[1].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9843 ||
		l.SuggestedContactID == nil || *l.SuggestedContactID != 9861 ||
		l.SuggestedTaxCodeID == nil || *l.SuggestedTaxCodeID != 9851 ||
		l.SuggestionSource != ledger.StatementSuggestionSourceHistory || !strings.Contains(l.MatchReason, "Looks like") {
		t.Fatalf("line 1 fuzzy suggestion + contact tax mismatch: %+v", l)
	}
	// Line 2: inactive vendor dropped, account kept
	if l := res.Lines[2].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9843 || l.SuggestedContactID != nil {
		t.Fatalf("line 2 inactive vendor handling mismatch: %+v", l)
	}
	// Lines 3..7: no suggestions
	for _, idx := range []int{3, 4, 5, 6, 7} {
		if l := res.Lines[idx].Line; l.SuggestedAccountID != nil || l.SuggestionSource != "" {
			t.Fatalf("line %d (%s) should have no suggestion, got %+v", idx, l.Description, l)
		}
	}
	// Line 8: inflow carries vendor & account, NEVER tax code
	if l := res.Lines[8].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9843 || l.SuggestedContactID == nil || *l.SuggestedContactID != 9861 || l.SuggestedTaxCodeID != nil {
		t.Fatalf("line 8 inflow should not receive purchase tax code: %+v", l)
	}
	// Line 9: contact default fills expB (9844), source=contact_default, drops sale_only tax code
	if l := res.Lines[9].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9844 ||
		l.SuggestedTaxCodeID != nil ||
		l.SuggestionSource != ledger.StatementSuggestionSourceContactDefault ||
		!strings.Contains(l.MatchReason, "Default category for SaleTax Vendor.") {
		t.Fatalf("line 9 contact default mismatch: %+v", l)
	}

	// Idempotency: running MatchBankStatementImport a second time keeps suggestions & reasons unchanged (no duplicated text).
	second, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("second match run: %v", err)
	}
	if second.Lines[9].Line.MatchReason != res.Lines[9].Line.MatchReason || strings.Count(second.Lines[9].Line.MatchReason, "Default category") != 1 {
		t.Fatalf("second match duplicated reason: first=%q second=%q", res.Lines[9].Line.MatchReason, second.Lines[9].Line.MatchReason)
	}
}

// TestBankStatementMatchAuthConflictsAndAtomicRollback verifies live banking
// authorization (read vs write, non-Banking staff, revoked membership, cross-
// tenant isolation), lifecycle conflicts (needs_mapping / committed), and full
// transactional rollback on mid-write failure.
func TestBankStatementMatchAuthConflictsAndAtomicRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9871, "1000", "Operating", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9872, "4000", "Sales", "income", "income", "credit", "CAD")
	postManualEntryForBankRec(t, svc, env, env.company, "2026-01-05", 9871, 9872, 200000, "Payroll")

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9871,
		OriginalFilename: "auth.csv",
		Data:             []byte("Date,Description,Amount\n2026-01-05,PAYROLL,2000.00\n2026-01-06,FEE,-5.00\n"),
	})
	if err != nil {
		t.Fatalf("stage auth csv: %v", err)
	}

	// 1. Non-Banking staff rejected on both preview and match.
	if _, err := svc.PreviewBankStatementImportMatches(ctx, env.salesActor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden on preview, got %v", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, env.salesActor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden on match, got %v", err)
	}

	// 2. banking:read API key allowed on Preview, forbidden on Match; banking:write allowed on Match.
	readKey, err := access.NewAPIKeyPrincipal(env.app, "key-read", env.company.Id, []string{"banking:read"})
	if err != nil {
		t.Fatalf("create read key: %v", err)
	}
	if _, err := svc.PreviewBankStatementImportMatches(ctx, readKey, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); err != nil {
		t.Fatalf("banking:read key should preview matches: %v", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, readKey, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("banking:read key should be denied MatchBankStatementImport, got %v", err)
	}

	// 3. Cross-tenant actor cannot preview or match company 1's import.
	if _, err := svc.PreviewBankStatementImportMatches(ctx, env.otherActor, env.other.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, ledger.ErrBankStatementImportNotFound) {
		t.Fatalf("cross-tenant preview err = %v, want ErrBankStatementImportNotFound", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, env.otherActor, env.other.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, ledger.ErrBankStatementImportNotFound) {
		t.Fatalf("cross-tenant match err = %v, want ErrBankStatementImportNotFound", err)
	}

	// 4. Revoked banking staff member is rejected live.
	revokedStaff := env.createStaff("match.revoked@example.test")
	env.acceptLegal(revokedStaff)
	env.addMembership(env.company, revokedStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	revokedActor := env.principal(revokedStaff, env.company)
	mem, err := env.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers, "company = {:c} && user = {:u}", dbx.Params{"c": env.company.Id, "u": revokedStaff.Id})
	if err != nil {
		t.Fatalf("find membership: %v", err)
	}
	mem.Set("active", false)
	mem.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(mem); err != nil {
		t.Fatalf("revoke membership: %v", err)
	}
	if _, err := svc.PreviewBankStatementImportMatches(ctx, revokedActor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("revoked staff preview err = %v, want ErrAccessDenied", err)
	}

	// 5. needs_mapping import refuses matching with ErrBankStatementImportConflict.
	needsMap, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9871,
		OriginalFilename: "unknown.csv",
		Data:             []byte("Col1,Col2,Col3\n2026-01-05,PAYROLL,2000.00\n"),
	})
	if err != nil {
		t.Fatalf("stage needs_mapping: %v", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: needsMap.ID}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("needs_mapping match err = %v, want ErrBankStatementImportConflict", err)
	}

	// 6. Atomic rollback on mid-transaction failure leaves status parsed and lines untouched.
	failUpdate := true
	injectedErr := errors.New("injected line update failure")
	updateCalls := 0
	env.app.OnRecordUpdate(ledger.CollectionBankStatementLines).BindFunc(func(e *core.RecordEvent) error {
		if failUpdate {
			updateCalls++
			if updateCalls == 2 {
				return injectedErr
			}
		}
		return e.Next()
	})

	if _, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, injectedErr) {
		t.Fatalf("expected injected update err, got %v", err)
	}
	failUpdate = false

	afterFail, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, staged.ID)
	if err != nil {
		t.Fatalf("reload after rollback: %v", err)
	}
	if afterFail.Status != ledger.BankStatementImportStatusParsed || afterFail.MatchedCount != 0 || afterFail.Lines[0].MatchedJournalLineID != nil {
		t.Fatalf("failed match tx did not roll back cleanly: status=%q matched=%d line0=%+v", afterFail.Status, afterFail.MatchedCount, afterFail.Lines[0])
	}

	// 7. Committed import refuses matching with ErrBankStatementImportConflict.
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); err != nil {
		t.Fatalf("match after clearing fault: %v", err)
	}
	markBankStatementImportCommitted(t, env.app, env.company.Id, staged.ID)
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("committed match err = %v, want ErrBankStatementImportConflict", err)
	}
	if _, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("committed preview err = %v, want ErrBankStatementImportConflict", err)
	}
}
