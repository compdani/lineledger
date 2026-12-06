package postingtest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
)

func TestInboxAttachmentDownloadIsSectionAndCompanyGated(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	_, inboxTok := env.createStaff(env.company, "Ivan Inbox", "ivan-download@example.test", auth.RoleCustom, []string{"inbox"})
	_, customersTok := env.createStaff(env.company, "Cara Customers", "cara-download@example.test", auth.RoleCustom, []string{"customers"})
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", inboxTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items, err := env.app.FindRecordsByFilter("inbox_items", "company = {:company}", "", 0, 0,
		map[string]any{"company": env.company.Id})
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %v, %v", items, err)
	}
	attachmentID := items[0].GetString("attachment")
	if attachmentID == "" {
		t.Fatal("staged attachment missing")
	}
	response, body := downloadAttachment(t, env, inboxTok, attachmentID)
	if response.StatusCode != http.StatusOK || string(body) != "%PDF-1.4 receipt" {
		t.Fatalf("inbox member download status=%d body=%q", response.StatusCode, body)
	}
	// A member without Inbox or Documents cannot read it.
	request := httptest.NewRequest(http.MethodGet, base+"/attachments/"+attachmentID+"/download", nil)
	request.Header.Set("Authorization", "Bearer "+customersTok)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, request)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer download status = %d", rec.Code)
	}
	// Another company cannot name the attachment by id.
	other, otherTok := newOtherCompany(t, env)
	request = httptest.NewRequest(http.MethodGet,
		"/api/lineledger/companies/"+other.GetString("slug")+"/attachments/"+attachmentID+"/download", nil)
	request.Header.Set("Authorization", "Bearer "+otherTok)
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, request)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign attachment download status = %d", rec.Code)
	}
	// The generic attachment list for an inbox item follows the same rule.
	env.doJSON(http.MethodGet, env.attachmentPath("inbox_item", int64(items[0].GetInt("public_id"))), "", inboxTok, http.StatusOK)
	env.doJSON(http.MethodGet, env.attachmentPath("inbox_item", int64(items[0].GetInt("public_id"))), "", customersTok, http.StatusForbidden)
}
