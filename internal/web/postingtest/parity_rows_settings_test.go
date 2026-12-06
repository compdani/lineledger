package postingtest

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestParityRowsCompaniesPickerAndHome(t *testing.T) {
	e := newParityEnv(t)
	// The multi-company member's current company starts empty.
	e.multi.Set("current_company", "")
	if err := e.app.Save(e.multi); err != nil {
		t.Fatal(err)
	}

	t.Run("web.companies.picker", func(t *testing.T) {
		e.t = t
		var list struct {
			Companies []struct {
				ID        string `json:"id"`
				Slug      string `json:"slug"`
				Name      string `json:"name"`
				Role      string `json:"role"`
				IsCurrent bool   `json:"is_current"`
			} `json:"companies"`
		}
		e.json(http.MethodGet, "/api/lineledger/settings/companies", "", e.multiTok, http.StatusOK, &list)
		if len(list.Companies) != 2 {
			t.Fatalf("memberships = %+v", list.Companies)
		}
		slugs := map[string]bool{}
		for _, company := range list.Companies {
			slugs[company.Slug] = true
		}
		if !slugs["parity-co"] || !slugs["other-parity"] {
			t.Fatalf("picker companies = %+v", list.Companies)
		}
		e.do(http.MethodGet, "/api/lineledger/settings/companies", "", "", http.StatusUnauthorized)
		// A member of one company sees only that company.
		e.json(http.MethodGet, "/api/lineledger/settings/companies", "", e.ownerTok, http.StatusOK, &list)
		if len(list.Companies) != 1 || list.Companies[0].Slug != "parity-co" {
			t.Fatalf("single-company memberships = %+v", list.Companies)
		}
	})

	t.Run("web.home", func(t *testing.T) {
		e.t = t
		var switched struct {
			Next        string `json:"next"`
			CompanySlug string `json:"company_slug"`
		}
		e.json(http.MethodPost, "/api/lineledger/companies/other-parity/switch", `{"from":"parity-co"}`, e.multiTok, http.StatusOK, &switched)
		if switched.Next != "/other-parity/dashboard" {
			t.Fatalf("switch = %+v", switched)
		}
		user, err := e.app.FindRecordById("users", e.multi.Id)
		if err != nil {
			t.Fatal(err)
		}
		if user.GetString("current_company") != e.other.Id {
			t.Fatalf("current_company = %q", user.GetString("current_company"))
		}
		// The switch event records both slugs.
		event, err := e.app.FindFirstRecordByFilter("security_events",
			"event = {:event} && user = {:user}", dbx.Params{"event": auth.EventCompanySwitched, "user": e.multi.Id})
		if err != nil {
			t.Fatal(err)
		}
		var metadata map[string]any
		if err := event.UnmarshalJSONField("metadata", &metadata); err != nil {
			t.Fatal(err)
		}
		if metadata["from_company_slug"] != "parity-co" || metadata["to_company_slug"] != "other-parity" {
			t.Fatalf("switch metadata = %+v", metadata)
		}
		// A non-member cannot switch to the company.
		e.do(http.MethodPost, "/api/lineledger/companies/other-parity/switch", `{}`, e.ownerTok, http.StatusNotFound)
	})
}

func TestParityRowsInvitationsAccept(t *testing.T) {
	e := newParityEnv(t)
	invitee := e.record("users", map[string]any{
		"name": "Invited Person", "email": "invited@example.test", "password": "Password!12345",
		"verified": true, "active": true,
	})
	created, err := auth.CreateInvitation(e.app, auth.CreateInvitationInput{
		CompanyID: e.company.Id, Email: "invited@example.test", Role: auth.RoleAdmin,
		InvitedBy: e.owner.Id, TTL: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	token := created.PlainToken
	inviteeToken, err := invitee.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("web.invitations.accept", func(t *testing.T) {
		e.t = t
		var preview struct {
			CompanyName string `json:"company_name"`
			CompanySlug string `json:"company_slug"`
			Email       string `json:"email"`
			Role        string `json:"role"`
		}
		e.json(http.MethodGet, "/api/lineledger/invitations/"+token, "", "", http.StatusOK, &preview)
		if preview.CompanyName != "Parity Co" || preview.CompanySlug != "parity-co" ||
			preview.Email != "invited@example.test" || preview.Role != "admin" {
			t.Fatalf("preview = %+v", preview)
		}
		e.do(http.MethodGet, "/api/lineledger/invitations/not-a-token", "", "", http.StatusNotFound)
		e.do(http.MethodPost, "/api/lineledger/invitations/"+token+"/accept", "", "", http.StatusUnauthorized)
		var accepted struct {
			CompanySlug string `json:"company_slug"`
			Role        string `json:"role"`
		}
		e.json(http.MethodPost, "/api/lineledger/invitations/"+token+"/accept", "", inviteeToken, http.StatusOK, &accepted)
		if accepted.CompanySlug != "parity-co" || accepted.Role != "admin" {
			t.Fatalf("accept = %+v", accepted)
		}
		members, err := e.app.FindRecordsByFilter("company_members",
			"company = {:company} && user = {:user}", "", 0, 0, dbx.Params{"company": e.company.Id, "user": invitee.Id})
		if err != nil || len(members) != 1 || members[0].GetString("role") != "admin" {
			t.Fatalf("membership after accept = %d %v", len(members), err)
		}
		// The preview now reports the accepted state; a second accept is refused.
		var acceptedPreview struct {
			Accepted bool `json:"accepted"`
		}
		e.json(http.MethodGet, "/api/lineledger/invitations/"+token, "", "", http.StatusOK, &acceptedPreview)
		if !acceptedPreview.Accepted {
			t.Fatalf("preview after accept = %+v", acceptedPreview)
		}
		e.do(http.MethodPost, "/api/lineledger/invitations/"+token+"/accept", "", inviteeToken, http.StatusUnprocessableEntity)
	})
}

func TestParityRowsAccountsIndex(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/accounts"
	post := func(date string, debit, credit int64, cents ledger.Cents) {
		t.Helper()
		actor, err := e.policy.ResolvePrincipal(e.app, e.owner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.service.V1CreateJournalEntry(t.Context(), actor, e.company.Id, ledger.V1JournalSaveInput{
			Post: true, EntryDate: date,
			Lines: []ledger.V1JournalLineInput{{AccountID: debit, DebitCents: cents}, {AccountID: credit, CreditCents: cents}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	type accountPage struct {
		Items []struct {
			ID            int64  `json:"id"`
			Code          string `json:"code"`
			Name          string `json:"name"`
			Type          string `json:"type"`
			NormalBalance string `json:"normal_balance"`
			BalanceCents  int64  `json:"balance_cents"`
			Active        bool   `json:"active"`
		} `json:"items"`
		NextAfter *int64 `json:"next_after"`
	}
	create := func(body string) {
		t.Helper()
		e.do(http.MethodPost, base, body, e.accountingTok, http.StatusCreated)
	}

	t.Run("web.accounts.index", func(t *testing.T) {
		e.t = t
		post("2026-05-01", 1000, 4000, 12500)
		create(`{"code":"9500","name":"Late income","subtype":"income","active":true}`)
		create(`{"code":"0500","name":"Early expense","subtype":"expense","active":true}`)
		create(`{"code":"9000","name":"Old bank","subtype":"bank","active":false}`)

		var page accountPage
		e.json(http.MethodGet, base, "", e.accountingTok, http.StatusOK, &page)
		if page.NextAfter != nil {
			t.Fatalf("the chart is not cursor paged: %+v", page)
		}
		// Laravel orders the chart by code, so the new 0500 account leads.
		if len(page.Items) == 0 || page.Items[0].Code != "0500" {
			t.Fatalf("account order = %+v", page.Items)
		}
		codes := make([]string, len(page.Items))
		for i, item := range page.Items {
			codes[i] = item.Code
		}
		for i := 1; i < len(codes); i++ {
			if codes[i-1] > codes[i] {
				t.Fatalf("accounts are not code ordered: %v", codes)
			}
		}
		if page.Items[0].ID == 0 || page.Items[0].Name != "Early expense" {
			t.Fatalf("first account = %+v", page.Items[0])
		}
		if page.Items[len(page.Items)-1].Code != "9500" {
			t.Fatalf("last account = %+v", page.Items[len(page.Items)-1])
		}
		// The balance still comes from the posted journal.
		for _, item := range page.Items {
			if item.Code == "1000" && (item.ID != 1000 || item.BalanceCents != 12500 || item.NormalBalance != "debit") {
				t.Fatalf("chequing = %+v", item)
			}
		}
		// Inactive rows are hidden by default and shown on request.
		foundOldBank := false
		for _, item := range page.Items {
			if item.Code == "9000" {
				foundOldBank = true
			}
		}
		if foundOldBank {
			t.Fatalf("inactive account shown by default: %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?inactive=1", "", e.accountingTok, http.StatusOK, &page)
		foundOldBank = false
		for _, item := range page.Items {
			if item.Code == "9000" && !item.Active {
				foundOldBank = true
			}
		}
		if !foundOldBank {
			t.Fatalf("inactive account missing with inactive=1: %+v", page.Items)
		}

		// Search matches code or name only, never a description or subtype.
		e.json(http.MethodGet, base+"?q=Early", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].Code != "0500" {
			t.Fatalf("name search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=1000", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].Name != "Chequing" {
			t.Fatalf("code search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=zzzz", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 0 {
			t.Fatalf("empty search = %+v", page.Items)
		}

		e.do(http.MethodGet, base, "", e.reportsTok, http.StatusForbidden)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/accounts", "", e.ownerTok, http.StatusNotFound)
	})
}

// TestParityRowsAccountsCurrency covers PA-03: a staff form may denominate a
// Bank / Credit Card account in an enabled foreign currency, only while
// multi-currency is on and only until the account carries a journal line.
func TestParityRowsAccountsCurrency(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/accounts"
	e.company.Set("multicurrency_enabled", true)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	for _, currency := range []struct {
		code   string
		active bool
	}{{"EUR", true}, {"GBP", true}, {"JPY", false}} {
		e.record("company_currencies", map[string]any{
			"company": e.company.Id, "currency_code": currency.code,
			"is_home": false, "is_active": currency.active,
		})
	}
	type accountResult struct {
		ID               int64  `json:"id"`
		Code             string `json:"code"`
		CurrencyCode     string `json:"currency_code"`
		CashFlowActivity string `json:"cash_flow_activity"`
		UseInTransfers   bool   `json:"use_in_transfers"`
		UseForExpenses   bool   `json:"use_for_expenses"`
		BalanceCents     int64  `json:"balance_cents"`
		Updated          string `json:"updated"`
	}
	create := func(body string, want int) accountResult {
		t.Helper()
		var out accountResult
		e.json(http.MethodPost, base, body, e.accountingTok, want, &out)
		return out
	}

	t.Run("web.accounts.currency", func(t *testing.T) {
		e.t = t
		bank := create(`{"code":"1200","name":"EUR Operating","subtype":"bank","active":true,"currency_code":"eur"}`, http.StatusCreated)
		if bank.CurrencyCode != "EUR" {
			t.Fatalf("bank currency = %+v", bank)
		}
		card := create(`{"code":"2200","name":"EUR Card","subtype":"credit_card","active":true,"currency_code":"GBP"}`, http.StatusCreated)
		if card.CurrencyCode != "GBP" {
			t.Fatalf("card currency = %+v", card)
		}
		// The currency belongs only to Bank / Credit Card accounts.
		expense := create(`{"code":"5100","name":"Travel","subtype":"expense","active":true,"currency_code":"EUR"}`, http.StatusCreated)
		if expense.CurrencyCode != "" {
			t.Fatalf("expense currency = %+v", expense)
		}
		// The home currency and inactive/unknown currencies are refused.
		create(`{"code":"1210","name":"Home bank","subtype":"bank","active":true,"currency_code":"USD"}`, http.StatusBadRequest)
		create(`{"code":"1220","name":"Inactive bank","subtype":"bank","active":true,"currency_code":"JPY"}`, http.StatusBadRequest)
		create(`{"code":"1230","name":"Unknown bank","subtype":"bank","active":true,"currency_code":"CHF"}`, http.StatusBadRequest)

		// A journal line (draft or posted) fixes the currency: the update is
		// accepted but ignored, exactly like SaveAccount::currencyEligible().
		bankRecord := ledgerRecord(t, e.app, ledger.CollectionAccounts, bank.ID)
		entry := e.record("journal_entries", map[string]any{
			"public_id": 98001, "company": e.company.Id, "entry_no": "DRAFT-CURRENCY",
			"entry_date": "2026-05-01", "revision": 1,
		})
		e.record("journal_lines", map[string]any{
			"public_id": 98002, "journal_entry": entry.Id, "account": bankRecord.Id,
			"company": e.company.Id, "debit_cents": 1000, "credit_cents": 0,
			"entry_date": "2026-05-01", "is_posted": false,
		})
		record := ledgerRecord(t, e.app, ledger.CollectionAccounts, bank.ID)
		var locked accountResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, bank.ID), fmt.Sprintf(
			`{"code":"1200","name":"EUR Operating","subtype":"bank","active":true,"currency_code":"GBP","expected_updated":%q}`,
			record.GetString("updated")), e.accountingTok, http.StatusOK, &locked)
		if locked.CurrencyCode != "EUR" {
			t.Fatalf("currency changed after activity: %+v", locked)
		}
		var page struct {
			Items []struct {
				Code        string `json:"code"`
				Currency    string `json:"currency_code"`
				HasActivity bool   `json:"has_activity"`
			} `json:"items"`
			Multicurrency bool     `json:"multicurrency_enabled"`
			Currencies    []string `json:"currency_options"`
			Home          string   `json:"home_currency_code"`
			Today         string   `json:"today"`
		}
		e.json(http.MethodGet, base+"?q=1200", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].Currency != "EUR" || !page.Items[0].HasActivity {
			t.Fatalf("locked currency row = %+v", page.Items)
		}
		if !page.Multicurrency || page.Home != "USD" || page.Today == "" ||
			!slices.Contains(page.Currencies, "EUR") || !slices.Contains(page.Currencies, "GBP") ||
			slices.Contains(page.Currencies, "USD") || slices.Contains(page.Currencies, "JPY") {
			t.Fatalf("currency form options = %+v", page)
		}
	})

	t.Run("web.accounts.currency.multicurrency-off", func(t *testing.T) {
		e.t = t
		e.company.Set("multicurrency_enabled", false)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		create(`{"code":"1240","name":"No multi bank","subtype":"bank","active":true,"currency_code":"EUR"}`, http.StatusBadRequest)
	})

	// Currency is a chart-of-accounts feature: other sections and companies do not gain it.
	e.do(http.MethodPost, base, `{"code":"1250","name":"X","subtype":"bank","active":true}`, e.reportsTok, http.StatusForbidden)
	e.do(http.MethodPost, e.base("other-parity")+"/accounts", `{"code":"1250","name":"X","subtype":"bank","active":true}`, e.ownerTok, http.StatusNotFound)
}

// TestParityRowsAccountOptIns covers PA-04: the transfer and expense opt-in
// switches save through the staff form, with Laravel's subtype/system filters,
// and every picker that honours them sees the result.
func TestParityRowsAccountOptIns(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/accounts"
	type accountResult struct {
		ID             int64  `json:"id"`
		Code           string `json:"code"`
		UseInTransfers bool   `json:"use_in_transfers"`
		UseForExpenses bool   `json:"use_for_expenses"`
	}
	create := func(body string) accountResult {
		t.Helper()
		var out accountResult
		e.json(http.MethodPost, base, body, e.accountingTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.accounts.opt-ins", func(t *testing.T) {
		e.t = t
		loan := create(`{"code":"2400","name":"Shareholder Loan","subtype":"current_liability","active":true,"use_in_transfers":true,"use_for_expenses":true}`)
		if !loan.UseInTransfers || !loan.UseForExpenses {
			t.Fatalf("loan flags = %+v", loan)
		}
		petty := create(`{"code":"1400","name":"Petty cash","subtype":"current_asset","active":true,"use_for_expenses":true}`)
		if !petty.UseForExpenses {
			t.Fatalf("petty cash flags = %+v", petty)
		}
		// "Use to pay expenses" only sticks on the loan-style subtypes.
		expense := create(`{"code":"5200","name":"Office costs","subtype":"expense","active":true,"use_in_transfers":true,"use_for_expenses":true}`)
		if expense.UseForExpenses || !expense.UseInTransfers {
			t.Fatalf("expense flags = %+v", expense)
		}
		// A seeded system account never gains the expense switch.
		ap := ledgerRecord(t, e.app, ledger.CollectionAccounts, 2000)
		var saved accountResult
		e.json(http.MethodPut, base+"/2000", fmt.Sprintf(
			`{"code":"2000","name":"Accounts payable","subtype":"accounts_payable","active":true,"use_for_expenses":true,"expected_updated":%q}`,
			ap.GetString("updated")), e.accountingTok, http.StatusOK, &saved)
		if saved.UseForExpenses {
			t.Fatalf("system account gained the expense switch: %+v", saved)
		}

		// The expense form's "Paid from" picker honours both opt-ins.
		var options struct {
			PaymentAccounts []struct {
				ID int64 `json:"id"`
			} `json:"payment_accounts"`
		}
		e.json(http.MethodGet, e.base("parity-co")+"/expenses/options", "", e.ownerTok, http.StatusOK, &options)
		paidFrom := map[int64]bool{}
		for _, account := range options.PaymentAccounts {
			paidFrom[account.ID] = true
		}
		if !paidFrom[loan.ID] || !paidFrom[petty.ID] || paidFrom[expense.ID] {
			t.Fatalf("expense payment sources = %+v", options.PaymentAccounts)
		}

		// Turning the switch back off removes it from the picker.
		loanRecord := ledgerRecord(t, e.app, ledger.CollectionAccounts, loan.ID)
		var cleared accountResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, loan.ID), fmt.Sprintf(
			`{"code":"2400","name":"Shareholder Loan","subtype":"current_liability","active":true,"use_in_transfers":true,"use_for_expenses":false,"expected_updated":%q}`,
			loanRecord.GetString("updated")), e.accountingTok, http.StatusOK, &cleared)
		if cleared.UseForExpenses {
			t.Fatalf("expense switch did not clear: %+v", cleared)
		}
		e.json(http.MethodGet, e.base("parity-co")+"/expenses/options", "", e.ownerTok, http.StatusOK, &options)
		for _, account := range options.PaymentAccounts {
			if account.ID == loan.ID {
				t.Fatalf("cleared loan still offered as a payment source: %+v", options.PaymentAccounts)
			}
		}
	})

	e.do(http.MethodPost, base, `{"code":"2410","name":"X","subtype":"current_liability","active":true,"use_for_expenses":true}`, e.reportsTok, http.StatusForbidden)
	e.do(http.MethodPost, e.base("other-parity")+"/accounts", `{"code":"2410","name":"X","subtype":"current_liability","active":true,"use_for_expenses":true}`, e.ownerTok, http.StatusNotFound)
}

// TestParityRowsAccountOpeningBalance covers PA-05: a new balance-sheet account
// and its opening entry are one transaction, with PostAccountOpeningBalance's
// positive-only, create-only, home-currency, eligible-subtype and lock rules.
func TestParityRowsAccountOpeningBalance(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/accounts"
	type accountResult struct {
		ID           int64  `json:"id"`
		Code         string `json:"code"`
		BalanceCents int64  `json:"balance_cents"`
	}
	type journalLine struct {
		Debit  int64  `db:"debit_cents"`
		Credit int64  `db:"credit_cents"`
		Memo   string `db:"memo"`
	}
	create := func(body string, want int) accountResult {
		t.Helper()
		var out accountResult
		e.json(http.MethodPost, base, body, e.accountingTok, want, &out)
		return out
	}
	openingLines := func(accountPublicID int64) []journalLine {
		t.Helper()
		var rows []journalLine
		err := e.app.DB().NewQuery(`
			SELECT jl.debit_cents, jl.credit_cents, jl.memo
			FROM journal_lines jl
			JOIN journal_entries je ON je.id = jl.journal_entry AND je.company = jl.company
			WHERE jl.company = {:company} AND je.memo = 'Opening balance'
			  AND je.id IN (
			    SELECT jl2.journal_entry FROM journal_lines jl2
			    JOIN accounts a ON a.id = jl2.account AND a.company = jl2.company
			    WHERE jl2.company = {:company} AND a.public_id = {:id}
			  )
			ORDER BY jl.line_order, jl.public_id`).
			Bind(dbx.Params{"company": e.company.Id, "id": accountPublicID}).All(&rows)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	t.Run("web.accounts.opening-balance", func(t *testing.T) {
		e.t = t
		// Missing Opening Balance Equity rolls the account back with it.
		create(`{"code":"1610","name":"Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":500000,"opening_balance_as_of":"2026-01-15"}`, http.StatusBadRequest)
		if records, err := e.app.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && code = '1610'", "", 10, 0, dbx.Params{"company": e.company.Id}); err != nil || len(records) != 0 {
			t.Fatalf("account created without an opening entry (err=%v, rows=%d)", err, len(records))
		}
		// Positive-only and an as-of date is required.
		e.record(ledger.CollectionAccounts, map[string]any{
			"public_id": 3900, "company": e.company.Id, "code": "3900", "name": "Opening Balance Equity",
			"type": "equity", "subtype": "equity", "normal_balance": "credit", "is_active": true, "balance_cents": 0,
		})
		create(`{"code":"1611","name":"Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":-1,"opening_balance_as_of":"2026-01-15"}`, http.StatusBadRequest)
		create(`{"code":"1612","name":"Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":500000}`, http.StatusBadRequest)

		asset := create(`{"code":"1613","name":"Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":500000,"opening_balance_as_of":"2026-01-15"}`, http.StatusCreated)
		if asset.BalanceCents != 500000 {
			t.Fatalf("asset balance = %+v", asset)
		}
		journal, err := e.app.FindFirstRecordByFilter("journal_entries", "company = {:c} && memo = 'Opening balance'", dbx.Params{"c": e.company.Id})
		if err != nil {
			t.Fatal(err)
		}
		if audits, err := e.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": e.company.Id, "resource_id": journal.Id}); err != nil || audits != 1 {
			t.Fatalf("opening entry audit rows = %d, %v", audits, err)
		}
		lines := openingLines(asset.ID)
		if len(lines) != 2 || lines[0].Debit != 500000 || lines[0].Credit != 0 ||
			lines[1].Debit != 0 || lines[1].Credit != 500000 || lines[1].Memo != "Opening Balance Equity" {
			t.Fatalf("opening entry lines = %+v", lines)
		}
		// A credit-normal account is credited on its own side.
		liability := create(`{"code":"2420","name":"Loan","subtype":"current_liability","active":true,"opening_balance_cents":250000,"opening_balance_as_of":"2026-01-15"}`, http.StatusCreated)
		lines = openingLines(liability.ID)
		if len(lines) != 2 || lines[0].Credit != 250000 || lines[0].Debit != 0 {
			t.Fatalf("credit-normal opening entry = %+v", lines)
		}
		// Income/expense, AR/AP/Inventory and foreign accounts take no opening entry.
		income := create(`{"code":"4700","name":"Other income","subtype":"income","active":true,"opening_balance_cents":1000,"opening_balance_as_of":"2026-01-15"}`, http.StatusCreated)
		if len(openingLines(income.ID)) != 0 || income.BalanceCents != 0 {
			t.Fatalf("income opening = %+v", income)
		}
		// Editing an existing account ignores the create-only fields.
		record := ledgerRecord(t, e.app, ledger.CollectionAccounts, asset.ID)
		var edited accountResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, asset.ID), fmt.Sprintf(
			`{"code":"1613","name":"Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":900000,"opening_balance_as_of":"2026-01-15","expected_updated":%q}`,
			record.GetString("updated")), e.accountingTok, http.StatusOK, &edited)
		if edited.BalanceCents != 500000 || len(openingLines(asset.ID)) != 2 {
			t.Fatalf("edit posted an opening balance: %+v", edited)
		}

		// A closed period refuses the whole create (and offers no override here).
		e.company.Set("lock_date", "2026-06-30")
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		create(`{"code":"1614","name":"Closed Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":1000,"opening_balance_as_of":"2026-06-01"}`, http.StatusLocked)
		if records, err := e.app.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && code = '1614'", "", 10, 0, dbx.Params{"company": e.company.Id}); err != nil || len(records) != 0 {
			t.Fatalf("locked opening created the account (err=%v, rows=%d)", err, len(records))
		}
		open := create(`{"code":"1615","name":"July Equipment","subtype":"fixed_asset","active":true,"opening_balance_cents":1000,"opening_balance_as_of":"2026-07-01"}`, http.StatusCreated)
		if open.BalanceCents != 1000 {
			t.Fatalf("post-lock opening = %+v", open)
		}
	})

	e.do(http.MethodPost, base, `{"code":"1616","name":"X","subtype":"fixed_asset","active":true,"opening_balance_cents":100,"opening_balance_as_of":"2026-01-15"}`, e.reportsTok, http.StatusForbidden)
	e.do(http.MethodPost, e.base("other-parity")+"/accounts", `{"code":"1616","name":"X","subtype":"fixed_asset","active":true,"opening_balance_cents":100,"opening_balance_as_of":"2026-01-15"}`, e.ownerTok, http.StatusNotFound)
}

func TestParityRowsPaymentTerms(t *testing.T) {
	e := newParityEnv(t)
	_, listsTok := e.member(e.company, "Parity Lists", "parity-lists@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})
	base := e.base("parity-co") + "/reference-lists/payment-terms"
	t.Run("web.lists.payment-terms", func(t *testing.T) {
		e.t = t
		var created struct {
			Data struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
				Days int64  `json:"days"`
			} `json:"data"`
		}
		e.json(http.MethodPost, base, `{"name":"Net 30","days":30,"is_active":true}`, listsTok, http.StatusCreated, &created)
		if created.Data.ID == 0 || created.Data.Name != "Net 30" || created.Data.Days != 30 {
			t.Fatalf("payment term = %+v", created)
		}
		var list struct {
			Items []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
				Days int64  `json:"days"`
			} `json:"items"`
		}
		e.json(http.MethodGet, base, "", listsTok, http.StatusOK, &list)
		if len(list.Items) == 0 || list.Items[len(list.Items)-1].Name != "Net 30" {
			t.Fatalf("payment terms = %+v", list.Items)
		}
		e.do(http.MethodPost, base, `{"name":"","days":0}`, listsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Too long","days":366}`, listsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Role","days":1}`, e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/reference-lists/payment-terms", "", listsTok, http.StatusNotFound)
	})
}

func TestParityRowsMigrationImport(t *testing.T) {
	t.Run("web.migration.import", func(t *testing.T) {
		e := newParityEnv(t)
		base := e.base("parity-co") + "/import-from-quickbooks"
		var run struct {
			ID             string `json:"id"`
			CurrentStep    int    `json:"current_step"`
			Mode           string `json:"mode"`
			ConversionDate string `json:"conversion_date"`
		}
		e.json(http.MethodGet, base+"/run?mode=opening_balance&conversion_date=2026-01-01", "", e.ownerTok, http.StatusOK, &run)
		if run.ID == "" || run.Mode != "opening_balance" || run.ConversionDate != "2026-01-01" {
			t.Fatalf("wizard run = %+v", run)
		}
		var updated struct {
			ID          string `json:"id"`
			CurrentStep int    `json:"current_step"`
		}
		e.json(http.MethodPatch, base+"/run/setup", `{"mode":"opening_balance","conversion_date":"2026-01-02"}`, e.ownerTok, http.StatusOK, &updated)
		if updated.ID != run.ID {
			t.Fatalf("wizard setup = %+v", updated)
		}
		e.do(http.MethodGet, base+"/run", "", e.reportsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/import-from-quickbooks/run", "", e.ownerTok, http.StatusNotFound)

	})
}

func TestParityRowsCustomerStatement(t *testing.T) {
	t.Run("web.customers.statement", func(t *testing.T) {
		e := newParityEnv(t)
		inv := e.createInvoice(t, "STMT-1", "2026-01-10", 4000, 10000, 0)
		e.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", e.base("parity-co"), inv.ID), "", e.ownerTok, http.StatusOK)
		inv2 := e.createInvoice(t, "STMT-2", "2026-03-05", 4000, 4000, 0)
		e.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", e.base("parity-co"), inv2.ID), "", e.ownerTok, http.StatusOK)

		var result reporting.Result
		e.json(http.MethodGet, e.base("parity-co")+"/customers/6001/statement?kind=ar&type=open-invoices&start=2026-02-01&end=2026-04-30",
			"", e.customersTok, http.StatusOK, &result)
		if len(result.Tables) != 1 {
			t.Fatalf("statement tables = %+v", result)
		}
		rows := result.Tables[0].Rows
		if len(rows) != 2 || rows[0].Values["type"] != "forward" || rows[0].Values["balance"] != float64(10000) {
			t.Fatalf("statement rows = %+v", rows)
		}
		if result.Tables[0].Totals["total_due"] != float64(14000) || result.Tables[0].Totals["balance_forward"] != float64(10000) {
			t.Fatalf("statement totals = %+v", result.Tables[0].Totals)
		}

		// The statement page is under Customers; the report of the same data
		// stays under Reports. Neither section may open the other's route.
		e.do(http.MethodGet, e.base("parity-co")+"/reports/contact-statement/6001?kind=ar&type=open-invoices", "", e.reportsTok, http.StatusOK)
		e.do(http.MethodGet, e.base("parity-co")+"/reports/contact-statement/6001?kind=ar&type=open-invoices", "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("parity-co")+"/customers/6001/statement?kind=ar&type=open-invoices", "", e.reportsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/customers/6001/statement?kind=ar&type=open-invoices", "", e.ownerTok, http.StatusNotFound)
		// Another company's contact id is refused even through this company.
		e.do(http.MethodGet, e.base("parity-co")+"/customers/6101/statement?kind=ar&type=open-invoices", "", e.customersTok, http.StatusNotFound)
		// Print and download are Customers too, and the owner can still use them.
		for _, mode := range []string{"print", "download"} {
			e.do(http.MethodGet, e.base("parity-co")+"/customers/6001/statement/"+mode+"?kind=ar&type=open-invoices", "", e.customersTok, http.StatusOK)
			e.do(http.MethodGet, e.base("parity-co")+"/customers/6001/statement/"+mode+"?kind=ar&type=open-invoices", "", e.reportsTok, http.StatusForbidden)
		}
	})
}
