# Lane notes: site administration and support

Worktree: `/Users/dani/.t3/worktrees/lineledger/t3-4072d6b0-94ab5146fe72dfd0`
Branch: `t3/admin-support-operations` (uncommitted, as requested)
Scope: `web.admin.*`, `web.support.*`, `feature.admin-support-operations`,
`job.command.security.monitor`, `job.command.ops.monitor-failed-jobs`,
`job.command.storage.check`, `job.schedule.security.monitor`,
`job.schedule.ops.monitor-failed-jobs`, and the outbound-mail part of
`feature.integrations-mail`.

## What works

### Site-admin privilege and route gate

- `internal/admin` owns the console: dashboard, users, companies, security,
  site settings, mail and support.
- Every admin request reloads the live staff account and requires
  `site_admin = true`, `verified = true`, `active = true`, `disabled_at = ''`,
  plus a fresh email-OTP two-factor step-up for the bearer token. A non-admin
  gets the same uniform 404 as Laravel's `EnsureSiteAdmin`. A site admin without
  a step-up gets 403 "Confirm your identity to continue."; the SPA sends them to
  the shared `/two-factor-confirm` screen.
- `GET /api/lineledger/me` now reports `site_admin: true` so the SPA can show
  the portal link. It never makes the user a company member: an admin still
  needs an ordinary membership to read a tenant's books.
- Site admin is granted only through `lineledger admin:provision` (first admin)
  or `POST /api/lineledger/admin/users/{id}/site-admin` by an existing admin.
  The users collection API rules still pin `site_admin`, `active`, `verified`,
  `disabled_at`, `disabled_by` and `disabled_reason`; registration, invitations,
  profile updates, backups and MCP cannot set them.
- The route table is exported as `admin.RegisteredAdminRoutes()`. One Go test
  compares it to a literal list, so a new admin route fails until it is added
  and exercised. Every listed route is then tested anonymous, as staff, company
  owner, real API key, opaque OAuth-style token, customer portal, employee
  portal, unverified site admin, disabled site admin and a site admin without
  step-up.

### Users

- Search/filter list (all, active, disabled) with company counts.
- Edit name/email; a changed email clears verification (Laravel behaviour).
- Mark email verified, resend the native verification email, send the native
  password-reset link, reset pending two-factor challenges.
- Grant/revoke site admin; the last usable site admin cannot be removed.
- Disable/enable with optional reason. Disabling refuses self and the last
  usable site admin, rotates the auth token key (existing sessions stop),
  deletes pending OTP/MFA challenges, revokes every API key the user minted in
  every company, inactivates their OAuth/MCP access and refresh tokens, and
  pauses their scheduled report emails. Enabling does **not** restore those
  credentials. Every action writes an attributed `security_events` row.

### Companies

- Directory including deleted companies, search by name/slug, owner and member
  counts.
- Detail is identity only (slug, owner, created, country, payroll override); no
  tenant books are read. A site admin who is not a member still gets 404 from
  the tenant routes (tested over HTTP).
- Payroll override writes `payroll_admin_enabled_at` / `_by` and is honoured by
  `access.SectionEnabled` and the reporting catalog.
- Soft delete sets `deleted_at`, clears every `users.current_company` pointer
  aimed at it, and keeps memberships so restore is lossless. Restore clears the
  timestamp. Both are audited with the actor. A deleted company's API key and
  scheduled worker principal stop authenticating immediately.
- Purge requires the company to be soft-deleted and the exact name typed. It
  removes tenant rows (including memberships, documents, attachments and their
  stored files), clears platform references (support tickets, security events)
  and removes the company. It is audited after the delete commits. A company
  with `ll_audit_rows` is refused with 409: that hash chain is append-only by
  design and a dedicated audited archive/purge is still deferred (see
  `internal/audit`).

### Site settings and mail

- Registrations, maintenance mode and section kill switches are saved in
  `site_settings` and take effect immediately. Settings can never be disabled.
  Maintenance blocks normal staff over HTTP with 503 and lets a site admin
  through; disabled sections disappear from tenant navigation and section
  gates. Changes are audited.
- SMTP settings are read/written through PocketBase's native settings store.
  The password is write-only: responses expose `has_password`, never the value.
  Blank keeps the saved password. A test email goes to the signed-in admin.
  With SMTP disabled, messages are recorded as `logged` (Laravel's log mailer
  behaviour) and the log line contains only recipient and subject.
- Support notifications and operator alerts share the SMTP outbox path. Every
  message is a durable `ll_outbox` intent, deduplicated per recipient, and
  delivery rechecks that the recipient is still eligible. Operator alerts also
  recheck the underlying window; an aged-out window is marked
  `rechecked:clear`, a demoted admin `rechecked:ineligible`.

### Support desk

- Staff list/create/show/reply. A user sees only their own tickets; another
  user's ticket, and a ticket from another company, both answer 404. A reply
  moves it back to open and notifies every enabled, verified site admin.
- Admin queue (open first, unread counts, search/status filter), thread, reply
  (moves to answered and emails the owner) and mark resolved. Opening a thread
  marks the other side's messages read, like Laravel.
- Bodies are returned as plain text; the Vue thread uses text interpolation, so
  staff HTML never renders. Subjects reject CR/LF and control characters, and
  the mail composer rejects header line breaks.
- `SUPPORT_ENABLED=false` closes the staff desk (404) but existing tickets stay
  readable in the admin console, matching Laravel.
- There are no support attachments because Laravel's support models have none.

### Provisioning, monitors and storage check

- `lineledger admin:provision --name --email --password` creates the first
  site admin (verified, active) or promotes an existing account. It refuses if
  any site admin already exists, runs in one transaction, never prints the
  password, and writes a `site_admin_provisioned` security event.
- `lineledger security:monitor [--window N] [--no-alert]` and
  `lineledger ops:monitor-failed-jobs [--window N] [--no-alert]` run the same
  detectors as the hourly schedules and exit non-zero on findings.
- Alerts fall back to every enabled, verified site admin when no operator
  address is configured (Laravel `AlertRecipients`). They are queued once per
  window and recipient; the handler rechecks at send.
- `lineledger storage:check [--skip-probes]` proves the data directory,
  PocketBase filesystem and backup directory with write/read/delete probes and
  reports attachment/logo/backup references that do not resolve.

## What does not work / known limits

- Company purge with an immutable audit chain returns 409. Laravel can purge
  because its audit table cascades from the company row; the port's
  `ll_audit_rows` trigger deliberately rejects every direct delete, so a
  dedicated audited archive/purge remains deferred.
- The user `locale` field and the interface-language selector are not ported
  (US-only, English-only).
- Company search does not include `legal_name`; the port has no such column.
- Laravel's personal-company fallback does not exist. Soft-deleting a company
  clears affected `current_company` pointers instead of moving members to a
  personal company.
- Saving mail settings uses PocketBase's settings store. There is no runtime
  `MAIL_*` environment fallback separate from those settings.
- `storage:check` does not probe public-bucket exposure: the port serves every
  upload through authenticated Go routes and has no public disk.
- Support notification recipients are filtered to enabled, verified site
  admins; Laravel's `User::where('site_admin', true)` would also mail a disabled
  admin. This is deliberate hardening.
- Admin "re-send verification" and "send password reset" return 422 with
  `mail_unconfigured` when SMTP is not set up, instead of pretending the mail
  was queued. Support/operator outbox messages are still recorded as `logged`.
- The first public registration does **not** become site admin. Laravel
  bootstraps that way; the port keeps the public signup unprivileged and uses
  the console command instead. This is an intentional, safer difference.

## Laravel differences

- Laravel's `EnsureSiteAdmin` redirects a 2FA-less admin to enrol; the port's
  staff sign-in always requires email MFA, and the console additionally requires
  a fresh email-OTP step-up. An unstepped admin gets a 403 for the SPA to route
  to confirmation instead of a redirect.
- Laravel uses `password.confirm` for the admin group; the port reuses the
  existing email-OTP `RequireTwoFactorConfirmed` gate (same 15-minute window).
- "Reset 2FA" clears pending native MFA/OTP challenges and refuses the last
  usable site admin; the port has no permanent TOTP secret to reset.
- Security dashboard API-key activity is counted from `ll_audit_rows`
  (`api_key.created` / `api_key.revoked`) because the port records key changes
  there, not as security events.
- Monitor windows are hourly buckets (`ll_jobs` schedule payload) rather than
  Laravel's arbitrary "now minus N minutes"; `--window` adjusts the lookback.
- Support ticket IDs are PocketBase opaque ids, not Laravel integers.

## Authentication changes (report every one)

1. `GET /api/lineledger/me` adds the read-only `site_admin` boolean. No other
   field or access rule changed.
2. `lineledger admin:provision` can set `site_admin`, `verified` and `active` on
   the first admin (existing or new) when no site admin exists. It is console
   only; the HTTP API cannot invoke it.
3. Admin user edit clears `verified` when the email changes, matching Laravel.
4. Admin "mark email verified" sets `verified`.
5. Admin disable rotates `tokenKey` (all sessions/tokens invalid), revokes API
   keys and inactivates OAuth/MCP tokens; enable does not restore them.
6. New admin routes require the live site-admin flag and a fresh email-OTP
   step-up. Emailed codes are only a second/step-up factor; no admin action
   accepts an emailed code in place of a password.
7. The `disabled_by` user field is server-managed. No existing rule was
   weakened; the new admin collections are locked to Go routes.

## New tables / fields

- `support_tickets`: **not company-owned** (platform ticket owned by a user;
  `company` is triage context only). No secrets.
- `support_ticket_messages`: **not company-owned** (child of a ticket). No
  secrets; holds customer/staff free text.
- `users.disabled_by` (new field): not a secret.
- `companies.payroll_admin_enabled_at` / `payroll_admin_enabled_by` (new
  fields): not secrets.
- Outbound messages use the existing locked `ll_outbox`; SMTP credentials stay
  in PocketBase settings and are never returned.

## Mutation evidence (copies outside the worktree)

A copy at `/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/ll-safeguard-copy`
was mutated one safeguard at a time; each mutation made the linked test fail,
then the file was restored:

| Safeguard broken | Failing test |
| --- | --- |
| site-admin authorization | `TestAdminRouteTableIsExhaustivelyRefused` |
| two-factor step-up | `TestAdminRouteTableIsExhaustivelyRefused` |
| last usable site admin | `TestAdminLastSiteAdminCannotLockEveryoneOut` |
| disable credential revocation | `TestAdminDisableRevokesCredentialsAndEnableDoesNotRestore` |
| support ticket ownership | `TestSupportTicketLifecycleOwnershipAndNotifications` |
| mail password secrecy | `TestAdminMailSettingsSaveReloadTestAndSecrecy` |
| support subject header injection | `TestSupportTicketLifecycleOwnershipAndNotifications` |
| provisioning once | `TestProvisionFirstSiteAdminRefusesASecondRun` |
| alert dedupe | `TestOperatorAlertsFallBackToSiteAdminsAndDedupe` |
| alert send recheck | `TestAlertRecheckSkipsAnAgedOutWindow` |
| purge audit guard | `TestAdminCompanyPurgeRefusesAnAuditChain` |
| storage missing-file check | `TestStorageCheckProvesConfigurationAndFindsMissingFiles` |
| Settings section kill switch | `TestAdminSettingsSaveReloadAndKillSwitchEffect` |
| email change clears verification | `TestAdminUserLifecycleGuardsAndAudit` |
| support desk switch | `TestSupportDeskClosedForStaffButAdminCanStillRead` |

## Check results

- `gofmt -l cmd internal migrations`: no output.
- `go vet ./...`: exit 0.
- `go test ./... -count=1 -timeout=60m`: exit 0 (all packages ok).
- `go test ./cmd/lineledger -run TestServeStarts`: ok.
- `go test -race ./internal/admin ./internal/maintenance`: ok.
- Final targeted rerun after the last test-only edit: `go test ./internal/admin ./internal/maintenance ./internal/access ./migrations ./cmd/lineledger` ok.
- `web: npm test`: 108 files, 574 tests passed.
- `web: npm run typecheck`: exit 0.
- `web: npm run build`: exit 0.
- `python3 migration/check_parity_manifest.py`: PASS.
- `python3 migration/check_schema_map.py`: valid (158 tables, 144 models).
- `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./cmd/lineledger`: no vulnerabilities.
- `git diff --check`: exit 0.

## Manifest

Rows moved to implemented with Go test links: `web.admin.*` (9),
`web.support.index/show`, `feature.admin-support-operations`,
`job.command.security.monitor`, `job.command.ops.monitor-failed-jobs`,
`job.command.storage.check`, `job.schedule.security.monitor`,
`job.schedule.ops.monitor-failed-jobs`.

`feature.integrations-mail` stays planned with a note: its outbound-mail part
is implemented here, but inbound mail/Turnstile/AI fallbacks and the rest of
that feature are owned elsewhere and are not claimed by this lane.
