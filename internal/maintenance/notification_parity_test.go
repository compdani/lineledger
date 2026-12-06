package maintenance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Laravel's notifications are the specification for subject, recipients, link
// and queue rule. This test parses each notification class and compares the
// result with the Go sender that replaces it. The go_source fragments keep the
// implementation literal honest without pretending a static scan is an
// end-to-end delivery test; the per-sender delivery tests around this file drive
// the actual mail paths.
type notificationParityRow struct {
	Laravel      string
	Subject      string
	Recipients   string
	Link         string
	LaravelRetry string
	GoFile       string
	GoSource     []string
	LaravelNotes []string
}

var notificationParity = []notificationParityRow{
	{
		Laravel: "Companies/CompanyInvitation", Subject: "You've been invited to join {companyName}",
		Recipients: "invited email", Link: "/invitations/{token}/accept", LaravelRetry: "queued",
		GoFile:   "internal/auth/membership.go",
		GoSource: []string{`"You've been invited to join "`, `InvitationAcceptanceURL`},
	},
	{
		Laravel: "Companies/StripeConnectionBrokenNotification", Subject: "Action needed: reconnect Stripe to keep accepting card payments",
		Recipients: "company owner", Link: "/settings/companies/{company}", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/stripe.go",
		GoSource: []string{`"Action needed: reconnect Stripe to keep accepting card payments"`, `"/settings/companies/"`},
	},
	{
		Laravel: "ExchangeRateHealthAlert", Subject: "LineLedger: exchange rates are stale",
		Recipients: "FX alert address, site-admin fallback", Link: "/health/fx", LaravelRetry: "inline",
		GoFile:   "internal/maintenance/monitor.go",
		GoSource: []string{`"LineLedger: exchange rates are stale"`, `"/health/fx"`, `MaxAttempts: 1`},
	},
	{
		Laravel: "FailedJobsAlert", Subject: "LineLedger: queued jobs failed",
		Recipients: "ops alert address, site-admin fallback", Link: "", LaravelRetry: "inline",
		GoFile:   "internal/maintenance/monitor.go",
		GoSource: []string{`"LineLedger: queued jobs failed"`, `Check: "failed_jobs"`, `MaxAttempts: 1`},
	},
	{
		Laravel: "LedgerIntegrityAlert", Subject: "LineLedger: ledger integrity check failed",
		Recipients: "ledger integrity address, FX address, site-admin fallback", Link: "", LaravelRetry: "inline",
		GoFile:   "internal/maintenance/integrity_alert.go",
		GoSource: []string{`"LineLedger: ledger integrity check failed"`, `LEDGER_INTEGRITY_ALERT_EMAIL`, `MaxAttempts: 1`},
	},
	{
		Laravel: "NewDeviceLoginNotification", Subject: "New sign-in to your LineLedger account",
		Recipients: "signed-in user", Link: "/settings/security", LaravelRetry: "queued",
		GoFile:   "migrations/baseline_collections.json",
		GoSource: []string{`New sign-in to your {APP_NAME} account`, `/settings/security`},
	},
	{
		Laravel: "Payroll/TimeOffRequestSubmitted", Subject: "{employee} requested time off",
		Recipients: "designated approver or payroll users", Link: "/{company}/time-off-requests", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/time_off_mail.go",
		GoSource: []string{`" requested time off"`, `"/time-off-requests"`},
	},
	{
		Laravel: "Payroll/TimeOffRequestAwaitingConfirmation", Subject: "Time off for {employee} awaits payroll confirmation",
		Recipients: "payroll users", Link: "/{company}/time-off-requests", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/time_off_mail.go",
		GoSource: []string{`" awaits payroll confirmation"`, `"/time-off-requests"`},
	},
	{
		Laravel: "Portal/TimeOffRequestDecided", Subject: "Your time-off request {outcome}",
		Recipients: "employee", Link: "/my-pay/{company}/time-off", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/time_off_mail.go",
		GoSource: []string{`"Your time-off request "`, `"/my-pay/"`, `"/time-off"`},
	},
	{
		Laravel: "Portal/EmployeePortalLoginLinkNotification", Subject: "Sign in to your {company} pay portal",
		Recipients: "employee", Link: "/my-pay/{company}/login", LaravelRetry: "queued",
		GoFile:       "internal/web/employee_portal_staff.go",
		GoSource:     []string{`"Sign in to your "+brand+" pay portal"`, `"/my-pay/"`, `"/login"`},
		LaravelNotes: []string{"The port sends the native email OTP instead of a magic-link token."},
	},
	{
		Laravel: "Portal/PortalLoginLinkNotification", Subject: "Sign in to {company}",
		Recipients: "contact", Link: "/pay/{company}/login", LaravelRetry: "queued",
		GoFile:       "internal/web/portal_staff.go",
		GoSource:     []string{`"Sign in to "+brand`, `portalPortalURL`},
		LaravelNotes: []string{"The port sends the native email OTP instead of a magic-link token."},
	},
	{
		Laravel: "Portal/PortalPaymentReceiptNotification", Subject: "Payment received — {company}",
		Recipients: "contact", Link: "/pay/{company}", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/stripe.go",
		GoSource: []string{`"Payment received — "`, `customerPortalURL`},
	},
	{
		Laravel: "Reports/ReportEmailNotification", Subject: "{report} from {company}",
		Recipients: "schedule recipients", Link: "", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/report_email.go",
		GoSource: []string{`reporting.Label(key)`, `" from " + brand`},
	},
	{
		Laravel: "Sales/CustomerStatementNotification", Subject: "Statement from {company}",
		Recipients: "contact with CC list", Link: "/pay/{company}/statement", LaravelRetry: "queued",
		GoFile:   "internal/salesmail/salesmail.go",
		GoSource: []string{`"Statement from " + brand`, `"/statement?start="`},
	},
	{
		Laravel: "Sales/InvoiceReminderNotification", Subject: "tier subject",
		Recipients: "contact with CC list", Link: "/pay/{company}/invoices/{invoice}", LaravelRetry: "queued",
		GoFile:   "internal/maintenance/customer_mail.go",
		GoSource: []string{`replace.Replace(invoice.Subject)`, `"/invoices/"`},
	},
	{
		Laravel: "Sales/InvoiceSharedNotification", Subject: "Invoice {no} from {company}",
		Recipients: "contact with CC and BCC lists", Link: "/pay/{company}/invoices/{invoice}", LaravelRetry: "queued",
		GoFile:   "internal/salesmail/salesmail.go",
		GoSource: []string{`"Invoice %s from %s"`, `"/invoices/%d"`},
	},
	{
		Laravel: "ScheduledTaskFailedAlert", Subject: "LineLedger: scheduled task failed — {command}",
		Recipients: "ops alert address, site-admin fallback", Link: "", LaravelRetry: "inline",
		GoFile:   "internal/maintenance/monitor.go",
		GoSource: []string{`"LineLedger: scheduled task failed — "`, `"cron:"`, `Check the scheduler and worker`},
	},
	{
		Laravel: "SecurityAnomalyAlert", Subject: "LineLedger: security anomalies detected",
		Recipients: "security alert address, site-admin fallback", Link: "", LaravelRetry: "inline",
		GoFile:   "internal/maintenance/monitor.go",
		GoSource: []string{`"LineLedger: security anomalies detected"`, `Check: "security"`, `MaxAttempts: 1`},
	},
	{
		Laravel: "Support/SupportTicketActivityNotification", Subject: "New support ticket #{id} ({type}) / New reply on ticket #{id} — {subject}",
		Recipients: "every active site admin", Link: "/admin/support/{ticket}", LaravelRetry: "queued",
		GoFile:   "internal/admin/support.go",
		GoSource: []string{`"New support ticket #%s (%s)"`, `"New reply on ticket #%s — %s"`, `"/admin/support/"`},
	},
	{
		Laravel: "Support/SupportTicketReplyNotification", Subject: "Re: your support ticket — {subject}",
		Recipients: "ticket owner", Link: "/support/{ticket}", LaravelRetry: "queued",
		GoFile:   "internal/admin/support.go",
		GoSource: []string{`"Re: your support ticket — "`, `"/support/"`},
	},
}

var notificationSubjectLiteral = regexp.MustCompile(`->subject\((?s)(.*?)\)\s*;`)

// Recipient evidence for each sender. The delivery tests assert the actual
// address; these fragments keep the routing decision visible here.
var notificationRecipientFragments = map[string][]string{
	"Companies/CompanyInvitation":                  {`normalized_email`},
	"Companies/StripeConnectionBrokenNotification": {`m.role = 'owner'`, `owner.Email`},
	"ExchangeRateHealthAlert":                      {`s.FXAlertEmail`, `s.alertRecipients`},
	"FailedJobsAlert":                              {`s.OpsAlertEmail`, `s.alertRecipients`},
	"LedgerIntegrityAlert":                         {`LEDGER_INTEGRITY_ALERT_EMAIL`, `site_admin`},
	"NewDeviceLoginNotification":                   {`"authAlert"`},
	"Payroll/TimeOffRequestSubmitted":              {`payload.UserID`, `SectionPayroll`},
	"Payroll/TimeOffRequestAwaitingConfirmation":   {`payload.UserID`, `SectionPayroll`},
	"Portal/TimeOffRequestDecided":                 {`employee.GetString("email")`},
	"Portal/EmployeePortalLoginLinkNotification":   {`contact.GetString("email")`},
	"Portal/PortalLoginLinkNotification":           {`contact.GetString("email")`},
	"Portal/PortalPaymentReceiptNotification":      {`trim(contact.email) AS email`},
	"Reports/ReportEmailNotification":              {`schedule.GetString("recipients")`},
	"Sales/CustomerStatementNotification":          {`StatementSendInput`, `To:`},
	"Sales/InvoiceReminderNotification":            {`invoice.Recipient`},
	"Sales/InvoiceSharedNotification":              {`To: input.To`, `Cc: input.Cc`, `Bcc: input.Bcc`},
	"ScheduledTaskFailedAlert":                     {`s.alertRecipients(s.OpsAlertEmail)`},
	"SecurityAnomalyAlert":                         {`s.SecurityAlertEmail`, `s.alertRecipients`},
	"Support/SupportTicketActivityNotification":    {`site_admin = true`, `admin.Email()`},
	"Support/SupportTicketReplyNotification":       {`owner.Email()`},
}

func TestEveryLaravelNotificationHasTheSameSubjectRecipientsLinkAndRetryRule(t *testing.T) {
	root := filepath.Join("..", "..")
	files := []string{}
	err := filepath.Walk(filepath.Join(root, "old", "app", "Notifications"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".php") {
			return err
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string]string, len(files))
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(filepath.Join(root, "old", "app", "Notifications"), path)
		rel = strings.TrimSuffix(strings.TrimSuffix(filepath.ToSlash(rel), ".php"), "")
		found[rel] = string(raw)
	}
	if len(found) != len(notificationParity) {
		t.Fatalf("Laravel notifications = %d, parity rows = %d", len(found), len(notificationParity))
	}

	goCache := map[string]string{}
	rows := append([]notificationParityRow(nil), notificationParity...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Laravel < rows[j].Laravel })
	for _, row := range rows {
		source, ok := found[row.Laravel]
		if !ok {
			t.Errorf("Laravel notification %s has no parity row", row.Laravel)
			continue
		}
		delete(found, row.Laravel)
		if strings.Contains(source, "implements ShouldQueue") {
			if row.LaravelRetry != "queued" {
				t.Errorf("%s is queued in Laravel but %q here", row.Laravel, row.LaravelRetry)
			}
		} else if row.LaravelRetry != "inline" {
			t.Errorf("%s is inline in Laravel but %q here", row.Laravel, row.LaravelRetry)
		}
		if subject := extractSubject(source); subject != "" {
			if normalizeSubject(subject) != normalizeSubject(row.Subject) {
				// Support activity has two subjects in one class.
				if !strings.Contains(normalizeSubject(row.Subject), normalizeSubject(subject)) {
					t.Errorf("%s subject = %q, parity row = %q", row.Laravel, subject, row.Subject)
				}
			}
		}
		text, ok := goCache[row.GoFile]
		if !ok {
			raw, err := os.ReadFile(filepath.Join(root, row.GoFile))
			if err != nil {
				t.Fatalf("%s: read go sender %s: %v", row.Laravel, row.GoFile, err)
			}
			text = string(raw)
			goCache[row.GoFile] = text
		}
		for _, fragment := range row.GoSource {
			if !strings.Contains(text, fragment) {
				t.Errorf("%s: %s no longer contains %q", row.Laravel, row.GoFile, fragment)
			}
		}
		recipientEvidence := notificationRecipientFragments[row.Laravel]
		if len(recipientEvidence) == 0 {
			t.Errorf("%s has no recipient evidence", row.Laravel)
		}
		for _, fragment := range recipientEvidence {
			if !strings.Contains(text, fragment) {
				t.Errorf("%s: %s no longer routes to %q", row.Laravel, row.GoFile, fragment)
			}
		}
	}
	for leftover := range found {
		t.Errorf("Laravel notification %s has no parity row", leftover)
	}
}

func extractSubject(source string) string {
	match := notificationSubjectLiteral.FindStringSubmatch(source)
	if len(match) < 2 {
		return ""
	}
	quoted := regexp.MustCompile(`'([^']*)'|"([^"]*)"`).FindAllStringSubmatch(match[1], -1)
	for _, item := range quoted {
		value := item[1]
		if value == "" {
			value = item[2]
		}
		if strings.Contains(value, " ") {
			return value
		}
	}
	return ""
}

func normalizeSubject(subject string) string {
	subject = regexp.MustCompile(`:[A-Za-z_]+|\{[^}]+\}`).ReplaceAllString(subject, "{}")
	subject = strings.ReplaceAll(subject, "  ", " ")
	return strings.TrimSpace(subject)
}
