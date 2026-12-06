package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// TestSaveFormStyleSingleDefaultAndValidation mirrors
// tests/Feature/Sales/FormStylesTest.php "makes the first active style the
// default automatically", "clears the previous default when a new default is
// set", and "keeps non-default new styles non-default once a default exists".
func TestSaveFormStyleSingleDefaultAndValidation(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	lists := env.createStaff("form-styles.lists@example.test")
	env.acceptLegal(lists)
	env.addMembership(env.company, lists, auth.RoleCustom, []auth.Section{auth.SectionLists})
	listsActor := env.principal(lists, env.company)
	svc := ledger.NewService(env.app, env.access)

	first, err := svc.SaveFormStyle(ctx, listsActor, env.company.Id, ledger.FormStyleInput{Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.IsDefault || first.Layout != "classic" || !first.ShowLogo || !first.IsActive {
		t.Fatalf("first style = %+v", first)
	}
	second, err := svc.SaveFormStyle(ctx, listsActor, env.company.Id, ledger.FormStyleInput{Name: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if second.IsDefault {
		t.Fatalf("second style became default: %+v", second)
	}
	reloaded, err := svc.ListFormStyles(ctx, listsActor, env.company.Id)
	if err != nil || len(reloaded) != 2 {
		t.Fatalf("styles = %+v, %v", reloaded, err)
	}
	madeDefault, err := svc.SaveFormStyle(ctx, listsActor, env.company.Id, ledger.FormStyleInput{
		ID: second.ID, Name: "Second", IsDefault: formBoolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !madeDefault.IsDefault {
		t.Fatalf("default not set: %+v", madeDefault)
	}
	styles, err := svc.ListFormStyles(ctx, listsActor, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	defaults := 0
	for _, style := range styles {
		if style.IsDefault {
			defaults++
			if style.ID != second.ID {
				t.Fatalf("wrong default survived: %+v", style)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("default count = %d", defaults)
	}

	for _, input := range []ledger.FormStyleInput{
		{Name: "Bad accent", AccentColor: formStringPtr("blue")},
		{Name: "Bad layout", Layout: "ornate"},
		{Name: ""},
	} {
		var fields *ledger.V1FieldErrors
		if _, err := svc.SaveFormStyle(ctx, listsActor, env.company.Id, input); !errors.As(err, &fields) {
			t.Fatalf("input %+v error = %v, want field errors", input, err)
		}
	}
	// A customers-only member cannot reach the settings list.
	customers := env.createStaff("form-styles.customers@example.test")
	env.acceptLegal(customers)
	env.addMembership(env.company, customers, auth.RoleCustom, []auth.Section{auth.SectionCustomers})
	customersActor := env.principal(customers, env.company)
	if _, err := svc.ListFormStyles(ctx, customersActor, env.company.Id); err == nil {
		t.Fatal("customers-only member listed form styles")
	}
	if _, err := svc.SaveFormStyle(ctx, customersActor, env.company.Id,
		ledger.FormStyleInput{Name: "No section"}); err == nil {
		t.Fatal("customers-only member saved a form style")
	}

	foreignStaff := env.createStaff("form-styles.foreign@example.test")
	env.acceptLegal(foreignStaff)
	env.addMembership(env.other, foreignStaff, auth.RoleOwner, nil)
	if _, err := svc.SaveFormStyle(ctx, env.principal(foreignStaff, env.other), env.other.Id,
		ledger.FormStyleInput{ID: first.ID, Name: "Stolen"}); err == nil {
		t.Fatal("cross-tenant style update succeeded")
	}
}

// TestSaveInvoiceTemplateReplacesLinesAndKeepsZeroQuantity mirrors
// tests/Feature/Sales/InvoiceTemplateTest.php and InvoiceTemplateQuantityTest.
func TestSaveInvoiceTemplateReplacesLinesAndKeepsZeroQuantity(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	account := env.insertAccount(t, env.company, 9874000, "4000", "Services", "income", "income", "credit", false)
	svc := ledger.NewService(env.app, env.access)

	template, err := svc.SaveInvoiceTemplate(ctx, env.salesActor, env.company.Id, ledger.InvoiceTemplateInput{
		Name: "Zero-qty package",
		Lines: []ledger.InvoiceTemplateLineInput{{
			AccountID: account.GetInt64("public_id"), Description: "Placeholder", Quantity: "0", UnitPriceCents: 10000,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(template.Lines) != 1 || template.Lines[0].Quantity != "0.0000" || template.Lines[0].LineOrder != 0 {
		t.Fatalf("template = %+v", template)
	}
	updated, err := svc.SaveInvoiceTemplate(ctx, env.salesActor, env.company.Id, ledger.InvoiceTemplateInput{
		ID: template.ID, Name: "Renamed", IsActive: formBoolPtr(false),
		Lines: []ledger.InvoiceTemplateLineInput{{
			AccountID: account.GetInt64("public_id"), Description: "Only line", Quantity: "3", UnitPriceCents: 5000,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != template.ID || updated.Name != "Renamed" || updated.IsActive || len(updated.Lines) != 1 ||
		updated.Lines[0].Description != "Only line" {
		t.Fatalf("updated template = %+v", updated)
	}
	if err := svc.DeleteInvoiceTemplate(ctx, env.salesActor, env.company.Id, template.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadInvoiceTemplate(ctx, env.salesActor, env.company.Id, template.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("soft-deleted template read = %v", err)
	}
	// Cross-tenant account reference is a field error, not a stored line.
	var fields *ledger.V1FieldErrors
	otherAccount := env.insertAccount(t, env.other, 9874001, "4000", "Foreign", "income", "income", "credit", false)
	if _, err := svc.SaveInvoiceTemplate(ctx, env.salesActor, env.company.Id, ledger.InvoiceTemplateInput{
		Name: "Foreign account",
		Lines: []ledger.InvoiceTemplateLineInput{{
			AccountID: otherAccount.GetInt64("public_id"), Quantity: "1", UnitPriceCents: 1,
		}},
	}); !errors.As(err, &fields) {
		t.Fatalf("cross-tenant account error = %v", err)
	}
}

func formBoolPtr(value bool) *bool       { return &value }
func formStringPtr(value string) *string { return &value }
