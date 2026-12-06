package ledger_test

import (
	"os"
	"testing"

	"github.com/compdani/lineledger/internal/pbtest"
)

// One migrated data directory is built per test binary and copied for each
// case, so every test keeps its own database and storage. Tests that exercise
// the migration runner itself still build their own app.
func TestMain(m *testing.M) {
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}

func migratedTemplate(t *testing.T) string {
	t.Helper()
	return pbtest.Dir(t)
}
