package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	bankReconciliationsPath       = APIPrefix + "/companies/{slug}/bank-reconciliations"
	bankRecHistoryLimit           = 20
	bankRecMaxAccountLookupParams = 400
)

// RegisterBankReconciliationRoutes mounts the staff bank-reconciliation
// workspace, detail, and command routes under /api/lineledger/companies/{slug}.
// Every route requires an authenticated staff session authorized for the
// company's Banking section; reads use a single snapshot transaction with live
// AuthorizeInTx checks, and every write delegates to internal/ledger's
// transactional bank-reconciliation services.
func RegisterBankReconciliationRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(bankReconciliationsPath, func(e *core.RequestEvent) error {
		return getBankReconciliationWorkspace(e, policy)
	})
	r.GET(bankReconciliationsPath+"/{id}", func(e *core.RequestEvent) error {
		return getBankReconciliationDetail(e, policy)
	})
	r.POST(bankReconciliationsPath, func(e *core.RequestEvent) error {
		return beginBankReconciliationRoute(e, policy, service)
	})
	r.PUT(bankReconciliationsPath+"/{id}/details", func(e *core.RequestEvent) error {
		return updateBankReconciliationDetailsRoute(e, policy, service)
	})
	r.PUT(bankReconciliationsPath+"/{id}/marked-lines", func(e *core.RequestEvent) error {
		return replaceBankReconciliationMarkedLinesRoute(e, policy, service)
	})
	r.POST(bankReconciliationsPath+"/{id}/actions/{action}", func(e *core.RequestEvent) error {
		return runBankReconciliationActionRoute(e, policy, service)
	})
	registerBankReconciliationStatementRoutes(r, policy)
	registerBankReconciliationExportRoutes(r, policy)
}

// ---------------------------------------------------------------------------
// Response DTOs
// ---------------------------------------------------------------------------

// BankReconciliationAccountOption describes an active bank or credit-card
// account eligible for reconciliation.
type BankReconciliationAccountOption struct {
	ID              int64  `json:"id"`
	Code            string `json:"code"`
	Name            string `json:"name"`
	Subtype         string `json:"subtype"`
	CurrencyCode    string `json:"currency_code"`
	ForeignCurrency string `json:"foreign_currency,omitempty"`
}

// BankReconciliationPickerAccount describes an active expense or income account
// available for service-charge or interest-earned adjustment entries.
type BankReconciliationPickerAccount struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
}

// BankReconciliationDefaults provides suggested initial values for starting a
// new reconciliation on the selected account.
type BankReconciliationDefaults struct {
	StatementDate           string       `json:"statement_date"`
	BeginningBalanceCents   ledger.Cents `json:"beginning_balance_cents"`
	ServiceChargeAccountID  *int64       `json:"service_charge_account_id"`
	InterestEarnedAccountID *int64       `json:"interest_earned_account_id"`
}

// BankReconciliationLine is one posted journal line on a bank or credit-card
// account, expressed in the account's own statement currency.
type BankReconciliationLine struct {
	ID                int64        `json:"id"`
	JournalEntryID    int64        `json:"journal_entry_id"`
	EntryNo           string       `json:"entry_no"`
	EntryDate         string       `json:"entry_date"`
	Memo              string       `json:"memo"`
	PaymentMethod     string       `json:"payment_method,omitempty"`
	PaymentMethodKind string       `json:"payment_method_kind,omitempty"`
	AmountCents       ledger.Cents `json:"amount_cents"`
	HomeAmountCents   ledger.Cents `json:"home_amount_cents"`
	AmountMissing     bool         `json:"amount_missing"`
	Marked            bool         `json:"marked"`
}

// BankReconciliationSummary captures the reconciliation header, balances, and
// optional service-charge / interest-earned adjustments.
type BankReconciliationSummary struct {
	ID                        int64        `json:"id"`
	AccountID                 int64        `json:"account_id"`
	AccountCode               string       `json:"account_code"`
	AccountName               string       `json:"account_name"`
	AccountSubtype            string       `json:"account_subtype"`
	CurrencyCode              string       `json:"currency_code"`
	ForeignCurrency           string       `json:"foreign_currency,omitempty"`
	CompanyCurrencyCode       string       `json:"company_currency_code"`
	StatementDate             string       `json:"statement_date"`
	BeginningBalanceCents     ledger.Cents `json:"beginning_balance_cents"`
	EndingBalanceCents        ledger.Cents `json:"ending_balance_cents"`
	ClearedBalanceCents       ledger.Cents `json:"cleared_balance_cents"`
	DifferenceCents           ledger.Cents `json:"difference_cents"`
	ServiceChargeCents        ledger.Cents `json:"service_charge_cents"`
	ServiceChargeDate         string       `json:"service_charge_date,omitempty"`
	ServiceChargeAccountID    *int64       `json:"service_charge_account_id"`
	ServiceChargeAccountCode  string       `json:"service_charge_account_code,omitempty"`
	ServiceChargeEntryID      *int64       `json:"service_charge_entry_id"`
	ServiceChargeEntryNo      string       `json:"service_charge_entry_no,omitempty"`
	InterestEarnedCents       ledger.Cents `json:"interest_earned_cents"`
	InterestEarnedDate        string       `json:"interest_earned_date,omitempty"`
	InterestEarnedAccountID   *int64       `json:"interest_earned_account_id"`
	InterestEarnedAccountCode string       `json:"interest_earned_account_code,omitempty"`
	InterestEarnedEntryID     *int64       `json:"interest_earned_entry_id"`
	InterestEarnedEntryNo     string       `json:"interest_earned_entry_no,omitempty"`
	Status                    string       `json:"status"`
	MarkedLineIDs             []int64      `json:"marked_line_ids"`
	CompletedAt               string       `json:"completed_at,omitempty"`
	CompletedByName           string       `json:"completed_by_name,omitempty"`
	CanUndo                   bool         `json:"can_undo"`
}

// BankReconciliationSession is an active in-progress reconciliation together
// with the eligible payments and deposits lines for ticking.
type BankReconciliationSession struct {
	BankReconciliationSummary
	Payments            []BankReconciliationLine `json:"payments"`
	Deposits            []BankReconciliationLine `json:"deposits"`
	PaymentsMarkedCount int                      `json:"payments_marked_count"`
	PaymentsMarkedCents ledger.Cents             `json:"payments_marked_cents"`
	DepositsMarkedCount int                      `json:"deposits_marked_count"`
	DepositsMarkedCents ledger.Cents             `json:"deposits_marked_cents"`
	MissingAmountCount  int                      `json:"missing_amount_count"`
}

// BankReconciliationHistoryItem summarizes one completed reconciliation in the
// account's history table.
type BankReconciliationHistoryItem struct {
	ID                    int64        `json:"id"`
	AccountID             int64        `json:"account_id"`
	StatementDate         string       `json:"statement_date"`
	BeginningBalanceCents ledger.Cents `json:"beginning_balance_cents"`
	EndingBalanceCents    ledger.Cents `json:"ending_balance_cents"`
	ServiceChargeCents    ledger.Cents `json:"service_charge_cents"`
	InterestEarnedCents   ledger.Cents `json:"interest_earned_cents"`
	Status                string       `json:"status"`
	CompletedAt           string       `json:"completed_at,omitempty"`
	CompletedByName       string       `json:"completed_by_name,omitempty"`
	CanUndo               bool         `json:"can_undo"`
}

// BankReconciliationWorkspace is the complete read model for the staff
// Reconcile screen.
type BankReconciliationWorkspace struct {
	CompanyCurrencyCode string                            `json:"company_currency_code"`
	Accounts            []BankReconciliationAccountOption `json:"accounts"`
	ExpenseAccounts     []BankReconciliationPickerAccount `json:"expense_accounts"`
	IncomeAccounts      []BankReconciliationPickerAccount `json:"income_accounts"`
	SelectedAccountID   *int64                            `json:"selected_account_id"`
	SelectedAccount     *BankReconciliationAccountOption  `json:"selected_account"`
	Defaults            *BankReconciliationDefaults       `json:"defaults"`
	Current             *BankReconciliationSession        `json:"current"`
	History             []BankReconciliationHistoryItem   `json:"history"`
	LatestCompletedID   *int64                            `json:"latest_completed_id"`
}

// BankReconciliationDetail is the read model for viewing a single
// reconciliation's cleared items and summary.
type BankReconciliationDetail struct {
	BankReconciliationSummary
	Deposits           []BankReconciliationLine `json:"deposits"`
	Payments           []BankReconciliationLine `json:"payments"`
	DepositsTotalCents ledger.Cents             `json:"deposits_total_cents"`
	PaymentsTotalCents ledger.Cents             `json:"payments_total_cents"`
	DepositsCount      int                      `json:"deposits_count"`
	PaymentsCount      int                      `json:"payments_count"`
	MissingAmountCount int                      `json:"missing_amount_count"`
}

// ---------------------------------------------------------------------------
// Route handlers
// ---------------------------------------------------------------------------

func getBankReconciliationWorkspace(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}

	remembered := false
	var requestedAccountID int64
	if raw := strings.TrimSpace(e.Request.URL.Query().Get("account_id")); raw != "" {
		parsed, parseErr := positivePublicID(raw)
		if parseErr != nil {
			return e.BadRequestError("Use a valid bank or credit-card account ID.", nil)
		}
		requestedAccountID = parsed
	} else {
		remembered = true
		requestedAccountID = readLastBankAccount(e.App, tenant.Principal.ActorID, tenant.Company.Id)
	}

	var workspace BankReconciliationWorkspace
	err = e.App.RunInTransaction(func(txApp core.App) error {
		txTenant, authErr := policy.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, bankRecStaffAuthOptions())
		if authErr != nil {
			return access.ToAPIError(e, authErr)
		}
		ws, buildErr := buildBankRecWorkspace(e.Request.Context(), txApp, txTenant.Company, requestedAccountID)
		if remembered && errors.Is(buildErr, ledger.ErrAccountNotFound) {
			// The remembered account was retired; open the page without it.
			ws, buildErr = buildBankRecWorkspace(e.Request.Context(), txApp, txTenant.Company, 0)
		}
		if buildErr != nil {
			if errors.Is(buildErr, ledger.ErrAccountNotFound) {
				return e.NotFoundError("The requested bank or credit-card account wasn't found.", nil)
			}
			return e.InternalServerError("Couldn't load the bank reconciliation workspace.", buildErr)
		}
		workspace = ws
		return nil
	})
	if err != nil {
		return err
	}
	if requestedAccountID > 0 && !remembered {
		if err := saveLastBankAccount(e.App, tenant.Principal.ActorID, tenant.Company.Id, requestedAccountID); err != nil {
			e.App.Logger().Warn("remember bank account", "error", err)
		}
	}
	return e.JSON(http.StatusOK, workspace)
}

func getBankReconciliationDetail(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested reconciliation wasn't found.", nil)
	}

	var detail BankReconciliationDetail
	err = e.App.RunInTransaction(func(txApp core.App) error {
		txTenant, authErr := policy.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, bankRecStaffAuthOptions())
		if authErr != nil {
			return access.ToAPIError(e, authErr)
		}
		loaded, loadErr := buildBankRecDetail(e.Request.Context(), txApp, txTenant.Company, id)
		if loadErr != nil {
			if errors.Is(loadErr, ledger.ErrBankReconciliationNotFound) {
				return e.NotFoundError("The requested reconciliation wasn't found.", nil)
			}
			return e.InternalServerError("Couldn't load the reconciliation detail.", loadErr)
		}
		detail = loaded
		return nil
	})
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, detail)
}

func beginBankReconciliationRoute(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	var input ledger.BankReconciliationBeginInput
	var statement *bankRecStatementFile
	if strings.HasPrefix(strings.ToLower(e.Request.Header.Get("Content-Type")), "multipart/form-data") {
		input, statement, err = beginBankReconciliationMultipart(e)
		if err != nil {
			return err
		}
	} else if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	var res ledger.BankReconciliationResult
	if statement == nil {
		res, err = service.BeginBankReconciliation(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	} else {
		var cleanup func()
		err = e.App.RunInTransaction(func(tx core.App) error {
			var txErr error
			res, txErr = service.BeginBankReconciliationInTx(tx, tenant.Principal, tenant.Company.Id, input)
			if txErr != nil {
				return txErr
			}
			cleanup, txErr = storeBankRecStatementInTx(tx, tenant, res.ID, statement)
			return txErr
		})
		if err != nil && cleanup != nil {
			cleanup()
		}
	}
	if err != nil {
		return bankRecAPIError(e, err)
	}

	session, err := loadBankRecSessionSnapshot(e, policy, tenant, res.ID)
	if err != nil {
		return err
	}
	return e.JSON(http.StatusCreated, session)
}

func updateBankReconciliationDetailsRoute(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested reconciliation wasn't found.", nil)
	}
	var body struct {
		StatementDate         string                                    `json:"statement_date"`
		BeginningBalanceCents ledger.Cents                              `json:"beginning_balance_cents"`
		EndingBalanceCents    ledger.Cents                              `json:"ending_balance_cents"`
		ServiceCharge         *ledger.BankReconciliationAdjustmentInput `json:"service_charge,omitempty"`
		InterestEarned        *ledger.BankReconciliationAdjustmentInput `json:"interest_earned,omitempty"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	res, err := service.UpdateBankReconciliationDetails(
		e.Request.Context(),
		tenant.Principal,
		tenant.Company.Id,
		ledger.BankReconciliationUpdateDetailsInput{
			ReconciliationID:      id,
			StatementDate:         body.StatementDate,
			BeginningBalanceCents: body.BeginningBalanceCents,
			EndingBalanceCents:    body.EndingBalanceCents,
			ServiceCharge:         body.ServiceCharge,
			InterestEarned:        body.InterestEarned,
		},
	)
	if err != nil {
		return bankRecAPIError(e, err)
	}

	session, err := loadBankRecSessionSnapshot(e, policy, tenant, res.ID)
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, session)
}

func replaceBankReconciliationMarkedLinesRoute(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested reconciliation wasn't found.", nil)
	}
	var body struct {
		MarkedLineIDs []int64 `json:"marked_line_ids"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	if body.MarkedLineIDs == nil {
		return e.BadRequestError("Supply a marked_line_ids array.", nil)
	}
	res, err := service.ReplaceBankReconciliationMarkedLines(
		e.Request.Context(),
		tenant.Principal,
		tenant.Company.Id,
		id,
		body.MarkedLineIDs,
	)
	if err != nil {
		return bankRecAPIError(e, err)
	}

	session, err := loadBankRecSessionSnapshot(e, policy, tenant, res.ID)
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, session)
}

func runBankReconciliationActionRoute(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested reconciliation wasn't found.", nil)
	}

	switch e.Request.PathValue("action") {
	case "toggle-mark":
		var body struct {
			LineID int64 `json:"line_id"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		if body.LineID <= 0 || body.LineID > ledger.MaxSafeCents {
			return e.BadRequestError("Supply a valid journal line ID.", nil)
		}
		res, err := service.ToggleBankReconciliationMark(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			id,
			body.LineID,
		)
		if err != nil {
			return bankRecAPIError(e, err)
		}
		session, err := loadBankRecSessionSnapshot(e, policy, tenant, res.ID)
		if err != nil {
			return err
		}
		return e.JSON(http.StatusOK, session)

	case "complete":
		res, err := service.CompleteBankReconciliation(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			id,
		)
		if err != nil {
			return bankRecAPIError(e, err)
		}
		var detail BankReconciliationDetail
		txErr := e.App.RunInTransaction(func(txApp core.App) error {
			txTenant, authErr := policy.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, bankRecStaffAuthOptions())
			if authErr != nil {
				return access.ToAPIError(e, authErr)
			}
			loaded, loadErr := buildBankRecDetail(e.Request.Context(), txApp, txTenant.Company, res.ID)
			if loadErr != nil {
				return e.InternalServerError("Couldn't load the completed reconciliation.", loadErr)
			}
			detail = loaded
			return nil
		})
		if txErr != nil {
			return txErr
		}
		return e.JSON(http.StatusOK, detail)

	case "cancel":
		res, err := service.CancelBankReconciliation(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			id,
		)
		if err != nil {
			return bankRecAPIError(e, err)
		}
		return e.JSON(http.StatusOK, res)

	case "undo":
		res, err := service.UndoBankReconciliation(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			id,
		)
		if err != nil {
			return bankRecAPIError(e, err)
		}
		return e.JSON(http.StatusOK, res)

	default:
		return e.NotFoundError("The requested reconciliation action wasn't found.", nil)
	}
}

func loadBankRecSessionSnapshot(
	e *core.RequestEvent,
	policy *access.Access,
	tenant *access.AuthorizedTenant,
	recPublicID int64,
) (BankReconciliationSession, error) {
	var session BankReconciliationSession
	err := e.App.RunInTransaction(func(txApp core.App) error {
		txTenant, authErr := policy.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, bankRecStaffAuthOptions())
		if authErr != nil {
			return access.ToAPIError(e, authErr)
		}
		rec, findErr := bankRecFindByPublicID(txApp, txTenant.Company.Id, recPublicID)
		if findErr != nil {
			if errors.Is(findErr, ledger.ErrBankReconciliationNotFound) {
				return e.NotFoundError("The requested reconciliation wasn't found.", nil)
			}
			return e.InternalServerError("Couldn't reload the reconciliation session.", findErr)
		}
		built, buildErr := buildBankRecSession(e.Request.Context(), txApp, txTenant.Company, rec)
		if buildErr != nil {
			return e.InternalServerError("Couldn't build the reconciliation session.", buildErr)
		}
		session = built
		return nil
	})
	return session, err
}

func bankRecStaffAuthOptions() access.CompanyAuthOptions {
	return access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionBanking},
	}
}

func bankRecAPIError(e *core.RequestEvent, err error) error {
	var fieldErrs *ledger.V1FieldErrors
	if errors.As(err, &fieldErrs) {
		first := "Check the highlighted reconciliation fields and try again."
		for _, msgs := range fieldErrs.Fields {
			if len(msgs) > 0 && strings.TrimSpace(msgs[0]) != "" {
				first = msgs[0]
				break
			}
		}
		return e.Error(http.StatusUnprocessableEntity, first, fieldErrs.Fields)
	}

	switch {
	case errors.Is(err, ledger.ErrBankReconciliationNotFound), errors.Is(err, ledger.ErrAccountNotFound):
		return e.NotFoundError("The requested reconciliation wasn't found.", nil)
	case errors.Is(err, ledger.ErrBankReconciliationAlreadyInProgress):
		return e.Error(http.StatusConflict, "This account already has an in-progress reconciliation.", nil)
	case errors.Is(err, ledger.ErrBankReconciliationNotLatest):
		return e.Error(http.StatusConflict, "Only the most recent reconciliation for this account can be undone.", nil)
	case errors.Is(err, ledger.ErrBankReconciliationOutOfBalance):
		return e.Error(http.StatusUnprocessableEntity, "The reconciliation is out of balance; adjust marked items until the difference is zero.", nil)
	case errors.Is(err, ledger.ErrBankReconciliationConflict):
		return e.Error(http.StatusConflict, "This reconciliation cannot be modified in its current state.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The accounting period for this date is locked; posting is blocked.", nil)
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return e.Error(http.StatusUnprocessableEntity, "No exchange rate is on file for this currency and date.", nil)
	case errors.Is(err, ledger.ErrInvalidBankReconciliation), errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrInvalidDate), errors.Is(err, ledger.ErrAmountRange):
		return e.BadRequestError(err.Error(), nil)
	default:
		return access.ToAPIError(e, err)
	}
}

// ---------------------------------------------------------------------------
// Read-model builders (all called inside a company-authorized transaction)
// ---------------------------------------------------------------------------

type bankRecAccountRow struct {
	RecordID     string `db:"id"`
	PublicID     int64  `db:"public_id"`
	Code         string `db:"code"`
	Name         string `db:"name"`
	Type         string `db:"type"`
	Subtype      string `db:"subtype"`
	CurrencyCode string `db:"currency_code"`
}

func buildBankRecWorkspace(
	ctx context.Context,
	app core.App,
	company *core.Record,
	requestedAccountID int64,
) (BankReconciliationWorkspace, error) {
	homeCurrency := bankRecNormalizeCurrency(company.GetString("currency_code"))

	bankRows, err := bankRecLoadReconcilableAccounts(ctx, app, company.Id)
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	expenseAccounts, err := bankRecLoadPickerAccounts(ctx, app, company.Id, "expense")
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	incomeAccounts, err := bankRecLoadPickerAccounts(ctx, app, company.Id, "income")
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}

	accountOptions := make([]BankReconciliationAccountOption, 0, len(bankRows))
	var selectedRow *bankRecAccountRow
	var selectedOpt *BankReconciliationAccountOption
	for i := range bankRows {
		row := bankRows[i]
		opt := bankRecAccountOption(row, homeCurrency)
		accountOptions = append(accountOptions, opt)
		if requestedAccountID > 0 && row.PublicID == requestedAccountID {
			rCopy := row
			oCopy := opt
			selectedRow = &rCopy
			selectedOpt = &oCopy
		}
	}

	if requestedAccountID > 0 && selectedRow == nil {
		return BankReconciliationWorkspace{}, ledger.ErrAccountNotFound
	}
	if selectedRow == nil && len(bankRows) > 0 {
		rCopy := bankRows[0]
		oCopy := accountOptions[0]
		selectedRow = &rCopy
		selectedOpt = &oCopy
	}

	ws := BankReconciliationWorkspace{
		CompanyCurrencyCode: homeCurrency,
		Accounts:            accountOptions,
		ExpenseAccounts:     expenseAccounts,
		IncomeAccounts:      incomeAccounts,
		History:             make([]BankReconciliationHistoryItem, 0),
	}

	if selectedRow == nil {
		return ws, nil
	}

	selID := selectedRow.PublicID
	ws.SelectedAccountID = &selID
	ws.SelectedAccount = selectedOpt

	// Load latest completed reconciliation (by completed_at DESC, public_id DESC —
	// matching ledger.latestCompletedReconciliationRecordID and Undo rules).
	latestCompletedRecID, latestCompletedPubID, latestCompletedEnding, err := bankRecLatestCompletedMeta(ctx, app, company.Id, selectedRow.RecordID)
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	if latestCompletedPubID > 0 {
		latestCopy := latestCompletedPubID
		ws.LatestCompletedID = &latestCopy
	}

	// Load completed history (by statement_date DESC, public_id DESC, limit 20).
	history, err := bankRecLoadHistory(ctx, app, company.Id, selectedRow.RecordID, selectedRow.PublicID, latestCompletedRecID)
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	ws.History = history

	// Load active in-progress session, if any.
	inProgRec, err := bankRecFindInProgress(app, company.Id, selectedRow.RecordID)
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	if inProgRec != nil {
		session, sessionErr := buildBankRecSession(ctx, app, company, inProgRec)
		if sessionErr != nil {
			return BankReconciliationWorkspace{}, sessionErr
		}
		ws.Current = &session
	}

	// Compute smart defaults for beginning a new reconciliation.
	defaults, err := bankRecComputeDefaults(ctx, app, company, selectedRow.RecordID, latestCompletedEnding, history, expenseAccounts, incomeAccounts)
	if err != nil {
		return BankReconciliationWorkspace{}, err
	}
	ws.Defaults = &defaults

	return ws, nil
}

func buildBankRecSession(
	ctx context.Context,
	app core.App,
	company *core.Record,
	rec *core.Record,
) (BankReconciliationSession, error) {
	bankAcc, err := app.FindRecordById(ledger.CollectionAccounts, rec.GetString("account"))
	if err != nil {
		return BankReconciliationSession{}, fmt.Errorf("load reconciled account: %w", err)
	}
	if bankAcc.GetString("company") != company.Id {
		return BankReconciliationSession{}, ledger.ErrBankReconciliationNotFound
	}

	markedIDs := bankRecDecodeMarkedIDs(rec)
	markedSet := make(map[int64]struct{}, len(markedIDs))
	for _, id := range markedIDs {
		markedSet[id] = struct{}{}
	}

	summary, err := buildBankRecSummary(ctx, app, company, bankAcc, rec, markedIDs, false)
	if err != nil {
		return BankReconciliationSession{}, err
	}

	payments, deposits, missingCount, err := bankRecLoadAvailableLines(ctx, app, company, bankAcc, rec.Id, markedIDs, markedSet)
	if err != nil {
		return BankReconciliationSession{}, err
	}

	var paymentsMarkedCount, depositsMarkedCount int
	paymentsMarkedSum := big.NewInt(0)
	depositsMarkedSum := big.NewInt(0)
	for _, line := range payments {
		if line.Marked {
			paymentsMarkedCount++
			paymentsMarkedSum.Add(paymentsMarkedSum, big.NewInt(int64(line.AmountCents)))
		}
	}
	for _, line := range deposits {
		if line.Marked {
			depositsMarkedCount++
			depositsMarkedSum.Add(depositsMarkedSum, big.NewInt(int64(line.AmountCents)))
		}
	}

	paymentsMarkedCents, err := bankRecBigToCents(paymentsMarkedSum)
	if err != nil {
		return BankReconciliationSession{}, err
	}
	depositsMarkedCents, err := bankRecBigToCents(depositsMarkedSum)
	if err != nil {
		return BankReconciliationSession{}, err
	}

	return BankReconciliationSession{
		BankReconciliationSummary: summary,
		Payments:                  payments,
		Deposits:                  deposits,
		PaymentsMarkedCount:       paymentsMarkedCount,
		PaymentsMarkedCents:       paymentsMarkedCents,
		DepositsMarkedCount:       depositsMarkedCount,
		DepositsMarkedCents:       depositsMarkedCents,
		MissingAmountCount:        missingCount,
	}, nil
}

func buildBankRecDetail(
	ctx context.Context,
	app core.App,
	company *core.Record,
	publicID int64,
) (BankReconciliationDetail, error) {
	rec, err := bankRecFindByPublicID(app, company.Id, publicID)
	if err != nil {
		return BankReconciliationDetail{}, err
	}
	bankAcc, err := app.FindRecordById(ledger.CollectionAccounts, rec.GetString("account"))
	if err != nil {
		return BankReconciliationDetail{}, fmt.Errorf("load reconciled account: %w", err)
	}
	if bankAcc.GetString("company") != company.Id {
		return BankReconciliationDetail{}, ledger.ErrBankReconciliationNotFound
	}

	canUndo := false
	if rec.GetString("status") == ledger.BankReconciliationStatusCompleted {
		latestRecID, _, _, latestErr := bankRecLatestCompletedMeta(ctx, app, company.Id, bankAcc.Id)
		if latestErr != nil {
			return BankReconciliationDetail{}, latestErr
		}
		canUndo = latestRecID != "" && latestRecID == rec.Id
	}

	markedIDs := bankRecDecodeMarkedIDs(rec)
	summary, err := buildBankRecSummary(ctx, app, company, bankAcc, rec, markedIDs, canUndo)
	if err != nil {
		return BankReconciliationDetail{}, err
	}

	deposits, payments, missingCount, err := bankRecLoadClearedLines(ctx, app, company, bankAcc, rec, markedIDs)
	if err != nil {
		return BankReconciliationDetail{}, err
	}

	depTotal := big.NewInt(0)
	for _, line := range deposits {
		depTotal.Add(depTotal, big.NewInt(int64(line.AmountCents)))
	}
	payTotal := big.NewInt(0)
	for _, line := range payments {
		payTotal.Add(payTotal, big.NewInt(int64(line.AmountCents)))
	}
	depCents, err := bankRecBigToCents(depTotal)
	if err != nil {
		return BankReconciliationDetail{}, err
	}
	payCents, err := bankRecBigToCents(payTotal)
	if err != nil {
		return BankReconciliationDetail{}, err
	}

	// Keep cleared_balance_cents and difference_cents aligned with the detail
	// panes for completed reconciliations (and identical to ledger's math).
	clearedBig := new(big.Int).Add(big.NewInt(int64(summary.BeginningBalanceCents)), depTotal)
	clearedBig.Sub(clearedBig, payTotal)
	if clearedCents, cErr := bankRecBigToCents(clearedBig); cErr == nil {
		diffBig := new(big.Int).Sub(big.NewInt(int64(summary.EndingBalanceCents)), clearedBig)
		if diffCents, dErr := bankRecBigToCents(diffBig); dErr == nil {
			summary.ClearedBalanceCents = clearedCents
			summary.DifferenceCents = diffCents
		}
	}

	return BankReconciliationDetail{
		BankReconciliationSummary: summary,
		Deposits:                  deposits,
		Payments:                  payments,
		DepositsTotalCents:        depCents,
		PaymentsTotalCents:        payCents,
		DepositsCount:             len(deposits),
		PaymentsCount:             len(payments),
		MissingAmountCount:        missingCount,
	}, nil
}

func buildBankRecSummary(
	ctx context.Context,
	app core.App,
	company *core.Record,
	bankAcc *core.Record,
	rec *core.Record,
	markedIDs []int64,
	canUndo bool,
) (BankReconciliationSummary, error) {
	pubID, err := bankRecInt64(rec, "public_id")
	if err != nil {
		return BankReconciliationSummary{}, err
	}
	accPubID, err := bankRecInt64(bankAcc, "public_id")
	if err != nil {
		return BankReconciliationSummary{}, err
	}
	beg, err := ledger.CentsFromRecord(rec.GetFloat("beginning_balance_cents"))
	if err != nil {
		return BankReconciliationSummary{}, err
	}
	end, err := ledger.CentsFromRecord(rec.GetFloat("ending_balance_cents"))
	if err != nil {
		return BankReconciliationSummary{}, err
	}
	scCents, err := ledger.CentsFromRecord(rec.GetFloat("service_charge_cents"))
	if err != nil {
		return BankReconciliationSummary{}, err
	}
	intCents, err := ledger.CentsFromRecord(rec.GetFloat("interest_earned_cents"))
	if err != nil {
		return BankReconciliationSummary{}, err
	}

	homeCurrency := bankRecNormalizeCurrency(company.GetString("currency_code"))
	accCurrency := bankRecNormalizeCurrency(bankAcc.GetString("currency_code"))
	isForeign := accCurrency != "" && accCurrency != homeCurrency
	effectiveCurrency := homeCurrency
	foreignCurrency := ""
	if isForeign {
		effectiveCurrency = accCurrency
		foreignCurrency = accCurrency
	}

	cleared, diff, err := bankRecComputeMarkedBalances(ctx, app, company.Id, bankAcc.Id, homeCurrency, accCurrency, beg, end, markedIDs)
	if err != nil {
		return BankReconciliationSummary{}, err
	}

	scAccID, scAccCode := bankRecOptionalAccountRef(app, company.Id, rec.GetString("service_charge_account"))
	scEntryID, scEntryNo := bankRecOptionalEntryRef(app, company.Id, rec.GetString("service_charge_entry"))
	intAccID, intAccCode := bankRecOptionalAccountRef(app, company.Id, rec.GetString("interest_earned_account"))
	intEntryID, intEntryNo := bankRecOptionalEntryRef(app, company.Id, rec.GetString("interest_earned_entry"))
	completedByName := bankRecUserName(app, rec.GetString("completed_by_user"))

	if markedIDs == nil {
		markedIDs = []int64{}
	}

	return BankReconciliationSummary{
		ID:                        pubID,
		AccountID:                 accPubID,
		AccountCode:               bankAcc.GetString("code"),
		AccountName:               bankAcc.GetString("name"),
		AccountSubtype:            bankAcc.GetString("subtype"),
		CurrencyCode:              effectiveCurrency,
		ForeignCurrency:           foreignCurrency,
		CompanyCurrencyCode:       homeCurrency,
		StatementDate:             rec.GetString("statement_date"),
		BeginningBalanceCents:     beg,
		EndingBalanceCents:        end,
		ClearedBalanceCents:       cleared,
		DifferenceCents:           diff,
		ServiceChargeCents:        scCents,
		ServiceChargeDate:         strings.TrimSpace(rec.GetString("service_charge_date")),
		ServiceChargeAccountID:    scAccID,
		ServiceChargeAccountCode:  scAccCode,
		ServiceChargeEntryID:      scEntryID,
		ServiceChargeEntryNo:      scEntryNo,
		InterestEarnedCents:       intCents,
		InterestEarnedDate:        strings.TrimSpace(rec.GetString("interest_earned_date")),
		InterestEarnedAccountID:   intAccID,
		InterestEarnedAccountCode: intAccCode,
		InterestEarnedEntryID:     intEntryID,
		InterestEarnedEntryNo:     intEntryNo,
		Status:                    rec.GetString("status"),
		MarkedLineIDs:             markedIDs,
		CompletedAt:               strings.TrimSpace(rec.GetString("completed_at")),
		CompletedByName:           completedByName,
		CanUndo:                   canUndo,
	}, nil
}

// ---------------------------------------------------------------------------
// Queries for accounts, history, defaults, and eligible/cleared lines
// ---------------------------------------------------------------------------

func bankRecLoadReconcilableAccounts(ctx context.Context, app core.App, companyID string) ([]bankRecAccountRow, error) {
	rows := make([]bankRecAccountRow, 0)
	err := app.DB().NewQuery(`
		SELECT id, public_id, code, name, type, subtype, currency_code
		FROM accounts
		WHERE company = {:company}
		  AND deleted_at = ''
		  AND is_active = 1
		  AND subtype IN ('bank', 'credit_card')
		ORDER BY code ASC, public_id ASC
	`).Bind(dbx.Params{"company": companyID}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("load reconcilable accounts: %w", err)
	}
	return rows, nil
}

func bankRecLoadPickerAccounts(ctx context.Context, app core.App, companyID, accountType string) ([]BankReconciliationPickerAccount, error) {
	rows := make([]BankReconciliationPickerAccount, 0)
	err := app.DB().NewQuery(`
		SELECT public_id AS id, code, name, type, subtype
		FROM accounts
		WHERE company = {:company}
		  AND deleted_at = ''
		  AND is_active = 1
		  AND type = {:type}
		ORDER BY code ASC, public_id ASC
	`).Bind(dbx.Params{"company": companyID, "type": accountType}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("load %s picker accounts: %w", accountType, err)
	}
	return rows, nil
}

func bankRecAccountOption(row bankRecAccountRow, homeCurrency string) BankReconciliationAccountOption {
	accCurrency := bankRecNormalizeCurrency(row.CurrencyCode)
	isForeign := accCurrency != "" && accCurrency != homeCurrency
	effective := homeCurrency
	foreign := ""
	if isForeign {
		effective = accCurrency
		foreign = accCurrency
	}
	return BankReconciliationAccountOption{
		ID:              row.PublicID,
		Code:            row.Code,
		Name:            row.Name,
		Subtype:         row.Subtype,
		CurrencyCode:    effective,
		ForeignCurrency: foreign,
	}
}

func bankRecFindByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionBankReconciliations,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ledger.ErrBankReconciliationNotFound
		}
		return nil, err
	}
	return rec, nil
}

func bankRecFindInProgress(app core.App, companyID, accountRecordID string) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionBankReconciliations,
		"company = {:company} && account = {:account} && status = {:status}",
		dbx.Params{
			"company": companyID,
			"account": accountRecordID,
			"status":  ledger.BankReconciliationStatusInProgress,
		},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find in-progress bank reconciliation: %w", err)
	}
	return rec, nil
}

func bankRecLatestCompletedMeta(
	ctx context.Context,
	app core.App,
	companyID, accountRecordID string,
) (string, int64, ledger.Cents, error) {
	var row struct {
		ID                 string `db:"id"`
		PublicID           int64  `db:"public_id"`
		EndingBalanceCents int64  `db:"ending_balance_cents"`
	}
	err := app.DB().NewQuery(`
		SELECT id, public_id, ending_balance_cents
		FROM bank_reconciliations
		WHERE company = {:company}
		  AND account = {:account}
		  AND status = {:status}
		ORDER BY completed_at DESC, public_id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  ledger.BankReconciliationStatusCompleted,
	}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, 0, nil
	}
	if err != nil {
		return "", 0, 0, fmt.Errorf("lookup latest completed reconciliation: %w", err)
	}
	ending, err := ledger.NewCents(row.EndingBalanceCents)
	if err != nil {
		return "", 0, 0, err
	}
	return row.ID, row.PublicID, ending, nil
}

func bankRecLoadHistory(
	ctx context.Context,
	app core.App,
	companyID, accountRecordID string,
	accountPublicID int64,
	latestCompletedRecID string,
) ([]BankReconciliationHistoryItem, error) {
	type historyRow struct {
		RecordID              string `db:"id"`
		PublicID              int64  `db:"public_id"`
		StatementDate         string `db:"statement_date"`
		BeginningBalanceCents int64  `db:"beginning_balance_cents"`
		EndingBalanceCents    int64  `db:"ending_balance_cents"`
		ServiceChargeCents    int64  `db:"service_charge_cents"`
		InterestEarnedCents   int64  `db:"interest_earned_cents"`
		Status                string `db:"status"`
		CompletedAt           string `db:"completed_at"`
		CompletedByName       string `db:"completed_by_name"`
	}
	rows := make([]historyRow, 0)
	err := app.DB().NewQuery(`
		SELECT br.id,
		       br.public_id,
		       br.statement_date,
		       br.beginning_balance_cents,
		       br.ending_balance_cents,
		       br.service_charge_cents,
		       br.interest_earned_cents,
		       br.status,
		       br.completed_at,
		       COALESCE(u.name, '') AS completed_by_name
		FROM bank_reconciliations AS br
		LEFT JOIN users AS u ON u.id = br.completed_by_user
		WHERE br.company = {:company}
		  AND br.account = {:account}
		  AND br.status = {:status}
		ORDER BY br.statement_date DESC, br.public_id DESC
		LIMIT {:limit}
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  ledger.BankReconciliationStatusCompleted,
		"limit":   bankRecHistoryLimit,
	}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("load bank reconciliation history: %w", err)
	}

	items := make([]BankReconciliationHistoryItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, BankReconciliationHistoryItem{
			ID:                    r.PublicID,
			AccountID:             accountPublicID,
			StatementDate:         r.StatementDate,
			BeginningBalanceCents: ledger.Cents(r.BeginningBalanceCents),
			EndingBalanceCents:    ledger.Cents(r.EndingBalanceCents),
			ServiceChargeCents:    ledger.Cents(r.ServiceChargeCents),
			InterestEarnedCents:   ledger.Cents(r.InterestEarnedCents),
			Status:                r.Status,
			CompletedAt:           strings.TrimSpace(r.CompletedAt),
			CompletedByName:       strings.TrimSpace(r.CompletedByName),
			CanUndo:               latestCompletedRecID != "" && r.RecordID == latestCompletedRecID,
		})
	}
	return items, nil
}

func bankRecComputeDefaults(
	ctx context.Context,
	app core.App,
	company *core.Record,
	accountRecordID string,
	beginningBalanceCents ledger.Cents,
	history []BankReconciliationHistoryItem,
	expenseAccounts []BankReconciliationPickerAccount,
	incomeAccounts []BankReconciliationPickerAccount,
) (BankReconciliationDefaults, error) {
	statementDate := bankRecDefaultStatementDate(company, history)

	// A past reconciliation's choice wins, then the accounts QuickBooks
	// remembered for this account (when restored from a backup), then a guess.
	importedSC, importedInt, err := ledger.QuickBooksBackupReconciliationAccounts(ctx, app, company.Id, accountRecordID)
	if err != nil {
		return BankReconciliationDefaults{}, err
	}

	scAccID, err := bankRecRememberedAdjustmentAccountID(ctx, app, company.Id, accountRecordID, "service_charge_account")
	if err != nil {
		return BankReconciliationDefaults{}, err
	}
	if scAccID == nil {
		scAccID = bankRecPickerAccountID(expenseAccounts, importedSC)
	}
	if scAccID == nil {
		scAccID = bankRecGuessServiceChargeAccountID(expenseAccounts)
	}

	intAccID, err := bankRecRememberedAdjustmentAccountID(ctx, app, company.Id, accountRecordID, "interest_earned_account")
	if err != nil {
		return BankReconciliationDefaults{}, err
	}
	if intAccID == nil {
		intAccID = bankRecPickerAccountID(incomeAccounts, importedInt)
	}
	if intAccID == nil {
		intAccID = bankRecGuessInterestAccountID(incomeAccounts)
	}

	return BankReconciliationDefaults{
		StatementDate:           statementDate,
		BeginningBalanceCents:   beginningBalanceCents,
		ServiceChargeAccountID:  scAccID,
		InterestEarnedAccountID: intAccID,
	}, nil
}

func bankRecDefaultStatementDate(company *core.Record, history []BankReconciliationHistoryItem) string {
	if len(history) > 0 {
		if t, err := time.Parse("2006-01-02", history[0].StatementDate); err == nil {
			return bankRecAddMonthNoOverflow(t).Format("2006-01-02")
		}
	}
	loc := time.UTC
	if tz := strings.TrimSpace(company.GetString("timezone")); tz != "" {
		if loaded, err := time.LoadLocation(tz); err == nil {
			loc = loaded
		}
	}
	now := time.Now().In(loc)
	endOfMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, loc)
	return endOfMonth.Format("2006-01-02")
}

func bankRecAddMonthNoOverflow(t time.Time) time.Time {
	year, month, day := t.Date()
	nextMonthStart := time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)
	lastDayOfNextMonth := time.Date(nextMonthStart.Year(), nextMonthStart.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > lastDayOfNextMonth {
		day = lastDayOfNextMonth
	}
	return time.Date(nextMonthStart.Year(), nextMonthStart.Month(), day, 0, 0, 0, 0, time.UTC)
}

func bankRecRememberedAdjustmentAccountID(
	ctx context.Context,
	app core.App,
	companyID, accountRecordID, column string,
) (*int64, error) {
	if column != "service_charge_account" && column != "interest_earned_account" {
		return nil, nil
	}
	var pubID int64
	err := app.DB().NewQuery(`
		SELECT a.public_id
		FROM bank_reconciliations AS br
		INNER JOIN accounts AS a
		        ON a.id = br.` + column + `
		       AND a.company = br.company
		       AND a.deleted_at = ''
		       AND a.is_active = 1
		WHERE br.company = {:company}
		  AND br.account = {:account}
		  AND br.` + column + ` != ''
		ORDER BY br.public_id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
	}).WithContext(ctx).Row(&pubID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup remembered %s: %w", column, err)
	}
	if pubID <= 0 {
		return nil, nil
	}
	return &pubID, nil
}

// bankRecPickerAccountID returns id when it is one of the picker's accounts,
// so an imported default never selects an account the form cannot show.
func bankRecPickerAccountID(accounts []BankReconciliationPickerAccount, id int64) *int64 {
	if id <= 0 {
		return nil
	}
	for _, a := range accounts {
		if a.ID == id {
			return &id
		}
	}
	return nil
}

func bankRecGuessServiceChargeAccountID(expenses []BankReconciliationPickerAccount) *int64 {
	for _, a := range expenses {
		lower := strings.ToLower(a.Name)
		if strings.Contains(lower, "bank") && (strings.Contains(lower, "fee") || strings.Contains(lower, "charge")) {
			id := a.ID
			return &id
		}
	}
	for _, a := range expenses {
		if strings.Contains(strings.ToLower(a.Name), "service charge") {
			id := a.ID
			return &id
		}
	}
	for _, a := range expenses {
		if strings.TrimSpace(a.Code) == "6010" {
			id := a.ID
			return &id
		}
	}
	return nil
}

func bankRecGuessInterestAccountID(income []BankReconciliationPickerAccount) *int64 {
	for _, a := range income {
		if strings.Contains(strings.ToLower(a.Name), "interest") {
			id := a.ID
			return &id
		}
	}
	for _, a := range income {
		if a.Subtype == "other_income" {
			id := a.ID
			return &id
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Eligible & cleared line loaders (with exact foreign-currency and unsettled-void rules)
// ---------------------------------------------------------------------------

type bankRecRawLine struct {
	LineID             int64  `db:"line_id"`
	LineRecID          string `db:"line_rec_id"`
	EntryRecID         string `db:"entry_rec_id"`
	EntryPublicID      int64  `db:"entry_public_id"`
	EntryNo            string `db:"entry_no"`
	EntryDate          string `db:"entry_date"`
	LineMemo           string `db:"line_memo"`
	EntryMemo          string `db:"entry_memo"`
	SourceKind         string `db:"source_kind"`
	SourcePublicID     int64  `db:"source_public_id"`
	HasSourcePublicID  bool   `db:"has_source_public_id"`
	DebitCents         int64  `db:"debit_cents"`
	CreditCents        int64  `db:"credit_cents"`
	CurrencyCode       string `db:"currency_code"`
	ForeignDebitCents  int64  `db:"foreign_debit_cents"`
	ForeignCreditCents int64  `db:"foreign_credit_cents"`
	ClearedAt          string `db:"cleared_at"`
	BankReconciliation string `db:"bank_reconciliation"`
	VoidedAt           string `db:"voided_at"`
	ReversedByEntry    string `db:"reversed_by_entry"`
	ReversesEntry      string `db:"reverses_entry"`
	StatementFigure    int    `db:"statement_figure"`
	IsRevaluation      int    `db:"is_revaluation"`
	VoidPairRootID     string `db:"void_pair_root_id"`
}

func bankRecLoadAvailableLines(
	ctx context.Context,
	app core.App,
	company *core.Record,
	bankAcc *core.Record,
	recRecordID string,
	markedIDs []int64,
	markedSet map[int64]struct{},
) ([]BankReconciliationLine, []BankReconciliationLine, int, error) {
	homeCurrency := bankRecNormalizeCurrency(company.GetString("currency_code"))
	accCurrency := bankRecNormalizeCurrency(bankAcc.GetString("currency_code"))
	isForeign := accCurrency != "" && accCurrency != homeCurrency

	rows := make([]bankRecRawLine, 0)
	err := app.DB().NewQuery(bankRecLineSelectSQL(isForeign) + `
		WHERE jl.company = {:company}
		  AND jl.account = {:account}
		  AND je.is_posted = 1
		  AND (jl.bank_reconciliation = '' OR jl.bank_reconciliation = {:rec})
		ORDER BY je.entry_date ASC, jl.public_id ASC
	`).Bind(dbx.Params{
		"company": company.Id,
		"account": bankAcc.Id,
		"rec":     recRecordID,
	}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("load available reconciliation lines: %w", err)
	}

	// Exclude unsettled void pairs (mirroring JournalLine::scopeWithoutUnsettledVoids).
	filtered, err := bankRecFilterUnsettledVoids(ctx, app, company.Id, bankAcc.Id, recRecordID, markedSet, rows)
	if err != nil {
		return nil, nil, 0, err
	}

	return bankRecProjectSplitLines(ctx, app, company.Id, accCurrency, isForeign, filtered, markedSet, false)
}

func bankRecLoadClearedLines(
	ctx context.Context,
	app core.App,
	company *core.Record,
	bankAcc *core.Record,
	rec *core.Record,
	markedIDs []int64,
) ([]BankReconciliationLine, []BankReconciliationLine, int, error) {
	homeCurrency := bankRecNormalizeCurrency(company.GetString("currency_code"))
	accCurrency := bankRecNormalizeCurrency(bankAcc.GetString("currency_code"))
	isForeign := accCurrency != "" && accCurrency != homeCurrency

	rows := make([]bankRecRawLine, 0)
	if rec.GetString("status") == ledger.BankReconciliationStatusCompleted {
		err := app.DB().NewQuery(bankRecLineSelectSQL(isForeign) + `
			WHERE jl.company = {:company}
			  AND jl.account = {:account}
			  AND jl.bank_reconciliation = {:rec}
			ORDER BY je.entry_date ASC, jl.public_id ASC
		`).Bind(dbx.Params{
			"company": company.Id,
			"account": bankAcc.Id,
			"rec":     rec.Id,
		}).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("load cleared reconciliation lines: %w", err)
		}
	} else if len(markedIDs) > 0 {
		for start := 0; start < len(markedIDs); start += bankRecMaxAccountLookupParams {
			end := min(start+bankRecMaxAccountLookupParams, len(markedIDs))
			chunk := markedIDs[start:end]
			params := dbx.Params{"company": company.Id, "account": bankAcc.Id}
			placeholders := make([]string, len(chunk))
			for i, id := range chunk {
				key := fmt.Sprintf("m%d", i)
				placeholders[i] = "{:" + key + "}"
				params[key] = id
			}
			var chunkRows []bankRecRawLine
			err := app.DB().NewQuery(bankRecLineSelectSQL(isForeign) + `
				WHERE jl.company = {:company}
				  AND jl.account = {:account}
				  AND jl.public_id IN (` + strings.Join(placeholders, ", ") + `)
				ORDER BY je.entry_date ASC, jl.public_id ASC
			`).Bind(params).WithContext(ctx).All(&chunkRows)
			if err != nil {
				return nil, nil, 0, fmt.Errorf("load marked reconciliation lines: %w", err)
			}
			rows = append(rows, chunkRows...)
		}
		slices.SortFunc(rows, func(a, b bankRecRawLine) int {
			if c := strings.Compare(a.EntryDate, b.EntryDate); c != 0 {
				return c
			}
			if a.LineID < b.LineID {
				return -1
			}
			if a.LineID > b.LineID {
				return 1
			}
			return 0
		})
	}

	markedSet := make(map[int64]struct{}, len(rows))
	for _, r := range rows {
		markedSet[r.LineID] = struct{}{}
	}
	payments, deposits, missingCount, err := bankRecProjectSplitLines(ctx, app, company.Id, accCurrency, isForeign, rows, markedSet, true)
	if err != nil {
		return nil, nil, 0, err
	}
	return deposits, payments, missingCount, nil
}

func bankRecLineSelectSQL(isForeign bool) string {
	statementFigureExpr := "0"
	revaluationExpr := "0"
	if isForeign {
		statementFigureExpr = `CASE WHEN (
			je.source_kind IN ('bank_statement_import', 'bank_reconciliation')
			OR EXISTS (
				SELECT 1
				FROM journal_entries AS orig
				WHERE orig.id = je.reverses_entry
				  AND orig.company = je.company
				  AND orig.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				  AND NOT EXISTS (
					  SELECT 1
					  FROM journal_lines AS orig_line
					  WHERE orig_line.journal_entry = orig.id
						AND orig_line.company = orig.company
						AND orig_line.account = jl.account
						AND orig_line.currency_code != ''
				  )
			)
		) THEN 1 ELSE 0 END`
		revaluationExpr = `CASE WHEN (
			je.source_kind = 'currency_revaluation'
			OR EXISTS (
				SELECT 1
				FROM journal_entries AS hca_orig
				WHERE hca_orig.id = je.reverses_entry
				  AND hca_orig.company = je.company
				  AND hca_orig.source_kind = 'currency_revaluation'
			)
		) THEN 1 ELSE 0 END`
	}

	return `
		SELECT jl.public_id AS line_id,
		       jl.id AS line_rec_id,
		       je.id AS entry_rec_id,
		       je.public_id AS entry_public_id,
		       je.entry_no,
		       je.entry_date,
		       jl.memo AS line_memo,
		       je.memo AS entry_memo,
		       je.source_kind,
		       je.source_public_id,
		       je.has_source_public_id,
		       jl.debit_cents,
		       jl.credit_cents,
		       jl.currency_code,
		       jl.foreign_debit_cents,
		       jl.foreign_credit_cents,
		       jl.cleared_at,
		       jl.bank_reconciliation,
		       je.voided_at,
		       je.reversed_by_entry,
		       je.reverses_entry,
		       ` + statementFigureExpr + ` AS statement_figure,
		       ` + revaluationExpr + ` AS is_revaluation,
		       COALESCE(
		           CASE WHEN je.voided_at != '' AND je.reversed_by_entry != '' THEN je.id ELSE '' END,
		           ''
		       ) AS void_pair_root_id
		FROM journal_lines AS jl
		INNER JOIN journal_entries AS je
		        ON je.id = jl.journal_entry AND je.company = jl.company
	`
}

// bankRecFilterUnsettledVoids mirrors App\Models\JournalLine::scopeWithoutUnsettledVoids.
// Both halves of a voided entry pair (original + reversal) are omitted unless
// at least one line of that pair on this account is settled (claimed by another
// reconciliation, legacy-cleared, or marked in the current reconciliation).
func bankRecFilterUnsettledVoids(
	ctx context.Context,
	app core.App,
	companyID, accountRecordID, currentRecID string,
	markedSet map[int64]struct{},
	rows []bankRecRawLine,
) ([]bankRecRawLine, error) {
	if len(rows) == 0 {
		return rows, nil
	}

	// Collect all entry record IDs that might be the reversal half of a voided entry.
	reversalEntryIDs := make([]string, 0)
	seenRev := make(map[string]struct{})
	voidRootIDs := make([]string, 0)
	seenRoot := make(map[string]struct{})

	for _, r := range rows {
		if r.VoidedAt != "" && r.ReversedByEntry != "" {
			if _, ok := seenRoot[r.EntryRecID]; !ok {
				seenRoot[r.EntryRecID] = struct{}{}
				voidRootIDs = append(voidRootIDs, r.EntryRecID)
			}
		} else if r.ReversesEntry != "" {
			if _, ok := seenRev[r.EntryRecID]; !ok {
				seenRev[r.EntryRecID] = struct{}{}
				reversalEntryIDs = append(reversalEntryIDs, r.EntryRecID)
			}
		}
	}

	// Map reversal_entry_id -> voided original entry_id for entries whose
	// original has voided_at != '' AND reversed_by_entry = reversal.id.
	revToVoidRoot := make(map[string]string)
	if len(reversalEntryIDs) > 0 {
		type pairRow struct {
			OrigID string `db:"id"`
			RevID  string `db:"reversed_by_entry"`
		}
		for start := 0; start < len(reversalEntryIDs); start += bankRecMaxAccountLookupParams {
			end := min(start+bankRecMaxAccountLookupParams, len(reversalEntryIDs))
			chunk := reversalEntryIDs[start:end]
			params := dbx.Params{"company": companyID}
			placeholders := make([]string, len(chunk))
			for i, id := range chunk {
				key := fmt.Sprintf("r%d", i)
				placeholders[i] = "{:" + key + "}"
				params[key] = id
			}
			var found []pairRow
			err := app.DB().NewQuery(`
				SELECT id, reversed_by_entry
				FROM journal_entries
				WHERE company = {:company}
				  AND voided_at != ''
				  AND reversed_by_entry IN (` + strings.Join(placeholders, ", ") + `)
			`).Bind(params).WithContext(ctx).All(&found)
			if err != nil {
				return nil, fmt.Errorf("lookup voided original entries: %w", err)
			}
			for _, f := range found {
				revToVoidRoot[f.RevID] = f.OrigID
				if _, ok := seenRoot[f.OrigID]; !ok {
					seenRoot[f.OrigID] = struct{}{}
					voidRootIDs = append(voidRootIDs, f.OrigID)
				}
			}
		}
	}

	if len(voidRootIDs) == 0 {
		return rows, nil
	}

	// For every void pair root, check all lines of (orig, reversal) on this account.
	settledRoot := make(map[string]bool, len(voidRootIDs))
	type pairLineRow struct {
		RootID             string `db:"root_id"`
		PublicID           int64  `db:"public_id"`
		ClearedAt          string `db:"cleared_at"`
		BankReconciliation string `db:"bank_reconciliation"`
	}
	for start := 0; start < len(voidRootIDs); start += bankRecMaxAccountLookupParams {
		end := min(start+bankRecMaxAccountLookupParams, len(voidRootIDs))
		chunk := voidRootIDs[start:end]
		params := dbx.Params{
			"company": companyID,
			"account": accountRecordID,
		}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("v%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}
		var pairLines []pairLineRow
		err := app.DB().NewQuery(`
			SELECT ve.id AS root_id,
			       pl.public_id,
			       pl.cleared_at,
			       pl.bank_reconciliation
			FROM journal_entries AS ve
			INNER JOIN journal_lines AS pl
			        ON pl.company = ve.company
			       AND pl.account = {:account}
			       AND (pl.journal_entry = ve.id OR pl.journal_entry = ve.reversed_by_entry)
			WHERE ve.company = {:company}
			  AND ve.id IN (` + strings.Join(placeholders, ", ") + `)
		`).Bind(params).WithContext(ctx).All(&pairLines)
		if err != nil {
			return nil, fmt.Errorf("check void pair settlement: %w", err)
		}
		for _, pl := range pairLines {
			_, isMarked := markedSet[pl.PublicID]
			claimedByOther := pl.BankReconciliation != "" && pl.BankReconciliation != currentRecID
			legacyCleared := pl.BankReconciliation == "" && pl.ClearedAt != ""
			if isMarked || claimedByOther || legacyCleared {
				settledRoot[pl.RootID] = true
			}
		}
	}

	filtered := make([]bankRecRawLine, 0, len(rows))
	for _, r := range rows {
		rootID := ""
		if r.VoidedAt != "" && r.ReversedByEntry != "" {
			rootID = r.EntryRecID
		} else if origID, ok := revToVoidRoot[r.EntryRecID]; ok {
			rootID = origID
		}
		if rootID != "" && !settledRoot[rootID] {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered, nil
}

func bankRecProjectSplitLines(
	ctx context.Context,
	app core.App,
	companyID, accCurrency string,
	isForeign bool,
	rows []bankRecRawLine,
	markedSet map[int64]struct{},
	detailMode bool,
) ([]BankReconciliationLine, []BankReconciliationLine, int, error) {
	payments := make([]BankReconciliationLine, 0)
	deposits := make([]BankReconciliationLine, 0)
	missingCount := 0

	var paymentMethodRows []bankRecRawLine
	for _, r := range rows {
		if r.HasSourcePublicID && (r.SourceKind == "bill_payment" || r.SourceKind == "customer_receipt") {
			paymentMethodRows = append(paymentMethodRows, r)
		}
	}
	pmByBillPayment, pmByReceipt, err := bankRecLoadPaymentMethods(ctx, app, companyID, paymentMethodRows)
	if err != nil {
		return nil, nil, 0, err
	}

	for _, r := range rows {
		signed, missing := bankRecEvaluateLineAmount(r, accCurrency, isForeign)
		if missing {
			missingCount++
		}
		memo := strings.TrimSpace(r.LineMemo)
		if memo == "" {
			memo = strings.TrimSpace(r.EntryMemo)
		}
		homeAbs := r.DebitCents - r.CreditCents
		if homeAbs < 0 {
			homeAbs = -homeAbs
		}
		_, isMarked := markedSet[r.LineID]

		isPayment := false
		isDeposit := false
		var paymentCents, depositCents int64
		if !isForeign {
			if r.CreditCents > 0 {
				isPayment = true
				paymentCents = r.CreditCents
			}
			if r.DebitCents > 0 {
				isDeposit = true
				depositCents = r.DebitCents
			}
		} else {
			if signed < 0 || (signed == 0 && r.CreditCents > 0) {
				isPayment = true
				if signed < 0 {
					paymentCents = -signed
				}
			}
			if signed > 0 || (signed == 0 && r.DebitCents > 0) {
				isDeposit = true
				if signed > 0 {
					depositCents = signed
				}
			}
		}

		if isPayment {
			pmLabel, pmKind := bankRecPaymentMethodForRow(r, pmByBillPayment, pmByReceipt)
			if detailMode {
				// Detail view preserves the same shape; payment method is optional.
			}
			payments = append(payments, BankReconciliationLine{
				ID:                r.LineID,
				JournalEntryID:    r.EntryPublicID,
				EntryNo:           r.EntryNo,
				EntryDate:         r.EntryDate,
				Memo:              memo,
				PaymentMethod:     pmLabel,
				PaymentMethodKind: pmKind,
				AmountCents:       ledger.Cents(paymentCents),
				HomeAmountCents:   ledger.Cents(homeAbs),
				AmountMissing:     missing,
				Marked:            isMarked,
			})
		}
		if isDeposit {
			deposits = append(deposits, BankReconciliationLine{
				ID:              r.LineID,
				JournalEntryID:  r.EntryPublicID,
				EntryNo:         r.EntryNo,
				EntryDate:       r.EntryDate,
				Memo:            memo,
				AmountCents:     ledger.Cents(depositCents),
				HomeAmountCents: ledger.Cents(homeAbs),
				AmountMissing:   missing,
				Marked:          isMarked,
			})
		}
	}

	return payments, deposits, missingCount, nil
}

func bankRecEvaluateLineAmount(r bankRecRawLine, accCurrency string, isForeign bool) (int64, bool) {
	if !isForeign {
		return r.DebitCents - r.CreditCents, false
	}
	lineCurrency := bankRecNormalizeCurrency(r.CurrencyCode)
	switch {
	case lineCurrency == accCurrency:
		return r.ForeignDebitCents - r.ForeignCreditCents, false
	case lineCurrency == "" && r.StatementFigure == 1:
		return r.DebitCents - r.CreditCents, false
	case lineCurrency == "" && r.IsRevaluation == 1:
		return 0, false
	default:
		return 0, true
	}
}

func bankRecLoadPaymentMethods(
	ctx context.Context,
	app core.App,
	companyID string,
	rows []bankRecRawLine,
) (map[int64]string, map[int64]string, error) {
	bpIDs := make([]int64, 0)
	crIDs := make([]int64, 0)
	bpSeen := make(map[int64]struct{})
	crSeen := make(map[int64]struct{})
	for _, r := range rows {
		if r.SourcePublicID <= 0 {
			continue
		}
		switch r.SourceKind {
		case "bill_payment":
			if _, ok := bpSeen[r.SourcePublicID]; !ok {
				bpSeen[r.SourcePublicID] = struct{}{}
				bpIDs = append(bpIDs, r.SourcePublicID)
			}
		case "customer_receipt":
			if _, ok := crSeen[r.SourcePublicID]; !ok {
				crSeen[r.SourcePublicID] = struct{}{}
				crIDs = append(crIDs, r.SourcePublicID)
			}
		}
	}

	bpLabels, err := bankRecLookupSourcePaymentMethods(ctx, app, companyID, "bill_payments", bpIDs)
	if err != nil {
		return nil, nil, err
	}
	crLabels, err := bankRecLookupSourcePaymentMethods(ctx, app, companyID, "customer_receipts", crIDs)
	if err != nil {
		return nil, nil, err
	}
	return bpLabels, crLabels, nil
}

func bankRecLookupSourcePaymentMethods(
	ctx context.Context,
	app core.App,
	companyID, table string,
	sourcePublicIDs []int64,
) (map[int64]string, error) {
	out := make(map[int64]string)
	if len(sourcePublicIDs) == 0 {
		return out, nil
	}
	if table != "bill_payments" && table != "customer_receipts" {
		return out, nil
	}
	type pmRow struct {
		SourceID int64  `db:"source_id"`
		Name     string `db:"name"`
	}
	for start := 0; start < len(sourcePublicIDs); start += bankRecMaxAccountLookupParams {
		end := min(start+bankRecMaxAccountLookupParams, len(sourcePublicIDs))
		chunk := sourcePublicIDs[start:end]
		params := dbx.Params{"company": companyID}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("p%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}
		var found []pmRow
		err := app.DB().NewQuery(`
			SELECT doc.public_id AS source_id, pm.name
			FROM ` + table + ` AS doc
			INNER JOIN payment_methods AS pm
			        ON pm.id = doc.payment_method AND pm.company = doc.company
			WHERE doc.company = {:company}
			  AND doc.public_id IN (` + strings.Join(placeholders, ", ") + `)
		`).Bind(params).WithContext(ctx).All(&found)
		if err != nil {
			return nil, fmt.Errorf("lookup %s payment methods: %w", table, err)
		}
		for _, f := range found {
			out[f.SourceID] = strings.TrimSpace(f.Name)
		}
	}
	return out, nil
}

func bankRecPaymentMethodForRow(
	r bankRecRawLine,
	pmByBillPayment map[int64]string,
	pmByReceipt map[int64]string,
) (string, string) {
	switch r.SourceKind {
	case "cheque":
		return "Cheque", "cheque"
	case "bill_payment":
		if r.HasSourcePublicID {
			if name := pmByBillPayment[r.SourcePublicID]; name != "" {
				return name, "payment_method"
			}
		}
	case "customer_receipt":
		if r.HasSourcePublicID {
			if name := pmByReceipt[r.SourcePublicID]; name != "" {
				return name, "payment_method"
			}
		}
	}
	return "", ""
}

// bankRecComputeMarkedBalances mirrors internal/ledger/bank_reconciliation.go's
// computeReconciliationBalances so read projections report exact cleared and
// difference figures in the account's currency.
func bankRecComputeMarkedBalances(
	ctx context.Context,
	app core.App,
	companyID, accountRecordID, homeCurrency, accCurrency string,
	beginning, ending ledger.Cents,
	markedIDs []int64,
) (ledger.Cents, ledger.Cents, error) {
	if len(markedIDs) == 0 {
		diff, err := ending.Add(-beginning)
		if err != nil {
			return 0, 0, err
		}
		return beginning, diff, nil
	}

	isForeign := accCurrency != "" && accCurrency != homeCurrency
	sumBig := big.NewInt(int64(beginning))

	type row struct {
		DebitCents         int64  `db:"debit_cents"`
		CreditCents        int64  `db:"credit_cents"`
		CurrencyCode       string `db:"currency_code"`
		ForeignDebitCents  int64  `db:"foreign_debit_cents"`
		ForeignCreditCents int64  `db:"foreign_credit_cents"`
		StatementFigure    int    `db:"statement_figure"`
	}

	for start := 0; start < len(markedIDs); start += bankRecMaxAccountLookupParams {
		end := min(start+bankRecMaxAccountLookupParams, len(markedIDs))
		chunk := markedIDs[start:end]
		params := dbx.Params{"company": companyID, "account": accountRecordID}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("m%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}

		var q string
		if !isForeign {
			q = `
				SELECT jl.debit_cents,
				       jl.credit_cents,
				       '' AS currency_code,
				       0 AS foreign_debit_cents,
				       0 AS foreign_credit_cents,
				       0 AS statement_figure
				FROM journal_lines AS jl
				WHERE jl.company = {:company}
				  AND jl.account = {:account}
				  AND jl.public_id IN (` + strings.Join(placeholders, ", ") + `)
			`
		} else {
			q = `
				SELECT jl.debit_cents,
				       jl.credit_cents,
				       jl.currency_code,
				       jl.foreign_debit_cents,
				       jl.foreign_credit_cents,
				       CASE WHEN EXISTS (
				           SELECT 1
				           FROM journal_entries AS je
				           WHERE je.id = jl.journal_entry
				             AND je.company = jl.company
				             AND (
				                 je.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				                 OR EXISTS (
				                     SELECT 1
				                     FROM journal_entries AS orig
				                     WHERE orig.id = je.reverses_entry
				                       AND orig.company = je.company
				                       AND orig.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				                       AND NOT EXISTS (
				                           SELECT 1
				                           FROM journal_lines AS orig_line
				                           WHERE orig_line.journal_entry = orig.id
				                             AND orig_line.company = orig.company
				                             AND orig_line.account = jl.account
				                             AND orig_line.currency_code != ''
				                       )
				                 )
				             )
				       ) THEN 1 ELSE 0 END AS statement_figure
				FROM journal_lines AS jl
				WHERE jl.company = {:company}
				  AND jl.account = {:account}
				  AND jl.public_id IN (` + strings.Join(placeholders, ", ") + `)
			`
		}

		var rows []row
		if err := app.DB().NewQuery(q).Bind(params).WithContext(ctx).All(&rows); err != nil {
			return 0, 0, fmt.Errorf("sum marked reconciliation lines: %w", err)
		}
		for _, r := range rows {
			var signed int64
			if !isForeign {
				signed = r.DebitCents - r.CreditCents
			} else {
				lineCurrency := bankRecNormalizeCurrency(r.CurrencyCode)
				switch {
				case lineCurrency == accCurrency:
					signed = r.ForeignDebitCents - r.ForeignCreditCents
				case lineCurrency == "" && r.StatementFigure == 1:
					signed = r.DebitCents - r.CreditCents
				default:
					signed = 0
				}
			}
			sumBig.Add(sumBig, big.NewInt(signed))
		}
	}

	cleared, err := bankRecBigToCents(sumBig)
	if err != nil {
		return 0, 0, err
	}
	diffBig := new(big.Int).Sub(big.NewInt(int64(ending)), sumBig)
	diff, err := bankRecBigToCents(diffBig)
	if err != nil {
		return 0, 0, err
	}
	return cleared, diff, nil
}

// ---------------------------------------------------------------------------
// Small internal helpers
// ---------------------------------------------------------------------------

func bankRecNormalizeCurrency(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

func bankRecInt64(rec *core.Record, field string) (int64, error) {
	v := rec.GetFloat(field)
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
		return 0, fmt.Errorf("invalid integer field %q", field)
	}
	return int64(v), nil
}

func bankRecBigToCents(v *big.Int) (ledger.Cents, error) {
	if !v.IsInt64() {
		return 0, ledger.ErrAmountRange
	}
	return ledger.NewCents(v.Int64())
}

func bankRecDecodeMarkedIDs(rec *core.Record) []int64 {
	raw := strings.TrimSpace(rec.GetString("marked_line_ids"))
	if raw == "" || raw == "null" {
		return []int64{}
	}
	var ids []int64
	if err := json.Unmarshal([]byte(raw), &ids); err != nil || ids == nil {
		return []int64{}
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 || id > ledger.MaxSafeCents {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func bankRecOptionalAccountRef(app core.App, companyID, recordID string) (*int64, string) {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return nil, ""
	}
	acc, err := app.FindRecordById(ledger.CollectionAccounts, recordID)
	if err != nil || acc == nil || acc.GetString("company") != companyID {
		return nil, ""
	}
	pubID, err := bankRecInt64(acc, "public_id")
	if err != nil || pubID <= 0 {
		return nil, ""
	}
	return &pubID, acc.GetString("code")
}

func bankRecOptionalEntryRef(app core.App, companyID, recordID string) (*int64, string) {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return nil, ""
	}
	entry, err := app.FindRecordById(ledger.CollectionJournalEntries, recordID)
	if err != nil || entry == nil || entry.GetString("company") != companyID {
		return nil, ""
	}
	pubID, err := bankRecInt64(entry, "public_id")
	if err != nil || pubID <= 0 {
		return nil, ""
	}
	return &pubID, entry.GetString("entry_no")
}

func bankRecUserName(app core.App, userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ""
	}
	u, err := app.FindRecordById(auth.CollectionUsers, userID)
	if err != nil || u == nil {
		return ""
	}
	return strings.TrimSpace(u.GetString("name"))
}
