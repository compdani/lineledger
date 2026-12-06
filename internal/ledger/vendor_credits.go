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

// VendorCreditSourceKind is journal_entries.source_kind written on vendor
// credits and their reversals.
const VendorCreditSourceKind = "vendor_credit"

var vendorCreditAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionVendors},
	RequiredScopes: []string{"vendor-credits:write"},
}

// VendorCreditLineInput is one vendor-credit line. Item and tax code
// references are stored, and tax is calculated the way TaxCalculator::line
// does.
type VendorCreditLineInput struct {
	AccountID          int64  `json:"account_id"`
	Description        string `json:"description"`
	ServiceDate        string `json:"service_date"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineDiscountCents  Cents  `json:"line_discount_cents,omitempty"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
}

// VendorCreditInput creates (ID==0) or replaces a draft or posted vendor
// credit (ID>0). A posted credit is reposted in place.
type VendorCreditInput struct {
	ID             int64                   `json:"id"`
	ContactID      int64                   `json:"contact_id"`
	NewContactName string                  `json:"new_contact_name,omitempty"`
	VendorCreditNo string                  `json:"vendor_credit_no"`
	CreditDate     string                  `json:"vendor_credit_date"`
	CurrencyCode   string                  `json:"currency_code,omitempty"`
	FXRate         string                  `json:"fx_rate,omitempty"`
	Memo           string                  `json:"memo"`
	VendorMessage  string                  `json:"vendor_message"`
	IdempotencyKey string                  `json:"idempotency_key,omitempty"`
	Lines          []VendorCreditLineInput `json:"lines"`
}

// VendorCreditLineResult is one stored vendor-credit line.
type VendorCreditLineResult struct {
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
	LineSubtotalCents  Cents  `json:"line_subtotal_cents"`
	LineTaxCents       Cents  `json:"line_tax_cents"`
	SecondaryTaxCents  Cents  `json:"secondary_tax_cents"`
	LineTotalCents     Cents  `json:"line_total_cents"`
	LineOrder          int    `json:"line_order"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineDiscountCents  Cents  `json:"line_discount_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
}

// VendorCreditResult is one vendor credit and its lines.
type VendorCreditResult struct {
	ID             int64                    `json:"id"`
	RecordID       string                   `json:"-"`
	ContactID      int64                    `json:"contact_id"`
	VendorCreditNo string                   `json:"vendor_credit_no"`
	CreditDate     string                   `json:"vendor_credit_date"`
	Status         string                   `json:"status"`
	SubtotalCents  Cents                    `json:"subtotal_cents"`
	TaxCents       Cents                    `json:"tax_cents"`
	TotalCents     Cents                    `json:"total_cents"`
	CurrencyCode   string                   `json:"currency_code,omitempty"`
	FXRate         string                   `json:"fx_rate,omitempty"`
	HomeTotalCents *Cents                   `json:"home_total_cents,omitempty"`
	Memo           string                   `json:"memo"`
	VendorMessage  string                   `json:"vendor_message"`
	JournalEntryID int64                    `json:"journal_entry_id,omitempty"`
	PostedAt       string                   `json:"posted_at,omitempty"`
	VoidedAt       string                   `json:"voided_at,omitempty"`
	Lines          []VendorCreditLineResult `json:"lines"`
	Updated        string                   `json:"updated"`
	Replayed       bool                     `json:"replayed,omitempty"`
}

// ListVendorCredits returns every live vendor credit, newest first.
func (s *Service) ListVendorCredits(ctx context.Context, actor *access.Principal, companyID string) ([]VendorCreditResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	var out []VendorCreditResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(
			CollectionVendorCredits,
			"company = {:company} && deleted_at = ''",
			"-public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id},
		)
		if err != nil {
			return err
		}
		for _, rec := range records {
			res, err := loadVendorCreditResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, res)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if out == nil {
		out = []VendorCreditResult{}
	}
	return out, nil
}

// GetVendorCredit returns one live vendor credit.
func (s *Service) GetVendorCredit(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (VendorCreditResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return VendorCreditResult{}, access.ErrInvalidActor
	}
	var out VendorCreditResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionVendorCredits, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		out, err = loadVendorCreditResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return VendorCreditResult{}, txErr
	}
	return out, nil
}

// SaveVendorCredit creates or replaces a vendor credit. It does not post;
// callers decide whether to call PostVendorCredit. A posted credit is
// reposted in place.
func (s *Service) SaveVendorCredit(ctx context.Context, actor *access.Principal, companyID string, input VendorCreditInput) (VendorCreditResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return VendorCreditResult{}, access.ErrInvalidActor
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return VendorCreditResult{}, fmt.Errorf("%w: invalid vendor credit id", ErrInvalidDocument)
	}
	creditDate, err := ParseDateOnly(strings.TrimSpace(input.CreditDate))
	if err != nil {
		return VendorCreditResult{}, fmt.Errorf("%w: invalid vendor_credit_date", ErrInvalidDocument)
	}
	if len(input.Lines) == 0 {
		return VendorCreditResult{}, fmt.Errorf("%w: at least one vendor credit line is required", ErrInvalidDocument)
	}

	var out VendorCreditResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		payload := input
		payload.IdempotencyKey = ""
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[VendorCreditResult](
			txApp, tenant, "vendor_credit.save", input.IdempotencyKey, payload,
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
		if !contactRec.GetBool("is_vendor") {
			return fmt.Errorf("%w: contact %d is not a vendor", ErrInvalidDocument, input.ContactID)
		}

		var rec *core.Record
		vendorCreditNo := strings.TrimSpace(input.VendorCreditNo)
		existingVoid := false
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionVendorCredits, tenant.Company.Id, input.ID)
			if err != nil || isRecordSoftDeleted(rec) {
				return ErrDocumentNotFound
			}
			if rec.GetString("status") == "void" {
				existingVoid = true
			}
			if vendorCreditNo == "" {
				vendorCreditNo = rec.GetString("vendor_credit_no")
			}
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionVendorCreditLines + " WHERE vendor_credit = {:credit}").
				Bind(dbx.Params{"credit": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear vendor credit lines: %w", err)
			}
		}
		if existingVoid {
			return fmt.Errorf("%w: a voided vendor credit cannot be edited", ErrDocumentConflict)
		}

		vlines, lineMeta, err := vendorCreditLinesInTx(txApp, tenant.Company.Id, input.Lines)
		if err != nil {
			return err
		}
		var subtotal, taxTotal Cents
		for _, ln := range vlines {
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
		grand, err := subtotal.Add(taxTotal)
		if err != nil {
			return err
		}
		if grand <= 0 {
			return fmt.Errorf("%w: vendor credit total must be positive", ErrInvalidDocument)
		}

		currencyCode, fxRate := "", ""
		if input.ID == 0 {
			currencyCode, fxRate, err = resolveVendorCreditCurrency(txApp, tenant.Company, contactRec, nil, input.CurrencyCode, input.FXRate)
			if err != nil {
				return err
			}
		}

		if input.ID == 0 {
			col, err := txApp.FindCollectionByNameOrId(CollectionVendorCredits)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "vendor_credits.public_id")
			if err != nil {
				return err
			}
			if vendorCreditNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":vendor_credit_no")
				if err != nil {
					return err
				}
				vendorCreditNo = fmt.Sprintf("VC-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "draft")
			rec.Set("is_opening_balance", false)
		}

		if rec.GetString("journal_entry") != "" {
			if err := ensureVendorCreditTaxesOpen(txApp, tenant.Company.Id, rec, string(creditDate)); err != nil {
				return err
			}
		}

		rec.Set("contact", contactRec.Id)
		rec.Set("vendor_credit_no", vendorCreditNo)
		rec.Set("vendor_credit_date", string(creditDate))
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grand))
		if input.ID == 0 {
			rec.Set("currency_code", currencyCode)
			rec.Set("fx_rate", fxRate)
			rec.Set("has_home_total_cents", false)
			rec.Set("home_total_cents", int64(0))
		}
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("vendor_message", strings.TrimSpace(input.VendorMessage))
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: vendor_credit_no %q already exists", ErrDocumentConflict, vendorCreditNo)
			}
			return fmt.Errorf("save vendor credit: %w", err)
		}

		saved, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionVendorCreditLines, "vendor_credit", "vendor_credit_lines.public_id", rec.Id, vlines)
		if err != nil {
			return err
		}
		if len(saved) != len(lineMeta) {
			return fmt.Errorf("%w: vendor credit line count mismatch", ErrInvalidDocument)
		}
		lineRecs, err := txApp.FindRecordsByFilter(
			CollectionVendorCreditLines,
			"company = {:company} && vendor_credit = {:credit}",
			"line_order,public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "credit": rec.Id},
		)
		if err != nil {
			return err
		}
		for i := range lineRecs {
			if i >= len(lineMeta) {
				break
			}
			if lineMeta[i].serviceDate != "" {
				lineRecs[i].Set("service_date", lineMeta[i].serviceDate)
			}
			if err := txApp.Save(lineRecs[i]); err != nil {
				return err
			}
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := repostPostedVendorCreditInTx(txApp, tenant, rec); err != nil {
				return err
			}
		}
		out, err = loadVendorCreditResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, "vendor_credit.save", idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return VendorCreditResult{}, txErr
	}
	return out, nil
}

type vendorCreditLineMeta struct {
	serviceDate string
}

func vendorCreditLinesInTx(txApp core.App, companyID string, inputs []VendorCreditLineInput) ([]validatedDocLine, []vendorCreditLineMeta, error) {
	docLines := make([]DocumentLineInput, 0, len(inputs))
	meta := make([]vendorCreditLineMeta, 0, len(inputs))
	for _, ln := range inputs {
		qty, err := canonicalPositiveQty(ln.Quantity)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid quantity %q", ErrInvalidDocument, ln.Quantity)
		}
		serviceDate := strings.TrimSpace(ln.ServiceDate)
		if serviceDate != "" {
			parsed, err := ParseDateOnly(serviceDate)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: invalid service_date", ErrInvalidDocument)
			}
			serviceDate = string(parsed)
		}
		docLines = append(docLines, DocumentLineInput{
			AccountID: ln.AccountID, Description: ln.Description, Quantity: qty,
			UnitPriceCents: ln.UnitPriceCents, ItemID: ln.ItemID,
			TaxCodeID: ln.TaxCodeID, SecondaryTaxCodeID: ln.SecondaryTaxCodeID,
			ClassID: ln.ClassID, LocationID: ln.LocationID, FundID: ln.FundID,
			LineDiscountCents: ln.LineDiscountCents, LineDiscountPct: ln.LineDiscountPct,
		})
		meta = append(meta, vendorCreditLineMeta{serviceDate: serviceDate})
	}
	vlines, _, _, _, err := validateDocLinesInTx(txApp, companyID, docLines, false)
	if err != nil {
		return nil, nil, err
	}
	if _, _, _, err := prepareBillTaxes(txApp, companyID, docLines, vlines); err != nil {
		return nil, nil, err
	}
	for i := range vlines {
		if i >= len(inputs) || inputs[i].ItemID == 0 {
			continue
		}
		itemID, err := resolveItemRecordID(txApp, companyID, inputs[i].ItemID)
		if err != nil {
			return nil, nil, err
		}
		vlines[i].itemRecordID = itemID
	}
	if len(vlines) != len(meta) {
		return nil, nil, fmt.Errorf("%w: vendor credit line count mismatch", ErrInvalidDocument)
	}
	return vlines, meta, nil
}

func resolveVendorCreditCurrency(txApp core.App, company *core.Record, contact, existing *core.Record, inputCode, inputRate string) (string, string, error) {
	home := normalizedCompanyHomeCurrency(company)
	code := strings.ToUpper(strings.TrimSpace(inputCode))
	if code == "" {
		code = strings.ToUpper(strings.TrimSpace(contact.GetString("currency_code")))
	}
	if code == home {
		code = ""
	}
	if code == "" {
		if strings.TrimSpace(inputRate) != "" {
			return "", "", fmt.Errorf("%w: a home-currency vendor credit cannot set fx_rate", ErrInvalidDocument)
		}
		return "", "", nil
	}
	if !isoCurrencyCodePattern.MatchString(code) || !IsSelectableCurrency(code) {
		return "", "", fmt.Errorf("%w: vendor credit currency %q is not supported", ErrInvalidDocument, code)
	}
	rate := strings.TrimSpace(inputRate)
	if rate == "" && existing != nil && strings.EqualFold(strings.TrimSpace(existing.GetString("currency_code")), code) {
		rate = existing.GetString("fx_rate")
	}
	if rate != "" {
		normalized, ok := NormalizeFXRate(rate)
		if !ok {
			return "", "", fmt.Errorf("%w: %w: invalid vendor credit fx_rate %q", ErrInvalidDocument, ErrInvalidExchangeRate, rate)
		}
		rate = normalized
	}
	_ = txApp
	return code, rate, nil
}

func ensureVendorCreditTaxesOpen(txApp core.App, companyID string, credit *core.Record, date string) error {
	lines, err := loadDocLineRecords(txApp, companyID, CollectionVendorCreditLines, "vendor_credit", credit.Id)
	if err != nil {
		return err
	}
	return ensureTaxCodeRecordsOpen(txApp, companyID, documentTaxCodeIDs(lines), date)
}

// PostVendorCredit posts a draft vendor credit (DR AP, CR expense/inventory,
// CR recoverable tax). A posted credit is reposted in place.
func (s *Service) PostVendorCredit(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (VendorCreditResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return VendorCreditResult{}, access.ErrInvalidActor
	}
	var out VendorCreditResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionVendorCredits, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		switch rec.GetString("status") {
		case "void":
			return fmt.Errorf("%w: a voided vendor credit cannot be posted", ErrDocumentConflict)
		case "posted":
			err = repostPostedVendorCreditInTx(txApp, tenant, rec)
		default:
			err = postVendorCreditInTx(txApp, tenant, rec)
		}
		if err != nil {
			return err
		}
		out, err = loadVendorCreditResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return VendorCreditResult{}, txErr
	}
	return out, nil
}

func postVendorCreditInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
		return fmt.Errorf("%w: vendor credit is already posted", ErrDocumentConflict)
	}
	creditDate, err := ParseDateOnly(rec.GetString("vendor_credit_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid vendor_credit_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, creditDate); err != nil {
		return err
	}
	plan, err := buildVendorCreditPostingPlanInTx(txApp, tenant.Company, rec, creditDate)
	if err != nil {
		return err
	}
	nowUTC := time.Now().UTC()
	display := vendorCreditDisplayName(txApp, rec)
	jeRec, _, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp, tenant, creditDate, "Vendor credit "+rec.GetString("vendor_credit_no")+" — "+display,
		VendorCreditSourceKind, rec.Id, int64(rec.GetFloat("public_id")), true, plan.jLines, nowUTC,
	)
	if err != nil {
		return err
	}
	if err := stampVendorCreditJournalFXInTx(txApp, tenant.Company.Id, jeRec.Id, plan); err != nil {
		return err
	}
	rec.Set("subtotal_cents", int64(plan.subtotalForeign))
	rec.Set("tax_cents", int64(plan.taxForeign))
	rec.Set("total_cents", int64(plan.totalForeign))
	if plan.isForeign {
		rec.Set("currency_code", plan.currencyCode)
		rec.Set("fx_rate", plan.fxRate)
		rec.Set("has_home_total_cents", true)
		rec.Set("home_total_cents", int64(plan.controlHome))
	} else {
		rec.Set("currency_code", "")
		rec.Set("fx_rate", "")
		rec.Set("has_home_total_cents", false)
		rec.Set("home_total_cents", int64(0))
	}
	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "vendor_credit.posted", "vendor_credit", rec.Id, map[string]any{
		"vendor_credit_no":   rec.GetString("vendor_credit_no"),
		"vendor_credit_date": rec.GetString("vendor_credit_date"),
		"total_cents":        int64(plan.totalForeign),
		"subtotal_cents":     int64(plan.subtotalForeign),
		"tax_cents":          int64(plan.taxForeign),
		"contact_id":         lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
		"journal_id":         int64(jeRec.GetFloat("public_id")),
	})
}

func repostPostedVendorCreditInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	journalID := strings.TrimSpace(rec.GetString("journal_entry"))
	if journalID == "" {
		return postVendorCreditInTx(txApp, tenant, rec)
	}
	if rec.GetString("status") == "void" {
		return fmt.Errorf("%w: a voided vendor credit cannot be reposted", ErrDocumentConflict)
	}
	creditDate, err := ParseDateOnly(rec.GetString("vendor_credit_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid vendor_credit_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, creditDate); err != nil {
		return err
	}
	plan, err := buildVendorCreditPostingPlanInTx(txApp, tenant.Company, rec, creditDate)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	memo := "Vendor credit " + rec.GetString("vendor_credit_no") + " — " + vendorCreditDisplayName(txApp, rec)
	if err := repostSubledgerJournal(txApp, tenant, journalID, creditDate, memo, plan.jLines, plan.taxCodeIDs); err != nil {
		return err
	}
	if err := stampVendorCreditJournalFXInTx(txApp, tenant.Company.Id, journalID, plan); err != nil {
		return err
	}
	rec.Set("subtotal_cents", int64(plan.subtotalForeign))
	rec.Set("tax_cents", int64(plan.taxForeign))
	rec.Set("total_cents", int64(plan.totalForeign))
	if plan.isForeign {
		rec.Set("currency_code", plan.currencyCode)
		rec.Set("fx_rate", plan.fxRate)
		rec.Set("has_home_total_cents", true)
		rec.Set("home_total_cents", int64(plan.controlHome))
	}
	if err := txApp.Save(rec); err != nil {
		return err
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "vendor_credit.reposted", "vendor_credit", rec.Id, map[string]any{
		"vendor_credit_no": rec.GetString("vendor_credit_no"),
		"total_cents":      int64(plan.totalForeign),
		"journal_before":   before,
		"journal_after":    after,
	})
}

// VoidVendorCredit writes a reversing journal dated on the company's current
// date and marks the credit void.
func (s *Service) VoidVendorCredit(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (VendorCreditResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return VendorCreditResult{}, access.ErrInvalidActor
	}
	var out VendorCreditResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionVendorCredits, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		if rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: vendor credit %d is not posted", ErrDocumentConflict, publicID)
		}
		journalID := strings.TrimSpace(rec.GetString("journal_entry"))
		if journalID != "" {
			if err := ensureVendorCreditTaxesOpen(txApp, tenant.Company.Id, rec, string(companyToday(tenant.Company, time.Now()))); err != nil {
				return err
			}
			if _, _, err := voidBillJournalInTx(txApp, tenant, journalID, "Void of vendor credit "+rec.GetString("vendor_credit_no"), time.Now().UTC()); err != nil {
				return err
			}
		}
		nowUTC := time.Now().UTC()
		rec.Set("status", "void")
		rec.Set("voided_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			rec.Set("voided_by_user", staffID)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := billReconciliation.releaseInTx(ctx, txApp, tenant, rec.GetString("contact"), nowUTC); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "vendor_credit.voided", "vendor_credit", rec.Id, map[string]any{
			"vendor_credit_no": rec.GetString("vendor_credit_no"),
			"voided_at":        nowUTC.Format("2006-01-02 15:04:05"),
			"journal_id":       lookupRecordPublicID(txApp, CollectionJournalEntries, journalID),
		}); err != nil {
			return err
		}
		out, err = loadVendorCreditResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return VendorCreditResult{}, txErr
	}
	return out, nil
}

// DeleteDraftVendorCredit soft-deletes a draft vendor credit and its lines.
func (s *Service) DeleteDraftVendorCredit(ctx context.Context, actor *access.Principal, companyID string, publicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, vendorCreditAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionVendorCredits, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		if rec.GetString("status") != "draft" || strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			return fmt.Errorf("%w: only draft vendor credits can be deleted", ErrDocumentConflict)
		}
		if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionVendorCreditLines + " WHERE vendor_credit = {:credit}").
			Bind(dbx.Params{"credit": rec.Id}).Execute(); err != nil {
			return fmt.Errorf("delete vendor credit lines: %w", err)
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

type vendorCreditPostingPlan struct {
	subtotalForeign Cents
	taxForeign      Cents
	totalForeign    Cents
	controlHome     Cents
	isForeign       bool
	currencyCode    string
	fxRate          string
	apAccount       *core.Record
	jLines          []subledgerJournalLine
	fxAmounts       []billFXSide
	taxCodeIDs      []string
}

func buildVendorCreditPostingPlanInTx(txApp core.App, company *core.Record, rec *core.Record, creditDate DateOnly) (vendorCreditPostingPlan, error) {
	homeCurrency := normalizedCompanyHomeCurrency(company)
	rawCurrency := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
	isForeign := rawCurrency != "" && rawCurrency != homeCurrency
	effectiveCurrency := homeCurrency
	if isForeign {
		if !isoCurrencyCodePattern.MatchString(rawCurrency) || !IsSelectableCurrency(rawCurrency) {
			return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit currency %q is not supported", ErrInvalidDocument, rawCurrency)
		}
		effectiveCurrency = rawCurrency
	} else if strings.TrimSpace(rec.GetString("fx_rate")) != "" {
		return vendorCreditPostingPlan{}, fmt.Errorf("%w: home-currency vendor credit cannot set fx_rate", ErrInvalidDocument)
	}

	book, err := loadAccountBook(context.Background(), txApp, company.Id)
	if err != nil {
		return vendorCreditPostingPlan{}, err
	}
	apAcc, err := resolveBillControlAccountInTx(txApp, company, book, "vendor", rawCurrency)
	if err != nil {
		return vendorCreditPostingPlan{}, err
	}
	lineRecs, err := loadDocLineRecords(txApp, company.Id, CollectionVendorCreditLines, "vendor_credit", rec.Id)
	if err != nil {
		return vendorCreditPostingPlan{}, err
	}
	if len(lineRecs) == 0 {
		return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit has no lines", ErrInvalidDocument)
	}
	if err := ensureTaxCodeRecordsOpen(txApp, company.Id, documentTaxCodeIDs(lineRecs), string(creditDate)); err != nil {
		return vendorCreditPostingPlan{}, err
	}

	type expenseLeg struct {
		account      *core.Record
		cents        Cents
		descriptions []string
		class        string
		location     string
	}
	legOrder := make([]string, 0, len(lineRecs))
	legsByAcc := make(map[string]*expenseLeg, len(lineRecs))
	type taxLeg struct {
		account *core.Record
		agency  string
		amount  Cents
	}
	taxLegs := make([]taxLeg, 0)
	taxIndex := map[string]int{}
	taxCodeIDs := make([]string, 0, len(lineRecs)*2)
	var subtotal, taxTotal Cents
	for _, lr := range lineRecs {
		acc := book.byID[lr.GetString("account")]
		if acc == nil || accountDeleted(acc) || !acc.GetBool("is_active") {
			return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit line account is unavailable", ErrInvalidDocument)
		}
		if err := validateBillLineAccountCurrency(homeCurrency, effectiveCurrency, acc); err != nil {
			return vendorCreditPostingPlan{}, err
		}
		lineSub, err := CentsFromRecord(lr.GetFloat("line_subtotal_cents"))
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		lineTax, err := Cents(lr.GetInt64("line_tax_cents")).Add(Cents(lr.GetInt64("secondary_tax_cents")))
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		subtotal, err = subtotal.Add(lineSub)
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		taxTotal, err = taxTotal.Add(lineTax)
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		grp, ok := legsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")]
		if !ok {
			grp = &expenseLeg{account: acc, class: lr.GetString("class"), location: lr.GetString("location")}
			legsByAcc[acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location")] = grp
			legOrder = append(legOrder, acc.Id+":"+lr.GetString("class")+":"+lr.GetString("location"))
		}
		grp.cents, err = grp.cents.Add(lineSub)
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		grp.descriptions = append(grp.descriptions, lr.GetString("description"))

		for _, field := range []struct{ code, cents string }{
			{"tax_code", "line_tax_cents"}, {"secondary_tax_code", "secondary_tax_cents"},
		} {
			amount := Cents(lr.GetInt64(field.cents))
			if amount == 0 {
				continue
			}
			codeID := lr.GetString(field.code)
			if codeID == "" {
				continue
			}
			code, err := txApp.FindRecordById(CollectionTaxCodes, codeID)
			if err != nil || code.GetString("company") != company.Id {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit line tax code is unavailable", ErrInvalidDocument)
			}
			agency, err := txApp.FindRecordById(CollectionTaxAgencies, code.GetString("tax_agency"))
			if err != nil || agency.GetString("company") != company.Id {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit line tax agency is unavailable", ErrInvalidDocument)
			}
			payable := book.byID[agency.GetString("liability_account")]
			if payable == nil || !payable.GetBool("is_active") || effectiveAccountCurrency(company, payable) != homeCurrency {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit tax agency needs an active home-currency payable account", ErrInvalidDocument)
			}
			taxCodeIDs = append(taxCodeIDs, code.Id)
			if idx, found := taxIndex[payable.Id]; found {
				taxLegs[idx].amount, err = taxLegs[idx].amount.Add(amount)
				if err != nil {
					return vendorCreditPostingPlan{}, err
				}
			} else {
				taxIndex[payable.Id] = len(taxLegs)
				taxLegs = append(taxLegs, taxLeg{account: payable, agency: agency.Id, amount: amount})
			}
		}
	}
	total, err := subtotal.Add(taxTotal)
	if err != nil {
		return vendorCreditPostingPlan{}, err
	}
	if total <= 0 {
		return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit total must be positive", ErrInvalidDocument)
	}

	type signedLeg struct {
		account  *core.Record
		foreign  Cents
		home     Cents
		memo     string
		class    string
		location string
	}
	legs := make([]signedLeg, 0, len(legOrder)+len(taxLegs))
	for _, legKey := range legOrder {
		grp := legsByAcc[legKey]
		if grp.cents == 0 {
			continue
		}
		legs = append(legs, signedLeg{account: grp.account, foreign: grp.cents, memo: joinLineDescriptions(grp.descriptions), class: grp.class, location: grp.location})
	}
	for _, tax := range taxLegs {
		if tax.amount == 0 {
			continue
		}
		legs = append(legs, signedLeg{account: tax.account, foreign: tax.amount, memo: "Input tax credit reversal"})
	}
	if len(legs) == 0 {
		return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit has no non-zero posting legs", ErrInvalidDocument)
	}

	var fxRate string
	controlHome := total
	if isForeign {
		fxRate, err = lockBillRateInTx(txApp, company.Id, rec, rawCurrency, homeCurrency, creditDate)
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		convertedTotal, mulErr := total.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit total conversion: %v", ErrAmountRange, mulErr)
		}
		if convertedTotal <= 0 {
			return vendorCreditPostingPlan{}, fmt.Errorf("%w: converted vendor credit home total must be positive", ErrInvalidDocument)
		}
		controlHome = convertedTotal
		homes := make([]int64, len(legs))
		for i := range legs {
			converted, legErr := legs[i].foreign.MultiplyDecimal(fxRate, RoundHalfAwayFromZero)
			if legErr != nil {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit line conversion: %v", ErrAmountRange, legErr)
			}
			homes[i] = int64(converted)
		}
		applyBillRoundingPlug(homes, int64(controlHome))
		for i := range legs {
			h, rangeErr := NewCents(homes[i])
			if rangeErr != nil {
				return vendorCreditPostingPlan{}, rangeErr
			}
			if h == 0 {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: a foreign vendor credit line rounds to zero home cents and cannot be posted", ErrInvalidDocument)
			}
			if (legs[i].foreign > 0 && h < 0) || (legs[i].foreign < 0 && h > 0) {
				return vendorCreditPostingPlan{}, fmt.Errorf("%w: foreign vendor credit rounding plug inverted a leg sign", ErrInvalidDocument)
			}
			legs[i].home = h
		}
	} else {
		for i := range legs {
			legs[i].home = legs[i].foreign
		}
	}

	jLines := make([]subledgerJournalLine, 0, len(legs)+1)
	fxAmounts := make([]billFXSide, 0, len(legs)+1)
	if isForeign {
		for _, leg := range legs {
			var debit, credit int64
			if leg.home > 0 {
				credit = int64(leg.home)
			} else {
				debit = int64(-leg.home)
			}
			if leg.foreign > 0 {
				fxAmounts = append(fxAmounts, billFXSide{credit: int64(leg.foreign)})
			} else {
				fxAmounts = append(fxAmounts, billFXSide{debit: int64(-leg.foreign)})
			}
			jLines = append(jLines, subledgerJournalLine{account: leg.account, debit: debit, credit: credit, memo: leg.memo, class: leg.class, location: leg.location})
		}
		fxAmounts = append(fxAmounts, billFXSide{debit: int64(total)})
		jLines = append(jLines, subledgerJournalLine{
			account: apAcc, debit: int64(controlHome), memo: "AP — " + vendorCreditDisplayName(txApp, rec),
			contact: rec.GetString("contact"),
		})
	} else {
		for _, leg := range legs {
			var debit, credit int64
			if leg.home > 0 {
				credit = int64(leg.home)
			} else {
				debit = int64(-leg.home)
			}
			jLines = append(jLines, subledgerJournalLine{account: leg.account, debit: debit, credit: credit, memo: leg.memo, class: leg.class, location: leg.location})
		}
		jLines = append(jLines, subledgerJournalLine{
			account: apAcc, debit: int64(controlHome), memo: "AP — " + vendorCreditDisplayName(txApp, rec),
			contact: rec.GetString("contact"),
		})
	}
	var debitSum, creditSum Cents
	for _, ln := range jLines {
		debitSum, err = debitSum.Add(Cents(ln.debit))
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
		creditSum, err = creditSum.Add(Cents(ln.credit))
		if err != nil {
			return vendorCreditPostingPlan{}, err
		}
	}
	if debitSum != creditSum {
		return vendorCreditPostingPlan{}, fmt.Errorf("%w: vendor credit posting is unbalanced (debit=%d credit=%d)", ErrUnbalanced, debitSum, creditSum)
	}
	return vendorCreditPostingPlan{
		subtotalForeign: subtotal, taxForeign: taxTotal, totalForeign: total,
		controlHome: controlHome, isForeign: isForeign, currencyCode: rawCurrency,
		fxRate: fxRate, apAccount: apAcc, jLines: jLines, fxAmounts: fxAmounts,
		taxCodeIDs: uniqueStrings(taxCodeIDs),
	}, nil
}

func stampVendorCreditJournalFXInTx(txApp core.App, companyID, journalID string, plan vendorCreditPostingPlan) error {
	if !plan.isForeign {
		return nil
	}
	lines, err := loadJournalLines(txApp, companyID, journalID)
	if err != nil {
		return err
	}
	if len(lines) != len(plan.fxAmounts) {
		return fmt.Errorf("%w: vendor credit journal line count mismatch", ErrInvalidDocument)
	}
	for i := range lines {
		side := plan.fxAmounts[i]
		lines[i].Set("currency_code", plan.currencyCode)
		lines[i].Set("fx_rate", plan.fxRate)
		lines[i].Set("foreign_debit_cents", side.debit)
		lines[i].Set("foreign_credit_cents", side.credit)
		if err := txApp.Save(lines[i]); err != nil {
			return err
		}
	}
	return nil
}

func vendorCreditDisplayName(txApp core.App, rec *core.Record) string {
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil || contact == nil {
		return "(unknown)"
	}
	return contact.GetString("display_name")
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func loadVendorCreditResultInTx(txApp core.App, companyID string, rec *core.Record) (VendorCreditResult, error) {
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil {
		return VendorCreditResult{}, err
	}
	lineRecs, err := txApp.FindRecordsByFilter(
		CollectionVendorCreditLines,
		"company = {:company} && vendor_credit = {:credit}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": companyID, "credit": rec.Id},
	)
	if err != nil {
		return VendorCreditResult{}, err
	}
	lines := make([]VendorCreditLineResult, 0, len(lineRecs))
	for i, lr := range lineRecs {
		lines = append(lines, VendorCreditLineResult{
			ID:                 int64(lr.GetFloat("public_id")),
			RecordID:           lr.Id,
			AccountID:          lookupRecordPublicID(txApp, CollectionAccounts, lr.GetString("account")),
			ItemID:             lookupRecordPublicID(txApp, CollectionItems, lr.GetString("item")),
			TaxCodeID:          lookupRecordPublicID(txApp, CollectionTaxCodes, lr.GetString("tax_code")),
			SecondaryTaxCodeID: lookupRecordPublicID(txApp, CollectionTaxCodes, lr.GetString("secondary_tax_code")),
			Description:        lr.GetString("description"),
			ServiceDate:        lr.GetString("service_date"),
			Quantity:           lr.GetString("quantity"),
			UnitPriceCents:     Cents(lr.GetInt64("unit_price_cents")),
			LineSubtotalCents:  Cents(lr.GetInt64("line_subtotal_cents")),
			LineTaxCents:       Cents(lr.GetInt64("line_tax_cents")),
			SecondaryTaxCents:  Cents(lr.GetInt64("secondary_tax_cents")),
			LineTotalCents:     Cents(lr.GetInt64("line_total_cents")),
			LineOrder:          i,
			ClassID:            lookupRecordPublicID(txApp, CollectionClassifications, lr.GetString("class")),
			LocationID:         lookupRecordPublicID(txApp, CollectionLocations, lr.GetString("location")),
			FundID:             lookupRecordPublicID(txApp, CollectionFunds, lr.GetString("fund")),
			LineDiscountCents:  Cents(lr.GetInt64("line_discount_cents")),
			LineDiscountPct:    lr.GetString("line_discount_pct"),
		})
	}
	var homeTotal *Cents
	if rec.GetBool("has_home_total_cents") {
		value := Cents(rec.GetInt64("home_total_cents"))
		homeTotal = &value
	}
	postedAt := ""
	if at := rec.GetDateTime("posted_at"); !at.IsZero() {
		postedAt = at.Time().UTC().Format(time.RFC3339)
	}
	voidedAt := ""
	if at := rec.GetDateTime("voided_at"); !at.IsZero() {
		voidedAt = at.Time().UTC().Format(time.RFC3339)
	}
	return VendorCreditResult{
		ID: int64(rec.GetFloat("public_id")), RecordID: rec.Id,
		ContactID: int64(contact.GetFloat("public_id")), VendorCreditNo: rec.GetString("vendor_credit_no"),
		CreditDate: rec.GetString("vendor_credit_date"), Status: rec.GetString("status"),
		SubtotalCents: Cents(rec.GetInt64("subtotal_cents")), TaxCents: Cents(rec.GetInt64("tax_cents")),
		TotalCents: Cents(rec.GetInt64("total_cents")), CurrencyCode: rec.GetString("currency_code"),
		FXRate: rec.GetString("fx_rate"), HomeTotalCents: homeTotal,
		Memo: rec.GetString("memo"), VendorMessage: rec.GetString("vendor_message"),
		JournalEntryID: lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
		PostedAt:       postedAt, VoidedAt: voidedAt, Lines: lines, Updated: rec.GetString("updated"),
	}, nil
}
