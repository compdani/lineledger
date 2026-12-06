package auth

import "ganigeorgiev.com/pocketbase/pocketbase/core"

// RecordEmployeePortalInfoUpdated appends Laravel's
// employee_portal_info_updated security event. It records only the names of the
// changed address fields, never their values, the tax identifier or a bank
// account.
func RecordEmployeePortalInfoUpdated(app core.App, companyID, accountID, email, contactRef string, changed []string, ip, userAgent string) error {
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventEmployeePortalInfoUpdated,
		ActorCollection: CollectionEmployeePortal,
		ActorID:         accountID,
		CompanyID:       companyID,
		AttemptedEmail:  email,
		Metadata: map[string]any{
			"contact_id":             contactRef,
			"address_fields_changed": changed,
		},
		IPAddress: ip,
		UserAgent: userAgent,
	})
}

// RecordEmployeePortalPasswordChanged appends Laravel's
// employee_portal_password_changed security event. It records the contact and
// whether this was first-time setup; the password and its hash never appear.
func RecordEmployeePortalPasswordChanged(app core.App, companyID, accountID, email, contactRef string, firstTime bool, ip, userAgent string) error {
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventEmployeePortalPasswordChanged,
		ActorCollection: CollectionEmployeePortal,
		ActorID:         accountID,
		CompanyID:       companyID,
		AttemptedEmail:  email,
		Metadata: map[string]any{
			"contact_id":       contactRef,
			"first_time_setup": firstTime,
		},
		IPAddress: ip,
		UserAgent: userAgent,
	})
}

// RecordEmployeePortalPasswordLogin records a password sign-in success or
// failure like the emailed-code sign-ins. The reason never contains the
// submitted password or hash.
func RecordEmployeePortalPasswordLogin(app core.App, companyID, accountID, email string, success bool, reason, ip, userAgent string) error {
	event := EventPortalLoginDenied
	if success {
		event = EventPortalLoginSucceeded
	}
	metadata := map[string]any{"audience": string(AudienceEmployee), "method": "password"}
	if reason != "" {
		metadata["reason"] = reason
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           event,
		ActorCollection: CollectionEmployeePortal,
		ActorID:         accountID,
		CompanyID:       companyID,
		AttemptedEmail:  email,
		Metadata:        metadata,
		IPAddress:       ip,
		UserAgent:       userAgent,
	})
}

// RecordEmployeePortalLoggedOut records the server-side session revocation a
// portal logout performs.
func RecordEmployeePortalLoggedOut(app core.App, companyID, accountID, email, ip, userAgent string) error {
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventEmployeePortalLoggedOut,
		ActorCollection: CollectionEmployeePortal,
		ActorID:         accountID,
		CompanyID:       companyID,
		AttemptedEmail:  email,
		IPAddress:       ip,
		UserAgent:       userAgent,
	})
}
