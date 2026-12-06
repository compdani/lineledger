package postingtest

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// Accounts restored from a QuickBooks backup carry the reconciliation
// adjustment accounts QuickBooks remembered. They outrank the name guess.
func TestBankReconciliationDefaultsFromQuickBooksBackup(t *testing.T) {
	env := newBankRecTestEnv(t)
	bank := env.insertAccount(env.company, 9101, "1000", "Operating Checking", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9103, "6010", "Bank Fees", "expense", "expense", "debit", "")
	fees := env.insertAccount(env.company, 9105, "6020", "Wire Costs", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 9104, "4900", "Interest Income", "income", "other_income", "credit", "")
	yield := env.insertAccount(env.company, 9106, "4910", "Savings Yield", "income", "other_income", "credit", "")
	other := env.insertAccount(env.company, 9107, "6030", "Other Backup Fees", "expense", "expense", "debit", "")

	restored := func(recordID string, ref map[string]any) {
		t.Helper()
		if err := env.app.RunInTransaction(func(tx core.App) error {
			return audit.Append(tx, audit.Event{
				CompanyID: env.company.Id, ActorCollection: "users", ActorID: env.owner.Id,
				Action: "account.created", ResourceType: "account", ResourceID: recordID,
				OccurredAt: time.Now().UTC(), Payload: map[string]any{"quickbooks_backup": ref},
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	restored(bank.Id, map[string]any{"sha256": "backup-a", "id": 34, "type_code": 0, "service_charge_id": 8, "interest_id": 79})
	restored(fees.Id, map[string]any{"sha256": "backup-a", "id": 8, "type_code": 12})
	restored(yield.Id, map[string]any{"sha256": "backup-a", "id": 79, "type_code": 13})
	// The same source ID from a different backup is not a match.
	restored(other.Id, map[string]any{"sha256": "backup-b", "id": 8, "type_code": 12})

	const base = web.APIPrefix + "/companies/juniper-co/bank-reconciliations?account_id=9101"
	defaults := func() *web.BankReconciliationDefaults {
		t.Helper()
		var ws web.BankReconciliationWorkspace
		if err := json.Unmarshal(env.doJSON(http.MethodGet, base, "", env.ownerTok, http.StatusOK).Body.Bytes(), &ws); err != nil {
			t.Fatal(err)
		}
		if ws.Defaults == nil || ws.Defaults.ServiceChargeAccountID == nil || ws.Defaults.InterestEarnedAccountID == nil {
			t.Fatalf("missing defaults: %+v", ws.Defaults)
		}
		return ws.Defaults
	}
	if d := defaults(); *d.ServiceChargeAccountID != 9105 || *d.InterestEarnedAccountID != 9106 {
		t.Fatalf("defaults = %d / %d, want the QuickBooks accounts 9105 / 9106", *d.ServiceChargeAccountID, *d.InterestEarnedAccountID)
	}

	// An inactive imported account falls back to the guess.
	yield.Set("is_active", false)
	if err := env.app.Save(yield); err != nil {
		t.Fatal(err)
	}
	if d := defaults(); *d.ServiceChargeAccountID != 9105 || *d.InterestEarnedAccountID != 9104 {
		t.Fatalf("defaults = %d / %d, want 9105 / guessed 9104", *d.ServiceChargeAccountID, *d.InterestEarnedAccountID)
	}

	// The ledger lookup itself returns public IDs.
	sc, interest, err := ledger.QuickBooksBackupReconciliationAccounts(t.Context(), env.app, env.company.Id, bank.Id)
	if err != nil || sc != 9105 || interest != 0 {
		t.Fatalf("lookup = %d / %d, %v", sc, interest, err)
	}
}
