package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

type payrollPickerCase struct {
	name     string
	path     string
	token    func(*parityEnv) string
	role     string
	body     func(env *parityEnv, newName string) string
	broken   func(env *parityEnv, newName string) string
	wantCode int
}

func payrollPickerCases() []payrollPickerCase {
	return []payrollPickerCase{
		{
			name: "bills vendor", path: "/bills", role: "is_vendor", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.vendorsTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":%d,"description":"Supply","quantity":"1","unit_price_cents":1000}]}`,
					name, e.expense.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":99999999,"description":"Unknown account","quantity":"1","unit_price_cents":1000}]}`, name)
			},
		},
		{
			name: "invoices customer", path: "/invoices", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"invoice_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":%d,"description":"Work","quantity":"1","unit_price_cents":1000}]}`,
					name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"invoice_date":"2026-05-01","due_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "credit memo customer", path: "/credit-memos", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"credit_memo_date":"2026-05-01","lines":[{"account_id":%d,"description":"Return","quantity":"1","unit_price_cents":1000}]}`,
					name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"credit_memo_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "estimate customer", path: "/estimates", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"estimate_date":"2026-05-01","lines":[{"account_id":%d,"description":"Quote","quantity":"1","unit_price_cents":1000}]}`,
					name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"estimate_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "sales order customer", path: "/sales-orders", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"order_date":"2026-05-01","lines":[{"account_id":%d,"description":"Order","quantity":"1","unit_price_cents":1000}]}`,
					name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"order_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "sales receipt customer", path: "/sales-receipts", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"sales_receipt_no":"","receipt_date":"2026-05-01","deposit_to_account_id":%d,"reference":"","memo":"","lines":[{"account_id":%d,"description":"Sale","quantity":"1","unit_price_cents":1000}]}`,
					name, e.bank.GetInt("public_id"), e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"sales_receipt_no":"","receipt_date":"2026-05-01","deposit_to_account_id":%d,"reference":"","memo":"","lines":[]}`,
					name, e.bank.GetInt("public_id"))
			},
		},
		{
			name: "customer receipt customer", path: "/customer-receipts", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"receipt_date":"2026-05-01","deposit_to_account_id":%d,"amount_cents":1000,"applications":[]}`,
					name, e.bank.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"receipt_date":"2026-05-01","deposit_to_account_id":%d,"amount_cents":0,"applications":[]}`,
					name, e.bank.GetInt("public_id"))
			},
		},
		{
			name: "purchase order vendor", path: "/purchase-orders", role: "is_vendor", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.vendorsTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"po_date":"2026-05-01","lines":[{"account_id":%d,"description":"Stock","quantity":"1","unit_price_cents":1000}]}`,
					name, e.expense.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"po_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "vendor credit vendor", path: "/vendor-credits", role: "is_vendor", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.vendorsTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"vendor_credit_date":"2026-05-01","lines":[{"account_id":%d,"description":"Return","quantity":"1","unit_price_cents":1000}]}`,
					name, e.expense.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"vendor_credit_date":"2026-05-01","lines":[]}`, name)
			},
		},
		{
			name: "recurring document customer", path: "/recurring-documents/invoice", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.customersTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"name":"Monthly","memo":"","automation_mode":"draft","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-05-01","end_type":"never","end_date":"","max_occurrences":0,"lines":[{"account_id":%d,"description":"Work","quantity":"1","unit_price_cents":1000}]}`,
					name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"name":"Monthly","memo":"","automation_mode":"draft","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-05-01","end_type":"never","end_date":"","max_occurrences":0,"lines":[]}`, name)
			},
		},
		{
			name: "cheque payee and line contact", path: "/cheques", role: "is_other_name", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.bankingTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"bank_account_id":%d,"cheque_no":"CHK-PICKER","payee_name":"","new_payee_name":%q,"cheque_date":"2026-05-01","memo":"","lines":[{"account_id":%d,"description":"Bill","amount_cents":1000,"new_contact_name":%q}]}`,
					e.bank.GetInt("public_id"), name, e.ap.GetInt("public_id"), name+" Vendor")
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"bank_account_id":%d,"payee_name":"","new_payee_name":%q,"cheque_date":"2026-05-01","memo":"","lines":[]}`,
					e.bank.GetInt("public_id"), name)
			},
		},
		{
			name: "expense payee", path: "/expenses", role: "is_other_name", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.vendorsTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"payment_account_id":%d,"expense_date":"2026-05-01","payee_name":"","new_payee_name":%q,"lines":[{"account_id":%d,"amount_cents":1000}]}`,
					e.bank.GetInt("public_id"), name, e.expense.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"payment_account_id":%d,"expense_date":"2026-05-01","payee_name":"","new_payee_name":%q,"lines":[]}`,
					e.bank.GetInt("public_id"), name)
			},
		},
		{
			name: "journal line customer", path: "/journal-entries", role: "is_customer", wantCode: http.StatusCreated,
			token: func(e *parityEnv) string { return e.accountingTok },
			body: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"date":"2026-05-01","memo":"","lines":[{"account_id":%d,"debit_cents":1000,"credit_cents":0,"memo":"","contact_id":0,"new_contact_name":%q},{"account_id":%d,"debit_cents":0,"credit_cents":1000,"memo":""}]}`,
					e.ar.GetInt("public_id"), name, e.income.GetInt("public_id"))
			},
			broken: func(e *parityEnv, name string) string {
				return fmt.Sprintf(`{"date":"2026-05-01","memo":"","lines":[{"account_id":%d,"debit_cents":1000,"credit_cents":0,"memo":"","contact_id":0,"new_contact_name":%q}]}`,
					e.ar.GetInt("public_id"), name)
			},
		},
	}
}

// TestEveryTypeToCreatePayrollLaneDocumentPicker proves every Vue document form
// can mint the contact Laravel's combo minted: the right role flag, one
// audit row, the document save, and no row when the save fails.
func TestEveryTypeToCreatePayrollLaneDocumentPicker(t *testing.T) {
	for _, tc := range payrollPickerCases() {
		t.Run(tc.name, func(t *testing.T) {
			env := newParityEnv(t)
			const base = web.APIPrefix + "/companies/parity-co"
			name := "New " + strings.ReplaceAll(tc.name, " ", "-")
			req := newJSONRequest(http.MethodPost, base+tc.path, tc.body(env, name))
			req.Header.Set("Idempotency-Key", "picker-"+strings.ReplaceAll(tc.name, " ", "-"))
			recorder := env.doRaw(bearerPayrollRequest(req, tc.token(env)))
			if recorder.Code != tc.wantCode {
				t.Fatalf("%s: status=%d want %d body=%s", tc.path, recorder.Code, tc.wantCode, recorder.Body.String())
			}
			contact, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
				"company = {:company} && display_name = {:name}", dbx.Params{"company": env.company.Id, "name": name})
			if err != nil {
				t.Fatalf("%s: contact was not created: %v", tc.path, err)
			}
			if !contact.GetBool(tc.role) || !contact.GetBool("is_active") {
				t.Fatalf("%s: contact role/active = %v/%v", tc.path, contact.GetBool(tc.role), contact.GetBool("is_active"))
			}
			audit, err := env.app.FindFirstRecordByFilter("ll_audit_rows",
				"company = {:company} && action = 'contact.created' && resource_id = {:resource}",
				dbx.Params{"company": env.company.Id, "resource": contact.Id})
			if err != nil || audit == nil {
				t.Fatalf("%s: contact.created audit missing: %v", tc.path, err)
			}

			if tc.path == "/cheques" {
				lineContact, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
					"company = {:company} && display_name = {:name}", dbx.Params{"company": env.company.Id, "name": name + " Vendor"})
				if err != nil || !lineContact.GetBool("is_vendor") {
					t.Fatalf("cheque line vendor missing: %v", err)
				}
			}

			// The same route with an unusable body must not leave a contact.
			doomed := "Doomed " + name
			broken := newJSONRequest(http.MethodPost, base+tc.path, tc.broken(env, doomed))
			broken.Header.Set("Idempotency-Key", "broken-"+strings.ReplaceAll(tc.name, " ", "-"))
			env.doRaw(bearerPayrollRequest(broken, tc.token(env)))
			rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
				"company = {:company} && display_name = {:name}", dbx.Params{"company": env.company.Id, "name": doomed})
			if err == nil || rec != nil {
				t.Fatalf("%s: failed save left contact %+v", tc.path, rec)
			}

			// A user without the document's section is refused before any contact.
			refused := "Refused " + name
			recorder = env.doRaw(bearerPayrollRequest(newJSONRequest(http.MethodPost, base+tc.path, tc.body(env, refused)), env.reportsTok))
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("%s: reports token status=%d body=%s", tc.path, recorder.Code, recorder.Body.String())
			}
			rec, err = env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
				"company = {:company} && display_name = {:name}", dbx.Params{"company": env.company.Id, "name": refused})
			if err == nil || rec != nil {
				t.Fatalf("%s: refused save left contact %+v", tc.path, rec)
			}
		})
	}
}

// TestPayrollLanePickerRefusesAnotherCompanysContact keeps the existing id
// checks intact now that forms may omit contact_id for a typed name.
func TestPayrollLanePickerRefusesAnotherCompanysContact(t *testing.T) {
	env := newParityEnv(t)
	const base = web.APIPrefix + "/companies/parity-co"
	other := env.contact(6199, "Other Company Customer", map[string]any{"is_customer": true, "is_vendor": true}, env.other)
	for _, tc := range payrollPickerCases() {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body(env, "Other")
			body = strings.Replace(body, `"contact_id":0,"new_contact_name":"Other",`, fmt.Sprintf(`"contact_id":%d,`, other.GetInt("public_id")), 1)
			if strings.Contains(body, `"new_contact_name":"Other"`) || strings.Contains(body, `"payee_name":"","new_payee_name":"Other"`) {
				body = strings.Replace(body, `"payee_name":"","new_payee_name":"Other",`, fmt.Sprintf(`"payee_contact_id":%d,"payee_name":"Other Company Customer",`, other.GetInt("public_id")), 1)
				body = strings.Replace(body, `,"new_contact_name":"Other Vendor"`, ``, 1)
			}
			recorder := env.doRaw(bearerPayrollRequest(newJSONRequest(http.MethodPost, base+tc.path, body), tc.token(env)))
			if recorder.Code < 400 {
				t.Fatalf("%s accepted another company's contact %d: %s", tc.path, other.GetInt("public_id"), recorder.Body.String())
			}
		})
	}
}

func bearerPayrollRequest(req *http.Request, token string) *http.Request {
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}
