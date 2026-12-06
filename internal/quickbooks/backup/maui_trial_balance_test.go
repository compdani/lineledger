package backup

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

func TestMAUITrialBalanceProjectsSupportedGroupsOnce(t *testing.T) {
	const later = 2026<<16 | 11<<8 | 25
	const earlier = 2023<<16 | 12<<8 | 1
	rows := append(inspectionChart(),
		inspectionTestAccount(60, "Heading", 15),
		inventoryPreviewTestItem(90, [6]byte{1, 0, 0, 1}, 770),
		inventoryPreviewTestCompanion(101, 90, 49, 800, -30, [6]byte{1, 0, 0, 1}),
		journalTestSplit(101, 100, inventoryPreviewTestDate, 102, 49, 800, "", 0),
		journalTestSplit(102, 100, inventoryPreviewTestDate, 0, 56, -800, "", 0),
		journalTestSplit(501, 500, earlier, 502, 56, 100, "", 0),
		journalTestSplit(502, 500, earlier, 0, 45, -100, "", 0),
		journalTestSplit(201, 200, later, 202, 45, 500, "", 0),
		journalTestSplit(202, 200, later, 0, 60, -500, "", 0),
		journalTestSplit(301, 300, later, 0, 56, 0, "", 0),
	)
	discovery := inspectSyntheticMAUI(t, rows...)
	report := discovery.TrialBalance
	if report == nil || !report.ProjectionComplete || !report.Balanced || report.Incomplete ||
		report.AccountCount != 4 || report.DebitCents != 800 || report.CreditCents != 800 ||
		report.IncludedGroups != 2 || report.IncludedSplits != 4 || report.ExcludedNonpostingGroups != 1 ||
		report.ZeroOnlyGroups != 1 || report.AmbiguousGroups != 0 || report.UnresolvedAccounts != 0 ||
		report.UnresolvedAmounts != 0 || report.UnresolvedSupplemental != 0 || report.SupplementalPairs != 1 ||
		report.SupplementalAssetCents != -30 || report.SupplementalCOGSCents != 30 ||
		report.EarliestDate != "2023-12-01" || report.LatestDate != "2024-05-06" {
		t.Fatalf("trial projection: %+v", report)
	}
	if len(report.Rows) != 4 {
		t.Fatalf("rows: %+v", report.Rows)
	}
	asset, bank := report.Rows[1], report.Rows[3]
	if report.Rows[0].AccountID != 45 || report.Rows[0].CreditCents != 100 || report.Rows[0].Name != "Income" ||
		asset.AccountID != 49 || asset.DebitCents != 770 || asset.Name != "Inventory" ||
		report.Rows[2].AccountID != 52 || report.Rows[2].DebitCents != 30 || report.Rows[2].NativeType != "COGS" ||
		bank.AccountID != 56 || bank.CreditCents != 700 {
		t.Fatalf("account nets double-counted or reordered: %+v", report.Rows)
	}
}

func TestMAUITrialBalanceDistinguishesGaps(t *testing.T) {
	const date = inventoryPreviewTestDate
	opaque := inspectSyntheticMAUI(t, append(inspectionChart(),
		journalTestSplit(101, 100, date, 102, 56, 100, "", 0),
		journalTestSplit(102, 100, date, 0, 45, -100, "", 0),
		[]byte{3, 0x31, 0x80, 0},
	)...)
	if opaque.TrialBalance == nil || opaque.TrialBalance.ProjectionComplete || !opaque.TrialBalance.Incomplete ||
		opaque.TrialBalance.OpaqueRecords != 1 || opaque.TrialBalance.DebitCents != 100 || !opaque.TrialBalance.Balanced {
		t.Fatalf("opaque coverage: %+v", opaque.TrialBalance)
	}

	omittedAmount := inspectSyntheticMAUI(t, append(inspectionChart(),
		journalTestSplit(101, 100, date, 102, 56, 100, "", 0),
		journalTestSplit(102, 100, date, 103, 45, -100, "", 0),
		journalTestSplitWithoutAmount(103, 100, date, 45),
	)...)
	if omittedAmount.TrialBalance == nil || omittedAmount.TrialBalance.ProjectionComplete || !omittedAmount.TrialBalance.Incomplete ||
		omittedAmount.TrialBalance.UnresolvedAmounts != 1 || omittedAmount.TrialBalance.IncludedGroups != 1 ||
		omittedAmount.TrialBalance.DebitCents != 100 || !omittedAmount.TrialBalance.Balanced {
		t.Fatalf("omitted amount coverage: %+v", omittedAmount.TrialBalance)
	}

	gaps := inspectSyntheticMAUI(t, append(inspectionChart(),
		journalTestSplit(101, 100, date, 102, 56, 100, "", 0),
		journalTestSplit(102, 100, date, 0, 45, -40, "", 0),
		journalTestSplit(201, 200, date, 0, 65535, 25, "", 0),
		journalTestSplitWithoutAmount(301, 300, date, 56),
		journalTestSplit(401, 400, date, 401, 56, 0, "", 0),
	)...)
	report := gaps.TrialBalance
	if report == nil || report.ProjectionComplete || !report.Incomplete || report.IncludedGroups != 0 ||
		report.ZeroOnlyGroups != 1 || report.AmbiguousGroups != 3 || report.UnresolvedAccounts != 1 ||
		report.UnresolvedAmounts != 1 || report.DebitCents != 0 || report.AccountCount != 0 {
		t.Fatalf("gap counts: %+v", report)
	}
}

func TestMAUITrialBalanceBoundsRowsAndWithholdsLimitedScans(t *testing.T) {
	var journal mauiJournalProbe
	var trial mauiTrialProbe
	journal.trial = &trial
	accounts := make([]MAUIAccount, 0, 83)
	accounts = append(accounts, MAUIAccount{ID: 200, Name: "Equity", TypeCode: 9})
	const date = inventoryPreviewTestDate
	for id := uint32(1); id <= 82; id++ {
		accounts = append(accounts, MAUIAccount{ID: id, Name: "Cash", TypeCode: 0})
		journal.observe(journalTestSplit(id*10+1, id*10, date, id*10+2, uint16(id), 1, "", 0))
		journal.observe(journalTestSplit(id*10+2, id*10, date, 0, 200, -1, "", 0))
	}
	if _, err := journal.finish(t.Context(), accounts, nil); err != nil {
		t.Fatal(err)
	}
	report, err := trial.finish(t.Context(), accounts, &journal, &mauiInventoryProbe{})
	if err != nil || report == nil || !report.ProjectionComplete || report.AccountCount != 83 ||
		report.DebitCents != 82 || report.CreditCents != 82 || len(report.Rows) != mauiTrialBalanceRows ||
		!report.SamplesOmitted || report.Rows[0].AccountID != 1 || report.Rows[len(report.Rows)-1].AccountID != uint32(mauiTrialBalanceRows) {
		t.Fatalf("bounded rows: %+v, %v", report, err)
	}

	var limited mauiJournalProbe
	var limitedTrial mauiTrialProbe
	limited.trial = &limitedTrial
	limited.preview.Splits.CandidateRecords = maxMAUIJournalRecords
	limited.observe(journalTestSplit(101, 100, date, 0, 1, 50, "", 0))
	preview, err := limited.finish(t.Context(), accounts, nil)
	if err != nil || preview == nil || !preview.Splits.Limited {
		t.Fatalf("limited journal: %+v, %v", preview, err)
	}
	withheld, err := limitedTrial.finish(t.Context(), accounts, &limited, &mauiInventoryProbe{})
	if err != nil || withheld == nil || !withheld.TotalsWithheld || !withheld.Limited || withheld.ProjectionComplete ||
		withheld.DebitCents != 0 || len(withheld.Rows) != 0 {
		t.Fatalf("withheld totals: %+v, %v", withheld, err)
	}
}

func TestTrialReferenceZeroRowsReportTheAggregate(t *testing.T) {
	report := &MAUITrialBalance{DebitCents: 35_263_719, CreditCents: 35_263_719, Balanced: true, AccountCount: 66}
	full, note := compareTrialReference(report, trialReference{})
	if !full || !strings.Contains(note, "reference_rows=0") || !strings.Contains(note, "conditional_aggregate_match=true") {
		t.Fatalf("zero-row reference: %v %s", full, note)
	}
	full, note = compareTrialReference(&MAUITrialBalance{DebitCents: 1, CreditCents: 1, Balanced: true}, trialReference{})
	if full {
		t.Fatalf("zero-row reference matched a different aggregate: %s", note)
	}
}

func TestOriginalMAUITrialBalance(t *testing.T) {
	dir := os.Getenv("LINELEDGER_QBB_SAMPLES")
	if dir == "" {
		t.Skip("LINELEDGER_QBB_SAMPLES is not set")
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.qbb"))
	if err != nil {
		t.Fatal(err)
	}
	upper, err := filepath.Glob(filepath.Join(dir, "*.QBB"))
	if err != nil {
		t.Fatal(err)
	}
	names = append(names, upper...)
	names = uniquePaths(names)
	refs, refNotes := readTrialReferences(t, dir)
	sampleFiles, sampleMatches, fullMatches := 0, 0, 0
	var summaries []string
	for _, name := range names {
		summary, full, sample := inspectOriginalTrialBalance(t, name, refs, refNotes)
		summaries = append(summaries, summary)
		if full {
			fullMatches++
		}
		if sample {
			sampleFiles++
			if full {
				sampleMatches++
			}
		}
	}
	// Files with the documented sample shape must each match the 71-account
	// reference. A different company is reported and does not have to match.
	if sampleFiles > 0 && sampleMatches != sampleFiles || sampleFiles == 0 && fullMatches == 0 {
		t.Fatalf("sample matches %d/%d, full matches %d:\n%s", sampleMatches, sampleFiles, fullMatches, strings.Join(summaries, "\n"))
	}
	for _, summary := range summaries {
		t.Log(summary)
	}
}

func inspectOriginalTrialBalance(t *testing.T, name string, refs []trialReference, refNotes []string) (string, bool, bool) {
	t.Helper()
	src, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		t.Fatal(err)
	}
	expanded, err := os.CreateTemp(t.TempDir(), "qbw")
	if err != nil {
		t.Fatal(err)
	}
	defer expanded.Close()
	result, err := ExtractLegacy(t.Context(), src, expanded, Limits{
		MaxCompressedBytes: info.Size() + 1, MaxExpandedBytes: 512 << 20,
	})
	if err != nil {
		return fmt.Sprintf("%d extract error: %v", info.Size(), err), false, false
	}
	if _, err := expanded.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	_, discovery, err := ReadMAUIInspection(t.Context(), expanded, result.ExpandedBytes)
	if err != nil || discovery.TrialBalance == nil {
		return fmt.Sprintf("%d inspection error: %v", info.Size(), err), false, false
	}
	report := discovery.TrialBalance
	const wantCents = int64(35_263_719)
	aggregate := report.DebitCents == wantCents && report.CreditCents == wantCents && report.Balanced
	full := false
	reference := "reference=absent"
	if len(refs) == 0 {
		full = aggregate
	} else {
		var notes []string
		for _, ref := range refs {
			matched, note := compareTrialReference(report, ref)
			notes = append(notes, note)
			if matched {
				full = true
			}
		}
		reference = strings.Join(notes, " ")
	}
	if len(refNotes) > 0 {
		reference += " " + strings.Join(refNotes, " ")
	}
	sample := false
	if discovery.Journal != nil && discovery.Inventory != nil {
		sample = discovery.Journal.Splits.DecodedGroups == 871 && discovery.Inventory.InventoryItems == 9
	}
	summary := fmt.Sprintf("%d accounts=%d debit=%d credit=%d included=%d nonposting=%d zero=%d ambiguous=%d unresolved_accounts=%d unresolved_amounts=%d unresolved_supplemental=%d pairs=%d supplemental_asset=%d opaque=%d invalid=%d groups=%d items=%d limited=%t withheld=%t incomplete=%t complete=%t dates=%s..%s sample_shape=%t full=%t %s",
		info.Size(), report.AccountCount, report.DebitCents, report.CreditCents, report.IncludedGroups,
		report.ExcludedNonpostingGroups, report.ZeroOnlyGroups, report.AmbiguousGroups, report.UnresolvedAccounts,
		report.UnresolvedAmounts, report.UnresolvedSupplemental, report.SupplementalPairs, report.SupplementalAssetCents,
		report.OpaqueRecords, report.InvalidRecords, groupsOf(discovery), itemsOf(discovery), report.Limited, report.TotalsWithheld, report.Incomplete,
		report.ProjectionComplete, report.EarliestDate, report.LatestDate, sample, full, reference)
	return summary, full, sample
}

func groupsOf(discovery MAUIDiscovery) int {
	if discovery.Journal == nil {
		return 0
	}
	return discovery.Journal.Splits.DecodedGroups
}

func itemsOf(discovery MAUIDiscovery) int {
	if discovery.Inventory == nil {
		return 0
	}
	return discovery.Inventory.InventoryItems
}

type trialReference struct {
	rows          []trialReferenceRow
	debit, credit int64
}

type trialReferenceRow struct {
	name          string
	debit, credit int64
}

func readTrialReferences(t *testing.T, dir string) ([]trialReference, []string) {
	t.Helper()
	var paths []string
	for _, pattern := range []string{"*.csv", "*.CSV", "*.txt", "*.TXT", "*.xlsx", "*.XLSX"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range matches {
			base := strings.ToLower(filepath.Base(name))
			if strings.Contains(base, "trial") || strings.Contains(base, "balance") {
				paths = append(paths, name)
			}
		}
	}
	var refs []trialReference
	var notes []string
	for _, path := range paths {
		var ref trialReference
		var err error
		if strings.EqualFold(filepath.Ext(path), ".xlsx") {
			ref, err = parseTrialXLSX(path)
		} else {
			ref, err = parseTrialReference(path)
		}
		if err != nil {
			notes = append(notes, "reference_unreadable")
			continue
		}
		refs = append(refs, ref)
	}
	return refs, notes
}

func parseTrialReference(path string) (trialReference, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return trialReference{}, err
	}
	reader := csv.NewReader(bytes.NewReader(body))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	records, err := reader.ReadAll()
	if err != nil {
		return trialReference{}, err
	}
	debitCol, creditCol := -1, -1
	for _, record := range records {
		for i, cell := range record {
			name := strings.ToLower(strings.TrimSpace(cell))
			if name == "debit" && debitCol < 0 {
				debitCol = i
			}
			if name == "credit" && creditCol < 0 {
				creditCol = i
			}
		}
		if debitCol >= 0 && creditCol >= 0 {
			break
		}
	}
	var ref trialReference
	for _, record := range records {
		label := strings.ToLower(strings.Join(record, " "))
		if strings.Contains(label, "total") {
			continue
		}
		dCol, cCol := debitCol, creditCol
		if dCol < 0 || cCol < 0 {
			if len(record) < 2 {
				continue
			}
			dCol, cCol = len(record)-2, len(record)-1
		}
		if dCol >= len(record) || cCol >= len(record) || dCol < 0 || cCol < 0 {
			continue
		}
		name := ""
		if debitCol > 0 && debitCol-1 < len(record) {
			name = record[debitCol-1]
		}
		if strings.TrimSpace(name) == "" {
			for i, cell := range record {
				if i == dCol || i == cCol || strings.TrimSpace(cell) == "" {
					continue
				}
				name = cell
				break
			}
		}
		if !keepTrialReferenceRow(&ref, name, record[dCol], record[cCol]) {
			continue
		}
	}
	return ref, nil
}

func keepTrialReferenceRow(ref *trialReference, name, debitCell, creditCell string) bool {
	label := strings.ToLower(strings.TrimSpace(name))
	if label == "" || label == "debit" || label == "credit" || label == "account" || strings.Contains(label, "total") {
		return false
	}
	debit, debitOK := parseTrialMoney(debitCell)
	credit, creditOK := parseTrialMoney(creditCell)
	if !debitOK || !creditOK {
		return false
	}
	ref.rows = append(ref.rows, trialReferenceRow{name: strings.TrimSpace(name), debit: debit, credit: credit})
	ref.debit += debit
	ref.credit += credit
	return true
}

func compareTrialReference(report *MAUITrialBalance, ref trialReference) (bool, string) {
	const wantCents = int64(35_263_719)
	if len(ref.rows) == 0 {
		aggregate := report.DebitCents == wantCents && report.CreditCents == wantCents && report.Balanced
		return aggregate, "reference_rows=0 conditional_aggregate_match=" + strconv.FormatBool(aggregate)
	}
	projected := make(map[string]MAUITrialBalanceRow, len(report.Rows))
	duplicate := 0
	for _, row := range report.Rows {
		key := normalizeTrialLabel(row.FullName)
		if key == "" {
			key = normalizeTrialLabel(row.Name)
		}
		if _, exists := projected[key]; exists {
			duplicate++
		}
		projected[key] = row
	}
	matched, zeroMatched, missing, amountMismatch := 0, 0, 0, 0
	used := make(map[string]bool, len(ref.rows))
	for _, row := range ref.rows {
		key := normalizeTrialLabel(row.name)
		got, ok := projected[key]
		if row.debit == 0 && row.credit == 0 {
			if !ok || got.DebitCents == 0 && got.CreditCents == 0 {
				zeroMatched++
				matched++
				used[key] = true
				continue
			}
			amountMismatch++
			continue
		}
		if !ok {
			missing++
			continue
		}
		used[key] = true
		if got.DebitCents == row.debit && got.CreditCents == row.credit {
			matched++
		} else {
			amountMismatch++
		}
	}
	extra := 0
	for key := range projected {
		if !used[key] {
			extra++
		}
	}
	totals := report.DebitCents == ref.debit && report.CreditCents == ref.credit &&
		report.DebitCents == wantCents && report.CreditCents == wantCents && report.Balanced
	full := totals && len(ref.rows) == 71 && matched == 71 && missing == 0 && amountMismatch == 0 && extra == 0 && duplicate == 0
	return full, fmt.Sprintf("reference_rows=%d zero_row_matches=%d matched=%d missing=%d amount_mismatch=%d extra=%d duplicate_names=%d reference_debit=%d reference_credit=%d",
		len(ref.rows), zeroMatched, matched, missing, amountMismatch, extra, duplicate, ref.debit, ref.credit)
}

func normalizeTrialLabel(label string) string {
	var segments []string
	for part := range strings.SplitSeq(label, ":") {
		part = strings.TrimSpace(part)
		part = stripTrialNumber(part)
		part = strings.ToLower(strings.Join(strings.Fields(part), " "))
		part = strings.ReplaceAll(part, "’", "'")
		if part != "" {
			segments = append(segments, part)
		}
	}
	return strings.Join(segments, ":")
}

func stripTrialNumber(label string) string {
	index := 0
	for index < len(label) && label[index] >= '0' && label[index] <= '9' {
		index++
	}
	if index == 0 {
		return label
	}
	rest := strings.TrimLeft(label[index:], " —-\u2013\u2014:")
	if rest == "" || rest == label[index:] && !strings.ContainsAny(label[index:], " —-") {
		return label
	}
	return rest
}

func uniquePaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	unique := make([]string, 0, len(paths))
	for _, path := range paths {
		clean := filepath.Clean(path)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		unique = append(unique, clean)
	}
	return unique
}

func parseTrialMoney(cell string) (int64, bool) {
	cell = strings.TrimSpace(cell)
	if cell == "" || cell == "-" {
		return 0, true
	}
	negative := strings.HasPrefix(cell, "(") && strings.HasSuffix(cell, ")")
	if negative {
		cell = strings.TrimSuffix(strings.TrimPrefix(cell, "("), ")")
	}
	if strings.HasPrefix(cell, "-") {
		negative = true
		cell = strings.TrimPrefix(cell, "-")
	}
	cell = strings.Map(func(r rune) rune {
		if r == '$' || r == ',' || r == ' ' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, cell)
	if cell == "" {
		return 0, true
	}
	value, err := strconv.ParseFloat(cell, 64)
	if err != nil {
		return 0, false
	}
	amount := int64(math.Round(value * 100))
	if negative {
		amount = -amount
	}
	return amount, true
}

func parseTrialXLSX(path string) (trialReference, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return trialReference{}, err
	}
	defer reader.Close()
	files := make(map[string]*zip.File, len(reader.File))
	for _, file := range reader.File {
		files[file.Name] = file
	}
	shared, err := xlsxSharedStrings(files["xl/sharedStrings.xml"])
	if err != nil {
		return trialReference{}, err
	}
	sheet := files["xl/worksheets/sheet1.xml"]
	if sheet == nil {
		return trialReference{}, fmt.Errorf("trial balance workbook has no first sheet")
	}
	rows, err := xlsxRows(sheet, shared)
	if err != nil {
		return trialReference{}, err
	}
	nameCol, debitCol, creditCol := "", "", ""
	for _, row := range rows {
		for column, value := range row {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "debit":
				if debitCol == "" {
					debitCol = column
				}
			case "credit":
				if creditCol == "" {
					creditCol = column
				}
			}
		}
		if debitCol != "" && creditCol != "" {
			break
		}
	}
	if debitCol == "" || creditCol == "" {
		return trialReference{}, fmt.Errorf("trial balance workbook has no debit and credit columns")
	}
	nameCol = previousTrialColumn(debitCol)
	var ref trialReference
	for _, row := range rows {
		keepTrialReferenceRow(&ref, row[nameCol], row[debitCol], row[creditCol])
	}
	return ref, nil
}

func previousTrialColumn(column string) string {
	if column == "" || column == "A" {
		return ""
	}
	letters := []rune(column)
	index := len(letters) - 1
	for index >= 0 {
		if letters[index] > 'A' {
			letters[index]--
			return string(letters)
		}
		letters[index] = 'Z'
		index--
	}
	return string(letters[1:])
}

func xlsxSharedStrings(file *zip.File) ([]string, error) {
	if file == nil {
		return nil, nil
	}
	body, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var shared []string
	var current strings.Builder
	inside := false
	decoder := xml.NewDecoder(body)
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local == "si" {
				current.Reset()
				inside = true
			}
		case xml.EndElement:
			if token.Name.Local == "si" {
				shared = append(shared, current.String())
				inside = false
			}
		case xml.CharData:
			if inside {
				current.Write(token)
			}
		}
	}
	return shared, nil
}

func xlsxRows(file *zip.File, shared []string) ([]map[string]string, error) {
	body, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	decoder := xml.NewDecoder(body)
	var rows []map[string]string
	var row map[string]string
	var cellRef, cellType string
	inValue := false
	var value strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return rows, nil
			}
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "row":
				row = map[string]string{}
			case "c":
				cellRef, cellType = "", ""
				for _, attr := range token.Attr {
					switch attr.Name.Local {
					case "r":
						cellRef = attr.Value
					case "t":
						cellType = attr.Value
					}
				}
			case "v":
				inValue = true
				value.Reset()
			}
		case xml.CharData:
			if inValue {
				value.Write(token)
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "v":
				text := value.String()
				if cellType == "s" {
					index, err := strconv.Atoi(text)
					if err == nil && index >= 0 && index < len(shared) {
						text = shared[index]
					}
				}
				column := strings.TrimRightFunc(cellRef, func(r rune) bool { return r >= '0' && r <= '9' })
				if row != nil && column != "" {
					row[column] = text
				}
				inValue = false
			case "row":
				if len(row) > 0 {
					rows = append(rows, row)
				}
			}
		}
	}
}

func journalTestSplitWithoutAmount(id, group, date uint32, account uint16) []byte {
	fields := []byte{0, 1, 0}
	fields = binary.LittleEndian.AppendUint32(fields, group)
	fields = append(fields, 2, 0)
	fields = binary.LittleEndian.AppendUint32(fields, date)
	fields = append(fields, 4, 0)
	fields = binary.LittleEndian.AppendUint16(fields, account)
	fields = append(fields, "\x08\x00Case-01\x00"...)
	fields = append(fields, 0x11, 0, 0, 0, 0xff, 0xff)
	row := make([]byte, 8+len(fields))
	row[0], row[1], row[2] = byte(len(row)-1), 0x31, 0x80
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, b := range fields {
		row[8+i] = b ^ (0x80 | byte(i&0x7f))
	}
	return row
}
