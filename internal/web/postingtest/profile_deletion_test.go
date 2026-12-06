package postingtest

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
)

const deleteProfilePath = "/api/lineledger/settings/profile"

func TestProfileDeletionRequiresCurrentPasswordAndVerifiedStaff(t *testing.T) {
	env := newPersonalEnv(t)
	env.stepUp(t)
	env.do(t, http.MethodDelete, deleteProfilePath, `{"password":"123456"}`, env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodDelete, deleteProfilePath, `{"password":"Example!12345"}`, "", http.StatusUnauthorized)
	user, token := env.addStaff(t, env.company.Id, "unverified-delete@example.test", "admin", nil)
	user.SetVerified(false)
	if err := env.app.Save(user); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodDelete, deleteProfilePath, `{"password":"Example!12345"}`, token, http.StatusForbidden)
}

func TestProfileDeletionRefusesSoleOwnersAndLastSiteAdmin(t *testing.T) {
	env := newPersonalEnv(t)
	const password = `{"password":"Example!12345"}`
	env.do(t, http.MethodDelete, deleteProfilePath, `{"password":"bad"}`, env.token, http.StatusUnprocessableEntity)
	refusal := env.do(t, http.MethodDelete, deleteProfilePath, password, env.token, http.StatusConflict)
	if !strings.Contains(refusal.Body.String(), env.company.GetString("name")) {
		t.Fatalf("missing company in refusal: %s", refusal.Body)
	}
	other, _ := env.addStaff(t, env.company.Id, "second-owner@example.test", "owner", nil)
	env.owner.Set("site_admin", true)
	if err := env.app.Save(env.owner); err != nil {
		t.Fatal(err)
	}
	refusal = env.do(t, http.MethodDelete, deleteProfilePath, password, env.token, http.StatusConflict)
	if !strings.Contains(refusal.Body.String(), "last active site administrator") {
		t.Fatalf("missing last admin refusal: %s", refusal.Body)
	}
	other.Set("site_admin", true)
	if err := env.app.Save(other); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodDelete, deleteProfilePath, password, env.token, http.StatusNoContent)
}

func TestProfileDeletionRevokesStaffCredentialsPreservesCompanyKeyAndBackup(t *testing.T) {
	env := newPersonalEnv(t)
	other, otherToken := env.addStaff(t, env.company.Id, "remaining-owner@example.test", "owner", nil)
	secondToken, err := auth.NewStaffSessionToken(env.owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffSession(env.app, env.owner.Id, secondToken, "second device", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Foreign Books", "slug": "foreign-delete-books", "active": true,
		"address_country": "US", "address_region": "WA", "currency_code": "USD", "fiscal_year_start_month": 1,
	})
	untouched := saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": foreign.Id, "user": other.Id, "role": "owner", "active": true,
	})
	folder := saveJournalRouteRecord(t, env.app, "document_folders", map[string]any{
		"company": env.company.Id, "name": "Business records", "public_id": 9001, "created_by_user": env.owner.Id,
	})
	export := saveJournalRouteRecord(t, env.app, "ll_backup_operations", map[string]any{
		"company": env.company.Id, "requester": env.owner.Id, "kind": "export", "state": "ready",
	})
	const key = "ll_live_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	apiKey := saveJournalRouteRecord(t, env.app, "company_api_keys", map[string]any{
		"company": env.company.Id, "created_by": env.owner.Id, "label": "Internal tool",
		"token_hash": fmt.Sprintf("%x", sha256.Sum256([]byte(key))), "last_four": "AAAA", "abilities": []string{"customers:read"},
	})
	unrelatedKey := saveJournalRouteRecord(t, env.app, "company_api_keys", map[string]any{
		"company": foreign.Id, "created_by": other.Id, "label": "Separate tool",
		"token_hash": strings.Repeat("b", 64), "last_four": "none", "abilities": []string{"customers:read"},
	})
	client := saveJournalRouteRecord(t, env.app, "ll_oauth_clients", map[string]any{
		"name": "Staff tool", "redirect_uris": []string{"https://oauth.example.test/callback"},
	})
	grant := saveJournalRouteRecord(t, env.app, "ll_oauth_access_tokens", map[string]any{
		"client": client.Id, "signature_hash": strings.Repeat("c", 64), "grant_id": "deletion-test-grant",
		"user_id": env.owner.Id, "session": map[string]string{"user": env.owner.Id}, "expires_at": time.Now().Add(time.Hour),
	})
	invite := saveJournalRouteRecord(t, env.app, "company_invitations", map[string]any{
		"company": env.company.Id, "invited_by": env.owner.Id, "email": "invite@example.test",
		"normalized_email": "invite@example.test", "token_hash": strings.Repeat("d", 64),
		"role": "accountant", "expires_at": time.Now().Add(time.Hour),
	})
	if err := env.app.RunInTransaction(func(tx core.App) error {
		return audit.Append(tx, audit.Event{
			CompanyID: env.company.Id, ActorCollection: "users", ActorID: env.owner.Id,
			Action: "document_folder.created", ResourceType: "document_folder", ResourceID: folder.Id,
			OccurredAt: time.Now(), Payload: map[string]any{},
		})
	}); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, "/api/v1/customers", "", key, http.StatusOK)
	env.do(t, http.MethodGet, deleteProfilePath, "", secondToken, http.StatusOK)
	env.do(t, http.MethodDelete, deleteProfilePath, `{"password":"Example!12345"}`, env.token, http.StatusNoContent)
	env.do(t, http.MethodGet, "/api/v1/customers", "", key, http.StatusOK)
	env.do(t, http.MethodGet, deleteProfilePath, "", secondToken, http.StatusUnauthorized)
	env.do(t, http.MethodGet, deleteProfilePath, "", env.token, http.StatusUnauthorized)
	env.do(t, http.MethodGet, deleteProfilePath, "", otherToken, http.StatusOK)

	for _, name := range []string{"staff_sessions", "legal_acceptances", "company_members"} {
		records, err := env.app.FindRecordsByFilter(name, "user = {:user}", "", 0, 0, map[string]any{"user": env.owner.Id})
		if err != nil || len(records) != 0 {
			t.Fatalf("%s still refers to deleted staff: %d, %v", name, len(records), err)
		}
	}
	for _, item := range []struct{ collection, id, field string }{
		{"document_folders", folder.Id, "created_by_user"},
		{"ll_backup_operations", export.Id, "requester"},
	} {
		row, err := env.app.FindRecordById(item.collection, item.id)
		if err != nil || row.GetString(item.field) != "" {
			t.Fatalf("%s should survive with no %s: %v", item.collection, item.field, err)
		}
	}
	if row, err := env.app.FindRecordById("company_api_keys", apiKey.Id); err != nil ||
		!row.GetDateTime("revoked_at").IsZero() || row.GetString("created_by") != "" {
		t.Fatalf("company key was revoked or creator attribution survived: %v", err)
	}
	if row, err := env.app.FindRecordById("company_api_keys", unrelatedKey.Id); err != nil ||
		!row.GetDateTime("revoked_at").IsZero() || row.GetString("created_by") != other.Id {
		t.Fatalf("unrelated company's API key changed: %v", err)
	}
	if row, err := env.app.FindRecordById("ll_oauth_access_tokens", grant.Id); err != nil || !row.GetBool("inactive") {
		t.Fatalf("deleted user's OAuth grant still active: %v", err)
	}
	if _, err := env.app.FindRecordById("company_invitations", invite.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted user's invitation survived: %v", err)
	}
	if row, err := env.app.FindRecordById("company_members", untouched.Id); err != nil || row.GetString("user") != other.Id {
		t.Fatalf("unrelated company membership changed: %v", err)
	}
	if _, err := env.app.FindFirstRecordByFilter("security_events", "event = 'account_deleted' && actor_id = {:id}",
		map[string]any{"id": env.owner.Id}); err != nil {
		t.Fatal(err)
	}
	if report, err := audit.Verify(env.app, env.company.Id); err != nil || !report.OK || report.CheckedRows != 1 {
		t.Fatalf("source audit verification = %+v, %v", report, err)
	}

	file, err := os.Create(filepath.Join(t.TempDir(), "after-deletion.zip"))
	if err != nil {
		t.Fatal(err)
	}
	exportErr := backup.Export(t.Context(), env.app, env.company.Id, file)
	if err := errors.Join(exportErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	keys, err := backup.TrustedKeys(env.app.DataDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := backup.Restore(t.Context(), env.app, file.Name(), keys, other.Id)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := audit.Verify(env.app, restored.ID); err != nil || !report.OK || report.CheckedRows == 0 {
		t.Fatalf("restored audit verification = %+v, %v", report, err)
	}
}
