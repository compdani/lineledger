package admin_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/admin"
)

func TestProvisionFirstSiteAdminRefusesASecondRun(t *testing.T) {
	env := newEnv(t)
	// The test fixture already has a site admin, so provisioning must refuse.
	if _, err := admin.ProvisionFirstSiteAdmin(env.app, admin.ProvisionInput{
		Name: "New Admin", Email: "new@example.test", Password: "CorrectHorseBattery9!",
	}); err == nil {
		t.Fatal("provisioning ran while a site admin already existed")
	}

	// Remove the site admin role, then provision exactly one console admin.
	env.admin.Set("site_admin", false)
	if err := env.app.Save(env.admin); err != nil {
		t.Fatal(err)
	}
	created, err := admin.ProvisionFirstSiteAdmin(env.app, admin.ProvisionInput{
		Name: "First Admin", Email: "first@example.test", Password: "CorrectHorseBattery9!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.GetBool("site_admin") || !created.Verified() || !created.GetBool("active") {
		t.Fatalf("provisioned admin = %+v", created)
	}
	if env.count("security_events", "event = 'site_admin_provisioned' AND user = '"+created.Id+"'") != 1 {
		t.Fatal("provisioning was not audited")
	}
	if _, err := admin.ProvisionFirstSiteAdmin(env.app, admin.ProvisionInput{
		Name: "Second Admin", Email: "second@example.test", Password: "CorrectHorseBattery9!",
	}); err == nil {
		t.Fatal("provisioning ran twice")
	}
	token, err := created.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env.stepUp(created, token)
	env.expect(http.MethodGet, "/api/lineledger/admin/dashboard", "", token, http.StatusOK)
}

func TestStorageCheckProvesConfigurationAndFindsMissingFiles(t *testing.T) {
	env := newEnv(t)
	report, err := admin.RunStorageCheck(env.app, true)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failures != 0 {
		t.Fatalf("fresh storage failures = %+v", report.Checks)
	}
	if _, err := os.Stat(filepath.Join(env.app.DataDir(), "..")); err != nil {
		t.Fatal(err)
	}

	env.save("ll_backup_operations", map[string]any{
		"company": env.company.Id, "requester": env.owner.Id, "kind": "export",
		"state": "ready", "archive": "bundle-missing.zip",
	})
	report, err = admin.RunStorageCheck(env.app, false)
	if err != nil || report.Failures != 1 {
		t.Fatalf("missing tenant bundle: failures=%d checks=%+v err=%v", report.Failures, report.Checks, err)
	}

	// A row that points at a file the filesystem cannot resolve is a failure.
	if _, err := env.app.DB().NewQuery(`
		INSERT INTO attachments (id, company, attachable_type, attachable_id, file, original_filename, mime_type, size_bytes)
		VALUES ('missingfile0001', {:company}, 'expense', 1, 'missing.pdf', 'missing.pdf', 'application/pdf', 10)
	`).Bind(dbx.Params{"company": env.company.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	report, err = admin.RunStorageCheck(env.app, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failures == 0 {
		t.Fatalf("missing attachment file was not reported: %+v", report.Checks)
	}
}
