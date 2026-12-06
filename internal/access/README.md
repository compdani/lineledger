# internal/access

`internal/access` implements LineLedger's fail-closed authorization layer, typed `Principal` model, explicit collection access manifest, native collection/write/batch/realtime/file boundary hooks, and `GET /api/lineledger/me` for migration plan work item 13.

## Wiring into `cmd/lineledger`

The executable registers the access layer alongside `auth.Register(app)` in `cmd/lineledger/main.go`:

```go
import (
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

func run() error {
	app := pocketbase.NewWithConfig(pocketbase.Config{})
	app.RootCmd.Version = buildVersion
	auth.Register(app)
	access.Register(app)
	// ...
}
```

Use `access.New(opts)` and `a.Register(app)` for custom Go policy options. When legal document versions change, update signup, the Go policy, and the declarative rules through an ordered migration so their gates agree.

## Typed `Principal` and actor separation

Every authorization method fails closed on `nil`, zero-value, or manually instantiated `Principal` values (`liveVerified == false`).

| ActorKind | Backing source | Scope / behavior |
|---|---|---|
| `staff` | PocketBase `users` auth collection | Must be `verified = true`, `active = true`, `disabled_at = ''` on every live reload. |
| `customer` | PocketBase `customer_portal_accounts` | Must be `verified = true`, `active = true`, `has_active_link = true`, plus at least one live `status = 'active'` `portal_contact_links` row on an active non-deleted company. |
| `employee` | PocketBase `employee_portal_accounts` | Same as `customer` for `audience = 'employee'`, plus Payroll section kill-switch gating. |
| `key` | Future `APIKeyAuthenticator` (Phase 4 item 50) | Tenant-bound (`CompanyID`), checked against live active company and `{domain|resource}:{read|write}` scopes. |
| `integration` | Future `IntegrationAuthenticator` (Phase 4 items 51 & 53) | Tenant-bound (`CompanyID`), checked against live active company and scopes. |
| `worker` | Future `WorkerAuthorizer` (Phase 4 item 52) | Bound to job name, lease token, and (when scoped) live active company. |

PocketBase `_superusers` are strictly reserved for operators and are **never** mapped to an application `Principal` (rejected with `403 Forbidden` on `/api/lineledger/me` and all `Access` authorization methods).

## `GET /api/lineledger/me` contract

Uses native PocketBase request authentication (`Authorization: Bearer <token>` or `<token>`) and sets `Cache-Control: no-store`.

```json
{
  "id": "rec_user_id",
  "email": "staff@example.test",
  "name": "Alice Accountant",
  "locale": "en",
  "audience": "staff",
  "companies": [
    {
      "id": "rec_company_id",
      "slug": "acme-inc",
      "name": "Acme Inc",
      "role": "owner"
    }
  ]
}
```

- `audience`: `"staff"`, `"customer"`, or `"employee"`.
- `companies`: always a JSON array (`[]` when empty) sorted deterministically by company name/slug/id, containing **only live allowed companies**:
  - `staff`: `company_members.active = true && revoked_at = ''` joined with `companies.active = true && deleted_at = ''`; `role` is `owner`, `admin`, `accountant`, or `custom`.
  - `customer`: `portal_contact_links.audience = 'customer' && status = 'active'` joined with active non-deleted `companies`; `role` is `"customer"`. Revoked and `reconciliation` links are excluded.
  - `employee`: `portal_contact_links.audience = 'employee' && status = 'active'` joined with active non-deleted `companies` where Payroll is enabled; `role` is `"employee"`. Revoked and `reconciliation` links are excluded.
- Failure codes:
  - Missing, invalid, expired, or tokenKey-rotated token → `401 Unauthorized`.
  - `_superusers` token or unsupported auth collection → `403 Forbidden`.
  - Unverified, inactive, or disabled staff account → `403 Forbidden`.
  - Unverified, inactive, `has_active_link = false`, or zero remaining live active-company links for a portal account → `403 Forbidden`.

## When legal, setup, maintenance, and section restrictions apply

| Surface | Staff (`users`) | Customer portal | Employee portal |
|---|---|---|---|
| `GET /api/lineledger/me` | **Legal: exempt.** **Setup: exempt.** **Maintenance: exempt.** Allows the SPA shell to identify the signed-in user and route to legal acceptance, company creation, setup wizard, or maintenance notice. | Legal & setup do not apply. Only live active links on active companies are returned. | Legal & setup do not apply. Only live active links on active Payroll-enabled companies are returned. |
| Staff tenant Go endpoints (`AuthorizeCompany*`, `AuthorizeSection`, `AuthorizeCombinedReport`, `AuthorizeInTx`) | **Legal: required** (`terms@2026-07-28`, `privacy@2026-07-28`) unless `AllowPendingLegal: true` (for legal acceptance and edit-lock release). **Setup: required** (`setup_completed_at != ''`) unless `AllowIncompleteSetup: true` (for onboarding/setup wizard). **Maintenance: enforced** (site admins bypass) unless `AllowDuringMaintenance: true`. **Sections: enforced** (platform kill switch → 404, missing member section → 403). | Must explicitly opt in via `AllowedAudiences: [ActorCustomer]`; legal & setup do not apply; maintenance applies. | Must explicitly opt in via `AllowedAudiences: [ActorEmployee]`; legal & setup do not apply; maintenance & Payroll kill switch apply. |
| Native `company_nav_summaries` (read-only view) | **Legal, Setup (`setup_completed_at != ''`), Maintenance, and live active membership ALL enforced declaratively.** | Denied (`0` list items / `404` view). | Denied (`0` list items / `404` view). |
| Native `user_preferences` (self-owned CRUD) | **Legal & Maintenance enforced declaratively + in hooks.** Global preferences (`company = ''`) allowed for eligible staff; company-scoped preferences also require **Setup (`setup_completed_at != ''`) + live active membership**. Body allowlist: create allows `company`, `pref_key`, `value` only; update allows `value` only; `user` and immutable tenant keys are server-managed. | Denied. | Denied. |

## Collection access manifest (Phase 1)

The executable calls `ValidateSchema(app)` before serving. Every non-system collection must appear in `Manifest()` and match its declared type and API rules. Native `/api/batch` must remain disabled. Preference writes recheck live authorization inside the same database transaction as the native mutation.

| Collection | Type | Mode | Native Rules | Realtime / Files |
|---|---|---|---|---|
| `users` | auth | `self_auth` | Self list/view (verified/active/not-disabled); create closed by `site_settings`; update/delete/manage locked | Disabled |
| `customer_portal_accounts` | auth | `self_auth` | Self list/view (verified/active/linked + live-link hook); create/update/delete/manage locked | Disabled |
| `employee_portal_accounts` | auth | `self_auth` | Self list/view (verified/active/linked + live-link hook); create/update/delete/manage locked | Disabled |
| `user_preferences` | base | `native_self_write` | Self + legal + maintenance + live company/setup membership; create/update lock server-managed keys + Go allowlist | Disabled |
| `company_nav_summaries` | view | `native_read_only` | Read-only safe summary projection (`id, slug, name, locale, currency_code, organization_type, setup_completed_at`); active + setup-complete + live membership + legal + maintenance; writes locked | Disabled |
| `companies` | base | `locked` | All `nil` (base row kept locked to protect future sensitive/integration fields and block `expand=company` leaks) | Disabled |
| `company_members` | base | `locked` | All `nil` | Disabled |
| `site_settings` | base | `locked` | All `nil` | Disabled |
| `ll_staff_auth_limits` | base | `locked` | All `nil` | Disabled |
| `ll_auth_challenge_reservations` | base | `locked` | All `nil` | Disabled |
| `portal_contact_links` | base | `locked` | All `nil` | Disabled |
| `company_invitations` | base | `locked` | All `nil` | Disabled |
| `legal_acceptances` | base | `locked` | All `nil` | Disabled |
| `security_events` | base | `locked` | All `nil` | Disabled |
| `ll_audit_rows` | base | `locked` | All `nil` | Disabled |

## Scope beyond the original identity slice

The table above documents the identity and navigation collections. The
[access registry](manifest.go) and [baseline collection definitions](../../migrations/baseline_collections.json)
govern the full application. Form reference choices use custom routes scoped
to the section that owns the form. Those projections omit balances. Sensitive
attachments and other files use live reauthorization at the Go download
boundary. v1 key, MCP OAuth, integration webhook and worker principals have
dedicated adapters and authorization checks.

See the [release checklist](../../docs/pocketbase-parity-checklist.md) for
remaining deployment and role-matrix evidence.
