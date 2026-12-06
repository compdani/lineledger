package postingtest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

func TestDocumentFoldersUploadRenameMoveShareDeleteAndDownload(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"

	created := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"Incorporation"}`, env.ownerTok, http.StatusCreated))
	folderID := int64(created["id"].(float64))
	if created["name"] != "Incorporation" || created["shared"] != false {
		t.Fatalf("created folder = %v", created)
	}

	list := readJSONBody[struct {
		Items []map[string]any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents", "", env.ownerTok, http.StatusOK))
	if len(list.Items) != 1 || int64(list.Items[0]["id"].(float64)) != folderID {
		t.Fatalf("folder list = %+v", list.Items)
	}

	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", env.ownerTok,
		map[string][]byte{"articles.pdf": []byte("%PDF-1.4 incorporation")}, http.StatusCreated)

	detail := readJSONBody[struct {
		Folder struct {
			ID        float64 `json:"id"`
			Name      string  `json:"name"`
			FileCount int     `json:"file_count"`
		} `json:"folder"`
		Files []struct {
			ID               string `json:"id"`
			OriginalFilename string `json:"original_filename"`
			MimeType         string `json:"mime_type"`
			InlineViewable   bool   `json:"inline_viewable"`
		} `json:"files"`
		CanManage bool `json:"can_manage"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/folders/"+docItoa(folderID), "", env.ownerTok, http.StatusOK))
	if detail.Folder.FileCount != 1 || len(detail.Files) != 1 || detail.Files[0].OriginalFilename != "articles.pdf" ||
		detail.Files[0].MimeType != "application/pdf" || !detail.Files[0].InlineViewable || !detail.CanManage {
		t.Fatalf("folder detail = %+v", detail)
	}

	response, body := downloadAttachment(t, env, env.ownerTok, detail.Files[0].ID)
	if response.StatusCode != http.StatusOK || string(body) != "%PDF-1.4 incorporation" {
		t.Fatalf("download status=%d body=%q", response.StatusCode, body)
	}
	if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download headers = %v", response.Header)
	}
	inlineReq := httptest.NewRequest(http.MethodGet, base+"/attachments/"+detail.Files[0].ID+"/download?inline=1", nil)
	inlineReq.Header.Set("Authorization", "Bearer "+env.ownerTok)
	inlineRec := httptest.NewRecorder()
	env.mux.ServeHTTP(inlineRec, inlineReq)
	if inlineRec.Code != http.StatusOK || !strings.Contains(inlineRec.Header().Get("Content-Disposition"), "inline") ||
		inlineRec.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("inline download status=%d headers=%v", inlineRec.Code, inlineRec.Header())
	}

	// Rename the file and set its description; the blob keeps its bytes and path.
	updatedFile := readJSONBody[map[string]any](t, env.doJSON(http.MethodPut,
		base+"/documents/folders/"+docItoa(folderID)+"/files/"+detail.Files[0].ID,
		`{"original_filename":"Articles of Incorporation.pdf","description":"Filed with the state."}`,
		env.ownerTok, http.StatusOK))
	if updatedFile["original_filename"] != "Articles of Incorporation.pdf" || updatedFile["description"] != "Filed with the state." {
		t.Fatalf("updated file = %+v", updatedFile)
	}

	// Rename and move under a second folder; the stored file does not move.
	parent := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"Legal"}`, env.ownerTok, http.StatusCreated))
	parentID := int64(parent["id"].(float64))
	renamed := readJSONBody[map[string]any](t, env.doJSON(http.MethodPut, base+"/documents/folders/"+docItoa(folderID),
		`{"name":"Corporate","parent_id":`+docItoa(parentID)+`}`, env.ownerTok, http.StatusOK))
	if renamed["name"] != "Corporate" || int64(renamed["parent_id"].(float64)) != parentID {
		t.Fatalf("renamed = %+v", renamed)
	}
	movedDetail := readJSONBody[struct {
		Breadcrumb []map[string]any `json:"breadcrumb"`
		Files      []struct {
			ID string `json:"id"`
		} `json:"files"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/folders/"+docItoa(folderID), "", env.ownerTok, http.StatusOK))
	if len(movedDetail.Breadcrumb) != 1 || movedDetail.Breadcrumb[0]["name"] != "Legal" || len(movedDetail.Files) != 1 {
		t.Fatalf("moved detail = %+v", movedDetail)
	}
	if response, body := downloadAttachment(t, env, env.ownerTok, detail.Files[0].ID); response.StatusCode != http.StatusOK ||
		string(body) != "%PDF-1.4 incorporation" {
		t.Fatalf("download after move status=%d body=%q", response.StatusCode, body)
	}

	// A cycle is refused and the folder stays where it was.
	env.doJSON(http.MethodPut, base+"/documents/folders/"+docItoa(parentID),
		`{"name":"Legal","parent_id":`+docItoa(folderID)+`}`, env.ownerTok, http.StatusUnprocessableEntity)

	// Delete recursively purges the file row and blob.
	env.doJSON(http.MethodDelete, base+"/documents/folders/"+docItoa(parentID), "", env.ownerTok, http.StatusNoContent)
	remaining, err := env.app.CountRecords("document_folders", dbx.HashExp{"company": env.company.Id, "deleted_at": ""})
	if err != nil || remaining != 0 {
		t.Fatalf("folders after delete = %d, %v", remaining, err)
	}
	attachments, err := env.app.CountRecords("attachments", dbx.HashExp{"company": env.company.Id})
	if err != nil || attachments != 0 {
		t.Fatalf("attachments after delete = %d, %v", attachments, err)
	}
}

func TestDocumentFolderAcceptsRepositoryOfficeAndTextTypes(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	folder := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"Records"}`, env.ownerTok, http.StatusCreated))
	folderID := int64(folder["id"].(float64))
	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", env.ownerTok,
		map[string][]byte{"notes.txt": []byte("plain text notes"), "ledger.csv": []byte("date,amount\n2026-01-01,5")},
		http.StatusCreated)
	list := readJSONBody[struct {
		Items []struct {
			OriginalFilename string `json:"original_filename"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, env.attachmentPath("document_folder", folderID), "", env.ownerTok, http.StatusOK))
	if len(list.Items) != 2 {
		t.Fatalf("repository uploads = %+v", list.Items)
	}
	// The same text type is not accepted by the generic transaction attachment
	// surface, which keeps Laravel's narrower AttachmentService list.
	customer := env.insertContact(700, "Acme Customer", false, false)
	invoice := env.saveRecord("invoices", map[string]any{
		"public_id": 700, "company": env.company.Id, "contact": customer.Id, "invoice_no": "INV-1",
		"invoice_date": "2026-06-01", "due_date": "2026-07-01", "status": "draft",
		"subtotal_cents": 100, "total_cents": 100,
	})
	env.uploadFiles(env.attachmentPath("invoice", int64(invoice.GetInt("public_id"))), "files", env.ownerTok,
		map[string][]byte{"notes.txt": []byte("plain text")}, http.StatusUnprocessableEntity)
}

func TestDocumentFolderPrivacyAndSectionGates(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	_, documentsTok := env.createStaff(env.company, "Dana Documents", "dana-docs@example.test", auth.RoleCustom, []string{"documents"})
	_, customersTok := env.createStaff(env.company, "Cara Customers", "cara-customers@example.test", auth.RoleCustom, []string{"customers"})

	folder := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"Private"}`, env.ownerTok, http.StatusCreated))
	folderID := int64(folder["id"].(float64))
	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", env.ownerTok,
		map[string][]byte{"secret.pdf": []byte("%PDF-1.4 secret")}, http.StatusCreated)
	list := readJSONBody[struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, env.attachmentPath("document_folder", folderID), "", env.ownerTok, http.StatusOK))
	if len(list.Items) != 1 {
		t.Fatalf("owner attachment list = %+v", list)
	}
	attachmentID := readJSONBody[struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, env.attachmentPath("document_folder", folderID), "", env.ownerTok, http.StatusOK)).Items[0].ID

	// A member without the Documents section cannot list, open or download.
	env.doJSON(http.MethodGet, base+"/documents", "", customersTok, http.StatusForbidden)
	env.doJSON(http.MethodGet, base+"/documents/folders/"+docItoa(folderID), "", customersTok, http.StatusForbidden)
	req := httptest.NewRequest(http.MethodGet, base+"/attachments/"+attachmentID+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+customersTok)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer section download status = %d", rec.Code)
	}

	// A Documents member who is not the creator or a viewer cannot see it.
	visible := readJSONBody[struct {
		Items []map[string]any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents", "", documentsTok, http.StatusOK))
	if len(visible.Items) != 0 {
		t.Fatalf("private folder leaked to a non-viewer: %+v", visible.Items)
	}
	env.doJSON(http.MethodGet, base+"/documents/folders/"+docItoa(folderID), "", documentsTok, http.StatusForbidden)
	req = httptest.NewRequest(http.MethodGet, base+"/attachments/"+attachmentID+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+documentsTok)
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-viewer download status = %d", rec.Code)
	}

	// Sharing grants view and download, but never management/upload.
	var membershipID string
	if err := env.app.DB().NewQuery("SELECT id FROM company_members WHERE company = {:company} AND user = " +
		"(SELECT id FROM users WHERE email = {:email})").
		Bind(dbx.Params{"company": env.company.Id, "email": "dana-docs@example.test"}).Row(&membershipID); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPut, base+"/documents/folders/"+docItoa(folderID),
		`{"name":"Private","viewer_members":["`+membershipID+`"]}`, env.ownerTok, http.StatusOK)
	visible = readJSONBody[struct {
		Items []map[string]any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents", "", documentsTok, http.StatusOK))
	if len(visible.Items) != 1 {
		t.Fatalf("shared folder missing from list: %+v", visible.Items)
	}
	env.doJSON(http.MethodGet, base+"/documents/folders/"+docItoa(folderID), "", documentsTok, http.StatusOK)
	response, _ := downloadAttachment(t, env, documentsTok, attachmentID)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("shared download status = %d", response.StatusCode)
	}
	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", documentsTok,
		map[string][]byte{"viewer.pdf": []byte("%PDF-1.4 viewer")}, http.StatusForbidden)
	env.doJSON(http.MethodPut, base+"/documents/folders/"+docItoa(folderID),
		`{"name":"Viewer renamed"}`, documentsTok, http.StatusForbidden)

	// The owner of another tenant cannot name this folder, even with its id.
	otherCompany, otherTok := newOtherCompany(t, env)
	foreignPath := "/api/lineledger/companies/" + otherCompany.GetString("slug") + "/documents/folders/" + docItoa(folderID)
	env.doJSON(http.MethodGet, foreignPath, "", otherTok, http.StatusNotFound)
	env.doJSON(http.MethodGet, base+"/documents/folders/999999", "", env.ownerTok, http.StatusNotFound)
}

func TestDocumentsInboxNeighbourRecordsStayIsolated(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	folder := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"Owned"}`, env.ownerTok, http.StatusCreated))
	folderID := int64(folder["id"].(float64))
	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", env.ownerTok,
		map[string][]byte{"owned.pdf": []byte("%PDF-1.4 owned")}, http.StatusCreated)
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"owned-receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)

	counts := addNeighbour(t, env.app, env.company)
	if counts["document_folders"] < 1 || counts["inbox_items"] < 1 || counts["attachments"] < 2 {
		t.Fatalf("neighbour copy counts = %+v", counts)
	}

	// The neighbour's LEAKED copies never appear in this company's lists, and its
	// copied public ids do not resolve under this tenant.
	folders := readJSONBody[struct {
		Items []map[string]any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents", "", env.ownerTok, http.StatusOK))
	for _, item := range folders.Items {
		if strings.HasPrefix(item["name"].(string), "LEAKED ") {
			t.Fatalf("neighbour folder leaked into the list: %v", item)
		}
	}
	inbox := readJSONBody[struct {
		Items []map[string]any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/inbox", "", env.ownerTok, http.StatusOK))
	for _, item := range inbox.Items {
		if strings.HasPrefix(item["original_filename"].(string), "LEAKED ") {
			t.Fatalf("neighbour inbox item leaked into the list: %v", item)
		}
	}
	env.doJSON(http.MethodGet, base+"/documents/folders/2", "", env.ownerTok, http.StatusNotFound)
	env.doJSON(http.MethodGet, base+"/inbox/2", "", env.ownerTok, http.StatusNotFound)
}

func newOtherCompany(t *testing.T, env *documentsInboxEnv) (*core.Record, string) {
	t.Helper()
	other := env.saveRecord("companies", map[string]any{
		"name": "Other US", "slug": "other-us", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	user, token := env.createStaff(other, "Olivia Other", "olivia-other@example.test", auth.RoleOwner, nil)
	_ = user
	return other, token
}

func docItoa(value int64) string {
	return strconv.FormatInt(value, 10)
}
