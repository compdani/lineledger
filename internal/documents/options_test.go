package documents

import (
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/access"
	_ "github.com/compdani/lineledger/migrations"
)

func TestInboxCategoryMatchingUsesNormalizedDescriptionThenMerchantKey(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	company := saveDocumentTestRecord(t, app, "companies", map[string]any{
		"name": "Inbox Match Co", "slug": "inbox-match", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveDocumentTestRecord(t, app, "companies", map[string]any{
		"name": "Other Inbox Co", "slug": "other-inbox", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	coffee := saveDocumentTestRecord(t, app, "accounts", map[string]any{
		"public_id": int64(1), "company": company.Id, "code": "6100", "name": "Coffee",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	travel := saveDocumentTestRecord(t, app, "accounts", map[string]any{
		"public_id": int64(2), "company": company.Id, "code": "6200", "name": "Travel",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	foreign := saveDocumentTestRecord(t, app, "accounts", map[string]any{
		"public_id": int64(3), "company": other.Id, "code": "6100", "name": "Other Coffee",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	importRec := saveDocumentTestRecord(t, app, "bank_statement_imports", map[string]any{
		"public_id": int64(1), "company": company.Id, "account": coffee.Id,
		"source_format": "csv", "status": "committed",
	})
	nextLineID := int64(0)
	addLine := func(companyRec, account, suggested *core.Record, description, date, fingerprint string) {
		t.Helper()
		nextLineID++
		saveDocumentTestRecord(t, app, "bank_statement_lines", map[string]any{
			"public_id": nextLineID,
			"company":   companyRec.Id, "bank_statement_import": importRec.Id, "account": account.Id,
			"txn_date": date, "amount_cents": int64(-450), "description": description,
			"fingerprint": fingerprint, "match_status": "created", "suggested_account": suggested.Id,
		})
	}
	addLine(company, coffee, coffee, "STARBUCKS STORE #1234", "2026-01-01", "1111111111111111111111111111111111111111")
	addLine(company, coffee, travel, "STARBUCKS STORE #5678", "2026-01-02", "2222222222222222222222222222222222222222")
	// The older exact description must beat the newer line with the same
	// merchant key but a different wording.
	addLine(company, coffee, coffee, "ACME-123", "2026-01-05", "5555555555555555555555555555555555555555")
	addLine(company, coffee, travel, "ACME 456", "2026-02-05", "6666666666666666666666666666666666666666")
	addLine(other, foreign, foreign, "STARBUCKS STORE #9999", "2026-01-03", "3333333333333333333333333333333333333333")
	addLine(other, foreign, foreign, "FOREIGN MERCHANT ONLY", "2026-01-04", "4444444444444444444444444444444444444444")

	service := New(app, access.New(), nil, Config{})
	// Exact normalized description wins over the merchant-key match.
	if got := service.accountFromDescription(company.Id, "  starbucks   store #1234 "); got == nil || *got != coffee.GetInt64("public_id") {
		t.Fatalf("normalized description match = %v, want coffee %d", got, coffee.GetInt64("public_id"))
	}
	// The exact normalized description wins even when a newer line shares the
	// merchant key but a different wording.
	if got := service.accountFromDescription(company.Id, "ACME-123"); got == nil || *got != coffee.GetInt64("public_id") {
		t.Fatalf("exact normalized match = %v, want coffee %d", got, coffee.GetInt64("public_id"))
	}
	// A different store number still matches by merchant key.
	if got := service.accountFromDescription(company.Id, "Starbucks Store 9999"); got == nil {
		t.Fatal("merchant-key match returned nothing")
	}
	// The other company's line cannot leak its account into this tenant.
	if got := service.accountFromDescription(company.Id, "FOREIGN MERCHANT ONLY"); got != nil {
		t.Fatalf("cross-company line suggested account %d", *got)
	}
	if got := service.accountFromDescription(company.Id, "UNRELATED MERCHANT"); got != nil {
		t.Fatalf("unrelated description suggested %d", *got)
	}
}

func saveDocumentTestRecord(t *testing.T, app core.App, collection string, fields map[string]any) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Load(fields)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save %s: %v", collection, err)
	}
	return rec
}
