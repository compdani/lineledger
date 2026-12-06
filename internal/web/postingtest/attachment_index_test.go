package postingtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
)

func TestAttachmentIndexSearchDescriptionAndFolderExclusion(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	env.insertAccount(1000, "1000", "Operating Chequing", "asset", "bank")
	customer := env.insertContact(700, "Acme Customer", false, false)
	invoice := env.saveRecord("invoices", map[string]any{
		"public_id": 700, "company": env.company.Id, "contact": customer.Id, "invoice_no": "INV-77",
		"invoice_date": "2026-06-01", "due_date": "2026-07-01", "status": "draft",
		"subtotal_cents": 1000, "total_cents": 1000,
	})
	attachment := env.saveRecord("attachments", map[string]any{
		"company": env.company.Id, "attachable_type": "invoice", "attachable_id": 700,
		"disk": "local", "original_filename": "signed-contract.pdf",
		"mime_type": "application/pdf", "size_bytes": 2048, "uploaded_by": env.owner.Id,
	})
	_ = attachment
	_ = invoice
	folder := readJSONBody[map[string]any](t, env.doJSON(http.MethodPost, base+"/documents/folders",
		`{"name":"HR"}`, env.ownerTok, http.StatusCreated))
	folderID := int64(folder["id"].(float64))
	env.uploadFiles(env.attachmentPath("document_folder", folderID), "files", env.ownerTok,
		map[string][]byte{"handbook.pdf": []byte("%PDF-1.4 handbook")}, http.StatusCreated)

	index := readJSONBody[struct {
		Items []struct {
			ID               string `json:"id"`
			OriginalFilename string `json:"original_filename"`
			DocumentType     string `json:"document_type"`
			DocumentID       int64  `json:"document_id"`
			Description      string `json:"description"`
			UploadedByName   string `json:"uploaded_by_name"`
		} `json:"items"`
		Total int64 `json:"total"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached", "", env.ownerTok, http.StatusOK))
	if index.Total != 1 || len(index.Items) != 1 || index.Items[0].OriginalFilename != "signed-contract.pdf" ||
		index.Items[0].DocumentType != "invoice" || index.Items[0].DocumentID != 700 {
		t.Fatalf("attachment index = %+v", index)
	}
	if strings.Contains(mustJSON(t, index), "handbook.pdf") {
		t.Fatalf("folder document leaked into the attachment index: %s", mustJSON(t, index))
	}

	searched := readJSONBody[struct {
		Items []struct {
			OriginalFilename string `json:"original_filename"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached?q=contract", "", env.ownerTok, http.StatusOK))
	if len(searched.Items) != 1 || searched.Items[0].OriginalFilename != "signed-contract.pdf" {
		t.Fatalf("search = %+v", searched.Items)
	}
	empty := readJSONBody[struct {
		Items []any `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached?q=nothing-matches", "", env.ownerTok, http.StatusOK))
	if len(empty.Items) != 0 {
		t.Fatalf("empty search = %+v", empty.Items)
	}

	updated := readJSONBody[struct {
		Description string `json:"description"`
	}](t, env.doJSON(http.MethodPut, base+"/documents/attachments/"+index.Items[0].ID,
		`{"description":"Customer purchase order"}`, env.ownerTok, http.StatusOK))
	if updated.Description != "Customer purchase order" {
		t.Fatalf("description = %+v", updated)
	}
	reloaded := readJSONBody[struct {
		Items []struct {
			Description string `json:"description"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached", "", env.ownerTok, http.StatusOK))
	if len(reloaded.Items) != 1 || reloaded.Items[0].Description != "Customer purchase order" {
		t.Fatalf("description reload = %+v", reloaded.Items)
	}

	// A Documents member without the source record's section still reaches the
	// index, matching Laravel's AttachmentAccess rule; a member without Documents
	// cannot.
	_, documentsTok := env.createStaff(env.company, "Dana Documents", "dana-attach@example.test", auth.RoleCustom, []string{"documents"})
	env.doJSON(http.MethodGet, base+"/documents/attached", "", documentsTok, http.StatusOK)
	_, customersTok := env.createStaff(env.company, "Cara Customers", "cara-attach@example.test", auth.RoleCustom, []string{"customers"})
	env.doJSON(http.MethodGet, base+"/documents/attached", "", customersTok, http.StatusForbidden)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestAttachmentIndexSourceLabels proves the index returns the source
// document's own number/name (Laravel's source() labels) instead of only the
// public id, including fixed assets, whose rows the Vue page previously could
// not link at all.
func TestAttachmentIndexSourceLabels(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	base := "/api/lineledger/companies/juniper-us"
	bank := env.insertAccount(1000, "1000", "Operating Chequing", "asset", "bank")
	customer := env.insertContact(700, "Acme Customer", false, false)
	env.saveRecord("invoices", map[string]any{
		"public_id": 700, "company": env.company.Id, "contact": customer.Id, "invoice_no": "INV-000042",
		"invoice_date": "2026-06-01", "due_date": "2026-07-01", "status": "draft",
		"subtotal_cents": 1000, "total_cents": 1000,
	})
	env.saveRecord("assets", map[string]any{
		"public_id": 7, "company": env.company.Id, "asset_no": "FA-0007", "name": "A-0007",
		"asset_account": bank.Id, "acquired_date": "2026-05-01", "status": "in-service",
		"cost_cents": 12000, "useful_life_months": 12,
	})
	// An identical public id in another company must never supply a label.
	other := env.saveRecord("companies", map[string]any{
		"name": "Other Label Co", "slug": "other-label-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
	})
	env.saveRecord("invoices", map[string]any{
		"public_id": 701, "company": other.Id, "contact": customer.Id, "invoice_no": "OTHER-INV",
		"invoice_date": "2026-06-01", "due_date": "2026-07-01", "status": "draft",
		"subtotal_cents": 1000, "total_cents": 1000,
	})
	for _, row := range []map[string]any{
		{"attachable_type": "invoice", "attachable_id": 700, "original_filename": "invoice.pdf"},
		{"attachable_type": "asset", "attachable_id": 7, "original_filename": "warranty.pdf"},
		{"attachable_type": "invoice", "attachable_id": 701, "original_filename": "foreign.pdf"},
	} {
		row["company"] = env.company.Id
		row["disk"] = "local"
		row["mime_type"] = "application/pdf"
		row["size_bytes"] = 2048
		row["uploaded_by"] = env.owner.Id
		env.saveRecord("attachments", row)
	}

	index := readJSONBody[struct {
		Items []struct {
			OriginalFilename string `json:"original_filename"`
			DocumentType     string `json:"document_type"`
			DocumentID       int64  `json:"document_id"`
			DocumentLabel    string `json:"document_label"`
		} `json:"items"`
	}](t, env.doJSON(http.MethodGet, base+"/documents/attached", "", env.ownerTok, http.StatusOK))
	if len(index.Items) != 3 {
		t.Fatalf("attachment index rows = %d, want 3", len(index.Items))
	}
	labels := map[string]string{}
	for _, item := range index.Items {
		labels[item.OriginalFilename] = item.DocumentLabel
	}
	if labels["invoice.pdf"] != "INV-000042" {
		t.Fatalf("invoice label = %q", labels["invoice.pdf"])
	}
	if labels["warranty.pdf"] != "A-0007" {
		t.Fatalf("asset label = %q", labels["warranty.pdf"])
	}
	if labels["foreign.pdf"] != "" {
		t.Fatalf("foreign invoice label leaked: %q", labels["foreign.pdf"])
	}

	// The asset is an uploadable attachment target under the Accounting
	// section, matching Laravel's AttachmentAccess map.
	env.uploadFiles(env.attachmentPath("asset", 7), "files", env.ownerTok,
		map[string][]byte{"manual.pdf": []byte("%PDF-1.4 manual")}, http.StatusCreated)
	// A tax return takes files from Reports members, an asset from Accounting.
	agency := env.saveRecord("tax_agencies", map[string]any{"public_id": 8, "company": env.company.Id, "name": "State", "liability_account": bank.Id, "is_active": true})
	env.saveRecord("tax_returns", map[string]any{
		"tax_agency": agency.Id,
		"public_id":  8, "company": env.company.Id, "tax_return_no": "TR-8", "period_start": "2026-01-01", "period_end": "2026-03-31", "status": "prepared",
	})
	_, reportsTok := env.createStaff(env.company, "Rae Reports", "rae-attach@example.test", auth.RoleCustom, []string{"reports"})
	_, accountingTok := env.createStaff(env.company, "Ari Accounting", "ari-attach@example.test", auth.RoleCustom, []string{"accounting"})
	file := map[string][]byte{"file.pdf": []byte("%PDF-1.4 x")}
	env.uploadFiles(env.attachmentPath("tax_return", 8), "files", reportsTok, file, http.StatusCreated)
	env.uploadFiles(env.attachmentPath("tax_return", 8), "files", accountingTok, file, http.StatusForbidden)
	env.uploadFiles(env.attachmentPath("asset", 7), "files", accountingTok, file, http.StatusCreated)
	env.uploadFiles(env.attachmentPath("asset", 7), "files", reportsTok, file, http.StatusForbidden)

	// Every other source type has its own label.
	for i, source := range []struct {
		kind, collection string
		fields           map[string]any
		label            string
	}{
		{"bill", "bills", map[string]any{"contact": customer.Id, "bill_no": "BILL-LABEL", "bill_date": "2026-06-01", "due_date": "2026-07-01", "bill_type": "vendor", "status": "draft", "memo": "wrong"}, "BILL-LABEL"},
		{"credit_memo", "credit_memos", map[string]any{"contact": customer.Id, "credit_memo_no": "CM-LABEL", "credit_memo_date": "2026-06-01", "status": "draft", "memo": "wrong"}, "CM-LABEL"},
		{"vendor_credit", "vendor_credits", map[string]any{"contact": customer.Id, "vendor_credit_no": "VC-LABEL", "vendor_credit_date": "2026-06-01", "status": "draft", "memo": "wrong"}, "VC-LABEL"},
		{"contact", "contacts", map[string]any{"display_name": "Contact Label", "email": "wrong@example.test", "is_active": true}, "Contact Label"},
	} {
		id := int64(800 + i)
		source.fields["public_id"], source.fields["company"] = id, env.company.Id
		env.saveRecord(source.collection, source.fields)
		env.saveRecord("attachments", map[string]any{
			"company": env.company.Id, "attachable_type": source.kind, "attachable_id": id, "original_filename": source.kind + ".pdf",
			"disk": "local", "mime_type": "application/pdf", "size_bytes": 1, "uploaded_by": env.owner.Id,
		})
		if body := env.doJSON(http.MethodGet, base+"/documents/attached?q="+source.kind, "", env.ownerTok, http.StatusOK).Body.String(); !strings.Contains(body, `"document_label":"`+source.label+`"`) {
			t.Fatalf("%s label: %s", source.kind, body)
		}
	}

	// A deleted source keeps only its number, as Laravel's relation does.
	asset := ledgerRecord(t, env.app, "assets", 7)
	asset.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(asset); err != nil {
		t.Fatal(err)
	}
	if body := env.doJSON(http.MethodGet, base+"/documents/attached", "", env.ownerTok, http.StatusOK).Body.String(); strings.Contains(body, "A-0007") {
		t.Fatalf("a deleted asset's name is listed: %s", body)
	}
}
