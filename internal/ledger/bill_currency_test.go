package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type billFXTestFixture struct {
	env           *journalEnv
	svc           *ledger.Service
	company       *core.Record
	bankCAD       *core.Record
	bankUSD       *core.Record
	apCAD         *core.Record
	taxPayable    *core.Record
	expense1      *core.Record
	expense2      *core.Record
	expenseEUR    *core.Record
	reimbPayable  *core.Record
	vendorCAD     *core.Record
	vendorUSD     *core.Record
	employee      *core.Record
	usdCurrency   ledger.CompanyCurrencyResult
	usdAPAccount  *core.Record
	nextContactID int64
}

func newBillFXTestFixture(t *testing.T, enableUSD bool) *billFXTestFixture {
	t.Helper()
	env := newJournalEnv(t)
	svc := ledger.NewService(env.app, env.access)

	env.company.Set("currency_code", "CAD")
	env.save(env.company, "set company home CAD")

	makeAcc := func(pubID int64, code, name, typ, subtype, normal string, sys bool, curr string) *core.Record {
		rec := core.NewRecord(env.collection(ledger.CollectionAccounts))
		rec.Set("public_id", pubID)
		rec.Set("company", env.company.Id)
		rec.Set("code", code)
		rec.Set("name", name)
		rec.Set("type", typ)
		rec.Set("subtype", subtype)
		rec.Set("normal_balance", normal)
		rec.Set("is_system", sys)
		rec.Set("is_active", true)
		rec.Set("balance_cents", int64(0))
		if curr != "" {
			rec.Set("currency_code", curr)
		}
		env.save(rec, "account "+code)
		return rec
	}

	f := &billFXTestFixture{
		env:           env,
		svc:           svc,
		company:       env.company,
		bankCAD:       makeAcc(7101, "1000", "CAD Chequing", "asset", "bank", "debit", false, ""),
		bankUSD:       makeAcc(7102, "1010", "USD Chequing", "asset", "bank", "debit", false, "USD"),
		apCAD:         makeAcc(7103, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true, ""),
		taxPayable:    makeAcc(7104, "2200", "GST/HST Payable", "liability", "tax_payable", "credit", true, ""),
		reimbPayable:  makeAcc(7105, "2150", "Employee Reimbursements Payable", "liability", "current_liability", "credit", true, ""),
		expense1:      makeAcc(7106, "6000", "Software & Subscriptions", "expense", "expense", "debit", false, ""),
		expense2:      makeAcc(7107, "6010", "Consulting", "expense", "expense", "debit", false, ""),
		expenseEUR:    makeAcc(7108, "6099", "EUR Clearing", "asset", "other_asset", "debit", false, "EUR"),
		nextContactID: 7200,
	}
	// Home AR system account so EnableCompanyCurrency has a clean base code too.
	makeAcc(7109, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true, "")

	f.vendorCAD = f.createContact("Maple Supplies", true, false, "")
	f.vendorUSD = f.createContact("Acme US Corp", true, false, "USD")
	f.employee = f.createContact("Alex Employee", false, true, "")

	if enableUSD {
		res, err := svc.EnableCompanyCurrency(context.Background(), env.actor, env.company.Id, "USD")
		if err != nil {
			t.Fatalf("EnableCompanyCurrency(USD): %v", err)
		}
		f.usdCurrency = res
		apRec, err := env.app.FindFirstRecordByFilter(
			ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": env.company.Id, "id": res.APAccountID},
		)
		if err != nil {
			t.Fatalf("load USD AP control account: %v", err)
		}
		f.usdAPAccount = apRec
	}
	return f
}

func (f *billFXTestFixture) createContact(name string, isVendor, isEmployee bool, currency string) *core.Record {
	f.env.t.Helper()
	f.nextContactID++
	rec := core.NewRecord(f.env.collection(ledger.CollectionContacts))
	rec.Set("public_id", f.nextContactID)
	rec.Set("company", f.company.Id)
	rec.Set("display_name", name)
	rec.Set("is_vendor", isVendor)
	rec.Set("is_employee", isEmployee)
	rec.Set("is_active", true)
	if currency != "" {
		rec.Set("currency_code", currency)
	}
	f.env.save(rec, "contact "+name)
	return rec
}

func (f *billFXTestFixture) reloadAccount(rec *core.Record) *core.Record {
	f.env.t.Helper()
	fresh, err := f.env.app.FindRecordById(ledger.CollectionAccounts, rec.Id)
	if err != nil {
		f.env.t.Fatalf("reload account %s: %v", rec.Id, err)
	}
	return fresh
}

func (f *billFXTestFixture) reloadBillByPublicID(pubID int64) *core.Record {
	f.env.t.Helper()
	rec, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionBills,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": f.company.Id, "id": pubID},
	)
	if err != nil {
		f.env.t.Fatalf("reload bill %d: %v", pubID, err)
	}
	return rec
}

func (f *billFXTestFixture) postedAccountNet(accountID string, foreign bool) int64 {
	f.env.t.Helper()
	expr := "COALESCE(SUM(debit_cents - credit_cents), 0)"
	if foreign {
		expr = "COALESCE(SUM(foreign_debit_cents - foreign_credit_cents), 0)"
	}
	var net int64
	if err := f.env.app.DB().NewQuery(
		"SELECT " + expr + " FROM " + ledger.CollectionJournalLines + " WHERE company = {:company} AND account = {:account} AND is_posted = true",
	).Bind(dbx.Params{"company": f.company.Id, "account": accountID}).Row(&net); err != nil {
		f.env.t.Fatalf("query posted net for account %s: %v", accountID, err)
	}
	return net
}

func (f *billFXTestFixture) countCompanyRecords(collection string) int {
	f.env.t.Helper()
	var n int
	if err := f.env.app.DB().NewQuery(
		"SELECT COUNT(*) FROM " + collection + " WHERE company = {:company}",
	).Bind(dbx.Params{"company": f.company.Id}).Row(&n); err != nil {
		f.env.t.Fatalf("count %s: %v", collection, err)
	}
	return n
}

func (f *billFXTestFixture) assertIntegrityAndAudit() {
	f.env.t.Helper()
	rep, err := ledger.CheckIntegrity(context.Background(), f.env.app, f.company.Id)
	if err != nil || !rep.OK {
		f.env.t.Fatalf("CheckIntegrity failed: ok=%v issues=%+v err=%v", rep.OK, rep.Issues, err)
	}
	auditRep, err := audit.Verify(f.env.app, f.company.Id)
	if err != nil || !auditRep.OK {
		f.env.t.Fatalf("audit.Verify failed: ok=%v rep=%+v err=%v", auditRep.OK, auditRep, err)
	}
}

func TestForeignBillAuthAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	env := f.env

	// Seed a USD rate for company A.
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.35",
		RateDate:  "2026-03-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed USD rate: %v", err)
	}

	// 1. Live Purchasing auth: staff without Vendors section is rejected; staff with Vendors section is allowed until revoked.
	createCustomStaff := func(email string, sections []string) (*access.Principal, *core.Record) {
		staff := env.createStaff(email)
		env.acceptCurrentLegal(staff)
		mem := core.NewRecord(env.collection(auth.CollectionCompanyMembers))
		mem.Set("company", f.company.Id)
		mem.Set("user", staff.Id)
		mem.Set("role", string(auth.RoleCustom))
		mem.Set("sections", sections)
		mem.Set("active", true)
		env.save(mem, "membership "+email)
		principal, err := env.access.ResolvePrincipal(env.app, staff)
		if err != nil {
			t.Fatalf("ResolvePrincipal(%s): %v", email, err)
		}
		return principal, mem
	}
	customersOnlyPrincipal, _ := createCustomStaff("custonly@example.test", []string{string(auth.SectionCustomers)})
	vendorsPrincipal, vendorsMembership := createCustomStaff("vendors@example.test", []string{string(auth.SectionVendors)})
	readOnlyKey, err := access.NewAPIKeyPrincipal(env.app, "key-bills-read", f.company.Id, []string{"bills:read"})
	if err != nil {
		t.Fatalf("NewAPIKeyPrincipal: %v", err)
	}

	billIn := ledger.BillInput{
		ContactID:    int64(f.vendorUSD.GetFloat("public_id")),
		BillNo:       "AUTH-USD-1",
		BillDate:     "2026-03-10",
		DueDate:      "2026-04-09",
		CurrencyCode: "USD",
		Lines:        []ledger.DocumentLineInput{{AccountID: 7106, Description: "Hosting", Quantity: "1", UnitPriceCents: 10000}},
	}
	if _, err := f.svc.SaveBill(ctx, nil, f.company.Id, billIn); err == nil {
		t.Fatal("expected SaveBill to reject nil actor")
	}
	if _, err := f.svc.SaveBill(ctx, customersOnlyPrincipal, f.company.Id, billIn); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden for Customers-only staff, got %v", err)
	}
	if _, err := f.svc.SaveBill(ctx, readOnlyKey, f.company.Id, billIn); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for bills:read API key, got %v", err)
	}
	if _, err := f.svc.EnableCompanyCurrency(ctx, vendorsPrincipal, f.company.Id, "EUR"); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected EnableCompanyCurrency to reject Vendors-only staff without Settings section, got %v", err)
	}

	draft, err := f.svc.SaveBill(ctx, vendorsPrincipal, f.company.Id, billIn)
	if err != nil {
		t.Fatalf("SaveBill with Vendors staff: %v", err)
	}

	// Revoke membership live -> PostBill must fail closed.
	vendorsMembership.Set("active", false)
	env.save(vendorsMembership, "revoke vendors staff")
	if _, err := f.svc.PostBill(ctx, vendorsPrincipal, f.company.Id, draft.ID); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied after live membership revocation on PostBill, got %v", err)
	}

	// Post with owner, then verify cross-tenant isolation.
	posted, err := f.svc.PostBill(ctx, env.actor, f.company.Id, draft.ID)
	if err != nil {
		t.Fatalf("PostBill with owner: %v", err)
	}

	// 2. Tenant B does NOT have USD enabled and does NOT have a USD rate.
	// Tenant A's company_currencies and manual USD rate MUST NOT leak into Tenant B.
	companyB := env.createCompany("Tenant B FX Ltd", "tenant-b-fx")
	staffB := env.createStaff("tenantb@example.test")
	env.acceptCurrentLegal(staffB)
	env.addMembership(companyB, staffB)
	actorB, err := env.access.ResolvePrincipal(env.app, staffB)
	if err != nil {
		t.Fatalf("ResolvePrincipal(staffB): %v", err)
	}
	makeAccB := func(pubID int64, code, name, typ, subtype, normal string, sys bool) *core.Record {
		rec := core.NewRecord(env.collection(ledger.CollectionAccounts))
		rec.Set("public_id", pubID)
		rec.Set("company", companyB.Id)
		rec.Set("code", code)
		rec.Set("name", name)
		rec.Set("type", typ)
		rec.Set("subtype", subtype)
		rec.Set("normal_balance", normal)
		rec.Set("is_system", sys)
		rec.Set("is_active", true)
		rec.Set("balance_cents", int64(0))
		env.save(rec, "companyB account "+code)
		return rec
	}
	makeAccB(8101, "1100", "AR B", "asset", "accounts_receivable", "debit", true)
	makeAccB(8102, "2000", "AP B", "liability", "accounts_payable", "credit", true)
	makeAccB(8103, "6000", "Expense B", "expense", "expense", "debit", false)

	vendorB := core.NewRecord(env.collection(ledger.CollectionContacts))
	vendorB.Set("public_id", 8201)
	vendorB.Set("company", companyB.Id)
	vendorB.Set("display_name", "Vendor B USD")
	vendorB.Set("is_vendor", true)
	vendorB.Set("is_active", true)
	vendorB.Set("currency_code", "USD")
	env.save(vendorB, "vendor B")

	// Cross-tenant VoidBill attempt must fail.
	if _, err := f.svc.VoidBill(ctx, actorB, f.company.Id, posted.ID); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on cross-tenant VoidBill, got %v", err)
	}
	if _, err := f.svc.VoidBill(ctx, actorB, companyB.Id, posted.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("expected ErrDocumentNotFound when company B targets company A bill public_id, got %v", err)
	}

	// Tenant B saves a USD bill (inherits vendor B's USD currency), but posting MUST fail:
	// Tenant A's company_currencies(USD) cannot leak into Tenant B.
	draftB, err := f.svc.SaveBill(ctx, actorB, companyB.Id, ledger.BillInput{
		ContactID: 8201,
		BillNo:    "B-USD-1",
		BillDate:  "2026-03-10",
		DueDate:   "2026-04-09",
		Lines:     []ledger.DocumentLineInput{{AccountID: 8103, Description: "Service", Quantity: "1", UnitPriceCents: 5000}},
	})
	if err != nil {
		t.Fatalf("Tenant B SaveBill: %v", err)
	}
	if draftB.CurrencyCode != "USD" {
		t.Fatalf("draftB.CurrencyCode = %q, want USD", draftB.CurrencyCode)
	}
	if _, err := f.svc.PostBill(ctx, actorB, companyB.Id, draftB.ID); !errors.Is(err, ledger.ErrMissingControlAccount) {
		t.Fatalf("Tenant B PostBill without own USD currency: err = %v, want ErrMissingControlAccount", err)
	}

	// Even after Tenant B enables USD, Tenant A's tenant-scoped manual rate MUST NOT leak into Tenant B.
	if _, err := f.svc.EnableCompanyCurrency(ctx, actorB, companyB.Id, "USD"); err != nil {
		t.Fatalf("Tenant B EnableCompanyCurrency(USD): %v", err)
	}
	if _, err := f.svc.PostBill(ctx, actorB, companyB.Id, draftB.ID); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("Tenant B PostBill without rate: err = %v, want ErrMissingExchangeRate (tenant A rate leaked!)", err)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillCurrencyDerivationAndValidation(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorCADID := int64(f.vendorCAD.GetFloat("public_id"))
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	empID := int64(f.employee.GetFloat("public_id"))

	// 1. Omitting CurrencyCode on a USD vendor inherits "USD".
	inherited, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "DERIVE-1",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Cloud", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill inherit USD: %v", err)
	}
	if inherited.CurrencyCode != "USD" || inherited.FXRate != "" || inherited.HomeTotalCents != nil {
		t.Fatalf("unexpected inherited draft: %+v", inherited)
	}

	// 2. Explicit lowercase currency + override fx_rate normalized.
	explicit, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID:    vendorCADID,
		BillNo:       "DERIVE-2",
		BillDate:     "2026-03-01",
		DueDate:      "2026-03-31",
		CurrencyCode: " usd ",
		FXRate:       "1.35000000",
		Lines:        []ledger.DocumentLineInput{{AccountID: 7106, Description: "Override", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill explicit USD: %v", err)
	}
	if explicit.CurrencyCode != "USD" || explicit.FXRate != "1.35" {
		t.Fatalf("expected USD / 1.35, got %q / %q", explicit.CurrencyCode, explicit.FXRate)
	}

	// 3. Explicit home currency ("CAD") normalizes to "" (home) and forbids fx_rate.
	homeExplicit, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID:    vendorCADID,
		BillNo:       "DERIVE-HOME",
		BillDate:     "2026-03-01",
		DueDate:      "2026-03-31",
		CurrencyCode: "cad",
		Lines:        []ledger.DocumentLineInput{{AccountID: 7106, Description: "Local", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill explicit CAD: %v", err)
	}
	if homeExplicit.CurrencyCode != "" {
		t.Fatalf("home bill CurrencyCode = %q, want empty", homeExplicit.CurrencyCode)
	}

	// 4. Draft update switching from USD vendor to CAD vendor derives home currency.
	updatedToHome, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ID:        inherited.ID,
		ContactID: vendorCADID,
		BillNo:    "DERIVE-1",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Switched local", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill switch vendor to home: %v", err)
	}
	if updatedToHome.CurrencyCode != "" || updatedToHome.FXRate != "" {
		t.Fatalf("switched draft still carries FX: curr=%q rate=%q", updatedToHome.CurrencyCode, updatedToHome.FXRate)
	}

	// 5. Validation rejections (fail closed).
	badCases := []struct {
		name  string
		input ledger.BillInput
		want  error
	}{
		{
			name: "zero-decimal currency JPY rejected",
			input: ledger.BillInput{
				ContactID: vendorCADID, BillDate: "2026-03-01", CurrencyCode: "JPY",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidDocument,
		},
		{
			name: "unknown currency ZZZ rejected",
			input: ledger.BillInput{
				ContactID: vendorCADID, BillDate: "2026-03-01", CurrencyCode: "ZZZ",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidDocument,
		},
		{
			name: "home bill cannot set fx_rate",
			input: ledger.BillInput{
				ContactID: vendorCADID, BillDate: "2026-03-01", CurrencyCode: "CAD", FXRate: "1.35",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidDocument,
		},
		{
			name: "negative fx_rate rejected",
			input: ledger.BillInput{
				ContactID: vendorUSDID, BillDate: "2026-03-01", CurrencyCode: "USD", FXRate: "-1.35",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidExchangeRate,
		},
		{
			name: "zero fx_rate rejected",
			input: ledger.BillInput{
				ContactID: vendorUSDID, BillDate: "2026-03-01", CurrencyCode: "USD", FXRate: "0",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidExchangeRate,
		},
		{
			name: "9-decimal fx_rate rejected",
			input: ledger.BillInput{
				ContactID: vendorUSDID, BillDate: "2026-03-01", CurrencyCode: "USD", FXRate: "1.123456789",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidExchangeRate,
		},
		{
			name: "employee reimbursement rejects fx_rate",
			input: ledger.BillInput{
				ContactID: empID, BillType: "employee_reimbursement", BillDate: "2026-03-01", FXRate: "1.35",
				Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidDocument,
		},
		{
			name: "EUR line account on USD bill rejected",
			input: ledger.BillInput{
				ContactID: vendorUSDID, BillDate: "2026-03-01", CurrencyCode: "USD",
				Lines: []ledger.DocumentLineInput{{AccountID: 7108, Quantity: "1", UnitPriceCents: 1000}},
			},
			want: ledger.ErrInvalidDocument,
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, tc.input); !errors.Is(err, tc.want) {
				t.Fatalf("SaveBill(%s): err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestForeignBillMissingOrMiswiredControlAccountRollsBack(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, false) // USD NOT enabled yet!
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	vendorCADID := int64(f.vendorCAD.GetFloat("public_id"))

	// Seed a valid rate so control-account resolution is the failure trigger.
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.35",
		RateDate:  "2026-03-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate: %v", err)
	}

	draft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "NO-CONTROL-1",
		BillDate:  "2026-03-05",
		DueDate:   "2026-04-04",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Tooling", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill: %v", err)
	}

	// 1. Missing company_currencies row -> fails with ErrMissingControlAccount and rolls back completely.
	jeBefore := f.countCompanyRecords(ledger.CollectionJournalEntries)
	auditBefore := f.countCompanyRecords(audit.CollectionAuditRows)
	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID); !errors.Is(err, ledger.ErrMissingControlAccount) || !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("PostBill without USD currency: err = %v, want ErrMissingControlAccount+ErrInvalidDocument", err)
	}
	reloaded := f.reloadBillByPublicID(draft.ID)
	if reloaded.GetString("status") != "draft" || reloaded.GetString("journal_entry") != "" ||
		reloaded.GetString("fx_rate") != "" || reloaded.GetBool("has_home_total_cents") {
		t.Fatalf("failed PostBill mutated bill record: status=%q je=%q rate=%q hasHome=%v",
			reloaded.GetString("status"), reloaded.GetString("journal_entry"),
			reloaded.GetString("fx_rate"), reloaded.GetBool("has_home_total_cents"))
	}
	if f.countCompanyRecords(ledger.CollectionJournalEntries) != jeBefore || f.countCompanyRecords(audit.CollectionAuditRows) != auditBefore {
		t.Fatalf("failed PostBill leaked JE or audit rows")
	}

	// 2. Miswired company_currencies row (pointing to home AP instead of USD AP) -> fails closed!
	ccCol := f.env.collection(ledger.CollectionCompanyCurrencies)
	ccRec := core.NewRecord(ccCol)
	ccRec.Set("company", f.company.Id)
	ccRec.Set("currency_code", "USD")
	ccRec.Set("is_home", false)
	ccRec.Set("is_active", true)
	ccRec.Set("ap_account", f.apCAD.Id) // WRONG: home AP (currency_code == "")
	f.env.save(ccRec, "miswired company_currencies")

	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID); !errors.Is(err, ledger.ErrMissingControlAccount) {
		t.Fatalf("PostBill with home AP wired to USD: err = %v, want ErrMissingControlAccount", err)
	}

	// 3. Miswired to wrong-currency EUR AP account -> fails closed!
	eurAP := core.NewRecord(f.env.collection(ledger.CollectionAccounts))
	eurAP.Set("public_id", 7190)
	eurAP.Set("company", f.company.Id)
	eurAP.Set("code", "2000-EUR")
	eurAP.Set("name", "Accounts Payable (EUR)")
	eurAP.Set("type", "liability")
	eurAP.Set("subtype", "accounts_payable")
	eurAP.Set("normal_balance", "credit")
	eurAP.Set("currency_code", "EUR")
	eurAP.Set("is_system", true)
	eurAP.Set("is_active", true)
	eurAP.Set("balance_cents", int64(0))
	f.env.save(eurAP, "EUR AP")
	ccRec.Set("ap_account", eurAP.Id)
	f.env.save(ccRec, "miswired EUR AP")

	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID); !errors.Is(err, ledger.ErrMissingControlAccount) {
		t.Fatalf("PostBill with EUR AP wired to USD: err = %v, want ErrMissingControlAccount", err)
	}

	// 4. Wire a valid USD AP account with code "1999-USD" (alphabetically BEFORE home AP "2000"):
	//    - Home CAD bill MUST still credit home AP "2000", NEVER "1999-USD".
	//    - Foreign USD bill MUST credit "1999-USD".
	usdAP := core.NewRecord(f.env.collection(ledger.CollectionAccounts))
	usdAP.Set("public_id", 7191)
	usdAP.Set("company", f.company.Id)
	usdAP.Set("code", "1999-USD")
	usdAP.Set("name", "Accounts Payable (USD)")
	usdAP.Set("type", "liability")
	usdAP.Set("subtype", "accounts_payable")
	usdAP.Set("normal_balance", "credit")
	usdAP.Set("currency_code", "USD")
	usdAP.Set("is_system", true)
	usdAP.Set("is_active", true)
	usdAP.Set("balance_cents", int64(0))
	f.env.save(usdAP, "early-code USD AP")
	ccRec.Set("ap_account", usdAP.Id)
	f.env.save(ccRec, "wire valid USD AP")

	// Home CAD bill must pick home AP "2000", NOT "1999-USD"!
	homeDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorCADID,
		BillNo:    "HOME-VS-EARLY-USD",
		BillDate:  "2026-03-05",
		DueDate:   "2026-04-04",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Local", Quantity: "1", UnitPriceCents: 4000}},
	})
	if err != nil {
		t.Fatalf("SaveBill home: %v", err)
	}
	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, homeDraft.ID); err != nil {
		t.Fatalf("PostBill home: %v", err)
	}
	if got := int64(f.reloadAccount(f.apCAD).GetFloat("balance_cents")); got != 4000 {
		t.Fatalf("home AP balance = %d, want 4000", got)
	}
	if got := int64(f.reloadAccount(usdAP).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("USD AP balance = %d, want 0 after home bill", got)
	}

	// Foreign USD bill must credit "1999-USD"!
	postedUSD, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID)
	if err != nil {
		t.Fatalf("PostBill USD: %v", err)
	}
	if postedUSD.HomeTotalCents == nil || *postedUSD.HomeTotalCents != 13500 {
		t.Fatalf("postedUSD.HomeTotalCents = %v, want 13500", postedUSD.HomeTotalCents)
	}
	if got := int64(f.reloadAccount(usdAP).GetFloat("balance_cents")); got != 13500 {
		t.Fatalf("USD AP balance = %d, want 13500", got)
	}
	if got := int64(f.reloadAccount(f.apCAD).GetFloat("balance_cents")); got != 4000 {
		t.Fatalf("home AP balance = %d, want 4000 unchanged", got)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillRateResolutionOverrideAndMissingRateRollback(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))

	// Seed a future rate (2026-03-15) only -> posting on 2026-03-10 must fail closed!
	if _, err := ledger.UpsertSharedProviderExchangeRate(f.env.app, "USD", "CAD", "1.40", "2026-03-15", "boc", time.Now().UTC()); err != nil {
		t.Fatalf("seed future rate: %v", err)
	}

	draft1, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "RATE-MISS-1",
		BillDate:  "2026-03-10",
		DueDate:   "2026-04-09",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "SaaS", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill draft1: %v", err)
	}

	jeBefore := f.countCompanyRecords(ledger.CollectionJournalEntries)
	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft1.ID); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("PostBill before rate_date: err = %v, want ErrMissingExchangeRate", err)
	}
	if f.reloadBillByPublicID(draft1.ID).GetString("status") != "draft" || f.countCompanyRecords(ledger.CollectionJournalEntries) != jeBefore {
		t.Fatal("missing-rate PostBill did not roll back cleanly")
	}

	// Saved override on draft posts even with NO stored rate on/before bill_date!
	draftOverride, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "RATE-OVR-1",
		BillDate:  "2026-03-10",
		DueDate:   "2026-04-09",
		FXRate:    "1.325",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Override", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill override: %v", err)
	}
	postedOverride, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draftOverride.ID)
	if err != nil {
		t.Fatalf("PostBill override: %v", err)
	}
	if postedOverride.FXRate != "1.325" || postedOverride.HomeTotalCents == nil || *postedOverride.HomeTotalCents != 13250 {
		t.Fatalf("unexpected override posted bill: %+v", postedOverride)
	}

	// Seed shared API rate on 2026-03-05 (1.34) AND tenant manual override on 2026-03-05 (1.36).
	// Tenant manual override must win over shared API rate on/before 2026-03-10!
	if _, err := ledger.UpsertSharedProviderExchangeRate(f.env.app, "USD", "CAD", "1.34", "2026-03-05", "boc", time.Now().UTC()); err != nil {
		t.Fatalf("seed shared rate: %v", err)
	}
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.36",
		RateDate:  "2026-03-05",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed tenant manual rate: %v", err)
	}

	postedStored, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft1.ID)
	if err != nil {
		t.Fatalf("PostBill stored rate: %v", err)
	}
	if postedStored.FXRate != "1.36" || postedStored.HomeTotalCents == nil || *postedStored.HomeTotalCents != 13600 {
		t.Fatalf("expected stored manual rate 1.36 / 13600, got %+v", postedStored)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPostTaxRoundingPlugAndVoidReversal(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))

	// Rate = 1.335
	// Lines:
	//   - Account 7106 (Expense 1): 2 lines of 500 + 501 = 1001 foreign cents (grouped!) -> 1001 * 1.335 = 1336.335 -> 1336
	//   - Account 7107 (Expense 2): 1 line of 1001 foreign cents -> 1001 * 1.335 = 1336.335 -> 1336
	//   - Tax (across lines): 101 foreign cents -> 101 * 1.335 = 134.835 -> 135
	// Sum of un-plugged debit homes: 1336 + 1336 + 135 = 2807
	// Total foreign: 1001 + 1001 + 101 = 2103
	// Control home: 2103 * 1.335 = 2807.505 -> 2808!
	// Rounding plug = +1 cent!
	// Expense 1 (1336) and Expense 2 (1336) tie for largest; earliest leg (Expense 1) gets the +1 plug -> 1337!
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.335",
		RateDate:  "2026-03-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate 1.335: %v", err)
	}

	draft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "FX-ROUND-1",
		BillDate:  "2026-03-02",
		DueDate:   "2026-04-01",
		Lines: []ledger.DocumentLineInput{
			{AccountID: 7106, Description: "Seat A", Quantity: "1", UnitPriceCents: 500, LineTaxCents: 25},
			{AccountID: 7106, Description: "Seat B", Quantity: "1", UnitPriceCents: 501, LineTaxCents: 25},
			{AccountID: 7107, Description: "Advisory", Quantity: "1", UnitPriceCents: 1001, LineTaxCents: 51},
		},
	})
	if err != nil {
		t.Fatalf("SaveBill: %v", err)
	}
	if draft.SubtotalCents != 2002 || draft.TaxCents != 101 || draft.TotalCents != 2103 || draft.CurrencyCode != "USD" {
		t.Fatalf("unexpected draft totals: %+v", draft)
	}

	posted, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID)
	if err != nil {
		t.Fatalf("PostBill: %v", err)
	}
	if posted.Status != "posted" || posted.CurrencyCode != "USD" || posted.FXRate != "1.335" ||
		posted.HomeTotalCents == nil || *posted.HomeTotalCents != 2808 || posted.JournalEntryID <= 0 {
		t.Fatalf("unexpected posted bill: %+v", posted)
	}

	// Verify exact journal lines: home balanced (2808 == 2808), foreign balanced (2103 == 2103),
	// grouped Expense 1 got +1 plug (1337) and joined description "Seat A; Seat B".
	jLines := f.env.loadJournalLinesForEntry(f.company.Id, posted.JournalEntryID)
	if len(jLines) != 4 {
		t.Fatalf("journal lines = %d, want 4 (exp1, exp2, tax, usdAP)", len(jLines))
	}
	type wantLine struct {
		accID   string
		debit   int64
		credit  int64
		fDebit  int64
		fCredit int64
		memo    string
	}
	wants := []wantLine{
		{f.expense1.Id, 1337, 0, 1001, 0, "Seat A; Seat B"},
		{f.expense2.Id, 1336, 0, 1001, 0, "Advisory"},
		{f.taxPayable.Id, 135, 0, 101, 0, "Input tax credit"},
		{f.usdAPAccount.Id, 0, 2808, 0, 2103, "Bill FX-ROUND-1"},
	}
	var sumHomeDr, sumHomeCr, sumFxDr, sumFxCr int64
	for i, w := range wants {
		ln := jLines[i]
		dr := int64(ln.GetFloat("debit_cents"))
		cr := int64(ln.GetFloat("credit_cents"))
		fDr := int64(ln.GetFloat("foreign_debit_cents"))
		fCr := int64(ln.GetFloat("foreign_credit_cents"))
		if ln.GetString("account") != w.accID || dr != w.debit || cr != w.credit ||
			fDr != w.fDebit || fCr != w.fCredit ||
			ln.GetString("currency_code") != "USD" || ln.GetString("fx_rate") != "1.335" ||
			ln.GetString("memo") != w.memo {
			t.Fatalf("line[%d] = acc=%s dr=%d cr=%d fDr=%d fCr=%d cc=%q rate=%q memo=%q; want %+v",
				i, ln.GetString("account"), dr, cr, fDr, fCr,
				ln.GetString("currency_code"), ln.GetString("fx_rate"), ln.GetString("memo"), w)
		}
		sumHomeDr += dr
		sumHomeCr += cr
		sumFxDr += fDr
		sumFxCr += fCr
	}
	if sumHomeDr != 2808 || sumHomeCr != 2808 || sumFxDr != 2103 || sumFxCr != 2103 {
		t.Fatalf("totals mismatch: home=(%d,%d) fx=(%d,%d)", sumHomeDr, sumHomeCr, sumFxDr, sumFxCr)
	}
	if jLines[3].GetString("contact") != f.vendorUSD.Id {
		t.Fatalf("AP control line missing vendor contact link")
	}

	// Verify account balance caches: home AP untouched (0), USD AP = 2808, Exp1 = 1337, Exp2 = 1336, Tax = -135 (credit-normal).
	if got := int64(f.reloadAccount(f.apCAD).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("home AP balance = %d, want 0", got)
	}
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 2808 {
		t.Fatalf("USD AP balance = %d, want 2808", got)
	}
	if got := int64(f.reloadAccount(f.expense1).GetFloat("balance_cents")); got != 1337 {
		t.Fatalf("expense1 balance = %d, want 1337", got)
	}
	if got := int64(f.reloadAccount(f.expense2).GetFloat("balance_cents")); got != 1336 {
		t.Fatalf("expense2 balance = %d, want 1336", got)
	}
	if got := int64(f.reloadAccount(f.taxPayable).GetFloat("balance_cents")); got != -135 {
		t.Fatalf("taxPayable balance = %d, want -135", got)
	}
	f.assertIntegrityAndAudit()

	// Change the stored USD->CAD exchange rate to 1.50 AFTER posting!
	// VoidBill MUST reverse exact original amounts & locked rate 1.335 (NEVER 1.50!).
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.50",
		RateDate:  "2026-03-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("update rate to 1.50: %v", err)
	}

	voided, err := f.svc.VoidBill(ctx, f.env.actor, f.company.Id, posted.ID)
	if err != nil {
		t.Fatalf("VoidBill: %v", err)
	}
	if voided.Status != "voided" || voided.CurrencyCode != "USD" || voided.FXRate != "1.335" ||
		voided.HomeTotalCents == nil || *voided.HomeTotalCents != 2808 || voided.TotalCents != 2103 {
		t.Fatalf("voided bill lost locked FX fields: %+v", voided)
	}

	// Verify reversal JE mirrors every line exactly (home + foreign swapped, rate 1.335 preserved).
	origJE, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": f.company.Id, "id": posted.JournalEntryID},
	)
	if err != nil {
		t.Fatalf("load orig JE: %v", err)
	}
	revID := origJE.GetString("reversed_by_entry")
	if revID == "" || origJE.GetString("voided_at") == "" {
		t.Fatalf("orig JE not marked voided/reversed: reversed_by=%q voided_at=%q", revID, origJE.GetString("voided_at"))
	}
	revJE, err := f.env.app.FindRecordById(ledger.CollectionJournalEntries, revID)
	if err != nil {
		t.Fatalf("load reversal JE: %v", err)
	}
	if revJE.GetString("reverses_entry") != origJE.Id {
		t.Fatalf("revJE.reverses_entry = %q, want %q", revJE.GetString("reverses_entry"), origJE.Id)
	}
	revLines := f.env.loadJournalLinesForEntry(f.company.Id, int64(revJE.GetFloat("public_id")))
	if len(revLines) != len(jLines) {
		t.Fatalf("reversal lines = %d, want %d", len(revLines), len(jLines))
	}
	for i, origLn := range jLines {
		revLn := revLines[i]
		if revLn.GetString("account") != origLn.GetString("account") ||
			int64(revLn.GetFloat("debit_cents")) != int64(origLn.GetFloat("credit_cents")) ||
			int64(revLn.GetFloat("credit_cents")) != int64(origLn.GetFloat("debit_cents")) ||
			int64(revLn.GetFloat("foreign_debit_cents")) != int64(origLn.GetFloat("foreign_credit_cents")) ||
			int64(revLn.GetFloat("foreign_credit_cents")) != int64(origLn.GetFloat("foreign_debit_cents")) ||
			revLn.GetString("currency_code") != "USD" ||
			revLn.GetString("fx_rate") != "1.335" ||
			revLn.GetString("contact") != origLn.GetString("contact") {
			t.Fatalf("reversal line[%d] mismatch against original line", i)
		}
	}

	// Every account must net back to 0 in BOTH home cents AND foreign cents!
	for _, acc := range []*core.Record{f.expense1, f.expense2, f.taxPayable, f.usdAPAccount, f.apCAD} {
		if got := int64(f.reloadAccount(acc).GetFloat("balance_cents")); got != 0 {
			t.Fatalf("account %s balance_cents = %d, want 0 after void", acc.GetString("code"), got)
		}
		if got := f.postedAccountNet(acc.Id, false); got != 0 {
			t.Fatalf("account %s home net = %d, want 0 after void", acc.GetString("code"), got)
		}
		if got := f.postedAccountNet(acc.Id, true); got != 0 {
			t.Fatalf("account %s foreign net = %d, want 0 after void", acc.GetString("code"), got)
		}
	}

	// Double-void fails closed.
	if _, err := f.svc.VoidBill(ctx, f.env.actor, f.company.Id, posted.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("double VoidBill: err = %v, want ErrDocumentConflict", err)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillIdempotencyAndDoublePostProtection(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))

	in := ledger.BillInput{
		ContactID:      vendorUSDID,
		BillNo:         "IDEM-USD-1",
		BillDate:       "2026-03-01",
		DueDate:        "2026-03-31",
		CurrencyCode:   "USD",
		FXRate:         "1.35",
		IdempotencyKey: "save-usd-bill-key-1",
		Lines:          []ledger.DocumentLineInput{{AccountID: 7106, Description: "Plan", Quantity: "1", UnitPriceCents: 10000}},
	}

	first, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, in)
	if err != nil {
		t.Fatalf("first SaveBill: %v", err)
	}
	if first.Replayed {
		t.Fatal("first SaveBill should not be marked Replayed")
	}

	replayed, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, in)
	if err != nil {
		t.Fatalf("replayed SaveBill: %v", err)
	}
	if !replayed.Replayed || replayed.ID != first.ID || replayed.CurrencyCode != "USD" || replayed.FXRate != "1.35" {
		t.Fatalf("unexpected replayed result: %+v", replayed)
	}
	if got := f.countCompanyRecords(ledger.CollectionBills); got != 1 {
		t.Fatalf("bills count = %d, want 1 after idempotent replay", got)
	}

	mutated := in
	mutated.FXRate = "1.36"
	if _, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, mutated); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("mutated replay err = %v, want ErrV1IdempotencyClash", err)
	}

	// Post once, then post again. Laravel BillController::post reposts in place,
	// so the second call keeps the same journal instead of inserting another.
	posted, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, first.ID)
	if err != nil {
		t.Fatalf("PostBill: %v", err)
	}
	jeAfterPost := f.countCompanyRecords(ledger.CollectionJournalEntries)
	again, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, first.ID)
	if err != nil {
		t.Fatalf("second PostBill err = %v", err)
	}
	if again.JournalEntryID != posted.JournalEntryID || f.countCompanyRecords(ledger.CollectionJournalEntries) != jeAfterPost {
		t.Fatalf("second PostBill journal = %d count changed from %d", again.JournalEntryID, jeAfterPost)
	}

	f.assertIntegrityAndAudit()
}

func TestHomeOnlyBillPaymentPathsFailClosedOnForeignBills(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	vendorCADID := int64(f.vendorCAD.GetFloat("public_id"))

	// Create and post one USD bill and one home CAD bill.
	usdDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID,
		BillNo:    "PAY-BLOCK-USD",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		FXRate:    "1.30",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Foreign", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill USD: %v", err)
	}
	usdBill, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, usdDraft.ID)
	if err != nil {
		t.Fatalf("PostBill USD: %v", err)
	}

	cadDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorCADID,
		BillNo:    "PAY-OK-CAD",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Home", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill CAD: %v", err)
	}
	cadBill, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, cadDraft.ID)
	if err != nil {
		t.Fatalf("PostBill CAD: %v", err)
	}

	// 1. Standalone SaveBillPayment with explicit home currency (CAD) targeting a USD bill -> fails closed (mixed currency)!
	if _, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentDate:       "2026-03-15",
		PaidFromAccountID: 7101, // CAD bank
		CurrencyCode:      "CAD",
		AmountCents:       10000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: usdBill.ID, AmountCents: 10000}},
	}); !errors.Is(err, ledger.ErrUnsupportedForeignBillPayment) || !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("SaveBillPayment CAD payment on USD bill: err = %v, want ErrUnsupportedForeignBillPayment+ErrInvalidDocument", err)
	}

	// 2. Standalone SaveBillPayment from a foreign USD bank account -> fails closed!
	if _, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorCADID,
		PaymentDate:       "2026-03-15",
		PaidFromAccountID: 7102, // USD bank
		AmountCents:       10000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: cadBill.ID, AmountCents: 10000}},
	}); !errors.Is(err, ledger.ErrUnsupportedForeignBillPayment) {
		t.Fatalf("SaveBillPayment from USD bank: err = %v, want ErrUnsupportedForeignBillPayment", err)
	}

	// 3. Standalone PostBillPayment on a pre-existing/seeded draft payment targeting the USD bill -> fails closed with rollback!
	bpCol := f.env.collection(ledger.CollectionBillPayments)
	bpaCol := f.env.collection(ledger.CollectionBillPaymentApplications)
	usdBillRec := f.reloadBillByPublicID(usdBill.ID)

	seededPay := core.NewRecord(bpCol)
	seededPay.Set("public_id", 7901)
	seededPay.Set("company", f.company.Id)
	seededPay.Set("contact", f.vendorUSD.Id)
	seededPay.Set("payment_type", "vendor")
	seededPay.Set("payment_no", "PAY-SEEDED-USD")
	seededPay.Set("payment_date", "2026-03-15")
	seededPay.Set("paid_from_account", f.bankCAD.Id)
	seededPay.Set("amount_cents", int64(10000))
	seededPay.Set("status", "draft")
	f.env.save(seededPay, "seeded draft bill payment")

	seededApp := core.NewRecord(bpaCol)
	seededApp.Set("public_id", 7902)
	seededApp.Set("company", f.company.Id)
	seededApp.Set("bill_payment", seededPay.Id)
	seededApp.Set("bill", usdBillRec.Id)
	seededApp.Set("amount_cents", int64(10000))
	f.env.save(seededApp, "seeded bill payment app")

	jeBefore := f.countCompanyRecords(ledger.CollectionJournalEntries)
	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, 7901); !errors.Is(err, ledger.ErrUnsupportedForeignBillPayment) {
		t.Fatalf("PostBillPayment on seeded USD bill app: err = %v, want ErrUnsupportedForeignBillPayment", err)
	}
	if f.countCompanyRecords(ledger.CollectionJournalEntries) != jeBefore {
		t.Fatal("failed PostBillPayment leaked a journal entry")
	}
	usdBillAfter := f.reloadBillByPublicID(usdBill.ID)
	if usdBillAfter.GetString("status") != "posted" || int64(usdBillAfter.GetFloat("amount_paid_cents")) != 0 {
		t.Fatalf("USD bill mutated by failed PostBillPayment: status=%q paid=%v",
			usdBillAfter.GetString("status"), usdBillAfter.GetFloat("amount_paid_cents"))
	}

	// 5. Bank statement ListBankStatementLineOpenBills & RecordBankStatementLine MUST refuse the foreign USD bill!
	impCol := f.env.collection(ledger.CollectionBankStatementImports)
	impRec := core.NewRecord(impCol)
	impRec.Set("public_id", 7910)
	impRec.Set("company", f.company.Id)
	impRec.Set("account", f.bankCAD.Id)
	impRec.Set("original_filename", "cad-march.csv")
	impRec.Set("source_format", "csv")
	impRec.Set("source_sha256", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	impRec.Set("status", ledger.BankStatementImportStatusCommitted)
	impRec.Set("line_count", 1)
	f.env.save(impRec, "committed CAD import")

	stmtLineCol := f.env.collection(ledger.CollectionBankStatementLines)
	stmtLine := core.NewRecord(stmtLineCol)
	stmtLine.Set("public_id", 7911)
	stmtLine.Set("company", f.company.Id)
	stmtLine.Set("bank_statement_import", impRec.Id)
	stmtLine.Set("account", f.bankCAD.Id)
	stmtLine.Set("line_order", 1)
	stmtLine.Set("txn_date", "2026-03-15")
	stmtLine.Set("description", "Wire to Acme US Corp")
	stmtLine.Set("amount_cents", int64(-10000))
	stmtLine.Set("fingerprint", "fp-usd-block-1")
	stmtLine.Set("match_status", ledger.StatementLineMatchStatusUnmatched)
	f.env.save(stmtLine, "CAD statement outflow")

	// Open bills for USD vendor on CAD statement must be empty (USD bill filtered out!).
	openForUSD, err := f.svc.ListBankStatementLineOpenBills(ctx, f.env.actor, f.company.Id, 7911, vendorUSDID)
	if err != nil {
		t.Fatalf("ListBankStatementLineOpenBills USD vendor: %v", err)
	}
	if len(openForUSD) != 0 {
		t.Fatalf("expected 0 open bills offered for USD vendor on CAD bank statement, got %+v", openForUSD)
	}
	// Open bills for CAD vendor still offers the home CAD bill!
	openForCAD, err := f.svc.ListBankStatementLineOpenBills(ctx, f.env.actor, f.company.Id, 7911, vendorCADID)
	if err != nil {
		t.Fatalf("ListBankStatementLineOpenBills CAD vendor: %v", err)
	}
	if len(openForCAD) != 1 || openForCAD[0].ID != cadBill.ID {
		t.Fatalf("expected home CAD bill offered, got %+v", openForCAD)
	}

	// Recording bank statement line against the USD bill (both single BillID and BillAllocations) must fail closed!
	usdBillID := usdBill.ID
	if _, err := f.svc.RecordBankStatementLine(ctx, f.env.actor, f.company.Id, ledger.BankStatementLineRecordInput{
		StatementLineID: 7911,
		ContactID:       &vendorUSDID,
		BillID:          &usdBillID,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("RecordBankStatementLine single USD bill: err = %v, want ErrInvalidBankStatementImport", err)
	}
	if _, err := f.svc.RecordBankStatementLine(ctx, f.env.actor, f.company.Id, ledger.BankStatementLineRecordInput{
		StatementLineID: 7911,
		ContactID:       &vendorUSDID,
		BillAllocations: []ledger.BankStatementBillAllocation{{BillID: usdBillID, AmountCents: 10000}},
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("RecordBankStatementLine allocated USD bill: err = %v, want ErrInvalidBankStatementImport", err)
	}

	f.assertIntegrityAndAudit()
}

func TestHistoricalQuickBooksAndNativeHomeBillsBackwardsCompatibility(t *testing.T) {
	ctx := context.Background()

	// Part 1: Single-currency company with NO company_currencies rows at all.
	fSingle := newBillFXTestFixture(t, false)
	vendorSingleID := int64(fSingle.vendorCAD.GetFloat("public_id"))

	homeDraft, err := fSingle.svc.SaveBill(ctx, fSingle.env.actor, fSingle.company.Id, ledger.BillInput{
		ContactID: vendorSingleID,
		BillNo:    "NATIVE-HOME-1",
		BillDate:  "2026-02-01",
		DueDate:   "2026-03-03",
		Lines: []ledger.DocumentLineInput{
			{AccountID: 7106, Description: "Supplies", Quantity: "2", UnitPriceCents: 4000, LineTaxCents: 400},
		},
	})
	if err != nil {
		t.Fatalf("single-currency SaveBill: %v", err)
	}
	homePosted, err := fSingle.svc.PostBill(ctx, fSingle.env.actor, fSingle.company.Id, homeDraft.ID)
	if err != nil {
		t.Fatalf("single-currency PostBill: %v", err)
	}
	if homePosted.CurrencyCode != "" || homePosted.FXRate != "" || homePosted.HomeTotalCents != nil || homePosted.TotalCents != 8400 {
		t.Fatalf("unexpected single-currency posted bill: %+v", homePosted)
	}
	// Verify home bill journal lines carry NO foreign memo.
	for _, ln := range fSingle.env.loadJournalLinesForEntry(fSingle.company.Id, homePosted.JournalEntryID) {
		if ln.GetString("currency_code") != "" || ln.GetString("fx_rate") != "" ||
			int64(ln.GetFloat("foreign_debit_cents")) != 0 || int64(ln.GetFloat("foreign_credit_cents")) != 0 {
			t.Fatalf("home bill journal line unexpectedly carries FX memo: cc=%q rate=%q", ln.GetString("currency_code"), ln.GetString("fx_rate"))
		}
	}
	homePay, err := fSingle.svc.SaveBillPayment(ctx, fSingle.env.actor, fSingle.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorSingleID,
		PaymentDate:       "2026-02-15",
		PaidFromAccountID: 7101,
		AmountCents:       8400,
		Memo:              "February rent",
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: homePosted.ID, AmountCents: 8400}},
	})
	if err != nil {
		t.Fatalf("single-currency SaveBillPayment: %v", err)
	}
	homePaid, err := fSingle.svc.PostBillPayment(ctx, fSingle.env.actor, fSingle.company.Id, homePay.ID)
	if err != nil {
		t.Fatalf("single-currency PostBillPayment: %v", err)
	}
	homePaidLines := fSingle.env.loadJournalLinesForEntry(fSingle.company.Id, homePaid.JournalEntryID)
	if len(homePaidLines) != 2 || homePaidLines[1].GetString("memo") != "Payment: February rent" {
		t.Fatalf("home bill payment bank memo = %+v", homePaidLines)
	}
	if _, err := fSingle.svc.VoidBillPayment(ctx, fSingle.env.actor, fSingle.company.Id, homePay.ID); err != nil {
		t.Fatalf("single-currency VoidBillPayment: %v", err)
	}
	var revPublicID int64
	if err := fSingle.env.app.DB().NewQuery(`
		SELECT rev.public_id FROM journal_entries rev
		JOIN journal_entries orig ON orig.reversed_by_entry = rev.id AND orig.company = rev.company
		WHERE rev.company = {:company} AND orig.public_id = {:id}`).
		Bind(map[string]any{"company": fSingle.company.Id, "id": homePaid.JournalEntryID}).Row(&revPublicID); err != nil {
		t.Fatal(err)
	}
	revCopies := 0
	for _, line := range fSingle.env.loadJournalLinesForEntry(fSingle.company.Id, revPublicID) {
		if line.GetString("memo") == "Payment: February rent" {
			revCopies++
		}
	}
	if revCopies != 1 {
		t.Fatalf("void did not copy the bank memo")
	}
	if _, err := fSingle.svc.VoidBill(ctx, fSingle.env.actor, fSingle.company.Id, homePosted.ID); err != nil {
		t.Fatalf("single-currency VoidBill: %v", err)
	}
	fSingle.assertIntegrityAndAudit()

	// Part 2: Historical QuickBooks opening-balance home bill on a multi-currency company
	// (with USD enabled and an early-sorting "1999-USD" AP account).
	fMulti := newBillFXTestFixture(t, true)
	fMulti.usdAPAccount.Set("code", "1999-USD")
	fMulti.env.save(fMulti.usdAPAccount, "rename USD AP before 2000")

	obe := core.NewRecord(fMulti.env.collection(ledger.CollectionAccounts))
	obe.Set("public_id", 7199)
	obe.Set("company", fMulti.company.Id)
	obe.Set("code", "3900")
	obe.Set("name", "Opening Balance Equity")
	obe.Set("type", "equity")
	obe.Set("subtype", "equity")
	obe.Set("normal_balance", "credit")
	obe.Set("is_system", true)
	obe.Set("is_active", true)
	obe.Set("balance_cents", int64(0))
	fMulti.env.save(obe, "OBE")

	// Seed a historical QuickBooks opening-balance bill (empty FX fields, posted JE crediting home AP).
	qbJE := core.NewRecord(fMulti.env.collection(ledger.CollectionJournalEntries))
	qbJE.Set("public_id", 7950)
	qbJE.Set("company", fMulti.company.Id)
	qbJE.Set("entry_no", "JE-QB-OPEN-1")
	qbJE.Set("entry_date", "2025-12-31")
	qbJE.Set("memo", "Opening balance — QB bill QB-100")
	qbJE.Set("source_kind", "bill")
	qbJE.Set("source_public_id", 7951)
	qbJE.Set("has_source_public_id", true)
	qbJE.Set("is_posted", true)
	qbJE.Set("posted_at", time.Now().UTC())
	qbJE.Set("revision", 1)
	fMulti.env.save(qbJE, "QB opening JE")

	qbLine1 := core.NewRecord(fMulti.env.collection(ledger.CollectionJournalLines))
	qbLine1.Set("public_id", 7952)
	qbLine1.Set("company", fMulti.company.Id)
	qbLine1.Set("journal_entry", qbJE.Id)
	qbLine1.Set("account", obe.Id)
	qbLine1.Set("debit_cents", int64(15000))
	qbLine1.Set("credit_cents", int64(0))
	qbLine1.Set("line_order", 0)
	qbLine1.Set("is_posted", true)
	qbLine1.Set("entry_date", "2025-12-31")
	fMulti.env.save(qbLine1, "QB opening JE line 1")

	qbLine2 := core.NewRecord(fMulti.env.collection(ledger.CollectionJournalLines))
	qbLine2.Set("public_id", 7953)
	qbLine2.Set("company", fMulti.company.Id)
	qbLine2.Set("journal_entry", qbJE.Id)
	qbLine2.Set("account", fMulti.apCAD.Id)
	qbLine2.Set("contact", fMulti.vendorCAD.Id)
	qbLine2.Set("debit_cents", int64(0))
	qbLine2.Set("credit_cents", int64(15000))
	qbLine2.Set("line_order", 1)
	qbLine2.Set("is_posted", true)
	qbLine2.Set("entry_date", "2025-12-31")
	fMulti.env.save(qbLine2, "QB opening JE line 2")

	obe.Set("balance_cents", int64(-15000))
	fMulti.env.save(obe, "update OBE balance")
	fMulti.apCAD.Set("balance_cents", int64(15000))
	fMulti.env.save(fMulti.apCAD, "update home AP balance")

	qbBill := core.NewRecord(fMulti.env.collection(ledger.CollectionBills))
	qbBill.Set("public_id", 7951)
	qbBill.Set("company", fMulti.company.Id)
	qbBill.Set("contact", fMulti.vendorCAD.Id)
	qbBill.Set("bill_type", "vendor")
	qbBill.Set("bill_no", "QB-100")
	qbBill.Set("bill_date", "2025-12-31")
	qbBill.Set("due_date", "2026-01-30")
	qbBill.Set("status", "posted")
	qbBill.Set("subtotal_cents", int64(15000))
	qbBill.Set("tax_cents", int64(0))
	qbBill.Set("total_cents", int64(15000))
	qbBill.Set("amount_paid_cents", int64(0))
	qbBill.Set("is_opening_balance", true)
	qbBill.Set("journal_entry", qbJE.Id)
	fMulti.env.save(qbBill, "QB opening bill")

	// Paying the historical QB home bill must work and debit home AP "2000" (NOT "1999-USD")!
	vendorMultiID := int64(fMulti.vendorCAD.GetFloat("public_id"))
	qbPay, err := fMulti.svc.SaveBillPayment(ctx, fMulti.env.actor, fMulti.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorMultiID,
		PaymentDate:       "2026-01-15",
		PaidFromAccountID: 7101,
		AmountCents:       15000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: 7951, AmountCents: 15000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment on QB home bill: %v", err)
	}
	if _, err := fMulti.svc.PostBillPayment(ctx, fMulti.env.actor, fMulti.company.Id, qbPay.ID); err != nil {
		t.Fatalf("PostBillPayment on QB home bill: %v", err)
	}
	if got := int64(fMulti.reloadAccount(fMulti.apCAD).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("home AP balance = %d, want 0 after paying QB bill", got)
	}
	if got := int64(fMulti.reloadAccount(fMulti.usdAPAccount).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("USD AP balance = %d, want 0 (must not be touched by QB home bill payment)", got)
	}
	if fMulti.reloadBillByPublicID(7951).GetString("status") != "paid" {
		t.Fatalf("QB bill status = %q, want paid", fMulti.reloadBillByPublicID(7951).GetString("status"))
	}

	// Void payment and void QB bill cleanly too.
	if _, err := fMulti.svc.VoidBillPayment(ctx, fMulti.env.actor, fMulti.company.Id, qbPay.ID); err != nil {
		t.Fatalf("VoidBillPayment on QB home bill: %v", err)
	}
	if _, err := fMulti.svc.VoidBill(ctx, fMulti.env.actor, fMulti.company.Id, 7951); err != nil {
		t.Fatalf("VoidBill on QB home bill: %v", err)
	}
	if got := int64(fMulti.reloadAccount(fMulti.apCAD).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("home AP balance = %d, want 0 after voiding QB bill", got)
	}
	fMulti.assertIntegrityAndAudit()
}
