package ops

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

func newOperatorTestCompany(t *testing.T) (*core.BaseApp, *core.Record) {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	companies, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	company := core.NewRecord(companies)
	company.Set("name", "Audit command fixture")
	company.Set("slug", "audit-command-fixture")
	company.Set("fiscal_year_start_month", 1)
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	return app, company
}

func TestAuditVerifyCommand(t *testing.T) {
	app, company := newOperatorTestCompany(t)
	if err := app.RunInTransaction(func(txApp core.App) error {
		return audit.Append(txApp, audit.Event{
			CompanyID: company.Id, ActorCollection: "users", ActorID: "fixture-staff",
			Action: "account.created", ResourceType: "account", ResourceID: "fixture-account",
			OccurredAt: time.Now().UTC(), Payload: map[string]any{"code": "1000"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	command := newOperatorCommand(app, nil)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetArgs([]string{"audit-verify", company.GetString("slug")})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	var report audit.Report
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.CheckedRows != 1 || report.LastSequence != 1 || report.CompanyID != company.Id {
		t.Fatalf("unexpected report: %+v", report)
	}
	command.SetArgs([]string{"audit-verify", "unknown-company"})
	if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Fatalf("unknown company error = %v", err)
	}
}

func TestLedgerCheckCommand(t *testing.T) {
	app, company := newOperatorTestCompany(t)
	accounts, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatal(err)
	}
	account := core.NewRecord(accounts)
	account.Load(map[string]any{
		"company": company.Id, "public_id": 1, "code": "1000", "name": "Cash",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	if err := app.Save(account); err != nil {
		t.Fatal(err)
	}

	run := func() (ledger.IntegrityReport, error) {
		t.Helper()
		command := newOperatorCommand(app, nil)
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetErr(&bytes.Buffer{})
		command.SetArgs([]string{"ledger-check", company.GetString("slug")})
		runErr := command.Execute()
		var report ledger.IntegrityReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatalf("invalid integrity report: %v (command error %v)", err, runErr)
		}
		return report, runErr
	}
	healthy, err := run()
	if err != nil || !healthy.OK || healthy.CompanyID != company.Id || healthy.CheckedAccounts != 1 {
		t.Fatalf("healthy ledger: %+v, %v", healthy, err)
	}

	account.Set("balance_cents", 123)
	if err := app.Save(account); err != nil {
		t.Fatal(err)
	}
	inconsistent, err := run()
	if err == nil || inconsistent.OK || len(inconsistent.Issues) != 1 ||
		inconsistent.Issues[0].Code != ledger.IssueBalanceCacheMismatch {
		t.Fatalf("inconsistent ledger: %+v, %v", inconsistent, err)
	}
	stored, err := app.FindRecordById(ledger.CollectionAccounts, account.Id)
	if err != nil || stored.GetInt("balance_cents") != 123 {
		t.Fatalf("ledger check did not preserve stored balance: %v", err)
	}
}
