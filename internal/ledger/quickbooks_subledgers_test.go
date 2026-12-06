package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

func TestQuickBooksOpeningBalanceFullPipelineMatchesGoldenOracle(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	seedOpeningBalanceChart(t, env)

	accounts := parseOpeningChart(t)
	chartRes, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, accounts)
	if err != nil || !chartRes.OK() || chartRes.Summary.Created != 8 {
		t.Fatalf("chart = %+v, err=%v", chartRes.Summary, err)
	}

	ar := accountByCode(t, env.app, env.company.Id, "8802")
	ap := accountByCode(t, env.app, env.company.Id, "8803")
	if _, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
		"accounts_receivable": int64(ar.GetFloat("public_id")),
		"accounts_payable":    int64(ap.GetFloat("public_id")),
	}); err != nil {
		t.Fatalf("control accounts: %v", err)
	}
	if accountByCode(t, env.app, env.company.Id, "1100").GetBool("is_system") {
		t.Fatal("seeded AR must be demoted")
	}
	if !accountByCode(t, env.app, env.company.Id, "8802").GetBool("is_system") {
		t.Fatal("8802 must become the system AR account")
	}

	customers, err := quickbooks.ParseCustomers(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "customers.csv"))))
	if err != nil {
		t.Fatalf("parse customers: %v", err)
	}
	custRes, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, customers)
	if err != nil || !custRes.OK() || custRes.Summary.Created != 4 || custRes.Summary.Merged != 0 || len(custRes.CreatedIDs) != 4 {
		t.Fatalf("customers = %+v, ids=%v, errors=%v, err=%v", custRes.Summary, custRes.CreatedIDs, custRes.Errors, err)
	}

	vendors, err := quickbooks.ParseVendors(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "vendors.csv"))))
	if err != nil {
		t.Fatalf("parse vendors: %v", err)
	}
	vendRes, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, vendors)
	if err != nil || !vendRes.OK() || vendRes.Summary.Created != 1 || vendRes.Summary.Merged != 1 || len(vendRes.CreatedIDs) != 2 {
		t.Fatalf("vendors = %+v, ids=%v, errors=%v, err=%v", vendRes.Summary, vendRes.CreatedIDs, vendRes.Errors, err)
	}
	atlas := contactByName(t, env.app, env.company.Id, "Atlas Equipment Rental")
	if !atlas.GetBool("is_customer") || !atlas.GetBool("is_vendor") {
		t.Fatalf("Atlas roles customer=%v vendor=%v", atlas.GetBool("is_customer"), atlas.GetBool("is_vendor"))
	}

	items := parseOpeningItems(t)
	itemRes, err := svc.CommitQuickBooksItems(ctx, env.actor, env.company.Id, items)
	if err != nil || !itemRes.OK() || itemRes.Summary.Created != 2 || itemRes.Summary.SkippedExisting != 0 {
		t.Fatalf("items = %+v, errors=%v, err=%v", itemRes.Summary, itemRes.Errors, err)
	}
	again, err := svc.CommitQuickBooksItems(ctx, env.actor, env.company.Id, items)
	if err != nil || !again.OK() || again.Summary.Created != 0 || again.Summary.SkippedExisting != 2 {
		t.Fatalf("items repeat = %+v, errors=%v, err=%v", again.Summary, again.Errors, err)
	}

	invoices := parseOpeningInvoices(t)
	invRes, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", true, invoices)
	if err != nil || !invRes.OK() || invRes.Summary.Created != 2 || invRes.Summary.TotalARCents != 195000 || len(invRes.CreatedIDs) != 2 {
		t.Fatalf("invoices = %+v, ids=%v, errors=%v, err=%v", invRes.Summary, invRes.CreatedIDs, invRes.Errors, err)
	}

	bills := parseOpeningBills(t)
	billRes, err := svc.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-07-31", true, bills)
	if err != nil || !billRes.OK() || billRes.Summary.Created != 2 || billRes.Summary.TotalAPCents != 132500 || len(billRes.CreatedIDs) != 2 {
		t.Fatalf("bills = %+v, ids=%v, errors=%v, err=%v", billRes.Summary, billRes.CreatedIDs, billRes.Errors, err)
	}

	inventory := parseOpeningInventory(t)
	invnRes, err := svc.CommitQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-07-31", inventory)
	if err != nil || !invnRes.OK() || invnRes.Summary.Accepted != 1 || invnRes.Summary.TotalValueCents != 31250 || len(invnRes.CreatedIDs) != 1 {
		t.Fatalf("inventory = %+v, errors=%v, err=%v", invnRes.Summary, invnRes.Errors, err)
	}

	assets := parseOpeningAssets(t)
	assetRes, err := svc.CommitQuickBooksFixedAssets(ctx, env.actor, env.company.Id, "2026-07-31", assets)
	if err != nil || !assetRes.OK() || assetRes.Summary.Accepted != 1 || assetRes.Summary.TotalCostCents != 2800000 || assetRes.Summary.TotalAccumulatedDepreciationCents != 700000 || len(assetRes.CreatedIDs) != 1 {
		t.Fatalf("assets = %+v, errors=%v, err=%v", assetRes.Summary, assetRes.Errors, err)
	}

	tb := parseOpeningTrialBalance(t)
	tbRes, err := svc.CommitQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", tb)
	if err != nil || !tbRes.OK() || tbRes.Summary.Accepted != 6 || tbRes.Summary.PlugCents != 300000 || len(tbRes.CreatedIDs) != 1 {
		t.Fatalf("trial balance = %+v, errors=%v, err=%v", tbRes.Summary, tbRes.Errors, err)
	}

	goldenPath := filepath.Join("..", "..", "migration", "oracles", "golden", "quickbooks-opening-balance.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden snapshot: %v", err)
	}
	var golden struct {
		Evidence struct {
			Accounts []struct {
				Code               string `json:"code"`
				Name               string `json:"name"`
				Subtype            string `json:"subtype"`
				StoredBalanceCents int64  `json:"stored_balance_cents"`
			} `json:"accounts"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(goldenBytes, &golden); err != nil {
		t.Fatalf("decode golden snapshot: %v", err)
	}
	checked := 0
	for _, want := range golden.Evidence.Accounts {
		if want.StoredBalanceCents == 0 {
			continue
		}
		checked++
		got := accountByCode(t, env.app, env.company.Id, want.Code)
		if got.GetString("name") != want.Name || got.GetString("subtype") != want.Subtype || int64(got.GetFloat("balance_cents")) != want.StoredBalanceCents {
			t.Fatalf("account %s mismatch: got (%q, %q, %d), want (%q, %q, %d)",
				want.Code,
				got.GetString("name"), got.GetString("subtype"), int64(got.GetFloat("balance_cents")),
				want.Name, want.Subtype, want.StoredBalanceCents,
			)
		}
	}
	if checked != 12 {
		t.Fatalf("compared %d non-zero accounts, want 12", checked)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || len(integrity.Issues) != 0 {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK || auditReport.CheckedRows == 0 {
		t.Fatalf("audit = %+v, err=%v", auditReport, err)
	}
}

func TestQuickBooksOpenDocumentsDuplicateRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	env.insertAccount(t, env.company, 1, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)
	env.insertAccount(t, env.company, 2, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 3, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)

	customers := quickbooks.ContactsFile{Role: quickbooks.ContactRoleCustomer, Rows: []quickbooks.ContactRow{{
		Row: 2, DisplayName: "Acme", IsActive: true,
	}}}
	if res, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, customers); err != nil || res.Summary.Created != 1 {
		t.Fatalf("customer = %+v, err=%v", res, err)
	}
	vendors := quickbooks.ContactsFile{Role: quickbooks.ContactRoleVendor, Rows: []quickbooks.ContactRow{{
		Row: 2, DisplayName: "Supply Co", IsActive: true,
	}}}
	if res, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, vendors); err != nil || res.Summary.Created != 1 {
		t.Fatalf("vendor = %+v, err=%v", res, err)
	}

	kept, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", false, quickbooks.OpenInvoicesFile{
		Rows: []quickbooks.OpenInvoiceRow{{
			Row: 2, CustomerDisplayName: "Acme", InvoiceNo: "INV-KEEP",
			BalanceRemainingCents: 1500, HasBalance: true,
		}},
	})
	if err != nil || kept.Summary.Created != 1 {
		t.Fatalf("kept invoice = %+v, err=%v", kept, err)
	}
	arBefore := int64(accountByCode(t, env.app, env.company.Id, "1100").GetFloat("balance_cents"))
	obeBefore := int64(accountByCode(t, env.app, env.company.Id, "3000").GetFloat("balance_cents"))
	if arBefore != 1500 || obeBefore != 1500 {
		t.Fatalf("balances before rollback ar=%d obe=%d", arBefore, obeBefore)
	}

	dupInv, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenInvoicesFile{
		Rows: []quickbooks.OpenInvoiceRow{
			{Row: 2, CustomerDisplayName: "Acme", InvoiceNo: "INV-NEW", InvoiceDate: "2026-07-01", BalanceRemainingCents: 800, HasBalance: true},
			{Row: 3, CustomerDisplayName: "Acme", InvoiceNo: "INV-NEW", InvoiceDate: "2026-07-02", BalanceRemainingCents: 900, HasBalance: true},
		},
	})
	if err != nil {
		t.Fatalf("duplicate invoices returned transport error: %v", err)
	}
	if dupInv.Summary.Created != 0 || len(dupInv.CreatedIDs) != 0 || len(dupInv.Errors) == 0 || dupInv.Errors[0].Row != 0 || !strings.Contains(dupInv.Errors[0].Message, "Import aborted") {
		t.Fatalf("duplicate invoices = %+v, ids=%v, errors=%v", dupInv.Summary, dupInv.CreatedIDs, dupInv.Errors)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "1100").GetFloat("balance_cents")); got != arBefore {
		t.Fatalf("AR balance after invoice rollback = %d, want %d", got, arBefore)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "3000").GetFloat("balance_cents")); got != obeBefore {
		t.Fatalf("OBE balance after invoice rollback = %d, want %d", got, obeBefore)
	}
	if nos := documentNumbers(t, env.app, env.company.Id, "invoices", "invoice_no"); len(nos) != 1 || nos[0] != "INV-KEEP" {
		t.Fatalf("invoices after rollback = %v", nos)
	}
	if journals := countCompanyRecords(t, env.app, "journal_entries", env.company.Id); journals != 1 {
		t.Fatalf("journal entries after invoice rollback = %d, want 1", journals)
	}

	keptBill, err := svc.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-07-31", false, quickbooks.OpenBillsFile{
		Rows: []quickbooks.OpenBillRow{{
			Row: 2, VendorDisplayName: "Supply Co", BillNo: "BILL-KEEP",
			BalanceRemainingCents: 400, HasBalance: true,
		}},
	})
	if err != nil || keptBill.Summary.Created != 1 {
		t.Fatalf("kept bill = %+v, err=%v", keptBill, err)
	}
	apBefore := int64(accountByCode(t, env.app, env.company.Id, "2000").GetFloat("balance_cents"))
	obeAfterBill := int64(accountByCode(t, env.app, env.company.Id, "3000").GetFloat("balance_cents"))
	if apBefore != 400 {
		t.Fatalf("AP before bill rollback = %d", apBefore)
	}

	dupBill, err := svc.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenBillsFile{
		Rows: []quickbooks.OpenBillRow{
			{Row: 2, VendorDisplayName: "Supply Co", BillNo: "BILL-NEW", BillDate: "2026-06-01", BalanceRemainingCents: 250, HasBalance: true},
			{Row: 3, VendorDisplayName: "Supply Co", BillNo: "BILL-NEW", BillDate: "2026-06-02", BalanceRemainingCents: 275, HasBalance: true},
		},
	})
	if err != nil {
		t.Fatalf("duplicate bills returned transport error: %v", err)
	}
	if dupBill.Summary.Created != 0 || len(dupBill.CreatedIDs) != 0 || len(dupBill.Errors) == 0 || dupBill.Errors[0].Row != 0 || !strings.Contains(dupBill.Errors[0].Message, "Import aborted") {
		t.Fatalf("duplicate bills = %+v, ids=%v, errors=%v", dupBill.Summary, dupBill.CreatedIDs, dupBill.Errors)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "2000").GetFloat("balance_cents")); got != apBefore {
		t.Fatalf("AP balance after bill rollback = %d, want %d", got, apBefore)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "3000").GetFloat("balance_cents")); got != obeAfterBill {
		t.Fatalf("OBE balance after bill rollback = %d, want %d", got, obeAfterBill)
	}
	if nos := documentNumbers(t, env.app, env.company.Id, "bills", "bill_no"); len(nos) != 1 || nos[0] != "BILL-KEEP" {
		t.Fatalf("bills after rollback = %v", nos)
	}
	if journals := countCompanyRecords(t, env.app, "journal_entries", env.company.Id); journals != 2 {
		t.Fatalf("journal entries after bill rollback = %d, want 2", journals)
	}
}

func TestQuickBooksSubledgerValidationPreviewAndTenantIsolation(t *testing.T) {
	ctx := context.Background()

	t.Run("contacts preview merge and isolation", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		file := quickbooks.ContactsFile{Role: quickbooks.ContactRoleCustomer, Rows: []quickbooks.ContactRow{
			{Row: 2, DisplayName: "Acme", Email: "a@example.test", IsActive: true},
			{Row: 3, DisplayName: "", IsActive: true},
		}}
		preview, err := svc.PreviewQuickBooksContacts(ctx, env.actor, env.company.Id, file)
		if err != nil || !preview.DryRun || preview.Summary.Created != 0 || preview.Summary.Merged != 0 || len(preview.CreatedIDs) != 0 {
			t.Fatalf("preview = %+v, err=%v", preview, err)
		}
		if len(preview.PreviewRows) != 1 || preview.PreviewRows[0].Action != "create" || len(preview.Errors) != 1 {
			t.Fatalf("preview rows/errors = %+v / %+v", preview.PreviewRows, preview.Errors)
		}
		if countCompanyRecords(t, env.app, "contacts", env.company.Id) != 0 {
			t.Fatal("preview wrote a contact")
		}
		committed, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, file)
		if err != nil || committed.Summary.Created != 1 || committed.Summary.Merged != 0 {
			t.Fatalf("commit = %+v, err=%v", committed, err)
		}
		again, err := svc.PreviewQuickBooksContacts(ctx, env.actor, env.company.Id, quickbooks.ContactsFile{
			Role: quickbooks.ContactRoleVendor,
			Rows: []quickbooks.ContactRow{{Row: 2, DisplayName: "Acme", IsActive: true}},
		})
		if err != nil || again.PreviewRows[0].Action != "merge" || again.Summary.Merged != 0 {
			t.Fatalf("merge preview = %+v, err=%v", again, err)
		}
		merged, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, quickbooks.ContactsFile{
			Role: quickbooks.ContactRoleVendor,
			Rows: []quickbooks.ContactRow{{Row: 2, DisplayName: "Acme", IsActive: true}},
		})
		if err != nil || merged.Summary.Created != 0 || merged.Summary.Merged != 1 {
			t.Fatalf("merge = %+v, err=%v", merged, err)
		}
		got := contactByName(t, env.app, env.company.Id, "Acme")
		if !got.GetBool("is_customer") || !got.GetBool("is_vendor") || got.GetBool("is_employee") {
			t.Fatalf("roles customer=%v vendor=%v employee=%v", got.GetBool("is_customer"), got.GetBool("is_vendor"), got.GetBool("is_employee"))
		}
		if _, err := svc.PreviewQuickBooksContacts(ctx, nil, env.company.Id, file); !errors.Is(err, access.ErrInvalidActor) {
			t.Fatalf("nil actor err = %v", err)
		}
		if _, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.other.Id, file); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("cross-company err = %v", err)
		}
		if _, err := svc.PreviewQuickBooksContacts(ctx, env.salesActor, env.company.Id, file); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("sales actor err = %v", err)
		}

		wide := quickbooks.ContactsFile{Role: quickbooks.ContactRoleCustomer}
		for i := 0; i < 201; i++ {
			wide.Rows = append(wide.Rows, quickbooks.ContactRow{
				Row: i + 2, DisplayName: "Person " + strconv.Itoa(i), IsActive: true,
			})
		}
		capped, err := svc.PreviewQuickBooksContacts(ctx, env.actor, env.company.Id, wide)
		if err != nil || len(capped.PreviewRows) != 200 || capped.Summary.Rows != 201 || capped.Summary.Created != 0 {
			t.Fatalf("capped preview len=%d summary=%+v err=%v", len(capped.PreviewRows), capped.Summary, err)
		}
	})

	t.Run("items validation preview and skip", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		env.insertAccount(t, env.company, 1, "4000", "Sales", "income", "income", "credit", false)
		file := quickbooks.ItemsFile{Rows: []quickbooks.ItemRow{
			{Row: 2, Name: "", SKU: "A"},
			{Row: 3, Name: "Widget", SKU: "W", Type: "nope", IsInventory: true},
			{Row: 4, Name: "Known", SKU: "K", IncomeAccountCode: "9999"},
			{Row: 5, Name: "Box", SKU: "BOX", IsInventory: true, IncomeAccountCode: "4000", DefaultPriceCents: 1250, HasDefaultPrice: true},
			{Row: 6, Name: "Box again", SKU: "BOX"},
		}}
		preview, err := svc.PreviewQuickBooksItems(ctx, env.actor, env.company.Id, file)
		if err != nil || !preview.DryRun || preview.Summary.Created != 0 || preview.Summary.SkippedExisting != 1 {
			t.Fatalf("preview = %+v, err=%v", preview, err)
		}
		if countCompanyRecords(t, env.app, "items", env.company.Id) != 0 {
			t.Fatal("preview wrote an item")
		}
		committed, err := svc.CommitQuickBooksItems(ctx, env.actor, env.company.Id, file)
		if err != nil || committed.Summary.Created != 1 || committed.Summary.SkippedExisting != 1 || len(committed.Errors) < 3 {
			t.Fatalf("commit = %+v, errors=%v, err=%v", committed.Summary, committed.Errors, err)
		}
		if _, err := svc.CommitQuickBooksItems(ctx, env.otherActor, env.company.Id, file); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("cross-company err = %v", err)
		}
	})

	t.Run("open invoices and bills validation", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		missing, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenInvoicesFile{
			Rows: []quickbooks.OpenInvoiceRow{{Row: 2, CustomerDisplayName: "Acme", InvoiceNo: "I", BalanceRemainingCents: 100, HasBalance: true}},
		})
		if err != nil || len(missing.Errors) != 1 || missing.Errors[0].Row != 0 || !strings.Contains(missing.Errors[0].Message, "Opening Balance Equity") {
			t.Fatalf("missing obe = %+v, err=%v", missing.Errors, err)
		}
		env.insertAccount(t, env.company, 1, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)
		noAR, err := svc.PreviewQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenInvoicesFile{})
		if err != nil || len(noAR.Errors) != 1 || noAR.Errors[0].Message != "Missing system Accounts Receivable account." {
			t.Fatalf("missing ar = %+v, err=%v", noAR.Errors, err)
		}
		env.insertAccount(t, env.company, 2, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
		noCust, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenInvoicesFile{
			Rows: []quickbooks.OpenInvoiceRow{
				{Row: 2, CustomerDisplayName: "Missing", InvoiceNo: "I-1", BalanceRemainingCents: 100, HasBalance: true},
				{Row: 3, CustomerDisplayName: "Acme", InvoiceNo: "", BalanceRemainingCents: 0, HasBalance: false},
				{Row: 4, CustomerDisplayName: "Acme", InvoiceNo: "I-0", BalanceRemainingCents: 0, HasBalance: true},
			},
		})
		if err != nil || noCust.Summary.Created != 0 || len(noCust.Errors) != 3 {
			t.Fatalf("invoice validation = %+v, errors=%v, err=%v", noCust.Summary, noCust.Errors, err)
		}
		if !strings.Contains(noCust.Errors[0].Message, "Customer 'Missing' not found") {
			t.Fatalf("customer error = %q", noCust.Errors[0].Message)
		}

		created, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2026-08-15", false, quickbooks.OpenInvoicesFile{
			AutoCreateMissingCustomers: true,
			Rows: []quickbooks.OpenInvoiceRow{{
				Row: 2, CustomerDisplayName: "New Customer", InvoiceNo: "I-9",
				InvoiceDate: "2026-01-01", BalanceRemainingCents: 250, HasBalance: true,
			}},
		})
		if err != nil || created.Summary.Created != 1 {
			t.Fatalf("auto customer = %+v, errors=%v, err=%v", created.Summary, created.Errors, err)
		}
		cust := contactByName(t, env.app, env.company.Id, "New Customer")
		if !cust.GetBool("is_customer") || !cust.GetBool("is_active") {
			t.Fatal("auto-created customer flags")
		}
		invoice := documentByNumber(t, env.app, env.company.Id, "invoices", "invoice_no", "I-9")
		if invoice.GetString("invoice_date") != "2026-08-15" || invoice.GetString("status") != "posted" || !invoice.GetBool("is_opening_balance") {
			t.Fatalf("invoice date/status = %s %s opening=%v", invoice.GetString("invoice_date"), invoice.GetString("status"), invoice.GetBool("is_opening_balance"))
		}
		if countCompanyRecords(t, env.app, "journal_entries", env.company.Id) != 1 {
			t.Fatal("expected one invoice journal")
		}

		preview, err := svc.PreviewQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenBillsFile{
			Rows: []quickbooks.OpenBillRow{{Row: 2, VendorDisplayName: "Nobody", BillNo: "B", BalanceRemainingCents: 10, HasBalance: true}},
		})
		if err != nil || !preview.DryRun || preview.Summary.Created != 0 || len(preview.Errors) != 1 || !strings.Contains(preview.Errors[0].Message, "Missing system Accounts Payable") {
			t.Fatalf("bill preview = %+v, err=%v", preview, err)
		}
		env.insertAccount(t, env.company, 3, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
		// A customer with the same name is not a vendor and must not be auto-created.
		if _, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, quickbooks.ContactsFile{
			Role: quickbooks.ContactRoleCustomer,
			Rows: []quickbooks.ContactRow{{Row: 2, DisplayName: "Only Customer", IsActive: true}},
		}); err != nil {
			t.Fatal(err)
		}
		billRes, err := svc.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2026-07-31", true, quickbooks.OpenBillsFile{
			Rows: []quickbooks.OpenBillRow{{Row: 2, VendorDisplayName: "Only Customer", BillNo: "B-1", BalanceRemainingCents: 10, HasBalance: true}},
		})
		if err != nil || billRes.Summary.Created != 0 || !strings.Contains(billRes.Errors[0].Message, "Vendor 'Only Customer' not found") {
			t.Fatalf("bill vendor = %+v, err=%v", billRes.Errors, err)
		}
		if countCompanyRecords(t, env.app, "bills", env.company.Id) != 0 {
			t.Fatal("rejected bill was written")
		}
		if _, err := svc.PreviewQuickBooksOpenInvoices(ctx, env.actor, env.other.Id, "2026-07-31", true, quickbooks.OpenInvoicesFile{}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("invoice cross-company err = %v", err)
		}
		if _, err := svc.CommitQuickBooksOpenBills(ctx, nil, env.company.Id, "2026-07-31", true, quickbooks.OpenBillsFile{}); !errors.Is(err, access.ErrInvalidActor) {
			t.Fatalf("nil actor err = %v", err)
		}
	})

	t.Run("inventory and fixed assets validation", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		noOBE, err := svc.PreviewQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.InventoryOpeningFile{
			Rows: []quickbooks.InventoryOpeningRow{{Row: 2, SKU: "BOX", QtyOnHand: "1", UnitCostCents: 10, HasUnitCost: true}},
		})
		if err != nil || len(noOBE.Errors) != 1 || !strings.Contains(noOBE.Errors[0].Message, "Opening Balance Equity") {
			t.Fatalf("inventory obe = %+v, err=%v", noOBE.Errors, err)
		}
		env.insertAccount(t, env.company, 1, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)
		env.insertAccount(t, env.company, 2, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
		env.insertAccount(t, env.company, 3, "1500", "Office Equipment", "asset", "fixed_asset", "debit", false)
		env.insertAccount(t, env.company, 4, "4000", "Sales", "income", "income", "credit", false)

		if _, err := svc.CommitQuickBooksItems(ctx, env.actor, env.company.Id, quickbooks.ItemsFile{Rows: []quickbooks.ItemRow{
			{Row: 2, Name: "Box", SKU: "BOX", IsInventory: true, IncomeAccountCode: "4000", InventoryAssetAccountCode: "1400"},
			{Row: 3, Name: "Service", SKU: "SVC", IncomeAccountCode: "4000"},
		}}); err != nil {
			t.Fatal(err)
		}
		preview, err := svc.PreviewQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.InventoryOpeningFile{Rows: []quickbooks.InventoryOpeningRow{
			{Row: 2, SKU: "MISSING", QtyOnHand: "1", UnitCostCents: 10, HasUnitCost: true},
			{Row: 3, SKU: "SVC", QtyOnHand: "1", UnitCostCents: 10, HasUnitCost: true},
			{Row: 4, SKU: "BOX", QtyOnHand: "0", UnitCostCents: 10, HasUnitCost: true},
			{Row: 5, SKU: "BOX", QtyOnHand: "0.5", UnitCostCents: 1, HasUnitCost: true},
		}})
		if err != nil || !preview.DryRun || preview.Summary.Accepted != 1 || preview.Summary.TotalValueCents != 1 || len(preview.Errors) != 3 {
			t.Fatalf("inventory preview = %+v, errors=%v, err=%v", preview.Summary, preview.Errors, err)
		}
		if countCompanyRecords(t, env.app, "stock_adjustments", env.company.Id) != 0 {
			t.Fatal("preview wrote a stock adjustment")
		}
		// Any row error blocks the whole inventory commit.
		blocked, err := svc.CommitQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.InventoryOpeningFile{Rows: []quickbooks.InventoryOpeningRow{
			{Row: 2, SKU: "BOX", QtyOnHand: "2", UnitCostCents: 10, HasUnitCost: true},
			{Row: 3, SKU: "MISSING", QtyOnHand: "1", UnitCostCents: 10, HasUnitCost: true},
		}})
		if err != nil || blocked.Summary.Accepted != 1 || len(blocked.CreatedIDs) != 0 {
			t.Fatalf("blocked inventory = %+v, ids=%v, err=%v", blocked.Summary, blocked.CreatedIDs, err)
		}
		if countCompanyRecords(t, env.app, "stock_adjustments", env.company.Id) != 0 {
			t.Fatal("partial inventory commit wrote a stock adjustment")
		}
		opened, err := svc.CommitQuickBooksInventoryOpening(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.InventoryOpeningFile{Rows: []quickbooks.InventoryOpeningRow{
			{Row: 2, SKU: "BOX", QtyOnHand: "0.5", UnitCostCents: 1, HasUnitCost: true},
		}})
		if err != nil || opened.Summary.Accepted != 1 || opened.Summary.TotalValueCents != 1 {
			t.Fatalf("half-up inventory = %+v, errors=%v, err=%v", opened.Summary, opened.Errors, err)
		}
		box := itemBySKU(t, env.app, env.company.Id, "BOX")
		if box.GetString("qty_on_hand") != "0.5" || int64(box.GetFloat("avg_cost_cents")) != 1 {
			t.Fatalf("box qty=%q avg=%v", box.GetString("qty_on_hand"), box.GetFloat("avg_cost_cents"))
		}

		badAsset, err := svc.PreviewQuickBooksFixedAssets(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.FixedAssetsFile{Rows: []quickbooks.FixedAssetRow{
			{Row: 2, AssetNo: "", Name: "Van", AssetAccountCode: "1500", AcquiredDate: "2024-04-01", CostCents: 100, HasCost: true},
			{Row: 3, AssetNo: "FA", Name: "Van", AssetAccountCode: "1500", AcquiredDate: "2024-04-01", HasCost: true, CostCents: 0},
			{Row: 4, AssetNo: "FA", Name: "Van", AssetAccountCode: "9999", AcquiredDate: "2024-04-01", HasCost: true, CostCents: 100},
			{Row: 5, AssetNo: "FA-1", Name: "Van", AssetAccountCode: "1500", AcquiredDate: "2024-04-01", HasCost: true, CostCents: 500, AccumulatedDepreciationCents: 100, HasAccumulatedDepreciation: true},
		}})
		if err != nil || !badAsset.DryRun || badAsset.Summary.Accepted != 0 || len(badAsset.Errors) != 4 {
			t.Fatalf("asset preview = %+v, errors=%v, err=%v", badAsset.Summary, badAsset.Errors, err)
		}
		if countCompanyRecords(t, env.app, "assets", env.company.Id) != 0 {
			t.Fatal("preview wrote an asset")
		}
		categoryInput := ledger.AssetCategoryInput{Name: "Vehicles"}
		staffCategory, err := svc.SaveAssetCategory(ctx, env.actor, env.company.Id, categoryInput)
		if err != nil {
			t.Fatal(err)
		}
		trashed := documentByNumber(t, env.app, env.company.Id, "asset_categories", "name", "Vehicles")
		if !trashed.GetBool("is_active") || int64(trashed.GetInt("public_id")) != staffCategory.ID {
			t.Fatal("staff-created category is not active or has the wrong public ID")
		}
		if _, err := svc.SaveAssetCategory(ctx, env.actor, env.company.Id, categoryInput); !errors.Is(err, ledger.ErrInvalidDocument) {
			t.Fatalf("duplicate staff category: %v", err)
		}
		trashed.Set("deleted_at", time.Now().UTC())
		if err := env.app.Save(trashed); err != nil {
			t.Fatal(err)
		}

		good, err := svc.CommitQuickBooksFixedAssets(ctx, env.actor, env.company.Id, "2026-07-31", quickbooks.FixedAssetsFile{Rows: []quickbooks.FixedAssetRow{{
			Row: 2, AssetNo: "FA-1", Name: "Van", CategoryName: "Vehicles",
			AssetAccountCode: "1500", AcquiredDate: "2024-04-01",
			HasCost: true, CostCents: 500,
		}}})
		if err != nil || good.Summary.Accepted != 1 || len(good.CreatedIDs) != 1 {
			t.Fatalf("asset commit = %+v, errors=%v, err=%v", good.Summary, good.Errors, err)
		}
		asset := documentByNumber(t, env.app, env.company.Id, "assets", "asset_no", "FA-1")
		imported, err := env.app.FindRecordById("asset_categories", asset.GetString("asset_category"))
		if err != nil {
			t.Fatal(err)
		}
		if imported.Id == trashed.Id || imported.GetString("deleted_at") != "" || !imported.GetBool("is_active") ||
			int64(imported.GetInt("public_id")) <= staffCategory.ID {
			t.Fatal("QuickBooks did not create a new active category with a new public ID")
		}
		if !asset.GetBool("is_active") || asset.GetString("status") != "active" || asset.GetString("in_service_date") != "2024-04-01" || asset.GetString("opening_journal_entry") == "" {
			t.Fatalf("asset active=%t status=%s in_service=%s journal=%s", asset.GetBool("is_active"), asset.GetString("status"), asset.GetString("in_service_date"), asset.GetString("opening_journal_entry"))
		}
		if got := int64(accountByCode(t, env.app, env.company.Id, "1500").GetFloat("balance_cents")); got != 500 {
			t.Fatalf("asset account balance = %d", got)
		}
		if _, err := svc.CommitQuickBooksFixedAssets(ctx, env.salesActor, env.company.Id, "2026-07-31", quickbooks.FixedAssetsFile{}); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("sales actor err = %v", err)
		}
		if _, err := svc.PreviewQuickBooksInventoryOpening(ctx, env.actor, env.other.Id, "2026-07-31", quickbooks.InventoryOpeningFile{}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("inventory cross-company err = %v", err)
		}
	})
}

func seedOpeningBalanceChart(t *testing.T, env *accountEnv) {
	t.Helper()
	rows := []struct {
		id                               int64
		code, name, typ, subtype, normal string
		system                           bool
	}{
		{200, "1000", "Chequing", "asset", "bank", "debit", false},
		{201, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true},
		{202, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", true},
		{203, "1300", "Prepaid Expenses", "asset", "current_asset", "debit", false},
		{204, "1400", "Inventory Asset", "asset", "inventory", "debit", true},
		{205, "1500", "Office Equipment", "asset", "fixed_asset", "debit", false},
		{206, "1510", "Accumulated Depreciation", "asset", "fixed_asset", "debit", false},
		{207, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true},
		{208, "2100", "Credit Card", "liability", "credit_card", "credit", false},
		{209, "3000", "Opening Balance Equity", "equity", "equity", "credit", false},
		{210, "3900", "Retained Earnings", "equity", "retained_earnings", "credit", true},
		{211, "4000", "Sales", "income", "income", "credit", false},
		{212, "4100", "Services", "income", "income", "credit", false},
		{213, "4900", "Other Income", "income", "other_income", "credit", false},
		{214, "5000", "Cost of Goods Sold", "expense", "cost_of_goods_sold", "debit", true},
		{215, "6040", "Office Supplies", "expense", "expense", "debit", false},
		{216, "6900", "Depreciation Expense", "expense", "other_expense", "debit", false},
	}
	for _, row := range rows {
		env.insertAccount(t, env.company, row.id, row.code, row.name, row.typ, row.subtype, row.normal, row.system)
	}
}

func parseOpeningChart(t *testing.T) quickbooks.Chart {
	t.Helper()
	chart, err := quickbooks.ParseChart(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "accounts.csv"))))
	if err != nil {
		t.Fatalf("parse chart: %v", err)
	}
	return chart
}

func parseOpeningItems(t *testing.T) quickbooks.ItemsFile {
	t.Helper()
	file, err := quickbooks.ParseItems(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "items.csv"))))
	if err != nil {
		t.Fatalf("parse items: %v", err)
	}
	return file
}

func parseOpeningInvoices(t *testing.T) quickbooks.OpenInvoicesFile {
	t.Helper()
	file, err := quickbooks.ParseOpenInvoices(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "open-invoices.csv"))))
	if err != nil {
		t.Fatalf("parse invoices: %v", err)
	}
	return file
}

func parseOpeningBills(t *testing.T) quickbooks.OpenBillsFile {
	t.Helper()
	file, err := quickbooks.ParseOpenBills(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "open-bills.csv"))))
	if err != nil {
		t.Fatalf("parse bills: %v", err)
	}
	return file
}

func parseOpeningInventory(t *testing.T) quickbooks.InventoryOpeningFile {
	t.Helper()
	file, err := quickbooks.ParseInventoryOpening(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "inventory-opening.csv"))))
	if err != nil {
		t.Fatalf("parse inventory: %v", err)
	}
	return file
}

func parseOpeningAssets(t *testing.T) quickbooks.FixedAssetsFile {
	t.Helper()
	file, err := quickbooks.ParseFixedAssets(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "fixed-assets.csv"))))
	if err != nil {
		t.Fatalf("parse assets: %v", err)
	}
	return file
}

func parseOpeningTrialBalance(t *testing.T) []ledger.QuickBooksTrialBalanceRow {
	t.Helper()
	parsed, err := quickbooks.ParseTrialBalance(strings.NewReader(string(openQuickBooksFixture(t, "opening-balance", "trial-balance.csv"))))
	if err != nil {
		t.Fatalf("parse trial balance: %v", err)
	}
	rows := make([]ledger.QuickBooksTrialBalanceRow, len(parsed.Rows))
	for i, row := range parsed.Rows {
		rows[i] = ledger.QuickBooksTrialBalanceRow{
			Row: row.Row, AccountCode: row.AccountCode, DebitCents: row.DebitCents, CreditCents: row.CreditCents,
		}
	}
	return rows
}

func contactByName(t *testing.T, app core.App, companyID, name string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		"contacts",
		"company = {:company} && display_name = {:name}",
		dbx.Params{"company": companyID, "name": name},
	)
	if err != nil {
		t.Fatalf("find contact %q: %v", name, err)
	}
	return rec
}

func itemBySKU(t *testing.T, app core.App, companyID, sku string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		"items",
		"company = {:company} && sku = {:sku}",
		dbx.Params{"company": companyID, "sku": sku},
	)
	if err != nil {
		t.Fatalf("find item %q: %v", sku, err)
	}
	return rec
}

func documentByNumber(t *testing.T, app core.App, companyID, collection, field, number string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		collection,
		"company = {:company} && "+field+" = {:number}",
		dbx.Params{"company": companyID, "number": number},
	)
	if err != nil {
		t.Fatalf("find %s %s: %v", collection, number, err)
	}
	return rec
}

func documentNumbers(t *testing.T, app core.App, companyID, collection, field string) []string {
	t.Helper()
	recs, err := app.FindRecordsByFilter(collection, "company = {:company}", field, 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatalf("list %s: %v", collection, err)
	}
	out := make([]string, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.GetString(field))
	}
	return out
}

func countCompanyRecords(t *testing.T, app core.App, collection, companyID string) int {
	t.Helper()
	recs, err := app.FindRecordsByFilter(collection, "company = {:company}", "", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatalf("count %s: %v", collection, err)
	}
	return len(recs)
}
