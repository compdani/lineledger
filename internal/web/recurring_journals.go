package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
)

const recurringJournalCollection = "recurring_journal_entries"

type recurringJournalContent struct {
	Memo  string                      `json:"memo"`
	Lines []ledger.V1JournalLineInput `json:"lines"`
}

type recurringScheduleInput struct {
	Name            string `json:"name"`
	Frequency       string `json:"frequency"`
	DayAnchor       string `json:"day_anchor"`
	DayOfMonth      int    `json:"day_of_month"`
	StartDate       string `json:"start_date"`
	EndType         string `json:"end_type"`
	EndDate         string `json:"end_date"`
	MaxOccurrences  int64  `json:"max_occurrences"`
	IsActive        *bool  `json:"is_active"`
	ExpectedUpdated string `json:"expected_updated"`
}

type recurringJournalInput struct {
	recurringJournalContent
	recurringScheduleInput
	JournalTemplateID int64 `json:"journal_entry_template_id"`
}

type recurringJournalView struct {
	recurringJournalInput
	ID          string `json:"id"`
	RecordID    string `json:"record_id"`
	NextRunDate string `json:"next_run_date"`
	Generated   int64  `json:"occurrences_generated"`
	LastRun     string `json:"last_generated_at"`
	PauseReason string `json:"paused_reason"`
	Updated     string `json:"updated"`
}

func RegisterRecurringJournalRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	const path = APIPrefix + "/companies/{slug}/recurring-journal-entries"
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, err := authorizeAccountingRoute(e, policy)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		page := parseListPage(query)
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		total, err := countRecordsByFilter(e.App, recurringJournalCollection, filter, params)
		if err != nil {
			return e.InternalServerError("Couldn't count recurring journals.", err)
		}
		rows, err := e.App.FindRecordsByFilter(recurringJournalCollection, filter, "-is_active,next_run_date,id", page.Limit, page.Offset, params)
		if err != nil {
			return e.InternalServerError("Couldn't load recurring journals.", err)
		}
		items := make([]recurringJournalView, 0, len(rows))
		for _, row := range rows {
			item, err := recurringJournalProjection(row)
			if err != nil {
				return e.InternalServerError("Couldn't read recurring journal lines.", err)
			}
			items = append(items, item)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
	})
	r.GET(path+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeAccountingRoute(e, policy)
		if err != nil {
			return err
		}
		row, err := findRecurringJournal(e.App, tenant.Company.Id, e.Request.PathValue("id"))
		if err != nil {
			return recurringJournalAPIError(e, err)
		}
		item, err := recurringJournalProjection(row)
		if err != nil {
			return e.InternalServerError("Couldn't read recurring journal lines.", err)
		}
		return e.JSON(http.StatusOK, item)
	})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		pattern := path
		if method != http.MethodPost {
			pattern += "/{id}"
		}
		r.Route(method, pattern, func(e *core.RequestEvent) error {
			return writeRecurringJournal(e, policy, method)
		})
	}
	r.GET(path+"/{id}/generated", func(e *core.RequestEvent) error {
		return listRecurringJournalGenerated(e, policy)
	})
	r.POST(path+"/{id}/generate", func(e *core.RequestEvent) error {
		return generateRecurringJournalNow(e, policy)
	})
	r.POST(path+"/{id}/pause", func(e *core.RequestEvent) error {
		return setRecurringJournalActive(e, policy, false)
	})
	r.POST(path+"/{id}/resume", func(e *core.RequestEvent) error {
		return setRecurringJournalActive(e, policy, true)
	})
}

func findRecurringJournal(app core.App, company, id string) (*core.Record, error) {
	return app.FindFirstRecordByFilter(recurringJournalCollection, "company = {:company} && id = {:id}",
		dbx.Params{"company": company, "id": id})
}

func recurringJournalProjection(row *core.Record) (recurringJournalView, error) {
	item := recurringJournalView{
		recurringJournalInput: recurringJournalInput{recurringScheduleInput: recurringScheduleProjection(row)},
		ID:                    row.Id, RecordID: row.Id, NextRunDate: row.GetString("next_run_date"), Generated: row.GetInt64("occurrences_generated"),
		LastRun: row.GetString("last_generated_at"), PauseReason: row.GetString("paused_reason"), Updated: row.GetString("updated"),
	}
	err := json.Unmarshal([]byte(row.GetString("template")), &item.recurringJournalContent)
	return item, err
}

var errRecurringJournalChanged = errors.New("this recurring journal changed; reload it before saving")

type recurringJournalValidation string

func (err recurringJournalValidation) Error() string { return string(err) }

func recurringJournalAPIError(e *core.RequestEvent, err error) error {
	var invalid recurringJournalValidation
	var locked *editlock.Locked
	var lost *editlock.Lost
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, maintenance.ErrRecurringNotFound):
		return e.NotFoundError("The requested recurring journal wasn't found.", nil)
	case errors.Is(err, maintenance.ErrRecurringPaused), errors.Is(err, maintenance.ErrRecurringOccurrenceExists):
		return e.Error(http.StatusUnprocessableEntity, err.Error(), nil)
	case errors.Is(err, errRecurringJournalChanged):
		return e.Error(http.StatusConflict, err.Error(), nil)
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.As(err, &invalid):
		return e.Error(http.StatusUnprocessableEntity, invalid.Error(), nil)
	default:
		return access.ToAPIError(e, err)
	}
}

func writeRecurringJournal(e *core.RequestEvent, policy *access.Access, method string) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	var input recurringJournalInput
	if method != http.MethodDelete {
		dec := json.NewDecoder(http.MaxBytesReader(e.Response, e.Request.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&input); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			return e.BadRequestError("Submit one valid recurring journal.", nil)
		}
	}
	var item recurringJournalView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeSection(tx, tenant.Principal, e.Request.PathValue("slug"), "accounting"); err != nil {
			return err
		}
		var row *core.Record
		var finish func(core.App) error
		if method == http.MethodPost {
			col, err := tx.FindCollectionByNameOrId(recurringJournalCollection)
			if err != nil {
				return err
			}
			row = core.NewRecord(col)
			row.Set("company", tenant.Company.Id)
			row.Set("is_active", true)
		} else {
			var err error
			row, err = findRecurringJournal(tx, tenant.Company.Id, e.Request.PathValue("id"))
			if err != nil {
				return err
			}
			finish, err = beginStaffActionLease(e, tx, tenant, editlock.ResourceRecurringJournals, row.Id)
			if err != nil {
				return err
			}
			if method == http.MethodDelete {
				if finish != nil {
					if err := finish(tx); err != nil {
						return err
					}
				}
				return tx.Delete(row)
			}
			if input.ExpectedUpdated != "" && input.ExpectedUpdated != row.GetString("updated") {
				return errRecurringJournalChanged
			}
		}
		if err := applyRecurringJournalInput(tx, tenant.Company.Id, row, &input); err != nil {
			return err
		}
		if err := tx.Save(row); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		var err error
		item, err = recurringJournalProjection(row)
		return err
	})
	if err != nil {
		return recurringJournalAPIError(e, err)
	}
	switch method {
	case http.MethodDelete:
		return e.NoContent(http.StatusNoContent)
	case http.MethodPost:
		return e.JSON(http.StatusCreated, item)
	default:
		return e.JSON(http.StatusOK, item)
	}
}

type recurringGeneratedJournal struct {
	ID        int64  `json:"id"`
	EntryNo   string `json:"entry_no"`
	EntryDate string `json:"entry_date"`
	Status    string `json:"status"`
}

func recurringJournalRecord(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant) (*core.Record, func(core.App) error, error) {
	row, err := findRecurringJournal(tx, tenant.Company.Id, e.Request.PathValue("id"))
	if err != nil {
		return nil, nil, err
	}
	finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceRecurringJournals, row.Id)
	if err != nil {
		return nil, nil, err
	}
	return row, finish, nil
}

func listRecurringJournalGenerated(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	row, err := findRecurringJournal(e.App, tenant.Company.Id, e.Request.PathValue("id"))
	if err != nil {
		return recurringJournalAPIError(e, err)
	}
	records, err := e.App.FindRecordsByFilter("journal_entries",
		"company = {:company} && recurring_journal_entry = {:schedule}", "-entry_date,-public_id", 50, 0,
		dbx.Params{"company": tenant.Company.Id, "schedule": row.Id})
	if err != nil {
		return e.InternalServerError("Couldn't load generated journal entries.", err)
	}
	items := make([]recurringGeneratedJournal, 0, len(records))
	for _, record := range records {
		status := "draft"
		switch {
		case record.GetString("voided_at") != "":
			status = "voided"
		case record.GetBool("is_posted"):
			status = "posted"
		}
		items = append(items, recurringGeneratedJournal{
			ID: int64(record.GetFloat("public_id")), EntryNo: record.GetString("entry_no"),
			EntryDate: record.GetString("entry_date"), Status: status,
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func generateRecurringJournalNow(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	var generated maintenance.GeneratedRecurring
	var item recurringJournalView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeSection(tx, tenant.Principal, e.Request.PathValue("slug"), auth.SectionAccounting); err != nil {
			return err
		}
		row, finish, err := recurringJournalRecord(e, tx, tenant)
		if err != nil {
			return err
		}
		generated, err = maintenance.GenerateRecurringOne(e.Request.Context(), tx, tenant.Principal,
			recurringJournalCollection, row.Id, time.Now())
		if err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		fresh, err := findRecurringJournal(tx, tenant.Company.Id, row.Id)
		if err != nil {
			return err
		}
		item, err = recurringJournalProjection(fresh)
		return err
	})
	if err != nil {
		return recurringJournalAPIError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"generated": generated, "schedule": item})
}

func setRecurringJournalActive(e *core.RequestEvent, policy *access.Access, active bool) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	var item recurringJournalView
	err = e.App.RunInTransaction(func(tx core.App) error {
		if _, err := policy.AuthorizeSection(tx, tenant.Principal, e.Request.PathValue("slug"), auth.SectionAccounting); err != nil {
			return err
		}
		row, finish, err := recurringJournalRecord(e, tx, tenant)
		if err != nil {
			return err
		}
		if active && row.GetString("next_run_date") == "" {
			return recurringJournalValidation("This schedule has ended. Create a new schedule to run it again.")
		}
		row.Set("is_active", active)
		if active {
			row.Set("paused_reason", "")
		}
		if err := tx.Save(row); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		item, err = recurringJournalProjection(row)
		return err
	})
	if err != nil {
		return recurringJournalAPIError(e, err)
	}
	return e.JSON(http.StatusOK, item)
}

func applyRecurringJournalInput(tx core.App, company string, row *core.Record, input *recurringJournalInput) error {
	if err := resolveRecurringJournalLines(tx, company, input); err != nil {
		return err
	}
	row.Set("template", input.recurringJournalContent)
	return applyRecurringSchedule(row, &input.recurringScheduleInput)
}

func recurringScheduleProjection(row *core.Record) recurringScheduleInput {
	active := row.GetBool("is_active")
	return recurringScheduleInput{
		Name: row.GetString("name"), Frequency: row.GetString("frequency"),
		DayAnchor: row.GetString("day_anchor"), DayOfMonth: row.GetInt("day_of_month"),
		StartDate: row.GetString("start_date"), EndType: row.GetString("end_type"), EndDate: row.GetString("end_date"),
		MaxOccurrences: row.GetInt64("max_occurrences"), IsActive: &active,
	}
}

func applyRecurringSchedule(row *core.Record, input *recurringScheduleInput) error {
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > 255 {
		return recurringJournalValidation("Enter a schedule name of up to 255 characters.")
	}
	switch input.Frequency {
	case "weekly", "monthly", "quarterly", "semi_annual", "annual":
	default:
		return recurringJournalValidation("Select a valid frequency.")
	}
	if input.DayAnchor == "" || input.Frequency == "weekly" {
		input.DayAnchor = "day_of_month"
	}
	switch input.DayAnchor {
	case "day_of_month", "last_day", "last_business_day":
	default:
		return recurringJournalValidation("Select a valid day anchor.")
	}
	if input.Frequency == "weekly" || input.DayAnchor != "day_of_month" {
		input.DayOfMonth = 0
	}
	if input.DayOfMonth < 0 || input.DayOfMonth > 31 {
		return recurringJournalValidation("Enter a day of the month between 1 and 31.")
	}
	start, err := time.Parse(time.DateOnly, input.StartDate)
	if err != nil {
		return recurringJournalValidation("Enter a valid start date.")
	}
	switch input.EndType {
	case "never":
		input.EndDate, input.MaxOccurrences = "", 0
	case "on_date":
		end, err := time.Parse(time.DateOnly, input.EndDate)
		if err != nil || end.Before(start) {
			return recurringJournalValidation("Enter an end date on or after the start date.")
		}
		input.MaxOccurrences = 0
	case "after_occurrences":
		if input.MaxOccurrences <= 0 || input.MaxOccurrences > ledger.MaxSafeCents {
			return recurringJournalValidation("Enter a valid positive occurrence limit.")
		}
		input.EndDate = ""
	default:
		return recurringJournalValidation("Select a valid end rule.")
	}
	row.Set("name", name)
	row.Set("frequency", input.Frequency)
	row.Set("day_anchor", input.DayAnchor)
	row.Set("day_of_month", input.DayOfMonth)
	row.Set("start_date", input.StartDate)
	row.Set("end_type", input.EndType)
	row.Set("end_date", input.EndDate)
	row.Set("max_occurrences", input.MaxOccurrences)
	if input.IsActive != nil {
		row.Set("is_active", *input.IsActive)
		if *input.IsActive {
			row.Set("paused_reason", "")
		}
	}
	if row.GetInt64("occurrences_generated") == 0 {
		first, err := maintenance.FirstRecurringDate(row)
		if err != nil {
			return err
		}
		row.Set("next_run_date", first.Format(time.DateOnly))
	}
	if row.GetBool("is_active") && row.GetString("next_run_date") == "" {
		return recurringJournalValidation("This schedule has ended. Create a new schedule to run it again.")
	}
	return nil
}

func resolveRecurringJournalLines(tx core.App, company string, input *recurringJournalInput) error {
	if input.JournalTemplateID != 0 {
		if len(input.Lines) != 0 {
			return recurringJournalValidation("Choose a journal template or submit journal lines.")
		}
		template, err := findJournalTemplate(tx, company, input.JournalTemplateID)
		if errors.Is(err, ledger.ErrJournalNotFound) || err == nil && !template.GetBool("is_active") {
			return recurringJournalValidation("Select an active journal entry template.")
		}
		if err != nil {
			return err
		}
		detail, err := projectJournalTemplate(tx, template)
		if err != nil {
			return err
		}
		for _, line := range detail.Lines {
			input.Lines = append(input.Lines, ledger.V1JournalLineInput{
				AccountID: line.AccountID, DebitCents: line.DebitCents, CreditCents: line.CreditCents, Memo: line.Memo,
				ClassID: line.ClassID, LocationID: line.LocationID, FundID: line.FundID,
			})
		}
		if strings.TrimSpace(input.Memo) == "" {
			input.Memo = detail.Name
		}
	}
	if len(input.Memo) > 65535 || strings.ContainsRune(input.Memo, 0) {
		return recurringJournalValidation("Enter a valid journal memo.")
	}
	lines := input.Lines[:0]
	for _, line := range input.Lines {
		if line.CurrencyCode != "" || line.FXRate != "" || line.ForeignDebitCents != 0 || line.ForeignCreditCents != 0 || line.TaxCodeID != 0 {
			return recurringJournalValidation("Enter home-currency amounts. The schedule resolves exchange rates on each occurrence.")
		}
		if line.DebitCents == 0 && line.CreditCents == 0 {
			continue
		}
		if line.DebitCents < 0 || line.CreditCents < 0 || int64(line.DebitCents) > ledger.MaxSafeCents ||
			int64(line.CreditCents) > ledger.MaxSafeCents || line.DebitCents > 0 && line.CreditCents > 0 ||
			len(line.Memo) > 65535 || strings.ContainsRune(line.Memo, 0) {
			return recurringJournalValidation("Each journal line must have a valid memo and an amount on one side.")
		}
		account, err := tx.FindFirstRecordByFilter("accounts", "company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": company, "id": line.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return recurringJournalValidation("Select a valid account for every journal line.")
		}
		if err != nil {
			return err
		}
		subtype := account.GetString("subtype")
		if line.ContactID != 0 || subtype == "accounts_receivable" || subtype == "accounts_payable" {
			contact, err := tx.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": company, "id": line.ContactID})
			if errors.Is(err, sql.ErrNoRows) || err == nil &&
				(subtype == "accounts_receivable" && !contact.GetBool("is_customer") ||
					subtype == "accounts_payable" && !contact.GetBool("is_vendor")) {
				return recurringJournalValidation("Select a valid contact for the journal line.")
			}
			if err != nil {
				return err
			}
		}
		lines = append(lines, line)
	}
	if len(lines) < 2 {
		return recurringJournalValidation("Enter at least two journal lines with amounts.")
	}
	input.Lines = lines
	return nil
}
