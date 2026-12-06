// Package web owns LineLedger's application HTTP boundary beside PocketBase:
// the /api/lineledger route prefix, fail-closed health probes, PocketBase
// readiness checks, and a strict SPA/static handler that accepts any fs.FS.
//
// The package is deliberately independent of authentication and business
// routes. See README.md for route contracts, exclusion rules, and the Vue build
// integration seam.
package web
