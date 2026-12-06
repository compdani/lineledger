package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// registerTaxReturnPageRoutes mounts the staff sales-tax return workflow:
// the live preview of unsaved input, draft saving, filing with an accepted
// difference, voiding, and the filed return's payments.
func registerTaxReturnPageRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(taxReturnsPath+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		agencies, err := e.App.FindRecordsByFilter(ledger.CollectionTaxAgencies,
			"company = {:company} && is_active = true", "name", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load tax agencies.", err)
		}
		agencyItems := make([]map[string]any, 0, len(agencies))
		for _, agency := range agencies {
			agencyItems = append(agencyItems, map[string]any{
				"id":                 agency.GetInt64("public_id"),
				"name":               agency.GetString("name"),
				"payable_account_id": relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, agency.GetString("liability_account")),
			})
		}
		accounts, err := e.App.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && deleted_at = '' && is_active = true && subtype != 'accounts_receivable' && subtype != 'accounts_payable'",
			"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load accounts.", err)
		}
		payableIDs := map[int64]bool{}
		for _, agency := range agencies {
			if id := relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, agency.GetString("liability_account")); id > 0 {
				payableIDs[id] = true
			}
		}
		accountItems := make([]map[string]any, 0, len(accounts))
		for _, account := range accounts {
			if !isHomeCurrencyAccount(tenant.Company, account.GetString("currency_code")) {
				continue
			}
			accountItems = append(accountItems, map[string]any{
				"id":      account.GetInt64("public_id"),
				"code":    account.GetString("code"),
				"name":    account.GetString("name"),
				"type":    account.GetString("type"),
				"subtype": account.GetString("subtype"),
			})
		}
		// Adjustment accounts mirror Laravel's adjustmentAccountOptions(): the
		// chosen agency's payable account first, labelled "(no ledger entry)",
		// then every other account bar control and other agencies' payables.
		var selectedPayableID int64
		if raw := strings.TrimSpace(e.Request.URL.Query().Get("tax_agency_id")); raw != "" {
			agencyPublicID, parseErr := positivePublicID(raw)
			if parseErr != nil {
				return e.BadRequestError("Choose a valid tax agency.", nil)
			}
			for _, agency := range agencies {
				if agency.GetInt64("public_id") == agencyPublicID {
					selectedPayableID = relationPublicIDForCompany(e.App, tenant.Company.Id, ledger.CollectionAccounts, agency.GetString("liability_account"))
					break
				}
			}
			if selectedPayableID == 0 {
				return e.BadRequestError("Choose a valid tax agency.", nil)
			}
		}
		adjustmentItems := make([]map[string]any, 0, len(accountItems)+1)
		var selectedPayable map[string]any
		for _, item := range accountItems {
			id := item["id"].(int64)
			if id == selectedPayableID {
				copy := map[string]any{}
				for k, v := range item {
					copy[k] = v
				}
				copy["name"] = item["name"].(string) + " (no ledger entry)"
				copy["no_ledger_entry"] = true
				selectedPayable = copy
				continue
			}
			if payableIDs[id] {
				continue
			}
			adjustmentItems = append(adjustmentItems, item)
		}
		if selectedPayable != nil {
			adjustmentItems = append([]map[string]any{selectedPayable}, adjustmentItems...)
		}
		bankAccounts, err := e.App.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && deleted_at = '' && is_active = true && subtype = 'bank'",
			"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load bank accounts.", err)
		}
		bankItems := make([]map[string]any, 0, len(bankAccounts))
		for _, account := range bankAccounts {
			bankItems = append(bankItems, map[string]any{
				"id":    account.GetInt64("public_id"),
				"code":  account.GetString("code"),
				"name":  account.GetString("name"),
				"label": account.GetString("code") + " — " + account.GetString("name"),
			})
		}
		methods, err := e.App.FindRecordsByFilter("payment_methods",
			"company = {:company} && is_active = true", "name", 100, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load payment methods.", err)
		}
		methodItems := make([]map[string]any, 0, len(methods))
		for _, method := range methods {
			methodItems = append(methodItems, map[string]any{
				"id":        method.GetInt64("public_id"),
				"name":      method.GetString("name"),
				"is_cheque": method.GetBool("is_cheque"),
			})
		}
		nextReturnNo, err := ledger.PeekSequence(e.App, "company:"+tenant.Company.Id+":tax_return_no")
		if err != nil {
			return e.InternalServerError("Couldn't allocate the next tax return number.", err)
		}
		nextPaymentNo, err := ledger.PeekSequence(e.App, "company:"+tenant.Company.Id+":tax_return_payment_no")
		if err != nil {
			return e.InternalServerError("Couldn't allocate the next tax payment number.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{
			"agencies":            agencyItems,
			"accounts":            accountItems,
			"adjustment_accounts": adjustmentItems,
			"bank_accounts":       bankItems,
			"payment_methods":     methodItems,
			"next_return_no":      fmt.Sprintf("TR-%06d", nextReturnNo),
			"next_payment_no":     fmt.Sprintf("TRP-%06d", nextPaymentNo),
			// The company's own date, not the browser's: Laravel mounts the
			// payment form with $company->currentDateTime().
			"today": string(ledger.CompanyToday(tenant.Company)),
		})
	})

	r.POST(taxReturnsPath+"/drafts", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var input ledger.FilingInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := service.SaveTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, 0, input)
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		if record, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": result.ID}); err == nil {
			result.RecordID = record.Id
		}
		return e.JSON(http.StatusCreated, result)
	})

	r.POST(taxReturnsPath+"/preview", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var input ledger.FilingInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := service.PreviewTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.GET(taxReturnsPath+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		record, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		result, err := ledger.ReadTaxFiling(e.App, record, true)
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		if result.Status == "draft" {
			preview, err := service.PreviewTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, filingInputFromRecord(e.App, record))
			if err != nil {
				return taxFilingAPIError(e, err)
			}
			// The figures are live. The return is still the saved one.
			preview.ID, preview.TaxReturnNo = result.ID, result.TaxReturnNo
			result = preview
		}
		result.RecordID = record.Id
		agencyName := ""
		if agency, err := e.App.FindRecordById(ledger.CollectionTaxAgencies, record.GetString("tax_agency")); err == nil {
			agencyName = agency.GetString("name")
		}
		payments, err := taxReturnPayments(e.App, tenant.Company.Id, record.Id)
		if err != nil {
			return e.InternalServerError("Couldn't load tax payments.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{"return": result, "agency_name": agencyName, "payments": payments})
	})

	r.PUT(taxReturnsPath+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		var input ledger.FilingInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		var result ledger.TaxFiling
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionTaxReturns, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).SaveTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		if record, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": tenant.Company.Id, "id": id}); err == nil {
			result.RecordID = record.Id
		}
		return e.JSON(http.StatusOK, result)
	})

	r.POST(taxReturnsPath+"/{id}/actions/post", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		var body struct {
			AcceptedDifferenceCents *ledger.Cents `json:"accepted_difference_cents"`
		}
		if e.Request.ContentLength > 0 {
			if err := decodeStrictJSON(e, &body); err != nil {
				return err
			}
		}
		var result ledger.TaxFiling
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionTaxReturns, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).PostTaxFiling(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.AcceptedDifferenceCents)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	r.POST(taxReturnsPath+"/{id}/payments", func(e *core.RequestEvent) error {
		return saveTaxReturnPayment(e, policy, service, true)
	})
	r.PUT(taxReturnsPath+"/{id}/payments/{payment}", func(e *core.RequestEvent) error {
		return saveTaxReturnPayment(e, policy, service, false)
	})
	r.GET(taxReturnsPath+"/{id}/payments/{payment}", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		parentID, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		paymentID, err := positivePublicID(e.Request.PathValue("payment"))
		if err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		parent, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": parentID})
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		record, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
			"company = {:company} && public_id = {:id} && tax_return = {:parent}",
			dbx.Params{"company": tenant.Company.Id, "id": paymentID, "parent": parent.Id})
		if err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		return e.JSON(http.StatusOK, ledger.ReadTaxPayment(e.App, record))
	})
	r.POST(taxReturnsPath+"/{id}/payments/{payment}/actions/post", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		parentID, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		paymentID, err := positivePublicID(e.Request.PathValue("payment"))
		if err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		parent, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": parentID})
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		if _, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
			"company = {:company} && public_id = {:id} && tax_return = {:parent}",
			dbx.Params{"company": tenant.Company.Id, "id": paymentID, "parent": parent.Id}); err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		var result ledger.TaxPayment
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
				"company = {:company} && public_id = {:id} && tax_return = {:parent} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": paymentID, "parent": parent.Id})
			if err != nil {
				return ledger.ErrDocumentNotFound
			}
			finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceTaxReturnPayments, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).PostTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, paymentID)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.DELETE(taxReturnsPath+"/{id}/payments/{payment}", func(e *core.RequestEvent) error {
		tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		parentID, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		paymentID, err := positivePublicID(e.Request.PathValue("payment"))
		if err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		parent, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": parentID})
		if err != nil {
			return e.NotFoundError("The requested tax return wasn't found.", nil)
		}
		if _, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
			"company = {:company} && public_id = {:id} && tax_return = {:parent}",
			dbx.Params{"company": tenant.Company.Id, "id": paymentID, "parent": parent.Id}); err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		var result ledger.TaxPayment
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
				"company = {:company} && public_id = {:id} && tax_return = {:parent} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": paymentID, "parent": parent.Id})
			if err != nil {
				return ledger.ErrDocumentNotFound
			}
			finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceTaxReturnPayments, record.Id)
			if err != nil {
				return err
			}
			result, err = ledger.NewService(tx, policy).DeleteTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, paymentID)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return taxFilingAPIError(e, err)
		}
		if result.ID == 0 {
			return e.NoContent(http.StatusNoContent)
		}
		return e.JSON(http.StatusOK, result)
	})
}

func saveTaxReturnPayment(e *core.RequestEvent, policy *access.Access, service *ledger.Service, create bool) error {
	tenant, err := authorizeTaxSection(e, policy, auth.SectionReports)
	if err != nil {
		return err
	}
	parentID, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested tax return wasn't found.", nil)
	}
	parent, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturns,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": parentID})
	if err != nil {
		return e.NotFoundError("The requested tax return wasn't found.", nil)
	}
	var input struct {
		ledger.TaxPaymentInput
		Post *bool `json:"post"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	id := int64(0)
	if !create {
		id, err = positivePublicID(e.Request.PathValue("payment"))
		if err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
		if _, err := e.App.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
			"company = {:company} && public_id = {:id} && tax_return = {:parent}",
			dbx.Params{"company": tenant.Company.Id, "id": id, "parent": parent.Id}); err != nil {
			return e.NotFoundError("The requested tax payment wasn't found.", nil)
		}
	}
	input.TaxReturnID = parentID
	post := create && (input.Post == nil || *input.Post)
	var result ledger.TaxPayment
	if create {
		result, err = service.SaveTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, 0, input.TaxPaymentInput, post)
	} else {
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, findErr := tx.FindFirstRecordByFilter(ledger.CollectionTaxReturnPayments,
				"company = {:company} && public_id = {:id} && tax_return = {:parent} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id, "parent": parent.Id})
			if findErr != nil {
				return ledger.ErrDocumentNotFound
			}
			finish, leaseErr := beginStaffActionLease(e, tx, tenant, editlock.ResourceTaxReturnPayments, record.Id)
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).SaveTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.TaxPaymentInput, false)
			if leaseErr != nil {
				return leaseErr
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
	}
	if err != nil {
		return taxFilingAPIError(e, err)
	}
	status := http.StatusOK
	if create {
		status = http.StatusCreated
	}
	return e.JSON(status, result)
}

func taxFilingAPIError(e *core.RequestEvent, err error) error {
	var difference *ledger.TaxFilingDifference
	if errors.As(err, &difference) {
		return e.JSON(http.StatusConflict, map[string]any{
			"message":          difference.Error(),
			"difference_cents": int64(difference.Difference),
		})
	}
	switch {
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrInvalidDate), errors.Is(err, ledger.ErrUnbalanced):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ledger.ErrDocumentNotFound):
		return e.NotFoundError("The requested tax record wasn't found.", nil)
	case errors.Is(err, ledger.ErrDocumentConflict), errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.Error(http.StatusConflict, err.Error(), nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, err.Error(), nil)
	default:
		var locked *editlock.Locked
		var lost *editlock.Lost
		if errors.As(err, &locked) || errors.As(err, &lost) {
			return staffActionLeaseError(e, err)
		}
		return taxAPIError(e, err)
	}
}

func filingInputFromRecord(app core.App, record *core.Record) ledger.FilingInput {
	input := ledger.FilingInput{
		TaxAgencyID:     lookupPublicID(app, ledger.CollectionTaxAgencies, record.GetString("tax_agency")),
		TaxReturnNo:     record.GetString("tax_return_no"),
		PeriodStart:     record.GetString("period_start"),
		PeriodEnd:       record.GetString("period_end"),
		FilingReference: record.GetString("filing_reference"),
		Notes:           record.GetString("notes"),
	}
	var excluded []int64
	if value := strings.TrimSpace(record.GetString("excluded_journal_lines")); value != "" && value != "null" {
		if err := jsonUnmarshalString(value, &excluded); err == nil {
			input.Excluded = &excluded
		}
	}
	var adjustments []ledger.FilingAdjustment
	if value := strings.TrimSpace(record.GetString("return_adjustments")); value != "" && value != "null" {
		if err := jsonUnmarshalString(value, &adjustments); err == nil {
			input.Adjustments = &adjustments
		}
	}
	return input
}

func taxReturnPayments(app core.App, companyID, returnRecordID string) ([]ledger.TaxPayment, error) {
	records, err := app.FindRecordsByFilter(ledger.CollectionTaxReturnPayments,
		"company = {:company} && tax_return = {:parent}", "-payment_date,-public_id", 0, 0,
		dbx.Params{"company": companyID, "parent": returnRecordID})
	if err != nil {
		return nil, err
	}
	items := make([]ledger.TaxPayment, 0, len(records))
	for _, record := range records {
		items = append(items, ledger.ReadTaxPayment(app, record))
	}
	return items, nil
}

func isHomeCurrencyAccount(company *core.Record, currency string) bool {
	code := strings.ToUpper(strings.TrimSpace(currency))
	if code == "" {
		return true
	}
	home := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if home == "" {
		home = "USD"
	}
	return code == home
}

func jsonUnmarshalString(value string, output any) error {
	return json.Unmarshal([]byte(value), output)
}
