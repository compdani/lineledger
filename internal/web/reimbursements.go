package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterReimbursementRoutes mounts the employee-reimbursement screens:
// list, detail, create/edit/repost, pay, void, delete draft and options. All
// of them use the Employees section, matching Laravel's
// Section::forRouteName('reimbursements.*'); the rows still live in the shared
// bills collection and post through BillPoster/BillPaymentPoster.
func RegisterReimbursementRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/reimbursements"

	r.GET(base, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		filter := "company = {:company} && deleted_at = '' && bill_type = 'employee_reimbursement'"
		params := dbx.Params{"company": tenant.Company.Id}
		if status := strings.TrimSpace(query.Get("status")); status != "" && status != "all" {
			filter += " && status = {:status}"
			params["status"] = laravelListStatus(ledger.CollectionBills, status)
		}
		if search := strings.TrimSpace(query.Get("q")); search != "" {
			filter += " && (bill_no ~ {:search} || contact.display_name ~ {:search})"
			params["search"] = search
		}
		page := parseListPage(query)
		// PocketBase cannot count a filter that reaches through the contact
		// relation, so the page is sliced from the ordered set; the list is
		// small and the ordering is already applied by the database.
		records, err := e.App.FindRecordsByFilter(ledger.CollectionBills, filter, "-bill_date,-public_id", 0, 0, params)
		if err != nil {
			return e.InternalServerError("Couldn't load reimbursements.", err)
		}
		total := int64(len(records))
		start := page.Offset
		if start > len(records) {
			start = len(records)
		}
		end := start + page.Limit
		if end > len(records) {
			end = len(records)
		}
		records = records[start:end]
		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			row, err := reimbursementRow(e.App, tenant.Company.Id, record)
			if err != nil {
				return documentAPIError(e, err)
			}
			items = append(items, row)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
	})

	r.GET(base+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		options, err := loadReimbursementOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load reimbursement options.", err)
		}
		// Paying a reimbursement is a bill payment, which Laravel gates on the
		// Vendors section. Entering the reimbursement only needs Employees, so
		// the screen hides Pay when the two permissions differ.
		if tenant.Principal.CanAccessSection(auth.SectionVendors) {
			enabled, err := access.SectionEnabled(e.App, tenant.Company, auth.SectionVendors)
			if err != nil {
				return e.InternalServerError("Couldn't load reimbursement options.", err)
			}
			options.CanPay = enabled
		}
		return e.JSON(http.StatusOK, options)
	})

	r.POST(base, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		var input ledger.BillInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new reimbursement without a body ID.", nil)
		}
		input.BillType = "employee_reimbursement"
		result, err := service.SaveReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})

	r.GET(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested reimbursement wasn't found.", nil)
		}
		record, err := findEmployeeReimbursement(e, tenant, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		result, err := ledger.ReadBill(e.App, record)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, struct {
			ledger.BillResult
			ContactName string `json:"contact_name"`
		}{BillResult: result, ContactName: reimbursementContactName(e.App, record)})
	})

	r.PUT(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested reimbursement wasn't found.", nil)
		}
		var input ledger.BillInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the reimbursement ID in the path.", nil)
		}
		input.ID = id
		input.BillType = "employee_reimbursement"
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
			return s.SaveReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})

	r.DELETE(base+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested reimbursement wasn't found.", nil)
		}
		record, err := findEmployeeReimbursement(e, tenant, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionBills, record.Id)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteDraftReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})

	r.POST(base+"/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested reimbursement wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
				return s.PostReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
				return s.VoidReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested reimbursement action wasn't found.", nil)
		}
	})

	r.POST(base+"/{id}/payments", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionEmployees)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested reimbursement wasn't found.", nil)
		}
		var input ledger.ReimbursementPaymentInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillPaymentResult, error) {
			return s.PayReimbursement(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
		})
	})
}

func findEmployeeReimbursement(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) (*core.Record, error) {
	record, err := e.App.FindFirstRecordByFilter(ledger.CollectionBills,
		"company = {:company} && public_id = {:id} && deleted_at = '' && bill_type = 'employee_reimbursement'",
		dbx.Params{"company": tenant.Company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return nil, err
	}
	return record, nil
}

func reimbursementContactName(app core.App, bill *core.Record) string {
	contactID := strings.TrimSpace(bill.GetString("contact"))
	if contactID == "" {
		return ""
	}
	contact, err := app.FindRecordById(ledger.CollectionContacts, contactID)
	if err != nil || contact == nil || contact.GetString("company") != bill.GetString("company") {
		return ""
	}
	return contact.GetString("display_name")
}

func reimbursementRow(app core.App, companyID string, record *core.Record) (map[string]any, error) {
	contactID := lookupCompanyRelationPublicID(app, companyID, ledger.CollectionContacts, record.GetString("contact"))
	jeID := lookupCompanyRelationPublicID(app, companyID, ledger.CollectionJournalEntries, record.GetString("journal_entry"))
	total := record.GetInt64("total_cents")
	paid := record.GetInt64("amount_paid_cents")
	reconciled := record.GetInt64("reconciled_cents")
	return map[string]any{
		"id":                int64(record.GetFloat("public_id")),
		"record_id":         record.Id,
		"contact_id":        contactID,
		"contact_name":      reimbursementContactName(app, record),
		"bill_type":         record.GetString("bill_type"),
		"bill_no":           record.GetString("bill_no"),
		"bill_date":         record.GetString("bill_date"),
		"due_date":          record.GetString("due_date"),
		"status":            record.GetString("status"),
		"subtotal_cents":    record.GetInt64("subtotal_cents"),
		"tax_cents":         record.GetInt64("tax_cents"),
		"total_cents":       total,
		"amount_paid_cents": paid,
		"reconciled_cents":  reconciled,
		"balance_cents":     total - paid - reconciled,
		"memo":              record.GetString("memo"),
		"journal_entry_id":  jeID,
		"updated":           record.GetString("updated"),
	}, nil
}

func lookupCompanyRelationPublicID(app core.App, companyID, collection, recordID string) int64 {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return 0
	}
	record, err := app.FindRecordById(collection, recordID)
	if err != nil || record == nil {
		return 0
	}
	if companyID != "" && record.GetString("company") != companyID {
		return 0
	}
	return int64(record.GetFloat("public_id"))
}

type reimbursementOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type reimbursementAccountOption struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
}

type reimbursementTaxOption struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Rate    string `json:"rate"`
	Agency  string `json:"agency,omitempty"`
	Active  bool   `json:"is_active"`
	Applies string `json:"applies_to"`
}

type reimbursementOptions struct {
	Today           string                       `json:"today"`
	NextNumber      string                       `json:"next_number"`
	CompanyCurrency string                       `json:"company_currency_code"`
	CanPay          bool                         `json:"can_pay"`
	Employees       []reimbursementOption        `json:"employees"`
	ExpenseAccounts []reimbursementAccountOption `json:"expense_accounts"`
	PaymentAccounts []reimbursementAccountOption `json:"payment_accounts"`
	TaxCodes        []reimbursementTaxOption     `json:"tax_codes"`
	PaymentMethods  []reimbursementOption        `json:"payment_methods"`
}

func loadReimbursementOptions(app core.App, tenant *access.AuthorizedTenant) (reimbursementOptions, error) {
	options := reimbursementOptions{
		Today:           string(ledger.CompanyToday(tenant.Company)),
		CompanyCurrency: ledger.CompanyHomeCurrency(tenant.Company),
		Employees:       []reimbursementOption{},
		ExpenseAccounts: []reimbursementAccountOption{},
		PaymentAccounts: []reimbursementAccountOption{},
		TaxCodes:        []reimbursementTaxOption{},
		PaymentMethods:  []reimbursementOption{},
	}
	next, err := ledger.PeekSequence(app, "company:"+tenant.Company.Id+":bill_no")
	if err != nil {
		return options, err
	}
	options.NextNumber = fmt.Sprintf("REIM-%06d", next)

	employees, err := app.FindRecordsByFilter(ledger.CollectionContacts,
		"company = {:company} && deleted_at = '' && is_employee = true && is_active = true",
		"display_name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, employee := range employees {
		options.Employees = append(options.Employees, reimbursementOption{
			ID:   int64(employee.GetFloat("public_id")),
			Name: employee.GetString("display_name"),
		})
	}

	accounts, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company} && deleted_at = '' && is_active = true",
		"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, account := range accounts {
		row := reimbursementAccountOption{
			ID:      int64(account.GetFloat("public_id")),
			Code:    account.GetString("code"),
			Name:    account.GetString("name"),
			Type:    account.GetString("type"),
			Subtype: account.GetString("subtype"),
		}
		if row.Type == "expense" {
			options.ExpenseAccounts = append(options.ExpenseAccounts, row)
		}
		if row.Subtype == "bank" || row.Subtype == "credit_card" {
			options.PaymentAccounts = append(options.PaymentAccounts, row)
		}
	}

	taxes, err := app.FindRecordsByFilter("tax_codes",
		"company = {:company} && is_active = true && (applies_to = '' || applies_to = 'both' || applies_to = 'purchase_only')",
		"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, code := range taxes {
		row := reimbursementTaxOption{
			ID:      int64(code.GetFloat("public_id")),
			Code:    code.GetString("code"),
			Rate:    code.GetString("rate"),
			Active:  code.GetBool("is_active"),
			Applies: code.GetString("applies_to"),
		}
		if agencyID := strings.TrimSpace(code.GetString("agency")); agencyID != "" {
			if agency, err := app.FindRecordById("tax_agencies", agencyID); err == nil && agency.GetString("company") == tenant.Company.Id {
				row.Agency = agency.GetString("name")
			}
		}
		options.TaxCodes = append(options.TaxCodes, row)
	}

	methods, err := app.FindRecordsByFilter("payment_methods",
		"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, method := range methods {
		options.PaymentMethods = append(options.PaymentMethods, reimbursementOption{
			ID:   int64(method.GetFloat("public_id")),
			Name: method.GetString("name"),
		})
	}
	return options, nil
}
