package backup

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type column struct {
	name string
	kind string
}

type table struct {
	name    string
	id      string
	columns []column
}

func (t table) scope() string {
	switch t.name {
	case "companies":
		return "id = ?1"
	case "ll_sequences":
		return "scope = 'journal:' || ?1 OR scope = 'stock_adjustments.no:' || ?1 OR substr(scope,1,length('company:' || ?1 || ':')) = 'company:' || ?1 || ':'"
	case "budget_lines":
		return "budget IN (SELECT id FROM budgets WHERE company = ?1)"
	default:
		return "company = ?1"
	}
}

func registry(app core.App) (map[string]table, error) {
	collections, err := app.FindAllCollections()
	if err != nil {
		return nil, err
	}
	collectionNames := make(map[string]string, len(collections))
	for _, c := range collections {
		collectionNames[c.Id] = c.Name
	}
	tables := make(map[string]table, len(tableFields))
	for _, c := range collections {
		spec, included := tableFields[c.Name]
		reason, excluded := excludedTables[c.Name]
		if !included {
			if c.IsView() || excluded && reason != "" {
				continue
			}
			for _, f := range c.Fields {
				if rel, ok := f.(*core.RelationField); ok {
					if parent := collectionNames[rel.CollectionId]; parent == "companies" || tableFields[parent] != "" {
						return nil, fmt.Errorf("unclassified company data: %s.%s", c.Name, f.GetName())
					}
				}
			}
			continue
		}
		t := table{name: c.Name, id: c.Id}
		approved := map[string]string{}
		for _, field := range strings.Fields(spec) {
			name, kind, _ := strings.Cut(field, ":")
			approved[name] = kind
			t.columns = append(t.columns, column{name, kind})
		}
		for _, f := range c.Fields {
			if excludedFields[c.Name][f.GetName()] != "" {
				continue
			}
			kind := f.Type()
			if rel, ok := f.(*core.RelationField); ok {
				parent := collectionNames[rel.CollectionId]
				kind = fmt.Sprintf("r/%s/%d", parent, rel.MaxSelect)
				if rel.MaxSelect != 1 || parent != "users" && tableFields[parent] == "" {
					return nil, fmt.Errorf("unclassified relation target: %s.%s", c.Name, f.GetName())
				}
			}
			if approved[f.GetName()] != kind {
				return nil, fmt.Errorf("unclassified backup field: %s.%s (%s)", c.Name, f.GetName(), kind)
			}
			if kind == "json" && !documentFields[c.Name+"."+f.GetName()] {
				return nil, fmt.Errorf("unclassified JSON references: %s.%s", c.Name, f.GetName())
			}
			if possibleScalarReference(f.GetName()) && kind != "bool" && kind != "json" && !strings.HasPrefix(kind, "r/") && scalarReferences[c.Name+"."+f.GetName()] == "" {
				return nil, fmt.Errorf("unclassified scalar reference: %s.%s", c.Name, f.GetName())
			}
			delete(approved, f.GetName())
		}
		if len(approved) != 0 {
			return nil, fmt.Errorf("backup registry contains missing fields for %s: %v", c.Name, slices.Sorted(maps.Keys(approved)))
		}
		tables[c.Name] = t
	}
	if len(tables) != len(tableFields) {
		return nil, fmt.Errorf("backup registry contains missing collections")
	}
	return tables, nil
}

func quote(name string) string {
	return "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\""
}

func possibleScalarReference(name string) bool {
	if name == "public_id" || name == "id" {
		return false
	}
	return strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "_ids") || strings.HasSuffix(name, "_ref")
}

// Every JSON-bearing field needs an explicit decision. jsonValue remaps the
// typed reference keys; imported statement data and column mappings are
// opaque user/source values, with credential-shaped fields filtered.
var documentFields = map[string]bool{
	"document_folders.viewer_members":                 true,
	"inbox_items.extracted":                           true,
	"companies.settings":                              true,
	"ll_audit_rows.payload":                           true,
	"data_migration_runs.step_results":                true,
	"tax_returns.excluded_journal_lines":              true,
	"tax_returns.return_adjustments":                  true,
	"tax_returns.return_line_snapshot":                true,
	"tax_returns.return_reconciliation":               true,
	"pay_run_items.manual_earnings":                   true,
	"pay_run_items.recurring_earnings":                true,
	"pay_run_items.recurring_deductions":              true,
	"pay_run_items.recurring_contributions":           true,
	"pay_run_items.accrual_takes":                     true,
	"bank_reconciliations.marked_line_ids":            true,
	"bank_import_profiles.mapping":                    true,
	"bank_statement_imports.mapping":                  true,
	"bank_statement_imports.parse_meta":               true,
	"bank_statement_lines.raw":                        true,
	"bank_statement_lines.suggested_bill_allocations": true,
	"recurring_documents.template":                    true,
	"recurring_journal_entries.template":              true,
	"currency_revaluations.rate_snapshot":             true,
	"employee_recurring_items.data":                   true,
	"memorized_reports.settings":                      true,
	"report_packages.settings":                        true,
	"report_sections.settings":                        true,
	"report_email_schedules.recipients":               true,
	"daily_insights.facts":                            true,
}

var scalarReferences = map[string]string{
	"attachments.attachable_id":             "Remap using attachable_type.",
	"ll_audit_rows.api_key_id":              "Preserve as historical attribution; API key credentials are excluded.",
	"ll_audit_rows.actor_id":                "Match staff by email and remove integration actor identifiers.",
	"ll_audit_rows.resource_id":             "Remap using resource_type or detach historical missing records.",
	"journal_entries.source_public_id":      "Remap using source_kind.",
	"journal_entries.source_external_id":    "Remap the asset depreciation key. Keep QuickBooks source hashes.",
	"inbox_items.promoted_document_id":      "Remap using promoted_document_type.",
	"stock_layers.source_id":                "Remap using source_kind.",
	"assets.source_id":                      "Remap the originating bill, cheque, or journal entry public ID.",
	"stock_movements.source_line_id":        "Remap using the source document kind.",
	"stock_movements.source_id":             "Remap using source_kind.",
	"ll_recurring_occurrences.schedule_id":  "Remap using schedule_kind.",
	"bank_statement_lines.external_id":      "Keep the statement provider's own transaction identifier.",
	"employee_payroll_profiles.employee_id": "Keep the employer-assigned payroll reference.",
}
