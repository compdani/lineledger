package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const accountsPath = APIPrefix + "/companies/{slug}/accounts"

// RegisterAccountRoutes exposes the company chart to authorized staff.
func RegisterAccountRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(accountsPath, func(e *core.RequestEvent) error {
		return listAccounts(e, policy)
	})
	r.POST(accountsPath, func(e *core.RequestEvent) error {
		return saveAccount(e, policy, service, true)
	})
	r.PUT(accountsPath+"/{id}", func(e *core.RequestEvent) error {
		return saveAccount(e, policy, service, false)
	})
	r.POST(accountsPath+"/{id}/actions/merge", func(e *core.RequestEvent) error {
		return mergeAccount(e, policy, service)
	})
}

func mergeAccount(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	loserID, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested account wasn't found.", nil)
	}
	var body struct {
		TargetID int64 `json:"target_id"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || body.TargetID <= 0 {
		return e.BadRequestError("Choose the account to merge into.", nil)
	}
	result, err := service.MergeAccounts(e.Request.Context(), tenant.Principal, tenant.Company.Id, loserID, body.TargetID)
	switch {
	case err == nil:
		return e.JSON(http.StatusOK, result)
	case errors.Is(err, ledger.ErrInvalidAccount):
		return e.BadRequestError(accountMergeMessage(err), nil)
	case errors.Is(err, ledger.ErrAccountNotFound):
		return e.NotFoundError("The requested account wasn't found.", nil)
	case errors.Is(err, ledger.ErrAccountConflict):
		return e.Error(http.StatusConflict, accountMergeMessage(err), nil)
	default:
		return access.ToAPIError(e, err)
	}
}

// accountMergeMessage drops the sentinel prefix so the client shows the
// concrete Laravel rule that refused the merge.
func accountMergeMessage(err error) string {
	message := err.Error()
	for _, prefix := range []string{"invalid account: ", "account conflict: "} {
		if trimmed, ok := strings.CutPrefix(message, prefix); ok {
			return trimmed
		}
	}
	return message
}

func saveAccount(e *core.RequestEvent, policy *access.Access, service *ledger.Service, create bool) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	// The staff chart form may set or clear the optional default tax code. The
	// shared ledger input keeps these fields out of JSON so v1 can report an
	// omitted value separately; unwrap the pointer here.
	var body struct {
		ledger.AccountInput
		DefaultTaxCodeID *int64 `json:"default_tax_code_id"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || body.ID != 0 {
		return e.BadRequestError("Submit one valid account without a body ID.", nil)
	}
	input := body.AccountInput
	if body.DefaultTaxCodeID != nil {
		if *body.DefaultTaxCodeID < 0 {
			return e.BadRequestError("The selected default tax code is invalid.", nil)
		}
		input.DefaultTaxCodeSet = true
		input.DefaultTaxCodeID = *body.DefaultTaxCodeID
	}
	status := http.StatusCreated
	if !create {
		input.ID, err = positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested account wasn't found.", nil)
		}
		status = http.StatusOK
	}
	result, err := service.SaveAccount(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	switch {
	case err == nil:
		return e.JSON(status, struct {
			ledger.AccountResult
			RecordID         string `json:"record_id"`
			DefaultTaxCodeID int64  `json:"default_tax_code_id"`
		}{result, accountRecordID(e.App, tenant.Company.Id, result.ID), accountDefaultTaxPublicID(e.App, tenant.Company.Id, result.ID)})
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The opening balance date is in a closed period.", nil)
	case errors.Is(err, ledger.ErrInvalidAccount):
		return e.BadRequestError(accountMergeMessage(err), nil)
	case errors.Is(err, ledger.ErrAccountNotFound):
		return e.NotFoundError("The requested account wasn't found.", nil)
	case errors.Is(err, ledger.ErrAccountConflict):
		return e.Error(http.StatusConflict, "The account changed or the code is already in use.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

type accountSummary struct {
	ID             int64        `db:"id" json:"id"`
	RecordID       string       `db:"record_id" json:"record_id"`
	ParentID       int64        `db:"parent_id" json:"parent_id"`
	Code           string       `db:"code" json:"code"`
	Name           string       `db:"name" json:"name"`
	Type           string       `db:"type" json:"type"`
	Subtype        string       `db:"subtype" json:"subtype"`
	Normal         string       `db:"normal_balance" json:"normal_balance"`
	Description    string       `db:"description" json:"description"`
	Active         bool         `db:"active" json:"active"`
	System         bool         `db:"system" json:"system"`
	Balance        ledger.Cents `db:"balance_cents" json:"balance_cents"`
	Currency       string       `db:"currency_code" json:"currency_code,omitempty"`
	DefaultTax     int64        `db:"default_tax_code_id" json:"default_tax_code_id"`
	Activity       string       `db:"cash_flow_activity" json:"cash_flow_activity,omitempty"`
	UseInTransfers bool         `db:"use_in_transfers" json:"use_in_transfers"`
	UseForExpenses bool         `db:"use_for_expenses" json:"use_for_expenses"`
	HasActivity    bool         `db:"has_activity" json:"has_activity"`
	Updated        string       `db:"updated" json:"updated"`
}

// listAccounts returns the whole chart in Laravel's chart order: by code, so
// the grouped tree the page renders lines up with the query. The page searches
// code or name and hides inactive accounts unless show inactive is on; it does
// not paginate. next_after stays in the envelope as null so older pickers that
// loop until it is null still stop after one complete answer.
func listAccounts(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	where := "account.company = {:company} AND account.deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if search := strings.TrimSpace(query.Get("q")); search != "" {
		where += " AND (account.code LIKE {:search} OR account.name LIKE {:search})"
		params["search"] = "%" + search + "%"
	}
	if query.Get("inactive") != "1" {
		where += " AND account.is_active = 1"
	}
	items := make([]accountSummary, 0)
	err = e.App.DB().NewQuery(`
		SELECT account.public_id AS id, account.id AS record_id,
		       COALESCE(parent.public_id, 0) AS parent_id,
		       account.code, account.name, account.type, account.subtype, account.normal_balance,
		       account.description, account.is_active AS active, account.is_system AS system,
		       account.balance_cents, account.currency_code, account.use_in_transfers, account.use_for_expenses,
		       EXISTS (SELECT 1 FROM journal_lines l WHERE l.account = account.id AND l.company = account.company) AS has_activity,
		       COALESCE(NULLIF(account.cash_flow_activity, ''), '') AS cash_flow_activity,
		       COALESCE(tax.public_id, 0) AS default_tax_code_id, account.updated
		FROM accounts AS account
		LEFT JOIN accounts AS parent
		  ON parent.id = account.parent AND parent.company = account.company
		 AND parent.deleted_at = ''
		LEFT JOIN tax_codes AS tax
		  ON tax.id = account.default_tax_code AND tax.company = account.company
		WHERE ` + where + `
		ORDER BY account.code COLLATE NOCASE ASC, account.public_id ASC
	`).Bind(params).WithContext(e.Request.Context()).All(&items)
	if err != nil {
		return e.InternalServerError("Couldn't load the chart of accounts.", err)
	}
	currencies := make([]string, 0)
	multicurrency := tenant.Company.GetBool("multicurrency_enabled")
	if multicurrency {
		err := e.App.DB().NewQuery(`
			SELECT upper(currency_code) FROM company_currencies
			WHERE company = {:company} AND is_active = true AND is_home = false
			ORDER BY currency_code
		`).Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(e.Request.Context()).Column(&currencies)
		if err != nil {
			return e.InternalServerError("Couldn't load enabled currencies.", err)
		}
	}
	return e.JSON(http.StatusOK, map[string]any{
		"items": items, "next_after": nil, "multicurrency_enabled": multicurrency,
		"currency_options": currencies, "home_currency_code": tenant.Company.GetString("currency_code"),
		"today": string(ledger.CompanyToday(tenant.Company)),
	})
}

// accountRecordID returns the native PocketBase id for an account public id.
// The staff chart uses it to acquire the shared edit lease.
func accountRecordID(app core.App, companyID string, publicID int64) string {
	rec, err := app.FindFirstRecordByFilter("accounts",
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID})
	if err != nil {
		return ""
	}
	return rec.Id
}

// accountDefaultTaxPublicID projects the optional default tax-code relation for
// the staff chart form. Unknown or deleted codes project as zero.
func accountDefaultTaxPublicID(app core.App, companyID string, publicID int64) int64 {
	rec, err := app.FindFirstRecordByFilter("accounts",
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID})
	if err != nil {
		return 0
	}
	taxRecordID := rec.GetString("default_tax_code")
	if taxRecordID == "" {
		return 0
	}
	tax, err := app.FindRecordById("tax_codes", taxRecordID)
	if err != nil || tax.GetString("company") != companyID {
		return 0
	}
	return int64(tax.GetFloat("public_id"))
}
