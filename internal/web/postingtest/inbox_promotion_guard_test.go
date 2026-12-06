package postingtest

import (
	"net/http"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestInboxPromotionCarriesTaxOverrideAndHonoursLockDate(t *testing.T) {
	env := newDocumentsInboxEnv(t)
	env.insertAccount(6000, "6000", "Office Supplies", "expense", "expense")
	bank := env.insertAccount(1000, "1000", "Operating Chequing", "asset", "bank")
	payable := env.insertAccount(2100, "2100", "Sales Tax Payable", "liability", "current_liability")
	agency := env.saveRecord("tax_agencies", map[string]any{
		"public_id": 300, "company": env.company.Id, "name": "State Revenue",
		"liability_account": payable.Id, "is_active": true,
	})
	tax := env.saveRecord("tax_codes", map[string]any{
		"public_id": 301, "company": env.company.Id, "tax_agency": agency.Id,
		"code": "SALES", "name": "Sales tax", "rate": "5", "is_recoverable": true,
		"is_active": true, "applies_to": "purchase_only",
	})
	vendor := env.insertContact(500, "Acme Supplies", true, false)
	base := "/api/lineledger/companies/juniper-us"
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"receipt.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items := env.markAllInboxNeedsReview()
	publicID := int64(items[0].GetFloat("public_id"))
	result := readJSONBody[struct {
		DocumentID int64 `json:"document_id"`
	}](t, env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(publicID, 10)+"/promote",
		`{"document_type":"bill","vendor":"Acme Supplies","date":"2026-06-15","contact_id":`+
			strconv.FormatInt(int64(vendor.GetInt("public_id")), 10)+
			`,"lines":[{"account_id":6000,"description":"Supplies","amount_cents":10000,`+
			`"tax_code_id":`+strconv.FormatInt(int64(tax.GetInt("public_id")), 10)+`, "tax_override_cents":500}]}`,
		env.ownerTok, http.StatusCreated))
	bill, err := env.app.FindFirstRecordByFilter("bills", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": result.DocumentID})
	if err != nil {
		t.Fatal(err)
	}
	if bill.GetInt64("total_cents") != 10500 || bill.GetInt64("tax_cents") != 500 {
		t.Fatalf("bill with tax override = total %d tax %d", bill.GetInt64("total_cents"), bill.GetInt64("tax_cents"))
	}
	line, err := env.app.FindFirstRecordByFilter("bill_lines", "company = {:company} && bill = {:bill}",
		dbx.Params{"company": env.company.Id, "bill": bill.Id})
	if err != nil || line.GetInt64("line_tax_cents") != 500 {
		t.Fatalf("bill line = %v, %v", line, err)
	}

	// A locked period refuses the bank match posting and leaves both the line and
	// the expense count untouched.
	importRec := env.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 900, "company": env.company.Id, "account": bank.Id, "source_format": "csv",
		"status": "committed", "line_count": 1,
	})
	bankLine := env.saveRecord("bank_statement_lines", map[string]any{
		"public_id": 901, "company": env.company.Id, "bank_statement_import": importRec.Id,
		"account": bank.Id, "line_order": 0, "txn_date": "2026-06-12", "amount_cents": -5000,
		"description": "ACME", "fingerprint": "fp-lock", "match_status": "unmatched",
	})
	env.company.Set("lock_date", "2026-12-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	expensesBefore, _ := env.app.CountRecords("expenses", dbx.HashExp{"company": env.company.Id})
	env.uploadFiles(base+"/inbox", "files", env.ownerTok,
		map[string][]byte{"locked.pdf": []byte("%PDF-1.4 receipt")}, http.StatusCreated)
	items = env.markAllInboxNeedsReview()
	var locked *core.Record
	for _, item := range items {
		if int64(item.GetFloat("public_id")) != publicID {
			locked = item
		}
	}
	lockedID := int64(locked.GetFloat("public_id"))
	env.doJSON(http.MethodPost, base+"/inbox/"+strconv.FormatInt(lockedID, 10)+"/promote",
		`{"document_type":"bank","vendor":"Acme","bank_line_id":901,`+
			`"lines":[{"account_id":6000,"description":"Supplies","amount_cents":5000}]}`,
		env.ownerTok, http.StatusUnprocessableEntity)
	if count, _ := env.app.CountRecords("expenses", dbx.HashExp{"company": env.company.Id}); count != expensesBefore {
		t.Fatalf("locked bank match created %d expenses", count-expensesBefore)
	}
	bankLine, _ = env.app.FindRecordById("bank_statement_lines", bankLine.Id)
	if bankLine.GetString("created_journal_entry") != "" || bankLine.GetString("match_status") != "unmatched" {
		t.Fatalf("locked bank line changed = %+v", bankLine)
	}
}
