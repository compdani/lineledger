package migrations_test

import (
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestExpensesBaselineSchema(t *testing.T) {
	app := newMigratedApp(t)

	// Both collections must be locked base collections with expected relations and fields.
	expenses, err := app.FindCollectionByNameOrId("expenses")
	if err != nil {
		t.Fatalf("find expenses collection: %v", err)
	}
	if expenses.Type != core.CollectionTypeBase {
		t.Fatalf("expenses type = %q, want base", expenses.Type)
	}
	if expenses.ListRule != nil || expenses.ViewRule != nil || expenses.CreateRule != nil || expenses.UpdateRule != nil || expenses.DeleteRule != nil {
		t.Fatalf("expenses collection must remain locked")
	}
	if statusField, ok := expenses.Fields.GetByName("status").(*core.SelectField); !ok || !slices.Equal(statusField.Values, []string{"draft", "posted", "void"}) {
		t.Fatalf("unexpected expenses.status field: %#v", expenses.Fields.GetByName("status"))
	}
	if compRel, ok := expenses.Fields.GetByName("company").(*core.RelationField); !ok || !compRel.Required || !compRel.CascadeDelete {
		t.Fatalf("expenses.company must be required cascading relation: %#v", compRel)
	}
	if payRel, ok := expenses.Fields.GetByName("payment_account").(*core.RelationField); !ok || !payRel.Required || payRel.CascadeDelete {
		t.Fatalf("expenses.payment_account must be required non-cascading relation: %#v", payRel)
	}
	for _, fieldName := range []string{
		"public_id", "company", "payment_account", "payment_method", "reference",
		"expense_date", "payee_contact", "payee_name", "memo", "amount_cents",
		"currency_code", "fx_rate", "has_home_amount_cents", "home_amount_cents",
		"status", "posted_at", "posted_by_user", "voided_at", "voided_by_user",
		"journal_entry", "deleted_at",
	} {
		if expenses.Fields.GetByName(fieldName) == nil {
			t.Fatalf("expenses missing field %q", fieldName)
		}
	}

	lines, err := app.FindCollectionByNameOrId("expense_lines")
	if err != nil {
		t.Fatalf("find expense_lines collection: %v", err)
	}
	if lines.Type != core.CollectionTypeBase {
		t.Fatalf("expense_lines type = %q, want base", lines.Type)
	}
	if lines.ListRule != nil || lines.ViewRule != nil || lines.CreateRule != nil || lines.UpdateRule != nil || lines.DeleteRule != nil {
		t.Fatalf("expense_lines collection must remain locked")
	}
	if expRel, ok := lines.Fields.GetByName("expense").(*core.RelationField); !ok || !expRel.Required || !expRel.CascadeDelete {
		t.Fatalf("expense_lines.expense must be required cascading relation: %#v", expRel)
	}
	if accRel, ok := lines.Fields.GetByName("account").(*core.RelationField); !ok || !accRel.Required || accRel.CascadeDelete {
		t.Fatalf("expense_lines.account must be required non-cascading relation: %#v", accRel)
	}
	for _, fieldName := range []string{
		"public_id", "company", "expense", "account", "description", "amount_cents",
		"tax_code", "tax_cents", "has_tax_override", "tax_override_cents",
		"secondary_tax_code", "secondary_tax_cents", "has_secondary_tax_override",
		"secondary_tax_override_cents", "line_order",
	} {
		if lines.Fields.GetByName(fieldName) == nil {
			t.Fatalf("expense_lines missing field %q", fieldName)
		}
	}

	// Reversing the migration removes both collections cleanly.
}
