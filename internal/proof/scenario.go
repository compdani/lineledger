package proof

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	TestOne   = "test-1"
	TestTwo   = "test-2"
	TestThree = "test-3"

	defaultPerYear = 500
	yearsStart     = 2023
	yearsEnd       = 2025
)

var validTests = map[string]bool{TestOne: true, TestTwo: true, TestThree: true}

type checkpoint struct {
	Label string
	AsOf  time.Time
}

type importedRow struct {
	Code        string
	DebitCents  int64
	CreditCents int64
}

type tieOut struct {
	Label        string
	AsOf         time.Time
	Accounts     map[string]int64
	Transactions int
}

type scenario struct {
	Key              string
	Title            string
	Company          *core.Record
	CompanyName      string
	Actor            *access.Principal
	Checkpoints      []checkpoint
	ImportedRows     []importedRow
	TieOut           *tieOut
	ExtraSourceFiles map[string][]byte
}

// Build runs one scenario inside a transaction that is always rolled back, so
// a production proof run leaves no proof company behind. The returned scenario
// can only be used before the transaction ends; callers validate and write
// artifacts inside that same transaction.
func build(ctx context.Context, tx core.App, policy *access.Access, key string, perYear int, now time.Time) (*scenario, error) {
	if !validTests[key] {
		return nil, fmt.Errorf("Unknown test '%s'. Use test-1, test-2, or test-3.", key)
	}
	if perYear < 0 || perYear > 5000 {
		return nil, errors.New("--per-year must be between 0 and 5000")
	}
	if perYear == 0 {
		perYear = defaultPerYear
	}
	switch key {
	case TestOne:
		return buildThreeYear(tx, policy, ctx, perYear, now)
	case TestTwo:
		return buildImportedTrialBalance(tx, policy, ctx, now)
	default:
		// Laravel always builds Test 3 at 200 transactions per year; its
		// --per-year option belongs to Test 1 only.
		return buildQuickBooksJournal(tx, policy, ctx, 200, now)
	}
}

func newProofCompany(tx core.App, policy *access.Access, key, name string, now time.Time) (*scenario, *ledger.Service, *companies.Service, error) {
	users, err := tx.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		return nil, nil, nil, err
	}
	user := core.NewRecord(users)
	user.Set("name", "Proof Runner")
	user.Set("email", "proof+"+key+"@lineledger.test")
	user.Set("verified", true)
	user.Set("active", true)
	user.Set("password", "ProofRun!123456")
	if err := tx.Save(user); err != nil {
		return nil, nil, nil, fmt.Errorf("create proof user: %w", err)
	}
	legal, err := tx.FindCachedCollectionByNameOrId(auth.CollectionLegalAcceptances)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, document := range policy.Options().RequiredLegalDocs {
		row := core.NewRecord(legal)
		row.Set("user", user.Id)
		row.Set("document_key", document.Key)
		row.Set("version", document.Version)
		row.Set("accepted_at", now.UTC())
		if err := tx.Save(row); err != nil {
			return nil, nil, nil, fmt.Errorf("record proof legal acceptance: %w", err)
		}
	}
	actor, err := policy.ResolvePrincipal(tx, user)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolve proof principal: %w", err)
	}
	companyService := companies.New(tx, policy)
	created, err := companyService.Create(context.Background(), actor, companies.CreateInput{
		Name: name, Country: "US", Region: "CA", CurrencyCode: "USD",
		FiscalYearStartMonth: intPointer(1), Timezone: "UTC", StartMode: "fresh",
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create proof company: %w", err)
	}
	company, err := tx.FindRecordById(auth.CollectionCompanies, created.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	company.Set("active", true)
	company.Set("currency_code", "USD")
	company.Set("timezone", "UTC")
	company.Set("fiscal_year_start_month", 1)
	company.Set("address_country", "US")
	company.Set("setup_completed_at", now.UTC())
	if err := tx.Save(company); err != nil {
		return nil, nil, nil, err
	}
	if _, err := policy.AuthorizeCompanyByID(tx, actor, company.Id, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	}); err != nil {
		return nil, nil, nil, err
	}
	return &scenario{Key: key, Title: titleFor(key), Company: company, CompanyName: company.GetString("name"), Actor: actor},
		ledger.NewService(tx, policy), companyService, nil
}

func titleFor(key string) string {
	switch key {
	case TestOne:
		return "3-Year Closing Trial Balance"
	case TestTwo:
		return "Imported Opening Trial Balance"
	default:
		return "QuickBooks Journal Import (3-Year Replay)"
	}
}

func intPointer(value int) *int { return &value }

func findAccount(tx core.App, companyID, subtype string) (*core.Record, error) {
	record, err := tx.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && subtype = {:subtype} && deleted_at = ''", dbx.Params{"company": companyID, "subtype": subtype})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("proof chart has no %s account", subtype)
	}
	return record, err
}

func buildThreeYear(tx core.App, policy *access.Access, ctx context.Context, perYear int, now time.Time) (*scenario, error) {
	result, service, _, err := newProofCompany(tx, policy, TestOne, "Proof Test Co.", now)
	if err != nil {
		return nil, err
	}
	company := result.Company
	bank, err := findAccount(tx, company.Id, "bank")
	if err != nil {
		return nil, err
	}
	revenue, err := findAccount(tx, company.Id, "income")
	if err != nil {
		return nil, err
	}
	expense, err := findAccount(tx, company.Id, "expense")
	if err != nil {
		return nil, err
	}
	equity, err := findAccount(tx, company.Id, "equity")
	if err != nil {
		return nil, err
	}
	type contact struct {
		ID int64
	}
	makeContacts := func(prefix string, count int, customer bool) ([]contact, error) {
		out := make([]contact, 0, count)
		for i := 1; i <= count; i++ {
			saved, err := service.SaveContact(ctx, result.Actor, company.Id, ledger.ContactInput{
				DisplayName: fmt.Sprintf("%s %d", prefix, i), IsCustomer: customer, IsVendor: !customer, Active: true,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, contact{ID: saved.ID})
		}
		return out, nil
	}
	customers, err := makeContacts("Customer", 4, true)
	if err != nil {
		return nil, err
	}
	vendors, err := makeContacts("Vendor", 3, false)
	if err != nil {
		return nil, err
	}
	if _, err := service.V1CreateJournalEntry(ctx, result.Actor, company.Id, ledger.V1JournalSaveInput{
		Post: true, EntryNo: "PROOF-CAPITAL", EntryDate: fmt.Sprintf("%d-01-01", yearsStart), Memo: "Opening owner capital",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: bank.GetInt64("public_id"), DebitCents: 10_000_000},
			{AccountID: equity.GetInt64("public_id"), CreditCents: 10_000_000},
		},
	}); err != nil {
		return nil, fmt.Errorf("proof opening capital: %w", err)
	}

	type openDocument struct {
		ID        int64
		ContactID int64
		Date      time.Time
		Total     int64
	}
	var openInvoices, openBills []openDocument

	for year := yearsStart; year <= yearsEnd; year++ {
		yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < perYear; i++ {
			date := yearStart.AddDate(0, 0, (i*7)%360+1)
			kind := i % 10
			switch {
			case kind <= 3:
				amount := int64(50_000 + (i%9)*2_500)
				invoice, err := service.SaveInvoice(ctx, result.Actor, company.Id, ledger.InvoiceInput{
					ContactID: customers[i%len(customers)].ID, InvoiceNo: fmt.Sprintf("INV-%d-%04d", year, i),
					InvoiceDate: date.Format(time.DateOnly), DueDate: date.AddDate(0, 0, 30).Format(time.DateOnly),
					Lines: []ledger.DocumentLineInput{{
						AccountID: revenue.GetInt64("public_id"), Description: "Services rendered", Quantity: "1", UnitPriceCents: ledger.Cents(amount),
					}},
				})
				if err != nil {
					return nil, fmt.Errorf("proof invoice %d/%d: %w", year, i, err)
				}
				posted, err := service.PostInvoice(ctx, result.Actor, company.Id, invoice.ID)
				if err != nil {
					return nil, fmt.Errorf("proof post invoice %d/%d: %w", year, i, err)
				}
				openInvoices = append(openInvoices, openDocument{ID: posted.ID, ContactID: posted.ContactID, Date: date, Total: int64(posted.TotalCents)})
			case kind <= 5:
				amount := int64(20_000 + (i%7)*1_500)
				bill, err := service.SaveBill(ctx, result.Actor, company.Id, ledger.BillInput{
					ContactID: vendors[i%len(vendors)].ID, BillType: "vendor", BillNo: fmt.Sprintf("BILL-%d-%04d", year, i),
					BillDate: date.Format(time.DateOnly), DueDate: date.AddDate(0, 0, 30).Format(time.DateOnly),
					Lines: []ledger.DocumentLineInput{{
						AccountID: expense.GetInt64("public_id"), Description: "Operating supplies", Quantity: "1", UnitPriceCents: ledger.Cents(amount),
					}},
				})
				if err != nil {
					return nil, fmt.Errorf("proof bill %d/%d: %w", year, i, err)
				}
				posted, err := service.PostBill(ctx, result.Actor, company.Id, bill.ID)
				if err != nil {
					return nil, fmt.Errorf("proof post bill %d/%d: %w", year, i, err)
				}
				openBills = append(openBills, openDocument{ID: posted.ID, ContactID: posted.ContactID, Date: date, Total: int64(posted.TotalCents)})
			case kind <= 7 && len(openInvoices) > 0:
				open := openInvoices[0]
				openInvoices = openInvoices[1:]
				payDate := date
				if payDate.Before(open.Date) {
					payDate = open.Date.AddDate(0, 0, 10)
				}
				receipt, err := service.SaveCustomerReceipt(ctx, result.Actor, company.Id, ledger.CustomerReceiptInput{
					ContactID: open.ContactID, ReceiptNo: fmt.Sprintf("RCPT-%d-%04d", year, i),
					ReceiptDate: payDate.Format(time.DateOnly), DepositToAccountID: bank.GetInt64("public_id"),
					AmountCents:  ledger.Cents(open.Total),
					Applications: []ledger.ReceiptApplicationInput{{InvoiceID: open.ID, AmountCents: ledger.Cents(open.Total)}},
				})
				if err != nil {
					return nil, fmt.Errorf("proof receipt %d/%d: %w", year, i, err)
				}
				if _, err := service.PostCustomerReceipt(ctx, result.Actor, company.Id, receipt.ID); err != nil {
					return nil, fmt.Errorf("proof post receipt %d/%d: %w", year, i, err)
				}
			case kind == 8 && len(openBills) > 0:
				open := openBills[0]
				openBills = openBills[1:]
				payDate := date
				if payDate.Before(open.Date) {
					payDate = open.Date.AddDate(0, 0, 10)
				}
				payment, err := service.SaveBillPayment(ctx, result.Actor, company.Id, ledger.BillPaymentInput{
					ContactID: open.ContactID, PaymentType: "vendor", PaymentNo: fmt.Sprintf("PAY-%d-%04d", year, i),
					PaymentDate: payDate.Format(time.DateOnly), PaidFromAccountID: bank.GetInt64("public_id"),
					AmountCents:  ledger.Cents(open.Total),
					Applications: []ledger.BillPaymentApplicationInput{{BillID: open.ID, AmountCents: ledger.Cents(open.Total)}},
				})
				if err != nil {
					return nil, fmt.Errorf("proof payment %d/%d: %w", year, i, err)
				}
				if _, err := service.PostBillPayment(ctx, result.Actor, company.Id, payment.ID); err != nil {
					return nil, fmt.Errorf("proof post payment %d/%d: %w", year, i, err)
				}
			default:
				if _, err := service.V1CreateJournalEntry(ctx, result.Actor, company.Id, ledger.V1JournalSaveInput{
					Post: true, EntryNo: fmt.Sprintf("JE-%d-%04d", year, i), EntryDate: date.Format(time.DateOnly), Memo: "Monthly depreciation",
					Lines: []ledger.V1JournalLineInput{
						{AccountID: expense.GetInt64("public_id"), DebitCents: 7_500},
						{AccountID: bank.GetInt64("public_id"), CreditCents: 7_500},
					},
				}); err != nil {
					return nil, fmt.Errorf("proof journal %d/%d: %w", year, i, err)
				}
			}
		}
	}
	for year := yearsStart; year <= yearsEnd; year++ {
		result.Checkpoints = append(result.Checkpoints, checkpoint{
			Label: fmt.Sprintf("Fiscal year ending %d-12-31", year),
			AsOf:  time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC),
		})
	}
	return result, nil
}

func buildImportedTrialBalance(tx core.App, policy *access.Access, ctx context.Context, now time.Time) (*scenario, error) {
	result, service, _, err := newProofCompany(tx, policy, TestTwo, "Proof Import Co.", now)
	if err != nil {
		return nil, err
	}
	company := result.Company
	bank, err := findAccount(tx, company.Id, "bank")
	if err != nil {
		return nil, err
	}
	revenue, err := findAccount(tx, company.Id, "income")
	if err != nil {
		return nil, err
	}
	expense, err := findAccount(tx, company.Id, "expense")
	if err != nil {
		return nil, err
	}
	conversion := time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC)
	rows := []ledger.QuickBooksTrialBalanceRow{
		{Row: 1, AccountCode: bank.GetString("code"), DebitCents: 5_000_000},
		{Row: 2, AccountCode: revenue.GetString("code"), CreditCents: 3_000_000},
		{Row: 3, AccountCode: expense.GetString("code"), DebitCents: 1_200_000},
	}
	imported, err := service.CommitQuickBooksTrialBalance(ctx, result.Actor, company.Id, conversion.Format(time.DateOnly), rows)
	if err != nil {
		return nil, fmt.Errorf("proof opening trial balance import: %w", err)
	}
	if !imported.OK() {
		return nil, fmt.Errorf("proof opening trial balance import diagnostics: %+v", imported.Errors)
	}
	result.Checkpoints = []checkpoint{{
		Label: fmt.Sprintf("Conversion date %s", conversion.Format(time.DateOnly)),
		AsOf:  conversion,
	}}
	result.ImportedRows = []importedRow{
		{Code: bank.GetString("code"), DebitCents: 5_000_000},
		{Code: revenue.GetString("code"), CreditCents: 3_000_000},
		{Code: expense.GetString("code"), DebitCents: 1_200_000},
	}
	return result, nil
}

type qbAccount struct {
	Name    string
	Subtype quickbooks.Subtype
}

var qbAccounts = map[string]qbAccount{
	"102": {"Bank of Montreal", quickbooks.SubtypeBank},
	"200": {"Customer Receivables", quickbooks.SubtypeAccountsReceivable},
	"516": {"GST Collected", quickbooks.SubtypeOtherLiability},
	"680": {"Opening Bal Equity", quickbooks.SubtypeEquity},
	"703": {"Funeral Services Revenue", quickbooks.SubtypeIncome},
	"869": {"Salary - Funeral Operations", quickbooks.SubtypeExpense},
	"841": {"Repairs & Maintenance", quickbooks.SubtypeExpense},
}

func qbLabel(code string) string {
	account := qbAccounts[code]
	return code + " · " + account.Name
}

func buildQuickBooksJournal(tx core.App, policy *access.Access, ctx context.Context, perYear int, now time.Time) (*scenario, error) {
	result, service, _, err := newProofCompany(tx, policy, TestThree, "Proof QuickBooks Co.", now)
	if err != nil {
		return nil, err
	}
	company := result.Company
	expected := map[string]int64{}
	transactions := 0
	var all []quickbooks.JournalTransaction
	add := func(key, kind, date, num, name string, lines []quickbooks.JournalLine) {
		all = append(all, quickbooks.JournalTransaction{
			Key: key, Type: kind, Date: date, Num: num, Name: name, Lines: lines,
		})
		for _, line := range lines {
			code := strings.SplitN(line.Account, " ", 2)[0]
			expected[code] += line.DebitCents - line.CreditCents
		}
		transactions++
	}
	for year := yearsStart; year <= yearsEnd; year++ {
		if year == yearsStart {
			add(fmt.Sprintf("%d000000", year), "Deposit", fmt.Sprintf("%d-01-01", year), "", "Opening balance", []quickbooks.JournalLine{
				{Account: qbLabel("102"), DebitCents: 5_000_000},
				{Account: qbLabel("680"), CreditCents: 5_000_000},
			})
		}
		for i := 0; i < perYear; i++ {
			transNo := fmt.Sprintf("%d%06d", year, i+1)
			date := fmt.Sprintf("%04d-%02d-%02d", year, (i%12)+1, (i%27)+2)
			switch i % 5 {
			case 0, 1:
				revenue := int64(50_000 + (i%9)*2_500)
				gst := (revenue*5 + 50) / 100
				add(transNo, "Invoice", date, "INV-"+transNo, "Funeral Client", []quickbooks.JournalLine{
					{Account: qbLabel("200"), DebitCents: revenue + gst},
					{Account: qbLabel("703"), CreditCents: revenue},
					{Account: qbLabel("516"), CreditCents: gst},
				})
			case 2:
				amount := int64(50_000 + (i%7)*2_000)
				add(transNo, "Payment", date, "", "Funeral Client", []quickbooks.JournalLine{
					{Account: qbLabel("102"), DebitCents: amount},
					{Account: qbLabel("200"), CreditCents: amount},
				})
			case 3:
				amount := int64(60_000 + (i%6)*3_000)
				add(transNo, "Cheque", date, "CHQ-"+transNo, "Receiver General", []quickbooks.JournalLine{
					{Account: qbLabel("102"), CreditCents: amount},
					{Account: qbLabel("869"), DebitCents: amount},
				})
			default:
				amount := int64(15_000 + (i%5)*1_000)
				add(transNo, "Cheque", date, "CHQ-"+transNo, "Mike Muise Landscaping", []quickbooks.JournalLine{
					{Account: qbLabel("102"), CreditCents: amount},
					{Account: qbLabel("841"), DebitCents: amount},
				})
			}
		}
	}
	typeHints := quickbooks.TypeHints{ByCode: map[string]quickbooks.Subtype{}, ByName: map[string]quickbooks.Subtype{}}
	for code, account := range qbAccounts {
		typeHints.ByCode[strings.ToLower(code)] = account.Subtype
		typeHints.ByName[strings.ToLower(account.Name)] = account.Subtype
	}
	stream := &ledger.QuickBooksTransactionSliceStream{Items: all}
	source := func() (ledger.QuickBooksTransactionStream, error) { return stream, nil }
	replay, err := service.CommitQuickBooksReplay(ctx, result.Actor, company.Id, []ledger.QuickBooksReplaySource{source}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true, TypeHints: typeHints,
	})
	if err != nil {
		return nil, fmt.Errorf("proof QuickBooks replay: %w", err)
	}
	if !replay.OK() {
		return nil, fmt.Errorf("proof QuickBooks replay diagnostics: %+v", replay.Errors)
	}
	for year := yearsStart; year <= yearsEnd; year++ {
		result.Checkpoints = append(result.Checkpoints, checkpoint{
			Label: fmt.Sprintf("Fiscal year ending %d-12-31", year),
			AsOf:  time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC),
		})
	}
	result.TieOut = &tieOut{
		Label: "QuickBooks source tie-out (as of 2025-12-31)",
		AsOf:  time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), Accounts: expected, Transactions: transactions,
	}
	result.ExtraSourceFiles = buildQuickBooksSources(all)
	return result, nil
}

func buildQuickBooksSources(transactions []quickbooks.JournalTransaction) map[string][]byte {
	sources := map[string][]byte{}
	perYear := map[int][][]string{}
	for _, transaction := range transactions {
		year, _ := time.Parse(time.DateOnly, transaction.Date)
		rows := [][]string{}
		for index, line := range transaction.Lines {
			row := make([]string, 9)
			if index == 0 {
				row[0] = transaction.Key
				row[1] = transaction.Type
				row[2] = transaction.Date
				row[3] = transaction.Num
			}
			row[4] = transaction.Name
			row[6] = line.Account
			if line.DebitCents > 0 {
				row[7] = amount(line.DebitCents)
			}
			if line.CreditCents > 0 {
				row[8] = amount(line.CreditCents)
			}
			rows = append(rows, row)
		}
		perYear[year.Year()] = append(perYear[year.Year()], rows...)
	}
	header := []string{"Trans #", "Type", "Date", "Num", "Name", "Memo", "Account", "Debit", "Credit"}
	years := make([]int, 0, len(perYear))
	for year := range perYear {
		years = append(years, year)
	}
	sort.Ints(years)
	for _, year := range years {
		sources[fmt.Sprintf("quickbooks-journal-%d.csv", year)] = csvBytes(header, perYear[year])
	}
	chartRows := [][]string{}
	codes := make([]string, 0, len(qbAccounts))
	for code := range qbAccounts {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		account := qbAccounts[code]
		chartRows = append(chartRows, []string{"", "Active", account.Name, string(account.Subtype), "", account.Name, code, "<Unassigned>"})
	}
	sources["quickbooks-chart-of-accounts.csv"] = csvBytes(
		[]string{"", "Active Status", "Account", "Type", "Balance Total", "Description", "Accnt. #", "Tax Line"}, chartRows)
	return sources
}

// --- validation ------------------------------------------------------------

type check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type checkpointResult struct {
	Label  string           `json:"label"`
	AsOf   string           `json:"as_of"`
	Checks []check          `json:"checks"`
	Totals map[string]int64 `json:"totals"`
}

type auditResult struct {
	Passed bool   `json:"passed"`
	Rows   int64  `json:"rows"`
	Detail string `json:"detail"`
}

type validation struct {
	Key         string             `json:"key"`
	Title       string             `json:"title"`
	Company     map[string]any     `json:"company"`
	Passed      bool               `json:"passed"`
	Audit       auditResult        `json:"audit"`
	Checkpoints []checkpointResult `json:"checkpoints"`
}

func validate(ctx context.Context, tx core.App, policy *access.Access, value *scenario) (validation, error) {
	service := ledger.NewService(tx, policy)
	out := validation{
		Key: value.Key, Title: value.Title,
		Company: map[string]any{"id": value.Company.Id, "name": value.CompanyName},
	}
	passed := true
	for _, point := range value.Checkpoints {
		trial, err := service.FiscalTrialBalance(ctx, value.Actor, value.Company.Id, point.AsOf.Format(time.DateOnly))
		if err != nil {
			return validation{}, err
		}
		byType, err := typeBalances(tx, value.Company.Id, point.AsOf)
		if err != nil {
			return validation{}, err
		}
		pnl, err := service.ProfitAndLoss(ctx, value.Actor, value.Company.Id,
			fiscalYearStart(point.AsOf).Format(time.DateOnly), point.AsOf.Format(time.DateOnly))
		if err != nil {
			return validation{}, err
		}
		balanceSheet, err := service.BalanceSheet(ctx, value.Actor, value.Company.Id, point.AsOf.Format(time.DateOnly))
		if err != nil {
			return validation{}, err
		}
		netIncome := byType["income"] - byType["expense"]
		checks := []check{
			{
				Name: "Trial balance is balanced (debits = credits)", Passed: trial.TotalDebitCents == trial.TotalCreditCents,
				Detail: "Debits " + money2(int64(trial.TotalDebitCents)) + " = Credits " + money2(int64(trial.TotalCreditCents)),
			},
			{
				Name:   "Balance sheet balances (Assets = Liabilities + Equity + Net income)",
				Passed: balanceSheet.TotalAssetsCents == balanceSheet.TotalLiabilitiesCents+balanceSheet.TotalEquityCents,
				Detail: money2(int64(balanceSheet.TotalAssetsCents)) + " = " + money2(int64(balanceSheet.TotalLiabilitiesCents)) + " + " +
					money2(int64(balanceSheet.TotalEquityCents-balanceSheet.CurrentNetIncomeCents)) + " + " + money2(int64(balanceSheet.CurrentNetIncomeCents)),
			},
			{
				Name:   "Income statement net income ties to the trial balance",
				Passed: netIncome == int64(pnl.NetIncomeCents),
				Detail: "Trial balance net income " + money2(netIncome) + " = income statement net income " + money2(int64(pnl.NetIncomeCents)),
			},
		}
		for _, imported := range value.ImportedRows {
			account, err := tx.FindFirstRecordByFilter(ledger.CollectionAccounts,
				"company = {:company} && code = {:code} && deleted_at = ''",
				dbx.Params{"company": value.Company.Id, "code": imported.Code})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return validation{}, err
			}
			var expected, actual int64
			if account != nil {
				var debit, credit int64
				if err := tx.DB().NewQuery(`SELECT COALESCE(SUM(debit_cents), 0) FROM journal_lines
					WHERE company = {:company} AND account = {:account} AND is_posted = 1 AND entry_date <= {:as_of}`).
					Bind(dbx.Params{"company": value.Company.Id, "account": account.Id, "as_of": point.AsOf.Format(time.DateOnly)}).Row(&debit); err != nil {
					return validation{}, err
				}
				if err := tx.DB().NewQuery(`SELECT COALESCE(SUM(credit_cents), 0) FROM journal_lines
					WHERE company = {:company} AND account = {:account} AND is_posted = 1 AND entry_date <= {:as_of}`).
					Bind(dbx.Params{"company": value.Company.Id, "account": account.Id, "as_of": point.AsOf.Format(time.DateOnly)}).Row(&credit); err != nil {
					return validation{}, err
				}
				if account.GetString("normal_balance") == "debit" {
					expected = imported.DebitCents - imported.CreditCents
					actual = debit - credit
				} else {
					expected = imported.CreditCents - imported.DebitCents
					actual = credit - debit
				}
			}
			checks = append(checks, check{
				Name:   fmt.Sprintf("Imported balance for account %s matches the ledger", imported.Code),
				Passed: account != nil && expected == actual,
				Detail: "Imported " + money2(expected) + " = ledger " + money2(actual),
			})
		}
		for _, item := range checks {
			if !item.Passed {
				passed = false
			}
		}
		out.Checkpoints = append(out.Checkpoints, checkpointResult{
			Label: point.Label, AsOf: point.AsOf.Format(time.DateOnly), Checks: checks,
			Totals: map[string]int64{
				"debit": int64(trial.TotalDebitCents), "credit": int64(trial.TotalCreditCents),
				"assets": int64(byType["asset"]), "liabilities": int64(byType["liability"]),
				"equity": int64(byType["equity"]), "income": byType["income"], "expense": byType["expense"],
				"net_income": netIncome,
			},
		})
	}
	if value.TieOut != nil {
		out.Checkpoints = append(out.Checkpoints, validateTieOut(tx, value))
		for _, item := range out.Checkpoints[len(out.Checkpoints)-1].Checks {
			if !item.Passed {
				passed = false
			}
		}
	}
	var auditRows int64
	if err := tx.DB().NewQuery("SELECT COUNT(*) FROM ll_audit_rows WHERE company = {:company}").
		Bind(dbx.Params{"company": value.Company.Id}).Row(&auditRows); err != nil {
		return validation{}, err
	}
	auditReport, err := audit.VerifySnapshot(tx, value.Company.Id, nil)
	if err != nil {
		return validation{}, err
	}
	out.Audit = auditResult{
		Passed: auditReport.OK, Rows: auditRows,
		Detail: "Hash chain intact across " + fmt.Sprint(auditRows) + " immutable audit rows",
	}
	if !auditReport.OK {
		out.Audit.Detail = "Audit chain verification FAILED"
		passed = false
	}
	out.Passed = passed
	return out, nil
}

func typeBalances(tx core.App, companyID string, asOf time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	start := fiscalYearStart(asOf).Format(time.DateOnly)
	var rows []struct {
		Type  string `db:"type"`
		Total int64  `db:"total"`
	}
	if err := tx.DB().NewQuery(`
		SELECT accounts.type AS type,
		       COALESCE(SUM(CASE WHEN accounts.normal_balance = 'debit'
		           THEN journal_lines.debit_cents - journal_lines.credit_cents
		           ELSE journal_lines.credit_cents - journal_lines.debit_cents END), 0) AS total
		FROM journal_lines
		JOIN journal_entries ON journal_entries.id = journal_lines.journal_entry
		JOIN accounts ON accounts.id = journal_lines.account
		WHERE journal_lines.company = {:company} AND journal_lines.is_posted = 1
		  AND journal_entries.is_posted = 1 AND journal_entries.voided_at = ''
		  AND (
		    (accounts.type IN ('income', 'expense') AND journal_lines.entry_date >= {:start} AND journal_lines.entry_date <= {:as_of})
		    OR (accounts.type IN ('asset', 'liability', 'equity') AND journal_lines.entry_date <= {:as_of})
		  )
		GROUP BY accounts.type
	`).Bind(dbx.Params{"company": companyID, "start": start, "as_of": asOf.Format(time.DateOnly)}).All(&rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.Type] = row.Total
	}
	return out, nil
}

func validateTieOut(tx core.App, value *scenario) checkpointResult {
	result := checkpointResult{Label: value.TieOut.Label, AsOf: value.TieOut.AsOf.Format(time.DateOnly), Totals: map[string]int64{}}
	codes := make([]string, 0, len(value.TieOut.Accounts))
	for code := range value.TieOut.Accounts {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		expected := value.TieOut.Accounts[code]
		var actual int64
		var accountID string
		_ = tx.DB().NewQuery("SELECT id FROM accounts WHERE company = {:company} AND code = {:code} LIMIT 1").
			Bind(dbx.Params{"company": value.Company.Id, "code": code}).Row(&accountID)
		if accountID != "" {
			var debit, credit int64
			_ = tx.DB().NewQuery(`SELECT COALESCE(SUM(debit_cents), 0) FROM journal_lines
				WHERE account = {:account} AND is_posted = 1 AND entry_date <= {:as_of}`).
				Bind(dbx.Params{"account": accountID, "as_of": value.TieOut.AsOf.Format(time.DateOnly)}).Row(&debit)
			_ = tx.DB().NewQuery(`SELECT COALESCE(SUM(credit_cents), 0) FROM journal_lines
				WHERE account = {:account} AND is_posted = 1 AND entry_date <= {:as_of}`).
				Bind(dbx.Params{"account": accountID, "as_of": value.TieOut.AsOf.Format(time.DateOnly)}).Row(&credit)
			actual = debit - credit
		}
		result.Checks = append(result.Checks, check{
			Name:   fmt.Sprintf("Account %s ties to the QuickBooks source", code),
			Passed: accountID != "" && actual == expected,
			Detail: "Source net " + money2(expected) + " = ledger net " + money2(actual),
		})
	}
	var posted int64
	_ = tx.DB().NewQuery("SELECT COUNT(*) FROM journal_entries WHERE company = {:company} AND source_kind = 'qbd_import'").
		Bind(dbx.Params{"company": value.Company.Id}).Row(&posted)
	result.Checks = append(result.Checks, check{
		Name: "Every QuickBooks transaction was replayed", Passed: posted == int64(value.TieOut.Transactions),
		Detail: fmt.Sprintf("%d of %d transactions posted to the ledger", posted, value.TieOut.Transactions),
	})
	return result
}

func fiscalYearStart(asOf time.Time) time.Time {
	return time.Date(asOf.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
}

func money2(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
