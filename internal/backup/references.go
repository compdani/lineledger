package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/compdani/lineledger/internal/bankstatement"
)

var resourceTables = map[string]string{
	"account": "accounts", "asset": "assets", "asset_category": "asset_categories",
	"attachment": "attachments", "bank_import_profile": "bank_import_profiles",
	"bank_reconciliation": "bank_reconciliations", "bank_rule": "bank_rules",
	"bank_statement_import": "bank_statement_imports", "bank_statement_line": "bank_statement_lines",
	"bill": "bills", "bill_payment": "bill_payments", "budget": "budgets",
	"cheque": "cheques", "class": "classifications", "classification": "classifications",
	"company": "companies", "company_currency": "company_currencies", "contact": "contacts",
	"credit_memo": "credit_memos", "currency_revaluation": "currency_revaluations", "customer_receipt": "customer_receipts",
	"data_migration_run": "data_migration_runs", "deposit": "deposits", "document_folder": "document_folders", "inbox_item": "inbox_items", "donation": "donations",
	"employee_payroll_profile": "employee_payroll_profiles", "estimate": "estimates",
	"exchange_rate": "exchange_rates", "expense": "expenses", "form_style": "form_styles",
	"fund": "funds", "grant": "grants", "grant_recognition": "grant_recognitions",
	"invoice": "invoices", "invoice_template": "invoice_templates", "item": "items",
	"item_category": "item_categories", "journal_entry": "journal_entries", "journal_line": "journal_lines",
	"journal_entry_template": "journal_entry_templates", "location": "locations",
	"member": "members", "membership_level": "membership_levels",
	"opening_balance": "opening_balance_states", "opening_balance_state": "opening_balance_states",
	"payment_method": "payment_methods", "payment_term": "payment_terms", "pay_run": "pay_runs",
	"pay_run_item": "pay_run_items", "payroll_cheque": "payroll_cheques", "payroll_schedule": "payroll_schedules",
	"purchase_order": "purchase_orders", "recurring_document": "recurring_documents",
	"recurring_journal_entry": "recurring_journal_entries", "sales_order": "sales_orders",
	"sales_receipt": "sales_receipts", "stock_adjustment": "stock_adjustments",
	"stock_layer": "stock_layers", "stock_movement": "stock_movements",
	"tax_agency": "tax_agencies", "tax_code": "tax_codes", "tax_return": "tax_returns",
	"tax_return_payment": "tax_return_payments", "time_entry": "time_entries",
	"time_off_policy": "time_off_policies", "time_off_request": "time_off_requests",
	"transfer": "transfers", "vendor_credit": "vendor_credits",
}

type remapper struct {
	oldCompany   string
	newCompany   string
	importer     string
	ids          map[string]map[string]string
	public       map[string]map[string]int64
	recordPublic map[string]int64
	users        map[string]string
	// skippedMembers are new IDs of memberships that are not restored.
	skippedMembers map[string]bool
}

func (m *remapper) record(target, old string, required bool) (string, error) {
	if old == "" {
		if required {
			return "", fmt.Errorf("missing %s reference", target)
		}
		return "", nil
	}
	if target == "users" {
		if id := m.users[old]; id != "" {
			return id, nil
		}
		return m.importer, nil
	}
	if id := m.ids[target][old]; id != "" {
		return id, nil
	}
	return "", fmt.Errorf("unresolved %s reference in backup", target)
}

func (m *remapper) publicID(target string, old any) (int64, error) {
	id := m.public[target][numberString(old)]
	if id == 0 {
		return 0, fmt.Errorf("unresolved %s public ID in backup", target)
	}
	return id, nil
}

func numberString(v any) string {
	if n, ok := v.(json.Number); ok {
		if i, err := n.Int64(); err == nil && i > 0 {
			return strconv.FormatInt(i, 10)
		}
		return ""
	}
	return asString(v)
}

func (m *remapper) historicalID(target, old string) string {
	if id := m.ids[target][old]; id != "" {
		return id
	}
	raw := sha256.Sum256([]byte(m.newCompany + "\x00" + target + "\x00" + old))
	return hex.EncodeToString(raw[:])[:15]
}

func (m *remapper) changeRow(t table, r row) error {
	if t.name == "ll_sequences" {
		scope := asString(r["scope"])
		switch {
		case scope == "journal:"+m.oldCompany, scope == "stock_adjustments.no:"+m.oldCompany,
			strings.HasPrefix(scope, "company:"+m.oldCompany+":"):
			r["scope"] = strings.Replace(scope, ":"+m.oldCompany, ":"+m.newCompany, 1)
		default:
			return fmt.Errorf("invalid company sequence scope")
		}
	}
	if t.name == "companies" && r["id"] != m.oldCompany || r["company"] != nil && r["company"] != m.oldCompany {
		return fmt.Errorf("backup row claims a different company")
	}
	oldID := asString(r["id"])
	oldAccount := asString(r["account"])
	r["id"] = m.ids[t.name][oldID]
	for _, f := range t.columns {
		// Native relations, including pay run wage snapshots, are declared in
		// the backup schema. Optional fields absent from an older backup stay empty.
		if strings.HasPrefix(f.kind, "r/") {
			parts := strings.Split(f.kind, "/")
			id, err := m.record(parts[1], asString(r[f.name]), f.name == "company" || t.name == "budget_lines" && f.name == "budget")
			if err != nil {
				return fmt.Errorf("%s.%s: %w", t.name, f.name, err)
			}
			r[f.name] = id
		}
		if f.kind == "json" {
			resourceType := asString(r["resource_type"])
			if t.name == "ll_audit_rows" && f.name == "payload" && r["action"] == "quickbooks_migration.backup_configuration_linked" {
				// The event belongs to the migration run, but record_id names
				// the destination payment setting used for deduplication.
				payload, _ := r[f.name].(map[string]any)
				switch payload["kind"] {
				case "term":
					resourceType = "payment_term"
				case "method":
					resourceType = "payment_method"
				}
			}
			v, err := m.jsonField(t.name, f.name, resourceType, r[f.name])
			if err != nil {
				return fmt.Errorf("%s.%s: %w", t.name, f.name, err)
			}
			r[f.name] = v
		}
	}
	if r["public_id"] != nil {
		r["public_id"] = m.public[t.name][numberString(r["public_id"])]
	}
	switch t.name {
	case "journal_entries":
		if r["has_source_public_id"] == true {
			target := resourceTables[asString(r["source_kind"])]
			id, err := m.publicID(target, r["source_public_id"])
			if err != nil {
				return fmt.Errorf("source kind %q: %w", r["source_kind"], err)
			}
			r["source_public_id"] = id
		}
		if raw := asString(r["source_external_id"]); strings.HasPrefix(raw, "asset_dep:") {
			parts := strings.Split(raw, ":")
			if len(parts) != 3 {
				return fmt.Errorf("invalid depreciation source")
			}
			parts[1] = m.historicalID("assets", parts[1])
			r["source_external_id"] = strings.Join(parts, ":")
		}
	case "assets":
		if old := numberString(r["source_id"]); old != "" && old != "0" {
			target := resourceTables[asString(r["source_type"])]
			r["source_id"] = m.public[target][old]
			if r["source_id"] == int64(0) {
				r["source_type"] = ""
			}
		}
	case "stock_layers", "stock_movements":
		if old := asString(r["source_line_id"]); old != "" {
			target := map[string]string{
				"bill": "bill_lines", "invoice": "invoice_lines", "credit_memo": "credit_memo_lines",
				"sales_receipt": "sales_receipt_lines", "stock_adjustment": "stock_adjustment_lines",
			}[asString(r["source_kind"])]
			r["source_line_id"] = m.historicalID(target, old)
		}
		if raw := asString(r["source_id"]); raw != "" {
			target := resourceTables[asString(r["source_kind"])]
			if validID(raw) {
				r["source_id"] = m.historicalID(target, raw)
			} else if id := m.public[target][raw]; id > 0 {
				r["source_id"] = strconv.FormatInt(id, 10)
			}
		}
	case "bank_statement_lines":
		amount, err := numberInt(r["amount_cents"])
		if err != nil {
			return err
		}
		account := m.recordPublic[oldAccount]
		if account == 0 {
			return fmt.Errorf("bank statement line has no remapped account")
		}
		r["fingerprint"] = bankstatement.Fingerprint(account, asString(r["txn_date"]), amount, asString(r["description"]), asString(r["external_id"]))
	case "ll_recurring_occurrences":
		target := asString(r["schedule_kind"])
		if target != "recurring_documents" && target != "recurring_journal_entries" {
			return fmt.Errorf("invalid recurring schedule kind")
		}
		r["schedule_id"] = m.historicalID(target, asString(r["schedule_id"]))
	case "attachments":
		id, err := m.publicID(resourceTables[asString(r["attachable_type"])], r["attachable_id"])
		if err != nil {
			return err
		}
		r["attachable_id"] = id
		r["disk"] = ""
	case "ll_audit_rows":
		if old := asString(r["actor_id"]); old != "" {
			if r["actor_collection"] == "users" {
				mapped, _ := m.record("users", old, false)
				r["actor_id"] = mapped
			} else {
				return fmt.Errorf("invalid audit actor in backup")
			}
		}
		if old := asString(r["resource_id"]); old != "" {
			target := resourceTables[asString(r["resource_type"])]
			if validID(old) {
				r["resource_id"] = m.historicalID(target, old)
			} else if id := m.public[target][old]; id > 0 {
				r["resource_id"] = strconv.FormatInt(id, 10)
			}
		}
	case "document_folders":
		// Sharing follows the memberships that are restored. A dropped creator
		// leaves the folder to owners and admins, as in Laravel.
		if m.skippedMembers[asString(r["created_by_member"])] {
			r["created_by_member"] = ""
		}
		viewers := []any{}
		if list, ok := r["viewer_members"].([]any); ok {
			for _, id := range list {
				old := asString(id)
				if newID := m.ids["company_members"][old]; newID != "" && !m.skippedMembers[newID] {
					viewers = append(viewers, newID)
				}
			}
		}
		r["viewer_members"] = viewers
	case "inbox_items":
		if old := numberString(r["promoted_document_id"]); old != "" {
			kind := asString(r["promoted_document_type"])
			target := map[string]string{"bill": "bills", "reimbursement": "bills", "expense": "expenses", "bank": "expenses"}[kind]
			id, err := m.publicID(target, old)
			if err != nil {
				return err
			}
			r["promoted_document_id"] = id
		}
		// Reading starts again only when someone asks for it.
		if status := r["status"]; status == "pending" || status == "processing" {
			r["status"] = "needs_review"
		}
	case "report_email_schedules":
		if old := asString(r["group"]); old != "" {
			r["group"] = m.historicalID("memorized_report_groups", old)
		}
		// A destination owner must explicitly enable outbound delivery.
		r["is_active"] = false
		r["paused_reason"] = "Review recipients after restoring the company."
	}
	return nil
}

// jsonField remaps only references that the writing code puts under a known
// key. Values, object keys, memos and user codes are never compared with the
// record-ID map, so free text cannot be changed even when it looks like an ID.
func (m *remapper) jsonField(table, field, resourceType string, value any) (any, error) {
	if err := refuseSecretJSON(value); err != nil {
		return nil, err
	}
	switch table + "." + field {
	case "ll_audit_rows.payload":
		return m.walk(value, auditPayloadRule(resourceTables[resourceType]))
	case "companies.settings":
		return m.walk(value, settingsRule())
	case "document_folders.viewer_members":
		// Membership and viewer ids are handled on the decoded row, where a
		// dropped membership can be removed.
		return value, nil
	case "inbox_items.extracted":
		return m.walk(value, inboxRule())
	case "bank_reconciliations.marked_line_ids", "tax_returns.excluded_journal_lines":
		return m.publicArray(value, "journal_lines")
	case "tax_returns.return_adjustments":
		return m.walk(value, arrayOf(taxAdjustmentRule()))
	case "tax_returns.return_line_snapshot":
		return m.walk(value, arrayOf(taxLineRule()))
	case "tax_returns.return_reconciliation":
		return value, nil
	case "pay_run_items.manual_earnings", "pay_run_items.recurring_earnings",
		"pay_run_items.recurring_deductions", "pay_run_items.recurring_contributions":
		return m.walk(value, arrayOf(payrollAmountRule()))
	case "pay_run_items.accrual_takes":
		return value, nil
	case "recurring_documents.template":
		return m.walk(value, documentTemplateRule())
	case "recurring_journal_entries.template":
		return m.walk(value, journalTemplateRule())
	case "memorized_reports.settings":
		return m.walk(value, reportSettingsRule())
	case "report_packages.settings":
		return m.walk(value, reportPackageRule())
	case "report_sections.settings":
		return m.walk(value, arrayOf(reportSettingsRule()))
	case "bank_statement_lines.suggested_bill_allocations":
		return m.walk(value, arrayOf(billAllocationRule()))
	case "employee_recurring_items.data":
		return m.walk(value, payrollRecurringRule())
	case "data_migration_runs.step_results":
		// Pending work is installation-local; the results themselves are opaque.
		return stripJSONKey(value, "job_id"), nil
	case "currency_revaluations.rate_snapshot", "bank_import_profiles.mapping", "bank_statement_imports.mapping",
		"bank_statement_imports.parse_meta", "bank_statement_lines.raw", "report_email_schedules.recipients":
		// These objects are source text, column mappings, or email addresses.
		return value, nil
	case "daily_insights.facts":
		// Detector amounts and labels only.
		return value, nil
	default:
		return nil, fmt.Errorf("unclassified JSON field %s.%s", table, field)
	}
}

// refuseSecretJSON rejects credential-shaped keys at any depth, including
// inside values that hold no references.
func refuseSecretJSON(value any) error {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if secretJSONKey(key) {
				return fmt.Errorf("backup JSON contains a credential field")
			}
			if err := refuseSecretJSON(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range typed {
			if err := refuseSecretJSON(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *remapper) publicArray(value any, target string) (any, error) {
	list, ok := value.([]any)
	if !ok {
		if value == nil {
			return value, nil
		}
		return nil, fmt.Errorf("expected an array of %s references", target)
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		mapped, err := m.reference(item, refPublic, target, true)
		if err != nil {
			return nil, err
		}
		out = append(out, mapped)
	}
	return out, nil
}

type refKind int

const (
	refLiteral refKind = iota
	refPublic
	refRecord
)

// reference maps one value that the caller has already proved names a table.
func (m *remapper) reference(value any, kind refKind, target string, historical bool) (any, error) {
	switch kind {
	case refLiteral:
		return value, nil
	case refRecord:
		text := asString(value)
		if text == "" {
			return value, nil
		}
		if target == "users" {
			if id := m.users[text]; id != "" {
				return id, nil
			}
			return m.importer, nil
		}
		if !validID(text) {
			return nil, fmt.Errorf("invalid %s record reference", target)
		}
		if mapped := m.ids[target][text]; mapped != "" {
			return mapped, nil
		}
		if historical {
			return m.historicalID(target, text), nil
		}
		return nil, fmt.Errorf("unresolved %s reference in backup", target)
	case refPublic:
		var raw string
		switch typed := value.(type) {
		case json.Number:
			raw = numberString(typed)
		case int64:
			if typed > 0 {
				raw = strconv.FormatInt(typed, 10)
			}
		case int:
			if typed > 0 {
				raw = strconv.Itoa(typed)
			}
		case float64:
			if typed > 0 && typed == float64(int64(typed)) {
				raw = strconv.FormatInt(int64(typed), 10)
			}
		case string:
			text := strings.TrimSpace(typed)
			if id, err := strconv.ParseInt(text, 10, 64); err == nil && id > 0 {
				raw = text
			} else if validID(text) {
				return nil, fmt.Errorf("invalid %s public reference", target)
			} else {
				return value, nil
			}
		default:
			return value, nil
		}
		if raw == "" {
			return value, nil
		}
		if id := m.public[target][raw]; id > 0 {
			if _, text := value.(string); text {
				// Report settings are query strings; they stay text.
				return strconv.FormatInt(id, 10), nil
			}
			return id, nil
		}
		if historical {
			if _, text := value.(string); text {
				return "0", nil
			}
			// A deleted source row has no counterpart. Zero is safer than
			// leaving the old number where it could name another table's row.
			return int64(0), nil
		}
		return nil, fmt.Errorf("unresolved %s public ID in backup", target)
	}
	return value, nil
}

// --- JSON rules ------------------------------------------------------------

// jsonRule describes one JSON position. Only positions that carry a reference
// get a table; every other position is left exactly as stored.
type jsonRule struct {
	kind    refKind
	table   string
	fields  map[string]*jsonRule
	item    *jsonRule
	open    bool
	resolve func(map[string]any) *jsonRule
}

func refPublicRule(table string) *jsonRule { return &jsonRule{kind: refPublic, table: table} }
func refRecordRule(table string) *jsonRule { return &jsonRule{kind: refRecord, table: table} }
func literalRule() *jsonRule               { return &jsonRule{} }
func openObjectRule(fields map[string]*jsonRule) *jsonRule {
	return &jsonRule{fields: fields, open: true}
}
func objectRule(fields map[string]*jsonRule) *jsonRule { return &jsonRule{fields: fields} }
func arrayOf(item *jsonRule) *jsonRule                 { return &jsonRule{item: item} }
func listOrValue(table string) *jsonRule {
	return &jsonRule{kind: refPublic, table: table, item: refPublicRule(table)}
}

// Observed fields share the backup schema's relation registry. Their keys
// differ from the richer historical posting snapshots, which use public IDs.
func observedAuditRules(resource string, changes bool) *jsonRule {
	fields := map[string]*jsonRule{"id": refPublicRule(resource)}
	for _, field := range strings.Fields(tableFields[resource]) {
		name, kind, _ := strings.Cut(field, ":")
		parts := strings.Split(kind, "/")
		if len(parts) == 3 && parts[0] == "r" {
			fields[name+"_id"] = refRecordRule(parts[1])
		}
	}
	if resource == "tax_returns" {
		fields["excluded_journal_lines"] = arrayOf(refPublicRule("journal_lines"))
		fields["return_adjustments"] = arrayOf(taxAdjustmentRule())
		fields["return_line_snapshot"] = arrayOf(taxLineRule())
	}
	if changes {
		for name, rule := range fields {
			fields[name] = openObjectRule(map[string]*jsonRule{"from": rule, "to": rule})
		}
	}
	return openObjectRule(fields)
}

func auditFieldRules(resource string) map[string]*jsonRule {
	rules := map[string]*jsonRule{
		"id":        literalRule(),
		"public_id": literalRule(),
		// ll_jobs rows are installation-local operational state and are never
		// restored, so a historical replay job id is kept as text.
		"job_id":               literalRule(),
		"record_id":            literalRule(),
		"account_id":           refPublicRule("accounts"),
		"bank_account_id":      refPublicRule("accounts"),
		"liability_account_id": refPublicRule("accounts"),
		"expense_account_id":   refPublicRule("accounts"),
		"settlement_account":   refPublicRule("accounts"),
		"account_record_id":    refRecordRule("accounts"),
		"contact_id":           refPublicRule("contacts"),
		"payee_contact_id":     refPublicRule("contacts"),
		"funder_contact_id":    refPublicRule("contacts"),
		"contact_record_id":    refRecordRule("contacts"),
		"tax_code_id":          refPublicRule("tax_codes"),
		"tax_code_record_id":   refRecordRule("tax_codes"),
		"tax_agency_id":        refPublicRule("tax_agencies"),
		"item_id":              refPublicRule("items"),
		"payment_method_id":    refPublicRule("payment_methods"),
		"class_id":             refPublicRule("classifications"),
		"location_id":          refPublicRule("locations"),
		"fund_id":              refPublicRule("funds"),
		"journal_id":           refPublicRule("journal_entries"),
		"journal_entry":        refRecordRule("journal_entries"),
		"journal_entry_id":     refPublicRule("journal_entries"),
		"entry_id":             refPublicRule("journal_entries"),
		"reversal_id":          refPublicRule("journal_entries"),
		"reversal_entry_id":    refPublicRule("journal_entries"),
		"reversal_record_id":   refRecordRule("journal_entries"),
		"journal_line_id":      refPublicRule("journal_lines"),
		"line_id":              refPublicRule("journal_lines"),
		"bill_id":              refPublicRule("bills"),
		"invoice_id":           refPublicRule("invoices"),
		"grant_id":             refPublicRule("grants"),
		"credit_memo_id":       refPublicRule("credit_memos"),
		"bill_payment_id":      refPublicRule("bill_payments"),
		"expense_id":           refPublicRule("expenses"),
		"source_import_id":     refPublicRule("bank_statement_imports"),
		"before_ids":           arrayOf(refPublicRule("journal_lines")),
		"after_ids":            arrayOf(refPublicRule("journal_lines")),
		"marked_line_ids":      arrayOf(refPublicRule("journal_lines")),
		"journal_before":       journalSnapshot(),
		"journal_after":        journalSnapshot(),
		"original":             journalSnapshot(),
		"lines":                &jsonRule{kind: refLiteral, item: journalLineRule()},
		"chart_seed":           literalRule(),
		"reused":               literalRule(),
		"quickbooks_backup":    literalRule(),
		"attributes":           observedAuditRules(resource, false),
		"changes":              observedAuditRules(resource, true),
		"rate_snapshot":        openObjectRule(nil),
		"reconciliation":       openObjectRule(nil),
		"crossed_dates":        arrayOf(literalRule()),
		"warnings_confirmed":   literalRule(),
		"warn_date":            literalRule(),
		"source_id":            {resolve: func(obj map[string]any) *jsonRule { return dynamicRef(obj) }},
		"document_id":          {resolve: func(obj map[string]any) *jsonRule { return dynamicRef(obj) }},
		"promoted_document_id": {resolve: func(obj map[string]any) *jsonRule { return dynamicRef(obj) }},
		"merged_into":          mergedAccountRule(),
		"absorbed":             mergedAccountRule(),
	}
	rules["default_inventory_asset_account"] = refRecordRule("accounts")
	rules["default_cogs_account"] = refRecordRule("accounts")
	if resource != "" {
		rules["id"] = refPublicRule(resource)
		rules["public_id"] = refPublicRule(resource)
		rules["record_id"] = refRecordRule(resource)
	}
	return rules
}

func auditPayloadRule(resource string) *jsonRule {
	return &jsonRule{fields: auditFieldRules(resource), open: true}
}

// mergedAccountRule remaps the id inside an account-merge audit object while
// leaving its denormalized name and code as historical text.
func mergedAccountRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"id":   refPublicRule("accounts"),
		"name": literalRule(),
		"code": literalRule(),
	})
}

func dynamicRef(obj map[string]any) *jsonRule {
	target := referenceTable(obj, "source_type", "source_kind", "document_type", "document_kind", "promoted_type", "type")
	if target == "" {
		return literalRule()
	}
	return refPublicRule(target)
}

func journalSnapshot() *jsonRule {
	return &jsonRule{fields: map[string]*jsonRule{
		"entry": &jsonRule{fields: map[string]*jsonRule{
			"id":                refPublicRule("journal_entries"),
			"record_id":         refRecordRule("journal_entries"),
			"reversed_by_entry": refRecordRule("journal_entries"),
			"reverses_entry":    refRecordRule("journal_entries"),
			"posted_by_user":    refRecordRule("users"),
			"voided_by_user":    refRecordRule("users"),
			"entry_no":          literalRule(),
			"memo":              literalRule(),
		}, open: true},
		"lines": arrayOf(journalLineRule()),
	}, open: true}
}

func journalLineRule() *jsonRule {
	return &jsonRule{fields: map[string]*jsonRule{
		"id":                 refPublicRule("journal_lines"),
		"record_id":          refRecordRule("journal_lines"),
		"account_id":         refPublicRule("accounts"),
		"account_record_id":  refRecordRule("accounts"),
		"contact_record_id":  refRecordRule("contacts"),
		"tax_code_record_id": refRecordRule("tax_codes"),
		"memo":               literalRule(),
	}, open: true}
}

func settingsRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"invoice_settings": openObjectRule(map[string]*jsonRule{
			"default_sales_account_id": refPublicRule("accounts"),
		}),
	})
}

func inboxRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"suggested_account_id": refPublicRule("accounts"),
		"taxes": arrayOf(openObjectRule(map[string]*jsonRule{
			"tax_code_id": refPublicRule("tax_codes"),
		})),
	})
}

func taxAdjustmentRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"account_id": refPublicRule("accounts"),
	})
}

func taxLineRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"id":               refPublicRule("journal_lines"),
		"journal_entry_id": refPublicRule("journal_entries"),
		"journal_line_id":  refPublicRule("journal_lines"),
		"source_id":        &jsonRule{resolve: func(obj map[string]any) *jsonRule { return dynamicRef(obj) }},
	})
}

func payrollAmountRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"expense_account_id":   refPublicRule("accounts"),
		"liability_account_id": refPublicRule("accounts"),
	})
}

func documentTemplateRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"contact_id": refPublicRule("contacts"),
		"lines":      arrayOf(documentLineRule()),
	})
}

func documentLineRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"account_id":            refPublicRule("accounts"),
		"item_id":               refPublicRule("items"),
		"tax_code_id":           refPublicRule("tax_codes"),
		"secondary_tax_code_id": refPublicRule("tax_codes"),
		"class_id":              refPublicRule("classifications"),
		"location_id":           refPublicRule("locations"),
		"fund_id":               refPublicRule("funds"),
	})
}

func journalTemplateRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"lines": arrayOf(openObjectRule(map[string]*jsonRule{
			"account_id":  refPublicRule("accounts"),
			"contact_id":  refPublicRule("contacts"),
			"tax_code_id": refPublicRule("tax_codes"),
			"class_id":    refPublicRule("classifications"),
			"location_id": refPublicRule("locations"),
			"fund_id":     refPublicRule("funds"),
		})),
	})
}

func reportSettingsRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"account":   listOrValue("accounts"),
		"accounts":  listOrValue("accounts"),
		"contact":   listOrValue("contacts"),
		"rep":       listOrValue("contacts"),
		"agency":    listOrValue("tax_agencies"),
		"item":      listOrValue("items"),
		"items":     listOrValue("items"),
		"class":     listOrValue("classifications"),
		"classes":   listOrValue("classifications"),
		"location":  listOrValue("locations"),
		"locations": listOrValue("locations"),
		"fund":      listOrValue("funds"),
		"funds":     listOrValue("funds"),
		"budget":    listOrValue("budgets"),
		"budgetId":  listOrValue("budgets"),
		"budgets":   listOrValue("budgets"),
	})
}

func reportPackageRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"items": arrayOf(openObjectRule(map[string]*jsonRule{"query": reportQueryRule()})),
	})
}

func reportQueryRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"account":   listOrValue("accounts"),
		"accounts":  listOrValue("accounts"),
		"contact":   listOrValue("contacts"),
		"rep":       listOrValue("contacts"),
		"agency":    listOrValue("tax_agencies"),
		"item":      listOrValue("items"),
		"items":     listOrValue("items"),
		"class":     listOrValue("classifications"),
		"classes":   listOrValue("classifications"),
		"location":  listOrValue("locations"),
		"locations": listOrValue("locations"),
		"fund":      listOrValue("funds"),
		"funds":     listOrValue("funds"),
		"budget":    listOrValue("budgets"),
		"budgetId":  listOrValue("budgets"),
		"budgets":   listOrValue("budgets"),
	})
}

func billAllocationRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{"bill_id": refPublicRule("bills")})
}

func payrollRecurringRule() *jsonRule {
	return openObjectRule(map[string]*jsonRule{
		"expense_account_id":   refPublicRule("accounts"),
		"liability_account_id": refPublicRule("accounts"),
	})
}

func (m *remapper) walk(value any, rule *jsonRule) (any, error) {
	if rule == nil {
		return value, nil
	}
	switch typed := value.(type) {
	case map[string]any:
		if rule.fields == nil {
			return value, nil
		}
		for key, child := range typed {
			childRule, ok := rule.fields[key]
			if !ok {
				if rule.open {
					continue
				}
				return nil, fmt.Errorf("unclassified JSON reference key %q", key)
			}
			if childRule != nil && childRule.resolve != nil {
				childRule = childRule.resolve(typed)
			}
			mapped, err := m.walk(child, childRule)
			if err != nil {
				return nil, err
			}
			typed[key] = mapped
		}
		return typed, nil
	case []any:
		if rule.item == nil {
			return value, nil
		}
		for i, child := range typed {
			mapped, err := m.walk(child, rule.item)
			if err != nil {
				return nil, err
			}
			typed[i] = mapped
		}
		return typed, nil
	default:
		return m.reference(value, rule.kind, rule.table, true)
	}
}

func referenceTable(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if table := resourceTables[asString(object[key])]; table != "" {
			return table
		}
	}
	return ""
}

func stripJSONKey(value any, key string) any {
	switch typed := value.(type) {
	case map[string]any:
		for name, child := range typed {
			if name == key {
				delete(typed, name)
				continue
			}
			typed[name] = stripJSONKey(child, key)
		}
	case []any:
		for i, child := range typed {
			typed[i] = stripJSONKey(child, key)
		}
	}
	return value
}
