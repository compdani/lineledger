// Package auth implements LineLedger's native PocketBase authentication
// boundary hooks and identity services for Phase 1 (migration plan items 11–12).
package auth

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Collection names managed by the Phase 1 identity migrations.
const (
	CollectionUsers                 = "users"
	CollectionCustomerPortal        = "customer_portal_accounts"
	CollectionEmployeePortal        = "employee_portal_accounts"
	CollectionSiteSettings          = "site_settings"
	CollectionCompanies             = "companies"
	CollectionCompanyMembers        = "company_members"
	CollectionUserPreferences       = "user_preferences"
	CollectionChallengeReservations = "ll_auth_challenge_reservations"
	CollectionPortalContactLinks    = "portal_contact_links"
	CollectionCompanyInvitations    = "company_invitations"
	CollectionLegalAcceptances      = "legal_acceptances"
	CollectionSecurityEvents        = "security_events"
	CollectionAuditRows             = "ll_audit_rows"
)

// Token and challenge windows mandated by migration plan item 12.
const (
	StaffTokenDuration      = 8 * time.Hour
	PortalTokenDuration     = time.Hour
	OTPDuration             = 5 * time.Minute
	MFADuration             = 5 * time.Minute
	StepUpMaxAge            = 10 * time.Minute
	ReservationExpiryBuffer = 5 * time.Minute
	// DefaultInvitationTTL matches the Laravel invite-member modal's
	// now()->addDays(3).
	DefaultInvitationTTL = 72 * time.Hour
)

// Site setting keys.
const (
	SiteSettingRegistrationsEnabled = "registrations_enabled"
	SiteSettingMaintenanceMode      = "maintenance_mode"
)

// PortalAudience identifies one of the two separate OTP-only portal collections.
type PortalAudience string

const (
	AudienceCustomer PortalAudience = "customer"
	AudienceEmployee PortalAudience = "employee"
)

// IsValid reports whether a is a supported portal audience.
func (a PortalAudience) IsValid() bool {
	return a == AudienceCustomer || a == AudienceEmployee
}

// CollectionName returns the PocketBase auth collection backing this audience.
func (a PortalAudience) CollectionName() string {
	switch a {
	case AudienceCustomer:
		return CollectionCustomerPortal
	case AudienceEmployee:
		return CollectionEmployeePortal
	default:
		return ""
	}
}

// LinkAccountField returns the typed relation column on portal_contact_links
// corresponding to this audience.
func (a PortalAudience) LinkAccountField() string {
	switch a {
	case AudienceCustomer:
		return "customer_account"
	case AudienceEmployee:
		return "employee_account"
	default:
		return ""
	}
}

// PortalAudienceForCollection resolves a portal auth collection name to its audience.
func PortalAudienceForCollection(collectionName string) (PortalAudience, bool) {
	switch collectionName {
	case CollectionCustomerPortal:
		return AudienceCustomer, true
	case CollectionEmployeePortal:
		return AudienceEmployee, true
	default:
		return "", false
	}
}

// Portal contact link statuses.
const (
	PortalLinkActive         = "active"
	PortalLinkReconciliation = "reconciliation"
	PortalLinkRevoked        = "revoked"
)

// CompanyRole mirrors app/Enums/CompanyRole.php.
type CompanyRole string

const (
	RoleOwner      CompanyRole = "owner"
	RoleAdmin      CompanyRole = "admin"
	RoleAccountant CompanyRole = "accountant"
	RoleCustom     CompanyRole = "custom"
)

// AllCompanyRoles returns every supported company role.
func AllCompanyRoles() []CompanyRole {
	return []CompanyRole{RoleOwner, RoleAdmin, RoleAccountant, RoleCustom}
}

// IsValid reports whether r is a defined company role.
func (r CompanyRole) IsValid() bool {
	switch r {
	case RoleOwner, RoleAdmin, RoleAccountant, RoleCustom:
		return true
	default:
		return false
	}
}

// IsAssignable reports whether r can be assigned via member invitations (excludes owner).
func (r CompanyRole) IsAssignable() bool {
	return r == RoleAdmin || r == RoleAccountant || r == RoleCustom
}

// Level returns the privilege hierarchy level matching CompanyRole::level().
func (r CompanyRole) Level() int {
	switch r {
	case RoleOwner:
		return 4
	case RoleAdmin:
		return 3
	case RoleAccountant:
		return 2
	case RoleCustom:
		return 1
	default:
		return 0
	}
}

// IsAtLeast reports whether r is at least as privileged as other.
func (r CompanyRole) IsAtLeast(other CompanyRole) bool {
	return r.Level() >= other.Level()
}

// CompanyPermission mirrors app/Enums/CompanyPermission.php.
type CompanyPermission string

const (
	PermUpdateCompany    CompanyPermission = "company:update"
	PermDeleteCompany    CompanyPermission = "company:delete"
	PermAddMember        CompanyPermission = "member:add"
	PermUpdateMember     CompanyPermission = "member:update"
	PermRemoveMember     CompanyPermission = "member:remove"
	PermCreateInvitation CompanyPermission = "invitation:create"
	PermCancelInvitation CompanyPermission = "invitation:cancel"
)

// Permissions returns the company management permissions granted by r.
func (r CompanyRole) Permissions() []CompanyPermission {
	switch r {
	case RoleOwner:
		return []CompanyPermission{
			PermUpdateCompany,
			PermDeleteCompany,
			PermAddMember,
			PermUpdateMember,
			PermRemoveMember,
			PermCreateInvitation,
			PermCancelInvitation,
		}
	case RoleAdmin:
		return []CompanyPermission{
			PermUpdateCompany,
			PermCreateInvitation,
			PermCancelInvitation,
		}
	default:
		return nil
	}
}

// HasPermission reports whether r grants perm.
func (r CompanyRole) HasPermission(perm CompanyPermission) bool {
	return slices.Contains(r.Permissions(), perm)
}

// Section mirrors app/Enums/Section.php.
type Section string

const (
	SectionCustomers   Section = "customers"
	SectionVendors     Section = "vendors"
	SectionEmployees   Section = "employees"
	SectionPayroll     Section = "payroll"
	SectionInventory   Section = "inventory"
	SectionAccounting  Section = "accounting"
	SectionBanking     Section = "banking"
	SectionInbox       Section = "inbox"
	SectionFundraising Section = "fundraising"
	SectionReports     Section = "reports"
	SectionLists       Section = "lists"
	SectionDocuments   Section = "documents"
	SectionSettings    Section = "settings"
)

// AllSections returns all 13 application sections in canonical order.
func AllSections() []Section {
	return []Section{
		SectionCustomers,
		SectionVendors,
		SectionEmployees,
		SectionPayroll,
		SectionInventory,
		SectionAccounting,
		SectionBanking,
		SectionInbox,
		SectionFundraising,
		SectionReports,
		SectionLists,
		SectionDocuments,
		SectionSettings,
	}
}

// IsValid reports whether s is a defined application section.
func (s Section) IsValid() bool {
	return slices.Contains(AllSections(), s)
}

// Sections returns the fixed sections granted by preset roles.
// Custom returns nil because its sections come from membership storage.
func (r CompanyRole) Sections() []Section {
	switch r {
	case RoleOwner, RoleAdmin:
		return AllSections()
	case RoleAccountant:
		out := make([]Section, 0, len(AllSections())-1)
		for _, s := range AllSections() {
			if s != SectionSettings {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// EffectiveSections returns the deduplicated sections granted to a role plus
// any stored custom section selections.
func EffectiveSections(role CompanyRole, custom []string) []Section {
	if role != RoleCustom {
		return role.Sections()
	}

	seen := make(map[Section]struct{}, len(custom))
	out := make([]Section, 0, len(custom))
	for _, raw := range custom {
		s := Section(raw)
		if !s.IsValid() {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// Security event names aligned with app/Enums/SecurityEvent.php plus PocketBase
// auth boundary events.
const (
	EventLoginSucceeded             = "login_succeeded"
	EventLoginFromNewDevice         = "login_from_new_device"
	EventLoginFailed                = "login_failed"
	EventTwoFactorChallenged        = "two_factor_challenged"
	EventTwoFactorPassed            = "two_factor_passed"
	EventTwoFactorFailed            = "two_factor_failed"
	EventEmailVerified              = "email_verified"
	EventPasswordResetRequested     = "password_reset_requested"
	EventPasswordReset              = "password_reset"
	EventPasswordChanged            = "password_changed"
	EventTwoFactorConfirmed         = "two_factor_confirmed"
	EventEmailChangeRequested       = "email_change_requested"
	EventEmailChangeConfirmed       = "email_change_confirmed"
	EventSignupCompleted            = "signup_completed"
	EventSignupBlocked              = "signup_blocked"
	EventAuthRefreshBlocked         = "auth_refresh_blocked"
	EventLogoutAll                  = "logout_all"
	EventTokenKeyRotated            = "token_key_rotated"
	EventUserDisabled               = "user_disabled"
	EventUserEnabled                = "user_enabled"
	EventUserUpdatedByAdmin         = "user_updated_by_admin"
	EventCompanySwitched            = "company_switched"
	EventCompanyMemberInvited       = "company_member_invited"
	EventCompanyInvitationCancelled = "company_invitation_cancelled"
	EventCompanyMemberJoined        = "company_member_joined"
	EventCompanyMemberRoleChanged   = "company_member_role_changed"
	EventCompanyMemberRemoved       = "company_member_removed"
	EventPortalLoginSucceeded       = "portal_login_succeeded"
	EventPortalLoginDenied          = "portal_login_denied"
	EventPortalLinkEnrolled         = "portal_link_enrolled"
	EventPortalLinkRevoked          = "portal_link_revoked"
	EventPortalLinkReconciliation   = "portal_link_reconciliation"
	EventEmployeePortalInfoUpdated  = "employee_portal_info_updated"
	EventEmployeePortalLoggedOut    = "employee_portal_logged_out"
	EventInboundEmailSettingChanged = "inbound_email_setting_changed"
	EventInboundEmailTokenRotated   = "inbound_email_token_rotated"
)

// EventEmployeePortalPasswordChanged is the employee self-service password
// change event; the contact id and first-time flag live in metadata.
const EventEmployeePortalPasswordChanged = "employee_portal_password_changed"

// Sentinel errors returned by auth services.
var (
	ErrInvalidAudience           = errors.New("invalid portal audience")
	ErrInvalidEmail              = errors.New("invalid email address")
	ErrInvalidName               = errors.New("invalid name")
	ErrPasswordMismatch          = errors.New("password confirmation does not match")
	ErrInvalidRole               = errors.New("invalid company role")
	ErrInvalidSections           = errors.New("invalid section selection")
	ErrIneligibleAccount         = errors.New("account is not eligible")
	ErrCompanyInactive           = errors.New("company is inactive or deleted")
	ErrMembershipNotFound        = errors.New("active company membership not found")
	ErrRegistrationsClosed       = errors.New("registration is currently closed")
	ErrTokenInvalid              = errors.New("invalid auth token")
	ErrTokenNotRefreshable       = errors.New("static or impersonation tokens are not permitted for step-up actions")
	ErrTokenTooOld               = errors.New("recent reauthentication is required")
	ErrInvitationInvalid         = errors.New("invalid invitation token")
	ErrInvitationExpired         = errors.New("invitation has expired")
	ErrInvitationAlreadyAccepted = errors.New("invitation has already been accepted")
	ErrInvitationCancelled       = errors.New("invitation has been cancelled")
	ErrInvitationEmailMismatch   = errors.New("invitation email does not match the verified user email")
	ErrAlreadyCompanyMember      = errors.New("this email already belongs to an active company member")
	ErrInvitationDuplicate       = errors.New("a pending invitation already exists for this email")
	ErrMemberNotFound            = errors.New("company member not found")
	ErrMemberPermissionDenied    = errors.New("insufficient company membership permission")
	ErrCannotModifySelf          = errors.New("you cannot change your own company membership")
	ErrLastOwner                 = errors.New("a company must keep at least one active owner")
	ErrEmailAlreadyRegistered    = errors.New("an account already exists for this email address")
	ErrWeakPassword              = errors.New("password does not meet the staff password policy")
	ErrPasswordTooLong           = errors.New("password exceeds the 72-byte bcrypt limit")
	ErrTermsNotAccepted          = errors.New("the terms of service and privacy policy must be accepted")
	ErrPortalLinkAmbiguous       = errors.New("ambiguous portal contact link requires reconciliation")
	ErrPortalAccessDenied        = errors.New("portal access denied")
)

// PasswordPolicyMessage is the Laravel-style validation message returned when
// a staff password fails ValidateStaffPassword.
const PasswordPolicyMessage = "Use at least 12 characters with upper- and lowercase letters, a number, and a symbol."

// NormalizeEmail returns the canonical lowercase trimmed email address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
