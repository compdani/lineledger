package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

type budgetRecord struct {
	ID         int64        `json:"id,omitempty"`
	RecordID   string       `json:"record_id,omitempty"`
	Name       string       `json:"name"`
	FiscalYear int          `json:"fiscal_year"`
	ClassID    int64        `json:"class_id,omitempty"`
	LocationID int64        `json:"location_id,omitempty"`
	Notes      string       `json:"notes,omitempty"`
	LineCount  int          `json:"lines_count,omitempty"`
	Lines      []budgetLine `json:"lines"`
}

type budgetLine struct {
	Account int64          `json:"account"`
	Months  []ledger.Cents `json:"months"`
}

// budgetValidationError is a Laravel-style 422 with a field key.
type budgetValidationError struct {
	Field   string
	Message string
}

func (e *budgetValidationError) Error() string { return e.Message }

func registerBudgetRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, companyBase string) {
	path := companyBase + "/budgets"
	r.GET(path+"/options", budgetOptionsHandler(policy))
	r.GET(path+"/seed", budgetSeedHandler(policy))
	r.POST(path+"/{budget}/duplicate", budgetDuplicateHandler(policy))
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r.Route(method, path, budgetHandler(policy))
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		r.Route(method, path+"/{budget}", budgetHandler(policy))
	}
}

// budgetOptionsHandler answers the fiscal anchor the budget grid needs.
// Laravel's form derives the twelve labels and the create default from
// company.fiscal_year_start_month and the company's own date, never the
// browser's.
func budgetOptionsHandler(policy *access.Access) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		if kind := e.Request.URL.Query().Get("picker"); kind != "" {
			return respondFormOptions(e, tenant, "budgets", kind)
		}
		startMonth := tenant.Company.GetInt("fiscal_year_start_month")
		if startMonth < 1 || startMonth > 12 {
			startMonth = 1
		}
		today := ledger.CompanyToday(tenant.Company)
		return e.JSON(http.StatusOK, map[string]any{
			"fiscal_year_start_month": startMonth,
			"today":                   string(today),
			"default_fiscal_year":     budgetDefaultFiscalYear(string(today), startMonth),
		})
	}
}

// budgetDefaultFiscalYear is Laravel's currentFiscalYear(): the company's
// calendar year runs from fiscal_year_start_month, so a date before that month
// belongs to the prior fiscal year.
func budgetDefaultFiscalYear(today string, startMonth int) int {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	parsed, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return time.Now().UTC().Year()
	}
	year := parsed.Year()
	if int(parsed.Month()) < startMonth {
		year--
	}
	return year
}

func budgetHandler(policy *access.Access) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		method := e.Request.Method
		var input budgetRecord
		if method == http.MethodPost || method == http.MethodPut {
			if err := decodeStrictJSON(e, &input); err != nil {
				return err
			}
			if err := validateBudgetInput(&input); err != nil {
				return budgetAPIError(e, err)
			}
		}
		status := http.StatusOK
		var result any
		err = e.App.RunInTransaction(func(tx core.App) error {
			tenant, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			})
			if err != nil {
				return err
			}
			id := e.Request.PathValue("budget")
			bind := dbx.Params{"company": tenant.Company.Id}
			filter := "company = {:company} && deleted_at = ''"
			if id == "" && method == http.MethodGet {
				records, err := tx.FindRecordsByFilter("budgets", filter, "-fiscal_year,name,public_id", 0, 0, bind)
				if err != nil {
					return err
				}
				items := make([]budgetRecord, 0, len(records))
				for _, record := range records {
					item := projectBudget(tx, record, nil)
					item.LineCount = budgetLineCount(tx, record.Id)
					items = append(items, item)
				}
				result = map[string]any{"items": items}
				return nil
			}
			var record *core.Record
			if method == http.MethodPost {
				if len(input.Lines) == 0 {
					return &budgetValidationError{Field: "lines", Message: "Add at least one account."}
				}
				col, err := tx.FindCachedCollectionByNameOrId("budgets")
				if err != nil {
					return err
				}
				publicID, err := ledger.NextSequence(tx, "public:budgets")
				if err != nil {
					return err
				}
				record = core.NewRecord(col)
				record.Set("company", tenant.Company.Id)
				record.Set("public_id", publicID)
				status = http.StatusCreated
			} else {
				publicID, err := positivePublicID(id)
				if err != nil {
					return ledger.ErrDocumentNotFound
				}
				bind["id"] = publicID
				record, err = tx.FindFirstRecordByFilter("budgets", filter+" && public_id = {:id}", bind)
				if errors.Is(err, sql.ErrNoRows) {
					return ledger.ErrDocumentNotFound
				}
				if err != nil {
					return err
				}
				if method == http.MethodPut || method == http.MethodDelete {
					finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceBudgets, record.Id)
					if err != nil {
						return err
					}
					if method == http.MethodDelete {
						// End the lease before the soft delete: the lease helper
						// refuses a record that is already deleted.
						if finish != nil {
							if err := finish(tx); err != nil {
								return err
							}
						}
						status = http.StatusNoContent
						record.Set("deleted_at", time.Now().UTC())
						return tx.Save(record)
					}
					if err := replaceBudget(tx, tenant.Company.Id, record, input); err != nil {
						return err
					}
					if finish != nil {
						if err := finish(tx); err != nil {
							return err
						}
					}
					lines, err := getBudgetLines(tx, tenant.Company.Id, record.Id)
					if err != nil {
						return err
					}
					result = projectBudget(tx, record, lines)
					return nil
				}
				if method == http.MethodGet {
					lines, err := getBudgetLines(tx, tenant.Company.Id, record.Id)
					if err != nil {
						return err
					}
					result = projectBudget(tx, record, lines)
					return nil
				}
			}
			if method == http.MethodPost {
				if err := replaceBudget(tx, tenant.Company.Id, record, input); err != nil {
					return err
				}
				lines, err := getBudgetLines(tx, tenant.Company.Id, record.Id)
				if err != nil {
					return err
				}
				result = projectBudget(tx, record, lines)
			}
			return nil
		})
		if err != nil {
			return budgetAPIError(e, err)
		}
		if status == http.StatusNoContent {
			return e.NoContent(status)
		}
		return e.JSON(status, result)
	}
}

func budgetSeedHandler(policy *access.Access) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		year, err := strconv.Atoi(strings.TrimSpace(query.Get("fiscal_year")))
		if err != nil || year < 2000 || year > 2100 {
			return e.JSON(http.StatusUnprocessableEntity, map[string]any{
				"message": "The given data was invalid.",
				"errors":  map[string][]string{"fiscal_year": {"The fiscal year must be between 2000 and 2100."}},
			})
		}
		var classID, locationID int64
		if raw := strings.TrimSpace(query.Get("class")); raw != "" {
			classID, err = positivePublicID(raw)
			if err != nil {
				return e.JSON(http.StatusUnprocessableEntity, map[string]any{
					"message": "The given data was invalid.",
					"errors":  map[string][]string{"class_id": {"The selected class is invalid."}},
				})
			}
		}
		if raw := strings.TrimSpace(query.Get("location")); raw != "" {
			locationID, err = positivePublicID(raw)
			if err != nil {
				return e.JSON(http.StatusUnprocessableEntity, map[string]any{
					"message": "The given data was invalid.",
					"errors":  map[string][]string{"location_id": {"The selected location is invalid."}},
				})
			}
		}
		var lines []reporting.BudgetSeedLine
		err = e.App.RunInTransaction(func(tx core.App) error {
			tenant, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			})
			if err != nil {
				return err
			}
			if classID != 0 {
				if _, err := budgetScopeRecord(tx, "classifications", tenant.Company.Id, classID); err != nil {
					return &budgetValidationError{Field: "class_id", Message: "The selected class is invalid."}
				}
			}
			if locationID != 0 {
				if _, err := budgetScopeRecord(tx, "locations", tenant.Company.Id, locationID); err != nil {
					return &budgetValidationError{Field: "location_id", Message: "The selected location is invalid."}
				}
			}
			lines, err = reporting.BudgetSeed(e.Request.Context(), tx, tenant, year, classID, locationID)
			return err
		})
		if err != nil {
			return budgetAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": lines})
	}
}

func budgetDuplicateHandler(policy *access.Access) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var result budgetRecord
		err = e.App.RunInTransaction(func(tx core.App) error {
			tenant, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			})
			if err != nil {
				return err
			}
			publicID, err := positivePublicID(e.Request.PathValue("budget"))
			if err != nil {
				return ledger.ErrDocumentNotFound
			}
			source, err := tx.FindFirstRecordByFilter("budgets",
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": publicID})
			if errors.Is(err, sql.ErrNoRows) {
				return ledger.ErrDocumentNotFound
			}
			if err != nil {
				return err
			}
			col, err := tx.FindCachedCollectionByNameOrId("budgets")
			if err != nil {
				return err
			}
			nextID, err := ledger.NextSequence(tx, "public:budgets")
			if err != nil {
				return err
			}
			record := core.NewRecord(col)
			record.Set("company", tenant.Company.Id)
			record.Set("public_id", nextID)
			record.Set("name", source.GetString("name")+" (copy)")
			record.Set("fiscal_year", source.GetInt("fiscal_year"))
			record.Set("notes", source.GetString("notes"))
			record.Set("class", source.GetString("class"))
			record.Set("location", source.GetString("location"))
			if err := tx.Save(record); err != nil {
				return err
			}
			lines, err := tx.FindRecordsByFilter("budget_lines", "budget = {:budget}", "line_order,id", 0, 0,
				dbx.Params{"budget": source.Id})
			if err != nil {
				return err
			}
			lineCol, err := tx.FindCachedCollectionByNameOrId("budget_lines")
			if err != nil {
				return err
			}
			for _, line := range lines {
				copy := core.NewRecord(lineCol)
				copy.Set("budget", record.Id)
				copy.Set("account", line.GetString("account"))
				copy.Set("line_order", line.GetInt("line_order"))
				for month := 1; month <= 12; month++ {
					name := fmt.Sprintf("month_%d_cents", month)
					copy.Set(name, line.GetInt64(name))
				}
				if err := tx.Save(copy); err != nil {
					return err
				}
			}
			projected, err := getBudgetLines(tx, tenant.Company.Id, record.Id)
			if err != nil {
				return err
			}
			result = projectBudget(tx, record, projected)
			return nil
		})
		if err != nil {
			return budgetAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	}
}

func validateBudgetInput(input *budgetRecord) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.ID != 0 {
		return &budgetValidationError{Field: "id", Message: "A new budget must not submit an id."}
	}
	if input.Name == "" || utf8RuneCount(input.Name) > 255 {
		return &budgetValidationError{Field: "name", Message: "Enter a budget name of 255 characters or fewer."}
	}
	if input.FiscalYear < 2000 || input.FiscalYear > 2100 {
		return &budgetValidationError{Field: "fiscal_year", Message: "The fiscal year must be between 2000 and 2100."}
	}
	if len(input.Lines) > 2000 {
		return &budgetValidationError{Field: "lines", Message: "A budget can have at most 2000 accounts."}
	}
	seen := make(map[int64]bool, len(input.Lines))
	for i, line := range input.Lines {
		if line.Account < 1 {
			return &budgetValidationError{Field: "rows", Message: fmt.Sprintf("Row %d needs an account.", i+1)}
		}
		if seen[line.Account] {
			return &budgetValidationError{Field: "rows", Message: "Each account can only appear once."}
		}
		seen[line.Account] = true
		if len(line.Months) != 12 {
			return &budgetValidationError{Field: "rows", Message: fmt.Sprintf("Row %d needs twelve monthly amounts.", i+1)}
		}
		for _, amount := range line.Months {
			if _, err := ledger.NewCents(int64(amount)); err != nil {
				return &budgetValidationError{Field: "rows", Message: "Enter a valid monthly amount."}
			}
		}
	}
	return nil
}

func projectBudget(app core.App, record *core.Record, lines []budgetLine) budgetRecord {
	out := budgetRecord{
		ID:         record.GetInt64("public_id"),
		RecordID:   record.Id,
		Name:       record.GetString("name"),
		FiscalYear: record.GetInt("fiscal_year"),
		Notes:      record.GetString("notes"),
		Lines:      lines,
	}
	if out.Lines == nil {
		out.Lines = []budgetLine{}
	}
	if id := record.GetString("class"); id != "" {
		if scope, err := app.FindRecordById("classifications", id); err == nil {
			out.ClassID = scope.GetInt64("public_id")
		}
	}
	if id := record.GetString("location"); id != "" {
		if scope, err := app.FindRecordById("locations", id); err == nil {
			out.LocationID = scope.GetInt64("public_id")
		}
	}
	return out
}

func budgetLineCount(app core.App, budget string) int {
	count, err := app.CountRecords("budget_lines", dbx.NewExp("`budget` = {:budget}", dbx.Params{"budget": budget}))
	if err != nil {
		return 0
	}
	return int(count)
}

func getBudgetLines(app core.App, company, budget string) ([]budgetLine, error) {
	rows, err := app.FindRecordsByFilter("budget_lines", "budget = {:budget} && account.company = {:company}",
		"line_order,id", 0, 0, dbx.Params{"budget": budget, "company": company})
	if err != nil {
		return nil, err
	}
	lines := make([]budgetLine, 0, len(rows))
	for _, row := range rows {
		account, err := app.FindRecordById("accounts", row.GetString("account"))
		if err != nil {
			return nil, err
		}
		months := make([]ledger.Cents, 12)
		for i := range months {
			months[i] = ledger.Cents(row.GetInt64(fmt.Sprintf("month_%d_cents", i+1)))
		}
		lines = append(lines, budgetLine{Account: account.GetInt64("public_id"), Months: months})
	}
	return lines, nil
}

func budgetScopeRecord(app core.App, collection, company string, publicID int64) (string, error) {
	record, err := app.FindFirstRecordByFilter(collection, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ledger.ErrInvalidDocument
	}
	if err != nil {
		return "", err
	}
	return record.Id, nil
}

func replaceBudget(app core.App, company string, record *core.Record, input budgetRecord) error {
	classID := ""
	if input.ClassID != 0 {
		scopeID, err := budgetScopeRecord(app, "classifications", company, input.ClassID)
		if err != nil {
			return &budgetValidationError{Field: "class_id", Message: "The selected class is invalid."}
		}
		classID = scopeID
	}
	locationID := ""
	if input.LocationID != 0 {
		scopeID, err := budgetScopeRecord(app, "locations", company, input.LocationID)
		if err != nil {
			return &budgetValidationError{Field: "location_id", Message: "The selected location is invalid."}
		}
		locationID = scopeID
	}
	record.Set("name", input.Name)
	record.Set("fiscal_year", input.FiscalYear)
	record.Set("notes", input.Notes)
	record.Set("class", classID)
	record.Set("location", locationID)
	if err := app.Save(record); err != nil {
		return err
	}
	old, err := app.FindRecordsByFilter("budget_lines", "budget = {:budget}", "", 0, 0, dbx.Params{"budget": record.Id})
	if err != nil {
		return err
	}
	for _, line := range old {
		if err := app.Delete(line); err != nil {
			return err
		}
	}
	col, err := app.FindCachedCollectionByNameOrId("budget_lines")
	if err != nil {
		return err
	}
	order := 0
	for _, line := range input.Lines {
		var months [12]ledger.Cents
		total := ledger.Cents(0)
		for month, amount := range line.Months {
			value, err := ledger.NewCents(int64(amount))
			if err != nil {
				return &budgetValidationError{Field: "rows", Message: "Enter a valid monthly amount."}
			}
			months[month] = value
			total, err = total.Add(value)
			if err != nil {
				return err
			}
		}
		// Laravel's SaveBudget skips an all-zero row so the grid may keep blank
		// rows without persisting noise.
		if total == 0 {
			continue
		}
		account, err := app.FindFirstRecordByFilter("accounts",
			"company = {:company} && public_id = {:account} && deleted_at = ''",
			dbx.Params{"company": company, "account": line.Account})
		if errors.Is(err, sql.ErrNoRows) {
			return &budgetValidationError{Field: "rows", Message: "The selected account is invalid."}
		}
		if err != nil {
			return err
		}
		row := core.NewRecord(col)
		row.Set("budget", record.Id)
		row.Set("account", account.Id)
		row.Set("line_order", order)
		for month, amount := range months {
			row.Set(fmt.Sprintf("month_%d_cents", month+1), amount)
		}
		if err := app.Save(row); err != nil {
			return err
		}
		order++
	}
	return nil
}

func budgetAPIError(e *core.RequestEvent, err error) error {
	var validation *budgetValidationError
	switch {
	case errors.As(err, &validation):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{validation.Field: {validation.Message}},
		})
	case errors.Is(err, ledger.ErrInvalidDocument):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{"budget": {err.Error()}},
		})
	default:
		return staffActionLeaseError(e, err)
	}
}
