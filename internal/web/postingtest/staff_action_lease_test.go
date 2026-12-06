package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/web"
)

func TestStaffBankingAssetAndTemplateActionsEnforceEditLeases(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	for _, body := range []string{
		`{"code":"1000","name":"Bank","subtype":"bank","active":true}`,
		`{"code":"1500","name":"Asset","subtype":"fixed_asset","active":true}`,
		`{"code":"1550","name":"Accumulated depreciation","subtype":"fixed_asset","active":true}`,
		`{"code":"4000","name":"Income","subtype":"income","active":true}`,
		`{"code":"5000","name":"Expense","subtype":"expense","active":true}`,
	} {
		f.do(t, http.MethodPost, base+"/accounts", body, nil, http.StatusCreated)
	}
	create := func(segment, body string) (int64, string) {
		t.Helper()
		response := f.do(t, http.MethodPost, base+"/"+segment, body, nil, http.StatusCreated)
		var result struct {
			ID int64
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.ID, fmt.Sprintf("%s/%s/%d", base, segment, result.ID)
	}
	acquire := func(resource string, id int64) (string, map[string]string) {
		t.Helper()
		record, err := f.app.FindFirstRecordByFilter(resource, "public_id = {:id}", dbx.Params{"id": id})
		if err != nil {
			t.Fatal(err)
		}
		response := f.do(t, http.MethodPost, base+"/edit-locks",
			fmt.Sprintf(`{"resource":%q,"record_id":%q}`, resource, record.Id), nil, http.StatusOK)
		var lock struct {
			Acquired bool
			Token    string
			Version  string
		}
		if err := json.Unmarshal(response.Body.Bytes(), &lock); err != nil || !lock.Acquired {
			t.Fatalf("lease = %s, err=%v", response.Body, err)
		}
		return lock.Token, map[string]string{"X-Edit-Lock-Token": lock.Token, "X-Edit-Lock-Version": lock.Version}
	}
	assertLocked := func(method, path, body string) {
		t.Helper()
		res := f.doAs(t, f.clerkToken, method, path, body, nil, http.StatusLocked)
		if res.Header().Get("Retry-After") == "" {
			t.Fatal("423 is missing Retry-After")
		}
	}
	release := func(token string) {
		t.Helper()
		f.do(t, http.MethodPost, web.APIPrefix+"/edit-locks/release", fmt.Sprintf(`{"token":%q}`, token), nil, http.StatusNoContent)
	}

	deposit, depositPath := create("deposits", `{"bank_account_id":1,"deposit_date":"2026-05-01","lines":[{"account_id":4,"amount_cents":10000}]}`)
	token, headers := acquire("deposits", deposit)
	assertLocked(http.MethodPost, depositPath+"/actions/post", "")
	f.do(t, http.MethodPost, depositPath+"/actions/post", "", headers, http.StatusOK)
	assertLocked(http.MethodPost, depositPath+"/actions/void", "")
	release(token)
	f.doAs(t, f.clerkToken, http.MethodPost, depositPath+"/actions/void", "", nil, http.StatusOK)

	cheque, chequePath := create("cheques", `{"bank_account_id":1,"payee_name":"Vendor","cheque_no":"500","cheque_date":"2026-05-02","lines":[{"account_id":5,"amount_cents":500}]}`)
	token, headers = acquire("cheques", cheque)
	assertLocked(http.MethodPost, chequePath+"/actions/post", "")
	f.do(t, http.MethodPost, chequePath+"/actions/post", "", headers, http.StatusOK)
	assertLocked(http.MethodPost, chequePath+"/actions/void", "")
	release(token)
	f.doAs(t, f.clerkToken, http.MethodPost, chequePath+"/actions/void", "", nil, http.StatusOK)

	asset, assetPath := create("assets", `{"name":"Desk","asset_account_id":2,"accum_depreciation_account_id":3,"depreciation_expense_account_id":5,"acquired_date":"2026-05-01","cost_cents":12000,"useful_life_months":12}`)
	token, headers = acquire("assets", asset)
	depreciation := `{"period":"2026-05"}`
	disposal := `{"disposal_date":"2026-05-31","proceeds_cents":0,"gain_loss_account_id":5}`
	assertLocked(http.MethodPost, assetPath+"/actions/depreciate", depreciation)
	assertLocked(http.MethodPost, assetPath+"/actions/dispose", disposal)
	f.do(t, http.MethodPost, assetPath+"/actions/depreciate", depreciation, headers, http.StatusOK)
	release(token)
	f.doAs(t, f.clerkToken, http.MethodPost, assetPath+"/actions/dispose", disposal, nil, http.StatusOK)

	templateBody := `{"name":"Template","lines":[{"account_id":1,"debit":"12.30"},{"account_id":4,"credit":"12.30"}]}`
	template, templatePath := create("journal-entry-templates", templateBody)
	token, headers = acquire("journal_entry_templates", template)
	assertLocked(http.MethodPut, templatePath, templateBody)
	assertLocked(http.MethodDelete, templatePath, "")
	f.do(t, http.MethodPut, templatePath, templateBody, headers, http.StatusOK)
	release(token)
	f.doAs(t, f.clerkToken, http.MethodDelete, templatePath, "", nil, http.StatusNoContent)
}
