package apiv1

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func mapLedgerDocumentError(err error) error {
	if err == nil {
		return nil
	}
	if keyed := keyedDocumentValidation(err); keyed != nil {
		return keyed
	}
	switch {
	case errors.Is(err, ledger.ErrDocumentNotFound):
		return access.ErrCrossTenantRecord
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &clientError{422, "The accounting period for this date is locked; posting is blocked."}
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return &clientError{422, "This tax period has already been filed."}
	case errors.Is(err, ledger.ErrJournalConflict):
		return &clientError{422, "This journal entry has been reconciled and cannot be changed."}
	case errors.Is(err, ledger.ErrV1IdempotencyClash):
		return &clientError{409, "Idempotency-Key was already used with a different request payload."}
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return &validationError{map[string][]string{
			"currency": {"No exchange rate is on file for this currency and date."},
		}}
	case errors.Is(err, ledger.ErrUnsupportedForeignBillPayment), errors.Is(err, ledger.ErrInvalidExchangeRate):
		return &validationError{map[string][]string{
			"currency": {ledgerDocumentMessage(err)},
		}}
	case errors.Is(err, ledger.ErrDocumentConflict):
		return &clientError{409, ledgerDocumentMessage(err)}
	case errors.Is(err, ledger.ErrInsufficientStock):
		return &clientError{http.StatusUnprocessableEntity, "Insufficient stock to complete this transaction."}
	case errors.Is(err, ledger.ErrInvalidInventory), errors.Is(err, ledger.ErrInventoryConflict):
		return &validationError{map[string][]string{
			"lines": {ledgerDocumentMessage(err)},
		}}
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrAmountRange), errors.Is(err, ledger.ErrInvalidCommand):
		text := ledgerDocumentMessage(err)
		if strings.Contains(text, "Refund") || strings.Contains(text, "refund") || strings.Contains(text, "applied") {
			return &clientError{422, text}
		}
		return &validationError{map[string][]string{
			"document": {text},
		}}
	case errors.Is(err, access.ErrPermissionDenied):
		return err
	default:
		return err
	}
}

func ledgerDocumentMessage(err error) string {
	text := err.Error()
	if i := strings.LastIndex(text, ": "); i >= 0 {
		text = strings.TrimSpace(text[i+2:])
	}
	if text == "" {
		return "The given data was invalid."
	}
	return text
}

func int64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func nullableText(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return &raw
}

func storedBillType(raw string) string {
	switch strings.TrimSpace(raw) {
	case "", "vendor":
		return "vendor"
	case "reimbursement", "employee_reimbursement":
		return "employee_reimbursement"
	default:
		return strings.TrimSpace(raw)
	}
}

func apiBillType(stored string) string {
	if stored == "employee_reimbursement" {
		return "reimbursement"
	}
	return stored
}

var lineErrorPattern = regexp.MustCompile(`^(line \d+ |subtotal overflow|document total)`)

var duplicateNumberPattern = regexp.MustCompile(`\b([a-z_]+_no) "[^"]*" already exists`)

// refundFieldMessages maps the ledger's refund errors to the request field
// Laravel's RecordCustomerRefund keys them to (ValidationException::withMessages).
var refundFieldMessages = []struct{ prefix, field string }{
	{"Refund cannot exceed the remaining", "amount_cents"},
	{"Refund amount must be greater than zero", "amount_cents"},
	{"Only a posted payment can be refunded", "refunded_receipt_id"},
	{"A refund can't itself be refunded", "refunded_receipt_id"},
	{"That payment belongs to a different customer", "refunded_receipt_id"},
	{"Refunding a foreign-currency payment", "refunded_receipt_id"},
	{"refunded_receipt_id is required", "refunded_receipt_id"},
	{"A refund can't be dated before the payment", "refund_date"},
	{"Enter a valid refund date", "refund_date"},
	{"Enter the refund date", "refund_date"},
	{"Select an account", "deposit_to_account_id"},
	{"Select a bank account", "bank_account_id"},
	{"Refund from a bank account in", "bank_account_id"},
	{"Choose to refund by cheque or by credit card", "method"},
	{"The credit memo total must be greater than zero", "lines"},
	{"The invoice total must be greater than zero", "lines"},
	{"document total must be positive", "lines"},
	{"receipt amount must be positive", "amount_cents"},
	{"application amount must be positive", "applications"},
}

// keyedDocumentValidation turns ledger errors that Laravel reports as a
// FormRequest/ValidationException failure into a 422 with a field-keyed
// errors object: duplicate document numbers (Rule::unique, not a 409) and the
// refund input checks.
func keyedDocumentValidation(err error) error {
	if err == nil {
		return nil
	}
	var fields *ledger.V1FieldErrors
	if errors.As(err, &fields) {
		return &validationError{fields.Fields}
	}
	if errors.Is(err, ledger.ErrInvoiceTotal) {
		return &validationError{map[string][]string{
			"lines": {ledger.ErrInvoiceTotal.Error()},
		}}
	}
	text := err.Error()
	if errors.Is(err, ledger.ErrDocumentConflict) || errors.Is(err, ledger.ErrInvalidDocument) {
		if m := duplicateNumberPattern.FindStringSubmatch(text); m != nil {
			return &validationError{map[string][]string{
				m[1]: {"The " + strings.ReplaceAll(m[1], "_", " ") + " has already been taken."},
			}}
		}
	}
	message := ledgerDocumentMessage(err)
	if errors.Is(err, ledger.ErrInvalidDocument) && lineErrorPattern.MatchString(message) {
		return &validationError{map[string][]string{"lines": {message}}}
	}
	for _, candidate := range refundFieldMessages {
		if strings.HasPrefix(message, candidate.prefix) {
			return &validationError{map[string][]string{candidate.field: {message}}}
		}
	}
	return nil
}

// refundReceiptNoProblem applies RefundInvoiceRequest / RefundCreditMemoRequest:
// 'receipt_no' => nullable, string, max:50, unique per company.
func refundReceiptNoProblem(app core.App, companyID, receiptNo string) string {
	receiptNo = strings.TrimSpace(receiptNo)
	if receiptNo == "" {
		return ""
	}
	if utf8.RuneCountInString(receiptNo) > 50 {
		return "The receipt no field must not be greater than 50 characters."
	}
	if _, err := app.FindFirstRecordByFilter(ledger.CollectionCustomerReceipts,
		"company = {:company} && receipt_no = {:no}",
		dbx.Params{"company": companyID, "no": receiptNo}); err == nil {
		return "The receipt no has already been taken."
	}
	return ""
}
