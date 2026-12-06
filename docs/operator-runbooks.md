# Operator runbooks

These procedures apply to the Juniper Tally PocketBase candidate. See the
[deployment guide](../deploy/pocketbase/README.md) for production environment
variables, direct HTTPS, and the staged deployment checks. The container's
binary is `/pb/pocketbase`. Its default data directory is `/pb/pb_data`.
The examples use `RAILWAY_VOLUME_MOUNT_PATH` when Railway supplies it, so
operator commands target the same volume as the running service. On a host
install, use the installed `lineledger` binary and the service's `--dir` value.

Keep SMTP passwords, encryption keys, API keys and Stripe secrets in the
deployment secret manager or protected files. Include the same `--dir` and
`--encryptionEnv` flags whenever a command targets an encrypted data directory.

## 1. New installation onboarding

1. On the staging host, provision a fresh persistent volume, canonical HTTPS,
   protected SMTP credentials, and a settings
   encryption key. Follow [production bootstrap](../deploy/pocketbase/README.md#3-production-bootstrap).
2. Start the service, open the one-time superuser installer link it logs, and
   create the PocketBase operator account. In the dashboard, open
   **Settings → Extensions → Juniper Tally**: confirm the values set by
   `LINELEDGER_*` variables (applied on every start), fill in the rest, send
   the test sign-in code email, and create the first staff site admin. The CLI
   path (`lineledger ops bootstrap`, `lineledger admin:provision`) still works.
   The initial staff site admin and the native PocketBase operator superuser
   are separate accounts.
3. Start the service. Check `/api/lineledger/health/live`,
   `/api/lineledger/health/ready`, and `/api/health`. Confirm that anonymous
   `/api/lineledger/me` returns `401`. Verify any configured native superuser IP
   and Dashboard path restrictions. Check
   email delivery and the canonical origin in links from the deployed stack.
4. Sign in as staff using the password and emailed code. Accept the legal
   documents, then run the first US company wizard at `/welcome`. Choose the
   QuickBooks import mode during setup if bringing in existing books. Use
   `/companies/new` for an additional company.
5. In **Company settings → Invitations**, add the required staff after
   confirming the posting boundary. Review the public-registration setting
   before inviting a recipient who needs to create a staff account. Enroll
   customer and employee portal users from the relevant contact workflows
   when the company is ready for them.
6. Record the image digest, configuration revision, bootstrap summary, and
   rehearsal results. [Release checklist](pocketbase-parity-checklist.md)

### First deployment on Railway

1. Add the [Railway service variables](../README.md#deploy-on-railway) in
   **Variables → RAW Editor**. Attach one volume at `/pb/pb_data` for a new
   service. Keep an existing volume at its current mount path. Use `PORT=8090`,
   `RAILWAY_RUN_UID=0`, and `/api/lineledger/health/ready` as the healthcheck
   path. Keep public access restricted during setup. Staff and operator email
   codes require SMTP. Railway allows outbound SMTP on Pro and above.
   [Railway volumes](https://docs.railway.com/volumes) ·
   [Railway SMTP](https://docs.railway.com/networking/outbound-networking#email-delivery)
2. For the first staff site admin, temporarily add `LINELEDGER_ADMIN_PASSWORD`
   as a service secret. Replace `admin@example.com` in the command below and
   paste the single line into **Settings → Custom Start Command**. Deploy to
   apply the migrations, validate and write PocketBase settings, and provision
   the admin before the server starts. Railway mounts volumes at container
   startup, after its Pre-deploy Command phase.
   [Railway start commands](https://docs.railway.com/deployments/start-command)

   ```sh
   /bin/sh -ec 'data_dir=${RAILWAY_VOLUME_MOUNT_PATH:?Attach the Railway volume}; : "${LINELEDGER_ADMIN_PASSWORD:?Set the first staff admin password}"; /pb/pocketbase migrate up --dir="$data_dir" --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY; /pb/pocketbase ops bootstrap --dev=false --dry-run --dir="$data_dir" --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY; /pb/pocketbase ops bootstrap --dev=false --dir="$data_dir" --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY; /pb/pocketbase admin:provision --name="Site Administrator" --email=admin@example.com --dir="$data_dir" --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY; unset LINELEDGER_ADMIN_PASSWORD; exec /pb/entrypoint.sh serve'
   ```

3. After the logs show `Site admin ready`, clear the Custom Start Command,
   remove the temporary admin password variable, and redeploy. The image starts
   `/pb/pocketbase` on port `8090` using `RAILWAY_VOLUME_MOUNT_PATH` and the
   same `LINELEDGER_PB_SETTINGS_KEY`. On a restart after first-admin creation,
   `admin:provision` refuses to create a second admin. Clear the temporary
   override once you have confirmed the intended account was created.
4. Check readiness after the redeploy and confirm the same staff account can
   sign in with an email code. Complete the separate native PocketBase
   superuser setup privately. If an IP allowlist is configured, verify it using
   an allowed and a disallowed client before opening access. Proceed with the
   company setup and evidence checks above.

If startup reports `unable to open database file (14)`, verify that the volume
is attached to this service, that `RAILWAY_RUN_UID=0` is applied, and that any
operator command uses `--dir="$RAILWAY_VOLUME_MOUNT_PATH"`. Redeploy with the
same volume attached. [Railway volume permissions](https://docs.railway.com/volumes#permissions)

If bootstrap reports `read SMTP password file` with a missing file under
`/run/secrets`, remove `LINELEDGER_SMTP_PASSWORD_FILE` from the service's
effective Variables and set `LINELEDGER_SMTP_PASSWORD` as a secret. Delete the
file variable entirely, including any shared reference. Bootstrap rejects an
empty file variable and rejects setting both variables. Redeploy with the
temporary first-run Start Command still in place if provisioning has yet to
complete.

## 2. Credential recovery

### Staff password or email factor

1. Staff can use **Forgot password** on the sign-in page. The link is a
   PocketBase password-reset token delivered to the mailbox; no operator action
   is needed.
2. If the mailbox is also lost, a site administrator can verify the
   recovery request, update the email from Site Admin, and send a reset.
3. To sign out every device, a staff member uses **Sign out other devices** on
   the profile page. The route is `POST /api/lineledger/auth/logout-all`; it
   checks the password and rotates the token key, so every other session stops
   authenticating. Issuing or
   revoking API keys and similar privileged actions require a recent password
   confirmation (10 minutes) or a live token issued within three hours of it.
   If the account is compromised and the password is unknown, disable the staff
   user first. Use the operator recovery procedure below if the operator
   account itself needs recovery.

### Operator superuser

If `superuser otp` reports `OTP auth is not enabled for the _superusers
collection`, check that you are using the same mounted database as the server.
Creating a native superuser does not enable OTP. Apply production
`ops bootstrap` against that volume with the existing settings key, working
SMTP, and any configured operator IP allowlist. On Railway, set `LINELEDGER_ENV=production`
and use this temporary **Custom Start Command** if the staff admin is already
provisioned or if you only need to update native settings.

```sh
/bin/sh -ec 'data_dir=${RAILWAY_VOLUME_MOUNT_PATH:?Attach the Railway volume}; /pb/pocketbase ops bootstrap --dev=false --dir="$data_dir" --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY; exec /pb/entrypoint.sh serve'
```

When bootstrap reports `superuser MFA: true`, clear the override and redeploy.
Use the first-deployment command above if you also need to create the first
staff admin.

1. If the password is known but the OTP mailbox is unavailable, issue a
   short-lived native OTP from the instance that owns the data directory.
   ```sh
   /pb/pocketbase superuser otp operator@example.com \
     --dir="${RAILWAY_VOLUME_MOUNT_PATH:-/pb/pb_data}" \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
   ```
   The command prints the OTP id, passcode and lifetime. Treat that terminal
   output as a secret.
2. If the password is lost, PocketBase's `superuser update <email> <password>`
   requires the new password as an argument. Run it only on an isolated
   loopback instance with a temporary strong password, then rotate through the
   Dashboard. Never paste a production password into a shared shell history.
3. Superuser sign-in requires password plus email OTP in production. Confirm
   SMTP first, or temporarily use a loopback-only local instance to recover.
4. Never disable superuser MFA in production; the bootstrap rejects it.

### API keys

An eligible company owner or admin issues and revokes tenant keys through the
[staff API](api-v1.md#pocketbase-candidate). The management endpoints require
recent password confirmation. Store the plaintext returned at creation in a
secret manager. Revocation takes effect on the next request. Create a
replacement, update the client, then revoke the previous key.

## 3. Exchange-rate and mail health

### Rates

1. Check the public health projection:
   ```sh
   curl -fsS https://ledger.example.com/health/fx
   ```
   It reports the provider, the expected currency pairs, the last fetch time and
   stale pairs. `EXCHANGE_RATE_HEALTH_MAX_AGE_HOURS` sets the staleness window
   (default 26 hours).
2. Manual rates can be saved from **Settings → Currencies**. A missing rate for
   a document date blocks posting with a validation error; the operator should
   add a manual rate or wait for the next provider fetch.
3. The service schedules provider fetching at 06:00 UTC and the rate-health
   check at 08:30 UTC. On the host, `lineledger rates:fetch` and
   `lineledger rates:health` run the corresponding operator checks on demand.
   Check provider results after a deployment, and save a manual rate when
   required for an entry.

### Mail

1. Staff sign-in, recovery, email change and portal OTP all use the configured
   SMTP relay through PocketBase.
2. Test mail by requesting a staff password reset for a controlled mailbox and
   confirming delivery and the link host.
3. Check the PocketBase request logs, the outbox/worker, and the operator
   mailbox. The failed-jobs monitor can deliver an alert when configured.
   Check the relay directly if it cannot deliver the alert itself.
4. On relay credential rotation, update the protected file or, on Railway,
   the `LINELEDGER_SMTP_PASSWORD` service variable. Re-run `ops bootstrap`
   against the mounted data directory during the restart. PocketBase saves
   the SMTP settings in the database. Verify delivery after the change.

#### OTP mail fails before reaching Brevo

If PocketBase logs `Failed to send OTP email` with `exit status 1`, check
**PocketBase Dashboard (`/_/`) → Settings → Mail settings → Use SMTP mail
server** on the running instance. With native SMTP disabled, PocketBase calls
the container's local `sendmail`, which fails when no local relay is listening.
This leaves no transaction in Brevo. [PocketBase mail client](https://pocketbase.io/docs/go-sending-emails/)

Enable SMTP, save the settings, and use the dashboard's test email action.
For Brevo, use `smtp-relay.brevo.com`, the SMTP login and SMTP key from Brevo,
and a verified From address. Port `587` uses STARTTLS. If configuring via
Railway Variables, set `LINELEDGER_SMTP_ENABLED=true` and use the
[settings-only bootstrap command](#operator-superuser) to apply the values to
the mounted database. Recheck the test email before requesting another OTP.
[Brevo SMTP settings](https://help.brevo.com/hc/en-us/articles/7924908994450-Send-transactional-emails-using-Brevo-SMTP)

## 4. Full-instance backup and restore

1. Use native PocketBase backups from the restricted Dashboard or backup API.
   Keep an off-host copy and record the backup timestamp, image digest,
   storage configuration and secret references. Include any externally stored
   files in the recovery plan.
2. Restore the complete backup to a separate, isolated installation first.
   Restore the matching settings encryption key, payroll key if configured,
   and other required credentials. Keep the restored service off public
   routes and disable delivery to real recipients during the rehearsal.
3. Confirm readiness and verify each relevant company on the restored copy.
   These checks exit nonzero on a defect. The repair flag is opt-in.

   ```sh
   /pb/pocketbase ops audit-verify COMPANY_SLUG \
     --dir="${RAILWAY_VOLUME_MOUNT_PATH:-/pb/pb_data}" \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
   /pb/pocketbase ops ledger-check COMPANY_SLUG \
     --dir="${RAILWAY_VOLUME_MOUNT_PATH:-/pb/pb_data}" \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
   ```

4. Spot-check trial balances, AR/AP aging, bank reconciliation and the
   download of protected files. Record the recovery point and time.
   The first-release recovery targets are one hour and four hours,
   respectively. [Release thresholds](../migration/release-evidence.md#release-checks)

## 5. Check printing

Open the check or payroll check and use its print action. The PDF supports
preprinted check stock with per-company calibration. Print a test page on
plain paper at actual size (100%), compare the field positions with the stock,
and apply the company's offsets before issuing payable checks. Confirm that
the resulting PDF shows the intended payee, date and amount.

## 6. Tenant export and restore

A tenant bundle is an application-level backup. Use the full-instance backup
for server disaster recovery.

1. A company owner opens **Settings → Backup and export** and requests the
   backup. Complete the security confirmation when prompted and download the
   signed ZIP when it is ready. Download it before the seven-day expiry.
2. From the organization picker, open **Restore from backup**
   (`/companies/restore`). Upload the signed archive, review the preview, then
   confirm. Restore creates a separate company. Compare its counts, opening
   and closing balances, audit chain and attachments before anyone uses it.
3. Credentials and external destinations must be set up independently.
   For cross-installation restore, get the source's public verification key
   with `lineledger backup:public-key` and add it to the target's
   `LINELEDGER_BACKUP_TRUSTED_KEYS`. Use the same protected base64-encoded
   32-byte `LINELEDGER_BACKUP_ENCRYPTION_KEY` on both installations *before*
   exporting a bundle containing sensitive fields. Validate on a disposable
   target with `lineledger backup:import BUNDLE.zip --dry-run`.

## 7. Provider reconnection

### Exchange-rate provider

Frankfurter needs no account credential. Use manual company rates if the feed
is unavailable. `FRANKFURTER_BASE_URL` can select a compatible provider.
Check `/health/fx` after restoring service.

### SMTP relay

Update the protected password file, re-run `ops bootstrap` against the same
data directory, and send a test message and password reset.

### Stripe Connect

The owner reconnects from **Online payments** in Company settings. Verify the
OAuth callback, connected-account webhook, paid Checkout Session, posted
receipt and ledger entry in test mode. See
[Stripe setup](../deploy/pocketbase/README.md#stripe-connect) for the
credentials, callback and supported currency conditions.

### QuickBooks

For an unfinished run, use the dashboard's import banner or the wizard link
in Company settings. Confirm the mode before committing steps. Abandoning
opening-balance mode retains work already committed; abandoning full history
rolls back its replayed transactions and reconstructed documents. A finalized
run is a completed cutover record. Keep the source exports and reconcile any
new import before opening posting. [First-company plan](pocketbase-migration-plan.md#phase-5--import-and-reconcile-quickbooks)

## 8. PocketBase upgrades

1. The first release starts on the fresh-install baseline. Subsequent schema
   changes use new, ordered Go migrations. Review the pinned dependency change,
   collection policy, and release notes before changing an installation.
2. Restore the full backup and keys onto an isolated volume. Run the upgraded
   binary against that copy:

   ```sh
   lineledger app:upgrade --dry-run --dir=/tmp/lineledger-upgrade \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
   lineledger app:upgrade --verify --dir=/tmp/lineledger-upgrade \
     --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
   ```

3. Verify the pinned image on the restored data, including scheduler startup
   and shutdown, protected files, logs, native auth, and health probes.
   Record the digest and evidence before using the image for production.
4. Keep the pre-upgrade image, backup and matching keys. If rollback is
   necessary, stop writes and restore that set. The initial baseline refuses
   `migrate down`.

## 9. Bank statement PDF import (pdftotext)

PDF statements are read with poppler's `pdftotext -layout -nopgbrk`, exactly
like the Laravel application. The production image installs `poppler-utils`, so
normally there is nothing to configure. Verify it inside the container:

```sh
docker exec <container> pdftotext -v
```

If the executable is missing, PDF uploads fail with
`503 PDF statement import requires poppler's pdftotext...`; CSV, XLS, XLSX, OFX,
QFX and QBO imports keep working. Build images from
`deploy/pocketbase/Dockerfile`, which now includes `poppler-utils`; do not add
the package at runtime with `apk add` because the container runs as a
non-root user.

Extraction has a 60-second timeout and bounded output. Scanned image PDFs and
PDFs that need a real user password cannot be read; the importer returns the
user-facing guidance to upload a CSV or OFX export instead. Owner-password
"permission" PDFs are readable because poppler ignores that advisory flag.

Every staged import keeps the original upload in a **protected** PocketBase file
field (`bank_statement_imports.file`). PocketBase never serves it from
`/api/files`; staff download it through
`GET /api/lineledger/companies/{slug}/bank-statement-imports/{id}/original`
after the normal banking-section authorization check. The bytes are never
written to logs. Password-protected Excel workbooks are refused, matching the
Laravel reader (OpenSpout does not decrypt), and a supplied password is never
stored.
