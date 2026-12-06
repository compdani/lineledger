package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	CollectionInvoiceTemplates     = "invoice_templates"
	CollectionInvoiceTemplateLines = "invoice_template_lines"
)

var invoiceTemplateAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionCustomers},
}

// InvoiceTemplateLineInput is one reusable template line. Totals are not
// stored; the invoice form recalculates tax when the template is applied.
type InvoiceTemplateLineInput struct {
	ItemID             int64  `json:"item_id,omitempty"`
	AccountID          int64  `json:"account_id,omitempty"`
	Description        string `json:"description"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
	LineMarkupPct      string `json:"line_markup_pct,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
}

// InvoiceTemplateInput creates (ID==0) or updates a template and replaces its
// line set, like SaveInvoiceTemplate.
type InvoiceTemplateInput struct {
	ID       int64                      `json:"id"`
	Name     string                     `json:"name"`
	IsActive *bool                      `json:"is_active,omitempty"`
	Lines    []InvoiceTemplateLineInput `json:"lines"`
}

// InvoiceTemplateLineResult is the persisted projection of one template line.
type InvoiceTemplateLineResult struct {
	ID                 int64  `json:"id"`
	ItemID             int64  `json:"item_id,omitempty"`
	AccountID          int64  `json:"account_id,omitempty"`
	Description        string `json:"description"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
	LineMarkupPct      string `json:"line_markup_pct,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	LineOrder          int    `json:"line_order"`
}

// InvoiceTemplateResult is one template and its ordered lines.
type InvoiceTemplateResult struct {
	ID       int64                       `json:"id"`
	RecordID string                      `json:"record_id,omitempty"`
	Name     string                      `json:"name"`
	IsActive bool                        `json:"is_active"`
	Lines    []InvoiceTemplateLineResult `json:"lines"`
	Updated  string                      `json:"updated"`
}

// SaveInvoiceTemplate creates or updates a template and replaces its lines.
func (s *Service) SaveInvoiceTemplate(ctx context.Context, actor *access.Principal, companyID string, input InvoiceTemplateInput) (InvoiceTemplateResult, error) {
	var result InvoiceTemplateResult
	err := s.runTaxTx(ctx, "invoice template save", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, invoiceTemplateAuthOptions)
		if err != nil {
			return err
		}
		result, err = saveInvoiceTemplateInTx(txApp, tenant, input)
		return err
	})
	return result, err
}

func saveInvoiceTemplateInTx(txApp core.App, tenant *access.AuthorizedTenant, input InvoiceTemplateInput) (InvoiceTemplateResult, error) {
	fields := map[string][]string{}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}
	if len(input.Lines) == 0 {
		fields["lines"] = []string{"The lines field is required."}
	}
	type preparedLine struct {
		values                                            map[string]any
		quantity                                          string
		discountPct, markupPct, description               string
		unitPrice                                         Cents
		item, account, tax, secondaryTax, class, location *core.Record
	}
	prepared := make([]preparedLine, 0, len(input.Lines))
	resolve := func(collection string, id int64, field string) (*core.Record, bool) {
		if id == 0 {
			return nil, true
		}
		rec, err := findCompanyRecordByPublicID(txApp, collection, tenant.Company.Id, id)
		if err != nil {
			fields[field] = []string{"The selected " + field + " is invalid."}
			return nil, false
		}
		return rec, true
	}
	for index, line := range input.Lines {
		prefix := fmt.Sprintf("lines.%d", index)
		item, okItem := resolve(CollectionItems, line.ItemID, prefix+".item_id")
		account, okAccount := resolve(CollectionAccounts, line.AccountID, prefix+".account_id")
		tax, okTax := resolve(CollectionTaxCodes, line.TaxCodeID, prefix+".tax_code_id")
		secondary, okSecondary := resolve(CollectionTaxCodes, line.SecondaryTaxCodeID, prefix+".secondary_tax_code_id")
		class, okClass := resolve(CollectionClassifications, line.ClassID, prefix+".class_id")
		location, okLocation := resolve(CollectionLocations, line.LocationID, prefix+".location_id")
		quantity := strings.TrimSpace(line.Quantity)
		if quantity == "" {
			fields[prefix+".quantity"] = []string{"The quantity field is required."}
		} else if scaled, err := ScaleQuantity(quantity); err != nil || scaled < 0 || scaled > 1_000_000*10_000 {
			fields[prefix+".quantity"] = []string{"The quantity field must be a number greater than or equal to zero."}
		}
		discount := strings.TrimSpace(line.LineDiscountPct)
		if discount != "" {
			if rate, err := percentRate(discount); err != nil || rate.Cmp(big.NewRat(100, 1)) > 0 {
				fields[prefix+".line_discount_pct"] = []string{"The discount percentage must be between 0 and 100."}
			}
		}
		markup := strings.TrimSpace(line.LineMarkupPct)
		if markup != "" {
			if _, err := percentRate(markup); err != nil {
				fields[prefix+".line_markup_pct"] = []string{"The markup percentage must be greater than or equal to zero."}
			}
		}
		if !okItem || !okAccount || !okTax || !okSecondary || !okClass || !okLocation {
			continue
		}
		prepared = append(prepared, preparedLine{
			quantity: quantity, discountPct: discount, markupPct: markup,
			description: line.Description, unitPrice: line.UnitPriceCents,
			item: item, account: account, tax: tax, secondaryTax: secondary, class: class, location: location,
		})
	}
	if len(fields) > 0 {
		return InvoiceTemplateResult{}, &V1FieldErrors{Fields: fields}
	}

	var rec *core.Record
	if input.ID != 0 {
		existing, err := findCompanyRecordByPublicID(txApp, CollectionInvoiceTemplates, tenant.Company.Id, input.ID)
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		if !existing.GetDateTime("deleted_at").IsZero() {
			return InvoiceTemplateResult{}, ErrDocumentNotFound
		}
		rec = existing
	} else {
		col, err := txApp.FindCollectionByNameOrId(CollectionInvoiceTemplates)
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		publicID, err := NextSequence(txApp, CollectionInvoiceTemplates+".public_id")
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("is_active", true)
	}
	rec.Set("name", name)
	if input.IsActive != nil {
		rec.Set("is_active", *input.IsActive)
	}
	if err := txApp.Save(rec); err != nil {
		return InvoiceTemplateResult{}, fmt.Errorf("save invoice template: %w", err)
	}

	if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionInvoiceTemplateLines + " WHERE invoice_template = {:template} AND company = {:company}").
		Bind(dbx.Params{"template": rec.Id, "company": tenant.Company.Id}).Execute(); err != nil {
		return InvoiceTemplateResult{}, fmt.Errorf("clear invoice template lines: %w", err)
	}
	for index, line := range prepared {
		col, err := txApp.FindCollectionByNameOrId(CollectionInvoiceTemplateLines)
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		publicID, err := NextSequence(txApp, CollectionInvoiceTemplateLines+".public_id")
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		quantity, err := ScaleQuantity(line.quantity)
		if err != nil {
			return InvoiceTemplateResult{}, err
		}
		row := core.NewRecord(col)
		row.Set("public_id", publicID)
		row.Set("company", tenant.Company.Id)
		row.Set("invoice_template", rec.Id)
		row.Set("item", recordID(line.item))
		row.Set("account", recordID(line.account))
		row.Set("description", strings.TrimSpace(line.description))
		row.Set("quantity", FormatQuantity(quantity))
		row.Set("unit_price_cents", int64(line.unitPrice))
		row.Set("line_discount_pct", line.discountPct)
		row.Set("line_markup_pct", line.markupPct)
		row.Set("tax_code", recordID(line.tax))
		row.Set("secondary_tax_code", recordID(line.secondaryTax))
		row.Set("class", recordID(line.class))
		row.Set("location", recordID(line.location))
		row.Set("line_order", index)
		if err := txApp.Save(row); err != nil {
			return InvoiceTemplateResult{}, fmt.Errorf("save invoice template line: %w", err)
		}
	}
	rec, err := txApp.FindRecordById(CollectionInvoiceTemplates, rec.Id)
	if err != nil {
		return InvoiceTemplateResult{}, err
	}
	return loadInvoiceTemplateInTx(txApp, tenant.Company.Id, rec)
}

func recordID(rec *core.Record) string {
	if rec == nil {
		return ""
	}
	return rec.Id
}

// DeleteInvoiceTemplate soft-deletes a template, keeping its lines like
// Laravel's SoftDeletes delete.
func (s *Service) DeleteInvoiceTemplate(ctx context.Context, actor *access.Principal, companyID string, templatePublicID int64) error {
	return s.runTaxTx(ctx, "invoice template delete", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, invoiceTemplateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionInvoiceTemplates, tenant.Company.Id, templatePublicID)
		if err != nil {
			return err
		}
		if !rec.GetDateTime("deleted_at").IsZero() {
			return ErrDocumentNotFound
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

// ListInvoiceTemplates returns the company's live templates with their lines.
func (s *Service) ListInvoiceTemplates(ctx context.Context, actor *access.Principal, companyID string) ([]InvoiceTemplateResult, error) {
	var result []InvoiceTemplateResult
	err := s.runTaxTx(ctx, "invoice templates list", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, invoiceTemplateAuthOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(CollectionInvoiceTemplates,
			"company = {:company} && deleted_at = ''", "-is_active,name", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result = make([]InvoiceTemplateResult, 0, len(records))
		for _, rec := range records {
			template, err := loadInvoiceTemplateInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			result = append(result, template)
		}
		return nil
	})
	return result, err
}

// ReadInvoiceTemplate returns one live template.
func (s *Service) ReadInvoiceTemplate(ctx context.Context, actor *access.Principal, companyID string, templatePublicID int64) (InvoiceTemplateResult, error) {
	var result InvoiceTemplateResult
	err := s.runTaxTx(ctx, "invoice template read", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, invoiceTemplateAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionInvoiceTemplates, tenant.Company.Id, templatePublicID)
		if err != nil {
			return err
		}
		if !rec.GetDateTime("deleted_at").IsZero() {
			return ErrDocumentNotFound
		}
		result, err = loadInvoiceTemplateInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return result, err
}

// ReadInvoiceTemplateRecord projects a stored template and its lines. Callers
// that already hold an authorized company tenant use this instead of a second
// service round trip.
func ReadInvoiceTemplateRecord(txApp core.App, companyID string, rec *core.Record) (InvoiceTemplateResult, error) {
	return loadInvoiceTemplateInTx(txApp, companyID, rec)
}

func loadInvoiceTemplateInTx(txApp core.App, companyID string, rec *core.Record) (InvoiceTemplateResult, error) {
	rows, err := txApp.FindRecordsByFilter(CollectionInvoiceTemplateLines,
		"company = {:company} && invoice_template = {:template}", "line_order,public_id", 0, 0,
		dbx.Params{"company": companyID, "template": rec.Id})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return InvoiceTemplateResult{}, err
	}
	lines := make([]InvoiceTemplateLineResult, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, InvoiceTemplateLineResult{
			ID:                 row.GetInt64("public_id"),
			ItemID:             lookupRecordPublicID(txApp, CollectionItems, row.GetString("item")),
			AccountID:          lookupRecordPublicID(txApp, CollectionAccounts, row.GetString("account")),
			Description:        row.GetString("description"),
			Quantity:           row.GetString("quantity"),
			UnitPriceCents:     Cents(row.GetInt64("unit_price_cents")),
			LineDiscountPct:    row.GetString("line_discount_pct"),
			LineMarkupPct:      row.GetString("line_markup_pct"),
			TaxCodeID:          lookupRecordPublicID(txApp, CollectionTaxCodes, row.GetString("tax_code")),
			SecondaryTaxCodeID: lookupRecordPublicID(txApp, CollectionTaxCodes, row.GetString("secondary_tax_code")),
			ClassID:            lookupRecordPublicID(txApp, CollectionClassifications, row.GetString("class")),
			LocationID:         lookupRecordPublicID(txApp, CollectionLocations, row.GetString("location")),
			LineOrder:          int(row.GetFloat("line_order")),
		})
	}
	return InvoiceTemplateResult{
		ID:       rec.GetInt64("public_id"),
		RecordID: rec.Id,
		Name:     rec.GetString("name"),
		IsActive: rec.GetBool("is_active"),
		Lines:    lines,
		Updated:  rec.GetDateTime("updated").String(),
	}, nil
}
