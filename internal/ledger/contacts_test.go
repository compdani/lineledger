package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	_ "github.com/compdani/lineledger/migrations"
)

func TestContactSave(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "   ", IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("blank name err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "No Role", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("missing role err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: strings.Repeat("a", 256), IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("long name err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ExpectedUpdated: "2020-01-01 00:00:00.000Z",
		DisplayName:     "Should Not Create", IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("create expected_updated err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.salesActor, env.company.Id, ledger.ContactInput{
		DisplayName: "Vendor Only", IsVendor: true, Active: true,
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("customers clerk creating a vendor err = %v", err)
	}

	created, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName:  "  Acme Tools  ",
		CompanyName:  "Acme",
		FirstName:    "Ada",
		Email:        "ada@acme.test",
		Phone:        "555-0100",
		IsCustomer:   true,
		BillingCity:  "Toronto",
		BillingLine1: "1 King St",
		Notes:        "Preferred customer",
		Active:       true,
	})
	if err != nil {
		t.Fatalf("create contact: %v", err)
	}
	if created.ID != 1 || created.DisplayName != "Acme Tools" || !created.IsCustomer || created.IsVendor ||
		!created.Active || created.Email != "ada@acme.test" || created.BillingCity != "Toronto" ||
		created.Updated == "" || created.Created == "" {
		t.Fatalf("create result = %+v", created)
	}

	if _, err := svc.SaveContact(ctx, env.otherActor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		DisplayName: "Hijack", IsCustomer: true, Active: true,
	}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-tenant update err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.otherActor, env.other.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		DisplayName: "Hijack", IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrContactNotFound) {
		t.Fatalf("other company lookup err = %v", err)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, created.ID).GetString("display_name"); got != "Acme Tools" {
		t.Fatalf("cross-tenant update stored %q", got)
	}

	renamed, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		DisplayName: "Acme Industrial", CompanyName: "Acme", FirstName: "Ada",
		Email: "ada@acme.test", Phone: "555-0100", IsCustomer: true, IsVendor: true,
		BillingCity: "Toronto", BillingLine1: "1 King St", Notes: "Preferred customer", Active: true,
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.DisplayName != "Acme Industrial" || !renamed.IsVendor || renamed.Updated == created.Updated {
		t.Fatalf("rename result = %+v", renamed)
	}

	unchanged, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		DisplayName: "Acme Industrial", CompanyName: "Acme", FirstName: "Ada",
		Email: "ada@acme.test", Phone: "555-0100", IsCustomer: true, IsVendor: true,
		BillingCity: "Toronto", BillingLine1: "1 King St", Notes: "Preferred customer", Active: true,
	})
	if err != nil {
		t.Fatalf("unchanged stale update: %v", err)
	}
	if unchanged.Updated != renamed.Updated {
		t.Fatalf("unchanged update rewrote timestamp %q -> %q", renamed.Updated, unchanged.Updated)
	}
	if got := contactAuditCount(t, env.app, "contact.updated"); got != 1 {
		t.Fatalf("contact.updated audit rows = %d, want 1", got)
	}

	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		DisplayName: "Stale Name", IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrContactConflict) {
		t.Fatalf("stale update err = %v", err)
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, DisplayName: "Missing Token", IsCustomer: true, Active: true,
	}); !errors.Is(err, ledger.ErrContactConflict) {
		t.Fatalf("empty expected_updated err = %v", err)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, created.ID).GetString("display_name"); got != "Acme Industrial" {
		t.Fatalf("stale update stored %q", got)
	}

	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.CheckedRows != 2 {
		t.Fatalf("contact save audit chain = %+v", report)
	}
}

func TestContactMerge(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, 1, 1); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("self merge err = %v", err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, 0, 1); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("zero source err = %v", err)
	}

	source, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Source Vendor",
		CompanyName: "Source Co",
		Email:       "source@example.test",
		Phone:       "111",
		TaxNumber:   "TAX-1",
		IsVendor:    true,
		IsEmployee:  true,
		Active:      true,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	target, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Target Customer",
		Phone:       "555",
		IsCustomer:  true,
		Active:      true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.MergeContact(ctx, env.otherActor, env.company.Id, source.ID, target.ID); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-tenant merge err = %v", err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, source.ID, 999); !errors.Is(err, ledger.ErrContactNotFound) {
		t.Fatalf("missing target err = %v", err)
	}

	sourceRec := contactByPublicID(t, env.app, env.company.Id, source.ID)
	targetRec := contactByPublicID(t, env.app, env.company.Id, target.ID)
	sourceRec.Set("is_active", false)
	if err := env.app.Save(sourceRec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, source.ID, target.ID); !errors.Is(err, ledger.ErrContactNotFound) {
		t.Fatalf("inactive source err = %v", err)
	}
	sourceRec.Set("is_active", true)
	if err := env.app.Save(sourceRec); err != nil {
		t.Fatal(err)
	}

	account := env.insertAccount(t, env.company, 700001, "1000", "Cash", "asset", "bank", "debit", false)
	otherAccount := env.insertAccount(t, env.other, 700002, "1000", "Cash", "asset", "bank", "debit", false)
	entry := insertContactJournal(t, env, env.company, 880001, "JE-CONTACT-1")
	otherEntry := insertContactJournal(t, env, env.other, 880002, "JE-CONTACT-2")
	insertContactLine(t, env, env.company, entry, account, sourceRec, 880011)
	insertContactLine(t, env, env.company, entry, account, sourceRec, 880012)
	insertContactLine(t, env, env.company, entry, account, targetRec, 880013)
	insertContactLine(t, env, env.other, otherEntry, otherAccount, sourceRec, 880014)
	insertContactInvoice(t, env, env.company, sourceRec, 880021, "INV-SRC")
	insertContactBill(t, env, env.company, sourceRec, 880022, "BILL-SRC")

	merged, err := svc.MergeContact(ctx, env.actor, env.company.Id, source.ID, target.ID)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if merged.SourceID != source.ID || merged.Target.ID != target.ID ||
		merged.Target.DisplayName != "Target Customer" || merged.Target.Phone != "555" ||
		merged.Target.Email != "source@example.test" || merged.Target.CompanyName != "Source Co" ||
		merged.Target.TaxNumber != "TAX-1" ||
		!merged.Target.IsCustomer || !merged.Target.IsVendor || !merged.Target.IsEmployee ||
		merged.MovedReferences["journal_lines"] != 2 ||
		merged.MovedReferences["invoices"] != 1 ||
		merged.MovedReferences["bills"] != 1 {
		t.Fatalf("merge result = %+v", merged)
	}

	sourceAfter := contactByPublicID(t, env.app, env.company.Id, source.ID)
	if sourceAfter.GetBool("is_active") || sourceAfter.GetDateTime("deleted_at").IsZero() {
		t.Fatal("source was not soft-deleted")
	}
	targetAfter := contactByPublicID(t, env.app, env.company.Id, target.ID)
	if countContactRefs(t, env.app, "journal_lines", "contact", env.company.Id, sourceRec.Id) != 0 ||
		countContactRefs(t, env.app, "invoices", "contact", env.company.Id, sourceRec.Id) != 0 ||
		countContactRefs(t, env.app, "bills", "contact", env.company.Id, sourceRec.Id) != 0 {
		t.Fatal("source still has company references")
	}
	if countContactRefs(t, env.app, "journal_lines", "contact", env.company.Id, targetRec.Id) != 3 {
		t.Fatal("target did not receive the source journal lines")
	}
	if countContactRefs(t, env.app, "journal_lines", "contact", env.other.Id, sourceRec.Id) != 1 {
		t.Fatal("merge repointed another company's journal line")
	}
	if targetAfter.GetString("phone") != "555" || targetAfter.GetString("email") != "source@example.test" {
		t.Fatalf("target fields = phone %q email %q", targetAfter.GetString("phone"), targetAfter.GetString("email"))
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: source.ID, ExpectedUpdated: source.Updated,
		DisplayName: "Source Vendor", IsVendor: true, Active: true,
	}); !errors.Is(err, ledger.ErrContactNotFound) {
		t.Fatalf("update soft-deleted source err = %v", err)
	}

	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.CheckedRows != 3 || contactAuditCount(t, env.app, "contact.merged") != 1 {
		t.Fatalf("merge audit chain = %+v", report)
	}
}

func contactByPublicID(t *testing.T, app core.App, companyID string, publicID int64) *core.Record {
	t.Helper()
	record, err := app.FindFirstRecordByFilter(
		ledger.CollectionContacts,
		"company = {:company} && public_id = {:public_id}",
		dbx.Params{"company": companyID, "public_id": publicID},
	)
	if err != nil {
		t.Fatalf("find contact %d: %v", publicID, err)
	}
	return record
}

func contactAuditCount(t *testing.T, app core.App, action string) int {
	t.Helper()
	rows, err := app.FindRecordsByFilter(
		ledger.CollectionAuditRows,
		"action = {:action} && resource_type = 'contact'",
		"",
		0,
		0,
		dbx.Params{"action": action},
	)
	if err != nil {
		t.Fatalf("list contact audit rows: %v", err)
	}
	return len(rows)
}

func countContactRefs(t *testing.T, app core.App, table, column, companyID, contactID string) int {
	t.Helper()
	var n int
	err := app.DB().NewQuery(
		"SELECT COUNT(*) FROM `" + table + "` WHERE company = {:company} AND `" + column + "` = {:contact}",
	).Bind(dbx.Params{"company": companyID, "contact": contactID}).Row(&n)
	if err != nil {
		t.Fatalf("count %s.%s: %v", table, column, err)
	}
	return n
}

func insertContactJournal(t *testing.T, env *accountEnv, company *core.Record, publicID int64, entryNo string) *core.Record {
	t.Helper()
	record := core.NewRecord(env.collection(ledger.CollectionJournalEntries))
	record.Set("public_id", publicID)
	record.Set("company", company.Id)
	record.Set("entry_no", entryNo)
	record.Set("entry_date", "2026-06-01")
	record.Set("revision", 1)
	env.save(record, entryNo)
	return record
}

func insertContactLine(t *testing.T, env *accountEnv, company, entry, account, contact *core.Record, publicID int64) {
	t.Helper()
	line := core.NewRecord(env.collection(ledger.CollectionJournalLines))
	line.Set("public_id", publicID)
	line.Set("journal_entry", entry.Id)
	line.Set("account", account.Id)
	line.Set("company", company.Id)
	line.Set("contact", contact.Id)
	line.Set("debit_cents", 100)
	line.Set("credit_cents", 0)
	line.Set("line_order", 0)
	line.Set("is_posted", false)
	env.save(line, "contact journal line")
}

func insertContactInvoice(t *testing.T, env *accountEnv, company, contact *core.Record, publicID int64, number string) {
	t.Helper()
	record := core.NewRecord(env.collection(ledger.CollectionInvoices))
	record.Set("public_id", publicID)
	record.Set("company", company.Id)
	record.Set("contact", contact.Id)
	record.Set("invoice_no", number)
	record.Set("invoice_date", "2026-06-01")
	record.Set("due_date", "2026-06-15")
	record.Set("status", "draft")
	record.Set("subtotal_cents", 100)
	record.Set("tax_cents", 0)
	record.Set("total_cents", 100)
	env.save(record, number)
}

func insertContactBill(t *testing.T, env *accountEnv, company, contact *core.Record, publicID int64, number string) {
	t.Helper()
	record := core.NewRecord(env.collection(ledger.CollectionBills))
	record.Set("public_id", publicID)
	record.Set("company", company.Id)
	record.Set("contact", contact.Id)
	record.Set("bill_type", "vendor")
	record.Set("bill_no", number)
	record.Set("bill_date", "2026-06-01")
	record.Set("due_date", "2026-06-15")
	record.Set("status", "draft")
	record.Set("subtotal_cents", 100)
	record.Set("tax_cents", 0)
	record.Set("total_cents", 100)
	env.save(record, number)
}
