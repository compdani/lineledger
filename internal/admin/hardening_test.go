package admin_test

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/auth"
)

// The console asks for the password. An emailed code is not one.
func TestAdminNeedsThePassword(t *testing.T) {
	env := newEnv(t)
	user, token := env.staff("Cody Code", "cody@example.test", true, true)
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, user, token, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	env.expect(http.MethodGet, "/api/lineledger/admin/dashboard", "", token, http.StatusForbidden)
	env.stepUp(user, token)
	env.expect(http.MethodGet, "/api/lineledger/admin/dashboard", "", token, http.StatusOK)
}

// Admins acting on each other at the same time always leave one.
func TestAdminsCannotRemoveEachOtherAtOnce(t *testing.T) {
	for round := range 6 {
		env := newEnv(t)
		second, secondTk := env.staff("Bea Admin", "bea@example.test", true, true)
		env.stepUp(second, secondTk)
		action, body := "site-admin", `{"site_admin":false}`
		if round%2 == 1 {
			action, body = "disable", `{"reason":"x"}`
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, c := range [][2]string{{second.Id, env.adminTk}, {env.admin.Id, secondTk}} {
			wg.Go(func() {
				<-start
				env.do(http.MethodPost, fmt.Sprintf("/api/lineledger/admin/users/%s/%s", c[0], action), body, c[1])
			})
		}
		close(start)
		wg.Wait()
		if n := env.count("users", "site_admin = 1 AND active = 1 AND verified = 1 AND disabled_at = ''"); n != 1 {
			t.Fatalf("round %d left %d usable site admins", round, n)
		}
	}
}

// Each guard counts the other admins, so one who cannot sign in does not help,
// and removing someone who could not sign in anyway is allowed.
func TestAdminLastGuardCountsTheOthers(t *testing.T) {
	env := newEnv(t)
	unusable, _ := env.staff("Una", "una@example.test", true, false)
	base := "/api/lineledger/admin/users/"
	for path, body := range map[string]string{
		"/site-admin": `{"site_admin":false}`, "/reset-two-factor": "",
	} {
		env.expect(http.MethodPost, base+env.admin.Id+path, body, env.adminTk, http.StatusUnprocessableEntity)
	}
	// A changed address must be verified again, which would close the console.
	env.expect(http.MethodPut, base+env.admin.Id, `{"name":"Ada","email":"new@example.test"}`, env.adminTk, http.StatusUnprocessableEntity)
	env.expect(http.MethodPut, base+env.admin.Id, `{"name":"Ada Renamed","email":"ada@example.test"}`, env.adminTk, http.StatusOK)
	env.expect(http.MethodPost, base+unusable.Id+"/site-admin", `{"site_admin":false}`, env.adminTk, http.StatusOK)
}

// A revoked key's time must be one the rest of the system can read.
func TestAdminDisableWritesReadableTimes(t *testing.T) {
	env := newEnv(t)
	target, _ := env.staff("Terry", "terry@example.test", false, true)
	key := env.save("company_api_keys", map[string]any{"company": env.company.Id, "created_by": target.Id, "label": "k",
		"token_hash": fmt.Sprintf("%064d", 1), "last_four": "AAAA", "abilities": []string{"*"}})
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/disable", `{"reason":""}`, env.adminTk, http.StatusOK)
	if at := env.find("company_api_keys", key.Id).GetDateTime("revoked_at").Time(); time.Since(at).Abs() > time.Minute {
		t.Fatalf("revoked at %v", at)
	}
}

// The address may already belong to someone who registered it first. The
// operator gets the account; that person keeps no way in.
func TestProvisionTakesOverASquattedAddress(t *testing.T) {
	env := newEnv(t)
	env.admin.Set("site_admin", false)
	if err := env.app.Save(env.admin); err != nil {
		t.Fatal(err)
	}
	squatter, squatterTk := env.staff("Squatter", "ops@example.test", false, false)
	key := env.save("company_api_keys", map[string]any{"company": env.company.Id, "created_by": squatter.Id, "label": "k",
		"token_hash": fmt.Sprintf("%064d", 2), "last_four": "AAAA", "abilities": []string{"*"}})
	if _, err := admin.ProvisionFirstSiteAdmin(env.app, admin.ProvisionInput{Name: "Ops", Email: "ops@example.test", Password: "weakpassword"}); err == nil {
		t.Fatal("a password outside the policy was accepted")
	}
	created, err := admin.ProvisionFirstSiteAdmin(env.app, admin.ProvisionInput{Name: "Ops", Email: "ops@example.test", Password: "Operator-Chosen-9!"})
	if err != nil {
		t.Fatal(err)
	}
	live := env.find("users", created.Id)
	if live.Id != squatter.Id || live.ValidatePassword("CorrectHorseBattery9!") || !live.ValidatePassword("Operator-Chosen-9!") {
		t.Fatal("the earlier password still works")
	}
	if status, _ := env.do(http.MethodGet, "/api/lineledger/admin/dashboard", "", squatterTk); status != http.StatusUnauthorized {
		t.Fatalf("the earlier session answered %d", status)
	}
	if env.find("company_api_keys", key.Id).GetDateTime("revoked_at").IsZero() {
		t.Fatal("the earlier API key still works")
	}
}

// A message and its notifications are stored together or not at all.
func TestSupportNotificationsCommitWithTheMessage(t *testing.T) {
	env := newEnv(t)
	if _, err := env.app.DB().NewQuery("CREATE TRIGGER stop BEFORE INSERT ON ll_outbox BEGIN SELECT RAISE(ABORT, 'stop'); END").Execute(); err != nil {
		t.Fatal(err)
	}
	body := `{"subject":"Help","type":"general","body":"Please"}`
	env.expect(http.MethodPost, "/api/lineledger/support", body, env.ownerTk, http.StatusInternalServerError)
	if env.count("support_tickets", "1 = 1") != 0 || env.count("support_ticket_messages", "1 = 1") != 0 {
		t.Fatal("a ticket was stored without its notification")
	}
	if _, err := env.app.DB().NewQuery("DROP TRIGGER stop").Execute(); err != nil {
		t.Fatal(err)
	}
	env.expect(http.MethodPost, "/api/lineledger/support", body, env.ownerTk, http.StatusCreated)
	if env.count("ll_outbox", "kind = 'support.admin-notify'") != 1 {
		t.Fatal("no notification")
	}
}
