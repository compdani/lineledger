package ledger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// ControlAccountRole describes one system control account role mapped during
// QuickBooks onboarding, mirroring App\Services\Migration\SystemAccountRole.
type ControlAccountRole struct {
	Key           string   `json:"key"`
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	Subtype       string   `json:"subtype"`
	MatchStrategy string   `json:"match_strategy"` // "is_system", "name", or "is_system+name"
	RequiredName  string   `json:"required_name,omitempty"`
	AcceptedNames []string `json:"accepted_names,omitempty"`
}

func (r ControlAccountRole) usesIsSystem() bool {
	return r.MatchStrategy == "is_system" || r.MatchStrategy == "is_system+name"
}

func (r ControlAccountRole) usesName() bool {
	return r.MatchStrategy == "name" || r.MatchStrategy == "is_system+name"
}

func (r ControlAccountRole) matchNames() []string {
	if len(r.AcceptedNames) > 0 {
		return r.AcceptedNames
	}
	if r.RequiredName != "" {
		return []string{r.RequiredName}
	}
	return nil
}

// ControlAccountRoles returns the nine control account roles in exact
// SystemAccountMapper::roles() order.
func ControlAccountRoles() []ControlAccountRole {
	return []ControlAccountRole{
		{
			Key:           "accounts_receivable",
			Label:         "Accounts Receivable",
			Description:   "Where unpaid customer invoices land.",
			Subtype:       string(quickbooks.SubtypeAccountsReceivable),
			MatchStrategy: "is_system",
		},
		{
			Key:           "accounts_payable",
			Label:         "Accounts Payable",
			Description:   "Where unpaid vendor bills land.",
			Subtype:       string(quickbooks.SubtypeAccountsPayable),
			MatchStrategy: "is_system",
		},
		{
			Key:           "undeposited_funds",
			Label:         "Undeposited Funds",
			Description:   "Holds received payments before they are deposited.",
			Subtype:       string(quickbooks.SubtypeUndepositedFunds),
			MatchStrategy: "is_system",
		},
		{
			Key:           "tax_payable",
			Label:         "Sales Tax Payable",
			Description:   "Where sales tax collected accumulates.",
			Subtype:       string(quickbooks.SubtypeTaxPayable),
			MatchStrategy: "is_system",
		},
		{
			Key:           "employee_reimbursements",
			Label:         "Employee Reimbursements Payable",
			Description:   "Owed to employees for out-of-pocket expenses.",
			Subtype:       string(quickbooks.SubtypeCurrentLiability),
			MatchStrategy: "is_system+name",
			RequiredName:  "Employee Reimbursements Payable",
			AcceptedNames: []string{"Employee Reimbursements Payable"},
		},
		{
			Key:           "inventory",
			Label:         "Inventory Asset",
			Description:   "Value of stock on hand.",
			Subtype:       string(quickbooks.SubtypeInventory),
			MatchStrategy: "is_system",
		},
		{
			Key:           "cogs",
			Label:         "Cost of Goods Sold",
			Description:   "Cost of inventory sold.",
			Subtype:       string(quickbooks.SubtypeCostOfGoodsSold),
			MatchStrategy: "is_system",
		},
		{
			Key:           "retained_earnings",
			Label:         "Retained Earnings",
			Description:   "Accumulated prior-year earnings.",
			Subtype:       string(quickbooks.SubtypeRetainedEarnings),
			MatchStrategy: "is_system",
		},
		{
			Key:           "opening_balance_equity",
			Label:         "Opening Balance Equity",
			Description:   "Balancing account for opening balances.",
			Subtype:       string(quickbooks.SubtypeEquity),
			MatchStrategy: "name",
			RequiredName:  openingBalanceEquityName,
			AcceptedNames: []string{openingBalanceEquityName, openingBalanceNetAssetsName, openingBalEquityName},
		},
	}
}

// ControlAccountsState is returned by GetQuickBooksControlAccounts and
// CommitQuickBooksControlAccounts.
type ControlAccountsState struct {
	Roles      []ControlAccountRole      `json:"roles"`
	Mapping    map[string]*AccountResult `json:"mapping"`
	Candidates []AccountResult           `json:"candidates"`
}

// GetQuickBooksControlAccounts reads the company's current control account
// assignments and all active candidate accounts inside a read snapshot.
func (s *Service) GetQuickBooksControlAccounts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) (ControlAccountsState, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ControlAccountsState{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ControlAccountsState{}, err
		}
	}

	var state ControlAccountsState
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
		if err != nil {
			return err
		}
		state, err = readControlAccountsStateInTx(txApp, tenant.Company.Id)
		return err
	})
	if err != nil {
		return ControlAccountsState{}, err
	}
	return state, nil
}

// CommitQuickBooksControlAccounts atomically re-points the chosen control
// account roles, mirroring App\Services\Migration\SystemAccountMapper::commit.
// It rejects assigning the same account to multiple roles, demotes the previous
// role holder before promoting the chosen account, re-types the chosen account
// when its subtype differs from the role, records chained audit entries, and is
// repeat-safe (selecting the existing role holder is a no-op).
func (s *Service) CommitQuickBooksControlAccounts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	roleToAccountID map[string]int64,
) (ControlAccountsState, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ControlAccountsState{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ControlAccountsState{}, err
		}
	}
	if err := validateNoDuplicateControlAccounts(roleToAccountID); err != nil {
		return ControlAccountsState{}, err
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return ControlAccountsState{}, err
			}
		}

		var state ControlAccountsState
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			state, err = s.commitControlAccountsInTx(txApp, actor, companyID, roleToAccountID)
			return err
		})
		if txErr == nil {
			return state, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ControlAccountsState{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return ControlAccountsState{}, txErr
	}
	return ControlAccountsState{}, fmt.Errorf("control account mapping exhausted retries: %w", lastErr)
}

func (s *Service) commitControlAccountsInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	roleToAccountID map[string]int64,
) (ControlAccountsState, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
	if err != nil {
		return ControlAccountsState{}, err
	}

	roles := ControlAccountRoles()
	current, err := currentControlAccountRecords(txApp, tenant.Company.Id, roles)
	if err != nil {
		return ControlAccountsState{}, err
	}

	nowUTC := time.Now().UTC()

	// Process roles in deterministic canonical order rather than Go map order.
	for _, role := range roles {
		accountID, requested := roleToAccountID[role.Key]
		if !requested {
			continue
		}
		if accountID <= 0 {
			return ControlAccountsState{}, fmt.Errorf("%w: account [%d] not found for role [%s]", ErrInvalidAccount, accountID, role.Key)
		}

		chosen, err := findCompanyAccount(txApp, tenant.Company.Id, accountID)
		if err != nil {
			return ControlAccountsState{}, err
		}
		if chosen == nil {
			return ControlAccountsState{}, fmt.Errorf("%w: account [%d] not found for role [%s]", ErrAccountNotFound, accountID, role.Key)
		}

		existing := current[role.Key]
		if existing != nil && existing.Id == chosen.Id {
			continue
		}

		// Demote the previous account first so there is never a window with two
		// is_system accounts of the same subtype.
		if existing != nil {
			before := snapshotAccount(txApp, existing)
			if role.usesIsSystem() {
				existing.Set("is_system", false)
			}
			if role.usesName() && slices.Contains(role.matchNames(), existing.GetString("name")) {
				existing.Set("name", existing.GetString("name")+" (replaced)")
			}
			advanceAccountUpdated(existing)
			if err := txApp.Save(existing); err != nil {
				return ControlAccountsState{}, fmt.Errorf("demote control account for %s: %w", role.Key, err)
			}
			after := snapshotAccount(txApp, existing)
			if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountUpdated, existing.Id, map[string]any{
				"role":   role.Key,
				"before": before,
				"after":  after,
			}); err != nil {
				return ControlAccountsState{}, err
			}
		}

		// Promote the chosen account, re-typing it to fit the role if needed.
		before := snapshotAccount(txApp, chosen)
		if strings.TrimSpace(chosen.GetString("subtype")) != role.Subtype {
			accountType, normalBalance, ok := accountClassForSubtype(role.Subtype)
			if !ok {
				return ControlAccountsState{}, fmt.Errorf("%w: unsupported role subtype %q", ErrInvalidAccount, role.Subtype)
			}
			chosen.Set("subtype", role.Subtype)
			chosen.Set("type", accountType)
			chosen.Set("normal_balance", normalBalance)
		}
		if role.usesIsSystem() {
			chosen.Set("is_system", true)
		}
		if role.usesName() && role.RequiredName != "" {
			chosen.Set("name", role.RequiredName)
		}
		advanceAccountUpdated(chosen)
		if err := txApp.Save(chosen); err != nil {
			return ControlAccountsState{}, fmt.Errorf("promote control account for %s: %w", role.Key, err)
		}
		after := snapshotAccount(txApp, chosen)
		if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountUpdated, chosen.Id, map[string]any{
			"role":   role.Key,
			"before": before,
			"after":  after,
		}); err != nil {
			return ControlAccountsState{}, err
		}

		// Update optional company default reference columns if present in schema
		// (deferred company settings columns will automatically bind here).
		companyCol := tenant.Company.Collection()
		switch role.Key {
		case "inventory":
			if companyCol.Fields.GetByName("default_inventory_asset_account") != nil {
				tenant.Company.Set("default_inventory_asset_account", chosen.Id)
				if err := txApp.Save(tenant.Company); err != nil {
					return ControlAccountsState{}, fmt.Errorf("update company default inventory account: %w", err)
				}
			}
		case "cogs":
			if companyCol.Fields.GetByName("default_cogs_account") != nil {
				tenant.Company.Set("default_cogs_account", chosen.Id)
				if err := txApp.Save(tenant.Company); err != nil {
					return ControlAccountsState{}, fmt.Errorf("update company default cogs account: %w", err)
				}
			}
		}
	}

	return readControlAccountsStateInTx(txApp, tenant.Company.Id)
}

func validateNoDuplicateControlAccounts(roleToAccountID map[string]int64) error {
	known := make(map[string]bool)
	for _, r := range ControlAccountRoles() {
		known[r.Key] = true
	}
	seen := make(map[int64]string, len(roleToAccountID))
	for roleKey, accountID := range roleToAccountID {
		if !known[roleKey] {
			continue
		}
		if prevRole, dup := seen[accountID]; dup {
			return fmt.Errorf("%w: the same account cannot fulfil more than one control role (%s, %s)", ErrInvalidAccount, prevRole, roleKey)
		}
		seen[accountID] = roleKey
	}
	return nil
}

func currentControlAccountRecords(txApp core.App, companyID string, roles []ControlAccountRole) (map[string]*core.Record, error) {
	records, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && deleted_at = ''",
		"code,public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load company accounts for control mapping: %w", err)
	}

	mapping := make(map[string]*core.Record, len(roles))
	for _, role := range roles {
		var matched *core.Record
		matchNames := role.matchNames()
		for _, rec := range records {
			if strings.TrimSpace(rec.GetString("subtype")) != role.Subtype {
				continue
			}
			if role.usesIsSystem() && !rec.GetBool("is_system") {
				continue
			}
			if role.usesName() && len(matchNames) > 0 && !slices.Contains(matchNames, rec.GetString("name")) {
				continue
			}
			matched = rec
			break
		}
		mapping[role.Key] = matched
	}
	return mapping, nil
}

func readControlAccountsStateInTx(txApp core.App, companyID string) (ControlAccountsState, error) {
	roles := ControlAccountRoles()
	records, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && deleted_at = ''",
		"code,public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return ControlAccountsState{}, fmt.Errorf("load candidate accounts: %w", err)
	}

	candidates := make([]AccountResult, 0, len(records))
	byID := make(map[string]AccountResult, len(records))
	for _, rec := range records {
		proj, err := accountResult(txApp, rec)
		if err != nil {
			return ControlAccountsState{}, err
		}
		candidates = append(candidates, proj)
		byID[rec.Id] = proj
	}

	currentRecs, err := currentControlAccountRecords(txApp, companyID, roles)
	if err != nil {
		return ControlAccountsState{}, err
	}
	mapping := make(map[string]*AccountResult, len(roles))
	for _, role := range roles {
		if rec := currentRecs[role.Key]; rec != nil {
			proj := byID[rec.Id]
			mapping[role.Key] = &proj
		} else {
			mapping[role.Key] = nil
		}
	}

	return ControlAccountsState{
		Roles:      roles,
		Mapping:    mapping,
		Candidates: candidates,
	}, nil
}
