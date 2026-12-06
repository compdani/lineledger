package ledger

import (
	"errors"

	"github.com/compdani/lineledger/internal/auth"
)

// Collection names for the Phase 2 posting kernel and supporting operational stores.
const (
	CollectionAccounts       = "accounts"
	CollectionJournalEntries = "journal_entries"
	CollectionJournalLines   = "journal_lines"
	CollectionSequences      = "ll_sequences"
	CollectionCommandResults = "ll_command_results"
	CollectionOutbox         = "ll_outbox"
	CollectionAuditRows      = auth.CollectionAuditRows
)

// Action identifies a manual journal lifecycle command executed by Service.Execute.
//
// Phase 2 deliberately scopes this service to manual home-currency journal entries
// (create-draft, update, post, void, reverse). Foreign-currency entry workflows
// and dependent source-document posters (invoices, bills, cheques, deposits,
// reconciliations, payroll, tax) arrive in Phase 3.
type Action string

const (
	ActionCreateDraft Action = "create-draft"
	ActionUpdate      Action = "update"
	ActionPost        Action = "post"
	ActionVoid        Action = "void"
	ActionReverse     Action = "reverse"
)

// IsValid reports whether a is a supported manual journal command action.
func (a Action) IsValid() bool {
	switch a {
	case ActionCreateDraft, ActionUpdate, ActionPost, ActionVoid, ActionReverse:
		return true
	default:
		return false
	}
}

func (a Action) operationName() string {
	return "journal." + string(a)
}

// Command is the transport-agnostic input DTO shared across UI, REST API v1,
// jobs, and MCP callers for manual journal entry lifecycle mutations.
type Command struct {
	Action          Action      `json:"action"`
	EntryID         int64       `json:"entry_id"`
	Revision        int64       `json:"revision"`
	IdempotencyKey  string      `json:"idempotency_key"`
	Date            string      `json:"date"`
	Memo            string      `json:"memo"`
	EntryNo         string      `json:"entry_no"`
	Lines           []LineInput `json:"lines"`
	ConfirmWarnings bool        `json:"confirm_warnings"`
}

// LineInput describes one manual home-currency journal line in a Command.
// Each line must carry a strictly positive amount on exactly one side
// (debit or credit) within [1, MaxSafeCents].
type LineInput struct {
	AccountID          int64  `json:"account_id"`
	DebitCents         Cents  `json:"debit_cents"`
	CreditCents        Cents  `json:"credit_cents"`
	Memo               string `json:"memo"`
	ContactID          int64  `json:"contact_id,omitempty"`
	NewContactName     string `json:"new_contact_name,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	CurrencyCode       string `json:"currency_code,omitempty"`
	FXRate             string `json:"fx_rate,omitempty"`
	ForeignDebitCents  Cents  `json:"foreign_debit_cents,omitempty"`
	ForeignCreditCents Cents  `json:"foreign_credit_cents,omitempty"`
}

// Result summarizes the committed outcome of a manual journal Command.
//
// For ActionVoid, EntryID/EntryNo/Revision describe the voided original entry
// (with Posted=true) and ReversalID carries the public ID of the newly posted
// reversing entry.
//
// For ActionReverse, EntryID/EntryNo/Revision/Posted(=false) describe the newly
// created draft reversing entry (leaving the original posted and untouched until
// the draft reversal is posted), and ReversalID also carries that draft
// reversal's public ID.
type Result struct {
	EntryID    int64  `json:"entry_id"`
	EntryNo    string `json:"entry_no"`
	Revision   int64  `json:"revision"`
	Posted     bool   `json:"posted"`
	ReversalID int64  `json:"reversal_id"`
	Replayed   bool   `json:"replayed"`
}

// Sentinel errors returned by the transactional posting service. Callers may
// inspect errors with errors.Is; authorization errors from internal/access are
// returned directly without remapping.
var (
	ErrInvalidCommand      = errors.New("invalid ledger command")
	ErrJournalNotFound     = errors.New("journal entry not found")
	ErrJournalConflict     = errors.New("journal entry conflict")
	ErrUnbalanced          = errors.New("journal entry is not balanced")
	ErrPeriodLocked        = errors.New("accounting period is locked")
	ErrWarningConfirmation = errors.New("period warning confirmation required")
)
