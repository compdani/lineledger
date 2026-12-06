package quickbooks

import (
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

func requireTypeHintMaps(t *testing.T, hints TypeHints) {
	t.Helper()

	if hints.ByCode == nil || hints.ByName == nil {
		t.Fatalf("type hint maps must be initialized: %+v", hints)
	}
}

func requireEmptyTypeHints(t *testing.T, hints TypeHints) {
	t.Helper()

	requireTypeHintMaps(t, hints)

	if len(hints.ByCode) != 0 || len(hints.ByName) != 0 {
		t.Fatalf("type hints = %+v, want empty maps", hints)
	}
}

func TestParseTypeHintsOracleAccountListing(t *testing.T) {
	hints, err := ParseTypeHints(fixture(t, filepath.Join("full-history-journal-csv", "account-listing.csv")))
	if err != nil {
		t.Fatalf("parse type hints fixture: %v", err)
	}
	requireTypeHintMaps(t, hints)

	wantByCode := map[string]Subtype{
		"102": SubtypeBank,
		"200": SubtypeAccountsReceivable,
		"516": SubtypeCurrentLiability,
		"680": SubtypeEquity,
		"703": SubtypeIncome,
		"841": SubtypeExpense,
		"869": SubtypeExpense,
	}
	wantByName := map[string]Subtype{
		"bank of montreal":            SubtypeBank,
		"customer receivables":        SubtypeAccountsReceivable,
		"gst collected":               SubtypeCurrentLiability,
		"opening bal equity":          SubtypeEquity,
		"funeral services revenue":    SubtypeIncome,
		"repairs & maintenance":       SubtypeExpense,
		"salary - funeral operations": SubtypeExpense,
	}

	if !maps.Equal(hints.ByCode, wantByCode) {
		t.Fatalf("ByCode = %v, want %v", hints.ByCode, wantByCode)
	}
	if !maps.Equal(hints.ByName, wantByName) {
		t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
	}
}

func TestParseTypeHintsKeepsDuplicateLeafPathsDistinct(t *testing.T) {
	input := "Account,Type,Accnt. #,Description\n" +
		"Domian Name Reg/Renew,Expense,,\n" +
		"Pass Through Expense,Expense,,\n" +
		"Pass Through Expense:Hosting,Expense,,\n" +
		"Pass Through Expense:Hosting:Domian Name Reg/Renew,Expense,,\n" +
		"Pass Through Expense:Hosting:Email Hosting,Expense,,\n" +
		"Pass Through Expense:Hosting:Backups,Cost of Goods Sold,,\n" +
		"Backups,Expense,,\n"

	hints, err := ParseTypeHints(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse type hints: %v", err)
	}
	requireTypeHintMaps(t, hints)

	wantByName := map[string]Subtype{
		"domian name reg/renew":        SubtypeExpense,
		"pass through expense":         SubtypeExpense,
		"hosting":                      SubtypeExpense,
		"pass through expense:hosting": SubtypeExpense,
		"pass through expense:hosting:domian name reg/renew": SubtypeExpense,
		"email hosting": SubtypeExpense,
		"pass through expense:hosting:email hosting": SubtypeExpense,
		"backups":                              SubtypeExpense,
		"pass through expense:hosting:backups": SubtypeCostOfGoodsSold,
	}

	if !maps.Equal(hints.ByName, wantByName) {
		t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
	}
	if len(hints.ByCode) != 0 {
		t.Fatalf("ByCode = %v, want empty for a numberless listing", hints.ByCode)
	}
}

func TestParseTypeHintsLastRowWins(t *testing.T) {
	t.Run("quickbooks code leaf and path", func(t *testing.T) {
		input := "Account,Type,Accnt. #\n" +
			"100 · Alpha,Expense,100\n" +
			"100 · ALPHA,Income,100\n" +
			"Alpha:Beta,Expense,\n" +
			"ALPHA:BETA,Cost of Goods Sold,\n" +
			"Gamma:Beta,Income,\n"

		hints, err := ParseTypeHints(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse type hints: %v", err)
		}
		requireTypeHintMaps(t, hints)

		wantByCode := map[string]Subtype{
			"100": SubtypeIncome,
		}
		wantByName := map[string]Subtype{
			"alpha":      SubtypeIncome,
			"alpha:beta": SubtypeCostOfGoodsSold,
			"gamma:beta": SubtypeIncome,
			"beta":       SubtypeIncome,
		}

		if !maps.Equal(hints.ByCode, wantByCode) {
			t.Fatalf("ByCode = %v, want %v", hints.ByCode, wantByCode)
		}
		if !maps.Equal(hints.ByName, wantByName) {
			t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
		}
	})

	t.Run("template has no path hints", func(t *testing.T) {
		input := "code,name,subtype\n" +
			"1000,Cash,bank\n" +
			"1000,CASH,income\n"

		hints, err := ParseTypeHints(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse type hints: %v", err)
		}
		requireTypeHintMaps(t, hints)

		wantByCode := map[string]Subtype{
			"1000": SubtypeIncome,
		}
		wantByName := map[string]Subtype{
			"cash": SubtypeIncome,
		}

		if !maps.Equal(hints.ByCode, wantByCode) {
			t.Fatalf("ByCode = %v, want %v", hints.ByCode, wantByCode)
		}
		if !maps.Equal(hints.ByName, wantByName) {
			t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
		}
	})
}

func TestParseTypeHintsIgnoresRowDiagnostics(t *testing.T) {
	input := "code,name,subtype\n" +
		",Nameless,bank\n" +
		"3000,,expense\n" +
		"4000,Bogus,wat\n" +
		"5000,Valid,income\n"

	hints, err := ParseTypeHints(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse type hints: %v", err)
	}
	requireTypeHintMaps(t, hints)

	wantByCode := map[string]Subtype{
		"3000": SubtypeExpense,
		"5000": SubtypeIncome,
	}
	wantByName := map[string]Subtype{
		"nameless": SubtypeBank,
		"valid":    SubtypeIncome,
	}

	if !maps.Equal(hints.ByCode, wantByCode) {
		t.Fatalf("ByCode = %v, want %v", hints.ByCode, wantByCode)
	}
	if !maps.Equal(hints.ByName, wantByName) {
		t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
	}

	t.Run("quickbooks blank and unrecognised types", func(t *testing.T) {
		input := "Account,Type,Accnt. #\n" +
			"100 · Typeless,,\n" +
			"200 · Known,Bank,200\n" +
			"300 · Mystery,Mystery,300\n"

		hints, err := ParseTypeHints(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse type hints: %v", err)
		}
		requireTypeHintMaps(t, hints)

		wantByCode := map[string]Subtype{
			"200": SubtypeBank,
			"300": SubtypeOtherAsset,
		}
		wantByName := map[string]Subtype{
			"known":   SubtypeBank,
			"mystery": SubtypeOtherAsset,
		}

		if !maps.Equal(hints.ByCode, wantByCode) {
			t.Fatalf("ByCode = %v, want %v", hints.ByCode, wantByCode)
		}
		if !maps.Equal(hints.ByName, wantByName) {
			t.Fatalf("ByName = %v, want %v", hints.ByName, wantByName)
		}
	})
}

func TestParseTypeHintsUnparseableInputFallsBackToEmptyMaps(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "preamble only", input: "QuickBooks Desktop\nAccount Listing\n"},
		{name: "missing subtype", input: "code,name\n1,Bank\n"},
		{name: "missing account type", input: "Account,Accnt. #\n1000 · Bank,1000\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hints, err := ParseTypeHints(strings.NewReader(test.input))
			if !errors.Is(err, ErrNoHeader) {
				t.Fatalf("error = %v, want ErrNoHeader", err)
			}
			requireEmptyTypeHints(t, hints)
		})
	}

	t.Run("nil reader", func(t *testing.T) {
		hints, err := ParseTypeHints(nil)
		if err == nil {
			t.Fatal("nil reader must return an error")
		}
		requireEmptyTypeHints(t, hints)
	})

	t.Run("read error", func(t *testing.T) {
		readErr := errors.New("synthetic type-hints read failure")
		input := io.MultiReader(
			strings.NewReader("code,name,subtype\n1000,Bank,bank\n"),
			failingReader{err: readErr},
		)

		hints, err := ParseTypeHints(input)
		if !errors.Is(err, readErr) {
			t.Fatalf("error = %v, want %v", err, readErr)
		}
		requireEmptyTypeHints(t, hints)
	})

	t.Run("header only", func(t *testing.T) {
		hints, err := ParseTypeHints(strings.NewReader("code,name,subtype\n"))
		if err != nil {
			t.Fatalf("parse header-only chart: %v", err)
		}
		requireEmptyTypeHints(t, hints)
	})
}
