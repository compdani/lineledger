package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

var (
	ErrInvalidDocument  = errors.New("invalid document")
	ErrDocumentNotFound = errors.New("document not found")
	ErrDocumentConflict = errors.New("document conflict")
	// ErrCreditMemoTotal is returned before a credit memo is saved when its
	// tax-inclusive total is zero or negative. The API checks the pre-tax
	// subtotal with the same sentence.
	ErrCreditMemoTotal = errors.New("The credit memo total must be greater than zero.")
	// ErrInvoiceTotal is returned before an invoice is saved when its pre-tax
	// subtotal is zero or negative. Laravel's InvoiceLineRules refuses a net
	// credit because a credit memo is the right document for one.
	ErrInvoiceTotal = errors.New("The invoice total must be greater than zero. Use a credit memo for a net credit.")
)

const (
	creditMemoQtyMin   = int64(-1_000_000)
	creditMemoQtyMax   = int64(1_000_000)
	creditMemoQtyScale = int64(10_000)

	// Reporting-dimension reference lists (Laravel classifications, locations
	// and funds).
	CollectionClassifications = access.CollectionClassifications
	CollectionLocations       = access.CollectionLocations
	CollectionFunds           = access.CollectionFunds
)

// creditMemoQtyPattern matches a plain decimal, including a leading sign.
// Scientific notation is rejected so the stored four-decimal quantity cannot
// silently change scale.
var creditMemoQtyPattern = regexp.MustCompile(`^[+-]?(?:\d+(?:\.\d*)?|\.\d+)$`)

var salesARAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionCustomers},
	RequiredScopes: []string{"invoices:write"},
}

// creditMemoAuthOptions is the machine scope for credit memos. Staff still
// need the customers section; a key needs credit-memos:write, which sales:write
// also satisfies.
var creditMemoAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionCustomers},
	RequiredScopes: []string{"credit-memos:write"},
}

// receiptAuthOptions is the machine scope for customer receipts. Staff still
// need the customers section; a key needs receipts:write, which sales:write
// also satisfies.
var receiptAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionCustomers},
	RequiredScopes: []string{"receipts:write"},
}

// DocumentLineInput is one sales/purchase document line submitted by a caller.
type DocumentLineInput struct {
	AccountID                 int64  `json:"account_id"`
	Description               string `json:"description"`
	ServiceDate               string `json:"service_date,omitempty"`
	Quantity                  string `json:"quantity"`
	UnitPriceCents            Cents  `json:"unit_price_cents"`
	UseExplicitPrice          bool   `json:"-"`
	LineTaxCents              Cents  `json:"line_tax_cents"`
	TaxOverrideCents          *Cents `json:"tax_override_cents,omitempty"`
	SecondaryTaxOverrideCents *Cents `json:"secondary_tax_override_cents,omitempty"`
	ItemID                    int64  `json:"item_id,omitempty"`
	TaxCodeID                 int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID        int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID                   int64  `json:"class_id,omitempty"`
	LocationID                int64  `json:"location_id,omitempty"`
	FundID                    int64  `json:"fund_id,omitempty"`
	LineDiscountCents         Cents  `json:"line_discount_cents,omitempty"`
	LineDiscountPct           string `json:"line_discount_pct,omitempty"`
	LineMarkupCents           Cents  `json:"line_markup_cents,omitempty"`
	LineMarkupPct             string `json:"line_markup_pct,omitempty"`
}

// DocumentLineResult is the persisted projection of one document line.
type DocumentLineResult struct {
	ID                        int64  `json:"id"`
	AccountID                 int64  `json:"account_id"`
	ItemID                    int64  `json:"item_id,omitempty"`
	TaxCodeID                 int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID        int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID                   int64  `json:"class_id,omitempty"`
	LocationID                int64  `json:"location_id,omitempty"`
	FundID                    int64  `json:"fund_id,omitempty"`
	LineDiscountCents         Cents  `json:"line_discount_cents"`
	LineDiscountPct           string `json:"line_discount_pct,omitempty"`
	LineMarkupCents           Cents  `json:"line_markup_cents"`
	LineMarkupPct             string `json:"line_markup_pct,omitempty"`
	Description               string `json:"description"`
	Quantity                  string `json:"quantity"`
	UnitPriceCents            Cents  `json:"unit_price_cents"`
	LineSubtotalCents         Cents  `json:"line_subtotal_cents"`
	LineTaxCents              Cents  `json:"line_tax_cents"`
	SecondaryTaxCents         Cents  `json:"secondary_tax_cents,omitempty"`
	TaxOverrideCents          *Cents `json:"tax_override_cents,omitempty"`
	SecondaryTaxOverrideCents *Cents `json:"secondary_tax_override_cents,omitempty"`
	LineTotalCents            Cents  `json:"line_total_cents"`
	LineOrder                 int    `json:"line_order"`
	ServiceDate               string `json:"service_date,omitempty"`
}

// InvoiceInput creates (ID==0) or updates a draft invoice (ID>0).
// A nil CustomerPO leaves an existing value unchanged. The same nil-means-
// preserve rule applies to CustomerMessage and the shipping fields, so a REST
// v1 edit that omits them cannot erase a message set through MCP. FormStyleID
// follows Laravel's SaveInvoice: nil or 0 clears the style.
type InvoiceInput struct {
	CurrencyCode          string              `json:"currency_code,omitempty"`
	FXRate                string              `json:"fx_rate,omitempty"`
	ID                    int64               `json:"id"`
	ContactID             int64               `json:"contact_id"`
	NewContactName        string              `json:"new_contact_name,omitempty"`
	SalesRepID            int64               `json:"sales_rep_id,omitempty"`
	InvoiceNo             string              `json:"invoice_no"`
	InvoiceDate           string              `json:"invoice_date"`
	DueDate               string              `json:"due_date"`
	TermsID               int64               `json:"terms_id,omitempty"`
	FormStyleID           *int64              `json:"form_style_id,omitempty"`
	Memo                  string              `json:"memo"`
	CustomerPO            *string             `json:"customer_po,omitempty"`
	ShipDate              *string             `json:"ship_date,omitempty"`
	ShipVia               *string             `json:"ship_via,omitempty"`
	FOB                   *string             `json:"fob,omitempty"`
	TrackingNo            *string             `json:"tracking_no,omitempty"`
	CustomerMessage       *string             `json:"customer_message,omitempty"`
	DocumentDiscountPct   *string             `json:"document_discount_pct,omitempty"`
	DocumentDiscountCents *Cents              `json:"document_discount_cents,omitempty"`
	Lines                 []DocumentLineInput `json:"lines"`
}

// InvoiceResult is the projection of one invoice and its lines.
type InvoiceResult struct {
	CurrencyCode          string               `json:"currency_code,omitempty"`
	FXRate                string               `json:"fx_rate,omitempty"`
	HomeTotalCents        Cents                `json:"home_total_cents,omitempty"`
	ID                    int64                `json:"id"`
	RecordID              string               `json:"record_id,omitempty"`
	ContactID             int64                `json:"contact_id"`
	SalesRepID            int64                `json:"sales_rep_id,omitempty"`
	TermsID               int64                `json:"terms_id,omitempty"`
	InvoiceNo             string               `json:"invoice_no"`
	InvoiceDate           string               `json:"invoice_date"`
	DueDate               string               `json:"due_date"`
	Status                string               `json:"status"`
	SubtotalCents         Cents                `json:"subtotal_cents"`
	TaxCents              Cents                `json:"tax_cents"`
	TotalCents            Cents                `json:"total_cents"`
	ReconciledCents       Cents                `json:"reconciled_cents"`
	BalanceCents          Cents                `json:"balance_cents"`
	AmountPaidCents       Cents                `json:"amount_paid_cents"`
	Memo                  string               `json:"memo"`
	CustomerPO            string               `json:"customer_po"`
	FormStyleID           int64                `json:"form_style_id,omitempty"`
	ShipDate              string               `json:"ship_date,omitempty"`
	ShipVia               string               `json:"ship_via,omitempty"`
	FOB                   string               `json:"fob,omitempty"`
	TrackingNo            string               `json:"tracking_no,omitempty"`
	CustomerMessage       string               `json:"customer_message,omitempty"`
	DocumentDiscountPct   string               `json:"document_discount_pct,omitempty"`
	DocumentDiscountCents Cents                `json:"document_discount_cents,omitempty"`
	VoidedAt              string               `json:"voided_at,omitempty"`
	JournalEntryID        int64                `json:"journal_entry_id,omitempty"`
	Lines                 []DocumentLineResult `json:"lines"`
	Updated               string               `json:"updated"`
}

// CreditMemoInput creates a draft credit memo.
type CreditMemoInput struct {
	CurrencyCode    string              `json:"currency_code,omitempty"`
	FXRate          string              `json:"fx_rate,omitempty"`
	ID              int64               `json:"id"`
	ContactID       int64               `json:"contact_id"`
	NewContactName  string              `json:"new_contact_name,omitempty"`
	SalesRepID      int64               `json:"sales_rep_id,omitempty"`
	CreditMemoNo    string              `json:"credit_memo_no"`
	CreditMemoDate  string              `json:"credit_memo_date"`
	Memo            string              `json:"memo"`
	CustomerMessage string              `json:"customer_message"`
	Lines           []DocumentLineInput `json:"lines"`
}

// CreditMemoResult is the projection of one credit memo.
type CreditMemoResult struct {
	CurrencyCode    string               `json:"currency_code,omitempty"`
	FXRate          string               `json:"fx_rate,omitempty"`
	HomeTotalCents  Cents                `json:"home_total_cents,omitempty"`
	ID              int64                `json:"id"`
	RecordID        string               `json:"record_id,omitempty"`
	ContactID       int64                `json:"contact_id"`
	SalesRepID      int64                `json:"sales_rep_id,omitempty"`
	CreditMemoNo    string               `json:"credit_memo_no"`
	CreditMemoDate  string               `json:"credit_memo_date"`
	Status          string               `json:"status"`
	SubtotalCents   Cents                `json:"subtotal_cents"`
	TaxCents        Cents                `json:"tax_cents"`
	TotalCents      Cents                `json:"total_cents"`
	Memo            string               `json:"memo"`
	CustomerMessage string               `json:"customer_message"`
	VoidedAt        string               `json:"voided_at,omitempty"`
	JournalEntryID  int64                `json:"journal_entry_id,omitempty"`
	Lines           []DocumentLineResult `json:"lines"`
	Updated         string               `json:"updated"`
}

// ReceiptApplicationInput specifies how much of a customer receipt applies to an invoice.
type ReceiptApplicationInput struct {
	InvoiceID   int64  `json:"invoice_id"`
	InvoiceNo   string `json:"invoice_no,omitempty"`
	AmountCents Cents  `json:"amount_cents"`
}

// CustomerReceiptInput creates a draft customer receipt.
type CustomerReceiptInput struct {
	CurrencyCode       string                    `json:"currency_code,omitempty"`
	FXRate             string                    `json:"fx_rate,omitempty"`
	FundingAmountCents Cents                     `json:"funding_amount_cents,omitempty"`
	ID                 int64                     `json:"id"`
	ContactID          int64                     `json:"contact_id"`
	NewContactName     string                    `json:"new_contact_name,omitempty"`
	ReceiptNo          string                    `json:"receipt_no"`
	ReceiptDate        string                    `json:"receipt_date"`
	DepositToAccountID int64                     `json:"deposit_to_account_id"`
	Reference          string                    `json:"reference"`
	AmountCents        Cents                     `json:"amount_cents"`
	Memo               string                    `json:"memo"`
	PaymentMethodID    int64                     `json:"payment_method_id,omitempty"`
	IdempotencyKey     string                    `json:"idempotency_key,omitempty"`
	Applications       []ReceiptApplicationInput `json:"applications"`
}

// CustomerReceiptResult is the projection of one customer receipt.
type CustomerReceiptResult struct {
	CurrencyCode        string                    `json:"currency_code,omitempty"`
	FXRate              string                    `json:"fx_rate,omitempty"`
	FundingAmountCents  Cents                     `json:"funding_amount_cents,omitempty"`
	FundingCurrencyCode string                    `json:"funding_currency_code,omitempty"`
	FundingFXRate       string                    `json:"funding_fx_rate,omitempty"`
	HomeAmountCents     Cents                     `json:"home_amount_cents,omitempty"`
	ID                  int64                     `json:"id"`
	RecordID            string                    `json:"record_id,omitempty"`
	ContactID           int64                     `json:"contact_id"`
	ReceiptNo           string                    `json:"receipt_no"`
	ReceiptDate         string                    `json:"receipt_date"`
	DepositToAccountID  int64                     `json:"deposit_to_account_id"`
	PaymentMethodID     int64                     `json:"payment_method_id,omitempty"`
	StripeSource        bool                      `json:"stripe_source,omitempty"`
	Reference           string                    `json:"reference"`
	AmountCents         Cents                     `json:"amount_cents"`
	RefundedCents       Cents                     `json:"refunded_cents"`
	UnappliedCents      Cents                     `json:"unapplied_cents"`
	CreditMemoID        int64                     `json:"credit_memo_id,omitempty"`
	RefundedReceiptID   int64                     `json:"refunded_receipt_id,omitempty"`
	FromInvoiceID       int64                     `json:"from_invoice_id,omitempty"`
	Memo                string                    `json:"memo"`
	Status              string                    `json:"status"`
	VoidedAt            string                    `json:"voided_at,omitempty"`
	JournalEntryID      int64                     `json:"journal_entry_id,omitempty"`
	Applications        []ReceiptApplicationInput `json:"applications"`
	Updated             string                    `json:"updated"`
	Replayed            bool                      `json:"replayed,omitempty"`
}

type validatedDocLine struct {
	account              *core.Record
	accountPubID         int64
	description          string
	serviceDate          string
	quantity             string
	unitPrice            Cents
	lineSubtotal         Cents
	lineTax              Cents
	secondaryTax         Cents
	lineTotal            Cents
	lineOrder            int
	itemRecordID         string
	taxCodeRecordID      string
	secondaryTaxRecord   string
	classRecordID        string
	locationRecordID     string
	fundRecordID         string
	classPubID           int64
	locationPubID        int64
	fundPubID            int64
	discountCents        Cents
	discountPct          string
	markupCents          Cents
	markupPct            string
	taxOverride          *Cents
	secondaryTaxOverride *Cents
}

// SaveInvoice creates or updates a draft invoice and its lines in one transaction.
func (s *Service) SaveInvoice(ctx context.Context, actor *access.Principal, companyID string, input InvoiceInput) (InvoiceResult, error) {
	return s.saveInvoiceWithOptions(ctx, actor, companyID, input, salesARAuthOptions)
}

// saveInvoiceWithOptions is the shared invoice write. The time-entry bill
// action calls it with the Payroll write gate because Laravel's time-entry
// page requires Payroll, not Customers, to create the draft.
func (s *Service) saveInvoiceWithOptions(ctx context.Context, actor *access.Principal, companyID string, input InvoiceInput, options access.CompanyAuthOptions) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	invDate, err := ParseDateOnly(strings.TrimSpace(input.InvoiceDate))
	if err != nil {
		return InvoiceResult{}, fmt.Errorf("%w: invalid invoice_date", ErrInvalidDocument)
	}
	dueExplicit := strings.TrimSpace(input.DueDate) != ""
	var dueDate DateOnly
	if dueExplicit {
		dueDate, err = ParseDateOnly(strings.TrimSpace(input.DueDate))
		if err != nil || string(dueDate) < string(invDate) {
			return InvoiceResult{}, fmt.Errorf("%w: due_date must be on or after invoice_date", ErrInvalidDocument)
		}
	} else {
		dueDate = invDate
	}
	if len(input.Lines) == 0 {
		return InvoiceResult{}, fmt.Errorf("%w: at least one invoice line is required", ErrInvalidDocument)
	}

	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, options)
		if err != nil {
			return err
		}
		if strings.TrimSpace(input.NewContactName) != "" {
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactCustomer)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}
		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !contactRec.GetBool("is_customer") {
			return fmt.Errorf("%w: contact %d is not a customer", ErrInvalidDocument, input.ContactID)
		}

		prepared, extras, err := prepareSalesDocumentLines(txApp, tenant.Company.Id, input.Lines, false)
		if err != nil {
			return err
		}
		vlines, subtotal, taxTotal, grandTotal, err := validateDocLinesInTx(txApp, tenant.Company.Id, prepared, true)
		if err != nil {
			return err
		}
		applySalesLineExtras(vlines, extras)

		var rec *core.Record
		var pubID int64
		invNo := strings.TrimSpace(input.InvoiceNo)
		if input.ID == 0 {
			col, err := txApp.FindCollectionByNameOrId(CollectionInvoices)
			if err != nil {
				return err
			}
			pubID, err = NextSequence(txApp, quickBooksInvoiceSeqScope)
			if err != nil {
				return err
			}
			if invNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":invoice_no")
				if err != nil {
					return err
				}
				invNo = fmt.Sprintf("INV-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "draft")
			rec.Set("amount_paid_cents", 0)
			rec.Set("is_opening_balance", false)
		} else {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			switch rec.GetString("status") {
			case "draft", "posted", "partial", "paid":
			case "voided":
				return fmt.Errorf("%w: a voided invoice cannot be edited", ErrDocumentConflict)
			default:
				return fmt.Errorf("%w: only draft invoices can be edited", ErrDocumentConflict)
			}
			pubID = int64(rec.GetFloat("public_id"))
			if invNo == "" {
				invNo = rec.GetString("invoice_no")
			}
		}

		if !dueExplicit {
			resolvedDue, termID, err := dueDateFromTerms(txApp, tenant.Company.Id, input.TermsID, invDate, "")
			if err != nil {
				return err
			}
			dueDate = resolvedDue
			rec.Set("terms", termID)
		} else {
			termID, err := optionalTermsRecordID(txApp, tenant.Company.Id, input.TermsID)
			if err != nil {
				return err
			}
			rec.Set("terms", termID)
		}
		salesRepID, err := resolveSalesRepID(txApp, tenant.Company.Id, input.SalesRepID)
		if err != nil {
			return err
		}
		rec.Set("sales_rep", salesRepID)
		if err := assignSalesCurrency(tenant.Company, rec, contactRec, input.CurrencyCode, input.FXRate); err != nil {
			return err
		}
		rec.Set("contact", contactRec.Id)
		rec.Set("invoice_no", invNo)
		rec.Set("invoice_date", string(invDate))
		rec.Set("due_date", string(dueDate))
		docPct := rec.GetString("document_discount_pct")
		docDiscount := rec.GetInt64("document_discount_cents")
		if input.ID == 0 && input.DocumentDiscountPct == nil && input.DocumentDiscountCents == nil {
			docPct = ""
			docDiscount = 0
		}
		if input.DocumentDiscountPct != nil {
			docPct = strings.TrimSpace(*input.DocumentDiscountPct)
			if docPct == "" && input.DocumentDiscountCents == nil {
				docDiscount = 0
			}
		}
		if input.DocumentDiscountCents != nil && docPct == "" {
			docDiscount = int64(*input.DocumentDiscountCents)
		}
		if docPct != "" {
			computed, err := percentOfCents(subtotal, docPct)
			if err != nil || subtotal > 0 && (computed < 0 || computed > subtotal) {
				return fmt.Errorf("%w: document_discount_pct must be between 0 and 100", ErrInvalidDocument)
			}
			docDiscount = int64(computed)
		}
		// Clamped, as in Laravel's SaveInvoice, so it can never invert the total.
		docDiscount = max(0, min(docDiscount, int64(subtotal)))
		rec.Set("document_discount_pct", docPct)
		rec.Set("document_discount_cents", docDiscount)
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grandTotal)-docDiscount)
		rec.Set("memo", strings.TrimSpace(input.Memo))
		customerPO := rec.GetString("customer_po")
		if input.CustomerPO != nil || input.ID == 0 {
			customerPO = ""
			if input.CustomerPO != nil {
				customerPO = strings.TrimSpace(*input.CustomerPO)
			}
			if utf8.RuneCountInString(customerPO) > 100 {
				return fmt.Errorf("%w: customer_po must be at most 100 characters", ErrInvalidDocument)
			}
			rec.Set("customer_po", customerPO)
		}
		formStyleID := ""
		if input.FormStyleID != nil && *input.FormStyleID != 0 {
			style, err := findCompanyRecordByPublicID(txApp, CollectionFormStyles, tenant.Company.Id, *input.FormStyleID)
			if err != nil {
				return &V1FieldErrors{Fields: map[string][]string{
					"form_style_id": {"The selected form style is invalid."},
				}}
			}
			formStyleID = style.Id
		}
		rec.Set("form_style", formStyleID)
		if input.CustomerMessage != nil {
			message := strings.TrimSpace(*input.CustomerMessage)
			if utf8.RuneCountInString(message) > 4000 {
				return fmt.Errorf("%w: customer_message must be at most 4000 characters", ErrInvalidDocument)
			}
			rec.Set("customer_message", message)
		}
		for field, value := range map[string]*string{
			"ship_via": input.ShipVia, "fob": input.FOB, "tracking_no": input.TrackingNo,
		} {
			if value == nil {
				continue
			}
			text := strings.TrimSpace(*value)
			if utf8.RuneCountInString(text) > 255 {
				return fmt.Errorf("%w: %s must be at most 255 characters", ErrInvalidDocument, field)
			}
			rec.Set(field, text)
		}
		if input.ShipDate != nil {
			shipDate := strings.TrimSpace(*input.ShipDate)
			if shipDate != "" {
				if _, err := ParseDateOnly(shipDate); err != nil {
					return fmt.Errorf("%w: ship_date is invalid", ErrInvalidDocument)
				}
			}
			rec.Set("ship_date", shipDate)
		}
		if err := saveObservedDocument(txApp, tenant, rec, "invoice"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: invoice_no %q already exists", ErrDocumentConflict, invNo)
			}
			return fmt.Errorf("save invoice: %w", err)
		}

		// Replace lines atomically.
		if input.ID != 0 {
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionInvoiceLines + " WHERE invoice = {:inv}").
				Bind(dbx.Params{"inv": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear invoice lines: %w", err)
			}
		}
		if _, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionInvoiceLines, "invoice", quickBooksInvoiceLineSeqScope, rec.Id, vlines); err != nil {
			return err
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostInvoiceRecordInTx(ctx, txApp, tenant, rec); err != nil {
				return err
			}
		}
		out, err = loadInvoiceResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

// PostInvoice posts a draft invoice, creating its balanced AR journal entry
// (DR Accounts Receivable, CR line income accounts, CR Tax Payable if taxed).
func (s *Service) PostInvoice(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64) (InvoiceResult, error) {
	return s.postInvoiceWithOptions(ctx, actor, companyID, invoicePublicID, salesARAuthOptions)
}

// postInvoiceWithOptions is PostInvoice with a caller-supplied section scope.
// Recurring generation uses it because Laravel's shared recurring page is open
// to Customers OR Vendors, while ordinary invoice routes stay Customers-only.
func (s *Service) postInvoiceWithOptions(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64, authOptions access.CompanyAuthOptions) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		inv, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, invoicePublicID)
		if err != nil {
			return err
		}
		if inv.GetString("status") == "voided" {
			return fmt.Errorf("%w: a voided invoice cannot be posted", ErrDocumentConflict)
		}
		if strings.TrimSpace(inv.GetString("journal_entry")) != "" {
			if err := repostInvoiceRecordInTx(ctx, txApp, tenant, inv); err != nil {
				return err
			}
			out, err = loadInvoiceResultInTx(txApp, tenant.Company.Id, inv)
			return err
		}
		if inv.GetString("status") != "draft" {
			return fmt.Errorf("%w: invoice %d is already %s", ErrDocumentConflict, invoicePublicID, inv.GetString("status"))
		}
		if err := postDraftInvoiceInTx(ctx, txApp, tenant, inv); err != nil {
			return err
		}
		out, err = loadInvoiceResultInTx(txApp, tenant.Company.Id, inv)
		return err
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

func postDraftInvoiceInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, inv *core.Record) error {
	invDate, err := ParseDateOnly(inv.GetString("invoice_date"))
	if err != nil {
		return fmt.Errorf("%w: corrupt invoice_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, invDate); err != nil {
		return err
	}

	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := txApp.FindRecordsByFilter(
		CollectionInvoiceLines,
		"company = {:company} && invoice = {:inv}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "inv": inv.Id},
	)
	if err != nil {
		return err
	}
	if len(lineRecs) == 0 {
		return fmt.Errorf("%w: invoice has no lines", ErrInvalidDocument)
	}
	if err := ensureTaxCodeRecordsOpen(txApp, tenant.Company.Id, documentTaxCodeIDs(lineRecs), string(invDate)); err != nil {
		return err
	}

	jLines, err := invoiceJournalLines(txApp, book, inv, lineRecs)
	if err != nil {
		return err
	}
	jLines, err = convertSalesPosting(txApp, tenant.Company, book, inv, invDate, jLines, 0)
	if err != nil {
		return err
	}
	stockLines, err := saleStockJournalLines(txApp, book, tenant.Company, invDate, "invoice", inv.Id, "Invoice "+inv.GetString("invoice_no"), lineRecs)
	if err != nil {
		return err
	}
	jLines = append(jLines, stockLines...)
	totalCents := inv.GetInt64("total_cents")

	nowUTC := time.Now().UTC()
	jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, invDate, "Invoice "+inv.GetString("invoice_no"), "invoice", inv.Id, jLines, nowUTC)
	if err != nil {
		return err
	}

	inv.Set("status", "posted")
	inv.Set("journal_entry", jeRec.Id)
	inv.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		inv.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(inv); err != nil {
		return fmt.Errorf("mark invoice posted: %w", err)
	}

	// Laravel's InvoicePoster auto-applies the customer's oldest unapplied
	// receipts when the company opts in. The GL already credited AR; this only
	// attaches the existing credit to this invoice.
	if tenant.Company.GetBool("auto_apply_customer_credits") {
		if err := autoApplyCustomerCreditsInTx(txApp, tenant.Company.Id, inv); err != nil {
			return err
		}
		// The application recomputed amount_paid/status on its own record; keep
		// the caller's projection in step before it is returned and audited.
		if fresh, err := txApp.FindRecordById(CollectionInvoices, inv.Id); err == nil {
			inv.Load(fresh.FieldsData())
		}
	}

	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "invoice.posted", "invoice", inv.Id, map[string]any{
		"invoice_no":  inv.GetString("invoice_no"),
		"total_cents": totalCents,
		"journal_id":  jePubID,
	}); err != nil {
		return err
	}

	return nil
}

// VoidInvoice voids a posted invoice with no applied payments by posting a reversing journal entry.
func (s *Service) VoidInvoice(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesARAuthOptions)
		if err != nil {
			return err
		}
		inv, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, invoicePublicID)
		if err != nil {
			return err
		}
		status := inv.GetString("status")
		if status != "posted" {
			return fmt.Errorf("%w: invoice %d in status %q cannot be voided", ErrDocumentConflict, invoicePublicID, status)
		}
		if int64(inv.GetFloat("amount_paid_cents")) != 0 {
			return fmt.Errorf("%w: void applied customer receipts before voiding invoice %d", ErrDocumentConflict, invoicePublicID)
		}

		nowUTC := time.Now().UTC()
		if err := reverseSaleStock(txApp, tenant.Company, "invoice", inv.Id, string(companyToday(tenant.Company, nowUTC))); err != nil {
			return err
		}
		if jeID := inv.GetString("journal_entry"); jeID != "" {
			if _, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void invoice "+inv.GetString("invoice_no"), nowUTC); err != nil {
				return err
			}
		}

		inv.Set("status", "voided")
		stampDocumentVoid(inv, tenant, nowUTC)
		if err := txApp.Save(inv); err != nil {
			return fmt.Errorf("mark invoice voided: %w", err)
		}
		if err := releaseInvoiceTime(txApp, tenant, inv, nowUTC); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "invoice.voided", "invoice", inv.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, inv.GetString("journal_entry")),
			"invoice_no":       inv.GetString("invoice_no"),
		}); err != nil {
			return err
		}
		out, err = loadInvoiceResultInTx(txApp, tenant.Company.Id, inv)
		return err
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

// DeleteDraftInvoice removes a draft invoice and its lines. Posted invoices
// are voided through VoidInvoice instead.
func (s *Service) DeleteDraftInvoice(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesARAuthOptions)
		if err != nil {
			return err
		}
		inv, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, invoicePublicID)
		if err != nil {
			return err
		}
		if inv.GetString("status") != "draft" {
			return fmt.Errorf("%w: only a draft invoice can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionInvoiceLines + " WHERE invoice = {:inv}").
			Bind(dbx.Params{"inv": inv.Id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("delete invoice lines: %w", err)
		}
		if err := releaseInvoiceTime(txApp, tenant, inv, time.Now().UTC()); err != nil {
			return err
		}
		if err := WriteObservedDeletion(txApp, tenant, inv, "invoice"); err != nil {
			return err
		}
		inv.Set("deleted_at", time.Now().UTC())
		return txApp.Save(inv)
	})
}

// SaveCreditMemo creates a draft credit memo, or replaces a draft and its lines.
func (s *Service) SaveCreditMemo(ctx context.Context, actor *access.Principal, companyID string, input CreditMemoInput) (CreditMemoResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CreditMemoResult{}, access.ErrInvalidActor
	}
	cmDate, err := ParseDateOnly(strings.TrimSpace(input.CreditMemoDate))
	if err != nil {
		return CreditMemoResult{}, fmt.Errorf("%w: invalid credit_memo_date", ErrInvalidDocument)
	}
	if len(input.Lines) == 0 {
		return CreditMemoResult{}, fmt.Errorf("%w: at least one credit memo line is required", ErrInvalidDocument)
	}

	var out CreditMemoResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, creditMemoAuthOptions)
		if err != nil {
			return err
		}
		if strings.TrimSpace(input.NewContactName) != "" {
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactCustomer)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}
		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !contactRec.GetBool("is_customer") {
			return fmt.Errorf("%w: contact %d is not a customer", ErrInvalidDocument, input.ContactID)
		}
		prepared, extras, err := prepareSalesDocumentLines(txApp, tenant.Company.Id, input.Lines, true)
		if err != nil {
			return err
		}
		vlines, subtotal, taxTotal, grandTotal, err := validateCreditMemoLinesInTx(txApp, tenant.Company.Id, prepared)
		if err != nil {
			return err
		}
		applySalesLineExtras(vlines, extras)

		var rec *core.Record
		var pubID int64
		cmNo := strings.TrimSpace(input.CreditMemoNo)
		if input.ID == 0 {
			col, err := txApp.FindCollectionByNameOrId(CollectionCreditMemos)
			if err != nil {
				return err
			}
			pubID, err = NextSequence(txApp, "credit_memos.public_id")
			if err != nil {
				return err
			}
			if cmNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":credit_memo_no")
				if err != nil {
					return err
				}
				cmNo = fmt.Sprintf("CM-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "draft")
		} else {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionCreditMemos, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			switch rec.GetString("status") {
			case "draft", "posted":
			case "voided":
				return fmt.Errorf("%w: a voided credit memo cannot be edited", ErrDocumentConflict)
			default:
				return fmt.Errorf("%w: only draft credit memos can be edited", ErrDocumentConflict)
			}
			pubID = int64(rec.GetFloat("public_id"))
			if cmNo == "" {
				cmNo = rec.GetString("credit_memo_no")
			}
		}
		salesRepID, err := resolveSalesRepID(txApp, tenant.Company.Id, input.SalesRepID)
		if err != nil {
			return err
		}
		rec.Set("sales_rep", salesRepID)
		if err := assignSalesCurrency(tenant.Company, rec, contactRec, input.CurrencyCode, input.FXRate); err != nil {
			return err
		}
		rec.Set("contact", contactRec.Id)
		rec.Set("credit_memo_no", cmNo)
		rec.Set("credit_memo_date", string(cmDate))
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grandTotal))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		message := strings.TrimSpace(input.CustomerMessage)
		if utf8.RuneCountInString(message) > 4000 {
			return fmt.Errorf("%w: customer_message must be at most 4000 characters", ErrInvalidDocument)
		}
		rec.Set("customer_message", message)
		if err := saveObservedDocument(txApp, tenant, rec, "credit_memo"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: credit_memo_no %q already exists", ErrDocumentConflict, cmNo)
			}
			return err
		}
		if input.ID != 0 {
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionCreditMemoLines + " WHERE credit_memo = {:cm}").
				Bind(dbx.Params{"cm": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear credit memo lines: %w", err)
			}
		}
		if _, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionCreditMemoLines, "credit_memo", "credit_memo_lines.public_id", rec.Id, vlines); err != nil {
			return err
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostCreditMemoRecordInTx(ctx, txApp, tenant, rec); err != nil {
				return err
			}
		}
		out, err = loadCreditMemoResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return CreditMemoResult{}, txErr
	}
	return out, nil
}

// PostCreditMemo posts a draft credit memo (DR income + DR tax, CR Accounts Receivable).
func (s *Service) PostCreditMemo(ctx context.Context, actor *access.Principal, companyID string, cmPublicID int64) (CreditMemoResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CreditMemoResult{}, access.ErrInvalidActor
	}
	var out CreditMemoResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, creditMemoAuthOptions)
		if err != nil {
			return err
		}
		cm, err := findCompanyRecordByPublicID(txApp, CollectionCreditMemos, tenant.Company.Id, cmPublicID)
		if err != nil {
			return err
		}
		if cm.GetString("status") == "voided" {
			return fmt.Errorf("%w: a voided credit memo cannot be posted", ErrDocumentConflict)
		}
		if strings.TrimSpace(cm.GetString("journal_entry")) != "" {
			if err := repostCreditMemoRecordInTx(ctx, txApp, tenant, cm); err != nil {
				return err
			}
			out, err = loadCreditMemoResultInTx(txApp, tenant.Company.Id, cm)
			return err
		}
		if cm.GetString("status") != "draft" {
			return fmt.Errorf("%w: credit memo %d is already %s", ErrDocumentConflict, cmPublicID, cm.GetString("status"))
		}
		if err := postDraftCreditMemoInTx(ctx, txApp, tenant, cm); err != nil {
			return err
		}
		out, err = loadCreditMemoResultInTx(txApp, tenant.Company.Id, cm)
		return err
	})
	if txErr != nil {
		return CreditMemoResult{}, txErr
	}
	return out, nil
}

func postDraftCreditMemoInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, cm *core.Record) error {
	cmDate, err := ParseDateOnly(cm.GetString("credit_memo_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid credit_memo_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, cmDate); err != nil {
		return err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := txApp.FindRecordsByFilter(
		CollectionCreditMemoLines,
		"company = {:company} && credit_memo = {:cm}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "cm": cm.Id},
	)
	if err != nil {
		return err
	}
	jLines, err := creditMemoJournalLines(txApp, book, cm, lineRecs)
	if err != nil {
		return err
	}
	jLines, err = convertSalesPosting(txApp, tenant.Company, book, cm, cmDate, jLines, len(jLines)-1)
	if err != nil {
		return err
	}
	stockLines, err := saleStockJournalLines(txApp, book, tenant.Company, cmDate, "credit_memo", cm.Id, "Credit memo "+cm.GetString("credit_memo_no"), lineRecs)
	if err != nil {
		return err
	}
	jLines = append(jLines, stockLines...)
	totalCents := cm.GetInt64("total_cents")

	nowUTC := time.Now().UTC()
	jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, cmDate, "Credit Memo "+cm.GetString("credit_memo_no"), "credit_memo", cm.Id, jLines, nowUTC)
	if err != nil {
		return err
	}
	cm.Set("status", "posted")
	cm.Set("journal_entry", jeRec.Id)
	cm.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		cm.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(cm); err != nil {
		return err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "credit_memo.posted", "credit_memo", cm.Id, map[string]any{
		"credit_memo_no": cm.GetString("credit_memo_no"),
		"total_cents":    totalCents,
		"journal_id":     jePubID,
	}); err != nil {
		return err
	}
	return nil
}

// VoidCreditMemo voids a posted credit memo by posting its reversing journal entry.
func (s *Service) VoidCreditMemo(ctx context.Context, actor *access.Principal, companyID string, cmPublicID int64) (CreditMemoResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CreditMemoResult{}, access.ErrInvalidActor
	}
	var out CreditMemoResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, creditMemoAuthOptions)
		if err != nil {
			return err
		}
		cm, err := findCompanyRecordByPublicID(txApp, CollectionCreditMemos, tenant.Company.Id, cmPublicID)
		if err != nil {
			return err
		}
		if cm.GetString("status") != "posted" {
			return fmt.Errorf("%w: credit memo %d cannot be voided in status %q", ErrDocumentConflict, cmPublicID, cm.GetString("status"))
		}
		hasRefund, err := creditMemoHasLiveRefunds(txApp, tenant.Company.Id, cm.Id)
		if err != nil {
			return err
		}
		if hasRefund {
			return fmt.Errorf("%w: This credit memo has been refunded. Remove its refunds first, then void the credit memo.", ErrInvalidDocument)
		}
		nowUTC := time.Now().UTC()
		if err := reverseSaleStock(txApp, tenant.Company, "credit_memo", cm.Id, string(companyToday(tenant.Company, nowUTC))); err != nil {
			return err
		}
		if jeID := cm.GetString("journal_entry"); jeID != "" {
			if _, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void credit memo "+cm.GetString("credit_memo_no"), nowUTC); err != nil {
				return err
			}
		}
		cm.Set("status", "voided")
		stampDocumentVoid(cm, tenant, nowUTC)
		if err := txApp.Save(cm); err != nil {
			return err
		}
		if err := invoiceReconciliation.releaseInTx(ctx, txApp, tenant, cm.GetString("contact"), nowUTC); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "credit_memo.voided", "credit_memo", cm.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, cm.GetString("journal_entry")),
			"credit_memo_no":   cm.GetString("credit_memo_no"),
		}); err != nil {
			return err
		}
		out, err = loadCreditMemoResultInTx(txApp, tenant.Company.Id, cm)
		return err
	})
	if txErr != nil {
		return CreditMemoResult{}, txErr
	}
	return out, nil
}

// DeleteDraftCreditMemo soft-deletes a draft credit memo and removes its
// lines. Posted credit memos are voided through VoidCreditMemo instead.
func (s *Service) DeleteDraftCreditMemo(ctx context.Context, actor *access.Principal, companyID string, cmPublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, creditMemoAuthOptions)
		if err != nil {
			return err
		}
		cm, err := findCompanyRecordByPublicID(txApp, CollectionCreditMemos, tenant.Company.Id, cmPublicID)
		if err != nil {
			return err
		}
		if cm.GetString("status") != "draft" {
			return fmt.Errorf("%w: only a draft credit memo can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionCreditMemoLines + " WHERE credit_memo = {:cm}").
			Bind(dbx.Params{"cm": cm.Id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("delete credit memo lines: %w", err)
		}
		if err := WriteObservedDeletion(txApp, tenant, cm, "credit_memo"); err != nil {
			return err
		}
		cm.Set("deleted_at", time.Now().UTC())
		return txApp.Save(cm)
	})
}

// SaveCustomerReceipt creates a draft customer receipt with optional invoice applications.
func (s *Service) SaveCustomerReceipt(ctx context.Context, actor *access.Principal, companyID string, input CustomerReceiptInput) (CustomerReceiptResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CustomerReceiptResult{}, access.ErrInvalidActor
	}
	recDate, err := ParseDateOnly(strings.TrimSpace(input.ReceiptDate))
	if err != nil {
		return CustomerReceiptResult{}, fmt.Errorf("%w: invalid receipt_date", ErrInvalidDocument)
	}
	if input.AmountCents <= 0 || int64(input.AmountCents) > MaxSafeCents {
		return CustomerReceiptResult{}, fmt.Errorf("%w: receipt amount must be positive", ErrInvalidDocument)
	}

	var out CustomerReceiptResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, receiptAuthOptions)
		if err != nil {
			return err
		}
		payload := input
		payload.IdempotencyKey = ""
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[CustomerReceiptResult](
			txApp, tenant, "customer_receipt.save", input.IdempotencyKey, payload,
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}
		if strings.TrimSpace(input.NewContactName) != "" {
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactCustomer)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}
		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !contactRec.GetBool("is_customer") {
			return fmt.Errorf("%w: contact %d is not a customer", ErrInvalidDocument, input.ContactID)
		}
		depositAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.DepositToAccountID)
		if err != nil || depositAcc == nil {
			return fmt.Errorf("%w: deposit_to_account %d not found", ErrInvalidDocument, input.DepositToAccountID)
		}

		// A staff receipt may keep a saved clearing or import account.
		// New selections use the same bank/Undeposited Funds rule as v1.
		depositSubtype := depositAcc.GetString("subtype")
		restrictedDeposit := actor.IsStaff() && depositSubtype != "bank" && depositSubtype != "undeposited_funds"
		var rec *core.Record
		var previousInvoiceIDs []string
		recNo := strings.TrimSpace(input.ReceiptNo)
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			if isRecordSoftDeleted(rec) {
				return ErrDocumentNotFound
			}
			if restrictedDeposit && rec.GetString("deposit_to_account") != depositAcc.Id {
				return fmt.Errorf("%w: deposit_to_account must be a bank or Undeposited Funds account", ErrInvalidDocument)
			}
			switch rec.GetString("status") {
			case "voided":
				return fmt.Errorf("%w: a voided receipt cannot be edited", ErrDocumentConflict)
			case "draft", "posted":
			default:
				return fmt.Errorf("%w: only a draft receipt can be edited", ErrDocumentConflict)
			}
			if strings.TrimSpace(rec.GetString("credit_memo")) != "" || strings.TrimSpace(rec.GetString("refunded_receipt")) != "" {
				return fmt.Errorf("%w: A refund can't be edited.", ErrDocumentConflict)
			}
			if recNo == "" {
				recNo = rec.GetString("receipt_no")
			}
			previousInvoiceIDs, err = receiptApplicationInvoiceIDs(txApp, tenant.Company.Id, rec.Id)
			if err != nil {
				return err
			}
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionReceiptApplications + " WHERE company = {:company} AND customer_receipt = {:rec}").
				Bind(dbx.Params{"company": tenant.Company.Id, "rec": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear receipt applications: %w", err)
			}
		} else {
			if restrictedDeposit {
				return fmt.Errorf("%w: deposit_to_account must be a bank or Undeposited Funds account", ErrInvalidDocument)
			}
			col, err := txApp.FindCollectionByNameOrId(CollectionCustomerReceipts)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "customer_receipts.public_id")
			if err != nil {
				return err
			}
			if recNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":receipt_no")
				if err != nil {
					return err
				}
				recNo = fmt.Sprintf("REC-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "draft")
		}
		if err := assignSalesCurrency(tenant.Company, rec, contactRec, input.CurrencyCode, input.FXRate); err != nil {
			return err
		}
		if err := persistPaymentFunding(txApp, tenant.Company, rec, depositAcc, effectiveBillCurrency(tenant.Company, rec), input.FundingAmountCents); err != nil {
			return err
		}
		rec.Set("contact", contactRec.Id)
		rec.Set("receipt_no", recNo)
		rec.Set("receipt_date", string(recDate))
		rec.Set("deposit_to_account", depositAcc.Id)
		rec.Set("reference", strings.TrimSpace(input.Reference))
		rec.Set("amount_cents", int64(input.AmountCents))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		if err := assignPaymentMethod(txApp, tenant.Company.Id, rec, input.PaymentMethodID); err != nil {
			return err
		}
		if err := saveObservedDocument(txApp, tenant, rec, "customer_receipt"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: receipt_no %q already exists", ErrDocumentConflict, recNo)
			}
			return err
		}

		// Store applications. A posted receipt is reposted in place afterwards.
		if err := saveReceiptApplicationsInTx(txApp, tenant.Company.Id, contactRec.Id, rec.Id, int64(input.AmountCents), input.Applications, false); err != nil {
			return err
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostCustomerReceiptRecordInTx(ctx, txApp, tenant, rec, previousInvoiceIDs); err != nil {
				return err
			}
		}
		out, err = loadCustomerReceiptResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, "customer_receipt.save", idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return CustomerReceiptResult{}, txErr
	}
	return out, nil
}

// DeleteDraftCustomerReceipt soft-deletes a draft receipt and removes its
// applications. Posted receipts are voided through VoidCustomerReceipt instead.
func (s *Service) DeleteDraftCustomerReceipt(ctx context.Context, actor *access.Principal, companyID string, receiptPublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, receiptAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, tenant.Company.Id, receiptPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "draft" {
			return fmt.Errorf("%w: only a draft receipt can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionReceiptApplications + " WHERE customer_receipt = {:rec}").
			Bind(dbx.Params{"rec": rec.Id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("delete receipt applications: %w", err)
		}
		if err := WriteObservedDeletion(txApp, tenant, rec, "customer_receipt"); err != nil {
			return err
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

// PostCustomerReceipt posts a draft customer receipt (DR deposit_to_account, CR AR),
// validates and commits invoice applications, and updates affected invoice statuses.
func (s *Service) PostCustomerReceipt(ctx context.Context, actor *access.Principal, companyID string, receiptPublicID int64) (CustomerReceiptResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CustomerReceiptResult{}, access.ErrInvalidActor
	}
	var out CustomerReceiptResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, receiptAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, tenant.Company.Id, receiptPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == "voided" {
			return fmt.Errorf("%w: a voided receipt cannot be posted", ErrDocumentConflict)
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostCustomerReceiptRecordInTx(ctx, txApp, tenant, rec, nil); err != nil {
				return err
			}
			out, err = loadCustomerReceiptResultInTx(txApp, tenant.Company.Id, rec)
			return err
		}
		if rec.GetString("status") != "draft" {
			return fmt.Errorf("%w: receipt %d is already %s", ErrDocumentConflict, receiptPublicID, rec.GetString("status"))
		}
		recDate, err := ParseDateOnly(rec.GetString("receipt_date"))
		if err != nil {
			return fmt.Errorf("%w: invalid receipt_date", ErrInvalidDocument)
		}
		if err := enforceCompanyLockDate(tenant.Company, recDate); err != nil {
			return err
		}

		book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		amount := int64(rec.GetFloat("amount_cents"))

		// Validate stored applications and update invoice paid balances atomically.
		apps, err := txApp.FindRecordsByFilter(
			CollectionReceiptApplications,
			"company = {:company} && customer_receipt = {:rec}",
			"public_id",
			0,
			0,
			dbx.Params{"company": tenant.Company.Id, "rec": rec.Id},
		)
		if err != nil {
			return err
		}
		var totalApplied int64
		for _, appRec := range apps {
			amt := int64(appRec.GetFloat("amount_cents"))
			totalApplied += amt
			if totalApplied > amount {
				return fmt.Errorf("%w: receipt applications exceed receipt amount", ErrInvalidDocument)
			}
			invRec, err := txApp.FindRecordById(CollectionInvoices, appRec.GetString("invoice"))
			if err != nil || invRec.GetString("company") != tenant.Company.Id || isRecordSoftDeleted(invRec) {
				return fmt.Errorf("%w: applied invoice not found", ErrInvalidDocument)
			}
			if invRec.GetString("contact") != rec.GetString("contact") {
				return fmt.Errorf("%w: applied invoice belongs to a different customer", ErrInvalidDocument)
			}
			st := invRec.GetString("status")
			if st != "posted" && st != "partial" {
				return fmt.Errorf("%w: invoice %s in status %q cannot receive payment", ErrDocumentConflict, invRec.GetString("invoice_no"), st)
			}
			open := documentOpenCents(invRec)
			if amt > open {
				return fmt.Errorf("%w: application %d exceeds remaining balance %d on invoice %s", ErrDocumentConflict, amt, open, invRec.GetString("invoice_no"))
			}
			invRec.Set("amount_paid_cents", invRec.GetInt64("amount_paid_cents")+amt)
			updateSettlementStatus(invRec)
			if err := txApp.Save(invRec); err != nil {
				return fmt.Errorf("update invoice paid amount: %w", err)
			}
		}

		nowUTC := time.Now().UTC()
		jLines, err := salesReceiptPosting(txApp, tenant.Company, book, rec, recDate)
		if err != nil {
			return err
		}
		jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, recDate, "Customer Receipt "+rec.GetString("receipt_no"), "customer_receipt", rec.Id, jLines, nowUTC)
		if err != nil {
			return err
		}
		rec.Set("status", "posted")
		rec.Set("journal_entry", jeRec.Id)
		rec.Set("posted_at", nowUTC)
		if tenant.Principal.Kind == access.ActorStaff {
			rec.Set("posted_by_user", tenant.Principal.ActorID)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "customer_receipt.posted", "customer_receipt", rec.Id, map[string]any{
			"receipt_no":   rec.GetString("receipt_no"),
			"amount_cents": amount,
			"journal_id":   jePubID,
		}); err != nil {
			return err
		}
		out, err = loadCustomerReceiptResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return CustomerReceiptResult{}, txErr
	}
	return out, nil
}

// VoidCustomerReceipt voids a posted customer receipt, deletes its invoice
// applications, recalculates affected invoice balances/statuses, and posts a
// reversing journal entry.
func (s *Service) VoidCustomerReceipt(ctx context.Context, actor *access.Principal, companyID string, receiptPublicID int64) (CustomerReceiptResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CustomerReceiptResult{}, access.ErrInvalidActor
	}
	var out CustomerReceiptResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, receiptAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, tenant.Company.Id, receiptPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: receipt %d cannot be voided in status %q", ErrDocumentConflict, receiptPublicID, rec.GetString("status"))
		}
		hasRefund, err := receiptHasLiveRefunds(txApp, tenant.Company.Id, rec.Id)
		if err != nil {
			return err
		}
		if hasRefund {
			return fmt.Errorf("%w: This payment has been refunded. Remove its refunds first, then void the payment.", ErrInvalidDocument)
		}
		// ReceiptPoster::void: a refund sitting on a live deposit must come off
		// the deposit first, or the deposit keeps moving money the voided refund
		// no longer accounts for.
		isRefund := strings.TrimSpace(rec.GetString("credit_memo")) != "" || strings.TrimSpace(rec.GetString("refunded_receipt")) != ""
		if isRefund {
			depositNo, err := depositHoldingReceipt(txApp, tenant.Company.Id, rec.Id, "")
			if err != nil {
				return err
			}
			if depositNo != "" {
				return fmt.Errorf("%w: This refund is on deposit %s. Remove it from the deposit first, then void the refund.", ErrInvalidDocument, depositNo)
			}
		}

		nowUTC := time.Now().UTC()
		if jeID := rec.GetString("journal_entry"); jeID != "" {
			if _, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void customer receipt "+rec.GetString("receipt_no"), nowUTC); err != nil {
				return err
			}
		}
		rec.Set("status", "voided")
		stampDocumentVoid(rec, tenant, nowUTC)
		if err := txApp.Save(rec); err != nil {
			return err
		}

		// Like Laravel, keep the applications as history and recompute each
		// applied invoice from live (posted) receipts only, now that this one
		// is void.
		apps, err := txApp.FindRecordsByFilter(
			CollectionReceiptApplications,
			"company = {:company} && customer_receipt = {:rec}",
			"",
			0,
			0,
			dbx.Params{"company": tenant.Company.Id, "rec": rec.Id},
		)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(apps))
		for _, appRec := range apps {
			invID := appRec.GetString("invoice")
			if seen[invID] {
				continue
			}
			seen[invID] = true
			if err := recomputeInvoicePaymentStateInTx(txApp, tenant.Company.Id, invID); err != nil {
				return err
			}
		}
		if err := invoiceReconciliation.releaseInTx(ctx, txApp, tenant, rec.GetString("contact"), nowUTC); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "customer_receipt.voided", "customer_receipt", rec.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
			"receipt_no":       rec.GetString("receipt_no"),
		}); err != nil {
			return err
		}
		out, err = loadCustomerReceiptResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return CustomerReceiptResult{}, txErr
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Shared sub-ledger posting & validation helpers
// ---------------------------------------------------------------------------

type subledgerJournalLine struct {
	account   *core.Record
	debit     int64
	credit    int64
	memo      string
	contact   string
	class     string
	location  string
	fund      string
	fx        billPaymentFXLineMemo
	tax       bool
	taxAgency string
}

func postSubledgerJournalInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entryDate DateOnly,
	memo string,
	sourceKind string,
	sourceRecordID string,
	lines []subledgerJournalLine,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	entry, pubID, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp,
		tenant,
		entryDate,
		memo,
		sourceKind,
		sourceRecordID,
		0,
		false,
		lines,
		nowUTC,
	)
	return entry, pubID, err
}

func postSubledgerJournalWithSourceInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entryDate DateOnly,
	memo string,
	sourceKind string,
	sourceRecordID string,
	sourcePublicID int64,
	hasSourcePublicID bool,
	lines []subledgerJournalLine,
	nowUTC time.Time,
	reversalNumber ...string,
) (*core.Record, int64, []*core.Record, map[string]*core.Record, error) {
	if len(lines) < 2 {
		return nil, 0, nil, nil, fmt.Errorf("%w: sub-ledger posting requires at least 2 journal lines", ErrInvalidDocument)
	}
	var debitSum, creditSum Cents
	vlines := make([]validatedLine, 0, len(lines))
	accountsByPubID := make(map[int64]*core.Record, len(lines))
	deltasByRecID := make(map[string]Cents, len(lines))
	accsByRecID := make(map[string]*core.Record, len(lines))
	orderedAccIDs := make([]string, 0, len(lines))
	for i, ln := range lines {
		if ln.account == nil || (ln.debit <= 0 && ln.credit <= 0) || (ln.debit > 0 && ln.credit > 0) {
			return nil, 0, nil, nil, fmt.Errorf("%w: invalid journal line %d", ErrInvalidDocument, i+1)
		}
		if ln.debit > MaxSafeCents || ln.credit > MaxSafeCents {
			return nil, 0, nil, nil, fmt.Errorf("%w: journal line %d amount out of range", ErrAmountRange, i+1)
		}
		var err error
		debitSum, err = debitSum.Add(Cents(ln.debit))
		if err != nil {
			return nil, 0, nil, nil, fmt.Errorf("%w: %v", ErrAmountRange, err)
		}
		creditSum, err = creditSum.Add(Cents(ln.credit))
		if err != nil {
			return nil, 0, nil, nil, fmt.Errorf("%w: %v", ErrAmountRange, err)
		}
		accPubID := int64(ln.account.GetFloat("public_id"))
		accountsByPubID[accPubID] = ln.account
		if _, seen := accsByRecID[ln.account.Id]; !seen {
			orderedAccIDs = append(orderedAccIDs, ln.account.Id)
		}
		accsByRecID[ln.account.Id] = ln.account
		lineDelta := Cents(ln.debit - ln.credit)
		if ln.account.GetString("normal_balance") == normalBalanceCredit {
			lineDelta = Cents(ln.credit - ln.debit)
		}
		nextDelta, err := deltasByRecID[ln.account.Id].Add(lineDelta)
		if err != nil {
			return nil, 0, nil, nil, fmt.Errorf("%w: %v", ErrAmountRange, err)
		}
		deltasByRecID[ln.account.Id] = nextDelta
		vlines = append(vlines, validatedLine{
			accountPublicID:  accPubID,
			debit:            Cents(ln.debit),
			credit:           Cents(ln.credit),
			memo:             ln.memo,
			contactRecordID:  ln.contact,
			classRecordID:    ln.class,
			locationRecordID: ln.location,
			fundRecordID:     ln.fund,
		})
	}
	if debitSum != creditSum || debitSum == 0 {
		return nil, 0, nil, nil, fmt.Errorf("%w: sub-ledger journal unbalanced (debit=%d credit=%d)", ErrUnbalanced, debitSum, creditSum)
	}

	jeCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	pubID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	var entryNo string
	if len(reversalNumber) > 0 {
		entryNo = reversalNumber[0]
	} else {
		entrySeq, err := NextSequence(txApp, JournalNumberScope(tenant.Company.Id))
		if err != nil {
			return nil, 0, nil, nil, err
		}
		entryNo = fmt.Sprintf("JE-%06d", entrySeq)
	}

	entry := core.NewRecord(jeCol)
	entry.Set("public_id", pubID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(entryDate))
	entry.Set("memo", memo)
	entry.Set("source_kind", sourceKind)
	entry.Set("source_id", sourceRecordID)
	if hasSourcePublicID {
		entry.Set("source_public_id", sourcePublicID)
		entry.Set("has_source_public_id", true)
	}
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		entry.Set("posted_by_user", tenant.Principal.ActorID)
	}
	entry.Set("revision", 1)
	if err := txApp.Save(entry); err != nil {
		return nil, 0, nil, nil, fmt.Errorf("save sub-ledger journal entry: %w", err)
	}
	// Only a posting can own an unlinked stock movement. A void uses the same source ID.
	if len(reversalNumber) == 0 {
		switch sourceKind {
		case "invoice", "credit_memo", salesReceiptSource, inventorySourceAdjustment:
			if err := attachStockMovementJournal(txApp, tenant.Company.Id, sourceKind, sourceRecordID, entry.Id); err != nil {
				return nil, 0, nil, nil, err
			}
		}
	}
	createdLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, entryDate, true, vlines, accountsByPubID)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	if err := stampSalesJournalFX(txApp, createdLines, lines); err != nil {
		return nil, 0, nil, nil, err
	}
	for _, accID := range orderedAccIDs {
		delta := deltasByRecID[accID]
		if delta == 0 {
			continue
		}
		acc := accsByRecID[accID]
		fresh, err := txApp.FindRecordById(CollectionAccounts, accID)
		if err == nil && fresh != nil {
			acc = fresh
		}
		cur, err := CentsFromRecord(acc.GetFloat("balance_cents"))
		if err != nil {
			return nil, 0, nil, nil, err
		}
		next, err := cur.Add(delta)
		if err != nil {
			return nil, 0, nil, nil, err
		}
		acc.Set("balance_cents", int64(next))
		if err := txApp.Save(acc); err != nil {
			return nil, 0, nil, nil, fmt.Errorf("update account %s balance: %w", accID, err)
		}
		accsByRecID[accID] = acc
	}
	return entry, pubID, createdLines, accsByRecID, nil
}

func writeSubledgerJournalPosted(txApp core.App, tenant *access.AuthorizedTenant, nowUTC time.Time, entry *core.Record) error {
	if entry.GetString("company") != tenant.Company.Id {
		return ErrJournalNotFound
	}
	lines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return err
	}
	accounts := loadAccountsForSnapshotBestEffort(txApp, tenant.Company.Id, lines)
	return writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snapshotJournalEntry(entry, lines, accounts))
}

func writeSubledgerJournalVoid(txApp core.App, tenant *access.AuthorizedTenant, nowUTC time.Time, original, reversal *core.Record,
	originalLines []*core.Record, accounts map[string]*core.Record,
) error {
	return writeAuditRow(txApp, tenant, nowUTC, auditActionVoided, original.Id, map[string]any{
		"original":          snapshotJournalEntry(original, originalLines, accounts),
		"reversal_entry_id": reversal.GetInt64("public_id"), "reversal_record_id": reversal.Id,
		"reversal_entry_no": reversal.GetString("entry_no"),
	})
}

func voidSubledgerJournalInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	origJournalID string,
	memo string,
	nowUTC time.Time,
) (*core.Record, error) {
	return voidSubledgerJournalAtInTx(txApp, tenant, origJournalID, memo, nowUTC, companyToday(tenant.Company, nowUTC))
}

func voidSubledgerJournalAtInTx(txApp core.App, tenant *access.AuthorizedTenant, origJournalID, memo string, nowUTC time.Time, voidDate DateOnly) (*core.Record, error) {
	orig, err := txApp.FindFirstRecordByFilter(CollectionJournalEntries, "company = {:company} && id = {:id}",
		dbx.Params{"company": tenant.Company.Id, "id": origJournalID})
	if err != nil {
		return nil, fmt.Errorf("load journal %s to void: %w", origJournalID, err)
	}
	if !orig.GetBool("is_posted") || orig.GetString("voided_at") != "" {
		return nil, fmt.Errorf("%w: only a posted, unvoided journal can be reversed", ErrJournalConflict)
	}
	lineRecs, err := loadJournalLines(txApp, tenant.Company.Id, orig.Id)
	if err != nil {
		return nil, err
	}
	if err := ensureLinesNotReconciled(txApp, tenant.Company.Id, lineRecs); err != nil {
		return nil, err
	}
	accounts, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, lineRecs, false)
	if err != nil {
		return nil, err
	}
	revLines := make([]subledgerJournalLine, 0, len(lineRecs))
	for _, lr := range lineRecs {
		acc := accounts[lr.GetString("account")]
		revLines = append(revLines, subledgerJournalLine{
			account:   acc,
			debit:     lr.GetInt64("credit_cents"),
			credit:    lr.GetInt64("debit_cents"),
			class:     lr.GetString("class"),
			location:  lr.GetString("location"),
			fund:      lr.GetString("fund"),
			memo:      lr.GetString("memo"),
			contact:   lr.GetString("contact"),
			taxAgency: lr.GetString("tax_agency"),
			fx: billPaymentFXLineMemo{
				currencyCode: lr.GetString("currency_code"), fxRate: lr.GetString("fx_rate"),
				foreignDebit: lr.GetInt64("foreign_credit_cents"), foreignCredit: lr.GetInt64("foreign_debit_cents"),
			},
		})
	}
	// The lock applies to the effective reversal date. Normal document voids
	// pass company-local today; opening balances pass their conversion date
	// while that period is open.
	if err := enforceCompanyLockDate(tenant.Company, voidDate); err != nil {
		return nil, err
	}
	number, err := nextReversalEntryNo(txApp, orig, nowUTC)
	if err != nil {
		return nil, err
	}
	revEntry, _, reversalLines, reversalAccounts, err := postSubledgerJournalWithSourceInTx(
		txApp,
		tenant,
		voidDate,
		memo,
		orig.GetString("source_kind"),
		orig.GetString("source_id"),
		int64(orig.GetFloat("source_public_id")),
		orig.GetBool("has_source_public_id"),
		revLines,
		nowUTC,
		number,
	)
	if err != nil {
		return nil, err
	}
	revEntry.Set("reverses_entry", orig.Id)
	if err := txApp.Save(revEntry); err != nil {
		return nil, err
	}
	orig.Set("voided_at", nowUTC)
	if id := staffUserID(tenant.Principal); id != "" {
		orig.Set("voided_by_user", id)
	}
	orig.Set("reversed_by_entry", revEntry.Id)
	orig.Set("revision", orig.GetInt("revision")+1)
	if err := txApp.Save(orig); err != nil {
		return nil, err
	}
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, revEntry.Id,
		snapshotJournalEntry(revEntry, reversalLines, reversalAccounts)); err != nil {
		return nil, err
	}
	if err := writeSubledgerJournalVoid(txApp, tenant, nowUTC, orig, revEntry, lineRecs, accounts); err != nil {
		return nil, err
	}
	return revEntry, nil
}

func enforceCompanyLockDate(company *core.Record, docDate DateOnly) error {
	lockStr := strings.TrimSpace(company.GetString("lock_date"))
	if lockStr == "" {
		return nil
	}
	if string(docDate) <= lockStr {
		if allowed, err := closedDateAllowed(company, docDate); allowed || err != nil {
			return err
		}
		return fmt.Errorf("%w: date %s is on or before lock_date %s", ErrPeriodLocked, string(docDate), lockStr)
	}
	return nil
}

// CreditMemoQuantity canonicalizes a credit memo quantity to four decimal places.
// refuseZero rejects a value that rounds to 0.0000, which the REST API does and
// the staff form does not. code is empty on success and otherwise one of
// required, number, min, max, or zero.
func CreditMemoQuantity(raw string, refuseZero bool) (canonical string, code string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "required"
	}
	if !creditMemoQtyPattern.MatchString(text) {
		return "", "number"
	}
	normalized := strings.TrimPrefix(text, "+")
	switch {
	case strings.HasPrefix(normalized, "."):
		normalized = "0" + normalized
	case strings.HasPrefix(normalized, "-."):
		normalized = "-0" + normalized[1:]
	}
	normalized = strings.TrimSuffix(normalized, ".")
	rat, ok := new(big.Rat).SetString(normalized)
	if !ok {
		return "", "number"
	}
	if rat.Cmp(big.NewRat(creditMemoQtyMin, 1)) < 0 {
		return "", "min"
	}
	if rat.Cmp(big.NewRat(creditMemoQtyMax, 1)) > 0 {
		return "", "max"
	}
	scaled := new(big.Rat).Mul(rat, big.NewRat(creditMemoQtyScale, 1))
	micros, ok := roundHalfAwayInt(scaled)
	if !ok || micros > creditMemoQtyMax*creditMemoQtyScale || micros < creditMemoQtyMin*creditMemoQtyScale {
		if rat.Sign() < 0 {
			return "", "min"
		}
		return "", "max"
	}
	if refuseZero && micros == 0 {
		return "", "zero"
	}
	return formatCreditMemoQuantity(micros), ""
}

// FormatCreditMemoQuantityMessage is the Laravel validation sentence for a
// CreditMemoQuantity code. attribute is the field name, such as lines.1.quantity.
func FormatCreditMemoQuantityMessage(attribute, code string) string {
	switch code {
	case "required":
		return "The " + attribute + " field is required."
	case "number":
		return "The " + attribute + " field must be a number."
	case "min":
		return "The " + attribute + " field must be at least -1000000."
	case "max":
		return "The " + attribute + " field must not be greater than 1000000."
	case "zero":
		return "The " + attribute + " must not be zero."
	default:
		return ""
	}
}

// CreditMemoPreTaxSubtotalCents sums quantity × unit price for lines whose
// quantities are already four-decimal canonical strings. Each line truncates
// toward zero, matching Laravel TaxCalculator::line.
func CreditMemoPreTaxSubtotalCents(lines []DocumentLineInput) (int64, error) {
	var total int64
	for _, ln := range lines {
		micros, err := creditMemoQuantityMicros(ln.Quantity)
		if err != nil {
			return 0, err
		}
		part, err := creditMemoLineSubtotal(micros, int64(ln.UnitPriceCents))
		if err != nil {
			return 0, err
		}
		sum, err := Cents(total).Add(Cents(part))
		if err != nil {
			return 0, err
		}
		total = int64(sum)
	}
	return total, nil
}

func creditMemoQuantityMicros(canonical string) (int64, error) {
	negative := strings.HasPrefix(canonical, "-")
	body := strings.TrimPrefix(canonical, "-")
	wholeText, fracText, ok := strings.Cut(body, ".")
	if !ok || len(fracText) != 4 {
		return 0, fmt.Errorf("%w: quantity %q is not canonical", ErrInvalidDocument, canonical)
	}
	whole, err := strconv.ParseInt(wholeText, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: quantity %q is not canonical", ErrInvalidDocument, canonical)
	}
	frac, err := strconv.ParseInt(fracText, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: quantity %q is not canonical", ErrInvalidDocument, canonical)
	}
	micros := whole*creditMemoQtyScale + frac
	if negative {
		micros = -micros
	}
	return micros, nil
}

func creditMemoLineSubtotal(micros, unitPrice int64) (int64, error) {
	if unitPrice < 0 || unitPrice > MaxSafeCents {
		return 0, ErrAmountRange
	}
	product := new(big.Int).Mul(big.NewInt(micros), big.NewInt(unitPrice))
	product.Quo(product, big.NewInt(creditMemoQtyScale))
	if !product.IsInt64() {
		return 0, ErrAmountRange
	}
	cents, err := NewCents(product.Int64())
	if err != nil {
		return 0, err
	}
	return int64(cents), nil
}

func formatCreditMemoQuantity(micros int64) string {
	sign := ""
	if micros < 0 {
		sign = "-"
		micros = -micros
	}
	return fmt.Sprintf("%s%d.%04d", sign, micros/creditMemoQtyScale, micros%creditMemoQtyScale)
}

func roundHalfAwayInt(scaled *big.Rat) (int64, bool) {
	quo, rem := new(big.Int), new(big.Int)
	quo.QuoRem(scaled.Num(), scaled.Denom(), rem)
	absRem := new(big.Int).Abs(rem)
	absRem.Lsh(absRem, 1)
	if absRem.Cmp(scaled.Denom()) >= 0 {
		if scaled.Sign() >= 0 {
			quo.Add(quo, big.NewInt(1))
		} else {
			quo.Sub(quo, big.NewInt(1))
		}
	}
	if !quo.IsInt64() {
		return 0, false
	}
	return quo.Int64(), true
}

func validateCreditMemoLinesInTx(txApp core.App, companyID string, inputs []DocumentLineInput) ([]validatedDocLine, Cents, Cents, Cents, error) {
	out := make([]validatedDocLine, 0, len(inputs))
	var subtotal, taxTotal Cents
	for i, ln := range inputs {
		acc, err := findCompanyAccount(txApp, companyID, ln.AccountID)
		if err != nil || acc == nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d account %d not found", ErrInvalidDocument, i+1, ln.AccountID)
		}
		canonical, code := CreditMemoQuantity(ln.Quantity, false)
		if code != "" {
			return nil, 0, 0, 0, fmt.Errorf("%w: %s", ErrInvalidDocument, FormatCreditMemoQuantityMessage(fmt.Sprintf("line %d quantity", i+1), code))
		}
		if ln.UnitPriceCents < 0 || int64(ln.UnitPriceCents) > MaxSafeCents {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d unit_price_cents out of range", ErrInvalidDocument, i+1)
		}
		if ln.LineTaxCents < -Cents(MaxSafeCents) || ln.LineTaxCents > Cents(MaxSafeCents) {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d line_tax_cents out of range", ErrInvalidDocument, i+1)
		}
		micros, err := creditMemoQuantityMicros(canonical)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		lineSubCents, err := creditMemoLineSubtotal(micros, int64(ln.UnitPriceCents))
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d amount overflow", ErrInvalidDocument, i+1)
		}
		lineSub := Cents(lineSubCents)
		if err := validateLineAdjustments(ln); err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		adjusted, err := applyLineAdjustments(lineSub, ln.LineDiscountCents, ln.LineDiscountPct, ln.LineMarkupCents, ln.LineMarkupPct)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		lineSub = adjusted.subtotal
		dimensions, err := resolveDocumentDimensions(txApp, companyID, ln)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d %v", ErrInvalidDocument, i+1, err)
		}
		lineTot, err := lineSub.Add(ln.LineTaxCents)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d total overflow", ErrInvalidDocument, i+1)
		}
		subtotal, err = subtotal.Add(lineSub)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: subtotal overflow", ErrInvalidDocument)
		}
		taxTotal, err = taxTotal.Add(ln.LineTaxCents)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: tax overflow", ErrInvalidDocument)
		}
		desc := strings.TrimSpace(ln.Description)
		if utf8.RuneCountInString(desc) > maxLongTextBytes {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d description too long", ErrInvalidDocument, i+1)
		}
		serviceDate, err := normalizeOptionalServiceDate(ln.ServiceDate)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d service_date must be a date", ErrInvalidDocument, i+1)
		}
		out = append(out, validatedDocLine{
			account:          acc,
			accountPubID:     ln.AccountID,
			description:      desc,
			serviceDate:      serviceDate,
			quantity:         canonical,
			unitPrice:        ln.UnitPriceCents,
			lineSubtotal:     lineSub,
			lineTax:          ln.LineTaxCents,
			lineTotal:        lineTot,
			lineOrder:        i,
			classRecordID:    dimensions.classRecordID,
			locationRecordID: dimensions.locationRecordID,
			fundRecordID:     dimensions.fundRecordID,
			classPubID:       dimensions.classPubID,
			locationPubID:    dimensions.locationPubID,
			fundPubID:        dimensions.fundPubID,
			discountCents:    adjusted.discount,
			discountPct:      adjusted.discountPct,
			markupCents:      adjusted.markup,
			markupPct:        adjusted.markupPct,
		})
	}
	grand, err := subtotal.Add(taxTotal)
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("%w: document total overflow", ErrInvalidDocument)
	}
	if grand <= 0 {
		return nil, 0, 0, 0, ErrCreditMemoTotal
	}
	return out, subtotal, taxTotal, grand, nil
}

type documentDimensions struct {
	classRecordID    string
	locationRecordID string
	fundRecordID     string
	classPubID       int64
	locationPubID    int64
	fundPubID        int64
}

// resolveDocumentDimensions validates a line's optional reporting dimensions
// against the same company and returns both the stored relation id and the
// caller-facing public id.
func resolveDocumentDimensions(txApp core.App, companyID string, ln DocumentLineInput) (documentDimensions, error) {
	var out documentDimensions
	for _, dimension := range []struct {
		name  string
		input int64
		recID *string
		pubID *int64
	}{
		{"class_id", ln.ClassID, &out.classRecordID, &out.classPubID},
		{"location_id", ln.LocationID, &out.locationRecordID, &out.locationPubID},
		{"fund_id", ln.FundID, &out.fundRecordID, &out.fundPubID},
	} {
		if dimension.input == 0 {
			continue
		}
		if dimension.input < 0 || dimension.input > MaxSafeCents {
			return out, fmt.Errorf("%s is out of range", dimension.name)
		}
		collection := CollectionClassifications
		switch dimension.name {
		case "location_id":
			collection = CollectionLocations
		case "fund_id":
			collection = CollectionFunds
		}
		rec, err := findCompanyRecordByPublicID(txApp, collection, companyID, dimension.input)
		if err != nil {
			return out, fmt.Errorf("%s %d was not found", dimension.name, dimension.input)
		}
		*dimension.recID = rec.Id
		*dimension.pubID = dimension.input
	}
	return out, nil
}

func normalizeOptionalServiceDate(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	parsed, err := ParseDateOnly(value)
	if err != nil {
		return "", err
	}
	return string(parsed), nil
}

func validateDocLinesInTx(txApp core.App, companyID string, inputs []DocumentLineInput, invoice bool) ([]validatedDocLine, Cents, Cents, Cents, error) {
	return validateDocLineTotals(txApp, companyID, inputs, invoice, false)
}

func validateDocLineTotals(txApp core.App, companyID string, inputs []DocumentLineInput, invoice, allowZero bool) ([]validatedDocLine, Cents, Cents, Cents, error) {
	out := make([]validatedDocLine, 0, len(inputs))
	var subtotal, taxTotal Cents
	for i, ln := range inputs {
		acc, err := findCompanyAccount(txApp, companyID, ln.AccountID)
		if err != nil || acc == nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d account %d not found", ErrInvalidDocument, i+1, ln.AccountID)
		}
		qtyStr := strings.TrimSpace(ln.Quantity)
		if qtyStr == "" {
			qtyStr = "1.0000"
		}
		if !positiveQtyPattern.MatchString(qtyStr) {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d invalid quantity %q", ErrInvalidDocument, i+1, qtyStr)
		}
		// A negative unit price is a discount or credit line, like Laravel's
		// InvoiceLineRules; the line still stores a signed subtotal and tax.
		if int64(ln.UnitPriceCents) < -MaxSafeCents || int64(ln.UnitPriceCents) > MaxSafeCents {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d unit_price_cents out of range", ErrInvalidDocument, i+1)
		}
		if int64(ln.LineTaxCents) < -MaxSafeCents || int64(ln.LineTaxCents) > MaxSafeCents {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d line_tax_cents out of range", ErrInvalidDocument, i+1)
		}
		dimensions, err := resolveDocumentDimensions(txApp, companyID, ln)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d %v", ErrInvalidDocument, i+1, err)
		}
		lineSub, err := ln.UnitPriceCents.MultiplyDecimal(qtyStr, RoundTowardZero)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d amount overflow", ErrInvalidDocument, i+1)
		}
		if err := validateLineAdjustments(ln); err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		adjusted, err := applyLineAdjustments(lineSub, ln.LineDiscountCents, ln.LineDiscountPct, ln.LineMarkupCents, ln.LineMarkupPct)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d: %v", ErrInvalidDocument, i+1, err)
		}
		lineSub = adjusted.subtotal
		lineTot, err := lineSub.Add(ln.LineTaxCents)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d total overflow", ErrInvalidDocument, i+1)
		}
		subtotal, err = subtotal.Add(lineSub)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: subtotal overflow", ErrInvalidDocument)
		}
		taxTotal, err = taxTotal.Add(ln.LineTaxCents)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: tax overflow", ErrInvalidDocument)
		}
		desc := strings.TrimSpace(ln.Description)
		if utf8.RuneCountInString(desc) > maxLongTextBytes {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d description too long", ErrInvalidDocument, i+1)
		}
		serviceDate, err := normalizeOptionalServiceDate(ln.ServiceDate)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("%w: line %d service_date must be a date", ErrInvalidDocument, i+1)
		}
		out = append(out, validatedDocLine{
			account:          acc,
			accountPubID:     ln.AccountID,
			description:      desc,
			serviceDate:      serviceDate,
			quantity:         qtyStr,
			unitPrice:        ln.UnitPriceCents,
			lineSubtotal:     lineSub,
			lineTax:          ln.LineTaxCents,
			lineTotal:        lineTot,
			lineOrder:        i,
			classRecordID:    dimensions.classRecordID,
			locationRecordID: dimensions.locationRecordID,
			fundRecordID:     dimensions.fundRecordID,
			classPubID:       dimensions.classPubID,
			locationPubID:    dimensions.locationPubID,
			fundPubID:        dimensions.fundPubID,
			discountCents:    adjusted.discount,
			discountPct:      adjusted.discountPct,
			markupCents:      adjusted.markup,
			markupPct:        adjusted.markupPct,
		})
	}
	grand, err := subtotal.Add(taxTotal)
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("%w: document total overflow", ErrInvalidDocument)
	}
	// Laravel's InvoiceLineRules checks the pre-tax subtotal, not the
	// tax-inclusive one: a net credit belongs in a credit memo. The poster's
	// own zero-total guard still applies to every document afterwards.
	if invoice && subtotal <= 0 {
		return nil, 0, 0, 0, ErrInvoiceTotal
	}
	if grand < 0 || (grand == 0 && !allowZero) {
		return nil, 0, 0, 0, fmt.Errorf("%w: document total must be positive", ErrInvalidDocument)
	}
	return out, subtotal, taxTotal, grand, nil
}

func saveDocLinesInTx(txApp core.App, companyID, collection, parentField, seqScope, parentID string, vlines []validatedDocLine) ([]DocumentLineResult, error) {
	col, err := txApp.FindCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	res := make([]DocumentLineResult, 0, len(vlines))
	for _, ln := range vlines {
		pubID, err := NextSequence(txApp, seqScope)
		if err != nil {
			return nil, err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set(parentField, parentID)
		rec.Set("account", ln.account.Id)
		rec.Set("description", ln.description)
		if col.Fields.GetByName("service_date") != nil {
			rec.Set("service_date", ln.serviceDate)
		}
		rec.Set("quantity", ln.quantity)
		rec.Set("unit_price_cents", int64(ln.unitPrice))
		rec.Set("line_subtotal_cents", int64(ln.lineSubtotal))
		rec.Set("line_tax_cents", int64(ln.lineTax))
		rec.Set("line_total_cents", int64(ln.lineTotal))
		rec.Set("line_order", ln.lineOrder)
		if col.Fields.GetByName("line_discount_cents") != nil {
			rec.Set("line_discount_cents", int64(ln.discountCents))
		}
		if col.Fields.GetByName("line_discount_pct") != nil && ln.discountPct != "" {
			rec.Set("line_discount_pct", ln.discountPct)
		}
		if col.Fields.GetByName("line_markup_cents") != nil {
			rec.Set("line_markup_cents", int64(ln.markupCents))
		}
		if col.Fields.GetByName("line_markup_pct") != nil && ln.markupPct != "" {
			rec.Set("line_markup_pct", ln.markupPct)
		}
		if col.Fields.GetByName("item") != nil && ln.itemRecordID != "" {
			rec.Set("item", ln.itemRecordID)
		}
		if col.Fields.GetByName("tax_code") != nil && ln.taxCodeRecordID != "" {
			rec.Set("tax_code", ln.taxCodeRecordID)
		}
		if col.Fields.GetByName("secondary_tax_code") != nil && ln.secondaryTaxRecord != "" {
			rec.Set("secondary_tax_code", ln.secondaryTaxRecord)
		}
		if col.Fields.GetByName("secondary_tax_cents") != nil {
			rec.Set("secondary_tax_cents", int64(ln.secondaryTax))
		}
		if col.Fields.GetByName("has_tax_override") != nil && ln.taxOverride != nil {
			rec.Set("has_tax_override", true)
			rec.Set("tax_override_cents", int64(*ln.taxOverride))
		}
		if col.Fields.GetByName("has_secondary_tax_override") != nil && ln.secondaryTaxOverride != nil {
			rec.Set("has_secondary_tax_override", true)
			rec.Set("secondary_tax_override_cents", int64(*ln.secondaryTaxOverride))
		}
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", ln.classRecordID},
			{"location", ln.locationRecordID},
			{"fund", ln.fundRecordID},
		} {
			if dimension.value != "" && col.Fields.GetByName(dimension.field) != nil {
				rec.Set(dimension.field, dimension.value)
			}
		}
		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("save %s: %w", collection, err)
		}
		res = append(res, DocumentLineResult{
			ID:                pubID,
			AccountID:         ln.accountPubID,
			Description:       ln.description,
			Quantity:          ln.quantity,
			UnitPriceCents:    ln.unitPrice,
			LineSubtotalCents: ln.lineSubtotal,
			LineTaxCents:      ln.lineTax,
			LineTotalCents:    ln.lineTotal,
			LineOrder:         ln.lineOrder,
			ServiceDate:       ln.serviceDate,
		})
	}
	return res, nil
}

func assignPaymentMethod(txApp core.App, companyID string, rec *core.Record, publicID int64) error {
	if publicID == 0 {
		rec.Set("payment_method", "")
		return nil
	}
	method, err := findCompanyRecordByPublicID(txApp, "payment_methods", companyID, publicID)
	if err != nil {
		return fmt.Errorf("%w: payment_method %d not found", ErrInvalidDocument, publicID)
	}
	rec.Set("payment_method", method.Id)
	return nil
}

func saveReceiptApplicationsInTx(txApp core.App, companyID, contactRecID, receiptRecID string, receiptAmount int64, apps []ReceiptApplicationInput, _ bool) error {
	if len(apps) == 0 {
		return nil
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionReceiptApplications)
	if err != nil {
		return err
	}
	var sum int64
	for _, a := range apps {
		if a.AmountCents <= 0 {
			return fmt.Errorf("%w: application amount must be positive", ErrInvalidDocument)
		}
		sum += int64(a.AmountCents)
		if sum > receiptAmount {
			return fmt.Errorf("%w: receipt applications exceed receipt amount", ErrInvalidDocument)
		}
		invRec, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, companyID, a.InvoiceID)
		if err != nil {
			return fmt.Errorf("%w: invoice %d not found", ErrInvalidDocument, a.InvoiceID)
		}
		if invRec.GetString("contact") != contactRecID {
			return fmt.Errorf("%w: invoice %d belongs to a different customer", ErrInvalidDocument, a.InvoiceID)
		}
		pubID, err := NextSequence(txApp, "receipt_applications.public_id")
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("customer_receipt", receiptRecID)
		rec.Set("invoice", invRec.Id)
		rec.Set("amount_cents", int64(a.AmountCents))
		if err := txApp.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func recomputeInvoicePaymentStateInTx(txApp core.App, companyID, invoiceRecID string) error {
	inv, err := txApp.FindRecordById(CollectionInvoices, invoiceRecID)
	if err != nil || inv.GetString("company") != companyID {
		return err
	}
	if isRecordSoftDeleted(inv) {
		return nil
	}
	var paid int64
	if err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(ra.amount_cents), 0)
		FROM ` + CollectionReceiptApplications + ` ra
		INNER JOIN ` + CollectionCustomerReceipts + ` cr ON cr.id = ra.customer_receipt
		WHERE ra.company = {:company}
		  AND ra.invoice = {:inv}
		  AND cr.status = 'posted'
		  AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)
	`).Bind(dbx.Params{"company": companyID, "inv": invoiceRecID}).Row(&paid); err != nil {
		return err
	}
	inv.Set("amount_paid_cents", paid)
	if inv.GetString("status") != "draft" && inv.GetString("status") != "voided" {
		updateSettlementStatus(inv)
	}
	return txApp.Save(inv)
}

func findCompanyRecordByPublicID(txApp core.App, collection, companyID string, publicID int64) (*core.Record, error) {
	if publicID < 1 {
		return nil, ErrDocumentNotFound
	}
	rec, err := txApp.FindFirstRecordByFilter(
		collection,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDocumentNotFound
		}
		return nil, err
	}
	if isRecordSoftDeleted(rec) {
		return nil, ErrDocumentNotFound
	}
	return rec, nil
}

func findCompanyContactByPublicID(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID < 1 {
		return nil, fmt.Errorf("%w: contact_id is required", ErrInvalidDocument)
	}
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: contact %d not found", ErrInvalidDocument, publicID)
		}
		return nil, err
	}
	return rec, nil
}

// stampDocumentVoid records when and by which staff member a source document
// was voided. API keys, integrations and workers have no staff actor, so their
// void leaves voided_by_user empty while still stamping the time.
func stampDocumentVoid(rec *core.Record, tenant *access.AuthorizedTenant, nowUTC time.Time) {
	if rec == nil {
		return
	}
	rec.Set("voided_at", nowUTC)
	if tenant == nil || tenant.Principal == nil || !tenant.Principal.IsStaff() {
		return
	}
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("voided_by_user", staffID)
	}
}

func writeDocumentAuditRow(txApp core.App, tenant *access.AuthorizedTenant, nowUTC time.Time, action, resourceType, resourceID string, payload map[string]any) error {
	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	return audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    resourceType,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         boundAuditPayload(payload),
	})
}

// percentOfCents applies a percentage exactly once, matching Laravel's
// round($subtotal * $pct / 100) rather than multiplying by the percentage and
// rounding twice.
func percentOfCents(base Cents, percent string) (Cents, error) {
	rate, err := parseFixedDecimal(percent)
	if err != nil {
		return 0, err
	}
	rate.Quo(rate, big.NewRat(100, 1))
	return base.scale(rate, RoundHalfAwayFromZero)
}

func loadInvoiceResultInTx(txApp core.App, companyID string, inv *core.Record) (InvoiceResult, error) {
	contactPubID := lookupRecordPublicID(txApp, CollectionContacts, inv.GetString("contact"))
	jePubID := lookupRecordPublicID(txApp, CollectionJournalEntries, inv.GetString("journal_entry"))
	lines, err := loadDocLinesInTx(txApp, companyID, CollectionInvoiceLines, "invoice", inv.Id)
	if err != nil {
		return InvoiceResult{}, err
	}
	return InvoiceResult{
		CurrencyCode:          inv.GetString("currency_code"),
		FXRate:                inv.GetString("fx_rate"),
		HomeTotalCents:        Cents(inv.GetInt64("home_total_cents")),
		ID:                    int64(inv.GetFloat("public_id")),
		RecordID:              inv.Id,
		ContactID:             contactPubID,
		SalesRepID:            lookupRecordPublicID(txApp, CollectionContacts, inv.GetString("sales_rep")),
		TermsID:               lookupRecordPublicID(txApp, "payment_terms", inv.GetString("terms")),
		InvoiceNo:             inv.GetString("invoice_no"),
		InvoiceDate:           inv.GetString("invoice_date"),
		DueDate:               inv.GetString("due_date"),
		Status:                inv.GetString("status"),
		SubtotalCents:         Cents(int64(inv.GetFloat("subtotal_cents"))),
		TaxCents:              Cents(int64(inv.GetFloat("tax_cents"))),
		TotalCents:            Cents(int64(inv.GetFloat("total_cents"))),
		AmountPaidCents:       Cents(inv.GetInt64("amount_paid_cents")),
		ReconciledCents:       Cents(inv.GetInt64("reconciled_cents")),
		BalanceCents:          Cents(documentOpenCents(inv)),
		Memo:                  inv.GetString("memo"),
		CustomerPO:            inv.GetString("customer_po"),
		FormStyleID:           lookupRecordPublicID(txApp, CollectionFormStyles, inv.GetString("form_style")),
		ShipDate:              inv.GetString("ship_date"),
		ShipVia:               inv.GetString("ship_via"),
		FOB:                   inv.GetString("fob"),
		TrackingNo:            inv.GetString("tracking_no"),
		CustomerMessage:       inv.GetString("customer_message"),
		DocumentDiscountPct:   inv.GetString("document_discount_pct"),
		DocumentDiscountCents: Cents(inv.GetInt64("document_discount_cents")),
		VoidedAt:              inv.GetString("voided_at"),
		JournalEntryID:        jePubID,
		Lines:                 lines,
		Updated:               inv.GetString("updated"),
	}, nil
}

func loadCreditMemoResultInTx(txApp core.App, companyID string, cm *core.Record) (CreditMemoResult, error) {
	contactPubID := lookupRecordPublicID(txApp, CollectionContacts, cm.GetString("contact"))
	jePubID := lookupRecordPublicID(txApp, CollectionJournalEntries, cm.GetString("journal_entry"))
	lines, err := loadDocLinesInTx(txApp, companyID, CollectionCreditMemoLines, "credit_memo", cm.Id)
	if err != nil {
		return CreditMemoResult{}, err
	}
	return CreditMemoResult{
		CurrencyCode:    cm.GetString("currency_code"),
		FXRate:          cm.GetString("fx_rate"),
		HomeTotalCents:  Cents(cm.GetInt64("home_total_cents")),
		ID:              int64(cm.GetFloat("public_id")),
		RecordID:        cm.Id,
		ContactID:       contactPubID,
		SalesRepID:      lookupRecordPublicID(txApp, CollectionContacts, cm.GetString("sales_rep")),
		CreditMemoNo:    cm.GetString("credit_memo_no"),
		CreditMemoDate:  cm.GetString("credit_memo_date"),
		Status:          cm.GetString("status"),
		SubtotalCents:   Cents(int64(cm.GetFloat("subtotal_cents"))),
		TaxCents:        Cents(int64(cm.GetFloat("tax_cents"))),
		TotalCents:      Cents(int64(cm.GetFloat("total_cents"))),
		Memo:            cm.GetString("memo"),
		CustomerMessage: cm.GetString("customer_message"),
		VoidedAt:        cm.GetString("voided_at"),
		JournalEntryID:  jePubID,
		Lines:           lines,
		Updated:         cm.GetString("updated"),
	}, nil
}

func loadCustomerReceiptResultInTx(txApp core.App, companyID string, rec *core.Record) (CustomerReceiptResult, error) {
	contactPubID := lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact"))
	depPubID := lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("deposit_to_account"))
	jePubID := lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry"))
	apps, err := txApp.FindRecordsByFilter(
		CollectionReceiptApplications,
		"company = {:company} && customer_receipt = {:rec}",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID, "rec": rec.Id},
	)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	appInputs := make([]ReceiptApplicationInput, 0, len(apps))
	for _, a := range apps {
		invoicePubID := lookupRecordPublicID(txApp, CollectionInvoices, a.GetString("invoice"))
		invoiceNo := ""
		if invoiceRec, err := txApp.FindRecordById(CollectionInvoices, a.GetString("invoice")); err == nil {
			invoiceNo = invoiceRec.GetString("invoice_no")
		}
		appInputs = append(appInputs, ReceiptApplicationInput{
			InvoiceID:   invoicePubID,
			InvoiceNo:   invoiceNo,
			AmountCents: Cents(int64(a.GetFloat("amount_cents"))),
		})
	}
	refunded, err := refundedCentsFor(txApp, companyID, "refunded_receipt", rec.Id)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	applied, err := receiptAppliedCents(txApp, companyID, rec.Id)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	unapplied := int64(rec.GetFloat("amount_cents")) - applied - refunded
	if unapplied < 0 {
		unapplied = 0
	}
	isRefund := strings.TrimSpace(rec.GetString("credit_memo")) != "" || strings.TrimSpace(rec.GetString("refunded_receipt")) != ""
	if isRefund {
		unapplied = 0
	}
	return CustomerReceiptResult{
		FundingAmountCents:  Cents(rec.GetInt64("funding_amount_cents")),
		FundingCurrencyCode: rec.GetString("funding_currency_code"),
		FundingFXRate:       rec.GetString("funding_fx_rate"),
		CurrencyCode:        rec.GetString("currency_code"),
		FXRate:              rec.GetString("fx_rate"),
		HomeAmountCents:     Cents(rec.GetInt64("home_amount_cents")),
		ID:                  int64(rec.GetFloat("public_id")),
		RecordID:            rec.Id,
		ContactID:           contactPubID,
		ReceiptNo:           rec.GetString("receipt_no"),
		ReceiptDate:         rec.GetString("receipt_date"),
		DepositToAccountID:  depPubID,
		PaymentMethodID:     lookupRecordPublicID(txApp, "payment_methods", rec.GetString("payment_method")),
		StripeSource:        rec.GetString("stripe_payment_intent_id") != "",
		Reference:           rec.GetString("reference"),
		AmountCents:         Cents(int64(rec.GetFloat("amount_cents"))),
		RefundedCents:       Cents(refunded),
		UnappliedCents:      Cents(unapplied),
		CreditMemoID:        lookupRecordPublicID(txApp, CollectionCreditMemos, rec.GetString("credit_memo")),
		RefundedReceiptID:   lookupRecordPublicID(txApp, CollectionCustomerReceipts, rec.GetString("refunded_receipt")),
		FromInvoiceID:       lookupRecordPublicID(txApp, CollectionInvoices, rec.GetString("from_invoice")),
		Memo:                rec.GetString("memo"),
		Status:              rec.GetString("status"),
		VoidedAt:            rec.GetString("voided_at"),
		JournalEntryID:      jePubID,
		Applications:        appInputs,
		Updated:             rec.GetString("updated"),
	}, nil
}

// ReadInvoice projects a stored invoice and its lines for a staff detail route.
// Authorization and company scoping happen in the caller.
func ReadInvoice(app core.App, inv *core.Record) (InvoiceResult, error) {
	return loadInvoiceResultInTx(app, inv.GetString("company"), inv)
}

// ReadCreditMemo projects a stored credit memo and its lines.
func ReadCreditMemo(app core.App, cm *core.Record) (CreditMemoResult, error) {
	return loadCreditMemoResultInTx(app, cm.GetString("company"), cm)
}

// ReadCustomerReceipt projects a stored customer receipt, its applications and
// refund totals.
func ReadCustomerReceipt(app core.App, rec *core.Record) (CustomerReceiptResult, error) {
	return loadCustomerReceiptResultInTx(app, rec.GetString("company"), rec)
}

func loadDocLinesInTx(txApp core.App, companyID, collection, parentField, parentID string) ([]DocumentLineResult, error) {
	recs, err := txApp.FindRecordsByFilter(
		collection,
		"company = {:company} && "+parentField+" = {:parent}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": companyID, "parent": parentID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]DocumentLineResult, 0, len(recs))
	for _, r := range recs {
		out = append(out, projectDocumentLine(txApp, r))
	}
	return out, nil
}

func projectDocumentLine(txApp core.App, r *core.Record) DocumentLineResult {
	out := DocumentLineResult{
		ID:                 int64(r.GetFloat("public_id")),
		AccountID:          lookupRecordPublicID(txApp, CollectionAccounts, r.GetString("account")),
		ItemID:             lookupRecordPublicID(txApp, CollectionItems, r.GetString("item")),
		TaxCodeID:          lookupRecordPublicID(txApp, CollectionTaxCodes, r.GetString("tax_code")),
		SecondaryTaxCodeID: lookupRecordPublicID(txApp, CollectionTaxCodes, r.GetString("secondary_tax_code")),
		ClassID:            lookupRecordPublicID(txApp, CollectionClassifications, r.GetString("class")),
		LocationID:         lookupRecordPublicID(txApp, CollectionLocations, r.GetString("location")),
		FundID:             lookupRecordPublicID(txApp, CollectionFunds, r.GetString("fund")),
		LineDiscountCents:  Cents(r.GetInt64("line_discount_cents")),
		LineDiscountPct:    r.GetString("line_discount_pct"),
		LineMarkupCents:    Cents(r.GetInt64("line_markup_cents")),
		LineMarkupPct:      r.GetString("line_markup_pct"),
		Description:        r.GetString("description"),
		ServiceDate:        r.GetString("service_date"),
		Quantity:           r.GetString("quantity"),
		UnitPriceCents:     Cents(int64(r.GetFloat("unit_price_cents"))),
		LineSubtotalCents:  Cents(int64(r.GetFloat("line_subtotal_cents"))),
		LineTaxCents:       Cents(int64(r.GetFloat("line_tax_cents"))),
		SecondaryTaxCents:  Cents(int64(r.GetFloat("secondary_tax_cents"))),
		LineTotalCents:     Cents(int64(r.GetFloat("line_total_cents"))),
		LineOrder:          r.GetInt("line_order"),
	}
	if r.GetBool("has_tax_override") {
		value := Cents(r.GetInt64("tax_override_cents"))
		out.TaxOverrideCents = &value
	}
	if r.GetBool("has_secondary_tax_override") {
		value := Cents(r.GetInt64("secondary_tax_override_cents"))
		out.SecondaryTaxOverrideCents = &value
	}
	return out
}

func lookupRecordPublicID(txApp core.App, collection, recordID string) int64 {
	if recordID == "" {
		return 0
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil || rec == nil {
		return 0
	}
	return int64(rec.GetFloat("public_id"))
}
