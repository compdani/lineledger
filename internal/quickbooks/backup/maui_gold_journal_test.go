package backup

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

// TestMAUIGoldJournal compares every decoded transaction in a private backup
// with QuickBooks' own Journal report for the same company. It runs only when
// both paths are supplied, so no private data is needed in the repository:
//
//	QBB_GOLD=/path/company.qbb QBB_GOLD_JOURNAL=/path/Journal.xlsx \
//	  go test ./internal/quickbooks/backup -run TestMAUIGoldJournal -v
func TestMAUIGoldJournal(t *testing.T) {
	qbbPath, journalPath := os.Getenv("QBB_GOLD"), os.Getenv("QBB_GOLD_JOURNAL")
	if qbbPath == "" || journalPath == "" {
		t.Skip("set QBB_GOLD and QBB_GOLD_JOURNAL to compare a private backup with its Journal report")
	}
	report := readGoldJournal(t, journalPath)
	decoded := readGoldBackup(t, qbbPath)

	byNumber := make(map[string]goldDecoded, len(decoded.groups))
	for _, group := range decoded.groups {
		if group.number != "" {
			byNumber[group.number] = group
		}
	}
	var (
		matched, missing, dateWrong, linesWrong int
		typeCounts                              = map[string][2]int{} // report type -> matched, total
		samples                                 []string
		fieldOK, fieldBad, fieldSamples         = map[string]int{}, map[string]int{}, map[string]int{}
		lineDetailOK, lineDetailBad             int
		lineDetailSamples                       int
	)
	for _, txn := range report {
		counts := typeCounts[txn.kind]
		counts[1]++
		group, ok := byNumber[txn.number]
		if !ok {
			missing++
			typeCounts[txn.kind] = counts
			if len(samples) < 15 {
				samples = append(samples, fmt.Sprintf("missing #%s %s %s", txn.number, txn.kind, txn.date))
			}
			continue
		}
		if group.date != txn.date {
			dateWrong++
			typeCounts[txn.kind] = counts
			if len(samples) < 30 {
				samples = append(samples, fmt.Sprintf("date #%s %s report %s decoded %s", txn.number, txn.kind, txn.date, group.date))
			}
			continue
		}
		if diff := compareGoldLines(txn.byAccount, group.byAccount); diff != "" {
			linesWrong++
			typeCounts[txn.kind] = counts
			if len(samples) < 60 {
				samples = append(samples, fmt.Sprintf("lines #%s %s %s: %s", txn.number, txn.kind, txn.date, diff))
			}
			continue
		}
		if diff := compareGoldLineSets(collapseGoldLines(txn.lines), collapseGoldLines(group.lines)); diff != "" {
			lineDetailBad++
			if lineDetailSamples < 25 {
				lineDetailSamples++
				samples = append(samples, fmt.Sprintf("line detail #%s %s: %s", txn.number, group.kind, diff))
			}
		} else {
			lineDetailOK++
		}
		matched++
		counts[0]++
		typeCounts[txn.kind] = counts
		for _, field := range []struct{ label, want, got string }{
			{"type", txn.kind, group.kind}, {"num", txn.num, goldNum(group.num, txn.num)},
		} {
			if field.want == field.got {
				fieldOK[field.label]++
				continue
			}
			fieldBad[field.label]++
			if fieldSamples[field.label] < 12 {
				fieldSamples[field.label]++
				samples = append(samples, fmt.Sprintf("%s #%s %s: report %q decoded %q", field.label, txn.number, txn.kind, field.want, field.got))
			}
		}
	}
	t.Logf("report transactions %d · decoded groups %d (numbered %d) · unreadable %d", len(report), len(decoded.groups), len(byNumber), decoded.unreadable)
	t.Logf("matched %d · missing %d · date mismatch %d · line mismatch %d", matched, missing, dateWrong, linesWrong)
	kinds := slices.Sorted(func(yield func(string) bool) {
		for kind := range typeCounts {
			if !yield(kind) {
				return
			}
		}
	})
	for _, kind := range kinds {
		t.Logf("  %-28s %5d / %5d", kind, typeCounts[kind][0], typeCounts[kind][1])
	}
	t.Logf("line detail (account, amount, name, memo) match %d · differ %d", lineDetailOK, lineDetailBad)
	for _, label := range []string{"type", "num"} {
		t.Logf("field %-5s match %5d · differ %5d", label, fieldOK[label], fieldBad[label])
	}
	for _, sample := range samples {
		t.Log(sample)
	}
}

type goldTxn struct {
	number, kind, date string
	num, name, memo    string
	byAccount          map[string]int64 // account number or name -> net cents (debit positive)
	lines              []string
}

type goldDecoded struct {
	number, date    string
	kind, num, name string
	memo            string
	byAccount       map[string]int64
	lines           []string
}

type goldBackup struct {
	groups     []goldDecoded
	unreadable int
}

func readGoldJournal(t *testing.T, path string) []goldTxn {
	t.Helper()
	book, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	rows, err := book.GetRows(book.GetSheetName(0), excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	header := -1
	col := map[string]int{}
	for i, row := range rows {
		for _, cell := range row {
			if strings.TrimSpace(cell) == "Trans #" {
				header = i
				for k, name := range row {
					col[strings.TrimSpace(name)] = k
				}
				break
			}
		}
		if header >= 0 {
			break
		}
	}
	if header < 0 {
		t.Fatal("Journal report has no Trans # header")
	}
	cell := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	var out []goldTxn
	var current *goldTxn
	for _, row := range rows[header+1:] {
		if number := cell(row, "Trans #"); number != "" {
			out = append(out, goldTxn{number: number, kind: cell(row, "Type"), date: goldDate(t, cell(row, "Date")),
				num: cell(row, "Num"), name: cell(row, "Name"), memo: cell(row, "Memo"), byAccount: map[string]int64{}})
			current = &out[len(out)-1]
		}
		if name := cell(row, "Name"); current != nil && current.name == "" {
			current.name = name
		}
		account := cell(row, "Account")
		if current == nil || account == "" {
			continue
		}
		current.byAccount[goldAccountKey(account)] += goldCents(t, cell(row, "Debit")) - goldCents(t, cell(row, "Credit"))
		net := goldCents(t, cell(row, "Debit")) - goldCents(t, cell(row, "Credit"))
		current.lines = append(current.lines, goldLine(goldAccountKey(account), net, cell(row, "Name"), goldMemo(cell(row, "Memo"))))
	}
	return out
}

func goldDate(t *testing.T, raw string) string {
	if serial, err := strconv.ParseFloat(raw, 64); err == nil {
		return time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(serial)).Format(time.DateOnly)
	}
	for _, layout := range []string{"01/02/06", "1/2/06", "01/02/2006"} {
		if day, err := time.Parse(layout, raw); err == nil {
			return day.Format(time.DateOnly)
		}
	}
	t.Fatalf("unrecognized report date %q", raw)
	return ""
}

func goldCents(t *testing.T, raw string) int64 {
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
	if err != nil {
		t.Fatalf("unrecognized amount %q", raw)
	}
	return int64(math.Round(value * 100))
}

// Report accounts read "101 — Cash - Operating Account" or a bare name.
func goldAccountKey(label string) string {
	if number, _, ok := strings.Cut(label, " — "); ok {
		return strings.TrimSpace(number)
	}
	return strings.ToLower(strings.TrimSpace(label))
}

func compareGoldLines(want, got map[string]int64) string {
	keys := map[string]bool{}
	for key, cents := range want {
		if cents != 0 {
			keys[key] = true
		}
	}
	for key, cents := range got {
		if cents != 0 {
			keys[key] = true
		}
	}
	var diffs []string
	for key := range keys {
		if want[key] != got[key] {
			diffs = append(diffs, fmt.Sprintf("%s report %d decoded %d", key, want[key], got[key]))
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 4 {
		diffs = append(diffs[:4], fmt.Sprintf("+%d more", len(diffs)-4))
	}
	return strings.Join(diffs, "; ")
}

func readGoldBackup(t *testing.T, path string) goldBackup {
	t.Helper()
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	reader, writer := io.Pipe()
	type result struct {
		history MAUITransactionHistory
		err     error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		res.history, res.err = ReadMAUITransactions(context.Background(), bufio.NewReaderSize(reader, 64<<10), 512<<20)
		_, _ = io.Copy(io.Discard, reader)
		done <- res
	}()
	_, err = ExtractLegacy(context.Background(), src, writer, Limits{MaxCompressedBytes: 1 << 30, MaxExpandedBytes: 512 << 20})
	_ = writer.CloseWithError(err)
	res := <-done
	if err != nil || res.err != nil {
		t.Fatal(err, res.err)
	}
	history := res.history
	accounts := make(map[uint32]MAUIAccount, len(history.Accounts))
	for _, account := range history.Accounts {
		accounts[account.ID] = account
	}
	for _, missing := range history.Unreadable {
		t.Logf("unreadable group %d (%s, %d lines): %s", missing.GroupID, missing.Date, missing.Lines, missing.Reason)
	}
	contactName := func(id uint16) string {
		if id == 0 {
			return ""
		}
		if name := history.Contacts[uint32(id)].Name; name != "" {
			return name
		}
		return fmt.Sprintf("party %d", id)
	}
	out := goldBackup{unreadable: len(history.Unreadable)}
	for _, txn := range history.Transactions {
		decoded := goldDecoded{byAccount: map[string]int64{}, number: txn.JournalNumber, date: txn.Date, kind: txn.DocumentType}
		if decoded.kind == "" && txn.KindCode != 0 {
			decoded.kind = fmt.Sprintf("kind 0x%02x", txn.KindCode)
		}
		decoded.num, decoded.memo = txn.Reference, strings.TrimSpace(txn.Memo)
		for _, line := range txn.Lines {
			if decoded.name == "" {
				decoded.name = contactName(line.ContactID)
			}
			if line.AccountID == 0 {
				continue
			}
			key := "unknown account " + strconv.Itoa(int(line.AccountID))
			if account, ok := accounts[uint32(line.AccountID)]; ok {
				key = account.Number
				if key == "" {
					key = strings.ToLower(account.Name)
				}
			}
			decoded.byAccount[key] += line.Cents
			decoded.lines = append(decoded.lines, goldLine(key, line.Cents, contactName(line.ContactID), strings.TrimSpace(line.Memo)))
		}
		out.groups = append(out.groups, decoded)
	}
	return out
}

// Excel stores numeric check numbers without their leading zeros.
func goldNum(decoded, report string) string {
	if trimmed := strings.TrimLeft(decoded, "0"); trimmed == report && trimmed != "" {
		return report
	}
	return decoded
}

func goldLine(account string, cents int64, name, memo string) string {
	return fmt.Sprintf("%s|%d|%s|%s", account, cents, name, memo)
}

// Excel turns numeric memos into floats, for example 11.2017 into 11.201700000000001.
func goldMemo(memo string) string {
	if value, err := strconv.ParseFloat(memo, 64); err == nil && strings.ContainsAny(memo, "0123456789") {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return memo
}

func compareGoldLineSets(want, got []string) string {
	// A line whose name the backup leaves blank matches the report line with
	// the same account, amount and memo under any name.
	loose := func(line string) string {
		parts := strings.SplitN(line, "|", 4)
		return parts[0] + "|" + parts[1] + "|" + parts[3]
	}
	wantLoose := map[string]int{}
	for _, line := range want {
		wantLoose[loose(line)]++
	}
	var strictGot []string
	for _, line := range got {
		if parts := strings.SplitN(line, "|", 4); strings.HasPrefix(parts[2], "~") && wantLoose[loose(line)] > 0 {
			wantLoose[loose(line)]--
			for i, candidate := range want {
				if loose(candidate) == loose(line) {
					want = append(want[:i:i], want[i+1:]...)
					break
				}
			}
			continue
		}
		strictGot = append(strictGot, strings.Replace(line, "|~", "|", 1))
	}
	got = strictGot
	count := map[string]int{}
	for _, line := range want {
		count[line]++
	}
	for _, line := range got {
		count[line]--
	}
	var diffs []string
	for line, n := range count {
		switch {
		case n > 0:
			diffs = append(diffs, "report "+line)
		case n < 0:
			diffs = append(diffs, "decoded "+line)
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 4 {
		diffs = append(diffs[:4], fmt.Sprintf("+%d more", len(diffs)-4))
	}
	return strings.Join(diffs, " ; ")
}

// collapseGoldLines mirrors the Journal report: lines without a name take the
// transaction's name, then lines with the same account and name merge, and
// their memo becomes -MULTIPLE- when it differs.
func collapseGoldLines(lines []string) []string {
	type merged struct {
		cents            int64
		name, memo       string
		mixedName, mixed bool
	}
	headerMemo := ""
	if len(lines) > 0 {
		headerMemo = strings.SplitN(lines[0], "|", 4)[3]
	}
	header := ""
	for _, line := range lines {
		if parts := strings.SplitN(line, "|", 4); parts[2] != "" {
			header = parts[2]
			break
		}
	}
	order := []string{}
	byAccount := map[string]*merged{}
	for _, line := range lines {
		parts := strings.SplitN(line, "|", 4)
		cents, _ := strconv.ParseInt(parts[1], 10, 64)
		name, memo := parts[2], goldMemo(parts[3])
		if name == "" {
			name = "~" + header // Inherited: the report may show any name here.
		}
		if memo == "" {
			memo = goldMemo(headerMemo)
		}
		m, ok := byAccount[parts[0]]
		if !ok {
			m = &merged{name: name, memo: memo}
			byAccount[parts[0]] = m
			order = append(order, parts[0])
		}
		m.mixedName = m.mixedName || strings.TrimPrefix(m.name, "~") != strings.TrimPrefix(name, "~") || name == "-MULTIPLE-"
		m.mixed = m.mixed || m.memo != memo || memo == "-MULTIPLE-"
		m.cents += cents
	}
	out := make([]string, 0, len(order))
	for _, account := range order {
		m := byAccount[account]
		if m.mixedName {
			m.name = "-MULTIPLE-"
		}
		if m.mixed {
			m.memo = "-MULTIPLE-"
		}
		out = append(out, goldLine(account, m.cents, m.name, m.memo))
	}
	return out
}
