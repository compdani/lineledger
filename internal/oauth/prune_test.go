package oauth

import (
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/pbtest"
)

// Registration needs no sign-in, so clients without a grant must not pile up.
func TestPruneDropsOnlyOldUnusedClients(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	now := time.Now().UTC()
	client := func(name string, age time.Duration) string {
		col, err := app.FindCollectionByNameOrId(clients)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("name", name)
		rec.Set("redirect_uris", []string{"https://claude.ai/cb"})
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
		if _, err := app.DB().NewQuery("UPDATE " + clients + " SET created = '" +
			now.Add(-age).Format("2006-01-02 15:04:05.000Z") + "' WHERE id = '" + rec.Id + "'").Execute(); err != nil {
			t.Fatal(err)
		}
		return rec.Id
	}
	oldUnused, recent, granted := client("old", 8*24*time.Hour), client("recent", 6*24*time.Hour), client("granted", 60*24*time.Hour)
	col, err := app.FindCollectionByNameOrId(refreshes)
	if err != nil {
		t.Fatal(err)
	}
	grant := core.NewRecord(col)
	grant.Set("signature_hash", hash("token"))
	grant.Set("client", granted)
	grant.Set("grant_id", "grant")
	grant.Set("user_id", "user")
	grant.Set("session", map[string]any{"session": map[string]any{}})
	grant.Set("expires_at", now.Add(time.Hour))
	if err := app.Save(grant); err != nil {
		t.Fatal(err)
	}
	if err := pruneExpired(app, now); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FindRecordById(clients, oldUnused); err == nil {
		t.Fatal("an old client without grants survived")
	}
	for _, id := range []string{recent, granted} {
		if _, err := app.FindRecordById(clients, id); err != nil {
			t.Fatalf("client %s was dropped: %v", id, err)
		}
	}
}
