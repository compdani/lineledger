package ledger

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func TestQuickBooksBackupHistoryStaging(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })

	history := &backup.MAUITransactionHistory{
		Transactions: []backup.MAUITransaction{{
			GroupID: 400, JournalNumber: "91005", Date: "2024-05-06", KindCode: 3, DocumentType: "Check",
			Classification: "posting_candidate",
			Lines: []backup.MAUITransactionLine{
				{SplitID: 401, AccountID: 56, Cents: -10},
				{SplitID: 402, AccountID: 52, ContactID: 7, Cents: 10, Memo: "Café"},
			},
		}},
		Unreadable: []backup.MAUIUnreadableTransaction{{GroupID: 600, Date: "2024-05-06", Lines: 1, Reason: backup.MAUIUnreadableBrokenChain}},
	}
	const sourceHash = "4f0c"
	stage := quickBooksBackupStage{quickBooksBackupReport: quickBooksBackupReport{SourceSHA256: sourceHash}}
	data, err := stageableQuickBooksBackupHistory(&stage, history)
	if err != nil || data == nil {
		t.Fatalf("encode: %v", err)
	}
	if want := (quickBooksBackupHistorySummary{Transactions: 1, Lines: 2, Unreadable: 1}); stage.History == nil || *stage.History != want {
		t.Fatalf("summary: %+v", stage.History)
	}

	jobs, err := app.FindCollectionByNameOrId(CollectionJobs)
	if err != nil {
		t.Fatal(err)
	}
	job := core.NewRecord(jobs)
	job.Set("company", "company00000001")
	job.Set("run", "run000000000001")
	job.Set("kind", quickBooksBackupKind)
	if err := app.SaveNoValidate(job); err != nil {
		t.Fatal(err)
	}
	// Relations are not validated here, so the staged upload can point at
	// placeholder company and run IDs.
	app.OnRecordValidate(CollectionQuickBooksUploads).BindFunc(func(e *core.RecordEvent) error { return nil })
	stage.HistoryFile, err = stageQuickBooksBackupHistory(app, job, data)
	if err != nil {
		t.Fatal(err)
	}
	job.Set("result", stage)
	if err := app.SaveNoValidate(job); err != nil {
		t.Fatal(err)
	}

	loaded, err := loadQuickBooksBackupHistory(t.Context(), app, job)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SourceSHA256 != sourceHash || loaded.Decoder != quickBooksBackupDecoder ||
		!reflect.DeepEqual(loaded.Transactions, history.Transactions) || !reflect.DeepEqual(loaded.Unreadable, history.Unreadable) {
		t.Fatalf("round trip: %+v", loaded)
	}

	// A history staged for another source backup is not used.
	other := stage
	other.SourceSHA256 = "other"
	job.Set("result", other)
	if _, err := loadQuickBooksBackupHistory(t.Context(), app, job); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("history of another source was loaded: %v", err)
	}
	// A reference whose hash no longer matches the file is not used.
	tampered := stage
	ref := *stage.HistoryFile
	ref.SHA256 = "00"
	tampered.HistoryFile = &ref
	job.Set("result", tampered)
	if _, err := loadQuickBooksBackupHistory(t.Context(), app, job); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("history with a changed hash was loaded: %v", err)
	}

	job.Set("result", stage)
	if err := deleteQuickBooksBackupHistory(app, job); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FindRecordById(CollectionQuickBooksUploads, stage.HistoryFile.UploadID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("staged history was not deleted: %v", err)
	}
	if _, err := loadQuickBooksBackupHistory(t.Context(), app, job); !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("deleted history was loaded: %v", err)
	}
}

func TestQuickBooksBackupHistoryLimits(t *testing.T) {
	var stage quickBooksBackupStage
	if data, err := stageableQuickBooksBackupHistory(&stage, nil); err != nil || data != nil || stage.HistoryDiagnostic != "history_limit" {
		t.Fatalf("oversized history: %v %q", err, stage.HistoryDiagnostic)
	}
	stage = quickBooksBackupStage{}
	if data, err := stageableQuickBooksBackupHistory(&stage, &backup.MAUITransactionHistory{}); err != nil || data != nil ||
		stage.History != nil || stage.HistoryDiagnostic != "" {
		t.Fatalf("empty history was staged: %v %+v", err, stage)
	}

	// The expanded size is bounded while decoding.
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(`{"version":1,"transactions":[`)); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte(" "), 1<<20)
	for range quickBooksBackupHistoryMaxExpanded>>20 + 1 {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeQuickBooksBackupHistory(buf.Bytes()); err == nil {
		t.Fatal("history beyond the expanded limit was decoded")
	}
	if _, err := decodeQuickBooksBackupHistory([]byte("not gzip")); err == nil {
		t.Fatal("corrupt history was decoded")
	}
}
