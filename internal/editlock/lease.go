package editlock

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// sqlErrNoRows is assigned so tests and the manager share one comparison
// without importing database/sql in every call site that already has it.
var sqlErrNoRows = sql.ErrNoRows

// Acquire takes the lease for userID. The same member may take their own live
// lease again; that issues a new token and version. takeOver ignores a live
// holder and is limited to owners and admins.
func (m *Manager) Acquire(app core.App, userID, companyID, resource, recordID string, takeOver bool) (Result, error) {
	if app == nil {
		return Result{}, ErrInvalidApp
	}
	if !m.enabled() {
		return Result{Acquired: true, Disabled: true}, nil
	}
	tenant, err := m.authorizeStaff(app, userID, companyID, resource)
	if err != nil {
		return Result{}, err
	}
	if takeOver {
		role := auth.CompanyRole(tenant.Membership.GetString("role"))
		if role != auth.RoleOwner && role != auth.RoleAdmin {
			return Result{}, ErrTakeoverForbidden
		}
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return Result{}, err
	}
	if err := m.authorizeHeldRecord(app, tenant, resource, recordID); err != nil {
		return Result{}, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		result, done, err := m.acquireOnce(app, userID, companyID, resource, recordID, takeOver)
		if err != nil {
			if isBusy(err) && attempt < 2 {
				continue
			}
			return Result{}, err
		}
		if done {
			return result, nil
		}
	}
	return m.blocked(app, companyID, resource, recordID)
}

// Verify confirms token and version still own the lease, then renews it.
// A lapsed lease is reclaimed when the conflict version is unchanged.
// markActive is false for a keeper ping that must not postpone the idle pause.
func (m *Manager) Verify(app core.App, userID, companyID, resource, recordID, token, version string, markActive bool) error {
	if !m.enabled() {
		return nil
	}
	if app == nil {
		return ErrInvalidApp
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return err
	}
	if !m.memberStill(app, companyID, userID, resource, recordID) {
		return m.lost(app, companyID, resource, recordID, token, userID)
	}
	now := m.nowMs()
	mark := 0
	if markActive {
		mark = 1
	}
	if _, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`token`"+` = {:token},
		    `+"`holder`"+` = {:holder},
		    `+"`expires_at_ms`"+` = {:expires},
		    `+"`last_active_at_ms`"+` = CASE WHEN {:mark} = 1 THEN {:now} ELSE `+"`last_active_at_ms`"+` END
		WHERE `+"`company`"+` = {:company}
		  AND `+"`resource`"+` = {:resource}
		  AND `+"`record_id`"+` = {:record}
		  AND `+"`version`"+` = {:version}
		  AND (`+"`holder`"+` = {:holder} OR `+"`holder`"+` = '')
		  AND (`+"`token`"+` = {:token} OR `+"`expires_at_ms`"+` <= {:now} OR `+"`holder`"+` = '')`,
		dbParams(companyID, resource, recordID, map[string]any{
			"token":   token,
			"holder":  userID,
			"expires": now + m.ttlMs(),
			"now":     now,
			"mark":    mark,
			"version": version,
		})); err != nil {
		return err
	}
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil {
		return err
	}
	if row != nil && row.GetString("token") == token && row.GetString("version") == version && m.rowHeld(app, row, m.nowMs()) {
		return nil
	}
	return m.lost(app, companyID, resource, recordID, token, userID)
}

// Heartbeat renews a lease addressed by its token. A revoked member, a
// replaced token, or another user gets status lost and the expiry is left
// unchanged.
func (m *Manager) Heartbeat(app core.App, userID, token string, active bool) (Heartbeat, error) {
	if app == nil {
		return Heartbeat{}, ErrInvalidApp
	}
	row, err := findByToken(app, token)
	if err != nil {
		return Heartbeat{}, err
	}
	if row == nil || row.GetString("holder") != userID || !m.memberStill(app, row.GetString("company"), userID, row.GetString("resource"), row.GetString("record_id")) {
		return Heartbeat{Status: StatusLost}, nil
	}
	now := m.nowMs()
	if !m.rowHeld(app, row, now) {
		return Heartbeat{Status: StatusExpired}, nil
	}
	if !active && millis(row, "last_active_at_ms") <= now-m.idleMs() {
		return Heartbeat{Status: StatusIdle}, nil
	}
	expires := now + m.ttlMs()
	query := `
		UPDATE ` + "`" + Collection + "`" + `
		SET ` + "`expires_at_ms`" + ` = {:expires}`
	if active {
		query += `, ` + "`last_active_at_ms`" + ` = {:now}`
	}
	query += `
		WHERE ` + "`id`" + ` = {:id}
		  AND ` + "`token`" + ` = {:token}`
	if _, err := exec(app, query, dbx.Params{
		"expires": expires,
		"now":     now,
		"id":      row.Id,
		"token":   token,
	}); err != nil {
		return Heartbeat{}, err
	}
	fresh, err := app.FindRecordById(Collection, row.Id)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return Heartbeat{Status: StatusLost}, nil
		}
		return Heartbeat{}, err
	}
	if fresh.GetString("token") != token {
		return Heartbeat{Status: StatusLost}, nil
	}
	return Heartbeat{Status: StatusHeld, Version: fresh.GetString("version")}, nil
}

// Release ends the lease only when token and holder both match, and only
// when it is still timed. A late beacon from an older page cannot free the
// lease the member just took. Membership is not re-checked, so a removed
// member can still drop their own token.
func (m *Manager) Release(app core.App, userID, token string) error {
	if app == nil || userID == "" || len(token) != tokenLength {
		return nil
	}
	_, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`expires_at_ms`"+` = 0
		WHERE `+"`token`"+` = {:token}
		  AND `+"`holder`"+` = {:holder}
		  AND `+"`expires_at_ms`"+` > 0`, dbx.Params{
		"token":  token,
		"holder": userID,
	})
	return err
}

// AfterHolderCall records that the holder's own call finished. The conflict
// version stays put for that token. A takeover that landed during the call
// gets a new version so the taker cannot save data loaded before the call.
func (m *Manager) AfterHolderCall(app core.App, companyID, resource, recordID, token string) error {
	if app == nil {
		return ErrInvalidApp
	}
	if !m.enabled() {
		return nil
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return err
	}
	if _, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`changed_at_ms`"+` = {:now}
		WHERE `+"`company`"+` = {:company}
		  AND `+"`resource`"+` = {:resource}
		  AND `+"`record_id`"+` = {:record}`,
		dbParams(companyID, resource, recordID, map[string]any{"now": m.nowMs()})); err != nil {
		return err
	}
	if token == "" {
		return nil
	}
	_, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`version`"+` = {:version}
		WHERE `+"`company`"+` = {:company}
		  AND `+"`resource`"+` = {:resource}
		  AND `+"`record_id`"+` = {:record}
		  AND `+"`token`"+` <> {:token}`,
		dbParams(companyID, resource, recordID, map[string]any{
			"version": security.RandomString(versionLength),
			"token":   token,
		}))
	return err
}

// Prune deletes released rows nobody has touched for days. Live leases and
// rows changed inside the window are kept. Call this from the operator
// scheduler only; it is not a tenant route.
func (m *Manager) Prune(app core.App, days int) (int, error) {
	if app == nil {
		return 0, ErrInvalidApp
	}
	if days < 1 {
		days = 1
	}
	cutoff := m.nowMs() - int64(days)*86_400_000
	n, err := exec(app, `
		DELETE FROM `+"`"+Collection+"`"+`
		WHERE (`+"`expires_at_ms`"+` = 0 OR `+"`expires_at_ms`"+` < {:cutoff})
		  AND (`+"`changed_at_ms`"+` = 0 OR `+"`changed_at_ms`"+` < {:cutoff})
		  AND (`+"`acquired_at_ms`"+` = 0 OR `+"`acquired_at_ms`"+` < {:cutoff})`,
		dbx.Params{"cutoff": cutoff})
	return int(n), err
}

func (m *Manager) acquireOnce(app core.App, userID, companyID, resource, recordID string, takeOver bool) (Result, bool, error) {
	if err := m.freeDanglingHolder(app, companyID, resource, recordID); err != nil {
		return Result{}, false, err
	}
	now := m.nowMs()
	token := security.RandomString(tokenLength)
	version := security.RandomString(versionLength)
	expires := now + m.ttlMs()
	guard := "`expires_at_ms` <= {:now} OR `holder` = '' OR `holder` = {:holder}"
	if takeOver {
		guard = "1 = 1"
	}
	if _, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`token`"+` = {:token},
		    `+"`version`"+` = {:version},
		    `+"`holder`"+` = {:holder},
		    `+"`acquired_at_ms`"+` = {:now},
		    `+"`last_active_at_ms`"+` = {:now},
		    `+"`expires_at_ms`"+` = {:expires}
		WHERE `+"`company`"+` = {:company}
		  AND `+"`resource`"+` = {:resource}
		  AND `+"`record_id`"+` = {:record}
		  AND (`+guard+`)`,
		dbParams(companyID, resource, recordID, map[string]any{
			"token":   token,
			"version": version,
			"holder":  userID,
			"now":     now,
			"expires": expires,
		})); err != nil {
		if isUnique(err) {
			return Result{}, false, nil
		}
		return Result{}, false, err
	}
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil {
		return Result{}, false, err
	}
	if row == nil {
		col, err := app.FindCollectionByNameOrId(Collection)
		if err != nil {
			return Result{}, false, err
		}
		rec := core.NewRecord(col)
		rec.Set("company", companyID)
		rec.Set("resource", resource)
		rec.Set("record_id", recordID)
		rec.Set("holder", userID)
		rec.Set("token", token)
		rec.Set("version", version)
		rec.Set("acquired_at_ms", now)
		rec.Set("last_active_at_ms", now)
		rec.Set("expires_at_ms", expires)
		if err := app.Save(rec); err != nil {
			if isUnique(err) {
				return Result{}, false, nil
			}
			return Result{}, false, err
		}
		return m.acquiredResult(app, resource, recordID, token, version, 0, false), true, nil
	}
	if row.GetString("token") == token {
		result := m.acquiredResult(app, resource, recordID, token, version, 0, false)
		if changed := millis(row, "changed_at_ms"); changed > 0 {
			result.ChangedAtMs = changed
			result.HasChangedAt = true
		}
		return result, true, nil
	}
	blocked, err := m.blocked(app, companyID, resource, recordID)
	if err != nil {
		return Result{}, false, err
	}
	return blocked, true, nil
}

func (m *Manager) freeDanglingHolder(app core.App, companyID, resource, recordID string) error {
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil || row == nil {
		return err
	}
	holder := row.GetString("holder")
	if holder == "" {
		return nil
	}
	if _, err := app.FindRecordById(auth.CollectionUsers, holder); err == nil {
		return nil
	} else if !errors.Is(err, sqlErrNoRows) {
		return err
	}
	_, err = exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`holder`"+` = '',
		    `+"`expires_at_ms`"+` = 0
		WHERE `+"`id`"+` = {:id}
		  AND `+"`holder`"+` = {:holder}`, dbx.Params{
		"id":     row.Id,
		"holder": holder,
	})
	return err
}

func (m *Manager) blocked(app core.App, companyID, resource, recordID string) (Result, error) {
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil {
		return Result{}, err
	}
	holder := holderFrom(app, row)
	return Result{Holder: holder, Noun: recordNoun(app, resource, recordID)}, nil
}

func (m *Manager) lost(app core.App, companyID, resource, recordID, token, userID string) error {
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil {
		return err
	}
	noun := recordNoun(app, resource, recordID)
	now := m.nowMs()
	if row != nil && row.GetString("token") != token && m.rowHeld(app, row, now) {
		if row.GetString("holder") == userID {
			return &Lost{State: StateElsewhere, Noun: noun, Message: fmt.Sprintf("You're editing this %s in another tab or window, so changes here can't be saved.", noun)}
		}
		name, _ := holderName(app, row)
		return &Lost{
			State:      StateHeldBy,
			Noun:       noun,
			HolderName: name,
			Message:    fmt.Sprintf("%s is now editing this %s. Your unsaved changes can't be saved.", name, noun),
		}
	}
	return &Lost{
		State:   StateChanged,
		Noun:    noun,
		Message: fmt.Sprintf("Someone else opened or changed this %s after you did. Reload to see the latest version — your unsaved changes can't be saved.", noun),
	}
}

func (m *Manager) authorizeStaff(app core.App, userID, companyID, resource string) (*access.AuthorizedTenant, error) {
	sections, ok := RequiredStaffSections(resource)
	if !ok {
		return nil, ErrUnsupportedResource
	}
	user, err := app.FindRecordById(auth.CollectionUsers, userID)
	if err != nil {
		return nil, access.ErrUnauthenticated
	}
	principal, err := m.policy.ResolvePrincipal(app, user)
	if err != nil {
		return nil, err
	}
	opts := access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorStaff}}
	if len(sections) == 1 {
		opts.AllSections = sections
	} else {
		opts.AnySection = sections
	}
	return m.policy.AuthorizeCompanyByID(app, principal, companyID, opts)
}

func (m *Manager) memberStill(app core.App, companyID, userID, resource, recordID string) bool {
	sections, ok := RequiredStaffSections(resource)
	if !ok {
		return false
	}
	user, err := app.FindRecordById(auth.CollectionUsers, userID)
	if err != nil || !auth.IsStaffEligible(user) {
		return false
	}
	membership, err := liveMembership(app, companyID, userID)
	if err != nil || membership == nil {
		return false
	}
	if resource == ResourceContacts {
		return contactRolePermitted(app, companyID, membership, recordID) == nil
	}
	if resource == ResourceRecurringDocuments {
		return recurringDocumentSectionPermitted(app, companyID, membership, recordID)
	}
	if resource == ResourceBills || resource == ResourceBillPayments {
		return billResourceSectionPermitted(app, companyID, membership, resource, recordID) == nil
	}
	// Any listed section is enough. Deposits and cheques are opened from
	// banking or opening balances; a single-section resource still requires
	// that one section.
	for _, section := range sections {
		if auth.CanAccessSection(membership, section) {
			return true
		}
	}
	return false
}

func (m *Manager) acquiredResult(app core.App, resource, recordID, token, version string, changed int64, hasChanged bool) Result {
	result := Result{
		Acquired: true,
		Token:    token,
		Version:  version,
		Noun:     recordNoun(app, resource, recordID),
	}
	if hasChanged {
		result.ChangedAtMs = changed
		result.HasChangedAt = true
	}
	return result
}

func holderFrom(app core.App, row *core.Record) *Holder {
	if row == nil {
		return &Holder{Name: "Someone"}
	}
	name, id := holderName(app, row)
	return &Holder{
		UserID:         id,
		Name:           name,
		AcquiredAtMs:   millis(row, "acquired_at_ms"),
		LastActiveAtMs: millis(row, "last_active_at_ms"),
		ExpiresAtMs:    millis(row, "expires_at_ms"),
	}
}

func liveMembership(app core.App, companyID, userID string) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		auth.CollectionCompanyMembers,
		"company = {:company} && user = {:user} && active = true && revoked_at = ''",
		dbx.Params{"company": companyID, "user": userID},
	)
	if errors.Is(err, sqlErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func findLock(app core.App, companyID, resource, recordID string) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		Collection,
		"company = {:company} && resource = {:resource} && record_id = {:record}",
		dbx.Params{"company": companyID, "resource": resource, "record": recordID},
	)
	if errors.Is(err, sqlErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func findByToken(app core.App, token string) (*core.Record, error) {
	if len(token) != tokenLength {
		return nil, nil
	}
	rec, err := app.FindFirstRecordByFilter(Collection, "token = {:token}", dbx.Params{"token": token})
	if errors.Is(err, sqlErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func dbParams(companyID, resource, recordID string, extra map[string]any) dbx.Params {
	params := dbx.Params{
		"company":  companyID,
		"resource": resource,
		"record":   recordID,
	}
	for key, value := range extra {
		params[key] = value
	}
	return params
}

func exec(app core.App, query string, params dbx.Params) (int64, error) {
	var last error
	for attempt := 0; attempt < 6; attempt++ {
		res, err := app.DB().NewQuery(query).Bind(params).Execute()
		if err == nil {
			n, affErr := res.RowsAffected()
			return n, affErr
		}
		last = err
		if !isBusy(err) || attempt == 5 {
			return 0, err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return 0, last
}

func isBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked")
}

func isUnique(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") ||
		strings.Contains(msg, "validation_not_unique") ||
		strings.Contains(msg, "must be unique")
}
