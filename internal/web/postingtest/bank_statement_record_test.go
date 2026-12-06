package postingtest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestStaffCanRecordCommittedBankStatementLineOnce(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 102, "6000", "Utilities", "expense", "expense", "debit", "")

	const base = "/api/lineledger/companies/juniper-co"
	const source = "Date,Description,Amount\n2026-05-20,Electricity,-25.00\n"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost,
		base+"/bank-statement-imports", source, `{"account_id":101}`, "", http.StatusCreated))
	if len(staged.Lines) != 1 {
		t.Fatalf("statement did not stage one line: %+v", staged)
	}
	lineID := staged.Lines[0].ID
	recordPath := fmt.Sprintf("%s/bank-statement-lines/%d/record", base, lineID)
	importPath := fmt.Sprintf("%s/bank-statement-imports/%d", base, staged.ID)
	const body = `{"account_id":102}`

	env.doJSON(http.MethodPost, recordPath, body, "", http.StatusUnauthorized)
	env.doJSON(http.MethodPost, recordPath, body, env.ownerTok, http.StatusConflict)
	env.doJSON(http.MethodPost, importPath+"/matches", `{}`, env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPost, importPath+"/commit", `{}`, env.ownerTok, http.StatusOK)

	record := func() ledger.BankStatementLineRecordResult {
		req := httptest.NewRequest(http.MethodPost, recordPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+env.ownerTok)
		req.Header.Set("Idempotency-Key", "record-electricity")
		resp := httptest.NewRecorder()
		env.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("record status = %d: %s", resp.Code, resp.Body)
		}
		return decodeBankStatementResponse[ledger.BankStatementLineRecordResult](t, resp)
	}
	result := record()
	if result.Replayed || result.JournalEntryID <= 0 || result.Line.ID != lineID ||
		result.AmountCents != -2500 || result.Line.MatchStatus != ledger.StatementLineMatchStatusCreated {
		t.Fatalf("record result = %+v", result)
	}
	replay := record()
	if !replay.Replayed || replay.JournalEntryID != result.JournalEntryID {
		t.Fatalf("record replay = %+v", replay)
	}
	entries, err := env.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil || len(entries) != 1 {
		t.Fatalf("journal entry count = %d, err = %v", len(entries), err)
	}
	for action, count := range map[string]int{"journal_entry.created": 1, "journal_line.created": 2, "journal_entry.posted": 1} {
		rows := observedRouteAudits(t, env.app, env.company.Id, action)
		if len(rows) != count {
			t.Fatalf("%s rows = %d, want %d", action, len(rows), count)
		}
		if strings.HasSuffix(action, ".created") {
			for _, row := range rows {
				if row.payload(t).Attributes["is_posted"] != false {
					t.Fatalf("bank review creation was captured at the wrong stage: %s", row.JSON)
				}
			}
		}
	}
}

func TestBankingOnlyStaffCanPayBillFromCommittedStatement(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 102, "6000", "Utilities", "expense", "expense", "debit", "")
	payable := env.insertAccount(env.company, 103, "2000", "Payables", "liability", "accounts_payable", "credit", "")
	payable.Set("is_system", true)
	if err := env.app.Save(payable); err != nil {
		t.Fatal(err)
	}
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": env.company.Id, "display_name": "City Power",
		"is_vendor": true, "is_active": true,
	})
	ctx := context.Background()
	bill, err := env.service.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: 501, BillType: "vendor", BillNo: "UTIL-42", BillDate: "2026-05-01", DueDate: "2026-05-20",
		Lines: []ledger.DocumentLineInput{{AccountID: 102, Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.PostBill(ctx, env.actor, env.company.Id, bill.ID); err != nil {
		t.Fatal(err)
	}

	const base = "/api/lineledger/companies/juniper-co"
	const source = "Date,Description,Amount\n2026-05-20,Electricity,-25.00\n"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost,
		base+"/bank-statement-imports", source, `{"account_id":101}`, "", http.StatusCreated))
	if len(staged.Lines) != 1 {
		t.Fatalf("statement did not stage one line: %+v", staged)
	}
	lineID := staged.Lines[0].ID
	importPath := fmt.Sprintf("%s/bank-statement-imports/%d", base, staged.ID)
	env.doJSON(http.MethodPost, importPath+"/matches", `{}`, env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPost, importPath+"/commit", `{}`, env.ownerTok, http.StatusOK)

	_, token := env.createStaffMember(env.company, "Banking Staff", "statement-payment@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	body := fmt.Sprintf(`{"contact_id":501,"bill_id":%d}`, bill.ID)
	path := fmt.Sprintf("%s/bank-statement-lines/%d/record", base, lineID)
	resp := env.doJSON(http.MethodPost, path, body, token, http.StatusOK)
	result := decodeBankStatementResponse[ledger.BankStatementLineRecordResult](t, resp)
	if result.BillPaymentID == nil || result.BillPaymentNo == "" || result.AmountCents != -2500 ||
		result.Line.MatchStatus != ledger.StatementLineMatchStatusCreated || result.Line.MatchedJournalLineID == nil ||
		*result.Line.MatchedJournalLineID != result.BankJournalLineID {
		t.Fatalf("bill payment result = %+v", result)
	}
	billRecord, err := env.app.FindFirstRecordByData(ledger.CollectionBills, "public_id", bill.ID)
	if err != nil {
		t.Fatal(err)
	}
	if billRecord.GetString("status") != "paid" || billRecord.GetInt64("amount_paid_cents") != 2500 {
		t.Fatalf("bill status = %s, paid cents = %d", billRecord.GetString("status"), billRecord.GetInt64("amount_paid_cents"))
	}
	env.doJSON(http.MethodPost, path, body, token, http.StatusConflict)
}

func TestBankingOnlyStaffCanRecordTaxedExpenseAndRespectFiledPeriod(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 102, "6000", "Utilities", "expense", "expense", "debit", "")
	federalPayable := env.insertAccount(env.company, 103, "2000", "Federal Payable", "liability", "tax_payable", "credit", "")
	provincialPayable := env.insertAccount(env.company, 104, "2001", "Provincial Payable", "liability", "tax_payable", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": env.company.Id, "display_name": "City Power",
		"is_vendor": true, "is_active": true,
	})
	federal := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 601, "company": env.company.Id, "name": "Federal", "liability_account": federalPayable.Id, "is_active": true,
	})
	provincial := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 602, "company": env.company.Id, "name": "Provincial", "liability_account": provincialPayable.Id, "is_active": true,
	})
	env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 701, "company": env.company.Id, "code": "FED", "name": "Federal",
		"tax_agency": federal.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 702, "company": env.company.Id, "code": "PROV", "name": "Provincial",
		"tax_agency": provincial.Id, "rate": "8", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})

	const base = "/api/lineledger/companies/juniper-co"
	const source = "Date,Description,Amount\n2026-05-20,Electricity May,-113.00\n2026-06-20,Electricity June,-113.00\n"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost,
		base+"/bank-statement-imports", source, `{"account_id":101}`, "", http.StatusCreated))
	if len(staged.Lines) != 2 {
		t.Fatalf("statement did not stage two lines: %+v", staged)
	}
	importPath := fmt.Sprintf("%s/bank-statement-imports/%d", base, staged.ID)
	env.doJSON(http.MethodPost, importPath+"/matches", `{}`, env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPost, importPath+"/commit", `{}`, env.ownerTok, http.StatusOK)
	_, token := env.createStaffMember(env.company, "Banking Staff", "statement-expense@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	const body = `{"account_id":102,"contact_id":501,"tax_code_id":701,"secondary_tax_code_id":702,"remember_vendor_default":false}`
	mayPath := fmt.Sprintf("%s/bank-statement-lines/%d/record", base, staged.Lines[0].ID)
	recordMay := func() ledger.BankStatementLineRecordResult {
		req := httptest.NewRequest(http.MethodPost, mayPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", "record-taxed-expense")
		resp := httptest.NewRecorder()
		env.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("record expense status = %d: %s", resp.Code, resp.Body)
		}
		return decodeBankStatementResponse[ledger.BankStatementLineRecordResult](t, resp)
	}
	result := recordMay()
	if result.ExpenseID == nil || result.Line.MatchStatus != ledger.StatementLineMatchStatusCreated || result.AmountCents != -11300 {
		t.Fatalf("expense result = %+v", result)
	}
	replay := recordMay()
	if !replay.Replayed || replay.ExpenseID == nil || *replay.ExpenseID != *result.ExpenseID || replay.JournalEntryID != result.JournalEntryID {
		t.Fatalf("expense replay = %+v", replay)
	}
	// The For Review body above is exactly what the Vue row now sends when the
	// vendor's 13% purchase tax is prefilled: $113.00 gross -> $100.00 expense,
	// $5.00 + $8.00 recoverable ITC, $113.00 bank. Match Laravel's cents.
	entry, err := env.app.FindFirstRecordByData(ledger.CollectionJournalEntries, "public_id", result.JournalEntryID)
	if err != nil {
		t.Fatalf("load recorded journal entry: %v", err)
	}
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}", "line_order", 10, 0,
		dbx.Params{"company": env.company.Id, "entry": entry.Id})
	if err != nil || len(lines) != 4 {
		t.Fatalf("recorded journal lines = %d, err = %v", len(lines), err)
	}
	wantLineCents := []struct {
		debit, credit int64
	}{
		{10000, 0}, {500, 0}, {800, 0}, {0, 11300},
	}
	for i, want := range wantLineCents {
		if lines[i].GetInt64("debit_cents") != want.debit || lines[i].GetInt64("credit_cents") != want.credit {
			t.Fatalf("journal line %d = %d/%d, want %d/%d",
				i, lines[i].GetInt64("debit_cents"), lines[i].GetInt64("credit_cents"), want.debit, want.credit)
		}
	}

	for agencyID, want := range map[int64]int64{601: 500, 602: 800} {
		report, err := env.service.PrepareTaxReturn(context.Background(), env.actor, env.company.Id, ledger.TaxReturnInput{
			TaxAgencyID: agencyID, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31",
		})
		if err != nil || report.InputTaxCents != want || report.NetTaxCents != -want {
			t.Fatalf("tax return for agency %d = %+v, err = %v", agencyID, report, err)
		}
	}
	env.saveRecord(ledger.CollectionTaxReturns, map[string]any{
		"public_id": 901, "company": env.company.Id, "tax_agency": provincial.Id,
		"period_start": "2026-06-01", "period_end": "2026-06-30", "status": "filed", "filed_at": time.Now(),
	})
	junePath := fmt.Sprintf("%s/bank-statement-lines/%d/record", base, staged.Lines[1].ID)
	blocked := env.doJSON(http.MethodPost, junePath, body, token, http.StatusConflict)
	if !strings.Contains(blocked.Body.String(), "already been filed") {
		t.Fatalf("unexpected filed-period error: %s", blocked.Body)
	}
	expenses, err := env.app.FindAllRecords(ledger.CollectionExpenses)
	if err != nil || len(expenses) != 1 {
		t.Fatalf("expense count = %d, err = %v", len(expenses), err)
	}

	expensePath := fmt.Sprintf("%s/expenses/%d/actions/void", base, *result.ExpenseID)
	env.doJSON(http.MethodPost, expensePath, `{"void_date":"2026-07-15"}`, env.ownerTok, http.StatusOK)

	for _, period := range []struct {
		start, end string
		want       int64
	}{
		{"2026-05-01", "2026-05-31", 500},
		{"2026-07-01", "2026-07-31", -500},
		{"2026-05-01", "2026-07-31", 0},
	} {
		report, err := env.service.PrepareTaxReturn(context.Background(), env.actor, env.company.Id, ledger.TaxReturnInput{
			TaxAgencyID: 601, PeriodStart: period.start, PeriodEnd: period.end,
		})
		if err != nil || report.InputTaxCents != period.want || report.NetTaxCents != -period.want {
			t.Fatalf("tax return for %s through %s = %+v, err = %v", period.start, period.end, report, err)
		}
	}
}
