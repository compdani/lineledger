package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

// TestAssetMachineWritesRespectStaffLease covers the v1 AssetController
// update/delete parity: a live staff lease refuses both methods with 423 and
// Retry-After, an unrelated tenant still gets 404, create is not guarded, and
// the lease version only moves for a write that commits.
func TestAssetMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	writer := a.issue(a.path, a.token, `["assets:write"]`)
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["assets:write"]`)
	assetAcct, _, _ := a.setupAssetAccounts()

	createBody := fmt.Sprintf(`{"name":"Delivery van","asset_account_id":%d,"acquired_date":"2026-01-15","cost_cents":4500000}`,
		assetAcct.GetInt64("public_id"))
	created := readData[assetResource](t, a.request(http.MethodPost, assetsURL, writer.Plaintext, "", createBody, http.StatusCreated))
	row := a.assetByPublicID(created.ID)
	path := fmt.Sprintf("%s/%d", assetsURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceAssets, row.Id, "asset")
	version := leaseVersion(t, a, row.Id)
	const message = "This asset is being edited by someone else in LineLedger. Try again shortly."
	renamed := fmt.Sprintf(`{"name":"Cargo van","asset_account_id":%d,"acquired_date":"2026-01-20","cost_cents":5000000}`,
		assetAcct.GetInt64("public_id"))

	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)

	// A held lease refuses before body validation, matching the Laravel
	// middleware that runs ahead of controller validation.
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"name":""}`, message, token)
	if got := leaseVersion(t, a, row.Id); got != version {
		t.Fatalf("refused asset write moved version %q -> %q", version, got)
	}
	current := readData[assetResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK))
	if current.Name != "Delivery van" || current.CostCents != 4500000 {
		t.Fatalf("refused asset changed: %+v", current)
	}

	beforeMissing := editLockCount(t, a)
	a.request(http.MethodPatch, assetsURL+"/999999", writer.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodDelete, assetsURL+"/not-a-number", writer.Plaintext, "", "", http.StatusNotFound)
	if editLockCount(t, a) != beforeMissing {
		t.Fatal("missing asset lookup created or removed a lease")
	}

	extra := readData[assetResource](t, a.request(http.MethodPost, assetsURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Second van","asset_account_id":%d,"acquired_date":"2026-01-16","cost_cents":100}`,
			assetAcct.GetInt64("public_id")), http.StatusCreated))
	if extra.ID == created.ID {
		t.Fatal("asset create was guarded by the fixed-asset lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, token), 204)
	released := leaseVersion(t, a, row.Id)
	a.request(http.MethodPatch, path, writer.Plaintext, "", `{"name":""}`, http.StatusUnprocessableEntity)
	if got := leaseVersion(t, a, row.Id); got != released {
		t.Fatalf("rolled-back asset validation moved version %q -> %q", released, got)
	}
	updated := readData[assetResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, http.StatusOK))
	if updated.Name != "Cargo van" || updated.CostCents != 5000000 {
		t.Fatalf("asset update after release = %+v", updated)
	}
	if got := leaseVersion(t, a, row.Id); got == released {
		t.Fatal("successful asset update left the conflict version unchanged")
	}
	deletedVersion := leaseVersion(t, a, row.Id)
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusNotFound)
	if got := leaseVersion(t, a, row.Id); got == deletedVersion {
		t.Fatal("successful asset delete left the conflict version unchanged")
	}
}

// TestAssetLeaseUsesAccountingSection verifies the staff acquire route uses
// the same accounting section as the web assets.* routes, and that the asset
// registry entries match Laravel's Asset edit-lock row.
func TestAssetLeaseUsesAccountingSection(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["assets:write"]`)
	assetAcct, _, _ := a.setupAssetAccounts()
	created := readData[assetResource](t, a.request(http.MethodPost, assetsURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Section test","asset_account_id":%d,"acquired_date":"2026-01-15","cost_cents":1}`,
			assetAcct.GetInt64("public_id")), http.StatusCreated))
	row := a.assetByPublicID(created.ID)

	if scope, ok := editlock.RequiredWriteScope(editlock.ResourceAssets); !ok || scope != "assets:write" {
		t.Fatalf("asset scope = %q ok=%v", scope, ok)
	}
	if noun := editlock.Noun(editlock.ResourceAssets); noun != "asset" {
		t.Fatalf("asset noun = %q", noun)
	}
	if section, ok := editlock.RequiredStaffSection(editlock.ResourceAssets); !ok || section != auth.SectionAccounting {
		t.Fatalf("asset staff section = %q ok=%v", section, ok)
	}
	if !editlock.Supports(editlock.ResourceAssets) {
		t.Fatal("assets are missing from Supports")
	}

	setSections := func(userID string, sections ...auth.Section) {
		t.Helper()
		membership, err := a.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers,
			"company = {:company} && user = {:user}",
			dbx.Params{"company": a.company.Id, "user": userID})
		if err != nil {
			t.Fatal(err)
		}
		values := make([]string, 0, len(sections))
		for _, section := range sections {
			values = append(values, string(section))
		}
		membership.Set("sections", values)
		if err := a.app.Save(membership); err != nil {
			t.Fatal(err)
		}
	}

	listsUser, listsToken := a.createMember(a.company.Id, "lists-only", auth.RoleCustom, access.New())
	setSections(listsUser.Id, auth.SectionLists)
	a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", listsToken, "",
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceAssets, row.Id), http.StatusForbidden)

	accountingUser, accountingToken := a.createMember(a.company.Id, "asset-accounting", auth.RoleCustom, access.New())
	setSections(accountingUser.Id, auth.SectionAccounting)
	res := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", accountingToken, "",
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceAssets, row.Id), http.StatusOK)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
		Noun     string `json:"noun"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &lease); err != nil {
		t.Fatal(err)
	}
	if !lease.Acquired || lease.Token == "" || lease.Noun != "asset" {
		t.Fatalf("accounting asset lease = %s", res.Body.String())
	}
}

// TestAssetEditLockMigrationKeepsEarlierLeases proves migration 0033 appends
// assets after the banking/item values, keeps every earlier lease row, and
// reverses only the asset value and its lease rows.
