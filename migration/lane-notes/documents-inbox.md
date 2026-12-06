# Documents and inbox lane notes

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-1ee1326c-a83385b1f8134949` (branch
`t3/documents-inbox-port`). Work is uncommitted.

## What works

- Document repository: private folders with nested subfolders, rename, re-parent
  (move), per-folder viewer sharing, recursive delete (files and blobs purged),
  root list with sub/folder file counts, breadcrumb that hides restricted
  ancestor names, and a folder detail page. Any member with the Documents
  section may create a folder. Owners/Admins see and manage every folder; another
  member sees a folder only when they created it or are on its viewer list, and
  may never upload, rename, move, share or delete it unless they manage it.
- Folder files use the existing protected `attachments` collection and the
  existing staff attachment routes. Upload, rename/description edit, download,
  delete and content sniffing all run through the existing attachment plumbing.
- Attachment index: every non-folder attachment in the company (invoices, bills,
  expenses, inbox documents, assets, etc.) newest first, 25 per page, filename
  search, source label/deep-link data, uploader and size, and an editable
  description. Repository-folder files are excluded, as in Laravel.
- Inbox: multipart upload (one inbox item per file), dismissal, index excluding
  dismissed items, review screen with vendor/date/contact/payment account/bank
  line/lines/tax/amount/totals, and promotion to a Draft vendor bill, Draft
  pay-now expense, Draft employee reimbursement, or a posted expense matched to
  an imported bank line (stamping the line and carrying the receipt).
- OCR: the Anthropic Messages client is ported behind Laravel's
  `INBOX_OCR_ENABLED` / `INBOX_OCR_DRIVER` / `INBOX_OCR_MODEL` /
  `INBOX_OCR_TIMEOUT` / `ANTHROPIC_API_KEY` / `ANTHROPIC_BASE_URL` settings and
  each company's `settings.inbox.ocr_enabled`. It is off when either gate is
  closed. It uses forced tool use for structured output, converts major units
  to cents, drops empty tax lines, maps tax labels/rates to recoverable purchase
  tax codes, suggests an active vendor contact, and resolves a category from
  contact default/history, matched bank descriptions, then the AI classifier.
  The HTTP client is time-bounded and reads at most 8 MiB of response; the file
  read is bounded by `INBOX_MAX_KILOBYTES` (10 MiB default). A failure leaves the
  item in Needs review with `ocr_error` and never rejects the document.
- Inbound email: `POST /inbound-email/{token}` resolves a company by its opaque
  routing token, refuses when inbound email is disabled or no signing secret is
  configured (404), verifies `X-Inbound-Signature` as HMAC-SHA256 over the exact
  raw body with `hmac.Equal` (constant time; 403 on missing/mismatch), requires
  the From address to be an active, unrevoked member of that company (403), then
  stages each allowed attachment as an Email inbox item and queues the same OCR
  job as an upload. Names are sanitised, the extension allowlist is enforced,
  content is sniffed (HTML/SVG/executable masquerading is never stored), and the
  provider's content type is not trusted.
- Inbox email settings: `GET/PUT /api/lineledger/settings/inbox-email` show the
  remembered company, inbound switch, forwarding address, inbound domain state,
  and per-company OCR switch. Enabling mints a 40-character opaque token; rotate
  replaces it; both write the Laravel security events
  `inbound_email_setting_changed` and `inbound_email_token_rotated`. Only an
  owner/admin (UpdateCompany permission) can read or mutate it; a member with no
  remembered company gets the same "select an organization" empty page.
- Promotion runs through the normal ledger save/post primitives. Contact kinds,
  active/selectable accounts, purchase tax codes, tax overrides, currency
  resolution, due-date/terms, period lock dates, filed tax periods (bank match
  posts), foreign-currency guards and idempotency all apply. The source
  attachment is re-pointed at the created bill/expense and stays linked; the
  inbox item keeps `promoted_document_type`/`promoted_document_id`.
- At-most-once promotion: the item is claimed with one conditional UPDATE
  (`status != 'promoted'`), and the ledger write carries a stable per-item
  idempotency key. Concurrent promotions create one draft and the other gets
  422. A retry after a simulated crash between the ledger commit and the item
  stamp replays the same draft instead of creating a second one. A bank line
  that is already recorded refuses before any expense is saved.
- Vue screens: Documents list, folder detail (upload, file edit, share, rename,
  subfolder, delete), attachment index (search/pagination/description), inbox
  list (upload/dismiss/review), inbox review (all document types, line/tax/total
  editing, preview), and inbox email settings. They use the real staff bearer
  token and the routes above.

## What does not work / limits

- The Vue inbox upload uses a file picker, not drag-and-drop wiring. The API and
  validation are the same as an upload; only the client gesture differs.
- The Vue folder screen has no explicit "move" control. The API supports
  `parent_id` (and the server rejects cycles), matching the Laravel screen, which
  also had no move control on that page; rename/share/parent updates are fully
  server-tested.
- A promotion crash retry by a *different user* is not idempotent because the
  ledger idempotency receipt is scoped to the actor. The same user retry replays;
  a different user after a crash can create a second draft if the item is still
  claimed. The UI does not offer that path after a successful promotion.
- Folder file "move" between folders is not a separate action (Laravel has none
  either): a file belongs to its folder and is deleted with it.
- The inbound email client expects Postmark-style JSON (`From`,
  `Attachments[].Name/ContentType/Content`, plus lowercase variants). Other
  provider shapes are not translated.
- The OCR/client and classifier only speak the Anthropic Messages tool-use API.
  No OpenAI/other extractor is wired.
- The port-wide company two-factor *enrolment* middleware
  (`EnforceTwoFactor`, a redirect that asks owners/admins to enable 2FA when a
  company requires it) is not implemented on any route yet. These pages inherit
  that pre-existing gap; they add no step-up of their own, matching Laravel's
  settings/inbox-email page, which is not behind `2fa.confirm`.
- Live rehearsals against a provider or real Anthropic endpoint were not run
  (postponed by the brief). Tests use local fake servers only.

## Laravel differences (all deliberate, none weaken a gate)

1. **Replay protection.** Laravel verifies the signature but has no replay
   storage, so the same signed body stages the same attachments again. The port
   stores one receipt per HMAC digest (`ll_inbound_email_receipts`, unique) in
   the same transaction as the staged items. A byte-identical replay returns
   `{"received":true,"staged":0}` and changes nothing.
2. **Rate limit.** Laravel's inbound route is unthrottled. The port applies a
   fixed-window per-source-IP limit (`INBOUND` config, 60/min default) and
   answers 429. This is an added protection, not a new path.
3. **Inbound size and attachment limits.** Laravel checks the extension and
   silently skips bad base64, but does not bound an individual attachment or the
   count; the port caps the raw body (64 MiB), each decoded attachment
   (`INBOX_MAX_KILOBYTES`, 10 MiB default) and the attachment count (25), and
   answers 413 before writing anything. A skipped/invalid attachment still
   yields `staged:0` with 200, as Laravel does.
4. **Inbound content sniffing.** Laravel trusts the provider's `ContentType` and
   the filename extension. The port records the sniffed canonical type
   (`application/pdf`, `image/png`, ...) and refuses a renamed HTML/SVG file.
5. **Inbound sender membership.** Laravel joins `company_members` through the
   users relation. The port requires the membership row to be `active = true`
   and `revoked_at = ''`; a revoked member can no longer inject mail.
6. **OCR error retention.** Laravel's `ProcessInboxItem` writes `ocr_error` on a
   service failure and then overwrites it with null before saving. The port
   keeps the error code (`request_failed`, `http_500`, `storage_unavailable`,
   ...) and still lands the item in Needs review for manual entry.
7. **Sanitised inbox filenames.** Laravel stores the client's raw original name
   on the inbox item (the attachment service sanitises its own copy). The port
   sanitises before both, so path components/control characters cannot reach the
   item or download header.
8. **Bill tax overrides.** Laravel's bill lines carry `tax_override_cents`. The
   Go bill line input gained optional `tax_override_cents` and
   `secondary_tax_override_cents` (only applied when the matching tax code is
   present) so a bill promotion carries the exact OCR tax; without an override
   the code's computed tax is used, as before.
9. **Promotion occurrence.** Laravel only checks `status === Promoted` and wraps
   the work in a framework transaction. The port adds the atomic claim and the
   idempotent ledger key described above. The created document, statuses and
   attachment re-pointing are the same.
10. **Inbox file rename endpoint.** The folder file editor uses a folder-scoped
    `PUT /documents/folders/{id}/files/{attachmentId}` so a shared viewer cannot
    rename another member's file. Laravel gates the same operation on the folder
    policy; the URL shape is a port-specific REST detail.
11. **Repository extension list.** The folder upload path accepts Laravel's
    wider document list (pdf/images, Word/Excel, CSV/TXT, PowerPoint and
    OpenDocument), while ordinary transaction attachments keep Laravel's
    narrower list. Extra types are content-checked (Office archives, ODF
    mimetype, NUL-free text) and always download, never inline.
12. **Category description history.** The deterministic category fallback for a
    vendor with no contact history queries prior categorized bank descriptions
    with a direct substring match. Laravel runs normalized-description and
    merchant-key passes; the result is the same class of suggestion, but the
    matching is less fuzzy. The contact default/history paths are equivalent.
13. **Inline downloads.** The existing attachment download route now honours
    `?inline=1` only for PDF/PNG/JPEG/GIF/WebP, with `X-Content-Type-Options:
    nosniff` and `Cache-Control: no-store`, matching Laravel's safe-type list.
    All other types always download.

## Authentication/authorization changes

- `web.documents.*` (index/show/attached-index) and all folder mutations:
  staff audience + `documents` section. Owners/Admins bypass folder privacy;
  other members need creator/viewer visibility. Upload/rename/share/delete
  additionally require folder management. No existing section rule changed.
- `web.inbox.*`: staff audience + `inbox` section, same as Laravel's
  `Section::Inbox` route mapping.
- `web.inbound-email.ingest`: provider/public route with the per-company token +
  HMAC + sender membership model above. No session, CSRF, or section check.
- `web.inbox-email.edit`: remembered company + `company:update`
  (owner/admin). Accountants and custom members get 403. No two-factor step-up
  (Laravel's page has none; the global Laravel `EnforceTwoFactor` is an
  enrolment nudge, not a step-up, and the port has not ported that enrolment
  middleware for any route).
- The new ledger methods `SaveInboxBill`, `SaveInboxReimbursement` and
  `SaveInboxExpense`, plus `MatchInboxBankLine`, authorize the **Inbox** section
  and reuse the ordinary save/post internals. This intentionally lets an
  Inbox-only member create the drafts Laravel's inbox page lets them create;
  the reimbursement path skips Laravel's separate Employees check because
  Laravel's promotion action never performs one. Bill/payment/expense/report
  routes themselves are unchanged.
- Generic attachment routes now accept `document_folder` and `inbox_item`
  attachables. Folder files require the folder view policy (download/list) or
  folder management (upload/delete); inbox files require Inbox or Documents on
  download. This is the same record-carrying gate Laravel's AttachmentAccess
  applies; the pre-existing sections for other document types are untouched.
- Contact merge now re-points `inbox_items.suggested_contact`, matching every
  other contact relation; no access change.

## New tables and secrets

New collections (all locked/native rules nil; reached only through Go routes):

| Table | Holds secrets? | Notes |
| --- | --- | --- |
| `document_folders` | No | Company folder names, parent relation, viewer membership record ids, creator, soft-delete. |
| `inbox_items` | No credentials; contains document metadata, sender email addresses, OCR extracts and error text | Staged receipt/bill items, status, promoted document pointer, created-by user. Treat as private tenant data. |
| `ll_inbound_email_receipts` | No secret material | One per inbound HMAC digest; a replay guard. Contains the digest, sender email, staged count and timestamp. Security-sensitive but not a credential store. |

Existing table change: `companies` gained `inbound_email_token` and
`inbound_email_enabled`. **`inbound_email_token` is a secret bearer routing
token** (anyone who knows it can attempt delivery; sender membership is still
required). `inbound_email_enabled` is not secret. The token is never returned by
the settings API, only the composed forwarding address. A partial unique index
allows every company that never enabled inbound mail to keep an empty token.
`attachments` now also stores `document_folder` and `inbox_item` attachable
types; no new file-bearing collection.

## Mutation testing (copy outside the worktree)

A copy at
`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/documents-inbox-mutation`
was used. Each mutation was applied alone and the focused test rerun.

| Safeguard broken | Test that failed |
| --- | --- |
| HMAC compare replaced with comparison against itself | `TestInboundEmailSignedIngestReplayAndLimits` (forged signature became 200) |
| Replay receipt unique-conflict handling disabled | `TestInboundEmailSignedIngestReplayAndLimits` (replay 500) |
| Folder visibility predicate forced true | `TestDocumentFolderPrivacyAndSectionGates` (private folder leaked) |
| Folder management check skipped on attachment writes | `TestDocumentFolderPrivacyAndSectionGates` (viewer upload became 201) |
| Promotion claim allowed an already-promoted item | `TestInboxUploadProcessReviewPromotionDownloadAndReplay` (second promotion 201) |
| Promotion idempotency key blanked | `TestInboxUploadProcessReviewPromotionDownloadAndReplay` (retry made bill 2) |
| Inbound size/attachment-count checks removed | `TestInboundEmailBodyLimitAndRateLimit` (oversized answer 403/200, not 413) |
| Inbound sender membership check bypassed | `TestInboundEmailWrongCompanySenderAndMissingSecret` (wrong company 200/staged) |
| Inbound rate limiter removed | `TestInboundEmailBodyLimitAndRateLimit` (third request 200) |
| Content sniffing bypassed for PDF | `TestInboxUploadRejectsUntrustedFiles` (HTML renamed .pdf became 201) |
| Inbox item lookup lost its company filter | `TestDocumentsInboxNeighbourRecordsStayIsolated` (neighbour item returned 200) |
| Settings UpdateCompany permission removed | `TestInboxEmailSettingsOwnerOnlyRotationAuditAndOcrToggle` (accountant 200) |
| Tax-code mapping disabled | `TestInboxOcrFakeServerExtractionTaxMappingAndSuggestions` (mapped code 0) |
| Company OCR toggle ignored | `TestInboxOcrCompanyToggleKeepsDocumentsHome` (1 outbound call) |

Every mutation was reverted from the main worktree files after the run; the
mutation copy is not part of this worktree.

## Check results

All commands were run from the worktree. Exit codes were read directly from the
commands (the full test wrote to `/tmp/go-test-documents-inbox-4.log`).

| Command | Result |
| --- | --- |
| `gofmt -l cmd internal migrations` | exit 0, no files listed |
| `go vet ./...` | exit 0 |
| `go test ./... -count=1 -timeout=60m` | exit 0, every package ok (52.6s for `internal/web/postingtest`, 88.6s for `internal/ledger`, 30.1s for `migrations`) |
| `go test ./internal/web/postingtest ./internal/ledger ./migrations -count=1 -timeout=30m` (rerun after the last edit) | exit 0 |
| `go test -race ./internal/web/postingtest -run 'TestInbox|TestDocumentFolder|TestInboundEmail|TestAttachmentIndex|TestDocumentsInbox' -count=1 -timeout=30m` | exit 0 (187s) |
| `go test ./cmd/lineledger -run TestServeStarts -count=1 -timeout=10m` | exit 0 |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger` | exit 0, "No vulnerabilities found." |
| `npm test` (web) | exit 0, 113 files / 588 tests |
| `npm run typecheck` (web) | exit 0 |
| `npm run build` (web) | exit 0 (chunk-size warning only) |
| `python3 migration/check_parity_manifest.py` | exit 0, PASS |
| `python3 migration/check_schema_map.py` | exit 0, "Schema map valid: 158 tables, 144 models, 63 mapped posting columns." |
| `git diff --check` | exit 0 |

An earlier full run failed `TestContactMergeCoversEveryContactRelation` because
`inbox_items.suggested_contact` was missing from the merge catalogue. The
relation was added to `contactReferenceColumns` and the full suite, the focused
suite and the race run all pass afterwards.

## Mutation-test mechanics

The copy was created with `rsync` excluding `.git`, `web/node_modules`,
`storage` and `vendor`. Each mutation was applied to the copy only, the focused
test was run there, and the mutated file was restored from this worktree before
the next mutation. No mutation is present in this worktree.
