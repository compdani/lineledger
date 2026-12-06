package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/web"
)

func TestTenantBackupHTTPDurableWorkflow(t *testing.T) {
	env := newCompanyTestEnv(t)
	const companiesPath = "/api/lineledger/companies"
	const restoresPath = "/api/lineledger/company-restores"
	createCompany := func(name string) string {
		body := fmt.Sprintf(`{"name":%q,"region":"WA","start_mode":"fresh","start_date":"2025-01-01"}`, name)
		return env.doJSON(t, http.MethodPost, companiesPath, body, http.StatusCreated)["id"].(string)
	}
	source := createCompany("Cedar Backups")
	createCompany("Different Company")
	policy := access.New()
	ops := backup.NewOperations(env.app, policy, "")
	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	download := web.RegisterBackupRoutes(r, policy, ops)
	if err := web.RegisterSPA(r, fstest.MapFS{"index.html": {Data: []byte("<html>Backup SPA</html>")}}, nil, download); err != nil {
		t.Fatal(err)
	}
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Bind(env.app, 1, ops.Handlers()...); err != nil {
		t.Fatal(err)
	}
	// The service supplies its own scheduler clock. This harness calls
	// EnqueueDue directly and needs no PocketBase cron ticker.
	env.app.OnServe().Unbind("__pbCronStart__")
	if err := env.app.OnServe().Trigger(&core.ServeEvent{App: env.app, Router: r}); err != nil {
		t.Fatal(err)
	}

	makeStaff := func(email string, verified bool) (*core.Record, string) {
		user := saveJournalRouteRecord(t, env.app, "users", map[string]any{
			"email": email, "name": "Test staff", "password": "Secret!12345", "active": true, "verified": verified,
		})
		for _, doc := range policy.Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now(),
			})
		}
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return user, token
	}
	do := func(method, path, token string, body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/zip")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s got %d want %d: %s", method, path, response.Code, status, response.Body.String())
		}
		if status != http.StatusNoContent && response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("response may be cached: %v", response.Header())
		}
		return response
	}
	status := func(response *httptest.ResponseRecorder) backup.Status {
		t.Helper()
		var row backup.Status
		if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	await := func(fetch func() backup.Status, want string) backup.Status {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			row := fetch()
			if row.State == want {
				return row
			}
			if row.State == "failed" || time.Now().After(deadline) {
				t.Fatalf("operation did not reach %s: %+v", want, row)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	const path = companiesPath + "/cedar-backups/backups"
	if got := do(http.MethodPost, path, env.token, nil, http.StatusForbidden); !strings.Contains(got.Body.String(), "recent_auth_required") {
		t.Fatalf("owner step-up was not required: %s", got.Body)
	}
	admin, adminToken := makeStaff("admin-backup@example.test", true)
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"user": admin.Id, "company": source, "role": "admin", "active": true,
	})
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, admin, adminToken, time.Now()); err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, path, adminToken, nil, http.StatusForbidden)
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, env.staff, env.token, time.Now()); err != nil {
		t.Fatal(err)
	}

	requested := status(do(http.MethodPost, path, env.token, nil, http.StatusAccepted))
	ready := await(func() backup.Status {
		res := do(http.MethodGet, path, env.token, nil, http.StatusOK)
		var rows []backup.Status
		if err := json.Unmarshal(res.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ID != requested.ID {
			t.Fatalf("invalid backup listing: %s, %v", res.Body, err)
		}
		return rows[0]
	}, "ready")
	tail := fmt.Sprintf("/settings/backup-and-export/%s/download?expires=%d&signature=%s", ready.ID, ready.LinkExpires, ready.Capability)
	do(http.MethodGet, "/different-company"+tail, env.token, nil, http.StatusNotFound)
	do(http.MethodGet, "/cedar-backups"+tail+"00", env.token, nil, http.StatusNotFound)
	do(http.MethodGet, "/cedar-backups"+tail, adminToken, nil, http.StatusForbidden)
	do(http.MethodGet, "/cedar-backups"+tail, "", nil, http.StatusUnauthorized)
	response := do(http.MethodGet, "/cedar-backups"+tail, env.token, nil, http.StatusOK)
	if response.Header().Get("Content-Type") != "application/zip" || !strings.HasPrefix(response.Body.String(), "PK") {
		t.Fatalf("download did not stream a ZIP: %v", response.Header())
	}
	zip := response.Body.Bytes()
	head := do(http.MethodHead, "/cedar-backups"+tail, env.token, nil, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("X-Content-SHA256") != response.Header().Get("X-Content-SHA256") {
		t.Fatal("HEAD did not apply the download handler")
	}

	ownerMembership, err := env.app.FindFirstRecordByFilter("company_members", "company={:company} && user={:user}",
		dbx.Params{"company": source, "user": env.staff.Id})
	if err != nil {
		t.Fatal(err)
	}
	ownerMembership.Set("active", false)
	if err := env.app.Save(ownerMembership); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, "/cedar-backups"+tail, env.token, nil, http.StatusNotFound)
	ownerMembership.Set("active", true)
	if err := env.app.Save(ownerMembership); err != nil {
		t.Fatal(err)
	}
	importer, importerToken := makeStaff("homeless-backup@example.test", true)
	_, unverified := makeStaff("unverified-backup@example.test", false)
	do(http.MethodPost, restoresPath, unverified, zip, http.StatusForbidden)
	do(http.MethodPost, restoresPath, importerToken, []byte("invalid"), http.StatusBadRequest)
	inspect := status(do(http.MethodPost, restoresPath, importerToken, zip, http.StatusCreated))
	if inspect.State != "preview" || inspect.Preview == nil || inspect.Preview.Name != "Cedar Backups" {
		t.Fatalf("unexpected restore preview: %+v", inspect)
	}
	restorePath := restoresPath + "/" + inspect.ID
	do(http.MethodGet, restorePath, adminToken, nil, http.StatusNotFound)
	do(http.MethodPost, restorePath+"/confirm", adminToken, nil, http.StatusNotFound)
	do(http.MethodPost, restorePath+"/confirm", importerToken, nil, http.StatusAccepted)
	do(http.MethodPost, restorePath+"/confirm", importerToken, nil, http.StatusAccepted)
	completed := await(func() backup.Status {
		return status(do(http.MethodGet, restorePath, importerToken, nil, http.StatusOK))
	}, "completed")
	if completed.Company == nil || completed.Company.ID == source {
		t.Fatalf("did not restore into a new company: %+v", completed)
	}
	members, err := env.app.FindRecordsByFilter("company_members", "company = {:id}", "", 0, 0, dbx.Params{"id": completed.Company.ID})
	if err != nil || len(members) != 3 {
		t.Fatalf("unexpected restore access: %v %v", members, err)
	}
	roles := map[string]string{}
	for _, member := range members {
		roles[member.GetString("user")] = member.GetString("role")
	}
	if roles[importer.Id] != "owner" || roles[env.staff.Id] != "owner" || roles[admin.Id] != "admin" {
		t.Fatalf("restored access changed: %v", roles)
	}
	var jobsForRestore int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM ll_jobs WHERE dedupe_key = {:key}").
		Bind(dbx.Params{"key": backup.RestoreKind + ":" + inspect.ID}).Row(&jobsForRestore); err != nil || jobsForRestore != 1 {
		t.Fatalf("confirm created duplicate work: %d %v", jobsForRestore, err)
	}
	cancel := status(do(http.MethodPost, restoresPath, importerToken, zip, http.StatusCreated))
	do(http.MethodDelete, restoresPath+"/"+cancel.ID, importerToken, nil, http.StatusNoContent)
	do(http.MethodPost, restoresPath+"/"+cancel.ID+"/confirm", importerToken, nil, http.StatusConflict)

	_, limitedToken := makeStaff("request-limits@example.test", true)
	for range 60 {
		do(http.MethodPost, restoresPath, limitedToken, []byte("invalid"), http.StatusBadRequest)
	}
	do(http.MethodPost, restoresPath, limitedToken, zip, http.StatusTooManyRequests)

	archive, err := env.app.FindRecordById(backup.Collection, ready.ID)
	if err != nil {
		t.Fatal(err)
	}
	archive.Set("expires_at", time.Now().Add(-time.Minute))
	if err := env.app.Save(archive); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, "/cedar-backups"+tail, env.token, nil, http.StatusGone)
	archivePath := filepath.Join(env.app.DataDir(), "tenant-bundles", archive.GetString("archive"))
	schedule := jobs.Schedule{Kind: backup.PruneKind}
	if err := schedule.EnqueueDue(env.app, time.Now()); err != nil {
		t.Fatal(err)
	}
	await(func() backup.Status {
		pruned, err := env.app.FindRecordById(backup.Collection, ready.ID)
		if err != nil {
			t.Fatal(err)
		}
		if pruned.GetString("state") == "expired" {
			if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
				return backup.Status{State: "pending"}
			}
		}
		return backup.Status{State: pruned.GetString("state")}
	}, "expired")
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive was not deleted by scheduled pruning: %v", err)
	}
}
