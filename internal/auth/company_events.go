package auth

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// RecordCompanySwitched records Laravel's company_switched event with the tab's
// origin slug and the chosen destination. The caller resolves the origin from
// the request's `from` field only when it still names a live membership.
func RecordCompanySwitched(app core.App, user *core.Record, fromSlug, toSlug string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventCompanySwitched,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		CompanyID:       user.GetString("current_company"),
		Metadata: map[string]any{
			"from_company_slug": fromSlug,
			"to_company_slug":   toSlug,
		},
	})
}

// RecordInboundEmailSettingChanged stores Laravel's
// inbound_email_setting_changed security event.
func RecordInboundEmailSettingChanged(app core.App, user *core.Record, companyID string, enabled bool) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventInboundEmailSettingChanged,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		CompanyID:       companyID,
		Metadata:        map[string]any{"enabled": enabled},
	})
}

// RecordInboundEmailTokenRotated stores Laravel's
// inbound_email_token_rotated security event. The token itself is never logged.
func RecordInboundEmailTokenRotated(app core.App, user *core.Record, companyID string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventInboundEmailTokenRotated,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		CompanyID:       companyID,
	})
}
