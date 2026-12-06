package editlock_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

// createMasterDataRecord saves the minimal row for each lists master-data
// resource so lease tests can exercise the real tenant/company lookup.
func (e *env) createMasterDataRecord(resource string, publicID int, name string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(resource)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", e.company.Id)
	rec.Set("name", name)
	rec.Set("is_active", true)
	switch resource {
	case editlock.ResourcePaymentTerms:
		rec.Set("days", 30)
	case editlock.ResourceTaxAgencies:
		rec.Set("liability_account", e.account.Id)
	case editlock.ResourceTaxCodes:
		rec.Set("code", fmt.Sprintf("T%d", publicID))
		rec.Set("rate", "13")
		rec.Set("applies_to", "both")
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("%s: %v", resource, err)
	}
	return rec
}

func TestMasterDataLeasesUseListsSection(t *testing.T) {
	e := newEnv(t)
	listsUser := e.createStaff("Lisa Lists", "lisa-lists@example.com")
	accountingUser := e.createStaff("Andy Accounting", "andy-locks@example.com")
	listsMember := e.member(e.company.Id, listsUser.Id, auth.RoleCustom)
	accountingMember := e.member(e.company.Id, accountingUser.Id, auth.RoleCustom)
	listsMember.Set("sections", []string{string(auth.SectionLists)})
	accountingMember.Set("sections", []string{string(auth.SectionAccounting)})
	if err := e.app.Save(listsMember); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Save(accountingMember); err != nil {
		t.Fatal(err)
	}
	listsToken := e.token(listsUser)
	accountingToken := e.token(accountingUser)

	records := []struct {
		resource string
		noun     string
		record   *core.Record
	}{
		{editlock.ResourcePaymentTerms, "payment term", e.createMasterDataRecord(editlock.ResourcePaymentTerms, 21, "Net 30")},
		{editlock.ResourcePaymentMethods, "payment method", e.createMasterDataRecord(editlock.ResourcePaymentMethods, 22, "Cheque")},
		{editlock.ResourceTaxAgencies, "tax agency", e.createMasterDataRecord(editlock.ResourceTaxAgencies, 23, "Canada Revenue Agency")},
		{editlock.ResourceTaxCodes, "tax code", e.createMasterDataRecord(editlock.ResourceTaxCodes, 24, "HST")},
	}
	for _, item := range records {
		if _, err := e.mgr.Acquire(e.app, accountingUser.Id, e.company.Id, item.resource, item.record.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("accounting-only %s acquire = %v, want section forbidden", item.resource, err)
		}
		lease, err := e.mgr.Acquire(e.app, listsUser.Id, e.company.Id, item.resource, item.record.Id, false)
		if err != nil || !lease.Acquired || lease.Token == "" {
			t.Fatalf("lists %s lease = %+v err=%v", item.resource, lease, err)
		}

		acquired := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", listsToken,
			fmt.Sprintf(`{"resource":%q,"record_id":%q}`, item.resource, item.record.Id))
		if acquired.status != http.StatusOK {
			t.Fatalf("lists %s HTTP acquire = %d %s", item.resource, acquired.status, acquired.body)
		}
		body := e.jsonBody(acquired)
		if body["acquired"] != true || body["noun"] != item.noun || body["token"] == "" {
			t.Fatalf("lists %s acquire payload = %#v", item.resource, body)
		}
		denied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", accountingToken,
			fmt.Sprintf(`{"resource":%q,"record_id":%q}`, item.resource, item.record.Id))
		if denied.status != http.StatusForbidden {
			t.Fatalf("accounting-only %s HTTP acquire = %d %s", item.resource, denied.status, denied.body)
		}
	}
}
