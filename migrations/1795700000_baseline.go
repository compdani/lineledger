package migrations

import (
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	m "ganigeorgiev.com/pocketbase/pocketbase/migrations"
)

// IdentityDataVersion identifies the bootstrap data contract checked by readiness.
const IdentityDataVersion = 1

//go:embed baseline_collections.json
var baselineCollections []byte

//go:embed baseline_sqlite.sql
var baselineSQLite string

func init() {
	m.Register(installBaseline, func(core.App) error {
		return errors.New("the LineLedger baseline cannot be rolled back; restore a backup or use a new empty data directory")
	})
}

func installBaseline(app core.App) error {
	if _, err := app.FindCollectionByNameOrId("site_settings"); err == nil {
		return errors.New("the LineLedger baseline requires a fresh database; site_settings already exists")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check for an existing LineLedger schema: %w", err)
	}

	// PocketBase import with deleteMissing=false retains fields omitted from
	// existing collections. The app removes the built-in profile avatar.
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return fmt.Errorf("find PocketBase users collection: %w", err)
	}
	users.Fields.RemoveByName("avatar")
	if err := app.Save(users); err != nil {
		return fmt.Errorf("prepare staff users collection: %w", err)
	}

	if err := app.ImportCollectionsByMarshaledJSON(baselineCollections, false); err != nil {
		return fmt.Errorf("install baseline collections: %w", err)
	}
	if _, err := app.DB().NewQuery(baselineSQLite).Execute(); err != nil {
		return fmt.Errorf("install baseline SQLite objects: %w", err)
	}
	return seedBaseline(app)
}

func seedBaseline(app core.App) error {
	settings := app.Settings()
	defaults := []struct {
		key     string
		enabled bool
		value   any
	}{
		{key: "registrations_enabled", value: false},
		{key: "maintenance_mode", value: false},
		{key: "data_version", enabled: true, value: IdentityDataVersion},
		{key: "native_batch_before_identity", enabled: settings.Batch.Enabled},
	}

	site, err := app.FindCollectionByNameOrId("site_settings")
	if err != nil {
		return err
	}
	for _, setting := range defaults {
		row := core.NewRecord(site)
		row.Set("key", setting.key)
		row.Set("enabled", setting.enabled)
		row.Set("value", setting.value)
		if err := app.Save(row); err != nil {
			return fmt.Errorf("seed site setting %q: %w", setting.key, err)
		}
	}
	if settings.Batch.Enabled {
		settings.Batch.Enabled = false
		if err := app.Save(settings); err != nil {
			return fmt.Errorf("disable native batch API: %w", err)
		}
	}

	keys, err := app.FindCollectionByNameOrId("ll_oauth_keys")
	if err != nil {
		return err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return fmt.Errorf("generate OAuth signing key: %w", err)
	}
	key := core.NewRecord(keys)
	key.Set("id", "mcpoauthsecret0")
	key.Set("secret", hex.EncodeToString(secret[:]))
	if err := app.Save(key); err != nil {
		return fmt.Errorf("seed OAuth signing key: %w", err)
	}
	return nil
}
