package editlock_test

import (
	"os"
	"testing"

	"github.com/compdani/lineledger/internal/pbtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}
