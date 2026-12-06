package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type bankRecTestEnv struct {
	t        *testing.T
	app      core.App
	policy   *access.Access
	service  *ledger.Service
	mux      http.Handler
	router   *router.Router[*core.RequestEvent]
	company  *core.Record
	owner    *core.Record
	ownerTok string
	actor    *access.Principal
}

func newBankRecTestEnv(t *testing.T) *bankRecTestEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterPeriodOverrideRoutes(router, policy)
	web.RegisterAttachmentRoutes(router, policy)
	web.RegisterBankReconciliationRoutes(router, policy, service)
	web.RegisterBankStatementImportRoutes(router, policy, service)
	web.RegisterBankRuleRoutes(router, policy, service)
	web.RegisterExpenseRoutes(router, policy, service)
	web.RegisterExpenseOptionRoutes(router, policy, service)
	web.RegisterSubledgerDocumentRoutes(router, policy, service)
	web.RegisterBillPaymentPageRoutes(router, policy, service)
	web.RegisterReimbursementRoutes(router, policy, service)
	web.RegisterPurchaseOrderRoutes(router, policy, service)
	web.RegisterSalesOrderRoutes(router, policy, service)
	web.RegisterVendorCreditRoutes(router, policy, service)
	web.RegisterEstimateRoutes(router, policy, service)
	web.RegisterJournalRoutes(router, policy, service)
	web.RegisterJournalEntryTemplateRoutes(router, policy, service)
	web.RegisterRecurringJournalRoutes(router, policy)
	web.RegisterRecurringDocumentRoutes(router, policy)
	web.RegisterFundraisingRoutes(router, policy, service)
	web.RegisterMembershipRoutes(router, policy, service)
	web.RegisterBankingAssetsReportsRoutes(router, policy, service)
	web.RegisterBankingReviewRoutes(router, policy, service)
	web.RegisterTaxAndPortalRoutes(router, policy, service)
	web.RegisterReportingRoutes(router, policy)
	web.RegisterPayrollRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	env := &bankRecTestEnv{
		t:       t,
		app:     app,
		policy:  policy,
		service: service,
		mux:     mux,
		router:  router,
	}

	env.company = env.saveRecord("companies", map[string]any{
		"name":                        "Juniper Co",
		"slug":                        "juniper-co",
		"active":                      true,
		"currency_code":               "CAD",
		"timezone":                    "UTC",
		"fiscal_year_start_month":     1,
		"setup_completed_at":          time.Now().UTC(),
		"features_employees":          true,
		"features_inventory":          true,
		"features_fixed_assets":       true,
		"features_estimates":          true,
		"features_sales_orders":       true,
		"features_purchase_orders":    true,
		"features_recurring_invoices": true,
		"features_recurring_bills":    true,
		"features_classes":            true,
		"features_locations":          true,
		"features_budgets":            true,
		"features_payroll":            true,
	})
	env.owner, env.ownerTok = env.createStaffMember(env.company, "Alice Owner", "alice@example.test", auth.RoleOwner, nil)
	actor, err := env.policy.ResolvePrincipal(env.app, env.owner)
	if err != nil {
		t.Fatalf("resolve owner principal: %v", err)
	}
	env.actor = actor
	return env
}

func (e *bankRecTestEnv) saveRecord(collection string, fields map[string]any) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(collection)
	if err != nil {
		e.t.Fatalf("find collection %s: %v", collection, err)
	}
	rec := core.NewRecord(col)
	for k, v := range fields {
		rec.Set(k, v)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("save %s: %v", collection, err)
	}
	return rec
}

func (e *bankRecTestEnv) createStaffMember(
	company *core.Record,
	name, email string,
	role auth.CompanyRole,
	sections []string,
) (*core.Record, string) {
	e.t.Helper()
	user := e.saveRecord("users", map[string]any{
		"name":     name,
		"email":    email,
		"password": "Password!12345",
		"verified": true,
		"active":   true,
	})
	memberFields := map[string]any{
		"company": company.Id,
		"user":    user.Id,
		"role":    string(role),
		"active":  true,
	}
	if len(sections) > 0 {
		memberFields["sections"] = sections
	}
	e.saveRecord("company_members", memberFields)
	for _, doc := range e.policy.Options().RequiredLegalDocs {
		e.saveRecord("legal_acceptances", map[string]any{
			"user":         user.Id,
			"document_key": doc.Key,
			"version":      doc.Version,
			"accepted_at":  time.Now().UTC(),
		})
	}
	tok, err := user.NewAuthToken()
	if err != nil {
		e.t.Fatalf("auth token for %s: %v", email, err)
	}
	return user, tok
}

func (e *bankRecTestEnv) insertAccount(company *core.Record, pubID int64, code, name, typ, subtype, normal, currency string) *core.Record {
	e.t.Helper()
	fields := map[string]any{
		"public_id":      pubID,
		"company":        company.Id,
		"code":           code,
		"name":           name,
		"type":           typ,
		"subtype":        subtype,
		"normal_balance": normal,
		"is_active":      true,
		"is_system":      false,
		"balance_cents":  0,
	}
	if currency != "" {
		fields["currency_code"] = currency
	}
	return e.saveRecord(ledger.CollectionAccounts, fields)
}

func (e *bankRecTestEnv) doJSON(method, path, body, token string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (e *bankRecTestEnv) postEntry(company *core.Record, date string, debitAcc, creditAcc int64, cents ledger.Cents, memo string) (int64, map[int64]int64) {
	e.t.Helper()
	res, err := e.service.V1CreateJournalEntry(context.Background(), e.actor, company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: date,
		Memo:      memo,
		Lines: []ledger.V1JournalLineInput{
			{AccountID: debitAcc, DebitCents: cents},
			{AccountID: creditAcc, CreditCents: cents},
		},
	})
	if err != nil {
		e.t.Fatalf("post entry %q: %v", memo, err)
	}
	return res.EntryID, e.lineIDsForEntry(company.Id, res.EntryID)
}

func (e *bankRecTestEnv) lineIDsForEntry(companyID string, entryPubID int64) map[int64]int64 {
	e.t.Helper()
	type row struct {
		LineID    int64 `db:"line_id"`
		AccountID int64 `db:"account_id"`
	}
	var rows []row
	if err := e.app.DB().NewQuery(`
		SELECT jl.public_id AS line_id, a.public_id AS account_id
		FROM journal_lines AS jl
		INNER JOIN journal_entries AS je ON je.id = jl.journal_entry AND je.company = jl.company
		INNER JOIN accounts AS a ON a.id = jl.account AND a.company = jl.company
		WHERE jl.company = {:company} AND je.public_id = {:entry}
	`).Bind(dbx.Params{"company": companyID, "entry": entryPubID}).All(&rows); err != nil {
		e.t.Fatalf("lookup line ids: %v", err)
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.AccountID] = r.LineID
	}
	return out
}

func TestBankReconciliationAuthAndTenantIsolation(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9102, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	env.insertAccount(env.company, 9103, "6010", "Bank Fees", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 9104, "4900", "Interest Income", "income", "other_income", "credit", "")

	// Custom staff member with ONLY Banking access (no Accounting) MUST succeed.
	_, bankingOnlyTok := env.createStaffMember(
		env.company,
		"Bank Clerk",
		"clerk@example.test",
		auth.RoleCustom,
		[]string{string(auth.SectionBanking)},
	)
	// Custom staff member without Banking access MUST be forbidden.
	_, accountingOnlyTok := env.createStaffMember(
		env.company,
		"GL Clerk",
		"gl@example.test",
		auth.RoleCustom,
		[]string{string(auth.SectionAccounting)},
	)

	// Separate tenant company & its owner.
	otherCo := env.saveRecord("companies", map[string]any{
		"name":                    "Other Co",
		"slug":                    "other-co",
		"active":                  true,
		"currency_code":           "CAD",
		"timezone":                "UTC",
		"fiscal_year_start_month": 1,
		"setup_completed_at":      time.Now().UTC(),
	})
	_, otherTok := env.createStaffMember(otherCo, "Other Owner", "other@example.test", auth.RoleOwner, nil)

	const base = web.APIPrefix + "/companies/juniper-co/bank-reconciliations"

	// Unauthenticated -> 401
	env.doJSON(http.MethodGet, base, "", "", http.StatusUnauthorized)
	// Wrong section -> 403
	env.doJSON(http.MethodGet, base, "", accountingOnlyTok, http.StatusForbidden)
	// Cross-tenant user -> 404/403 (fail-closed)
	crossRes := env.doJSON(http.MethodGet, base, "", otherTok, http.StatusNotFound)
	if cc := crossRes.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}

	// Banking-only staff gets accounts, expense/income pickers, and guessed defaults.
	wsRes := env.doJSON(http.MethodGet, base, "", bankingOnlyTok, http.StatusOK)
	var ws web.BankReconciliationWorkspace
	if err := json.Unmarshal(wsRes.Body.Bytes(), &ws); err != nil {
		t.Fatal(err)
	}
	if len(ws.Accounts) != 2 {
		t.Fatalf("accounts = %+v, want 2 (bank + credit_card)", ws.Accounts)
	}
	if ws.SelectedAccountID == nil || *ws.SelectedAccountID != 9101 {
		t.Fatalf("selected_account_id = %v, want 9101", ws.SelectedAccountID)
	}
	if ws.Defaults == nil || ws.Defaults.ServiceChargeAccountID == nil || *ws.Defaults.ServiceChargeAccountID != 9103 {
		t.Fatalf("defaults service_charge_account_id = %+v, want 9103", ws.Defaults)
	}
	if ws.Defaults.InterestEarnedAccountID == nil || *ws.Defaults.InterestEarnedAccountID != 9104 {
		t.Fatalf("defaults interest_earned_account_id = %+v, want 9104", ws.Defaults)
	}

	// Selecting the credit card account works; selecting a non-bank account returns 404.
	ccRes := env.doJSON(http.MethodGet, base+"?account_id=9102", "", bankingOnlyTok, http.StatusOK)
	var ccWS web.BankReconciliationWorkspace
	if err := json.Unmarshal(ccRes.Body.Bytes(), &ccWS); err != nil {
		t.Fatal(err)
	}
	if ccWS.SelectedAccountID == nil || *ccWS.SelectedAccountID != 9102 || ccWS.SelectedAccount.Subtype != "credit_card" {
		t.Fatalf("credit card workspace = %+v", ccWS)
	}
	env.doJSON(http.MethodGet, base+"?account_id=9103", "", bankingOnlyTok, http.StatusNotFound)
	env.doJSON(http.MethodGet, base+"?account_id=abc", "", bankingOnlyTok, http.StatusBadRequest)
}

func TestBankReconciliationFullWorkflowAndSafeguards(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9201, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9202, "4000", "Sales", "income", "income", "credit", "")
	env.insertAccount(env.company, 9203, "4900", "Interest Income", "income", "other_income", "credit", "")
	env.insertAccount(env.company, 9204, "6010", "Bank Fees", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 9205, "6100", "Office Supplies", "expense", "expense", "debit", "")

	// Post a deposit (+500.00), a payment (-120.00), and a cheque (-80.00), plus a voided pair (should stay hidden).
	_, depLines := env.postEntry(env.company, "2026-01-05", 9201, 9202, 50000, "Customer deposit")
	depLineID := depLines[9201]

	_, payLines := env.postEntry(env.company, "2026-01-08", 9205, 9201, 12000, "Office purchase")
	payLineID := payLines[9201]

	chq, err := env.service.SaveCheque(context.Background(), env.actor, env.company.Id, ledger.ChequeInput{
		BankAccountID: 9201,
		PayeeName:     "Stationery Depot",
		ChequeNo:      "101",
		ChequeDate:    "2026-01-12",
		Lines:         []ledger.BankingLineInput{{AccountID: 9205, Description: "Paper", AmountCents: 8000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	postedChq, err := env.service.PostCheque(context.Background(), env.actor, env.company.Id, chq.ID)
	if err != nil {
		t.Fatal(err)
	}
	chqLineID := env.lineIDsForEntry(env.company.Id, postedChq.JournalEntryID)[9201]

	// Post and void a manual journal entry — neither half is cleared, so both must be hidden from available lines.
	voidEntryID, _ := env.postEntry(env.company, "2026-01-14", 9205, 9201, 4500, "Voided expense")
	if _, err := env.service.V1DeleteOrVoidJournalEntry(context.Background(), env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: voidEntryID,
	}); err != nil {
		t.Fatal(err)
	}

	const base = web.APIPrefix + "/companies/juniper-co/bank-reconciliations"

	// 1. Begin reconciliation with ending balance 290.00 (+500 - 120 - 80 - 15 fee + 5 interest = 290.00).
	beginRes := env.doJSON(http.MethodPost, base, `{
		"account_id": 9201,
		"statement_date": "2026-01-31",
		"ending_balance_cents": 29000,
		"service_charge": {"cents": 1500, "date": "2026-01-31", "account_id": 9204},
		"interest_earned": {"cents": 500, "date": "2026-01-31", "account_id": 9203}
	}`, env.ownerTok, http.StatusCreated)

	var session web.BankReconciliationSession
	if err := json.Unmarshal(beginRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.Status != ledger.BankReconciliationStatusInProgress {
		t.Fatalf("status = %q, want in_progress", session.Status)
	}
	if session.ServiceChargeCents != 1500 || session.InterestEarnedCents != 500 {
		t.Fatalf("adjustments = sc:%d int:%d", session.ServiceChargeCents, session.InterestEarnedCents)
	}
	// Eligible payments: payLine, chqLine, and the auto-posted service charge line (3 total).
	// Unsettled void pair (45.00) must NOT appear.
	if len(session.Payments) != 3 {
		t.Fatalf("payments len = %d (%+v), want 3 (void pair excluded)", len(session.Payments), session.Payments)
	}
	// Eligible deposits: depLine and auto-posted interest line (2 total).
	if len(session.Deposits) != 2 {
		t.Fatalf("deposits len = %d (%+v), want 2", len(session.Deposits), session.Deposits)
	}
	// Cheque line carries payment method label "Cheque".
	foundChequePM := false
	for _, p := range session.Payments {
		if p.ID == chqLineID && p.PaymentMethod == "Cheque" && p.PaymentMethodKind == "cheque" {
			foundChequePM = true
		}
	}
	if !foundChequePM {
		t.Fatalf("cheque line %d missing payment_method=Cheque in %+v", chqLineID, session.Payments)
	}
	// Second concurrent in-progress reconciliation on the same account is rejected with 409.
	env.doJSON(http.MethodPost, base, `{
		"account_id": 9201,
		"statement_date": "2026-01-31",
		"ending_balance_cents": 29000
	}`, env.ownerTok, http.StatusConflict)

	recPath := base + "/" + strconv.FormatInt(session.ID, 10)

	// 2. Completing while out of balance must return 422.
	env.doJSON(http.MethodPost, recPath+"/actions/complete", "", env.ownerTok, http.StatusUnprocessableEntity)

	// 3. Toggle deposit line, then bulk replace marked lines to mark remaining lines.
	toggleRes := env.doJSON(http.MethodPost, recPath+"/actions/toggle-mark",
		`{"line_id":`+strconv.FormatInt(depLineID, 10)+`}`, env.ownerTok, http.StatusOK)
	if err := json.Unmarshal(toggleRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.DepositsMarkedCount != 2 || session.DepositsMarkedCents != 50500 {
		t.Fatalf("deposits marked = %d / %d, want 2 / 50500", session.DepositsMarkedCount, session.DepositsMarkedCents)
	}

	// Mark all lines (preserving auto-marked adjustment lines + user lines).
	allMarked := append([]int64{}, session.MarkedLineIDs...)
	allMarked = append(allMarked, payLineID, chqLineID)
	markedPayload, _ := json.Marshal(map[string]any{"marked_line_ids": allMarked})
	replaceRes := env.doJSON(http.MethodPut, recPath+"/marked-lines", string(markedPayload), env.ownerTok, http.StatusOK)
	if err := json.Unmarshal(replaceRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.ClearedBalanceCents != 29000 || session.DifferenceCents != 0 {
		t.Fatalf("cleared=%d diff=%d, want 29000 / 0", session.ClearedBalanceCents, session.DifferenceCents)
	}

	// 4. Edit details in place (bump ending balance by +5.00 and interest earned from 5.00 to 10.00 -> still balanced!).
	editRes := env.doJSON(http.MethodPut, recPath+"/details", `{
		"statement_date": "2026-01-31",
		"beginning_balance_cents": 0,
		"ending_balance_cents": 29500,
		"service_charge": {"cents": 1500, "date": "2026-01-31", "account_id": 9204},
		"interest_earned": {"cents": 1000, "date": "2026-01-31", "account_id": 9203}
	}`, env.ownerTok, http.StatusOK)
	if err := json.Unmarshal(editRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.EndingBalanceCents != 29500 || session.InterestEarnedCents != 1000 || session.DifferenceCents != 0 {
		t.Fatalf("after edit details: ending=%d int=%d diff=%d", session.EndingBalanceCents, session.InterestEarnedCents, session.DifferenceCents)
	}

	// 5. Complete reconciliation -> 200 with full detail response.
	compRes := env.doJSON(http.MethodPost, recPath+"/actions/complete", "", env.ownerTok, http.StatusOK)
	var detail web.BankReconciliationDetail
	if err := json.Unmarshal(compRes.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Status != ledger.BankReconciliationStatusCompleted || !detail.CanUndo {
		t.Fatalf("completed detail = %+v", detail)
	}
	if detail.DepositsTotalCents != 51000 || detail.PaymentsTotalCents != 21500 || detail.DifferenceCents != 0 {
		t.Fatalf("detail totals = dep:%d pay:%d diff:%d", detail.DepositsTotalCents, detail.PaymentsTotalCents, detail.DifferenceCents)
	}
	if detail.CompletedByName != "Alice Owner" {
		t.Fatalf("completed_by_name = %q, want Alice Owner", detail.CompletedByName)
	}

	// 6. GET detail endpoint matches completed reconciliation.
	showRes := env.doJSON(http.MethodGet, recPath, "", env.ownerTok, http.StatusOK)
	var shown web.BankReconciliationDetail
	if err := json.Unmarshal(showRes.Body.Bytes(), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.ID != detail.ID || shown.DepositsCount != 2 || shown.PaymentsCount != 3 {
		t.Fatalf("shown detail = %+v", shown)
	}

	// 7. Workspace now shows history with next statement date 2026-02-28 (no overflow) and beginning 29500.
	wsRes := env.doJSON(http.MethodGet, base+"?account_id=9201", "", env.ownerTok, http.StatusOK)
	var ws web.BankReconciliationWorkspace
	if err := json.Unmarshal(wsRes.Body.Bytes(), &ws); err != nil {
		t.Fatal(err)
	}
	if ws.Current != nil {
		t.Fatalf("expected no current session after completion, got %+v", ws.Current)
	}
	if len(ws.History) != 1 || !ws.History[0].CanUndo {
		t.Fatalf("history = %+v", ws.History)
	}
	if ws.Defaults.StatementDate != "2026-02-28" || ws.Defaults.BeginningBalanceCents != 29500 {
		t.Fatalf("next defaults = %+v, want 2026-02-28 / 29500", ws.Defaults)
	}

	// 8. Begin a second reconciliation for Feb and cancel it.
	febRes := env.doJSON(http.MethodPost, base, `{
		"account_id": 9201,
		"statement_date": "2026-02-28",
		"ending_balance_cents": 29500,
		"service_charge": {"cents": 1000, "date": "2026-02-28", "account_id": 9204}
	}`, env.ownerTok, http.StatusCreated)
	var febSession web.BankReconciliationSession
	if err := json.Unmarshal(febRes.Body.Bytes(), &febSession); err != nil {
		t.Fatal(err)
	}
	cancelRes := env.doJSON(http.MethodPost, base+"/"+strconv.FormatInt(febSession.ID, 10)+"/actions/cancel", "", env.ownerTok, http.StatusOK)
	var cancelOut ledger.BankReconciliationDeleteResult
	if err := json.Unmarshal(cancelRes.Body.Bytes(), &cancelOut); err != nil {
		t.Fatal(err)
	}
	if cancelOut.WasCompleted || cancelOut.ServiceChargeReversalID <= 0 {
		t.Fatalf("cancel result = %+v", cancelOut)
	}

	// 9. Begin and complete a second reconciliation so we can verify only the latest can be undone.
	feb2Res := env.doJSON(http.MethodPost, base, `{
		"account_id": 9201,
		"statement_date": "2026-02-28",
		"ending_balance_cents": 29500
	}`, env.ownerTok, http.StatusCreated)
	var feb2 web.BankReconciliationSession
	if err := json.Unmarshal(feb2Res.Body.Bytes(), &feb2); err != nil {
		t.Fatal(err)
	}
	feb2Path := base + "/" + strconv.FormatInt(feb2.ID, 10)
	env.doJSON(http.MethodPost, feb2Path+"/actions/complete", "", env.ownerTok, http.StatusOK)

	// Undoing the older Jan reconciliation must fail with 409.
	env.doJSON(http.MethodPost, recPath+"/actions/undo", "", env.ownerTok, http.StatusConflict)

	// Undoing the latest Feb reconciliation succeeds, then Jan becomes latest and can be undone.
	undoFebRes := env.doJSON(http.MethodPost, feb2Path+"/actions/undo", "", env.ownerTok, http.StatusOK)
	var undoFeb ledger.BankReconciliationDeleteResult
	if err := json.Unmarshal(undoFebRes.Body.Bytes(), &undoFeb); err != nil || !undoFeb.WasCompleted {
		t.Fatalf("undo feb = %+v, err=%v", undoFeb, err)
	}

	undoJanRes := env.doJSON(http.MethodPost, recPath+"/actions/undo", "", env.ownerTok, http.StatusOK)
	var undoJan ledger.BankReconciliationDeleteResult
	if err := json.Unmarshal(undoJanRes.Body.Bytes(), &undoJan); err != nil || !undoJan.WasCompleted {
		t.Fatalf("undo jan = %+v, err=%v", undoJan, err)
	}
	if undoJan.ServiceChargeReversalID <= 0 || undoJan.InterestEarnedReversalID <= 0 {
		t.Fatalf("expected adjustment reversals on Jan undo: %+v", undoJan)
	}

	// Verify GL integrity and audit chain remain intact after full lifecycle.
	integrity, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}

func TestBankReconciliationForeignCurrencyWorkspace(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 9301, "1050", "USD Chequing", "asset", "bank", "debit", "USD")
	env.insertAccount(env.company, 9302, "4000", "USD Sales", "income", "income", "credit", "")

	// Seed an exchange rate USD -> CAD.
	env.saveRecord("exchange_rates", map[string]any{
		"company":    env.company.Id,
		"base_code":  "USD",
		"quote_code": "CAD",
		"rate":       "1.35000000",
		"rate_date":  "2026-03-01",
		"source":     "manual",
	})

	// Entry 1: properly carries USD foreign memo (100.00 USD -> 135.00 CAD).
	res1, err := env.service.V1CreateJournalEntry(context.Background(), env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-10",
		Memo:      "USD wire",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 9301, DebitCents: 13500, CurrencyCode: "USD", FXRate: "1.35", ForeignDebitCents: 10000},
			{AccountID: 9302, CreditCents: 13500, CurrencyCode: "USD", FXRate: "1.35", ForeignCreditCents: 10000},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	usdLineID := env.lineIDsForEntry(env.company.Id, res1.EntryID)[9301]

	// Entry 2: legacy home-only line with no USD memo -> counts as 0.00 and flagged missing.
	_, missingLines := env.postEntry(env.company, "2026-03-12", 9301, 9302, 5000, "Legacy home-only entry")
	missingLineID := missingLines[9301]
	legacyRec, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalLines,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": missingLineID},
	)
	if err != nil {
		t.Fatal(err)
	}
	legacyRec.Set("currency_code", "")
	legacyRec.Set("fx_rate", "")
	legacyRec.Set("foreign_debit_cents", 0)
	legacyRec.Set("foreign_credit_cents", 0)
	if err := env.app.Save(legacyRec); err != nil {
		t.Fatal(err)
	}

	const base = web.APIPrefix + "/companies/juniper-co/bank-reconciliations"
	beginRes := env.doJSON(http.MethodPost, base, `{
		"account_id": 9301,
		"statement_date": "2026-03-31",
		"ending_balance_cents": 10000
	}`, env.ownerTok, http.StatusCreated)
	var session web.BankReconciliationSession
	if err := json.Unmarshal(beginRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.ForeignCurrency != "USD" || session.CurrencyCode != "USD" || session.CompanyCurrencyCode != "CAD" {
		t.Fatalf("currencies = foreign:%q eff:%q home:%q", session.ForeignCurrency, session.CurrencyCode, session.CompanyCurrencyCode)
	}
	if session.MissingAmountCount != 1 {
		t.Fatalf("missing_amount_count = %d, want 1", session.MissingAmountCount)
	}

	var sawUSD, sawMissing bool
	for _, d := range session.Deposits {
		if d.ID == usdLineID && d.AmountCents == 10000 && !d.AmountMissing {
			sawUSD = true
		}
		if d.ID == missingLineID && d.AmountCents == 0 && d.AmountMissing && d.HomeAmountCents == 5000 {
			sawMissing = true
		}
	}
	if !sawUSD || !sawMissing {
		t.Fatalf("foreign deposits = %+v", session.Deposits)
	}

	// Marking the USD line brings difference to 0 in USD (100.00).
	recPath := base + "/" + strconv.FormatInt(session.ID, 10)
	toggleRes := env.doJSON(http.MethodPost, recPath+"/actions/toggle-mark",
		`{"line_id":`+strconv.FormatInt(usdLineID, 10)+`}`, env.ownerTok, http.StatusOK)
	if err := json.Unmarshal(toggleRes.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.ClearedBalanceCents != 10000 || session.DifferenceCents != 0 {
		t.Fatalf("foreign cleared=%d diff=%d, want 10000 / 0", session.ClearedBalanceCents, session.DifferenceCents)
	}
}
