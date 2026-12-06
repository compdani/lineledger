package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func authorizeAccountingRoute(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionAccounting)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

type journalSummary struct {
	ID       int64  `json:"id"`
	RecordID string `json:"record_id"`
	EntryNo  string `json:"entry_no"`
	Date     string `json:"date"`
	Memo     string `json:"memo"`
	Revision int64  `json:"revision"`
	Posted   bool   `json:"posted"`
	Voided   bool   `json:"voided"`
}

type journalAuditEvent struct {
	Sequence int64           `db:"sequence" json:"sequence"`
	Action   string          `db:"action" json:"action"`
	Date     string          `db:"occurred_at" json:"occurred_at"`
	Actor    string          `db:"actor_name" json:"actor"`
	IP       string          `db:"actor_ip" json:"actor_ip,omitempty"`
	Data     string          `db:"payload" json:"-"`
	Payload  json.RawMessage `db:"-" json:"payload"`
}

type journalDetailLine struct {
	ID                 int64        `db:"id" json:"id"`
	AccountID          int64        `db:"account_id" json:"account_id"`
	DebitCents         ledger.Cents `db:"debit_cents" json:"debit_cents"`
	CreditCents        ledger.Cents `db:"credit_cents" json:"credit_cents"`
	Memo               string       `db:"memo" json:"memo"`
	ContactID          int64        `db:"contact_id" json:"contact_id,omitempty"`
	TaxCodeID          int64        `db:"tax_code_id" json:"tax_code_id,omitempty"`
	ClassID            int64        `db:"class_id" json:"class_id,omitempty"`
	LocationID         int64        `db:"location_id" json:"location_id,omitempty"`
	FundID             int64        `db:"fund_id" json:"fund_id,omitempty"`
	CurrencyCode       string       `db:"currency_code" json:"currency_code,omitempty"`
	FXRate             string       `db:"fx_rate" json:"fx_rate,omitempty"`
	ForeignDebitCents  ledger.Cents `db:"foreign_debit_cents" json:"foreign_debit_cents"`
	ForeignCreditCents ledger.Cents `db:"foreign_credit_cents" json:"foreign_credit_cents"`
}

func summarizeJournal(record *core.Record) journalSummary {
	return journalSummary{
		ID:       int64(record.GetFloat("public_id")),
		RecordID: record.Id,
		EntryNo:  record.GetString("entry_no"),
		Date:     record.GetString("entry_date"),
		Memo:     record.GetString("memo"),
		Revision: int64(record.GetFloat("revision")),
		Posted:   record.GetBool("is_posted"),
		Voided:   record.GetString("voided_at") != "",
	}
}

// listJournals mirrors the Livewire journal index: entry_date then id
// descending, 25-row pages, a draft/posted/voided status filter and a search
// over the entry number or memo.
func listJournals(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	switch strings.TrimSpace(query.Get("status")) {
	case "", "all":
	case "draft":
		filter += " && is_posted = false"
	case "posted":
		filter += " && is_posted = true && voided_at = null"
	case "voided":
		filter += " && voided_at != null"
	default:
		return e.BadRequestError("Choose draft, posted or voided journal entries.", nil)
	}
	if search := strings.TrimSpace(query.Get("q")); search != "" {
		filter += " && (entry_no ~ {:search} || memo ~ {:search})"
		params["search"] = search
	}
	page := parseListPage(query)
	total, err := countRecordsByFilter(e.App, "journal_entries", filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count journal entries.", err)
	}
	records, err := e.App.FindRecordsByFilter("journal_entries", filter, "-entry_date,-public_id", page.Limit, page.Offset, params)
	if err != nil {
		return e.InternalServerError("Couldn't load journal entries.", err)
	}
	type listItem struct {
		journalSummary
		TotalDebitCents ledger.Cents `json:"total_debit_cents"`
	}
	items := make([]listItem, len(records))
	if len(records) > 0 {
		ids := make([]any, len(records))
		for i, record := range records {
			ids[i] = record.Id
			items[i].journalSummary = summarizeJournal(record)
		}
		var totals []struct {
			RecordID string       `db:"journal_entry"`
			Debit    ledger.Cents `db:"total_debit_cents"`
		}
		err := e.App.DB().Select("journal_entry", "SUM(debit_cents) AS total_debit_cents").
			From(ledger.CollectionJournalLines).
			Where(dbx.HashExp{"company": tenant.Company.Id}).
			AndWhere(dbx.In("journal_entry", ids...)).
			GroupBy("journal_entry").WithContext(e.Request.Context()).All(&totals)
		if err != nil {
			return e.InternalServerError("Couldn't load journal amounts.", err)
		}
		byID := make(map[string]ledger.Cents, len(totals))
		for _, total := range totals {
			byID[total.RecordID] = total.Debit
		}
		for i := range items {
			items[i].TotalDebitCents = byID[items[i].RecordID]
		}
	}
	return e.JSON(http.StatusOK, struct {
		Items      []listItem     `json:"items"`
		Meta       map[string]any `json:"meta"`
		NextBefore *int64         `json:"next_before"`
	}{items, paginationMeta(page, total), nil})
}

func viewJournal(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested journal wasn't found.", nil)
	}

	// Read header and lines with one SQLite snapshot so an edit cannot expose
	// a header revision paired with lines from a different revision.
	var response struct {
		journalSummary
		Lines []journalDetailLine `json:"lines"`
		Audit []journalAuditEvent `json:"audit_trail"`
	}
	err = e.App.RunInTransaction(func(txApp core.App) error {
		if _, err := policy.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
			AllSections: []auth.Section{auth.SectionAccounting},
		}); err != nil {
			return access.ToAPIError(e, err)
		}
		header, err := txApp.FindFirstRecordByFilter("journal_entries", "company = {:company} && public_id = {:id}", dbx.Params{
			"company": tenant.Company.Id,
			"id":      id,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return e.NotFoundError("The requested journal wasn't found.", nil)
		}
		if err != nil {
			return e.InternalServerError("Couldn't load the journal entry.", err)
		}
		response.journalSummary = summarizeJournal(header)
		// Always scope the parent, line, and account to the authorized company.
		err = txApp.DB().NewQuery(`
			SELECT line.public_id AS id, account.public_id AS account_id,
			       line.debit_cents, line.credit_cents, line.memo, COALESCE(contact.public_id, 0) AS contact_id,
			       COALESCE(tax.public_id, 0) AS tax_code_id,
			       COALESCE(class.public_id, 0) AS class_id,
			       COALESCE(location.public_id, 0) AS location_id,
			       COALESCE(fund.public_id, 0) AS fund_id,
			       COALESCE(line.currency_code, '') AS currency_code,
			       COALESCE(line.fx_rate, '') AS fx_rate,
			       COALESCE(line.foreign_debit_cents, 0) AS foreign_debit_cents,
			       COALESCE(line.foreign_credit_cents, 0) AS foreign_credit_cents
			FROM journal_lines AS line
			JOIN accounts AS account ON account.id = line.account AND account.company = line.company
			LEFT JOIN contacts AS contact ON contact.id = line.contact AND contact.company = line.company
			LEFT JOIN tax_codes AS tax ON tax.id = line.tax_code AND tax.company = line.company
			LEFT JOIN classifications AS class ON class.id = line.class AND class.company = line.company
			LEFT JOIN locations AS location ON location.id = line.location AND location.company = line.company
			LEFT JOIN funds AS fund ON fund.id = line.fund AND fund.company = line.company
			WHERE line.company = {:company} AND line.journal_entry = {:header}
			ORDER BY line.line_order, line.public_id
		`).Bind(dbx.Params{"company": tenant.Company.Id, "header": header.Id}).WithContext(e.Request.Context()).All(&response.Lines)
		if err != nil {
			return e.InternalServerError("Couldn't load the journal lines.", err)
		}
		if response.Lines == nil {
			response.Lines = []journalDetailLine{}
		}
		response.Audit = []journalAuditEvent{}
		err = txApp.DB().NewQuery(`WITH posting_sources AS (
			SELECT resource_type, resource_id FROM ll_audit_rows INDEXED BY idx_audit_journal_public
			WHERE company = {:company} AND json_extract(payload, '$.journal_id') = {:number}
				AND action IN ('invoice.posted', 'credit_memo.posted', 'customer_receipt.posted', 'deposit.posted', 'cheque.posted')
		), matched AS (
			SELECT id FROM ll_audit_rows INDEXED BY idx_audit_journal_resource
			WHERE company = {:company} AND resource_type = 'journal_entry' AND resource_id IN ({:record}, {:public})
			UNION
			SELECT id FROM ll_audit_rows INDEXED BY idx_audit_journal_public
			WHERE company = {:company} AND json_extract(payload, '$.journal_id') = {:number}
			UNION
			SELECT id FROM ll_audit_rows INDEXED BY idx_audit_journal_entry
			WHERE company = {:company} AND json_extract(payload, '$.journal_entry_id') IN ({:record}, {:number})
			UNION
			SELECT id FROM ll_audit_rows INDEXED BY idx_audit_journal_after
			WHERE company = {:company} AND json_extract(payload, '$.journal_after.entry.record_id') = {:record}
			UNION
			SELECT related.id FROM posting_sources origin
			CROSS JOIN ll_audit_rows AS related INDEXED BY idx_audit_journal_resource
			WHERE related.company = {:company} AND related.resource_type = origin.resource_type
				AND related.resource_id = origin.resource_id
				AND related.action IN ('invoice.voided', 'credit_memo.voided', 'customer_receipt.voided',
					'deposit.voided', 'cheque.voided', 'deposit.reposted', 'cheque.reposted')
		)
		SELECT CAST(log.sequence AS INTEGER) AS sequence, log.action, log.occurred_at,
			COALESCE(actor.name, '') AS actor_name, log.actor_ip, COALESCE(log.payload, 'null') AS payload
		FROM matched JOIN ll_audit_rows log ON log.id = matched.id AND log.company = {:company}
		LEFT JOIN users actor ON actor.id = log.actor_id AND log.actor_collection = 'users'
		ORDER BY log.sequence DESC`).Bind(dbx.Params{
			"company": tenant.Company.Id, "record": header.Id, "public": strconv.FormatInt(id, 10), "number": id,
		}).WithContext(e.Request.Context()).All(&response.Audit)
		if err != nil {
			return e.InternalServerError("Couldn't load the journal audit trail.", err)
		}
		for i := range response.Audit {
			response.Audit[i].Payload = json.RawMessage(response.Audit[i].Data)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, response)
}

func positivePublicID(raw string) (int64, error) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 1 || value > ledger.MaxSafeCents || strconv.FormatInt(value, 10) != raw {
		return 0, errors.New("expected a positive safe integer")
	}
	return value, nil
}
