package postingtest

import (
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestNextSequenceAtLeastNeverRepeatsAValue(t *testing.T) {
	env := newBankRecTestEnv(t)
	first, err := ledger.NextSequenceAtLeast(env.app, "test:sequence:at-least", 40)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ledger.NextSequenceAtLeast(env.app, "test:sequence:at-least", 40)
	if err != nil {
		t.Fatal(err)
	}
	if first != 41 || second != 42 {
		t.Fatalf("allocator values = %d, %d; want 41, 42", first, second)
	}
	// A minimum above the counter jumps forward and is never reused.
	third, err := ledger.NextSequenceAtLeast(env.app, "test:sequence:at-least", 100)
	if err != nil {
		t.Fatal(err)
	}
	if third != 101 {
		t.Fatalf("raised allocator value = %d, want 101", third)
	}
}
