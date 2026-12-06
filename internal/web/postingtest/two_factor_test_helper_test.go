package postingtest

import (
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

// recordCompanyStepUp stamps a staff token as two-factor confirmed for the
// company settings page's 2fa.confirm gate.
func recordCompanyStepUp(t *testing.T, app core.App, token string) {
	t.Helper()
	user, err := app.FindAuthRecordByToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffTwoFactorConfirmed(app, user, token, time.Now()); err != nil {
		t.Fatal(err)
	}
}
