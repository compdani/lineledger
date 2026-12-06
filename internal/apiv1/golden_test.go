package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// goldenSchema is the exact response contract for one resource, taken field by
// field from app/Http/Resources/Api/V1/*.php. Field kinds:
//
//	int, string, bool, number, date, datetime, array, object
//	nint, nstr, ndate, ndatetime, nobject (JSON null or the base type)
//	arr<int>, arr<int?>, arr<str>
//	obj:<name>, arr<obj:<name>> where <name> is in nested
type goldenSchema struct {
	fields map[string]string
	nested map[string]map[string]string
}

var goldenAddress = map[string]string{
	"line1": "nstr", "line2": "nstr", "city": "nstr", "region": "nstr", "postal_code": "nstr", "country": "nstr",
}

var goldenDocumentLine = map[string]string{
	"id": "int", "description": "nstr", "quantity": "string", "unit_price_cents": "int",
	"account_id": "int", "item_id": "nint", "tax_code_id": "nint", "secondary_tax_code_id": "nint",
	"line_subtotal_cents": "int", "line_tax_cents": "int", "secondary_tax_cents": "int", "line_total_cents": "int",
}

var goldenBillLine = map[string]string{
	"id": "int", "item_id": "nint", "account_id": "int", "description": "nstr", "quantity": "string",
	"unit_price_cents": "int", "tax_code_id": "nint", "secondary_tax_code_id": "nint",
	"line_subtotal_cents": "int", "line_tax_cents": "int", "secondary_tax_cents": "int", "line_total_cents": "int",
}

var goldenChequeLine = map[string]string{
	"id": "int", "account_id": "int", "contact_id": "nint", "description": "nstr", "amount_cents": "int",
	"tax_code_id": "nint", "secondary_tax_code_id": "nint", "tax_cents": "int", "secondary_tax_cents": "int",
}

var goldenSalesOrderLine = map[string]string{
	"id": "int", "description": "nstr", "qty_ordered": "string", "qty_invoiced": "string", "qty_backordered": "string",
	"unit_price_cents": "int", "account_id": "int", "item_id": "nint", "tax_code_id": "nint",
	"secondary_tax_code_id": "nint", "line_subtotal_cents": "int", "line_tax_cents": "int",
	"secondary_tax_cents": "int", "line_total_cents": "int",
}

var goldenJournalLine = map[string]string{
	"id": "int", "account_id": "int", "contact_id": "nint", "tax_code_id": "nint",
	"debit_cents": "int", "credit_cents": "int", "memo": "nstr",
	"currency_code": "nstr", "fx_rate": "nstr", "foreign_debit_cents": "int", "foreign_credit_cents": "int",
}

var goldenTaxLine = map[string]string{
	"id": "int", "bucket": "string", "amount_cents": "int", "entry_no": "string", "entry_date": "date",
	"journal_entry_id": "int", "journal_line_id": "int", "source_type": "string", "source_id": "nint",
	"doc_label": "string", "is_reversal": "bool",
}

var goldenTaxAdjustment = map[string]string{
	"id": "int", "kind": "string", "account_id": "int", "amount_cents": "int", "memo": "string",
}

var goldenResources = map[string]goldenSchema{
	"accounts": {
		fields: map[string]string{
			"id": "int", "code": "string", "name": "string", "type": "string", "subtype": "string",
			"normal_balance": "string", "currency_code": "nstr", "parent_id": "nint",
			"default_tax_code_id": "nint", "description": "nstr", "cash_flow_activity": "nstr",
			"is_system": "bool", "is_active": "bool", "balance_cents": "int", "created_at": "ndatetime",
		},
	},
	"asset-categories": {
		fields: map[string]string{
			"id": "int", "name": "string", "description": "nstr",
			"default_asset_account_id": "nint", "default_accumulated_depreciation_account_id": "nint",
			"default_depreciation_expense_account_id": "nint", "default_useful_life_months": "nint",
			"is_active": "bool", "created_at": "ndatetime",
		},
	},
	"assets": {
		fields: map[string]string{
			"id": "int", "asset_no": "string", "name": "string", "description": "nstr",
			"asset_category_id": "nint", "asset_account_id": "nint",
			"accumulated_depreciation_account_id": "nint", "depreciation_expense_account_id": "nint",
			"serial_number": "nstr", "location": "nstr", "acquired_date": "ndate", "in_service_date": "ndate",
			"cost_cents": "int", "salvage_value_cents": "int", "useful_life_months": "nint",
			"status": "nstr", "disposed_at": "ndate", "disposal_notes": "nstr", "notes": "nstr",
			"is_active": "bool", "source_type": "nstr", "source_id": "nint", "created_at": "ndatetime",
		},
	},
	"bank-reconciliations": {
		fields: map[string]string{
			"id": "int", "account_id": "int", "statement_date": "date",
			"beginning_balance_cents": "int", "ending_balance_cents": "int",
			"service_charge_cents": "int", "service_charge_date": "ndate",
			"service_charge_account_id": "nint", "service_charge_entry_id": "nint",
			"interest_earned_cents": "int", "interest_earned_date": "ndate",
			"interest_earned_account_id": "nint", "interest_earned_entry_id": "nint",
			"status": "string", "marked_line_ids": "arr<int>", "completed_at": "ndatetime",
			"completed_by_user_id": "nint",
		},
	},
	"bill-payments": {
		fields: map[string]string{
			"id": "int", "payment_no": "string", "payment_type": "string", "contact_id": "int",
			"payment_date": "date", "paid_from_account_id": "int", "payment_method_id": "nint",
			"reference": "nstr", "amount_cents": "int", "memo": "nstr", "status": "string",
			"posted_at": "ndatetime", "journal_entry_id": "nint", "applications": "arr<obj:billApplication>",
		},
		nested: map[string]map[string]string{
			"billApplication": {"id": "int", "bill_id": "int", "amount_cents": "int"},
		},
	},
	"bills": {
		fields: map[string]string{
			"id": "int", "bill_no": "string", "bill_type": "string", "contact_id": "int",
			"vendor_reference": "nstr", "bill_date": "date", "due_date": "ndate", "terms_id": "nint",
			"status": "string", "subtotal_cents": "int", "tax_cents": "int", "total_cents": "int",
			"amount_paid_cents": "int", "memo": "nstr", "posted_at": "ndatetime",
			"journal_entry_id": "nint", "lines": "arr<obj:billLine>",
		},
		nested: map[string]map[string]string{"billLine": goldenBillLine},
	},
	"cheques": {
		fields: map[string]string{
			"id": "int", "cheque_no": "string", "bank_account_id": "int", "cheque_date": "date",
			"payee_contact_id": "nint", "payee_name": "string", "credit_memo_id": "nint",
			"refunded_receipt_id": "nint", "from_invoice_id": "nint", "memo": "nstr",
			"amount_cents": "int", "status": "string", "posted_at": "ndatetime",
			"journal_entry_id": "nint", "payee_address": "obj:address", "lines": "arr<obj:chequeLine>",
		},
		nested: map[string]map[string]string{"address": goldenAddress, "chequeLine": goldenChequeLine},
	},
	"customers": {
		fields: map[string]string{
			"id": "int", "display_name": "string", "company_name": "nstr", "first_name": "nstr",
			"last_name": "nstr", "email": "nstr", "phone": "nstr", "tax_number": "nstr",
			"is_customer": "bool", "is_vendor": "bool", "is_employee": "bool",
			"invoice_emails_enabled": "bool", "reminder_emails_enabled": "bool",
			"billing_address": "obj:address", "shipping_address": "obj:address",
			"default_terms_id": "nint", "default_tax_code_id": "nint",
			"default_income_account_id": "nint", "notes": "nstr", "created_at": "ndatetime",
		},
		nested: map[string]map[string]string{"address": goldenAddress},
	},
	"credit-memos": {
		fields: map[string]string{
			"id": "int", "credit_memo_no": "string", "contact_id": "int", "sales_rep_id": "nint",
			"credit_memo_date": "date", "status": "string", "subtotal_cents": "int",
			"tax_cents": "int", "total_cents": "int", "memo": "nstr", "posted_at": "ndatetime",
			"journal_entry_id": "nint", "lines": "arr<obj:docLine>",
		},
		nested: map[string]map[string]string{"docLine": goldenDocumentLine},
	},
	"deposits": {
		fields: map[string]string{
			"id": "int", "deposit_no": "string", "bank_account_id": "int", "deposit_date": "date",
			"memo": "nstr", "amount_cents": "int", "status": "string", "posted_at": "ndatetime",
			"journal_entry_id": "nint", "lines": "arr<obj:depositLine>",
		},
		nested: map[string]map[string]string{
			"depositLine": {
				"id": "int", "customer_receipt_id": "nint", "account_id": "nint",
				"contact_id": "nint", "description": "nstr", "amount_cents": "int",
			},
		},
	},
	"employees": {
		fields: map[string]string{
			"id": "int", "display_name": "string", "company_name": "nstr", "first_name": "nstr",
			"last_name": "nstr", "email": "nstr", "phone": "nstr", "tax_number": "nstr",
			"is_customer": "bool", "is_vendor": "bool", "is_employee": "bool",
			"invoice_emails_enabled": "bool", "reminder_emails_enabled": "bool",
			"billing_address": "obj:address", "shipping_address": "obj:address",
			"default_terms_id": "nint", "default_tax_code_id": "nint",
			"default_income_account_id": "nint", "notes": "nstr", "created_at": "ndatetime",
		},
		nested: map[string]map[string]string{"address": goldenAddress},
	},
	"invoices": {
		fields: map[string]string{
			"id": "int", "invoice_no": "string", "contact_id": "int", "sales_rep_id": "nint",
			"sales_order_id": "nint", "invoice_date": "date", "due_date": "date", "terms_id": "nint",
			"form_style_id": "nint", "status": "string", "subtotal_cents": "int", "tax_cents": "int",
			"total_cents": "int", "amount_paid_cents": "int", "balance_cents": "int", "memo": "nstr",
			"customer_po": "nstr", "posted_at": "ndatetime", "journal_entry_id": "nint",
			"lines": "arr<obj:docLine>",
		},
		nested: map[string]map[string]string{"docLine": goldenDocumentLine},
	},
	"items": {
		fields: map[string]string{
			"id": "int", "name": "string", "sku": "nstr", "description": "nstr",
			"income_account_id": "nint", "expense_account_id": "nint", "default_tax_code_id": "nint",
			"default_secondary_tax_code_id": "nint", "default_price_cents": "int",
			"track_inventory": "bool", "inventory_asset_account_id": "nint", "cogs_account_id": "nint",
			"reorder_point": "nstr", "qty_on_hand": "string", "unit_cost_cents": "int",
			"is_active": "bool", "created_at": "ndatetime",
		},
	},
	"journal-entries": {
		fields: map[string]string{
			"id": "int", "entry_no": "string", "entry_date": "date", "memo": "nstr",
			"is_posted": "bool", "status": "string", "total_debits_cents": "int",
			"total_credits_cents": "int", "posted_at": "ndatetime", "voided_at": "ndatetime",
			"reversed_by_entry_id": "nint", "reverses_entry_id": "nint", "lines": "arr<obj:journalLine>",
		},
		nested: map[string]map[string]string{"journalLine": goldenJournalLine},
	},
	"payment-methods": {
		fields: map[string]string{
			"id": "int", "name": "string", "is_cheque": "bool", "is_card": "bool",
			"is_active": "bool", "created_at": "ndatetime",
		},
	},
	"payment-terms": {
		fields: map[string]string{
			"id": "int", "name": "string", "days": "int", "is_active": "bool", "created_at": "ndatetime",
		},
	},
	"receipts": {
		fields: map[string]string{
			"id": "int", "receipt_no": "string", "contact_id": "int", "receipt_date": "date",
			"deposit_to_account_id": "int", "payment_method_id": "nint", "reference": "nstr",
			"amount_cents": "int", "unapplied_cents": "int", "refunded_cents": "int",
			"credit_memo_id": "nint", "refunded_receipt_id": "nint", "from_invoice_id": "nint",
			"memo": "nstr", "status": "string", "posted_at": "ndatetime",
			"journal_entry_id": "nint", "applications": "arr<obj:receiptApplication>",
		},
		nested: map[string]map[string]string{
			"receiptApplication": {"id": "int", "invoice_id": "int", "amount_cents": "int"},
		},
	},
	"sales-orders": {
		fields: map[string]string{
			"id": "int", "order_no": "string", "contact_id": "int", "order_date": "date",
			"expected_date": "ndate", "terms_id": "nint", "status": "string",
			"subtotal_cents": "int", "tax_cents": "int", "total_cents": "int", "memo": "nstr",
			"customer_message": "nstr", "lines": "arr<obj:salesOrderLine>",
		},
		nested: map[string]map[string]string{"salesOrderLine": goldenSalesOrderLine},
	},
	"stock-adjustments": {
		fields: map[string]string{
			"id": "int", "adjustment_no": "string", "adjustment_date": "date", "reason": "string",
			"notes": "nstr", "journal_entry_id": "nint", "posted_at": "ndatetime",
			"voided_at": "ndatetime", "lines": "arr<obj:stockLine>",
		},
		nested: map[string]map[string]string{
			"stockLine": {"id": "int", "item_id": "int", "qty_change": "string", "unit_cost_cents": "int", "notes": "nstr"},
		},
	},
	"tax-agencies": {
		fields: map[string]string{
			"id": "int", "name": "string", "registration_number": "nstr",
			"payable_account_id": "int", "is_active": "bool", "created_at": "ndatetime",
		},
	},
	"tax-codes": {
		fields: map[string]string{
			"id": "int", "code": "string", "name": "string", "rate_basis_points": "number",
			"agency_id": "nint", "applies_to": "string", "is_recoverable": "bool",
			"is_active": "bool", "created_at": "ndatetime",
		},
	},
	"tax-return-payments": {
		fields: map[string]string{
			"id": "int", "tax_return_id": "int", "payment_no": "string", "payment_date": "date",
			"direction": "string", "status": "string", "bank_account_id": "int",
			"payment_method_id": "nint", "reference": "nstr", "net_amount_cents": "int",
			"penalty_cents": "int", "penalty_account_id": "nint", "interest_cents": "int",
			"interest_account_id": "nint", "commission_cents": "int", "commission_account_id": "nint",
			"total_cents": "int", "notes": "nstr", "posted_at": "ndatetime",
			"voided_at": "ndatetime", "journal_entry_id": "nint",
		},
	},
	"tax-returns": {
		fields: map[string]string{
			"id": "int", "tax_return_no": "string", "tax_agency_id": "int", "period_start": "date",
			"period_end": "date", "status": "string", "collected_cents": "int", "paid_cents": "int",
			"other_adjustments_cents": "int", "net_cents": "int",
			"adjustment_journal_entry_id": "nint", "reconciliation": "nany",
			"filing_reference": "nstr", "notes": "nstr", "filed_at": "ndatetime",
			"voided_at": "ndatetime", "void_reason": "nstr", "lines": "arr<obj:taxLine>",
			"adjustments": "arr<obj:taxAdjustment>",
		},
		nested: map[string]map[string]string{"taxLine": goldenTaxLine, "taxAdjustment": goldenTaxAdjustment},
	},
	"transfers": {
		fields: map[string]string{
			"id": "int", "transfer_no": "string", "from_account_id": "int", "to_account_id": "int",
			"transfer_date": "date", "memo": "nstr", "from_amount_cents": "int",
			"to_amount_cents": "int", "from_currency_code": "nstr", "to_currency_code": "nstr",
			"from_fx_rate": "nstr", "to_fx_rate": "nstr", "home_amount_cents": "nint",
			"status": "string", "posted_at": "ndatetime", "journal_entry_id": "nint",
		},
	},
	"tax-returns-list": {
		fields: map[string]string{
			"id": "int", "tax_return_no": "string", "tax_agency_id": "int", "period_start": "date",
			"period_end": "date", "status": "string", "collected_cents": "int", "paid_cents": "int",
			"other_adjustments_cents": "int", "net_cents": "int",
			"adjustment_journal_entry_id": "nint", "reconciliation": "nany",
			"filing_reference": "nstr", "notes": "nstr", "filed_at": "ndatetime",
			"voided_at": "ndatetime", "void_reason": "nstr",
		},
	},
	"vendors": {
		fields: map[string]string{
			"id": "int", "display_name": "string", "company_name": "nstr", "first_name": "nstr",
			"last_name": "nstr", "email": "nstr", "phone": "nstr", "tax_number": "nstr",
			"is_customer": "bool", "is_vendor": "bool", "is_employee": "bool",
			"invoice_emails_enabled": "bool", "reminder_emails_enabled": "bool",
			"billing_address": "obj:address", "shipping_address": "obj:address",
			"default_terms_id": "nint", "default_tax_code_id": "nint",
			"default_income_account_id": "nint", "notes": "nstr", "created_at": "ndatetime",
		},
		nested: map[string]map[string]string{"address": goldenAddress},
	},
}

// goldenRequest sends one request through a freshly mounted router. The golden
// walk exceeds the per-IP/per-key throttle when it reuses the shared test
// router; a fresh router resets both buckets without weakening the production
// limiter under test elsewhere.
func (a *apiTest) goldenRequest(method, path, bearer, header, body string, want int) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("X-Api-Key", header)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	newV1Mux(a.t, a).ServeHTTP(res, req)
	if res.Code != want {
		a.t.Fatalf("%s %s returned status %d, want %d: %s", method, path, res.Code, want, res.Body.String())
	}
	return res
}

var goldenDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
var goldenTimestampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(Z|[+-]\d{2}:\d{2})$`)

func decodeGoldenObject(t *testing.T, label string, body []byte) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("%s: response is not JSON: %s", label, body)
	}
	return decoded
}

func goldenKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

func assertGoldenSchema(t *testing.T, label string, raw any, schema goldenSchema) map[string]any {
	t.Helper()
	object, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("%s: value is %T, want object", label, raw)
	}
	if len(object) != len(schema.fields) {
		want := make([]string, 0, len(schema.fields))
		for key := range schema.fields {
			want = append(want, key)
		}
		t.Fatalf("%s: keys are %v, want exactly %v", label, goldenKeys(object), want)
	}
	for name, kind := range schema.fields {
		value, present := object[name]
		if !present {
			t.Fatalf("%s: missing key %q", label, name)
		}
		assertGoldenKind(t, label+"."+name, value, kind, schema)
	}
	return object
}

func assertGoldenKind(t *testing.T, path string, value any, kind string, schema goldenSchema) {
	t.Helper()
	if strings.HasPrefix(kind, "n") && kind != "number" && kind != "nany" {
		base := map[string]string{"nint": "int", "nstr": "string", "ndate": "date", "ndatetime": "datetime", "nnumber": "number", "nobject": "object"}[kind]
		if base == "" {
			t.Fatalf("%s: test bug: unknown nullable kind %q", path, kind)
		}
		if value == nil {
			return
		}
		assertGoldenKind(t, path, value, base, schema)
		return
	}
	switch kind {
	case "int":
		number, ok := value.(json.Number)
		if !ok || strings.ContainsAny(string(number), ".eE") {
			t.Fatalf("%s: value %v (%T) is not an integer", path, value, value)
		}
	case "number":
		if _, ok := value.(json.Number); !ok {
			t.Fatalf("%s: value %v (%T) is not a number", path, value, value)
		}
	case "string":
		if _, ok := value.(string); !ok {
			t.Fatalf("%s: value %v (%T) is not a string", path, value, value)
		}
	case "bool":
		if _, ok := value.(bool); !ok {
			t.Fatalf("%s: value %v (%T) is not a boolean", path, value, value)
		}
	case "date":
		text, ok := value.(string)
		if !ok || !goldenDatePattern.MatchString(text) {
			t.Fatalf("%s: value %v is not YYYY-MM-DD", path, value)
		}
	case "datetime":
		text, ok := value.(string)
		if !ok || !goldenTimestampPattern.MatchString(text) {
			t.Fatalf("%s: value %v is not an ISO-8601 timestamp", path, value)
		}
	case "array":
		if _, ok := value.([]any); !ok {
			t.Fatalf("%s: value %v (%T) is not an array", path, value, value)
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			t.Fatalf("%s: value %v (%T) is not an object", path, value, value)
		}
	case "nany":
		// Null or an object/array/scalar: Laravel's reconciliation JSON column.
	case "arr<int>":
		items, ok := value.([]any)
		if !ok {
			t.Fatalf("%s: value %v (%T) is not an array", path, value, value)
		}
		for i, item := range items {
			assertGoldenKind(t, fmt.Sprintf("%s.%d", path, i), item, "int", schema)
		}
	case "arr<int?>":
		items, ok := value.([]any)
		if !ok {
			t.Fatalf("%s: value %v (%T) is not an array", path, value, value)
		}
		for i, item := range items {
			assertGoldenKind(t, fmt.Sprintf("%s.%d", path, i), item, "nint", schema)
		}
	default:
		if strings.HasPrefix(kind, "arr<obj:") {
			name := strings.TrimSuffix(strings.TrimPrefix(kind, "arr<obj:"), ">")
			items, ok := value.([]any)
			if !ok {
				t.Fatalf("%s: value %v (%T) is not an array", path, value, value)
			}
			itemSchema, ok := schema.nested[name]
			if !ok {
				t.Fatalf("%s: test bug: no nested schema %q", path, name)
			}
			for i, item := range items {
				assertGoldenSchema(t, fmt.Sprintf("%s.%d", path, i), item, goldenSchema{fields: itemSchema, nested: schema.nested})
			}
			return
		}
		if strings.HasPrefix(kind, "obj:") {
			name := strings.TrimPrefix(kind, "obj:")
			itemSchema, ok := schema.nested[name]
			if !ok {
				t.Fatalf("%s: test bug: no nested schema %q", path, name)
			}
			assertGoldenSchema(t, path, value, goldenSchema{fields: itemSchema, nested: schema.nested})
			return
		}
		t.Fatalf("%s: test bug: unknown golden kind %q", path, kind)
	}
}

// goldenData asserts the Laravel single-resource envelope: exactly {"data": …}.
func goldenData(t *testing.T, label string, body []byte, resource string) map[string]any {
	t.Helper()
	envelope := decodeGoldenObject(t, label, body)
	if len(envelope) != 1 {
		t.Fatalf("%s: envelope keys are %v, want exactly [data]", label, goldenKeys(envelope))
	}
	schema, ok := goldenResources[resource]
	if !ok {
		t.Fatalf("%s: test bug: no schema for %s", label, resource)
	}
	return assertGoldenSchema(t, label+".data", envelope["data"], schema)
}

// goldenList asserts the Laravel paginated envelope and every row's shape.
func goldenList(t *testing.T, label string, body []byte, resource string) []map[string]any {
	t.Helper()
	envelope := decodeGoldenObject(t, label, body)
	if len(envelope) != 3 {
		t.Fatalf("%s: envelope keys are %v, want data, links, meta", label, goldenKeys(envelope))
	}
	schema, ok := goldenResources[resource]
	if !ok {
		t.Fatalf("%s: test bug: no schema for %s", label, resource)
	}
	data, ok := envelope["data"].([]any)
	if !ok {
		t.Fatalf("%s: data is %T, want array", label, envelope["data"])
	}
	rows := make([]map[string]any, 0, len(data))
	for i, raw := range data {
		rows = append(rows, assertGoldenSchema(t, fmt.Sprintf("%s.data.%d", label, i), raw, schema))
	}
	links, ok := envelope["links"].(map[string]any)
	if !ok || len(links) != 4 {
		t.Fatalf("%s: links = %#v, want first/last/prev/next", label, envelope["links"])
	}
	for _, key := range []string{"first", "last", "prev", "next"} {
		if value, ok := links[key]; !ok || (value != nil && value != string("")) {
			if _, isString := value.(string); !isString {
				t.Fatalf("%s.links.%s = %#v, want string or null", label, key, value)
			}
		}
	}
	meta, ok := envelope["meta"].(map[string]any)
	if !ok || len(meta) != 8 {
		t.Fatalf("%s: meta = %#v, want eight Laravel paginator keys", label, envelope["meta"])
	}
	for _, key := range []string{"current_page", "from", "last_page", "links", "path", "per_page", "to", "total"} {
		if _, ok := meta[key]; !ok {
			t.Fatalf("%s: meta missing %q: %v", label, key, goldenKeys(meta))
		}
	}
	metaLinks, ok := meta["links"].([]any)
	if !ok || len(metaLinks) == 0 {
		t.Fatalf("%s: meta.links = %#v", label, meta["links"])
	}
	for i, raw := range metaLinks {
		link, ok := raw.(map[string]any)
		if !ok || len(link) != 4 {
			t.Fatalf("%s: meta.links.%d = %#v, want url/label/page/active", label, i, raw)
		}
		for _, key := range []string{"url", "label", "page", "active"} {
			if _, ok := link[key]; !ok {
				t.Fatalf("%s: meta.links.%d missing %q", label, i, key)
			}
		}
	}
	return rows
}

func goldenID(t *testing.T, label string, data map[string]any) int64 {
	t.Helper()
	number, ok := data["id"].(json.Number)
	if !ok {
		t.Fatalf("%s: id is %#v", label, data["id"])
	}
	id, err := number.Int64()
	if err != nil {
		t.Fatalf("%s: id is not an integer: %v", label, err)
	}
	return id
}

// seedGoldenChart creates the accounts, tax codes, terms and contacts every
// resource fixture needs. It returns the public ids the document bodies use.
type goldenChart struct {
	customer, vendor, employee int64
	taxCode, agency            int64
	term, method               int64
	ar, ap, taxPayable         int64
	bank, savings, undeposited int64
	reconcile                  int64
	equity                     int64
	income, expense, cogs      int64
	inventory, equipment       int64
	accumulated, depreciation  int64
}

func defaultGoldenChart() goldenChart {
	return goldenChart{
		customer: 501, vendor: 502, employee: 503,
		taxCode: 701, agency: 601, term: 801, method: 901,
		ar: 1100, ap: 2000, taxPayable: 2200,
		bank: 1200, savings: 1300, undeposited: 1250, reconcile: 1600,
		equity: 3000, income: 4000, expense: 5000, cogs: 5200,
		inventory: 1400, equipment: 1500,
		accumulated: 1510, depreciation: 5300,
	}
}

func seedGoldenChart(t *testing.T, a *apiTest, company *core.Record, chart goldenChart) goldenChart {
	t.Helper()
	for _, account := range []struct {
		id                             int64
		code, name, typ, subtype, side string
	}{
		{chart.ar, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit"},
		{chart.bank, "1200", "Chequing", "asset", "bank", "debit"},
		{chart.undeposited, "1250", "Undeposited Funds", "asset", "undeposited_funds", "debit"},
		{chart.savings, "1300", "Savings", "asset", "bank", "debit"},
		{chart.inventory, "1400", "Inventory", "asset", "inventory", "debit"},
		{chart.equipment, "1500", "Equipment", "asset", "fixed_asset", "debit"},
		{chart.reconcile, "1600", "Reconciliation Account", "asset", "bank", "debit"},
		{chart.accumulated, "1510", "Accumulated Depreciation", "asset", "fixed_asset", "credit"},
		{chart.ap, "2000", "Accounts Payable", "liability", "accounts_payable", "credit"},
		{chart.taxPayable, "2200", "Tax Payable", "liability", "tax_payable", "credit"},
		{chart.equity, "3000", "Owner Equity", "equity", "equity", "credit"},
		{chart.income, "4000", "Sales", "income", "income", "credit"},
		{chart.expense, "5000", "Supplies", "expense", "expense", "debit"},
		{chart.cogs, "5200", "Cost of Goods Sold", "expense", "cost_of_goods_sold", "debit"},
		{chart.depreciation, "5300", "Depreciation", "expense", "expense", "debit"},
	} {
		if _, err := a.app.FindFirstRecordByFilter(ledger.CollectionAccounts, "public_id = {:id}", dbx.Params{"id": account.id}); err == nil {
			t.Fatalf("duplicate seeded account public_id %d", account.id)
		}
		rec := a.journalAccount(company.Id, account.id, account.code, account.name, account.typ, account.subtype, account.side, "")
		if account.id == chart.ar || account.id == chart.ap {
			rec.Set("is_system", true)
			if err := a.app.Save(rec); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": chart.customer, "company": company.Id, "display_name": "North Customer",
		"first_name": "Ada", "last_name": "North", "email": "ada@example.test",
		"is_customer": true, "is_active": true, "invoice_emails_enabled": true,
	})
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": chart.vendor, "company": company.Id, "display_name": "Office Store",
		"is_vendor": true, "is_active": true,
	})
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": chart.employee, "company": company.Id, "display_name": "Sam Employee",
		"is_employee": true, "is_active": true,
	})
	a.save(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": chart.agency, "company": company.Id, "name": "State Revenue",
		"registration_number": "REG-1", "liability_account": a.mustRecord(t, company, ledger.CollectionAccounts, chart.taxPayable).Id, "is_active": true,
	})
	a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": chart.taxCode, "company": company.Id,
		"tax_agency": a.mustRecord(t, company, ledger.CollectionTaxAgencies, chart.agency).Id,
		"code":       "GST", "name": "GST 5%", "rate": "5", "applies_to": "both",
		"is_recoverable": true, "is_active": true,
	})
	a.save(collectionPaymentTerms, map[string]any{
		"public_id": chart.term, "company": company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	a.save(collectionPaymentMethods, map[string]any{
		"public_id": chart.method, "company": company.Id, "name": "Cheque", "is_cheque": true, "is_active": true,
	})
	return chart
}

func (a *apiTest) mustRecord(t *testing.T, company *core.Record, collection string, publicID int64) *core.Record {
	t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(collection, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// TestV1GoldenResponsesForEveryOperation walks every registered v1 operation
// once. Each response is checked against the exact key set and JSON type taken
// from the matching Laravel Resource, and single vs paginated envelopes are
// checked against Laravel's JsonResource / ResourceCollection shapes.
func TestV1GoldenResponsesForEveryOperation(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	chart := seedGoldenChart(t, a, a.company, defaultGoldenChart())
	base := "/api/v1"

	read := func(resource, path, label string) map[string]any {
		t.Helper()
		return goldenData(t, label, a.goldenRequest(http.MethodGet, path, key, "", "", 200).Body.Bytes(), resource)
	}
	create := func(resource, path, body, label string) map[string]any {
		t.Helper()
		return goldenData(t, label, a.goldenRequest(http.MethodPost, path, key, "", body, 201).Body.Bytes(), resource)
	}
	update := func(resource, path, body, label string) map[string]any {
		t.Helper()
		return goldenData(t, label, a.goldenRequest(http.MethodPatch, path, key, "", body, 200).Body.Bytes(), resource)
	}
	put := func(resource, path, body, label string) map[string]any {
		t.Helper()
		return goldenData(t, label, a.goldenRequest(http.MethodPut, path, key, "", body, 200).Body.Bytes(), resource)
	}
	action := func(resource, path, body, label string) map[string]any {
		t.Helper()
		return goldenData(t, label, a.goldenRequest(http.MethodPost, path, key, "", body, 200).Body.Bytes(), resource)
	}
	del204 := func(path, label string) {
		t.Helper()
		res := a.goldenRequest(http.MethodDelete, path, key, "", "", 204)
		if res.Body.Len() != 0 {
			t.Fatalf("%s: 204 body = %q, want empty", label, res.Body.String())
		}
	}
	list := func(resource, path, label string) []map[string]any {
		t.Helper()
		return goldenList(t, label, a.goldenRequest(http.MethodGet, path, key, "", "", 200).Body.Bytes(), resource)
	}

	// ---- Accounts -------------------------------------------------------
	account := create("accounts", base+"/accounts",
		`{"code":"7810","name":"Consulting","subtype":"income","description":"Fees","is_active":true}`, "accounts.create")
	if account["code"] != "7810" || account["type"] != "income" || account["normal_balance"] != "credit" {
		t.Fatalf("account create = %+v", account)
	}
	accountID := goldenID(t, "accounts.create", account)
	accountPath := fmt.Sprintf("%s/accounts/%d", base, accountID)
	read("accounts", accountPath, "accounts.show")
	if rows := list("accounts", base+"/accounts?search=7810&sort=code&direction=asc", "accounts.list"); len(rows) != 1 {
		t.Fatalf("account list = %+v", rows)
	}
	update("accounts", accountPath, `{"code":"7810","name":"Consulting Updated","subtype":"income"}`, "accounts.update")
	put("accounts", accountPath, `{"code":"7810","name":"Consulting Updated","subtype":"income"}`, "accounts.put")
	del204(accountPath, "accounts.destroy")

	// ---- Payment terms and methods --------------------------------------
	term := create("payment-terms", base+"/payment-terms", `{"name":"Net 15","days":15,"is_active":true}`, "payment-terms.create")
	termPath := fmt.Sprintf("%s/payment-terms/%d", base, goldenID(t, "payment-terms.create", term))
	read("payment-terms", termPath, "payment-terms.show")
	list("payment-terms", base+"/payment-terms?search=Net&sort=days&direction=asc", "payment-terms.list")
	update("payment-terms", termPath, `{"name":"Net 15","days":20,"is_active":false}`, "payment-terms.update")
	put("payment-terms", termPath, `{"name":"Net 15","days":20,"is_active":false}`, "payment-terms.put")
	del204(termPath, "payment-terms.destroy")

	method := create("payment-methods", base+"/payment-methods", `{"name":"Wire","is_cheque":false,"is_card":true,"is_active":true}`, "payment-methods.create")
	methodPath := fmt.Sprintf("%s/payment-methods/%d", base, goldenID(t, "payment-methods.create", method))
	read("payment-methods", methodPath, "payment-methods.show")
	list("payment-methods", base+"/payment-methods?search=Wire&sort=name&direction=asc", "payment-methods.list")
	update("payment-methods", methodPath, `{"name":"Wire","is_cheque":true,"is_card":false,"is_active":false}`, "payment-methods.update")
	put("payment-methods", methodPath, `{"name":"Wire","is_cheque":true,"is_card":false,"is_active":false}`, "payment-methods.put")
	del204(methodPath, "payment-methods.destroy")

	// ---- Tax agencies and codes -----------------------------------------
	agency := create("tax-agencies", base+"/tax-agencies",
		fmt.Sprintf(`{"name":"City Tax","registration_number":"CITY-1","payable_account_id":%d,"is_active":true}`, chart.taxPayable), "tax-agencies.create")
	agencyID := goldenID(t, "tax-agencies.create", agency)
	agencyPath := fmt.Sprintf("%s/tax-agencies/%d", base, agencyID)
	read("tax-agencies", agencyPath, "tax-agencies.show")
	list("tax-agencies", base+"/tax-agencies?search=City&sort=name&direction=asc", "tax-agencies.list")
	update("tax-agencies", agencyPath, fmt.Sprintf(`{"name":"City Tax","registration_number":"CITY-2","payable_account_id":%d,"is_active":false}`, chart.taxPayable), "tax-agencies.update")
	put("tax-agencies", agencyPath, fmt.Sprintf(`{"name":"City Tax","registration_number":"CITY-2","payable_account_id":%d,"is_active":false}`, chart.taxPayable), "tax-agencies.put")
	del204(agencyPath, "tax-agencies.destroy")

	taxCode := create("tax-codes", base+"/tax-codes",
		fmt.Sprintf(`{"code":"PST","name":"PST 7%%","rate_basis_points":700,"agency_id":%d,"applies_to":"sale_only","is_recoverable":false,"is_active":true}`, chart.agency), "tax-codes.create")
	taxCodeID := goldenID(t, "tax-codes.create", taxCode)
	taxCodePath := fmt.Sprintf("%s/tax-codes/%d", base, taxCodeID)
	read("tax-codes", taxCodePath, "tax-codes.show")
	list("tax-codes", base+"/tax-codes?search=PST&sort=code&direction=asc", "tax-codes.list")
	update("tax-codes", taxCodePath, fmt.Sprintf(`{"code":"PST","name":"PST 8%%","rate_basis_points":800,"agency_id":%d,"applies_to":"both","is_recoverable":true,"is_active":false}`, chart.agency), "tax-codes.update")
	put("tax-codes", taxCodePath, fmt.Sprintf(`{"code":"PST","name":"PST 8%%","rate_basis_points":800,"agency_id":%d,"applies_to":"both","is_recoverable":true,"is_active":false}`, chart.agency), "tax-codes.put")
	del204(taxCodePath, "tax-codes.destroy")

	// ---- Asset categories and assets ------------------------------------
	category := create("asset-categories", base+"/asset-categories",
		fmt.Sprintf(`{"name":"Vehicles","description":"Cars","default_asset_account_id":%d,"default_accumulated_depreciation_account_id":%d,"default_depreciation_expense_account_id":%d,"default_useful_life_months":60,"is_active":true}`,
			chart.equipment, chart.accumulated, chart.depreciation), "asset-categories.create")
	categoryID := goldenID(t, "asset-categories.create", category)
	categoryPath := fmt.Sprintf("%s/asset-categories/%d", base, categoryID)
	read("asset-categories", categoryPath, "asset-categories.show")
	list("asset-categories", base+"/asset-categories?search=Vehicles&sort=name&direction=asc", "asset-categories.list")
	update("asset-categories", categoryPath, fmt.Sprintf(`{"name":"Vehicles","description":null,"default_asset_account_id":%d,"default_accumulated_depreciation_account_id":null,"default_depreciation_expense_account_id":null,"default_useful_life_months":null,"is_active":false}`, chart.equipment), "asset-categories.update")
	put("asset-categories", categoryPath, fmt.Sprintf(`{"name":"Vehicles","description":null,"default_asset_account_id":%d,"default_accumulated_depreciation_account_id":null,"default_depreciation_expense_account_id":null,"default_useful_life_months":null,"is_active":false}`, chart.equipment), "asset-categories.put")

	assetBody := fmt.Sprintf(`{"name":"Delivery van","asset_category_id":%d,"asset_account_id":%d,"accumulated_depreciation_account_id":%d,"depreciation_expense_account_id":%d,"serial_number":"VIN-1","location":"Yard","acquired_date":"2026-01-15","cost_cents":4500000,"salvage_value_cents":100000,"useful_life_months":60,"notes":"Fleet","is_active":true}`,
		categoryID, chart.equipment, chart.accumulated, chart.depreciation)
	asset := create("assets", base+"/assets", assetBody, "assets.create")
	assetID := goldenID(t, "assets.create", asset)
	assetPath := fmt.Sprintf("%s/assets/%d", base, assetID)
	read("assets", assetPath, "assets.show")
	list("assets", base+"/assets?search=van&status=in-service&sort=acquired_date&direction=asc", "assets.list")
	update("assets", assetPath, strings.Replace(assetBody, `"name":"Delivery van"`, `"name":"Cargo van"`, 1), "assets.update")
	put("assets", assetPath, strings.Replace(assetBody, `"name":"Delivery van"`, `"name":"Cargo van"`, 1), "assets.put")
	put("assets", assetPath, strings.Replace(assetBody, `"name":"Delivery van"`, `"name":"Cargo van"`, 1), "assets.put")

	// ---- Items ----------------------------------------------------------
	itemBody := fmt.Sprintf(`{"name":"Widget","sku":"W-1","description":"A widget","income_account_id":%d,"expense_account_id":%d,"default_tax_code_id":%d,"default_price_cents":2500,"track_inventory":true,"inventory_asset_account_id":%d,"cogs_account_id":%d,"reorder_point":3,"is_active":true}`,
		chart.income, chart.expense, chart.taxCode, chart.inventory, chart.cogs)
	item := create("items", base+"/items", itemBody, "items.create")
	itemID := goldenID(t, "items.create", item)
	itemPath := fmt.Sprintf("%s/items/%d", base, itemID)
	read("items", itemPath, "items.show")
	list("items", base+"/items?search=Widget&sort=name&direction=asc", "items.list")
	update("items", itemPath, strings.Replace(itemBody, `"name":"Widget"`, `"name":"Widget XL"`, 1), "items.update")
	put("items", itemPath, strings.Replace(itemBody, `"name":"Widget"`, `"name":"Widget XL"`, 1), "items.put")

	// ---- Contacts -------------------------------------------------------
	contactBody := fmt.Sprintf(`{"display_name":"Acme","company_name":"Acme Inc","first_name":"Ann","last_name":"Lee","email":"ann@example.test","phone":"555","tax_number":"TAX-1","notes":"Customer","is_active":true,"invoice_emails_enabled":true,"reminder_emails_enabled":false,"billing_address":{"line1":"1 Main","line2":null,"city":"Austin","region":"TX","postal_code":"78701","country":"US"},"shipping_address":{"line1":null,"line2":null,"city":null,"region":null,"postal_code":null,"country":null},"default_terms_id":%d,"default_tax_code_id":%d,"default_income_account_id":%d}`, chart.term, chart.taxCode, chart.income)
	customer := create("customers", base+"/customers", contactBody, "customers.create")
	customerID := goldenID(t, "customers.create", customer)
	customerPath := fmt.Sprintf("%s/customers/%d", base, customerID)
	read("customers", customerPath, "customers.show")
	list("customers", base+"/customers?search=Acme&sort=display_name&direction=asc", "customers.list")
	update("customers", customerPath, strings.Replace(contactBody, `"display_name":"Acme"`, `"display_name":"Acme 2"`, 1), "customers.update")
	put("customers", customerPath, strings.Replace(contactBody, `"display_name":"Acme"`, `"display_name":"Acme 2"`, 1), "customers.put")
	del204(customerPath, "customers.destroy")

	vendor := create("vendors", base+"/vendors", `{"display_name":"Paper Co","is_active":true}`, "vendors.create")
	vendorID := goldenID(t, "vendors.create", vendor)
	vendorPath := fmt.Sprintf("%s/vendors/%d", base, vendorID)
	read("vendors", vendorPath, "vendors.show")
	list("vendors", base+"/vendors?search=Paper&sort=display_name&direction=asc", "vendors.list")
	update("vendors", vendorPath, `{"display_name":"Paper Co 2","is_active":true}`, "vendors.update")
	put("vendors", vendorPath, `{"display_name":"Paper Co 2","is_active":true}`, "vendors.put")
	del204(vendorPath, "vendors.destroy")

	employee := create("employees", base+"/employees", `{"display_name":"Sam Employee","is_active":true}`, "employees.create")
	employeeID := goldenID(t, "employees.create", employee)
	employeePath := fmt.Sprintf("%s/employees/%d", base, employeeID)
	read("employees", employeePath, "employees.show")
	list("employees", base+"/employees?search=Sam&sort=display_name&direction=asc", "employees.list")
	update("employees", employeePath, `{"display_name":"Sam Employee 2","is_active":true}`, "employees.update")
	put("employees", employeePath, `{"display_name":"Sam Employee 2","is_active":true}`, "employees.put")
	del204(employeePath, "employees.destroy")

	// ---- Journal entries -------------------------------------------------
	journalBodyText := journalBody("2026-05-20", "Golden entry", chart.expense, chart.bank, 5000, "")
	journal := create("journal-entries", base+"/journal-entries", journalBodyText, "journal-entries.create")
	journalID := goldenID(t, "journal-entries.create", journal)
	journalPath := fmt.Sprintf("%s/journal-entries/%d", base, journalID)
	read("journal-entries", journalPath, "journal-entries.show")
	list("journal-entries", base+"/journal-entries?search=Golden&sort=entry_date&direction=desc", "journal-entries.list")
	draftJournal := create("journal-entries", base+"/journal-entries", `{"post":false,"entry_date":"2026-05-21","memo":"Draft","lines":[{"account_id":5000,"debit_cents":1000,"credit_cents":0},{"account_id":1200,"debit_cents":0,"credit_cents":1000}]}`, "journal-entries.create-draft")
	draftJournalPath := fmt.Sprintf("%s/journal-entries/%d", base, goldenID(t, "journal-entries.create-draft", draftJournal))
	update("journal-entries", draftJournalPath, `{"entry_date":"2026-05-21","memo":"Draft 2","lines":[{"account_id":5000,"debit_cents":1200,"credit_cents":0},{"account_id":1200,"debit_cents":0,"credit_cents":1200}]}`, "journal-entries.update")
	put("journal-entries", draftJournalPath, `{"entry_date":"2026-05-21","memo":"Draft 2","lines":[{"account_id":5000,"debit_cents":1200,"credit_cents":0},{"account_id":1200,"debit_cents":0,"credit_cents":1200}]}`, "journal-entries.put")
	action("journal-entries", draftJournalPath+"/post", "", "journal-entries.post")
	read("journal-entries", draftJournalPath, "journal-entries.show-posted")
	voidedJournal := goldenData(t, "journal-entries.destroy", a.goldenRequest(http.MethodDelete, journalPath, key, "", "", 200).Body.Bytes(), "journal-entries")
	if voidedJournal["voided_at"] == nil {
		t.Fatalf("voided journal entry = %+v", voidedJournal)
	}

	// ---- Invoices -------------------------------------------------------
	invoiceBodyText := func(number string, post bool) string {
		return fmt.Sprintf(`{"post":%t,"contact_id":%d,"invoice_no":%q,"invoice_date":"2026-05-01","due_date":"2026-05-31","customer_po":"PO-1","memo":"May","lines":[{"account_id":%d,"description":"Work","quantity":"1","unit_price_cents":25000}]}`,
			post, chart.customer, number, chart.income)
	}
	invoice := create("invoices", base+"/invoices", invoiceBodyText("INV-GOLD", false), "invoices.create")
	invoiceID := goldenID(t, "invoices.create", invoice)
	invoicePath := fmt.Sprintf("%s/invoices/%d", base, invoiceID)
	read("invoices", invoicePath, "invoices.show")
	list("invoices", base+"/invoices?search=INV-GOLD&sort=invoice_date&direction=desc", "invoices.list")
	update("invoices", invoicePath, invoiceBodyText("INV-GOLD", false), "invoices.update")
	put("invoices", invoicePath, invoiceBodyText("INV-GOLD", false), "invoices.put")
	action("invoices", invoicePath+"/post", "", "invoices.post")

	// A separate posted invoice covers refund and voiding delete.
	refundInvoice := create("invoices", base+"/invoices", invoiceBodyText("INV-REFUND", true), "invoices.create-posted")
	refundInvoiceID := goldenID(t, "invoices.create-posted", refundInvoice)
	overpay := create("receipts", base+"/receipts",
		fmt.Sprintf(`{"post":true,"receipt_no":"REC-OVER","contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"amount_cents":5000}`, chart.customer, chart.bank), "receipts.create-overpayment")
	refund := goldenData(t, "invoices.refund", a.goldenRequest(http.MethodPost,
		fmt.Sprintf("%s/invoices/%d/refund", base, refundInvoiceID), key, "",
		fmt.Sprintf(`{"refunded_receipt_id":%d,"refund_date":"2026-05-03","amount_cents":2000,"deposit_to_account_id":%d,"reference":"CARD-1"}`, goldenID(t, "receipts.create-overpayment", overpay), chart.undeposited),
		201).Body.Bytes(), "receipts")
	if refund["amount_cents"].(json.Number).String() != "-2000" {
		t.Fatalf("refund amount = %v", refund["amount_cents"])
	}
	voidedInvoice := goldenData(t, "invoices.destroy", a.goldenRequest(http.MethodDelete, invoicePath, key, "", "", 200).Body.Bytes(), "invoices")
	if voidedInvoice["status"] != "void" {
		t.Fatalf("voided invoice = %+v", voidedInvoice)
	}

	// ---- Credit memos ---------------------------------------------------
	memoBody := fmt.Sprintf(`{"post":false,"contact_id":%d,"credit_memo_no":"CM-GOLD","credit_memo_date":"2026-05-01","memo":"Credit","lines":[{"account_id":%d,"description":"Return","quantity":"1","unit_price_cents":5000}]}`, chart.customer, chart.income)
	memo := create("credit-memos", base+"/credit-memos", memoBody, "credit-memos.create")
	memoID := goldenID(t, "credit-memos.create", memo)
	memoPath := fmt.Sprintf("%s/credit-memos/%d", base, memoID)
	read("credit-memos", memoPath, "credit-memos.show")
	list("credit-memos", base+"/credit-memos?search=CM-GOLD&sort=credit_memo_date&direction=desc", "credit-memos.list")
	update("credit-memos", memoPath, memoBody, "credit-memos.update")
	put("credit-memos", memoPath, memoBody, "credit-memos.put")
	action("credit-memos", memoPath+"/post", "", "credit-memos.post")
	voidedMemo := goldenData(t, "credit-memos.destroy", a.goldenRequest(http.MethodDelete, memoPath, key, "", "", 200).Body.Bytes(), "credit-memos")
	if voidedMemo["status"] != "void" {
		t.Fatalf("voided memo = %+v", voidedMemo)
	}
	refundMemo := create("credit-memos", base+"/credit-memos",
		strings.Replace(strings.Replace(memoBody, `"credit_memo_no":"CM-GOLD"`, `"credit_memo_no":"CM-REFUND"`, 1), `"post":false`, `"post":true`, 1),
		"credit-memos.create-refund")
	memoRefund := goldenData(t, "credit-memos.refund", a.goldenRequest(http.MethodPost,
		fmt.Sprintf("%s/credit-memos/%d/refund", base, goldenID(t, "credit-memos.create-refund", refundMemo)), key, "",
		fmt.Sprintf(`{"refund_date":"2026-05-02","amount_cents":2500,"deposit_to_account_id":%d}`, chart.undeposited), 201).Body.Bytes(), "receipts")
	if memoRefund["amount_cents"].(json.Number).String() != "-2500" {
		t.Fatalf("credit memo refund = %+v", memoRefund)
	}

	// ---- Receipts -------------------------------------------------------
	receiptBodyText := func(number string, post bool) string {
		return fmt.Sprintf(`{"post":%t,"receipt_no":%q,"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"payment_method_id":%d,"reference":"REF","amount_cents":2500,"memo":"Receipt"}`,
			post, number, chart.customer, chart.bank, chart.method)
	}
	receipt := create("receipts", base+"/receipts", receiptBodyText("REC-GOLD", false), "receipts.create")
	receiptID := goldenID(t, "receipts.create", receipt)
	receiptPath := fmt.Sprintf("%s/receipts/%d", base, receiptID)
	read("receipts", receiptPath, "receipts.show")
	list("receipts", base+"/receipts?search=REC-GOLD&sort=receipt_date&direction=desc", "receipts.list")
	update("receipts", receiptPath, receiptBodyText("REC-GOLD", false), "receipts.update")
	put("receipts", receiptPath, receiptBodyText("REC-GOLD", false), "receipts.put")
	action("receipts", receiptPath+"/post", "", "receipts.post")
	read("receipts", receiptPath, "receipts.show-posted")
	voidedReceipt := goldenData(t, "receipts.destroy", a.goldenRequest(http.MethodDelete, receiptPath, key, "", "", 200).Body.Bytes(), "receipts")
	if voidedReceipt["status"] != "void" {
		t.Fatalf("voided receipt = %+v", voidedReceipt)
	}

	// ---- Sales orders ---------------------------------------------------
	orderBody := fmt.Sprintf(`{"contact_id":%d,"order_date":"2026-05-01","expected_date":"2026-05-15","terms_id":%d,"memo":"Order","customer_message":"Thanks","lines":[{"account_id":%d,"description":"Work","quantity":"2","unit_price_cents":10000}]}`, chart.customer, chart.term, chart.income)
	order := create("sales-orders", base+"/sales-orders", orderBody, "sales-orders.create")
	orderID := goldenID(t, "sales-orders.create", order)
	orderPath := fmt.Sprintf("%s/sales-orders/%d", base, orderID)
	read("sales-orders", orderPath, "sales-orders.show")
	list("sales-orders", base+"/sales-orders?search=Order&sort=order_date&direction=desc", "sales-orders.list")
	update("sales-orders", orderPath, orderBody, "sales-orders.update")
	updatedOrder := put("sales-orders", orderPath, orderBody, "sales-orders.put")
	lineID := updatedOrder["lines"].([]any)[0].(map[string]any)["id"].(json.Number).String()
	fulfilled := goldenData(t, "sales-orders.fulfill", a.goldenRequest(http.MethodPost, orderPath+"/fulfill", key, "",
		`{"lines":{"`+lineID+`":"1"}}`, 201).Body.Bytes(), "invoices")
	if returned, _ := fulfilled["sales_order_id"].(json.Number); returned.String() != fmt.Sprint(orderID) {
		t.Fatalf("fulfillment sales_order_id = %v, want %d", fulfilled["sales_order_id"], orderID)
	}
	cancelOrder := create("sales-orders", base+"/sales-orders", orderBody, "sales-orders.create-cancelled")
	cancelPath := fmt.Sprintf("%s/sales-orders/%d", base, goldenID(t, "sales-orders.create-cancelled", cancelOrder))
	cancelled := action("sales-orders", cancelPath+"/cancel", "", "sales-orders.cancel")
	if cancelled["status"] != "cancelled" {
		t.Fatalf("cancelled order = %+v", cancelled)
	}
	del204(cancelPath, "sales-orders.destroy-cancelled")
	openOrder := create("sales-orders", base+"/sales-orders", orderBody, "sales-orders.create-open")
	openPath := fmt.Sprintf("%s/sales-orders/%d", base, goldenID(t, "sales-orders.create-open", openOrder))
	del204(openPath, "sales-orders.destroy")

	// ---- Bills and payments ---------------------------------------------
	billBodyText := func(number string, post bool) string {
		return fmt.Sprintf(`{"post":%t,"bill_no":%q,"contact_id":%d,"bill_date":"2026-05-01","due_date":"2026-05-31","vendor_reference":"V-1","terms_id":%d,"memo":"Supplies","lines":[{"account_id":%d,"description":"Paper","quantity":"1","unit_price_cents":10000}]}`,
			post, number, chart.vendor, chart.term, chart.expense)
	}
	bill := create("bills", base+"/bills", billBodyText("BILL-GOLD", false), "bills.create")
	billID := goldenID(t, "bills.create", bill)
	billPath := fmt.Sprintf("%s/bills/%d", base, billID)
	read("bills", billPath, "bills.show")
	list("bills", base+"/bills?search=BILL-GOLD&bill_type=vendor&sort=bill_date&direction=desc", "bills.list")
	update("bills", billPath, billBodyText("BILL-GOLD", false), "bills.update")
	put("bills", billPath, billBodyText("BILL-GOLD", false), "bills.put")
	action("bills", billPath+"/post", "", "bills.post")
	read("bills", billPath, "bills.show-posted")

	paymentBody := func(post bool) string {
		return fmt.Sprintf(`{"post":%t,"payment_no":"PAY-GOLD","contact_id":%d,"payment_date":"2026-05-03","paid_from_account_id":%d,"payment_method_id":%d,"reference":"P-1","amount_cents":4000,"memo":"Part","applications":[{"bill_id":%d,"amount_cents":4000}]}`,
			post, chart.vendor, chart.bank, chart.method, billID)
	}
	payment := create("bill-payments", base+"/bill-payments", paymentBody(false), "bill-payments.create")
	paymentID := goldenID(t, "bill-payments.create", payment)
	paymentPath := fmt.Sprintf("%s/bill-payments/%d", base, paymentID)
	read("bill-payments", paymentPath, "bill-payments.show")
	list("bill-payments", base+"/bill-payments?search=PAY-GOLD&sort=payment_date&direction=desc", "bill-payments.list")
	update("bill-payments", paymentPath, paymentBody(false), "bill-payments.update")
	put("bill-payments", paymentPath, paymentBody(false), "bill-payments.put")
	action("bill-payments", paymentPath+"/post", "", "bill-payments.post")
	voidedPayment := goldenData(t, "bill-payments.destroy", a.goldenRequest(http.MethodDelete, paymentPath, key, "", "", 200).Body.Bytes(), "bill-payments")
	if voidedPayment["status"] != "void" {
		t.Fatalf("voided bill payment = %+v", voidedPayment)
	}
	voidedBill := goldenData(t, "bills.destroy", a.goldenRequest(http.MethodDelete, billPath, key, "", "", 200).Body.Bytes(), "bills")
	if voidedBill["status"] != "void" {
		t.Fatalf("voided bill = %+v", voidedBill)
	}

	// ---- Cheques --------------------------------------------------------
	chequeBodyText := func(number string, post bool) string {
		return fmt.Sprintf(`{"post":%t,"bank_account_id":%d,"cheque_no":%q,"cheque_date":"2026-05-20","payee_contact_id":%d,"payee_name":null,"memo":"Utilities","payee_address":{"line1":"1 Main","line2":null,"city":"Austin","region":"TX","postal_code":"78701","country":"US"},"lines":[{"account_id":%d,"contact_id":null,"description":"Utilities","amount_cents":5000}]}`,
			post, chart.bank, number, chart.vendor, chart.expense)
	}
	cheque := create("cheques", base+"/cheques", chequeBodyText("CHQ-GOLD", false), "cheques.create")
	chequeID := goldenID(t, "cheques.create", cheque)
	chequePath := fmt.Sprintf("%s/cheques/%d", base, chequeID)
	read("cheques", chequePath, "cheques.show")
	list("cheques", base+"/cheques?search=CHQ-GOLD&sort=cheque_date&direction=desc", "cheques.list")
	update("cheques", chequePath, chequeBodyText("CHQ-GOLD", false), "cheques.update")
	put("cheques", chequePath, chequeBodyText("CHQ-GOLD", false), "cheques.put")
	action("cheques", chequePath+"/post", "", "cheques.post")
	voidedCheque := goldenData(t, "cheques.destroy", a.goldenRequest(http.MethodDelete, chequePath, key, "", "", 200).Body.Bytes(), "cheques")
	if voidedCheque["status"] != "void" {
		t.Fatalf("voided cheque = %+v", voidedCheque)
	}

	// ---- Deposits -------------------------------------------------------
	depositBodyText := func(post bool) string {
		return fmt.Sprintf(`{"post":%t,"deposit_no":"DEP-GOLD","bank_account_id":%d,"deposit_date":"2026-05-20","memo":"Owner","lines":[{"account_id":3000,"description":"Owner contribution","amount_cents":5000}]}`, post, chart.bank)
	}
	deposit := create("deposits", base+"/deposits", depositBodyText(false), "deposits.create")
	depositID := goldenID(t, "deposits.create", deposit)
	depositPath := fmt.Sprintf("%s/deposits/%d", base, depositID)
	read("deposits", depositPath, "deposits.show")
	list("deposits", base+"/deposits?search=DEP-GOLD&sort=deposit_date&direction=desc", "deposits.list")
	update("deposits", depositPath, depositBodyText(false), "deposits.update")
	put("deposits", depositPath, depositBodyText(false), "deposits.put")
	action("deposits", depositPath+"/post", "", "deposits.post")
	voidedDeposit := goldenData(t, "deposits.destroy", a.goldenRequest(http.MethodDelete, depositPath, key, "", "", 200).Body.Bytes(), "deposits")
	if voidedDeposit["status"] != "void" {
		t.Fatalf("voided deposit = %+v", voidedDeposit)
	}

	// ---- Transfers ------------------------------------------------------
	transferBodyText := func(post bool) string {
		return fmt.Sprintf(`{"post":%t,"from_account_id":%d,"to_account_id":%d,"transfer_date":"2026-05-20","memo":"Move","from_amount_cents":3000,"to_amount_cents":3000}`, post, chart.bank, chart.savings)
	}
	transfer := create("transfers", base+"/transfers", transferBodyText(false), "transfers.create")
	transferID := goldenID(t, "transfers.create", transfer)
	transferPath := fmt.Sprintf("%s/transfers/%d", base, transferID)
	read("transfers", transferPath, "transfers.show")
	list("transfers", base+"/transfers?search=Move&sort=transfer_date&direction=desc", "transfers.list")
	update("transfers", transferPath, transferBodyText(false), "transfers.update")
	put("transfers", transferPath, transferBodyText(false), "transfers.put")
	action("transfers", transferPath+"/post", "", "transfers.post")
	voidedTransfer := goldenData(t, "transfers.destroy", a.goldenRequest(http.MethodDelete, transferPath, key, "", "", 200).Body.Bytes(), "transfers")
	if voidedTransfer["status"] != "void" {
		t.Fatalf("voided transfer = %+v", voidedTransfer)
	}

	// ---- Bank reconciliations -------------------------------------------
	recBody := fmt.Sprintf(`{"account_id":%d,"statement_date":"2026-05-31","ending_balance_cents":0}`, chart.reconcile)
	reconciliation := create("bank-reconciliations", base+"/bank-reconciliations", recBody, "bank-reconciliations.create")
	reconciliationID := goldenID(t, "bank-reconciliations.create", reconciliation)
	reconciliationPath := fmt.Sprintf("%s/bank-reconciliations/%d", base, reconciliationID)
	read("bank-reconciliations", reconciliationPath, "bank-reconciliations.show")
	list("bank-reconciliations", base+"/bank-reconciliations?account_id=1600&sort=statement_date&direction=desc", "bank-reconciliations.list")
	update("bank-reconciliations", reconciliationPath, `{"marked_line_ids":[]}`, "bank-reconciliations.update")
	put("bank-reconciliations", reconciliationPath, `{"marked_line_ids":[]}`, "bank-reconciliations.put")
	action("bank-reconciliations", reconciliationPath+"/complete", "", "bank-reconciliations.complete")
	del204(reconciliationPath, "bank-reconciliations.destroy-completed")
	cancelledReconciliation := create("bank-reconciliations", base+"/bank-reconciliations", recBody, "bank-reconciliations.create-cancelled")
	del204(fmt.Sprintf("%s/bank-reconciliations/%d", base, goldenID(t, "bank-reconciliations.create-cancelled", cancelledReconciliation)), "bank-reconciliations.destroy")

	// ---- Tax returns and payments ---------------------------------------
	taxReturnBody := `{"tax_agency_id":601,"period_start":"2026-01-01","period_end":"2026-03-31","filing_reference":"REF","notes":"Quarter"}`
	taxReturn := create("tax-returns", base+"/tax-returns", taxReturnBody, "tax-returns.create")
	taxReturnID := goldenID(t, "tax-returns.create", taxReturn)
	taxReturnPath := fmt.Sprintf("%s/tax-returns/%d", base, taxReturnID)
	read("tax-returns", taxReturnPath, "tax-returns.show")
	list("tax-returns-list", base+"/tax-returns?search=REF&sort=period_end&direction=desc", "tax-returns.list")
	update("tax-returns", taxReturnPath, taxReturnBody, "tax-returns.update")
	put("tax-returns", taxReturnPath, taxReturnBody, "tax-returns.put")
	filed := action("tax-returns", taxReturnPath+"/file", "", "tax-returns.file")
	if filed["status"] != "filed" {
		t.Fatalf("filed return = %+v", filed)
	}
	voidedReturn := action("tax-returns", taxReturnPath+"/void", `{"void_reason":"Correction"}`, "tax-returns.void")
	if voidedReturn["status"] != "void" {
		t.Fatalf("voided return = %+v", voidedReturn)
	}
	draftReturn := create("tax-returns", base+"/tax-returns", `{"tax_agency_id":601,"period_start":"2026-04-01","period_end":"2026-04-30"}`, "tax-returns.create-draft")
	del204(fmt.Sprintf("%s/tax-returns/%d", base, goldenID(t, "tax-returns.create-draft", draftReturn)), "tax-returns.destroy")

	// A payment needs a filed return for the same agency/period boundary.
	paymentReturn := create("tax-returns", base+"/tax-returns", `{"tax_agency_id":601,"period_start":"2026-05-01","period_end":"2026-05-31"}`, "tax-returns.create-for-payment")
	action("tax-returns", fmt.Sprintf("%s/tax-returns/%d/file", base, goldenID(t, "tax-returns.create-for-payment", paymentReturn)), "", "tax-returns.file-for-payment")
	paymentBodyText := func(post bool) string {
		return fmt.Sprintf(`{"post":%t,"tax_return_id":%d,"payment_date":"2026-06-03","direction":"outgoing","bank_account_id":%d,"payment_method_id":%d,"reference":"PAY","net_amount_cents":100,"notes":"Payment"}`,
			post, goldenID(t, "tax-returns.create-for-payment", paymentReturn), chart.bank, chart.method)
	}
	taxPayment := create("tax-return-payments", base+"/tax-return-payments", paymentBodyText(false), "tax-return-payments.create")
	taxPaymentID := goldenID(t, "tax-return-payments.create", taxPayment)
	taxPaymentPath := fmt.Sprintf("%s/tax-return-payments/%d", base, taxPaymentID)
	read("tax-return-payments", taxPaymentPath, "tax-return-payments.show")
	list("tax-return-payments", base+"/tax-return-payments?search=PAY&status=draft&sort=payment_date&direction=desc", "tax-return-payments.list")
	update("tax-return-payments", taxPaymentPath, paymentBodyText(false), "tax-return-payments.update")
	put("tax-return-payments", taxPaymentPath, paymentBodyText(false), "tax-return-payments.put")
	action("tax-return-payments", taxPaymentPath+"/post", "", "tax-return-payments.post")
	voidedTaxPayment := goldenData(t, "tax-return-payments.destroy", a.goldenRequest(http.MethodDelete, taxPaymentPath, key, "", "", 200).Body.Bytes(), "tax-return-payments")
	if voidedTaxPayment["status"] != "void" {
		t.Fatalf("voided tax payment = %+v", voidedTaxPayment)
	}

	// ---- Stock adjustments ----------------------------------------------
	stockBodyText := func(post bool) string {
		return fmt.Sprintf(`{"post":%t,"adjustment_date":"2026-05-05","reason":"recount","notes":"Counted","lines":[{"item_id":%d,"qty_change":"5","unit_cost_cents":125,"notes":"counted"}]}`, post, itemID)
	}
	stock := create("stock-adjustments", base+"/stock-adjustments", stockBodyText(false), "stock-adjustments.create")
	stockID := goldenID(t, "stock-adjustments.create", stock)
	stockPath := fmt.Sprintf("%s/stock-adjustments/%d", base, stockID)
	read("stock-adjustments", stockPath, "stock-adjustments.show")
	list("stock-adjustments", base+"/stock-adjustments?search=Counted&sort=adjustment_date&direction=desc", "stock-adjustments.list")
	update("stock-adjustments", stockPath, stockBodyText(false), "stock-adjustments.update")
	put("stock-adjustments", stockPath, stockBodyText(false), "stock-adjustments.put")
	action("stock-adjustments", stockPath+"/post", "", "stock-adjustments.post")
	voidedStock := goldenData(t, "stock-adjustments.destroy", a.goldenRequest(http.MethodDelete, stockPath, key, "", "", 200).Body.Bytes(), "stock-adjustments")
	if voidedStock["voided_at"] == nil {
		t.Fatalf("voided stock adjustment = %+v", voidedStock)
	}
	unpostedStock := create("stock-adjustments", base+"/stock-adjustments", stockBodyText(false), "stock-adjustments.create-unposted")
	del204(fmt.Sprintf("%s/stock-adjustments/%d", base, goldenID(t, "stock-adjustments.create-unposted", unpostedStock)), "stock-adjustments.destroy-draft")

	del204(assetPath, "assets.destroy")
	del204(categoryPath, "asset-categories.destroy")
	// Delete the item last so tenant lists stay stable.
	del204(itemPath, "items.destroy")
}
