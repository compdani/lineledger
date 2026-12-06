package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

var (
	// ErrNoApplicationMigrations means no compiled application migrations are
	// registered. A fresh process without the root migrations package imported
	// is not considered schema-ready.
	ErrNoApplicationMigrations = errors.New("web: no application migrations are registered")

	// ErrPendingApplicationMigrations means at least one registered application
	// migration has not been recorded in PocketBase's migration history.
	ErrPendingApplicationMigrations = errors.New("web: application migrations are pending")
)

// PocketBaseReadinessChecks returns the built-in readiness checks for the
// PocketBase process: the database must answer, and every compiled application
// migration must have been applied.
//
// The schema check fails closed when application migrations are unregistered
// or unapplied. The executable also supplies its expected data version.
func PocketBaseReadinessChecks(app core.App) []Check {
	return []Check{
		{
			Name: "database",
			Run: func(ctx context.Context) error {
				return DatabaseReadiness(ctx, app)
			},
		},
		{
			Name: "schema",
			Run: func(ctx context.Context) error {
				return MigrationReadiness(ctx, app)
			},
		},
	}
}

// DataVersionCheck checks the marker seeded by the application migrations.
func DataVersionCheck(app core.App, expected int) Check {
	return Check{
		Name: "data_version",
		Run: func(ctx context.Context) error {
			if app == nil {
				return errors.New("web: nil PocketBase app")
			}
			var raw []byte
			query := app.DB().NewQuery("SELECT value FROM {{site_settings}} WHERE [[key]] = 'data_version' AND [[enabled]] = 1")
			if err := query.WithContext(ctx).Row(&raw); err != nil {
				return fmt.Errorf("web: read application data version: %w", err)
			}
			var version int
			if err := json.Unmarshal(raw, &version); err != nil || version != expected || expected <= 0 {
				return errors.New("web: unsupported application data version")
			}
			return nil
		},
	}
}

// DatabaseReadiness verifies that the application database can answer a
// trivial query. It deliberately does not run collection or domain queries;
// those belong in schema/data-version checks.
func DatabaseReadiness(ctx context.Context, app core.App) error {
	if app == nil {
		return errors.New("web: nil PocketBase app")
	}

	var value int
	if err := app.DB().NewQuery("SELECT 1").WithContext(ctx).Row(&value); err != nil {
		return fmt.Errorf("web: database ping failed: %w", err)
	}
	if value != 1 {
		return fmt.Errorf("web: unexpected database ping result %d", value)
	}

	return nil
}

// MigrationReadiness requires at least one registered application migration and
// verifies that every registered migration appears in PocketBase's
// _migrations table. System migrations are handled by PocketBase's bootstrap
// and are intentionally ignored here.
func MigrationReadiness(ctx context.Context, app core.App) error {
	registered := RegisteredApplicationMigrations()
	if len(registered) == 0 {
		return ErrNoApplicationMigrations
	}
	if app == nil {
		return errors.New("web: nil PocketBase app")
	}

	applied, err := AppliedMigrations(ctx, app)
	if err != nil {
		return err
	}

	pending := PendingMigrations(registered, applied)
	if len(pending) > 0 {
		return fmt.Errorf("%w: %s", ErrPendingApplicationMigrations, strings.Join(pending, ", "))
	}

	return nil
}

// RegisteredApplicationMigrations returns the sorted names of the migrations
// compiled into the process. The root migrations package registers these via
// core.AppMigrations; importing the package for side effects is the wiring
// seam.
func RegisteredApplicationMigrations() []string {
	items := core.AppMigrations.Items()
	names := make([]string, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		names = append(names, item.File)
	}

	sort.Strings(names)
	return names
}

// AppliedMigrations reads PocketBase's migration history. It returns an error
// if the history table is unavailable, which is a readiness failure.
func AppliedMigrations(ctx context.Context, app core.App) ([]string, error) {
	if app == nil {
		return nil, errors.New("web: nil PocketBase app")
	}

	var applied []string
	query := fmt.Sprintf("SELECT file FROM {{%s}}", core.DefaultMigrationsTable)
	if err := app.DB().NewQuery(query).WithContext(ctx).Column(&applied); err != nil {
		return nil, fmt.Errorf("web: read applied migrations: %w", err)
	}

	return applied, nil
}

// PendingMigrations returns the registered migrations missing from applied.
// Extra applied rows (for example a removed migration) are ignored here; the
// native migrate history-sync command owns that cleanup.
func PendingMigrations(registered, applied []string) []string {
	appliedSet := make(map[string]struct{}, len(applied))
	for _, name := range applied {
		appliedSet[name] = struct{}{}
	}

	pending := make([]string, 0)
	for _, name := range registered {
		if _, ok := appliedSet[name]; !ok {
			pending = append(pending, name)
		}
	}

	sort.Strings(pending)
	return pending
}
