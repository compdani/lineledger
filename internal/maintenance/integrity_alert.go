package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
)

// IntegrityAlertSubject matches App\Notifications\LedgerIntegrityAlert.
const IntegrityAlertSubject = "LineLedger: ledger integrity check failed"

// IntegrityAlertRecipients mirrors AlertRecipients::for(
// 'services.ledger_integrity.alert_email'): the dedicated ledger integrity
// address, then the exchange-rate health address, then every active, verified
// site admin. A configured-but-blank address falls through to the admins so a
// one-click install still reaches whoever runs it.
func IntegrityAlertRecipients(app core.App) ([]string, error) {
	recipient := strings.TrimSpace(os.Getenv("LEDGER_INTEGRITY_ALERT_EMAIL"))
	if recipient == "" {
		recipient = strings.TrimSpace(os.Getenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL"))
	}
	if recipient != "" {
		return []string{recipient}, nil
	}
	admins, err := app.FindRecordsByFilter("users",
		"site_admin = true && active = true && verified = true && disabled_at = ''", "created", 0, 0)
	if err != nil {
		return nil, err
	}
	recipients := make([]string, 0, len(admins))
	for _, admin := range admins {
		if email := strings.TrimSpace(admin.Email()); email != "" {
			recipients = append(recipients, email)
		}
	}
	return recipients, nil
}

// QueueIntegrityAlert writes Laravel's LedgerIntegrityAlert email to the
// durable outbox for one company's nightly integrity finding. The run window
// is part of the dedupe key, so a retried or repeated tick for the same window
// emails once, while the next night's finding emails again. Nothing is sent
// here: the outbox worker delivers it (and logs it when SMTP is unconfigured),
// which keeps tests free of live mail.
func QueueIntegrityAlert(
	ctx context.Context,
	app core.App,
	companyID string,
	windowOn string,
	issues []string,
	now time.Time,
) ([]string, error) {
	if app == nil || app.DB() == nil {
		return nil, fmt.Errorf("integrity alert requires a PocketBase app")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	recipients, err := IntegrityAlertRecipients(app)
	if err != nil || len(recipients) == 0 {
		return recipients, err
	}
	companyID = strings.TrimSpace(companyID)
	windowOn = strings.TrimSpace(windowOn)
	if windowOn == "" {
		windowOn = now.UTC().Format(time.DateOnly)
	}

	var body strings.Builder
	body.WriteString("A ledger integrity check did not reconcile\n\n")
	body.WriteString("1 company reported integrity issues during the nightly check.\n\n")
	fmt.Fprintf(&body, "Company %s:\n", companyID)
	for _, issue := range issues {
		fmt.Fprintf(&body, "\u2022 %s\n", issue)
	}
	body.WriteString("\nInvestigate before posting further activity. Run `integrity:check ")
	body.WriteString(companyID)
	body.WriteString("` for detail and `audit:verify ")
	body.WriteString(companyID)
	body.WriteString("` to inspect the hash chain.")

	err = app.RunInTransaction(func(tx core.App) error {
		for _, recipient := range recipients {
			sum := sha256.Sum256([]byte(strings.ToLower(recipient)))
			key := fmt.Sprintf("integrity-alert:%s:%s:email:%s", windowOn, companyID, hex.EncodeToString(sum[:8]))
			_, enqueueErr := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
				CompanyID:   companyID,
				Kind:        OperatorMailKind,
				DedupeKey:   key,
				Payload:     Alert{Recipient: recipient, Subject: IntegrityAlertSubject, Text: body.String(), MaxAttempts: 1},
				MaxAttempts: 1,
			})
			if enqueueErr != nil && enqueueErr != jobs.ErrDedupeConflict {
				return enqueueErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return recipients, nil
}
