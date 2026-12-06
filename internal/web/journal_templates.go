package web

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	journalTemplatesPath = APIPrefix + "/companies/{slug}/journal-entry-templates"

	collectionJournalEntryTemplates     = "journal_entry_templates"
	collectionJournalEntryTemplateLines = "journal_entry_template_lines"
	journalTemplateSequenceScope        = "journal_entry_templates.public_id"
)

// RegisterJournalEntryTemplateRoutes mounts the staff journal-template CRUD and
// the action that turns a saved template into a draft through the journal
// service. Templates never post and never touch ledger balances.
func RegisterJournalEntryTemplateRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(journalTemplatesPath, func(e *core.RequestEvent) error {
		return listJournalTemplates(e, policy)
	})
	r.GET(journalTemplatesPath+"/{id}", func(e *core.RequestEvent) error {
		return showJournalTemplate(e, policy)
	})
	r.POST(journalTemplatesPath, func(e *core.RequestEvent) error {
		return saveJournalTemplate(e, policy, true)
	})
	r.PUT(journalTemplatesPath+"/{id}", func(e *core.RequestEvent) error {
		return saveJournalTemplate(e, policy, false)
	})
	r.DELETE(journalTemplatesPath+"/{id}", func(e *core.RequestEvent) error {
		return deleteJournalTemplate(e, policy)
	})
	r.POST(journalTemplatesPath+"/{id}/journal-drafts", func(e *core.RequestEvent) error {
		return createJournalFromTemplate(e, policy, service)
	})
}

type journalTemplateSummary struct {
	ID        int64  `json:"id"`
	RecordID  string `json:"record_id"`
	Name      string `json:"name"`
	IsActive  bool   `json:"is_active"`
	LineCount int    `json:"line_count"`
	Updated   string `json:"updated"`
}

type journalTemplateLine struct {
	AccountID   int64        `db:"account_id" json:"account_id"`
	DebitCents  ledger.Cents `db:"debit_cents" json:"debit_cents"`
	CreditCents ledger.Cents `db:"credit_cents" json:"credit_cents"`
	Memo        string       `db:"memo" json:"memo"`
	TaxCodeID   int64        `db:"tax_code_id" json:"tax_code_id,omitempty"`
	ClassID     int64        `db:"class_id" json:"class_id,omitempty"`
	LocationID  int64        `db:"location_id" json:"location_id,omitempty"`
	FundID      int64        `db:"fund_id" json:"fund_id,omitempty"`
}

type journalTemplateDetail struct {
	journalTemplateSummary
	Lines []journalTemplateLine `json:"lines"`
}

type journalTemplateInput struct {
	Name     string                     `json:"name"`
	IsActive *bool                      `json:"is_active"`
	Lines    []journalTemplateLineInput `json:"lines"`
}

type journalTemplateLineInput struct {
	AccountID  int64       `json:"account_id"`
	Debit      interface{} `json:"debit"`
	Credit     interface{} `json:"credit"`
	Memo       string      `json:"memo"`
	TaxCodeID  int64       `json:"tax_code_id"`
	ClassID    int64       `json:"class_id"`
	LocationID int64       `json:"location_id"`
	FundID     int64       `json:"fund_id"`
}

func listJournalTemplates(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	page := parseListPage(e.Request.URL.Query())
	var total int64
	row := struct {
		Count int64 `db:"count"`
	}{}
	if err := e.App.DB().NewQuery("SELECT COUNT(*) AS count FROM journal_entry_templates WHERE company = {:company}").
		Bind(dbx.Params{"company": tenant.Company.Id}).One(&row); err != nil {
		return e.InternalServerError("Couldn't count journal entry templates.", err)
	}
	total = row.Count
	items := make([]journalTemplateSummary, 0)
	err = e.App.DB().NewQuery(`
		SELECT template.public_id AS id, template.id AS record_id, template.name,
		       template.is_active, template.updated,
		       (SELECT COUNT(*) FROM journal_entry_template_lines AS line
		         WHERE line.template = template.id) AS line_count
		FROM journal_entry_templates AS template
		WHERE template.company = {:company}
		ORDER BY template.is_active DESC, template.name COLLATE NOCASE ASC, template.public_id ASC
		LIMIT {:limit} OFFSET {:offset}
	`).Bind(dbx.Params{
		"company": tenant.Company.Id, "limit": page.Limit, "offset": page.Offset,
	}).All(&items)
	if err != nil {
		return e.InternalServerError("Couldn't load journal entry templates.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Items []journalTemplateSummary `json:"items"`
		Meta  map[string]any           `json:"meta"`
	}{items, paginationMeta(page, total)})
}

func showJournalTemplate(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested journal entry template wasn't found.", nil)
	}
	rec, err := findJournalTemplate(e.App, tenant.Company.Id, id)
	if err != nil {
		return journalTemplateError(e, err)
	}
	detail, err := projectJournalTemplate(e.App, rec)
	if err != nil {
		return e.InternalServerError("Couldn't load the journal entry template.", err)
	}
	return e.JSON(http.StatusOK, detail)
}

func saveJournalTemplate(e *core.RequestEvent, policy *access.Access, create bool) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	var body journalTemplateInput
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	if err := decoder.Decode(&body); err != nil {
		return e.BadRequestError("Submit one valid journal entry template.", nil)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return e.BadRequestError("Submit one valid journal entry template.", nil)
	}

	var existing *core.Record
	if !create {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested journal entry template wasn't found.", nil)
		}
		existing, err = findJournalTemplate(e.App, tenant.Company.Id, id)
		if err != nil {
			return journalTemplateError(e, err)
		}
	}

	write, fields := resolveJournalTemplate(e.App, tenant.Company.Id, &body)
	if len(fields) > 0 {
		return e.JSON(http.StatusUnprocessableEntity, struct {
			Message string              `json:"message"`
			Errors  map[string][]string `json:"errors"`
		}{"The given data was invalid.", fields})
	}

	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	var detail journalTemplateDetail
	err = e.App.RunInTransaction(func(tx core.App) error {
		var finish func(core.App) error
		rec := existing
		if rec == nil {
			publicID, err := ledger.NextSequence(tx, journalTemplateSequenceScope)
			if err != nil {
				return err
			}
			col, err := tx.FindCollectionByNameOrId(collectionJournalEntryTemplates)
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		} else {
			var err error
			rec, err = findJournalTemplate(tx, tenant.Company.Id, existing.GetInt64("public_id"))
			if err != nil {
				return err
			}
			finish, err = beginStaffActionLease(e, tx, tenant, editlock.ResourceJournalTemplates, rec.Id)
			if err != nil {
				return err
			}
		}
		rec.Set("name", write.name)
		if body.IsActive != nil {
			rec.Set("is_active", *body.IsActive)
		} else if existing == nil {
			rec.Set("is_active", true)
		}
		if err := tx.Save(rec); err != nil {
			return err
		}
		if err := replaceJournalTemplateLines(tx, tenant.Company.Id, rec.Id, write.lines); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		var err error
		detail, err = projectJournalTemplate(tx, rec)
		return err
	})
	if err != nil {
		return staffActionLeaseError(e, err)
	}
	return e.JSON(status, detail)
}

func deleteJournalTemplate(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested journal entry template wasn't found.", nil)
	}
	err = e.App.RunInTransaction(func(tx core.App) error {
		rec, err := findJournalTemplate(tx, tenant.Company.Id, id)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceJournalTemplates, rec.Id)
		if err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		return tx.Delete(rec)
	})
	if err != nil {
		return staffActionLeaseError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

// createJournalFromTemplate builds a draft command from the template lines and
// executes the existing journal draft service. It never posts.
func createJournalFromTemplate(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested journal entry template wasn't found.", nil)
	}
	rec, err := findJournalTemplate(e.App, tenant.Company.Id, id)
	if err != nil {
		return journalTemplateError(e, err)
	}
	// Laravel's journal picker only offers active templates. Refuse an inactive
	// one here so a stale screen or a direct call cannot apply it.
	if !rec.GetBool("is_active") {
		return e.Error(http.StatusUnprocessableEntity,
			"This template is inactive. Activate it before creating a draft.", nil)
	}
	var body struct {
		Date string `json:"date"`
		Memo string `json:"memo"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return e.BadRequestError("Submit one valid journal draft request.", nil)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return e.BadRequestError("Submit one valid journal draft request.", nil)
	}
	date := strings.TrimSpace(body.Date)
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	memo := strings.TrimSpace(body.Memo)
	if memo == "" {
		memo = rec.GetString("name")
	}

	detail, err := projectJournalTemplate(e.App, rec)
	if err != nil {
		return e.InternalServerError("Couldn't load the journal entry template.", err)
	}
	lines := make([]ledger.LineInput, 0, len(detail.Lines))
	for _, line := range detail.Lines {
		if line.AccountID <= 0 {
			continue
		}
		if line.DebitCents < 0 || line.CreditCents < 0 {
			return e.Error(http.StatusUnprocessableEntity, "Template amounts cannot be negative. Edit the template first.", nil)
		}
		if line.DebitCents > 0 && line.CreditCents > 0 {
			// A scaffold line may legitimately carry both sides while it is being
			// built, but applying it would silently pick a side. Make the user
			// fix the template instead of dropping an amount.
			return e.Error(http.StatusUnprocessableEntity,
				"Each template line must have an amount on exactly one side before you can create a draft.", nil)
		}
		if line.DebitCents == 0 && line.CreditCents == 0 {
			// Empty scaffold lines are not part of the entry.
			continue
		}
		lines = append(lines, ledger.LineInput{
			AccountID:   line.AccountID,
			DebitCents:  line.DebitCents,
			CreditCents: line.CreditCents,
			Memo:        line.Memo,
			ClassID:     line.ClassID,
			LocationID:  line.LocationID,
			FundID:      line.FundID,
		})
	}
	if len(lines) < 2 {
		return e.Error(http.StatusUnprocessableEntity,
			"The template needs at least two lines with an account and one-sided amount before you can create a draft.", nil)
	}

	key := strings.TrimSpace(e.Request.Header.Get("Idempotency-Key"))
	if key == "" {
		key = randomIdempotencyKey()
	}
	result, err := service.Execute(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: key,
		Date:           date,
		Memo:           memo,
		Lines:          lines,
	})
	if err != nil {
		return journalAPIError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

type journalTemplateWrite struct {
	name  string
	lines []journalTemplateLineWrite
}

type journalTemplateLineWrite struct {
	accountID   int64
	debitCents  ledger.Cents
	creditCents ledger.Cents
	memo        string
	taxCodeID   int64
	classID     int64
	locationID  int64
	fundID      int64
}

func resolveJournalTemplate(app core.App, companyID string, body *journalTemplateInput) (journalTemplateWrite, map[string][]string) {
	fields := make(map[string][]string)
	write := journalTemplateWrite{name: strings.TrimSpace(body.Name)}
	if write.name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(write.name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}
	if len(body.Lines) == 0 {
		fields["lines"] = []string{"Add at least one line."}
	}

	for i, raw := range body.Lines {
		line := journalTemplateLineWrite{}
		prefix := "lines." + strconv.Itoa(i)
		if raw.AccountID < 0 || raw.AccountID > ledger.MaxSafeCents {
			fields[prefix+".account_id"] = []string{"The selected account is invalid."}
		} else if raw.AccountID > 0 {
			account, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": companyID, "id": raw.AccountID})
			if errors.Is(err, sql.ErrNoRows) || account == nil {
				fields[prefix+".account_id"] = []string{"The selected account is invalid."}
			} else if err != nil {
				fields[prefix+".account_id"] = []string{"The selected account could not be checked."}
			} else {
				line.accountID = raw.AccountID
			}
		}

		debit, err := templateMoney(raw.Debit)
		if err != nil || debit < 0 {
			fields[prefix+".debit"] = []string{"Enter a valid debit amount of zero or more, e.g. 100.00."}
		} else {
			line.debitCents = debit
		}
		credit, err := templateMoney(raw.Credit)
		if err != nil || credit < 0 {
			fields[prefix+".credit"] = []string{"Enter a valid credit amount of zero or more, e.g. 100.00."}
		} else {
			line.creditCents = credit
		}
		line.memo = strings.TrimSpace(raw.Memo)
		if len(line.memo) > 65535 || strings.ContainsRune(line.memo, 0) {
			fields[prefix+".memo"] = []string{"The memo is invalid."}
		}
		for _, dimension := range []struct {
			field      string
			input      int64
			collection string
			target     *int64
		}{
			{"tax_code_id", raw.TaxCodeID, ledger.CollectionTaxCodes, &line.taxCodeID},
			{"class_id", raw.ClassID, ledger.CollectionClassifications, &line.classID},
			{"location_id", raw.LocationID, ledger.CollectionLocations, &line.locationID},
			{"fund_id", raw.FundID, ledger.CollectionFunds, &line.fundID},
		} {
			if dimension.input == 0 {
				continue
			}
			if dimension.input < 0 || dimension.input > ledger.MaxSafeCents {
				fields[prefix+"."+dimension.field] = []string{"The selected value is invalid."}
				continue
			}
			record, err := app.FindFirstRecordByFilter(dimension.collection,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": companyID, "id": dimension.input})
			if errors.Is(err, sql.ErrNoRows) || record == nil {
				fields[prefix+"."+dimension.field] = []string{"The selected value is invalid."}
			} else if err != nil {
				fields[prefix+"."+dimension.field] = []string{"The selected value could not be checked."}
			} else {
				*dimension.target = dimension.input
			}
		}
		write.lines = append(write.lines, line)
	}
	return write, fields
}

// templateMoney accepts a JSON string or number and stores exact cents. Empty
// values are zero. It mirrors Laravel's MoneyString for the settings editor.
func templateMoney(raw interface{}) (ledger.Cents, error) {
	switch value := raw.(type) {
	case nil:
		return 0, nil
	case string:
		return parseTemplateMoney(value)
	case float64:
		cents := value * 100
		if cents != float64(int64(cents)) {
			return 0, errors.New("more than two decimals")
		}
		return ledger.NewCents(int64(cents))
	case json.Number:
		return parseTemplateMoney(value.String())
	default:
		return 0, errors.New("unsupported amount")
	}
}

func parseTemplateMoney(text string) (ledger.Cents, error) {
	clean := strings.NewReplacer(" ", "", ",", "").Replace(strings.TrimSpace(text))
	if clean == "" {
		return 0, nil
	}
	negative := strings.HasPrefix(clean, "-")
	if negative {
		clean = strings.TrimPrefix(clean, "-")
	}
	parts := strings.Split(clean, ".")
	if len(parts) > 2 || parts[0] == "" || len(parts) > 1 && (len(parts[1]) == 0 || len(parts[1]) > 2) {
		return 0, errors.New("invalid money string")
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}
	fraction := int64(0)
	if len(parts) == 2 {
		fraction, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return 0, err
		}
		if len(parts[1]) == 1 {
			fraction *= 10
		}
	}
	cents := whole*100 + fraction
	if negative {
		cents = -cents
	}
	return ledger.NewCents(cents)
}

func replaceJournalTemplateLines(app core.App, companyID, templateID string, lines []journalTemplateLineWrite) error {
	if _, err := app.DB().NewQuery("DELETE FROM " + collectionJournalEntryTemplateLines + " WHERE template = {:template}").
		Bind(dbx.Params{"template": templateID}).Execute(); err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId(collectionJournalEntryTemplateLines)
	if err != nil {
		return err
	}
	for index, line := range lines {
		rec := core.NewRecord(col)
		rec.Set("company", companyID)
		rec.Set("template", templateID)
		if line.accountID > 0 {
			account, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": companyID, "id": line.accountID})
			if err != nil {
				return err
			}
			rec.Set("account", account.Id)
		}
		rec.Set("debit_cents", int64(line.debitCents))
		rec.Set("credit_cents", int64(line.creditCents))
		rec.Set("memo", line.memo)
		rec.Set("line_order", index)
		for _, dimension := range []struct {
			field      string
			publicID   int64
			collection string
		}{
			{"tax_code", line.taxCodeID, ledger.CollectionTaxCodes},
			{"class", line.classID, ledger.CollectionClassifications},
			{"location", line.locationID, ledger.CollectionLocations},
			{"fund", line.fundID, ledger.CollectionFunds},
		} {
			if dimension.publicID == 0 {
				continue
			}
			related, err := app.FindFirstRecordByFilter(dimension.collection,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": companyID, "id": dimension.publicID})
			if err != nil {
				return err
			}
			rec.Set(dimension.field, related.Id)
		}
		if err := app.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func findJournalTemplate(app core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collectionJournalEntryTemplates,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrJournalNotFound
	}
	return rec, err
}

func projectJournalTemplate(app core.App, rec *core.Record) (journalTemplateDetail, error) {
	detail := journalTemplateDetail{
		journalTemplateSummary: journalTemplateSummary{
			ID:       rec.GetInt64("public_id"),
			RecordID: rec.Id,
			Name:     rec.GetString("name"),
			IsActive: rec.GetBool("is_active"),
			Updated:  rec.GetString("updated"),
		},
		Lines: make([]journalTemplateLine, 0),
	}
	var count int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + collectionJournalEntryTemplateLines +
		" WHERE template = {:template}").
		Bind(dbx.Params{"template": rec.Id}).Row(&count); err != nil {
		return detail, err
	}
	detail.LineCount = count
	err := app.DB().NewQuery(`
		SELECT COALESCE(account.public_id, 0) AS account_id,
		       line.debit_cents, line.credit_cents, line.memo,
		       COALESCE(tax.public_id, 0) AS tax_code_id,
		       COALESCE(class.public_id, 0) AS class_id,
		       COALESCE(location.public_id, 0) AS location_id,
		       COALESCE(fund.public_id, 0) AS fund_id
		FROM journal_entry_template_lines AS line
		LEFT JOIN accounts AS account
		  ON account.id = line.account AND account.company = line.company
		LEFT JOIN tax_codes AS tax
		  ON tax.id = line.tax_code AND tax.company = line.company
		LEFT JOIN classifications AS class
		  ON class.id = line.class AND class.company = line.company
		LEFT JOIN locations AS location
		  ON location.id = line.location AND location.company = line.company
		LEFT JOIN funds AS fund
		  ON fund.id = line.fund AND fund.company = line.company
		WHERE line.template = {:template}
		ORDER BY line.line_order, line.id
	`).Bind(dbx.Params{"template": rec.Id}).All(&detail.Lines)
	return detail, err
}

func journalTemplateError(e *core.RequestEvent, err error) error {
	if errors.Is(err, ledger.ErrJournalNotFound) {
		return e.NotFoundError("The requested journal entry template wasn't found.", nil)
	}
	return access.ToAPIError(e, err)
}

func randomIdempotencyKey() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(buf)
}
