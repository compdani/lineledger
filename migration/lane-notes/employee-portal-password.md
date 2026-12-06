# Employee portal optional password

## What works

- Employees can set a first portal password from **Edit my info → Account & security** without entering a current password, then sign in on the company login page with email + password beside the emailed-code form.
- Later changes require the current password and a matching confirmation. The new password follows the port's staff password policy (12+ characters, upper and lower case, a number, a symbol) and bcrypt's 72-byte limit; longer input is refused, never truncated.
- The password belongs to one company enrollment. The bcrypt hash is a hidden `portal_password_hash` column on that company's `portal_contact_links` row, so the same mailbox can have a different password at each company. Staff have no route or API field that reads or sets it.
- Password sign-in is `POST /api/lineledger/portal/employee/{slug}/password-sign-in`. It resolves the company, live employee contact, active payroll profile, active employee link and mailbox match server-side. Unknown address, no password set, wrong password, inactive employee, inactive company and another company's employee all return the same `401` body: `These credentials do not match our records.` Each refusal performs one bcrypt comparison, using a fixed dummy hash when there is no real hash.
- Five attempts per company, mailbox and client address per fifteen minutes are counted before the hash is checked and cleared on success. Unknown addresses consume the same budget. The change form has its own five-per-fifteen-minute budget for the current password, also counted before the hash and cleared on success.
- The sign-in session is a PocketBase auth token with a server-checked password-session claim. A session row binds it to the issuing company. The same account can have a live employee link at another company, but a password token from company A gets `404` on company B. The session bootstrap company list is filtered to the bound company. Emailed-code sessions carry no claim and keep their existing multi-company access.
- Setting or changing a password rotates the account token key, clears pending OTP/MFA challenges, removes password-session rows and returns a fresh company-bound session. This signs out every other portal session for the account, including emailed-code sessions and sessions at other companies.
- `employee_portal_password_changed` records the contact public id and `first_time_setup`, never the password or hash. Password sign-in success and failure record the same `portal_login_succeeded` / `portal_login_denied` events as the emailed-code path, with `method: password`.
- The password stops working when the contact is deactivated, loses `is_employee`, is soft-deleted/merged, changes mailbox (until staff re-enrol), or the portal link is revoked. Re-enrolment creates a new link with no password.
- The hash is not in any API response, log, audit row, security event, export or backup bundle. `portal_contact_links` was already excluded from backups; the new `ll_portal_password_sessions` table is excluded too.
- Native PocketBase password auth stays disabled on both portal collections. Staff MFA, API keys, AI approval rules and all other auth paths are untouched.

## Differences from Laravel

- Laravel uses one `contacts.portal_password` and one cookie session per Contact; the port stores the hash per company enrollment and binds each password token to that company. A password set at one company can never open another.
- Laravel leaves other sessions alive on a password change. The port rotates the portal account token key, so every other session for that account (including emailed-code sessions and sessions at other companies) is signed out; the caller receives a fresh password session. This is deliberately stricter.
- The port always enforces the 12-character mixed-case policy. Laravel's `Password::default()` returns no rules outside production; production also runs `uncompromised()`. The Go port has no compromised-password/HIBP screen anywhere, including the existing staff password paths; this slice does not add one. A password accepted by the port may therefore be one Laravel production would reject.
- The attempt limiter is an in-memory per-process counter, like the existing portal emailed-code limiter. Every process enforces the five-attempt budget, but several processes do not share one budget.
- The port refuses a new password longer than 72 bytes with `The password field must be at most 72 bytes.` Laravel/PHP bcrypt silently truncates at the same limit.
- Throttling returns `429` with Laravel's `Too many attempts. Please try again in :seconds seconds.` message. Laravel's Livewire validation path returns a `422` validation error for the same condition. A refused password sign-in is a `401` with the generic credentials message; Laravel surfaces it as a `422` validation error on the `email` field.
- The port has no session cookie. The response carries a bearer token that the SPA stores in `sessionStorage`; no password enters storage, the URL or an error message.
- The password form is part of the employee login screen and the Account & security card is part of Edit my info; there is no separate password page.
- Emailed-code sign-in remains the forgot-password path. A code session can never replace the current password when changing it; the current password is always required once one exists.

## Auth changes

- New anonymous route: `POST /api/lineledger/portal/employee/{slug}/password-sign-in`.
- New authenticated route: `PUT /api/lineledger/portal/employee/{slug}/password`.
- New security event: `employee_portal_password_changed`.
- New hidden `portal_password_hash` field on `portal_contact_links`.
- New locked `ll_portal_password_sessions` collection (token-session hash, account, company, expiry) excluded from backups.
- `access.Principal` gains a password-session company binding; portal company authorization and the `/me` company list enforce it. Emailed-code principals leave it empty.
- No change to staff password/MFA, PocketBase portal `PasswordAuth` (still disabled), API keys, OAuth, AI approval rules or the existing emailed-code flow.

## Mutation checks

Each mutation was applied to a throwaway copy at
`/private/var/folders/k6/c4jcp2mx3c1gkhrrx86vpvg40000gn/T/opencode/ll-mutation`
(outside this worktree), the listed focused test was rerun, and the worktree copy
was restored from the real source afterwards. All of these failed as intended:

| Mutation | Test | Result |
| --- | --- | --- |
| Removed the company-binding check in `authorizePortalCompany` | `TestEmployeePortalPasswordIsPerCompanyAndCompanyBound` | FAIL: password session from company A got `200` on company B |
| Removed the sign-in attempt counter | `TestEmployeePortalPasswordAttemptLimitConcurrent` | FAIL: all 20 parallel guesses returned `401`, none were throttled |
| Changed the generic refusal text | `TestEmployeePortalPasswordRefusalsAreIdentical` | FAIL: other-company employee got the changed body |
| Removed the 72-byte refusal and truncated before hashing | `TestEmployeePortalPasswordChangeRulesAndSessions` | FAIL: a 74-byte password was accepted with `200` |
| Removed the token-key rotation and session-row delete on change | `TestEmployeePortalPasswordChangeRulesAndSessions` | FAIL: the old session still returned `200` |
| Forced `firstTime` true | `TestEmployeePortalPasswordChangeRulesAndSessions` | FAIL: a change without the current password succeeded |
| Made `portal_password_hash` non-hidden | `TestEmployeePortalPasswordIsPerCompanyAndCompanyBound` | FAIL: `json.Marshal(link)` exposed the bcrypt hash |
| Dropped `first_time_setup` from the security event | `TestEmployeePortalPasswordChangeRulesAndSessions` | FAIL: event metadata was only `contact_id` |
| Made the limiter check-then-increment non-atomic | `TestPortalPasswordAttemptLimiterIsAtomic` (`-race`) | FAIL/race: more than five goroutines were admitted |

One probe did not fail: moving the limiter call to after the bcrypt comparison.
The HTTP refusal test cannot observe that reordering because a throttled attempt
returns an error from the transaction, which rolls back its just-written failure
event. The production code keeps `TakePortalPasswordSignInAttempt` before
`CheckPortalPassword`; the atomic limiter test separately proves no more than
five parallel callers are admitted.

## Verification

See the closing report for the exact commands and exit codes.
