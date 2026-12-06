package ledger_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func readBankStatementFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "bankstatement", "testdata", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read bankstatement fixture %s: %v", name, err)
	}
	return data
}

func markBankStatementImportCommitted(t *testing.T, app core.App, companyID string, importPublicID int64) {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionBankStatementImports,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": importPublicID},
	)
	if err != nil {
		t.Fatalf("find import %d to commit: %v", importPublicID, err)
	}
	rec.Set("status", ledger.BankStatementImportStatusCommitted)
	if err := app.Save(rec); err != nil {
		t.Fatalf("mark import %d committed: %v", importPublicID, err)
	}
}

func countCompanyCollectionRecords(t *testing.T, app core.App, collection, companyID string) int {
	t.Helper()
	recs, err := app.FindRecordsByFilter(collection, "company = {:c}", "", 0, 0, dbx.Params{"c": companyID})
	if err != nil {
		t.Fatalf("count %s: %v", collection, err)
	}
	return len(recs)
}

func oneTxnOFXFixture(fitid, name, amount, date, balAmt string) string {
	return "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>CAD" +
		"<BANKTRANLIST><DTSTART>" + date + "<DTEND>" + date +
		"<STMTTRN><DTPOSTED>" + date + "<TRNAMT>" + amount + "<FITID>" + fitid + "<NAME>" + name + "</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>" + balAmt + "<DTASOF>" + date + "</LEDGERBAL>" +
		"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}

func TestBankStatementImportBaselineSchema(t *testing.T) {
	app := newAccountEnv(t).app
	cols := []string{
		ledger.CollectionBankImportProfiles,
		ledger.CollectionBankStatementImports,
		ledger.CollectionBankStatementLines,
	}
	for _, name := range cols {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatalf("expected collection %s to exist: %v", name, err)
		}
		if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("collection %s must keep all API rules locked (nil)", name)
		}
		// Stored originals must use protected file tokens.
		for _, f := range col.Fields {
			if ff, ok := f.(*core.FileField); ok && !ff.Protected {
				t.Fatalf("collection %s has unprotected file field %q", name, ff.Name)
			}
		}
	}
}

// TestBankStatementImportPreviewQBOAndZeroBalance verifies QuickBooks Web
// Connect (.qbo), QFX credit-card, and explicit $0.00 closing balance preview
// staging without touching journal entries, balances, or reconciliations.
func TestBankStatementImportPreviewQBOAndZeroBalance(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	bank := insertBankRecTestAccount(t, env, env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "CAD")
	cc := insertBankRecTestAccount(t, env, env.company, 9102, "2100", "Corporate Visa", "liability", "credit_card", "credit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9103, "4000", "Sales", "income", "income", "credit", "CAD")

	// Post one existing ledger entry so we can prove preview leaves balances and journals untouched.
	postManualEntryForBankRec(t, svc, env, env.company, "2026-04-01", 9101, 9103, 50000, "Existing deposit")
	jeBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	jlBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id)

	qboData := readBankStatementFixture(t, "webconnect.qbo")
	res, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9101,
		OriginalFilename: "april-2026.qbo",
		Content:          bytes.NewReader(qboData),
	})
	if err != nil {
		t.Fatalf("preview QBO: %v", err)
	}
	if res.Status != ledger.BankStatementImportStatusParsed {
		t.Fatalf("status = %q, want %q", res.Status, ledger.BankStatementImportStatusParsed)
	}
	if res.SourceFormat != bankstatement.FormatQBO || res.MappingSource != ledger.BankStatementMappingSourceNone {
		t.Fatalf("format=%q mapping_source=%q, want qbo/none", res.SourceFormat, res.MappingSource)
	}
	if res.StatementBeginDate != "2026-04-01" || res.StatementEndDate != "2026-04-30" {
		t.Fatalf("dates = %s..%s, want 2026-04-01..2026-04-30", res.StatementBeginDate, res.StatementEndDate)
	}
	if res.StatementEndBalanceCents == nil || *res.StatementEndBalanceCents != 1245025 {
		t.Fatalf("end balance = %v, want 1245025", res.StatementEndBalanceCents)
	}
	if res.StatementBeginBalanceCents != nil {
		t.Fatalf("begin balance = %v, want nil", res.StatementBeginBalanceCents)
	}
	if res.ParseMeta.IntuitBID != "2430" || res.ParseMeta.BankID != "0003" || res.ParseMeta.AccountIDLast4 != "9876" || res.ParseMeta.Currency != "CAD" {
		t.Fatalf("unexpected QBO metadata: %+v", res.ParseMeta)
	}
	if res.LineCount != 2 || res.DuplicateCount != 0 || res.MatchedCount != 0 || res.CreatedCount != 0 || len(res.Lines) != 2 {
		t.Fatalf("unexpected counts: line=%d dup=%d matched=%d created=%d len=%d", res.LineCount, res.DuplicateCount, res.MatchedCount, res.CreatedCount, len(res.Lines))
	}

	// Verify normalized line values and Laravel-compatible FITID fingerprint.
	ln0 := res.Lines[0]
	wantFP0 := bankstatement.Fingerprint(9101, "2026-04-05", -150000, "ACME PROPERTY MGMT APRIL RENT", "20260405000001")
	if ln0.TxnDate != "2026-04-05" || ln0.AmountCents != -150000 || ln0.CheckNumber != "204" || ln0.ExternalID != "20260405000001" || ln0.Fingerprint != wantFP0 || ln0.MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("unexpected line 0: %+v (want fp %s)", ln0, wantFP0)
	}
	ln1 := res.Lines[1]
	if ln1.TxnDate != "2026-04-15" || ln1.AmountCents != 345025 || ln1.ExternalID != "20260415000002" || ln1.MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("unexpected line 1: %+v", ln1)
	}

	// Reload via GetBankStatementImport and ListBankStatementImports.
	fetched, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, res.ID)
	if err != nil {
		t.Fatalf("get staged QBO import: %v", err)
	}
	if fetched.ID != res.ID || len(fetched.Lines) != 2 || fetched.StatementEndBalanceCents == nil || *fetched.StatementEndBalanceCents != 1245025 {
		t.Fatalf("fetched mismatch: %+v", fetched)
	}

	// QFX credit-card preview works on credit_card accounts.
	qfxData := readBankStatementFixture(t, "creditcard.qfx")
	qfxRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9102,
		OriginalFilename: "visa.qfx",
		Data:             qfxData,
	})
	if err != nil {
		t.Fatalf("preview QFX credit card: %v", err)
	}
	if qfxRes.Status != ledger.BankStatementImportStatusParsed || qfxRes.SourceFormat != bankstatement.FormatQFX || qfxRes.LineCount == 0 {
		t.Fatalf("unexpected QFX preview: %+v", qfxRes)
	}

	// Explicit $0.00 closing balance must stay non-nil (&0), never confused with absent balance.
	zeroOFX := oneTxnOFXFixture("FIT-ZERO-1", "PAYROLL", "2000.00", "20260105", "0.00")
	zeroRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9101,
		OriginalFilename: "zero.ofx",
		Data:             []byte(zeroOFX),
	})
	if err != nil {
		t.Fatalf("preview zero-balance OFX: %v", err)
	}
	if zeroRes.StatementEndBalanceCents == nil || *zeroRes.StatementEndBalanceCents != 0 {
		t.Fatalf("expected non-nil $0.00 closing balance, got %v", zeroRes.StatementEndBalanceCents)
	}

	// Preview MUST NOT post journal entries, alter balances, or open bank reconciliations.
	if jeAfter := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id); jeAfter != jeBefore {
		t.Fatalf("preview created journal entries: before=%d after=%d", jeBefore, jeAfter)
	}
	if jlAfter := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id); jlAfter != jlBefore {
		t.Fatalf("preview created journal lines: before=%d after=%d", jlBefore, jlAfter)
	}
	if recs := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, env.company.Id); recs != 0 {
		t.Fatalf("preview created %d bank reconciliations", recs)
	}
	reloadedBank, err := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if err != nil || int64(reloadedBank.GetFloat("balance_cents")) != 50000 {
		t.Fatalf("preview altered bank balance: %v (err=%v)", reloadedBank.GetFloat("balance_cents"), err)
	}
	reloadedCC, err := env.app.FindRecordById(ledger.CollectionAccounts, cc.Id)
	if err != nil || int64(reloadedCC.GetFloat("balance_cents")) != 0 {
		t.Fatalf("preview altered cc balance: %v (err=%v)", reloadedCC.GetFloat("balance_cents"), err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id); err != nil || !integrity.OK {
		t.Fatalf("ledger integrity failed: ok=%v err=%v issues=%+v", integrity.OK, err, integrity.Issues)
	}
	if auditRep, err := audit.Verify(env.app, env.company.Id); err != nil || !auditRep.OK {
		t.Fatalf("audit verify failed: ok=%v err=%v", auditRep.OK, err)
	}
}

// TestBankStatementImportCSVMappingPriority verifies explicit > saved profile >
// deterministic detector priority, profile usage tracking, and account vs
// company-wide profile scoping.
func TestBankStatementImportCSVMappingPriority(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9201, "1000", "Chequing A", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9202, "1010", "Chequing B", "asset", "bank", "debit", "CAD")

	singleCSV := readBankStatementFixture(t, "single_signed.csv")

	// 1. No explicit mapping and no saved profile -> deterministic detector wins.
	detRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9201,
		OriginalFilename: "jan.csv",
		Data:             singleCSV,
	})
	if err != nil {
		t.Fatalf("detected CSV preview: %v", err)
	}
	if detRes.Status != ledger.BankStatementImportStatusParsed || detRes.MappingSource != ledger.BankStatementMappingSourceDetected {
		t.Fatalf("status=%q mapping_source=%q, want parsed/detected", detRes.Status, detRes.MappingSource)
	}
	if detRes.BankImportProfileID != nil || detRes.LineCount != 3 {
		t.Fatalf("unexpected detected preview: profile=%v lines=%d", detRes.BankImportProfileID, detRes.LineCount)
	}
	if detRes.StatementEndBalanceCents == nil || *detRes.StatementEndBalanceCents != 287550 {
		t.Fatalf("end balance = %v, want 287550", detRes.StatementEndBalanceCents)
	}
	if detRes.Lines[0].AmountCents != -450 || detRes.Lines[1].AmountCents != 200000 || detRes.Lines[2].AmountCents != -12000 {
		t.Fatalf("unexpected detected amounts: %d, %d, %d", detRes.Lines[0].AmountCents, detRes.Lines[1].AmountCents, detRes.Lines[2].AmountCents)
	}

	// 2. Save an account-scoped profile for Bank A (9201) with FlipSign=true for the same header signature.
	// Saved profile MUST beat deterministic detector on Bank A, NOT apply to Bank B.
	headerSig := detRes.ParseMeta.HeaderSignature
	if headerSig == "" {
		t.Fatal("expected non-empty header_signature in parse_meta")
	}
	profileA, err := svc.CreateBankImportProfile(ctx, env.actor, env.company.Id, ledger.BankImportProfileInput{
		AccountID:       9201,
		Name:            "Bank A Flipped",
		SourceFormat:    bankstatement.FormatCSV,
		HeaderSignature: headerSig,
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Date",
			DescriptionColumns: []string{"Description"},
			AmountColumn:       "Amount",
			BalanceColumn:      "Balance",
			DateFormat:         "Y-m-d",
			DecimalSeparator:   ".",
			FlipSign:           true,
		},
	})
	if err != nil {
		t.Fatalf("create profile A: %v", err)
	}
	if profileA.UsageCount != 0 || profileA.AccountID == nil || *profileA.AccountID != 9201 {
		t.Fatalf("unexpected profile A: %+v", profileA)
	}

	profRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9201,
		OriginalFilename: "jan-profile.csv",
		Data:             singleCSV,
	})
	if err != nil {
		t.Fatalf("profile CSV preview: %v", err)
	}
	if profRes.MappingSource != ledger.BankStatementMappingSourceProfile || profRes.BankImportProfileID == nil || *profRes.BankImportProfileID != profileA.ID {
		t.Fatalf("expected profile A (%d) to win over detector, got source=%q profile=%v", profileA.ID, profRes.MappingSource, profRes.BankImportProfileID)
	}
	// FlipSign=true from profile flipped -450 -> +450, +200000 -> -200000.
	if profRes.Lines[0].AmountCents != 450 || profRes.Lines[1].AmountCents != -200000 {
		t.Fatalf("profile FlipSign not applied: %d, %d", profRes.Lines[0].AmountCents, profRes.Lines[1].AmountCents)
	}
	reloadedProfA, err := svc.GetBankImportProfile(ctx, env.actor, env.company.Id, profileA.ID)
	if err != nil || reloadedProfA.UsageCount != 1 || reloadedProfA.LastUsedAt == "" {
		t.Fatalf("profile A usage not incremented: %+v err=%v", reloadedProfA, err)
	}

	// Bank B (9202) must NOT inherit Bank A's account-scoped profile -> falls back to detector.
	bankBRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9202,
		OriginalFilename: "jan-bank-b.csv",
		Data:             singleCSV,
	})
	if err != nil {
		t.Fatalf("bank B CSV preview: %v", err)
	}
	if bankBRes.MappingSource != ledger.BankStatementMappingSourceDetected || bankBRes.BankImportProfileID != nil {
		t.Fatalf("bank B unexpectedly matched bank A profile: source=%q profile=%v", bankBRes.MappingSource, bankBRes.BankImportProfileID)
	}

	// 3. Explicit mapping MUST beat both saved profile A and detector, without incrementing profile A usage.
	explicitRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9201,
		OriginalFilename: "jan-explicit.csv",
		Data:             singleCSV,
		Mapping: &bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Date",
			DescriptionColumns: []string{"Description"},
			AmountColumn:       "Amount",
			BalanceColumn:      "Balance",
			DateFormat:         "Y-m-d",
			DecimalSeparator:   ".",
			FlipSign:           false,
		},
	})
	if err != nil {
		t.Fatalf("explicit CSV preview: %v", err)
	}
	if explicitRes.MappingSource != ledger.BankStatementMappingSourceExplicit || explicitRes.BankImportProfileID != nil {
		t.Fatalf("expected explicit mapping priority: source=%q profile=%v", explicitRes.MappingSource, explicitRes.BankImportProfileID)
	}
	if explicitRes.Lines[0].AmountCents != -450 || explicitRes.Lines[1].AmountCents != 200000 {
		t.Fatalf("explicit mapping FlipSign=false not applied: %d, %d", explicitRes.Lines[0].AmountCents, explicitRes.Lines[1].AmountCents)
	}
	reloadedProfA, _ = svc.GetBankImportProfile(ctx, env.actor, env.company.Id, profileA.ID)
	if reloadedProfA.UsageCount != 1 {
		t.Fatalf("explicit mapping should not bump saved profile usage_count, got %d", reloadedProfA.UsageCount)
	}

	// 4. Debit/Credit CSV fixture auto-detects cleanly (no balance column -> nil closing balance).
	dcCSV := readBankStatementFixture(t, "debit_credit.csv")
	dcRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9201,
		OriginalFilename: "dc.csv",
		Data:             dcCSV,
	})
	if err != nil {
		t.Fatalf("debit/credit CSV preview: %v", err)
	}
	if dcRes.Status != ledger.BankStatementImportStatusParsed || dcRes.StatementEndBalanceCents != nil || dcRes.LineCount != 3 {
		t.Fatalf("unexpected debit/credit preview: status=%q endBal=%v lines=%d", dcRes.Status, dcRes.StatementEndBalanceCents, dcRes.LineCount)
	}
	if dcRes.Lines[0].AmountCents != -450 || dcRes.Lines[1].AmountCents != 200000 || dcRes.Lines[2].AmountCents != -12000 {
		t.Fatalf("unexpected debit/credit amounts: %d, %d, %d", dcRes.Lines[0].AmountCents, dcRes.Lines[1].AmountCents, dcRes.Lines[2].AmountCents)
	}

	// 5. Deleting a saved profile clears bank_import_profile on staged imports without deleting the import (nullOnDelete parity).
	if err := svc.DeleteBankImportProfile(ctx, env.actor, env.company.Id, profileA.ID); err != nil {
		t.Fatalf("delete profile A: %v", err)
	}
	reloadedProfImport, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, profRes.ID)
	if err != nil {
		t.Fatalf("get import after profile delete: %v", err)
	}
	if reloadedProfImport.BankImportProfileID != nil || reloadedProfImport.LineCount != 3 {
		t.Fatalf("expected profile pointer cleared while keeping import and lines: %+v", reloadedProfImport)
	}
}

// TestBankStatementImportMissingMappingAndRemapSaveProfile verifies
// unrecognizable CSVs pause at needs_mapping with probe metadata and zero lines,
// can be remapped atomically while saving a reusable profile, and subsequent
// uploads automatically resolve via that profile.
func TestBankStatementImportMissingMappingAndRemapSaveProfile(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9301, "1000", "Operating", "asset", "bank", "debit", "CAD")

	unrecognizedCSV := []byte("Col1,Col2,Col3\n2026-01-05,PAYROLL,2000.00\n2026-01-06,COFFEE,-4.50\n")

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9301,
		OriginalFilename: "custom-bank.csv",
		Data:             unrecognizedCSV,
	})
	if err != nil {
		t.Fatalf("preview unrecognized CSV: %v", err)
	}
	if staged.Status != ledger.BankStatementImportStatusNeedsMapping {
		t.Fatalf("status = %q, want needs_mapping", staged.Status)
	}
	if staged.MappingSource != ledger.BankStatementMappingSourceMissing || staged.LineCount != 0 || len(staged.Lines) != 0 {
		t.Fatalf("unexpected needs_mapping state: source=%q line_count=%d len=%d", staged.MappingSource, staged.LineCount, len(staged.Lines))
	}
	if len(staged.ParseMeta.Headers) != 3 || staged.ParseMeta.Headers[0] != "Col1" || len(staged.ParseMeta.SampleRows) != 2 || staged.ParseMeta.HeaderSignature == "" {
		t.Fatalf("missing probe metadata for needs_mapping: %+v", staged.ParseMeta)
	}
	if staged.ParseMeta.AIUsed || staged.ParseMeta.AIUnavailable {
		t.Fatalf("expected deterministic ai_used=false, ai_unavailable=false: %+v", staged.ParseMeta)
	}

	// Attempting to apply mapping with different/tampered bytes must be rejected.
	if _, err := svc.ApplyBankStatementImportMapping(ctx, env.actor, env.company.Id, ledger.BankStatementImportApplyMappingInput{
		ImportID: staged.ID,
		Data:     []byte("Col1,Col2,Col3\n2026-01-05,TAMPERED,9999.00\n"),
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Col1",
			DescriptionColumns: []string{"Col2"},
			AmountColumn:       "Col3",
			DateFormat:         "Y-m-d",
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on mismatched bytes, got %v", err)
	}

	// Apply explicit mapping and save profile in the same transaction.
	remapped, err := svc.ApplyBankStatementImportMapping(ctx, env.actor, env.company.Id, ledger.BankStatementImportApplyMappingInput{
		ImportID:       staged.ID,
		Data:           unrecognizedCSV,
		SaveProfile:    true,
		ProfileName:    "Custom Bank Export",
		IdempotencyKey: "remap-custom-1",
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Col1",
			DescriptionColumns: []string{"Col2"},
			AmountColumn:       "Col3",
			DateFormat:         "Y-m-d",
		},
	})
	if err != nil {
		t.Fatalf("apply mapping: %v", err)
	}
	if remapped.Status != ledger.BankStatementImportStatusParsed || remapped.LineCount != 2 || remapped.BankImportProfileID == nil {
		t.Fatalf("unexpected remapped import: %+v", remapped)
	}
	if remapped.Lines[0].AmountCents != 200000 || remapped.Lines[1].AmountCents != -450 {
		t.Fatalf("unexpected remapped amounts: %d, %d", remapped.Lines[0].AmountCents, remapped.Lines[1].AmountCents)
	}

	// Idempotent retry of ApplyBankStatementImportMapping replays without creating a second profile or duplicating lines.
	replayedRemap, err := svc.ApplyBankStatementImportMapping(ctx, env.actor, env.company.Id, ledger.BankStatementImportApplyMappingInput{
		ImportID:       staged.ID,
		Data:           unrecognizedCSV,
		SaveProfile:    true,
		ProfileName:    "Custom Bank Export",
		IdempotencyKey: "remap-custom-1",
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Col1",
			DescriptionColumns: []string{"Col2"},
			AmountColumn:       "Col3",
			DateFormat:         "Y-m-d",
		},
	})
	if err != nil {
		t.Fatalf("idempotent replay apply mapping: %v", err)
	}
	if !replayedRemap.Replayed || replayedRemap.ID != remapped.ID || len(replayedRemap.Lines) != 2 {
		t.Fatalf("unexpected remap replay: %+v", replayedRemap)
	}
	profiles, err := svc.ListBankImportProfiles(ctx, env.actor, env.company.Id, 9301)
	if err != nil || len(profiles) != 1 || profiles[0].UsageCount != 1 {
		t.Fatalf("expected exactly 1 saved profile with usage=1, got %+v err=%v", profiles, err)
	}

	// Uploading a new CSV with the same unrecognizable headers now auto-matches the saved profile!
	secondCSV := []byte("Col1,Col2,Col3\n2026-02-05,PAYROLL FEB,2100.00\n")
	secondRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9301,
		OriginalFilename: "custom-bank-feb.csv",
		Data:             secondCSV,
	})
	if err != nil {
		t.Fatalf("second CSV preview with saved profile: %v", err)
	}
	if secondRes.Status != ledger.BankStatementImportStatusParsed || secondRes.MappingSource != ledger.BankStatementMappingSourceProfile {
		t.Fatalf("expected auto profile match: status=%q source=%q", secondRes.Status, secondRes.MappingSource)
	}
	if secondRes.BankImportProfileID == nil || *secondRes.BankImportProfileID != *remapped.BankImportProfileID {
		t.Fatalf("expected profile %d, got %v", *remapped.BankImportProfileID, secondRes.BankImportProfileID)
	}
	profAfter, _ := svc.GetBankImportProfile(ctx, env.actor, env.company.Id, *remapped.BankImportProfileID)
	if profAfter.UsageCount != 2 {
		t.Fatalf("profile usage_count = %d, want 2", profAfter.UsageCount)
	}

	// Committed import cannot be remapped.
	markBankStatementImportCommitted(t, env.app, env.company.Id, remapped.ID)
	if _, err := svc.ApplyBankStatementImportMapping(ctx, env.actor, env.company.Id, ledger.BankStatementImportApplyMappingInput{
		ImportID: remapped.ID,
		Data:     unrecognizedCSV,
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Col1",
			DescriptionColumns: []string{"Col2"},
			AmountColumn:       "Col3",
			DateFormat:         "Y-m-d",
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected conflict remapping committed import, got %v", err)
	}
}

// TestBankStatementImportDedupeOverlapAndLegitimateRepetition verifies exact
// parity with Laravel StatementFingerprint + StatementMatcher dedupe behavior:
//   - Uncommitted previews do not dedupe subsequent previews
//   - Committed same-bank CSV overlaps dedupe (including normalized whitespace/case)
//   - Committed same-bank QBO/OFX FITID overlaps dedupe even when description changes
//   - Legitimate repetitions stay unmatched: distinct FITIDs with same date/amount/desc,
//     same amount/desc on different dates, same date/amount with different descriptions,
//     and same transactions on a different bank account or company
//   - Identical fingerprint repeated within one file keeps first unmatched and flags second duplicate
func TestBankStatementImportDedupeOverlapAndLegitimateRepetition(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9401, "1000", "Bank 1", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9402, "1010", "Bank 2", "asset", "bank", "debit", "CAD")

	// 1. Uncommitted preview does NOT mark a re-preview as duplicate (matches Laravel committedFingerprints).
	csv1 := []byte("Date,Description,Amount\n2026-01-05,PAYROLL DEPOSIT,2000.00\n2026-01-06,COFFEE SHOP,-4.50\n")
	imp1, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "jan-a.csv",
		Data:             csv1,
	})
	if err != nil {
		t.Fatalf("first CSV preview: %v", err)
	}
	if imp1.DuplicateCount != 0 || imp1.LineCount != 2 {
		t.Fatalf("first CSV counts: lines=%d dup=%d", imp1.LineCount, imp1.DuplicateCount)
	}

	imp1RetryBeforeCommit, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "jan-b.csv",
		Data:             csv1,
	})
	if err != nil {
		t.Fatalf("second preview before commit: %v", err)
	}
	if imp1RetryBeforeCommit.DuplicateCount != 0 {
		t.Fatalf("uncommitted prior import must not flag duplicates, got duplicate_count=%d", imp1RetryBeforeCommit.DuplicateCount)
	}

	// 2. Commit imp1, then upload overlapping CSV (case/whitespace variation + 1 legitimate repeat on a new date + 1 different desc same date/amount).
	markBankStatementImportCommitted(t, env.app, env.company.Id, imp1.ID)

	csvOverlap := []byte(strings.Join([]string{
		"Date,Description,Amount",
		"2026-01-05,  payroll   deposit ,2000.00", // overlaps committed imp1 despite whitespace/casing -> duplicate
		"2026-01-07,COFFEE SHOP,-4.50",            // same amount & desc, different date -> legitimate repetition (unmatched)
		"2026-01-06,TEA SHOP,-4.50",               // same date & amount, different desc -> legitimate repetition (unmatched)
	}, "\n") + "\n")

	impOverlap, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "jan-overlap.csv",
		Data:             csvOverlap,
	})
	if err != nil {
		t.Fatalf("overlap CSV preview: %v", err)
	}
	if impOverlap.LineCount != 3 || impOverlap.DuplicateCount != 1 {
		t.Fatalf("overlap counts: lines=%d dup=%d, want 3/1", impOverlap.LineCount, impOverlap.DuplicateCount)
	}
	if impOverlap.Lines[0].MatchStatus != ledger.StatementLineMatchStatusDuplicate || impOverlap.Lines[0].MatchReason == "" {
		t.Fatalf("expected overlapping line 0 duplicate, got %+v", impOverlap.Lines[0])
	}
	if impOverlap.Lines[1].MatchStatus != ledger.StatementLineMatchStatusUnmatched || impOverlap.Lines[2].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("expected legitimate repetitions unmatched, got %+v / %+v", impOverlap.Lines[1], impOverlap.Lines[2])
	}

	// 3. Same CSV on Bank 2 (different account in same company) MUST NOT be flagged duplicate.
	impBank2, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9402,
		OriginalFilename: "bank2.csv",
		Data:             csv1,
	})
	if err != nil {
		t.Fatalf("bank 2 CSV preview: %v", err)
	}
	if impBank2.DuplicateCount != 0 {
		t.Fatalf("different bank account should have duplicate_count=0, got %d", impBank2.DuplicateCount)
	}

	// 4. QBO FITID cross-import dedupe even when description changes, PLUS legitimate
	// same-day same-amount same-description repetition with distinct FITIDs.
	qbo1 := "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>CAD" +
		"<BANKTRANLIST><DTSTART>20260201<DTEND>20260228" +
		"<STMTTRN><DTPOSTED>20260205<TRNAMT>-4.50<FITID>FIT-COFFEE-1<NAME>COFFEE SHOP</STMTTRN>" +
		"<STMTTRN><DTPOSTED>20260205<TRNAMT>-4.50<FITID>FIT-COFFEE-2<NAME>COFFEE SHOP</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>991.00<DTASOF>20260228</LEDGERBAL>" +
		"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"

	qboImp1, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "feb-1.qbo",
		Data:             []byte(qbo1),
	})
	if err != nil {
		t.Fatalf("qbo1 preview: %v", err)
	}
	if qboImp1.LineCount != 2 || qboImp1.DuplicateCount != 0 {
		t.Fatalf("distinct FITIDs on same day/amount/desc must both stay unmatched: lines=%d dup=%d", qboImp1.LineCount, qboImp1.DuplicateCount)
	}
	markBankStatementImportCommitted(t, env.app, env.company.Id, qboImp1.ID)

	// Re-import FIT-COFFEE-1 with a renamed description + one brand new FIT-COFFEE-3.
	qbo2 := "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>CAD" +
		"<BANKTRANLIST><DTSTART>20260201<DTEND>20260228" +
		"<STMTTRN><DTPOSTED>20260205<TRNAMT>-4.50<FITID>FIT-COFFEE-1<NAME>COFFEE SHOP RENAMED</STMTTRN>" +
		"<STMTTRN><DTPOSTED>20260205<TRNAMT>-4.50<FITID>FIT-COFFEE-3<NAME>COFFEE SHOP</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>986.50<DTASOF>20260228</LEDGERBAL>" +
		"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"

	qboImp2, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "feb-2.qbo",
		Data:             []byte(qbo2),
	})
	if err != nil {
		t.Fatalf("qbo2 preview: %v", err)
	}
	if qboImp2.LineCount != 2 || qboImp2.DuplicateCount != 1 {
		t.Fatalf("qbo2 counts: lines=%d dup=%d, want 2/1", qboImp2.LineCount, qboImp2.DuplicateCount)
	}
	if qboImp2.Lines[0].MatchStatus != ledger.StatementLineMatchStatusDuplicate || qboImp2.Lines[1].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("qbo2 statuses = %q / %q, want duplicate / unmatched", qboImp2.Lines[0].MatchStatus, qboImp2.Lines[1].MatchStatus)
	}

	// 5. Within-file exact fingerprint duplicate (matching Laravel StatementMatcher::match $seenFingerprints).
	withinFileCSV := []byte("Date,Description,Amount\n2026-03-01,PARKING,-10.00\n2026-03-01,PARKING,-10.00\n")
	withinRes, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "within-dup.csv",
		Data:             withinFileCSV,
	})
	if err != nil {
		t.Fatalf("within-file duplicate CSV: %v", err)
	}
	if withinRes.LineCount != 2 || withinRes.DuplicateCount != 1 {
		t.Fatalf("within-file dup counts: lines=%d dup=%d, want 2/1", withinRes.LineCount, withinRes.DuplicateCount)
	}
	if withinRes.Lines[0].MatchStatus != ledger.StatementLineMatchStatusUnmatched || withinRes.Lines[1].MatchStatus != ledger.StatementLineMatchStatusDuplicate {
		t.Fatalf("within-file statuses = %q / %q, want unmatched / duplicate", withinRes.Lines[0].MatchStatus, withinRes.Lines[1].MatchStatus)
	}
}

// TestBankStatementImportIdempotentRetries verifies safe idempotent replay
// (without extra imports, lines, profile usage increments, or audit rows) and
// ErrV1IdempotencyClash on payload mismatch.
func TestBankStatementImportIdempotentRetries(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9501, "1000", "Operating", "asset", "bank", "debit", "CAD")

	singleCSV := readBankStatementFixture(t, "single_signed.csv")
	probe, err := bankstatement.NewDefaultManager().Sniff(bytes.NewReader(singleCSV), bankstatement.FormatCSV)
	if err != nil {
		t.Fatalf("sniff fixture: %v", err)
	}
	prof, err := svc.CreateBankImportProfile(ctx, env.actor, env.company.Id, ledger.BankImportProfileInput{
		AccountID:       9501,
		Name:            "Chequing CSV",
		SourceFormat:    bankstatement.FormatCSV,
		HeaderSignature: probe.HeaderSignature,
		Mapping:         *probe.DetectedMapping,
		IdempotencyKey:  "prof-idem-1",
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	// Profile idempotent replay.
	profReplay, err := svc.CreateBankImportProfile(ctx, env.actor, env.company.Id, ledger.BankImportProfileInput{
		AccountID:       9501,
		Name:            "Chequing CSV",
		SourceFormat:    bankstatement.FormatCSV,
		HeaderSignature: probe.HeaderSignature,
		Mapping:         *probe.DetectedMapping,
		IdempotencyKey:  "prof-idem-1",
	})
	if err != nil || !profReplay.Replayed || profReplay.ID != prof.ID {
		t.Fatalf("profile replay failed: %+v err=%v", profReplay, err)
	}

	first, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9501,
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
		IdempotencyKey:   "preview-idem-1",
	})
	if err != nil {
		t.Fatalf("first preview: %v", err)
	}
	if first.Replayed {
		t.Fatal("first execution should not be marked replayed")
	}

	auditCountAfterFirst := countCompanyCollectionRecords(t, env.app, ledger.CollectionAuditRows, env.company.Id)

	// Safe retry with identical key + payload.
	retry, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9501,
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
		IdempotencyKey:   "preview-idem-1",
	})
	if err != nil {
		t.Fatalf("retry preview: %v", err)
	}
	if !retry.Replayed || retry.ID != first.ID || len(retry.Lines) != len(first.Lines) {
		t.Fatalf("unexpected retry result: %+v", retry)
	}

	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementImports, env.company.Id); n != 1 {
		t.Fatalf("expected 1 import after idempotent retry, got %d", n)
	}
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementLines, env.company.Id); n != 3 {
		t.Fatalf("expected 3 lines after idempotent retry, got %d", n)
	}
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionAuditRows, env.company.Id); n != auditCountAfterFirst {
		t.Fatalf("idempotent retry wrote extra audit rows: before=%d after=%d", auditCountAfterFirst, n)
	}
	reloadedProf, _ := svc.GetBankImportProfile(ctx, env.actor, env.company.Id, prof.ID)
	if reloadedProf.UsageCount != 1 {
		t.Fatalf("idempotent retry bumped profile usage_count to %d, want 1", reloadedProf.UsageCount)
	}

	// Reusing the same idempotency key with different statement content MUST fail with ErrV1IdempotencyClash.
	_, err = svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9501,
		OriginalFilename: "stmt.csv",
		Data:             []byte("Date,Description,Amount\n2026-01-09,DIFFERENT,-99.00\n"),
		IdempotencyKey:   "preview-idem-1",
	})
	if !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("expected ErrV1IdempotencyClash on payload mismatch, got %v", err)
	}
}

type hookReader struct {
	data    []byte
	offset  int
	onFirst func()
	fired   bool
}

func (r *hookReader) Read(p []byte) (int, error) {
	if !r.fired {
		r.fired = true
		if r.onFirst != nil {
			r.onFirst()
		}
	}
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

// TestBankStatementImportTenantIsolationAuthAndReauth verifies:
//   - Banking section and API scope enforcement
//   - Cross-company isolation for accounts, profiles, header_signature lookup, and imports
//   - Bounded input & format rejection before opening a DB write tx
//   - Live reauthorization inside the write transaction after parsing finishes
func TestBankStatementImportTenantIsolationAuthAndReauth(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9601, "1000", "Co1 Bank", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9602, "4000", "Co1 Income", "income", "income", "credit", "CAD")
	insertBankRecTestAccount(t, env, env.other, 9603, "1000", "Co2 Bank", "asset", "bank", "debit", "CAD")

	singleCSV := readBankStatementFixture(t, "single_signed.csv")

	// 1. Non-Banking staff (salesActor has SectionCustomers only) is rejected before parsing.
	if _, err := svc.PreviewBankStatementImport(ctx, env.salesActor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden for non-Banking staff, got %v", err)
	}

	// 2. API key with banking:read is forbidden on write operations, allowed on read operations.
	readOnlyKey, err := access.NewAPIKeyPrincipal(env.app, "apikey-read-only", env.company.Id, []string{"banking:read"})
	if err != nil {
		t.Fatalf("new api key principal: %v", err)
	}
	if _, err := svc.PreviewBankStatementImport(ctx, readOnlyKey, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
	}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for banking:read key on preview, got %v", err)
	}
	if _, err := svc.ListBankStatementImports(ctx, readOnlyKey, env.company.Id, 0); err != nil {
		t.Fatalf("banking:read key should be allowed to list imports: %v", err)
	}
	writeKey, err := access.NewAPIKeyPrincipal(env.app, "apikey-banking-write", env.company.Id, []string{"banking:write"})
	if err != nil {
		t.Fatalf("new banking:write api key principal: %v", err)
	}
	keyPreview, err := svc.PreviewBankStatementImport(ctx, writeKey, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "apikey.csv",
		Data:             []byte("Date,Description,Amount\n2026-01-05,PAYROLL,2000.00\nFOOTER,NOT A DATE,0.00\n"),
	})
	if err != nil {
		t.Fatalf("banking:write key should be allowed to preview: %v", err)
	}
	if keyPreview.LineCount != 1 || keyPreview.ParseMeta.RowsSkipped != 1 || keyPreview.ParseMeta.DiagnosticsTotal != 1 {
		t.Fatalf("expected skipped footer diagnostic preserved: lines=%d meta=%+v", keyPreview.LineCount, keyPreview.ParseMeta)
	}

	// 3. Non-bank/non-credit-card account rejected.
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9602, // income
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
	}); err == nil {
		t.Fatal("expected income account to be rejected for bank statement import")
	}

	// 4. Unsupported extensions, mismatched workbook/PDF content, binary NUL
	// content, and oversized files are rejected without persisting any rows.
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.txt",
		Data:             singleCSV,
	}); !errors.Is(err, bankstatement.ErrUnsupportedFormat) {
		t.Fatalf("filename stmt.txt: err=%v, want ErrUnsupportedFormat", err)
	}
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.pdf",
		Data:             singleCSV,
	}); !errors.Is(err, bankstatement.ErrMalformedPDF) {
		t.Fatalf("CSV bytes named stmt.pdf: err=%v, want ErrMalformedPDF", err)
	}
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.xlsx",
		Data:             singleCSV,
	}); !errors.Is(err, bankstatement.ErrMalformedWorkbook) {
		t.Fatalf("CSV bytes named stmt.xlsx: err=%v, want ErrMalformedWorkbook", err)
	}
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "oversize.csv",
		Data:             singleCSV,
		Limits:           bankstatement.Limits{MaxBytes: 16},
	}); !errors.Is(err, bankstatement.ErrFileTooLarge) {
		t.Fatalf("oversized file: err=%v, want ErrFileTooLarge", err)
	}
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "binary.csv",
		Data:             []byte("Date,Description,Amount\x00\n2026-01-01,BAD,-1.00\n"),
	}); !errors.Is(err, bankstatement.ErrBinaryContent) {
		t.Fatalf("binary content: err=%v, want ErrBinaryContent", err)
	}

	// 5. Cross-company isolation: Co1 cannot target Co2's bank account, cannot match Co2's profile, and Co2 cannot read Co1's import.
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9603, // Co2 bank
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
	}); err == nil {
		t.Fatal("expected Co1 preview targeting Co2 bank account to fail")
	}

	probe, _ := bankstatement.NewDefaultManager().Sniff(bytes.NewReader(singleCSV), bankstatement.FormatCSV)
	co2Prof, err := svc.CreateBankImportProfile(ctx, env.otherActor, env.other.Id, ledger.BankImportProfileInput{
		AccountID:       9603,
		Name:            "Co2 Flipped",
		SourceFormat:    bankstatement.FormatCSV,
		HeaderSignature: probe.HeaderSignature,
		Mapping: bankstatement.ColumnMapping{
			AmountMode:         bankstatement.AmountModeSingle,
			DateColumn:         "Date",
			DescriptionColumns: []string{"Description"},
			AmountColumn:       "Amount",
			DateFormat:         "Y-m-d",
			FlipSign:           true,
		},
	})
	if err != nil {
		t.Fatalf("create Co2 profile: %v", err)
	}

	// Co1 explicitly requesting Co2's ProfileID fails.
	if _, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "stmt.csv",
		Data:             singleCSV,
		ProfileID:        co2Prof.ID,
	}); !errors.Is(err, ledger.ErrBankImportProfileNotFound) {
		t.Fatalf("expected ErrBankImportProfileNotFound for cross-tenant ProfileID, got %v", err)
	}

	// Co1 auto-lookup MUST NOT match Co2's profile even though header_signature is identical.
	co1Imp, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "co1.csv",
		Data:             singleCSV,
	})
	if err != nil {
		t.Fatalf("Co1 preview: %v", err)
	}
	if co1Imp.MappingSource != ledger.BankStatementMappingSourceDetected || co1Imp.BankImportProfileID != nil {
		t.Fatalf("Co1 unexpectedly matched Co2 profile: source=%q profile=%v", co1Imp.MappingSource, co1Imp.BankImportProfileID)
	}

	// Co2 cannot read Co1's import or profile.
	if _, err := svc.GetBankStatementImport(ctx, env.otherActor, env.other.Id, co1Imp.ID); !errors.Is(err, ledger.ErrBankStatementImportNotFound) {
		t.Fatalf("expected ErrBankStatementImportNotFound across tenants, got %v", err)
	}
	// Committed Co1 import must NOT cause Co2 to mark same transactions duplicate.
	markBankStatementImportCommitted(t, env.app, env.company.Id, co1Imp.ID)
	co2Imp, err := svc.PreviewBankStatementImport(ctx, env.otherActor, env.other.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9603,
		OriginalFilename: "co2.csv",
		Data:             singleCSV,
	})
	if err != nil {
		t.Fatalf("Co2 preview: %v", err)
	}
	if co2Imp.DuplicateCount != 0 {
		t.Fatalf("Co1 committed import leaked into Co2 dedupe: duplicate_count=%d", co2Imp.DuplicateCount)
	}

	// 6. Parse-before-tx + live reauthorization before persisting:
	// Create a second banking staff user, pass a reader that revokes their membership
	// DURING stream read (after pre-parse auth passes, before the write tx opens).
	revokedStaff := env.createStaff("bank.revoked@example.test")
	env.acceptLegal(revokedStaff)
	env.addMembership(env.company, revokedStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	revokedActor := env.principal(revokedStaff, env.company)

	importsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementImports, env.company.Id)
	linesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementLines, env.company.Id)

	revokingReader := &hookReader{
		data: singleCSV,
		onFirst: func() {
			mem, findErr := env.app.FindFirstRecordByFilter(
				auth.CollectionCompanyMembers,
				"company = {:c} && user = {:u}",
				dbx.Params{"c": env.company.Id, "u": revokedStaff.Id},
			)
			if findErr != nil {
				t.Errorf("find membership to revoke: %v", findErr)
				return
			}
			mem.Set("active", false)
			mem.Set("revoked_at", time.Now().UTC())
			if saveErr := env.app.Save(mem); saveErr != nil {
				t.Errorf("revoke membership during read: %v", saveErr)
			}
		},
	}

	_, err = svc.PreviewBankStatementImport(ctx, revokedActor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9601,
		OriginalFilename: "mid-revoke.csv",
		Content:          revokingReader,
	})
	if !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on live reauth before persisting, got %v", err)
	}
	if !revokingReader.fired {
		t.Fatal("expected reader to run before write transaction")
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementImports, env.company.Id); got != importsBefore {
		t.Fatalf("revoked preview persisted import: before=%d after=%d", importsBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementLines, env.company.Id); got != linesBefore {
		t.Fatalf("revoked preview persisted lines: before=%d after=%d", linesBefore, got)
	}
}

// TestBankStatementImportAtomicRollbackOnFailedWrites verifies that mid-write
// failures roll back the import header, lines, profile creation/usage updates,
// audit rows, and idempotency records atomically, and that retrying with the
// same idempotency key succeeds once the failure clears.
func TestBankStatementImportAtomicRollbackOnFailedWrites(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9701, "1000", "Operating", "asset", "bank", "debit", "CAD")

	singleCSV := readBankStatementFixture(t, "single_signed.csv")
	probe, _ := bankstatement.NewDefaultManager().Sniff(bytes.NewReader(singleCSV), bankstatement.FormatCSV)

	existingProf, err := svc.CreateBankImportProfile(ctx, env.actor, env.company.Id, ledger.BankImportProfileInput{
		AccountID:       9701,
		Name:            "Existing Profile",
		SourceFormat:    bankstatement.FormatCSV,
		HeaderSignature: probe.HeaderSignature,
		Mapping:         *probe.DetectedMapping,
	})
	if err != nil {
		t.Fatalf("create existing profile: %v", err)
	}

	// Inject a failure on the 2nd bank_statement_lines insert (after header, profile usage bump, and line 1 were saved in tx).
	failLineWrites := true
	lineAttempts := 0
	injectedErr := errors.New("injected mid-transaction line write failure")
	env.app.OnRecordCreate(ledger.CollectionBankStatementLines).BindFunc(func(e *core.RecordEvent) error {
		if failLineWrites {
			lineAttempts++
			if lineAttempts == 2 {
				return injectedErr
			}
		}
		return e.Next()
	})

	_, err = svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9701,
		OriginalFilename: "atomic-fail.csv",
		Data:             singleCSV,
		IdempotencyKey:   "atomic-retry-1",
	})
	if !errors.Is(err, injectedErr) {
		t.Fatalf("expected injected line write error, got %v", err)
	}
	if lineAttempts != 2 {
		t.Fatalf("expected hook to fail on 2nd line attempt, got %d", lineAttempts)
	}

	// Everything from the failed tx MUST be rolled back completely.
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementImports, env.company.Id); n != 0 {
		t.Fatalf("failed write left behind %d bank_statement_imports", n)
	}
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementLines, env.company.Id); n != 0 {
		t.Fatalf("failed write left behind %d bank_statement_lines", n)
	}
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionCommandResults, env.company.Id); n != 0 {
		t.Fatalf("failed write left behind %d idempotency rows", n)
	}
	reloadedProf, err := svc.GetBankImportProfile(ctx, env.actor, env.company.Id, existingProf.ID)
	if err != nil || reloadedProf.UsageCount != 0 || reloadedProf.LastUsedAt != "" {
		t.Fatalf("failed write did not roll back profile usage update: %+v err=%v", reloadedProf, err)
	}

	// Clear the transient failure and verify retrying with the EXACT SAME idempotency key succeeds!
	failLineWrites = false
	recovered, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9701,
		OriginalFilename: "atomic-fail.csv",
		Data:             singleCSV,
		IdempotencyKey:   "atomic-retry-1",
	})
	if err != nil {
		t.Fatalf("retry after rollback failed: %v", err)
	}
	if recovered.Replayed || recovered.LineCount != 3 || recovered.BankImportProfileID == nil || *recovered.BankImportProfileID != existingProf.ID {
		t.Fatalf("unexpected recovered preview: %+v", recovered)
	}

	// Also inject a failure at the very end of a transaction (on ll_audit_rows create)
	// while saving a new profile + QBO lines -> verify full rollback of header, lines, and new profile.
	failAudit := true
	auditErr := fmt.Errorf("injected audit append failure")
	env.app.OnRecordCreate(ledger.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAudit && e.Record.GetString("action") == "bank_statement_import.staged" {
			return auditErr
		}
		return e.Next()
	})

	_, err = svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9701,
		OriginalFilename: "audit-fail.csv",
		Data:             singleCSV,
		Mapping:          probe.DetectedMapping,
		SaveProfile:      true,
		ProfileName:      "Should Roll Back",
		IdempotencyKey:   "audit-fail-key",
	})
	if !errors.Is(err, auditErr) {
		t.Fatalf("expected injected audit error, got %v", err)
	}
	failAudit = false

	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementImports, env.company.Id); n != 1 {
		t.Fatalf("audit failure left behind extra imports: got %d, want 1", n)
	}
	if n := countCompanyCollectionRecords(t, env.app, ledger.CollectionBankStatementLines, env.company.Id); n != 3 {
		t.Fatalf("audit failure left behind extra lines: got %d, want 3", n)
	}
	profs, err := svc.ListBankImportProfiles(ctx, env.actor, env.company.Id, 9701)
	if err != nil || len(profs) != 1 {
		t.Fatalf("audit failure left behind rolled-back profile: %+v err=%v", profs, err)
	}
	if auditRep, err := audit.Verify(env.app, env.company.Id); err != nil || !auditRep.OK {
		t.Fatalf("audit chain invalid after rollbacks: ok=%v err=%v", auditRep.OK, err)
	}
}

// TestBankStatementImportLegacyXLSAndOriginalFile verifies a BIFF8 .xls upload
// uses the same detected mapping path as XLSX and that the original bytes are
// retained on the protected file field, readable only through the service.
func TestBankStatementImportLegacyXLSAndOriginalFile(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 9301, "1000", "Legacy Chequing", "asset", "bank", "debit", "USD")

	data := readBankStatementFixture(t, "legacy_single_signed.xls")
	res, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9301,
		OriginalFilename: "january.xls",
		Data:             data,
	})
	if err != nil {
		t.Fatalf("preview legacy xls: %v", err)
	}
	if res.Status != ledger.BankStatementImportStatusParsed || res.MappingSource != ledger.BankStatementMappingSourceDetected {
		t.Fatalf("status=%q mapping_source=%q, want parsed/detected", res.Status, res.MappingSource)
	}
	if res.SourceFormat != bankstatement.FormatXLSX || res.LineCount != 3 {
		t.Fatalf("format=%q lines=%d, want xlsx/3", res.SourceFormat, res.LineCount)
	}
	if res.StatementEndBalanceCents == nil || *res.StatementEndBalanceCents != 287550 {
		t.Fatalf("end balance = %v, want 287550", res.StatementEndBalanceCents)
	}
	if !res.OriginalFile {
		t.Fatal("expected original_file=true after staging")
	}

	name, stored, err := svc.GetBankStatementImportOriginalFile(ctx, env.actor, env.company.Id, res.ID)
	if err != nil {
		t.Fatalf("read original file: %v", err)
	}
	if name != "january.xls" || !bytes.Equal(stored, data) {
		t.Fatalf("original file = %q (%d bytes), want exact upload bytes", name, len(stored))
	}

	// The protected file field is never exposed by the native files API.
	col, err := env.app.FindCollectionByNameOrId(ledger.CollectionBankStatementImports)
	if err != nil {
		t.Fatalf("load imports collection: %v", err)
	}
	field, ok := col.Fields.GetByName("file").(*core.FileField)
	if !ok || !field.Protected {
		t.Fatalf("expected a protected file field, got %#v", col.Fields.GetByName("file"))
	}

	// Cross-tenant callers cannot read it.
	if _, _, err := svc.GetBankStatementImportOriginalFile(ctx, env.otherActor, env.other.Id, res.ID); !errors.Is(err, ledger.ErrBankStatementImportNotFound) {
		t.Fatalf("cross-tenant original file err = %v, want ErrBankStatementImportNotFound", err)
	}
}
