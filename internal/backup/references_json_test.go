package backup

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The same old public id is used by every table so a remap that guesses the
// wrong table cannot pass by accident.
func referenceFixture() *remapper {
	ids := func(prefix string) map[string]string {
		return map[string]string{prefix + "old" + "000000000": prefix + "new" + "000000000"}
	}
	public := func(base int64) map[string]int64 { return map[string]int64{"7": base, "8": base + 1} }
	m := &remapper{
		oldCompany: "companyold00000", newCompany: "companynew00000", importer: "importer0000000",
		ids: map[string]map[string]string{
			"accounts": ids("acc"), "contacts": ids("con"), "tax_codes": ids("tax"), "tax_agencies": ids("agy"),
			"items": ids("itm"), "payment_methods": ids("pay"), "journal_entries": ids("jen"), "journal_lines": ids("jln"),
			"bills": ids("bil"), "invoices": ids("inv"), "bank_statement_imports": ids("imp"), "grants": ids("gnt"),
			"credit_memos": ids("crm"), "bill_payments": ids("bpm"), "expenses": ids("exp"), "classifications": ids("cls"),
			"locations": ids("loc"), "funds": ids("fnd"), "budgets": ids("bgt"), "company_members": ids("mem"),
			"recurring_documents": ids("rdc"), "recurring_journal_entries": ids("rje"), "document_folders": ids("fld"),
		},
		public: map[string]map[string]int64{
			"accounts": public(701), "contacts": public(703), "tax_codes": public(705), "tax_agencies": public(707),
			"items": public(709), "payment_methods": public(711), "journal_entries": public(713), "journal_lines": public(715),
			"bills": public(717), "invoices": public(719), "bank_statement_imports": public(721), "grants": public(723),
			"credit_memos": public(725), "bill_payments": public(727), "expenses": public(729), "classifications": public(731),
			"locations": public(733), "funds": public(735), "budgets": public(737),
		},
		users: map[string]string{}, recordPublic: map[string]int64{}, skippedMembers: map[string]bool{},
	}
	m.ids["companies"] = map[string]string{m.oldCompany: m.newCompany}
	return m
}

func jn(value string) json.Number { return json.Number(value) }

func TestBackupJSONReferencesMapTheNamedTableAndLeaveEverythingElse(t *testing.T) {
	m := referenceFixture()
	pub := func(table string) int64 { return m.public[table]["7"] }
	rec := func(table string) string {
		for old, newID := range m.ids[table] {
			if old != "" {
				return newID
			}
		}
		return ""
	}
	audit := map[string]any{
		"id": jn("7"), "public_id": jn("7"), "record_id": "invold000000000",
		"account_id": jn("7"), "account_record_id": "accold000000000", "bank_account_id": jn("7"),
		"liability_account_id": jn("7"), "settlement_account": jn("7"), "expense_account_id": jn("7"),
		"contact_id": jn("7"), "contact_record_id": "conold000000000", "payee_contact_id": jn("7"),
		"tax_code_id": jn("7"), "tax_code_record_id": "taxold000000000", "tax_agency_id": jn("7"),
		"item_id": jn("7"), "payment_method_id": jn("7"), "journal_id": jn("7"), "journal_entry_id": jn("7"),
		"journal_line_id": jn("7"), "bill_id": jn("7"), "invoice_id": jn("7"), "source_import_id": jn("7"),
		"reversal_id": jn("7"), "reversal_record_id": "jenold000000000",
		"before_ids": []any{jn("7"), jn("8")}, "after_ids": []any{jn("7")},
		"journal_before": map[string]any{
			"entry": map[string]any{
				"id": jn("7"), "record_id": "jenold000000000", "entry_no": "JE-1",
				"reversed_by_entry": "jenold000000000", "memo": "accold000000000",
			},
			"lines": []any{map[string]any{
				"id": jn("7"), "record_id": "jlnold000000000", "account_id": jn("7"),
				"account_record_id": "accold000000000", "contact_record_id": "conold000000000",
				"tax_code_record_id": "taxold000000000", "memo": "jlnold000000000",
			}},
		},
		"attributes": map[string]any{"accold000000000": "taxold000000000", "memo": "invold000000000"},
		"memo":       "invold000000000", "code": "7", "amount_cents": jn("7"), "year": jn("7"),
		"count": jn("7"), "name": "7", "source": "7", "before": "7", "after": "7",
	}
	out, err := m.jsonField("ll_audit_rows", "payload", "invoice", audit)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(map[string]any)
	want := map[string]any{
		"id": pub("invoices"), "public_id": pub("invoices"), "record_id": rec("invoices"),
		"account_id": pub("accounts"), "account_record_id": rec("accounts"), "bank_account_id": pub("accounts"),
		"liability_account_id": pub("accounts"), "settlement_account": pub("accounts"), "expense_account_id": pub("accounts"),
		"contact_id": pub("contacts"), "contact_record_id": rec("contacts"), "payee_contact_id": pub("contacts"),
		"tax_code_id": pub("tax_codes"), "tax_code_record_id": rec("tax_codes"), "tax_agency_id": pub("tax_agencies"),
		"item_id": pub("items"), "payment_method_id": pub("payment_methods"), "journal_id": pub("journal_entries"),
		"journal_entry_id": pub("journal_entries"), "journal_line_id": pub("journal_lines"), "bill_id": pub("bills"),
		"invoice_id": pub("invoices"), "source_import_id": pub("bank_statement_imports"), "reversal_id": pub("journal_entries"),
		"reversal_record_id": rec("journal_entries"),
		"before_ids":         []any{pub("journal_lines"), pub("journal_lines") + 1},
		"after_ids":          []any{pub("journal_lines")},
		"memo":               "invold000000000", "code": "7", "amount_cents": jn("7"), "year": jn("7"),
		"count": jn("7"), "name": "7", "source": "7", "before": "7", "after": "7",
	}
	for key, expected := range want {
		if !reflect.DeepEqual(got[key], expected) {
			t.Fatalf("%s = %#v, want %#v", key, got[key], expected)
		}
	}
	snapshot := got["journal_before"].(map[string]any)
	entry := snapshot["entry"].(map[string]any)
	if entry["id"] != pub("journal_entries") || entry["record_id"] != rec("journal_entries") ||
		entry["reversed_by_entry"] != rec("journal_entries") || entry["memo"] != "accold000000000" {
		t.Fatalf("entry snapshot = %#v", entry)
	}
	line := snapshot["lines"].([]any)[0].(map[string]any)
	if line["id"] != pub("journal_lines") || line["record_id"] != rec("journal_lines") ||
		line["account_id"] != pub("accounts") || line["account_record_id"] != rec("accounts") ||
		line["contact_record_id"] != rec("contacts") || line["tax_code_record_id"] != rec("tax_codes") ||
		line["memo"] != "jlnold000000000" {
		t.Fatalf("line snapshot = %#v", line)
	}
	attrs := got["attributes"].(map[string]any)
	if attrs["accold000000000"] != "taxold000000000" || attrs["memo"] != "invold000000000" {
		t.Fatalf("free text object changed: %#v", attrs)
	}

	fields := []struct {
		table, field, resource string
		in, want               any
	}{
		{"tax_returns", "excluded_journal_lines", "",
			[]any{jn("7"), jn("8")}, []any{pub("journal_lines"), pub("journal_lines") + 1}},
		{"bank_reconciliations", "marked_line_ids", "",
			[]any{jn("7")}, []any{pub("journal_lines")}},
		{"tax_returns", "return_adjustments", "",
			[]any{map[string]any{"id": jn("1"), "kind": "other", "account_id": jn("7"), "amount_cents": jn("250"), "memo": "accold000000000"}},
			[]any{map[string]any{"id": jn("1"), "kind": "other", "account_id": pub("accounts"), "amount_cents": jn("250"), "memo": "accold000000000"}}},
		{"tax_returns", "return_line_snapshot", "",
			[]any{map[string]any{"id": jn("7"), "journal_entry_id": jn("7"), "journal_line_id": jn("7"),
				"source_type": "invoice", "source_id": jn("7"), "entry_no": "INV-7", "memo": "7"}},
			[]any{map[string]any{"id": pub("journal_lines"), "journal_entry_id": pub("journal_entries"),
				"journal_line_id": pub("journal_lines"), "source_type": "invoice", "source_id": pub("invoices"),
				"entry_no": "INV-7", "memo": "7"}}},
		{"inbox_items", "extracted", "",
			map[string]any{"vendor": "7", "amount_cents": jn("7"), "suggested_account_id": jn("7"),
				"taxes": []any{map[string]any{"label": "State", "rate_bp": jn("700"), "tax_code_id": jn("7"), "amount_cents": jn("7")}}},
			map[string]any{"vendor": "7", "amount_cents": jn("7"), "suggested_account_id": pub("accounts"),
				"taxes": []any{map[string]any{"label": "State", "rate_bp": jn("700"), "tax_code_id": pub("tax_codes"), "amount_cents": jn("7")}}}},
		{"companies", "settings", "",
			map[string]any{"invoice_settings": map[string]any{"default_sales_account_id": jn("7"), "footer_message": "accold000000000"}},
			map[string]any{"invoice_settings": map[string]any{"default_sales_account_id": pub("accounts"), "footer_message": "accold000000000"}}},
		{"recurring_documents", "template", "",
			map[string]any{"contact_id": jn("7"), "memo": "conold000000000", "lines": []any{map[string]any{
				"account_id": jn("7"), "item_id": jn("7"), "tax_code_id": jn("7"), "secondary_tax_code_id": jn("7"),
				"class_id": jn("7"), "location_id": jn("7"), "fund_id": jn("7"), "description": "7", "unit_price_cents": jn("700")}}},
			map[string]any{"contact_id": pub("contacts"), "memo": "conold000000000", "lines": []any{map[string]any{
				"account_id": pub("accounts"), "item_id": pub("items"), "tax_code_id": pub("tax_codes"),
				"secondary_tax_code_id": pub("tax_codes"), "class_id": pub("classifications"),
				"location_id": pub("locations"), "fund_id": pub("funds"), "description": "7", "unit_price_cents": jn("700")}}}},
		{"recurring_journal_entries", "template", "",
			map[string]any{"memo": "jlnold000000000", "lines": []any{map[string]any{
				"account_id": jn("7"), "contact_id": jn("7"), "tax_code_id": jn("7"), "class_id": jn("7"),
				"location_id": jn("7"), "fund_id": jn("7"), "debit_cents": jn("7"), "memo": "7"}}},
			map[string]any{"memo": "jlnold000000000", "lines": []any{map[string]any{
				"account_id": pub("accounts"), "contact_id": pub("contacts"), "tax_code_id": pub("tax_codes"),
				"class_id": pub("classifications"), "location_id": pub("locations"), "fund_id": pub("funds"),
				"debit_cents": jn("7"), "memo": "7"}}}},
		{"pay_run_items", "manual_earnings", "",
			[]any{map[string]any{"code": "7", "name": "accold000000000", "amount_cents": jn("7"),
				"expense_account_id": jn("7"), "liability_account_id": jn("7")}},
			[]any{map[string]any{"code": "7", "name": "accold000000000", "amount_cents": jn("7"),
				"expense_account_id": pub("accounts"), "liability_account_id": pub("accounts")}}},
		{"memorized_reports", "settings", "",
			map[string]any{"account": []any{"7"}, "accounts": []any{"7", "8"}, "contact": []any{"7"},
				"start": []any{"2026-01-01"}, "item": []any{"7"}},
			map[string]any{"account": []any{"701"}, "accounts": []any{"701", "702"},
				"contact": []any{"703"}, "start": []any{"2026-01-01"}, "item": []any{"709"}}},
		{"report_packages", "settings", "",
			map[string]any{"title": "7", "items": []any{map[string]any{"report_key": "reports.trial-balance",
				"query": map[string]any{"account": []any{"7"}, "start": []any{"2026-01-01"}}}}},
			map[string]any{"title": "7", "items": []any{map[string]any{"report_key": "reports.trial-balance",
				"query": map[string]any{"account": []any{"701"}, "start": []any{"2026-01-01"}}}}}},
		{"report_sections", "settings", "",
			[]any{map[string]any{"name": "Sales", "accounts": []any{jn("7")}, "memo": "accold000000000"}},
			[]any{map[string]any{"name": "Sales", "accounts": []any{pub("accounts")}, "memo": "accold000000000"}}},
		{"bank_statement_lines", "suggested_bill_allocations", "",
			[]any{map[string]any{"bill_id": jn("7"), "amount_cents": jn("700")}},
			[]any{map[string]any{"bill_id": pub("bills"), "amount_cents": jn("700")}}},
		{"employee_recurring_items", "data", "",
			map[string]any{"code": "7", "expense_account_id": jn("7"), "liability_account_id": jn("7")},
			map[string]any{"code": "7", "expense_account_id": pub("accounts"), "liability_account_id": pub("accounts")}},
	}
	for _, test := range fields {
		t.Run(test.table+"."+test.field, func(t *testing.T) {
			out, err := m.jsonField(test.table, test.field, test.resource, test.in)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(out, test.want) {
				t.Fatalf("\n got %#v\nwant %#v", out, test.want)
			}
		})
	}
}

// Opaque JSON columns keep every byte of user text, even strings and keys that
// equal live record IDs.
func TestBackupOpaqueJSONIsNeverRewritten(t *testing.T) {
	m := referenceFixture()
	value := map[string]any{
		"accold000000000": "invold000000000", "memo": "taxold000000000", "code": "7",
		"year": jn("7"), "amount_cents": jn("7"), "vendor": "conold000000000",
	}
	for _, field := range []struct{ table, name string }{
		{"bank_import_profiles", "mapping"}, {"bank_statement_imports", "mapping"},
		{"bank_statement_imports", "parse_meta"}, {"bank_statement_lines", "raw"},
		{"data_migration_runs", "step_results"}, {"report_email_schedules", "recipients"},
		{"currency_revaluations", "rate_snapshot"}, {"pay_run_items", "accrual_takes"},
	} {
		t.Run(field.table+"."+field.name, func(t *testing.T) {
			copy := deepCopyJSON(t, value).(map[string]any)
			out, err := m.jsonField(field.table, field.name, "", copy)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(out, value) {
				t.Fatalf("opaque JSON changed: %#v", out)
			}
		})
	}
}

func TestBackupJSONRefusesSecretsAndUnclassifiedFields(t *testing.T) {
	m := referenceFixture()
	for field := range documentFields {
		table, name, _ := strings.Cut(field, ".")
		if _, err := m.jsonField(table, name, "", nil); err != nil {
			t.Errorf("%s has no restore rule: %v", field, err)
		}
		nested := []any{map[string]any{"open": map[string]any{"access_token": "x"}}}
		if _, err := m.jsonField(table, name, "", nested); err == nil {
			t.Errorf("%s accepted a nested credential", field)
		}
	}
	if _, err := m.jsonField("accounts", "invented", "", nil); err == nil {
		t.Error("an unclassified JSON field was accepted")
	}
}

func deepCopyJSON(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestObservedAuditSnapshotsRemapAttributeReferences(t *testing.T) {
	m := referenceFixture()
	payload := map[string]any{
		"attributes": map[string]any{
			"id": jn("7"), "company_id": m.oldCompany, "contact_id": "conold000000000",
			"memo": "conold000000000",
		},
		"changes": map[string]any{
			"contact_id":       map[string]any{"from": "conold000000000", "to": nil},
			"journal_entry_id": map[string]any{"from": nil, "to": "jenold000000000"},
		},
	}
	mapped, err := m.jsonField("ll_audit_rows", "payload", "invoice", payload)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"attributes": map[string]any{
			"id": int64(719), "company_id": m.newCompany, "contact_id": "connew000000000",
			"memo": "conold000000000",
		},
		"changes": map[string]any{
			"contact_id":       map[string]any{"from": "connew000000000", "to": nil},
			"journal_entry_id": map[string]any{"from": nil, "to": "jennew000000000"},
		},
	}
	if !reflect.DeepEqual(mapped, want) {
		t.Fatalf("observed snapshot = %#v, want %#v", mapped, want)
	}
}

func TestAssetSourceRemapsItsOriginatingTable(t *testing.T) {
	for _, source := range []struct {
		resource string
		want     int64
	}{{"bill", 717}, {"journal_entry", 713}, {"cheque", 740}, {"unknown", 0}} {
		m := referenceFixture()
		m.public["cheques"] = map[string]int64{"7": 740}
		asset := row{"company": m.oldCompany, "source_type": source.resource, "source_id": jn("7")}
		if err := m.changeRow(table{name: "assets"}, asset); err != nil {
			t.Fatal(err)
		}
		if asset["source_id"] != source.want || source.want == 0 && asset["source_type"] != "" {
			t.Fatalf("restored source %s = %+v", source.resource, asset)
		}
	}
}

func TestQuickBooksBackupConfigurationLinkRemapsDestination(t *testing.T) {
	m := referenceFixture()
	const oldSetting, oldRun = "payold000000000", "runold000000000"
	m.ids["payment_terms"] = map[string]string{oldSetting: "trmnew000000000"}
	m.ids["data_migration_runs"] = map[string]string{oldRun: "runnew000000000"}
	for kind, want := range map[string]string{"term": "trmnew000000000", "method": "paynew000000000"} {
		event := row{
			"action":        "quickbooks_migration.backup_configuration_linked",
			"resource_type": "data_migration_run", "resource_id": oldRun,
			"payload": map[string]any{"kind": kind, "record_id": oldSetting, "source_id": jn("7")},
		}
		if err := m.changeRow(table{name: "ll_audit_rows", columns: []column{{name: "payload", kind: "json"}}}, event); err != nil {
			t.Fatal(err)
		}
		payload := event["payload"].(map[string]any)
		if event["resource_id"] != "runnew000000000" || payload["record_id"] != want || payload["source_id"] != jn("7") {
			t.Fatalf("unexpected restored %s link: %+v", kind, event)
		}
	}
}
