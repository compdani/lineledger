package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// registerBankingDocumentRoutes mounts the staff deposit and cheque editors.
// Deposits and cheques share the banking section; every route is scoped to the
// company slug. Writes to an existing document honour the staff edit lease and
// echo the full document so the form can reload without a second request.
func registerBankingDocumentRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	r.GET(base+"/deposits/undeposited-sales-receipts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		items, err := ledger.UndepositedSalesReceipts(e.App, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.POST(base+"/deposits/undeposited-receipts/export/{format}", func(e *core.RequestEvent) error {
		return exportDepositReceipts(e, policy)
	})

	r.GET(base+"/deposits/undeposited-receipts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		var depositID int64
		if raw := e.Request.URL.Query().Get("deposit"); raw != "" {
			depositID, err = positivePublicID(raw)
			if err != nil {
				return e.NotFoundError("The requested deposit wasn't found.", nil)
			}
			if _, err := findCompanyDocument(e, tenant, ledger.CollectionDeposits, depositID); err != nil {
				return staffBankingError(e, err)
			}
		}
		items, err := ledger.DepositReceiptOptions(e.App, tenant.Company.Id, depositID)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{
			"items": items, "today": ledger.CompanyToday(tenant.Company),
			"company_currency_code": ledger.CompanyHomeCurrency(tenant.Company),
		})
	})

	r.GET(base+"/deposits", func(e *core.RequestEvent) error {
		return listStaffDeposits(e, policy)
	})
	r.GET(base+"/deposits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested deposit wasn't found.", nil)
		}
		result, err := loadStaffDeposit(e.App, tenant.Company.Id, id)
		if err != nil {
			return staffBankingError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base+"/deposits", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		input, err := decodeStaffDeposit(e)
		if err != nil {
			return err
		}
		id, err := service.V1CreateDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return staffBankingError(e, err)
		}
		result, err := loadStaffDeposit(e.App, tenant.Company.Id, id)
		if err != nil {
			return staffBankingError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.PUT(base+"/deposits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested deposit wasn't found.", nil)
		}
		input, err := decodeStaffDeposit(e)
		if err != nil {
			return err
		}
		input.DepositID = id
		input.Post = false
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionDeposits, id,
			func(s *ledger.Service) error {
				_, err := s.V1UpdateDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
				return err
			},
			func(app core.App) (any, error) { return loadStaffDeposit(app, tenant.Company.Id, id) },
		)
	})
	r.DELETE(base+"/deposits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested deposit wasn't found.", nil)
		}
		return deleteStaffBankingDocument(e, policy, tenant, ledger.CollectionDeposits, id,
			func(s *ledger.Service) error {
				_, err := s.V1DeleteDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
				return err
			})
	})
	r.POST(base+"/deposits/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested deposit wasn't found.", nil)
		}
		action := e.Request.PathValue("action")
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionDeposits, id,
			func(s *ledger.Service) error {
				switch action {
				case "post":
					_, err := s.PostDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
					return err
				case "void":
					_, err := s.VoidDeposit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
					return err
				default:
					return errBankingAction
				}
			},
			func(app core.App) (any, error) { return loadStaffDeposit(app, tenant.Company.Id, id) },
		)
	})

	r.GET(base+"/cheques/payee-defaults", func(e *core.RequestEvent) error {
		return chequePayeeDefaults(e, policy)
	})
	r.GET(base+"/cheques", func(e *core.RequestEvent) error {
		return listStaffCheques(e, policy)
	})
	r.GET(base+"/cheques/number", func(e *core.RequestEvent) error {
		return chequeNumberOptions(e, policy)
	})
	r.GET(base+"/cheques/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested cheque wasn't found.", nil)
		}
		result, err := loadStaffCheque(e.App, tenant.Company.Id, id)
		if err != nil {
			return staffBankingError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base+"/cheques", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		input, legacyInput, legacyShape, err := decodeStaffCheque(e)
		if err != nil {
			return err
		}
		var id int64
		if legacyShape {
			saved, err := service.SaveCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, legacyInput)
			if err != nil {
				return staffBankingError(e, err)
			}
			id = saved.ID
		} else {
			id, err = service.V1CreateCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return staffBankingError(e, err)
			}
		}
		result, err := loadStaffCheque(e.App, tenant.Company.Id, id)
		if err != nil {
			return staffBankingError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.PUT(base+"/cheques/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested cheque wasn't found.", nil)
		}
		input, _, _, err := decodeStaffCheque(e)
		if err != nil {
			return err
		}
		input.ChequeID = id
		input.Post = false
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionCheques, id,
			func(s *ledger.Service) error {
				_, err := s.V1UpdateCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
				return err
			},
			func(app core.App) (any, error) { return loadStaffCheque(app, tenant.Company.Id, id) },
		)
	})
	r.DELETE(base+"/cheques/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested cheque wasn't found.", nil)
		}
		return deleteStaffBankingDocument(e, policy, tenant, ledger.CollectionCheques, id,
			func(s *ledger.Service) error {
				_, err := s.V1DeleteCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
				return err
			})
	})
	r.POST(base+"/cheques/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested cheque wasn't found.", nil)
		}
		action := e.Request.PathValue("action")
		return runStaffBankingDetail(e, policy, tenant, ledger.CollectionCheques, id,
			func(s *ledger.Service) error {
				switch action {
				case "post":
					_, err := s.PostCheque(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
					return err
				case "void":
					voidDate := ""
					if e.Request.ContentLength > 0 {
						var body struct {
							VoidDate string `json:"void_date"`
						}
						if err := decodeStrictJSON(e, &body); err != nil {
							return err
						}
						voidDate = body.VoidDate
					}
					_, err := s.VoidChequeOn(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, voidDate)
					return err
				default:
					return errBankingAction
				}
			},
			func(app core.App) (any, error) { return loadStaffCheque(app, tenant.Company.Id, id) },
		)
	})
}

var errBankingAction = errors.New("the requested banking action wasn't found")

func runStaffBankingDetail(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	collection string, id int64, apply func(*ledger.Service) error, load func(core.App) (any, error)) error {
	var out any
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := findBankingRecord(tx, collection, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, collection, record.Id)
		if err != nil {
			return err
		}
		if err := apply(ledger.NewService(tx, policy)); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		out, err = load(tx)
		return err
	})
	if err != nil {
		if errors.Is(err, errBankingAction) {
			return e.NotFoundError("The requested action wasn't found.", nil)
		}
		return staffBankingError(e, err)
	}
	return e.JSON(http.StatusOK, out)
}

func deleteStaffBankingDocument(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	collection string, id int64, apply func(*ledger.Service) error) error {
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := findBankingRecord(tx, collection, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, collection, record.Id)
		if err != nil {
			return err
		}
		// Release the lease before deleting the record: the lease guard refuses
		// a record whose deleted_at is already set.
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		return apply(ledger.NewService(tx, policy))
	})
	if err != nil {
		return staffBankingError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func findBankingRecord(app core.App, collection, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	return rec, err
}

func staffBankingError(e *core.RequestEvent, err error) error {
	var locked *editlock.Locked
	if errors.As(err, &locked) {
		return writeStaffLocked(e, locked)
	}
	var lost *editlock.Lost
	if errors.As(err, &lost) {
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	}
	var fields *ledger.V1FieldErrors
	if errors.As(err, &fields) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  fields.Fields,
		})
	}
	var failure *ledger.V1BankingFailure
	if errors.As(err, &failure) {
		status := http.StatusUnprocessableEntity
		if failure.Conflict {
			status = http.StatusConflict
		}
		return e.Error(status, failure.Message, nil)
	}
	return documentAPIError(e, err)
}

type staffChequeSummary struct {
	ID              int64  `json:"id"`
	RecordID        string `json:"record_id"`
	ChequeNo        string `json:"cheque_no"`
	ChequeDate      string `json:"cheque_date"`
	BankAccountID   int64  `json:"bank_account_id"`
	BankAccountName string `json:"bank_account_name"`
	PayeeContactID  int64  `json:"payee_contact_id,omitempty"`
	PayeeName       string `json:"payee_name"`
	AmountCents     int64  `json:"amount_cents"`
	Status          string `json:"status"`
	Memo            string `json:"memo"`
	PayeeLine1      string `json:"payee_line1,omitempty"`
	PayeeLine2      string `json:"payee_line2,omitempty"`
	PayeeCity       string `json:"payee_city,omitempty"`
	PayeeRegion     string `json:"payee_region,omitempty"`
	PayeePostalCode string `json:"payee_postal_code,omitempty"`
	PayeeCountry    string `json:"payee_country,omitempty"`
	Updated         string `json:"updated"`
	// Type distinguishes a hand-written cheque from a payroll cheque in the
	// merged register; only payroll rows carry a pay run.
	Type     string `json:"type"`
	PayRunID int64  `json:"pay_run_id,omitempty"`
	PayRunNo string `json:"pay_run_no,omitempty"`
}

type staffChequeLine struct {
	ID                        int64  `json:"id"`
	AccountID                 int64  `json:"account_id"`
	ContactID                 int64  `json:"contact_id,omitempty"`
	Description               string `json:"description"`
	AmountCents               int64  `json:"amount_cents"`
	TaxCodeID                 int64  `json:"tax_code_id,omitempty"`
	TaxOverrideCents          *int64 `json:"tax_override_cents,omitempty"`
	SecondaryTaxCodeID        int64  `json:"secondary_tax_code_id,omitempty"`
	SecondaryTaxOverrideCents *int64 `json:"secondary_tax_override_cents,omitempty"`
	TaxCents                  int64  `json:"tax_cents"`
	SecondaryTaxCents         int64  `json:"secondary_tax_cents"`
	ClassID                   int64  `json:"class_id,omitempty"`
	LocationID                int64  `json:"location_id,omitempty"`
	FundID                    int64  `json:"fund_id,omitempty"`
}

type staffChequeDetail struct {
	staffChequeSummary
	JournalEntryID int64             `json:"journal_entry_id,omitempty"`
	Lines          []staffChequeLine `json:"lines"`
}

type staffDepositSummary struct {
	ID              int64  `json:"id"`
	RecordID        string `json:"record_id"`
	DepositNo       string `json:"deposit_no"`
	DepositDate     string `json:"deposit_date"`
	BankAccountID   int64  `json:"bank_account_id"`
	BankAccountName string `json:"bank_account_name"`
	AmountCents     int64  `json:"amount_cents"`
	Status          string `json:"status"`
	Memo            string `json:"memo"`
	Updated         string `json:"updated"`
}

type staffDepositLine struct {
	ID                int64  `json:"id"`
	SalesReceiptID    int64  `json:"sales_receipt_id,omitempty"`
	SalesReceiptNo    string `json:"sales_receipt_no,omitempty"`
	CustomerReceiptID int64  `json:"customer_receipt_id,omitempty"`
	ReceiptNo         string `json:"receipt_no,omitempty"`
	AccountID         int64  `json:"account_id,omitempty"`
	ContactID         int64  `json:"contact_id,omitempty"`
	Description       string `json:"description"`
	AmountCents       int64  `json:"amount_cents"`
	ClassID           int64  `json:"class_id,omitempty"`
	LocationID        int64  `json:"location_id,omitempty"`
	FundID            int64  `json:"fund_id,omitempty"`
}

type staffDepositDetail struct {
	staffDepositSummary
	JournalEntryID int64              `json:"journal_entry_id,omitempty"`
	Lines          []staffDepositLine `json:"lines"`
}

type staffChequeRow struct {
	RecordID        string `db:"record_id"`
	ID              int64  `db:"id"`
	ChequeNo        string `db:"cheque_no"`
	ChequeDate      string `db:"cheque_date"`
	BankAccountID   int64  `db:"bank_account_id"`
	BankAccountName string `db:"bank_account_name"`
	PayeeContactID  int64  `db:"payee_contact_id"`
	PayeeName       string `db:"payee_name"`
	AmountCents     int64  `db:"amount_cents"`
	Status          string `db:"status"`
	Memo            string `db:"memo"`
	PayeeLine1      string `db:"payee_line1"`
	PayeeLine2      string `db:"payee_line2"`
	PayeeCity       string `db:"payee_city"`
	PayeeRegion     string `db:"payee_region"`
	PayeePostalCode string `db:"payee_postal_code"`
	PayeeCountry    string `db:"payee_country"`
	Updated         string `db:"updated"`
	JournalEntryID  int64  `db:"journal_entry_id"`
}

type staffDepositRow struct {
	RecordID        string `db:"record_id"`
	ID              int64  `db:"id"`
	DepositNo       string `db:"deposit_no"`
	DepositDate     string `db:"deposit_date"`
	BankAccountID   int64  `db:"bank_account_id"`
	BankAccountName string `db:"bank_account_name"`
	AmountCents     int64  `db:"amount_cents"`
	Status          string `db:"status"`
	Memo            string `db:"memo"`
	Updated         string `db:"updated"`
	JournalEntryID  int64  `db:"journal_entry_id"`
}

const staffChequeSelect = `
	SELECT ch.id AS record_id,
	       ch.public_id AS id,
	       ch.cheque_no,
	       ch.cheque_date,
	       a.public_id AS bank_account_id,
	       a.code || ' - ' || a.name AS bank_account_name,
	       COALESCE(c.public_id, 0) AS payee_contact_id,
	       ch.payee_name,
	       COALESCE(ch.memo, '') AS memo,
	       COALESCE(ch.payee_line1, '') AS payee_line1,
	       COALESCE(ch.payee_line2, '') AS payee_line2,
	       COALESCE(ch.payee_city, '') AS payee_city,
	       COALESCE(ch.payee_region, '') AS payee_region,
	       COALESCE(ch.payee_postal_code, '') AS payee_postal_code,
	       COALESCE(ch.payee_country, '') AS payee_country,
	       ch.amount_cents,
	       ch.status,
	       ch.updated,
	       COALESCE(je.public_id, 0) AS journal_entry_id
	FROM cheques AS ch
	INNER JOIN accounts AS a ON a.id = ch.bank_account AND a.company = ch.company
	LEFT JOIN contacts AS c ON c.id = ch.payee_contact AND c.company = ch.company
	LEFT JOIN journal_entries AS je ON je.id = ch.journal_entry AND je.company = ch.company
	WHERE ch.company = {:company}
	  AND (ch.deleted_at = '' OR ch.deleted_at IS NULL)
`

const staffDepositSelect = `
	SELECT d.id AS record_id,
	       d.public_id AS id,
	       d.deposit_no,
	       d.deposit_date,
	       a.public_id AS bank_account_id,
	       a.code || ' - ' || a.name AS bank_account_name,
	       d.amount_cents,
	       d.status,
	       COALESCE(d.memo, '') AS memo,
	       d.updated,
	       COALESCE(je.public_id, 0) AS journal_entry_id
	FROM deposits AS d
	INNER JOIN accounts AS a ON a.id = d.bank_account AND a.company = d.company
	LEFT JOIN journal_entries AS je ON je.id = d.journal_entry AND je.company = d.company
	WHERE d.company = {:company}
	  AND (d.deleted_at = '' OR d.deleted_at IS NULL)
`

// listStaffCheques returns Laravel's merged cheque register: hand-written
// cheques plus, when the payroll module is on, the pay run's cheques. Search
// matches only the cheque number or payee, the list is ordered by cheque date
// and id descending, and it pages 25 rows like the Livewire page.
func listStaffCheques(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	search := strings.TrimSpace(query.Get("search"))
	params := dbx.Params{"company": tenant.Company.Id}
	filter := ""
	if search != "" {
		filter = " AND (ch.cheque_no LIKE {:search} OR ch.payee_name LIKE {:search})"
		params["search"] = "%" + search + "%"
	}
	rows := make([]staffChequeRow, 0)
	if err := e.App.DB().NewQuery(staffChequeSelect + filter).
		Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
		return documentAPIError(e, err)
	}
	type mergedCheque struct {
		row      staffChequeSummary
		kind     string
		payRunID int64
		payRunNo string
	}
	merged := make([]mergedCheque, 0, len(rows))
	for _, row := range rows {
		merged = append(merged, mergedCheque{
			row: staffChequeSummary{
				ID: row.ID, RecordID: row.RecordID, ChequeNo: row.ChequeNo, ChequeDate: row.ChequeDate,
				BankAccountID: row.BankAccountID, BankAccountName: row.BankAccountName,
				PayeeContactID: row.PayeeContactID, PayeeName: row.PayeeName, AmountCents: row.AmountCents,
				Status: row.Status, Memo: row.Memo, Updated: row.Updated,
			},
			kind: "expense",
		})
	}
	payrollEnabled, err := access.SectionEnabled(e.App, tenant.Company, auth.SectionPayroll)
	if err != nil {
		return e.InternalServerError("Couldn't check the payroll module.", err)
	}
	if payrollEnabled {
		payrollFilter := "company = {:company}"
		payrollParams := dbx.Params{"company": tenant.Company.Id}
		if search != "" {
			payrollFilter += " && (cheque_no ~ {:search} || payee_name ~ {:search})"
			payrollParams["search"] = search
		}
		payrollRows, err := e.App.FindRecordsByFilter(ledger.CollectionPayrollCheques, payrollFilter, "-cheque_date,-public_id", 0, 0, payrollParams)
		if err != nil {
			return documentAPIError(e, err)
		}
		for _, rec := range payrollRows {
			bankAccount := rec.GetString("bank_account")
			bankID, bankName := int64(0), ""
			if account, err := e.App.FindRecordById(ledger.CollectionAccounts, bankAccount); err == nil && account.GetString("company") == tenant.Company.Id {
				bankID = int64(account.GetFloat("public_id"))
				bankName = account.GetString("code") + " - " + account.GetString("name")
			}
			payRunID, payRunNo := int64(0), ""
			if runRec, err := e.App.FindRecordById(ledger.CollectionPayRuns, rec.GetString("pay_run")); err == nil && runRec.GetString("company") == tenant.Company.Id {
				payRunID = int64(runRec.GetFloat("public_id"))
				payRunNo = runRec.GetString("pay_run_no")
			}
			merged = append(merged, mergedCheque{
				row: staffChequeSummary{
					ID: int64(rec.GetFloat("public_id")), RecordID: rec.Id,
					ChequeNo: rec.GetString("cheque_no"), ChequeDate: rec.GetString("cheque_date"),
					BankAccountID: bankID, BankAccountName: bankName,
					PayeeContactID: contactPublicIDForRecord(e.App, tenant.Company.Id, rec.GetString("payee_contact")),
					PayeeName:      rec.GetString("payee_name"), AmountCents: rec.GetInt64("amount_cents"),
					Status: rec.GetString("status"), Updated: rec.GetString("updated"),
				},
				kind: "payroll", payRunID: payRunID, payRunNo: payRunNo,
			})
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		left, right := merged[i], merged[j]
		if left.row.ChequeDate != right.row.ChequeDate {
			return left.row.ChequeDate > right.row.ChequeDate
		}
		if left.row.ID != right.row.ID {
			return left.row.ID > right.row.ID
		}
		return left.kind == "expense" && right.kind != "expense"
	})
	page := parseListPage(query)
	total := int64(len(merged))
	start := page.Offset
	if start > len(merged) {
		start = len(merged)
	}
	end := start + page.Limit
	if end > len(merged) {
		end = len(merged)
	}
	items := make([]staffChequeSummary, 0, end-start)
	for _, cheque := range merged[start:end] {
		item := cheque.row
		item.Type = cheque.kind
		item.PayRunID = cheque.payRunID
		item.PayRunNo = cheque.payRunNo
		items = append(items, item)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

func contactPublicIDForRecord(app core.App, companyID, recordID string) int64 {
	if strings.TrimSpace(recordID) == "" {
		return 0
	}
	rec, err := app.FindRecordById(ledger.CollectionContacts, recordID)
	if err != nil || rec.GetString("company") != companyID {
		return 0
	}
	return int64(rec.GetFloat("public_id"))
}

func listStaffDeposits(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	search := strings.TrimSpace(query.Get("search"))
	params := dbx.Params{"company": tenant.Company.Id}
	filter := ""
	if search != "" {
		filter = " AND d.deposit_no LIKE {:search}"
		params["search"] = "%" + search + "%"
	}
	rows := make([]staffDepositRow, 0)
	if err := e.App.DB().NewQuery(staffDepositSelect + filter + " ORDER BY d.deposit_date DESC, d.public_id DESC").
		Bind(params).WithContext(e.Request.Context()).All(&rows); err != nil {
		return documentAPIError(e, err)
	}
	page := parseListPage(query)
	total := int64(len(rows))
	start := page.Offset
	if start > len(rows) {
		start = len(rows)
	}
	end := start + page.Limit
	if end > len(rows) {
		end = len(rows)
	}
	items := make([]staffDepositSummary, 0, end-start)
	for _, row := range rows[start:end] {
		items = append(items, staffDepositSummary{
			ID: row.ID, RecordID: row.RecordID, DepositNo: row.DepositNo, DepositDate: row.DepositDate,
			BankAccountID: row.BankAccountID, BankAccountName: row.BankAccountName,
			AmountCents: row.AmountCents, Status: row.Status, Memo: row.Memo, Updated: row.Updated,
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}

func loadStaffCheque(app core.App, companyID string, id int64) (staffChequeDetail, error) {
	var row staffChequeRow
	err := app.DB().NewQuery(staffChequeSelect + " AND ch.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return staffChequeDetail{}, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return staffChequeDetail{}, err
	}
	lines, err := loadStaffChequeLines(app, companyID, []string{row.RecordID})
	if err != nil {
		return staffChequeDetail{}, err
	}
	return staffChequeDetail{
		staffChequeSummary: staffChequeSummary{
			ID: row.ID, RecordID: row.RecordID, ChequeNo: row.ChequeNo, ChequeDate: row.ChequeDate,
			BankAccountID: row.BankAccountID, BankAccountName: row.BankAccountName,
			PayeeContactID: row.PayeeContactID, PayeeName: row.PayeeName, AmountCents: row.AmountCents,
			Status: row.Status, Memo: row.Memo, Updated: row.Updated,
			PayeeLine1: row.PayeeLine1, PayeeLine2: row.PayeeLine2, PayeeCity: row.PayeeCity,
			PayeeRegion: row.PayeeRegion, PayeePostalCode: row.PayeePostalCode, PayeeCountry: row.PayeeCountry,
		},
		JournalEntryID: row.JournalEntryID,
		Lines:          lines[row.RecordID],
	}, nil
}

type staffChequeLineRow struct {
	ID                        int64  `db:"id"`
	ChequeRecordID            string `db:"cheque_record_id"`
	AccountID                 int64  `db:"account_id"`
	ContactID                 int64  `db:"contact_id"`
	Description               string `db:"description"`
	AmountCents               int64  `db:"amount_cents"`
	TaxCodeID                 int64  `db:"tax_code_id"`
	TaxOverrideCents          *int64 `db:"tax_override_cents"`
	SecondaryTaxCodeID        int64  `db:"secondary_tax_code_id"`
	SecondaryTaxOverrideCents *int64 `db:"secondary_tax_override_cents"`
	TaxCents                  int64  `db:"tax_cents"`
	SecondaryTaxCents         int64  `db:"secondary_tax_cents"`
	ClassID                   int64  `db:"class_id"`
	LocationID                int64  `db:"location_id"`
	FundID                    int64  `db:"fund_id"`
}

func loadStaffChequeLines(app core.App, companyID string, chequeIDs []string) (map[string][]staffChequeLine, error) {
	grouped := map[string][]staffChequeLine{}
	if len(chequeIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(chequeIDs))
	for i, id := range chequeIDs {
		key := fmt.Sprintf("ch%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	rows := make([]staffChequeLineRow, 0)
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.cheque AS cheque_record_id,
		       a.public_id AS account_id,
		       COALESCE(c.public_id, 0) AS contact_id,
		       COALESCE(l.description, '') AS description,
		       l.amount_cents,
		       COALESCE(tc.public_id, 0) AS tax_code_id,
		       CASE WHEN l.has_tax_override = 1 THEN l.tax_override_cents END AS tax_override_cents,
		       COALESCE(stc.public_id, 0) AS secondary_tax_code_id,
		       CASE WHEN l.has_secondary_tax_override = 1 THEN l.secondary_tax_override_cents END AS secondary_tax_override_cents,
		       l.tax_cents,
		       l.secondary_tax_cents,
		       COALESCE(cl.public_id, 0) AS class_id,
		       COALESCE(loc.public_id, 0) AS location_id,
		       COALESCE(f.public_id, 0) AS fund_id
		FROM cheque_lines AS l
		INNER JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts AS c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN tax_codes AS tc ON tc.id = l.tax_code AND tc.company = l.company
		LEFT JOIN tax_codes AS stc ON stc.id = l.secondary_tax_code AND stc.company = l.company
		LEFT JOIN classifications AS cl ON cl.id = l.class AND cl.company = l.company
		LEFT JOIN locations AS loc ON loc.id = l.location AND loc.company = l.company
		LEFT JOIN funds AS f ON f.id = l.fund AND f.company = l.company
		WHERE l.company = {:company}
		  AND l.cheque IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(context.Background()).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.ChequeRecordID] = append(grouped[row.ChequeRecordID], staffChequeLine{
			ID: row.ID, AccountID: row.AccountID, ContactID: row.ContactID, Description: row.Description,
			AmountCents: row.AmountCents, TaxCodeID: row.TaxCodeID, TaxOverrideCents: row.TaxOverrideCents,
			SecondaryTaxCodeID: row.SecondaryTaxCodeID, SecondaryTaxOverrideCents: row.SecondaryTaxOverrideCents,
			TaxCents: row.TaxCents, SecondaryTaxCents: row.SecondaryTaxCents,
			ClassID: row.ClassID, LocationID: row.LocationID, FundID: row.FundID,
		})
	}
	return grouped, nil
}

func loadStaffDeposit(app core.App, companyID string, id int64) (staffDepositDetail, error) {
	var row staffDepositRow
	err := app.DB().NewQuery(staffDepositSelect + " AND d.public_id = {:id}").
		Bind(dbx.Params{"company": companyID, "id": id}).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return staffDepositDetail{}, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return staffDepositDetail{}, err
	}
	lines, err := loadStaffDepositLines(app, companyID, []string{row.RecordID})
	if err != nil {
		return staffDepositDetail{}, err
	}
	return staffDepositDetail{
		staffDepositSummary: staffDepositSummary{
			ID: row.ID, RecordID: row.RecordID, DepositNo: row.DepositNo, DepositDate: row.DepositDate,
			BankAccountID: row.BankAccountID, BankAccountName: row.BankAccountName,
			AmountCents: row.AmountCents, Status: row.Status, Memo: row.Memo, Updated: row.Updated,
		},
		JournalEntryID: row.JournalEntryID,
		Lines:          lines[row.RecordID],
	}, nil
}

type staffDepositLineRow struct {
	ID                int64  `db:"id"`
	DepositRecordID   string `db:"deposit_record_id"`
	SalesReceiptID    int64  `db:"sales_receipt_id"`
	SalesReceiptNo    string `db:"sales_receipt_no"`
	CustomerReceiptID int64  `db:"customer_receipt_id"`
	ReceiptNo         string `db:"receipt_no"`
	AccountID         int64  `db:"account_id"`
	ContactID         int64  `db:"contact_id"`
	Description       string `db:"description"`
	AmountCents       int64  `db:"amount_cents"`
	ClassID           int64  `db:"class_id"`
	LocationID        int64  `db:"location_id"`
	FundID            int64  `db:"fund_id"`
}

func loadStaffDepositLines(app core.App, companyID string, depositIDs []string) (map[string][]staffDepositLine, error) {
	grouped := map[string][]staffDepositLine{}
	if len(depositIDs) == 0 {
		return grouped, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(depositIDs))
	for i, id := range depositIDs {
		key := fmt.Sprintf("d%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	rows := make([]staffDepositLineRow, 0)
	err := app.DB().NewQuery(`
		SELECT l.public_id AS id,
		       l.deposit AS deposit_record_id,
		       COALESCE(sr.public_id, 0) AS sales_receipt_id,
		       COALESCE(sr.sales_receipt_no, '') AS sales_receipt_no,
		       COALESCE(cr.public_id, 0) AS customer_receipt_id,
		       COALESCE(cr.receipt_no, '') AS receipt_no,
		       COALESCE(a.public_id, 0) AS account_id,
		       COALESCE(c.public_id, 0) AS contact_id,
		       COALESCE(l.description, '') AS description,
		       l.amount_cents,
		       COALESCE(cl.public_id, 0) AS class_id,
		       COALESCE(loc.public_id, 0) AS location_id,
		       COALESCE(f.public_id, 0) AS fund_id
		FROM deposit_lines AS l
		LEFT JOIN accounts AS a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts AS c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN customer_receipts AS cr ON cr.id = l.customer_receipt AND cr.company = l.company
		LEFT JOIN sales_receipts AS sr ON sr.id = l.sales_receipt AND sr.company = l.company
		LEFT JOIN classifications AS cl ON cl.id = l.class AND cl.company = l.company
		LEFT JOIN locations AS loc ON loc.id = l.location AND loc.company = l.company
		LEFT JOIN funds AS f ON f.id = l.fund AND f.company = l.company
		WHERE l.company = {:company}
		  AND l.deposit IN (` + strings.Join(holders, ", ") + `)
		ORDER BY l.line_order ASC, l.public_id ASC
	`).Bind(params).WithContext(context.Background()).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		grouped[row.DepositRecordID] = append(grouped[row.DepositRecordID], staffDepositLine{
			ID: row.ID, SalesReceiptID: row.SalesReceiptID, SalesReceiptNo: row.SalesReceiptNo,
			CustomerReceiptID: row.CustomerReceiptID, ReceiptNo: row.ReceiptNo,
			AccountID: row.AccountID, ContactID: row.ContactID, Description: row.Description,
			AmountCents: row.AmountCents, ClassID: row.ClassID, LocationID: row.LocationID, FundID: row.FundID,
		})
	}
	return grouped, nil
}

type staffChequePayload struct {
	Post               *bool                    `json:"post,omitempty"`
	BankAccountID      int64                    `json:"bank_account_id"`
	ChequeNo           string                   `json:"cheque_no"`
	ChequeDate         string                   `json:"cheque_date"`
	PayeeContactID     int64                    `json:"payee_contact_id,omitempty"`
	NewPayeeName       string                   `json:"new_payee_name,omitempty"`
	PayeeName          string                   `json:"payee_name"`
	PayeeAddress       *staffChequeAddress      `json:"payee_address,omitempty"`
	UpdatePayeeAddress bool                     `json:"update_payee_address,omitempty"`
	Memo               string                   `json:"memo"`
	Lines              []staffChequeLinePayload `json:"lines"`
}

type staffChequeAddress struct {
	Line1      *string `json:"line1"`
	Line2      *string `json:"line2"`
	City       *string `json:"city"`
	Region     *string `json:"region"`
	PostalCode *string `json:"postal_code"`
	Country    *string `json:"country"`
}

type staffChequeLinePayload struct {
	AccountID                 int64  `json:"account_id"`
	ContactID                 int64  `json:"contact_id,omitempty"`
	NewContactName            string `json:"new_contact_name,omitempty"`
	Description               string `json:"description"`
	AmountCents               int64  `json:"amount_cents"`
	TaxCents                  *int64 `json:"tax_cents,omitempty"`
	TaxCodeID                 int64  `json:"tax_code_id,omitempty"`
	TaxOverrideCents          *int64 `json:"tax_override_cents,omitempty"`
	SecondaryTaxCodeID        int64  `json:"secondary_tax_code_id,omitempty"`
	SecondaryTaxOverrideCents *int64 `json:"secondary_tax_override_cents,omitempty"`
	ClassID                   int64  `json:"class_id,omitempty"`
	LocationID                int64  `json:"location_id,omitempty"`
	FundID                    int64  `json:"fund_id,omitempty"`
}

func valueOfAddressPart(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func chequePayeeDefaults(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.URL.Query().Get("payee_id"))
	if err != nil {
		return e.NotFoundError("The selected payee wasn't found.", nil)
	}
	payee, err := e.App.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = '' && is_active = true && (is_customer = true || is_vendor = true || is_employee = true || is_other_name = true)",
		dbx.Params{"company": tenant.Company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return e.NotFoundError("The selected payee wasn't found.", nil)
	}
	if err != nil {
		return e.InternalServerError("Couldn't load the selected payee.", err)
	}
	return e.JSON(http.StatusOK, map[string]string{
		"account_no":          payee.GetString("account_no"),
		"billing_line1":       payee.GetString("billing_line1"),
		"billing_line2":       payee.GetString("billing_line2"),
		"billing_city":        payee.GetString("billing_city"),
		"billing_region":      payee.GetString("billing_region"),
		"billing_postal_code": payee.GetString("billing_postal_code"),
		"billing_country":     payee.GetString("billing_country"),
	})
}

// decodeStaffCheque accepts both payload shapes used by the cheque screens.
// The original Banking tab sends a manual tax amount and may leave the number
// blank for the server to generate; it keeps using SaveCheque so those
// overrides post unchanged. The dedicated cheque editor sends tax codes and
// dimensions, which the V1 save path stores.
func decodeStaffCheque(e *core.RequestEvent) (ledger.V1ChequeSaveInput, ledger.ChequeInput, bool, error) {
	var payload staffChequePayload
	if err := decodeStrictJSON(e, &payload); err != nil {
		return ledger.V1ChequeSaveInput{}, ledger.ChequeInput{}, false, err
	}
	input := ledger.V1ChequeSaveInput{
		Post:           payload.Post != nil && *payload.Post,
		BankAccountID:  payload.BankAccountID,
		ChequeNo:       strings.TrimSpace(payload.ChequeNo),
		ChequeDate:     strings.TrimSpace(payload.ChequeDate),
		PayeeContactID: payload.PayeeContactID,
		NewPayeeName:   payload.NewPayeeName,
		PayeeName:      strings.TrimSpace(payload.PayeeName),
		Memo:           payload.Memo,
	}
	if payload.PayeeAddress != nil {
		input.Address = ledger.V1ChequeAddress{
			Present:    true,
			Line1:      valueOfAddressPart(payload.PayeeAddress.Line1),
			Line2:      valueOfAddressPart(payload.PayeeAddress.Line2),
			City:       valueOfAddressPart(payload.PayeeAddress.City),
			Region:     valueOfAddressPart(payload.PayeeAddress.Region),
			PostalCode: valueOfAddressPart(payload.PayeeAddress.PostalCode),
			Country:    valueOfAddressPart(payload.PayeeAddress.Country),
		}
		if payload.UpdatePayeeAddress {
			input.PayeeAddressWriteBack = map[string]string{}
			for field, value := range map[string]*string{
				"line1": payload.PayeeAddress.Line1, "line2": payload.PayeeAddress.Line2,
				"city": payload.PayeeAddress.City, "region": payload.PayeeAddress.Region,
				"postal_code": payload.PayeeAddress.PostalCode, "country": payload.PayeeAddress.Country,
			} {
				if value != nil {
					input.PayeeAddressWriteBack[field] = *value
				}
			}
		}
	}
	legacy := ledger.ChequeInput{
		BankAccountID:  payload.BankAccountID,
		ChequeNo:       strings.TrimSpace(payload.ChequeNo),
		ChequeDate:     strings.TrimSpace(payload.ChequeDate),
		PayeeContactID: payload.PayeeContactID,
		NewPayeeName:   payload.NewPayeeName,
		PayeeName:      strings.TrimSpace(payload.PayeeName),
		Memo:           payload.Memo,
	}
	legacyShape := strings.TrimSpace(payload.ChequeNo) == ""
	for _, line := range payload.Lines {
		var taxOverride, secondaryOverride *ledger.Cents
		if line.TaxOverrideCents != nil {
			value := ledger.Cents(*line.TaxOverrideCents)
			taxOverride = &value
		}
		if line.SecondaryTaxOverrideCents != nil {
			value := ledger.Cents(*line.SecondaryTaxOverrideCents)
			secondaryOverride = &value
		}
		input.Lines = append(input.Lines, ledger.V1ChequeLineInput{
			AccountID:                 line.AccountID,
			ContactID:                 line.ContactID,
			NewContactName:            line.NewContactName,
			Description:               line.Description,
			AmountCents:               ledger.Cents(line.AmountCents),
			TaxCodeID:                 line.TaxCodeID,
			TaxOverrideCents:          taxOverride,
			SecondaryTaxCodeID:        line.SecondaryTaxCodeID,
			SecondaryTaxOverrideCents: secondaryOverride,
			ClassID:                   line.ClassID,
			LocationID:                line.LocationID,
			FundID:                    line.FundID,
		})
		legacyLine := ledger.BankingLineInput{
			AccountID:      line.AccountID,
			ContactID:      line.ContactID,
			NewContactName: line.NewContactName,
			Description:    line.Description,
			AmountCents:    ledger.Cents(line.AmountCents),
		}
		if line.TaxCents != nil {
			legacyLine.TaxCents = ledger.Cents(*line.TaxCents)
			legacyShape = true
		}
		legacy.Lines = append(legacy.Lines, legacyLine)
	}
	if payload.UpdatePayeeAddress && (legacyShape || payload.PayeeContactID <= 0 || len(input.PayeeAddressWriteBack) == 0) {
		return ledger.V1ChequeSaveInput{}, ledger.ChequeInput{}, false,
			e.BadRequestError("Select an existing payee and supply the address to update.", nil)
	}
	return input, legacy, legacyShape, nil
}

type staffDepositPayload struct {
	Post          *bool                     `json:"post,omitempty"`
	BankAccountID int64                     `json:"bank_account_id"`
	DepositNo     string                    `json:"deposit_no"`
	DepositDate   string                    `json:"deposit_date"`
	Memo          string                    `json:"memo"`
	Lines         []staffDepositLinePayload `json:"lines"`
}

type staffDepositLinePayload struct {
	SalesReceiptID    int64  `json:"sales_receipt_id,omitempty"`
	CustomerReceiptID int64  `json:"customer_receipt_id,omitempty"`
	AccountID         int64  `json:"account_id,omitempty"`
	ContactID         int64  `json:"contact_id,omitempty"`
	Description       string `json:"description"`
	AmountCents       *int64 `json:"amount_cents,omitempty"`
	ClassID           int64  `json:"class_id,omitempty"`
	LocationID        int64  `json:"location_id,omitempty"`
	FundID            int64  `json:"fund_id,omitempty"`
}

func decodeStaffDeposit(e *core.RequestEvent) (ledger.V1DepositSaveInput, error) {
	var payload staffDepositPayload
	if err := decodeStrictJSON(e, &payload); err != nil {
		return ledger.V1DepositSaveInput{}, err
	}
	input := ledger.V1DepositSaveInput{
		Post:          payload.Post != nil && *payload.Post,
		BankAccountID: payload.BankAccountID,
		DepositNo:     strings.TrimSpace(payload.DepositNo),
		DepositDate:   strings.TrimSpace(payload.DepositDate),
		Memo:          payload.Memo,
	}
	for _, line := range payload.Lines {
		out := ledger.V1DepositLineInput{
			CustomerReceiptID: line.CustomerReceiptID,
			SalesReceiptID:    line.SalesReceiptID,
			AccountID:         line.AccountID,
			ContactID:         line.ContactID,
			Description:       line.Description,
			ClassID:           line.ClassID,
			LocationID:        line.LocationID,
			FundID:            line.FundID,
		}
		if line.AmountCents != nil {
			out.AmountCents = ledger.Cents(*line.AmountCents)
			out.AmountSet = true
		}
		input.Lines = append(input.Lines, out)
	}
	return input, nil
}

func chequeNumberOptions(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	company := tenant.Company.Id
	bankID, err := positivePublicID(query.Get("bank_account_id"))
	if err != nil {
		return e.BadRequestError("Choose a valid bank account.", nil)
	}
	bank, err := e.App.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id} && deleted_at = '' && subtype = 'bank'",
		dbx.Params{"company": company, "id": bankID})
	if err != nil {
		return e.NotFoundError("The requested bank account wasn't found.", nil)
	}
	var except string
	if rawID := query.Get("cheque_id"); rawID != "" {
		id, err := positivePublicID(rawID)
		if err != nil {
			return e.BadRequestError("Choose a valid cheque.", nil)
		}
		cheque, err := e.App.FindFirstRecordByFilter(ledger.CollectionCheques,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": company, "id": id})
		if err != nil {
			return e.NotFoundError("The requested cheque wasn't found.", nil)
		}
		except = cheque.Id
	}
	next := ""
	if query.Get("suggest") == "1" {
		next, err = ledger.NextChequeNumber(e.App, company, bank.Id)
		if err != nil {
			return e.InternalServerError("Couldn't suggest a cheque number.", err)
		}
	}
	taken, err := ledger.ChequeNumberTaken(e.App, company, bank.Id, strings.TrimSpace(query.Get("number")), except)
	if err != nil {
		return e.InternalServerError("Couldn't check the cheque number.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"next_cheque_no": next, "duplicate": taken})
}
