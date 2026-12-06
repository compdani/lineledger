package postingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestBankStatementLineOpenBillsAPIAuthIsolationAndShape(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 401, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 402, "6000", "Utilities", "expense", "expense", "debit", "")
	payable := env.insertAccount(env.company, 403, "2000", "Payables", "liability", "accounts_payable", "credit", "")
	payable.Set("is_system", true)
	if err := env.app.Save(payable); err != nil {
		t.Fatal(err)
	}
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": env.company.Id, "display_name": "City Power",
		"is_vendor": true, "is_active": true,
	})

	ctx := context.Background()
	companyID := env.company.Id
	billOne, err := env.service.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
		ContactID: 501, BillType: "vendor", BillNo: "API-100", BillDate: "2026-05-01", DueDate: "2026-05-20",
		Lines: []ledger.DocumentLineInput{{AccountID: 402, Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill bill one: %v", err)
	}
	if _, err := env.service.PostBill(ctx, env.actor, companyID, billOne.ID); err != nil {
		t.Fatalf("PostBill bill one: %v", err)
	}
	billTwo, err := env.service.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
		ContactID: 501, BillType: "vendor", BillNo: "API-200", BillDate: "2026-05-02", DueDate: "2026-05-25",
		Lines: []ledger.DocumentLineInput{{AccountID: 402, Quantity: "1", UnitPriceCents: 20000}},
	})
	if err != nil {
		t.Fatalf("SaveBill bill two: %v", err)
	}
	if _, err := env.service.PostBill(ctx, env.actor, companyID, billTwo.ID); err != nil {
		t.Fatalf("PostBill bill two: %v", err)
	}
	partPayment, err := env.service.SaveBillPayment(ctx, env.actor, companyID, ledger.BillPaymentInput{
		ContactID: 501, PaymentType: "vendor", PaymentDate: "2026-05-05", PaidFromAccountID: 401,
		AmountCents: 5000,
		Applications: []ledger.BillPaymentApplicationInput{
			{BillID: billTwo.ID, AmountCents: 5000},
		},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment: %v", err)
	}
	if _, err := env.service.PostBillPayment(ctx, env.actor, companyID, partPayment.ID); err != nil {
		t.Fatalf("PostBillPayment: %v", err)
	}

	const base = "/api/lineledger/companies/juniper-co"
	const source = "Date,Description,Amount\n2026-05-20,Electricity,-100.00\n"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost,
		base+"/bank-statement-imports", source, `{"account_id":401}`, "", http.StatusCreated))
	if len(staged.Lines) != 1 {
		t.Fatalf("statement did not stage one line: %+v", staged)
	}
	importPath := fmt.Sprintf("%s/bank-statement-imports/%d", base, staged.ID)
	env.doJSON(http.MethodPost, importPath+"/matches", `{}`, env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPost, importPath+"/commit", `{}`, env.ownerTok, http.StatusOK)
	lineID := staged.Lines[0].ID

	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatalf("build open-bills router: %v", err)
	}
	web.RegisterBankStatementLineOpenBillRoutes(router, env.policy, env.service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build open-bills mux: %v", err)
	}
	do := func(path, token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	basePath := fmt.Sprintf("%s/bank-statement-lines/%d/open-bills", base, lineID)
	pathFor := func(contactID any) string {
		return fmt.Sprintf("%s?contact_id=%v", basePath, contactID)
	}

	if rec := do(pathFor(501), ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d: %s", rec.Code, rec.Body)
	}
	if rec := do(basePath, env.ownerTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing contact status = %d: %s", rec.Code, rec.Body)
	}
	if rec := do(pathFor("not-a-number"), env.ownerTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid contact status = %d: %s", rec.Code, rec.Body)
	}

	_, vendorsToken := env.createStaffMember(env.company, "Vendors Staff", "open-bills-vendors@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	if rec := do(pathFor(501), vendorsToken); rec.Code != http.StatusForbidden {
		t.Fatalf("vendors-only status = %d: %s", rec.Code, rec.Body)
	}
	_, bankingToken := env.createStaffMember(env.company, "Banking Staff", "open-bills-banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	bankingRec := do(pathFor(501), bankingToken)
	if bankingRec.Code != http.StatusOK {
		t.Fatalf("banking staff status = %d: %s", bankingRec.Code, bankingRec.Body)
	}
	if cache := bankingRec.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}
	bills := decodeBankStatementResponse[[]ledger.BankStatementOpenBillResult](t, bankingRec)
	if len(bills) != 2 || bills[0].ID != billOne.ID || bills[1].ID != billTwo.ID {
		t.Fatalf("open bills = %+v", bills)
	}
	if bills[0].BillNo != "API-100" || bills[0].BillType != "vendor" || bills[0].DueDate != "2026-05-20" || bills[0].OpenBalanceCents != 10000 {
		t.Fatalf("unexpected first bill: %+v", bills[0])
	}
	if bills[1].OpenBalanceCents != 15000 {
		t.Fatalf("partial bill open balance = %d, want 15000", bills[1].OpenBalanceCents)
	}

	// The selector returns exactly id/bill_no/bill_type/due_date/open_balance_cents.
	var rawRows []map[string]json.RawMessage
	if err := json.Unmarshal(bankingRec.Body.Bytes(), &rawRows); err != nil {
		t.Fatalf("decode raw open bills: %v", err)
	}
	wantKeys := map[string]bool{
		"id": true, "bill_no": true, "bill_type": true, "due_date": true, "open_balance_cents": true,
	}
	if len(rawRows) != 2 {
		t.Fatalf("raw rows = %+v", rawRows)
	}
	for _, row := range rawRows {
		if len(row) != len(wantKeys) {
			t.Fatalf("open bill fields = %v, want exactly %v", row, wantKeys)
		}
		for key := range row {
			if !wantKeys[key] {
				t.Fatalf("unexpected open bill field %q in %v", key, row)
			}
		}
	}

	// A contact from another tenant cannot be used to probe this company's line.
	otherCompany := env.saveRecord("companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 9501, "company": otherCompany.Id, "display_name": "Other Vendor",
		"is_vendor": true, "is_active": true,
	})
	if rec := do(pathFor(9501), env.ownerTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cross-tenant contact status = %d: %s", rec.Code, rec.Body)
	}
	if rec := do(fmt.Sprintf("%s/bank-statement-lines/999999/open-bills?contact_id=501", base), env.ownerTok); rec.Code != http.StatusNotFound {
		t.Fatalf("missing line status = %d: %s", rec.Code, rec.Body)
	}

	counts := func() map[string]int {
		t.Helper()
		out := make(map[string]int, 4)
		for _, collection := range []string{
			ledger.CollectionJournalEntries,
			ledger.CollectionJournalLines,
			ledger.CollectionBillPayments,
			ledger.CollectionBillPaymentApplications,
		} {
			records, err := env.app.FindAllRecords(collection)
			if err != nil {
				t.Fatalf("count %s: %v", collection, err)
			}
			out[collection] = len(records)
		}
		return out
	}
	before := counts()
	if rec := do(pathFor(501), env.ownerTok); rec.Code != http.StatusOK {
		t.Fatalf("owner list status = %d: %s", rec.Code, rec.Body)
	}
	after := counts()
	for collection, beforeCount := range before {
		if after[collection] != beforeCount {
			t.Fatalf("%s changed by read-only selector: %d -> %d", collection, beforeCount, after[collection])
		}
	}
}
