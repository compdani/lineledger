package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
)

const auditActionAccountMerged = "account.merged"

// accountMergeReference is one relation that follows the survived account,
// matching App\Services\Merge\AccountReferenceRegistry::columns(). accounts.parent
// is handled separately because the row itself is soft-deleted.
type accountMergeReference struct {
	table, column string
}

var accountMergeReferences = []accountMergeReference{
	{"asset_categories", "asset_account"},
	{"asset_categories", "accum_depreciation_account"},
	{"asset_categories", "depreciation_expense_account"},
	{"assets", "asset_account"},
	{"assets", "accum_depreciation_account"},
	{"assets", "depreciation_expense_account"},
	{"bank_import_profiles", "account"},
	{"bank_reconciliations", "account"},
	{"bank_reconciliations", "service_charge_account"},
	{"bank_reconciliations", "interest_earned_account"},
	{"bank_rules", "action_account"},
	{"bank_statement_imports", "account"},
	{"bank_statement_lines", "account"},
	{"bank_statement_lines", "suggested_account"},
	{"bill_lines", "account"},
	{"bill_payments", "paid_from_account"},
	{"budget_lines", "account"},
	{"cheque_lines", "account"},
	{"cheques", "bank_account"},
	{"companies", "exchange_gain_loss_account"},
	{"companies", "unrealized_gain_loss_account"},
	{"companies", "default_inventory_asset_account"},
	{"companies", "default_cogs_account"},
	{"company_currencies", "ar_account"},
	{"company_currencies", "ap_account"},
	{"company_currencies", "gain_loss_account"},
	{"contacts", "default_income_account"},
	{"contacts", "default_expense_account"},
	{"credit_memo_lines", "account"},
	{"customer_receipts", "deposit_to_account"},
	{"deposit_lines", "account"},
	{"deposits", "bank_account"},
	{"donations", "deposit_to_account"},
	{"donations", "revenue_account"},
	{"donations", "deferred_account"},
	{"estimate_lines", "account"},
	{"expense_lines", "account"},
	{"expenses", "payment_account"},
	{"grants", "deposit_to_account"},
	{"grants", "deferred_account"},
	{"grants", "revenue_account"},
	{"invoice_lines", "account"},
	{"invoice_template_lines", "account"},
	{"items", "income_account"},
	{"items", "expense_account"},
	{"items", "inventory_asset_account"},
	{"items", "cogs_account"},
	{"journal_entry_template_lines", "account"},
	{"employee_payroll_profiles", "wage_expense_account"},
	{"pay_run_items", "wage_expense_account"},
	{"journal_lines", "account"},
	{"membership_levels", "revenue_account"},
	{"pay_run_line_accruals", "expense_account"},
	{"pay_run_line_accruals", "liability_account"},
	{"pay_runs", "bank_account"},
	{"pay_runs", "net_pay_clearing_account"},
	{"payroll_cheques", "bank_account"},
	{"purchase_order_lines", "account"},
	{"sales_order_lines", "account"},
	{"sales_receipt_lines", "account"},
	{"sales_receipts", "deposit_to_account"},
	{"tax_agencies", "liability_account"},
	{"tax_return_payments", "bank_account"},
	{"tax_return_payments", "penalty_account"},
	{"tax_return_payments", "interest_account"},
	{"tax_return_payments", "commission_account"},
	{"time_off_policies", "expense_account"},
	{"time_off_policies", "liability_account"},
	{"transfers", "from_account"},
	{"transfers", "to_account"},
	{"vendor_credit_lines", "account"},
}

// AccountMergeResult is returned by MergeAccounts. Survivor is the surviving
// chart row; LoserID is the retired account's public id. Moved counts the rows
// repointed per table.column, matching Laravel's audit payload.
type AccountMergeResult struct {
	Survivor AccountResult    `json:"survivor"`
	LoserID  int64            `json:"loser_id"`
	Moved    map[string]int64 `json:"moved"`
}

// MergeAccounts merges one duplicate chart account into another. Every
// reference at or below the loser is repointed to the survivor in the same
// transaction, the survivor's cached balance is recomputed, and the loser is
// deactivated and soft-deleted. The rules mirror App\Actions\Accounting\
// MergeAccounts:
//
//   - an account cannot be merged into itself;
//   - both must belong to the current company, and the survivor must be active;
//   - a system account cannot be merged away; merging into one is allowed;
//   - both must share a subtype, currency, and type-derived normal balance;
//   - a survivor cannot descend from the loser (it would orphan the survivor
//     or create a parent cycle);
//   - both carrying a line in the same budget is refused, naming the budgets;
//   - a Bank or Credit Card account with reconciliation history is refused.
//
// The company lock date deliberately does not block a merge: no amount, date,
// or posting changes, so closed-period totals stay identical.
func (s *Service) MergeAccounts(ctx context.Context, actor *access.Principal, companyID string, loserPublicID, survivorPublicID int64) (AccountMergeResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AccountMergeResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return AccountMergeResult{}, err
		}
	}
	if loserPublicID <= 0 || survivorPublicID <= 0 {
		return AccountMergeResult{}, fmt.Errorf("%w: choose both accounts to merge", ErrInvalidAccount)
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return AccountMergeResult{}, err
			}
		}
		var result AccountMergeResult
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.mergeAccountsInTx(txApp, actor, companyID, loserPublicID, survivorPublicID)
			return err
		})
		if txErr == nil {
			return result, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return AccountMergeResult{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return AccountMergeResult{}, txErr
	}
	return AccountMergeResult{}, fmt.Errorf("account merge exhausted retries: %w", lastErr)
}

func (s *Service) mergeAccountsInTx(txApp core.App, actor *access.Principal, companyID string, loserPublicID, survivorPublicID int64) (AccountMergeResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, accountWriteAuthOptions)
	if err != nil {
		return AccountMergeResult{}, err
	}
	if loserPublicID == survivorPublicID {
		return AccountMergeResult{}, fmt.Errorf("%w: an account cannot be merged into itself", ErrInvalidAccount)
	}
	loser, err := loadMergeAccount(txApp, tenant.Company.Id, loserPublicID)
	if err != nil {
		return AccountMergeResult{}, err
	}
	survivor, err := loadMergeAccount(txApp, tenant.Company.Id, survivorPublicID)
	if err != nil {
		return AccountMergeResult{}, err
	}
	if !survivor.GetBool("is_active") {
		return AccountMergeResult{}, fmt.Errorf("%w: the surviving account must be active", ErrAccountConflict)
	}
	if loser.GetBool("is_system") {
		return AccountMergeResult{}, fmt.Errorf("%w: system accounts cannot be merged away", ErrInvalidAccount)
	}
	loserSubtype := strings.TrimSpace(loser.GetString("subtype"))
	if loserSubtype != strings.TrimSpace(survivor.GetString("subtype")) {
		return AccountMergeResult{}, fmt.Errorf("%w: accounts must have the same type to be merged", ErrInvalidAccount)
	}
	loserCurrency := strings.TrimSpace(loser.GetString("currency_code"))
	survivorCurrency := strings.TrimSpace(survivor.GetString("currency_code"))
	if !strings.EqualFold(loserCurrency, survivorCurrency) {
		return AccountMergeResult{}, fmt.Errorf("%w: accounts must have the same currency to be merged", ErrInvalidAccount)
	}
	descends, err := accountDescendsFrom(txApp, tenant.Company.Id, survivor, loser)
	if err != nil {
		return AccountMergeResult{}, err
	}
	if descends {
		return AccountMergeResult{}, fmt.Errorf("%w: an account cannot be merged into one of its own sub-accounts", ErrInvalidAccount)
	}
	if err := refuseSharedBudgetLines(txApp, survivor.Id, loser.Id); err != nil {
		return AccountMergeResult{}, err
	}
	if loserSubtype == "bank" || loserSubtype == "credit_card" {
		hasReconciliation, err := accountHasReconciliation(txApp, tenant.Company.Id, loser.Id)
		if err != nil {
			return AccountMergeResult{}, err
		}
		if hasReconciliation {
			return AccountMergeResult{}, fmt.Errorf("%w: this account has reconciliation history and cannot be merged away", ErrAccountConflict)
		}
	}

	nowUTC := time.Now().UTC()
	moved := make(map[string]int64)
	if err := foldOpeningBalanceRows(txApp, tenant.Company.Id, loser.Id, survivor.Id); err != nil {
		return AccountMergeResult{}, err
	}
	for _, ref := range accountMergeReferences {
		count, err := repointAccountReference(txApp, ref.table, ref.column, loser.Id, survivor.Id)
		if err != nil {
			return AccountMergeResult{}, fmt.Errorf("repoint %s.%s: %w", ref.table, ref.column, err)
		}
		if count > 0 {
			moved[ref.table+"."+ref.column] = count
		}
	}
	if err := repointAccountJSON(txApp, tenant.Company.Id, loserPublicID, survivor, moved); err != nil {
		return AccountMergeResult{}, err
	}
	// Sub-accounts follow their parent. The survivor is not one of them because
	// the descendant check above refused that case.
	children, err := txApp.FindRecordsByFilter(CollectionAccounts,
		"company = {:company} && parent = {:parent} && deleted_at = ''",
		"", 0, 0, dbx.Params{"company": tenant.Company.Id, "parent": loser.Id})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AccountMergeResult{}, err
	}
	for _, child := range children {
		child.Set("parent", survivor.Id)
		advanceAccountUpdated(child)
		if err := txApp.Save(child); err != nil {
			return AccountMergeResult{}, fmt.Errorf("move child account: %w", err)
		}
	}
	if len(children) > 0 {
		moved["accounts.parent"] = int64(len(children))
	}

	balance, err := recomputeAccountBalance(txApp, survivor)
	if err != nil {
		return AccountMergeResult{}, err
	}
	survivor.Set("balance_cents", balance)
	advanceAccountUpdated(survivor)
	if err := txApp.Save(survivor); err != nil {
		return AccountMergeResult{}, fmt.Errorf("save surviving account: %w", err)
	}
	loser.Set("is_active", false)
	loser.Set("balance_cents", int64(0))
	loser.Set("deleted_at", nowUTC)
	advanceAccountUpdated(loser)
	if err := txApp.Save(loser); err != nil {
		return AccountMergeResult{}, fmt.Errorf("retire merged account: %w", err)
	}

	loserSnap := mergeAccountSnapshot(loser)
	survivorSnap := mergeAccountSnapshot(survivor)
	if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountMerged, loser.Id, map[string]any{
		"merged_into": survivorSnap,
		"moved":       moved,
	}); err != nil {
		return AccountMergeResult{}, err
	}
	if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountMerged, survivor.Id, map[string]any{
		"absorbed": loserSnap,
		"moved":    moved,
	}); err != nil {
		return AccountMergeResult{}, err
	}
	result, err := accountResult(txApp, survivor)
	if err != nil {
		return AccountMergeResult{}, err
	}
	return AccountMergeResult{Survivor: result, LoserID: loserPublicID, Moved: moved}, nil
}

func loadMergeAccount(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := findCompanyAccount(txApp, companyID, publicID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("%w: account %d", ErrAccountNotFound, publicID)
	}
	return rec, nil
}

func accountDescendsFrom(txApp core.App, companyID string, account, ancestor *core.Record) (bool, error) {
	seen := make(map[string]bool)
	parentID := account.GetString("parent")
	for parentID != "" && !seen[parentID] {
		seen[parentID] = true
		if parentID == ancestor.Id {
			return true, nil
		}
		parent, err := txApp.FindFirstRecordByFilter(CollectionAccounts,
			"company = {:company} && id = {:id}", dbx.Params{"company": companyID, "id": parentID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		parentID = parent.GetString("parent")
	}
	return false, nil
}

func refuseSharedBudgetLines(txApp core.App, survivorID, loserID string) error {
	var names []string
	err := txApp.DB().NewQuery(`
		SELECT b.name
		FROM budget_lines AS loser
		JOIN budgets AS b ON b.id = loser.budget
		WHERE loser.account = {:loser}
		  AND loser.budget IN (SELECT survivor.budget FROM budget_lines AS survivor WHERE survivor.account = {:survivor})
		GROUP BY b.id, b.name
		ORDER BY b.name`).
		Bind(dbx.Params{"loser": loserID, "survivor": survivorID}).
		Column(&names)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("%w: both accounts have lines in the same budget(s): %s", ErrAccountConflict, strings.Join(names, ", "))
}

func foldOpeningBalanceRows(txApp core.App, companyID, loserID, survivorID string) error {
	loserRows, err := txApp.FindRecordsByFilter("opening_balance_rows",
		"company = {:company} && account = {:account}", "", 0, 0,
		dbx.Params{"company": companyID, "account": loserID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, loserRow := range loserRows {
		survivorRow, err := txApp.FindFirstRecordByFilter("opening_balance_rows",
			"company = {:company} && opening_balance_state = {:state} && account = {:account}",
			dbx.Params{"company": companyID, "state": loserRow.GetString("opening_balance_state"), "account": survivorID})
		if errors.Is(err, sql.ErrNoRows) {
			loserRow.Set("account", survivorID)
			if err := txApp.Save(loserRow); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		signed := survivorRow.GetInt64("debit_cents") - survivorRow.GetInt64("credit_cents") +
			loserRow.GetInt64("debit_cents") - loserRow.GetInt64("credit_cents")
		survivorRow.Set("debit_cents", max(signed, 0))
		survivorRow.Set("credit_cents", max(-signed, 0))
		if err := txApp.Save(survivorRow); err != nil {
			return err
		}
		if err := txApp.Delete(loserRow); err != nil {
			return err
		}
	}
	return nil
}

// repointAccountReference updates one relation column and returns rows moved.
// Account record ids are globally unique, so the update does not need a company
// filter; a corrupt cross-company link is repaired by following the account.
func repointAccountReference(txApp core.App, table, column, loserID, survivorID string) (int64, error) {
	res, err := txApp.DB().NewQuery("UPDATE " + table + " SET " + column + " = {:survivor} WHERE " + column + " = {:loser}").
		Bind(dbx.Params{"survivor": survivorID, "loser": loserID}).Execute()
	if err != nil {
		return 0, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return rows, nil
}

func recomputeAccountBalance(txApp core.App, account *core.Record) (int64, error) {
	var sums struct {
		Debits  int64 `db:"debits"`
		Credits int64 `db:"credits"`
	}
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(debit_cents), 0) AS debits, COALESCE(SUM(credit_cents), 0) AS credits
		FROM journal_lines
		WHERE account = {:account} AND is_posted = TRUE`).
		Bind(dbx.Params{"account": account.Id}).One(&sums)
	if err != nil {
		return 0, err
	}
	signed := sums.Debits - sums.Credits
	if strings.TrimSpace(account.GetString("normal_balance")) == normalBalanceCredit {
		signed = -signed
	}
	return signed, nil
}

func mergeAccountSnapshot(record *core.Record) map[string]any {
	return map[string]any{
		"id":   int64(record.GetFloat("public_id")),
		"name": record.GetString("name"),
		"code": record.GetString("code"),
	}
}

func accountHasReconciliation(txApp core.App, companyID, accountID string) (bool, error) {
	_, err := txApp.FindFirstRecordByFilter("bank_reconciliations",
		"company = {:company} && account = {:account}",
		dbx.Params{"company": companyID, "account": accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// accountMergeJSON lists the JSON columns that name accounts by public ID, with
// the keys that hold one. Laravel keeps these in columns of their own.
type accountJSONReference struct {
	table, column string
	keys          []string
}

var accountMergeJSON = []accountJSONReference{
	{"companies", "settings", []string{"default_sales_account_id"}},
	{"recurring_documents", "template", []string{"account_id"}},
	{"recurring_journal_entries", "template", []string{"account_id"}},
	{"employee_recurring_items", "data", []string{"expense_account_id", "liability_account_id"}},
	{"pay_run_items", "manual_earnings", []string{"expense_account_id", "liability_account_id"}},
	{"pay_run_items", "recurring_earnings", []string{"expense_account_id", "liability_account_id"}},
	{"pay_run_items", "recurring_deductions", []string{"expense_account_id", "liability_account_id"}},
	{"pay_run_items", "recurring_contributions", []string{"expense_account_id", "liability_account_id"}},
	{"tax_returns", "return_adjustments", []string{"account_id"}},
	{"report_sections", "settings", []string{"accounts"}},
	{"report_groups", "settings", []string{"accounts"}},
}

func accountJSONReferencesForDeletion() []accountJSONReference {
	return append(slices.Clone(accountMergeJSON),
		accountJSONReference{"inbox_items", "extracted", []string{"suggested_account_id"}},
		accountJSONReference{"memorized_reports", "settings", []string{"account", "accounts"}},
		accountJSONReference{"report_packages", "settings", []string{"account", "accounts"}},
	)
}

// DefaultAccountCashFlowActivity matches the statement bucket for accounts
// that have no explicit activity override.
func DefaultAccountCashFlowActivity(accountType, subtype string) string {
	if subtype == "bank" || accountType == "income" || accountType == "expense" {
		return ""
	}
	switch subtype {
	case "fixed_asset", "other_asset":
		return "investing"
	case "long_term_liability", "other_liability", "equity", "retained_earnings",
		"unrestricted_net_assets", "restricted_net_assets", "endowment_net_assets":
		return "financing"
	}
	switch accountType {
	case "asset", "liability":
		return "operating"
	case "equity":
		return "financing"
	}
	return ""
}

func repointAccountJSON(txApp core.App, companyID string, loser int64, survivor *core.Record, moved map[string]int64) error {
	survivorID := strconv.FormatInt(survivor.GetInt64("public_id"), 10)
	survivorActivity := survivor.GetString("cash_flow_activity")
	if survivorActivity == "" {
		survivorActivity = DefaultAccountCashFlowActivity(survivor.GetString("type"), survivor.GetString("subtype"))
	}
	for _, ref := range accountMergeJSON {
		filter, params := "company = {:company}", dbx.Params{"company": companyID}
		statement := "''"
		switch ref.table {
		case "companies":
			filter = "id = {:company}"
		case "report_sections":
			statement = "statement"
		case "report_groups":
			// A combined report names its companies inside the settings.
			filter, params = "settings LIKE {:company}", dbx.Params{"company": "%" + companyID + "%"}
		}
		var rows []struct {
			ID        string `db:"id"`
			Value     string `db:"value"`
			Statement string `db:"statement"`
		}
		if err := txApp.DB().NewQuery("SELECT id, " + statement + " AS statement, COALESCE(" + ref.column + ", '') AS value FROM " + ref.table + " WHERE " + filter).
			Bind(params).All(&rows); err != nil {
			return fmt.Errorf("read %s.%s: %w", ref.table, ref.column, err)
		}
		for _, row := range rows {
			if strings.TrimSpace(row.Value) == "" {
				continue
			}
			decoder := json.NewDecoder(strings.NewReader(row.Value))
			decoder.UseNumber()
			var value any
			if err := decoder.Decode(&value); err != nil {
				return fmt.Errorf("read %s.%s: %w", ref.table, ref.column, err)
			}
			loserID := strconv.FormatInt(loser, 10)
			changed := false
			if row.Statement == "cash-flow" {
				changed = removeIncompatibleCashFlowMembership(value, loserID, survivorActivity)
			}
			repointed, repointedAny := repointAccountValue(value, ref.keys, companyID, loserID, json.Number(survivorID))
			value, changed = repointed, changed || repointedAny
			if !changed {
				continue
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err := txApp.DB().NewQuery("UPDATE " + ref.table + " SET " + ref.column + " = {:value} WHERE id = {:id}").
				Bind(dbx.Params{"value": string(encoded), "id": row.ID}).Execute(); err != nil {
				return err
			}
			moved[ref.table+"."+ref.column]++
		}
	}
	return nil
}

func removeIncompatibleCashFlowMembership(value any, loser, survivorActivity string) bool {
	sections, _ := value.([]any)
	changed := false
	for _, value := range sections {
		section, _ := value.(map[string]any)
		if section["group_key"] == survivorActivity {
			continue
		}
		accounts, _ := section["accounts"].([]any)
		kept := slices.DeleteFunc(accounts, func(account any) bool {
			id, ok := account.(json.Number)
			return ok && id.String() == loser
		})
		if len(kept) != len(accounts) {
			section["accounts"] = kept
			changed = true
		}
	}
	return changed
}

func repointAccountValue(value any, keys []string, companyID, loser string, survivor json.Number) (any, bool) {
	changed := false
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if slices.Contains(keys, key) {
				if number, ok := child.(json.Number); ok && number.String() == loser {
					typed[key], changed = survivor, true
					continue
				}
				if list, ok := child.([]any); ok {
					next, did := repointAccountList(list, companyID, loser, survivor)
					typed[key] = next
					changed = changed || did
					continue
				}
			}
			next, did := repointAccountValue(child, keys, companyID, loser, survivor)
			typed[key] = next
			changed = changed || did
		}
	case []any:
		for i, child := range typed {
			next, did := repointAccountValue(child, keys, companyID, loser, survivor)
			typed[i] = next
			changed = changed || did
		}
	}
	return value, changed
}

// repointAccountList replaces the account in a list of account IDs, or of
// {company, account} pairs, and keeps each account once.
func repointAccountList(list []any, companyID, loser string, survivor json.Number) ([]any, bool) {
	changed, seen, out := false, map[string]bool{}, make([]any, 0, len(list))
	for _, item := range list {
		switch typed := item.(type) {
		case json.Number:
			if typed.String() == loser {
				item, changed = survivor, true
			}
		case map[string]any:
			if number, ok := typed["account"].(json.Number); ok && typed["company"] == companyID && number.String() == loser {
				typed["account"], changed = survivor, true
			}
		}
		key, _ := json.Marshal(item)
		if seen[string(key)] {
			changed = true
			continue
		}
		seen[string(key)] = true
		out = append(out, item)
	}
	return out, changed
}
