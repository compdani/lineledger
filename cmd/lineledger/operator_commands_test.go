package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
)

func operatorTestApp(t *testing.T) (*core.BaseApp, *core.Record) {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	collection, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	company := core.NewRecord(collection)
	company.Set("name", "Operator Command Co")
	company.Set("slug", "operator-command-co")
	company.Set("active", true)
	company.Set("fiscal_year_start_month", 1)
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	return app, company
}

func TestAuditVerifyCommandReportsTheChain(t *testing.T) {
	app, company := operatorTestApp(t)
	if err := app.RunInTransaction(func(tx core.App) error {
		return audit.Append(tx, audit.Event{
			CompanyID: company.Id, ActorCollection: "users", ActorID: "fixture",
			Action: "account.created", ResourceType: "account", ResourceID: "fixture-account",
			OccurredAt: time.Now().UTC(), Payload: map[string]any{"code": "1000"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	command := newAuditVerifyCommand(app)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{company.GetString("slug")})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "checked 1 row(s), 0 issue(s)") || !strings.Contains(output.String(), "Audit chain intact.") {
		t.Fatalf("output = %q", output.String())
	}
	command.SetArgs([]string{"missing-company"})
	if err := command.Execute(); err == nil {
		t.Fatal("missing company succeeded")
	}
}

func TestIntegrityCheckIncludesTheAuditHashChain(t *testing.T) {
	app, company := operatorTestApp(t)
	if err := app.RunInTransaction(func(tx core.App) error {
		return audit.Append(tx, audit.Event{
			CompanyID: company.Id, ActorCollection: "users", ActorID: "fixture",
			Action: "account.created", ResourceType: "account", ResourceID: "fixture-account",
			OccurredAt: time.Now().UTC(), Payload: map[string]any{"code": "1000"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	// This app is disposable; lift the append-only trigger only to forge the
	// tamper an operator would otherwise need database access to perform.
	if _, err := app.DB().NewQuery("DROP TRIGGER IF EXISTS " + audit.TriggerNoUpdate).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(
		"UPDATE ll_audit_rows SET payload = '{\"code\":\"9999\"}' WHERE company = {:company}",
	).Bind(map[string]any{"company": company.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	command := newIntegrityCheckCommand(app)
	var output, diagnostics bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&diagnostics)
	command.SetArgs([]string{company.GetString("slug"), "--no-alert"})
	if err := command.Execute(); err == nil {
		t.Fatal("tampered audit chain did not fail integrity:check")
	}
	if !strings.Contains(diagnostics.String(), "Audit hash chain failed verification") {
		t.Fatalf("integrity diagnostics = %q", diagnostics.String())
	}
}

func TestIntegrityCheckFixRepairsBalanceCache(t *testing.T) {
	app, company := operatorTestApp(t)
	accounts, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatal(err)
	}
	account := core.NewRecord(accounts)
	account.Load(map[string]any{
		"company": company.Id, "public_id": 1, "code": "1000", "name": "Cash",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
		"balance_cents": 123,
	})
	if err := app.Save(account); err != nil {
		t.Fatal(err)
	}
	command := newIntegrityCheckCommand(app)
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{company.GetString("slug")})
	if err := command.Execute(); err == nil {
		t.Fatal("drifted balance cache did not fail the check")
	}
	command = newIntegrityCheckCommand(app)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{company.GetString("slug"), "--fix", "--no-alert"})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Ledger integrity OK.") {
		t.Fatalf("fix output = %q", output.String())
	}
	stored, err := app.FindRecordById(ledger.CollectionAccounts, account.Id)
	if err != nil || stored.GetInt64("balance_cents") != 0 {
		t.Fatalf("repaired balance = %d, %v", stored.GetInt64("balance_cents"), err)
	}
}

func TestAppUpgradeDryRunAndVerify(t *testing.T) {
	app, company := operatorTestApp(t)
	command := newUpgradeCommand(app)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--dry-run", "--verify", "--company", company.GetString("slug")})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Dry run") || !strings.Contains(output.String(), "up to date") ||
		!strings.Contains(output.String(), "Integrity check: passed.") {
		t.Fatalf("dry-run output = %q", output.String())
	}
	command = newUpgradeCommand(app)
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--company", "missing-company"})
	if err := command.Execute(); err == nil {
		t.Fatal("unknown --company succeeded")
	}
}

func TestIntegrityCheckFixRepairsPaymentCacheWithAudit(t *testing.T) {
	app, company := operatorTestApp(t)
	exec := func(query string, params map[string]any) {
		t.Helper()
		if _, err := app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Format("2006-01-02 15:04:05.000Z")
	contacts, err := app.FindCollectionByNameOrId("contacts")
	if err != nil {
		t.Fatal(err)
	}
	contact := core.NewRecord(contacts)
	contact.Load(map[string]any{"company": company.Id, "public_id": 1, "display_name": "Fix Customer", "email": "fix@example.test"})
	if err := app.Save(contact); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO customer_receipts (id, public_id, company, contact, receipt_no, receipt_date, deposit_to_account,
		amount_cents, status, deleted_at, created, updated)
		VALUES ('receiptfix00001', 1, {:company}, {:contact}, 'REC-FIX', '2026-01-10', '', 7000, 'posted', '', {:now}, {:now})`,
		map[string]any{"company": company.Id, "contact": contact.Id, "now": now})
	exec(`INSERT INTO invoices (id, public_id, company, contact, invoice_no, invoice_date, due_date, status,
		subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
		VALUES ('invoicefix00001', 1, {:company}, {:contact}, 'INV-FIX', '2026-01-01', '2026-02-01', 'partial', 10000, 0, 10000, 9000, 0, '', {:now}, {:now})`,
		map[string]any{"company": company.Id, "contact": contact.Id, "now": now})
	exec(`INSERT INTO invoices (id, public_id, company, contact, invoice_no, invoice_date, due_date, status,
		subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
		VALUES ('invoicefix00002', 2, {:company}, {:contact}, 'INV-FIX-2', '2026-01-01', '2026-02-01', 'partial', 10000, 0, 10000, 9000, 3000, '', {:now}, {:now})`,
		map[string]any{"company": company.Id, "contact": contact.Id, "now": now})
	exec(`INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
		VALUES ('applyfix0000002', 2, {:company}, 'receiptfix00001', 'invoicefix00002', 7000, {:now}, {:now})`,
		map[string]any{"company": company.Id, "now": now})
	exec(`INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
		VALUES ('applyfix0000001', 1, {:company}, 'receiptfix00001', 'invoicefix00001', 7000, {:now}, {:now})`,
		map[string]any{"company": company.Id, "now": now})

	command := newIntegrityCheckCommand(app)
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{company.GetString("slug"), "--no-alert"})
	if err := command.Execute(); err == nil {
		t.Fatal("drifted paid cache did not fail the check")
	}
	command = newIntegrityCheckCommand(app)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{company.GetString("slug"), "--fix", "--no-alert"})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Ledger integrity OK.") {
		t.Fatalf("fix output = %q", output.String())
	}
	stored, err := app.FindRecordById(ledger.CollectionInvoices, "invoicefix00001")
	if err != nil || stored.GetInt64("amount_paid_cents") != 7000 || stored.GetString("status") != "partial" {
		t.Fatalf("repaired invoice = %+v, %v", stored, err)
	}
	// The reconciled part counts toward settlement, as it does when posting.
	if err := app.RunInTransaction(func(tx core.App) error {
		second, err := tx.FindRecordById(ledger.CollectionInvoices, "invoicefix00002")
		if err != nil {
			return err
		}
		return ledger.RepairPaidCache(tx, second, 7000)
	}); err != nil {
		t.Fatal(err)
	}
	second, err := app.FindRecordById(ledger.CollectionInvoices, "invoicefix00002")
	if err != nil || second.GetString("status") != "paid" {
		t.Fatalf("settled invoice = %v, %v", second.GetString("status"), err)
	}
	var action string
	if err := app.DB().NewQuery("SELECT action FROM ll_audit_rows WHERE company = {:company} ORDER BY sequence DESC LIMIT 1").
		Bind(map[string]any{"company": company.Id}).Row(&action); err != nil {
		t.Fatal(err)
	}
	if action != "integrity.payment_cache_repaired" {
		t.Fatalf("audit action = %q", action)
	}
}
