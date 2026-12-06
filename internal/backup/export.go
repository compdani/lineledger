package backup

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
)

type bundleWriter struct {
	zip    *zip.Writer
	hashes map[string]string
	total  int64
}

type entryWriter struct {
	writer io.Writer
	size   int64
	limit  int64
}

func (w *entryWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.limit-w.size {
		return 0, errors.New("bundle entry or total size exceeds the export limit")
	}
	n, err := w.writer.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *bundleWriter) entry(name string, copyContent func(io.Writer) error) error {
	if !safeEntry(name) || w.hashes[name] != "" || len(w.hashes)+2 >= maxEntries {
		return errors.New("invalid, duplicate, or excess export entries")
	}
	entry, err := w.zip.CreateHeader(&zip.FileHeader{Name: name, Method: entryMethod(name)})
	if err != nil {
		return err
	}
	h := sha256.New()
	dst := &entryWriter{writer: io.MultiWriter(entry, h), limit: min(maxEntryBytes, maxTotalBytes-w.total)}
	if err := copyContent(dst); err != nil {
		return err
	}
	w.total += dst.size
	w.hashes[name] = hex.EncodeToString(h.Sum(nil))
	return nil
}

// Rows compress well. Attachments are stored, so a repetitive file cannot trip
// the importer's compression ratio limit.
func entryMethod(name string) uint16 {
	if strings.HasPrefix(name, "files/") {
		return zip.Store
	}
	return zip.Deflate
}

type exportBlob struct {
	entry string
	key   string
}

func blobPath(t, id, field, filename string) string {
	return strings.Join([]string{"files", t, id, field, filename}, "/")
}

func fileKey(t table, id, filename string) string {
	return strings.Join([]string{t.id, id, filename}, "/")
}

// Export writes one consistent SQLite WAL read snapshot. PocketBase file keys
// for the included fields are immutable. If a concurrent deletion removes a
// referenced file before it can be read, the attempt fails and can be retried.
func Export(ctx context.Context, app core.App, companyID string, destination io.Writer) error {
	if !validID(companyID) {
		return errors.New("invalid company ID")
	}
	tables, err := registry(app)
	if err != nil {
		return err
	}
	key, err := signingKey(app.DataDir())
	if err != nil {
		return err
	}
	sealed, err := newSealedFields(app)
	if err != nil {
		return err
	}
	db, ok := app.ConcurrentDB().(interface{ DB() *sql.DB })
	if !ok {
		return errors.New("export requires a standalone SQLite read connection")
	}
	tx, err := db.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT name FROM companies WHERE id = ? AND active = 1 AND deleted_at = ''", companyID).Scan(&name); err != nil {
		return fmt.Errorf("load company for backup: %w", err)
	}
	users := map[string]bool{}
	output := &entryWriter{writer: destination, limit: maxArchiveBytes}
	w := bundleWriter{zip: zip.NewWriter(output), hashes: map[string]string{}}
	storage, err := app.NewFilesystem()
	if err != nil {
		return err
	}
	defer storage.Close()
	storage.SetContext(ctx)
	for _, tableName := range slices.Sorted(maps.Keys(tables)) {
		tbl := tables[tableName]
		if err := checkExportRelations(ctx, tx, tables, tbl, companyID); err != nil {
			return err
		}
		if err := exportTable(ctx, tx, tbl, companyID, &w, storage, users, sealed); err != nil {
			return fmt.Errorf("export %s: %w", tableName, err)
		}
	}
	if err := w.entry("users.jsonl", func(dst io.Writer) error {
		for _, id := range slices.Sorted(maps.Keys(users)) {
			u := bundleUser{ID: id}
			err := tx.QueryRowContext(ctx, "SELECT email, name FROM users WHERE id = ?", id).Scan(&u.Email, &u.Name)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err := writeLine(dst, u); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	raw, err := json.Marshal(manifest{format, schemaVersion, companyID, name, w.hashes})
	if err != nil {
		return err
	}
	for _, entry := range []struct {
		name string
		data []byte
	}{{"manifest.json", raw}, {"signature.ed25519", ed25519.Sign(key, raw)}} {
		dst, err := w.zip.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err := dst.Write(entry.data); err != nil {
			return err
		}
	}
	return w.zip.Close()
}

func exportTable(ctx context.Context, tx *sql.Tx, t table, companyID string, w *bundleWriter, storage *filesystem.System, users map[string]bool, sealed *sealedFields) error {
	columns := make([]string, len(t.columns))
	for i, f := range t.columns {
		columns[i] = quote(f.name)
	}
	order := "id"
	if t.name == "ll_audit_rows" {
		order = "sequence"
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(columns, ",")+" FROM "+quote(t.name)+" WHERE "+t.scope()+" ORDER BY "+order, companyID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var blobs []exportBlob
	err = w.entry(dataPath(t.name), func(dst io.Writer) error {
		values, ptrs := make([]any, len(columns)), make([]any, len(columns))
		for i := range ptrs {
			ptrs[i] = &values[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			r := row{}
			for i, f := range t.columns {
				value, err := exportValue(f, values[i], users)
				if err != nil {
					return fmt.Errorf("%s: %w", f.name, err)
				}
				r[f.name] = value
			}
			if err := sealed.seal(t.name, companyID, r); err != nil {
				return err
			}
			if t.name == "ll_audit_rows" {
				if r["actor_collection"] == "users" {
					id := asString(r["actor_id"])
					if validID(id) {
						users[id] = true
					}
				} else if r["actor_id"] != "" {
					// Integration principal identifiers are installation-local.
					r["actor_id"] = ""
				}
				switch r["resource_type"] {
				case "api_key", "oauth_client", "mcp_write_proposal":
					r["resource_id"] = ""
				}
			}
			for _, f := range t.columns {
				if filename := asString(r[f.name]); f.kind == "file" && filename != "" {
					if !safeSegment(filename) || len(blobs)+len(w.hashes)+3 >= maxEntries {
						return errors.New("unsafe or excess stored files")
					}
					id := asString(r["id"])
					blobs = append(blobs, exportBlob{blobPath(t.name, id, f.name, filename), fileKey(t, id, filename)})
				}
			}
			if err := writeLine(dst, r); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, blob := range blobs {
		if err := w.entry(blob.entry, func(dst io.Writer) error {
			src, err := storage.GetReader(blob.key)
			if err != nil {
				return errors.New("a file referenced by the backup snapshot could not be opened")
			}
			defer src.Close()
			_, err = io.Copy(dst, contextReader{ctx, src})
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func exportValue(f column, value any, users map[string]bool) (any, error) {
	switch f.kind {
	case "bool":
		return value == int64(1) || value == true, nil
	case "number":
		if value == nil {
			return 0, nil
		}
		return value, nil
	case "json":
		var parsed any
		if raw := asString(value); raw != "" {
			if err := decodeJSON([]byte(raw), &parsed); err != nil {
				return nil, err
			}
		}
		sanitizeJSON(parsed)
		return parsed, nil
	}
	s := asString(value)
	if f.kind == "r/users/1" && validID(s) {
		users[s] = true
	}
	return s, nil
}

func writeLine(w io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw)+1 >= maxLineBytes {
		return errors.New("backup row exceeds the JSONL line size limit")
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}

func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	default:
		return ""
	}
}

func secretJSONKey(key string) bool {
	switch strings.ToLower(strings.ReplaceAll(key, "-", "_")) {
	case "password", "password_hash", "passwordhash", "totp_secret", "mfa_secret", "otp_secret", "secret", "client_secret",
		"token", "tokenkey", "token_key", "stripe_account_id", "stripe_payment_intent_id", "stripe_secret_key",
		"portal_token", "session", "session_id", "api_key", "api_key_hash", "access_token", "refresh_token", "tax_id_encrypted", "tax_id", "tax_number", "ssn", "bank_account_number", "routing_number":
		return true
	default:
		return false
	}
}

func sanitizeJSON(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if secretJSONKey(key) {
				delete(value, key)
			} else {
				sanitizeJSON(child)
			}
		}
	case []any:
		for _, item := range value {
			sanitizeJSON(item)
		}
	}
}

func checkExportRelations(ctx context.Context, tx *sql.Tx, tables map[string]table, t table, company string) error {
	for _, f := range t.columns {
		if !strings.HasPrefix(f.kind, "r/") || f.kind == "r/users/1" || f.name == "company" {
			continue
		}
		parent := tables[strings.Split(f.kind, "/")[1]]
		query := "SELECT EXISTS(SELECT 1 FROM " + quote(t.name) + " AS child WHERE (" + t.scope() + ") AND child." + quote(f.name) +
			" != '' AND NOT EXISTS(SELECT 1 FROM " + quote(parent.name) + " WHERE id = child." + quote(f.name) + " AND (" + parent.scope() + ")))"
		var invalid bool
		if err := tx.QueryRowContext(ctx, query, company).Scan(&invalid); err != nil {
			return fmt.Errorf("verify export reference %s.%s: %w", t.name, f.name, err)
		}
		if invalid {
			return fmt.Errorf("cannot export %s.%s because it references a missing or different company record", t.name, f.name)
		}
	}
	return nil
}
