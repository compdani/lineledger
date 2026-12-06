package apiv1

import (
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

// TestSoftDeletedInvoiceV1HiddenAndNumberTaken mirrors the SoftDeletes drafts
// in Laravel: REST v1 show, list, update, post, delete and lease all treat the
// row as gone, while its invoice number stays reserved.
func TestSoftDeletedInvoiceV1HiddenAndNumberTaken(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write"]`)

	ar := a.bankRecAccount(a.company.Id, 1100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := a.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(a.company.Id, 4000, "4000", "Sales", "income", "income", "credit", "")
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 601, "company": a.company.Id, "display_name": "Soft Delete Customer",
		"is_customer": true, "is_active": true,
	})

	created := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "",
		invoiceBody("INV-SOFT-V1", customer.GetInt("public_id"), false), http.StatusCreated))
	record, err := a.app.FindFirstRecordByFilter(ledger.CollectionInvoices, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": created.ID})
	if err != nil {
		t.Fatal(err)
	}
	recordID := record.Id

	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "",
		invoiceBody("INV-SOFT-V1", customer.GetInt("public_id"), false), http.StatusNotFound)
	a.request(http.MethodPost, "/api/v1/invoices/"+itoa(created.ID)+"/post", writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, "/api/v1/invoices/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusNotFound)

	list := a.request(http.MethodGet, "/api/v1/invoices", writer.Plaintext, "", "", http.StatusOK)
	if got := list.Body.String(); strings.Contains(got, "INV-SOFT-V1") {
		t.Fatalf("deleted invoice leaked into list: %s", got)
	}
	a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		`{"resource":"invoices","record_id":"`+recordID+`"}`, http.StatusNotFound)

	// The row is still there with the number reserved.
	stored, err := a.app.FindRecordById(ledger.CollectionInvoices, recordID)
	if err != nil || stored.GetString("deleted_at") == "" || stored.GetString("invoice_no") != "INV-SOFT-V1" {
		t.Fatalf("soft-deleted invoice = %v, err=%v", stored, err)
	}
	duplicate := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "",
		invoiceBody("INV-SOFT-V1", customer.GetInt("public_id"), false), http.StatusUnprocessableEntity)
	if !strings.Contains(duplicate.Body.String(), "invoice_no") {
		t.Fatalf("duplicate number body = %s", duplicate.Body)
	}
}

func TestSoftDeletedSalesOrderAndTransferV1StayHidden(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales-orders:write","transfers:write"]`)
	a.bankRecAccount(a.company.Id, 4000, "4000", "Sales", "income", "income", "credit", "")
	a.bankRecAccount(a.company.Id, 1010, "1010", "Operating Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 1020, "1020", "Savings Bank", "asset", "bank", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 602, "company": a.company.Id, "display_name": "Order Customer",
		"is_customer": true, "is_active": true,
	})

	order := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders", writer.Plaintext, "",
		`{"contact_id":602,"order_date":"2026-04-01","lines":[{"account_id":4000,"description":"Work","quantity":"1","unit_price_cents":100}]}`,
		http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/sales-orders/"+itoa(order.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, "/api/v1/sales-orders/"+itoa(order.ID), writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodPatch, "/api/v1/sales-orders/"+itoa(order.ID), writer.Plaintext, "",
		`{"contact_id":602,"order_date":"2026-04-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`,
		http.StatusNotFound)
	a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(order.ID)+"/fulfill", writer.Plaintext, "",
		`{"lines":{"`+itoa(order.Lines[0].ID)+`":"1"}}`, http.StatusNotFound)
	a.request(http.MethodDelete, "/api/v1/sales-orders/"+itoa(order.ID), writer.Plaintext, "", "", http.StatusNotFound)
	orderList := a.request(http.MethodGet, "/api/v1/sales-orders", writer.Plaintext, "", "", http.StatusOK)
	if strings.Contains(orderList.Body.String(), order.OrderNo) {
		t.Fatalf("deleted sales order leaked into list: %s", orderList.Body)
	}

	transfer := readData[transferResource](t, a.request(http.MethodPost, "/api/v1/transfers", writer.Plaintext, "",
		`{"post":false,"from_account_id":1010,"to_account_id":1020,"transfer_date":"2026-04-03","from_amount_cents":500,"to_amount_cents":500}`,
		http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/transfers/"+itoa(transfer.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, "/api/v1/transfers/"+itoa(transfer.ID), writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodPatch, "/api/v1/transfers/"+itoa(transfer.ID), writer.Plaintext, "",
		`{"post":false,"from_account_id":1010,"to_account_id":1020,"transfer_date":"2026-04-04","from_amount_cents":500,"to_amount_cents":500}`,
		http.StatusNotFound)
	a.request(http.MethodPost, "/api/v1/transfers/"+itoa(transfer.ID)+"/post", writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, "/api/v1/transfers/"+itoa(transfer.ID), writer.Plaintext, "", "", http.StatusNotFound)
	transferList := a.request(http.MethodGet, "/api/v1/transfers", writer.Plaintext, "", "", http.StatusOK)
	if strings.Contains(transferList.Body.String(), transfer.TransferNo) {
		t.Fatalf("deleted transfer leaked into list: %s", transferList.Body)
	}
}
