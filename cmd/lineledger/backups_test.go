package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/compdani/lineledger/internal/pbtest"
)

func TestTenantBackupCLICommands(t *testing.T) {
	dir := pbtest.Dir(t)
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	save := func(name string, data map[string]any) *core.Record {
		t.Helper()
		collection, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(collection)
		for key, value := range data {
			record.Set(key, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	owner := save("users", map[string]any{
		"email": "tenant-command@example.test", "name": "Tenant Owner", "password": "ExampleTesting!31", "verified": true, "active": true,
	})
	source := save("companies", map[string]any{
		"name": "CLI Test Company", "slug": "cli-test-company", "address_country": "US", "address_region": "WA",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "America/Los_Angeles", "active": true, "setup_completed_at": time.Now(),
	})
	save("company_members", map[string]any{"company": source.Id, "user": owner.Id, "role": "owner", "active": true})

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), exe, append(args, "--dir", dir)...)
		cmd.Env = append(os.Environ(), runMainEnv+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
		return out
	}
	filename := filepath.Join(t.TempDir(), "tenant.zip")
	run("backup:export", "--company", source.Id, "--sync", "--output", filename)
	var preview backup.Preview
	if err := json.Unmarshal(run("backup:import", filename, "--dry-run"), &preview); err != nil || preview.Name != "CLI Test Company" {
		t.Fatalf("invalid preview: %+v %v", preview, err)
	}
	var restored backup.Company
	if err := json.Unmarshal(run("backup:import", filename, "--sync", "--user", owner.Id), &restored); err != nil ||
		restored.ID == "" || restored.ID == source.Id || restored.Slug != "cli-test-company-1" {
		t.Fatalf("invalid restore result: %+v %v", restored, err)
	}
	run("backups:prune-expired")
}
