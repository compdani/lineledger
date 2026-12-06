package bankstatement

import (
	"fmt"
	"io"
	"os"
)

// Manager resolves the right StatementParser for a Format, mirroring
// App\Services\Banking\Import\StatementParserManager.
type Manager struct {
	parsers []Parser
	limits  Limits
}

// NewManager constructs a Manager configured with the CSV, Excel (OOXML and
// legacy BIFF), OFX/QFX/QBO, and PDF statement parsers.
func NewManager(limits Limits) *Manager {
	eff := limits.effective()
	return &Manager{
		parsers: []Parser{
			CSVParser{Limits: eff},
			XLSXParser{Limits: eff},
			OFXParser{Limits: eff},
			PDFParser{Limits: eff},
		},
		limits: eff,
	}
}

// NewDefaultManager constructs a Manager with DefaultLimits().
func NewDefaultManager() *Manager {
	return NewManager(DefaultLimits())
}

// For returns the Parser supporting format or ErrUnsupportedFormat.
func (m *Manager) For(format Format) (Parser, error) {
	for _, p := range m.parsers {
		if p.Supports(format) {
			return p, nil
		}
	}
	return nil, fmt.Errorf("%w: no statement parser supports %s files yet", ErrUnsupportedFormat, format.Label())
}

// Sniff dispatches to the appropriate parser's Sniff method.
func (m *Manager) Sniff(r io.Reader, format Format) (StatementProbe, error) {
	p, err := m.For(format)
	if err != nil {
		return StatementProbe{}, err
	}
	return p.Sniff(r, format)
}

// Parse dispatches to the appropriate parser's Parse method.
func (m *Manager) Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error) {
	p, err := m.For(format)
	if err != nil {
		return ParsedStatement{}, err
	}
	if opts.Limits == (Limits{}) {
		opts.Limits = m.limits
	}
	return p.Parse(r, format, opts)
}

// SniffFile opens path read-only and runs Sniff with bounded reads.
func (m *Manager) SniffFile(path string, format Format) (StatementProbe, error) {
	f, err := os.Open(path)
	if err != nil {
		return StatementProbe{}, fmt.Errorf("bankstatement: open %s: %w", path, err)
	}
	defer f.Close()
	return m.Sniff(f, format)
}

// ParseFile opens path read-only and runs Parse with bounded reads.
func (m *Manager) ParseFile(path string, format Format, opts ParseOptions) (ParsedStatement, error) {
	f, err := os.Open(path)
	if err != nil {
		return ParsedStatement{}, fmt.Errorf("bankstatement: open %s: %w", path, err)
	}
	defer f.Close()
	return m.Parse(f, format, opts)
}

// MetadataExtractor reads statement-level header facts (closing balance,
// statement period, currency, institution tags) from self-describing formats
// without requiring a column mapping. Matches StatementMetadataExtractor:
// tabular formats and unreadable streams return a blank StatementMetadata.
type MetadataExtractor struct {
	Manager *Manager
}

// NewMetadataExtractor constructs a MetadataExtractor backed by manager (or
// NewDefaultManager when nil).
func NewMetadataExtractor(manager *Manager) MetadataExtractor {
	if manager == nil {
		manager = NewDefaultManager()
	}
	return MetadataExtractor{Manager: manager}
}

// Extract best-effort reads statement metadata from r for self-describing
// formats (OFX/QFX/QBO and PDF). Tabular formats or malformed inputs return a
// blank StatementMetadata without erroring.
func (e MetadataExtractor) Extract(r io.Reader, format Format) StatementMetadata {
	if !format.IsSelfDescribing() || r == nil {
		return StatementMetadata{}
	}
	mgr := e.Manager
	if mgr == nil {
		mgr = NewDefaultManager()
	}
	parsed, err := mgr.Parse(r, format, ParseOptions{})
	if err != nil {
		return StatementMetadata{}
	}
	return StatementMetadata{
		BeginDate:             parsed.BeginDate,
		EndDate:               parsed.EndDate,
		BeginBalanceCents:     parsed.BeginBalanceCents,
		EndBalanceCents:       parsed.EndBalanceCents,
		AvailableBalanceCents: parsed.Meta.AvailableBalanceCents,
		Currency:              parsed.Currency,
		BankID:                parsed.Meta.BankID,
		AccountType:           parsed.Meta.AccountType,
		AccountIDLast4:        parsed.Meta.AccountIDLast4,
		IntuitBID:             parsed.Meta.IntuitBID,
	}
}

// ExtractFile best-effort extracts statement metadata from a local file path.
func (e MetadataExtractor) ExtractFile(path string, format Format) StatementMetadata {
	if !format.IsSelfDescribing() {
		return StatementMetadata{}
	}
	f, err := os.Open(path)
	if err != nil {
		return StatementMetadata{}
	}
	defer f.Close()
	return e.Extract(f, format)
}
