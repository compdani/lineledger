package ledger_test

import (
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// The AI preview refuses a principal scoped to another company by itself.
func TestMCPDocumentCurrencyIsCompanyScoped(t *testing.T) {
	env := newAccountEnv(t)
	tenant, err := env.access.AuthorizeInTx(env.app, env.actor, env.company.Id, access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorStaff}})
	if err != nil {
		t.Fatal(err)
	}
	mixed := &access.AuthorizedTenant{Principal: tenant.Principal, Company: env.other, Membership: tenant.Membership}
	if _, _, _, err := ledger.MCPDocumentCurrency(env.app, mixed, 1, "2026-01-01", true); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("other company's document currency = %v", err)
	}
}
