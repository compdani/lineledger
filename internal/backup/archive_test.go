package backup

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/audit"
)

type testEntry struct {
	name   string
	method uint16
	mode   os.FileMode
	write  func(io.Writer) error
}

func rawEntry(name string, contents []byte) testEntry {
	return testEntry{name: name, write: func(w io.Writer) error {
		_, err := w.Write(contents)
		return err
	}}
}

func readPackage(t *testing.T, file string) (manifest, []testEntry) {
	t.Helper()
	z, err := zip.OpenReader(file)
	check(t, err)
	defer z.Close()
	var index manifest
	entries := make([]testEntry, 0, len(z.File)-2)
	for _, f := range z.File {
		var b bytes.Buffer
		check(t, readEntry(t.Context(), f, &b))
		switch f.Name {
		case "manifest.json":
			check(t, json.Unmarshal(b.Bytes(), &index))
		case "signature.ed25519":
		default:
			entries = append(entries, rawEntry(f.Name, b.Bytes()))
		}
	}
	return index, entries
}

func repackage(t *testing.T, index manifest, entries []testEntry, signer ed25519.PrivateKey, tweak func(*manifest), badSignature bool) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "modified.zip"))
	check(t, err)
	defer f.Close()
	z := zip.NewWriter(f)
	index.Hashes = make(map[string]string, len(entries))
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: entry.method}
		header.SetMode(entry.mode | 0600)
		dst, err := z.CreateHeader(header)
		check(t, err)
		h := sha256.New()
		check(t, entry.write(io.MultiWriter(dst, h)))
		index.Hashes[entry.name] = hex.EncodeToString(h.Sum(nil))
	}
	if tweak != nil {
		tweak(&index)
	}
	raw, err := json.Marshal(index)
	check(t, err)
	signature := ed25519.Sign(signer, raw)
	if badSignature {
		signature[0] ^= 1
	}
	for _, e := range []testEntry{rawEntry("manifest.json", raw), rawEntry("signature.ed25519", signature)} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store})
		check(t, err)
		check(t, e.write(w))
	}
	check(t, z.Close())
	check(t, f.Close())
	return f.Name()
}

func alterTable(t *testing.T, entries []testEntry, table string, modify func(int, row)) []testEntry {
	t.Helper()
	result := append([]testEntry(nil), entries...)
	for i, entry := range result {
		if entry.name != dataPath(table) {
			continue
		}
		var in, out bytes.Buffer
		check(t, entry.write(&in))
		for j, line := range bytes.Split(bytes.TrimSuffix(in.Bytes(), []byte("\n")), []byte("\n")) {
			var r row
			check(t, decodeJSON(line, &r))
			modify(j, r)
			b, err := json.Marshal(r)
			check(t, err)
			out.Write(b)
			out.WriteByte('\n')
		}
		result[i] = rawEntry(entry.name, out.Bytes())
		return result
	}
	t.Fatal("missing table " + table)
	return nil
}

func compressedEntry(name string, size int, repeatedBlock []byte) testEntry {
	return testEntry{name: name, method: zip.Deflate, write: func(dst io.Writer) error {
		for left := size; left > 0; left -= len(repeatedBlock) {
			if _, err := dst.Write(repeatedBlock[:min(left, len(repeatedBlock))]); err != nil {
				return err
			}
		}
		return nil
	}}
}

func TestBackupZIPRejectsEachInvalidInput(t *testing.T) {
	f := richCompany(t)
	bundle, keys := writeExport(t, f.app, f.company.Id)
	idx, entries := readPackage(t, bundle)
	signer, err := signingKey(f.app.DataDir())
	check(t, err)
	_, err = PreviewBundle(t.Context(), f.app, bundle, keys)
	check(t, err)
	// Small bounds keep the oversized bundles small.
	entryLimit, totalLimit, countLimit := maxEntryBytes, maxTotalBytes, maxEntries
	t.Cleanup(func() { maxEntryBytes, maxTotalBytes, maxEntries = entryLimit, totalLimit, countLimit })
	maxEntryBytes, maxTotalBytes, maxEntries = 64<<20, 256<<20, 10000
	// The random block repeats within DEFLATE's history. Compression is
	// moderate enough to trigger only the intended byte-count bounds.
	pattern := make([]byte, 1024)
	generator := rand.NewChaCha8([32]byte{37})
	_, _ = generator.Read(pattern)
	block := bytes.Repeat(pattern, 8)
	// Introduce a changing 1 KiB region per 8 KiB block so the long stream's
	// compression ratio stays far below the separate ratio guard.
	moderate := func(name string, size int) testEntry {
		return testEntry{name: name, method: zip.Deflate, write: func(dst io.Writer) error {
			local := append([]byte(nil), block...)
			rng := rand.NewChaCha8([32]byte{9})
			for left := size; left > 0; left -= len(local) {
				_, _ = rng.Read(local[:1024])
				if _, err := dst.Write(local[:min(left, len(local))]); err != nil {
					return err
				}
			}
			return nil
		}}
	}
	path := func(n int) string { return fmt.Sprintf("files/companies/%s/logo/file%d", idx.Company, n) }
	use := func(more ...testEntry) []testEntry { return append(append([]testEntry(nil), entries...), more...) }

	for _, tc := range []struct {
		name    string
		want    string
		content func() []testEntry
		tweak   func(*manifest)
		badSig  bool
	}{
		{name: "path_traversal", want: "unsafe ZIP entry path", content: func() []testEntry { return use(rawEntry("data/../evil", nil)) }},
		{name: "absolute_path", want: "unsafe ZIP entry path", content: func() []testEntry { return use(rawEntry("/absolute", nil)) }},
		{name: "windows_path", want: "unsafe ZIP entry path", content: func() []testEntry { return use(rawEntry("C:\\absolute", nil)) }},
		{name: "symlink", want: "non-regular", content: func() []testEntry {
			e := rawEntry(path(1), []byte("target"))
			e.mode = os.ModeSymlink
			return use(e)
		}},
		{name: "duplicates", want: "duplicate entry name", content: func() []testEntry { return use(entries[0]) }},
		{name: "entry_bytes", want: "entry exceeds the size", content: func() []testEntry { return use(moderate(path(1), int(maxEntryBytes)+1)) }},
		{name: "total_bytes", want: "total expanded size", content: func() []testEntry {
			return use(moderate(path(1), int(maxEntryBytes)), moderate(path(2), int(maxEntryBytes)), moderate(path(3), int(maxEntryBytes)), moderate(path(4), int(maxEntryBytes)))
		}},
		{name: "ratio", want: "compression ratio", content: func() []testEntry {
			return use(compressedEntry(path(1), 1<<20, make([]byte, 1024)))
		}},
		{name: "count", want: "too many entries", content: func() []testEntry {
			more := make([]testEntry, maxEntries-len(entries)-1)
			for i := range more {
				more[i] = rawEntry(path(i), nil)
			}
			return use(more...)
		}},
		{name: "unknown_table", want: "unknown table", content: func() []testEntry { return use(rawEntry("data/stolen_records.jsonl", nil)) }},
		{name: "unknown_column", want: "unknown column", content: func() []testEntry {
			return alterTable(t, entries, "companies", func(_ int, r row) { r["site_admin"] = true })
		}},
		{name: "oversize_line", want: "JSONL line limit", content: func() []testEntry {
			return alterTable(t, entries, "companies", func(_ int, r row) { r["name"] = strings.Repeat("x", maxLineBytes) })
		}},
		{name: "checksum", want: "checksum does not match", tweak: func(m *manifest) {
			m.Hashes[dataPath("companies")] = strings.Repeat("0", 64)
		}},
		{name: "signature", want: "signature does not match", badSig: true},
		{name: "schema_version", want: "unsupported PocketBase backup schema version", tweak: func(m *manifest) { m.Version++ }},
		{name: "laravel_format", want: "Laravel backups cannot be restored", tweak: func(m *manifest) { m.Format = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := entries
			if tc.content != nil {
				content = tc.content()
			}
			file := repackage(t, idx, content, signer, tc.tweak, tc.badSig)
			_, err := PreviewBundle(t.Context(), f.app, file, keys)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q refusal, got %v", tc.want, err)
			}
		})
	}
}

func TestBackupRefusesLaravelLayoutBeforeImport(t *testing.T) {
	app := backupApp(t)
	keys, err := TrustedKeys(app.DataDir(), "")
	check(t, err)
	file, err := os.Create(filepath.Join(t.TempDir(), "laravel.zip"))
	check(t, err)
	defer file.Close()
	z := zip.NewWriter(file)
	for _, name := range []string{"data/", "files/"} {
		_, err := z.Create(name)
		check(t, err)
	}
	entries := []testEntry{
		rawEntry("manifest.json", []byte(`{"app_version":"1.0.0","schema_version":1,"company":{"id":1,"name":"Laravel Company","slug":"laravel-company"},"tables":{"companies":{"rows":1}}}`)),
		rawEntry("data/companies.jsonl", []byte("{\"id\":1}\n")),
		rawEntry("users.json", []byte("[]")),
	}
	for _, entry := range entries {
		dst, err := z.Create(entry.name)
		check(t, err)
		check(t, entry.write(dst))
	}
	check(t, z.Close())
	check(t, file.Close())
	_, err = PreviewBundle(t.Context(), app, file.Name(), keys)
	if err == nil || !strings.Contains(err.Error(), "Laravel backups cannot be restored") {
		t.Fatalf("Laravel ZIP was not identified: %v", err)
	}
}

func TestBackupRestoreRejectsForgedAndInvalidRows(t *testing.T) {
	f := richCompany(t)
	bundle, keys := writeExport(t, f.app, f.company.Id)
	idx, entries := readPackage(t, bundle)
	signer, err := signingKey(f.app.DataDir())
	check(t, err)
	before := entireState(t, f.app)
	for _, tc := range []struct {
		name, table, want string
		modify            func(int, row)
	}{
		{"company_identity", "contacts", "claims a different company", func(_ int, r row) { r["company"] = f.other.Id }},
		{"relation_scope", "invoice_lines", "unresolved accounts reference", func(_ int, r row) { r["account"] = f.other.Id }},
		{"journal_balance", "journal_lines", "ledger integrity check", func(i int, r row) {
			if i == 0 {
				r["debit_cents"] = 11
			}
		}},
		{"control_reconciliation", "invoices", "do not reconcile", func(_ int, r row) { r["total_cents"] = 12 }},
		{"settlement_reconciliation", "receipt_applications", "settlement does not reconcile", func(_ int, r row) { r["amount_cents"] = 123 }},
		{"inventory_reconciliation", "stock_movements", "inventory control account", func(_ int, r row) { r["value_cents"] = 123 }},
		{"credential_json", "companies", "credential field", func(_ int, r row) {
			r["settings"].(map[string]any)["password_hash"] = "injected"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := repackage(t, idx, alterTable(t, entries, tc.table, tc.modify), signer, nil, false)
			_, err := Restore(t.Context(), f.app, file, keys, f.owner.Id)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q refusal, got %v", tc.want, err)
			}
			if after := entireState(t, f.app); !reflect.DeepEqual(before, after) {
				t.Fatalf("failed restore left state behind: %v", after)
			}
		})
	}
}

func TestBackupRejectsTamperedMembershipGrant(t *testing.T) {
	f := richCompany(t)
	bundle, keys := writeExport(t, f.app, f.company.Id)
	idx, entries := readPackage(t, bundle)
	signer, err := signingKey(f.app.DataDir())
	check(t, err)
	tampered := alterTable(t, entries, "company_members", func(_ int, r row) {
		if r["role"] == "accountant" {
			r["role"] = "owner"
		}
	})
	bad := repackage(t, idx, tampered, signer, nil, true)
	before := entireState(t, f.app)
	if _, err := Restore(t.Context(), f.app, bad, keys, f.owner.Id); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("tampered access grant was not refused: %v", err)
	}
	if after := entireState(t, f.app); !reflect.DeepEqual(before, after) {
		t.Fatal("tampered access grant left state behind")
	}
}

func TestBackupStageInvalidUploadLeavesNoOperation(t *testing.T) {
	f := richCompany(t)
	ops := NewOperations(f.app, testPolicy, "")
	_, err := ops.Stage(t.Context(), f.app, strings.NewReader("invalid ZIP"), f.owner.Id)
	if err == nil {
		t.Fatal("accepted invalid upload")
	}
	if names, err := os.ReadDir(ops.dir()); err != nil && !errors.Is(err, os.ErrNotExist) || len(names) != 0 {
		t.Fatalf("invalid upload left a stored file: %v %v", names, err)
	}
	rows, err := ops.Restores(f.app, f.owner.Id)
	if len(must(t, rows, err)) != 0 {
		t.Fatal("invalid upload left an operation")
	}
}

// A company larger than the web upload limit can still be backed up, and the
// operator command can restore it.
func TestBackupLargerThanTheWebUploadRoundTrips(t *testing.T) {
	f := richCompany(t)
	first, err := f.app.FindFirstRecordByFilter("attachments", "company = {:company}", map[string]any{"company": f.company.Id})
	check(t, err)
	content := make([]byte, 9<<20)
	rng := rand.NewChaCha8([32]byte{5})
	_, _ = rng.Read(content)
	copy(content, "%PDF-1.4\n")
	for range 12 {
		file, err := filesystem.NewFileFromBytes(content, "large.pdf")
		check(t, err)
		saveFixture(t, f.app, "attachments", map[string]any{
			"company": f.company.Id, "attachable_type": first.GetString("attachable_type"), "attachable_id": first.GetInt64("attachable_id"),
			"file": file, "original_filename": "large.pdf", "mime_type": "application/pdf", "size_bytes": len(content),
			"uploaded_by": first.GetString("uploaded_by"),
		})
	}
	bundle, keys := writeExport(t, f.app, f.company.Id)
	info, err := os.Stat(bundle)
	check(t, err)
	if info.Size() <= MaxUploadBytes {
		t.Fatalf("bundle is only %d bytes", info.Size())
	}
	created, err := Restore(t.Context(), f.app, bundle, keys, f.owner.Id)
	check(t, err)
	n, err := f.app.CountRecords("attachments", dbx.HashExp{"company": created.ID})
	if must(t, n, err) != 13 {
		t.Fatalf("restored %d attachments", n)
	}
	// The web still refuses it.
	file, err := os.Open(bundle)
	check(t, err)
	defer file.Close()
	if _, err := NewOperations(f.app, testPolicy, "").Stage(t.Context(), f.app, file, f.owner.Id); err == nil || !strings.Contains(err.Error(), "upload size limit") {
		t.Fatalf("web upload = %v", err)
	}
}

// A second request returns the running export, and one user's staged uploads
// are bounded until one is cancelled.
func TestBackupRequestsAreBounded(t *testing.T) {
	f := richCompany(t)
	ops := NewOperations(f.app, testPolicy, "")
	first, err := ops.StartExport(f.app, f.company.Id, f.owner.Id)
	check(t, err)
	again, err := ops.StartExport(f.app, f.company.Id, f.owner.Id)
	check(t, err)
	if again.ID != first.ID {
		t.Fatal("a second export was queued beside the first")
	}
	other, err := ops.StartExport(f.app, f.other.Id, f.owner.Id)
	check(t, err)
	if other.ID == first.ID {
		t.Fatal("another company's request returned this company's export")
	}
	check(t, ops.CancelExport(f.app, first.ID, f.company.Id))
	if next, err := ops.StartExport(f.app, f.company.Id, f.owner.Id); err != nil || next.ID == first.ID {
		t.Fatalf("export after cancel = %+v, %v", next, err)
	}

	bundle, _ := writeExport(t, f.app, f.company.Id)
	raw, err := os.ReadFile(bundle)
	check(t, err)
	stage := func(user string) (Status, error) { return ops.Stage(t.Context(), f.app, bytes.NewReader(raw), user) }
	var last Status
	for range maxStaged {
		last, err = stage(f.owner.Id)
		check(t, err)
	}
	if _, err := stage(f.owner.Id); err == nil || !strings.Contains(err.Error(), "cancel an earlier") {
		t.Fatalf("upload beyond the bound = %v", err)
	}
	second, _ := fixtureUser(t, f.app, "another-uploader@example.test")
	_, err = stage(second.Id)
	check(t, err)
	check(t, ops.CancelRestore(f.app, last.ID, f.owner.Id))
	_, err = stage(f.owner.Id)
	check(t, err)
}

func TestAuditRequestDetailsRestoreWithLegacyRows(t *testing.T) {
	f := richCompany(t)
	check(t, f.app.RunInTransaction(func(tx core.App) error {
		return audit.Append(tx, audit.Event{
			CompanyID: f.company.Id, Action: "invoice.updated", ResourceType: "invoice",
			ActorCollection: "key", ActorID: "fixturekey00001",
			RequestDetails: audit.RequestDetails{ActorIP: "192.0.2.4", ActorUserAgent: "fixture agent", APIKeyID: "fixturekey00001"},
			Payload:        map[string]any{"changes": map[string]any{"memo": map[string]any{"from": "", "to": "Updated"}}},
		})
	}))
	bundle, keys := writeExport(t, f.app, f.company.Id)
	idx, entries := readPackage(t, bundle)
	signer, err := signingKey(f.app.DataDir())
	check(t, err)
	mixed := repackage(t, idx, alterTable(t, entries, "ll_audit_rows", func(_ int, r row) {
		if r["action"] != "invoice.updated" {
			delete(r, "actor_ip")
			delete(r, "actor_user_agent")
			delete(r, "api_key_id")
		}
	}), signer, nil, false)
	restored, err := Restore(t.Context(), f.app, mixed, keys, f.owner.Id)
	check(t, err)
	row, err := f.app.FindFirstRecordByFilter("ll_audit_rows", "company = {:company} && action = 'invoice.updated'",
		dbx.Params{"company": restored.ID})
	check(t, err)
	if row.GetString("actor_ip") != "192.0.2.4" || row.GetString("actor_user_agent") != "fixture agent" ||
		row.GetString("api_key_id") != "fixturekey00001" || row.GetString("actor_id") != "" {
		t.Fatalf("restored audit metadata = IP %q, UA %q, key %q, actor %q", row.GetString("actor_ip"),
			row.GetString("actor_user_agent"), row.GetString("api_key_id"), row.GetString("actor_id"))
	}
	verified, err := audit.Verify(f.app, restored.ID)
	check(t, err)
	if !verified.OK || verified.CheckedRows < 2 {
		t.Fatalf("restored chain = %+v", verified)
	}
}

func TestRestoreArchiveWithoutLaneIAndKSchema(t *testing.T) {
	fixture := richCompany(t)
	bundle, keys := writeExport(t, fixture.app, fixture.company.Id)
	index, entries := readPackage(t, bundle)
	signer, err := signingKey(fixture.app.DataDir())
	check(t, err)
	omitted := map[string]string{
		"assets":                       "source_type source_id",
		"bills":                        "voided_at voided_by_user",
		"cheques":                      "voided_at voided_by_user",
		"companies":                    "warn_duplicate_bill_no auto_apply_customer_credits require_two_factor",
		"credit_memos":                 "voided_at voided_by_user",
		"customer_receipts":            "voided_at voided_by_user",
		"deposits":                     "voided_at voided_by_user",
		"employee_payroll_profiles":    "class location payroll_schedule wage_expense_account termination_date annual_salary_cents hourly_rate_cents default_hours_per_period",
		"employee_time_off_policies":   "effective_date",
		"invoices":                     "voided_at voided_by_user",
		"journal_entry_template_lines": "tax_code",
		"ll_audit_rows":                "actor_ip actor_user_agent api_key_id",
		"memorized_report_groups":      "sort_order",
		"memorized_reports":            "sort_order",
		"pay_run_items":                "class location wage_expense_account pay_basis",
		"pay_runs":                     "voided_by_user",
		"payroll_cheques":              "posted_by_user voided_by_user",
		"report_email_schedules":       "last_sent_at",
		"stock_adjustments":            "voided_by_user",
		"stock_movements":              "journal_entry notes source_line_id",
		"tax_return_payments":          "posted_by_user voided_by_user",
		"tax_returns":                  "voided_by_user",
		"transfers":                    "voided_at voided_by_user",
	}
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if entry.name == dataPath("invoice_payment_requests") {
			entries = append(entries[:i], entries[i+1:]...)
			i--
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(entry.name, "data/"), ".jsonl")
		fields := strings.Fields(omitted[name])
		if len(fields) == 0 {
			continue
		}
		var data bytes.Buffer
		check(t, entry.write(&data))
		if data.Len() != 0 {
			entries = alterTable(t, entries, name, func(_ int, record row) {
				for _, field := range fields {
					delete(record, field)
				}
			})
		}
	}
	legacy := repackage(t, index, entries, signer, nil, false)
	restored, err := Restore(t.Context(), fixture.app, legacy, keys, fixture.owner.Id)
	check(t, err)
	company, err := fixture.app.FindRecordById("companies", restored.ID)
	check(t, err)
	if !company.GetBool("warn_duplicate_bill_no") || company.GetBool("auto_apply_customer_credits") || company.GetBool("require_two_factor") {
		t.Fatal("old company did not receive the migration defaults")
	}
	count, err := fixture.app.CountRecords("invoice_payment_requests", dbx.HashExp{"company": restored.ID})
	check(t, err)
	if count != 0 {
		t.Fatalf("old archive produced %d payment requests", count)
	}
	verified, err := audit.Verify(fixture.app, restored.ID)
	check(t, err)
	if !verified.OK {
		t.Fatalf("legacy archive produced an invalid audit chain: %+v", verified)
	}
}
