package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
	_ "github.com/compdani/lineledger/migrations"
)

const quickBooksSubAccountListingCSV = "Account,Type,Accnt. #,Description\n" +
	"Domian Name Reg/Renew,Expense,,\n" +
	"Pass Through Expense,Expense,,\n" +
	"Pass Through Expense:Hosting,Expense,,\n" +
	"Pass Through Expense:Hosting:Domian Name Reg/Renew,Expense,,\n" +
	"Pass Through Expense:Hosting:Email Hosting,Expense,,\n"

func parseChartString(t *testing.T, csv string) quickbooks.Chart {
	t.Helper()
	chart, err := quickbooks.ParseChart(strings.NewReader(csv))
	if err != nil {
		t.Fatalf("parse chart: %v", err)
	}
	return chart
}

func parseChartFixture(t *testing.T, relative string) quickbooks.Chart {
	t.Helper()
	path := filepath.Join("..", "..", "migration", "oracles", "fixtures", "quickbooks", relative)
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	chart, err := quickbooks.ParseChart(f)
	if err != nil {
		t.Fatalf("parse fixture %s: %v", path, err)
	}
	return chart
}

func accountByCode(t *testing.T, app core.App, companyID, code string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:company} && code = {:code}",
		dbx.Params{"company": companyID, "code": code},
	)
	if err != nil {
		t.Fatalf("find account %q: %v", code, err)
	}
	return rec
}

func countCompanyAccounts(t *testing.T, app core.App, companyID string) int {
	t.Helper()
	rows, err := app.FindRecordsByFilter(
		ledger.CollectionAccounts,
		"company = {:company}",
		"",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		t.Fatalf("list accounts: %v", err)
	}
	return len(rows)
}

func countCompanyAuditRows(t *testing.T, app core.App, companyID string) int {
	t.Helper()
	rows, err := app.FindRecordsByFilter(
		ledger.CollectionAuditRows,
		"company = {:company}",
		"",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		t.Fatalf("list audit rows: %v", err)
	}
	return len(rows)
}

func sequenceValue(t *testing.T, app core.App, scope string) int64 {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionSequences,
		"scope = {:scope}",
		dbx.Params{"scope": scope},
	)
	if err != nil {
		return 0
	}
	return int64(rec.GetFloat("value"))
}

func verifyAuditOK(t *testing.T, app core.App, companyID string, wantRows int64) {
	t.Helper()
	report, err := audit.Verify(app, companyID)
	if err != nil {
		t.Fatalf("audit verify: %v", err)
	}
	if !report.OK || report.CheckedRows != wantRows {
		t.Fatalf("audit report = %+v, want OK with %d rows", report, wantRows)
	}
}

func TestQuickBooksChartSyntheticFixtures(t *testing.T) {
	t.Run("opening-balance native listing", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		ctx := context.Background()

		// Seed a representative baseline account so the import extends the chart.
		env.insertAccount(t, env.company, 9001, "1000", "Chequing", "asset", "bank", "debit", false)
		chart := parseChartFixture(t, filepath.Join("opening-balance", "accounts.csv"))

		preview, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		if !preview.DryRun || !preview.OK() || preview.Format != quickbooks.FormatAccountListing {
			t.Fatalf("preview = %+v", preview)
		}
		if preview.Summary.Rows != 8 || preview.Summary.Created != 0 || preview.Summary.WouldCreate != 8 || preview.Summary.SkippedExisting != 0 || len(preview.CreatedIDs) != 0 {
			t.Fatalf("preview summary/ids = %+v, %v", preview.Summary, preview.CreatedIDs)
		}
		if countCompanyAccounts(t, env.app, env.company.Id) != 1 || countCompanyAuditRows(t, env.app, env.company.Id) != 0 || sequenceValue(t, env.app, ledger.SequenceScopePublicAccounts) != 0 {
			t.Fatal("preview must not write accounts, sequences, or audit rows")
		}
		if preview.PreviewRows[6].Code != "8811" || preview.PreviewRows[6].Parent == nil || *preview.PreviewRows[6].Parent != "Merchant Fees" {
			t.Fatalf("preview nested row = %+v", preview.PreviewRows[6])
		}
		if preview.PreviewRows[7].Code != "Reconciliation Discr" || preview.PreviewRows[7].Parent != nil || preview.PreviewRows[7].Action != ledger.QuickBooksChartActionCreate {
			t.Fatalf("preview numberless row = %+v", preview.PreviewRows[7])
		}

		committed, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if err != nil {
			t.Fatalf("commit: %v", err)
		}
		if committed.DryRun || !committed.OK() {
			t.Fatalf("committed = %+v", committed)
		}
		if committed.Summary.Rows != 8 || committed.Summary.Created != 8 || committed.Summary.WouldCreate != 8 || committed.Summary.SkippedExisting != 0 || len(committed.CreatedIDs) != 8 {
			t.Fatalf("committed summary/ids = %+v, %v", committed.Summary, committed.CreatedIDs)
		}
		if countCompanyAccounts(t, env.app, env.company.Id) != 9 {
			t.Fatalf("accounts count = %d, want 9", countCompanyAccounts(t, env.app, env.company.Id))
		}

		expected := []struct {
			code, name, accType, subtype, normal, parentCode, desc string
		}{
			// Rows 2-4 in opening-balance/accounts.csv have unquoted thousands commas
			// (12,000.00 etc.), shifting their Description column to empty just as
			// Laravel's fgetcsv and quickbooks.ParseChart do.
			{"8801", "Operating Account", "asset", "bank", "debit", "", ""},
			{"8802", "Trade Receivables", "asset", "accounts_receivable", "debit", "", ""},
			{"8803", "Trade Payables", "liability", "accounts_payable", "credit", "", ""},
			{"8804", "Undeposited Funds", "asset", "undeposited_funds", "debit", "", "Synthetic merchant settlements"},
			{"8805", "HST Payable", "liability", "current_liability", "credit", "", "Synthetic tax control"},
			{"8810", "Merchant Fees", "expense", "expense", "debit", "", "Synthetic card processing"},
			{"8811", "Processing Fees", "expense", "expense", "debit", "8810", "Synthetic nested processing"},
			{"Reconciliation Discr", "Reconciliation Discrepancies", "expense", "expense", "debit", "", "Synthetic bank rec differences"},
		}
		for idx, want := range expected {
			rec := accountByCode(t, env.app, env.company.Id, want.code)
			if int64(rec.GetFloat("public_id")) != committed.CreatedIDs[idx] {
				t.Fatalf("account %s public_id = %v, want %d", want.code, rec.GetFloat("public_id"), committed.CreatedIDs[idx])
			}
			if rec.GetString("name") != want.name || rec.GetString("type") != want.accType ||
				rec.GetString("subtype") != want.subtype || rec.GetString("normal_balance") != want.normal ||
				rec.GetString("description") != want.desc || !rec.GetBool("is_active") ||
				rec.GetBool("is_system") || rec.GetInt("balance_cents") != 0 {
				t.Fatalf("account %s stored fields mismatch: name=%q type=%q subtype=%q normal=%q desc=%q active=%v system=%v bal=%d",
					want.code, rec.GetString("name"), rec.GetString("type"), rec.GetString("subtype"),
					rec.GetString("normal_balance"), rec.GetString("description"), rec.GetBool("is_active"),
					rec.GetBool("is_system"), rec.GetInt("balance_cents"))
			}
			if want.parentCode == "" {
				if rec.GetString("parent") != "" {
					t.Fatalf("account %s parent = %q, want empty", want.code, rec.GetString("parent"))
				}
			} else {
				parentRec := accountByCode(t, env.app, env.company.Id, want.parentCode)
				if rec.GetString("parent") != parentRec.Id {
					t.Fatalf("account %s parent = %q, want %q", want.code, rec.GetString("parent"), parentRec.Id)
				}
			}
		}
		verifyAuditOK(t, env.app, env.company.Id, 8)

		// Re-importing the exact same fixture skips all 8 accounts cleanly.
		reimport, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if err != nil {
			t.Fatalf("reimport: %v", err)
		}
		if !reimport.OK() || reimport.Summary.Created != 0 || reimport.Summary.SkippedExisting != 8 || len(reimport.CreatedIDs) != 0 {
			t.Fatalf("reimport = %+v", reimport)
		}
		for _, row := range reimport.PreviewRows {
			if row.Action != ledger.QuickBooksChartActionSkipExists || row.Parent != nil {
				t.Fatalf("reimport row = %+v", row)
			}
		}
		verifyAuditOK(t, env.app, env.company.Id, 8)
	})

	t.Run("full-history-reconstruction template fixture", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		ctx := context.Background()

		chart := parseChartFixture(t, filepath.Join("full-history-reconstruction", "accounts.csv"))
		committed, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if err != nil {
			t.Fatalf("commit template fixture: %v", err)
		}
		if !committed.OK() || committed.Format != quickbooks.FormatTemplate || committed.Summary.Created != 11 || len(committed.CreatedIDs) != 11 {
			t.Fatalf("template commit = %+v", committed)
		}
		if accountByCode(t, env.app, env.company.Id, "7090").GetString("normal_balance") != "credit" {
			t.Fatal("equity account 7090 must derive credit normal balance")
		}
		verifyAuditOK(t, env.app, env.company.Id, 11)
	})

	t.Run("full-history-journal-csv account listing fixture", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		ctx := context.Background()

		chart := parseChartFixture(t, filepath.Join("full-history-journal-csv", "account-listing.csv"))
		committed, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if err != nil {
			t.Fatalf("commit journal-csv listing fixture: %v", err)
		}
		if !committed.OK() || committed.Summary.Created != 7 || len(committed.CreatedIDs) != 7 {
			t.Fatalf("journal-csv listing commit = %+v", committed)
		}
		verifyAuditOK(t, env.app, env.company.Id, 7)
	})
}

func TestQuickBooksChartNumberlessHierarchyReimportAndSeededSeparation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	chart := parseChartString(t, quickBooksSubAccountListingCSV)

	preview, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !preview.OK() || len(preview.PreviewRows) != 5 {
		t.Fatalf("preview = %+v", preview)
	}
	wantParents := map[string]string{
		"Domian Name Reg/Rene": "",
		"Pass Through Expense": "",
		"Hosting":              "Pass Through Expense",
		"Domian Name Reg/Re-2": "Pass Through Expense:Hosting",
		"Email Hosting":        "Pass Through Expense:Hosting",
	}
	for _, row := range preview.PreviewRows {
		gotParent := ""
		if row.Parent != nil {
			gotParent = *row.Parent
		}
		if want, ok := wantParents[row.Code]; !ok || gotParent != want {
			t.Fatalf("preview row %+v parent = %q, want %q", row, gotParent, want)
		}
	}
	if countCompanyAccounts(t, env.app, env.company.Id) != 0 {
		t.Fatal("preview must create nothing")
	}

	first, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("first commit: %v", err)
	}
	if !first.OK() || first.Summary.Created != 5 || len(first.CreatedIDs) != 5 {
		t.Fatalf("first commit = %+v", first)
	}

	topLevel := accountByCode(t, env.app, env.company.Id, "Domian Name Reg/Rene")
	passThrough := accountByCode(t, env.app, env.company.Id, "Pass Through Expense")
	hosting := accountByCode(t, env.app, env.company.Id, "Hosting")
	nested := accountByCode(t, env.app, env.company.Id, "Domian Name Reg/Re-2")
	email := accountByCode(t, env.app, env.company.Id, "Email Hosting")

	if topLevel.GetString("parent") != "" || passThrough.GetString("parent") != "" ||
		hosting.GetString("parent") != passThrough.Id || nested.GetString("parent") != hosting.Id ||
		email.GetString("parent") != hosting.Id || nested.GetString("name") != "Domian Name Reg/Renew" {
		t.Fatalf("unexpected parent hierarchy: top=%q pt=%q host=%q nested=%q email=%q",
			topLevel.GetString("parent"), passThrough.GetString("parent"), hosting.GetString("parent"),
			nested.GetString("parent"), email.GetString("parent"))
	}

	// Importing the exact same numberless listing again skips all 5.
	again, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("repeat commit: %v", err)
	}
	if !again.OK() || again.Summary.Created != 0 || again.Summary.SkippedExisting != 5 {
		t.Fatalf("repeat commit = %+v", again)
	}

	// Reordered export inserting a new same-name sub-account ABOVE the existing
	// Hosting child still matches the existing child by path ("Domian Name Reg/Re-2")
	// and allocates "-3" for the newly inserted account.
	reordered := parseChartString(t, "Account,Type,Accnt. #,Description\n"+
		"Domian Name Reg/Renew,Expense,,\n"+
		"Pass Through Expense,Expense,,\n"+
		"Pass Through Expense:Domian Name Reg/Renew,Expense,,\n"+
		"Pass Through Expense:Hosting,Expense,,\n"+
		"Pass Through Expense:Hosting:Domian Name Reg/Renew,Expense,,\n"+
		"Pass Through Expense:Hosting:Email Hosting,Expense,,\n")

	third, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, reordered)
	if err != nil {
		t.Fatalf("reordered commit: %v", err)
	}
	if !third.OK() || third.Summary.Created != 1 || third.Summary.SkippedExisting != 5 {
		t.Fatalf("reordered commit = %+v", third)
	}
	if third.PreviewRows[4].Row != 6 || third.PreviewRows[4].Code != "Domian Name Reg/Re-2" || third.PreviewRows[4].Action != ledger.QuickBooksChartActionSkipExists {
		t.Fatalf("existing nested row preview = %+v", third.PreviewRows[4])
	}
	inserted := accountByCode(t, env.app, env.company.Id, "Domian Name Reg/Re-3")
	if inserted.GetString("parent") != passThrough.Id {
		t.Fatalf("inserted parent = %q, want %q", inserted.GetString("parent"), passThrough.Id)
	}
	if accountByCode(t, env.app, env.company.Id, "Domian Name Reg/Re-2").GetString("parent") != hosting.Id {
		t.Fatal("existing nested account parent changed unexpectedly")
	}

	// A numberless QuickBooks account must NOT merge into a seeded/numbered
	// account that merely shares the same name.
	env.insertAccount(t, env.company, 9900, "6000", "Advertising", "expense", "expense", "debit", false)
	sameName := parseChartString(t, "Account,Type,Accnt. #,Description\nAdvertising,Expense,,\n")
	createdSameName, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, sameName)
	if err != nil {
		t.Fatalf("same-name commit: %v", err)
	}
	if !createdSameName.OK() || createdSameName.Summary.Created != 1 {
		t.Fatalf("same-name commit = %+v", createdSameName)
	}
	if accountByCode(t, env.app, env.company.Id, "Advertising").GetString("name") != "Advertising" {
		t.Fatal("numberless account did not get created separately from seeded 6000")
	}
	// Re-importing the same numberless row now skips the newly created one.
	sameNameAgain, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, sameName)
	if err != nil {
		t.Fatalf("same-name reimport: %v", err)
	}
	if !sameNameAgain.OK() || sameNameAgain.Summary.Created != 0 || sameNameAgain.Summary.SkippedExisting != 1 || sameNameAgain.PreviewRows[0].Code != "Advertising" {
		t.Fatalf("same-name reimport = %+v", sameNameAgain)
	}
	verifyAuditOK(t, env.app, env.company.Id, 7)
}

func TestQuickBooksChartCodeReservationCaseCollisionsAndSoftDeleted(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Pre-existing lowercase code causes case-insensitive collision for numberless.
	env.insertAccount(t, env.company, 9010, "hosting", "Old Hosting", "expense", "expense", "debit", false)
	// Soft-deleted account still occupies its code in SQLite's unique index.
	deleted := env.insertAccount(t, env.company, 9011, "Archived", "Archived Account", "expense", "expense", "debit", false)
	deleted.Set("deleted_at", "2026-01-01 00:00:00.000Z")
	env.save(deleted, "soft-delete account")

	// Row 2 (numberless "Hosting") collides with DB "hosting" -> "Hosting-2",
	// AND must not collide with explicit "HOSTING-2" listed on row 3 -> gets "Hosting-3"!
	// Row 4 (numberless "Archived") collides with soft-deleted "Archived" -> "Archived-2".
	// Row 5 (explicit "Archived") skips existing soft-deleted code cleanly instead of failing DB unique index.
	// Rows 6-7 test UTF-8 rune truncation & trailing space rtrim before "-2" suffix.
	csv := "Account,Type,Accnt. #,Description\n" +
		"Hosting,Expense,,\n" +
		"HOSTING-2 · Explicit Later,Expense,HOSTING-2,\n" +
		"Archived,Expense,,\n" +
		"Archived · Explicit Deleted,Expense,Archived,\n" +
		"Dépenses d'entret  XYZ,Expense,,\n" +
		"Dépenses d'entret  XYZ:Dépenses d'entret  XYZ,Expense,,\n"

	chart := parseChartString(t, csv)
	committed, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if !committed.OK() || committed.Summary.Created != 5 || committed.Summary.SkippedExisting != 1 {
		t.Fatalf("committed = %+v", committed)
	}

	gotCodes := make([]string, len(committed.PreviewRows))
	for i, row := range committed.PreviewRows {
		gotCodes[i] = row.Code + ":" + row.Action
	}
	wantCodes := []string{
		"Hosting-3:create",
		"HOSTING-2:create",
		"Archived-2:create",
		"Archived:skip (exists)",
		"Dépenses d'entret  X:create",
		"Dépenses d'entret-2:create",
	}
	for i := range wantCodes {
		if gotCodes[i] != wantCodes[i] {
			t.Fatalf("row %d = %q, want %q (all=%v)", i, gotCodes[i], wantCodes[i], gotCodes)
		}
	}

	// Re-importing must match the UTF-8 rtrim-suffixed account by path!
	reimport, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("reimport: %v", err)
	}
	if !reimport.OK() || reimport.Summary.Created != 0 || reimport.Summary.SkippedExisting != 6 {
		t.Fatalf("reimport = %+v", reimport)
	}
	verifyAuditOK(t, env.app, env.company.Id, 5)
}

func TestQuickBooksChartNumberedParentsAndFallback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	seeded := env.insertAccount(t, env.company, 9100, "6000", "Seeded Expense", "expense", "expense", "debit", false)
	renamed := env.insertAccount(t, env.company, 9101, "6100", "Renamed Local Parent", "expense", "expense", "debit", false)

	// Tests:
	// 1. Multi-level numbered QuickBooks hierarchy (9600 -> 9610 -> 9611) + sibling 9700
	// 2. Child of existing seeded account matched by path
	// 3. Child of existing renamed account falling back to ParentNumber ("6100")
	// 4. Existing code 6100 listed with its old QuickBooks name registers its path for a later numberless child
	csv := "Account,Type,Accnt. #,Description\n" +
		"9600 · Pass Through Expense,Expense,9600,\n" +
		"9600 · Pass Through Expense:9610 · Hosting,Expense,9610,\n" +
		"9600 · Pass Through Expense:9610 · Hosting:9611 · Domain Names,Expense,9611,\n" +
		"9700 · Domain Names,Expense,9700,\n" +
		"6000 · Seeded Expense:9801 · Seeded Child,Expense,9801,\n" +
		"6100 · Legacy QB Name:9802 · Number Fallback Child,Expense,9802,\n" +
		"6100 · Legacy QB Name,Expense,6100,\n" +
		"Legacy QB Name:Numberless Child Of Existing,Expense,,\n"

	chart := parseChartString(t, csv)
	committed, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("commit numbered hierarchy: %v", err)
	}
	if !committed.OK() || committed.Summary.Created != 7 || committed.Summary.SkippedExisting != 1 {
		t.Fatalf("committed = %+v", committed)
	}

	p9600 := accountByCode(t, env.app, env.company.Id, "9600")
	p9610 := accountByCode(t, env.app, env.company.Id, "9610")
	p9611 := accountByCode(t, env.app, env.company.Id, "9611")
	p9700 := accountByCode(t, env.app, env.company.Id, "9700")
	p9801 := accountByCode(t, env.app, env.company.Id, "9801")
	p9802 := accountByCode(t, env.app, env.company.Id, "9802")
	pNumless := accountByCode(t, env.app, env.company.Id, "Numberless Child Of ")

	if p9600.GetString("parent") != "" ||
		p9610.GetString("parent") != p9600.Id ||
		p9611.GetString("parent") != p9610.Id ||
		p9700.GetString("parent") != "" ||
		p9801.GetString("parent") != seeded.Id ||
		p9802.GetString("parent") != renamed.Id ||
		pNumless.GetString("parent") != renamed.Id {
		t.Fatal("numbered hierarchy or parent fallback mismatch")
	}
}

func TestQuickBooksChartDiagnosticsAndPartialCommit(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Pre-existing account to verify duplicate existing codes are skipped without error.
	env.insertAccount(t, env.company, 9200, "1000", "Existing Bank", "asset", "bank", "debit", false)

	templateCSV := "code,name,subtype,parent_code,description\n" +
		",Missing Code,expense,,\n" + // row 2: missing code
		"9500,Some Income,income,,\n" + // row 3: valid
		"9510,Cross Type Child,expense,9500,\n" + // row 4: parent wrong type
		"9520,Orphan,expense,7777-missing,\n" + // row 5: missing parent
		"9531,Child Before Parent,expense,9530,\n" + // row 6: parent listed below
		"9530,Late Parent,expense,,\n" + // row 7: valid
		"9540,Broken Parent,not_a_subtype,,\n" + // row 8: unknown subtype
		"9541,Child Of Broken,expense,9540,\n" + // row 9: parent has error of its own
		"9550,Self Loop,expense,9550,\n" + // row 10: self parent
		"9560,First Code,expense,,\n" + // row 11: valid
		"9560,Second Code,income,,\n" + // row 12: duplicate code in file
		"1000,Existing One,bank,,\n" + // row 13: skip existing
		"1000,Existing Two,bank,,\n" + // row 14: skip existing (no duplicate error)
		"123456789012345678901,Too Long Code,expense,,\n" + // row 15: code > 20 runes
		"9570,Valid Child,expense,9530,Good description\n" // row 16: valid child of 9530

	chart := parseChartString(t, templateCSV)

	preview, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	commit, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}

	wantErrors := []quickbooks.Diagnostic{
		{Row: 2, Message: "code, name and subtype are required."},
		{Row: 4, Message: "The parent account must be the same account type."},
		{Row: 5, Message: "Parent account '7777-missing' is not in this file or the chart of accounts."},
		{Row: 6, Message: "Parent account '9530' must be listed above this row."},
		{Row: 8, Message: "Unknown subtype 'not_a_subtype'. Valid values: bank, accounts_receivable, undeposited_funds, inventory, current_asset, fixed_asset, other_asset, accounts_payable, credit_card, tax_payable, current_liability, long_term_liability, other_liability, equity, retained_earnings, unrestricted_net_assets, restricted_net_assets, endowment_net_assets, income, other_income, cost_of_goods_sold, expense, other_expense"},
		{Row: 9, Message: "Parent account '9540' has an error of its own, so this row cannot go under it."},
		{Row: 10, Message: "An account cannot be its own parent."},
		{Row: 12, Message: "Duplicate code '9560' — already used on row 11. Account codes must be unique."},
		{Row: 15, Message: "Account code exceeds 20 characters."},
	}
	for _, tc := range []struct {
		name string
		res  ledger.QuickBooksChartResult
	}{
		{"preview", preview},
		{"commit", commit},
	} {
		if !tc.res.HasErrors() || len(tc.res.Errors) != len(wantErrors) {
			t.Fatalf("%s errors = %+v, want %+v", tc.name, tc.res.Errors, wantErrors)
		}
		for i := range wantErrors {
			if tc.res.Errors[i] != wantErrors[i] {
				t.Fatalf("%s error[%d] = %+v, want %+v", tc.name, i, tc.res.Errors[i], wantErrors[i])
			}
		}
		if len(tc.res.PreviewRows) != 6 {
			t.Fatalf("%s preview rows = %+v, want 6", tc.name, tc.res.PreviewRows)
		}
	}

	// Partial commit persisted only the 4 valid new accounts.
	if preview.Summary.Created != 0 || preview.Summary.WouldCreate != 4 || preview.Summary.SkippedExisting != 2 || preview.Summary.Errors != 9 || preview.Summary.Rows != 15 {
		t.Fatalf("preview summary = %+v", preview.Summary)
	}
	if commit.Summary.Created != 4 || commit.Summary.WouldCreate != 4 || commit.Summary.SkippedExisting != 2 || commit.Summary.Errors != 9 || commit.Summary.Rows != 15 || len(commit.CreatedIDs) != 4 {
		t.Fatalf("commit summary/ids = %+v, %v", commit.Summary, commit.CreatedIDs)
	}
	p9530 := accountByCode(t, env.app, env.company.Id, "9530")
	p9570 := accountByCode(t, env.app, env.company.Id, "9570")
	if p9570.GetString("parent") != p9530.Id {
		t.Fatalf("9570 parent = %q, want %q", p9570.GetString("parent"), p9530.Id)
	}
	verifyAuditOK(t, env.app, env.company.Id, 4)

	// QuickBooks missing-parent diagnostic matches Laravel wording.
	qbOrphan := parseChartString(t, "Account,Type,Accnt. #,Description\nGhost Parent:Orphan,Expense,,\n")
	qbRes, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, qbOrphan)
	if err != nil {
		t.Fatalf("qb orphan preview: %v", err)
	}
	if len(qbRes.Errors) != 1 || qbRes.Errors[0].Row != 2 || qbRes.Errors[0].Message != "Parent account 'Ghost Parent' is not in this file or the chart of accounts." {
		t.Fatalf("qb orphan errors = %+v", qbRes.Errors)
	}
}

func TestQuickBooksChartBoundsAndJSONContract(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	rows := make([]quickbooks.Row, 0, 205)
	for i := 0; i < 205; i++ {
		rows = append(rows, quickbooks.Row{
			Row:     i + 2,
			Code:    fmt.Sprintf("A%04d", i+1),
			Name:    fmt.Sprintf("Account %d", i+1),
			Subtype: quickbooks.SubtypeExpense,
		})
	}
	bigChart := quickbooks.Chart{
		Format: quickbooks.FormatTemplate,
		Rows:   rows,
	}

	preview, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, bigChart)
	if err != nil {
		t.Fatalf("big preview: %v", err)
	}
	if len(preview.PreviewRows) != ledger.QuickBooksChartMaxPreviewRows || !preview.PreviewTruncated ||
		preview.Summary.Rows != 205 || preview.Summary.WouldCreate != 205 || preview.Summary.Created != 0 {
		t.Fatalf("big preview = len=%d trunc=%v summary=%+v", len(preview.PreviewRows), preview.PreviewTruncated, preview.Summary)
	}

	commit, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, bigChart)
	if err != nil {
		t.Fatalf("big commit: %v", err)
	}
	if len(commit.PreviewRows) != ledger.QuickBooksChartMaxPreviewRows || !commit.PreviewTruncated ||
		commit.Summary.Created != 205 || len(commit.CreatedIDs) != 205 {
		t.Fatalf("big commit = len=%d trunc=%v summary=%+v ids=%d", len(commit.PreviewRows), commit.PreviewTruncated, commit.Summary, len(commit.CreatedIDs))
	}
	verifyAuditOK(t, env.app, env.company.Id, 205)

	// Verify > 100 errors are bounded while exact count stays in Summary.Errors.
	badRows := make([]quickbooks.Row, 0, 105)
	for i := 0; i < 105; i++ {
		badRows = append(badRows, quickbooks.Row{
			Row:     i + 2,
			Code:    fmt.Sprintf("B%04d", i+1),
			Name:    fmt.Sprintf("Bad %d", i+1),
			Subtype: quickbooks.Subtype("invalid_subtype"),
		})
	}
	badRes, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, quickbooks.Chart{
		Format: quickbooks.FormatTemplate,
		Rows:   badRows,
	})
	if err != nil {
		t.Fatalf("bad preview: %v", err)
	}
	if len(badRes.Errors) != ledger.QuickBooksChartMaxErrors || !badRes.ErrorsTruncated || badRes.Summary.Errors != 105 {
		t.Fatalf("bad preview = len=%d trunc=%v summary=%+v", len(badRes.Errors), badRes.ErrorsTruncated, badRes.Summary)
	}

	// Verify JSON tags, explicit null parent key, non-null slices, and absence of PB record IDs.
	raw, err := json.Marshal(commit)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	firstRec := accountByCode(t, env.app, env.company.Id, "A0001")
	if strings.Contains(string(raw), firstRec.Id) || strings.Contains(string(raw), env.company.Id) {
		t.Fatalf("serialized JSON leaked internal PocketBase IDs: %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	previewSlice := decoded["preview_rows"].([]any)
	firstPreview := previewSlice[0].(map[string]any)
	for _, key := range []string{"row", "code", "name", "parent", "action"} {
		if _, ok := firstPreview[key]; !ok {
			t.Fatalf("preview row JSON missing key %q: %v", key, firstPreview)
		}
	}
	if firstPreview["parent"] != nil {
		t.Fatalf("top-level parent JSON = %#v, want nil", firstPreview["parent"])
	}
}

func TestQuickBooksChartAuthorizationAndTenantIsolation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed company B with code 6000 and path "Pass Through Expense".
	env.insertAccount(t, env.other, 9300, "6000", "Pass Through Expense", "expense", "expense", "debit", false)

	chart := parseChartString(t, "Account,Type,Accnt. #,Description\n"+
		"6000 · Alpha Expense,Expense,6000,\n"+
		"Pass Through Expense:Cross Tenant Orphan,Expense,,\n")

	// Auth failure modes on both preview and commit.
	if _, err := svc.PreviewQuickBooksChart(ctx, nil, env.company.Id, chart); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor preview err = %v", err)
	}
	if _, err := svc.CommitQuickBooksChart(ctx, nil, env.company.Id, chart); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor commit err = %v", err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.other.Id, chart); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("non-member preview err = %v", err)
	}
	if _, err := svc.CommitQuickBooksChart(ctx, env.actor, env.other.Id, chart); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("non-member commit err = %v", err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, env.salesActor, env.company.Id, chart); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales section preview err = %v", err)
	}
	if _, err := svc.CommitQuickBooksChart(ctx, env.salesActor, env.company.Id, chart); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales section commit err = %v", err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, env.setupActor, env.setupCompany.Id, chart); !errors.Is(err, access.ErrCompanySetupIncomplete) {
		t.Fatalf("incomplete setup preview err = %v", err)
	}
	if _, err := svc.CommitQuickBooksChart(ctx, env.setupActor, env.setupCompany.Id, chart); !errors.Is(err, access.ErrCompanySetupIncomplete) {
		t.Fatalf("incomplete setup commit err = %v", err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, quickbooks.Chart{Format: "unknown"}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("bad format err = %v", err)
	}

	// Machine actors require the accounts:write scope and matching company.
	readOnlyKey, err := access.NewAPIKeyPrincipal(env.app, "key-ro", env.company.Id, []string{"accounts:read"})
	if err != nil {
		t.Fatalf("read-only key principal: %v", err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, readOnlyKey, env.company.Id, chart); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("read-only api key preview err = %v", err)
	}
	writeKey, err := access.NewAPIKeyPrincipal(env.app, "key-rw", env.company.Id, []string{"accounts:write"})
	if err != nil {
		t.Fatalf("write key principal: %v", err)
	}
	if keyPreview, err := svc.PreviewQuickBooksChart(ctx, writeKey, env.company.Id, chart); err != nil || keyPreview.Summary.WouldCreate != 1 {
		t.Fatalf("write api key preview = %+v, err=%v", keyPreview, err)
	}
	if _, err := svc.PreviewQuickBooksChart(ctx, writeKey, env.other.Id, chart); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-tenant api key preview err = %v", err)
	}

	// Cross-tenant isolation: company A must NOT see company B's code 6000 or
	// path "Pass Through Expense".
	res, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
	if err != nil {
		t.Fatalf("company A commit: %v", err)
	}
	if res.Summary.Created != 1 || res.Summary.SkippedExisting != 0 || res.Summary.Errors != 1 {
		t.Fatalf("company A result = %+v", res)
	}
	if res.Errors[0].Message != "Parent account 'Pass Through Expense' is not in this file or the chart of accounts." {
		t.Fatalf("cross-tenant parent error = %+v", res.Errors[0])
	}
	if countCompanyAccounts(t, env.app, env.other.Id) != 1 || countCompanyAuditRows(t, env.app, env.other.Id) != 0 {
		t.Fatal("company B was modified by company A import")
	}

	// Live reauthorization inside tx catches membership revocation after
	// principal resolution.
	membership, err := env.app.FindFirstRecordByFilter(
		auth.CollectionCompanyMembers,
		"company = {:company} && user = {:user}",
		dbx.Params{"company": env.company.Id, "user": env.actor.ActorID},
	)
	if err != nil {
		t.Fatalf("find membership: %v", err)
	}
	membership.Set("active", false)
	env.save(membership, "deactivate membership")

	if _, err := svc.PreviewQuickBooksChart(ctx, env.actor, env.company.Id, chart); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("revoked preview err = %v", err)
	}
	if _, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("revoked commit err = %v", err)
	}
}

func TestQuickBooksChartRollbackOnFatalPersistenceFailure(t *testing.T) {
	t.Run("rollback on account save failure", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		ctx := context.Background()

		chart := parseChartString(t, "code,name,subtype\n7101,First,expense\n7102,Second,expense\n7103,Third,expense\n")

		injected := errors.New("synthetic account write failure")
		createdSeen := 0
		env.app.OnRecordCreate(ledger.CollectionAccounts).BindFunc(func(e *core.RecordEvent) error {
			createdSeen++
			if createdSeen == 3 {
				return injected
			}
			return e.Next()
		})

		res, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if !errors.Is(err, injected) {
			t.Fatalf("commit err = %v, want %v", err, injected)
		}
		if res.Summary.Created != 0 || len(res.CreatedIDs) != 0 {
			t.Fatalf("rolled-back result must be zero, got %+v", res)
		}
		if countCompanyAccounts(t, env.app, env.company.Id) != 0 {
			t.Fatal("partial accounts survived transaction rollback")
		}
		if sequenceValue(t, env.app, ledger.SequenceScopePublicAccounts) != 0 {
			t.Fatal("public:accounts sequence survived transaction rollback")
		}
		if countCompanyAuditRows(t, env.app, env.company.Id) != 0 {
			t.Fatal("audit rows survived transaction rollback")
		}
		verifyAuditOK(t, env.app, env.company.Id, 0)
	})

	t.Run("rollback on audit failure", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		ctx := context.Background()

		chart := parseChartString(t, "code,name,subtype\n7201,First,expense\n7202,Second,expense\n")

		injected := errors.New("synthetic audit write failure")
		auditSeen := 0
		env.app.OnRecordCreate(ledger.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
			auditSeen++
			if auditSeen == 2 {
				return injected
			}
			return e.Next()
		})

		res, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
		if !errors.Is(err, injected) {
			t.Fatalf("commit err = %v, want %v", err, injected)
		}
		if res.Summary.Created != 0 || len(res.CreatedIDs) != 0 {
			t.Fatalf("rolled-back result must be zero, got %+v", res)
		}
		if countCompanyAccounts(t, env.app, env.company.Id) != 0 ||
			sequenceValue(t, env.app, ledger.SequenceScopePublicAccounts) != 0 ||
			countCompanyAuditRows(t, env.app, env.company.Id) != 0 {
			t.Fatal("writes survived audit-boundary rollback")
		}
		verifyAuditOK(t, env.app, env.company.Id, 0)
	})
}
