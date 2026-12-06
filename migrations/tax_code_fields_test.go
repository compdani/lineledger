package migrations_test

import (
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestTaxCodeBaselineSchema(t *testing.T) {
	app := newMigratedApp(t)
	assertTaxCodeSchema(t, app, false, true, `^-?(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,5})?$`)
}

func assertTaxCodeSchema(t *testing.T, app core.App, agencyRequired bool, hasAppliesTo bool, ratePattern string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("tax_codes")
	if err != nil {
		t.Fatal(err)
	}
	agency, ok := col.Fields.GetByName("tax_agency").(*core.RelationField)
	if !ok || agency == nil || agency.Required != agencyRequired || agency.MaxSelect != 1 {
		t.Fatalf("tax_agency = %#v, required %v", col.Fields.GetByName("tax_agency"), agencyRequired)
	}
	rate, ok := col.Fields.GetByName("rate").(*core.TextField)
	if !ok || rate == nil || rate.Pattern != ratePattern {
		t.Fatalf("rate pattern = %q, want %s", ratePatternOf(col), ratePattern)
	}
	appliesTo := col.Fields.GetByName("applies_to")
	if hasAppliesTo {
		field, ok := appliesTo.(*core.SelectField)
		if !ok || field == nil || !field.Required || field.MaxSelect != 1 ||
			strings.Join(field.Values, ",") != "sale_only,purchase_only,both" {
			t.Fatalf("applies_to = %#v", appliesTo)
		}
		return
	}
	if appliesTo != nil {
		t.Fatalf("applies_to still present: %#v", appliesTo)
	}
}

func ratePatternOf(col *core.Collection) string {
	rate, ok := col.Fields.GetByName("rate").(*core.TextField)
	if !ok || rate == nil {
		return ""
	}
	return rate.Pattern
}
