package proof

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

const proofDirectoryEnv = "PROOF_DIRECTORY"

// Manifest is the JSON payload the public verification page reads.
type Manifest struct {
	Key         string             `json:"key"`
	Title       string             `json:"title"`
	Company     map[string]any     `json:"company"`
	Passed      bool               `json:"passed"`
	Audit       auditResult        `json:"audit"`
	Checkpoints []checkpointResult `json:"checkpoints"`
	GeneratedAt string             `json:"generated_at"`
	Zip         string             `json:"zip"`
	SourceFiles []sourceFile       `json:"source_files"`
	Reports     []string           `json:"reports"`
}

type sourceFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

// ArtifactDirectory returns the directory holding published manifests + ZIPs.
// It defaults to <pb_data>/proof, an installation-local directory, matching
// Laravel's storage/app/proof.
func ArtifactDirectory(app core.App) string {
	if configured := strings.TrimSpace(os.Getenv(proofDirectoryEnv)); configured != "" {
		return configured
	}
	if app != nil {
		return filepath.Join(app.DataDir(), "proof")
	}
	return filepath.Join(os.TempDir(), "lineledger-proof")
}

// ManifestPath is the published JSON for one test.
func ManifestPath(app core.App, key string) string {
	return filepath.Join(ArtifactDirectory(app), key+".json")
}

// ZipPath is the published bundle for one test.
func ZipPath(app core.App, key string) string {
	return filepath.Join(ArtifactDirectory(app), key+".zip")
}

// PublishArtifacts renders the public source/report bundle and manifest for one
// validated scenario, replacing any previous copy atomically.
func PublishArtifacts(ctx context.Context, tx core.App, policy *access.Access, value *scenario, result validation, generatedAt time.Time) (Manifest, error) {
	tenant, err := policy.AuthorizeCompanyByID(tx, value.Actor, value.Company.Id, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	if err != nil {
		return Manifest{}, err
	}
	files := map[string][]byte{}
	sourceNames, err := sourceFiles(ctx, tx, value)
	if err != nil {
		return Manifest{}, err
	}
	for name, contents := range sourceNames {
		files["source/"+name] = contents
	}
	for name, contents := range value.ExtraSourceFiles {
		files["source/"+name] = contents
	}
	reports, err := reportFiles(ctx, tx, policy, tenant, value)
	if err != nil {
		return Manifest{}, err
	}
	for name, contents := range reports {
		files["reports/"+name] = contents
	}

	sourceHashes := make([]sourceFile, 0, len(sourceNames)+len(value.ExtraSourceFiles))
	for name, contents := range sourceNames {
		sourceHashes = append(sourceHashes, hashSource("source/"+name, contents))
	}
	for name, contents := range value.ExtraSourceFiles {
		sourceHashes = append(sourceHashes, hashSource("source/"+name, contents))
	}
	sort.Slice(sourceHashes, func(i, j int) bool { return sourceHashes[i].Name < sourceHashes[j].Name })
	reportNames := make([]string, 0, len(reports))
	for name := range reports {
		reportNames = append(reportNames, name)
	}
	sort.Strings(reportNames)

	manifest := Manifest{
		Key: value.Key, Title: value.Title, Company: result.Company, Passed: result.Passed,
		Audit: result.Audit, Checkpoints: result.Checkpoints,
		GeneratedAt: generatedAt.UTC().Format("2006-01-02T15:04:05+00:00"),
		Zip:         value.Key + ".zip", SourceFiles: sourceHashes, Reports: reportNames,
	}
	encoded, err := json.MarshalIndent(manifest, "", "    ")
	if err != nil {
		return Manifest{}, err
	}
	files["manifest.json"] = encoded

	directory := ArtifactDirectory(tx)
	if err := os.MkdirAll(directory, 0o775); err != nil {
		return Manifest{}, err
	}
	if err := writeZip(ZipPath(tx, value.Key), files); err != nil {
		return Manifest{}, err
	}
	if err := writeFileAtomic(ManifestPath(tx, value.Key), encoded); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func hashSource(name string, contents []byte) sourceFile {
	sum := sha256.Sum256(contents)
	return sourceFile{Name: name, SHA256: hex.EncodeToString(sum[:]), Bytes: len(contents)}
}

func writeFileAtomic(path string, contents []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".proof-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(contents); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

func writeZip(path string, files map[string][]byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".proof-*.zip")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	writer := zip.NewWriter(temp)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			_ = writer.Close()
			_ = temp.Close()
			return err
		}
		if _, err := entry.Write(files[name]); err != nil {
			_ = writer.Close()
			_ = temp.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

func sourceFiles(ctx context.Context, tx core.App, value *scenario) (map[string][]byte, error) {
	companyID := value.Company.Id
	files := map[string][]byte{}
	chart, err := chartCSV(tx, companyID)
	if err != nil {
		return nil, err
	}
	files["chart-of-accounts.csv"] = chart
	if len(value.ImportedRows) > 0 {
		rows := make([][]string, 0, len(value.ImportedRows))
		for _, imported := range value.ImportedRows {
			debit, credit := "", ""
			if imported.DebitCents > 0 {
				debit = amount(imported.DebitCents)
			}
			if imported.CreditCents > 0 {
				credit = amount(imported.CreditCents)
			}
			rows = append(rows, []string{imported.Code, debit, credit})
		}
		files["opening-trial-balance.csv"] = csvBytes([]string{"account_code", "debit", "credit"}, rows)
		return files, nil
	}
	journal, err := journalCSV(ctx, tx, companyID)
	if err != nil {
		return nil, err
	}
	files["journal-entries.csv"] = journal
	invoices, err := invoiceCSV(ctx, tx, companyID)
	if err != nil {
		return nil, err
	}
	files["invoices.csv"] = invoices
	bills, err := billCSV(ctx, tx, companyID)
	if err != nil {
		return nil, err
	}
	files["bills.csv"] = bills
	receipts, err := receiptCSV(ctx, tx, companyID)
	if err != nil {
		return nil, err
	}
	files["receipts.csv"] = receipts
	return files, nil
}

func chartCSV(tx core.App, companyID string) ([]byte, error) {
	var rows []struct {
		Code    string `db:"code"`
		Name    string `db:"name"`
		Type    string `db:"type"`
		Subtype string `db:"subtype"`
	}
	if err := tx.DB().NewQuery(`SELECT code, name, type, subtype FROM accounts
		WHERE company = {:company} AND deleted_at = '' ORDER BY code, public_id, id`).
		Bind(dbx.Params{"company": companyID}).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{row.Code, row.Name, accountTypeLabel(row.Type), subtypeLabel(row.Subtype)})
	}
	return csvBytes([]string{"Code", "Account", "Type", "Subtype"}, out), nil
}

func accountTypeLabel(value string) string {
	switch value {
	case "asset":
		return "Asset"
	case "liability":
		return "Liability"
	case "equity":
		return "Equity"
	case "income":
		return "Income"
	case "expense":
		return "Expense"
	default:
		return value
	}
}

func subtypeLabel(value string) string {
	replace := strings.NewReplacer("_", " ")
	label := replace.Replace(value)
	if label == "" {
		return label
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

func journalCSV(ctx context.Context, tx core.App, companyID string) ([]byte, error) {
	var rows []struct {
		EntryNo string `db:"entry_no"`
		Date    string `db:"entry_date"`
		Code    string `db:"code"`
		Name    string `db:"name"`
		Debit   int64  `db:"debit_cents"`
		Credit  int64  `db:"credit_cents"`
		Memo    string `db:"memo"`
	}
	if err := tx.DB().NewQuery(`
		SELECT je.entry_no, je.entry_date, a.code, a.name, jl.debit_cents, jl.credit_cents,
		       COALESCE(NULLIF(jl.memo, ''), je.memo, '') AS memo
		FROM journal_lines jl
		JOIN journal_entries je ON je.id = jl.journal_entry
		JOIN accounts a ON a.id = jl.account
		WHERE jl.company = {:company} AND je.is_posted = 1 AND je.voided_at = '' AND jl.is_posted = 1
		ORDER BY je.entry_date, je.entry_no, jl.line_order, jl.public_id
	`).Bind(dbx.Params{"company": companyID}).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		debit, credit := "", ""
		if row.Debit > 0 {
			debit = amount(row.Debit)
		}
		if row.Credit > 0 {
			credit = amount(row.Credit)
		}
		out = append(out, []string{row.EntryNo, row.Date, row.Code, row.Name, debit, credit, row.Memo})
	}
	return csvBytes([]string{"Entry no", "Date", "Account code", "Account", "Debit", "Credit", "Memo"}, out), nil
}

func invoiceCSV(ctx context.Context, tx core.App, companyID string) ([]byte, error) {
	var rows []struct {
		Number  string `db:"invoice_no"`
		Date    string `db:"invoice_date"`
		Contact string `db:"contact_name"`
		Status  string `db:"status"`
		Total   int64  `db:"total_cents"`
	}
	if err := tx.DB().NewQuery(`
		SELECT i.invoice_no, i.invoice_date, COALESCE(c.display_name, '') AS contact_name, i.status, i.total_cents
		FROM invoices i LEFT JOIN contacts c ON c.id = i.contact
		WHERE i.company = {:company} AND i.deleted_at = ''
		ORDER BY i.invoice_date, i.invoice_no
	`).Bind(dbx.Params{"company": companyID}).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{row.Number, row.Date, row.Contact, row.Status, amount(row.Total)})
	}
	return csvBytes([]string{"Invoice no", "Date", "Customer", "Status", "Total"}, out), nil
}

func billCSV(ctx context.Context, tx core.App, companyID string) ([]byte, error) {
	var rows []struct {
		Number  string `db:"bill_no"`
		Date    string `db:"bill_date"`
		Contact string `db:"contact_name"`
		Total   int64  `db:"total_cents"`
	}
	if err := tx.DB().NewQuery(`
		SELECT b.bill_no, b.bill_date, COALESCE(c.display_name, '') AS contact_name, b.total_cents
		FROM bills b LEFT JOIN contacts c ON c.id = b.contact
		WHERE b.company = {:company} AND b.deleted_at = ''
		ORDER BY b.bill_date, b.bill_no
	`).Bind(dbx.Params{"company": companyID}).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{row.Number, row.Date, row.Contact, amount(row.Total)})
	}
	return csvBytes([]string{"Bill no", "Date", "Vendor", "Total"}, out), nil
}

func receiptCSV(ctx context.Context, tx core.App, companyID string) ([]byte, error) {
	var rows []struct {
		Number  string `db:"receipt_no"`
		Date    string `db:"receipt_date"`
		Contact string `db:"contact_name"`
		Amount  int64  `db:"amount_cents"`
	}
	if err := tx.DB().NewQuery(`
		SELECT r.receipt_no, r.receipt_date, COALESCE(c.display_name, '') AS contact_name, r.amount_cents
		FROM customer_receipts r LEFT JOIN contacts c ON c.id = r.contact
		WHERE r.company = {:company} AND r.deleted_at = ''
		ORDER BY r.receipt_date, r.receipt_no
	`).Bind(dbx.Params{"company": companyID}).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{row.Number, row.Date, row.Contact, amount(row.Amount)})
	}
	return csvBytes([]string{"Receipt no", "Date", "Customer", "Amount"}, out), nil
}

func csvBytes(header []string, rows [][]string) []byte {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	_ = writer.Write(header)
	for _, row := range rows {
		_ = writer.Write(row)
	}
	writer.Flush()
	return buffer.Bytes()
}

func amount(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// --- reports ---------------------------------------------------------------

func reportFiles(ctx context.Context, tx core.App, policy *access.Access, tenant *access.AuthorizedTenant, value *scenario) (map[string][]byte, error) {
	company := value.Company
	service := ledger.NewService(tx, policy)
	files := map[string][]byte{}
	for _, point := range value.Checkpoints {
		date := point.AsOf.Format(time.DateOnly)
		trial, err := service.FiscalTrialBalance(ctx, value.Actor, company.Id, date)
		if err != nil {
			return nil, err
		}
		table := reporting.Table{
			Key: "trial_balance", Label: "Trial Balance",
			Columns: []reporting.Column{
				{Key: "code", Label: "Code", Type: reporting.Text},
				{Key: "name", Label: "Account", Type: reporting.Text},
				{Key: "type", Label: "Type", Type: reporting.Text},
				{Key: "debit", Label: "Debit", Type: reporting.Cents},
				{Key: "credit", Label: "Credit", Type: reporting.Cents},
			},
		}
		for _, account := range trial.Accounts {
			table.Rows = append(table.Rows, reporting.Row{Values: map[string]any{
				"code": account.Code, "name": account.Name, "type": accountTypeLabel(account.Type),
				"debit": int64(account.DebitCents), "credit": int64(account.CreditCents),
			}})
		}
		table.Totals = map[string]any{"debit": int64(trial.TotalDebitCents), "credit": int64(trial.TotalCreditCents)}
		params := reporting.Parameters{AsOf: date}
		pdf, err := renderPDF(tenant, "reports.trial-balance", params, []reporting.Table{table})
		if err != nil {
			return nil, err
		}
		files["trial-balance-"+date+".pdf"] = pdf
		csvRows := make([][]string, 0, len(trial.Accounts)+1)
		for _, account := range trial.Accounts {
			csvRows = append(csvRows, []string{account.Code, account.Name, accountTypeLabel(account.Type),
				amount(int64(account.DebitCents)), amount(int64(account.CreditCents))})
		}
		csvRows = append(csvRows, []string{"", "TOTAL", "", amount(int64(trial.TotalDebitCents)), amount(int64(trial.TotalCreditCents))})
		files["trial-balance-"+date+".csv"] = csvBytes([]string{"Code", "Account", "Type", "Debit", "Credit"}, csvRows)

		balanceSheet, err := service.BalanceSheet(ctx, value.Actor, company.Id, date)
		if err != nil {
			return nil, err
		}
		files["balance-sheet-"+date+".csv"] = balanceSheetCSV(balanceSheet)
		start := fiscalYearStart(point.AsOf).Format(time.DateOnly)
		pnl, err := service.ProfitAndLoss(ctx, value.Actor, company.Id, start, date)
		if err != nil {
			return nil, err
		}
		files["income-statement-"+date+".csv"] = incomeStatementCSV(pnl)

		for _, spec := range []struct {
			name    string
			key     string
			builder reporting.Builder
		}{
			{"ar-aging", "reports.ar-aging", reporting.Aging(true)},
			{"ap-aging", "reports.ap-aging", reporting.Aging(false)},
			{"open-invoices", "reports.open-invoices", reporting.OpenDocuments(true)},
			{"open-bills", "reports.open-bills", reporting.OpenDocuments(false)},
		} {
			tables, err := spec.builder(ctx, tx, tenant, reporting.Parameters{AsOf: date})
			if err != nil {
				return nil, err
			}
			pdf, err := renderPDF(tenant, spec.key, reporting.Parameters{AsOf: date}, tables)
			if err != nil {
				return nil, err
			}
			files[spec.name+"-"+date+".pdf"] = pdf
		}
	}

	if len(value.Checkpoints) > 0 {
		start := fiscalYearStart(value.Checkpoints[0].AsOf).Format(time.DateOnly)
		end := value.Checkpoints[len(value.Checkpoints)-1].AsOf.Format(time.DateOnly)
		glCSV, err := generalLedgerRawCSV(ctx, tx, company.Id, start, end)
		if err != nil {
			return nil, err
		}
		files["general-ledger-"+start+"_to_"+end+".csv"] = glCSV
		for _, point := range value.Checkpoints {
			phaseStart := fiscalYearStart(point.AsOf).Format(time.DateOnly)
			phaseEnd := point.AsOf.Format(time.DateOnly)
			tables, err := reporting.GeneralLedger(ctx, tx, tenant, reporting.Parameters{Start: phaseStart, End: phaseEnd})
			if err != nil {
				return nil, err
			}
			pdf, err := renderPDF(tenant, "reports.general-ledger", reporting.Parameters{Start: phaseStart, End: phaseEnd}, tables)
			if err != nil {
				return nil, err
			}
			files["general-ledger-"+phaseStart+"_to_"+phaseEnd+".pdf"] = pdf
		}
	}
	return files, nil
}

func renderPDF(tenant *access.AuthorizedTenant, key string, params reporting.Parameters, tables []reporting.Table) ([]byte, error) {
	var buffer bytes.Buffer
	err := reporting.PrintPDFAt(&buffer, tenant.Company.GetString("name"), reporting.Result{
		Key: key, Parameters: params, Currency: tenant.Company.GetString("currency_code"), Tables: tables,
	}, time.Unix(0, 0).UTC())
	if err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func balanceSheetCSV(report ledger.BalanceSheetReport) []byte {
	rows := [][]string{}
	section := func(label string, lines []ledger.StatementLine, total ledger.Cents) {
		rows = append(rows, []string{label, ""})
		for _, line := range lines {
			rows = append(rows, []string{"  " + line.Code + " " + line.Name, amount(int64(line.BalanceCents))})
		}
		rows = append(rows, []string{"Total " + label, amount(int64(total))})
	}
	equityExCurrent := report.TotalEquityCents - report.CurrentNetIncomeCents
	section("Assets", report.Assets, report.TotalAssetsCents)
	section("Liabilities", report.Liabilities, report.TotalLiabilitiesCents)
	section("Equity", report.Equity, equityExCurrent)
	rows = append(rows, []string{"Net income (current year)", amount(int64(report.CurrentNetIncomeCents))})
	rows = append(rows, []string{"Total liabilities + equity + net income",
		amount(int64(report.TotalLiabilitiesCents + equityExCurrent + report.CurrentNetIncomeCents))})
	return csvBytes([]string{"Line", "Balance"}, rows)
}

func incomeStatementCSV(report ledger.ProfitAndLossReport) []byte {
	rows := [][]string{}
	section := func(label string, lines []ledger.StatementLine, total ledger.Cents) {
		rows = append(rows, []string{label, ""})
		for _, line := range lines {
			rows = append(rows, []string{"  " + line.Code + " " + line.Name, amount(int64(line.BalanceCents))})
		}
		rows = append(rows, []string{"Total " + label, amount(int64(total))})
	}
	section("Income", report.Income, report.TotalIncomeCents)
	section("Expenses", report.Expenses, report.TotalExpensesCents)
	rows = append(rows, []string{"Net income", amount(int64(report.NetIncomeCents))})
	return csvBytes([]string{"Line", "Amount"}, rows)
}

func generalLedgerRawCSV(ctx context.Context, tx core.App, companyID, start, end string) ([]byte, error) {
	var rows []struct {
		EntryNo string `db:"entry_no"`
		Date    string `db:"entry_date"`
		Code    string `db:"code"`
		Name    string `db:"name"`
		Debit   int64  `db:"debit_cents"`
		Credit  int64  `db:"credit_cents"`
		Memo    string `db:"memo"`
	}
	if err := tx.DB().NewQuery(`
		SELECT je.entry_no, je.entry_date, a.code, a.name, jl.debit_cents, jl.credit_cents,
		       COALESCE(NULLIF(jl.memo, ''), je.memo, '') AS memo
		FROM journal_lines jl
		JOIN journal_entries je ON je.id = jl.journal_entry
		JOIN accounts a ON a.id = jl.account
		WHERE jl.company = {:company} AND je.is_posted = 1 AND je.voided_at = '' AND jl.is_posted = 1
		  AND jl.entry_date >= {:start} AND jl.entry_date <= {:end}
		ORDER BY je.entry_date, je.entry_no, jl.line_order, jl.public_id
	`).Bind(dbx.Params{"company": companyID, "start": start, "end": end}).WithContext(ctx).All(&rows); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		debit, credit := "", ""
		if row.Debit > 0 {
			debit = amount(row.Debit)
		}
		if row.Credit > 0 {
			credit = amount(row.Credit)
		}
		out = append(out, []string{row.EntryNo, row.Date, row.Code, row.Name, debit, credit, row.Memo})
	}
	return csvBytes([]string{"Entry no", "Date", "Account code", "Account", "Debit", "Credit", "Memo"}, out), nil
}
