package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
)

func TestStaffForm1099MatchesLaravel(t *testing.T) {
	env := newReportTest(t)
	env.company.Set("currency_code", "USD")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Evidence struct {
			Vendors  map[string][]any
			Payments [][]any
			Reports  map[string]struct {
				Rows      []map[string]any
				Fileable  []map[string]any
				Threshold int64 `json:"threshold_cents"`
				Published bool  `json:"threshold_published"`
			}
		}
	}
	readReportOracle(t, "us-1099", &snapshot)
	fixture := snapshot.Evidence
	vendors := make(map[string]*core.Record, len(fixture.Vendors))
	for i, name := range []string{"At threshold", "Below threshold", "Over threshold", "Unflagged", "Non-vendor", "Zero payments"} {
		values := fixture.Vendors[name]
		vendors[name] = saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
			"company": env.company.Id, "public_id": i + 1, "display_name": name,
			"is_vendor": values[0], "track_1099": values[1], "tax_number": values[2],
		})
	}
	bank := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
		"company": env.company.Id, "public_id": 1, "code": "1000", "name": "Bank", "type": "asset",
		"subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	card := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
		"company": env.company.Id, "public_id": 2, "code": "2000", "name": "Credit Card", "type": "liability",
		"subtype": "credit_card", "normal_balance": "credit", "is_active": true,
	})
	app := saveJournalRouteRecord(t, env.app, "payment_methods", map[string]any{
		"company": env.company.Id, "public_id": 1, "name": "Oracle Pay App", "is_active": true, "is_card": true,
	})
	// PocketBase excludes deleted payments and checks in addition to expenses.
	payments := append(fixture.Payments,
		[]any{"Below threshold", "bill", "2026-05-01", 12345, "bank", nil, "deleted"},
		[]any{"Below threshold", "cheque", "2026-05-01", 12345, "bank", nil, "deleted"})
	for i, payment := range payments {
		name, source, date := payment[0].(string), payment[1].(string), payment[2].(string)
		vendor := vendors[name]
		number := fmt.Sprintf("ORACLE-%d", i+1)
		values := map[string]any{"company": env.company.Id, "public_id": i + 1, "amount_cents": payment[3], "status": "posted"}
		funding := bank.Id
		if len(payment) > 4 {
			switch payment[4] {
			case "card":
				funding = card.Id
			case "app":
				values["payment_method"] = app.Id
			}
		}
		if len(payment) > 5 && payment[5] != nil {
			values["has_home_amount_cents"], values["home_amount_cents"] = true, payment[5]
		}
		if len(payment) > 6 {
			if payment[6] == "deleted" {
				values["deleted_at"] = "2026-05-02 00:00:00.000Z"
			} else if payment[6] == "void" {
				values["status"] = "voided"
			} else {
				values["status"] = payment[6]
			}
		}
		switch source {
		case "bill":
			values["contact"], values["paid_from_account"], values["payment_type"] = vendor.Id, funding, "vendor"
			values["payment_date"], values["payment_no"] = date, number
			saveJournalRouteRecord(t, env.app, "bill_payments", values)
		case "cheque":
			values["payee_contact"], values["bank_account"] = vendor.Id, funding
			values["cheque_date"], values["cheque_no"] = date, number
			saveJournalRouteRecord(t, env.app, "cheques", values)
		case "expense":
			values["payee_contact"], values["payment_account"], values["payee_name"] = vendor.Id, funding, name
			values["expense_date"] = date
			saveJournalRouteRecord(t, env.app, "expenses", values)
		}
	}
	for year, expected := range fixture.Reports {
		t.Run(year, func(t *testing.T) {
			for _, filter := range []struct {
				suffix string
				rows   []map[string]any
			}{{"", expected.Fileable}, {"&all=1", expected.Rows}} {
				var result reporting.Result
				path := "/1099-summary?year=" + year + filter.suffix
				if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
					t.Fatal(err)
				}
				table := result.Tables[0]
				var total float64
				for _, row := range table.Rows {
					delete(row.Values, "contact_id")
					total += row.Values["total_cents"].(float64)
				}
				assertReportOracle(t, path, filter.rows, reportRowValues(table.Rows))
				assertReportOracle(t, path+" totals", map[string]any{
					"total_cents": total, "count": len(filter.rows), "threshold_cents": expected.Threshold, "threshold_published": expected.Published,
				}, table.Totals)
			}
		})
	}
	env.get(t, "/1099-summary?year=-1", http.StatusBadRequest)
	env.company.Set("address_country", "CA")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	env.get(t, "/1099-summary?year=2026", http.StatusForbidden)
}

func TestStaffVendor1099TrackingContactAPI(t *testing.T) {
	env := newReportTest(t)
	path := web.APIPrefix + "/companies/report-fixture/contacts"
	send := func(method, path, body string, status int) ledger.ContactResult {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+env.token)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		env.handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		var contact ledger.ContactResult
		if err := json.Unmarshal(res.Body.Bytes(), &contact); err != nil {
			t.Fatal(err)
		}
		return contact
	}
	created := send(http.MethodPost, path, `{"display_name":"Tracked Vendor","is_vendor":true,"track_1099":true,"active":true}`, http.StatusCreated)
	if !created.Track1099 {
		t.Fatal("create lost track_1099")
	}
	entry := fmt.Sprintf("%s/%d", path, created.ID)
	if !send(http.MethodGet, entry, "", http.StatusOK).Track1099 {
		t.Fatal("get lost track_1099")
	}
	updated := send(http.MethodPut, entry, fmt.Sprintf(`{"display_name":"Renamed Vendor","is_vendor":true,"active":true,"expected_updated":%q}`, created.Updated), http.StatusOK)
	if !updated.Track1099 {
		t.Fatal("an older client cleared the flag")
	}
	cleared := send(http.MethodPut, entry, fmt.Sprintf(`{"display_name":"Renamed Vendor","is_vendor":true,"active":true,"track_1099":false,"expected_updated":%q}`, updated.Updated), http.StatusOK)
	if cleared.Track1099 {
		t.Fatal("update did not clear the flag")
	}
}
