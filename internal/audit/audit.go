// Package audit implements LineLedger's immutable per-company accounting audit
// log chain on top of PocketBase's locked ll_audit_rows collection (Phase 2
// migration plan item 24).
//
// # Durability and Integrity Model
//
// Each company maintains an independent, gap-free sequence starting at 1 linked
// by SHA-256 digests:
//   - Append requires an active, writable PocketBase transaction (txApp) so
//     audit records commit or roll back atomically with the business mutation
//     (journals, accounts, QuickBooks imports, etc.).
//   - Every row persists the exact canonical JSON envelope bytes used as the
//     SHA-256 input in hash_input, together with sequence, envelope_version,
//     previous_hash, and row_hash.
//   - Verify walks a company's chain in keyset-paginated chunks and checks
//     contiguous sequence numbering, previous_hash continuity from GenesisHash,
//     exact sha256(hash_input) == row_hash matching, canonical envelope format,
//     and cross-field equality between hash_input and every persisted column.
//
// # Protections and Documented Limits
//
// The baseline migration installs three SQLite triggers on
// ll_audit_rows:
//   - BEFORE UPDATE: rejects all updates to preserve append-only immutability.
//   - BEFORE DELETE: rejects all deletes to preserve append-only immutability.
//   - BEFORE INSERT: rejects empty companies, out-of-range sequences/versions,
//     malformed hashes, out-of-order or gapped per-company sequences, and
//     mismatched previous_hash links.
//
// Additionally, ll_audit_rows.company is a required, non-cascading relation to
// companies so PocketBase rejects relation-driven company deletion while any
// audit rows exist (neither cascading deletes nor clearing company).
//
// Documented limits:
//  1. SQLite triggers defend against application-layer or normal SQL tampering,
//     not against an adversary with direct filesystem write access to data.db
//     who can drop triggers offline. Offline tampering is detected by Verify
//     and external checkpoints detect truncated or rewritten histories.
//  2. Dedicated audited tenant archive/purge is intentionally deferred to a
//     later phase (plan items 24/55). That future path must verify the chain,
//     export an immutable archive (including retention metadata and attached
//     files), and execute an explicitly audited administrative purge transaction
//     rather than relying on relation cascades.
package audit

import (
	"bytes"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	// CollectionAuditRows is the locked PocketBase collection backing the
	// immutable audit chain.
	CollectionAuditRows = "ll_audit_rows"

	// GenesisHash is the 64-zero-hex previous_hash linked by sequence 1 of
	// every company's audit chain.
	GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

	// CurrentEnvelopeVersion is the active canonical hash envelope version.
	CurrentEnvelopeVersion int64 = 1

	// MaxEnvelopeVersion is the upper bound for envelope_version schema storage.
	MaxEnvelopeVersion int64 = 65535

	// MaxSafeInt is 2^53-1, the largest integer stored losslessly in PocketBase
	// NumberField (float64) and JavaScript JSON consumers.
	MaxSafeInt int64 = 9007199254740991

	// MinSafeInt is -(2^53-1), the smallest integer stored losslessly.
	MinSafeInt int64 = -9007199254740991

	// MaxPayloadBytes bounds the canonicalized payload JSON size so the
	// serialized payload fits within ll_audit_rows.payload (131072 bytes) and
	// the full envelope fits comfortably within ll_audit_rows.hash_input (262144).
	MaxPayloadBytes = 120000

	// MaxHashInputBytes is the column limit for ll_audit_rows.hash_input.
	MaxHashInputBytes = 262144

	maxCompanyIDRunes       = 64
	maxActorCollectionRunes = 64
	maxActorIDRunes         = 64
	maxActionRunes          = 100
	maxResourceTypeRunes    = 80
	maxResourceIDRunes      = 64

	verifyChunkSize = 1000
)

// SQLite trigger and index names installed by the baseline migration.
const (
	TriggerNoUpdate    = "trg_ll_audit_rows_no_update"
	TriggerNoDelete    = "trg_ll_audit_rows_no_delete"
	TriggerInsertGuard = "trg_ll_audit_rows_insert_guard"

	IndexCompanySequence = "idx_ll_audit_rows_company_sequence"
	IndexCompanyRowHash  = "idx_ll_audit_rows_company_row_hash"
)

// Sentinel errors returned by Append and Verify.
var (
	ErrTransactionRequired = errors.New("audit append requires an active writable transaction")
	ErrInvalidEvent        = errors.New("invalid audit event")
	ErrInvalidPayload      = errors.New("invalid audit payload")
	ErrIntegerOutOfRange   = errors.New("audit integer out of safe range")
	ErrPayloadTooLarge     = errors.New("audit payload exceeds maximum size")
	ErrSequenceOverflow    = errors.New("audit sequence exceeded safe integer limit")
	ErrInvalidApp          = errors.New("audit verify requires a non-nil PocketBase app")
	ErrInvalidCompanyID    = errors.New("audit verify requires a non-empty company id")
)

// RequestDetails identifies the request that caused an accounting event.
type RequestDetails struct {
	ActorIP        string `json:"actor_ip,omitempty"`
	ActorUserAgent string `json:"actor_user_agent,omitempty"`
	APIKeyID       string `json:"api_key_id,omitempty"`
}

// Event describes one immutable accounting audit event to append inside an
// active writable database transaction.
type Event struct {
	RequestDetails
	CompanyID       string
	ActorCollection string
	ActorID         string
	Action          string
	ResourceType    string
	ResourceID      string
	OccurredAt      time.Time
	Payload         any
}

// IssueCode classifies a specific integrity violation detected by Verify.
type IssueCode string

const (
	IssueSequenceInvalid      IssueCode = "sequence_invalid"
	IssueSequenceGap          IssueCode = "sequence_gap"
	IssuePreviousHashMismatch IssueCode = "previous_hash_mismatch"
	IssueRowHashMismatch      IssueCode = "row_hash_mismatch"
	IssueHashInputInvalid     IssueCode = "hash_input_invalid"
	IssueEnvelopeVersion      IssueCode = "envelope_version_mismatch"
	IssueFieldMismatch        IssueCode = "field_mismatch"
	IssuePayloadMismatch      IssueCode = "payload_mismatch"
)

// Issue describes one integrity violation found while verifying a company's
// audit chain.
type Issue struct {
	Code     IssueCode `json:"code"`
	RecordID string    `json:"record_id"`
	Sequence int64     `json:"sequence"`
	Field    string    `json:"field,omitempty"`
	Message  string    `json:"message"`
}

// Report summarizes the verification walk of a single company's audit chain.
//
// OK is true iff Issues is empty. An empty chain (CheckedRows == 0) is valid
// and reports OK: true, FirstSequence: 0, LastSequence: 0, TipHash: "".
type Report struct {
	CompanyID     string  `json:"company_id"`
	OK            bool    `json:"ok"`
	CheckedRows   int64   `json:"checked_rows"`
	FirstSequence int64   `json:"first_sequence"`
	LastSequence  int64   `json:"last_sequence"`
	TipHash       string  `json:"tip_hash"`
	Issues        []Issue `json:"issues"`
}

// Append validates event, links it to the company's current audit chain tip,
// computes the versioned canonical SHA-256 envelope, and inserts the row into
// ll_audit_rows inside txApp's active writable transaction.
//
// Append fails closed if txApp is nil, not transactional, or read-only. If the
// enclosing transaction rolls back, the audit row and its sequence increment
// roll back atomically without leaving sequence gaps.
func Append(txApp core.App, event Event) error {
	if err := requireWritableTx(txApp); err != nil {
		return err
	}

	companyID, err := validateAuditText("company_id", event.CompanyID, maxCompanyIDRunes, true)
	if err != nil {
		return err
	}
	actorCollection, err := validateAuditText("actor_collection", event.ActorCollection, maxActorCollectionRunes, false)
	if err != nil {
		return err
	}
	actorID, err := validateAuditText("actor_id", event.ActorID, maxActorIDRunes, false)
	if err != nil {
		return err
	}
	action, err := validateAuditText("action", event.Action, maxActionRunes, true)
	if err != nil {
		return err
	}
	resourceType, err := validateAuditText("resource_type", event.ResourceType, maxResourceTypeRunes, false)
	if err != nil {
		return err
	}
	resourceID, err := validateAuditText("resource_id", event.ResourceID, maxResourceIDRunes, false)
	if err != nil {
		return err
	}

	rawOccurredAt := event.OccurredAt
	if rawOccurredAt.IsZero() {
		rawOccurredAt = time.Now().UTC()
	}
	occurredAt, err := NormalizeOccurredAt(rawOccurredAt)
	if err != nil {
		return err
	}

	canonicalPayload, err := CanonicalizeValue(event.Payload)
	if err != nil {
		return err
	}
	if len(canonicalPayload) > MaxPayloadBytes {
		return fmt.Errorf("%w: canonical payload is %d bytes (max %d)", ErrPayloadTooLarge, len(canonicalPayload), MaxPayloadBytes)
	}

	var tip struct {
		Sequence int64  `db:"sequence"`
		RowHash  string `db:"row_hash"`
	}
	err = txApp.DB().NewQuery(`
		SELECT ` + "`sequence`" + `, ` + "`row_hash`" + `
		FROM ` + "`" + CollectionAuditRows + "`" + `
		WHERE ` + "`company`" + ` = {:company}
		ORDER BY ` + "`sequence`" + ` DESC
		LIMIT 1
	`).Bind(dbx.Params{"company": companyID}).One(&tip)

	var nextSeq int64
	var prevHash string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		nextSeq = 1
		prevHash = GenesisHash
	case err != nil:
		return fmt.Errorf("load audit chain tip for company %s: %w", companyID, err)
	default:
		if tip.Sequence < 1 || tip.Sequence >= MaxSafeInt {
			return fmt.Errorf("%w: tip sequence %d cannot advance", ErrSequenceOverflow, tip.Sequence)
		}
		if !IsLowerHex64(tip.RowHash) {
			return fmt.Errorf("%w: existing audit tip has malformed row_hash", ErrInvalidEvent)
		}
		nextSeq = tip.Sequence + 1
		prevHash = tip.RowHash
	}

	env := EnvelopeV1{
		RequestDetails:  event.RequestDetails,
		Version:         CurrentEnvelopeVersion,
		CompanyID:       companyID,
		Sequence:        nextSeq,
		PreviousHash:    prevHash,
		OccurredAt:      FormatEnvelopeTime(occurredAt),
		ActorCollection: actorCollection,
		ActorID:         actorID,
		Action:          action,
		ResourceType:    resourceType,
		ResourceID:      resourceID,
		Payload:         json.RawMessage(canonicalPayload),
	}

	hashInput, rowHash, err := BuildEnvelopeV1(env)
	if err != nil {
		return err
	}
	if len(hashInput) > MaxHashInputBytes {
		return fmt.Errorf("%w: envelope size %d exceeds max %d", ErrPayloadTooLarge, len(hashInput), MaxHashInputBytes)
	}

	col, err := txApp.FindCollectionByNameOrId(CollectionAuditRows)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionAuditRows, err)
	}

	rec := core.NewRecord(col)
	rec.Set("occurred_at", occurredAt)
	rec.Set("company", companyID)
	rec.Set("actor_collection", actorCollection)
	rec.Set("actor_id", actorID)
	rec.Set("actor_ip", event.ActorIP)
	rec.Set("actor_user_agent", event.ActorUserAgent)
	rec.Set("api_key_id", event.APIKeyID)
	rec.Set("action", action)
	rec.Set("resource_type", resourceType)
	rec.Set("resource_id", resourceID)
	rec.Set("payload", types.JSONRaw(canonicalPayload))
	rec.Set("sequence", nextSeq)
	rec.Set("envelope_version", CurrentEnvelopeVersion)
	rec.Set("previous_hash", prevHash)
	rec.Set("hash_input", string(hashInput))
	rec.Set("row_hash", rowHash)

	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("save %s row (company=%s seq=%d action=%q): %w", CollectionAuditRows, companyID, nextSeq, action, err)
	}
	return nil
}

// Verify walks the complete audit chain for companyID from genesis (sequence 1)
// to tip in keyset-paginated chunks.
//
// It verifies:
//  1. Every row has a bounded positive integer sequence with no gaps or duplicates.
//  2. Sequence 1 links to GenesisHash and every subsequent row's previous_hash
//     matches the prior row's row_hash.
//  3. Each row's row_hash matches sha256(hash_input) in constant time.
//  4. Each row's hash_input is a valid canonical versioned envelope matching
//     envelope_version.
//  5. Every persisted business column (company, sequence, envelope_version,
//     previous_hash, occurred_at, actor_collection, actor_id, action,
//     resource_type, resource_id, and canonical payload) matches the decoded
//     hash_input envelope.
//
// Integrity violations are reported in Report.Issues with Report.OK == false
// and a nil error. A non-nil error indicates invalid inputs or a database
// query failure.
func Verify(app core.App, companyID string) (Report, error) {
	if app == nil || app.DB() == nil {
		return Report{}, ErrInvalidApp
	}
	companyID = strings.TrimSpace(companyID)
	if companyID == "" {
		return Report{}, ErrInvalidCompanyID
	}

	report := Report{
		CompanyID: companyID,
		OK:        true,
	}

	// First surface any rows whose sequence is NULL, non-integer, <= 0, or
	// above MaxSafeInt (possible only if SQLite protections were bypassed offline).
	var invalidRows []struct {
		ID       string         `db:"id"`
		Sequence sql.NullString `db:"sequence_text"`
	}
	if err := app.DB().NewQuery(`
		SELECT ` + "`id`" + `, CAST(` + "`sequence`" + ` AS TEXT) AS ` + "`sequence_text`" + `
		FROM ` + "`" + CollectionAuditRows + "`" + `
		WHERE ` + "`company`" + ` = {:company}
		  AND (typeof(` + "`sequence`" + `) != 'integer' OR ` + "`sequence`" + ` < 1 OR ` + "`sequence`" + ` > {:max_safe})
		ORDER BY ` + "`id`" + ` ASC
	`).Bind(dbx.Params{
		"company":  companyID,
		"max_safe": MaxSafeInt,
	}).All(&invalidRows); err != nil {
		return Report{}, fmt.Errorf("scan invalid audit sequences for company %s: %w", companyID, err)
	}
	for _, bad := range invalidRows {
		report.CheckedRows++
		report.Issues = append(report.Issues, Issue{
			Code:     IssueSequenceInvalid,
			RecordID: bad.ID,
			Field:    "sequence",
			Message:  fmt.Sprintf("invalid sequence value %q on row %s", bad.Sequence.String, bad.ID),
		})
	}

	type storedRow struct {
		ActorIP         string         `db:"actor_ip"`
		ActorUserAgent  string         `db:"actor_user_agent"`
		APIKeyID        string         `db:"api_key_id"`
		ID              string         `db:"id"`
		OccurredAt      string         `db:"occurred_at"`
		Company         string         `db:"company"`
		ActorCollection string         `db:"actor_collection"`
		ActorID         string         `db:"actor_id"`
		Action          string         `db:"action"`
		ResourceType    string         `db:"resource_type"`
		ResourceID      string         `db:"resource_id"`
		Payload         sql.NullString `db:"payload"`
		Sequence        int64          `db:"sequence"`
		EnvelopeVersion int64          `db:"envelope_version"`
		PreviousHash    string         `db:"previous_hash"`
		HashInput       string         `db:"hash_input"`
		RowHash         string         `db:"row_hash"`
	}

	var (
		hasCursor        bool
		cursorSeq        int64
		cursorID         string
		expectedSeq      int64 = 1
		expectedPrevHash       = GenesisHash
	)

	// The legacy migration verifier also runs directly against the Phase 2 schema.
	col, err := app.FindCollectionByNameOrId(CollectionAuditRows)
	if err != nil {
		return Report{}, err
	}
	requestColumns := "actor_ip, actor_user_agent, api_key_id"
	if col.Fields.GetByName("actor_ip") == nil {
		requestColumns = "'' AS actor_ip, '' AS actor_user_agent, '' AS api_key_id"
	}
	for {
		querySQL := `
			SELECT
				` + "`id`" + `,
				` + "`occurred_at`" + `,
				` + "`company`" + `,
				` + "`actor_collection`" + `,
				` + "`actor_id`" + `,
				` + requestColumns + `,
				` + "`action`" + `,
				` + "`resource_type`" + `,
				` + "`resource_id`" + `,
				CAST(` + "`payload`" + ` AS TEXT) AS ` + "`payload`" + `,
				` + "`sequence`" + `,
				` + "`envelope_version`" + `,
				` + "`previous_hash`" + `,
				` + "`hash_input`" + `,
				` + "`row_hash`" + `
			FROM ` + "`" + CollectionAuditRows + "`" + `
			WHERE ` + "`company`" + ` = {:company}
			  AND typeof(` + "`sequence`" + `) = 'integer'
			  AND ` + "`sequence`" + ` >= 1
			  AND ` + "`sequence`" + ` <= {:max_safe}
		`
		params := dbx.Params{
			"company":  companyID,
			"max_safe": MaxSafeInt,
			"limit":    verifyChunkSize,
		}
		if hasCursor {
			querySQL += " AND (`sequence` > {:cursor_seq} OR (`sequence` = {:cursor_seq} AND `id` > {:cursor_id}))"
			params["cursor_seq"] = cursorSeq
			params["cursor_id"] = cursorID
		}
		querySQL += " ORDER BY `sequence` ASC, `id` ASC LIMIT {:limit}"

		var chunk []storedRow
		if err := app.DB().NewQuery(querySQL).Bind(params).All(&chunk); err != nil {
			return Report{}, fmt.Errorf("load audit chain chunk for company %s: %w", companyID, err)
		}
		if len(chunk) == 0 {
			break
		}

		for _, row := range chunk {
			report.CheckedRows++
			if report.FirstSequence == 0 {
				report.FirstSequence = row.Sequence
			}

			if row.Sequence != expectedSeq {
				report.Issues = append(report.Issues, Issue{
					Code:     IssueSequenceGap,
					RecordID: row.ID,
					Sequence: row.Sequence,
					Field:    "sequence",
					Message:  fmt.Sprintf("sequence gap or duplicate at row %s: expected %d, got %d", row.ID, expectedSeq, row.Sequence),
				})
				expectedSeq = row.Sequence
			}

			if subtle.ConstantTimeCompare([]byte(row.PreviousHash), []byte(expectedPrevHash)) != 1 {
				report.Issues = append(report.Issues, Issue{
					Code:     IssuePreviousHashMismatch,
					RecordID: row.ID,
					Sequence: row.Sequence,
					Field:    "previous_hash",
					Message:  fmt.Sprintf("broken chain at sequence %d (row %s): previous_hash %q does not match expected %q", row.Sequence, row.ID, row.PreviousHash, expectedPrevHash),
				})
			}

			computedHash := HashBytes([]byte(row.HashInput))
			if !IsLowerHex64(row.RowHash) || subtle.ConstantTimeCompare([]byte(row.RowHash), []byte(computedHash)) != 1 {
				report.Issues = append(report.Issues, Issue{
					Code:     IssueRowHashMismatch,
					RecordID: row.ID,
					Sequence: row.Sequence,
					Field:    "row_hash",
					Message:  fmt.Sprintf("hash mismatch at sequence %d (row %s): stored row_hash does not match sha256(hash_input)", row.Sequence, row.ID),
				})
			}

			if row.EnvelopeVersion != CurrentEnvelopeVersion {
				report.Issues = append(report.Issues, Issue{
					Code:     IssueEnvelopeVersion,
					RecordID: row.ID,
					Sequence: row.Sequence,
					Field:    "envelope_version",
					Message:  fmt.Sprintf("unsupported envelope_version %d at sequence %d (row %s)", row.EnvelopeVersion, row.Sequence, row.ID),
				})
			} else {
				env, err := ParseEnvelopeV1(row.HashInput)
				if err != nil {
					report.Issues = append(report.Issues, Issue{
						Code:     IssueHashInputInvalid,
						RecordID: row.ID,
						Sequence: row.Sequence,
						Field:    "hash_input",
						Message:  fmt.Sprintf("invalid hash_input at sequence %d (row %s): %v", row.Sequence, row.ID, err),
					})
				} else {
					for _, detail := range []struct{ field, column, hashed string }{
						{"actor_ip", row.ActorIP, env.ActorIP},
						{"actor_user_agent", row.ActorUserAgent, env.ActorUserAgent},
						{"api_key_id", row.APIKeyID, env.APIKeyID},
					} {
						if detail.column != detail.hashed {
							report.Issues = append(report.Issues, Issue{
								Code: IssueFieldMismatch, RecordID: row.ID, Sequence: row.Sequence,
								Field: detail.field, Message: detail.field + " drifted from hash_input",
							})
						}
					}
					verifyRowAgainstEnvelopeV1(&report, row.ID, row.Sequence, row.Company, row.EnvelopeVersion, row.PreviousHash, row.OccurredAt, row.ActorCollection, row.ActorID, row.Action, row.ResourceType, row.ResourceID, row.Payload, env)
				}
			}

			expectedPrevHash = row.RowHash
			expectedSeq = row.Sequence + 1
			report.LastSequence = row.Sequence
			report.TipHash = row.RowHash
			hasCursor = true
			cursorSeq = row.Sequence
			cursorID = row.ID
		}

		if len(chunk) < verifyChunkSize {
			break
		}
	}

	report.OK = len(report.Issues) == 0
	return report, nil
}

func verifyRowAgainstEnvelopeV1(
	report *Report,
	recordID string,
	sequence int64,
	company string,
	envelopeVersion int64,
	previousHash string,
	occurredAtRaw string,
	actorCollection string,
	actorID string,
	action string,
	resourceType string,
	resourceID string,
	payloadRaw sql.NullString,
	env EnvelopeV1,
) {
	if env.Version != envelopeVersion {
		report.Issues = append(report.Issues, Issue{
			Code:     IssueEnvelopeVersion,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "envelope_version",
			Message:  fmt.Sprintf("envelope version mismatch at sequence %d (row %s): column=%d hash_input=%d", sequence, recordID, envelopeVersion, env.Version),
		})
	}
	if env.CompanyID != company {
		report.Issues = append(report.Issues, Issue{
			Code:     IssueFieldMismatch,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "company",
			Message:  fmt.Sprintf("company drifted from hash_input at sequence %d (row %s)", sequence, recordID),
		})
	}
	if env.Sequence != sequence {
		report.Issues = append(report.Issues, Issue{
			Code:     IssueFieldMismatch,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "sequence",
			Message:  fmt.Sprintf("sequence drifted from hash_input at sequence %d (row %s): column=%d hash_input=%d", sequence, recordID, sequence, env.Sequence),
		})
	}
	if env.PreviousHash != previousHash {
		report.Issues = append(report.Issues, Issue{
			Code:     IssueFieldMismatch,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "previous_hash",
			Message:  fmt.Sprintf("previous_hash drifted from hash_input at sequence %d (row %s)", sequence, recordID),
		})
	}

	dt, err := types.ParseDateTime(occurredAtRaw)
	if err != nil || dt.IsZero() {
		report.Issues = append(report.Issues, Issue{
			Code:     IssueFieldMismatch,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "occurred_at",
			Message:  fmt.Sprintf("occurred_at %q is not a valid timestamp at sequence %d (row %s)", occurredAtRaw, sequence, recordID),
		})
	} else {
		expectedPB := dt.Time().UTC().Truncate(time.Millisecond).Format(types.DefaultDateLayout)
		expectedEnvTime := FormatEnvelopeTime(dt.Time())
		if occurredAtRaw != expectedPB || env.OccurredAt != expectedEnvTime {
			report.Issues = append(report.Issues, Issue{
				Code:     IssueFieldMismatch,
				RecordID: recordID,
				Sequence: sequence,
				Field:    "occurred_at",
				Message:  fmt.Sprintf("occurred_at drifted from hash_input at sequence %d (row %s): column=%q hash_input=%q", sequence, recordID, occurredAtRaw, env.OccurredAt),
			})
		}
	}

	for _, check := range []struct {
		field string
		col   string
		env   string
	}{
		{"actor_collection", actorCollection, env.ActorCollection},
		{"actor_id", actorID, env.ActorID},
		{"action", action, env.Action},
		{"resource_type", resourceType, env.ResourceType},
		{"resource_id", resourceID, env.ResourceID},
	} {
		if check.col != check.env {
			report.Issues = append(report.Issues, Issue{
				Code:     IssueFieldMismatch,
				RecordID: recordID,
				Sequence: sequence,
				Field:    check.field,
				Message:  fmt.Sprintf("%s drifted from hash_input at sequence %d (row %s)", check.field, sequence, recordID),
			})
		}
	}

	storedPayload := []byte("null")
	if payloadRaw.Valid && len(bytes.TrimSpace([]byte(payloadRaw.String))) > 0 {
		storedPayload = []byte(payloadRaw.String)
	}
	canonStored, storedErr := CanonicalizeRawJSON(storedPayload)
	canonEnv, envErr := CanonicalizeRawJSON(env.Payload)
	if storedErr != nil || envErr != nil || !bytes.Equal(canonStored, canonEnv) {
		report.Issues = append(report.Issues, Issue{
			Code:     IssuePayloadMismatch,
			RecordID: recordID,
			Sequence: sequence,
			Field:    "payload",
			Message:  fmt.Sprintf("payload drifted from hash_input at sequence %d (row %s)", sequence, recordID),
		})
	}
}

func requireWritableTx(txApp core.App) error {
	if txApp == nil || !txApp.IsTransactional() || txApp.TxInfo() == nil || txApp.DB() == nil {
		return ErrTransactionRequired
	}
	var queryOnly int
	if err := txApp.DB().NewQuery("PRAGMA query_only").Row(&queryOnly); err != nil {
		return fmt.Errorf("%w: verify writable transaction: %v", ErrTransactionRequired, err)
	}
	if queryOnly != 0 {
		return fmt.Errorf("%w: database connection is read-only", ErrTransactionRequired)
	}
	return nil
}

func validateAuditText(name, raw string, maxRunes int, required bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if required && trimmed == "" {
		return "", fmt.Errorf("%w: %s is required", ErrInvalidEvent, name)
	}
	if !utf8.ValidString(trimmed) {
		return "", fmt.Errorf("%w: %s contains invalid UTF-8", ErrInvalidEvent, name)
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", fmt.Errorf("%w: %s contains control characters", ErrInvalidEvent, name)
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("%w: %s exceeds %d characters", ErrInvalidEvent, name, maxRunes)
	}
	return trimmed, nil
}
