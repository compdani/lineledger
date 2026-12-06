// Package backup implements versioned, signed LineLedger tenant bundles.
package backup

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/compdani/lineledger/internal/audit"
)

const (
	format        = "lineledger-pocketbase"
	schemaVersion = 1

	// MaxUploadBytes bounds the web upload, as in Laravel. An operator imports a
	// larger bundle with backup:import --sync.
	MaxUploadBytes   = 100 << 20
	maxLineBytes     = 1 << 20
	maxManifestBytes = 16 << 20
	maxRatio         = 200
)

// Variables so tests can reach each bound with a small bundle.
var (
	maxArchiveBytes int64 = 4 << 30
	maxEntryBytes   int64 = 2 << 30
	maxTotalBytes   int64 = 8 << 30
	maxEntries            = 50000
)

type manifest struct {
	Format  string            `json:"format"`
	Version int               `json:"schema_version"`
	Company string            `json:"company"`
	Name    string            `json:"name"`
	Hashes  map[string]string `json:"sha256"`
}

type row map[string]any

type archive struct {
	*zip.ReadCloser
	manifest manifest
	files    map[string]*zip.File
}

func decodeJSON(raw []byte, result any) error {
	if _, err := audit.CanonicalizeRawJSON(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	return dec.Decode(result)
}

func readArchive(ctx context.Context, filename string, trusted []ed25519.PublicKey, tables map[string]table) (*archive, error) {
	info, err := os.Stat(filename)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxArchiveBytes {
		return nil, errors.New("bundle exceeds the archive size limit")
	}
	reader, err := zip.OpenReader(filename)
	if err != nil {
		if reader != nil {
			_ = reader.Close()
		}
		return nil, errors.New("invalid ZIP or unsafe ZIP entry path")
	}
	a := &archive{ReadCloser: reader, files: map[string]*zip.File{}}
	if err := a.validate(ctx, trusted, tables); err != nil {
		_ = a.Close()
		return nil, err
	}
	return a, nil
}

func (a *archive) validate(ctx context.Context, trusted []ed25519.PublicKey, tables map[string]table) error {
	if len(a.File) > maxEntries {
		return errors.New("ZIP contains too many entries")
	}
	if a.isLaravelBundle(ctx) {
		return errors.New("unsupported bundle format. Laravel backups cannot be restored into PocketBase")
	}
	var total uint64
	for _, f := range a.File {
		if !safeEntry(f.Name) {
			return errors.New("unsafe ZIP entry path")
		}
		if !f.Mode().IsRegular() {
			return errors.New("ZIP contains a non-regular entry")
		}
		if a.files[f.Name] != nil {
			return errors.New("ZIP contains a duplicate entry name")
		}
		if f.UncompressedSize64 > uint64(maxEntryBytes) {
			return errors.New("ZIP entry exceeds the size limit")
		}
		total += f.UncompressedSize64
		if total > uint64(maxTotalBytes) {
			return errors.New("ZIP exceeds the total expanded size limit")
		}
		if f.UncompressedSize64 > 0 && (f.CompressedSize64 == 0 ||
			(f.CompressedSize64 <= uint64(maxEntryBytes) && f.UncompressedSize64 > maxRatio*f.CompressedSize64)) {
			return errors.New("ZIP entry exceeds the compression ratio limit")
		}
		a.files[f.Name] = f
	}
	index, err := a.smallFile("manifest.json", maxManifestBytes)
	if err != nil {
		return errors.New("missing PocketBase backup manifest. Laravel backups cannot be restored into PocketBase")
	}
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"schema_version"`
	}
	if err := json.Unmarshal(index, &header); err != nil {
		return errors.New("invalid backup manifest")
	}
	if header.Format != format {
		return errors.New("unsupported bundle format. Laravel backups cannot be restored into PocketBase")
	}
	if header.Version != schemaVersion {
		return errors.New("unsupported PocketBase backup schema version")
	}
	if err := decodeJSON(index, &a.manifest); err != nil || !validID(a.manifest.Company) || strings.TrimSpace(a.manifest.Name) == "" {
		return errors.New("invalid backup manifest")
	}
	sig, err := a.smallFile("signature.ed25519", ed25519.SignatureSize)
	if err != nil {
		return errors.New("missing or invalid backup signature")
	}
	valid := false
	for _, key := range trusted {
		valid = valid || ed25519.Verify(key, index, sig)
	}
	if !valid {
		return errors.New("backup signature does not match a trusted installation")
	}
	if len(a.manifest.Hashes) != len(a.files)-2 {
		return errors.New("backup manifest does not cover every entry")
	}
	for name, f := range a.files {
		if name == "manifest.json" || name == "signature.ed25519" {
			continue
		}
		if strings.HasPrefix(name, "data/") {
			tableName := strings.TrimSuffix(strings.TrimPrefix(name, "data/"), ".jsonl")
			if tables[tableName].name == "" || name != dataPath(tableName) {
				return errors.New("backup contains an unknown table")
			}
		} else if name != "users.jsonl" && !validBlobEntry(name, tables) {
			return errors.New("backup contains an unexpected entry")
		}
		h := sha256.New()
		if err := readEntry(ctx, f, h); err != nil {
			return fmt.Errorf("read ZIP entry: %w", err)
		}
		if hex.EncodeToString(h.Sum(nil)) != a.manifest.Hashes[name] {
			return errors.New("backup entry checksum does not match the manifest")
		}
	}
	for _, tbl := range tables {
		if err := a.rows(ctx, tbl, func(row) error { return nil }); err != nil {
			return err
		}
	}
	users := map[string]bool{}
	return a.lines(ctx, "users.jsonl", func(raw []byte) error {
		var user bundleUser
		if err := decodeJSON(raw, &user); err != nil || !validID(user.ID) || users[user.ID] {
			return errors.New("invalid referenced user in backup")
		}
		users[user.ID] = true
		return nil
	})
}

// Laravel's exporter creates explicit directory entries and a manifest
// with a numeric company ID. Identify that format before rejecting ZIP
// layouts which PocketBase never emits. This only reads a bounded member.
func (a *archive) isLaravelBundle(ctx context.Context) bool {
	for _, f := range a.File {
		if f.Name != "manifest.json" {
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > maxManifestBytes {
			return false
		}
		var raw bytes.Buffer
		if err := readEntry(ctx, f, &raw); err != nil {
			return false
		}
		var legacy struct {
			Format        string `json:"format"`
			SchemaVersion *int   `json:"schema_version"`
			AppVersion    string `json:"app_version"`
			Company       struct {
				ID int64 `json:"id"`
			} `json:"company"`
			Tables json.RawMessage `json:"tables"`
		}
		return json.Unmarshal(raw.Bytes(), &legacy) == nil && legacy.Format == "" &&
			legacy.SchemaVersion != nil && legacy.AppVersion != "" && legacy.Company.ID > 0 && len(legacy.Tables) > 0
	}
	return false
}

func validBlobEntry(name string, tables map[string]table) bool {
	parts := strings.Split(name, "/")
	if len(parts) != 5 || parts[0] != "files" || !validID(parts[2]) || !safeSegment(parts[4]) {
		return false
	}
	for _, field := range tables[parts[1]].columns {
		if field.name == parts[3] && field.kind == "file" {
			return true
		}
	}
	return false
}

func safeEntry(name string) bool {
	if !safeSegment(path.Base(name)) || strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return false
	}
	for _, segment := range strings.Split(name, "/") {
		if !safeSegment(segment) {
			return false
		}
	}
	return true
}

func safeSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\:\x00")
}

func validID(s string) bool {
	if len(s) != 15 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func dataPath(table string) string { return "data/" + table + ".jsonl" }

func (a *archive) smallFile(name string, maxSize uint64) ([]byte, error) {
	f := a.files[name]
	if f == nil || f.UncompressedSize64 > maxSize {
		return nil, fmt.Errorf("missing or oversized %s", name)
	}
	var dst bytes.Buffer
	err := readEntry(context.Background(), f, &dst)
	return dst.Bytes(), err
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func readEntry(ctx context.Context, f *zip.File, dst io.Writer) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	n, err := io.Copy(dst, io.LimitReader(contextReader{ctx, src}, int64(f.UncompressedSize64)+1))
	if err == nil && uint64(n) != f.UncompressedSize64 {
		return errors.New("incorrect ZIP entry size")
	}
	return err
}

func (a *archive) lines(ctx context.Context, name string, fn func([]byte) error) error {
	f := a.files[name]
	if f == nil {
		return fmt.Errorf("backup is missing %s", name)
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	scanner := bufio.NewScanner(contextReader{ctx, src})
	scanner.Buffer(make([]byte, 16<<10), maxLineBytes)
	for scanner.Scan() {
		if err := fn(scanner.Bytes()); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("could not read %s within the JSONL line limit: %w", name, err)
	}
	return nil
}

// Defaults for additive schema changes in signed V1 archives. Missing fields
// without a known historical value remain errors.
var legacyColumnDefaults = map[string]any{
	"assets.source_id":                                   json.Number("0"),
	"assets.source_type":                                 "",
	"bills.voided_at":                                    "",
	"bills.voided_by_user":                               "",
	"cheques.voided_at":                                  "",
	"cheques.voided_by_user":                             "",
	"companies.auto_apply_customer_credits":              false,
	"companies.require_two_factor":                       false,
	"companies.warn_duplicate_bill_no":                   true,
	"credit_memos.voided_at":                             "",
	"credit_memos.voided_by_user":                        "",
	"customer_receipts.voided_at":                        "",
	"customer_receipts.voided_by_user":                   "",
	"deposits.voided_at":                                 "",
	"deposits.voided_by_user":                            "",
	"employee_payroll_profiles.annual_salary_cents":      legacySalary,
	"employee_payroll_profiles.class":                    "",
	"employee_payroll_profiles.default_hours_per_period": "",
	"employee_payroll_profiles.hourly_rate_cents":        legacyHourlyRate,
	"employee_payroll_profiles.location":                 "",
	"employee_payroll_profiles.payroll_schedule":         "",
	"employee_payroll_profiles.termination_date":         "",
	"employee_payroll_profiles.wage_expense_account":     "",
	"employee_time_off_policies.effective_date":          "",
	"invoices.voided_at":                                 "",
	"invoices.voided_by_user":                            "",
	"journal_entry_template_lines.tax_code":              "",
	"ll_audit_rows.actor_ip":                             "",
	"ll_audit_rows.actor_user_agent":                     "",
	"ll_audit_rows.api_key_id":                           "",
	"memorized_report_groups.sort_order":                 json.Number("0"),
	"memorized_reports.sort_order":                       json.Number("0"),
	"pay_run_items.class":                                "",
	"pay_run_items.location":                             "",
	"pay_run_items.pay_basis":                            "",
	"pay_run_items.wage_expense_account":                 "",
	"pay_runs.voided_by_user":                            "",
	"payroll_cheques.posted_by_user":                     "",
	"payroll_cheques.voided_by_user":                     "",
	"report_email_schedules.last_sent_at":                "",
	"stock_adjustments.voided_by_user":                   "",
	"stock_movements.journal_entry":                      "",
	"stock_movements.notes":                              "",
	"stock_movements.source_line_id":                     "",
	"tax_return_payments.posted_by_user":                 "",
	"tax_return_payments.voided_by_user":                 "",
	"tax_returns.voided_by_user":                         "",
	"transfers.voided_at":                                "",
	"transfers.voided_by_user":                           "",
}

func legacySalary(values row) any {
	if values["pay_type"] == "salary" {
		return values["rate_cents"]
	}
	return json.Number("0")
}

func legacyHourlyRate(values row) any {
	if values["pay_type"] == "hourly" || values["pay_type"] == "commission" {
		return values["rate_cents"]
	}
	return json.Number("0")
}

func (a *archive) rows(ctx context.Context, t table, fn func(row) error) error {
	// Archives from before the milestones migration have no payment requests.
	if t.name == "invoice_payment_requests" && a.files[dataPath(t.name)] == nil {
		return nil
	}
	return a.lines(ctx, dataPath(t.name), func(raw []byte) error {
		var values row
		if err := decodeJSON(raw, &values); err != nil || values == nil {
			return fmt.Errorf("invalid row JSON in %s", t.name)
		}
		for _, col := range t.columns {
			value, ok := values[col.name]
			if !ok {
				value, ok = legacyColumnDefaults[t.name+"."+col.name]
				if derive, derived := value.(func(row) any); derived {
					value = derive(values)
				}
				if ok {
					values[col.name] = value
				}
			}
			if !ok || !validValue(col, value) {
				return fmt.Errorf("invalid or missing column %s.%s", t.name, col.name)
			}
		}
		if len(values) != len(t.columns) {
			return fmt.Errorf("backup contains an unknown column in %s", t.name)
		}
		return fn(values)
	})
}

func validValue(col column, v any) bool {
	switch col.kind {
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "json":
		return true
	default:
		s, ok := v.(string)
		return ok && (col.name != "id" || validID(s))
	}
}

func signingKey(dir string) (ed25519.PrivateKey, error) {
	name := filepath.Join(dir, "tenant-backup-signing.key")
	seed, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		tmp, err := os.CreateTemp(dir, ".tenant-backup-signing-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		_, key, err := ed25519.GenerateKey(nil)
		if err == nil {
			_, err = tmp.Write(key.Seed())
		}
		if err == nil {
			err = tmp.Sync()
		}
		closeErr := tmp.Close()
		if err = errors.Join(err, closeErr); err != nil {
			return nil, err
		}
		if err := os.Link(tmp.Name(), name); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		return signingKey(dir)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid tenant backup signing key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func TrustedKeys(dir string, extra string) ([]ed25519.PublicKey, error) {
	key, err := signingKey(dir)
	if err != nil {
		return nil, err
	}
	keys := []ed25519.PublicKey{key.Public().(ed25519.PublicKey)}
	for _, encoded := range strings.Fields(extra) {
		raw, err := hex.DecodeString(encoded)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, errors.New("trusted backup keys must be hex Ed25519 public keys")
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	return keys, nil
}

type bundleUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}
