package ledger

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

// The full transaction history does not fit the job record next to the
// inspection report, so it is staged as a private gzip file in the uploads
// collection under the backup step. Files under that step are not listed or
// downloadable, and the file goes with the inspection: dismissal, a new
// upload, and the 24-hour prune all delete it.
const (
	quickBooksBackupHistoryVersion     = 1
	quickBooksBackupHistoryFilename    = "transaction-history.json.gz"
	quickBooksBackupHistoryMaxBytes    = 16 << 20
	quickBooksBackupHistoryMaxExpanded = 256 << 20
)

// quickBooksBackupHistorySummary is the part of the staged history that the
// Setup report shows.
type quickBooksBackupHistorySummary struct {
	Transactions int `json:"transactions"`
	Lines        int `json:"lines"`
	Unreadable   int `json:"unreadable"`
	// The balances of the A/R and A/P accounts after every transaction,
	// when the backup has such accounts.
	ReceivablesCents *int64 `json:"receivables_cents,omitempty"`
	PayablesCents    *int64 `json:"payables_cents,omitempty"`
}

// quickBooksBackupHistoryRef binds the job to its staged file.
type quickBooksBackupHistoryRef struct {
	UploadID string `json:"upload_id"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size_bytes"`
}

type quickBooksBackupHistory struct {
	Version      int                                `json:"version"`
	SourceSHA256 string                             `json:"source_sha256"`
	Decoder      string                             `json:"decoder"`
	Transactions []backup.MAUITransaction           `json:"transactions"`
	Unreadable   []backup.MAUIUnreadableTransaction `json:"unreadable,omitempty"`
	// Open is the backup's full open item model. It is absent when the
	// model could not be built.
	Open *quickBooksBackupOpenItems `json:"open,omitempty"`
}

// quickBooksBackupOpenItems lists every open document and unapplied credit
// per side, as the backup snapshot models them.
type quickBooksBackupOpenItems struct {
	Receivables quickBooksBackupOpenSide `json:"receivables"`
	Payables    quickBooksBackupOpenSide `json:"payables"`
}

type quickBooksBackupOpenSide struct {
	Documents []backup.MAUIOpenRow `json:"documents,omitempty"`
	Unapplied []backup.MAUIOpenRow `json:"unapplied,omitempty"`
	// Control is the balance of every posting to the side's control
	// accounts, owed to the company for A/R and owed by it for A/P. Parties
	// splits it by name; Unassigned is what was posted without a name. The
	// open item model can miss postings, so these are the totals to match.
	Control    int64                          `json:"control_cents"`
	Parties    []quickBooksBackupPartyBalance `json:"parties,omitempty"`
	Unassigned int64                          `json:"unassigned_cents"`
}

type quickBooksBackupPartyBalance struct {
	Party uint16 `json:"party"`
	Name  string `json:"name,omitempty"`
	Cents int64  `json:"cents"`
}

// quickBooksBackupControlSides maps each A/R account to side 0 and each A/P
// account to side 1.
func quickBooksBackupControlSides(accounts []backup.MAUIAccount) map[uint16]int {
	sides := make(map[uint16]int)
	for _, account := range accounts {
		if account.ID == 0 || account.ID > 0xffff {
			continue
		}
		switch account.NativeType() {
		case "AR":
			sides[uint16(account.ID)] = 0
		case "AP":
			sides[uint16(account.ID)] = 1
		}
	}
	return sides
}

// quickBooksBackupControlCents is a posting's effect on its side's balance:
// A/R debits and A/P credits increase it.
func quickBooksBackupControlCents(side int, cents int64) int64 {
	if side == 1 {
		return -cents
	}
	return cents
}

func stageableQuickBooksBackupOpenItems(balances *backup.MAUIOpenBalances, history *backup.MAUITransactionHistory) *quickBooksBackupOpenItems {
	if balances == nil || balances.Limited || history == nil {
		return nil
	}
	open := &quickBooksBackupOpenItems{}
	targets := [2]*quickBooksBackupOpenSide{&open.Receivables, &open.Payables}
	for i, side := range []*backup.MAUIOpenSide{balances.Receivables, balances.Payables} {
		if side != nil {
			targets[i].Documents, targets[i].Unapplied = side.AllDocuments, side.AllUnapplied
		}
	}
	sides := quickBooksBackupControlSides(history.Accounts)
	parties := [2]map[uint16]int64{{}, {}}
	for _, txn := range history.Transactions {
		for _, line := range txn.Lines {
			side, ok := sides[line.AccountID]
			if !ok {
				continue
			}
			cents := quickBooksBackupControlCents(side, line.Cents)
			targets[side].Control += cents
			if line.ContactID == 0 {
				targets[side].Unassigned += cents
			} else {
				parties[side][line.ContactID] += cents
			}
		}
	}
	for side, balances := range parties {
		for _, party := range slices.Sorted(maps.Keys(balances)) {
			targets[side].Parties = append(targets[side].Parties, quickBooksBackupPartyBalance{
				Party: party, Name: history.Contacts[uint32(party)].Name, Cents: balances[party],
			})
		}
	}
	return open
}

var errQuickBooksBackupHistoryUnavailable = fmt.Errorf("%w: the backup's transaction history is no longer staged; upload the backup again", ErrInvalidCommand)

func summarizeQuickBooksBackupHistory(history *backup.MAUITransactionHistory) quickBooksBackupHistorySummary {
	summary := quickBooksBackupHistorySummary{Transactions: len(history.Transactions), Unreadable: len(history.Unreadable)}
	sides := quickBooksBackupControlSides(history.Accounts)
	var control [2]int64
	var present [2]bool
	for _, side := range sides {
		present[side] = true
	}
	for _, txn := range history.Transactions {
		summary.Lines += len(txn.Lines)
		for _, line := range txn.Lines {
			if side, ok := sides[line.AccountID]; ok {
				control[side] += quickBooksBackupControlCents(side, line.Cents)
			}
		}
	}
	if present[0] {
		summary.ReceivablesCents = &control[0]
	}
	if present[1] {
		summary.PayablesCents = &control[1]
	}
	return summary
}

func encodeQuickBooksBackupHistory(history *backup.MAUITransactionHistory, open *quickBooksBackupOpenItems, sourceSHA256 string) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(zw).Encode(quickBooksBackupHistory{
		Version: quickBooksBackupHistoryVersion, SourceSHA256: sourceSHA256, Decoder: quickBooksBackupDecoder,
		Transactions: history.Transactions, Unreadable: history.Unreadable, Open: open,
	}); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// stageQuickBooksBackupHistory saves the encoded history for the job's run.
// Call it in the transaction that saves the report.
func stageQuickBooksBackupHistory(tx core.App, job *core.Record, data []byte) (*quickBooksBackupHistoryRef, error) {
	col, err := tx.FindCollectionByNameOrId(CollectionQuickBooksUploads)
	if err != nil {
		return nil, err
	}
	file, err := filesystem.NewFileFromBytes(data, quickBooksBackupHistoryFilename)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	rec := core.NewRecord(col)
	rec.Set("company", job.GetString("company"))
	rec.Set("run", job.GetString("run"))
	rec.Set("step", QuickBooksBackupStep)
	rec.Set("filename", quickBooksBackupHistoryFilename)
	rec.Set("sha256", hex.EncodeToString(sum[:]))
	rec.Set("size_bytes", len(data))
	rec.Set("file", file)
	if err := tx.Save(rec); err != nil {
		return nil, err
	}
	return &quickBooksBackupHistoryRef{UploadID: rec.Id, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}, nil
}

// loadQuickBooksBackupHistory reads the staged history of a completed
// inspection and checks it against the job and the source backup.
func loadQuickBooksBackupHistory(ctx context.Context, app core.App, job *core.Record) (*quickBooksBackupHistory, error) {
	var stage quickBooksBackupStage
	if err := job.UnmarshalJSONField("result", &stage); err != nil {
		return nil, err
	}
	ref := stage.HistoryFile
	if ref == nil {
		return nil, errQuickBooksBackupHistoryUnavailable
	}
	upload, err := findQuickBooksBackupUpload(app, job, ref.UploadID)
	if err != nil {
		return nil, err
	}
	if upload == nil || upload.GetString("sha256") != ref.SHA256 || int64(upload.GetInt("size_bytes")) != ref.Size ||
		ref.Size < 1 || ref.Size > quickBooksBackupHistoryMaxBytes {
		return nil, errQuickBooksBackupHistoryUnavailable
	}
	fsys, err := app.NewFilesystem()
	if err != nil {
		return nil, err
	}
	defer fsys.Close()
	fsys.SetContext(ctx)
	reader, err := fsys.GetReader(upload.BaseFilesPath() + "/" + upload.GetString("file"))
	if err != nil {
		return nil, errQuickBooksBackupHistoryUnavailable
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, ref.Size+1))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); int64(len(data)) != ref.Size || hex.EncodeToString(sum[:]) != ref.SHA256 {
		return nil, errQuickBooksBackupHistoryUnavailable
	}
	history, err := decodeQuickBooksBackupHistory(data)
	if err != nil || history.SourceSHA256 != stage.SourceSHA256 {
		return nil, errQuickBooksBackupHistoryUnavailable
	}
	return history, nil
}

func decodeQuickBooksBackupHistory(data []byte) (*quickBooksBackupHistory, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	limited := &io.LimitedReader{R: zr, N: quickBooksBackupHistoryMaxExpanded + 1}
	var history quickBooksBackupHistory
	if err := json.NewDecoder(limited).Decode(&history); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, errors.New("staged history exceeds its expanded limit")
	}
	if history.Version != quickBooksBackupHistoryVersion {
		return nil, errors.New("unsupported staged history version")
	}
	return &history, nil
}

// deleteQuickBooksBackupHistory removes the staged file named in the job's
// result. A missing or unreadable result leaves nothing to remove.
func deleteQuickBooksBackupHistory(tx core.App, job *core.Record) error {
	var stage struct {
		HistoryFile *quickBooksBackupHistoryRef `json:"history_file"`
	}
	if err := job.UnmarshalJSONField("result", &stage); err != nil || stage.HistoryFile == nil {
		return nil
	}
	upload, err := findQuickBooksBackupUpload(tx, job, stage.HistoryFile.UploadID)
	if err != nil || upload == nil {
		return err
	}
	return tx.Delete(upload)
}
