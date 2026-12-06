// Package api embeds the hand-authored machine-readable API contract.
//
// The YAML file stays the single source of truth: the v1 adapter reads this
// embed rather than carrying a generated copy or a second specification.
package api

import _ "embed"

// OpenAPIYAML is api/openapi.yaml at build time. old/resources/api keeps the
// Laravel copy for parity checks.
//
// Callers must treat the slice as read-only; it aliases the embedded build
// artifact.
//
//go:embed openapi.yaml
var OpenAPIYAML []byte
