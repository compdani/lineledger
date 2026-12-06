package reporting

import (
	"encoding/csv"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/compdani/lineledger/internal/ledger"
	"github.com/xuri/excelize/v2"
)

func ExportCSV(output io.Writer, reports []Result) error {
	writer := csv.NewWriter(output)
	multiple := len(reports) > 1
	for _, report := range reports {
		tables := reportExportTables(report)
		for _, table := range tables {
			if multiple || len(tables) > 1 {
				label := exportTableLabel(table)
				if multiple {
					label = Label(report.Key) + " / " + label
				}
				if err := writer.Write([]string{SpreadsheetSafeText(label)}); err != nil {
					return err
				}
			}
			err := exportTable(table, func(values []any) error {
				row := make([]string, len(values))
				for i, value := range values {
					switch value := value.(type) {
					case nil:
					case exportAmount:
						row[i] = value.String()
					case string:
						row[i] = SpreadsheetSafeText(value)
					default:
						row[i] = fmt.Sprint(value)
					}
				}
				return writer.Write(row)
			})
			if err != nil {
				return err
			}
			if multiple || len(tables) > 1 {
				if err := writer.Write(nil); err != nil {
					return err
				}
			}
		}
	}
	writer.Flush()
	return writer.Error()
}

func ExportXLSX(output io.Writer, reports []Result) error {
	book := excelize.NewFile()
	defer book.Close()
	header, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return err
	}
	count := 0
	used := map[string]bool{}
	for _, report := range reports {
		pattern := "#,##0.00;-#,##0.00"
		switch report.Parameters.NegativeStyle {
		case "paren":
			pattern = "#,##0.00;(#,##0.00)"
		case "red":
			pattern = "#,##0.00;[Red]-#,##0.00"
		}
		money, err := book.NewStyle(&excelize.Style{CustomNumFmt: &pattern})
		if err != nil {
			return err
		}
		for _, table := range reportExportTables(report) {
			sheet := exportSheetName(exportTableLabel(table), used)
			if count == 0 {
				err = book.SetSheetName("Sheet1", sheet)
			} else {
				_, err = book.NewSheet(sheet)
			}
			if err != nil {
				return err
			}
			count++
			stream, err := book.NewStreamWriter(sheet)
			if err != nil {
				return err
			}
			row := 0
			err = exportTable(table, func(values []any) error {
				row++
				axis, err := excelize.CoordinatesToCellName(1, row)
				if err != nil {
					return err
				}
				for i, cell := range values {
					if amount, ok := cell.(exportAmount); ok {
						// Excel preserves at most 15 significant digits. Keep larger
						// exact amounts as text rather than rounding away cents.
						if amount <= -1_000_000_000_000_000 || amount >= 1_000_000_000_000_000 {
							values[i] = amount.String()
						} else {
							values[i] = excelize.Cell{StyleID: money, Value: float64(amount) / 100}
						}
					} else if row == 1 {
						values[i] = excelize.Cell{StyleID: header, Value: cell}
					}
				}
				return stream.SetRow(axis, values)
			})
			if err != nil {
				return err
			}
			if err := stream.Flush(); err != nil {
				return err
			}
		}
	}
	return book.Write(output)
}

type exportAmount int64

func (a exportAmount) String() string {
	amount := int64(a)
	if amount < 0 {
		remainder := -(amount % 100)
		return fmt.Sprintf("-%d.%02d", -(amount / 100), remainder)
	}
	return fmt.Sprintf("%d.%02d", amount/100, amount%100)
}

func SpreadsheetSafeText(value string) string {
	trimmed := strings.TrimLeftFunc(value, unicode.IsSpace)
	if strings.HasPrefix(value, "\t") || strings.HasPrefix(value, "\n") || strings.HasPrefix(value, "\r") ||
		trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func exportTable(table Table, write func([]any) error) error {
	header := make([]any, len(table.Columns))
	for i, column := range table.Columns {
		header[i] = column.Label
	}
	if err := write(header); err != nil {
		return err
	}
	fill := func(values map[string]any) []any {
		row := make([]any, len(table.Columns))
		for i, column := range table.Columns {
			row[i] = exportCell(column.Type, values[column.Key])
		}
		return row
	}
	for _, row := range table.Rows {
		if err := write(fill(row.Values)); err != nil {
			return err
		}
	}
	if len(table.Totals) == 0 {
		return nil
	}
	totals := fill(table.Totals)
	other := maps.Clone(table.Totals)
	hasTotalsRow := false
	for i, col := range table.Columns {
		delete(other, col.Key)
		hasTotalsRow = hasTotalsRow || totals[i] != nil
	}
	if hasTotalsRow {
		if totals[0] == nil {
			totals[0] = "Total"
		}
		if err := write(totals); err != nil {
			return err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(other)) {
		cell := other[key]
		if cell == nil {
			continue
		}
		if err := write([]any{metricLabel(key), exportCell("", cell)}); err != nil {
			return err
		}
	}
	return nil
}

func exportCell(kind CellType, value any) any {
	if value == nil {
		return nil
	}
	switch value := value.(type) {
	case ledger.Cents:
		return exportAmount(value)
	case int64:
		if kind == Cents {
			return exportAmount(value)
		}
		return value
	case string:
		if kind == Decimal {
			if number, err := strconv.ParseFloat(value, 64); err == nil {
				return number
			}
		}
		return value
	case []string:
		return strings.Join(value, ", ")
	case int, float64, bool:
		return value
	default:
		return fmt.Sprint(value)
	}
}

func exportTableLabel(table Table) string {
	if table.Label != "" {
		return table.Label
	}
	return strings.ReplaceAll(table.Key, "_", " ")
}

func exportSheetName(label string, used map[string]bool) string {
	label = strings.Map(func(r rune) rune {
		if strings.ContainsRune("[]:*?/\\", r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, label)
	label = strings.Trim(strings.TrimSpace(label), "'")
	if label == "" || strings.EqualFold(label, "History") {
		label = "Report"
	}
	runes := []rune(label)
	for i := 1; ; i++ {
		suffix := ""
		if i > 1 {
			suffix = fmt.Sprintf(" %d", i)
		}
		name := string(runes[:min(len(runes), 31-len(suffix))]) + suffix
		key := strings.ToLower(name)
		if !used[key] {
			used[key] = true
			return name
		}
	}
}
