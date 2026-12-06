package companies

import (
	"context"
	"fmt"
	"math"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// PayrollSettings is the US-generic part of Laravel's settings/payroll screen.
// CRA/Revenu Québec identifiers, dental codes, remittance frequency, the
// federal-regulation flag, workers' compensation rates and provincial pay
// statement rules stay out with the Canadian payroll scope.
type PayrollSettings struct {
	StandardAnnualHours          int    `json:"standard_annual_hours"`
	OvertimeWeeklyThresholdHours string `json:"overtime_weekly_threshold_hours"`
	BankedOvertimeLiability      bool   `json:"banked_overtime_liability"`
	PortalTeamCalendar           bool   `json:"portal_team_calendar"`
	PayrollContactName           string `json:"payroll_contact_name"`
	PayrollContactEmail          string `json:"payroll_contact_email"`
	PayrollContactPhone          string `json:"payroll_contact_phone"`
	PayrollWorkLocation          string `json:"payroll_work_location"`
	Updated                      string `json:"updated"`
}

// UpdatePayrollSettingsInput is a full settings save. Omitted fields keep the
// stored value so an older caller never clears a field it does not know.
type UpdatePayrollSettingsInput struct {
	StandardAnnualHours          *int    `json:"standard_annual_hours"`
	OvertimeWeeklyThresholdHours *string `json:"overtime_weekly_threshold_hours"`
	BankedOvertimeLiability      *bool   `json:"banked_overtime_liability"`
	PortalTeamCalendar           *bool   `json:"portal_team_calendar"`
	PayrollContactName           *string `json:"payroll_contact_name"`
	PayrollContactEmail          *string `json:"payroll_contact_email"`
	PayrollContactPhone          *string `json:"payroll_contact_phone"`
	PayrollWorkLocation          *string `json:"payroll_work_location"`
}

// payrollSettingsAuthOptions mirrors the Laravel page gate: the Settings
// section, which owners and admins hold; the save itself has no company:update
// Gate in Laravel.
var payrollSettingsAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionSettings},
}

// GetPayrollSettings returns the generic payroll defaults.
func (s *Service) GetPayrollSettings(ctx context.Context, actor *access.Principal, slug string) (PayrollSettings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PayrollSettings{}, access.ErrInvalidActor
	}
	var out PayrollSettings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, payrollSettingsAuthOptions)
		if err != nil {
			return err
		}
		out = payrollSettingsView(tenant.Company)
		return nil
	})
	return out, err
}

// UpdatePayrollSettings saves the generic payroll defaults.
func (s *Service) UpdatePayrollSettings(ctx context.Context, actor *access.Principal, slug string, input UpdatePayrollSettingsInput) (PayrollSettings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PayrollSettings{}, access.ErrInvalidActor
	}
	var out PayrollSettings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, payrollSettingsAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		validation := &ValidationError{Fields: map[string][]string{}}
		if input.StandardAnnualHours != nil {
			if *input.StandardAnnualHours < 1 || *input.StandardAnnualHours > 8760 {
				validation.add("standard_annual_hours", "Standard annual hours must be between 1 and 8760.")
			}
		}
		threshold := ""
		if input.OvertimeWeeklyThresholdHours != nil {
			raw := strings.TrimSpace(*input.OvertimeWeeklyThresholdHours)
			if raw != "" {
				value, err := strconv.ParseFloat(raw, 64)
				if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 168 {
					validation.add("overtime_weekly_threshold_hours", "The weekly overtime threshold must be between 0 and 168 hours.")
				} else {
					threshold = strconv.FormatFloat(value, 'f', 2, 64)
				}
			}
		}
		if input.PayrollContactPhone != nil {
			value := strings.TrimSpace(*input.PayrollContactPhone)
			if value != "" && !validPayrollContactPhone(value) {
				validation.add("payroll_contact_phone", "Enter a 10-digit phone number, for example 613-555-0101 (add an extension with \"ext.\").")
			}
		}
		if input.PayrollContactEmail != nil {
			value := strings.TrimSpace(*input.PayrollContactEmail)
			if value != "" {
				if len(value) > 255 {
					validation.add("payroll_contact_email", "The contact email must not be greater than 255 characters.")
				} else if address, err := mail.ParseAddress(value); err != nil || address.Address != value {
					validation.add("payroll_contact_email", "Enter a valid email address.")
				}
			}
		}
		for field, value := range map[string]string{
			"payroll_contact_name":  stringValue(input.PayrollContactName),
			"payroll_contact_phone": stringValue(input.PayrollContactPhone),
			"payroll_work_location": stringValue(input.PayrollWorkLocation),
		} {
			limit := 255
			if field == "payroll_contact_phone" {
				limit = 50
			} else if field == "payroll_work_location" {
				limit = 500
			}
			if utf8.RuneCountInString(value) > limit {
				validation.add(field, fmt.Sprintf("This field must not be greater than %d characters.", limit))
			}
		}
		if len(validation.Fields) > 0 {
			return validation
		}

		if input.StandardAnnualHours != nil {
			company.Set("payroll_standard_annual_hours", *input.StandardAnnualHours)
		}
		if input.OvertimeWeeklyThresholdHours != nil {
			company.Set("payroll_overtime_weekly_threshold_hours", threshold)
		}
		if input.BankedOvertimeLiability != nil {
			company.Set("payroll_banked_overtime_liability", *input.BankedOvertimeLiability)
		}
		if input.PortalTeamCalendar != nil {
			company.Set("portal_team_calendar", *input.PortalTeamCalendar)
		}
		if input.PayrollContactName != nil {
			company.Set("payroll_contact_name", strings.TrimSpace(*input.PayrollContactName))
		}
		if input.PayrollContactEmail != nil {
			company.Set("payroll_contact_email", strings.TrimSpace(*input.PayrollContactEmail))
		}
		if input.PayrollContactPhone != nil {
			company.Set("payroll_contact_phone", strings.TrimSpace(*input.PayrollContactPhone))
		}
		if input.PayrollWorkLocation != nil {
			company.Set("payroll_work_location", strings.TrimSpace(*input.PayrollWorkLocation))
		}
		if err := txApp.Save(company); err != nil {
			return fmt.Errorf("save payroll settings: %w", err)
		}
		out = payrollSettingsView(company)
		return nil
	})
	return out, err
}

func payrollSettingsView(company *core.Record) PayrollSettings {
	hours := int(company.GetInt64("payroll_standard_annual_hours"))
	if hours <= 0 {
		hours = 2080
	}
	updated := ""
	if value := company.GetDateTime("updated"); !value.IsZero() {
		updated = value.Time().UTC().Format(time.RFC3339)
	}
	return PayrollSettings{
		StandardAnnualHours:          hours,
		OvertimeWeeklyThresholdHours: strings.TrimSpace(company.GetString("payroll_overtime_weekly_threshold_hours")),
		BankedOvertimeLiability:      company.GetBool("payroll_banked_overtime_liability"),
		PortalTeamCalendar:           company.GetBool("portal_team_calendar"),
		PayrollContactName:           company.GetString("payroll_contact_name"),
		PayrollContactEmail:          company.GetString("payroll_contact_email"),
		PayrollContactPhone:          company.GetString("payroll_contact_phone"),
		PayrollWorkLocation:          company.GetString("payroll_work_location"),
		Updated:                      updated,
	}
}

// payrollPhoneExtension matches Laravel's PayrollContactPhone parser: an
// optional extension marker followed by up to five digits at the end.
var payrollPhoneExtension = regexp.MustCompile(`(?i)^(.*?)\s*(?:ext\.?|extension|poste|x|#)\s*(\d{1,5})$`)

// validPayrollContactPhone accepts a 10-digit North American number (an
// optional leading 1 is dropped), with Laravel's separators and extension.
func validPayrollContactPhone(raw string) bool {
	phone := strings.TrimSpace(raw)
	if match := payrollPhoneExtension.FindStringSubmatch(phone); match != nil {
		phone = match[1]
	}
	digits := make([]byte, 0, len(phone))
	for i := 0; i < len(phone); i++ {
		c := phone[i]
		switch {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case strings.ContainsRune(" \t\n\r\f\v", rune(c)) || c == '(' || c == ')' || c == '.' || c == '+' || c == '-':
		default:
			return false
		}
	}
	if len(digits) == 11 && digits[0] == '1' {
		digits = digits[1:]
	}
	return len(digits) == 10
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}
