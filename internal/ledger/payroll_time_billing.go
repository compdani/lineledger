package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// CreateInvoiceFromTimeEntries bills one customer's approved, billable,
// un-invoiced time as a draft invoice with one line per entry. It mirrors
// App\Actions\Sales\CreateInvoiceFromTimeEntries: the entry's rate wins, then
// the service item's default price; the customer's income account and tax code
// are defaults, overridden by the service item. The same transaction stamps
// every billed entry, and the conditional update makes a concurrent bill of the
// same entry fail rather than bill it twice.
func (s *Service) CreateInvoiceFromTimeEntries(ctx context.Context, actor *access.Principal, companyID string, customerPublicID int64) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return InvoiceResult{}, err
		}
	}
	if customerPublicID <= 0 {
		return InvoiceResult{}, fmt.Errorf("%w: customer is required", ErrInvalidDocument)
	}

	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		customer, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, customerPublicID)
		if err != nil {
			return err
		}
		if !customer.GetBool("is_customer") {
			return fmt.Errorf("%w: contact %d is not a customer", ErrInvalidDocument, customerPublicID)
		}

		entries, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
			"company = {:company} && customer = {:customer} && billable = true && status = 'approved' && invoice = ''",
			"public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "customer": customer.Id})
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return fmt.Errorf("%w: no approved, billable, un-billed time for this customer", ErrInvalidDocument)
		}

		defaultIncomeAccountID := invoiceDefaultIncomeAccountID(txApp, tenant.Company.Id)
		customerIncomeAccountID := lookupRecordPublicID(txApp, CollectionAccounts, customer.GetString("default_income_account"))
		customerTaxRecord := customer.GetString("default_tax_code")

		lines := make([]DocumentLineInput, 0, len(entries))
		entryIDs := make([]string, 0, len(entries))
		for _, entry := range entries {
			entryIDs = append(entryIDs, entry.Id)
			accountID := customerIncomeAccountID
			if accountID == 0 {
				accountID = defaultIncomeAccountID
			}
			primaryTaxRecord, secondaryTaxRecord := customerTaxRecord, ""
			itemID := int64(0)
			description := entry.GetString("description")
			unitPrice := int64(0)
			if raw := strings.TrimSpace(entry.GetString("billable_rate_cents")); raw != "" {
				unitPrice, err = strconv.ParseInt(raw, 10, 64)
				if err != nil {
					return fmt.Errorf("%w: corrupt time entry rate", ErrInvalidDocument)
				}
			}

			var item *core.Record
			if recordID := strings.TrimSpace(entry.GetString("item")); recordID != "" {
				item, err = txApp.FindRecordById(access.CollectionItems, recordID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err != nil {
					item = nil
				}
			}
			if item != nil {
				if item.GetString("company") != tenant.Company.Id || accountDeleted(item) {
					item = nil
				}
			}
			if item != nil {
				itemID = item.GetInt64("public_id")
				if itemAccountID := lookupRecordPublicID(txApp, CollectionAccounts, item.GetString("income_account")); itemAccountID != 0 {
					accountID = itemAccountID
				}
				if raw := entry.GetString("billable_rate_cents"); strings.TrimSpace(raw) == "" {
					unitPrice = int64(item.GetFloat("default_price_cents"))
				}
				if primary := item.GetString("default_tax_code"); primary != "" {
					primaryTaxRecord = primary
				}
				secondaryTaxRecord = item.GetString("default_secondary_tax_code")
				if description == "" {
					description = strings.TrimSpace(item.GetString("name"))
				}
			}
			if description == "" {
				description = "Time"
			}
			primaryTaxID, secondaryTaxID := usableSalesDefaultIDs(txApp, tenant.Company.Id, primaryTaxRecord, secondaryTaxRecord)
			quantity := entry.GetString("hours")
			if value, parseErr := strconv.ParseFloat(quantity, 64); parseErr == nil {
				quantity = strconv.FormatFloat(value, 'f', -1, 64)
			}

			entryDate := strings.TrimSpace(entry.GetString("date_worked"))
			if len(entryDate) > 10 {
				entryDate = entryDate[:10]
			}
			lines = append(lines, DocumentLineInput{
				AccountID:          accountID,
				ItemID:             itemID,
				Description:        description,
				ServiceDate:        entryDate,
				Quantity:           quantity,
				UnitPriceCents:     Cents(unitPrice),
				LineDiscountCents:  0,
				TaxCodeID:          primaryTaxID,
				SecondaryTaxCodeID: secondaryTaxID,
				ClassID:            lookupRecordPublicID(txApp, CollectionClassifications, entry.GetString("class")),
				LocationID:         lookupRecordPublicID(txApp, CollectionLocations, entry.GetString("location")),
			})
		}

		txService := NewServiceWithTaxCalculator(txApp, s.authorizer, s.taxCalculator)
		out, err = txService.saveInvoiceWithOptions(ctx, actor, tenant.Company.Id, InvoiceInput{
			ContactID:   customerPublicID,
			InvoiceNo:   "",
			InvoiceDate: string(companyToday(tenant.Company, time.Now().UTC())),
			DueDate:     "",
			TermsID:     lookupRecordPublicID(txApp, "payment_terms", customer.GetString("default_terms")),
			Lines:       lines,
		}, payrollAuthOptions)
		if err != nil {
			return err
		}

		placeholders := make([]string, len(entryIDs))
		params := dbx.Params{
			"company":  tenant.Company.Id,
			"customer": customer.Id,
			"invoice":  out.RecordID,
		}
		for i, entryID := range entryIDs {
			key := fmt.Sprintf("id%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = entryID
		}
		result, err := txApp.DB().NewQuery(
			"UPDATE time_entries SET invoice = {:invoice} WHERE company = {:company} AND customer = {:customer} " +
				"AND billable = 1 AND status = 'approved' AND invoice = '' AND id IN (" + strings.Join(placeholders, ",") + ")").
			Bind(params).Execute()
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != int64(len(entryIDs)) {
			return fmt.Errorf("%w: one or more time entries were billed by another request", ErrDocumentConflict)
		}
		return nil
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

// invoiceDefaultIncomeAccountID is Laravel's last-resort income account: the
// first active income account by code.
func invoiceDefaultIncomeAccountID(txApp core.App, companyID string) int64 {
	var row struct {
		PublicID int64 `db:"public_id"`
	}
	err := txApp.DB().NewQuery(`
		SELECT public_id FROM accounts
		WHERE company = {:company} AND subtype = 'income' AND is_active = 1 AND deleted_at = ''
		ORDER BY code, public_id LIMIT 1
	`).Bind(dbx.Params{"company": companyID}).One(&row)
	if err != nil {
		return 0
	}
	return row.PublicID
}

// releaseInvoiceTime makes the time billed on a deleted or voided invoice
// billable again. Laravel leaves it stamped, so those hours could never be
// billed (owner decision 2026-11-28).
func releaseInvoiceTime(txApp core.App, tenant *access.AuthorizedTenant, invoice *core.Record, nowUTC time.Time) error {
	entries, err := txApp.FindRecordsByFilter(CollectionTimeEntries, "company = {:company} && invoice = {:invoice}", "public_id", 0, 0,
		dbx.Params{"company": tenant.Company.Id, "invoice": invoice.Id})
	if err != nil {
		return err
	}
	for _, entry := range entries {
		entry.Set("invoice", "")
		if err := txApp.Save(entry); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeEntryUpdated, auditResourceTimeEntry, entry.Id, map[string]any{
			"changes": map[string]any{"invoice_id": map[string]any{"from": invoice.GetInt64("public_id"), "to": nil}},
		}); err != nil {
			return err
		}
	}
	return nil
}
