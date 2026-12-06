package web

import (
	"context"
	"errors"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

func TestPendingMigrations(t *testing.T) {
	tests := []struct {
		name       string
		registered []string
		applied    []string
		want       []string
	}{
		{
			name: "nothing registered",
		},
		{
			name:       "all applied",
			registered: []string{"001_init", "002_accounts"},
			applied:    []string{"002_accounts", "001_init", "system"},
			want:       []string{},
		},
		{
			name:       "pending migrations are sorted",
			registered: []string{"004_tax", "002_accounts", "003_members"},
			applied:    []string{"002_accounts"},
			want:       []string{"003_members", "004_tax"},
		},
		{
			name:       "extra applied rows are ignored",
			registered: []string{"001_init"},
			applied:    []string{"001_init", "removed_migration"},
			want:       []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PendingMigrations(tt.registered, tt.applied)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("PendingMigrations() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestMigrationReadinessFailsClosedWithoutRegisteredMigrations(t *testing.T) {
	err := MigrationReadiness(context.Background(), nil)
	if !errors.Is(err, ErrNoApplicationMigrations) {
		t.Fatalf("MigrationReadiness without registered migrations = %v, want ErrNoApplicationMigrations", err)
	}
}

func TestPocketBaseReadinessChecksAreNamed(t *testing.T) {
	checks := PocketBaseReadinessChecks(nil)
	if len(checks) != 2 {
		t.Fatalf("checks = %d, want 2", len(checks))
	}

	for i, want := range []string{"database", "schema"} {
		if checks[i].Name != want {
			t.Fatalf("check %d name = %q, want %q", i, checks[i].Name, want)
		}
		if checks[i].Run == nil {
			t.Fatalf("check %q has nil Run", checks[i].Name)
		}
	}
}

func TestPocketBaseReadinessChecksFailWithoutApp(t *testing.T) {
	for _, check := range PocketBaseReadinessChecks(nil) {
		if err := check.Run(context.Background()); err == nil {
			t.Fatalf("check %q passed with a nil app; want failure", check.Name)
		}
	}
}

func TestDataVersionCheckRequiresEnabledIntegerMarker(t *testing.T) {
	if err := DataVersionCheck(nil, 1).Run(t.Context()); err == nil {
		t.Fatal("readiness check accepted a nil app")
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	if _, err := app.DB().NewQuery("CREATE TABLE site_settings (key TEXT, value TEXT, enabled INTEGER)").Execute(); err != nil {
		t.Fatal(err)
	}
	check := DataVersionCheck(app, 1)
	if err := check.Run(t.Context()); err == nil {
		t.Fatal("readiness check accepted a missing marker")
	}

	for _, tc := range []struct {
		name    string
		value   string
		enabled bool
		ready   bool
	}{
		{"matching integer", " 1 ", true, true},
		{"disabled", "1", false, false},
		{"mismatch", "2", true, false},
		{"malformed", "{", true, false},
		{"wrong type", `"1"`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := app.DB().NewQuery("DELETE FROM site_settings").Execute(); err != nil {
				t.Fatal(err)
			}
			if _, err := app.DB().Insert("site_settings", dbx.Params{
				"key": "data_version", "value": tc.value, "enabled": tc.enabled,
			}).Execute(); err != nil {
				t.Fatal(err)
			}
			if err := check.Run(t.Context()); (err == nil) != tc.ready {
				t.Fatalf("readiness error = %v, want ready=%v", err, tc.ready)
			}
		})
	}
}
