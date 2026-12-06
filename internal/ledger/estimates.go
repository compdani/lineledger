package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// Estimate statuses mirror app/Enums/EstimateStatus.php. Expired is derived at
// read time from a still-pending estimate whose expiry date has passed; it is
// never stored by the save path.
const (
	EstimateStatusPending   = "pending"
	EstimateStatusAccepted  = "accepted"
	EstimateStatusRejected  = "rejected"
	EstimateStatusConverted = "converted"
	EstimateStatusExpired   = "expired"
)

// estimateAuthOptions is the staff/machine scope for estimates. Estimates are
// non-posting sales documents, so they share the customers section with
// invoices and sales orders.
var estimateAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionCustomers},
	RequiredScopes: []string{"estimates:write"},
}

var estimateReadAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: estimateAuthOptions.AllowedAudiences,
	AllSections:      estimateAuthOptions.AllSections,
	RequiredScopes:   []string{"estimates:read"},
}

// EffectiveEstimateStatus matches Estimate::effectiveStatus: a pending quote
// past its expiry date displays as expired without changing the stored status.
// An accepted quote stays accepted past its date.
func EffectiveEstimateStatus(stored, expiresOn string, today DateOnly) string {
	if stored == EstimateStatusPending && strings.TrimSpace(expiresOn) != "" && expiresOn < string(today) {
		return EstimateStatusExpired
	}
	return stored
}

// EstimateCanConvert mirrors EstimateStatus::canConvert. QuickBooks allows
// converting an unaccepted quote, so pending and accepted qualify.
func EstimateCanConvert(status string) bool {
	return status == EstimateStatusPending || status == EstimateStatusAccepted
}

// EstimateIsEditable mirrors EstimateStatus::isEditable. Only a converted
// estimate is locked.
func EstimateIsEditable(stored string) bool {
	return stored != EstimateStatusConverted
}

// EstimateLineInput is one estimate line.
type EstimateLineInput struct {
	AccountID          int64  `json:"account_id"`
	Description        string `json:"description"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	ServiceDate        string `json:"service_date,omitempty"`
	LineDiscountCents  Cents  `json:"line_discount_cents,omitempty"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
}

// EstimateInput creates (ID==0) or replaces an estimate (ID>0). The stored
// status is never changed by a save; use AcceptEstimate or RejectEstimate.
type EstimateInput struct {
	ID              int64               `json:"id"`
	ContactID       int64               `json:"contact_id"`
	NewContactName  string              `json:"new_contact_name,omitempty"`
	SalesRepID      int64               `json:"sales_rep_id,omitempty"`
	EstimateNo      string              `json:"estimate_no"`
	EstimateDate    string              `json:"estimate_date"`
	ExpiresOn       string              `json:"expires_on,omitempty"`
	CustomerPO      string              `json:"customer_po,omitempty"`
	TermsID         int64               `json:"terms_id,omitempty"`
	Memo            string              `json:"memo"`
	CustomerMessage string              `json:"customer_message"`
	Lines           []EstimateLineInput `json:"lines"`
}

// EstimateLineResult is one stored estimate line.
type EstimateLineResult struct {
	ID                 int64  `json:"id"`
	RecordID           string `json:"-"`
	AccountID          int64  `json:"account_id"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	Description        string `json:"description"`
	ServiceDate        string `json:"service_date,omitempty"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	LineDiscountCents  Cents  `json:"line_discount_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineSubtotalCents  Cents  `json:"line_subtotal_cents"`
	LineTaxCents       Cents  `json:"line_tax_cents"`
	SecondaryTaxCents  Cents  `json:"secondary_tax_cents"`
	LineTotalCents     Cents  `json:"line_total_cents"`
	LineOrder          int    `json:"line_order"`
}

// EstimateResult is one estimate and its lines. Status is the stored value;
// EffectiveStatus overlays Expired at read time.
type EstimateResult struct {
	ID                    int64                `json:"id"`
	RecordID              string               `json:"record_id,omitempty"`
	ContactID             int64                `json:"contact_id"`
	ContactName           string               `json:"contact_name"`
	SalesRepID            int64                `json:"sales_rep_id,omitempty"`
	EstimateNo            string               `json:"estimate_no"`
	EstimateDate          string               `json:"estimate_date"`
	ExpiresOn             string               `json:"expires_on,omitempty"`
	TermsID               int64                `json:"terms_id,omitempty"`
	CustomerPO            string               `json:"customer_po"`
	Status                string               `json:"status"`
	EffectiveStatus       string               `json:"effective_status"`
	SubtotalCents         Cents                `json:"subtotal_cents"`
	TaxCents              Cents                `json:"tax_cents"`
	TotalCents            Cents                `json:"total_cents"`
	Memo                  string               `json:"memo"`
	CustomerMessage       string               `json:"customer_message"`
	ConvertedInvoiceID    int64                `json:"converted_invoice_id,omitempty"`
	ConvertedSalesOrderID int64                `json:"converted_sales_order_id,omitempty"`
	Lines                 []EstimateLineResult `json:"lines"`
	Updated               string               `json:"updated"`
}

// EstimateListFilter narrows the staff list. Status accepts a stored status or
// the derived "expired" value; Search matches the estimate number and customer
// display name.
type EstimateListFilter struct {
	Search string
	Status string
	Limit  int
}

type estimateStoredLine struct {
	recordID          string
	publicID          int64
	accountRecordID   string
	itemRecordID      string
	taxCodeRecordID   string
	secondaryRecordID string
	accountPublicID   int64
	itemPublicID      int64
	taxCodePublicID   int64
	secondaryPublicID int64
	classRecordID     string
	locationRecordID  string
	fundRecordID      string
	classPublicID     int64
	locationPublicID  int64
	fundPublicID      int64
	description       string
	serviceDate       string
	quantity          string
	unitPrice         Cents
	discountCents     Cents
	discountPct       string
	lineSubtotal      Cents
	lineTax           Cents
	secondaryTax      Cents
	lineTotal         Cents
	lineOrder         int
}

// SaveEstimate creates or replaces a non-posting estimate and recalculates its
// totals from the lines. Tax is computed per line on the discounted subtotal
// with the shared sales-tax helpers, and line amounts truncate toward zero the
// way TaxCalculator::line does.
func (s *Service) SaveEstimate(ctx context.Context, actor *access.Principal, companyID string, input EstimateInput) (EstimateResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return EstimateResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EstimateResult{}, err
		}
	}
	estimateDate, err := ParseDateOnly(strings.TrimSpace(input.EstimateDate))
	if err != nil {
		return EstimateResult{}, fmt.Errorf("%w: invalid estimate_date", ErrInvalidDocument)
	}
	expiresOn := strings.TrimSpace(input.ExpiresOn)
	if expiresOn != "" {
		parsed, err := ParseDateOnly(expiresOn)
		if err != nil {
			return EstimateResult{}, fmt.Errorf("%w: invalid expires_on", ErrInvalidDocument)
		}
		expiresOn = string(parsed)
	}
	if len(input.Lines) == 0 {
		return EstimateResult{}, fmt.Errorf("%w: at least one estimate line is required", ErrInvalidDocument)
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.CustomerPO)) > 100 {
		return EstimateResult{}, fmt.Errorf("%w: customer_po must be at most 100 characters", ErrInvalidDocument)
	}

	var out EstimateResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateAuthOptions)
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

		validated := make([]estimateStoredLine, 0, len(input.Lines))
		for i, ln := range input.Lines {
			line, err := validateEstimateLineInTx(txApp, tenant.Company.Id, i, ln)
			if err != nil {
				return err
			}
			validated = append(validated, line)
		}
		var subtotal, taxTotal, grand Cents
		for _, ln := range validated {
			subtotal, err = subtotal.Add(ln.lineSubtotal)
			if err != nil {
				return err
			}
			taxTotal, err = taxTotal.Add(ln.lineTax)
			if err != nil {
				return err
			}
			taxTotal, err = taxTotal.Add(ln.secondaryTax)
			if err != nil {
				return err
			}
		}
		grand, err = subtotal.Add(taxTotal)
		if err != nil {
			return err
		}

		var rec *core.Record
		estimateNo := strings.TrimSpace(input.EstimateNo)
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			if !EstimateIsEditable(rec.GetString("status")) {
				return fmt.Errorf("%w: a converted estimate cannot be edited", ErrDocumentConflict)
			}
			if estimateNo == "" {
				estimateNo = rec.GetString("estimate_no")
			}
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionEstimateLines + " WHERE estimate = {:estimate}").
				Bind(dbx.Params{"estimate": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear estimate lines: %w", err)
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionEstimates)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "estimates.public_id")
			if err != nil {
				return err
			}
			if estimateNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":estimate_no")
				if err != nil {
					return err
				}
				estimateNo = fmt.Sprintf("EST-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", EstimateStatusPending)
		}
		termID, err := optionalTermsRecordID(txApp, tenant.Company.Id, input.TermsID)
		if err != nil {
			return err
		}
		salesRepID, err := resolveSalesRepID(txApp, tenant.Company.Id, input.SalesRepID)
		if err != nil {
			return err
		}
		rec.Set("contact", contactRec.Id)
		rec.Set("sales_rep", salesRepID)
		rec.Set("terms", termID)
		rec.Set("estimate_no", estimateNo)
		rec.Set("estimate_date", string(estimateDate))
		rec.Set("expires_on", expiresOn)
		rec.Set("customer_po", strings.TrimSpace(input.CustomerPO))
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grand))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("customer_message", strings.TrimSpace(input.CustomerMessage))
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: estimate_no %q already exists", ErrDocumentConflict, estimateNo)
			}
			return fmt.Errorf("save estimate: %w", err)
		}
		if err := saveEstimateLinesInTx(txApp, tenant.Company.Id, rec.Id, validated); err != nil {
			return err
		}
		out, err = loadEstimateResultInTx(txApp, tenant.Company, rec, companyToday(tenant.Company, time.Now()))
		return err
	})
	if txErr != nil {
		return EstimateResult{}, txErr
	}
	return out, nil
}

// AcceptEstimate moves a pending estimate to accepted. Like the Laravel show
// action, any other status is a no-op.
func (s *Service) AcceptEstimate(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) (EstimateResult, error) {
	return s.setEstimateStatus(ctx, actor, companyID, estimatePublicID, EstimateStatusAccepted)
}

// RejectEstimate moves a pending or accepted estimate to rejected. Like the
// Laravel show action, any other status is a no-op.
func (s *Service) RejectEstimate(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) (EstimateResult, error) {
	return s.setEstimateStatus(ctx, actor, companyID, estimatePublicID, EstimateStatusRejected)
}

func (s *Service) setEstimateStatus(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64, status string) (EstimateResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return EstimateResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EstimateResult{}, err
		}
	}
	var out EstimateResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, estimatePublicID)
		if err != nil {
			return err
		}
		current := rec.GetString("status")
		switch status {
		case EstimateStatusAccepted:
			if current == EstimateStatusPending {
				rec.Set("status", EstimateStatusAccepted)
				if err := txApp.Save(rec); err != nil {
					return err
				}
			}
		case EstimateStatusRejected:
			if current == EstimateStatusPending || current == EstimateStatusAccepted {
				rec.Set("status", EstimateStatusRejected)
				if err := txApp.Save(rec); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%w: unsupported estimate status %q", ErrInvalidDocument, status)
		}
		out, err = loadEstimateResultInTx(txApp, tenant.Company, rec, companyToday(tenant.Company, time.Now()))
		return err
	})
	if txErr != nil {
		return EstimateResult{}, txErr
	}
	return out, nil
}

// DeleteEstimate soft-deletes an estimate. Its number stays taken, matching
// Laravel's SoftDeletes, and a converted estimate stays linked to the document
// it produced.
func (s *Service) DeleteEstimate(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, estimatePublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == EstimateStatusConverted {
			return fmt.Errorf("%w: a converted estimate cannot be deleted", ErrDocumentConflict)
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

// GetEstimate returns one estimate with its effective status.
func (s *Service) GetEstimate(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) (EstimateResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return EstimateResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EstimateResult{}, err
		}
	}
	var out EstimateResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateReadAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, estimatePublicID)
		if err != nil {
			return err
		}
		out, err = loadEstimateResultInTx(txApp, tenant.Company, rec, companyToday(tenant.Company, time.Now()))
		return err
	})
	if txErr != nil {
		return EstimateResult{}, txErr
	}
	return out, nil
}

// ListEstimates returns live estimates, newest estimate date first. The status
// filter accepts a stored status or the derived "expired" value; search matches
// the estimate number and customer name.
func (s *Service) ListEstimates(ctx context.Context, actor *access.Principal, companyID string, filter EstimateListFilter) ([]EstimateResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	limit := filter.Limit
	// A negative limit asks for every estimate: the staff list pages them itself.
	switch {
	case limit == 0:
		limit = 100
	case limit < 0:
		limit = math.MaxInt
	case limit > 500:
		limit = 500
	}
	var results []EstimateResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateReadAuthOptions)
		if err != nil {
			return err
		}
		today := companyToday(tenant.Company, time.Now())
		where := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		status := strings.TrimSpace(filter.Status)
		switch status {
		case "", "all":
		case EstimateStatusExpired:
			where += " && status = 'pending' && expires_on != '' && expires_on < {:today}"
			params["today"] = string(today)
		default:
			where += " && status = {:status}"
			params["status"] = status
		}
		recs, err := txApp.FindRecordsByFilter(CollectionEstimates, where, "-estimate_date,-public_id", 0, 0, params)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		search := strings.ToLower(strings.TrimSpace(filter.Search))
		results = make([]EstimateResult, 0, len(recs))
		for _, rec := range recs {
			if len(results) >= limit {
				break
			}
			result, err := loadEstimateResultInTx(txApp, tenant.Company, rec, today)
			if err != nil {
				return err
			}
			if search != "" &&
				!strings.Contains(strings.ToLower(result.EstimateNo), search) &&
				!strings.Contains(strings.ToLower(result.ContactName), search) {
				continue
			}
			results = append(results, result)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return results, nil
}

// ConvertEstimateToInvoice creates one draft invoice from an estimate, links
// the two records, and marks the estimate converted. The invoice is unposted:
// no GL entry exists until it is explicitly posted. Reuses SaveInvoice so
// numbering, line creation, and tax stay in one place.
func (s *Service) ConvertEstimateToInvoice(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return InvoiceResult{}, err
		}
	}
	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, estimatePublicID)
		if err != nil {
			return err
		}
		today := companyToday(tenant.Company, time.Now())
		if !EstimateCanConvert(EffectiveEstimateStatus(rec.GetString("status"), rec.GetString("expires_on"), today)) {
			return fmt.Errorf("%w: this estimate cannot be converted", ErrDocumentConflict)
		}
		stored, err := loadEstimateStoredLinesInTx(txApp, tenant.Company.Id, rec.Id)
		if err != nil {
			return err
		}
		lines := make([]DocumentLineInput, 0, len(stored))
		for _, ln := range stored {
			lines = append(lines, DocumentLineInput{
				AccountID:          ln.accountPublicID,
				Description:        ln.description,
				Quantity:           ln.quantity,
				UnitPriceCents:     ln.unitPrice,
				ItemID:             ln.itemPublicID,
				TaxCodeID:          ln.taxCodePublicID,
				SecondaryTaxCodeID: ln.secondaryPublicID,
				ClassID:            ln.classPublicID,
				LocationID:         ln.locationPublicID,
				FundID:             ln.fundPublicID,
				LineDiscountCents:  ln.discountCents,
				LineDiscountPct:    ln.discountPct,
			})
		}
		customerPO := strings.TrimSpace(rec.GetString("customer_po"))
		customerMessage := rec.GetString("customer_message")
		txService := NewServiceWithTaxCalculator(txApp, s.authorizer, s.taxCalculator)
		out, err = txService.SaveInvoice(ctx, actor, companyID, InvoiceInput{
			ContactID:       lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
			InvoiceNo:       "",
			InvoiceDate:     string(today),
			DueDate:         "",
			TermsID:         lookupRecordPublicID(txApp, "payment_terms", rec.GetString("terms")),
			Memo:            rec.GetString("memo"),
			CustomerPO:      &customerPO,
			CustomerMessage: &customerMessage,
			SalesRepID:      lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("sales_rep")),
			Lines:           lines,
		})
		if err != nil {
			return err
		}
		rec.Set("status", EstimateStatusConverted)
		rec.Set("converted_invoice", recordIDForPublicID(txApp, CollectionInvoices, out.ID))
		return txApp.Save(rec)
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

// ConvertEstimateToSalesOrder creates one open sales order from an estimate,
// links the two records, and marks the estimate converted. Conversion is
// terminal: an estimate can become an invoice or a sales order, not both.
// Reuses SaveSalesOrder so numbering, tax, and line creation stay in one place.
func (s *Service) ConvertEstimateToSalesOrder(ctx context.Context, actor *access.Principal, companyID string, estimatePublicID int64) (SalesOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return SalesOrderResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SalesOrderResult{}, err
		}
	}
	var out SalesOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, estimateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionEstimates, tenant.Company.Id, estimatePublicID)
		if err != nil {
			return err
		}
		today := companyToday(tenant.Company, time.Now())
		if !EstimateCanConvert(EffectiveEstimateStatus(rec.GetString("status"), rec.GetString("expires_on"), today)) {
			return fmt.Errorf("%w: this estimate cannot be converted", ErrDocumentConflict)
		}
		stored, err := loadEstimateStoredLinesInTx(txApp, tenant.Company.Id, rec.Id)
		if err != nil {
			return err
		}
		lines := make([]SalesOrderLineInput, 0, len(stored))
		for _, ln := range stored {
			lines = append(lines, SalesOrderLineInput{
				AccountID:          ln.accountPublicID,
				Description:        ln.description,
				Quantity:           ln.quantity,
				UnitPriceCents:     ln.unitPrice,
				ItemID:             ln.itemPublicID,
				TaxCodeID:          ln.taxCodePublicID,
				SecondaryTaxCodeID: ln.secondaryPublicID,
				ClassID:            ln.classPublicID,
				LocationID:         ln.locationPublicID,
				FundID:             ln.fundPublicID,
				LineDiscountCents:  ln.discountCents,
				LineDiscountPct:    ln.discountPct,
			})
		}
		txService := NewServiceWithTaxCalculator(txApp, s.authorizer, s.taxCalculator)
		out, err = txService.SaveSalesOrder(ctx, actor, companyID, SalesOrderInput{
			ContactID:       lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
			OrderNo:         "",
			OrderDate:       string(today),
			ExpectedDate:    "",
			Memo:            rec.GetString("memo"),
			CustomerMessage: rec.GetString("customer_message"),
			TermsID:         lookupRecordPublicID(txApp, "payment_terms", rec.GetString("terms")),
			SalesRepID:      lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("sales_rep")),
			Lines:           lines,
		})
		if err != nil {
			return err
		}
		rec.Set("status", EstimateStatusConverted)
		rec.Set("converted_sales_order", recordIDForPublicID(txApp, CollectionSalesOrders, out.ID))
		return txApp.Save(rec)
	})
	if txErr != nil {
		return SalesOrderResult{}, txErr
	}
	return out, nil
}

func validateEstimateLineInTx(txApp core.App, companyID string, index int, input EstimateLineInput) (estimateStoredLine, error) {
	acc, err := findCompanyAccount(txApp, companyID, input.AccountID)
	if err != nil || acc == nil {
		return estimateStoredLine{}, fmt.Errorf("%w: line %d account %d not found", ErrInvalidDocument, index+1, input.AccountID)
	}
	qty, err := canonicalEstimateQuantity(input.Quantity)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: invalid quantity %q", ErrInvalidDocument, input.Quantity)
	}
	gross, err := input.UnitPriceCents.MultiplyDecimal(qty, RoundTowardZero)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: estimate line amount overflow", ErrInvalidDocument)
	}
	discount, err := estimateLineDiscount(gross, input.LineDiscountCents, input.LineDiscountPct)
	if err != nil {
		return estimateStoredLine{}, err
	}
	subtotal := gross - discount

	var primaryCode, secondaryCode *core.Record
	var taxCodeRecordID, secondaryRecordID string
	if input.TaxCodeID != 0 {
		primaryCode, err = requireSalesTaxCode(txApp, companyID, input.TaxCodeID)
		if err != nil {
			return estimateStoredLine{}, err
		}
		taxCodeRecordID = primaryCode.Id
	}
	if input.SecondaryTaxCodeID != 0 {
		if input.SecondaryTaxCodeID == input.TaxCodeID {
			return estimateStoredLine{}, fmt.Errorf("%w: a line cannot use the same tax code twice", ErrInvalidDocument)
		}
		secondaryCode, err = requireSalesTaxCode(txApp, companyID, input.SecondaryTaxCodeID)
		if err != nil {
			return estimateStoredLine{}, err
		}
		secondaryRecordID = secondaryCode.Id
	}
	primary, err := taxForCode(subtotal, primaryCode)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: line %d tax: %v", ErrInvalidDocument, index+1, err)
	}
	secondary, err := taxForCode(subtotal, secondaryCode)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: line %d secondary tax: %v", ErrInvalidDocument, index+1, err)
	}
	combined, err := primary.Add(secondary)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: line %d tax overflow", ErrInvalidDocument, index+1)
	}
	total, err := subtotal.Add(combined)
	if err != nil {
		return estimateStoredLine{}, fmt.Errorf("%w: line %d total overflow", ErrInvalidDocument, index+1)
	}
	serviceDate := strings.TrimSpace(input.ServiceDate)
	if serviceDate != "" {
		parsed, err := ParseDateOnly(serviceDate)
		if err != nil {
			return estimateStoredLine{}, fmt.Errorf("%w: line %d has an invalid service_date", ErrInvalidDocument, index+1)
		}
		serviceDate = string(parsed)
	}
	itemRecordID, err := resolveItemRecordID(txApp, companyID, input.ItemID)
	if err != nil {
		return estimateStoredLine{}, err
	}
	dimensions, err := resolveDocumentDimensions(txApp, companyID, DocumentLineInput{
		ClassID: input.ClassID, LocationID: input.LocationID, FundID: input.FundID,
	})
	if err != nil {
		return estimateStoredLine{}, err
	}
	return estimateStoredLine{
		accountRecordID:   acc.Id,
		itemRecordID:      itemRecordID,
		taxCodeRecordID:   taxCodeRecordID,
		secondaryRecordID: secondaryRecordID,
		classRecordID:     dimensions.classRecordID,
		locationRecordID:  dimensions.locationRecordID,
		fundRecordID:      dimensions.fundRecordID,
		accountPublicID:   int64(acc.GetFloat("public_id")),
		itemPublicID:      input.ItemID,
		taxCodePublicID:   input.TaxCodeID,
		secondaryPublicID: input.SecondaryTaxCodeID,
		classPublicID:     dimensions.classPubID,
		locationPublicID:  dimensions.locationPubID,
		fundPublicID:      dimensions.fundPubID,
		description:       strings.TrimSpace(input.Description),
		serviceDate:       serviceDate,
		quantity:          qty,
		unitPrice:         input.UnitPriceCents,
		discountCents:     discount,
		discountPct:       strings.TrimSpace(input.LineDiscountPct),
		lineSubtotal:      subtotal,
		lineTax:           primary,
		secondaryTax:      secondary,
		lineTotal:         total,
		lineOrder:         index,
	}, nil
}

// estimateLineDiscount mirrors TaxCalculator::line: a percent wins over a
// fixed amount, and the result is clamped to [0, gross].
func estimateLineDiscount(gross, fixed Cents, percent string) (Cents, error) {
	if gross <= 0 {
		return 0, nil
	}
	var discount Cents
	pct := strings.TrimSpace(percent)
	if pct != "" {
		rate, err := parseFixedDecimal(pct)
		if err != nil {
			return 0, fmt.Errorf("%w: invalid line_discount_pct", ErrInvalidDocument)
		}
		// TaxCalculator takes the percentage off the gross and clamps the
		// result to [0, gross]; a percent above 100 discounts the whole line.
		fraction := new(big.Rat).Quo(rate, big.NewRat(100, 1))
		discount, err = gross.scale(fraction, RoundHalfAwayFromZero)
		if err != nil {
			return 0, err
		}
	} else {
		discount = fixed
	}
	if discount < 0 {
		discount = 0
	}
	if discount > gross {
		discount = gross
	}
	return discount, nil
}

func canonicalEstimateQuantity(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = "1"
	}
	scaled, err := scaleQty(trimmed)
	if err != nil || scaled < 0 || scaled > 1_000_000*10_000 {
		return "", fmt.Errorf("quantity out of range")
	}
	return formatQty4(scaled), nil
}

func saveEstimateLinesInTx(txApp core.App, companyID, estimateID string, lines []estimateStoredLine) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionEstimateLines)
	if err != nil {
		return err
	}
	for _, ln := range lines {
		pubID, err := NextSequence(txApp, "estimate_lines.public_id")
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("estimate", estimateID)
		rec.Set("account", ln.accountRecordID)
		rec.Set("item", ln.itemRecordID)
		rec.Set("description", ln.description)
		rec.Set("service_date", ln.serviceDate)
		rec.Set("quantity", ln.quantity)
		rec.Set("unit_price_cents", int64(ln.unitPrice))
		rec.Set("line_discount_cents", int64(ln.discountCents))
		rec.Set("line_discount_pct", ln.discountPct)
		rec.Set("tax_code", ln.taxCodeRecordID)
		rec.Set("secondary_tax_code", ln.secondaryRecordID)
		rec.Set("line_subtotal_cents", int64(ln.lineSubtotal))
		rec.Set("line_tax_cents", int64(ln.lineTax))
		rec.Set("secondary_tax_cents", int64(ln.secondaryTax))
		rec.Set("line_total_cents", int64(ln.lineTotal))
		rec.Set("line_order", ln.lineOrder)
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", ln.classRecordID},
			{"location", ln.locationRecordID},
			{"fund", ln.fundRecordID},
		} {
			if dimension.value != "" {
				rec.Set(dimension.field, dimension.value)
			}
		}
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("save estimate line: %w", err)
		}
	}
	return nil
}

func loadEstimateStoredLinesInTx(txApp core.App, companyID, estimateID string) ([]estimateStoredLine, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionEstimateLines,
		"company = {:company} && estimate = {:estimate}",
		"line_order,public_id",
		0, 0,
		dbx.Params{"company": companyID, "estimate": estimateID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]estimateStoredLine, 0, len(recs))
	for _, rec := range recs {
		out = append(out, estimateStoredLine{
			recordID:          rec.Id,
			publicID:          int64(rec.GetFloat("public_id")),
			accountPublicID:   lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("account")),
			itemPublicID:      lookupRecordPublicID(txApp, CollectionItems, rec.GetString("item")),
			taxCodePublicID:   lookupRecordPublicID(txApp, CollectionTaxCodes, rec.GetString("tax_code")),
			secondaryPublicID: lookupRecordPublicID(txApp, CollectionTaxCodes, rec.GetString("secondary_tax_code")),
			classPublicID:     lookupRecordPublicID(txApp, CollectionClassifications, rec.GetString("class")),
			locationPublicID:  lookupRecordPublicID(txApp, CollectionLocations, rec.GetString("location")),
			fundPublicID:      lookupRecordPublicID(txApp, CollectionFunds, rec.GetString("fund")),
			description:       rec.GetString("description"),
			serviceDate:       rec.GetString("service_date"),
			quantity:          rec.GetString("quantity"),
			unitPrice:         Cents(rec.GetFloat("unit_price_cents")),
			discountCents:     Cents(rec.GetFloat("line_discount_cents")),
			discountPct:       rec.GetString("line_discount_pct"),
			lineSubtotal:      Cents(rec.GetFloat("line_subtotal_cents")),
			lineTax:           Cents(rec.GetFloat("line_tax_cents")),
			secondaryTax:      Cents(rec.GetFloat("secondary_tax_cents")),
			lineTotal:         Cents(rec.GetFloat("line_total_cents")),
			lineOrder:         int(rec.GetFloat("line_order")),
		})
	}
	return out, nil
}

func loadEstimateResultInTx(txApp core.App, company *core.Record, rec *core.Record, today DateOnly) (EstimateResult, error) {
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil {
		return EstimateResult{}, err
	}
	stored, err := loadEstimateStoredLinesInTx(txApp, company.Id, rec.Id)
	if err != nil {
		return EstimateResult{}, err
	}
	lines := make([]EstimateLineResult, 0, len(stored))
	for _, ln := range stored {
		lines = append(lines, EstimateLineResult{
			ID:                 ln.publicID,
			RecordID:           ln.recordID,
			AccountID:          ln.accountPublicID,
			ItemID:             ln.itemPublicID,
			TaxCodeID:          ln.taxCodePublicID,
			SecondaryTaxCodeID: ln.secondaryPublicID,
			ClassID:            ln.classPublicID,
			LocationID:         ln.locationPublicID,
			FundID:             ln.fundPublicID,
			Description:        ln.description,
			ServiceDate:        ln.serviceDate,
			Quantity:           ln.quantity,
			UnitPriceCents:     ln.unitPrice,
			LineDiscountCents:  ln.discountCents,
			LineDiscountPct:    ln.discountPct,
			LineSubtotalCents:  ln.lineSubtotal,
			LineTaxCents:       ln.lineTax,
			SecondaryTaxCents:  ln.secondaryTax,
			LineTotalCents:     ln.lineTotal,
			LineOrder:          ln.lineOrder,
		})
	}
	status := rec.GetString("status")
	return EstimateResult{
		ID:                    int64(rec.GetFloat("public_id")),
		RecordID:              rec.Id,
		ContactID:             int64(contact.GetFloat("public_id")),
		ContactName:           contact.GetString("display_name"),
		SalesRepID:            lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("sales_rep")),
		EstimateNo:            rec.GetString("estimate_no"),
		EstimateDate:          rec.GetString("estimate_date"),
		ExpiresOn:             rec.GetString("expires_on"),
		TermsID:               lookupRecordPublicID(txApp, "payment_terms", rec.GetString("terms")),
		CustomerPO:            rec.GetString("customer_po"),
		Status:                status,
		EffectiveStatus:       EffectiveEstimateStatus(status, rec.GetString("expires_on"), today),
		SubtotalCents:         Cents(rec.GetFloat("subtotal_cents")),
		TaxCents:              Cents(rec.GetFloat("tax_cents")),
		TotalCents:            Cents(rec.GetFloat("total_cents")),
		Memo:                  rec.GetString("memo"),
		CustomerMessage:       rec.GetString("customer_message"),
		ConvertedInvoiceID:    lookupRecordPublicID(txApp, CollectionInvoices, rec.GetString("converted_invoice")),
		ConvertedSalesOrderID: lookupRecordPublicID(txApp, CollectionSalesOrders, rec.GetString("converted_sales_order")),
		Lines:                 lines,
		Updated:               rec.GetString("updated"),
	}, nil
}

func recordIDForPublicID(txApp core.App, collection string, publicID int64) string {
	if publicID <= 0 {
		return ""
	}
	rec, err := txApp.FindFirstRecordByFilter(collection, "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil || rec == nil {
		return ""
	}
	return rec.Id
}
