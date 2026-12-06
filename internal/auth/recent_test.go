package auth_test

import (
	"errors"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
)

// Mirrors Laravel's password.confirm gate in front of API key management: a
// fresh sign-in alone is not enough, and the confirmation is bound to the
// session (here, the token) it was entered with.
func TestPrivilegedStaffRequiresPasswordConfirmationForThisToken(t *testing.T) {
	env := newTestEnv(t)
	staff := env.createStaff("recent@example.test", true, true)
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	// Tokens minted in the same second are identical; use a different expiry.
	other, err := staff.NewStaticAuthToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if other == token {
		t.Fatal("test tokens must differ")
	}
	now := time.Now().UTC()
	if _, err := auth.RequirePrivilegedStaff(env.app, token, now); !errors.Is(err, auth.ErrRecentAuthRequired) {
		t.Fatalf("fresh token without confirmation err = %v, want recent auth", err)
	}
	if err := auth.ConfirmStaffPassword(env.app, staff, "wrong-password", token); !errors.Is(err, auth.ErrPasswordIncorrect) {
		t.Fatalf("wrong password err = %v", err)
	}
	if _, err := auth.RequirePrivilegedStaff(env.app, token, now); !errors.Is(err, auth.ErrRecentAuthRequired) {
		t.Fatalf("failed confirmation still authorized: %v", err)
	}
	if err := auth.ConfirmStaffPassword(env.app, staff, testStaffPass, token); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RequirePrivilegedStaff(env.app, token, now.Add(11*time.Minute)); err != nil {
		t.Fatalf("confirmed token: %v", err)
	}
	if _, err := auth.RequirePrivilegedStaff(env.app, other, now); err == nil {
		t.Fatalf("another token reused the confirmation: %v", err)
	}
	if _, err := auth.RequirePrivilegedStaff(env.app, token, now.Add(4*time.Hour)); !errors.Is(err, auth.ErrRecentAuthRequired) {
		t.Fatalf("expired confirmation err = %v", err)
	}
}
