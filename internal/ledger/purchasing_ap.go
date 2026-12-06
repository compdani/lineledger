package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

var purchasingAPAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionVendors},
	RequiredScopes: []string{"bills:write"},
}

// billPaymentAuthOptions is the machine scope for bill payments. Staff still
// need the vendors section; a key needs bill-payments:write, which
// purchases:write also satisfies.
var billPaymentAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionVendors},
	RequiredScopes: []string{"bill-payments:write"},
}

// reimbursementAuthOptions gates the employee-reimbursement screens. Laravel
// mounts reimbursements under the Employees section, not Vendors, even though
// they share the bills collection and BillPoster.
var reimbursementAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionEmployees},
	RequiredScopes: []string{"bills:write"},
}

// reimbursementPaymentAuthOptions gates paying a reimbursement. Laravel maps
// every bill-payments page to Vendors (Section::forRouteName), so entering a
// reimbursement (Employees) and paying it (Vendors) stay separate permissions.
var reimbursementPaymentAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionVendors},
	RequiredScopes: []string{"bill-payments:write"},
}

// requireReimbursementAccess makes staff hold the Employees section to create,
// edit, post, void or delete an employee reimbursement, whichever route or
// service function they arrive through: both kinds share one collection, and
// Laravel's bill form refuses a reimbursement (404). Payments stay under
// Vendors. API keys and workers have no sections; their scopes gate both
// kinds, like Laravel's v1 API.
func (s *Service) requireReimbursementAccess(txApp core.App, tenant *access.AuthorizedTenant, documentType string) error {
	if normalizedBillType(documentType) != "employee_reimbursement" || !tenant.Principal.IsStaff() {
		return nil
	}
	_, err := s.authorizer.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionEmployees},
	})
	return err
}

// BillInput creates (ID==0) or updates a draft vendor/reimbursement bill (ID>0).
type BillInput struct {
	ID              int64               `json:"id"`
	ContactID       int64               `json:"contact_id"`
	NewContactName  string              `json:"new_contact_name,omitempty"`
	BillType        string              `json:"bill_type"`
	BillNo          string              `json:"bill_no"`
	VendorReference string              `json:"vendor_reference"`
	BillDate        string              `json:"bill_date"`
	DueDate         string              `json:"due_date"`
	TermsID         int64               `json:"terms_id,omitempty"`
	Memo            string              `json:"memo"`
	CurrencyCode    string              `json:"currency_code,omitempty"`
	FXRate          string              `json:"fx_rate,omitempty"`
	PurchaseOrderID int64               `json:"purchase_order_id,omitempty"`
	IdempotencyKey  string              `json:"idempotency_key,omitempty"`
	Lines           []DocumentLineInput `json:"lines"`
}

// BillResult is the projection of one bill and its lines.
type BillResult struct {
	ID              int64                `json:"id"`
	RecordID        string               `json:"record_id,omitempty"`
	ContactID       int64                `json:"contact_id"`
	BillType        string               `json:"bill_type"`
	BillNo          string               `json:"bill_no"`
	VendorReference string               `json:"vendor_reference"`
	BillDate        string               `json:"bill_date"`
	DueDate         string               `json:"due_date"`
	TermsID         int64                `json:"terms_id,omitempty"`
	Status          string               `json:"status"`
	SubtotalCents   Cents                `json:"subtotal_cents"`
	TaxCents        Cents                `json:"tax_cents"`
	TotalCents      Cents                `json:"total_cents"`
	ReconciledCents Cents                `json:"reconciled_cents"`
	BalanceCents    Cents                `json:"balance_cents"`
	AmountPaidCents Cents                `json:"amount_paid_cents"`
	CurrencyCode    string               `json:"currency_code,omitempty"`
	FXRate          string               `json:"fx_rate,omitempty"`
	HomeTotalCents  *Cents               `json:"home_total_cents,omitempty"`
	PurchaseOrderID int64                `json:"purchase_order_id,omitempty"`
	Memo            string               `json:"memo"`
	VoidedAt        string               `json:"voided_at,omitempty"`
	JournalEntryID  int64                `json:"journal_entry_id,omitempty"`
	Lines           []DocumentLineResult `json:"lines"`
	Updated         string               `json:"updated"`
	Replayed        bool                 `json:"replayed,omitempty"`
}

// BillPaymentApplicationInput specifies how much of a bill payment applies to a bill.
type BillPaymentApplicationInput struct {
	BillID      int64 `json:"bill_id"`
	AmountCents Cents `json:"amount_cents"`
}

// BillPaymentInput creates (ID==0) or updates a draft bill payment (ID>0).
type BillPaymentInput struct {
	ID                 int64                         `json:"id"`
	ContactID          int64                         `json:"contact_id"`
	PaymentType        string                        `json:"payment_type"`
	PaymentNo          string                        `json:"payment_no"`
	PaymentDate        string                        `json:"payment_date"`
	PaidFromAccountID  int64                         `json:"paid_from_account_id"`
	Reference          string                        `json:"reference"`
	AmountCents        Cents                         `json:"amount_cents"`
	FundingAmountCents Cents                         `json:"funding_amount_cents,omitempty"`
	CurrencyCode       string                        `json:"currency_code,omitempty"`
	FXRate             string                        `json:"fx_rate,omitempty"`
	IdempotencyKey     string                        `json:"idempotency_key,omitempty"`
	Memo               string                        `json:"memo"`
	PaymentMethodID    int64                         `json:"payment_method_id,omitempty"`
	Applications       []BillPaymentApplicationInput `json:"applications"`
}

// BillPaymentResult is the projection of one bill payment.
type BillPaymentResult struct {
	ID                  int64                         `json:"id"`
	ContactID           int64                         `json:"contact_id"`
	PaymentType         string                        `json:"payment_type"`
	PaymentNo           string                        `json:"payment_no"`
	PaymentDate         string                        `json:"payment_date"`
	PaidFromAccountID   int64                         `json:"paid_from_account_id"`
	Reference           string                        `json:"reference"`
	AmountCents         Cents                         `json:"amount_cents"`
	FundingAmountCents  Cents                         `json:"funding_amount_cents,omitempty"`
	FundingCurrencyCode string                        `json:"funding_currency_code,omitempty"`
	FundingFXRate       string                        `json:"funding_fx_rate,omitempty"`
	CurrencyCode        string                        `json:"currency_code,omitempty"`
	FXRate              string                        `json:"fx_rate,omitempty"`
	HomeAmountCents     *Cents                        `json:"home_amount_cents,omitempty"`
	Memo                string                        `json:"memo"`
	Status              string                        `json:"status"`
	PaymentMethodID     int64                         `json:"payment_method_id,omitempty"`
	JournalEntryID      int64                         `json:"journal_entry_id,omitempty"`
	Applications        []BillPaymentApplicationInput `json:"applications"`
	Updated             string                        `json:"updated"`
	Replayed            bool                          `json:"replayed,omitempty"`
}

// SaveBill creates or updates a draft bill and its lines in one transaction.
func (s *Service) SaveBill(ctx context.Context, actor *access.Principal, companyID string, input BillInput) (BillResult, error) {
	return s.saveBill(ctx, actor, companyID, input, purchasingAPAuthOptions, "BILL", "", false)
}

// SaveReimbursement creates or updates a draft employee reimbursement, gated by
// the Employees section. It reuses the bill storage and BillPoster paths.
func (s *Service) SaveReimbursement(ctx context.Context, actor *access.Principal, companyID string, input BillInput) (BillResult, error) {
	if normalizedBillType(input.BillType) != "employee_reimbursement" {
		return BillResult{}, fmt.Errorf("%w: a reimbursement must have bill_type employee_reimbursement", ErrInvalidDocument)
	}
	return s.saveBill(ctx, actor, companyID, input, reimbursementAuthOptions, "REIM", "employee_reimbursement", false)
}

func (s *Service) saveBill(ctx context.Context, actor *access.Principal, companyID string, input BillInput, authOptions access.CompanyAuthOptions, numberPrefix, requiredBillType string, skipReimbursementSection bool) (BillResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillResult{}, access.ErrInvalidActor
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return BillResult{}, fmt.Errorf("%w: invalid bill id", ErrInvalidDocument)
	}

	var out BillResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}

		if !skipReimbursementSection {
			if err := s.requireReimbursementAccess(txApp, tenant, normalizedBillType(input.BillType)); err != nil {
				return err
			}
		}
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[BillResult](
			txApp,
			tenant,
			opBillSave,
			input.IdempotencyKey,
			canonicalBillSavePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		billType := normalizedBillType(input.BillType)
		if billType != "vendor" && billType != "employee_reimbursement" {
			return fmt.Errorf("%w: unsupported bill_type %q", ErrInvalidDocument, billType)
		}
		if requiredBillType != "" && billType != requiredBillType {
			return fmt.Errorf("%w: unsupported bill_type %q", ErrInvalidDocument, billType)
		}
		billDate, err := ParseDateOnly(strings.TrimSpace(input.BillDate))
		if err != nil {
			return fmt.Errorf("%w: invalid bill_date", ErrInvalidDocument)
		}
		dueDate, termID, err := dueDateFromTerms(txApp, tenant.Company.Id, input.TermsID, billDate, input.DueDate)
		if err != nil {
			return err
		}
		if len(input.Lines) == 0 {
			return fmt.Errorf("%w: at least one bill line is required", ErrInvalidDocument)
		}

		var rec *core.Record
		var existingDraft *core.Record
		var pubID int64
		billNo := strings.TrimSpace(input.BillNo)
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			if isRecordSoftDeleted(rec) {
				return ErrDocumentNotFound
			}
			if requiredBillType != "" && rec.GetString("bill_type") != requiredBillType {
				return ErrDocumentNotFound
			}
			if !skipReimbursementSection {
				if err := s.requireReimbursementAccess(txApp, tenant, rec.GetString("bill_type")); err != nil {
					return ErrDocumentNotFound
				}
			}
			switch rec.GetString("status") {
			case "draft", "posted", "partial", "paid":
			case "voided":
				return fmt.Errorf("%w: a voided bill cannot be edited", ErrDocumentConflict)
			default:
				return fmt.Errorf("%w: only draft bills can be edited", ErrDocumentConflict)
			}
			existingDraft = rec
			pubID = int64(rec.GetFloat("public_id"))
			if billNo == "" {
				billNo = rec.GetString("bill_no")
			}
		}

		if strings.TrimSpace(input.NewContactName) != "" {
			if billType != "vendor" {
				return fmt.Errorf("%w: inline vendors are available on vendor bills", ErrInvalidDocument)
			}
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactVendor)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}

		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if billType == "vendor" && !contactRec.GetBool("is_vendor") {
			return fmt.Errorf("%w: contact %d is not a vendor", ErrInvalidDocument, input.ContactID)
		}
		if billType == "employee_reimbursement" && !contactRec.GetBool("is_employee") {
			return fmt.Errorf("%w: contact %d is not an employee", ErrInvalidDocument, input.ContactID)
		}

		storedCurrency, storedRate, effectiveCurrency, _, err := resolveBillCurrencyOnSave(
			tenant.Company,
			contactRec,
			existingDraft,
			input.CurrencyCode,
			input.FXRate,
		)
		if err != nil {
			return err
		}

		vlines, _, _, _, err := validateDocLinesInTx(txApp, tenant.Company.Id, input.Lines, false)
		if err != nil {
			return err
		}
		subtotal, taxTotal, grandTotal, err := prepareBillTaxes(txApp, tenant.Company.Id, input.Lines, vlines)
		if err != nil {
			return err
		}
		for i := range vlines {
			if i >= len(input.Lines) || input.Lines[i].ItemID == 0 {
				continue
			}
			itemID, err := resolveItemRecordID(txApp, tenant.Company.Id, input.Lines[i].ItemID)
			if err != nil {
				return err
			}
			vlines[i].itemRecordID = itemID
		}
		homeCurrency := normalizedCompanyHomeCurrency(tenant.Company)
		for i, ln := range vlines {
			if accountDeleted(ln.account) || !ln.account.GetBool("is_active") {
				return fmt.Errorf("%w: line %d account %d is unavailable", ErrInvalidDocument, i+1, ln.accountPubID)
			}
			if err := validateBillLineAccountCurrency(homeCurrency, effectiveCurrency, ln.account); err != nil {
				return err
			}
		}

		if input.ID == 0 {
			col, err := txApp.FindCollectionByNameOrId(CollectionBills)
			if err != nil {
				return err
			}
			pubID, err = NextSequence(txApp, quickBooksBillSeqScope)
			if err != nil {
				return err
			}
			if billNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":bill_no")
				if err != nil {
					return err
				}
				billNo = fmt.Sprintf("%s-%06d", numberPrefix, seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "draft")
			rec.Set("amount_paid_cents", 0)
			rec.Set("is_opening_balance", false)
			if input.PurchaseOrderID != 0 {
				order, err := findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, input.PurchaseOrderID)
				if err != nil || isRecordSoftDeleted(order) {
					return fmt.Errorf("%w: purchase_order_id %d was not found", ErrInvalidDocument, input.PurchaseOrderID)
				}
				rec.Set("purchase_order", order.Id)
			}
		}

		if rec.GetString("journal_entry") != "" {
			if err := ensureSavedBillTaxesOpen(txApp, tenant.Company.Id, rec); err != nil {
				return err
			}
		}

		rec.Set("contact", contactRec.Id)
		rec.Set("bill_type", billType)
		rec.Set("bill_no", billNo)
		rec.Set("vendor_reference", strings.TrimSpace(input.VendorReference))
		rec.Set("bill_date", string(billDate))
		rec.Set("due_date", string(dueDate))
		rec.Set("terms", termID)
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grandTotal))
		rec.Set("currency_code", storedCurrency)
		rec.Set("fx_rate", storedRate)
		rec.Set("has_home_total_cents", false)
		rec.Set("home_total_cents", int64(0))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		if err := saveObservedDocument(txApp, tenant, rec, "bill"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: bill_no %q already exists", ErrDocumentConflict, billNo)
			}
			return fmt.Errorf("save bill: %w", err)
		}

		if input.ID != 0 {
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionBillLines + " WHERE bill = {:bill}").
				Bind(dbx.Params{"bill": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear bill lines: %w", err)
			}
		}
		if _, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionBillLines, "bill", quickBooksBillLineSeqScope, rec.Id, vlines); err != nil {
			return err
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostPostedBillInTx(ctx, txApp, tenant, rec); err != nil {
				return err
			}
		}
		res, err := loadBillResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := res
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opBillSave, idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		out = res
		return nil
	})
	if txErr != nil {
		return BillResult{}, txErr
	}
	return out, nil
}

// PostBill posts a draft bill (DR line expense/asset accounts + DR tax, CR AP),
// supporting both home-currency bills and foreign-currency vendor bills with
// currency-specific AP control accounts, locked as-of stored rates or saved
// overrides without network calls, exact home+foreign balanced GL lines, and
// Laravel-compatible rounding-plug placement.
func (s *Service) PostBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) (BillResult, error) {
	return s.postBill(ctx, actor, companyID, billPublicID, purchasingAPAuthOptions, "")
}

// PostReimbursement posts a draft employee reimbursement. A posted
// reimbursement is reposted in place, like the bill poster.
func (s *Service) PostReimbursement(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) (BillResult, error) {
	return s.postBill(ctx, actor, companyID, billPublicID, reimbursementAuthOptions, "employee_reimbursement")
}

func (s *Service) postBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64, authOptions access.CompanyAuthOptions, requiredBillType string) (BillResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillResult{}, access.ErrInvalidActor
	}
	var out BillResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, billPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(bill) {
			return ErrDocumentNotFound
		}
		if requiredBillType != "" && bill.GetString("bill_type") != requiredBillType {
			return ErrDocumentNotFound
		}
		if err := s.requireReimbursementAccess(txApp, tenant, bill.GetString("bill_type")); err != nil {
			return ErrDocumentNotFound
		}
		if bill.GetString("status") == "voided" {
			return fmt.Errorf("%w: a voided bill cannot be posted", ErrDocumentConflict)
		}
		if strings.TrimSpace(bill.GetString("journal_entry")) != "" {
			if err := repostPostedBillInTx(ctx, txApp, tenant, bill); err != nil {
				return err
			}
			out, err = loadBillResultInTx(txApp, tenant.Company.Id, bill)
			return err
		}
		if bill.GetString("status") != "draft" {
			return fmt.Errorf("%w: bill %d is already %s", ErrDocumentConflict, billPublicID, bill.GetString("status"))
		}
		if err := postDraftBillInTx(ctx, txApp, tenant, bill); err != nil {
			return err
		}
		out, err = loadBillResultInTx(txApp, tenant.Company.Id, bill)
		return err
	})
	if txErr != nil {
		return BillResult{}, txErr
	}
	return out, nil
}

func postDraftBillInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, bill *core.Record) error {
	billDate, err := ParseDateOnly(bill.GetString("bill_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid bill_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, billDate); err != nil {
		return err
	}

	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := txApp.FindRecordsByFilter(
		CollectionBillLines,
		"company = {:company} && bill = {:bill}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "bill": bill.Id},
	)
	if err != nil {
		return err
	}
	if len(lineRecs) == 0 {
		return fmt.Errorf("%w: bill has no lines", ErrInvalidDocument)
	}

	plan, err := buildBillPostingPlanInTx(txApp, tenant.Company, book, bill, billDate, lineRecs)
	if err != nil {
		return err
	}

	nowUTC := time.Now().UTC()
	jeRec, jePubID, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp,
		tenant,
		billDate,
		"Bill "+bill.GetString("bill_no"),
		BillSourceKind,
		bill.Id,
		bill.GetInt64("public_id"),
		true,
		plan.jLines,
		nowUTC,
	)
	if err != nil {
		return err
	}
	if err := stampBillJournalFXInTx(txApp, tenant.Company.Id, jeRec.Id, plan); err != nil {
		return err
	}
	if err := billStockReceiptsInTx(txApp, tenant.Company, book, bill, lineRecs, plan, jeRec.Id); err != nil {
		return err
	}

	bill.Set("subtotal_cents", int64(plan.subtotalForeign))
	bill.Set("tax_cents", int64(plan.taxForeign))
	bill.Set("total_cents", int64(plan.totalForeign))
	if plan.isForeign {
		bill.Set("currency_code", plan.currencyCode)
		bill.Set("fx_rate", plan.fxRate)
		bill.Set("has_home_total_cents", true)
		bill.Set("home_total_cents", int64(plan.controlHome))
	} else {
		bill.Set("currency_code", "")
		bill.Set("fx_rate", "")
		bill.Set("has_home_total_cents", false)
		bill.Set("home_total_cents", int64(0))
	}
	bill.Set("status", "posted")
	bill.Set("journal_entry", jeRec.Id)
	bill.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		bill.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(bill); err != nil {
		return err
	}

	auditPayload := map[string]any{
		"bill_no":     bill.GetString("bill_no"),
		"bill_date":   string(billDate),
		"bill_type":   normalizedBillType(bill.GetString("bill_type")),
		"total_cents": int64(plan.totalForeign),
		"journal_id":  jePubID,
	}
	if plan.isForeign {
		auditPayload["currency_code"] = plan.currencyCode
		auditPayload["fx_rate"] = plan.fxRate
		auditPayload["home_total_cents"] = int64(plan.controlHome)
		auditPayload["ap_account_id"] = int64(plan.apAccount.GetFloat("public_id"))
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "bill.posted", "bill", bill.Id, auditPayload); err != nil {
		return err
	}
	return nil
}

// VoidBill voids an unpaid posted bill by posting an exact reversing journal
// entry that mirrors both home cents and any foreign-currency memo/rate/amounts.
func (s *Service) VoidBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) (BillResult, error) {
	return s.voidBill(ctx, actor, companyID, billPublicID, purchasingAPAuthOptions, "")
}

// VoidReimbursement voids an unpaid posted employee reimbursement.
func (s *Service) VoidReimbursement(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) (BillResult, error) {
	return s.voidBill(ctx, actor, companyID, billPublicID, reimbursementAuthOptions, "employee_reimbursement")
}

func (s *Service) voidBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64, authOptions access.CompanyAuthOptions, requiredBillType string) (BillResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillResult{}, access.ErrInvalidActor
	}
	var out BillResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, billPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(bill) {
			return ErrDocumentNotFound
		}
		if requiredBillType != "" && bill.GetString("bill_type") != requiredBillType {
			return ErrDocumentNotFound
		}
		if err := s.requireReimbursementAccess(txApp, tenant, bill.GetString("bill_type")); err != nil {
			return ErrDocumentNotFound
		}
		if bill.GetString("status") != "posted" {
			return fmt.Errorf("%w: bill %d in status %q cannot be voided", ErrDocumentConflict, billPublicID, bill.GetString("status"))
		}
		if err := ensureSavedBillTaxesOpen(txApp, tenant.Company.Id, bill); err != nil {
			return err
		}

		if int64(bill.GetFloat("amount_paid_cents")) != 0 {
			return fmt.Errorf("%w: void applied bill payments before voiding bill %d", ErrDocumentConflict, billPublicID)
		}
		livePaid, err := liveBillPaidCentsInTx(txApp, tenant.Company.Id, bill.Id)
		if err != nil {
			return err
		}
		if livePaid != 0 {
			return fmt.Errorf("%w: void applied bill payments before voiding bill %d", ErrDocumentConflict, billPublicID)
		}

		if err := reverseBillStockInTx(txApp, tenant.Company, bill); err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		var reversalPubID int64
		origJEID := strings.TrimSpace(bill.GetString("journal_entry"))
		if origJEID != "" {
			_, revPubID, err := voidBillJournalInTx(txApp, tenant, origJEID, "Void bill "+bill.GetString("bill_no"), nowUTC)
			if err != nil {
				return err
			}
			reversalPubID = revPubID
		}
		bill.Set("status", "voided")
		stampDocumentVoid(bill, tenant, nowUTC)
		if err := txApp.Save(bill); err != nil {
			return err
		}

		auditPayload := map[string]any{
			"bill_no":     bill.GetString("bill_no"),
			"total_cents": int64(bill.GetFloat("total_cents")),
		}
		if origJEID != "" {
			auditPayload["journal_id"] = lookupRecordPublicID(txApp, CollectionJournalEntries, origJEID)
		}
		if reversalPubID > 0 {
			auditPayload["reversal_journal_id"] = reversalPubID
		}
		if curr := strings.ToUpper(strings.TrimSpace(bill.GetString("currency_code"))); curr != "" {
			auditPayload["currency_code"] = curr
		}
		if fxRate := strings.TrimSpace(bill.GetString("fx_rate")); fxRate != "" {
			auditPayload["fx_rate"] = fxRate
		}
		if bill.GetBool("has_home_total_cents") {
			auditPayload["home_total_cents"] = int64(bill.GetFloat("home_total_cents"))
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "bill.voided", "bill", bill.Id, auditPayload); err != nil {
			return err
		}
		out, err = loadBillResultInTx(txApp, tenant.Company.Id, bill)
		return err
	})
	if txErr != nil {
		return BillResult{}, txErr
	}
	return out, nil
}

// DeleteDraftBill soft-deletes a draft bill and removes its lines. Posted
// bills are voided through VoidBill instead.
func (s *Service) DeleteDraftBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) error {
	return s.deleteDraftBill(ctx, actor, companyID, billPublicID, purchasingAPAuthOptions, "")
}

// DeleteDraftReimbursement soft-deletes a draft employee reimbursement.
func (s *Service) DeleteDraftReimbursement(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) error {
	return s.deleteDraftBill(ctx, actor, companyID, billPublicID, reimbursementAuthOptions, "employee_reimbursement")
}

func (s *Service) deleteDraftBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64, authOptions access.CompanyAuthOptions, requiredBillType string) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, billPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(bill) {
			return ErrDocumentNotFound
		}
		if requiredBillType != "" && bill.GetString("bill_type") != requiredBillType {
			return ErrDocumentNotFound
		}
		if err := s.requireReimbursementAccess(txApp, tenant, bill.GetString("bill_type")); err != nil {
			return ErrDocumentNotFound
		}
		if bill.GetString("status") != "draft" || strings.TrimSpace(bill.GetString("journal_entry")) != "" {
			return fmt.Errorf("%w: only a draft bill can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionBillLines + " WHERE bill = {:bill}").
			Bind(dbx.Params{"bill": bill.Id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("delete bill lines: %w", err)
		}
		if err := WriteObservedDeletion(txApp, tenant, bill, "bill"); err != nil {
			return err
		}
		bill.Set("deleted_at", time.Now().UTC())
		return txApp.Save(bill)
	})
}

// SaveBillPayment creates (ID==0) or updates (ID>0) a draft bill payment with
// bill applications, supporting home-currency payments and fully-allocated
// foreign-currency vendor bill payments with strict account/bill currency checks.
func (s *Service) SaveBillPayment(ctx context.Context, actor *access.Principal, companyID string, input BillPaymentInput) (BillPaymentResult, error) {
	return s.saveBillPayment(ctx, actor, companyID, input, billPaymentAuthOptions, "")
}

// SaveReimbursementPayment creates or updates a draft payment for employee
// reimbursements, gated by the Employees section.
func (s *Service) SaveReimbursementPayment(ctx context.Context, actor *access.Principal, companyID string, input BillPaymentInput) (BillPaymentResult, error) {
	if normalizedBillType(input.PaymentType) != "employee_reimbursement" {
		return BillPaymentResult{}, fmt.Errorf("%w: a reimbursement payment must have payment_type employee_reimbursement", ErrInvalidDocument)
	}
	return s.saveBillPayment(ctx, actor, companyID, input, reimbursementPaymentAuthOptions, "employee_reimbursement")
}

func (s *Service) saveBillPayment(ctx context.Context, actor *access.Principal, companyID string, input BillPaymentInput, authOptions access.CompanyAuthOptions, requiredPaymentType string) (BillPaymentResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillPaymentResult{}, access.ErrInvalidActor
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return BillPaymentResult{}, fmt.Errorf("%w: invalid bill payment id", ErrInvalidDocument)
	}

	var out BillPaymentResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillPaymentResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[BillPaymentResult](
			txApp,
			tenant,
			opBillPaymentSave,
			input.IdempotencyKey,
			canonicalBillPaymentSavePayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}
		if requiredPaymentType != "" && normalizedBillType(input.PaymentType) != requiredPaymentType {
			return fmt.Errorf("%w: unsupported payment_type %q", ErrInvalidDocument, input.PaymentType)
		}

		rec, err := saveBillPaymentInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		res, err := loadBillPaymentResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := res
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opBillPaymentSave, idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		out = res
		return nil
	})
	if txErr != nil {
		return BillPaymentResult{}, txErr
	}
	return out, nil
}

// PostBillPayment posts a draft bill payment (DR AP / Employee Reimbursements Payable,
// CR paid_from_account, plus realized exchange gain/loss on foreign vendor bill
// settlements) and applies allocations to open bills.
func (s *Service) PostBillPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64) (BillPaymentResult, error) {
	return s.postBillPayment(ctx, actor, companyID, paymentPublicID, billPaymentAuthOptions, "")
}

// PostReimbursementPayment posts a draft reimbursement payment.
func (s *Service) PostReimbursementPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64) (BillPaymentResult, error) {
	return s.postBillPayment(ctx, actor, companyID, paymentPublicID, reimbursementPaymentAuthOptions, "employee_reimbursement")
}

func (s *Service) postBillPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64, authOptions access.CompanyAuthOptions, requiredPaymentType string) (BillPaymentResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillPaymentResult{}, access.ErrInvalidActor
	}
	var out BillPaymentResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillPaymentResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionBillPayments, tenant.Company.Id, paymentPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		if requiredPaymentType != "" && rec.GetString("payment_type") != requiredPaymentType {
			return ErrDocumentNotFound
		}
		if _, err := postBillPaymentInTx(ctx, txApp, tenant, rec, billPaymentPostOptions{
			nowUTC: time.Now().UTC(),
		}); err != nil {
			return err
		}
		out, err = loadBillPaymentResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return BillPaymentResult{}, txErr
	}
	return out, nil
}

type billPaymentPostOptions struct {
	nowUTC             time.Time
	warnCheck          warningCheckResult
	writeJournalOutbox bool
}

type postedBillPaymentResult struct {
	PaymentRec              *core.Record
	PaymentPublicID         int64
	PaymentNo               string
	PaymentType             string
	JournalEntryRec         *core.Record
	JournalEntryPublicID    int64
	JournalEntryNo          string
	BankJournalLineRec      *core.Record
	BankJournalLinePublicID int64
	ContraJournalLineRec    *core.Record
	ContraJournalLinePubID  int64
	HomeAmountCents         Cents
	FXRate                  string
	RealizedFXCents         int64
	Applications            []BillPaymentApplicationInput
}

// saveBillPaymentInTx is the shared transaction primitive behind SaveBillPayment
// and the Banking RecordBankStatementLine bill-payment branch. Callers must
// authorize the actor for their respective domain before invoking it.
func saveBillPaymentInTx(txApp core.App, tenant *access.AuthorizedTenant, input BillPaymentInput) (*core.Record, error) {
	payType := normalizedBillType(input.PaymentType)
	if payType != "vendor" && payType != "employee_reimbursement" {
		return nil, fmt.Errorf("%w: unsupported payment_type %q", ErrInvalidDocument, payType)
	}
	payDate, err := ParseDateOnly(strings.TrimSpace(input.PaymentDate))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid payment_date", ErrInvalidDocument)
	}
	if input.AmountCents <= 0 || int64(input.AmountCents) > MaxSafeCents {
		return nil, fmt.Errorf("%w: payment amount must be positive", ErrInvalidDocument)
	}

	contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
	if err != nil {
		return nil, err
	}
	if isRecordSoftDeleted(contactRec) {
		return nil, fmt.Errorf("%w: contact %d not found", ErrInvalidDocument, input.ContactID)
	}
	if payType == "vendor" && !contactRec.GetBool("is_vendor") {
		return nil, fmt.Errorf("%w: contact %d is not a vendor", ErrInvalidDocument, input.ContactID)
	}
	if payType == "employee_reimbursement" && !contactRec.GetBool("is_employee") {
		return nil, fmt.Errorf("%w: contact %d is not an employee", ErrInvalidDocument, input.ContactID)
	}
	paidFrom, err := findCompanyAccount(txApp, tenant.Company.Id, input.PaidFromAccountID)
	if err != nil || paidFrom == nil {
		return nil, fmt.Errorf("%w: paid_from_account %d not found", ErrInvalidDocument, input.PaidFromAccountID)
	}
	if err := validateBillPaymentAccountInTx(tenant.Company, paidFrom); err != nil {
		return nil, err
	}

	var rec *core.Record
	var existingDraft *core.Record
	payNo := strings.TrimSpace(input.PaymentNo)
	if input.ID != 0 {
		rec, err = findCompanyRecordByPublicID(txApp, CollectionBillPayments, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
		if isRecordSoftDeleted(rec) {
			return nil, ErrDocumentNotFound
		}
		switch rec.GetString("status") {
		case "draft", "posted":
		case "voided":
			return nil, fmt.Errorf("%w: a voided payment cannot be edited", ErrDocumentConflict)
		default:
			return nil, fmt.Errorf("%w: only draft bill payments can be edited", ErrDocumentConflict)
		}
		existingDraft = rec
		if payNo == "" {
			payNo = rec.GetString("payment_no")
		}
		// Keep existing payment_type on draft edit (matching Laravel SaveBillPayment).
		payType = normalizedBillType(rec.GetString("payment_type"))
		if payType == "vendor" && !contactRec.GetBool("is_vendor") {
			return nil, fmt.Errorf("%w: contact %d is not a vendor", ErrInvalidDocument, input.ContactID)
		}
		if payType == "employee_reimbursement" && !contactRec.GetBool("is_employee") {
			return nil, fmt.Errorf("%w: contact %d is not an employee", ErrInvalidDocument, input.ContactID)
		}
	}

	storedCurrency, storedRate, effectiveCurrency, isForeign, err := resolveBillPaymentCurrencyOnSave(
		tenant.Company,
		contactRec,
		existingDraft,
		input.CurrencyCode,
		input.FXRate,
	)
	if err != nil {
		return nil, err
	}

	// Validate all applications BEFORE writing anything to bill_payments or
	// bill_payment_applications (matching Laravel SaveBillPayment).
	exceptPaymentID := ""
	var previousBillIDs []string
	if rec != nil && strings.TrimSpace(rec.GetString("journal_entry")) != "" {
		exceptPaymentID = rec.Id
		previousBillIDs, err = billPaymentApplicationBillIDs(txApp, tenant.Company.Id, rec.Id)
		if err != nil {
			return nil, err
		}
	}
	validatedApps, err := validateBillPaymentApplicationsForSaveInTx(
		txApp,
		tenant.Company,
		contactRec.Id,
		payType,
		effectiveCurrency,
		isForeign,
		input.AmountCents,
		input.Applications,
		exceptPaymentID,
	)
	if err != nil {
		return nil, err
	}

	if input.ID == 0 {
		col, err := txApp.FindCollectionByNameOrId(CollectionBillPayments)
		if err != nil {
			return nil, err
		}
		pubID, err := NextSequence(txApp, "bill_payments.public_id")
		if err != nil {
			return nil, err
		}
		if payNo == "" {
			seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":bill_payment_no")
			if err != nil {
				return nil, err
			}
			payNo = fmt.Sprintf("PAY-%06d", seq)
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("payment_type", payType)
		rec.Set("status", "draft")
	}

	if err := persistPaymentFunding(txApp, tenant.Company, rec, paidFrom, effectiveCurrency, input.FundingAmountCents); err != nil {
		return nil, err
	}

	rec.Set("contact", contactRec.Id)
	rec.Set("payment_no", payNo)
	rec.Set("payment_date", string(payDate))
	rec.Set("paid_from_account", paidFrom.Id)
	rec.Set("reference", strings.TrimSpace(input.Reference))
	rec.Set("amount_cents", int64(input.AmountCents))
	rec.Set("currency_code", storedCurrency)
	rec.Set("fx_rate", storedRate)
	rec.Set("has_home_amount_cents", false)
	rec.Set("home_amount_cents", int64(0))
	rec.Set("memo", strings.TrimSpace(input.Memo))
	if err := assignPaymentMethod(txApp, tenant.Company.Id, rec, input.PaymentMethodID); err != nil {
		return nil, err
	}
	if err := saveObservedDocument(txApp, tenant, rec, "bill_payment"); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: payment_no %q already exists", ErrDocumentConflict, payNo)
		}
		return nil, err
	}

	if input.ID != 0 {
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionBillPaymentApplications + " WHERE company = {:company} AND bill_payment = {:pay}").
			Bind(dbx.Params{"company": tenant.Company.Id, "pay": rec.Id}).Execute(); err != nil {
			return nil, fmt.Errorf("clear bill payment applications: %w", err)
		}
	}
	if err := writeBillPaymentApplicationsInTx(txApp, tenant.Company.Id, rec.Id, validatedApps); err != nil {
		return nil, err
	}
	if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
		if err := repostPostedBillPaymentInTx(context.Background(), txApp, tenant, rec, previousBillIDs); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

// postBillPaymentInTx is the shared transaction primitive behind PostBillPayment
// and the Banking RecordBankStatementLine bill-payment branch. It validates live
// bill open balances, currency/account/control-account parity, locks the stored
// payment FX rate (or honors a saved override) without network calls, computes
// carrying value and realized exchange gain/loss, posts a balanced source-linked
// journal entry (source_kind = "bill_payment", source_public_id = payment pubID),
// stamps foreign journal memos and bill_payments FX fields, updates bill paid
// amounts/statuses, and writes atomic audit/outbox rows.
func postBillPaymentInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	rec *core.Record,
	opts billPaymentPostOptions,
) (postedBillPaymentResult, error) {
	paymentPublicID := int64(rec.GetFloat("public_id"))
	if isRecordSoftDeleted(rec) {
		return postedBillPaymentResult{}, ErrDocumentNotFound
	}
	if rec.GetString("status") == "voided" {
		return postedBillPaymentResult{}, fmt.Errorf("%w: a voided payment cannot be posted", ErrDocumentConflict)
	}
	if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
		if err := repostPostedBillPaymentInTx(ctx, txApp, tenant, rec, nil); err != nil {
			return postedBillPaymentResult{}, err
		}
		return postedBillPaymentResult{PaymentRec: rec, PaymentPublicID: paymentPublicID}, nil
	}
	if rec.GetString("status") != "draft" {
		return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment %d is already %s", ErrDocumentConflict, paymentPublicID, rec.GetString("status"))
	}
	payDate, err := ParseDateOnly(rec.GetString("payment_date"))
	if err != nil {
		return postedBillPaymentResult{}, fmt.Errorf("%w: invalid payment_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, payDate); err != nil {
		return postedBillPaymentResult{}, err
	}

	payType := normalizedBillType(rec.GetString("payment_type"))
	if payType != "vendor" && payType != "employee_reimbursement" {
		return postedBillPaymentResult{}, fmt.Errorf("%w: unsupported payment_type %q", ErrInvalidDocument, payType)
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return postedBillPaymentResult{}, err
	}
	paidFrom := book.byID[rec.GetString("paid_from_account")]
	if err := validateBillPaymentAccountInTx(tenant.Company, paidFrom); err != nil {
		return postedBillPaymentResult{}, err
	}
	amount, err := CentsFromRecord(rec.GetFloat("amount_cents"))
	if err != nil || amount <= 0 {
		return postedBillPaymentResult{}, fmt.Errorf("%w: payment amount must be positive", ErrInvalidDocument)
	}

	var contactRec *core.Record
	if cid := strings.TrimSpace(rec.GetString("contact")); cid != "" {
		cRec, cErr := txApp.FindRecordById(CollectionContacts, cid)
		if cErr != nil || cRec.GetString("company") != tenant.Company.Id || isRecordSoftDeleted(cRec) {
			return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment contact is unavailable", ErrInvalidDocument)
		}
		contactRec = cRec
	} else {
		return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment contact is required", ErrInvalidDocument)
	}
	if payType == "vendor" && !contactRec.GetBool("is_vendor") {
		return postedBillPaymentResult{}, fmt.Errorf("%w: contact is not a vendor", ErrInvalidDocument)
	}
	if payType == "employee_reimbursement" && !contactRec.GetBool("is_employee") {
		return postedBillPaymentResult{}, fmt.Errorf("%w: contact is not an employee", ErrInvalidDocument)
	}

	homeCurrency := normalizedCompanyHomeCurrency(tenant.Company)
	rawPayCurr := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
	isForeign := rawPayCurr != "" && rawPayCurr != homeCurrency
	effectivePayCurr := homeCurrency
	if isForeign {
		effectivePayCurr = rawPayCurr
	}

	apps, err := txApp.FindRecordsByFilter(
		CollectionBillPaymentApplications,
		"company = {:company} && bill_payment = {:pay}",
		"public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "pay": rec.Id},
	)
	if err != nil {
		return postedBillPaymentResult{}, err
	}

	type pendingBillUpdate struct {
		billRec       *core.Record
		billPubID     int64
		billFXRate    string
		effectivePaid int64
		total         int64
		applied       int64
	}
	pendingByID := make(map[string]*pendingBillUpdate, len(apps))
	pendingOrder := make([]*pendingBillUpdate, 0, len(apps))
	resolvedApps := make([]billPaymentResolvedApp, 0, len(apps))
	appliedInputs := make([]BillPaymentApplicationInput, 0, len(apps))

	var totalApplied Cents
	for _, appRec := range apps {
		amt, amtErr := CentsFromRecord(appRec.GetFloat("amount_cents"))
		if amtErr != nil || amt <= 0 {
			return postedBillPaymentResult{}, fmt.Errorf("%w: application amount must be positive", ErrInvalidDocument)
		}
		totalApplied, err = totalApplied.Add(amt)
		if err != nil {
			return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment applications overflow", ErrAmountRange)
		}
		if totalApplied > amount {
			return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment applications exceed payment amount", ErrInvalidDocument)
		}

		billID := appRec.GetString("bill")
		pu, seen := pendingByID[billID]
		if !seen {
			billRec, findErr := txApp.FindRecordById(CollectionBills, billID)
			if findErr != nil || billRec.GetString("company") != tenant.Company.Id || isRecordSoftDeleted(billRec) {
				return postedBillPaymentResult{}, fmt.Errorf("%w: applied bill not found", ErrInvalidDocument)
			}
			if billRec.GetString("contact") != rec.GetString("contact") {
				return postedBillPaymentResult{}, fmt.Errorf("%w: applied bill belongs to a different payee", ErrInvalidDocument)
			}
			if normalizedBillType(billRec.GetString("bill_type")) != payType {
				return postedBillPaymentResult{}, fmt.Errorf("%w: bill %s cannot be paid by payment type %q", ErrInvalidDocument, billRec.GetString("bill_no"), payType)
			}
			var billFXRate string
			if isForeign {
				billFXRate, err = validateForeignBillForPayment(txApp, tenant.Company, billRec, effectivePayCurr)
				if err != nil {
					return postedBillPaymentResult{}, err
				}
			} else {
				if err := ensureBillIsHomeCurrencyForPayment(txApp, tenant.Company, billRec); err != nil {
					return postedBillPaymentResult{}, err
				}
			}
			st := billRec.GetString("status")
			if st != "posted" && st != "partial" {
				return postedBillPaymentResult{}, fmt.Errorf("%w: bill %s in status %q cannot receive payment", ErrDocumentConflict, billRec.GetString("bill_no"), st)
			}
			openCents, effectivePaid, openErr := billOpenBalanceCentsInTx(txApp, tenant.Company.Id, billRec)
			if openErr != nil {
				return postedBillPaymentResult{}, openErr
			}
			if openCents <= 0 {
				return postedBillPaymentResult{}, fmt.Errorf("%w: bill %s has no remaining balance", ErrDocumentConflict, billRec.GetString("bill_no"))
			}
			total := int64(billRec.GetFloat("total_cents"))
			pu = &pendingBillUpdate{
				billRec:       billRec,
				billPubID:     int64(billRec.GetFloat("public_id")),
				billFXRate:    billFXRate,
				effectivePaid: effectivePaid,
				total:         total,
			}
			pendingByID[billID] = pu
			pendingOrder = append(pendingOrder, pu)
		}

		nextApplied, addErr := Cents(pu.applied).Add(amt)
		if addErr != nil {
			return postedBillPaymentResult{}, fmt.Errorf("%w: bill application overflow", ErrAmountRange)
		}
		remaining := pu.total - pu.effectivePaid - pu.billRec.GetInt64("reconciled_cents")
		if int64(nextApplied) > remaining {
			return postedBillPaymentResult{}, fmt.Errorf("%w: application %d exceeds remaining balance %d on bill %s", ErrDocumentConflict, int64(nextApplied), remaining, pu.billRec.GetString("bill_no"))
		}
		pu.applied = int64(nextApplied)
		resolvedApps = append(resolvedApps, billPaymentResolvedApp{
			billRec:       pu.billRec,
			billPubID:     pu.billPubID,
			amountCents:   amt,
			billFXRate:    pu.billFXRate,
			effectivePaid: pu.effectivePaid,
			total:         pu.total,
		})
		appliedInputs = append(appliedInputs, BillPaymentApplicationInput{
			BillID:      pu.billPubID,
			AmountCents: amt,
		})
	}

	// Build & validate full posting plan (control account, rate lock, carrying
	// values, realized gain/loss account, home balance) BEFORE any writes!
	plan, err := buildBillPaymentPostingPlanInTx(
		txApp,
		tenant.Company,
		book,
		rec,
		contactRec,
		paidFrom,
		payType,
		payDate,
		amount,
		resolvedApps,
	)
	if err != nil {
		return postedBillPaymentResult{}, err
	}

	nowUTC := opts.nowUTC
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	payNo := rec.GetString("payment_no")
	jeRec, jePubID, createdLines, accountsByID, err := postSubledgerJournalWithSourceInTx(
		txApp,
		tenant,
		payDate,
		plan.entryMemo,
		BillPaymentSourceKind,
		rec.Id,
		paymentPublicID,
		true,
		plan.jLines,
		nowUTC,
	)
	if err != nil {
		return postedBillPaymentResult{}, err
	}

	// Stamp foreign memos before taking any journal audit snapshot so the audit
	// trail captures exact currency_code, fx_rate, and foreign amounts.
	if err := stampBillPaymentJournalFXInTx(txApp, createdLines, plan); err != nil {
		return postedBillPaymentResult{}, err
	}

	for _, pu := range pendingOrder {
		newPaid := pu.effectivePaid + pu.applied
		if newPaid > pu.total {
			newPaid = pu.total
		}
		pu.billRec.Set("amount_paid_cents", newPaid)
		updateSettlementStatus(pu.billRec)
		if err := txApp.Save(pu.billRec); err != nil {
			return postedBillPaymentResult{}, fmt.Errorf("update bill paid amount: %w", err)
		}
	}

	var (
		bankLineRec     *core.Record
		bankLinePubID   int64
		contraLineRec   *core.Record
		contraLinePubID int64
	)
	for _, jl := range createdLines {
		pubID, idErr := int64FromRecord(jl, "public_id")
		if idErr != nil {
			return postedBillPaymentResult{}, idErr
		}
		if jl.GetString("account") == paidFrom.Id && bankLineRec == nil {
			bankLineRec = jl
			bankLinePubID = pubID
		} else if jl.GetString("account") == plan.controlAcc.Id && contraLineRec == nil {
			contraLineRec = jl
			contraLinePubID = pubID
		}
	}
	if bankLineRec == nil || contraLineRec == nil {
		return postedBillPaymentResult{}, fmt.Errorf("%w: bill payment journal entry missing bank or payable line", ErrInvalidDocument)
	}

	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if plan.isForeign {
		rec.Set("currency_code", plan.currencyCode)
		rec.Set("fx_rate", plan.fxRate)
		rec.Set("has_home_amount_cents", true)
		rec.Set("home_amount_cents", int64(plan.bankHome))
	} else {
		rec.Set("currency_code", "")
		rec.Set("fx_rate", "")
		rec.Set("has_home_amount_cents", false)
		rec.Set("home_amount_cents", int64(0))
	}
	if err := txApp.Save(rec); err != nil {
		return postedBillPaymentResult{}, err
	}

	bpAuditPayload := map[string]any{
		"payment_no":           payNo,
		"payment_date":         string(payDate),
		"payment_type":         payType,
		"contact_id":           lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
		"paid_from_account_id": int64(paidFrom.GetFloat("public_id")),
		"amount_cents":         int64(amount),
		"journal_id":           jePubID,
		"applications":         appliedInputs,
	}
	if plan.isForeign {
		bpAuditPayload["currency_code"] = plan.currencyCode
		bpAuditPayload["fx_rate"] = plan.fxRate
		bpAuditPayload["home_amount_cents"] = int64(plan.bankHome)
		bpAuditPayload["ap_account_id"] = int64(plan.controlAcc.GetFloat("public_id"))
		bpAuditPayload["realized_fx_gain_loss_cents"] = plan.realizedFXCents
		if plan.gainLossAcc != nil {
			bpAuditPayload["exchange_gain_loss_account_id"] = int64(plan.gainLossAcc.GetFloat("public_id"))
		}
	}
	attachWarningAudit(bpAuditPayload, opts.warnCheck)
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "bill_payment.posted", "bill_payment", rec.Id, bpAuditPayload); err != nil {
		return postedBillPaymentResult{}, err
	}

	postSnap := snapshotV1JournalEntry(jeRec, createdLines, accountsByID)
	attachWarningAudit(postSnap, opts.warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, jeRec.Id, postSnap); err != nil {
		return postedBillPaymentResult{}, err
	}
	if opts.writeJournalOutbox {
		outboxRes := Result{
			EntryID:  jePubID,
			EntryNo:  jeRec.GetString("entry_no"),
			Revision: 1,
			Posted:   true,
		}
		dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, tenant.Company.Id, jePubID)
		if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, jeRec, outboxRes, payDate); err != nil {
			return postedBillPaymentResult{}, err
		}
	}

	return postedBillPaymentResult{
		PaymentRec:              rec,
		PaymentPublicID:         paymentPublicID,
		PaymentNo:               payNo,
		PaymentType:             payType,
		JournalEntryRec:         jeRec,
		JournalEntryPublicID:    jePubID,
		JournalEntryNo:          jeRec.GetString("entry_no"),
		BankJournalLineRec:      bankLineRec,
		BankJournalLinePublicID: bankLinePubID,
		ContraJournalLineRec:    contraLineRec,
		ContraJournalLinePubID:  contraLinePubID,
		HomeAmountCents:         plan.bankHome,
		FXRate:                  plan.fxRate,
		RealizedFXCents:         plan.realizedFXCents,
		Applications:            appliedInputs,
	}, nil
}

// DeleteDraftBillPayment soft-deletes a draft payment and removes its
// applications. Posted payments are voided through VoidBillPayment instead.
func (s *Service) DeleteDraftBillPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, billPaymentAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionBillPayments, tenant.Company.Id, paymentPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		if rec.GetString("status") != "draft" || strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			return fmt.Errorf("%w: only a draft bill payment can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionBillPaymentApplications + " WHERE bill_payment = {:pay}").
			Bind(dbx.Params{"pay": rec.Id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("delete bill payment applications: %w", err)
		}
		if err := WriteObservedDeletion(txApp, tenant, rec, "bill_payment"); err != nil {
			return err
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

func normalizedBillType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "vendor"
	}
	return trimmed
}

func billControlAccount(book *accountBook, billType string) (*core.Record, error) {
	switch normalizedBillType(billType) {
	case "vendor":
		apAcc := resolveHomeSystemAccountBySubtype(book, "accounts_payable")
		if apAcc == nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidDocument, msgMissingSystemAP)
		}
		return apAcc, nil
	case "employee_reimbursement":
		reimbAcc := book.employeeReimbursementsPayable()
		if reimbAcc == nil {
			return nil, fmt.Errorf("%w: this organization has no Employee Reimbursements Payable account", ErrInvalidDocument)
		}
		return reimbAcc, nil
	default:
		return nil, fmt.Errorf("%w: unsupported bill_type %q", ErrInvalidDocument, billType)
	}
}

func isRecordSoftDeleted(rec *core.Record) bool {
	if rec == nil {
		return true
	}
	return !rec.GetDateTime("deleted_at").IsZero() || strings.TrimSpace(rec.GetString("deleted_at")) != ""
}

func liveBillPaidCentsInTx(txApp core.App, companyID, billRecID string) (int64, error) {
	var livePaid int64
	if err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(bpa.amount_cents), 0)
		FROM ` + CollectionBillPaymentApplications + ` bpa
		INNER JOIN ` + CollectionBillPayments + ` bp ON bp.id = bpa.bill_payment
		WHERE bpa.company = {:company}
		  AND bpa.bill = {:bill}
		  AND bp.company = {:company}
		  AND bp.status = 'posted'
		  AND (bp.deleted_at = '' OR bp.deleted_at IS NULL)
	`).Bind(dbx.Params{"company": companyID, "bill": billRecID}).Row(&livePaid); err != nil {
		return 0, fmt.Errorf("compute live applied cents for bill %s: %w", billRecID, err)
	}
	return livePaid, nil
}

// billOpenBalanceCentsInTx mirrors Laravel BillPaymentPoster::openBalancesFor:
// effectivePaid = max(cached amount_paid_cents, live posted applications),
// open = max(0, total_cents - effectivePaid - reconciled_cents).
func billOpenBalanceCentsInTx(txApp core.App, companyID string, billRec *core.Record) (int64, int64, error) {
	total := int64(billRec.GetFloat("total_cents"))
	cachedPaid := int64(billRec.GetFloat("amount_paid_cents"))
	livePaid, err := liveBillPaidCentsInTx(txApp, companyID, billRec.Id)
	if err != nil {
		return 0, 0, err
	}
	effectivePaid := cachedPaid
	if livePaid > effectivePaid {
		effectivePaid = livePaid
	}
	open := total - effectivePaid - billRec.GetInt64("reconciled_cents")
	if open < 0 {
		open = 0
	}
	return open, effectivePaid, nil
}

// VoidBillPayment voids a posted bill payment by posting an exact reversing
// journal entry (mirroring both home cents and any foreign-currency memos/rates,
// including realized exchange gain/loss), marking the payment voided while
// preserving its historical applications, and recomputing affected bills from
// live posted applications.
func (s *Service) VoidBillPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64) (BillPaymentResult, error) {
	return s.voidBillPayment(ctx, actor, companyID, paymentPublicID, billPaymentAuthOptions, "")
}

// VoidReimbursementPayment voids a posted reimbursement payment.
func (s *Service) VoidReimbursementPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64) (BillPaymentResult, error) {
	return s.voidBillPayment(ctx, actor, companyID, paymentPublicID, reimbursementPaymentAuthOptions, "employee_reimbursement")
}

func (s *Service) voidBillPayment(ctx context.Context, actor *access.Principal, companyID string, paymentPublicID int64, authOptions access.CompanyAuthOptions, requiredPaymentType string) (BillPaymentResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillPaymentResult{}, access.ErrInvalidActor
	}
	var out BillPaymentResult
	txErr := s.runV1Tx(ctx, func(txApp core.App) error {
		out = BillPaymentResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionBillPayments, tenant.Company.Id, paymentPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		if requiredPaymentType != "" && rec.GetString("payment_type") != requiredPaymentType {
			return ErrDocumentNotFound
		}
		if rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: bill payment %d cannot be voided in status %q", ErrDocumentConflict, paymentPublicID, rec.GetString("status"))
		}

		apps, err := txApp.FindRecordsByFilter(
			CollectionBillPaymentApplications,
			"company = {:company} && bill_payment = {:pay}",
			"public_id",
			0,
			0,
			dbx.Params{"company": tenant.Company.Id, "pay": rec.Id},
		)
		if err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		var reversalPubID int64
		origJEID := strings.TrimSpace(rec.GetString("journal_entry"))
		if origJEID != "" {
			_, revPubID, err := voidBillJournalInTx(txApp, tenant, origJEID, "Void bill payment "+rec.GetString("payment_no"), nowUTC)
			if err != nil {
				return err
			}
			reversalPubID = revPubID
		}

		// Mark payment voided FIRST while preserving application history, then
		// recompute each distinct affected bill from live posted applications
		// (matching Laravel BillPaymentPoster::void()).
		rec.Set("status", "voided")
		rec.Set("voided_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			rec.Set("voided_by_user", staffID)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}

		seenBills := make(map[string]struct{}, len(apps))
		for _, appRec := range apps {
			billID := appRec.GetString("bill")
			if _, ok := seenBills[billID]; ok {
				continue
			}
			seenBills[billID] = struct{}{}
			if err := recomputeBillPaymentStateInTx(txApp, tenant.Company.Id, billID); err != nil {
				return err
			}
		}

		auditPayload := map[string]any{
			"payment_no":   rec.GetString("payment_no"),
			"amount_cents": int64(rec.GetFloat("amount_cents")),
		}
		if origJEID != "" {
			auditPayload["journal_id"] = lookupRecordPublicID(txApp, CollectionJournalEntries, origJEID)
		}
		if reversalPubID > 0 {
			auditPayload["reversal_journal_id"] = reversalPubID
		}
		if curr := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code"))); curr != "" {
			auditPayload["currency_code"] = curr
		}
		if fxRate := strings.TrimSpace(rec.GetString("fx_rate")); fxRate != "" {
			auditPayload["fx_rate"] = fxRate
		}
		if rec.GetBool("has_home_amount_cents") {
			auditPayload["home_amount_cents"] = int64(rec.GetFloat("home_amount_cents"))
		}
		if normalizedBillType(rec.GetString("payment_type")) == "vendor" {
			if err := billReconciliation.releaseInTx(ctx, txApp, tenant, rec.GetString("contact"), nowUTC); err != nil {
				return err
			}
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "bill_payment.voided", "bill_payment", rec.Id, auditPayload); err != nil {
			return err
		}
		out, err = loadBillPaymentResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return BillPaymentResult{}, txErr
	}
	return out, nil
}

type validatedBillPaymentApp struct {
	billRecID   string
	amountCents Cents
}

func validateBillPaymentApplicationsForSaveInTx(
	txApp core.App,
	company *core.Record,
	contactRecID string,
	payType string,
	effectiveCurrency string,
	isForeign bool,
	paymentAmount Cents,
	apps []BillPaymentApplicationInput,
	exceptPaymentID string,
) ([]validatedBillPaymentApp, error) {
	if len(apps) == 0 {
		return nil, nil
	}

	companyID := company.Id
	type seenBill struct {
		billRec   *core.Record
		openCents int64
		applied   Cents
	}
	byBillID := make(map[string]*seenBill, len(apps))
	validated := make([]validatedBillPaymentApp, 0, len(apps))
	var sum Cents

	for _, a := range apps {
		if a.AmountCents <= 0 || int64(a.AmountCents) > MaxSafeCents {
			return nil, fmt.Errorf("%w: application amount must be positive", ErrInvalidDocument)
		}
		var err error
		sum, err = sum.Add(a.AmountCents)
		if err != nil {
			return nil, fmt.Errorf("%w: bill payment applications overflow", ErrAmountRange)
		}
		if sum > paymentAmount {
			return nil, fmt.Errorf("%w: bill payment applications exceed payment amount", ErrInvalidDocument)
		}

		billRec, err := findCompanyRecordByPublicID(txApp, CollectionBills, companyID, a.BillID)
		if err != nil || isRecordSoftDeleted(billRec) {
			return nil, fmt.Errorf("%w: bill %d not found", ErrInvalidDocument, a.BillID)
		}
		sb, ok := byBillID[billRec.Id]
		if !ok {
			if billRec.GetString("contact") != contactRecID {
				return nil, fmt.Errorf("%w: bill %d belongs to a different payee", ErrInvalidDocument, a.BillID)
			}
			if normalizedBillType(billRec.GetString("bill_type")) != normalizedBillType(payType) {
				return nil, fmt.Errorf("%w: bill %d cannot be paid by payment type %q", ErrInvalidDocument, a.BillID, payType)
			}
			if isForeign {
				if _, err := validateForeignBillForPayment(txApp, company, billRec, effectiveCurrency); err != nil {
					return nil, err
				}
			} else {
				if err := ensureBillIsHomeCurrencyForPayment(txApp, company, billRec); err != nil {
					return nil, err
				}
			}
			st := billRec.GetString("status")
			if st != "posted" && st != "partial" && !(st == "paid" && exceptPaymentID != "") {
				return nil, fmt.Errorf("%w: bill %s in status %q cannot receive payment", ErrDocumentConflict, billRec.GetString("bill_no"), st)
			}
			openCents, _, openErr := billOpenBalanceCentsInTx(txApp, companyID, billRec)
			if openErr != nil {
				return nil, openErr
			}
			if exceptPaymentID != "" {
				own, ownErr := paymentAppliedToBill(txApp, exceptPaymentID, billRec.Id)
				if ownErr != nil {
					return nil, ownErr
				}
				openCents += own
			}
			if openCents <= 0 {
				return nil, fmt.Errorf("%w: bill %s has no remaining balance", ErrDocumentConflict, billRec.GetString("bill_no"))
			}
			sb = &seenBill{
				billRec:   billRec,
				openCents: openCents,
			}
			byBillID[billRec.Id] = sb
		}

		nextApplied, addErr := sb.applied.Add(a.AmountCents)
		if addErr != nil {
			return nil, fmt.Errorf("%w: bill application overflow", ErrAmountRange)
		}
		if int64(nextApplied) > sb.openCents {
			return nil, fmt.Errorf("%w: application %d exceeds remaining balance %d on bill %s", ErrDocumentConflict, int64(nextApplied), sb.openCents, sb.billRec.GetString("bill_no"))
		}
		sb.applied = nextApplied
		validated = append(validated, validatedBillPaymentApp{
			billRecID:   billRec.Id,
			amountCents: a.AmountCents,
		})
	}

	return validated, nil
}

func writeBillPaymentApplicationsInTx(txApp core.App, companyID, paymentRecID string, apps []validatedBillPaymentApp) error {
	if len(apps) == 0 {
		return nil
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionBillPaymentApplications)
	if err != nil {
		return err
	}
	for _, a := range apps {
		pubID, err := NextSequence(txApp, "bill_payment_applications.public_id")
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("bill_payment", paymentRecID)
		rec.Set("bill", a.billRecID)
		rec.Set("amount_cents", int64(a.amountCents))
		if err := txApp.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func recomputeBillPaymentStateInTx(txApp core.App, companyID, billRecID string) error {
	bill, err := txApp.FindRecordById(CollectionBills, billRecID)
	if err != nil || bill.GetString("company") != companyID {
		return err
	}
	if isRecordSoftDeleted(bill) {
		return nil
	}
	paid, err := liveBillPaidCentsInTx(txApp, companyID, billRecID)
	if err != nil {
		return err
	}
	bill.Set("amount_paid_cents", paid)
	if bill.GetString("status") != "draft" && bill.GetString("status") != "voided" {
		updateSettlementStatus(bill)
	}
	return txApp.Save(bill)
}

// ReadBill projects a stored bill/reimbursement by record. It is the read path
// for staff detail routes; the caller has already authorized the section and
// scoped the record to its company.
func ReadBill(app core.App, bill *core.Record) (BillResult, error) {
	return loadBillResultInTx(app, bill.GetString("company"), bill)
}

func loadBillResultInTx(txApp core.App, companyID string, bill *core.Record) (BillResult, error) {
	contactPubID := lookupRecordPublicID(txApp, CollectionContacts, bill.GetString("contact"))
	purchaseOrderID := lookupRecordPublicID(txApp, CollectionPurchaseOrders, bill.GetString("purchase_order"))
	jePubID := lookupRecordPublicID(txApp, CollectionJournalEntries, bill.GetString("journal_entry"))
	lines, err := loadDocLinesInTx(txApp, companyID, CollectionBillLines, "bill", bill.Id)
	if err != nil {
		return BillResult{}, err
	}
	var homeTotal *Cents
	if bill.GetBool("has_home_total_cents") {
		ht := Cents(int64(bill.GetFloat("home_total_cents")))
		homeTotal = &ht
	}
	return BillResult{
		ID:              int64(bill.GetFloat("public_id")),
		RecordID:        bill.Id,
		ContactID:       contactPubID,
		BillType:        bill.GetString("bill_type"),
		BillNo:          bill.GetString("bill_no"),
		VendorReference: bill.GetString("vendor_reference"),
		BillDate:        bill.GetString("bill_date"),
		DueDate:         bill.GetString("due_date"),
		TermsID:         lookupRecordPublicID(txApp, "payment_terms", bill.GetString("terms")),
		Status:          bill.GetString("status"),
		SubtotalCents:   Cents(int64(bill.GetFloat("subtotal_cents"))),
		TaxCents:        Cents(int64(bill.GetFloat("tax_cents"))),
		TotalCents:      Cents(int64(bill.GetFloat("total_cents"))),
		AmountPaidCents: Cents(bill.GetInt64("amount_paid_cents")),
		ReconciledCents: Cents(bill.GetInt64("reconciled_cents")),
		BalanceCents:    Cents(documentOpenCents(bill)),
		CurrencyCode:    strings.ToUpper(strings.TrimSpace(bill.GetString("currency_code"))),
		FXRate:          strings.TrimSpace(bill.GetString("fx_rate")),
		HomeTotalCents:  homeTotal,
		PurchaseOrderID: purchaseOrderID,
		Memo:            bill.GetString("memo"),
		VoidedAt:        bill.GetString("voided_at"),
		JournalEntryID:  jePubID,
		Lines:           lines,
		Updated:         bill.GetString("updated"),
	}, nil
}

func loadBillPaymentResultInTx(txApp core.App, companyID string, rec *core.Record) (BillPaymentResult, error) {
	contactPubID := lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact"))
	paidFromPubID := lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("paid_from_account"))
	jePubID := lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry"))
	apps, err := txApp.FindRecordsByFilter(
		CollectionBillPaymentApplications,
		"company = {:company} && bill_payment = {:pay}",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID, "pay": rec.Id},
	)
	if err != nil {
		return BillPaymentResult{}, err
	}
	appInputs := make([]BillPaymentApplicationInput, 0, len(apps))
	for _, a := range apps {
		appInputs = append(appInputs, BillPaymentApplicationInput{
			BillID:      lookupRecordPublicID(txApp, CollectionBills, a.GetString("bill")),
			AmountCents: Cents(int64(a.GetFloat("amount_cents"))),
		})
	}
	var homeAmt *Cents
	if rec.GetBool("has_home_amount_cents") {
		ha := Cents(int64(rec.GetFloat("home_amount_cents")))
		homeAmt = &ha
	}
	return BillPaymentResult{
		ID:                  int64(rec.GetFloat("public_id")),
		ContactID:           contactPubID,
		FundingAmountCents:  Cents(rec.GetInt64("funding_amount_cents")),
		FundingCurrencyCode: rec.GetString("funding_currency_code"),
		FundingFXRate:       rec.GetString("funding_fx_rate"),
		PaymentType:         rec.GetString("payment_type"),
		PaymentNo:           rec.GetString("payment_no"),
		PaymentDate:         rec.GetString("payment_date"),
		PaidFromAccountID:   paidFromPubID,
		Reference:           rec.GetString("reference"),
		AmountCents:         Cents(int64(rec.GetFloat("amount_cents"))),
		CurrencyCode:        strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code"))),
		FXRate:              strings.TrimSpace(rec.GetString("fx_rate")),
		HomeAmountCents:     homeAmt,
		Memo:                rec.GetString("memo"),
		Status:              rec.GetString("status"),
		PaymentMethodID:     lookupRecordPublicID(txApp, "payment_methods", rec.GetString("payment_method")),
		JournalEntryID:      jePubID,
		Applications:        appInputs,
		Updated:             rec.GetString("updated"),
	}, nil
}
