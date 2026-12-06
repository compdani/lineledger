package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const CollectionTaxReturnPayments = "tax_return_payments"

type TaxPaymentInput struct {
	TaxReturnID       int64  `json:"tax_return_id"`
	PaymentNo         string `json:"payment_no"`
	PaymentDate       string `json:"payment_date"`
	Direction         string `json:"direction"`
	BankAccountID     int64  `json:"bank_account_id"`
	PaymentMethodID   *int64 `json:"payment_method_id"`
	Reference         string `json:"reference"`
	Notes             string `json:"notes"`
	Net               Cents  `json:"net_amount_cents"`
	Interest          Cents  `json:"interest_cents"`
	InterestAccount   *int64 `json:"interest_account_id"`
	Penalty           Cents  `json:"penalty_cents"`
	PenaltyAccount    *int64 `json:"penalty_account_id"`
	Commission        Cents  `json:"commission_cents"`
	CommissionAccount *int64 `json:"commission_account_id"`
}

type TaxPayment struct {
	ID                int64   `json:"id"`
	TaxReturnID       int64   `json:"tax_return_id"`
	PaymentNo         string  `json:"payment_no"`
	PaymentDate       string  `json:"payment_date"`
	Direction         string  `json:"direction"`
	Status            string  `json:"status"`
	BankAccountID     int64   `json:"bank_account_id"`
	PaymentMethodID   *int64  `json:"payment_method_id"`
	Reference         *string `json:"reference"`
	Notes             *string `json:"notes"`
	Net               Cents   `json:"net_amount_cents"`
	Interest          Cents   `json:"interest_cents"`
	InterestAccount   *int64  `json:"interest_account_id"`
	Penalty           Cents   `json:"penalty_cents"`
	PenaltyAccount    *int64  `json:"penalty_account_id"`
	Commission        Cents   `json:"commission_cents"`
	CommissionAccount *int64  `json:"commission_account_id"`
	Total             Cents   `json:"total_cents"`
	PostedAt          *string `json:"posted_at"`
	VoidedAt          *string `json:"voided_at"`
	JournalEntryID    *int64  `json:"journal_entry_id"`
}

func (s *Service) SaveTaxPayment(ctx context.Context, actor *access.Principal, company string, id int64, input TaxPaymentInput, post bool) (TaxPayment, error) {
	return s.mutateTaxPayment(ctx, actor, company, id, "save", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) (bool, error) {
		if record.GetString("status") != "draft" {
			return false, fmt.Errorf("%w: only a draft tax payment can be changed", ErrDocumentConflict)
		}
		if err := saveTaxPaymentFields(tx, tenant, record, input); err != nil {
			return false, err
		}
		if post {
			if err := saveObservedDraft(tx, tenant, record, "tax_return_payment"); err != nil {
				return false, err
			}
			return false, postTaxPayment(tx, tenant, record)
		}
		return false, nil
	})
}

func (s *Service) PostTaxPayment(ctx context.Context, actor *access.Principal, company string, id int64) (TaxPayment, error) {
	return s.mutateTaxPayment(ctx, actor, company, id, "post", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) (bool, error) {
		return false, postTaxPayment(tx, tenant, record)
	})
}

func (s *Service) DeleteTaxPayment(ctx context.Context, actor *access.Principal, company string, id int64) (TaxPayment, error) {
	return s.mutateTaxPayment(ctx, actor, company, id, "delete", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) (bool, error) {
		switch record.GetString("status") {
		case "draft":
			return true, tx.Delete(record)
		case "posted":
			if err := enforceCompanyLockDate(tenant.Company, DateOnly(record.GetString("payment_date"))); err != nil {
				return false, err
			}
			now := time.Now().UTC()
			if _, err := voidSubledgerJournalInTx(tx, tenant, record.GetString("journal_entry"), "Void tax payment "+record.GetString("payment_no"), now); err != nil {
				return false, err
			}
			record.Set("status", "voided")
			stampDocumentVoid(record, tenant, now)
			return false, nil
		default:
			return false, fmt.Errorf("%w: tax payment is already voided", ErrDocumentConflict)
		}
	})
}

func (s *Service) mutateTaxPayment(ctx context.Context, actor *access.Principal, company string, id int64, action string, mutate func(core.App, *access.AuthorizedTenant, *core.Record) (bool, error)) (TaxPayment, error) {
	var result TaxPayment
	err := s.runTaxTx(ctx, "tax return payment "+action, func(tx core.App) error {
		opts := taxFilingAuth
		opts.RequiredScopes = []string{"tax-return-payments:write"}
		if actor != nil && actor.Kind == access.ActorAPIKey {
			opts.AllSections = nil
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, company, opts)
		if err != nil {
			return err
		}
		var record *core.Record
		if id == 0 && action == "save" {
			col, err := tx.FindCollectionByNameOrId(CollectionTaxReturnPayments)
			if err != nil {
				return err
			}
			record = core.NewRecord(col)
			number, err := NextSequence(tx, CollectionTaxReturnPayments+".public_id")
			if err != nil {
				return err
			}
			record.Set("public_id", number)
			record.Set("company", company)
			record.Set("status", "draft")
		} else {
			record, err = findCompanyRecordByPublicID(tx, CollectionTaxReturnPayments, company, id)
			if err != nil {
				return err
			}
		}
		before, created := record.Fresh(), record.IsNew()
		deleted, err := mutate(tx, tenant, record)
		if err != nil {
			return err
		}
		if !deleted {
			if err := tx.Save(record); err != nil {
				if isUniqueConstraintError(err) {
					return fmt.Errorf("%w: tax payment number already exists", ErrInvalidDocument)
				}
				return err
			}
			result = ReadTaxPayment(tx, record)
		}
		if deleted {
			return WriteObservedDeletion(tx, tenant, before, "tax_return_payment")
		}
		if action == "save" && record.GetString("status") == "draft" {
			return writeObservedSave(tx, tenant, record, before, "tax_return_payment", created)
		}
		event := "tax_return_payment.posted"
		if record.GetString("status") == "voided" {
			event = "tax_return_payment.voided"
		}
		return writeDocumentAuditRow(tx, tenant, time.Now().UTC(), event, "tax_return_payment",
			record.Id, map[string]any{
				"payment_no": record.GetString("payment_no"), "status": record.GetString("status"),
				"total_cents": record.GetInt64("total_cents"), "journal_entry_id": result.JournalEntryID,
			})
	})
	return result, err
}

func saveTaxPaymentFields(tx core.App, tenant *access.AuthorizedTenant, record *core.Record, input TaxPaymentInput) error {
	company := tenant.Company.Id
	date, err := ParseDateOnly(strings.TrimSpace(input.PaymentDate))
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(input.Reference) > 120 || utf8.RuneCountInString(input.Notes) > 2000 {
		return fmt.Errorf("%w: tax payment reference or notes is too long", ErrInvalidDocument)
	}
	if input.Direction != "outgoing" && input.Direction != "incoming" {
		return fmt.Errorf("%w: select a tax payment direction", ErrInvalidDocument)
	}
	if input.Direction == "incoming" && (input.Penalty != 0 || input.Commission != 0) {
		return fmt.Errorf("%w: penalty and commission are only valid on outgoing payments", ErrInvalidDocument)
	}
	if input.TaxReturnID == 0 && !record.IsNew() {
		input.TaxReturnID = lookupRecordPublicID(tx, CollectionTaxReturns, record.GetString("tax_return"))
	}
	parent, err := findCompanyRecordByPublicID(tx, CollectionTaxReturns, company, input.TaxReturnID)
	if err != nil || parent.GetString("status") != taxReturnFiled {
		return fmt.Errorf("%w: select a filed tax return", ErrInvalidDocument)
	}
	if !record.IsNew() && parent.Id != record.GetString("tax_return") {
		return fmt.Errorf("%w: the linked tax return cannot be changed", ErrInvalidDocument)
	}
	bank, err := taxPaymentAccount(tx, tenant.Company, input.BankAccountID, "bank account")
	if err != nil || bank.GetString("subtype") != "bank" {
		return fmt.Errorf("%w: select a home-currency bank account", ErrInvalidDocument)
	}
	record.Set("tax_return", parent.Id)
	record.Set("bank_account", bank.Id)
	record.Set("payment_date", string(date))
	record.Set("direction", input.Direction)
	record.Set("reference", strings.TrimSpace(input.Reference))
	record.Set("notes", strings.TrimSpace(input.Notes))
	if record.IsNew() {
		number := strings.TrimSpace(input.PaymentNo)
		if utf8.RuneCountInString(number) > maxEntryNoRunes {
			return fmt.Errorf("%w: tax payment number is too long", ErrInvalidDocument)
		}
		if number == "" {
			n, err := NextSequence(tx, "company:"+company+":tax_return_payment_no")
			if err != nil {
				return err
			}
			number = fmt.Sprintf("TRP-%06d", n)
		}
		record.Set("payment_no", number)
	}
	var method int64
	if input.PaymentMethodID != nil {
		method = *input.PaymentMethodID
	}
	record.Set("payment_method", "")
	if err := assignPaymentMethod(tx, company, record, method); err != nil {
		return err
	}
	var total Cents
	for _, part := range []struct {
		field   string
		amount  Cents
		account *int64
	}{
		{"net_amount", input.Net, nil}, {"penalty", input.Penalty, input.PenaltyAccount},
		{"interest", input.Interest, input.InterestAccount}, {"commission", input.Commission, input.CommissionAccount},
	} {
		if part.amount < 0 || part.amount > 999999999999 {
			return fmt.Errorf("%w: %s amount is out of range", ErrInvalidDocument, part.field)
		}
		total, err = total.Add(part.amount)
		if err != nil {
			return err
		}
		record.Set(part.field+"_cents", int64(part.amount))
		if part.field == "net_amount" {
			continue
		}
		record.Set(part.field+"_account", "")
		if part.amount > 0 {
			if part.account == nil {
				return fmt.Errorf("%w: the %s account is required when its amount is set", ErrInvalidDocument, part.field)
			}
			account, err := taxPaymentAccount(tx, tenant.Company, *part.account, part.field+" account")
			if err != nil {
				return err
			}
			record.Set(part.field+"_account", account.Id)
		}
	}
	record.Set("total_cents", int64(total))
	return nil
}

func taxPaymentAccount(tx core.App, company *core.Record, publicID int64, field string) (*core.Record, error) {
	account, err := findCompanyAccount(tx, company.Id, publicID)
	if err != nil || account == nil || accountDeleted(account) || !account.GetBool("is_active") ||
		!isCompanyHomeCurrency(company, account.GetString("currency_code")) {
		return nil, fmt.Errorf("%w: select a valid %s", ErrInvalidDocument, field)
	}
	switch account.GetString("subtype") {
	case "accounts_receivable", "accounts_payable":
		return nil, fmt.Errorf("%w: a tax payment cannot use an AR/AP control account", ErrInvalidDocument)
	}
	return account, nil
}

func postTaxPayment(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) error {
	if record.GetString("status") != "draft" {
		return fmt.Errorf("%w: only a draft tax payment can be posted", ErrDocumentConflict)
	}
	date := DateOnly(record.GetString("payment_date"))
	if err := enforceCompanyLockDate(tenant.Company, date); err != nil {
		return err
	}
	parent, err := tx.FindRecordById(CollectionTaxReturns, record.GetString("tax_return"))
	if err != nil || parent.GetString("company") != tenant.Company.Id || parent.GetString("status") != taxReturnFiled {
		return fmt.Errorf("%w: the linked tax return must be filed", ErrInvalidDocument)
	}
	agency, payable, err := filingAgency(tx, tenant.Company.Id, lookupRecordPublicID(tx, CollectionTaxAgencies, parent.GetString("tax_agency")))
	if err != nil {
		return err
	}
	bank, err := taxPaymentAccount(tx, tenant.Company, lookupRecordPublicID(tx, CollectionAccounts, record.GetString("bank_account")), "bank account")
	if err != nil || bank.GetString("subtype") != "bank" {
		return fmt.Errorf("%w: select a valid home-currency bank account", ErrInvalidDocument)
	}
	total := record.GetInt64("total_cents")
	if total <= 0 {
		return fmt.Errorf("%w: tax payment total must be positive", ErrInvalidDocument)
	}
	incoming := record.GetString("direction") == "incoming"
	memo := "Tax payment " + record.GetString("payment_no")
	lines := make([]subledgerJournalLine, 0, 5)
	for _, part := range []struct{ name, field, account string }{
		{"Tax payable", "net_amount_cents", ""}, {"Penalty", "penalty_cents", "penalty_account"},
		{"Interest", "interest_cents", "interest_account"}, {"Commission", "commission_cents", "commission_account"},
	} {
		amount := record.GetInt64(part.field)
		if amount == 0 {
			continue
		}
		if amount < 0 || incoming && (part.name == "Penalty" || part.name == "Commission") {
			return fmt.Errorf("%w: invalid tax payment component", ErrInvalidDocument)
		}
		line := subledgerJournalLine{account: payable, memo: part.name, taxAgency: agency.Id}
		if part.account != "" {
			account, err := taxPaymentAccount(tx, tenant.Company, lookupRecordPublicID(tx, CollectionAccounts, record.GetString(part.account)), part.account)
			if err != nil {
				return err
			}
			line.account, line.taxAgency = account, ""
		}
		if incoming {
			line.credit = amount
		} else {
			line.debit = amount
		}
		lines = append(lines, line)
	}
	if incoming {
		lines = append([]subledgerJournalLine{{account: bank, debit: total, memo: composeBankLineMemo("Tax refund", record.GetString("notes"))}}, lines...)
	} else {
		lines = append(lines, subledgerJournalLine{account: bank, credit: total, memo: composeBankLineMemo("Tax payment", record.GetString("notes"))})
	}
	now := time.Now().UTC()
	// The source record must exist before its source-linked posting is written.
	if record.IsNew() {
		if err := tx.Save(record); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: tax payment number already exists", ErrInvalidDocument)
			}
			return err
		}
	}
	journal, _, _, _, err := postSubledgerJournalWithSourceInTx(tx, tenant, date, memo,
		"tax_return_payment", record.Id, record.GetInt64("public_id"), true, lines, now)
	if err != nil {
		return err
	}
	if err := writeSubledgerJournalPosted(tx, tenant, now, journal); err != nil {
		return err
	}
	record.Set("journal_entry", journal.Id)
	record.Set("posted_at", now)
	if tenant.Principal.Kind == access.ActorStaff {
		record.Set("posted_by_user", tenant.Principal.ActorID)
	}
	record.Set("status", "posted")
	return nil
}

func ReadTaxPayment(tx core.App, record *core.Record) TaxPayment {
	projectID := func(table, field string) *int64 {
		id := lookupRecordPublicID(tx, table, record.GetString(field))
		if id == 0 {
			return nil
		}
		return &id
	}
	stamp := func(field string) *string {
		value := record.GetDateTime(field)
		if value.IsZero() {
			return nil
		}
		formatted := value.Time().UTC().Format(time.RFC3339)
		return &formatted
	}
	status := record.GetString("status")
	if status == "voided" {
		status = "void"
	}
	return TaxPayment{
		ID: record.GetInt64("public_id"), TaxReturnID: lookupRecordPublicID(tx, CollectionTaxReturns, record.GetString("tax_return")),
		PaymentNo: record.GetString("payment_no"), PaymentDate: record.GetString("payment_date"),
		Direction: record.GetString("direction"), Status: status,
		BankAccountID:   lookupRecordPublicID(tx, CollectionAccounts, record.GetString("bank_account")),
		PaymentMethodID: projectID("payment_methods", "payment_method"),
		Reference:       filingNullable(record.GetString("reference")), Notes: filingNullable(record.GetString("notes")),
		Net: Cents(record.GetInt64("net_amount_cents")), Total: Cents(record.GetInt64("total_cents")),
		Interest: Cents(record.GetInt64("interest_cents")), InterestAccount: projectID(CollectionAccounts, "interest_account"),
		Penalty: Cents(record.GetInt64("penalty_cents")), PenaltyAccount: projectID(CollectionAccounts, "penalty_account"),
		Commission: Cents(record.GetInt64("commission_cents")), CommissionAccount: projectID(CollectionAccounts, "commission_account"),
		PostedAt: stamp("posted_at"), VoidedAt: stamp("voided_at"), JournalEntryID: projectID(CollectionJournalEntries, "journal_entry"),
	}
}
