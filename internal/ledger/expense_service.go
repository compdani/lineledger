package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	// Idempotency operation names scoped in ll_command_results for the
	// standalone Purchasing Expense lifecycle.
	opExpenseSave   = "expense.save"
	opExpensePost   = "expense.post"
	opExpenseDelete = "expense.delete"
	opExpenseVoid   = "expense.void"

	expenseListDefaultLimit = 25
	expenseListMaxLimit     = 500
)

var (
	// Live Purchasing authorization options for standalone Expense reads and
	// mutations (mirrors access.RouteSections("expenses.*") -> SectionVendors
	// and ApiAbility::PurchasesRead / PurchasesWrite).
	//
	// The Banking bank-statement recording path in bank_statement_record.go
	// intentionally retains its own Banking-only authorization options and
	// invokes the shared saveExpenseInTx / postExpenseInTx primitives directly.
	expenseReadAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionVendors},
		RequiredScopes: []string{"purchases:read"},
	}

	expenseWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionVendors},
		RequiredScopes: []string{"purchases:write"},
	}
)

// ExpenseLineInput describes one line item when creating or editing a draft
// pay-now expense (mirrors Laravel SaveExpense line input).
//
// AmountCents is the net line amount in cents, or the gross amount paid when
// AmountIncludesTax is true. Under AmountIncludesTax, the gross is split with
// exact rational arithmetic (SplitInclusiveTaxRates) and persisted as explicit
// overrides so subsequent edits and postings reproduce the exact same cents.
//
// ClassID, LocationID, and FundID tag the line with the reporting dimensions
// Laravel's SaveExpense accepts.
type ExpenseLineInput struct {
	AccountID                 int64  `json:"account_id"`
	Description               string `json:"description,omitempty"`
	AmountCents               Cents  `json:"amount_cents"`
	TaxCodeID                 *int64 `json:"tax_code_id,omitempty"`
	TaxOverrideCents          *Cents `json:"tax_override_cents,omitempty"`
	SecondaryTaxCodeID        *int64 `json:"secondary_tax_code_id,omitempty"`
	SecondaryTaxOverrideCents *Cents `json:"secondary_tax_override_cents,omitempty"`
	AmountIncludesTax         bool   `json:"amount_includes_tax,omitempty"`
	ClassID                   *int64 `json:"class_id,omitempty"`
	LocationID                *int64 `json:"location_id,omitempty"`
	FundID                    *int64 `json:"fund_id,omitempty"`
}

// ExpenseInput creates (ID == 0) or updates (ID > 0) a draft pay-now expense
// and its line items without posting to the general ledger.
//
// Currency is derived from the tenant payment account; an optional CurrencyCode
// must match that payment account's currency. Optional FXRate is only allowed
// on foreign-currency payment accounts and overrides the stored-rate lookup at
// post time (matching ExpensePoster::lockRate).
//
// Explicit Laravel feature limits rejected fail-closed:
//   - AttachmentIDs (ExpenseFeatureAttachments): attachments storage is not ready.
type ExpenseInput struct {
	ID               int64              `json:"id,omitempty"`
	PaymentAccountID int64              `json:"payment_account_id"`
	PaymentMethodID  *int64             `json:"payment_method_id,omitempty"`
	Reference        string             `json:"reference,omitempty"`
	ExpenseDate      string             `json:"expense_date"`
	PayeeContactID   *int64             `json:"payee_contact_id,omitempty"`
	NewPayeeName     string             `json:"new_payee_name,omitempty"`
	PayeeName        string             `json:"payee_name,omitempty"`
	Memo             string             `json:"memo,omitempty"`
	CurrencyCode     string             `json:"currency_code,omitempty"`
	FXRate           string             `json:"fx_rate,omitempty"`
	AttachmentIDs    []int64            `json:"attachment_ids,omitempty"`
	Lines            []ExpenseLineInput `json:"lines"`
	IdempotencyKey   string             `json:"idempotency_key,omitempty"`
	// StaffLease is set by the staff HTTP layer for an update of an existing
	// draft. Create leaves it nil. Bank-statement recording does not call
	// SaveExpense, and service callers that leave this nil are not lease-checked.
	StaffLease *ExpenseStaffLease `json:"-"`
}

// ExpenseStaffLease is the optional staff edit-lease hook for one expense
// mutation. Begin runs inside the expense transaction after an idempotency
// miss and after the expense row is loaded. The returned finish runs after
// the mutation is staged and before a draft row is deleted. A nil hook skips
// the check so ledger callers stay unchanged. Replay returns the stored
// response before Begin, including when the caller's lease token was released.
type ExpenseStaffLease struct {
	Begin func(txApp core.App, recordID string) (finish func(txApp core.App) error, err error)
}

// PostExpenseInput posts an existing draft pay-now expense to the GL.
type PostExpenseInput struct {
	ExpenseID       int64              `json:"expense_id"`
	ConfirmWarnings bool               `json:"confirm_warnings,omitempty"`
	IdempotencyKey  string             `json:"idempotency_key,omitempty"`
	StaffLease      *ExpenseStaffLease `json:"-"`
}

// DeleteExpenseInput deletes an unposted draft pay-now expense and its lines.
type DeleteExpenseInput struct {
	ExpenseID      int64              `json:"expense_id"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	StaffLease     *ExpenseStaffLease `json:"-"`
}

// DeleteExpenseResult reports the committed outcome of DeleteExpense.
type DeleteExpenseResult struct {
	ID       int64 `json:"id"`
	Deleted  bool  `json:"deleted"`
	Replayed bool  `json:"replayed,omitempty"`
}

// VoidExpenseInput voids a posted pay-now expense by posting an exact reversing
// journal entry dated VoidDate (defaulting to the company's current local date).
type VoidExpenseInput struct {
	ExpenseID       int64              `json:"expense_id"`
	VoidDate        string             `json:"void_date,omitempty"`
	Memo            string             `json:"memo,omitempty"`
	ConfirmWarnings bool               `json:"confirm_warnings,omitempty"`
	IdempotencyKey  string             `json:"idempotency_key,omitempty"`
	StaffLease      *ExpenseStaffLease `json:"-"`
}

// ExpenseListFilter scopes ListExpenses for one company.
type ExpenseListFilter struct {
	Search           string `json:"search,omitempty"`
	Status           string `json:"status,omitempty"`
	PaymentAccountID *int64 `json:"payment_account_id,omitempty"`
	PaymentMethodID  *int64 `json:"payment_method_id,omitempty"`
	PayeeContactID   *int64 `json:"payee_contact_id,omitempty"`
	FromDate         string `json:"from_date,omitempty"`
	ToDate           string `json:"to_date,omitempty"`
	Limit            int    `json:"limit,omitempty"`
	Offset           int    `json:"offset,omitempty"`
}

// ExpenseLineResult is the transport-agnostic projection of one expense_lines row.
type ExpenseLineResult struct {
	ID                        int64  `json:"id"`
	AccountID                 int64  `json:"account_id"`
	Description               string `json:"description"`
	AmountCents               Cents  `json:"amount_cents"`
	TaxCodeID                 *int64 `json:"tax_code_id,omitempty"`
	TaxCents                  Cents  `json:"tax_cents"`
	TaxOverrideCents          *Cents `json:"tax_override_cents,omitempty"`
	SecondaryTaxCodeID        *int64 `json:"secondary_tax_code_id,omitempty"`
	SecondaryTaxCents         Cents  `json:"secondary_tax_cents"`
	SecondaryTaxOverrideCents *Cents `json:"secondary_tax_override_cents,omitempty"`
	LineTotalCents            Cents  `json:"line_total_cents"`
	ClassID                   int64  `json:"class_id,omitempty"`
	LocationID                int64  `json:"location_id,omitempty"`
	FundID                    int64  `json:"fund_id,omitempty"`
	LineOrder                 int    `json:"line_order"`
}

// ExpenseResult is the transport-agnostic projection of one persisted expense
// header, its ordered lines, and its linked posting/reversal metadata.
type ExpenseResult struct {
	ID                     int64               `json:"id"`
	RecordID               string              `json:"-"`
	PaymentAccountID       int64               `json:"payment_account_id"`
	PaymentMethodID        *int64              `json:"payment_method_id,omitempty"`
	Reference              string              `json:"reference"`
	ExpenseDate            string              `json:"expense_date"`
	PayeeContactID         *int64              `json:"payee_contact_id,omitempty"`
	PayeeName              string              `json:"payee_name"`
	Memo                   string              `json:"memo"`
	SubtotalCents          Cents               `json:"subtotal_cents"`
	TaxCents               Cents               `json:"tax_cents"`
	SecondaryTaxCents      Cents               `json:"secondary_tax_cents"`
	AmountCents            Cents               `json:"amount_cents"`
	CurrencyCode           string              `json:"currency_code,omitempty"`
	FXRate                 string              `json:"fx_rate,omitempty"`
	HomeAmountCents        *Cents              `json:"home_amount_cents,omitempty"`
	Status                 string              `json:"status"`
	PostedAt               string              `json:"posted_at,omitempty"`
	PostedByUser           string              `json:"posted_by_user,omitempty"`
	VoidedAt               string              `json:"voided_at,omitempty"`
	VoidedByUser           string              `json:"voided_by_user,omitempty"`
	JournalEntryID         *int64              `json:"journal_entry_id,omitempty"`
	JournalEntryNo         string              `json:"journal_entry_no,omitempty"`
	ReversalJournalEntryID *int64              `json:"reversal_journal_entry_id,omitempty"`
	ReversalJournalEntryNo string              `json:"reversal_journal_entry_no,omitempty"`
	Lines                  []ExpenseLineResult `json:"lines"`
	Updated                string              `json:"updated"`
	Replayed               bool                `json:"replayed,omitempty"`
}

// GetExpense loads one non-deleted pay-now expense and its ordered lines for
// a Purchasing-authorized actor.
func (s *Service) GetExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	expensePublicID int64,
) (ExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExpenseResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ExpenseResult{}, err
		}
	}

	var result ExpenseResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseReadAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findActiveExpenseByPublicID(txApp, tenant.Company.Id, expensePublicID)
		if err != nil {
			return err
		}
		result, err = buildExpenseResultInTx(txApp, tenant.Company, rec)
		return err
	})
	if err != nil {
		return ExpenseResult{}, err
	}
	return result, nil
}

// ListExpenses returns non-deleted pay-now expenses for a Purchasing-authorized
// actor ordered newest first (expense_date DESC, public_id DESC).
func (s *Service) ListExpenses(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	filter ExpenseListFilter,
) ([]ExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	var results []ExpenseResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseReadAuthOptions)
		if err != nil {
			return err
		}
		results, _, err = listExpensesInTx(ctx, txApp, tenant.Company, filter)
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// ListExpensesPage is ListExpenses plus the total row count the staff list's
// page meta needs, in one authorized transaction.
func (s *Service) ListExpensesPage(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	filter ExpenseListFilter,
) ([]ExpenseResult, int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, 0, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
	}

	var results []ExpenseResult
	var total int64
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseReadAuthOptions)
		if err != nil {
			return err
		}
		results, total, err = listExpensesInTx(ctx, txApp, tenant.Company, filter)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return results, total, nil
}

func countExpenseRows(app core.App, clauses []string, params dbx.Params, ctx context.Context) (int64, error) {
	query := fmt.Sprintf("SELECT COUNT(*) AS count FROM `%s` WHERE %s", CollectionExpenses, strings.Join(clauses, " AND "))
	q := app.DB().NewQuery(query).Bind(params)
	if ctx != nil {
		q = q.WithContext(ctx)
	}
	var row struct {
		Count int64 `db:"count"`
	}
	if err := q.One(&row); err != nil {
		return 0, fmt.Errorf("count expenses: %w", err)
	}
	return row.Count, nil
}

func listExpensesInTx(ctx context.Context, txApp core.App, company *core.Record, filter ExpenseListFilter) ([]ExpenseResult, int64, error) {
	limit := filter.Limit
	if limit < 0 {
		return nil, 0, fmt.Errorf("%w: limit cannot be negative", ErrInvalidDocument)
	}
	if limit == 0 {
		limit = expenseListDefaultLimit
	}
	if limit > expenseListMaxLimit {
		limit = expenseListMaxLimit
	}
	if filter.Offset < 0 {
		return nil, 0, fmt.Errorf("%w: offset cannot be negative", ErrInvalidDocument)
	}

	clauses := []string{
		"`company` = {:company}",
		"(`deleted_at` = '' OR `deleted_at` IS NULL)",
	}
	params := dbx.Params{"company": company.Id}

	if status := strings.TrimSpace(filter.Status); status != "" {
		switch status {
		case ExpenseStatusDraft, ExpenseStatusPosted, ExpenseStatusVoid:
			clauses = append(clauses, "`status` = {:status}")
			params["status"] = status
		default:
			return nil, 0, fmt.Errorf("%w: unsupported expense status %q", ErrInvalidDocument, status)
		}
	}

	if from := strings.TrimSpace(filter.FromDate); from != "" {
		d, parseErr := ParseDateOnly(from)
		if parseErr != nil {
			return nil, 0, fmt.Errorf("%w: invalid from_date", ErrInvalidDocument)
		}
		clauses = append(clauses, "`expense_date` >= {:from_date}")
		params["from_date"] = string(d)
	}
	if to := strings.TrimSpace(filter.ToDate); to != "" {
		d, parseErr := ParseDateOnly(to)
		if parseErr != nil {
			return nil, 0, fmt.Errorf("%w: invalid to_date", ErrInvalidDocument)
		}
		clauses = append(clauses, "`expense_date` <= {:to_date}")
		params["to_date"] = string(d)
	}

	if filter.PaymentAccountID != nil {
		acc, accErr := findCompanyAccount(txApp, company.Id, *filter.PaymentAccountID)
		if accErr != nil {
			return nil, 0, accErr
		}
		if acc == nil {
			return []ExpenseResult{}, 0, nil
		}
		clauses = append(clauses, "`payment_account` = {:pay_acc}")
		params["pay_acc"] = acc.Id
	}
	if filter.PaymentMethodID != nil {
		pm, pmErr := findCompanyRecordByPublicID(txApp, access.CollectionPaymentMethods, company.Id, *filter.PaymentMethodID)
		if pmErr != nil {
			if errors.Is(pmErr, ErrDocumentNotFound) {
				return []ExpenseResult{}, 0, nil
			}
			return nil, 0, pmErr
		}
		clauses = append(clauses, "`payment_method` = {:pay_method}")
		params["pay_method"] = pm.Id
	}
	if filter.PayeeContactID != nil {
		cRec, cErr := findCompanyRecordByPublicID(txApp, CollectionContacts, company.Id, *filter.PayeeContactID)
		if cErr != nil {
			if errors.Is(cErr, ErrDocumentNotFound) {
				return []ExpenseResult{}, 0, nil
			}
			return nil, 0, cErr
		}
		clauses = append(clauses, "`payee_contact` = {:payee_contact}")
		params["payee_contact"] = cRec.Id
	}

	if search := strings.TrimSpace(filter.Search); search != "" {
		clauses = append(clauses, "(LOWER(`reference`) LIKE {:q} ESCAPE '\\' OR LOWER(`payee_name`) LIKE {:q} ESCAPE '\\')")
		params["q"] = "%" + escapeSQLLike(strings.ToLower(search)) + "%"
	}

	total, err := countExpenseRows(txApp, clauses, params, ctx)
	if err != nil {
		return nil, 0, err
	}
	if filter.Offset >= int(total) {
		return []ExpenseResult{}, total, nil
	}

	var rows []struct {
		ID string `db:"id"`
	}
	query := fmt.Sprintf(
		"SELECT `id` FROM `%s` WHERE %s ORDER BY `expense_date` DESC, CAST(`public_id` AS INTEGER) DESC LIMIT %d OFFSET %d",
		CollectionExpenses,
		strings.Join(clauses, " AND "),
		limit,
		filter.Offset,
	)
	q := txApp.DB().NewQuery(query).Bind(params)
	if ctx != nil {
		q = q.WithContext(ctx)
	}
	if err := q.All(&rows); err != nil {
		return nil, 0, fmt.Errorf("list expenses: %w", err)
	}

	out := make([]ExpenseResult, 0, len(rows))
	for _, r := range rows {
		rec, findErr := txApp.FindRecordById(CollectionExpenses, r.ID)
		if findErr != nil {
			if errors.Is(findErr, sql.ErrNoRows) {
				continue
			}
			return nil, 0, fmt.Errorf("load listed expense %s: %w", r.ID, findErr)
		}
		res, buildErr := buildExpenseResultInTx(txApp, company, rec)
		if buildErr != nil {
			return nil, 0, buildErr
		}
		out = append(out, res)
	}
	return out, total, nil
}

// SaveExpense creates (input.ID == 0) or updates (input.ID > 0) a draft
// pay-now expense and its expense_lines inside a single Purchasing-authorized
// transaction. It does not post to the GL; call PostExpense to post.
func (s *Service) SaveExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input ExpenseInput,
) (ExpenseResult, error) {
	return s.saveExpense(ctx, actor, companyID, input, expenseWriteAuthOptions)
}

func (s *Service) saveExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input ExpenseInput,
	authOptions access.CompanyAuthOptions,
) (ExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExpenseResult{}, access.ErrInvalidActor
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return ExpenseResult{}, fmt.Errorf("%w: invalid expense id", ErrInvalidDocument)
	}

	var out ExpenseResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = ExpenseResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}

		idemKey, reqHash, replayed, found, err := checkV1Idempotency[ExpenseResult](
			txApp,
			tenant,
			opExpenseSave,
			input.IdempotencyKey,
			canonicalExpenseSavePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		var existing *core.Record
		if input.ID > 0 {
			existing, err = findActiveExpenseByPublicID(txApp, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
		}
		var finishLease func(core.App) error
		if existing != nil {
			finishLease, err = beginExpenseStaffLease(txApp, input.StaffLease, existing.Id)
			if err != nil {
				return err
			}
		}

		if strings.TrimSpace(input.NewPayeeName) != "" {
			var payeeID int64
			if input.PayeeContactID != nil {
				payeeID = *input.PayeeContactID
			}
			created, err := createDocumentPayeeInTx(txApp, tenant, actor, input.NewPayeeName, payeeID)
			if err != nil {
				return err
			}
			contactID := created.GetInt64("public_id")
			input.PayeeContactID = &contactID
			input.PayeeName = created.GetString("display_name")
			if strings.TrimSpace(input.Memo) == "" {
				input.Memo = created.GetString("account_no")
			}
		}

		if err := validateExpenseInputStandalone(input); err != nil {
			return err
		}

		saveIn := expenseSaveInput{
			PaymentAccountID: input.PaymentAccountID,
			PaymentMethodID:  input.PaymentMethodID,
			Reference:        input.Reference,
			ExpenseDate:      input.ExpenseDate,
			PayeeContactID:   input.PayeeContactID,
			PayeeName:        input.PayeeName,
			Memo:             input.Memo,
			CurrencyCode:     input.CurrencyCode,
			FXRate:           input.FXRate,
			Lines:            make([]expenseLineSaveInput, 0, len(input.Lines)),
		}
		for _, ln := range input.Lines {
			saveIn.Lines = append(saveIn.Lines, expenseLineSaveInput{
				AccountID:                 ln.AccountID,
				Description:               ln.Description,
				AmountCents:               ln.AmountCents,
				TaxCodeID:                 ln.TaxCodeID,
				TaxOverrideCents:          ln.TaxOverrideCents,
				SecondaryTaxCodeID:        ln.SecondaryTaxCodeID,
				SecondaryTaxOverrideCents: ln.SecondaryTaxOverrideCents,
				AmountIncludesTax:         ln.AmountIncludesTax,
				ClassID:                   ln.ClassID,
				LocationID:                ln.LocationID,
				FundID:                    ln.FundID,
			})
		}

		expRec, lineRecs, err := saveExpenseInTx(txApp, tenant, saveIn, existing)
		if err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		res, err := buildExpenseResultInTx(txApp, tenant.Company, expRec)
		if err != nil {
			return err
		}

		action := auditActionExpenseCreated
		if existing != nil {
			action = auditActionExpenseUpdated
		}
		auditPayload := map[string]any{
			"public_id":          res.ID,
			"reference":          res.Reference,
			"expense_date":       res.ExpenseDate,
			"payee_name":         res.PayeeName,
			"amount_cents":       int64(res.AmountCents),
			"currency_code":      res.CurrencyCode,
			"payment_account_id": res.PaymentAccountID,
			"line_count":         len(lineRecs),
			"status":             res.Status,
		}
		if res.FXRate != "" {
			auditPayload["fx_rate"] = res.FXRate
		}
		if res.PaymentMethodID != nil {
			auditPayload["payment_method_id"] = *res.PaymentMethodID
		}
		if res.PayeeContactID != nil {
			auditPayload["payee_contact_id"] = *res.PayeeContactID
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, action, auditResourceExpense, expRec.Id, auditPayload); err != nil {
			return err
		}
		if err := finishExpenseStaffLease(txApp, finishLease); err != nil {
			return err
		}

		if idemKey != "" {
			stored := res
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opExpenseSave, idemKey, reqHash, stored); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return ExpenseResult{}, err
	}
	return out, nil
}

// PostExpense posts an existing draft pay-now expense to the general ledger
// inside a single Purchasing-authorized transaction, reusing postExpenseInTx
// with period lock/warning guards, filed tax period lock guards, stored FX
// rate locking and rounding-plug conversion for foreign payment accounts,
// audit, outbox, and idempotency.
func (s *Service) PostExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input PostExpenseInput,
) (ExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExpenseResult{}, access.ErrInvalidActor
	}

	var out ExpenseResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = ExpenseResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseWriteAuthOptions)
		if err != nil {
			return err
		}

		idemKey, reqHash, replayed, found, err := checkV1Idempotency[ExpenseResult](
			txApp,
			tenant,
			opExpensePost,
			input.IdempotencyKey,
			canonicalPostExpensePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		expRec, err := findActiveExpenseByPublicID(txApp, tenant.Company.Id, input.ExpenseID)
		if err != nil {
			return err
		}
		finishLease, err := beginExpenseStaffLease(txApp, input.StaffLease, expRec.Id)
		if err != nil {
			return err
		}
		if strings.TrimSpace(expRec.GetString("journal_entry")) != "" || expRec.GetString("status") != ExpenseStatusDraft {
			return fmt.Errorf("%w: expense %d is already %s", ErrDocumentConflict, input.ExpenseID, expRec.GetString("status"))
		}

		expDate, err := ParseDateOnly(strings.TrimSpace(expRec.GetString("expense_date")))
		if err != nil {
			return fmt.Errorf("%w: invalid expense_date", ErrInvalidDocument)
		}
		warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{expDate}, input.ConfirmWarnings)
		if err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		if _, err := postExpenseInTx(ctx, txApp, tenant, expRec, expensePostOptions{
			nowUTC:             nowUTC,
			warnCheck:          warnCheck,
			writeJournalOutbox: true,
		}); err != nil {
			return err
		}

		res, err := buildExpenseResultInTx(txApp, tenant.Company, expRec)
		if err != nil {
			return err
		}
		if err := finishExpenseStaffLease(txApp, finishLease); err != nil {
			return err
		}

		if idemKey != "" {
			stored := res
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opExpensePost, idemKey, reqHash, stored); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return ExpenseResult{}, err
	}
	return out, nil
}

// DeleteExpense removes an unposted draft pay-now expense and its expense_lines
// inside a single Purchasing-authorized transaction. Posted and void expenses
// are refused with ErrDocumentConflict (posted expenses must be voided via
// VoidExpense).
func (s *Service) DeleteExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input DeleteExpenseInput,
) (DeleteExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return DeleteExpenseResult{}, access.ErrInvalidActor
	}

	var out DeleteExpenseResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = DeleteExpenseResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseWriteAuthOptions)
		if err != nil {
			return err
		}

		idemKey, reqHash, replayed, found, err := checkV1Idempotency[DeleteExpenseResult](
			txApp,
			tenant,
			opExpenseDelete,
			input.IdempotencyKey,
			canonicalDeleteExpensePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		expRec, err := findActiveExpenseByPublicID(txApp, tenant.Company.Id, input.ExpenseID)
		if err != nil {
			return err
		}
		finishLease, err := beginExpenseStaffLease(txApp, input.StaffLease, expRec.Id)
		if err != nil {
			return err
		}
		if expRec.GetString("status") != ExpenseStatusDraft || strings.TrimSpace(expRec.GetString("journal_entry")) != "" {
			return fmt.Errorf("%w: only draft expenses can be deleted; void posted expenses instead", ErrDocumentConflict)
		}

		expPubID, err := int64FromRecord(expRec, "public_id")
		if err != nil {
			return err
		}

		if err := deleteOwnedLines(txApp, CollectionExpenseLines, "expense", tenant.Company.Id, expRec.Id); err != nil {
			return fmt.Errorf("delete draft expense lines: %w", err)
		}

		nowUTC := time.Now().UTC()
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionExpenseDeleted, auditResourceExpense, expRec.Id, map[string]any{
			"public_id":    expPubID,
			"reference":    expRec.GetString("reference"),
			"expense_date": expRec.GetString("expense_date"),
			"payee_name":   expRec.GetString("payee_name"),
			"amount_cents": int64(expRec.GetFloat("amount_cents")),
			"status":       ExpenseStatusDraft,
		}); err != nil {
			return err
		}
		// Finish while the row still exists. Touch and AfterHolderCall both
		// require the record before the draft is removed.
		if err := finishExpenseStaffLease(txApp, finishLease); err != nil {
			return err
		}

		if err := txApp.Delete(expRec); err != nil {
			return fmt.Errorf("delete draft expense %d: %w", expPubID, err)
		}

		res := DeleteExpenseResult{
			ID:      expPubID,
			Deleted: true,
		}
		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opExpenseDelete, idemKey, reqHash, res); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return DeleteExpenseResult{}, err
	}
	return out, nil
}

// VoidExpense voids a posted pay-now expense by posting an exact reversing
// journal entry inside a single Purchasing-authorized transaction, enforcing
// bank reconciliation/clearing locks, period lock/warning guards, filed tax
// period guards, audit, outbox, and idempotency.
func (s *Service) VoidExpense(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input VoidExpenseInput,
) (ExpenseResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ExpenseResult{}, access.ErrInvalidActor
	}

	var out ExpenseResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = ExpenseResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, expenseWriteAuthOptions)
		if err != nil {
			return err
		}

		idemKey, reqHash, replayed, found, err := checkV1Idempotency[ExpenseResult](
			txApp,
			tenant,
			opExpenseVoid,
			input.IdempotencyKey,
			canonicalVoidExpensePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		expRec, err := findActiveExpenseByPublicID(txApp, tenant.Company.Id, input.ExpenseID)
		if err != nil {
			return err
		}
		finishLease, err := beginExpenseStaffLease(txApp, input.StaffLease, expRec.Id)
		if err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		if _, err := voidExpenseInTx(txApp, tenant, expRec, expenseVoidOptions{
			voidDate:        input.VoidDate,
			memo:            input.Memo,
			confirmWarnings: input.ConfirmWarnings,
			nowUTC:          nowUTC,
		}); err != nil {
			return err
		}

		res, err := buildExpenseResultInTx(txApp, tenant.Company, expRec)
		if err != nil {
			return err
		}
		if err := finishExpenseStaffLease(txApp, finishLease); err != nil {
			return err
		}

		if idemKey != "" {
			stored := res
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opExpenseVoid, idemKey, reqHash, stored); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return ExpenseResult{}, err
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Validation, lookup, projection, and canonical idempotency helpers
// ---------------------------------------------------------------------------

func beginExpenseStaffLease(txApp core.App, hook *ExpenseStaffLease, recordID string) (func(core.App) error, error) {
	if hook == nil || hook.Begin == nil {
		return nil, nil
	}
	return hook.Begin(txApp, recordID)
}

func finishExpenseStaffLease(txApp core.App, finish func(core.App) error) error {
	if finish == nil {
		return nil
	}
	return finish(txApp)
}

func validateExpenseInputStandalone(input ExpenseInput) error {
	// Explicit Laravel feature limits fail closed before any persistence.
	if len(input.AttachmentIDs) > 0 {
		return &ExpenseUnsupportedFeatureError{
			Feature: ExpenseFeatureAttachments,
			Reason:  "expense attachments are not yet supported",
		}
	}

	if utf8.RuneCountInString(strings.TrimSpace(input.PayeeName)) > expenseMaxPayeeNameRunes {
		return fmt.Errorf("%w: payee_name exceeds %d characters", ErrInvalidDocument, expenseMaxPayeeNameRunes)
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.Reference)) > expenseMaxReferenceRunes {
		return fmt.Errorf("%w: reference exceeds %d characters", ErrInvalidDocument, expenseMaxReferenceRunes)
	}
	return nil
}

func findActiveExpenseByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID < 1 || publicID > MaxSafeCents {
		return nil, ErrExpenseNotFound
	}
	rec, err := findCompanyRecordByPublicID(app, CollectionExpenses, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, ErrExpenseNotFound
		}
		return nil, err
	}
	if isRecordSoftDeleted(rec) {
		return nil, ErrExpenseNotFound
	}
	return rec, nil
}

func buildExpenseResultInTx(app core.App, company *core.Record, rec *core.Record) (ExpenseResult, error) {
	companyID := company.Id
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return ExpenseResult{}, err
	}
	amountCents, err := CentsFromRecord(rec.GetFloat("amount_cents"))
	if err != nil {
		return ExpenseResult{}, err
	}

	payAccRecID := strings.TrimSpace(rec.GetString("payment_account"))
	var (
		payAccPubID int64
		payCurrency string
	)
	if payAccRecID != "" {
		payAcc, findErr := app.FindRecordById(CollectionAccounts, payAccRecID)
		if findErr == nil && payAcc != nil && payAcc.GetString("company") == companyID {
			payAccPubID, _ = int64FromRecord(payAcc, "public_id")
			payCurrency = strings.ToUpper(strings.TrimSpace(payAcc.GetString("currency_code")))
		}
	}

	var payMethodPubID *int64
	if pmID := strings.TrimSpace(rec.GetString("payment_method")); pmID != "" {
		if id := lookupRecordPublicID(app, access.CollectionPaymentMethods, pmID); id > 0 {
			v := id
			payMethodPubID = &v
		}
	}

	var payeeContactPubID *int64
	if cID := strings.TrimSpace(rec.GetString("payee_contact")); cID != "" {
		if id := lookupRecordPublicID(app, CollectionContacts, cID); id > 0 {
			v := id
			payeeContactPubID = &v
		}
	}

	var (
		jePubID    *int64
		jeNo       string
		revJEPubID *int64
		revJENo    string
	)
	if jeID := strings.TrimSpace(rec.GetString("journal_entry")); jeID != "" {
		jeRec, findErr := app.FindRecordById(CollectionJournalEntries, jeID)
		if findErr == nil && jeRec != nil && jeRec.GetString("company") == companyID {
			if id, idErr := int64FromRecord(jeRec, "public_id"); idErr == nil && id > 0 {
				v := id
				jePubID = &v
			}
			jeNo = jeRec.GetString("entry_no")
			if revID := strings.TrimSpace(jeRec.GetString("reversed_by_entry")); revID != "" {
				revRec, revErr := app.FindRecordById(CollectionJournalEntries, revID)
				if revErr == nil && revRec != nil && revRec.GetString("company") == companyID {
					if id, idErr := int64FromRecord(revRec, "public_id"); idErr == nil && id > 0 {
						v := id
						revJEPubID = &v
					}
					revJENo = revRec.GetString("entry_no")
				}
			}
		}
	}

	lineRecs, err := app.FindRecordsByFilter(
		CollectionExpenseLines,
		"company = {:company} && expense = {:expense}",
		"line_order,public_id",
		v1BankingMaxLines,
		0,
		dbx.Params{"company": companyID, "expense": rec.Id},
	)
	if err != nil {
		return ExpenseResult{}, fmt.Errorf("load expense %d lines: %w", pubID, err)
	}

	var (
		subtotalCents Cents
		taxTotal      Cents
		secTaxTotal   Cents
	)
	lines := make([]ExpenseLineResult, 0, len(lineRecs))
	for _, lr := range lineRecs {
		lPubID, err := int64FromRecord(lr, "public_id")
		if err != nil {
			return ExpenseResult{}, err
		}
		lAmt, err := CentsFromRecord(lr.GetFloat("amount_cents"))
		if err != nil {
			return ExpenseResult{}, err
		}
		lTax, err := CentsFromRecord(lr.GetFloat("tax_cents"))
		if err != nil {
			return ExpenseResult{}, err
		}
		lSecTax, err := CentsFromRecord(lr.GetFloat("secondary_tax_cents"))
		if err != nil {
			return ExpenseResult{}, err
		}

		subtotalCents, err = subtotalCents.Add(lAmt)
		if err != nil {
			return ExpenseResult{}, err
		}
		taxTotal, err = taxTotal.Add(lTax)
		if err != nil {
			return ExpenseResult{}, err
		}
		secTaxTotal, err = secTaxTotal.Add(lSecTax)
		if err != nil {
			return ExpenseResult{}, err
		}
		lineTotal, err := lAmt.Add(lTax)
		if err != nil {
			return ExpenseResult{}, err
		}
		lineTotal, err = lineTotal.Add(lSecTax)
		if err != nil {
			return ExpenseResult{}, err
		}

		var tcPubID *int64
		if tcID := strings.TrimSpace(lr.GetString("tax_code")); tcID != "" {
			if id := lookupRecordPublicID(app, CollectionTaxCodes, tcID); id > 0 {
				v := id
				tcPubID = &v
			}
		}
		var stcPubID *int64
		if stcID := strings.TrimSpace(lr.GetString("secondary_tax_code")); stcID != "" {
			if id := lookupRecordPublicID(app, CollectionTaxCodes, stcID); id > 0 {
				v := id
				stcPubID = &v
			}
		}

		var taxOvr *Cents
		if lr.GetBool("has_tax_override") {
			v, ovrErr := CentsFromRecord(lr.GetFloat("tax_override_cents"))
			if ovrErr != nil {
				return ExpenseResult{}, ovrErr
			}
			taxOvr = &v
		}
		var secTaxOvr *Cents
		if lr.GetBool("has_secondary_tax_override") {
			v, ovrErr := CentsFromRecord(lr.GetFloat("secondary_tax_override_cents"))
			if ovrErr != nil {
				return ExpenseResult{}, ovrErr
			}
			secTaxOvr = &v
		}

		lines = append(lines, ExpenseLineResult{
			ID:                        lPubID,
			AccountID:                 lookupRecordPublicID(app, CollectionAccounts, lr.GetString("account")),
			Description:               lr.GetString("description"),
			AmountCents:               lAmt,
			TaxCodeID:                 tcPubID,
			TaxCents:                  lTax,
			TaxOverrideCents:          taxOvr,
			SecondaryTaxCodeID:        stcPubID,
			SecondaryTaxCents:         lSecTax,
			SecondaryTaxOverrideCents: secTaxOvr,
			LineTotalCents:            lineTotal,
			ClassID:                   lookupRecordPublicID(app, CollectionClassifications, lr.GetString("class")),
			LocationID:                lookupRecordPublicID(app, CollectionLocations, lr.GetString("location")),
			FundID:                    lookupRecordPublicID(app, CollectionFunds, lr.GetString("fund")),
			LineOrder:                 lr.GetInt("line_order"),
		})
	}

	currency := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
	if currency == "" {
		currency = payCurrency
	}
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	}
	if currency == "" {
		currency = "USD"
	}

	fxRate := strings.TrimSpace(rec.GetString("fx_rate"))
	var homeAmountCents *Cents
	if rec.GetBool("has_home_amount_cents") {
		v, homeErr := CentsFromRecord(rec.GetFloat("home_amount_cents"))
		if homeErr != nil {
			return ExpenseResult{}, homeErr
		}
		homeAmountCents = &v
	}

	return ExpenseResult{
		ID:                     pubID,
		RecordID:               rec.Id,
		PaymentAccountID:       payAccPubID,
		PaymentMethodID:        payMethodPubID,
		Reference:              rec.GetString("reference"),
		ExpenseDate:            rec.GetString("expense_date"),
		PayeeContactID:         payeeContactPubID,
		PayeeName:              rec.GetString("payee_name"),
		Memo:                   rec.GetString("memo"),
		SubtotalCents:          subtotalCents,
		TaxCents:               taxTotal,
		SecondaryTaxCents:      secTaxTotal,
		AmountCents:            amountCents,
		CurrencyCode:           currency,
		FXRate:                 fxRate,
		HomeAmountCents:        homeAmountCents,
		Status:                 rec.GetString("status"),
		PostedAt:               rec.GetString("posted_at"),
		PostedByUser:           rec.GetString("posted_by_user"),
		VoidedAt:               rec.GetString("voided_at"),
		VoidedByUser:           rec.GetString("voided_by_user"),
		JournalEntryID:         jePubID,
		JournalEntryNo:         jeNo,
		ReversalJournalEntryID: revJEPubID,
		ReversalJournalEntryNo: revJENo,
		Lines:                  lines,
		Updated:                rec.GetString("updated"),
	}, nil
}

func escapeSQLLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func canonicalExpenseSavePayload(in ExpenseInput) map[string]any {
	lines := make([]map[string]any, len(in.Lines))
	for i, ln := range in.Lines {
		lines[i] = map[string]any{
			"account_id":                   ln.AccountID,
			"description":                  strings.TrimSpace(ln.Description),
			"amount_cents":                 ln.AmountCents,
			"tax_code_id":                  ln.TaxCodeID,
			"tax_override_cents":           ln.TaxOverrideCents,
			"secondary_tax_code_id":        ln.SecondaryTaxCodeID,
			"secondary_tax_override_cents": ln.SecondaryTaxOverrideCents,
			"amount_includes_tax":          ln.AmountIncludesTax,
			"class_id":                     ln.ClassID,
			"location_id":                  ln.LocationID,
			"fund_id":                      ln.FundID,
		}
	}
	attachments := in.AttachmentIDs
	if attachments == nil {
		attachments = []int64{}
	}
	payload := map[string]any{
		"id":                 in.ID,
		"payment_account_id": in.PaymentAccountID,
		"payment_method_id":  in.PaymentMethodID,
		"reference":          strings.TrimSpace(in.Reference),
		"expense_date":       strings.TrimSpace(in.ExpenseDate),
		"payee_contact_id":   in.PayeeContactID,
		"payee_name":         strings.TrimSpace(in.PayeeName),
		"memo":               strings.TrimSpace(in.Memo),
		"currency_code":      strings.ToUpper(strings.TrimSpace(in.CurrencyCode)),
		"fx_rate":            strings.TrimSpace(in.FXRate),
		"attachment_ids":     attachments,
		"lines":              lines,
	}
	if in.NewPayeeName != "" {
		payload["new_payee_name"] = in.NewPayeeName
	}
	return payload
}

func canonicalPostExpensePayload(in PostExpenseInput) map[string]any {
	return map[string]any{
		"expense_id":       in.ExpenseID,
		"confirm_warnings": in.ConfirmWarnings,
	}
}

func canonicalDeleteExpensePayload(in DeleteExpenseInput) map[string]any {
	return map[string]any{
		"expense_id": in.ExpenseID,
	}
}

func canonicalVoidExpensePayload(in VoidExpenseInput) map[string]any {
	return map[string]any{
		"expense_id":       in.ExpenseID,
		"void_date":        strings.TrimSpace(in.VoidDate),
		"memo":             strings.TrimSpace(in.Memo),
		"confirm_warnings": in.ConfirmWarnings,
	}
}
