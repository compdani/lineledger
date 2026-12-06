package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestDepositPickerCustomerReceiptAndCompanyScope(t *testing.T) {
	p := newPagesEnv(t)
	undeposited := p.insertAccount(p.company, 7020, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	// The foreign company's row deliberately names this company's account and
	// contact to exercise the query's receipt-company predicate independently.
	seed := func(company string, id int64, no, status, account string) {
		p.saveRecord(ledger.CollectionCustomerReceipts, map[string]any{
			"company": company, "public_id": id, "receipt_no": no, "receipt_date": "2026-11-04",
			"contact": p.customer.Id, "deposit_to_account": account, "amount_cents": 1900, "status": status,
		})
	}
	other := p.saveRecord("companies", map[string]any{
		"name": "Foreign Picker Company", "slug": "foreign-picker", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": "2026-01-01 00:00:00.000Z",
	})
	seed(p.company.Id, 8101, "REC-PICK", "posted", undeposited.Id)
	seed(p.company.Id, 8102, "REC-DRAFT", "draft", undeposited.Id)
	seed(p.company.Id, 8103, "REC-DIRECT", "posted", p.bankAccount.Id)
	seed(other.Id, 8104, "REC-FOREIGN", "posted", undeposited.Id)
	const path = "/deposits/undeposited-receipts"
	picker := func(query string, want int, selected bool) {
		t.Helper()
		_, b := p.do(t, http.MethodGet, p.base+path+query, "", p.ownerTok, http.StatusOK)
		got := decodeJSON[struct {
			Items []ledger.DepositReceiptOption
		}](t, b).Items
		if len(got) != want || (want > 0 && (got[0].ID != 8101 || got[0].Source != "customer" || got[0].Amount != 1900 || got[0].Included != selected)) {
			t.Fatalf("deposit receipt options: %+v", got)
		}
	}
	picker("", 1, false)
	newDeposit := `{"bank_account_id":7001,"deposit_date":"2026-11-06","lines":[{"customer_receipt_id":8101}]}`
	_, b := p.do(t, http.MethodPost, p.base+"/deposits", newDeposit, p.ownerTok, http.StatusCreated)
	deposit := decodeJSON[ledger.DepositResult](t, b)
	picker("", 0, false)
	picker(fmt.Sprintf("?deposit=%d", deposit.ID), 1, true)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/deposits/%d/actions/post", p.base, deposit.ID), "", p.ownerTok, http.StatusOK)
	picker("", 0, false)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/deposits/%d/actions/void", p.base, deposit.ID), "", p.ownerTok, http.StatusOK)
	picker("", 1, false)
	p.do(t, http.MethodGet, p.base+path+"?deposit=8104", "", p.ownerTok, http.StatusNotFound)
	p.do(t, http.MethodGet, strings.Replace(p.base, "juniper-co", "foreign-picker", 1)+path, "", p.ownerTok, http.StatusNotFound)
}

func TestDepositPickerIncludesSalesAndRefundReceiptsWithReference(t *testing.T) {
	p := newPagesEnv(t)
	undeposited := p.insertAccount(p.company, 7021, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	p.saveRecord(ledger.CollectionSalesReceipts, map[string]any{
		"company": p.company.Id, "public_id": 8111, "sales_receipt_no": "SR-PICK", "receipt_date": "2026-11-02",
		"contact": p.customer.Id, "deposit_to_account": undeposited.Id, "total_cents": 4200,
		"status": "posted", "reference": "SALE-REF",
	})
	p.saveRecord(ledger.CollectionCustomerReceipts, map[string]any{
		"company": p.company.Id, "public_id": 8112, "receipt_no": "REC-REFUND", "receipt_date": "2026-11-03",
		"contact": p.customer.Id, "deposit_to_account": undeposited.Id, "amount_cents": -700,
		"status": "posted", "reference": "CARD-REFUND",
	})
	_, body := p.do(t, http.MethodGet, p.base+"/deposits/undeposited-receipts", "", p.ownerTok, http.StatusOK)
	items := decodeJSON[struct {
		Items []ledger.DepositReceiptOption `json:"items"`
	}](t, body).Items
	if len(items) != 2 {
		t.Fatalf("deposit receipt options = %+v", items)
	}
	byNumber := map[string]ledger.DepositReceiptOption{}
	for _, item := range items {
		byNumber[item.Number] = item
	}
	sale, refund := byNumber["SR-PICK"], byNumber["REC-REFUND"]
	if sale.Source != "sales" || sale.Amount != 4200 || sale.Reference != "SALE-REF" ||
		refund.Source != "customer" || refund.Amount != -700 || refund.Reference != "CARD-REFUND" {
		t.Fatalf("sales/refund options = %+v / %+v", sale, refund)
	}
}

func TestStaffCustomerReceiptPaginationBeyondFiveHundred(t *testing.T) {
	p := newPagesEnv(t)
	if err := p.app.RunInTransaction(func(tx core.App) error {
		for i := range 525 {
			_, err := tx.DB().Insert(ledger.CollectionCustomerReceipts, dbx.Params{
				"id": fmt.Sprintf("testreceipt%04d", i), "company": p.company.Id,
				"public_id": i + 8200, "receipt_date": "2026-11-04", "receipt_no": fmt.Sprintf("REC-%04d", i),
				"contact": p.customer.Id, "deposit_to_account": p.bankAccount.Id, "status": "draft", "amount_cents": 100,
			}).Execute()
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, b := p.do(t, http.MethodGet, p.base+"/customer-receipts?q=Acme&page=21&per_page=25", "", p.ownerTok, http.StatusOK)
	got := decodeJSON[struct {
		Items []struct {
			ID      int64  `json:"id"`
			Account string `json:"deposit_account_name"`
		}
		Meta struct{ Page, Total int }
	}](t, b)
	if len(got.Items) != 25 || got.Items[0].ID != 8224 || got.Items[0].Account != "Chequing" || got.Meta.Page != 21 || got.Meta.Total != 525 {
		t.Fatalf("receipt page 21: %+v", got)
	}
}

// TestChequeKeepsWorkingForAContactWithACountryName: payee_country holds two
// letters, and a directory entry may hold a name.
func TestChequeKeepsWorkingForAContactWithACountryName(t *testing.T) {
	p := newPagesEnv(t)
	p.vendorA.Set("billing_line1", "1 Main")
	p.vendorA.Set("billing_country", "USA")
	if err := p.app.SaveNoValidate(p.vendorA); err != nil {
		t.Fatal(err)
	}
	p.do(t, http.MethodPost, p.base+"/cheques", `{"bank_account_id":7001,"cheque_no":"5001","cheque_date":"2026-06-01","payee_contact_id":7101,"lines":[{"account_id":7003,"amount_cents":1000,"description":"Paper"}]}`, p.ownerTok, http.StatusCreated)
}

// TestDepositPickerShowsForeignReceiptsInHomeCurrency: Undeposited Funds holds
// the receipt's home amount.
func TestDepositPickerShowsForeignReceiptsInHomeCurrency(t *testing.T) {
	p := newPagesEnv(t)
	undeposited := p.insertAccount(p.company, 7022, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	p.saveRecord(ledger.CollectionCustomerReceipts, map[string]any{
		"company": p.company.Id, "public_id": 8121, "receipt_no": "REC-EUR", "receipt_date": "2026-11-02",
		"contact": p.customer.Id, "deposit_to_account": undeposited.Id, "amount_cents": 10000,
		"currency_code": "EUR", "fx_rate": "1.1", "home_amount_cents": 11000, "status": "posted",
	})
	_, body := p.do(t, http.MethodGet, p.base+"/deposits/undeposited-receipts", "", p.ownerTok, http.StatusOK)
	items := decodeJSON[struct {
		Items []ledger.DepositReceiptOption `json:"items"`
	}](t, body).Items
	if len(items) != 1 || items[0].Amount != 11000 {
		t.Fatalf("foreign receipt option = %+v, want 11000", items)
	}
}
