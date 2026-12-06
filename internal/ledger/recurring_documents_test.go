package ledger

import (
	"reflect"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// TestRecurringAuthOptionsKeepMachineScopes proves the recurring fix only
// widens interactive staff access. API keys, integrations and workers keep the
// ordinary invoice/bill machine scope, so the API key and AI-app rules are
// unchanged.
func TestRecurringAuthOptionsKeepMachineScopes(t *testing.T) {
	for _, kind := range []access.ActorKind{access.ActorAPIKey, access.ActorIntegration, access.ActorWorker} {
		actor := &access.Principal{Kind: kind}
		invoice := recurringAuthOptions(actor, salesARAuthOptions)
		if !reflect.DeepEqual(invoice, salesARAuthOptions) {
			t.Fatalf("%s invoice options = %+v, want %+v", kind, invoice, salesARAuthOptions)
		}
		bill := recurringAuthOptions(actor, purchasingAPAuthOptions)
		if !reflect.DeepEqual(bill, purchasingAPAuthOptions) {
			t.Fatalf("%s bill options = %+v, want %+v", kind, bill, purchasingAPAuthOptions)
		}
	}
	staff := recurringAuthOptions(&access.Principal{Kind: access.ActorStaff}, salesARAuthOptions)
	if !reflect.DeepEqual(staff.AnySection, []auth.Section{auth.SectionCustomers, auth.SectionVendors}) {
		t.Fatalf("staff recurring options = %+v", staff)
	}
}
