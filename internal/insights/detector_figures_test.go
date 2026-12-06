package insights

import (
	"fmt"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Every detector's facts are compared with the Laravel query it ports. The
// numbers below are hand-computed from the Laravel source (open-document
// balance arithmetic, date windows, thresholds), so a changed sign, voided row,
// window or rounding rule fails this test instead of silently changing copy.

type figureFixture struct {
	t     *testing.T
	app   core.App
	seq   int
	today time.Time
}

func newFigureFixture(t *testing.T, today time.Time) *figureFixture {
	t.Helper()
	return &figureFixture{t: t, app: testApp(t), today: today}
}

func (f *figureFixture) exec(query string, params dbx.Params) {
	f.t.Helper()
	if _, err := f.app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		f.t.Fatalf("exec %q: %v", query, err)
	}
}

func (f *figureFixture) nextID() string {
	f.seq++
	return fmt.Sprintf("%015d", f.seq)
}

func (f *figureFixture) company(slug string, extra map[string]any) *core.Record {
	f.t.Helper()
	record := testCompany(f.t, f.app, slug, nil)
	for key, value := range extra {
		record.Set(key, value)
	}
	if err := f.app.Save(record); err != nil {
		f.t.Fatal(err)
	}
	return record
}

func (f *figureFixture) account(company *core.Record, publicID int64, code, kind, subtype, normal string, balance int64) string {
	f.t.Helper()
	id := f.nextID()
	f.exec(`INSERT INTO accounts (id, public_id, company, code, name, type, subtype, normal_balance, is_active, balance_cents, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:code}, {:name}, {:type}, {:subtype}, {:normal}, 1, {:balance}, {:now}, {:now})`,
		dbx.Params{"id": id, "public": publicID, "company": company.Id, "code": code, "name": code,
			"type": kind, "subtype": subtype, "normal": normal, "balance": balance, "now": f.now()})
	return id
}

func (f *figureFixture) now() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05.000Z")
}

func (f *figureFixture) entry(company *core.Record, no, date string) string {
	f.t.Helper()
	entryID := f.nextID()
	f.exec(`INSERT INTO journal_entries (id, public_id, company, entry_no, entry_date, memo, is_posted, revision, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:no}, {:date}, '', 1, 1, {:now}, {:now})`,
		dbx.Params{"id": entryID, "public": f.seq + 1000, "company": company.Id, "no": no, "date": date, "now": f.now()})
	return entryID
}

func (f *figureFixture) line(company *core.Record, entryID, accountID, date string, debit, credit int64) {
	f.t.Helper()
	f.lineWithAgency(company, entryID, accountID, date, debit, credit, "")
}

func (f *figureFixture) lineWithAgency(company *core.Record, entryID, accountID, date string, debit, credit int64, agency string) {
	f.t.Helper()
	f.exec(`INSERT INTO journal_lines (id, public_id, company, journal_entry, account, entry_date, debit_cents, credit_cents, tax_agency, is_posted, line_order, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:entry}, {:account}, {:date}, {:debit}, {:credit}, {:agency}, 1, 0, {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "public": f.seq + 2000, "company": company.Id, "entry": entryID,
			"account": accountID, "date": date, "debit": debit, "credit": credit, "agency": agency, "now": f.now()})
}

func (f *figureFixture) balancedEntry(company *core.Record, no, date, debitAccount, creditAccount string, cents int64) {
	f.t.Helper()
	entryID := f.entry(company, no, date)
	f.line(company, entryID, debitAccount, date, cents, 0)
	f.line(company, entryID, creditAccount, date, 0, cents)
}

func (f *figureFixture) invoice(company *core.Record, no, date, due, status string, total, paid, reconciled int64, extra dbx.Params) {
	f.t.Helper()
	params := dbx.Params{"id": f.nextID(), "public": f.seq + 3000, "company": company.Id, "no": no,
		"date": date, "due": due, "status": status, "total": total, "paid": paid, "reconciled": reconciled,
		"now": f.now(), "contact": "", "member": ""}
	for key, value := range extra {
		params[key] = value
	}
	f.exec(`INSERT INTO invoices (id, public_id, company, contact, member, invoice_no, invoice_date, due_date, status,
		subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:contact}, {:member}, {:no}, {:date}, {:due}, {:status}, {:total}, 0, {:total}, {:paid}, {:reconciled}, '', {:now}, {:now})`, params)
}

func (f *figureFixture) bill(company *core.Record, no, billDate, due, status, billType string, total, paid, reconciled int64, extra dbx.Params) {
	f.t.Helper()
	params := dbx.Params{"id": f.nextID(), "public": f.seq + 4000, "company": company.Id, "no": no,
		"date": billDate, "due": due, "status": status, "type": billType, "total": total, "paid": paid,
		"reconciled": reconciled, "now": f.now(), "contact": "", "currency": "", "rate": ""}
	for key, value := range extra {
		params[key] = value
	}
	f.exec(`INSERT INTO bills (id, public_id, company, contact, bill_type, bill_no, bill_date, due_date, status,
		subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, currency_code, fx_rate, deleted_at, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:contact}, {:type}, {:no}, {:date}, {:due}, {:status}, {:total}, 0, {:total}, {:paid}, {:reconciled}, {:currency}, {:rate}, '', {:now}, {:now})`, params)
}

func requireFact(t *testing.T, candidate Candidate, key string, want any) {
	t.Helper()
	got, ok := candidate.Facts[key]
	if !ok {
		t.Fatalf("fact %q missing from %v", key, candidate.Facts)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("fact %s = %v (%T), want %v (%T)", key, got, got, want, want)
	}
}

func detectOne(t *testing.T, app core.App, company *core.Record, detector detector, today time.Time) Candidate {
	t.Helper()
	found, err := detector.Detect(app, company, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("%s returned %d candidates, want 1", detector.Key(), len(found))
	}
	return found[0]
}

func TestOverdueReceivablesFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("overdue-figures", map[string]any{"features_membership": true})
	// 100 days overdue: balance 35,000 and the whole balance is 90+.
	f.invoice(company, "INV-1", "2026-07-01", "2026-08-21", "posted", 50_000, 10_000, 5_000, dbx.Params{"member": "member-1"})
	// 10 days overdue: balance 30,000, not 90+.
	f.invoice(company, "INV-2", "2026-10-01", "2026-11-19", "partial", 30_000, 0, 0, dbx.Params{"member": "member-2"})
	// Void and draft rows must not count.
	f.invoice(company, "INV-3", "2026-08-01", "2026-08-21", "void", 99_000, 0, 0, nil)
	f.invoice(company, "INV-4", "2026-08-01", "2026-08-21", "draft", 99_000, 0, 0, nil)
	// Paid in full does not count.
	f.invoice(company, "INV-5", "2026-08-01", "2026-08-21", "paid", 99_000, 99_000, 0, nil)
	candidate := detectOne(t, f.app, company, overdueReceivables{}, today)

	requireFact(t, candidate, "invoice_count", int64(2))
	requireFact(t, candidate, "overdue_cents", int64(65_000))
	requireFact(t, candidate, "over90_cents", int64(35_000))
	requireFact(t, candidate, "total_ar_cents", int64(65_000))
	requireFact(t, candidate, "oldest_days_overdue", 100)
	requireFact(t, candidate, "overdue_display", "$650")
	if candidate.Score != 90 {
		t.Fatalf("score = %d, want 90", candidate.Score)
	}
	if candidate.Body != "The oldest is 100 days past due. Most are member dues — a gentle reminder usually does it." {
		t.Fatalf("body = %q", candidate.Body)
	}
}

func TestOverdueReceivablesTotalIncludesGLReconcilingRows(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("overdue-reconcile", nil)
	contactID := f.nextID()
	f.exec(`INSERT INTO contacts (id, public_id, company, display_name, is_customer, is_vendor, is_active, deleted_at, created, updated)
		VALUES ({:id}, 7, {:company}, 'Reconciled Customer', 1, 0, 1, '', {:now}, {:now})`,
		dbx.Params{"id": contactID, "company": company.Id, "now": f.now()})
	ar := f.account(company, 100, "1100", "asset", "accounts_receivable", "debit", 0)
	income := f.account(company, 200, "4000", "income", "income", "credit", 0)

	// The open document says 65,000; the contact's GL control balance is 70,000.
	// The aging summary folds the 5,000 reconciling amount into Current, so
	// Laravel's total_ar_cents is 70,000, not the invoice sum.
	f.invoice(company, "INV-REC", "2026-07-01", "2026-11-19", "posted", 65_000, 0, 0, dbx.Params{"contact": contactID})
	// A document with no contact shares the zero bucket with the unattributed
	// catch-all only if the catch-all is not given its own key.
	f.invoice(company, "INV-NO-CONTACT", "2026-07-01", "2026-11-19", "posted", 20_000, 0, 0, nil)
	entryID := f.entry(company, "JE-REC", "2026-07-01")
	f.exec(`INSERT INTO journal_lines (id, public_id, company, journal_entry, account, contact, entry_date, debit_cents, credit_cents, is_posted, line_order, created, updated)
		VALUES ({:id}, 9001, {:company}, {:entry}, {:account}, {:contact}, '2026-07-01', 70000, 0, 1, 0, {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "company": company.Id, "entry": entryID, "account": ar, "contact": contactID, "now": f.now()})
	f.exec(`INSERT INTO journal_lines (id, public_id, company, journal_entry, account, entry_date, debit_cents, credit_cents, is_posted, line_order, created, updated)
		VALUES ({:id}, 9002, {:company}, {:entry}, {:account}, '2026-07-01', 0, 70000, 1, 1, {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "company": company.Id, "entry": entryID, "account": income, "now": f.now()})

	candidate := detectOne(t, f.app, company, overdueReceivables{}, today)
	requireFact(t, candidate, "invoice_count", int64(2))
	requireFact(t, candidate, "overdue_cents", int64(85_000))
	requireFact(t, candidate, "over90_cents", int64(0))
	requireFact(t, candidate, "total_ar_cents", int64(90_000))
	requireFact(t, candidate, "total_ar_display", "$900")
}

func TestBillsDueSoonFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("bills-figures", nil)
	f.bill(company, "BILL-1", "2026-11-01", "2026-12-01", "posted", "vendor", 100_000, 0, 0, nil)
	// A foreign bill converts at its locked rate: 40,000 * 1.25 = 50,000.
	f.bill(company, "BILL-2", "2026-11-20", "2026-12-05", "partial", "vendor", 40_000, 0, 0,
		dbx.Params{"currency": "EUR", "rate": "1.25"})
	// Outside the window / settled / customer credit / deleted.
	f.bill(company, "BILL-3", "2026-11-01", "2026-12-20", "posted", "vendor", 900_000, 0, 0, nil)
	f.bill(company, "BILL-4", "2026-11-01", "2026-12-01", "posted", "vendor", 900_000, 900_000, 0, nil)
	f.bill(company, "BILL-5", "2026-11-01", "2026-12-01", "posted", "customer", 900_000, 0, 0, nil)
	candidate := detectOne(t, f.app, company, billsDueSoon{}, today)

	requireFact(t, candidate, "bill_count", 2)
	requireFact(t, candidate, "total_cents", int64(150_000))
	requireFact(t, candidate, "soonest_due_date", "2026-12-01")
	requireFact(t, candidate, "latest_due_date", "2026-12-05")
	if candidate.Score != 80 {
		t.Fatalf("score = %d, want 80", candidate.Score)
	}
	if candidate.Body != "They're due between December 1 and December 5. Lining up payments now avoids late fees." {
		t.Fatalf("body = %q", candidate.Body)
	}
}

func TestUnmatchedBankLinesFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("bank-lines-figures", nil)
	account := f.account(company, 1000, "1020", "asset", "bank", "debit", 0)
	for i := 0; i < 12; i++ {
		status := "unmatched"
		if i < 3 {
			status = "suggested"
		}
		f.exec(`INSERT INTO bank_statement_lines (id, public_id, company, account, line_order, txn_date, amount_cents, description,
			fingerprint, match_status, created, updated)
			VALUES ({:id}, {:public}, {:company}, {:account}, 0, {:date}, 1000, '', {:fingerprint}, {:status}, {:now}, {:now})`,
			dbx.Params{"id": f.nextID(), "public": f.seq + 5000, "company": company.Id, "account": account,
				"date": fmt.Sprintf("2026-10-%02d", 10+i), "fingerprint": fmt.Sprintf("fp-%d", i),
				"status": status, "now": f.now()})
	}
	f.exec(`INSERT INTO bank_statement_lines (id, public_id, company, account, line_order, txn_date, amount_cents, description,
		fingerprint, match_status, created, updated)
		VALUES ({:id}, {:public}, {:company}, {:account}, 0, '2026-11-01', 1000, '', 'matched', 'matched', {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "public": 9999, "company": company.Id, "account": account, "now": f.now()})
	candidate := detectOne(t, f.app, company, unmatchedBankLines{}, today)

	requireFact(t, candidate, "unmatched_count", int64(9))
	requireFact(t, candidate, "suggested_count", int64(3))
	requireFact(t, candidate, "total_count", int64(12))
	requireFact(t, candidate, "oldest_txn_date", "2026-10-10")
	if candidate.Score != 61 {
		t.Fatalf("score = %d, want 61", candidate.Score)
	}
	if candidate.Body != "3 already have suggested matches ready to confirm. A few minutes on the reconcile screen keeps your books current." {
		t.Fatalf("body = %q", candidate.Body)
	}
}

func TestSalesTaxSetAsideFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("sales-tax-figures", nil)
	agency := f.nextID()
	f.exec(`INSERT INTO tax_agencies (id, public_id, company, name, is_active, created, updated)
		VALUES ({:id}, 1, {:company}, 'State', 1, {:now}, {:now})`, dbx.Params{"id": agency, "company": company.Id, "now": f.now()})
	// An earlier filed return moves the "since" date forward.
	f.exec(`INSERT INTO tax_returns (id, public_id, company, tax_agency, period_start, period_end, status, deleted_at, created, updated)
		VALUES ({:id}, 1, {:company}, {:agency}, '2026-01-01', '2026-06-30', 'filed', '', {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "company": company.Id, "agency": agency, "now": f.now()})
	taxAccount := f.account(company, 2200, "2200", "liability", "sales_tax", "credit", 0)
	income := f.account(company, 4000, "4000", "income", "income", "credit", 0)
	cash := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	entry := f.entry(company, "JE-1", "2026-07-15")
	f.line(company, entry, cash, "2026-07-15", 80_000, 0)
	f.line(company, entry, income, "2026-07-15", 0, 20_000)
	f.lineWithAgency(company, entry, taxAccount, "2026-07-15", 0, 60_000, agency)
	candidate := detectOne(t, f.app, company, salesTaxSetAside{}, today)

	requireFact(t, candidate, "net_cents", int64(60_000))
	requireFact(t, candidate, "since_date", "2026-07-01")
	requireFact(t, candidate, "agency_name", "State")
	if candidate.Score != 65 {
		t.Fatalf("score = %d, want 65", candidate.Score)
	}
}

func TestRecurringPausedCountsBothKinds(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("recurring-figures", nil)
	pausedRecurring(t, f.app, company)
	f.exec(`INSERT INTO recurring_journal_entries (id, company, name, is_active, paused_reason, frequency,
		day_anchor, start_date, next_run_date, end_type, template, deleted_at, created, updated)
		VALUES ({:id}, {:company}, 'Paused journal', 0, 'account archived', 'monthly', 'day_of_month',
		'2026-01-01', '2026-02-01', 'never', '{}', '', {:now}, {:now})`,
		dbx.Params{"id": f.nextID(), "company": company.Id, "now": f.now()})
	candidate := detectOne(t, f.app, company, recurringTemplatePaused{}, today)
	requireFact(t, candidate, "paused_count", int64(2))
	if candidate.Headline != "2 recurring templates are paused" {
		t.Fatalf("headline = %q", candidate.Headline)
	}
}

func TestStaleDraftInvoicesFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("stale-drafts-figures", nil)
	f.invoice(company, "INV-1", "2026-11-10", "2026-12-10", "draft", 60_000, 0, 0, nil)
	f.invoice(company, "INV-2", "2026-11-01", "2026-12-01", "draft", 50_000, 0, 0, nil)
	f.invoice(company, "INV-3", "2026-11-20", "2026-12-20", "draft", 90_000, 0, 0, nil) // too new
	f.invoice(company, "INV-4", "2026-10-20", "2026-11-20", "posted", 90_000, 0, 0, nil)
	candidate := detectOne(t, f.app, company, staleDraftInvoices{}, today)
	requireFact(t, candidate, "draft_count", 2)
	requireFact(t, candidate, "total_cents", int64(110_000))
	requireFact(t, candidate, "oldest_invoice_date", "2026-11-01")
	if candidate.Score != 60 {
		t.Fatalf("score = %d, want 60", candidate.Score)
	}
}

func TestRevenueAndCashfiguresMatchLaravelWindows(t *testing.T) {
	today := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("revenue-figures", nil)
	income := f.account(company, 4000, "4000", "income", "income", "credit", 0)
	cash := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	// Seven positive months with November at 200,000 and all others at 100,000.
	months := []struct {
		month string
		cents int64
	}{
		{"2026-04-15", 100_000}, {"2026-05-15", 100_000}, {"2026-06-15", 100_000},
		{"2026-07-15", 100_000}, {"2026-08-15", 100_000}, {"2026-09-15", 100_000},
		{"2026-10-15", 100_000}, {"2026-11-15", 200_000},
		// Same month last year, for the pace detector.
		{"2025-01-15", 50_000}, {"2025-02-15", 50_000}, {"2025-03-15", 50_000},
		{"2025-04-15", 50_000}, {"2025-05-15", 50_000}, {"2025-06-15", 50_000},
		{"2025-07-15", 50_000}, {"2025-08-15", 50_000}, {"2025-09-15", 50_000},
		{"2025-10-15", 50_000}, {"2025-11-15", 50_000}, {"2025-12-01", 50_000},
	}
	for index, month := range months {
		f.balancedEntry(company, fmt.Sprintf("JE-%d", index), month.month, cash, income, month.cents)
	}
	// Cash trend: the bank holds 100,000 at 2026-11-03 and 1,240,000 at
	// 2026-12-03 (the entries above give 1,340,000, so withdraw 100,000).
	f.balancedEntry(company, "JE-TREND", "2026-11-20", f.account(company, 5000, "5000", "expense", "expense", "debit", 0), cash, 100_000)

	record := detectOne(t, f.app, company, recordRevenueMonth{}, today)
	requireFact(t, record, "month_label", "November")
	requireFact(t, record, "amount_cents", int64(200_000))
	requireFact(t, record, "previous_best_cents", int64(100_000))
	requireFact(t, record, "window_months", 23)
	requireFact(t, record, "window_label", "23 months")

	// Fiscal-year YTD is Jan 1 - Dec 3 2026: 2026 entries 800,000 + 100,000
	// withdrawal is an expense, not income, so 800,000; prior year to Dec 3 is
	// 600,000. That is +33%.
	pace := detectOne(t, f.app, company, revenuePaceFiscalYTD{}, today)
	requireFact(t, pace, "ytd_cents", int64(900_000))
	requireFact(t, pace, "prior_ytd_cents", int64(600_000))
	requireFact(t, pace, "pct_change", 50)
	requireFact(t, pace, "direction", "ahead")
}

func TestReceivablesConcentrationFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("concentration-figures", nil)
	f.invoice(company, "INV-1", "2026-11-01", "2026-11-30", "posted", 60_000, 0, 0, dbx.Params{"contact": "c1"})
	f.invoice(company, "INV-2", "2026-11-01", "2026-11-30", "posted", 30_000, 0, 0, dbx.Params{"contact": "c2"})
	f.invoice(company, "INV-3", "2026-11-01", "2026-11-30", "posted", 30_000, 0, 0, dbx.Params{"contact": "c3"})
	f.invoice(company, "INV-4", "2026-11-01", "2026-11-30", "posted", 99_000, 0, 0, dbx.Params{"contact": "c4", "reconciled": 99_000})
	candidate := detectOne(t, f.app, company, receivablesConcentration{}, today)
	requireFact(t, candidate, "top_cents", int64(60_000))
	requireFact(t, candidate, "total_cents", int64(120_000))
	requireFact(t, candidate, "debtor_count", 3)
	requireFact(t, candidate, "top_share_pct", 50)
	if candidate.Score != 45 {
		t.Fatalf("score = %d, want 45", candidate.Score)
	}
}

func TestDonationsFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("donations-figures", map[string]any{"features_fundraising": true})
	for index, row := range []struct {
		date   string
		amount int64
		status string
	}{
		{"2026-02-01", 50_000, "posted"},
		{"2026-03-01", 25_000, "posted"},
		{"2026-11-20", 75_000, "posted"},
		{"2026-11-21", 900_000, "draft"},
		{"2026-11-22", 900_000, "void"},
	} {
		f.exec(`INSERT INTO donations (id, public_id, company, contact, donation_no, status, gift_type, donation_date, amount_cents, deleted_at, created, updated)
			VALUES ({:id}, {:public}, {:company}, 'contact-1', {:no}, {:status}, 'cash', {:date}, {:amount}, '', {:now}, {:now})`,
			dbx.Params{"id": f.nextID(), "public": index + 1, "company": company.Id, "no": fmt.Sprintf("D-%d", index),
				"status": row.status, "date": row.date, "amount": row.amount, "now": f.now()})
	}
	candidate := detectOne(t, f.app, company, donationsYTD{}, today)
	requireFact(t, candidate, "total_cents", int64(150_000))
	requireFact(t, candidate, "gift_count", int64(3))
	requireFact(t, candidate, "donor_count", int64(1))
	if candidate.Score != 45 {
		t.Fatalf("score = %d, want 45", candidate.Score)
	}
}

func TestCashTrendFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("cash-trend-figures", nil)
	bank := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	income := f.account(company, 4000, "4000", "income", "income", "credit", 0)
	f.balancedEntry(company, "JE-1", "2026-10-01", bank, income, 1_000_000)
	f.balancedEntry(company, "JE-2", "2026-11-15", bank, income, 240_000)
	candidate := detectOne(t, f.app, company, cashTrend{}, today)
	requireFact(t, candidate, "current_cents", int64(1_240_000))
	requireFact(t, candidate, "prior_cents", int64(1_000_000))
	requireFact(t, candidate, "delta_cents", int64(240_000))
	requireFact(t, candidate, "pct_change", 24)
	requireFact(t, candidate, "direction", "up")
	if candidate.Score != 35 {
		t.Fatalf("score = %d, want 35", candidate.Score)
	}
	if candidate.Headline != "Cash is up 24% over the last 30 days" {
		t.Fatalf("headline = %q", candidate.Headline)
	}
}

func TestExpenseCategoryShiftFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("expense-shift-figures", nil)
	bank := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	software := f.account(company, 5000, "5000", "expense", "expense", "debit", 0)
	f.balancedEntry(company, "JE-OCT", "2026-10-15", software, bank, 10_000)
	f.balancedEntry(company, "JE-NOV", "2026-11-15", software, bank, 30_000)
	candidate := detectOne(t, f.app, company, expenseCategoryShift{}, today)
	requireFact(t, candidate, "account_label", "5000")
	requireFact(t, candidate, "month_label", "November")
	requireFact(t, candidate, "prior_month_label", "October")
	requireFact(t, candidate, "amount_cents", int64(30_000))
	requireFact(t, candidate, "prior_cents", int64(10_000))
	requireFact(t, candidate, "pct_increase", 200)
	if candidate.Score != 50 {
		t.Fatalf("score = %d, want 50", candidate.Score)
	}
}

func TestAverageDaysToPaidFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("average-days-figures", nil)
	bank := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	for i := 0; i < 5; i++ {
		invoiceID := f.nextID()
		f.exec(`INSERT INTO invoices (id, public_id, company, contact, invoice_no, invoice_date, due_date, status,
			subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
			VALUES ({:id}, {:public}, {:company}, '', {:no}, '2026-11-01', '2026-12-01', 'paid',
			10000, 0, 10000, 10000, 0, '', {:now}, {:now})`,
			dbx.Params{"id": invoiceID, "public": f.seq + 6000, "company": company.Id, "no": fmt.Sprintf("CUR-%d", i), "now": f.now()})
		receiptID := f.nextID()
		f.exec(`INSERT INTO customer_receipts (id, public_id, company, contact, receipt_no, receipt_date, deposit_to_account,
			amount_cents, status, deleted_at, created, updated)
			VALUES ({:id}, {:public}, {:company}, '', {:no}, '2026-11-11', {:account}, 10000, 'posted', '', {:now}, {:now})`,
			dbx.Params{"id": receiptID, "public": f.seq + 7000, "company": company.Id, "no": fmt.Sprintf("R-CUR-%d", i),
				"account": bank, "now": f.now()})
		f.exec(`INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
			VALUES ({:id}, {:public}, {:company}, {:receipt}, {:invoice}, 10000, {:now}, {:now})`,
			dbx.Params{"id": f.nextID(), "public": f.seq + 8000, "company": company.Id, "receipt": receiptID,
				"invoice": invoiceID, "now": f.now()})
	}
	for i := 0; i < 5; i++ {
		invoiceID := f.nextID()
		f.exec(`INSERT INTO invoices (id, public_id, company, contact, invoice_no, invoice_date, due_date, status,
			subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
			VALUES ({:id}, {:public}, {:company}, '', {:no}, '2026-06-21', '2026-07-21', 'paid',
			10000, 0, 10000, 10000, 0, '', {:now}, {:now})`,
			dbx.Params{"id": invoiceID, "public": f.seq + 9000, "company": company.Id, "no": fmt.Sprintf("PRIOR-%d", i), "now": f.now()})
		receiptID := f.nextID()
		f.exec(`INSERT INTO customer_receipts (id, public_id, company, contact, receipt_no, receipt_date, deposit_to_account,
			amount_cents, status, deleted_at, created, updated)
			VALUES ({:id}, {:public}, {:company}, '', {:no}, '2026-07-11', {:account}, 10000, 'posted', '', {:now}, {:now})`,
			dbx.Params{"id": receiptID, "public": f.seq + 10000, "company": company.Id, "no": fmt.Sprintf("R-PRIOR-%d", i),
				"account": bank, "now": f.now()})
		f.exec(`INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
			VALUES ({:id}, {:public}, {:company}, {:receipt}, {:invoice}, 10000, {:now}, {:now})`,
			dbx.Params{"id": f.nextID(), "public": f.seq + 11000, "company": company.Id, "receipt": receiptID,
				"invoice": invoiceID, "now": f.now()})
	}
	candidate := detectOne(t, f.app, company, averageDaysToPaid{}, today)
	requireFact(t, candidate, "avg_days", 10)
	requireFact(t, candidate, "invoice_count", 5)
	requireFact(t, candidate, "prior_avg_days", 20)
	requireFact(t, candidate, "delta_days", -10)
	if candidate.Score != 50 {
		t.Fatalf("score = %d, want 50", candidate.Score)
	}
	if candidate.Body != "Across 5 invoices settled in the last 90 days — 10 days faster than the quarter before." {
		t.Fatalf("body = %q", candidate.Body)
	}
}

func TestCashflowDetectorsUseTheReportForecaster(t *testing.T) {
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("forecast-figures", nil)
	bank := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	income := f.account(company, 4000, "4000", "income", "income", "credit", 0)
	f.balancedEntry(company, "JE-OPEN", "2026-11-01", bank, income, 1_000_000)

	// A $5,000 bill makes committed cash dip 50% but stay positive.
	f.bill(company, "BILL-SHORT", "2026-11-01", "2026-11-30", "posted", "vendor", 500_000, 0, 0, nil)
	shortfall := detectOne(t, f.app, company, cashflowShortfall{}, today)
	requireFact(t, shortfall, "opening_cents", int64(1_000_000))
	requireFact(t, shortfall, "lowest_cents", int64(500_000))
	requireFact(t, shortfall, "drop_cents", int64(500_000))
	requireFact(t, shortfall, "pct_drop", 50)
	if shortfall.Score != 48 {
		t.Fatalf("shortfall score = %d, want 48", shortfall.Score)
	}

	// A second bill pushes the same week below zero; the runway alarm wins and
	// the shortfall detector yields.
	f.bill(company, "BILL-BREACH", "2026-11-01", "2026-12-01", "posted", "vendor", 1_500_000, 0, 0, nil)
	if found, err := (cashflowShortfall{}).Detect(f.app, company, today); err != nil || len(found) != 0 {
		t.Fatalf("shortfall on a breached forecast = %v, %v", found, err)
	}
	runway := detectOne(t, f.app, company, cashflowRunway{}, today)
	requireFact(t, runway, "opening_cents", int64(1_000_000))
	requireFact(t, runway, "lowest_cents", int64(-1_000_000))
	requireFact(t, runway, "breach_date", "2026-12-05")
	if runway.Score != 92 || !runway.Urgent {
		t.Fatalf("runway score = %d urgent = %v", runway.Score, runway.Urgent)
	}
}

func TestSameMonthLastYearFiguresMatchLaravel(t *testing.T) {
	today := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("same-month-figures", nil)
	bank := f.account(company, 1000, "1000", "asset", "bank", "debit", 0)
	income := f.account(company, 4000, "4000", "income", "income", "credit", 0)
	f.balancedEntry(company, "JE-CUR", "2026-11-10", bank, income, 120_000)
	f.balancedEntry(company, "JE-PRIOR", "2025-11-10", bank, income, 100_000)
	candidate := detectOne(t, f.app, company, sameMonthLastYear{}, today)
	requireFact(t, candidate, "month_label", "November")
	requireFact(t, candidate, "mtd_cents", int64(120_000))
	requireFact(t, candidate, "prior_cents", int64(100_000))
	requireFact(t, candidate, "pct_change", 20)
	requireFact(t, candidate, "direction", "ahead")
	if candidate.Score != 40 {
		t.Fatalf("score = %d, want 40", candidate.Score)
	}
}
