package pbproof

import (
	"net/http"
	"net/url"
	"sort"
	"testing"
)

func TestTenantRulesListViewModelExpandAndProtectedFiles(t *testing.T) {
	env := newProofEnv(t)

	alice := env.createStaff("alice.access@example.test", true, true)
	bob := env.createStaff("bob.access@example.test", true, true)

	companyA := env.createCompany("Company A", alice)
	companyB := env.createCompany("Company B", bob)
	membershipA := env.createMembership(companyA, alice, "owner", true)
	env.createMembership(companyB, bob, "owner", true)

	docA1 := env.createDocument(companyA, "A invoice one", 100, "content A1")
	docA2 := env.createDocument(companyA, "A invoice two", 200, "content A2")
	docB1 := env.createDocument(companyB, "B invoice one", 300, "content B1")

	// Alice owns a note that points at Company B. The note is viewable by Alice,
	// but the expanded Company B must be filtered by Company B's view rule.
	noteCrossTenant := env.createNote(alice, companyB, "cross-tenant note")
	noteOwnTenant := env.createNote(alice, companyA, "own-tenant note")

	aliceToken := env.signInStaff(t, alice.Email())
	bobToken := env.signInStaff(t, bob.Email())

	t.Run("list", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice document list")
		wantA := []string{docA1.Id, docA2.Id}
		sort.Strings(wantA)
		if got := sortedIDs(t, res); !equalStrings(got, wantA) {
			t.Fatalf("alice list ids = %v, want %v", got, wantA)
		}
		if total := res.json(t)["totalItems"].(float64); total != 2 {
			t.Fatalf("alice totalItems = %v, want 2", total)
		}

		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100", nil, bobToken)
		env.expectStatus(t, res, http.StatusOK, "bob document list")
		if got := sortedIDs(t, res); !equalStrings(got, []string{docB1.Id}) {
			t.Fatalf("bob list ids = %v, want %v", got, []string{docB1.Id})
		}

		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100", nil, "")
		env.expectStatus(t, res, http.StatusOK, "guest document list")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("guest totalItems = %v, want 0", total)
		}

		// A client filter cannot exceed the tenant rule.
		filter := url.QueryEscape(`company="` + companyB.Id + `"`)
		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100&filter="+filter, nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice filtered foreign tenant")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("alice cross-tenant filter leaked %v rows", total)
		}

		// Relation traversal in a client filter is also constrained by the rule.
		filter = url.QueryEscape(`company.name ~ "Company B"`)
		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100&filter="+filter, nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice relation filter foreign tenant")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("alice relation filter leaked %v rows", total)
		}
	})

	t.Run("view", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice view own document")

		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, bobToken)
		env.expectStatus(t, res, http.StatusNotFound, "bob view foreign document")

		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "guest view document")
	})

	t.Run("expand", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id+"?expand=company", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice expand own company")
		expand := recordExpand(t, res)
		if _, ok := expand["company"].(map[string]any); !ok {
			t.Fatalf("expected company expansion for authorized record: %#v", expand)
		}

		res = env.do(http.MethodGet, "/api/collections/"+notesCollection+"/records/"+noteOwnTenant.Id+"?expand=company", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice expand authorized note company")
		if _, ok := recordExpand(t, res)["company"].(map[string]any); !ok {
			t.Fatalf("expected authorized note company expansion")
		}

		res = env.do(http.MethodGet, "/api/collections/"+notesCollection+"/records/"+noteCrossTenant.Id+"?expand=company", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice expand foreign note company")
		if company, ok := recordExpand(t, res)["company"]; ok && company != nil {
			t.Fatalf("cross-tenant expansion leaked company %#v", company)
		}
	})

	t.Run("protected files", func(t *testing.T) {
		aliceFileToken := env.fileToken(t, aliceToken)
		bobFileToken := env.fileToken(t, bobToken)
		fileName := docA1.GetString("attachment")
		if fileName == "" {
			t.Fatal("document has no attachment")
		}
		filePath := "/api/files/" + documentsCollection + "/" + docA1.Id + "/" + fileName

		res := env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusOK, "alice download own protected file")
		if string(res.body) != "content A1" {
			t.Fatalf("unexpected file content %q", string(res.body))
		}

		res = env.do(http.MethodGet, filePath+"?token="+bobFileToken, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "bob download foreign protected file")

		res = env.do(http.MethodGet, filePath, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "guest download protected file")

		res = env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusOK, "alice repeat protected file download")
	})

	t.Run("membership revocation is live", func(t *testing.T) {
		aliceFileToken := env.fileToken(t, aliceToken)
		fileName := docA1.GetString("attachment")
		filePath := "/api/files/" + documentsCollection + "/" + docA1.Id + "/" + fileName

		companyA.Set("members", []string{})
		if err := env.app.Save(companyA); err != nil {
			t.Fatalf("remove alice from company: %v", err)
		}
		membershipA.Set("active", false)
		if err := env.app.Save(membershipA); err != nil {
			t.Fatalf("deactivate alice membership row: %v", err)
		}

		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice list after membership removal")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("alice still saw %v documents after removal", total)
		}

		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, aliceToken)
		env.expectStatus(t, res, http.StatusNotFound, "alice view after membership removal")

		res = env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "alice protected file after membership removal")

		// Restore membership and prove access returns without a new token.
		companyA.Set("members", []string{alice.Id})
		if err := env.app.Save(companyA); err != nil {
			t.Fatalf("restore alice membership: %v", err)
		}
		membershipA.Set("active", true)
		if err := env.app.Save(membershipA); err != nil {
			t.Fatalf("reactivate alice membership row: %v", err)
		}
		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice view after membership restore")
	})

	t.Run("deactivation blocks existing tokens", func(t *testing.T) {
		aliceFileToken := env.fileToken(t, aliceToken)
		fileName := docA1.GetString("attachment")
		filePath := "/api/files/" + documentsCollection + "/" + docA1.Id + "/" + fileName

		current, err := env.app.FindRecordById(staffCollection, alice.Id)
		if err != nil {
			t.Fatal(err)
		}
		current.Set("active", false)
		if err := env.app.Save(current); err != nil {
			t.Fatalf("deactivate alice: %v", err)
		}

		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=100", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice list while deactivated")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("deactivated alice still saw %v documents", total)
		}
		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, aliceToken)
		env.expectStatus(t, res, http.StatusNotFound, "alice view while deactivated")
		res = env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "alice protected file while deactivated")

		current.Set("active", true)
		if err := env.app.Save(current); err != nil {
			t.Fatalf("reactivate alice: %v", err)
		}
	})

	t.Run("membership join only exposes own rows", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+membersCollection+"/records?perPage=100", nil, aliceToken)
		env.expectStatus(t, res, http.StatusOK, "alice membership list")
		items, _ := res.json(t)["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("alice saw %d membership rows, want 1: %s", len(items), string(res.body))
		}
		row := items[0].(map[string]any)
		if row["user"] != alice.Id || row["company"] != companyA.Id {
			t.Fatalf("alice saw an unexpected membership row: %#v", row)
		}
	})

	t.Run("file token follows tokenKey rotation", func(t *testing.T) {
		aliceFileToken := env.fileToken(t, aliceToken)
		fileName := docA1.GetString("attachment")
		filePath := "/api/files/" + documentsCollection + "/" + docA1.Id + "/" + fileName

		res := env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusOK, "file token before rotation")

		current, err := env.app.FindRecordById(staffCollection, alice.Id)
		if err != nil {
			t.Fatal(err)
		}
		current.RefreshTokenKey()
		if err := env.app.Save(current); err != nil {
			t.Fatalf("rotate alice tokenKey: %v", err)
		}

		res = env.do(http.MethodGet, filePath+"?token="+aliceFileToken, nil, "")
		env.expectStatus(t, res, http.StatusNotFound, "file token after tokenKey rotation")
		res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA1.Id, nil, aliceToken)
		env.expectStatus(t, res, http.StatusUnauthorized, "auth token after tokenKey rotation")
	})
}

func TestNativeWriteLocksAndTokenCollectionConfusion(t *testing.T) {
	env := newProofEnv(t)

	alice := env.createStaff("alice.locks@example.test", true, true)
	companyA := env.createCompany("Company A", alice)
	docA := env.createDocument(companyA, "Locked document", 100, "locked")

	aliceToken := env.signInStaff(t, alice.Email())
	portal := env.createPortalAccount("portal.locks@example.test", true, true, true)
	portalToken := env.signInPortal(t, portal.Email())

	// Documents are server-write-only: native create/update/delete stay locked.
	res := env.do(http.MethodPost, "/api/collections/"+documentsCollection+"/records", map[string]any{
		"company": companyA.Id,
		"title":   "forged",
	}, aliceToken)
	env.expectStatus(t, res, http.StatusForbidden, "native document create locked")

	res = env.do(http.MethodPatch, "/api/collections/"+documentsCollection+"/records/"+docA.Id, map[string]any{
		"title": "forged",
	}, aliceToken)
	env.expectStatus(t, res, http.StatusForbidden, "native document update locked")

	// Staff records also keep self-service update locked.
	res = env.do(http.MethodPatch, "/api/collections/"+staffCollection+"/records/"+alice.Id, map[string]any{
		"name": "forged",
	}, aliceToken)
	env.expectStatus(t, res, http.StatusForbidden, "native staff update locked")

	// A portal token cannot impersonate staff in a tenant rule.
	res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records/"+docA.Id, nil, portalToken)
	env.expectStatus(t, res, http.StatusNotFound, "portal token view staff tenant document")
}

// ---------------------------------------------------------------------------
// Small JSON helpers
// ---------------------------------------------------------------------------

func sortedIDs(t *testing.T, res httpResult) []string {
	t.Helper()
	body := res.json(t)
	items, _ := body["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("unexpected list item: %#v", raw)
		}
		ids = append(ids, item["id"].(string))
	}
	sort.Strings(ids)
	return ids
}

func recordExpand(t *testing.T, res httpResult) map[string]any {
	t.Helper()
	record := res.json(t)
	expand, _ := record["expand"].(map[string]any)
	return expand
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
