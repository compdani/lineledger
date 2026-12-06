package quickbooks

import (
	"io"
	"strings"
)

// TypeHints indexes the known account subtypes from a chart file so a
// general-ledger replay can type accounts it auto-creates from a CSV export,
// which — unlike IIF — carries no per-account type.
//
// ByCode is keyed by the lower-cased account code. ByName is keyed by the
// lower-cased leaf account name and by the lower-cased full display path
// (Row.PathKey), because a sub-account's full path distinguishes it from a
// same-named account elsewhere in the chart. When several rows produce the
// same key, the last row wins, matching ChartOfAccountsImporter::typeHints().
type TypeHints struct {
	ByCode map[string]Subtype
	ByName map[string]Subtype
}

// ParseTypeHints reads a LineLedger chart template or native QuickBooks
// Account Listing into TypeHints, mirroring
// ChartOfAccountsImporter::typeHints() in the Laravel application.
//
// Only rows with a known LineLedger subtype contribute hints. Row-local chart
// diagnostics are not consulted: a row missing its code or name still adds the
// fields it does have, while a template row with an unknown subtype adds
// nothing. A QuickBooks row with a non-empty but unrecognised type maps to
// other_asset through ParseChart, as that importer does.
//
// A parse error, including ErrNoHeader, returns the error together with empty
// but initialized maps. This preserves the Laravel fallback where a type
// source that cannot be parsed leaves replay on its default subtype: a caller
// that treats hints as optional enrichment may ignore the error and use the
// maps, while a caller that validates the source can inspect the error.
func ParseTypeHints(r io.Reader) (TypeHints, error) {
	hints := newTypeHints()

	chart, err := ParseChart(r)
	if err != nil {
		return hints, err
	}

	for _, row := range chart.Rows {
		if !row.Subtype.Valid() {
			continue
		}

		if row.Code != "" {
			hints.ByCode[strings.ToLower(row.Code)] = row.Subtype
		}
		if row.Name != "" {
			hints.ByName[strings.ToLower(row.Name)] = row.Subtype
		}
		if row.Path != "" {
			hints.ByName[row.PathKey()] = row.Subtype
		}
	}

	return hints, nil
}

// newTypeHints returns TypeHints whose maps are ready to write.
func newTypeHints() TypeHints {
	return TypeHints{
		ByCode: make(map[string]Subtype),
		ByName: make(map[string]Subtype),
	}
}
