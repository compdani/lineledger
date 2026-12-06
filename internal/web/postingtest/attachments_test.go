package postingtest

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type attachmentRow struct {
	ID               string `json:"id"`
	RecordID         string `json:"record_id"`
	DocumentType     string `json:"document_type"`
	DocumentID       int64  `json:"document_id"`
	OriginalFilename string `json:"original_filename"`
	MimeType         string `json:"mime_type"`
	SizeBytes        int64  `json:"size_bytes"`
}

type attachmentList struct {
	Items []attachmentRow `json:"items"`
}

// TestStaffDocumentAttachments mirrors Laravel's invoice, bill, journal-entry
// and reconciliation attachment features through the Go staff surface:
// upload/list/download/delete, the extension and content checks, the section
// gate (including Documents download fallback), soft-deleted documents and
// the protected /api/files route.
func TestStaffDocumentAttachments(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	policy.Register(app)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterAttachmentRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Attachment Co", "slug": "attachment-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Attachment Co", "slug": "other-attachment", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	owner := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Attachment Owner", "email": "attachment-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": other.Id, "user": owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	accounting := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Accounting Member", "email": "attachment-accounting@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": accounting.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionAccounting)}, "active": true,
	})
	documents := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Documents Member", "email": "attachment-documents@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": documents.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionDocuments)}, "active": true,
	})
	employees := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Employees Member", "email": "attachment-employees@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": employees.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionEmployees)}, "active": true,
	})
	for _, user := range []*core.Record{owner, accounting, documents, employees} {
		for _, doc := range policy.Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version,
				"accepted_at": time.Now().UTC(),
			})
		}
	}
	token := func(record *core.Record) string {
		t.Helper()
		value, err := record.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ownerToken, accountingToken, documentsToken, employeesToken := token(owner), token(accounting), token(documents), token(employees)

	contact := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 5001, "display_name": "Attachments Inc",
		"is_customer": true, "is_vendor": true, "is_employee": true, "is_active": true, "deleted_at": "",
	})
	account := saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 5002, "code": "1000", "name": "Bank",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "invoices", map[string]any{
		"company": company.Id, "public_id": 5101, "contact": contact.Id,
		"invoice_no": "INV-ATT-1", "invoice_date": "2026-05-01", "due_date": "2026-05-31",
		"status": "draft", "subtotal_cents": 0, "tax_cents": 0, "total_cents": 0, "amount_paid_cents": 0,
	})
	softDeletedInvoice := saveJournalRouteRecord(t, app, "invoices", map[string]any{
		"company": company.Id, "public_id": 5102, "contact": contact.Id,
		"invoice_no": "INV-ATT-2", "invoice_date": "2026-05-02", "due_date": "2026-06-01",
		"status": "draft", "subtotal_cents": 0, "tax_cents": 0, "total_cents": 0, "amount_paid_cents": 0,
	})
	saveJournalRouteRecord(t, app, "bills", map[string]any{
		"company": company.Id, "public_id": 5201, "contact": contact.Id,
		"bill_type": "vendor", "bill_no": "BILL-ATT-1", "bill_date": "2026-05-01",
		"due_date": "2026-05-31", "status": "draft", "subtotal_cents": 0, "tax_cents": 0,
		"total_cents": 0, "amount_paid_cents": 0,
	})
	saveJournalRouteRecord(t, app, "bills", map[string]any{
		"company": company.Id, "public_id": 5202, "contact": contact.Id,
		"bill_type": "employee_reimbursement", "bill_no": "REIMB-ATT-1", "bill_date": "2026-05-01",
		"due_date": "2026-05-31", "status": "draft", "subtotal_cents": 0, "tax_cents": 0,
		"total_cents": 0, "amount_paid_cents": 0,
	})
	saveJournalRouteRecord(t, app, "journal_entries", map[string]any{
		"company": company.Id, "public_id": 5301, "entry_no": "JE-ATT-1",
		"entry_date": "2026-05-01", "revision": 1, "is_posted": true,
	})
	saveJournalRouteRecord(t, app, "bank_reconciliations", map[string]any{
		"company": company.Id, "public_id": 5401, "account": account.Id,
		"statement_date": "2026-05-31", "beginning_balance_cents": 0,
		"ending_balance_cents": 0, "status": "completed",
	})
	asset := saveJournalRouteRecord(t, app, "assets", map[string]any{
		"company": company.Id, "public_id": 5501, "asset_no": "FA-ATT-1",
		"name": "Attachment asset", "acquired_date": "2026-01-01",
		"asset_account": account.Id, "accum_depreciation_account": account.Id,
		"depreciation_expense_account": account.Id,
		"cost_cents":                   1000, "salvage_value_cents": 0, "useful_life_months": 12,
		"status": "in-service", "is_active": true,
	})

	do := func(method, path string, body io.Reader, authToken string, contentType string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, body)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if authToken != "" {
			request.Header.Set("Authorization", "Bearer "+authToken)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	upload := func(path, authToken, filename string, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("files", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return do(http.MethodPost, path, &body, authToken, writer.FormDataContentType())
	}
	items := func(response *httptest.ResponseRecorder) attachmentList {
		t.Helper()
		var result attachmentList
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatalf("decode %s: %v", response.Body, err)
		}
		return result
	}
	pathFor := func(kind string, id int64) string {
		return web.APIPrefix + "/companies/attachment-co/attachments?document_type=" + kind + "&document_id=" + strconv.FormatInt(id, 10)
	}
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")

	// Unauthenticated list is refused like every other staff route.
	if response := do(http.MethodGet, pathFor("invoice", 5101), nil, "", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d, want 401; body=%s", response.Code, response.Body)
	}

	// Upload, list, download, delete on an invoice.
	response := upload(pathFor("invoice", 5101), ownerToken, "signed-invoice.pdf", pdf)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload invoice PDF = %d, want 201; body=%s", response.Code, response.Body)
	}
	created := items(response).Items
	if len(created) != 1 {
		t.Fatalf("uploaded items = %d, want 1: %s", len(created), response.Body)
	}
	invoiceAttachment := created[0]
	if invoiceAttachment.DocumentType != "invoice" || invoiceAttachment.DocumentID != 5101 ||
		invoiceAttachment.OriginalFilename != "signed-invoice.pdf" ||
		invoiceAttachment.MimeType != "application/pdf" || invoiceAttachment.SizeBytes != int64(len(pdf)) {
		t.Fatalf("unexpected invoice attachment: %+v", invoiceAttachment)
	}
	listResponse := do(http.MethodGet, pathFor("invoice", 5101), nil, ownerToken, "")
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list invoice = %d, want 200; body=%s", listResponse.Code, listResponse.Body)
	}
	if got := items(listResponse).Items; len(got) != 1 || got[0].ID != invoiceAttachment.ID {
		t.Fatalf("invoice list = %+v", got)
	}
	download := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+invoiceAttachment.ID+"/download", nil, ownerToken, "")
	if download.Code != http.StatusOK {
		t.Fatalf("download invoice = %d, want 200; body=%s", download.Code, download.Body)
	}
	if !bytes.Equal(download.Body.Bytes(), pdf) {
		t.Fatalf("download body = %q, want PDF bytes", download.Body.Bytes())
	}
	if download.Header().Get("Content-Disposition") != `attachment; filename="signed-invoice.pdf"` ||
		download.Header().Get("X-Content-Type-Options") != "nosniff" ||
		download.Header().Get("Content-Type") != "application/pdf" ||
		download.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("download headers = %v", download.Header())
	}

	// The stored file must never be reachable from PocketBase's native route.
	stored, err := app.FindRecordById(access.CollectionAttachments, invoiceAttachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	native := "/api/files/" + access.CollectionAttachments + "/" + stored.Id + "/" + stored.GetString("file")
	if response := do(http.MethodGet, native, nil, ownerToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("native attachment file = %d, want 404; body=%s", response.Code, response.Body)
	}

	// Exercise both routes with the same stored file and no session.
	private := web.APIPrefix + "/companies/attachment-co/attachments/" + invoiceAttachment.ID + "/download"
	for path, status := range map[string]int{private: http.StatusUnauthorized, native: http.StatusNotFound} {
		response := do(http.MethodGet, path, nil, "", "")
		if response.Code != status || bytes.Contains(response.Body.Bytes(), pdf) {
			t.Fatalf("anonymous file read %s = %d, want %d without file bytes", path, response.Code, status)
		}
	}

	// Upload/list/download/delete on a journal entry with the accounting member.
	journalResponse := upload(pathFor("journal_entry", 5301), accountingToken, "journal-support.pdf", pdf)
	if journalResponse.Code != http.StatusCreated {
		t.Fatalf("upload journal attachment = %d, want 201; body=%s", journalResponse.Code, journalResponse.Body)
	}
	journalCreated := items(journalResponse).Items[0]
	if response := do(http.MethodGet, pathFor("journal_entry", 5301), nil, accountingToken, ""); response.Code != http.StatusOK {
		t.Fatalf("list journal = %d, want 200; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+journalCreated.ID+"/download", nil, accountingToken, ""); response.Code != http.StatusOK {
		t.Fatalf("download journal = %d, want 200; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodDelete, web.APIPrefix+"/companies/attachment-co/attachments/"+journalCreated.ID, nil, accountingToken, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete journal = %d, want 204; body=%s", response.Code, response.Body)
	}

	// Bank reconciliation attachments belong to Banking.
	reconciliationResponse := upload(pathFor("bank_reconciliation", 5401), ownerToken, "statement.pdf", pdf)
	if reconciliationResponse.Code != http.StatusCreated {
		t.Fatalf("upload reconciliation attachment = %d, want 201; body=%s", reconciliationResponse.Code, reconciliationResponse.Body)
	}
	reconciliationAttachment := items(reconciliationResponse).Items[0]
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+reconciliationAttachment.ID+"/download", nil, accountingToken, ""); response.Code != http.StatusForbidden {
		t.Fatalf("accounting download reconciliation = %d, want 403; body=%s", response.Code, response.Body)
	}

	// Vendor bills need Vendors; reimbursement bills need Employees.
	if response := upload(pathFor("bill", 5201), employeesToken, "vendor-bill.pdf", pdf); response.Code != http.StatusForbidden {
		t.Fatalf("employees upload vendor bill = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("bill", 5202), employeesToken, "reimbursement.pdf", pdf); response.Code != http.StatusCreated {
		t.Fatalf("employees upload reimbursement = %d, want 201; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("bill", 5201), ownerToken, "vendor-bill.pdf", pdf); response.Code != http.StatusCreated {
		t.Fatalf("owner upload vendor bill = %d, want 201; body=%s", response.Code, response.Body)
	}

	// Wrong section is refused, while a Documents member may download (the
	// attachment index lists every record's files) but not upload.
	if response := do(http.MethodGet, pathFor("invoice", 5101), nil, accountingToken, ""); response.Code != http.StatusForbidden {
		t.Fatalf("accounting list invoice = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("invoice", 5101), documentsToken, "index.pdf", pdf); response.Code != http.StatusForbidden {
		t.Fatalf("documents upload invoice = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+invoiceAttachment.ID+"/download", nil, documentsToken, ""); response.Code != http.StatusOK {
		t.Fatalf("documents download invoice = %d, want 200; body=%s", response.Code, response.Body)
	}

	// Cross-company attachment ids are 404 even for a member of both tenants.
	if response := do(http.MethodGet, web.APIPrefix+"/companies/other-attachment/attachments/"+invoiceAttachment.ID+"/download", nil, ownerToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("cross-company download = %d, want 404; body=%s", response.Code, response.Body)
	}

	// A soft-deleted document hides its attachments from every operation.
	softAttachment := items(upload(pathFor("invoice", 5102), ownerToken, "draft.pdf", pdf)).Items[0]
	softDeletedInvoice.Set("deleted_at", time.Now().UTC())
	if err := app.Save(softDeletedInvoice); err != nil {
		t.Fatal(err)
	}
	if response := do(http.MethodGet, pathFor("invoice", 5102), nil, ownerToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted list = %d, want 404; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+softAttachment.ID+"/download", nil, ownerToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted download = %d, want 404; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("invoice", 5102), ownerToken, "later.pdf", pdf); response.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted upload = %d, want 404; body=%s", response.Code, response.Body)
	}

	// Fixed assets carry attachments under Accounting, like the Laravel asset
	// page's AttachmentService upload/remove.
	assetResponse := upload(pathFor("asset", 5501), accountingToken, "warranty.pdf", pdf)
	if assetResponse.Code != http.StatusCreated {
		t.Fatalf("upload asset attachment = %d, want 201; body=%s", assetResponse.Code, assetResponse.Body)
	}
	assetAttachment := items(assetResponse).Items[0]
	if assetAttachment.DocumentType != "asset" || assetAttachment.DocumentID != 5501 {
		t.Fatalf("asset attachment = %+v", assetAttachment)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+assetAttachment.ID+"/download", nil, documentsToken, ""); response.Code != http.StatusOK {
		t.Fatalf("documents download asset = %d, want 200; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/attachment-co/attachments/"+assetAttachment.ID+"/download", nil, employeesToken, ""); response.Code != http.StatusForbidden {
		t.Fatalf("employees download asset = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("asset", 5501), employeesToken, "asset.pdf", pdf); response.Code != http.StatusForbidden {
		t.Fatalf("employees upload asset = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("asset", 5501), documentsToken, "asset.pdf", pdf); response.Code != http.StatusForbidden {
		t.Fatalf("documents upload asset = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, web.APIPrefix+"/companies/other-attachment/attachments?document_type=asset&document_id=5501", nil, ownerToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("cross-company asset attachment = %d, want 404; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodDelete, web.APIPrefix+"/companies/attachment-co/attachments/"+assetAttachment.ID, nil, accountingToken, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete asset attachment = %d, want 204; body=%s", response.Code, response.Body)
	}

	// A soft-deleted asset hides its attachments like every other document.
	asset.Set("deleted_at", time.Now().UTC())
	if err := app.Save(asset); err != nil {
		t.Fatal(err)
	}
	if response := do(http.MethodGet, pathFor("asset", 5501), nil, accountingToken, ""); response.Code != http.StatusNotFound {
		t.Fatalf("soft-deleted asset list = %d, want 404; body=%s", response.Code, response.Body)
	}

	// Extension allowlist, content sniffing and the 10 MB cap.
	if response := upload(pathFor("invoice", 5101), ownerToken, "malware.exe", []byte("MZ\x90\x00")); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("exe upload = %d, want 422; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("invoice", 5101), ownerToken, "renamed.pdf", []byte("<html><script>alert(1)</script></html>")); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("renamed HTML upload = %d, want 422; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("invoice", 5101), ownerToken, "image.svg", []byte("<svg onload=alert(1)></svg>")); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("SVG upload = %d, want 422; body=%s", response.Code, response.Body)
	}
	huge := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("x"), 10*1024*1024)...)
	if response := upload(pathFor("invoice", 5101), ownerToken, "huge.pdf", huge); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("oversized upload = %d, want 422; body=%s", response.Code, response.Body)
	}
	if got := len(items(do(http.MethodGet, pathFor("invoice", 5101), nil, ownerToken, "")).Items); got != 1 {
		t.Fatalf("refused uploads left %d invoice attachments, want 1", got)
	}

	// Deleting an invoice attachment removes the row and records audit rows.
	if response := do(http.MethodDelete, web.APIPrefix+"/companies/attachment-co/attachments/"+invoiceAttachment.ID, nil, ownerToken, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete invoice attachment = %d, want 204; body=%s", response.Code, response.Body)
	}
	if got := len(items(do(http.MethodGet, pathFor("invoice", 5101), nil, ownerToken, "")).Items); got != 0 {
		t.Fatalf("invoice attachments after delete = %d, want 0", got)
	}
	// Contacts carry the same files panel as Laravel's customer and vendor
	// pages. A multi-role contact opens for any of its role sections; an
	// employee-only contact needs the employees section.
	employeeOnly := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 5003, "display_name": "Payroll Only",
		"is_employee": true, "is_active": true, "deleted_at": "",
	})
	if response := upload(pathFor("contact", 5001), ownerToken, "contact-note.pdf", pdf); response.Code != http.StatusCreated {
		t.Fatalf("upload contact attachment = %d, want 201; body=%s", response.Code, response.Body)
	}
	contactAttachments := items(do(http.MethodGet, pathFor("contact", 5001), nil, ownerToken, "")).Items
	if len(contactAttachments) != 1 || contactAttachments[0].DocumentType != "contact" || contactAttachments[0].DocumentID != 5001 {
		t.Fatalf("contact attachments = %+v", contactAttachments)
	}
	if response := do(http.MethodGet, pathFor("contact", 5001), nil, accountingToken, ""); response.Code != http.StatusForbidden {
		t.Fatalf("accounting member read contact files = %d, want 403; body=%s", response.Code, response.Body)
	}
	if response := upload(pathFor("contact", employeeOnly.GetInt64("public_id")), employeesToken, "employee-note.pdf", pdf); response.Code != http.StatusCreated {
		t.Fatalf("employee contact upload = %d, want 201; body=%s", response.Code, response.Body)
	}
	if response := do(http.MethodGet, pathFor("contact", employeeOnly.GetInt64("public_id")), nil, accountingToken, ""); response.Code != http.StatusForbidden {
		t.Fatalf("accounting member read employee contact files = %d, want 403", response.Code)
	}
	if response := do(http.MethodDelete, web.APIPrefix+"/companies/attachment-co/attachments/"+contactAttachments[0].ID, nil, ownerToken, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete contact attachment = %d, want 204; body=%s", response.Code, response.Body)
	}

	var actions []string
	if err := app.DB().NewQuery("SELECT action FROM " + audit.CollectionAuditRows + " WHERE company = {:company} ORDER BY sequence").
		Bind(dbx.Params{"company": company.Id}).Column(&actions); err != nil {
		t.Fatal(err)
	}
	foundUploaded, foundDeleted := false, false
	for _, action := range actions {
		if action == "attachment.uploaded" {
			foundUploaded = true
		}
		if action == "attachment.deleted" {
			foundDeleted = true
		}
	}
	if !foundUploaded || !foundDeleted {
		t.Fatalf("audit actions = %v, want attachment.uploaded and attachment.deleted", actions)
	}
}
