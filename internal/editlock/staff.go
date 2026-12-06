package editlock

import (
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// BeginStaffWrite checks one staff mutation of an existing record inside the
// caller's transaction. txApp is that transaction. recordID is the PocketBase
// id. The returned finish function must run in the same transaction after the
// mutation is staged and before the record is deleted.
//
// A token and version renews that holder's lease (Verify). Afterward, finish
// calls AfterHolderCall so the same token can save again. An empty token and
// version is a show-page action: it is allowed when nobody else holds the
// lease, and finish calls Touch so an open editor cannot save over the change.
// A token without a version, or a version without a token, cannot skip the
// check. Idempotent replays must not call this; a released token is irrelevant
// once the stored response is returned.
//
// A disabled manager returns a nil finish and a nil error. The caller then
// writes exactly as it did without a lease.
func (m *Manager) BeginStaffWrite(txApp core.App, userID, companyID, resource, recordID, token, version string) (func(core.App) error, error) {
	if txApp == nil {
		return nil, ErrInvalidApp
	}
	if m == nil || !m.enabled() {
		return nil, nil
	}
	if err := m.requireRecord(txApp, companyID, resource, recordID); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	version = strings.TrimSpace(version)
	if token == "" && version == "" {
		row, err := findLock(txApp, companyID, resource, recordID)
		if err != nil {
			return nil, err
		}
		if row != nil && m.rowHeld(txApp, row, m.nowMs()) && row.GetString("holder") != userID {
			return nil, m.lockedFrom(txApp, resource, row)
		}
		return func(tx core.App) error {
			return m.Touch(tx, companyID, resource, recordID)
		}, nil
	}
	if len(token) != tokenLength || version == "" {
		return nil, m.lost(txApp, companyID, resource, recordID, token, userID)
	}
	if err := m.Verify(txApp, userID, companyID, resource, recordID, token, version, true); err != nil {
		return nil, err
	}
	return func(tx core.App) error {
		return m.AfterHolderCall(tx, companyID, resource, recordID, token)
	}, nil
}

// OtherHolder is the member holding a live lease, excluding viewerID.
// A free record, a lease held by the viewer, and a disabled manager return nil.
func (m *Manager) OtherHolder(app core.App, viewerID, companyID, resource, recordID string) (*Holder, error) {
	if app == nil {
		return nil, ErrInvalidApp
	}
	if m == nil || !m.enabled() {
		return nil, nil
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return nil, err
	}
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil || row == nil || !m.rowHeld(app, row, m.nowMs()) || row.GetString("holder") == viewerID {
		return nil, err
	}
	return holderFrom(app, row), nil
}
