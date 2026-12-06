package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

// ---------------------------------------------------------------------------
// Test fixture helpers (synthetic data only)
// ---------------------------------------------------------------------------

func newMigratedApp(t *testing.T) *core.BaseApp {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap app: %v", err)
	}
	t.Cleanup(func() {
		_ = app.ClearBootstrap()
	})
	app.Settings().Logs.MaxDays = 0

	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("run app migrations: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}
	return app
}

func createSyntheticCompany(t *testing.T, app core.App, name, slug string) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		t.Fatalf("find companies collection: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("slug", slug)
	rec.Set("active", true)
	rec.Set("currency_code", "CAD")
	rec.Set("locale", "en")
	rec.Set("organization_type", "for_profit")
	rec.Set("fiscal_year_start_month", 1)
	rec.Set("timezone", "America/Toronto")
	rec.Set("setup_completed_at", time.Now().UTC())
	if err := app.Save(rec); err != nil {
		t.Fatalf("save company %q: %v", slug, err)
	}
	return rec
}

func appendInTx(t *testing.T, app core.App, ev audit.Event) {
	t.Helper()
	if err := app.RunInTransaction(func(txApp core.App) error {
		return audit.Append(txApp, ev)
	}); err != nil {
		t.Fatalf("append audit event %q: %v", ev.Action, err)
	}
}

func dropTriggersForOfflineTamperTest(t *testing.T, app core.App) {
	t.Helper()
	for _, trig := range []string{
		audit.TriggerInsertGuard,
		audit.TriggerNoDelete,
		audit.TriggerNoUpdate,
	} {
		if _, err := app.DB().NewQuery(fmt.Sprintf(`DROP TRIGGER IF EXISTS %q`, trig)).Execute(); err != nil {
			t.Fatalf("drop trigger %s for tamper test: %v", trig, err)
		}
	}
}

func hasIssue(report audit.Report, code audit.IssueCode, field string) bool {
	for _, iss := range report.Issues {
		if iss.Code == code && (field == "" || iss.Field == field) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 1. Canonical JSON, bounded integers, and deterministic envelope encoding
// ---------------------------------------------------------------------------

func TestCanonicalJSONDeterminismAndBounds(t *testing.T) {
	a, err := audit.CanonicalizeValue(map[string]any{
		"z":      "a < b & c > d",
		"a":      int64(100),
		"nested": map[string]any{"b": true, "a": []any{int64(-5), "ok", nil}},
	})
	if err != nil {
		t.Fatalf("canonicalize map a: %v", err)
	}
	b, err := audit.CanonicalizeValue(map[string]any{
		"nested": map[string]any{"a": []any{float64(-5.0), "ok", nil}, "b": true},
		"a":      100.0,
		"z":      "a < b & c > d",
	})
	if err != nil {
		t.Fatalf("canonicalize map b: %v", err)
	}
	want := `{"a":100,"nested":{"a":[-5,"ok",null],"b":true},"z":"a < b & c > d"}`
	if string(a) != want || string(b) != want {
		t.Fatalf("canonical mismatch:\n a=%s\n b=%s\nwant=%s", a, b, want)
	}

	// Nil and empty raw JSON both canonicalize explicitly to null.
	for _, input := range []any{nil, json.RawMessage(nil), json.RawMessage("   "), types.JSONRaw(nil)} {
		got, err := audit.CanonicalizeValue(input)
		if err != nil || string(got) != "null" {
			t.Fatalf("CanonicalizeValue(%#v) = (%q, %v), want (\"null\", nil)", input, got, err)
		}
	}

	// Negative zero normalizes to 0; fractional finite floats stay exact.
	negZero := math.Copysign(0, -1)
	gotNegZero, err := audit.CanonicalizeValue(map[string]any{"zero": negZero, "frac": 12.25})
	if err != nil || string(gotNegZero) != `{"frac":12.25,"zero":0}` {
		t.Fatalf("negZero/frac = (%q, %v)", gotNegZero, err)
	}

	// Safe integer boundaries: ±(2^53-1) accepted, ±2^53 and MaxInt64 rejected.
	okBounds, err := audit.CanonicalizeValue(map[string]any{
		"min": audit.MinSafeInt,
		"max": audit.MaxSafeInt,
	})
	if err != nil {
		t.Fatalf("safe integer bounds rejected: %v", err)
	}
	wantBounds := fmt.Sprintf(`{"max":%d,"min":%d}`, audit.MaxSafeInt, audit.MinSafeInt)
	if string(okBounds) != wantBounds {
		t.Fatalf("bounds = %s, want %s", okBounds, wantBounds)
	}

	for _, bad := range []any{
		audit.MaxSafeInt + 1,
		audit.MinSafeInt - 1,
		int64(math.MaxInt64),
		int64(math.MinInt64),
		uint64(math.MaxUint64),
		json.RawMessage(`{"n":9007199254740992}`),
		json.RawMessage(`{"n":-9007199254740992}`),
		json.RawMessage(`{"n":1e20}`),
	} {
		if _, err := audit.CanonicalizeValue(bad); !errors.Is(err, audit.ErrIntegerOutOfRange) {
			t.Fatalf("CanonicalizeValue(%#v) err = %v, want ErrIntegerOutOfRange", bad, err)
		}
	}

	// Non-finite floats, duplicate keys, and trailing JSON tokens are rejected.
	for _, bad := range []any{
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		json.RawMessage(`{"a":1,"a":2}`),
		json.RawMessage(`{"a":1}{"b":2}`),
	} {
		if _, err := audit.CanonicalizeValue(bad); !errors.Is(err, audit.ErrInvalidPayload) {
			t.Fatalf("CanonicalizeValue(%#v) err = %v, want ErrInvalidPayload", bad, err)
		}
	}

	// Strict envelope parser rejects non-canonical whitespace, extra keys, missing keys.
	t0 := time.Date(2026, 11, 26, 15, 4, 5, 123_987_654, time.UTC)
	norm, err := audit.NormalizeOccurredAt(t0)
	if err != nil {
		t.Fatalf("normalize time: %v", err)
	}
	rawEnv, digest, err := audit.BuildEnvelopeV1(audit.EnvelopeV1{
		Version:         audit.CurrentEnvelopeVersion,
		CompanyID:       "comp_1",
		Sequence:        1,
		PreviousHash:    audit.GenesisHash,
		OccurredAt:      audit.FormatEnvelopeTime(norm),
		ActorCollection: "users",
		ActorID:         "user_1",
		Action:          "account.created",
		ResourceType:    "account",
		ResourceID:      "acc_1",
		Payload:         json.RawMessage(`{"code":"1000"}`),
	})
	if err != nil {
		t.Fatalf("BuildEnvelopeV1: %v", err)
	}
	if !audit.IsLowerHex64(digest) || digest != audit.HashBytes(rawEnv) {
		t.Fatalf("unexpected digest %q", digest)
	}
	if _, err := audit.ParseEnvelopeV1(string(rawEnv)); err != nil {
		t.Fatalf("ParseEnvelopeV1 valid envelope failed: %v", err)
	}
	if _, err := audit.ParseEnvelopeV1(" " + string(rawEnv)); err == nil {
		t.Fatal("ParseEnvelopeV1 accepted non-canonical leading whitespace")
	}
	if _, err := audit.ParseEnvelopeV1(strings.TrimSuffix(string(rawEnv), "}") + `,"extra":1}`); err == nil {
		t.Fatal("ParseEnvelopeV1 accepted unknown extra field")
	}
}

// ---------------------------------------------------------------------------
// 2. Append transaction enforcement, validation, and rollback atomicity
// ---------------------------------------------------------------------------

func TestAppendRequiresWritableTransactionAndRollsBackAtomically(t *testing.T) {
	app := newMigratedApp(t)
	company := createSyntheticCompany(t, app, "Tx Guard Co", "tx-guard-co")

	baseEvent := audit.Event{
		CompanyID:       company.Id,
		ActorCollection: "users",
		ActorID:         "staff_1",
		Action:          "account.created",
		ResourceType:    "account",
		ResourceID:      "acc_1",
		OccurredAt:      time.Date(2026, 6, 1, 10, 0, 0, 500_000_000, time.UTC),
		Payload:         map[string]any{"code": "1000"},
	}

	// Nil app and non-transactional app are rejected.
	if err := audit.Append(nil, baseEvent); !errors.Is(err, audit.ErrTransactionRequired) {
		t.Fatalf("Append(nil) = %v, want ErrTransactionRequired", err)
	}
	if err := audit.Append(app, baseEvent); !errors.Is(err, audit.ErrTransactionRequired) {
		t.Fatalf("Append(non-tx app) = %v, want ErrTransactionRequired", err)
	}

	// Read-only transaction (PRAGMA query_only = ON) is rejected.
	err := app.RunInTransaction(func(txApp core.App) error {
		if _, err := txApp.DB().NewQuery("PRAGMA query_only = ON").Execute(); err != nil {
			t.Fatalf("enable query_only: %v", err)
		}
		defer func() {
			_, _ = txApp.DB().NewQuery("PRAGMA query_only = OFF").Execute()
		}()
		return audit.Append(txApp, baseEvent)
	})
	if !errors.Is(err, audit.ErrTransactionRequired) {
		t.Fatalf("Append(read-only tx) = %v, want ErrTransactionRequired", err)
	}

	// Validation errors fail closed inside a valid transaction.
	err = app.RunInTransaction(func(txApp core.App) error {
		bad := baseEvent
		bad.CompanyID = "   "
		if err := audit.Append(txApp, bad); !errors.Is(err, audit.ErrInvalidEvent) {
			t.Fatalf("blank company err = %v, want ErrInvalidEvent", err)
		}

		bad = baseEvent
		bad.Action = ""
		if err := audit.Append(txApp, bad); !errors.Is(err, audit.ErrInvalidEvent) {
			t.Fatalf("blank action err = %v, want ErrInvalidEvent", err)
		}

		bad = baseEvent
		bad.Action = "bad\naction"
		if err := audit.Append(txApp, bad); !errors.Is(err, audit.ErrInvalidEvent) {
			t.Fatalf("control-char action err = %v, want ErrInvalidEvent", err)
		}

		bad = baseEvent
		bad.Payload = map[string]any{"blob": strings.Repeat("x", audit.MaxPayloadBytes+1)}
		if err := audit.Append(txApp, bad); !errors.Is(err, audit.ErrPayloadTooLarge) {
			t.Fatalf("oversized payload err = %v, want ErrPayloadTooLarge", err)
		}

		bad = baseEvent
		bad.Payload = map[string]any{"huge": audit.MaxSafeInt + 1}
		if err := audit.Append(txApp, bad); !errors.Is(err, audit.ErrIntegerOutOfRange) {
			t.Fatalf("unsafe integer err = %v, want ErrIntegerOutOfRange", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("validation tx: %v", err)
	}

	// Rolling back a transaction after Append leaves zero rows and no sequence gap.
	sentinel := errors.New("intentional rollback")
	err = app.RunInTransaction(func(txApp core.App) error {
		if err := audit.Append(txApp, baseEvent); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("rollback tx err = %v, want sentinel", err)
	}
	count, err := app.CountRecords(audit.CollectionAuditRows)
	if err != nil || count != 0 {
		t.Fatalf("audit row count after rollback = (%d, %v), want (0, nil)", count, err)
	}

	// Subsequent committed append gets sequence 1 (no gap) and defaults zero OccurredAt cleanly.
	zeroTimeEv := baseEvent
	zeroTimeEv.OccurredAt = time.Time{}
	appendInTx(t, app, zeroTimeEv)

	report, err := audit.Verify(app, company.Id)
	if err != nil {
		t.Fatalf("verify after commit: %v", err)
	}
	if !report.OK || report.CheckedRows != 1 || report.FirstSequence != 1 || report.LastSequence != 1 {
		t.Fatalf("unexpected report after rollback+commit: %+v", report)
	}
}

// ---------------------------------------------------------------------------
// 3. SQLite update/delete/out-of-order insert protections & company deletion
// ---------------------------------------------------------------------------

func TestSQLiteProtectionsAndRelationDrivenCompanyDeletion(t *testing.T) {
	app := newMigratedApp(t)
	company := createSyntheticCompany(t, app, "Shield Co", "shield-co")
	emptyCompany := createSyntheticCompany(t, app, "Empty Co", "empty-co")

	appendInTx(t, app, audit.Event{
		CompanyID:       company.Id,
		ActorCollection: "users",
		ActorID:         "staff_1",
		Action:          "account.created",
		ResourceType:    "account",
		ResourceID:      "acc_1",
		OccurredAt:      time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC),
		Payload:         map[string]any{"code": "1000"},
	})
	appendInTx(t, app, audit.Event{
		CompanyID:       company.Id,
		ActorCollection: "users",
		ActorID:         "staff_1",
		Action:          "account.updated",
		ResourceType:    "account",
		ResourceID:      "acc_1",
		OccurredAt:      time.Date(2026, 7, 1, 9, 5, 0, 0, time.UTC),
		Payload:         map[string]any{"name": "Operating Cash"},
	})

	row1, err := app.FindFirstRecordByFilter(
		audit.CollectionAuditRows,
		"company = {:c} && sequence = 1",
		dbx.Params{"c": company.Id},
	)
	if err != nil {
		t.Fatalf("load row 1: %v", err)
	}
	row2, err := app.FindFirstRecordByFilter(
		audit.CollectionAuditRows,
		"company = {:c} && sequence = 2",
		dbx.Params{"c": company.Id},
	)
	if err != nil {
		t.Fatalf("load row 2: %v", err)
	}

	// 1. Updates blocked via PocketBase Save, SaveNoValidate, and raw SQL.
	row1.Set("action", "tampered.action")
	if err := app.Save(row1); err == nil {
		t.Fatal("app.Save updated an immutable ll_audit_rows record")
	}
	if err := app.SaveNoValidate(row1); err == nil {
		t.Fatal("app.SaveNoValidate updated an immutable ll_audit_rows record")
	}
	if _, err := app.DB().NewQuery("UPDATE ll_audit_rows SET action = 'tampered' WHERE id = {:id}").Bind(dbx.Params{"id": row1.Id}).Execute(); err == nil {
		t.Fatal("raw SQL UPDATE modified ll_audit_rows")
	}

	// 2. Deletes blocked via PocketBase Delete and raw SQL.
	if err := app.Delete(row2); err == nil {
		t.Fatal("app.Delete removed an immutable ll_audit_rows record")
	}
	if _, err := app.DB().NewQuery("DELETE FROM ll_audit_rows WHERE id = {:id}").Bind(dbx.Params{"id": row2.Id}).Execute(); err == nil {
		t.Fatal("raw SQL DELETE removed ll_audit_rows")
	}

	// 3. Direct out-of-order and malformed inserts rejected by SQLite BEFORE INSERT trigger.
	fakeHash := strings.Repeat("a", 64)
	fakeHash2 := strings.Repeat("b", 64)
	insertSQL := `
		INSERT INTO ll_audit_rows
			(id, occurred_at, company, actor_collection, actor_id, action, resource_type, resource_id, payload, sequence, envelope_version, previous_hash, hash_input, row_hash, created)
		VALUES
			({:id}, '2026-07-01 09:10:00.000Z', {:company}, 'users', 'staff_1', 'direct.insert', 'account', 'acc_1', '{}', {:seq}, {:ver}, {:prev}, {:input}, {:hash}, '2026-07-01 09:10:00.000Z')
	`
	rejectedInserts := []struct {
		name    string
		company string
		seq     any
		ver     any
		prev    string
		input   string
		hash    string
	}{
		{"first row starting at seq 2 for new company", emptyCompany.Id, 2, 1, audit.GenesisHash, `{}`, fakeHash},
		{"gap skipping from seq 2 to seq 4", company.Id, 4, 1, row2.GetString("row_hash"), `{}`, fakeHash},
		{"duplicate existing seq 2", company.Id, 2, 1, row1.GetString("row_hash"), `{}`, fakeHash},
		{"out-of-order backwards seq 1", company.Id, 1, 1, audit.GenesisHash, `{}`, fakeHash},
		{"zero sequence", emptyCompany.Id, 0, 1, audit.GenesisHash, `{}`, fakeHash},
		{"negative sequence", emptyCompany.Id, -1, 1, audit.GenesisHash, `{}`, fakeHash},
		{"fractional sequence", company.Id, 2.5, 1, row2.GetString("row_hash"), `{}`, fakeHash},
		{"above MaxSafeInt sequence", emptyCompany.Id, audit.MaxSafeInt + 1, 1, audit.GenesisHash, `{}`, fakeHash},
		{"seq 1 with non-genesis previous_hash", emptyCompany.Id, 1, 1, fakeHash2, `{}`, fakeHash},
		{"seq 3 with wrong previous_hash", company.Id, 3, 1, audit.GenesisHash, `{}`, fakeHash},
		{"empty company", "", 1, 1, audit.GenesisHash, `{}`, fakeHash},
		{"zero envelope_version", company.Id, 3, 0, row2.GetString("row_hash"), `{}`, fakeHash},
		{"oversized envelope_version", company.Id, 3, audit.MaxEnvelopeVersion + 1, row2.GetString("row_hash"), `{}`, fakeHash},
		{"empty hash_input", company.Id, 3, 1, row2.GetString("row_hash"), "", fakeHash},
		{"uppercase row_hash", company.Id, 3, 1, row2.GetString("row_hash"), `{}`, strings.Repeat("A", 64)},
		{"short previous_hash", company.Id, 3, 1, "abcd", `{}`, fakeHash},
	}
	for i, tc := range rejectedInserts {
		_, err := app.DB().NewQuery(insertSQL).Bind(dbx.Params{
			"id":      fmt.Sprintf("badrow%09d", i),
			"company": tc.company,
			"seq":     tc.seq,
			"ver":     tc.ver,
			"prev":    tc.prev,
			"input":   tc.input,
			"hash":    tc.hash,
		}).Execute()
		if err == nil {
			t.Fatalf("direct SQL insert unexpectedly succeeded for case %q", tc.name)
		}
	}

	// 4. Relation-driven deletion of a company WITH audit rows must be rejected,
	// preserving both the company and all audit rows intact.
	if err := app.Delete(company); err == nil {
		t.Fatal("app.Delete(company) succeeded even though company has immutable audit rows")
	}
	if _, err := app.FindRecordById(auth.CollectionCompanies, company.Id); err != nil {
		t.Fatalf("company disappeared after rejected delete: %v", err)
	}
	report, err := audit.Verify(app, company.Id)
	if err != nil || !report.OK || report.CheckedRows != 2 {
		t.Fatalf("audit chain after blocked mutations/delete = (%+v, %v)", report, err)
	}

	// Deleting a company with NO audit rows remains allowed.
	if err := app.Delete(emptyCompany); err != nil {
		t.Fatalf("delete company with zero audit rows: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 4. Multi-tenant isolation, tamper detection, gaps, and chunked pagination
// ---------------------------------------------------------------------------

func TestVerifyMultiTenantTamperAndGapDetection(t *testing.T) {
	t.Run("multi-tenant isolation and empty chain", func(t *testing.T) {
		app := newMigratedApp(t)
		compA := createSyntheticCompany(t, app, "Tenant Alpha", "tenant-alpha")
		compB := createSyntheticCompany(t, app, "Tenant Beta", "tenant-beta")
		compC := createSyntheticCompany(t, app, "Tenant Empty", "tenant-empty")

		// Empty company verifies cleanly with CheckedRows=0.
		emptyRep, err := audit.Verify(app, compC.Id)
		if err != nil || !emptyRep.OK || emptyRep.CheckedRows != 0 || emptyRep.FirstSequence != 0 || emptyRep.LastSequence != 0 || emptyRep.TipHash != "" {
			t.Fatalf("empty company verify = (%+v, %v)", emptyRep, err)
		}

		// Interleave appends across A and B.
		t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
		appendInTx(t, app, audit.Event{CompanyID: compA.Id, ActorCollection: "users", ActorID: "u1", Action: "a.1", ResourceType: "account", ResourceID: "a1", OccurredAt: t0, Payload: map[string]any{"n": 1}})
		appendInTx(t, app, audit.Event{CompanyID: compB.Id, ActorCollection: "users", ActorID: "u2", Action: "b.1", ResourceType: "account", ResourceID: "b1", OccurredAt: t0.Add(time.Second), Payload: map[string]any{"n": 10}})
		appendInTx(t, app, audit.Event{CompanyID: compA.Id, ActorCollection: "users", ActorID: "u1", Action: "a.2", ResourceType: "account", ResourceID: "a2", OccurredAt: t0.Add(2 * time.Second), Payload: map[string]any{"n": 2}})
		appendInTx(t, app, audit.Event{CompanyID: compB.Id, ActorCollection: "users", ActorID: "u2", Action: "b.2", ResourceType: "account", ResourceID: "b2", OccurredAt: t0.Add(3 * time.Second), Payload: map[string]any{"n": 20}})

		repA, err := audit.Verify(app, compA.Id)
		if err != nil || !repA.OK || repA.CheckedRows != 2 || repA.FirstSequence != 1 || repA.LastSequence != 2 {
			t.Fatalf("company A verify = (%+v, %v)", repA, err)
		}
		repB, err := audit.Verify(app, compB.Id)
		if err != nil || !repB.OK || repB.CheckedRows != 2 || repB.FirstSequence != 1 || repB.LastSequence != 2 {
			t.Fatalf("company B verify = (%+v, %v)", repB, err)
		}
		if repA.TipHash == repB.TipHash {
			t.Fatal("distinct companies unexpectedly produced identical tip hashes")
		}

		// Offline tamper on A must fail A without impacting B.
		dropTriggersForOfflineTamperTest(t, app)
		if _, err := app.DB().NewQuery("UPDATE ll_audit_rows SET action = 'a.tampered' WHERE company = {:c} AND sequence = 2").Bind(dbx.Params{"c": compA.Id}).Execute(); err != nil {
			t.Fatalf("tamper A: %v", err)
		}
		repA, err = audit.Verify(app, compA.Id)
		if err != nil || repA.OK || !hasIssue(repA, audit.IssueFieldMismatch, "action") {
			t.Fatalf("expected action field mismatch on A, got (%+v, %v)", repA, err)
		}
		repB, err = audit.Verify(app, compB.Id)
		if err != nil || !repB.OK {
			t.Fatalf("company B should remain intact after A tamper, got (%+v, %v)", repB, err)
		}
	})

	tamperCases := []struct {
		name      string
		mutateSQL func(companyID string) string
		wantCode  audit.IssueCode
		wantField string
	}{
		{
			name: "request IP column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET actor_ip = '192.0.2.18' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "actor_ip",
		},
		{
			name: "payload column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET payload = '{"tampered":true}' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssuePayloadMismatch,
			wantField: "payload",
		},
		{
			name: "actor_id column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET actor_id = 'evil_actor' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "actor_id",
		},
		{
			name: "actor_collection column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET actor_collection = 'other' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "actor_collection",
		},
		{
			name: "resource_type column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET resource_type = 'invoice' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "resource_type",
		},
		{
			name: "resource_id column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET resource_id = 'res_999' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "resource_id",
		},
		{
			name: "occurred_at column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET occurred_at = '2025-01-01 00:00:00.000Z' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueFieldMismatch,
			wantField: "occurred_at",
		},
		{
			name: "envelope_version column tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET envelope_version = 99 WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueEnvelopeVersion,
			wantField: "envelope_version",
		},
		{
			name: "hash_input tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET hash_input = hash_input || ' ' WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueRowHashMismatch,
			wantField: "row_hash",
		},
		{
			name: "row_hash tampered breaks row and next previous_hash",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET row_hash = '%s' WHERE company = '%s' AND sequence = 2`, strings.Repeat("f", 64), c)
			},
			wantCode:  audit.IssuePreviousHashMismatch,
			wantField: "previous_hash",
		},
		{
			name: "previous_hash tampered",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET previous_hash = '%s' WHERE company = '%s' AND sequence = 2`, audit.GenesisHash, c)
			},
			wantCode:  audit.IssuePreviousHashMismatch,
			wantField: "previous_hash",
		},
		{
			name: "middle row deleted creates sequence gap",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`DELETE FROM ll_audit_rows WHERE company = '%s' AND sequence = 2`, c)
			},
			wantCode:  audit.IssueSequenceGap,
			wantField: "sequence",
		},
		{
			name: "genesis row deleted creates sequence gap at start",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`DELETE FROM ll_audit_rows WHERE company = '%s' AND sequence = 1`, c)
			},
			wantCode:  audit.IssueSequenceGap,
			wantField: "sequence",
		},
		{
			name: "invalid zero sequence injected offline",
			mutateSQL: func(c string) string {
				return fmt.Sprintf(`UPDATE ll_audit_rows SET sequence = 0 WHERE company = '%s' AND sequence = 1`, c)
			},
			wantCode:  audit.IssueSequenceInvalid,
			wantField: "sequence",
		},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			app := newMigratedApp(t)
			comp := createSyntheticCompany(t, app, "Tamper Co", "tamper-co")
			t0 := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)
			for i := 1; i <= 3; i++ {
				appendInTx(t, app, audit.Event{
					CompanyID:       comp.Id,
					ActorCollection: "users",
					ActorID:         "staff_1",
					Action:          fmt.Sprintf("event.%d", i),
					ResourceType:    "account",
					ResourceID:      fmt.Sprintf("res_%d", i),
					OccurredAt:      t0.Add(time.Duration(i) * time.Second),
					Payload:         map[string]any{"step": i},
				})
			}

			dropTriggersForOfflineTamperTest(t, app)
			if _, err := app.DB().NewQuery(tc.mutateSQL(comp.Id)).Execute(); err != nil {
				t.Fatalf("apply offline tamper %q: %v", tc.name, err)
			}

			report, err := audit.Verify(app, comp.Id)
			if err != nil {
				t.Fatalf("verify: %v", err)
			}
			if report.OK {
				t.Fatalf("tamper case %q unexpectedly passed verification: %+v", tc.name, report)
			}
			if !hasIssue(report, tc.wantCode, tc.wantField) {
				t.Fatalf("tamper case %q issues = %+v, want code=%s field=%s", tc.name, report.Issues, tc.wantCode, tc.wantField)
			}
		})
	}

	t.Run("chunked verification past 1000 rows", func(t *testing.T) {
		app := newMigratedApp(t)
		comp := createSyntheticCompany(t, app, "Large Chain Co", "large-chain-co")
		const total = 1005
		t0 := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
		err := app.RunInTransaction(func(txApp core.App) error {
			for i := 0; i < total; i++ {
				if err := audit.Append(txApp, audit.Event{
					CompanyID:       comp.Id,
					ActorCollection: "users",
					ActorID:         "batch",
					Action:          "bulk.event",
					ResourceType:    "journal_entry",
					ResourceID:      fmt.Sprintf("je_%04d", i),
					OccurredAt:      t0.Add(time.Duration(i) * time.Millisecond),
					Payload:         map[string]any{"i": i},
				}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("seed %d audit rows: %v", total, err)
		}

		report, err := audit.Verify(app, comp.Id)
		if err != nil {
			t.Fatalf("verify %d rows: %v", total, err)
		}
		if !report.OK || report.CheckedRows != total || report.FirstSequence != 1 || report.LastSequence != total {
			t.Fatalf("large chain report = %+v", report)
		}
	})
}

// ---------------------------------------------------------------------------
// 5. Upgrade from pre-0006 dev DB (deterministic backfill), rollback, re-apply
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// 6. End-to-end integration with ledger.Service and concurrent appends
// ---------------------------------------------------------------------------

func TestLedgerJournalLifecycleProducesVerifiableAuditChain(t *testing.T) {
	app := newMigratedApp(t)
	accSvc := access.New()
	ledgerSvc := ledger.NewService(app, accSvc)

	usersCol, err := app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		t.Fatal(err)
	}
	staff := core.NewRecord(usersCol)
	staff.Set("name", "Audit Ledger Staff")
	staff.SetEmail("audit.ledger@example.test")
	staff.SetPassword("CorrectHorseBattery9!")
	staff.Set("active", true)
	staff.Set("locale", "en")
	staff.SetVerified(true)
	if err := app.Save(staff); err != nil {
		t.Fatalf("save staff: %v", err)
	}

	legalCol, err := app.FindCollectionByNameOrId(auth.CollectionLegalAcceptances)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []struct{ k, v string }{
		{"terms", access.DefaultLegalTermsVersion},
		{"privacy", access.DefaultLegalPrivacyVersion},
	} {
		rec := core.NewRecord(legalCol)
		rec.Set("user", staff.Id)
		rec.Set("document_key", doc.k)
		rec.Set("version", doc.v)
		rec.Set("accepted_at", time.Now().UTC())
		if err := app.Save(rec); err != nil {
			t.Fatalf("save legal acceptance %s: %v", doc.k, err)
		}
	}

	company := createSyntheticCompany(t, app, "Ledger Audit Co", "ledger-audit-co")
	membersCol, err := app.FindCollectionByNameOrId(auth.CollectionCompanyMembers)
	if err != nil {
		t.Fatal(err)
	}
	member := core.NewRecord(membersCol)
	member.Set("company", company.Id)
	member.Set("user", staff.Id)
	member.Set("role", string(auth.RoleOwner))
	member.Set("sections", []string{})
	member.Set("active", true)
	if err := app.Save(member); err != nil {
		t.Fatalf("save membership: %v", err)
	}

	basePrincipal, err := accSvc.ResolvePrincipal(app, staff)
	if err != nil {
		t.Fatalf("resolve principal: %v", err)
	}
	tenant, err := accSvc.AuthorizeCompanyByID(app, basePrincipal, company.Id, access.CompanyAuthOptions{})
	if err != nil {
		t.Fatalf("authorize company: %v", err)
	}

	accountsCol, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatal(err)
	}
	makeAcc := func(pubID int64, code, name, typ, sub, nb string) {
		rec := core.NewRecord(accountsCol)
		rec.Set("public_id", pubID)
		rec.Set("company", company.Id)
		rec.Set("code", code)
		rec.Set("name", name)
		rec.Set("type", typ)
		rec.Set("subtype", sub)
		rec.Set("normal_balance", nb)
		rec.Set("is_active", true)
		if err := app.Save(rec); err != nil {
			t.Fatalf("save account %s: %v", code, err)
		}
	}
	makeAcc(1001, "1000", "Cash", "asset", "bank", "debit")
	makeAcc(4001, "4000", "Revenue", "income", "income", "credit")

	lines := []ledger.LineInput{
		{AccountID: 1001, DebitCents: 25_000, Memo: "cash in"},
		{AccountID: 4001, CreditCents: 25_000, Memo: "service rev"},
	}

	draft, err := ledgerSvc.Execute(context.Background(), tenant.Principal, company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-09-01",
		Memo:   "audit lifecycle draft",
		Lines:  lines,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	updated, err := ledgerSvc.Execute(context.Background(), tenant.Principal, company.Id, ledger.Command{
		Action:   ledger.ActionUpdate,
		EntryID:  draft.EntryID,
		Revision: draft.Revision,
		Date:     "2026-09-02",
		Memo:     "audit lifecycle updated",
		Lines:    lines,
	})
	if err != nil {
		t.Fatalf("update draft: %v", err)
	}
	posted, err := ledgerSvc.Execute(context.Background(), tenant.Principal, company.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  updated.EntryID,
		Revision: updated.Revision,
	})
	if err != nil {
		t.Fatalf("post draft: %v", err)
	}
	if _, err := ledgerSvc.Execute(context.Background(), tenant.Principal, company.Id, ledger.Command{
		Action:   ledger.ActionVoid,
		EntryID:  posted.EntryID,
		Revision: posted.Revision,
		Date:     "2026-09-03",
	}); err != nil {
		t.Fatalf("void posted: %v", err)
	}

	// Verify header and line events share one sequence with posting and void events.
	rows, err := app.FindRecordsByFilter(
		audit.CollectionAuditRows,
		"company = {:c}",
		"+sequence",
		0,
		0,
		dbx.Params{"c": company.Id},
	)
	if err != nil {
		t.Fatalf("load journal audit rows: %v", err)
	}
	wantActions := []string{
		"journal_entry.created",
		"journal_line.created",
		"journal_line.created",
		"journal_entry.updated",
		"journal_line.created",
		"journal_line.created",
		"journal_entry.posted",
		"journal_entry.posted", // void reversal entry
		"journal_entry.voided",
	}
	if len(rows) != len(wantActions) {
		t.Fatalf("audit row count = %d, want %d", len(rows), len(wantActions))
	}
	for i, row := range rows {
		if got := row.GetString("action"); got != wantActions[i] {
			t.Fatalf("row %d action = %q, want %q", i+1, got, wantActions[i])
		}
		wantType, _, _ := strings.Cut(wantActions[i], ".")
		if got := row.GetString("resource_type"); got != wantType {
			t.Fatalf("row %d resource_type = %q, want %q", i+1, got, wantType)
		}
		if got := row.GetString("actor_collection"); got != auth.CollectionUsers {
			t.Fatalf("row %d actor_collection = %q, want %s", i+1, got, auth.CollectionUsers)
		}
		if got := row.GetString("actor_id"); got != staff.Id {
			t.Fatalf("row %d actor_id = %q, want %s", i+1, got, staff.Id)
		}
		var payload map[string]any
		if err := row.UnmarshalJSONField("payload", &payload); err != nil {
			t.Fatalf("row %d unmarshal payload: %v", i+1, err)
		}
		if len(payload) == 0 {
			t.Fatalf("row %d payload is empty", i+1)
		}
	}

	report, err := audit.Verify(app, company.Id)
	if err != nil {
		t.Fatalf("verify ledger audit chain: %v", err)
	}
	if !report.OK || report.CheckedRows != int64(len(wantActions)) || report.FirstSequence != 1 || report.LastSequence != int64(len(wantActions)) {
		t.Fatalf("ledger audit chain verify = %+v", report)
	}
}

func TestConcurrentMultiTenantAppendUnderRace(t *testing.T) {
	app := newMigratedApp(t)
	compA := createSyntheticCompany(t, app, "Race Alpha", "race-alpha")
	compB := createSyntheticCompany(t, app, "Race Beta", "race-beta")

	const workersPerCompany = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workersPerCompany*2)

	for _, comp := range []*core.Record{compA, compB} {
		for i := 0; i < workersPerCompany; i++ {
			wg.Add(1)
			go func(companyID string, idx int) {
				defer wg.Done()
				err := app.RunInTransaction(func(txApp core.App) error {
					return audit.Append(txApp, audit.Event{
						CompanyID:       companyID,
						ActorCollection: "users",
						ActorID:         fmt.Sprintf("worker_%d", idx),
						Action:          "concurrent.event",
						ResourceType:    "account",
						ResourceID:      fmt.Sprintf("acc_%d", idx),
						OccurredAt:      time.Now().UTC(),
						Payload:         map[string]any{"worker": idx},
					})
				})
				if err != nil {
					errCh <- err
				}
			}(comp.Id, i)
		}
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent append failed: %v", err)
	}

	for _, comp := range []*core.Record{compA, compB} {
		report, err := audit.Verify(app, comp.Id)
		if err != nil {
			t.Fatalf("verify %s: %v", comp.GetString("slug"), err)
		}
		if !report.OK || report.CheckedRows != workersPerCompany || report.FirstSequence != 1 || report.LastSequence != workersPerCompany {
			t.Fatalf("concurrent verify %s = %+v", comp.GetString("slug"), report)
		}
	}
}
