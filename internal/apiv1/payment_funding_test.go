package apiv1

import (
	"context"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestThirdCurrencyFundingThroughV1Payments(t *testing.T) {
	a := newAPITest(t)
	policy := access.New()
	actor, err := policy.ResolvePrincipal(a.app, a.owner)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(a.app, policy)
	for code, rate := range map[string]string{"USD": "1.4", "EUR": "1.5"} {
		if _, err := service.EnableCompanyCurrency(context.Background(), actor, a.company.Id, code); err != nil {
			t.Fatal(err)
		}
		if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
			CompanyID: a.company.Id, BaseCode: code, QuoteCode: "CAD", Rate: rate, RateDate: "2026-05-01",
			Source: ledger.ExchangeRateSourceManual,
		}); err != nil {
			t.Fatal(err)
		}
	}
	a.bankRecAccount(a.company.Id, 2810, "1010", "Euro Bank", "asset", "bank", "debit", "EUR")
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 2811, "company": a.company.Id, "display_name": "USD trading partner",
		"is_customer": true, "is_vendor": true, "is_active": true, "currency_code": "USD",
	})

	receipts := a.issue(a.path, a.token, `["receipts:write"]`)
	payments := a.issue(a.path, a.token, `["bill-payments:write"]`)
	receipt := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"contact_id":2811,"receipt_date":"2026-05-01","deposit_to_account_id":2810,"currency_code":"USD","amount_cents":10000,"funding_amount_cents":9500}`,
		http.StatusCreated))
	if receipt.FundingCurrencyCode != "EUR" || receipt.FundingFXRate != "1.5" || receipt.FundingAmountCents != 9500 ||
		receipt.CurrencyCode != "USD" || receipt.HomeAmountCents != 14250 || receipt.UnappliedCents != 10000 {
		t.Fatalf("foreign receipt = %+v", receipt)
	}
	payment := readData[billPaymentResource](t, a.request(http.MethodPost, "/api/v1/bill-payments", payments.Plaintext, "",
		`{"contact_id":2811,"payment_date":"2026-05-01","paid_from_account_id":2810,"currency_code":"USD","amount_cents":10000,"funding_amount_cents":9500}`,
		http.StatusCreated))
	if payment.FundingCurrencyCode != "EUR" || payment.FundingFXRate != "1.5" || payment.FundingAmountCents != 9500 ||
		payment.CurrencyCode != "USD" || payment.HomeAmountCents != 14250 {
		t.Fatalf("foreign bill payment = %+v", payment)
	}
}
