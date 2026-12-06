package postingtest

import (
	"os"
	"testing"

	"github.com/compdani/lineledger/internal/pbtest"
)

// One migrated data directory is built per test binary and copied for each
// case. Every HTTP test keeps its own database, connections and storage.
func TestMain(m *testing.M) {
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}

func migratedTemplate(t *testing.T) string {
	t.Helper()
	return pbtest.Dir(t)
}
