package postingtest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
	"github.com/compdani/lineledger/internal/web"
)

// Every part of the QuickBooks import needs both Settings and Accounting.
func TestQuickBooksImportNeedsSettingsAndAccounting(t *testing.T) {
	e := newParityEnv(t)
	router := e.router
	mux := e.mux
	web.RegisterQuickBooksControlAccounts(router, e.policy, e.service)
	web.RegisterQuickBooksSubledgers(router, e.policy, e.service)
	web.RegisterQuickBooksReplay(router, e.policy, e.service)
	web.RegisterQuickBooksJobs(router, e.policy, e.service)
	web.RegisterQuickBooksTrialBalance(router, e.policy, e.service)
	web.RegisterProtectedFileRoutes(router, e.policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	member := func(name string, sections ...auth.Section) (*core.Record, string) {
		values := make([]string, len(sections))
		for i, section := range sections {
			values[i] = string(section)
		}
		user, token := e.member(e.company, name, "qb-"+name+"@example.test", auth.RoleCustom, values)
		recordCompanyStepUp(t, e.app, token)
		return user, token
	}
	settings, settingsTok := member("settings", auth.SectionSettings)
	accounting, accountingTok := member("accounting", auth.SectionAccounting)
	both, bothTok := member("both", auth.SectionSettings, auth.SectionAccounting)

	base := web.APIPrefix + "/companies/parity-co/import-from-quickbooks"
	routes := [][2]string{
		{"GET", "/run"}, {"POST", "/run/step"}, {"POST", "/run/skip"}, {"POST", "/run/finalize"}, {"POST", "/run/abandon"}, {"POST", "/run/rollback"},
		{"POST", "/uploads"}, {"GET", "/uploads"}, {"GET", "/uploads/aaaaaaaaaaaaaaa"},
		{"POST", "/chart/preview"}, {"POST", "/chart/commit"}, {"GET", "/control-accounts"}, {"PUT", "/control-accounts"},
		{"POST", "/customers/preview"}, {"POST", "/vendors/commit"}, {"POST", "/items/preview"}, {"POST", "/open-invoices/preview"}, {"POST", "/open-bills/preview"},
		{"POST", "/inventory-opening/preview"}, {"POST", "/fixed-assets/preview"}, {"POST", "/backfill-control-contacts"},
		{"POST", "/general-ledger/preview"}, {"POST", "/general-ledger/commit"}, {"POST", "/general-ledger/jobs"}, {"GET", "/general-ledger/jobs/aaaaaaaaaaaaaaa"},
		{"POST", "/general-ledger/jobs/aaaaaaaaaaaaaaa/cancel"}, {"POST", "/trial-balance/preview"}, {"GET", "/templates/customers"},
	}
	try := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res
	}
	routes = append(routes, [2]string{"GET", "FILE"})
	for _, route := range routes {
		path := base + route[1]
		if route[1] == "FILE" {
			path = web.APIPrefix + "/companies/parity-co/protected-files/" + ledger.CollectionQuickBooksUploads + "/aaaaaaaaaaaaaaa"
		}
		for name, token := range map[string]string{"settings": settingsTok, "accounting": accountingTok} {
			if res := try(route[0], path, token); res.Code != http.StatusForbidden {
				t.Errorf("%s %s as %s only = %d: %s", route[0], path, name, res.Code, res.Body)
			}
		}
		if res := try(route[0], path, bothTok); res.Code == http.StatusForbidden || res.Code == http.StatusUnauthorized || res.Code >= 500 {
			t.Errorf("%s %s with both = %d: %s", route[0], path, res.Code, res.Body)
		}
	}

	// The services refuse a one-section member without the route's help.
	for _, user := range []*core.Record{settings, accounting, both} {
		actor, err := e.policy.ResolvePrincipal(e.app, user)
		if err != nil {
			t.Fatal(err)
		}
		_, chartErr := e.service.PreviewQuickBooksChart(t.Context(), actor, e.company.Id, quickbooks.Chart{})
		_, itemsErr := e.service.PreviewQuickBooksItems(t.Context(), actor, e.company.Id, quickbooks.ItemsFile{})
		_, controlErr := e.service.GetQuickBooksControlAccounts(t.Context(), actor, e.company.Id)
		_, replayErr := e.service.PreviewQuickBooksReplay(t.Context(), actor, e.company.Id, nil, ledger.QuickBooksReplayOptions{})
		for name, err := range map[string]error{"chart": chartErr, "items": itemsErr, "control accounts": controlErr, "replay": replayErr} {
			if refused := errors.Is(err, access.ErrSectionForbidden); refused != (user.Id != both.Id) {
				t.Errorf("%s service as %s = %v", name, user.GetString("name"), err)
			}
		}
	}
}
