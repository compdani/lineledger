package postingtest

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOnboardingTipsDismissAndRestartWithinCompany(t *testing.T) {
	env := newPersonalEnv(t)
	env.stepUp(t)
	created := env.json(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Tips Company","region":"WA","start_mode":"fresh"}`, env.token, http.StatusCreated)
	other := env.json(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Separate Tips Company","region":"WA","start_mode":"fresh"}`, env.token, http.StatusCreated)
	id, slug := created["id"].(string), created["slug"].(string)
	base := "/api/lineledger/companies/" + slug
	dashboard := base + "/dashboard"
	action := dashboard + "/actions/onboarding"
	restart := base + "/settings/restart-onboarding"
	_, unrelated := env.addStaff(t, other["id"].(string), "unrelated-tips@example.test", "owner", nil)
	_, member := env.addStaff(t, id, "ordinary-tips@example.test", "accountant", nil)
	_, admin := env.addStaff(t, id, "admin-tips@example.test", "admin", nil)
	for _, token := range []string{unrelated, member, admin} {
		recordCompanyStepUp(t, env.app, token)
	}

	env.do(t, http.MethodPut, action, `{"dismiss":true}`, unrelated, http.StatusNotFound)
	env.do(t, http.MethodPut, action, `{"tip":"not-a-tip","completed":true}`, env.token, http.StatusBadRequest)
	progress := env.json(t, http.MethodPut, action, `{"tip":"customize-sidebar","completed":true}`, member, http.StatusOK)
	if fmt.Sprint(progress["completed"]) != "[customize-sidebar]" {
		t.Fatalf("completion not saved: %+v", progress)
	}
	dismissed := env.json(t, http.MethodPut, action, `{"dismiss":true}`, env.token, http.StatusOK)
	if dismissed["dismissed"] != true {
		t.Fatalf("tips not dismissed: %+v", dismissed)
	}

	record, err := env.app.FindRecordById("companies", id)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"expected_updated":%q}`, record.GetString("updated"))
	env.do(t, http.MethodPost, restart, body, unrelated, http.StatusNotFound)
	env.do(t, http.MethodPost, restart, body, member, http.StatusForbidden)
	env.do(t, http.MethodPost, restart, `{"expected_updated":"old"}`, env.token, http.StatusConflict)
	env.do(t, http.MethodPost, restart, body, admin, http.StatusOK)
	state := env.json(t, http.MethodGet, dashboard, "", env.token, http.StatusOK)["onboarding"].(map[string]any)
	if state["enabled"] != true || state["dismissed"] != false || fmt.Sprint(state["completed"]) != "[]" {
		t.Fatalf("tips did not reset: %+v", state)
	}
	foreign, err := env.app.FindRecordById("companies", other["id"].(string))
	if err != nil || foreign.GetString("updated") != other["updated"] {
		t.Fatalf("unrelated company changed: %v", err)
	}
}
