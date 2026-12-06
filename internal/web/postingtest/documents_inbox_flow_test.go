package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

func inboxItemRecord(t *testing.T, env *documentsInboxEnv, publicID int64) *core.Record {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter("inbox_items", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestInboxUploadProcessReviewPromotionDownloadAndReplay(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(1000, "1000", "Operating Chequing", "asset", "bank")
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	vendor := env.insertContact(500, "Acme Supplies", true, false)
	base := "/api/lineledger/companies/juniper-us"

	server := httptest.NewServer(env.mux)
	defer server.Close()
	client := server.Client()

	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)
	part, _ := writer.CreateFormFile("files", "receipt.pdf")
	_, _ = part.Write([]byte("%PDF-1.4 fake receipt"))
	_ = writer.Close()
	request, _ := http.NewRequest(http.MethodPost, server.URL+base+"/inbox", buffer)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+env.ownerTok)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	stagedBody, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("upload status=%d body=%s", response.StatusCode, stagedBody)
	}
	var staged struct {
		Items []struct {
			ID         int64  `json:"id"`
			Status     string `json:"status"`
			Source     string `json:"source"`
			Attachment struct {
				ID string `json:"id"`
			} `json:"attachment"`
			OriginalFilename string `json:"original_filename"`
		} `json:"items"`
	}
	if err := json.Unmarshal(stagedBody, &staged); err != nil || len(staged.Items) != 1 {
		t.Fatalf("staged = %s (%v)", stagedBody, err)
	}
	item := staged.Items[0]
	if item.Status != "pending" || item.Source != "upload" || item.OriginalFilename != "receipt.pdf" || item.Attachment.ID == "" {
		t.Fatalf("staged item = %+v", item)
	}

	// The durable job intent is stored, then the worker path runs OCR (off here).
	var queued int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM ll_jobs WHERE kind = {:kind}").
		Bind(dbx.Params{"kind": documents.ProcessInboxKind}).Row(&queued); err != nil || queued != 1 {
		t.Fatalf("queued OCR jobs = %d, %v", queued, err)
	}
	record := inboxItemRecord(t, env, item.ID)
	if err := env.docs.RunProcessInboxItem(context.Background(), record.Id); err != nil {
		t.Fatal(err)
	}

	// Reload through HTTP: the item is reviewable and the review defaults are prefilled.
	detailRec := env.doJSON(http.MethodGet, base+"/inbox/"+strconv.FormatInt(item.ID, 10), "", env.ownerTok, http.StatusOK)
	var detail struct {
		Item struct {
			Status       string `json:"status"`
			OCRError     string `json:"ocr_error"`
			DocumentType string `json:"suggested_document_type"`
			Attachment   struct {
				ID string `json:"id"`
			} `json:"attachment"`
		} `json:"item"`
		Defaults struct {
			Date  string `json:"date"`
			Lines []struct {
				AccountID *int64 `json:"account_id"`
			} `json:"lines"`
		} `json:"defaults"`
		Options struct {
			Contacts []struct {
				ID int64 `json:"id"`
			} `json:"contacts"`
			Accounts []struct {
				ID int64 `json:"id"`
			} `json:"accounts"`
		} `json:"options"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Item.Status != "needs_review" || detail.Item.DocumentType != "bill" || detail.Item.OCRError != "" {
		t.Fatalf("detail item = %+v", detail.Item)
	}
	if len(detail.Defaults.Lines) != 1 || detail.Defaults.Lines[0].AccountID == nil {
		t.Fatalf("review defaults = %+v", detail.Defaults)
	}
	if len(detail.Options.Contacts) != 1 || len(detail.Options.Accounts) < 2 {
		t.Fatalf("review options = %+v", detail.Options)
	}

	promoteBody := `{"document_type":"bill","vendor":"Acme Supplies","date":"2026-06-15",` +
		`"contact_id":` + strconv.FormatInt(int64(vendor.GetInt("public_id")), 10) + `,` +
		`"lines":[{"account_id":6000,"description":"Widgets","amount_cents":12300}]}`
	promoted := readJSONBody[struct {
		DocumentType string `json:"document_type"`
		DocumentID   int64  `json:"document_id"`
		Replayed     bool   `json:"replayed"`
	}](t, env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(item.ID, 10)+"/promote",
		promoteBody, env.ownerTok, http.StatusCreated))
	if promoted.DocumentType != "bill" || promoted.DocumentID == 0 {
		t.Fatalf("promotion = %+v", promoted)
	}

	bill, err := env.app.FindFirstRecordByFilter("bills", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": promoted.DocumentID})
	if err != nil {
		t.Fatal(err)
	}
	if bill.GetString("status") != "draft" || bill.GetString("journal_entry") != "" || bill.GetInt64("total_cents") != 12300 {
		t.Fatalf("bill = %+v status=%q je=%q total=%d", bill, bill.GetString("status"), bill.GetString("journal_entry"), bill.GetInt64("total_cents"))
	}

	// The source file is re-pointed at the draft bill and still downloads.
	attachment, err := env.app.FindFirstRecordByFilter("attachments", "company = {:company} && attachable_type = 'bill' && attachable_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": promoted.DocumentID})
	if err != nil {
		t.Fatal(err)
	}
	responseResp, body := downloadAttachment(t, env, env.ownerTok, attachment.Id)
	if responseResp.StatusCode != http.StatusOK || string(body) != "%PDF-1.4 fake receipt" {
		t.Fatalf("promoted attachment download status=%d body=%q", responseResp.StatusCode, body)
	}
	index := readJSONBody[struct {
		Items []struct {
			DocumentType string `json:"document_type"`
			DocumentID   int64  `json:"document_id"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached?q=receipt", "", env.ownerTok, http.StatusOK))
	if len(index.Items) != 1 || index.Items[0].DocumentType != "bill" || index.Items[0].DocumentID != promoted.DocumentID {
		t.Fatalf("attachment index = %+v", index.Items)
	}

	reloaded := env.doJSON(http.MethodGet, base+"/inbox/"+strconv.FormatInt(item.ID, 10), "", env.ownerTok, http.StatusOK)
	var after struct {
		Item struct {
			Status               string `json:"status"`
			PromotedDocumentType string `json:"promoted_document_type"`
			PromotedDocumentID   *int64 `json:"promoted_document_id"`
		} `json:"item"`
	}
	_ = json.Unmarshal(reloaded.Body.Bytes(), &after)
	if after.Item.Status != "promoted" || after.Item.PromotedDocumentType != "bill" ||
		after.Item.PromotedDocumentID == nil || *after.Item.PromotedDocumentID != promoted.DocumentID {
		t.Fatalf("promoted item = %+v", after.Item)
	}

	// A second promotion is refused, and so is dismissing the promoted item.
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(item.ID, 10)+"/promote",
		promoteBody, env.ownerTok, http.StatusUnprocessableEntity)
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(item.ID, 10)+"/dismiss",
		``, env.ownerTok, http.StatusUnprocessableEntity)
	// The OCR job running again leaves it promoted.
	if err := env.docs.RunProcessInboxItem(context.Background(), record.Id); err != nil {
		t.Fatal(err)
	}
	if got := inboxItemRecord(t, env, item.ID).GetString("status"); got != "promoted" {
		t.Fatalf("status after a late OCR job = %s", got)
	}
}

func TestInboxPromotionConcurrentOnlyOnce(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	vendor := env.insertContact(500, "Acme Supplies", true, false)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	records := env.markAllInboxNeedsReview()
	if len(records) != 1 {
		t.Fatalf("inbox records = %d", len(records))
	}
	publicID := int64(records[0].GetFloat("public_id"))
	body := `{"document_type":"bill","date":"2026-06-15","contact_id":` +
		strconv.FormatInt(int64(vendor.GetInt("public_id")), 10) +
		`,"lines":[{"account_id":6000,"description":"Widgets","amount_cents":5000}]}`

	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for index := range 2 {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			request := httptest.NewRequest(http.MethodPost, base+"/inbox/"+strconv.FormatInt(publicID, 10)+"/promote", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer "+env.ownerTok)
			rec := httptest.NewRecorder()
			env.mux.ServeHTTP(rec, request)
			statuses[slot] = rec.Code
		}(index)
	}
	wg.Wait()
	created, refused := 0, 0
	for _, status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusUnprocessableEntity:
			refused++
		default:
			t.Fatalf("concurrent promotion statuses = %v", statuses)
		}
	}
	if created != 1 || refused != 1 {
		t.Fatalf("concurrent promotion statuses = %v", statuses)
	}
	bills, err := env.app.CountRecords("bills", dbx.HashExp{"company": env.company.Id})
	if err != nil || bills != 1 {
		t.Fatalf("bills after concurrent promotion = %d, %v", bills, err)
	}
}

func TestInboxExplicitNullContactDoesNotFallBackToSuggestion(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	vendor := env.insertContact(500, "Acme Supplies", true, false)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	item := env.markAllInboxNeedsReview()[0]
	item.Set("suggested_contact", vendor.Id)
	item.Set("suggested_document_type", "bill")
	if err := env.app.Save(item); err != nil {
		t.Fatal(err)
	}
	publicID := int64(item.GetFloat("public_id"))
	// The review page sends contact_id:null when the reviewer cleared it; the
	// action must not silently file against the stale suggestion.
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(publicID, 10)+"/promote",
		`{"document_type":"bill","date":"2026-06-15","contact_id":null,`+
			`"lines":[{"account_id":6000,"description":"Supplies","amount_cents":5000}]}`,
		env.ownerTok, http.StatusUnprocessableEntity)
	if count, _ := env.app.CountRecords("bills", dbx.HashExp{"company": env.company.Id}); count != 0 {
		t.Fatalf("explicit null contact created %d bills", count)
	}
}

func TestInboxExpenseReimbursementAndBankPromotion(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(1000, "1000", "Operating Chequing", "asset", "bank")
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	env.insertAccount(7000, "7000", "Meals", "expense", "expense")
	employee := env.insertContact(501, "Erin Employee", false, true)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items := env.markAllInboxNeedsReview()
	publicID := int64(items[0].GetFloat("public_id"))

	expense := readJSONBody[struct {
		DocumentType string `json:"document_type"`
		DocumentID   int64  `json:"document_id"`
	}](t, env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(publicID, 10)+"/promote",
		`{"document_type":"expense","vendor":"Coffee Shop","date":"2026-06-10","payment_account_id":1000,`+
			`"lines":[{"account_id":7000,"description":"Team coffee","amount_cents":850}]}`,
		env.ownerTok, http.StatusCreated))
	if expense.DocumentType != "expense" || expense.DocumentID == 0 {
		t.Fatalf("expense promotion = %+v", expense)
	}
	expenseRec, err := env.app.FindFirstRecordByFilter("expenses", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": expense.DocumentID})
	if err != nil || expenseRec.GetString("status") != "draft" {
		t.Fatalf("expense = %v, %v", expenseRec, err)
	}

	// A fresh item becomes a draft employee reimbursement.
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"reimb.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items = env.markAllInboxNeedsReview()
	var second *core.Record
	for _, item := range items {
		if int64(item.GetFloat("public_id")) != publicID {
			second = item
		}
	}
	secondID := int64(second.GetFloat("public_id"))
	reimbursement := readJSONBody[struct {
		DocumentType string `json:"document_type"`
		DocumentID   int64  `json:"document_id"`
	}](t, env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(secondID, 10)+"/promote",
		`{"document_type":"reimbursement","vendor":"Erin Employee","date":"2026-06-11","contact_id":`+
			strconv.FormatInt(int64(employee.GetInt("public_id")), 10)+
			`,"lines":[{"account_id":6000,"description":"Supplies","amount_cents":5000}]}`,
		env.ownerTok, http.StatusCreated))
	reimbRec, err := env.app.FindFirstRecordByFilter("bills", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": reimbursement.DocumentID})
	if err != nil || reimbRec.GetString("bill_type") != "employee_reimbursement" ||
		reimbRec.GetString("status") != "draft" {
		t.Fatalf("reimbursement = %v, %v", reimbRec, err)
	}
	reimbAttachment, err := env.app.FindFirstRecordByFilter("attachments",
		"company = {:company} && attachable_type = 'bill' && attachable_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": reimbursement.DocumentID})
	if err != nil || reimbAttachment == nil {
		t.Fatalf("reimbursement attachment = %v, %v", reimbAttachment, err)
	}

	// A bank line can be cleared by promoting the receipt as one posted expense.
	bank := env.insertAccount(1001, "1010", "Visa", "liability", "credit_card")
	importRec := env.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 900, "company": env.company.Id, "account": bank.Id, "source_format": "csv",
		"status": "committed", "line_count": 1,
	})
	line := env.saveRecord("bank_statement_lines", map[string]any{
		"public_id": 901, "company": env.company.Id, "bank_statement_import": importRec.Id,
		"account": bank.Id, "line_order": 0, "txn_date": "2026-06-12", "amount_cents": -10500,
		"description": "ACME SUPPLIES", "fingerprint": "fp-inbox-bank", "match_status": "unmatched",
	})
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"bank.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items = env.markAllInboxNeedsReview()
	var third *core.Record
	seen := map[int64]bool{publicID: true, secondID: true}
	for _, item := range items {
		if !seen[int64(item.GetFloat("public_id"))] {
			third = item
		}
	}
	thirdID := int64(third.GetFloat("public_id"))
	taxPayload := `{"document_type":"bank","vendor":"Acme Supplies","bank_line_id":901,` +
		`"lines":[{"account_id":6000,"description":"Supplies","amount_cents":10000,` +
		`"tax_code_id":0,"tax_override_cents":500}]}`
	_ = taxPayload
	bankResult := readJSONBody[struct {
		DocumentType string `json:"document_type"`
		DocumentID   int64  `json:"document_id"`
		BankMatch    struct {
			JournalEntryID int64 `json:"journal_entry_id"`
		} `json:"bank_match"`
	}](t, env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(thirdID, 10)+"/promote",
		`{"document_type":"bank","vendor":"Acme Supplies","bank_line_id":901,`+
			`"lines":[{"account_id":6000,"description":"Supplies","amount_cents":10500}]}`,
		env.ownerTok, http.StatusCreated))
	if bankResult.DocumentType != "bank" || bankResult.BankMatch.JournalEntryID == 0 {
		t.Fatalf("bank promotion = %+v", bankResult)
	}
	line, err = env.app.FindRecordById("bank_statement_lines", line.Id)
	if err != nil || line.GetString("match_status") != "created" || line.GetString("created_journal_entry") == "" {
		t.Fatalf("bank line after match = %v, %v", line, err)
	}
	expenseRec, err = env.app.FindFirstRecordByFilter("expenses", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": bankResult.DocumentID})
	if err != nil || expenseRec.GetString("status") != "posted" {
		t.Fatalf("bank expense = %v, %v", expenseRec, err)
	}
	bankAttachment, err := env.app.FindFirstRecordByFilter("attachments",
		"company = {:company} && attachable_type = 'expense' && attachable_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": bankResult.DocumentID})
	if err != nil || bankAttachment == nil {
		t.Fatalf("bank attachment = %v, %v", bankAttachment, err)
	}

	// Matching an already recorded line is refused before creating another expense.
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"bank2.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items = env.markAllInboxNeedsReview()
	var fourth *core.Record
	seen[thirdID] = true
	for _, item := range items {
		if !seen[int64(item.GetFloat("public_id"))] {
			fourth = item
		}
	}
	fourthID := int64(fourth.GetFloat("public_id"))
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(fourthID, 10)+"/promote",
		`{"document_type":"bank","vendor":"Acme Supplies","bank_line_id":901,`+
			`"lines":[{"account_id":6000,"description":"Supplies","amount_cents":10500}]}`,
		env.ownerTok, http.StatusUnprocessableEntity)
}

func TestInboxUploadSanitizesFilenames(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"../../evil.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items, _ := env.app.FindRecordsByFilter("inbox_items", "company = {:company}", "", 0, 0,
		dbx.Params{"company": env.company.Id})
	if len(items) != 1 || items[0].GetString("original_filename") != "evil.pdf" {
		t.Fatalf("sanitized filename = %v", items[0].GetString("original_filename"))
	}
}

func TestInboxUploadRejectsUntrustedFiles(t *testing.T) {
	env := newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions: []string{"pdf", "png"}, MaxBytes: 1024,
	})
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"notreally.pdf": []byte("<html><script>alert(1)</script></html>")}, http.StatusUnprocessableEntity)
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"too-big.pdf": append([]byte("%PDF-1.4 "), make([]byte, 2048)...)}, http.StatusUnprocessableEntity)
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"vector.svg": []byte("<svg onload=alert(1)>")}, http.StatusUnprocessableEntity)
	if count, _ := env.app.CountRecords("inbox_items", dbx.HashExp{"company": env.company.Id}); count != 0 {
		t.Fatalf("invalid uploads staged %d items", count)
	}
}

func TestInboxDismissalAndSectionAccess(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	_, inboxTok := env.createStaff(env.company, "Ivan Inbox", "ivan-inbox@example.test", auth.RoleCustom, []string{"inbox"})
	_, customersTok := env.createStaff(env.company, "Cara Customers", "cara-customers@example.test", auth.RoleCustom, []string{"customers"})
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", inboxTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	list := readJSONBody[struct {
		Items []struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/inbox", "", inboxTok, http.StatusOK))
	if len(list.Items) != 1 {
		t.Fatalf("inbox list = %+v", list.Items)
	}
	publicID := list.Items[0].ID
	env.doJSON(http.MethodGet, base+"/inbox", "", customersTok, http.StatusForbidden)
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(publicID, 10)+"/dismiss", "", inboxTok, http.StatusOK)
	dismissed := env.doJSON(http.MethodGet, base+"/inbox", "", inboxTok, http.StatusOK)
	if strings.Contains(dismissed.Body.String(), "receipt.pdf") {
		t.Fatalf("dismissed item still listed: %s", dismissed.Body.String())
	}
	env.doJSON(http.MethodPost, base+"/inbox/999999/dismiss", "", inboxTok, http.StatusNotFound)
	env.doJSON(http.MethodGet, base+"/inbox/"+strconv.FormatInt(publicID, 10), "", customersTok, http.StatusForbidden)
}
