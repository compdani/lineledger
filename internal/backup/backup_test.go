package backup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}

func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func backupApp(t *testing.T) core.App {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	check(t, app.Bootstrap())
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	return app
}

func saveFixture(t *testing.T, app core.App, collection string, values map[string]any) *core.Record {
	t.Helper()
	c, err := app.FindCollectionByNameOrId(collection)
	check(t, err)
	r := core.NewRecord(c)
	for key, value := range values {
		r.Set(key, value)
	}
	check(t, app.Save(r))
	return r
}

var testPolicy = access.New(access.Options{EnforceMaintenance: true})

func fixtureUser(t *testing.T, app core.App, email string) (*core.Record, *access.Principal) {
	t.Helper()
	u := saveFixture(t, app, "users", map[string]any{
		"name": "Backup operator", "email": email, "password": "Example!123456", "active": true, "verified": true,
	})
	p, err := testPolicy.ResolvePrincipal(app, u)
	return u, must(t, p, err)
}

func fixtureCompany(t *testing.T, app core.App, p *access.Principal, name string) *core.Record {
	t.Helper()
	on := true
	result, err := companies.New(app, testPolicy).Create(t.Context(), p, companies.CreateInput{
		Name: name, Region: "WA", CurrencyCode: "USD", StartMode: "fresh", StartDate: "2025-01-01",
		FeaturesInventory: &on, FeaturesEmployees: &on,
	})
	check(t, err)
	r, err := app.FindRecordById("companies", result.ID)
	return must(t, r, err)
}

func account(t *testing.T, app core.App, company, code string) int64 {
	t.Helper()
	row, err := app.FindFirstRecordByFilter("accounts", "company = {:company} && code = {:code}", dbx.Params{"company": company, "code": code})
	return must(t, row, err).GetInt64("public_id")
}

func writeExport(t *testing.T, app core.App, company string) (string, []ed25519.PublicKey) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "bundle.zip"))
	check(t, err)
	defer f.Close()
	check(t, Export(t.Context(), app, company, f))
	check(t, f.Close())
	keys, err := TrustedKeys(app.DataDir(), "")
	return f.Name(), must(t, keys, err)
}

func TestBackupRegistryCoversMigratedSchema(t *testing.T) {
	app := backupApp(t)
	_, err := registry(app)
	check(t, err)
}

func TestBackupRegistryRejectsUnreviewedCollectionAndReference(t *testing.T) {
	app := backupApp(t)
	companies, err := app.FindCollectionByNameOrId("companies")
	check(t, err)
	newCompanyData := core.NewBaseCollection("untested_company_data")
	newCompanyData.Fields.Add(&core.RelationField{Name: "company", CollectionId: companies.Id, MaxSelect: 1})
	check(t, app.Save(newCompanyData))
	if _, err := registry(app); err == nil || !strings.Contains(err.Error(), "unclassified company data") {
		t.Fatalf("registry admitted an unreviewed tenant collection: %v", err)
	}
	check(t, app.Delete(newCompanyData))

	contacts, err := app.FindCollectionByNameOrId("contacts")
	check(t, err)
	contacts.Fields.Add(&core.NumberField{Name: "unknown_record_id", OnlyInt: true})
	check(t, app.Save(contacts))
	if _, err := registry(app); err == nil || !strings.Contains(err.Error(), "unclassified backup field") {
		t.Fatalf("registry admitted an unreviewed reference: %v", err)
	}
}

type richFixture struct {
	app       core.App
	owner     *core.Record
	actor     *access.Principal
	company   *core.Record
	other     *core.Record
	auditUser *core.Record
	content   []byte
}

func richCompany(t *testing.T) richFixture {
	t.Helper()
	app := backupApp(t)
	owner, actor := fixtureUser(t, app, "source-owner@example.test")
	auditUser, _ := fixtureUser(t, app, "matched@example.test")
	company := fixtureCompany(t, app, actor, "Cedar Business")
	other := fixtureCompany(t, app, actor, "Untouched Business")
	saveFixture(t, app, "company_members", map[string]any{
		"company": company.Id, "user": auditUser.Id, "role": "accountant", "active": true,
	})
	j := ledger.NewService(app, testPolicy)
	sales, inventory, cogs := account(t, app, company.Id, "4000"), account(t, app, company.Id, "1400"), account(t, app, company.Id, "5000")
	expense := account(t, app, company.Id, "6040")
	date := string(ledger.CompanyToday(company))
	contact, err := j.SaveContact(t.Context(), actor, company.Id, ledger.ContactInput{
		DisplayName: "Buyer and Supplier", IsCustomer: true, IsVendor: true, Active: true,
	})
	check(t, err)
	_, err = j.SaveContact(t.Context(), actor, other.Id, ledger.ContactInput{DisplayName: "Foreign record sentinel", IsVendor: true, Active: true})
	check(t, err)
	item, err := j.SaveItem(t.Context(), actor, company.Id, ledger.ItemInput{
		Name: "Widget", Type: "inventory", TrackInventory: true, IncomeAccountID: sales, ExpenseAccountID: expense,
		InventoryAssetAccountID: inventory, COGSAccountID: cogs, Active: true,
	})
	check(t, err)
	unit := int64(700)
	adj, err := j.CreateStockAdjustment(t.Context(), actor, company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: date, Reason: "other", Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "10", UnitCostCents: &unit}},
	})
	check(t, err)
	_, err = j.PostStockAdjustment(t.Context(), actor, company.Id, adj.ID, expense)
	check(t, err)
	inv, err := j.SaveInvoice(t.Context(), actor, company.Id, ledger.InvoiceInput{
		ContactID: contact.ID, InvoiceDate: date, DueDate: date,
		Lines: []ledger.DocumentLineInput{{AccountID: sales, ItemID: item.ID, Quantity: "2", UnitPriceCents: 2100}},
	})
	check(t, err)
	_, err = j.PostInvoice(t.Context(), actor, company.Id, inv.ID)
	check(t, err)
	bill, err := j.SaveBill(t.Context(), actor, company.Id, ledger.BillInput{
		ContactID: contact.ID, BillDate: date, DueDate: date, BillType: "vendor",
		Lines: []ledger.DocumentLineInput{{AccountID: expense, Quantity: "1", UnitPriceCents: 3900}},
	})
	check(t, err)
	_, err = j.PostBill(t.Context(), actor, company.Id, bill.ID)
	check(t, err)
	bank := account(t, app, company.Id, "1000")
	receipt, err := j.SaveCustomerReceipt(t.Context(), actor, company.Id, ledger.CustomerReceiptInput{
		ContactID: contact.ID, ReceiptDate: date, DepositToAccountID: bank, AmountCents: 1000,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: inv.ID, AmountCents: 1000}},
	})
	check(t, err)
	_, err = j.PostCustomerReceipt(t.Context(), actor, company.Id, receipt.ID)
	check(t, err)
	payment, err := j.SaveBillPayment(t.Context(), actor, company.Id, ledger.BillPaymentInput{
		ContactID: contact.ID, PaymentDate: date, PaymentType: "vendor", PaidFromAccountID: bank, AmountCents: 900,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 900}},
	})
	check(t, err)
	_, err = j.PostBillPayment(t.Context(), actor, company.Id, payment.ID)
	check(t, err)
	deposit, err := j.SaveDeposit(t.Context(), actor, company.Id, ledger.DepositInput{
		DepositDate: date, BankAccountID: bank,
		Lines: []ledger.BankingLineInput{{AccountID: sales, AmountCents: 1234}},
	})
	check(t, err)
	_, err = j.PostDeposit(t.Context(), actor, company.Id, deposit.ID)
	check(t, err)
	employee, err := j.SaveContact(t.Context(), actor, company.Id, ledger.ContactInput{DisplayName: "Employee", IsEmployee: true, Active: true})
	check(t, err)
	_, err = j.SaveEmployeePayrollProfile(t.Context(), actor, company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly", RateCents: 2400, Active: true,
	})
	check(t, err)
	run, err := j.CreateAndCalculatePayRun(t.Context(), actor, company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: date, PeriodEnd: date, PayDate: date,
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "40"}},
	})
	check(t, err)
	_, err = ledger.BackfillPayrollAccounts(t.Context(), app, company.Id)
	check(t, err)
	_, err = j.PostPayRun(t.Context(), actor, company.Id, run.ID, ledger.PayRunPostingAccounts{})
	check(t, err)
	content := []byte("%PDF-1.4\ncompany attachment contents\n")
	file, err := filesystem.NewFileFromBytes(content, "receipt.pdf")
	check(t, err)
	saveFixture(t, app, "attachments", map[string]any{
		"company": company.Id, "attachable_type": "invoice", "attachable_id": inv.ID, "file": file,
		"mime_type": "application/pdf", "original_filename": "receipt.pdf", "size_bytes": len(content), "uploaded_by": auditUser.Id,
	})
	for i, tenant := range []*core.Record{company, other} {
		budget, err := app.FindCollectionByNameOrId("budgets")
		check(t, err)
		row := core.NewRecord(budget)
		row.Set("company", tenant.Id)
		row.Set("public_id", 1000+i)
		row.Set("name", "Company budget")
		row.Set("fiscal_year", 2026)
		check(t, app.Save(row))
		acct, err := app.FindFirstRecordByFilter("accounts", "company={:company} && code='4000'", dbx.Params{"company": tenant.Id})
		check(t, err)
		saveFixture(t, app, "budget_lines", map[string]any{"budget": row.Id, "account": acct.Id, "line_order": 1, "month_1_cents": 3900})
	}
	saveFixture(t, app, "report_sections", map[string]any{
		"company": company.Id, "statement": "income-statement",
		"settings": []map[string]any{{"name": "Sales", "group_key": "income", "accounts": []int64{sales}}},
	})
	return richFixture{app, owner, actor, company, other, auditUser, content}
}

func TestBackupRichRoundTrip(t *testing.T) {
	source := richCompany(t)
	filename, keys := writeExport(t, source.app, source.company.Id)
	before := companySnapshot(t, source.app, source.company.Id)
	otherBefore, _ := writeExport(t, source.app, source.other.Id)
	for _, dest := range []core.App{source.app, backupApp(t)} {
		t.Run(dest.DataDir(), func(t *testing.T) {
			importer, actor := fixtureUser(t, dest, "importer@example.test")
			var matched *core.Record
			if dest == source.app {
				matched = source.auditUser
			} else {
				matched, _ = fixtureUser(t, dest, "MATCHED@example.test")
				own, err := TrustedKeys(dest.DataDir(), "")
				check(t, err)
				if _, err := PreviewBundle(t.Context(), dest, filename, own); err == nil || !strings.Contains(err.Error(), "signature") {
					t.Fatalf("untrusted installation accepted: %v", err)
				}
			}
			created, err := Restore(t.Context(), dest, filename, keys, importer.Id)
			check(t, err)
			if created.ID == source.company.Id || dest == source.app && created.Slug == source.company.GetString("slug") {
				t.Fatalf("restored the source identity: %+v", created)
			}
			sourceReports := financialSnapshot(t, source.app, source.actor, source.company)
			rec, err := dest.FindRecordById("companies", created.ID)
			restoredReports := financialSnapshot(t, dest, actor, must(t, rec, err))
			if !reflect.DeepEqual(sourceReports, restoredReports) {
				t.Fatalf("financial snapshot changed\nsource=%+v\nrestored=%+v", sourceReports, restoredReports)
			}
			restored := companySnapshot(t, dest, created.ID)
			if !reflect.DeepEqual(before, restored) {
				t.Fatalf("table counts changed\nsource=%v\nrestored=%v", before, restored)
			}
			member, err := dest.FindRecordsByFilter("company_members", "company = {:id}", "", 0, 0, dbx.Params{"id": created.ID})
			check(t, err)
			wantRoles := map[string]string{importer.Id: "owner", matched.Id: "accountant"}
			if dest == source.app {
				wantRoles[source.owner.Id] = "owner"
			}
			actualRoles := map[string]string{}
			for _, rec := range member {
				actualRoles[rec.GetString("user")] = rec.GetString("role")
			}
			if !reflect.DeepEqual(actualRoles, wantRoles) {
				t.Fatalf("unexpected memberships: %v, want %v", actualRoles, wantRoles)
			}
			attachment, err := dest.FindFirstRecordByFilter("attachments", "company = {:id}", dbx.Params{"id": created.ID})
			check(t, err)
			if attachment.GetString("uploaded_by") != matched.Id {
				t.Fatal("historical actor was not mapped to the existing user")
			}
			invoice, err := dest.FindFirstRecordByFilter("invoices", "company = {:id}", dbx.Params{"id": created.ID})
			if must(t, invoice, err).GetInt64("public_id") != attachment.GetInt64("attachable_id") || invoice.GetString("posted_by_user") != importer.Id && dest != source.app {
				t.Fatal("attachment public ID or unmatched invoice poster was not remapped")
			}
			storage, err := dest.NewFilesystem()
			check(t, err)
			defer storage.Close()
			reader, err := storage.GetReader(attachment.BaseFilesPath() + "/" + attachment.GetString("file"))
			check(t, err)
			defer reader.Close()
			var contents bytes.Buffer
			_, err = contents.ReadFrom(reader)
			check(t, err)
			if !bytes.Equal(contents.Bytes(), source.content) {
				t.Fatal("attachment contents changed")
			}
			section, err := dest.FindFirstRecordByFilter("report_sections", "company={:company}", dbx.Params{"company": created.ID})
			check(t, err)
			var saved []struct {
				Accounts []int64 `json:"accounts"`
			}
			check(t, section.UnmarshalJSONField("settings", &saved))
			if len(saved) != 1 || !slices.Equal(saved[0].Accounts, []int64{account(t, dest, created.ID, "4000")}) {
				t.Fatalf("report settings references were not remapped: %+v", saved)
			}
			if err := assertRemappedInvoiceAudit(dest, created.ID, invoice); err != nil {
				t.Fatal(err)
			}
			verified, err := audit.Verify(dest, created.ID)
			if !must(t, verified, err).OK {
				t.Fatalf("restored audit is invalid: %+v", verified)
			}
			after, err := ledger.PeekSequence(dest, "company:"+created.ID+":invoice_no")
			want, sourceErr := ledger.PeekSequence(source.app, "company:"+source.company.Id+":invoice_no")
			if must(t, after, err) != must(t, want, sourceErr) {
				t.Fatal("restored document counter changed")
			}
		})
	}
	for _, pair := range []struct{ company, original string }{{source.company.Id, filename}, {source.other.Id, otherBefore}} {
		again, _ := writeExport(t, source.app, pair.company)
		before, err := os.ReadFile(pair.original)
		check(t, err)
		after, err := os.ReadFile(again)
		check(t, err)
		if !bytes.Equal(before, after) {
			t.Fatal("data or files changed in the source or unrelated company")
		}
	}
}

func companySnapshot(t *testing.T, app core.App, company string) map[string]int {
	t.Helper()
	counts := map[string]int{}
	tables, err := registry(app)
	check(t, err)
	for _, tbl := range tables {
		if tbl.name == "company_members" {
			continue
		}
		var n int
		scope := strings.ReplaceAll(tbl.scope(), "?1", "{:id}")
		check(t, app.DB().NewQuery("SELECT COUNT(*) FROM "+quote(tbl.name)+" WHERE "+scope).Bind(dbx.Params{"id": company}).Row(&n))
		counts[tbl.name] = n
	}
	return counts
}

func financialSnapshot(t *testing.T, app core.App, actor *access.Principal, company *core.Record) []string {
	t.Helper()
	j := ledger.NewService(app, testPolicy)
	ctx := context.Background()
	asOf := string(ledger.CompanyToday(company))
	tb, err := j.TrialBalance(ctx, actor, company.Id, asOf)
	check(t, err)
	var result []string
	for _, a := range tb.Accounts {
		result = append(result, fmt.Sprintf("TB %s %d %d", a.Code, a.DebitCents, a.CreditCents))
	}
	for _, k := range []ledger.AgingKind{ledger.AgingReceivable, ledger.AgingPayable} {
		report, err := j.AgingReport(ctx, actor, company.Id, asOf, k)
		check(t, err)
		result = append(result, fmt.Sprintf("%s %+v", k, report.Totals))
	}
	inv, err := j.InventoryValuation(ctx, actor, company.Id, asOf)
	check(t, err)
	result = append(result, fmt.Sprintf("stock %+v", inv.TotalValuationCents))
	bank, err := j.AccountRegister(ctx, actor, company.Id, account(t, app, company.Id, "1000"), "", asOf, "")
	check(t, err)
	for _, entry := range bank.Entries {
		result = append(result, fmt.Sprintf("bank %s %d %d", entry.EntryDate, entry.DebitCents, entry.CreditCents))
	}
	for tbl, col := range map[string]string{"invoices": "invoice_no", "bills": "bill_no", "deposits": "deposit_no", "pay_runs": "pay_run_no"} {
		var numbers []string
		check(t, app.DB().NewQuery("SELECT "+col+" FROM "+tbl+" WHERE company={:company} ORDER BY "+col).Bind(dbx.Params{"company": company.Id}).Column(&numbers))
		result = append(result, tbl+": "+strings.Join(numbers, ","))
	}
	slices.Sort(result)
	return result
}

func TestBackupMidRestoreFailureRollsBack(t *testing.T) {
	f := richCompany(t)
	filename, keys := writeExport(t, f.app, f.company.Id)
	for _, point := range []string{"rows", "integrity", "files", "membership"} {
		t.Run(point, func(t *testing.T) {
			before := entireState(t, f.app)
			injected := fmt.Errorf("injected %s failure", point)
			_, err := restore(t.Context(), f.app, f.app.RunInTransaction, filename, keys, f.owner.Id, restoreOptions{
				checkpoint: func(current string) error {
					if current == point {
						return injected
					}
					return nil
				},
			})
			if err == nil || !strings.Contains(err.Error(), injected.Error()) {
				t.Fatalf("got %v, expected injected error", err)
			}
			if after := entireState(t, f.app); !reflect.DeepEqual(before, after) {
				t.Fatalf("restore left state behind\n before %v\n after %v", before, after)
			}
		})
	}
}

func entireState(t *testing.T, app core.App) map[string]int {
	t.Helper()
	counts := map[string]int{}
	tables, err := registry(app)
	check(t, err)
	for _, name := range append(slices.Collect(func(yield func(string) bool) {
		for k := range tables {
			if !yield(k) {
				return
			}
		}
	}), "users", "company_members") {
		var n int
		check(t, app.DB().NewQuery("SELECT COUNT(*) FROM "+quote(name)).Row(&n))
		counts[name] = n
	}
	check(t, filepath.WalkDir(filepath.Join(app.DataDir(), "storage"), func(path string, e os.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !e.IsDir() {
			counts[path] = 1
		}
		return nil
	}))
	return counts
}

type pausedBackupWriter struct {
	buf     bytes.Buffer
	once    sync.Once
	started chan struct{}
	resume  chan struct{}
}

func (w *pausedBackupWriter) Write(content []byte) (int, error) {
	w.once.Do(func() {
		close(w.started)
		<-w.resume
	})
	return w.buf.Write(content)
}

func TestBackupSnapshotAllowsConcurrentWriters(t *testing.T) {
	f := richCompany(t)
	w := &pausedBackupWriter{started: make(chan struct{}), resume: make(chan struct{})}
	result := make(chan error, 1)
	go func() { result <- Export(t.Context(), f.app, f.company.Id, w) }()
	select {
	case <-w.started:
	case err := <-result:
		t.Fatalf("export ended before writing: %v", err)
	case <-time.After(5 * time.Second):
		close(w.resume)
		t.Fatal("export did not start")
	}
	updated := make(chan error, 1)
	go func() {
		_, err := f.app.DB().NewQuery("UPDATE contacts SET display_name='Updated during snapshot' WHERE company={:id} AND display_name='Buyer and Supplier'").
			Bind(dbx.Params{"id": f.company.Id}).Execute()
		updated <- err
	}()
	select {
	case err := <-updated:
		close(w.resume)
		check(t, err)
	case <-time.After(2 * time.Second):
		close(w.resume)
		<-result
		<-updated
		t.Fatal("tenant export held the SQLite write lock")
	}
	check(t, <-result)
	name := filepath.Join(t.TempDir(), "snapshot.zip")
	check(t, os.WriteFile(name, w.buf.Bytes(), 0o600))
	_, entries := readPackage(t, name)
	var contents bytes.Buffer
	for _, entry := range entries {
		check(t, entry.write(&contents))
	}
	if !bytes.Contains(contents.Bytes(), []byte("Buyer and Supplier")) || bytes.Contains(contents.Bytes(), []byte("Updated during snapshot")) {
		t.Fatal("export mixed pre-write and post-write data")
	}
}

func assertRemappedInvoiceAudit(app core.App, company string, invoice *core.Record) error {
	event, err := app.FindFirstRecordByFilter("ll_audit_rows", "company={:company} && action='invoice.posted'", dbx.Params{"company": company})
	if err != nil {
		return err
	}
	var payload struct {
		Journal int64 `json:"journal_id"`
	}
	if err := event.UnmarshalJSONField("payload", &payload); err != nil {
		return err
	}
	journal, err := app.FindRecordById("journal_entries", invoice.GetString("journal_entry"))
	if err != nil {
		return err
	}
	if event.GetString("resource_id") != invoice.Id || payload.Journal != journal.GetInt64("public_id") {
		return fmt.Errorf("invoice audit references do not identify the restored invoice and journal")
	}
	return nil
}

// Folder sharing follows the memberships that are restored. A promoted inbox
// item points at the restored document, and the forwarding address stays behind.
func TestBackupRestoresFoldersAndInbox(t *testing.T) {
	f := richCompany(t)
	members, err := f.app.FindRecordsByFilter("company_members", "company = {:c}", "", 0, 0, dbx.Params{"c": f.company.Id})
	check(t, err)
	var owner, kept string
	for _, m := range members {
		if m.GetString("user") == f.owner.Id {
			owner = m.Id
		} else if m.GetString("user") == f.auditUser.Id {
			kept = m.Id
		}
	}
	if owner == "" || kept == "" {
		t.Fatal("fixture memberships")
	}
	folder := saveFixture(t, f.app, "document_folders", map[string]any{"company": f.company.Id, "public_id": 41, "name": "Shared",
		"created_by_member": owner, "viewer_members": []string{owner, kept}})
	saveFixture(t, f.app, "document_folders", map[string]any{"company": f.company.Id, "public_id": 42, "name": "Child", "parent_folder": folder.Id, "created_by_member": kept})
	bill := saveFixture(t, f.app, "bills", map[string]any{"company": f.company.Id, "public_id": 990001, "contact": mustFirst(t, f.app, "contacts", f.company.Id).Id,
		"bill_type": "vendor", "bill_no": "B-INBOX", "bill_date": "2026-01-01", "due_date": "2026-01-01", "status": "draft"})
	account := mustFirst(t, f.app, "accounts", f.company.Id)
	saveFixture(t, f.app, "inbox_items", map[string]any{"company": f.company.Id, "public_id": 43, "source": "upload", "status": "promoted",
		"promoted_document_type": "reimbursement", "promoted_document_id": bill.GetInt64("public_id"),
		"extracted": map[string]any{"vendor": "V", "suggested_account_id": account.GetInt64("public_id")}})
	saveFixture(t, f.app, "inbox_items", map[string]any{"company": f.company.Id, "public_id": 44, "source": "email", "status": "pending"})
	f.company.Set("inbound_email_token", "forwarding-credential")
	f.company.Set("inbound_email_enabled", true)
	check(t, f.app.Save(f.company))

	bundle, keys := writeExport(t, f.app, f.company.Id)
	raw, err := os.ReadFile(bundle)
	check(t, err)
	_, entries := readPackage(t, bundle)
	for _, entry := range entries {
		var b bytes.Buffer
		check(t, entry.write(&b))
		if bytes.Contains(b.Bytes(), []byte("forwarding-credential")) || bytes.Contains(raw, []byte("forwarding-credential")) {
			t.Fatal("the forwarding address was exported")
		}
	}
	// The source owner imports it, so the old owner membership is not restored.
	created, err := Restore(t.Context(), f.app, bundle, keys, f.owner.Id)
	check(t, err)
	find := func(table, filter string) *core.Record {
		t.Helper()
		rec, err := f.app.FindFirstRecordByFilter(table, "company = {:c} && "+filter, dbx.Params{"c": created.ID})
		return must(t, rec, err)
	}
	newKept := find("company_members", "user = '"+f.auditUser.Id+"'")
	parent, child := find("document_folders", "name = 'Shared'"), find("document_folders", "name = 'Child'")
	var viewers []string
	check(t, parent.UnmarshalJSONField("viewer_members", &viewers))
	if parent.GetString("created_by_member") != "" || !reflect.DeepEqual(viewers, []string{newKept.Id}) ||
		child.GetString("parent_folder") != parent.Id || child.GetString("created_by_member") != newKept.Id {
		t.Fatalf("folders = %v %v", parent, child)
	}
	item := find("inbox_items", "status = 'promoted'")
	newAccount := find("accounts", "code = '"+account.GetString("code")+"'")
	if item.GetInt64("promoted_document_id") != find("bills", "bill_no = 'B-INBOX'").GetInt64("public_id") ||
		!strings.Contains(item.GetString("extracted"), fmt.Sprintf(`"suggested_account_id":%d`, newAccount.GetInt64("public_id"))) {
		t.Fatalf("item = %v", item)
	}
	if find("inbox_items", "source = 'email'").GetString("status") != "needs_review" {
		t.Fatal("a pending read was restored as pending")
	}
	rec, err := f.app.FindRecordById("companies", created.ID)
	if must(t, rec, err).GetString("inbound_email_token") != "" || rec.GetBool("inbound_email_enabled") {
		t.Fatal("inbound email was restored")
	}
	// The restored company can itself be exported.
	writeExport(t, f.app, created.ID)
}

func mustFirst(t *testing.T, app core.App, table, company string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(table, "company = {:c}", dbx.Params{"c": company})
	return must(t, rec, err)
}
