package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestStaffExpenseEditLockGuardsHTTPAndLeavesServiceWrites(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 1001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 1002, "6000", "Supplies", "expense", "expense", "debit", "")
	holderUser, holderTok := env.createStaffMember(env.company, "Pat Purchasing", "pat-expense@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	_, otherTok := env.createStaffMember(env.company, "Quinn Purchasing", "quinn-expense@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})

	const base = web.APIPrefix + "/companies/juniper-co/expenses"
	const body = `{"payment_account_id":1001,"expense_date":"2026-02-01","reference":"Supplies","payee_name":"Office Store","lines":[{"account_id":1002,"amount_cents":425}]}`
	resp := env.doJSON(http.MethodPost, base, body, holderTok, http.StatusCreated)
	var created struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.RecordID == "" {
		t.Fatal("create response omitted record_id")
	}
	path := base + "/" + strconv.FormatInt(created.ID, 10)

	mgr := editlock.New(env.policy, nil)
	lease, err := mgr.Acquire(env.app, holderUser.Id, env.company.Id, editlock.ResourceExpenses, created.RecordID, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire = %+v err=%v", lease, err)
	}
	headers := map[string]string{
		"X-Edit-Lock-Token":   lease.Token,
		"X-Edit-Lock-Version": lease.Version,
	}

	blocked := env.doJSONHeaders(http.MethodPut, path, strings.Replace(body, "425", "500", 1), otherTok, nil, http.StatusLocked)
	if !strings.Contains(blocked.Body.String(), "Pat Purchasing") || blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected named 423, got %s", blocked.Body)
	}
	env.doJSONHeaders(http.MethodPost, path+"/actions/post", "{}", otherTok, nil, http.StatusLocked)
	env.doJSONHeaders(http.MethodDelete, path, "", otherTok, nil, http.StatusLocked)
	env.doJSONHeaders(http.MethodPut, path, strings.Replace(body, "425", "500", 1), otherTok, map[string]string{
		"X-Edit-Lock-Token": lease.Token,
	}, http.StatusConflict)

	detail := env.doJSON(http.MethodGet, path, "", otherTok, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"can_take_over":false`) || !strings.Contains(detail.Body.String(), "Pat Purchasing") {
		t.Fatalf("custom viewer banner = %s", detail.Body)
	}
	ownerDetail := env.doJSON(http.MethodGet, path, "", env.ownerTok, http.StatusOK)
	if !strings.Contains(ownerDetail.Body.String(), `"can_take_over":true`) {
		t.Fatalf("owner banner = %s", ownerDetail.Body)
	}

	updatedBody := strings.Replace(body, "425", "500", 1)
	saved := env.doJSONHeaders(http.MethodPut, path, updatedBody, holderTok, withIdempotency(headers, "save-expense-1"), http.StatusOK)
	var savedResult ledger.ExpenseResult
	if err := json.Unmarshal(saved.Body.Bytes(), &savedResult); err != nil || savedResult.AmountCents != 500 || savedResult.Replayed {
		t.Fatalf("holder save = %s err=%v", saved.Body, err)
	}
	if err := mgr.Release(env.app, holderUser.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	replay := env.doJSONHeaders(http.MethodPut, path, updatedBody, holderTok, withIdempotency(headers, "save-expense-1"), http.StatusOK)
	var replayed ledger.ExpenseResult
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil || !replayed.Replayed || replayed.AmountCents != 500 {
		t.Fatalf("released-token replay = %s err=%v", replay.Body, err)
	}
	if err := mgr.Touch(env.app, env.company.Id, editlock.ResourceExpenses, created.RecordID); err != nil {
		t.Fatal(err)
	}
	stale := env.doJSONHeaders(http.MethodPut, path, strings.Replace(body, "425", "700", 1), holderTok, headers, http.StatusConflict)
	if !strings.Contains(stale.Body.String(), "changed") && !strings.Contains(stale.Body.String(), "Reload") {
		t.Fatalf("stale save = %s", stale.Body)
	}

	// A released lease must not block a show-page post, and a direct service
	// write must ignore a live lease. Bank-statement recording uses the service
	// primitives and never this HTTP hook.
	env.doJSONHeaders(http.MethodPost, path+"/actions/post", "{}", otherTok, nil, http.StatusOK)
	second := env.doJSON(http.MethodPost, base, body, otherTok, http.StatusCreated)
	var secondCreated struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &secondCreated); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Acquire(env.app, holderUser.Id, env.company.Id, editlock.ResourceExpenses, secondCreated.RecordID, false); err != nil {
		t.Fatal(err)
	}
	direct, err := env.service.SaveExpense(context.Background(), env.actor, env.company.Id, ledger.ExpenseInput{
		ID:               secondCreated.ID,
		PaymentAccountID: 1001,
		ExpenseDate:      "2026-02-01",
		PayeeName:        "Office Store",
		Reference:        "Supplies",
		Lines:            []ledger.ExpenseLineInput{{AccountID: 1002, AmountCents: 800}},
	})
	if err != nil || direct.AmountCents != 800 {
		t.Fatalf("service write while leased = %+v err=%v", direct, err)
	}
}

func (e *bankRecTestEnv) doJSONHeaders(method, path, body, token string, headers map[string]string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func withIdempotency(headers map[string]string, key string) map[string]string {
	out := map[string]string{"Idempotency-Key": key}
	for name, value := range headers {
		out[name] = value
	}
	return out
}

func TestStaffExpenseDeleteAndVoidRespectHolder(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 1001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 1002, "6000", "Supplies", "expense", "expense", "debit", "")
	holder, holderTok := env.createStaffMember(env.company, "Pat Purchasing", "pat-void@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	_, otherTok := env.createStaffMember(env.company, "Quinn Purchasing", "quinn-void@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	const base = web.APIPrefix + "/companies/juniper-co/expenses"
	const body = `{"payment_account_id":1001,"expense_date":"2026-02-01","payee_name":"Office Store","lines":[{"account_id":1002,"amount_cents":425}]}`
	createKey := map[string]string{"Idempotency-Key": "create-then-delete"}
	resp := env.doJSONHeaders(http.MethodPost, base, body, holderTok, createKey, http.StatusCreated)
	var created struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	path := base + "/" + strconv.FormatInt(created.ID, 10)
	mgr := editlock.New(env.policy, nil)
	lease, err := mgr.Acquire(env.app, holder.Id, env.company.Id, editlock.ResourceExpenses, created.RecordID, false)
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"X-Edit-Lock-Token": lease.Token, "X-Edit-Lock-Version": lease.Version}
	env.doJSONHeaders(http.MethodDelete, path, "", otherTok, nil, http.StatusLocked)
	env.doJSONHeaders(http.MethodDelete, path, "", holderTok, headers, http.StatusNoContent)
	if _, err := env.app.FindRecordById(ledger.CollectionExpenses, created.RecordID); err == nil {
		t.Fatal("holder delete left the expense")
	}
	rows, err := env.app.FindRecordsByFilter(editlock.Collection, "record_id = {:id}", "", 1, 0, dbx.Params{"id": created.RecordID})
	if err != nil || len(rows) != 1 || rows[0].GetString("version") != lease.Version {
		t.Fatalf("delete finish rows=%v err=%v", rows, err)
	}

	replay := env.doJSONHeaders(http.MethodPost, base, body, holderTok, createKey, http.StatusCreated)
	var receipt ledger.ExpenseResult
	if err := json.Unmarshal(replay.Body.Bytes(), &receipt); err != nil || receipt.ID != created.ID || !receipt.Replayed {
		t.Fatalf("replay after delete = %s, err=%v", replay.Body, err)
	}
	env.doJSON(http.MethodGet, path, "", holderTok, http.StatusNotFound)

	postedResp := env.doJSON(http.MethodPost, base, body, otherTok, http.StatusCreated)
	var posted struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
	}
	if err := json.Unmarshal(postedResp.Body.Bytes(), &posted); err != nil {
		t.Fatal(err)
	}
	postedPath := base + "/" + strconv.FormatInt(posted.ID, 10)
	env.doJSON(http.MethodPost, postedPath+"/actions/post", "{}", otherTok, http.StatusOK)
	voidLease, err := mgr.Acquire(env.app, holder.Id, env.company.Id, editlock.ResourceExpenses, posted.RecordID, false)
	if err != nil {
		t.Fatal(err)
	}
	env.doJSONHeaders(http.MethodPost, postedPath+"/actions/void", `{"void_date":"2026-02-02"}`, otherTok, nil, http.StatusLocked)
	env.doJSONHeaders(http.MethodPost, postedPath+"/actions/void", `{"void_date":"2026-02-02"}`, holderTok, map[string]string{
		"X-Edit-Lock-Token": voidLease.Token, "X-Edit-Lock-Version": voidLease.Version,
	}, http.StatusOK)
}
