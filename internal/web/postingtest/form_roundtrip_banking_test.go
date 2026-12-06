package postingtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

type documentFixture struct {
	env      *bankRecTestEnv
	ap       int64
	ar       int64
	bank     int64
	bank2    int64
	expense  int64
	income   int64
	taxPay   int64
	taxCode  int64
	taxCode2 int64
	terms    int64
	class    int64
	location int64
	fund     int64
	item     int64
	vendor   int64
	customer int64
	employee int64
	method   int64
	undep    int64
}

func newDocumentFixture(t *testing.T) *documentFixture {
	t.Helper()
	env := newBankRecTestEnv(t)
	f := &documentFixture{env: env}
	ap := env.insertAccount(env.company, 9702000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := env.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	ar := env.insertAccount(env.company, 9701100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	f.ap, f.ar = 9702000, 9701100
	f.bank = 9701000
	env.insertAccount(env.company, f.bank, "1000", "Chequing", "asset", "bank", "debit", "")
	f.bank2 = 9701001
	env.insertAccount(env.company, f.bank2, "1010", "Savings", "asset", "bank", "debit", "")
	f.expense = 9706000
	expenseRecord := env.insertAccount(env.company, f.expense, "6000", "Supplies", "expense", "expense", "debit", "")
	f.income = 9704000
	incomeRecord := env.insertAccount(env.company, f.income, "4000", "Sales", "income", "income", "credit", "")
	f.undep = 9701050
	env.insertAccount(env.company, f.undep, "1050", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	f.taxPay = 9702100
	taxPayRecord := env.insertAccount(env.company, f.taxPay, "2100", "Tax Payable", "liability", "tax_payable", "credit", "")

	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 970101, "company": env.company.Id, "name": "State", "liability_account": taxPayRecord.Id, "is_active": true,
	})
	_ = agency
	primary := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 970201, "company": env.company.Id, "code": "ST", "name": "State tax",
		"tax_agency": agency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	secondary := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 970202, "company": env.company.Id, "code": "CT", "name": "City tax",
		"tax_agency": agency.Id, "rate": "2", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	f.taxCode, f.taxCode2 = int64(primary.GetFloat("public_id")), int64(secondary.GetFloat("public_id"))
	terms := env.saveRecord("payment_terms", map[string]any{
		"public_id": 970401, "company": env.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	f.terms = int64(terms.GetFloat("public_id"))
	class := env.saveRecord("classifications", map[string]any{"public_id": 970501, "company": env.company.Id, "name": "Ops", "is_active": true})
	location := env.saveRecord("locations", map[string]any{"public_id": 970601, "company": env.company.Id, "name": "Warehouse", "is_active": true})
	fund := env.saveRecord("funds", map[string]any{"public_id": 970701, "company": env.company.Id, "name": "General", "fund_type": "general", "is_active": true})
	f.class, f.location, f.fund = int64(class.GetFloat("public_id")), int64(location.GetFloat("public_id")), int64(fund.GetFloat("public_id"))
	item := env.saveRecord("items", map[string]any{
		"public_id": 970301, "company": env.company.Id, "name": "Widget", "sku": "W-1",
		"type": "service", "expense_account": expenseRecord.Id, "income_account": incomeRecord.Id,
		"default_price_cents": 2500, "is_active": true,
		"default_tax_code": primary.Id, "default_secondary_tax_code": secondary.Id,
	})
	f.item = int64(item.GetFloat("public_id"))
	f.vendor = 970801
	insertPurchasingVendor(t, env, f.vendor, "Fixture Vendor")
	customer := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 970802, "company": env.company.Id, "display_name": "Fixture Customer",
		"is_customer": true, "is_active": true,
	})
	f.customer = int64(customer.GetFloat("public_id"))
	employee := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 970803, "company": env.company.Id, "display_name": "Fixture Employee",
		"is_employee": true, "is_active": true,
	})
	f.employee = int64(employee.GetFloat("public_id"))
	method := env.saveRecord("payment_methods", map[string]any{
		"public_id": 970901, "company": env.company.Id, "name": "Cheque", "is_cheque": true, "is_active": true,
	})
	f.method = int64(method.GetFloat("public_id"))
	return f
}

func (f *documentFixture) path(suffix string) string {
	return web.APIPrefix + "/companies/juniper-co" + suffix
}

func (f *documentFixture) post(t *testing.T, suffix string, body map[string]any, want int) *json.RawMessage {
	t.Helper()
	resp := f.env.doJSON(http.MethodPost, f.path(suffix), roundTripJSON(t, body), f.env.ownerTok, want)
	var raw json.RawMessage
	if err := json.Unmarshal(resp.Body.Bytes(), &raw); err != nil {
		t.Fatalf("%s response: %v body=%s", suffix, err, resp.Body)
	}
	return &raw
}

func (f *documentFixture) put(t *testing.T, suffix string, body map[string]any) {
	t.Helper()
	f.env.doJSON(http.MethodPut, f.path(suffix), roundTripJSON(t, body), f.env.ownerTok, http.StatusOK)
}

func (f *documentFixture) idPath(suffix string, id int64) string {
	return suffix + "/" + strconv.FormatInt(id, 10)
}

func recordIDByPublicID(t *testing.T, env *bankRecTestEnv, collection string, publicID int64) string {
	t.Helper()
	record, err := env.app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatalf("find %s public %d: %v", collection, publicID, err)
	}
	return record.Id
}

func snapshotHeader(t *testing.T, f *documentFixture, collection string, publicID int64) []documentRow {
	t.Helper()
	return snapshotRows(t, f.env.app, collection, "public_id = {:id}", map[string]any{"id": publicID})
}

// TestPurchaseOrderAndVendorCreditRoundTrip sends back the Vue form body from
// a loaded record, including the secondary tax code, service date, discount and
// reporting dimensions the first port dropped.
func TestPurchaseOrderAndVendorCreditRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)

	poLine := map[string]any{
		"account_id": f.expense, "item_id": f.item, "description": "Widget", "quantity": "3",
		"unit_price_cents": 2500, "tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
		"class_id": f.class, "location_id": f.location, "fund_id": f.fund, "line_discount_pct": "10",
	}
	poBody := map[string]any{
		"contact_id": f.vendor, "po_no": "RT-PO-1", "po_date": "2026-03-01", "expected_date": "2026-03-10",
		"terms_id": f.terms, "memo": "PO memo", "vendor_message": "Ship fast", "ship_to": "Dock 2",
		"lines": []any{poLine},
	}
	resp := f.post(t, "/purchase-orders", poBody, http.StatusCreated)
	var po ledger.PurchaseOrderResult
	if err := json.Unmarshal(*resp, &po); err != nil {
		t.Fatal(err)
	}
	if po.ExpectedDate != "2026-03-10" || po.TermsID != f.terms || po.VendorMessage != "Ship fast" ||
		po.ShipTo != "Dock 2" || po.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		po.Lines[0].ItemID != f.item || po.Lines[0].ClassID != f.class ||
		po.Lines[0].LocationID != f.location || po.Lines[0].FundID != f.fund ||
		po.Lines[0].LineDiscountPct != "10" {
		t.Fatalf("purchase order lost fields on create: %s", resp)
	}
	before := snapshotHeader(t, f, ledger.CollectionPurchaseOrders, po.ID)
	beforeLines := snapshotRows(t, f.env.app, ledger.CollectionPurchaseOrderLines, "purchase_order = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionPurchaseOrders, po.ID)})
	update := map[string]any{
		"contact_id": po.ContactID, "po_no": po.PONo, "po_date": po.PODate, "expected_date": po.ExpectedDate,
		"terms_id": po.TermsID, "memo": po.Memo, "vendor_message": po.VendorMessage, "ship_to": po.ShipTo,
		"lines": []any{map[string]any{
			"account_id": po.Lines[0].AccountID, "item_id": po.Lines[0].ItemID, "description": po.Lines[0].Description,
			"quantity": po.Lines[0].Quantity, "unit_price_cents": po.Lines[0].UnitPriceCents,
			"tax_code_id": po.Lines[0].TaxCodeID, "secondary_tax_code_id": po.Lines[0].SecondaryTaxCodeID,
			"class_id": po.Lines[0].ClassID, "location_id": po.Lines[0].LocationID, "fund_id": po.Lines[0].FundID,
			"line_discount_pct": po.Lines[0].LineDiscountPct,
		}},
	}
	f.put(t, f.idPath("/purchase-orders", po.ID), update)
	after := snapshotHeader(t, f, ledger.CollectionPurchaseOrders, po.ID)
	afterLines := snapshotRows(t, f.env.app, ledger.CollectionPurchaseOrderLines, "purchase_order = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionPurchaseOrders, po.ID)})
	assertDocumentUnchanged(t, "purchase order", before, after)
	assertDocumentUnchanged(t, "purchase order lines", beforeLines, afterLines)

	vcLine := map[string]any{
		"account_id": f.expense, "item_id": f.item, "description": "Return", "service_date": "2026-03-02",
		"quantity": "2", "unit_price_cents": 2500, "tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
		"class_id": f.class, "location_id": f.location, "fund_id": f.fund, "line_discount_pct": "5",
	}
	vcBody := map[string]any{
		"contact_id": f.vendor, "vendor_credit_no": "RT-VC-1", "vendor_credit_date": "2026-03-02",
		"memo": "Credit memo", "vendor_message": "Thanks", "lines": []any{vcLine},
	}
	resp = f.post(t, "/vendor-credits", vcBody, http.StatusCreated)
	var vc ledger.VendorCreditResult
	if err := json.Unmarshal(*resp, &vc); err != nil {
		t.Fatal(err)
	}
	if vc.Lines[0].ServiceDate != "2026-03-02" || vc.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		vc.Lines[0].ClassID != f.class || vc.Lines[0].LocationID != f.location ||
		vc.Lines[0].FundID != f.fund || vc.Lines[0].LineDiscountPct != "5" ||
		vc.VendorMessage != "Thanks" {
		t.Fatalf("vendor credit lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionVendorCredits, vc.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionVendorCreditLines, "vendor_credit = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionVendorCredits, vc.ID)})
	f.updateVendorCredit(t, vc)
	after = snapshotHeader(t, f, ledger.CollectionVendorCredits, vc.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionVendorCreditLines, "vendor_credit = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionVendorCredits, vc.ID)})
	assertDocumentUnchanged(t, "vendor credit", before, after)
	assertDocumentUnchanged(t, "vendor credit lines", beforeLines, afterLines)
}

func (f *documentFixture) updateVendorCredit(t *testing.T, vc ledger.VendorCreditResult) {
	t.Helper()
	f.put(t, f.idPath("/vendor-credits", vc.ID), map[string]any{
		"contact_id": vc.ContactID, "vendor_credit_no": vc.VendorCreditNo, "vendor_credit_date": vc.CreditDate,
		"memo": vc.Memo, "vendor_message": vc.VendorMessage,
		"lines": []any{map[string]any{
			"account_id": vc.Lines[0].AccountID, "item_id": vc.Lines[0].ItemID, "description": vc.Lines[0].Description,
			"service_date": vc.Lines[0].ServiceDate, "quantity": vc.Lines[0].Quantity,
			"unit_price_cents": vc.Lines[0].UnitPriceCents, "tax_code_id": vc.Lines[0].TaxCodeID,
			"secondary_tax_code_id": vc.Lines[0].SecondaryTaxCodeID,
			"class_id":              vc.Lines[0].ClassID, "location_id": vc.Lines[0].LocationID, "fund_id": vc.Lines[0].FundID,
			"line_discount_pct": vc.Lines[0].LineDiscountPct,
		}},
	})
}

// TestExpenseChequeDepositTransferRoundTrip covers the four banking/pay-now
// editors whose line fields the Go collections already carry.
func TestExpenseChequeDepositTransferRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)

	// Expense.
	expenseBody := map[string]any{
		"payment_account_id": f.bank, "payment_method_id": f.method, "reference": "EXP-REF",
		"expense_date": "2026-03-03", "payee_contact_id": f.vendor, "payee_name": "Fixture Vendor",
		"memo": "Expense memo", "lines": []any{map[string]any{
			"account_id": f.expense, "description": "Supplies", "amount_cents": 10000,
			"tax_code_id": f.taxCode, "tax_override_cents": 450,
			"secondary_tax_code_id": f.taxCode2, "secondary_tax_override_cents": 120,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp := f.post(t, "/expenses", expenseBody, http.StatusCreated)
	var expense ledger.ExpenseResult
	if err := json.Unmarshal(*resp, &expense); err != nil {
		t.Fatal(err)
	}
	if expense.Lines[0].TaxOverrideCents == nil || *expense.Lines[0].TaxOverrideCents != 450 ||
		expense.Lines[0].SecondaryTaxOverrideCents == nil || *expense.Lines[0].SecondaryTaxOverrideCents != 120 ||
		expense.Lines[0].ClassID != f.class || expense.Lines[0].LocationID != f.location ||
		expense.Lines[0].FundID != f.fund {
		t.Fatalf("expense lost fields on create: %s", resp)
	}
	before := snapshotHeader(t, f, ledger.CollectionExpenses, expense.ID)
	beforeLines := snapshotRows(t, f.env.app, ledger.CollectionExpenseLines, "expense = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionExpenses, expense.ID)})
	f.put(t, f.idPath("/expenses", expense.ID), map[string]any{
		"payment_account_id": expense.PaymentAccountID, "payment_method_id": expense.PaymentMethodID,
		"reference": expense.Reference, "expense_date": expense.ExpenseDate,
		"payee_contact_id": expense.PayeeContactID, "payee_name": expense.PayeeName, "memo": expense.Memo,
		"lines": []any{map[string]any{
			"account_id": expense.Lines[0].AccountID, "description": expense.Lines[0].Description,
			"amount_cents": expense.Lines[0].AmountCents, "tax_code_id": expense.Lines[0].TaxCodeID,
			"tax_override_cents":           expense.Lines[0].TaxOverrideCents,
			"secondary_tax_code_id":        expense.Lines[0].SecondaryTaxCodeID,
			"secondary_tax_override_cents": expense.Lines[0].SecondaryTaxOverrideCents,
			"class_id":                     expense.Lines[0].ClassID, "location_id": expense.Lines[0].LocationID,
			"fund_id": expense.Lines[0].FundID,
		}},
	})
	after := snapshotHeader(t, f, ledger.CollectionExpenses, expense.ID)
	afterLines := snapshotRows(t, f.env.app, ledger.CollectionExpenseLines, "expense = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionExpenses, expense.ID)})
	assertDocumentUnchanged(t, "expense", before, after)
	assertDocumentUnchanged(t, "expense lines", beforeLines, afterLines)

	// Cheque with a snapshotted payee address and both tax overrides.
	chequeBody := map[string]any{
		"bank_account_id": f.bank, "cheque_no": "RT-CHQ-1", "cheque_date": "2026-03-04",
		"payee_contact_id": f.vendor, "payee_name": "Fixture Vendor", "memo": "Cheque memo",
		"payee_address": map[string]any{
			"line1": "1 Main St", "line2": "Suite 2", "city": "Springfield", "region": "IL",
			"postal_code": "62701", "country": "US",
		},
		"lines": []any{map[string]any{
			"account_id": f.expense, "description": "Supplies", "amount_cents": 5000,
			"tax_code_id": f.taxCode, "tax_override_cents": 200,
			"secondary_tax_code_id": f.taxCode2, "secondary_tax_override_cents": 75,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/cheques", chequeBody, http.StatusCreated)
	var cheque roundTripCheque
	if err := json.Unmarshal(*resp, &cheque); err != nil {
		t.Fatal(err)
	}
	if cheque.PayeeLine1 != "1 Main St" || cheque.PayeeCity != "Springfield" || cheque.PayeeCountry != "US" ||
		cheque.Lines[0].TaxOverrideCents == nil || *cheque.Lines[0].TaxOverrideCents != 200 ||
		cheque.Lines[0].SecondaryTaxOverrideCents == nil || *cheque.Lines[0].SecondaryTaxOverrideCents != 75 ||
		cheque.Lines[0].ClassID != f.class || cheque.Lines[0].LocationID != f.location || cheque.Lines[0].FundID != f.fund {
		t.Fatalf("cheque lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionCheques, cheque.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionChequeLines, "cheque = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCheques, cheque.ID)})
	f.put(t, f.idPath("/cheques", cheque.ID), map[string]any{
		"bank_account_id": cheque.BankAccountID, "cheque_no": cheque.ChequeNo, "cheque_date": cheque.ChequeDate,
		"payee_contact_id": cheque.PayeeContactID, "payee_name": cheque.PayeeName, "memo": cheque.Memo,
		"payee_address": map[string]any{
			"line1": cheque.PayeeLine1, "line2": cheque.PayeeLine2, "city": cheque.PayeeCity,
			"region": cheque.PayeeRegion, "postal_code": cheque.PayeePostalCode, "country": cheque.PayeeCountry,
		},
		"lines": []any{map[string]any{
			"account_id": cheque.Lines[0].AccountID, "description": cheque.Lines[0].Description,
			"amount_cents": cheque.Lines[0].AmountCents, "tax_code_id": cheque.Lines[0].TaxCodeID,
			"tax_override_cents":           cheque.Lines[0].TaxOverrideCents,
			"secondary_tax_code_id":        cheque.Lines[0].SecondaryTaxCodeID,
			"secondary_tax_override_cents": cheque.Lines[0].SecondaryTaxOverrideCents,
			"class_id":                     cheque.Lines[0].ClassID, "location_id": cheque.Lines[0].LocationID,
			"fund_id": cheque.Lines[0].FundID,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionCheques, cheque.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionChequeLines, "cheque = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCheques, cheque.ID)})
	assertDocumentUnchanged(t, "cheque", before, after)
	assertDocumentUnchanged(t, "cheque lines", beforeLines, afterLines)

	// Deposit with one manual other line.
	depositBody := map[string]any{
		"bank_account_id": f.bank, "deposit_no": "RT-DEP-1", "deposit_date": "2026-03-05", "memo": "Deposit memo",
		"lines": []any{map[string]any{
			"account_id": f.income, "description": "Cash sale", "amount_cents": 7500,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/deposits", depositBody, http.StatusCreated)
	var deposit roundTripDeposit
	if err := json.Unmarshal(*resp, &deposit); err != nil {
		t.Fatal(err)
	}
	if deposit.Lines[0].ClassID != f.class || deposit.Lines[0].LocationID != f.location || deposit.Lines[0].FundID != f.fund {
		t.Fatalf("deposit lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionDeposits, deposit.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionDepositLines, "deposit = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionDeposits, deposit.ID)})
	f.put(t, f.idPath("/deposits", deposit.ID), map[string]any{
		"bank_account_id": deposit.BankAccountID, "deposit_no": deposit.DepositNo,
		"deposit_date": deposit.DepositDate, "memo": deposit.Memo,
		"lines": []any{map[string]any{
			"account_id": deposit.Lines[0].AccountID, "description": deposit.Lines[0].Description,
			"amount_cents": deposit.Lines[0].AmountCents, "class_id": deposit.Lines[0].ClassID,
			"location_id": deposit.Lines[0].LocationID, "fund_id": deposit.Lines[0].FundID,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionDeposits, deposit.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionDepositLines, "deposit = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionDeposits, deposit.ID)})
	assertDocumentUnchanged(t, "deposit", before, after)
	assertDocumentUnchanged(t, "deposit lines", beforeLines, afterLines)

	// Transfer.
	transferBody := map[string]any{
		"from_account_id": f.bank, "to_account_id": f.bank2, "transfer_no": "RT-TRF-1",
		"transfer_date": "2026-03-06", "from_amount_cents": 12345, "to_amount_cents": 12345, "memo": "Sweep",
	}
	resp = f.post(t, "/transfers", transferBody, http.StatusCreated)
	var transfer ledger.TransferResult
	if err := json.Unmarshal(*resp, &transfer); err != nil {
		t.Fatal(err)
	}
	if transfer.FromAmountCents != 12345 || transfer.ToAmountCents != 12345 || transfer.Memo != "Sweep" {
		t.Fatalf("transfer lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionTransfers, transfer.ID)
	f.put(t, f.idPath("/transfers", transfer.ID), map[string]any{
		"from_account_id": transfer.FromAccountID, "to_account_id": transfer.ToAccountID,
		"transfer_no": transfer.TransferNo, "transfer_date": transfer.TransferDate,
		"from_amount_cents": transfer.FromAmountCents, "to_amount_cents": transfer.ToAmountCents,
		"memo": transfer.Memo,
	})
	after = snapshotHeader(t, f, ledger.CollectionTransfers, transfer.ID)
	assertDocumentUnchanged(t, "transfer", before, after)
}

type roundTripCheque struct {
	ID              int64  `json:"id"`
	BankAccountID   int64  `json:"bank_account_id"`
	ChequeNo        string `json:"cheque_no"`
	ChequeDate      string `json:"cheque_date"`
	PayeeContactID  int64  `json:"payee_contact_id"`
	PayeeName       string `json:"payee_name"`
	Memo            string `json:"memo"`
	PayeeLine1      string `json:"payee_line1"`
	PayeeLine2      string `json:"payee_line2"`
	PayeeCity       string `json:"payee_city"`
	PayeeRegion     string `json:"payee_region"`
	PayeePostalCode string `json:"payee_postal_code"`
	PayeeCountry    string `json:"payee_country"`
	Lines           []struct {
		AccountID                 int64  `json:"account_id"`
		Description               string `json:"description"`
		AmountCents               int64  `json:"amount_cents"`
		TaxCodeID                 int64  `json:"tax_code_id"`
		TaxOverrideCents          *int64 `json:"tax_override_cents"`
		SecondaryTaxCodeID        int64  `json:"secondary_tax_code_id"`
		SecondaryTaxOverrideCents *int64 `json:"secondary_tax_override_cents"`
		ClassID                   int64  `json:"class_id"`
		LocationID                int64  `json:"location_id"`
		FundID                    int64  `json:"fund_id"`
	} `json:"lines"`
}

type roundTripDeposit struct {
	ID            int64  `json:"id"`
	BankAccountID int64  `json:"bank_account_id"`
	DepositNo     string `json:"deposit_no"`
	DepositDate   string `json:"deposit_date"`
	Memo          string `json:"memo"`
	Lines         []struct {
		AccountID   int64  `json:"account_id"`
		Description string `json:"description"`
		AmountCents int64  `json:"amount_cents"`
		ClassID     int64  `json:"class_id"`
		LocationID  int64  `json:"location_id"`
		FundID      int64  `json:"fund_id"`
	} `json:"lines"`
}

// TestBillPaymentRoundTrip saves and reloads a bill payment with every header
// field and an application, proving a reopened payment keeps its source,
// method, reference, memo and amount.
func TestBillPaymentRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	billBody := map[string]any{
		"contact_id": f.vendor, "bill_no": "RT-PAY-BILL-1", "bill_date": "2026-08-01", "due_date": "2026-08-31",
		"lines": []any{map[string]any{
			"account_id": f.expense, "description": "Pay me", "quantity": "1", "unit_price_cents": 5000,
		}},
	}
	resp := f.post(t, "/bills", billBody, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(*resp, &bill); err != nil {
		t.Fatal(err)
	}
	f.env.doJSON(http.MethodPost, f.path(f.idPath("/bills", bill.ID)+"/actions/post"), "", f.env.ownerTok, http.StatusOK)

	paymentBody := map[string]any{
		"contact_id": f.vendor, "payment_type": "vendor", "payment_no": "RT-PAY-1",
		"payment_date": "2026-08-05", "paid_from_account_id": f.bank, "payment_method_id": f.method,
		"reference": "CHQ-1", "amount_cents": 5000, "memo": "Payment memo",
		"applications": []any{map[string]any{"bill_id": bill.ID, "amount_cents": 5000}},
	}
	resp = f.post(t, "/bill-payments", paymentBody, http.StatusCreated)
	var payment ledger.BillPaymentResult
	if err := json.Unmarshal(*resp, &payment); err != nil {
		t.Fatal(err)
	}
	if payment.PaymentMethodID != f.method || payment.Reference != "CHQ-1" || payment.Memo != "Payment memo" ||
		len(payment.Applications) != 1 || payment.Applications[0].BillID != bill.ID {
		t.Fatalf("bill payment lost fields on create: %s", resp)
	}
	before := snapshotHeader(t, f, ledger.CollectionBillPayments, payment.ID)
	beforeApps := snapshotRows(t, f.env.app, ledger.CollectionBillPaymentApplications, "bill_payment = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionBillPayments, payment.ID)})
	f.put(t, f.idPath("/bill-payments", payment.ID), map[string]any{
		"contact_id": payment.ContactID, "payment_type": payment.PaymentType, "payment_no": payment.PaymentNo,
		"payment_date": payment.PaymentDate, "paid_from_account_id": payment.PaidFromAccountID,
		"payment_method_id": payment.PaymentMethodID, "reference": payment.Reference,
		"amount_cents": payment.AmountCents, "memo": payment.Memo,
		"applications": []any{map[string]any{
			"bill_id": payment.Applications[0].BillID, "amount_cents": payment.Applications[0].AmountCents,
		}},
	})
	// The new PUT route keeps the same audience gate: anonymous is refused, a
	// member without Vendors is refused, and another company's slug cannot see
	// this payment.
	f.env.doJSON(http.MethodPut, f.path(f.idPath("/bill-payments", payment.ID)), `{}`, "", http.StatusUnauthorized)
	viewer, viewerTok := f.env.createStaffMember(f.env.company, "Viewer", "viewer-roundtrip@example.test", auth.RoleCustom, nil)
	_ = viewer
	f.env.doJSON(http.MethodPut, f.path(f.idPath("/bill-payments", payment.ID)), `{}`, viewerTok, http.StatusForbidden)
	other := f.env.saveRecord("companies", map[string]any{
		"name": "Other Roundtrip Co", "slug": "other-roundtrip", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	_ = other
	f.env.doJSON(http.MethodPut, web.APIPrefix+"/companies/other-roundtrip/bill-payments/"+strconv.FormatInt(payment.ID, 10), `{}`, f.env.ownerTok, http.StatusNotFound)
	after := snapshotHeader(t, f, ledger.CollectionBillPayments, payment.ID)
	afterApps := snapshotRows(t, f.env.app, ledger.CollectionBillPaymentApplications, "bill_payment = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionBillPayments, payment.ID)})
	assertDocumentUnchanged(t, "bill payment", before, after)
	assertDocumentUnchanged(t, "bill payment applications", beforeApps, afterApps)
}
