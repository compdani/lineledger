package ledger_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func payrollBillingService(t *testing.T) (*accountEnv, *ledger.Service) {
	t.Helper()
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	env.insertAccount(t, env.company, 9951100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	return env, svc
}

func payrollBillingItem(t *testing.T, env *accountEnv, svc *ledger.Service, publicID, priceCents, incomeAccountID int64) int64 {
	t.Helper()
	col := env.collection("items")
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", env.company.Id)
	rec.Set("name", "Consulting")
	rec.Set("type", "service")
	rec.Set("default_price_cents", priceCents)
	rec.Set("income_account", incomeAccountRecordID(t, env, svc, incomeAccountID))
	rec.Set("is_active", true)
	env.save(rec, "billing item")
	return publicID
}

func incomeAccountRecordID(t *testing.T, env *accountEnv, svc *ledger.Service, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func payrollBillingEntry(t *testing.T, env *accountEnv, svc *ledger.Service, contactID, customerID, itemID int64, rate *int64, description, date string) ledger.TimeEntryResult {
	t.Helper()
	entry, err := svc.SaveTimeEntry(context.Background(), env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: contactID, DateWorked: date, Hours: "2.5", PayCode: "regular",
		Description: description, Billable: true, CustomerID: customerID, ItemID: itemID,
		BillableRateCents: rate, Status: stringPtr("approved"),
	})
	if err != nil {
		t.Fatalf("save time entry: %v", err)
	}
	return entry
}

func stringPtr(value string) *string { return &value }

func TestBillApprovedTimeIntoDraftInvoiceOnceWithDefaults(t *testing.T) {
	env, svc := payrollBillingService(t)
	ctx := context.Background()
	income := env.insertAccount(t, env.company, 9954000, "4000", "Consulting Revenue", "income", "income", "credit", false)
	customerIncome := env.insertAccount(t, env.company, 9954100, "4100", "Customer Default Revenue", "income", "income", "credit", false)
	taxLiability := env.insertAccount(t, env.company, 9952200, "2200", "Sales Tax Payable", "liability", "tax_payable", "credit", false)
	agency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "State Revenue", LiabilityAccountID: taxLiability.GetInt64("public_id"), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	itemTax, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "ST10", Name: "State 10%", Rate: "10", IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	customerTax, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "ST5", Name: "State 5%", Rate: "5", IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	setTestCompanyCurrency(t, env.app, env.company.Id, "USD", true)
	employee := payrollTestEmployee(t, env, svc, "Billable Bea")
	currency := "USD"
	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Acme Customer", IsCustomer: true, Active: true, CurrencyCode: &currency,
	})
	if err != nil {
		t.Fatal(err)
	}
	customerRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": customer.ID})
	if err != nil {
		t.Fatal(err)
	}
	customerRec.Set("default_income_account", customerIncome.Id)
	customerRec.Set("default_tax_code", taxCodeRecordIDForTest(t, env, customerTax.ID))
	env.save(customerRec, "customer defaults")
	itemID := payrollBillingItem(t, env, svc, 9955001, 12500, 9954000)
	itemRec, err := env.app.FindFirstRecordByFilter("items",
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": itemID})
	if err != nil {
		t.Fatal(err)
	}
	itemRec.Set("default_tax_code", taxCodeRecordIDForTest(t, env, itemTax.ID))
	env.save(itemRec, "item tax default")

	rate := int64(20000)
	first := payrollBillingEntry(t, env, svc, employee.ID, customer.ID, itemID, &rate, "", "2026-05-01")
	secondRate := int64(12500)
	second := payrollBillingEntry(t, env, svc, employee.ID, customer.ID, 0, &secondRate, "Design review", "2026-05-02")

	invoice, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, customer.ID)
	if err != nil {
		t.Fatalf("bill time: %v", err)
	}
	if invoice.Status != "draft" || invoice.ContactID != customer.ID || invoice.CurrencyCode != "USD" {
		t.Fatalf("invoice = %+v", invoice)
	}
	if len(invoice.Lines) != 2 {
		t.Fatalf("invoice lines = %d, want 2: %+v", len(invoice.Lines), invoice.Lines)
	}
	// One line per entry, in date order: the entry's own rate wins; the item's
	// default price applies when it is blank; the item name is the description
	// fallback, then Laravel's "Time".
	if invoice.Lines[0].Quantity != "2.5" || invoice.Lines[0].UnitPriceCents != 20000 ||
		invoice.Lines[0].Description != "Consulting" || invoice.Lines[0].AccountID != income.GetInt64("public_id") ||
		invoice.Lines[0].TaxCodeID != itemTax.ID || invoice.Lines[0].LineTaxCents != 5000 {
		t.Fatalf("first line = %+v", invoice.Lines[0])
	}
	if invoice.Lines[1].Quantity != "2.5" || invoice.Lines[1].UnitPriceCents != 12500 ||
		invoice.Lines[1].Description != "Design review" || invoice.Lines[1].AccountID != customerIncome.GetInt64("public_id") ||
		invoice.Lines[1].TaxCodeID != customerTax.ID || invoice.Lines[1].LineTaxCents == 0 {
		t.Fatalf("second line = %+v", invoice.Lines[1])
	}
	if invoice.SubtotalCents != 81250 || invoice.TaxCents != invoice.Lines[0].LineTaxCents+invoice.Lines[1].LineTaxCents ||
		invoice.TotalCents != invoice.SubtotalCents+invoice.TaxCents {
		t.Fatalf("invoice totals = %+v", invoice)
	}

	for _, id := range []int64{first.ID, second.ID} {
		entry, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var found *ledger.TimeEntryResult
		for i := range entry {
			if entry[i].ID == id {
				found = &entry[i]
			}
		}
		if found == nil || found.InvoiceID == nil || *found.InvoiceID != invoice.ID {
			t.Fatalf("entry %d invoice stamp = %+v", id, found)
		}
	}

	// A second request cannot bill the same hours again.
	if _, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, customer.ID); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("second bill error = %v, want ErrInvalidDocument", err)
	}
	// A payroll-only member can bill (Laravel's time-entry page needs Payroll,
	// not Customers), while a member without Payroll cannot.
	payrollOnly := env.createStaff("billing.payroll@example.test")
	env.acceptLegal(payrollOnly)
	env.addMembership(env.company, payrollOnly, auth.RoleCustom, []auth.Section{auth.SectionPayroll})
	noPayroll := env.createStaff("billing.nopayroll@example.test")
	env.acceptLegal(noPayroll)
	env.addMembership(env.company, noPayroll, auth.RoleCustom, []auth.Section{auth.SectionCustomers})

	third := payrollBillingEntry(t, env, svc, employee.ID, customer.ID, itemID, nil, "Follow-up", "2026-05-03")
	if _, err := svc.CreateInvoiceFromTimeEntries(ctx, env.principal(noPayroll, env.company), env.company.Id, customer.ID); !errors.Is(err, access.ErrSectionForbidden) && !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("customers-only billing error = %v, want a section denial", err)
	}
	payrollActor := env.principal(payrollOnly, env.company)
	invoice2, err := svc.CreateInvoiceFromTimeEntries(ctx, payrollActor, env.company.Id, customer.ID)
	if err != nil {
		t.Fatalf("payroll-only billing: %v", err)
	}
	if len(invoice2.Lines) != 1 || invoice2.Lines[0].Description != "Follow-up" {
		t.Fatalf("payroll-only invoice = %+v", invoice2)
	}
	stamped, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if stamped[0].InvoiceID == nil || *stamped[0].InvoiceID != invoice2.ID || stamped[0].ID != third.ID {
		t.Fatalf("third entry stamp = %+v", stamped[0])
	}
}

func TestBillTimeConcurrentRequestsStampEachEntryAtMostOnce(t *testing.T) {
	env, svc := payrollBillingService(t)
	ctx := context.Background()
	env.insertAccount(t, env.company, 9954200, "4020", "Time Revenue", "income", "income", "credit", false)
	employee := payrollTestEmployee(t, env, svc, "Racing Rae")
	customer := payrollTestCustomer(t, env, svc, "Concurrent Co")
	itemID := payrollBillingItem(t, env, svc, 9955002, 5000, 9954200)
	for i := 0; i < 4; i++ {
		payrollBillingEntry(t, env, svc, employee.ID, customer.ID, itemID, nil, "", "2026-06-0"+strconv.Itoa(i+1))
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	successes, failures := 0, 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, customer.ID)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
			} else {
				failures++
			}
		}()
	}
	wg.Wait()
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent bills: successes=%d failures=%d", successes, failures)
	}
	count, err := env.app.CountRecords(ledger.CollectionInvoices,
		dbx.HashExp{"company": env.company.Id, "deleted_at": ""})
	if err != nil || count != 1 {
		t.Fatalf("invoices after concurrent bills = %d, %v", count, err)
	}
	entries, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil || len(entries) != 4 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.InvoiceID == nil {
			t.Fatalf("entry %d was lost unbilled", entry.ID)
		}
	}
}

// Deleting a draft or voiding a posted invoice makes its time billable again.
// Editing keeps it billed. Another invoice's time is untouched.
func TestInvoiceDeleteAndVoidReleaseTheirTime(t *testing.T) {
	env, svc := payrollBillingService(t)
	ctx := context.Background()
	income := env.insertAccount(t, env.company, 9954300, "4030", "Stamp Revenue", "income", "income", "credit", false)
	employee := payrollTestEmployee(t, env, svc, "Stamped Sam")
	customer := payrollTestCustomer(t, env, svc, "Stamp Co")
	otherCustomer := payrollTestCustomer(t, env, svc, "Other Co")
	itemID := payrollBillingItem(t, env, svc, 9955003, 10000, income.GetInt64("public_id"))
	entry := payrollBillingEntry(t, env, svc, employee.ID, customer.ID, itemID, nil, "", "2026-07-01")
	other := payrollBillingEntry(t, env, svc, employee.ID, otherCustomer.ID, itemID, nil, "", "2026-07-01")
	bill := func(customerID int64) ledger.InvoiceResult {
		t.Helper()
		invoice, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, customerID)
		if err != nil || len(invoice.Lines) != 1 {
			t.Fatalf("bill = %+v, %v", invoice, err)
		}
		return invoice
	}
	billed := func(id int64) int64 {
		t.Helper()
		rows, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id && row.InvoiceID != nil {
				return *row.InvoiceID
			}
		}
		return 0
	}
	kept := bill(otherCustomer.ID)
	draft := bill(customer.ID)
	if err := svc.DeleteDraftInvoice(ctx, env.actor, env.company.Id, draft.ID); err != nil {
		t.Fatal(err)
	}
	if billed(entry.ID) != 0 {
		t.Fatal("deleting the draft kept its time billed")
	}
	invoice := bill(customer.ID)
	if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ID: invoice.ID, ContactID: customer.ID, InvoiceDate: invoice.InvoiceDate,
		Lines: []ledger.DocumentLineInput{{AccountID: income.GetInt64("public_id"), Description: "Edited", Quantity: "1", UnitPriceCents: 5000}},
	}); err != nil {
		t.Fatal(err)
	}
	if billed(entry.ID) != invoice.ID {
		t.Fatal("editing the invoice released its time")
	}
	if _, err := svc.PostInvoice(ctx, env.actor, env.company.Id, invoice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, invoice.ID); err != nil {
		t.Fatal(err)
	}
	if billed(entry.ID) != 0 || billed(other.ID) != kept.ID {
		t.Fatal("voiding released the wrong time")
	}
	bill(customer.ID)
	history, err := svc.ListTimeEntryHistory(ctx, env.actor, env.company.Id, entry.ID)
	if err != nil || len(history) != 3 {
		t.Fatalf("history = %+v, %v", history, err)
	}
}

func TestTimeEntryHistoryIsCompanyScopedAndNewestFirst(t *testing.T) {
	env, svc := payrollBillingService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "History Hana")
	entry := payrollBillingEntry(t, env, svc, employee.ID, 0, 0, nil, "First", "2026-08-01")
	updated, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ID: entry.ID, ContactID: employee.ID, DateWorked: "2026-08-01", Hours: "3", PayCode: "regular",
		Description: "Second", Status: stringPtr("approved"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTimeEntryStatus(ctx, env.actor, env.company.Id, []int64{updated.ID}, "approved"); err != nil {
		t.Fatal(err)
	}
	history, err := svc.ListTimeEntryHistory(ctx, env.actor, env.company.Id, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("history rows = %d: %+v", len(history), history)
	}
	if history[0].Label != "Updated" || history[0].Actor != "Accounts Staff" || history[0].Recorded == "" {
		t.Fatalf("newest history = %+v", history[0])
	}
	changes, ok := history[0].Payload["changes"].(map[string]any)
	if !ok || changes["description"] == nil {
		t.Fatalf("history payload = %+v", history[0].Payload)
	}
	if history[1].Label != "Created" || history[1].Payload["attributes"] == nil {
		t.Fatalf("created history = %+v", history[1])
	}
	// A member of another company cannot read the row through this company.
	if _, err := svc.ListTimeEntryHistory(ctx, env.otherActor, env.other.Id, entry.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-company history error = %v", err)
	}
	// Even a forged audit row with the same resource id in another company does
	// not leak into this company's panel.
	entryRecordID := recordIDForPublicID(t, env, ledger.CollectionTimeEntries, entry.ID)
	if err := env.app.RunInTransaction(func(tx core.App) error {
		return audit.Append(tx, audit.Event{
			CompanyID: env.other.Id, ActorCollection: auth.CollectionUsers, ActorID: env.otherActor.ActorID,
			Action: "time_entry.created", ResourceType: "time_entry", ResourceID: entryRecordID,
			OccurredAt: time.Now().UTC(), Payload: map[string]any{"attributes": map[string]any{"id": entry.ID}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	history, err = svc.ListTimeEntryHistory(ctx, env.actor, env.company.Id, entry.ID)
	if err != nil || len(history) != 2 {
		t.Fatalf("foreign company audit row leaked: %+v, %v", history, err)
	}
}

func taxCodeRecordIDForTest(t *testing.T, env *accountEnv, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionTaxCodes,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

// Only this customer's approved, billable, unbilled time is billed, whatever
// else is waiting beside it.
func TestBillTimeLeavesOtherTimeAlone(t *testing.T) {
	env, svc := payrollBillingService(t)
	ctx := context.Background()
	env.insertAccount(t, env.company, 9954000, "4000", "Revenue", "income", "income", "credit", false)
	employee := payrollTestEmployee(t, env, svc, "Worker")
	mine, theirs := payrollTestCustomer(t, env, svc, "Mine"), payrollTestCustomer(t, env, svc, "Theirs")
	rate := int64(10000)
	save := func(customer int64, billable bool, status string) {
		t.Helper()
		if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
			ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "1", Billable: billable, CustomerID: customer,
			BillableRateCents: &rate, Status: stringPtr(status)}); err != nil {
			t.Fatal(err)
		}
	}
	save(mine.ID, true, "approved")
	save(mine.ID, true, "pending")
	save(mine.ID, true, "rejected")
	save(mine.ID, false, "approved")
	save(theirs.ID, true, "approved")
	invoice, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, mine.ID)
	if err != nil || len(invoice.Lines) != 1 || invoice.TotalCents != 10000 {
		t.Fatalf("invoice = %+v, %v", invoice, err)
	}
	stamped, err := env.app.FindRecordsByFilter(ledger.CollectionTimeEntries, "company = {:c} && invoice != ''", "", 0, 0, dbx.Params{"c": env.company.Id})
	if err != nil || len(stamped) != 1 || stamped[0].GetString("status") != "approved" {
		t.Fatalf("billed entries = %v, %v", stamped, err)
	}
	if other, err := svc.CreateInvoiceFromTimeEntries(ctx, env.actor, env.company.Id, theirs.ID); err != nil || len(other.Lines) != 1 {
		t.Fatalf("other customer = %+v, %v", other, err)
	}
}
