# PocketBase primitive proofs (migration plan work item 02)

This directory is a disposable integration proof harness for the PocketBase migration plan. It is **not production scaffolding**: every file is a Go test or test helper, and it creates and deletes its own data directory. No PHP, Laravel, migration, or application files are touched by this work.

## Pinned environment

| Item | Value |
|---|---|
| Module | `github.com/compdani/lineledger` |
| Go | `1.27.3` (declared in `go.mod`; the local host had Go 1.26.5, so `GOTOOLCHAIN=go1.27.3` auto-downloaded the pinned toolchain) |
| PocketBase | `ganigeorgiev.com/pocketbase/pocketbase v0.42.3` |
| Database | PocketBase's bundled SQLite via the module's native defaults |
| Platform used for recorded results | macOS arm64, Apple M5 Pro |
| Fixtures | Synthetic only (names, emails, amounts, files, and tenants are fabricated) |

## Run

```sh
GOTOOLCHAIN=go1.27.3 go test ./internal/pbproof -v -count=1
GOTOOLCHAIN=go1.27.3 go test ./internal/pbproof -run '^$' -bench BenchmarkTenantScopedLedgerScan -benchtime=20x
gofmt -l internal/pbproof
GOTOOLCHAIN=go1.27.3 go vet ./internal/pbproof
```

## Harness

`tests.NewTestApp()` from the pinned PocketBase module clones its sample data directory into a temporary directory per test and installs `tests.TestMailer`. The harness then:

- builds proof collections with the native `core.NewAuthCollection`/`core.NewBaseCollection` APIs and native field types;
- starts the real native router with `apis.NewRouter(app)` and drives it with `httptest` requests through `router.BuildMux()`;
- uses native routes only for auth, verification, reset, record list/view, expansion, file tokens, and protected file downloads;
- captures all outbound mail in memory with `tests.TestMailer`;
- calls `app.Cleanup()` after each test, deleting the temporary data directory.

The tests use unique collection names (`llproof_*`) so they do not collide with the upstream sample collections. The schema is intentionally small and disposable.

### Proof collections

| Collection | Purpose |
|---|---|
| `llproof_staff` | Staff auth collection. Password + OTP + MFA enabled; `AuthRule` requires `verified = true && active = true`; 8-hour auth tokens. |
| `llproof_portal_customer` | Separate portal auth collection. Password disabled, OTP enabled, no MFA; `AuthRule` requires `verified = true && active = true && contact_linked = true`; 1-hour tokens. |
| `llproof_companies` | Tenant root with a multi-relation `members` field. List/view rules require the live auth record to be active, verified, and a member. |
| `llproof_company_members` | Join collection with unique `(company, user)` and a live `active` flag. Users can only list/view their own active rows. |
| `llproof_documents` | Tenant-scoped records with a protected file field. List/view rules traverse `company.members.id`. All writes are locked (superuser only). |
| `llproof_notes` | Owner-visible records used to prove that `expand` is independently filtered by the expanded collection's rule. |
| `llproof_journals` / `llproof_outbox` | Mock ledger and outbox used for transaction rollback and concurrent posting proofs. Both are locked to superusers. |
| `llproof_counters` / `llproof_ledger_entries` | Counter contention and synthetic ledger scan workloads. |
| `llproof_limits` | Auth-creatable collection used to observe native field and query limits. |

## Executable proof matrix

| Plan requirement | Test | Result |
|---|---|---|
| Verified staff password + OTP MFA | `TestStaffPasswordAndOTPMFA` | Pass |
| Unverified/inactive staff cannot start sign-in | `TestStaffPasswordAndOTPMFA` | Pass |
| OTP requires a password-first MFA challenge for the same staff record | `TestStaffPasswordAndOTPMFA` | Pass |
| OTP/MFA reuse is rejected sequentially | `TestStaffPasswordAndOTPMFA` | Pass |
| Concurrent OTP/MFA redemption | `TestStaffConcurrentMFACompletion` | Pass with a recorded upstream gap (see below) |
| Native portal OTP-only auth in a separate collection | `TestPortalOTPOnlyAndCollectionSeparation` | Pass |
| Staff and portal identities and tokens are separate | `TestPortalOTPOnlyAndCollectionSeparation` | Pass |
| Unknown portal email returns a dummy response and no mail | `TestPortalOTPOnlyAndCollectionSeparation` | Pass |
| Mailbox verification does not grant access without eligibility | `TestPortalOTPOnlyAndCollectionSeparation` | Pass |
| Native verification request/confirm | `TestNativeVerificationAndPasswordReset/verification` | Pass |
| Native password reset request/confirm | `TestNativeVerificationAndPasswordReset/password_reset` | Pass |
| Canonical HTTPS mail links | `TestNativeVerificationAndPasswordReset` | Pass |
| Password change invalidates old auth and reset tokens | `TestNativeVerificationAndPasswordReset/password_reset` | Pass |
| Per-record token-key rotation (logout-all) | `TestStaffPasswordAndOTPMFA`, protected-file rotation subtest | Pass |
| Collection auth-secret rotation invalidates all tokens | `TestStaffPasswordAndOTPMFA` | Pass |
| App-user `auth-refresh` denial at the request hook | `TestStaffPasswordAndOTPMFA`, `TestPortalOTPOnlyAndCollectionSeparation` | Pass |
| Tenant-filtered list/view/relation filter | `TestTenantRulesListViewModelExpandAndProtectedFiles/list`, `/view` | Pass |
| Expand filtering | `TestTenantRulesListViewModelExpandAndProtectedFiles/expand` | Pass |
| Protected file token access | `TestTenantRulesListViewModelExpandAndProtectedFiles/protected_files` | Pass |
| Membership revocation applies to existing tokens | `.../membership_revocation_is_live` | Pass |
| Deactivation blocks existing tokens at access time | `.../deactivation_blocks_existing_tokens` | Pass |
| Native write rules stay locked | `TestNativeWriteLocksAndTokenCollectionConfusion` | Pass |
| Journal + outbox rollback | `TestTransactionRollbackJournalAndOutbox` | Pass |
| Concurrent writers do not lose updates | `TestConcurrentWriterSerialization` | Pass |
| Concurrent duplicate idempotency keys create one journal/outbox | `TestConcurrentDuplicatePostingKeys` | Pass |
| Native field/query limits | `TestNativeFieldAndQueryLimits` | Pass |
| OTP retry limit | `TestOTPAttemptRateLimit` | Pass |
| Representative tenant ledger scan | `TestRepresentativeTenantLedgerScan` | Pass |
| Ledger scan benchmark | `BenchmarkTenantScopedLedgerScan` | Pass |

## Recorded results

### Full test run

```text
ok  github.com/compdani/lineledger/internal/pbproof  3.419s
```

All tests passed. Representative logs from a passing verbose run:

```text
concurrent MFA statuses: [400 200]
unretried writers: successes=12 failures=0 counter=12
retried writers: all 12 committed, counter=24
concurrent duplicate postings: successes=1 rejected=7
ledger scan: rows_per_company=25000 total_rows=50000 groups=20
ledger scan timings: min=10.190542ms median=10.49725ms max=10.599917ms
seed timings: company_a=52.467916ms company_b=69.853875ms
data.db size after seed: 7188480 bytes (6.86 MiB)
query plan:
SEARCH llproof_ledger_entries USING INDEX idx_llproof_ledger_company_account_date (company=?)
```

### Benchmark

```text
BenchmarkTenantScopedLedgerScan-18  20  9319540 ns/op  7616 B/op  146 allocs/op
```

The benchmark seeds 25,000 synthetic rows in one company, then repeatedly runs a parameter-bound company/date aggregate grouped by account. It is a bounded local measurement, not a production load test.

### Validated native limits

| Limit | Observed value | Evidence |
|---|---|---|
| List page size | `perPage` is capped at **1000**; a request for 5000 returns `perPage: 1000`. Default is 30. | `TestNativeFieldAndQueryLimits/list_perPage_is_capped` |
| Filter length | More than **3500** characters returns HTTP 400. | `TestNativeFieldAndQueryLimits/filter_length_is_capped` |
| Number field integer mode | `OnlyInt` rejects `1.5` with `validation_only_int_constraint`. | `TestNativeFieldAndQueryLimits/number_field_precision_and_bounds` |
| Number safe-integer bound | `9007199254740991` (2^53−1) is accepted; `9007199254740992` is rejected by an explicit `Max` with `validation_max_number_constraint`. | Same test |
| Number boundary behavior | PocketBase's `NumberField` is float64-backed. Without an explicit `Max`, values above 2^53−1 can round before validation. Always set a bounds guard. | Same test |
| Text max length | A 21-character value against `Max: 20` returns `validation_max_text_constraint`. | Same test |
| OTP length | The harness configures the native 8-digit OTP. | `TestStaffPasswordAndOTPMFA` |
| OTP attempt limit | Five wrong `auth-with-otp` attempts return HTTP 400; the sixth returns **HTTP 429** even with global rate limits disabled (native per-record `@pb_otp_*` rule: 5 requests / 180 s). | `TestOTPAttemptRateLimit` |
| MFA/OTP windows | Configured at 300 seconds each; the native defaults are 600 s (MFA) and 180 s (OTP). | Schema in `harness_test.go` |
| Staff token lifetime | 8 hours; the token contains no `iat`, so issue time must be derived as `exp − configured lifetime`. | `TestStaffPasswordAndOTPMFA` |
| Portal token lifetime | 1 hour; same no-`iat` behavior. | `TestPortalOTPOnlyAndCollectionSeparation` |
| File token lifetime | 300 seconds; protected file token is collection/record-scoped and includes the record `tokenKey`. | Schema and file subtests |
| Verification/reset token lifetimes | Native defaults retained: 1 day for verification, 30 minutes for reset. | Schema in `harness_test.go` |

### Concurrency results

- **12 unretried concurrent counter transactions** all committed and the final counter was 12. PocketBase's SQLite connection uses `busy_timeout(10000)` and WAL; no lost updates were observed. The test tolerates busy errors but asserts that the final value equals the number of successful commits.
- **12 concurrent transactions with bounded retry** all committed and the counter reached 24. This proves serialization is available with a retry policy.
- **8 concurrent postings with the same idempotency key** produced exactly 1 journal and 1 outbox row; the other 7 were rejected by the unique indexes. This is the intended one-posting-per-source/idempotency behavior.
- **Transactional rollback** was proven for: explicit failure after both writes, outbox validation failure after the journal write, and outbox unique-constraint failure after the journal write. In all three cases the journal row count remained 0. A successful transaction persisted both rows.

## Gaps and limitations

1. **Concurrent MFA redemption is not atomic upstream.** In 15 repeated two-request trials, one trial returned HTTP 200 for **both** concurrent uses of the same OTP + MFA challenge. Sequential reuse is reliably rejected, but the native read/validate/delete sequence is not a single atomic consume. The application boundary must serialize final staff MFA completion or add its own transactional single-use guard; do not rely on native concurrency alone. `TestStaffConcurrentMFACompletion` logs `[GAP]` when it observes this and otherwise passes.
2. **Verification confirmation is idempotent, not single-use.** `confirm-verification` returned 204 twice for the same still-valid token. Verification tokens remain valid until expiry (1 day by default). Treat the UI action as idempotent and strip the token from the URL; do not treat verification tokens as one-time secrets.
3. **OTP auth marks the mailbox verified even when the AuthRule denies access.** An inactive/unlinked portal record becomes `verified = true` after a valid OTP attempt but still receives no token. A verified flag is proof of mailbox control, not authorization. Eligibility must stay in a server-controlled field or relation checked by the AuthRule and every custom route.
4. **`@request.auth.active` works as a live access check, but only when every rule includes it.** Existing tokens remain cryptographically valid after deactivation; the test's document/company/membership rules include `@request.auth.active = true`, so access is blocked immediately. A rule that omits that predicate will continue to admit the old token. There is no global "deactivated" check in PocketBase.
5. **Multi-relation matching needs `.id` in the pinned version.** In this version, `company.members ?= @request.auth.id` did not match a multi-relation of record IDs, while `company.members.id ?= @request.auth.id` did. The proof schema uses the `.id` form. Relation-rule expressions should be exercised against the exact pinned version, not assumed from older examples.
6. **Portal contact linking is modeled as a server-controlled boolean.** The real plan requires an internal link record per eligible tenant/contact, with revocation and token-key rotation. The proof's `contact_linked` field demonstrates the native AuthRule gate only; the link model and ambiguity/reconciliation workflow remain item 11/12 work.
7. **Protected files are limited by what a native ViewRule can express.** A file token is only mintable for an auth record; the built-in protected-file download then checks the file record's ViewRule. A protected file on a base collection therefore depends on the auth user satisfying that ViewRule. Sensitive attachments whose policy cannot be expressed declaratively still need Go download routes that reauthorize each request, as the plan specifies. File token expiry, deletion, and S3 storage were not exercised.
8. **Use only `txApp` inside `RunInTransaction`.** During development, a probe that wrote through the parent app inside the transaction callback blocked indefinitely against the open write transaction and was removed; it is not a supported pattern. The executable proof only uses `txApp`, which is what the plan requires.
9. **PocketBase v0.42.3 has an upstream cron shutdown race.** The proof harness disables the scheduler's automatic start because these tests exercise HTTP and data behavior. The app executable uses a local managed clock as a mitigation. Keep the upstream fix and a production-shaped scheduler drill in the [release gate](../../docs/pocketbase-parity-checklist.md#what-is-missing-before-release).
10. **`tests.NewTestApp` is an upstream test helper, not a public API.** It clones PocketBase's sample data and applies all bundled migrations. It is suitable for these disposable proofs but is not a fresh-install proof. The executable and setup checks cover a blank install and local operator bootstrap. Real SMTP and off-host restore remain deployment gates.
11. **Not yet exercised here:** request/confirm email change, login alerts, account suspension via superuser tooling, MFA/OTP expiry edges, file token expiry, general password/API rate limiting, native batch behavior (the plan disables it), superuser bypass, audit-chain integrity, durable outbox/job workers, real SMTP delivery, backups/restore, and any production load profile.
12. **The benchmark is local and synthetic.** It shows the expected index path and a small single-tenant aggregate cost, not the supported production workload or the secured QuickBooks rehearsal required by item 00/66.

## Files

| File | Contents |
|---|---|
| `harness_test.go` | Ephemeral app, native collections/rules, captured mail, HTTP helpers, staff/portal sign-in flows. |
| `auth_test.go` | Staff password+OTP MFA, concurrent MFA characterization, portal OTP-only separation, verification/reset, OTP rate limit. |
| `access_test.go` | Tenant list/view/filter/expand, protected files, membership revocation, deactivation, write locks, token collection confusion. |
| `transaction_test.go` | Journal/outbox rollback, concurrent writer serialization, concurrent duplicate idempotency keys. |
| `scan_test.go` | Synthetic ledger seeding, indexed scan, query plan, benchmark. |
| `limits_test.go` | `perPage`, filter length, number/text field limits. |

No commit was created. Ownership of this work item is limited to the root `go.mod`/`go.sum` and `internal/pbproof/`.
