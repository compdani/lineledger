package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	// maxCanonicalDepth bounds JSON nesting during canonicalization to prevent
	// pathological stack recursion.
	maxCanonicalDepth = 64

	// EnvelopeTimeLayout is the canonical UTC millisecond timestamp format stored
	// inside version 1 audit envelopes. It matches PocketBase DateField precision
	// (millisecond UTC) using standard RFC 3339 notation.
	EnvelopeTimeLayout = "2006-01-02T15:04:05.000Z"
)

// EnvelopeV1 is the deterministic version 1 payload hashed to produce row_hash
// and persisted verbatim in ll_audit_rows.hash_input.
type EnvelopeV1 struct {
	RequestDetails
	Version         int64           `json:"v"`
	CompanyID       string          `json:"company_id"`
	Sequence        int64           `json:"sequence"`
	PreviousHash    string          `json:"previous_hash"`
	OccurredAt      string          `json:"occurred_at"`
	ActorCollection string          `json:"actor_collection"`
	ActorID         string          `json:"actor_id"`
	Action          string          `json:"action"`
	ResourceType    string          `json:"resource_type"`
	ResourceID      string          `json:"resource_id"`
	Payload         json.RawMessage `json:"payload"`
}

// NormalizeOccurredAt converts t to UTC truncated to millisecond precision to
// match PocketBase's DateField persistence granularity (types.DefaultDateLayout).
func NormalizeOccurredAt(t time.Time) (time.Time, error) {
	if t.IsZero() {
		return time.Time{}, fmt.Errorf("%w: occurred_at must not be zero", ErrInvalidEvent)
	}
	u := t.UTC().Truncate(time.Millisecond)
	if u.Year() < 1 || u.Year() > 9999 {
		return time.Time{}, fmt.Errorf("%w: occurred_at year %d out of range [1, 9999]", ErrInvalidEvent, u.Year())
	}
	return u, nil
}

// FormatEnvelopeTime returns the canonical UTC millisecond string for t.
func FormatEnvelopeTime(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format(EnvelopeTimeLayout)
}

// HashBytes computes the lowercase hex SHA-256 digest of exact input bytes.
func HashBytes(input []byte) string {
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:])
}

// IsLowerHex64 reports whether s is a 64-character lowercase hexadecimal digest.
func IsLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// CanonicalizeValue encodes an arbitrary Go value to deterministic canonical
// JSON with sorted object keys, no insignificant whitespace, no HTML escaping,
// finite numbers only, and exact integer bounds [MinSafeInt, MaxSafeInt].
func CanonicalizeValue(v any) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}

	switch raw := v.(type) {
	case json.RawMessage:
		if len(bytes.TrimSpace(raw)) == 0 {
			return []byte("null"), nil
		}
		return CanonicalizeRawJSON(raw)
	case types.JSONRaw:
		if len(bytes.TrimSpace(raw)) == 0 {
			return []byte("null"), nil
		}
		return CanonicalizeRawJSON(raw)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("%w: marshal payload: %v", ErrInvalidPayload, err)
	}
	raw := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return CanonicalizeRawJSON(raw)
}

// CanonicalizeRawJSON validates and re-encodes raw JSON bytes into deterministic
// canonical JSON. Duplicate object keys, trailing tokens, non-finite numbers,
// out-of-range integers outside [MinSafeInt, MaxSafeInt], and excessive nesting
// depth are rejected.
func CanonicalizeRawJSON(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("null"), nil
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	val, err := parseStrictJSONValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing JSON data", ErrInvalidPayload)
	}

	var out bytes.Buffer
	if err := writeCanonicalValue(&out, val); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type canonicalObject struct {
	keys   []string
	values map[string]any
}

func parseStrictJSONValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxCanonicalDepth {
		return nil, fmt.Errorf("%w: nesting exceeds maximum depth %d", ErrInvalidPayload, maxCanonicalDepth)
	}

	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: decode JSON: %v", ErrInvalidPayload, err)
	}
	return parseStrictJSONToken(dec, tok, depth)
}

func parseStrictJSONToken(dec *json.Decoder, tok json.Token, depth int) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &canonicalObject{
				values: make(map[string]any),
			}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, fmt.Errorf("%w: decode object key: %v", ErrInvalidPayload, err)
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("%w: expected string object key", ErrInvalidPayload)
				}
				if _, exists := obj.values[key]; exists {
					return nil, fmt.Errorf("%w: duplicate JSON object key %q", ErrInvalidPayload, key)
				}
				val, err := parseStrictJSONValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				obj.keys = append(obj.keys, key)
				obj.values[key] = val
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, fmt.Errorf("%w: unterminated JSON object", ErrInvalidPayload)
			}
			sort.Strings(obj.keys)
			return obj, nil

		case '[':
			arr := make([]any, 0)
			for dec.More() {
				elem, err := parseStrictJSONValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				arr = append(arr, elem)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, fmt.Errorf("%w: unterminated JSON array", ErrInvalidPayload)
			}
			return arr, nil

		default:
			return nil, fmt.Errorf("%w: unexpected JSON delimiter %q", ErrInvalidPayload, t)
		}

	case json.Number:
		return canonicalizeJSONNumber(t)

	case string:
		if !utf8.ValidString(t) {
			return nil, fmt.Errorf("%w: invalid UTF-8 string", ErrInvalidPayload)
		}
		return t, nil

	case bool, nil:
		return t, nil

	default:
		return nil, fmt.Errorf("%w: unsupported JSON token %T", ErrInvalidPayload, tok)
	}
}

// canonicalNumber holds an already-validated canonical JSON numeric literal.
type canonicalNumber string

func canonicalizeJSONNumber(n json.Number) (canonicalNumber, error) {
	s := string(n)
	if s == "" {
		return "", fmt.Errorf("%w: empty JSON number", ErrInvalidPayload)
	}

	if !strings.ContainsAny(s, ".eE") {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%w: integer %q out of safe range [%d, %d]", ErrIntegerOutOfRange, s, MinSafeInt, MaxSafeInt)
		}
		if v < MinSafeInt || v > MaxSafeInt {
			return "", fmt.Errorf("%w: integer %d out of safe range [%d, %d]", ErrIntegerOutOfRange, v, MinSafeInt, MaxSafeInt)
		}
		return canonicalNumber(strconv.FormatInt(v, 10)), nil
	}

	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("%w: invalid or non-finite number %q", ErrInvalidPayload, s)
	}
	if f == 0 {
		return canonicalNumber("0"), nil
	}
	if math.Trunc(f) == f {
		if f < float64(MinSafeInt) || f > float64(MaxSafeInt) {
			return "", fmt.Errorf("%w: numeric value %q out of safe integer range [%d, %d]", ErrIntegerOutOfRange, s, MinSafeInt, MaxSafeInt)
		}
		return canonicalNumber(strconv.FormatInt(int64(f), 10)), nil
	}
	encoded, err := json.Marshal(f)
	if err != nil {
		return "", fmt.Errorf("%w: encode float %q: %v", ErrInvalidPayload, s, err)
	}
	return canonicalNumber(encoded), nil
}

func writeCanonicalValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case canonicalNumber:
		buf.WriteString(string(x))
	case string:
		writeCanonicalString(buf, x)
	case []any:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case *canonicalObject:
		buf.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeCanonicalString(buf, k)
			buf.WriteByte(':')
			if err := writeCanonicalValue(buf, x.values[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("%w: unexpected canonical value type %T", ErrInvalidPayload, v)
	}
	return nil
}

func writeCanonicalString(buf *bytes.Buffer, s string) {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
}

// BuildEnvelopeV1 constructs the canonical deterministic JSON byte sequence for
// a version 1 audit envelope and returns its exact bytes and SHA-256 hex digest.
//
// Keys are emitted in strict UTF-8 lexicographical order:
// action, actor_collection, actor_id, company_id, occurred_at, payload,
// previous_hash, resource_id, resource_type, sequence, v.
func BuildEnvelopeV1(env EnvelopeV1) ([]byte, string, error) {
	if env.Version != CurrentEnvelopeVersion {
		return nil, "", fmt.Errorf("%w: unsupported envelope version %d", ErrInvalidEvent, env.Version)
	}
	if env.Sequence < 1 || env.Sequence > MaxSafeInt {
		return nil, "", fmt.Errorf("%w: sequence %d out of range [1, %d]", ErrIntegerOutOfRange, env.Sequence, MaxSafeInt)
	}
	if !IsLowerHex64(env.PreviousHash) {
		return nil, "", fmt.Errorf("%w: previous_hash must be 64 lowercase hex characters", ErrInvalidEvent)
	}

	canonicalPayload, err := CanonicalizeRawJSON(env.Payload)
	if err != nil {
		return nil, "", err
	}
	if len(canonicalPayload) > MaxPayloadBytes {
		return nil, "", fmt.Errorf("%w: canonical payload is %d bytes (max %d)", ErrPayloadTooLarge, len(canonicalPayload), MaxPayloadBytes)
	}

	var buf bytes.Buffer
	buf.Grow(len(canonicalPayload) + 256)
	buf.WriteString(`{"action":`)
	writeCanonicalString(&buf, env.Action)
	buf.WriteString(`,"actor_collection":`)
	writeCanonicalString(&buf, env.ActorCollection)
	buf.WriteString(`,"actor_id":`)
	writeCanonicalString(&buf, env.ActorID)
	for _, detail := range []struct{ key, value string }{
		{"actor_ip", env.ActorIP}, {"actor_user_agent", env.ActorUserAgent}, {"api_key_id", env.APIKeyID},
	} {
		if detail.value != "" {
			buf.WriteByte(',')
			writeCanonicalString(&buf, detail.key)
			buf.WriteByte(':')
			writeCanonicalString(&buf, detail.value)
		}
	}
	buf.WriteString(`,"company_id":`)
	writeCanonicalString(&buf, env.CompanyID)
	buf.WriteString(`,"occurred_at":`)
	writeCanonicalString(&buf, env.OccurredAt)
	buf.WriteString(`,"payload":`)
	buf.Write(canonicalPayload)
	buf.WriteString(`,"previous_hash":`)
	writeCanonicalString(&buf, env.PreviousHash)
	buf.WriteString(`,"resource_id":`)
	writeCanonicalString(&buf, env.ResourceID)
	buf.WriteString(`,"resource_type":`)
	writeCanonicalString(&buf, env.ResourceType)
	buf.WriteString(`,"sequence":`)
	buf.WriteString(strconv.FormatInt(env.Sequence, 10))
	buf.WriteString(`,"v":`)
	buf.WriteString(strconv.FormatInt(env.Version, 10))
	buf.WriteByte('}')

	exact := buf.Bytes()
	return exact, HashBytes(exact), nil
}

var envelopeV1RequiredKeys = map[string]struct{}{
	"action":           {},
	"actor_collection": {},
	"actor_id":         {},
	"company_id":       {},
	"occurred_at":      {},
	"payload":          {},
	"previous_hash":    {},
	"resource_id":      {},
	"resource_type":    {},
	"sequence":         {},
	"v":                {},
}

// ParseEnvelopeV1 strictly parses and validates a version 1 envelope JSON string.
// It rejects duplicate keys, missing required keys, unknown extra keys, and
// non-canonical encoding.
func ParseEnvelopeV1(raw string) (EnvelopeV1, error) {
	rawBytes := []byte(raw)
	if len(rawBytes) == 0 {
		return EnvelopeV1{}, errors.New("empty hash_input")
	}

	canonical, err := CanonicalizeRawJSON(rawBytes)
	if err != nil {
		return EnvelopeV1{}, fmt.Errorf("invalid canonical hash_input: %w", err)
	}
	if !bytes.Equal(rawBytes, canonical) {
		return EnvelopeV1{}, errors.New("hash_input is not in canonical byte form")
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &top); err != nil {
		return EnvelopeV1{}, fmt.Errorf("hash_input is not a JSON object: %w", err)
	}
	for k := range envelopeV1RequiredKeys {
		if _, ok := top[k]; !ok {
			return EnvelopeV1{}, fmt.Errorf("hash_input missing required key %q", k)
		}
	}

	var env EnvelopeV1
	dec := json.NewDecoder(bytes.NewReader(rawBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return EnvelopeV1{}, fmt.Errorf("decode envelope v1: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return EnvelopeV1{}, errors.New("trailing data after envelope v1")
	}
	return env, nil
}
