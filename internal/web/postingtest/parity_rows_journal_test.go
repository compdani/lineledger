package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func (e *parityEnv) doKey(method, path, body, token, key string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func TestParityRowsJournal(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/journal-entries"
	create := func(body, key string) ledger.Result {
		t.Helper()
		var out ledger.Result
		rec := e.doKey(http.MethodPost, base, body, e.accountingTok, key, http.StatusCreated)
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("web.journal.create", func(t *testing.T) {
		e.t = t
		draft := create(`{"date":"2026-10-01","memo":"Opening","lines":[
			{"account_id":1000,"debit_cents":125000},{"account_id":4000,"credit_cents":125000}]}`, "j-create")
		if draft.EntryID == 0 || draft.Posted || draft.EntryNo == "" || draft.Revision == 0 {
			t.Fatalf("draft = %+v", draft)
		}
		// Drafts may be unbalanced; posting them is refused.
		unbalanced := create(`{"date":"2026-10-01","memo":"Unbalanced","lines":[
			{"account_id":1000,"debit_cents":100},{"account_id":4000,"credit_cents":90}]}`, "j-unbalanced")
		e.doKey(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, unbalanced.EntryID),
			fmt.Sprintf(`{"revision":%d}`, unbalanced.Revision), e.accountingTok, "j-post-bad", http.StatusBadRequest)
		// Another company's account is refused.
		e.doKey(http.MethodPost, base, `{"date":"2026-10-01","lines":[
			{"account_id":6001,"debit_cents":100},{"account_id":4000,"credit_cents":100}]}`, e.accountingTok, "j-foreign", http.StatusBadRequest)
		// Accounting section is required.
		e.doKey(http.MethodPost, base, `{"date":"2026-10-01","lines":[
			{"account_id":1000,"debit_cents":100},{"account_id":4000,"credit_cents":100}]}`, e.customersTok, "j-role", http.StatusForbidden)
	})

	t.Run("web.journal.index", func(t *testing.T) {
		e.t = t
		draft := create(`{"date":"2026-10-03","memo":"NEEDLE draft","lines":[
			{"account_id":1000,"debit_cents":100},{"account_id":4000,"credit_cents":100}]}`, "j-index-draft")
		voided := create(`{"date":"2026-10-02","memo":"NEEDLE voided","lines":[
			{"account_id":1000,"debit_cents":200},{"account_id":4000,"credit_cents":200}]}`, "j-index-voided")
		e.doKey(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, voided.EntryID),
			fmt.Sprintf(`{"revision":%d}`, voided.Revision), e.accountingTok, "j-index-voided-post", http.StatusOK)
		e.doKey(http.MethodPost, fmt.Sprintf("%s/%d/actions/void", base, voided.EntryID),
			fmt.Sprintf(`{"revision":%d}`, voided.Revision+1), e.accountingTok, "j-index-voided-void", http.StatusOK)
		posted := create(`{"date":"2026-10-01","memo":"NEEDLE posted","lines":[
			{"account_id":1000,"debit_cents":300},{"account_id":4000,"credit_cents":300}]}`, "j-index-posted")
		e.doKey(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, posted.EntryID),
			fmt.Sprintf(`{"revision":%d}`, posted.Revision), e.accountingTok, "j-index-posted-post", http.StatusOK)

		var page struct {
			Items []struct {
				ID      int64  `json:"id"`
				EntryNo string `json:"entry_no"`
				Memo    string `json:"memo"`
				Date    string `json:"date"`
				Posted  bool   `json:"posted"`
				Voided  bool   `json:"voided"`
			} `json:"items"`
			Meta struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?q=NEEDLE", "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 3 || page.Meta.PerPage != 25 || len(page.Items) != 3 {
			t.Fatalf("journal list = %+v", page)
		}
		// Date descending, then id descending; ids run opposite to dates.
		if page.Items[0].Memo != "NEEDLE draft" || page.Items[1].Memo != "NEEDLE voided" || page.Items[2].Memo != "NEEDLE posted" {
			t.Fatalf("journal order = %+v", page.Items)
		}
		// Search also reaches the entry number.
		e.json(http.MethodGet, base+"?q="+posted.EntryNo, "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 1 || page.Items[0].Memo != "NEEDLE posted" {
			t.Fatalf("journal number search = %+v", page.Items)
		}
		for status, want := range map[string]string{"draft": draft.EntryNo, "posted": posted.EntryNo, "voided": voided.EntryNo} {
			e.json(http.MethodGet, base+"?q=NEEDLE&status="+status, "", e.accountingTok, http.StatusOK, &page)
			if page.Meta.Total != 1 || page.Items[0].EntryNo != want {
				t.Fatalf("journal %s filter = %+v", status, page.Items)
			}
		}
		// Page windows and a page past the end.
		e.json(http.MethodGet, base+"?q=NEEDLE&per_page=1&page=2", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].Memo != "NEEDLE voided" || page.Meta.Page != 2 || page.Meta.TotalPages != 3 {
			t.Fatalf("journal page 2 = %+v", page)
		}
		e.json(http.MethodGet, base+"?q=NEEDLE&per_page=1&page=99", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 0 || page.Meta.Total != 3 {
			t.Fatalf("journal page past end = %+v", page)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/journal-entries", "", e.accountingTok, http.StatusNotFound)
	})

	t.Run("web.journal.edit", func(t *testing.T) {
		e.t = t
		draft := create(`{"date":"2026-10-02","memo":"Edit me","lines":[
			{"account_id":1000,"debit_cents":5000},{"account_id":4000,"credit_cents":5000}]}`, "j-edit")
		var updated ledger.Result
		rec := e.doKey(http.MethodPatch, fmt.Sprintf("%s/%d", base, draft.EntryID), fmt.Sprintf(`{"revision":%d,"date":"2026-10-03",
			"memo":"Edited","lines":[{"account_id":1000,"debit_cents":6000},{"account_id":4000,"credit_cents":6000}]}`, draft.Revision),
			e.accountingTok, "j-edit-2", http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
			t.Fatal(err)
		}
		if updated.Revision == draft.Revision || updated.EntryID != draft.EntryID {
			t.Fatalf("updated = %+v", updated)
		}
		// A stale revision is a conflict.
		e.doKey(http.MethodPatch, fmt.Sprintf("%s/%d", base, draft.EntryID), fmt.Sprintf(`{"revision":%d,"date":"2026-10-03",
			"lines":[{"account_id":1000,"debit_cents":1},{"account_id":4000,"credit_cents":1}]}`, draft.Revision),
			e.accountingTok, "j-edit-3", http.StatusConflict)
		e.doKey(http.MethodPatch, e.base("other-parity")+fmt.Sprintf("/journal-entries/%d", draft.EntryID), `{"revision":1,
			"date":"2026-10-03","lines":[{"account_id":6001,"debit_cents":1},{"account_id":6001,"credit_cents":1}]}`,
			e.ownerTok, "j-edit-4", http.StatusNotFound)
	})

	t.Run("web.journal.show", func(t *testing.T) {
		e.t = t
		draft := create(`{"date":"2026-10-04","memo":"Show","lines":[
			{"account_id":1000,"debit_cents":7500},{"account_id":4000,"credit_cents":7500}]}`, "j-show")
		e.doKey(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, draft.EntryID),
			fmt.Sprintf(`{"revision":%d}`, draft.Revision), e.accountingTok, "j-show-post", http.StatusOK)
		var detail struct {
			ID     int64 `json:"id"`
			Posted bool  `json:"posted"`
			Lines  []struct {
				AccountID   int64 `json:"account_id"`
				DebitCents  int64 `json:"debit_cents"`
				CreditCents int64 `json:"credit_cents"`
			} `json:"lines"`
		}
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, draft.EntryID), "", e.accountingTok, http.StatusOK, &detail)
		if !detail.Posted || len(detail.Lines) != 2 || detail.Lines[0].DebitCents != 7500 || detail.Lines[1].CreditCents != 7500 {
			t.Fatalf("journal detail = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/journal-entries/%d", draft.EntryID), "", e.accountingTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, draft.EntryID), "", e.customersTok, http.StatusForbidden)
	})
}

func TestParityRowsJournalTemplates(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/journal-entry-templates"
	create := func(name string, debit int64) map[string]any {
		t.Helper()
		var out map[string]any
		e.json(http.MethodPost, base, fmt.Sprintf(`{"name":%q,"is_active":true,"lines":[
			{"account_id":1000,"debit":"%.2f","credit":""},{"account_id":4000,"credit":"%.2f","debit":""}]}`,
			name, float64(debit)/100, float64(debit)/100), e.accountingTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.journal-entry-templates.create", func(t *testing.T) {
		e.t = t
		created := create("Monthly rent", 120050)
		if created["name"] != "Monthly rent" || created["line_count"].(float64) != 2 {
			t.Fatalf("template = %+v", created)
		}
		lines := created["lines"].([]any)
		first := lines[0].(map[string]any)
		if first["debit_cents"].(float64) != 120050 {
			t.Fatalf("template line = %+v", first)
		}
		e.do(http.MethodPost, base, `{"name":"","lines":[]}`, e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Foreign","lines":[{"account_id":6001,"debit":"1.00"}]}`,
			e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Role","lines":[{"account_id":1000,"debit":"1.00"}]}`,
			e.customersTok, http.StatusForbidden)
	})

	t.Run("web.journal-entry-templates.edit", func(t *testing.T) {
		e.t = t
		created := create("Editable", 1000)
		id := int64(created["id"].(float64))
		var updated map[string]any
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, id), `{"name":"Edited","is_active":false,"lines":[
			{"account_id":1000,"debit":"25.00"},{"account_id":4000,"credit":"25.00"}]}`, e.accountingTok, http.StatusOK, &updated)
		if updated["name"] != "Edited" || updated["is_active"] != false {
			t.Fatalf("updated template = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/journal-entry-templates/%d", id),
			`{"name":"Steal","lines":[{"account_id":6001,"debit":"1.00"}]}`, e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.journal-entry-templates.index", func(t *testing.T) {
		e.t = t
		create("Alpha", 100)
		create("Zulu", 200)
		var list struct {
			Items []struct {
				ID        int64  `json:"id"`
				Name      string `json:"name"`
				IsActive  bool   `json:"is_active"`
				LineCount int    `json:"line_count"`
			} `json:"items"`
			Meta struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base, "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) < 3 || list.Meta.PerPage != 25 || int(list.Meta.Total) != len(list.Items) {
			t.Fatalf("template list = %+v", list)
		}
		if list.Items[0].Name == "" || list.Items[0].LineCount != 2 {
			t.Fatalf("template row = %+v", list.Items[0])
		}
		// Active first, then name.
		for i := 1; i < len(list.Items); i++ {
			if list.Items[i-1].IsActive == list.Items[i].IsActive && list.Items[i-1].Name > list.Items[i].Name {
				t.Fatalf("template order = %+v", list.Items)
			}
			if !list.Items[i-1].IsActive && list.Items[i].IsActive {
				t.Fatalf("inactive template before active = %+v", list.Items)
			}
		}
		// Page 2 and past the end use the same 25-row window.
		e.json(http.MethodGet, base+"?per_page=1&page=2", "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Meta.Page != 2 {
			t.Fatalf("template page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?per_page=1&page=99", "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total < 3 {
			t.Fatalf("template page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/journal-entry-templates", "", e.accountingTok, http.StatusNotFound)
	})
}

func TestParityRowsRecurringJournals(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-journal-entries"
	create := func(name string, cents int64) string {
		t.Helper()
		rec := e.do(http.MethodPost, base, fmt.Sprintf(`{"name":%q,"frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1000,"debit_cents":%d},{"account_id":4000,"credit_cents":%d}]}`, name, cents, cents),
			e.accountingTok, http.StatusCreated)
		var out struct {
			ID string `json:"id"`
		}
		decodeInto(t, rec.Body.Bytes(), &out)
		return out.ID
	}

	t.Run("web.recurring-journal.create", func(t *testing.T) {
		e.t = t
		id := create("Monthly accrual", 1250)
		if id == "" {
			t.Fatal("no schedule id")
		}
		e.do(http.MethodPost, base, `{"name":"Bad","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,
			"start_date":"2026-01-01","end_type":"never","lines":[]}`, e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Bad","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,
			"start_date":"2026-01-01","end_type":"never","lines":[{"account_id":6001,"debit_cents":1}]}`,
			e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Role","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,
			"start_date":"2026-01-01","end_type":"never","lines":[{"account_id":1000,"debit_cents":1}]}`,
			e.customersTok, http.StatusForbidden)
	})

	t.Run("web.recurring-journal.contact", func(t *testing.T) {
		e.t = t
		// An AR line needs its customer: stored on the schedule, echoed by the
		// detail, and copied onto every generated draft.
		body := `{"name":"AR accrual","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1100,"debit_cents":10000,"contact_id":6001},{"account_id":4000,"credit_cents":10000}]}`
		rec := e.do(http.MethodPost, base, body, e.accountingTok, http.StatusCreated)
		var created struct {
			ID    string `json:"id"`
			Lines []struct {
				AccountID int64 `json:"account_id"`
				ContactID int64 `json:"contact_id"`
			} `json:"lines"`
		}
		decodeInto(t, rec.Body.Bytes(), &created)
		if len(created.Lines) != 2 || created.Lines[0].ContactID != 6001 || created.Lines[1].ContactID != 0 {
			t.Fatalf("recurring line contacts = %+v", created.Lines)
		}
		var detail struct {
			Lines []struct {
				AccountID int64 `json:"account_id"`
				ContactID int64 `json:"contact_id"`
			} `json:"lines"`
		}
		e.json(http.MethodGet, base+"/"+created.ID, "", e.accountingTok, http.StatusOK, &detail)
		if len(detail.Lines) != 2 || detail.Lines[0].ContactID != 6001 {
			t.Fatalf("recurring detail contacts = %+v", detail.Lines)
		}

		e.do(http.MethodPost, base, `{"name":"Missing","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1100,"debit_cents":10000},{"account_id":4000,"credit_cents":10000}]}`,
			e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Wrong role","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1100,"debit_cents":10000,"contact_id":6002},{"account_id":4000,"credit_cents":10000}]}`,
			e.accountingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Other company","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1100,"debit_cents":10000,"contact_id":6101},{"account_id":4000,"credit_cents":10000}]}`,
			e.accountingTok, http.StatusUnprocessableEntity)

		var generated struct {
			Generated struct {
				ID int64 `json:"id"`
			} `json:"generated"`
		}
		e.json(http.MethodPost, base+"/"+created.ID+"/generate", "", e.accountingTok, http.StatusOK, &generated)
		entry, err := e.app.FindFirstRecordByData("journal_entries", "public_id", generated.Generated.ID)
		if err != nil {
			t.Fatalf("load generated entry: %v", err)
		}
		lines, err := e.app.FindRecordsByFilter("journal_lines",
			"company = {:company} && journal_entry = {:entry}", "line_order", 10, 0,
			dbx.Params{"company": e.company.Id, "entry": entry.Id})
		if err != nil || len(lines) != 2 || lines[0].GetString("contact") != e.customer.Id {
			t.Fatalf("generated line contact = %v (len %d, err %v)", lines, len(lines), err)
		}
	})

	t.Run("web.recurring-journal.index", func(t *testing.T) {
		e.t = t
		create("Second accrual", 2000)
		e.do(http.MethodPost, base, `{"name":"Paused later","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":1,"start_date":"2026-06-01","end_type":"never","is_active":false,
			"lines":[{"account_id":1000,"debit_cents":3000},{"account_id":4000,"credit_cents":3000}]}`,
			e.accountingTok, http.StatusCreated)
		var list struct {
			Items []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Active      bool   `json:"is_active"`
				NextRunDate string `json:"next_run_date"`
			} `json:"items"`
			Meta struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base, "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) < 2 || list.Meta.PerPage != 25 || list.Items[0].ID == "" {
			t.Fatalf("recurring list = %+v", list)
		}
		for i := 1; i < len(list.Items); i++ {
			if !list.Items[i-1].Active && list.Items[i].Active {
				t.Fatalf("inactive schedule before active = %+v", list.Items)
			}
			if list.Items[i-1].Active == list.Items[i].Active &&
				list.Items[i-1].NextRunDate > list.Items[i].NextRunDate {
				t.Fatalf("recurring run-date order = %+v", list.Items)
			}
		}
		e.json(http.MethodGet, base+"?per_page=1&page=2", "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Meta.Page != 2 {
			t.Fatalf("recurring page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?per_page=1&page=99", "", e.accountingTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total < 2 {
			t.Fatalf("recurring page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/recurring-journal-entries", "", e.accountingTok, http.StatusNotFound)
	})

	t.Run("web.recurring-journal.edit", func(t *testing.T) {
		e.t = t
		id := create("Editable", 3000)
		var updated map[string]any
		e.json(http.MethodPut, fmt.Sprintf("%s/%s", base, id), `{"name":"Renamed","frequency":"monthly","day_anchor":"day_of_month",
			"day_of_month":2,"start_date":"2026-01-01","end_type":"never",
			"lines":[{"account_id":1000,"debit_cents":3500},{"account_id":4000,"credit_cents":3500}]}`, e.accountingTok, http.StatusOK, &updated)
		if updated["name"] != "Renamed" {
			t.Fatalf("updated recurring = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/recurring-journal-entries/%s", id),
			`{"name":"Steal","frequency":"monthly","day_anchor":"day_of_month","day_of_month":2,"start_date":"2026-01-01",
			"end_type":"never","lines":[{"account_id":6001,"debit_cents":1}]}`, e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.recurring-journal.show", func(t *testing.T) {
		e.t = t
		id := create("Show", 4000)
		var detail map[string]any
		e.json(http.MethodGet, fmt.Sprintf("%s/%s", base, id), "", e.accountingTok, http.StatusOK, &detail)
		if detail["name"] != "Show" || detail["is_active"] != true {
			t.Fatalf("recurring detail = %+v", detail)
		}
		var generated struct {
			Generated struct {
				ID     int64 `json:"id"`
				Posted bool  `json:"posted"`
			} `json:"generated"`
			Schedule struct {
				Generated int64  `json:"occurrences_generated"`
				NextRun   string `json:"next_run_date"`
			} `json:"schedule"`
		}
		e.json(http.MethodPost, fmt.Sprintf("%s/%s/generate", base, id), "", e.accountingTok, http.StatusOK, &generated)
		if generated.Generated.ID == 0 || generated.Generated.Posted || generated.Schedule.Generated != 1 {
			t.Fatalf("generated = %+v", generated)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/recurring-journal-entries/%s", id), "", e.accountingTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%s", base, id), "", e.customersTok, http.StatusForbidden)
	})
}
