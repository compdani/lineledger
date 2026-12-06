package backup

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const restoreJournalPrefix = "restore-files-"

type fileJournal struct {
	f *os.File
}

type journalEntry struct {
	Company string `json:"company"`
	Key     string `json:"key"`
}

func bundleDir(app core.App) string {
	return filepath.Join(app.DataDir(), "tenant-bundles")
}

func (j *fileJournal) add(app core.App, company, key string) error {
	if j.f == nil {
		dir := bundleDir(app)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, restoreJournalPrefix)
		if err != nil {
			return err
		}
		j.f = f
	}
	if err := json.NewEncoder(j.f).Encode(journalEntry{company, key}); err != nil {
		return err
	}
	return j.f.Sync()
}

func (j *fileJournal) finish(app core.App) error {
	if j.f == nil {
		return nil
	}
	return errors.Join(j.f.Close(), cleanJournal(app, j.f.Name()))
}

// The importer syncs each key to the private journal before uploading it. If
// the process dies between upload and commit, the reaper sees an absent
// company and deletes the files. A present company identifies a committed
// restore, so the reaper removes only the journal.
func cleanJournal(app core.App, name string) error {
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 512), 4096)
	company := ""
	var keys []string
	for scan.Scan() {
		var e journalEntry
		if err := json.Unmarshal(scan.Bytes(), &e); err != nil {
			// A final partial write means this key was never published.
			break
		}
		if !validID(e.Company) || !safeEntry(e.Key) || len(strings.Split(e.Key, "/")) != 3 ||
			company != "" && company != e.Company || len(keys) >= maxEntries {
			return errors.New("invalid restore cleanup journal")
		}
		company = e.Company
		keys = append(keys, e.Key)
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if len(keys) != 0 {
		_, err := app.FindRecordById("companies", company)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) {
			fs, err := app.NewFilesystem()
			if err != nil {
				return err
			}
			defer fs.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			fs.SetContext(ctx)
			for _, key := range keys {
				if err := fs.Delete(key); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
	}
	return os.Remove(name)
}

// Recover journals and archives whose requests were interrupted before their
// database publication. The worker and staging deadlines are shorter than the
// grace interval. Published bundles retain their normal expiration time.
func reapInterrupted(app core.App, now time.Time) error {
	dir := bundleDir(app)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.ModTime().After(now.Add(-time.Hour)) {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		switch {
		case strings.HasPrefix(entry.Name(), restoreJournalPrefix):
			if err := cleanJournal(app, name); err != nil {
				return err
			}
		case strings.HasPrefix(entry.Name(), "bundle-"):
			var n int
			if err := app.DB().Select("count(*)").From(Collection).Where(dbx.HashExp{"archive": entry.Name()}).Row(&n); err != nil {
				return err
			}
			if n == 0 {
				if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
	}
	return nil
}
