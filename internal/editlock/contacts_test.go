package editlock_test

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

func (e *env) createContact(companyID string, publicID int, name string, customer, vendor, employee bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(editlock.ResourceContacts)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("display_name", name)
	rec.Set("is_customer", customer)
	rec.Set("is_vendor", vendor)
	rec.Set("is_employee", employee)
	rec.Set("is_active", true)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("contact %s: %v", name, err)
	}
	return rec
}

func (e *env) customMember(name, email string, sections []auth.Section) (*core.Record, string, *core.Record) {
	e.t.Helper()
	user := e.createStaff(name, email)
	member := e.member(e.company.Id, user.Id, auth.RoleCustom)
	stored := make([]string, len(sections))
	for i, section := range sections {
		stored[i] = string(section)
	}
	member.Set("sections", stored)
	if err := e.app.Save(member); err != nil {
		e.t.Fatal(err)
	}
	return user, e.token(user), member
}

func TestContactLockNounAndRoleSections(t *testing.T) {
	if _, ok := editlock.RequiredWriteScope(editlock.ResourceContacts); ok {
		t.Fatal("contacts are not one write ability")
	}
	if _, ok := editlock.RequiredStaffSection(editlock.ResourceContacts); ok {
		t.Fatal("contacts are not one staff section")
	}
	sections, ok := editlock.RequiredStaffSections(editlock.ResourceContacts)
	if !ok || len(sections) != 5 || sections[0] != auth.SectionCustomers ||
		sections[1] != auth.SectionVendors || sections[2] != auth.SectionEmployees ||
		sections[3] != auth.SectionLists || sections[4] != auth.SectionSettings {
		t.Fatalf("contact sections = %v ok=%v", sections, ok)
	}
	if editlock.Noun(editlock.ResourceContacts) != "contact" {
		t.Fatalf("contact resource noun = %q", editlock.Noun(editlock.ResourceContacts))
	}

	e := newEnv(t)
	shared := e.createContact(e.company.Id, 91001, "All Roles", true, true, true)
	customerVendor := e.createContact(e.company.Id, 91002, "Buyer Supplier", true, true, false)
	vendor := e.createContact(e.company.Id, 91003, "Supplier", false, true, false)
	if editlock.ContactNoun(shared) != "employee" || editlock.ContactNoun(customerVendor) != "customer" ||
		editlock.ContactNoun(vendor) != "vendor" {
		t.Fatalf("noun precedence employee=%q customer=%q vendor=%q",
			editlock.ContactNoun(shared), editlock.ContactNoun(customerVendor), editlock.ContactNoun(vendor))
	}

	sales, salesTok, _ := e.customMember("Casey Customer", "casey-contact@example.com", []auth.Section{auth.SectionCustomers})
	_, vendorTok, _ := e.customMember("Vera Vendor", "vera-contact@example.com", []auth.Section{auth.SectionVendors})
	_, employeeTok, _ := e.customMember("Eli Employee", "eli-contact@example.com", []auth.Section{auth.SectionEmployees})

	lease, err := e.mgr.Acquire(e.app, sales.Id, e.company.Id, editlock.ResourceContacts, shared.Id, false)
	if err != nil || !lease.Acquired || lease.Noun != "employee" {
		t.Fatalf("customer staff shared lease = %+v err=%v", lease, err)
	}
	acquired := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, shared.Id))
	body := e.jsonBody(acquired)
	if acquired.status != http.StatusOK || body["noun"] != "employee" || body["acquired"] != true {
		t.Fatalf("shared acquire = %d %s", acquired.status, acquired.body)
	}

	blocked := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", vendorTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, shared.Id))
	blockedBody := e.jsonBody(blocked)
	if blocked.status != http.StatusOK || blockedBody["acquired"] != false || blockedBody["noun"] != "employee" {
		t.Fatalf("vendor staff saw a separate lock: %d %s", blocked.status, blocked.body)
	}
	if message, _ := blockedBody["message"].(string); message != "Casey Customer is editing this employee. Try again when they're done." {
		t.Fatalf("cross-role block message = %q", message)
	}
	employeeBlocked := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", employeeTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, shared.Id))
	if employeeBlocked.status != http.StatusOK || e.jsonBody(employeeBlocked)["acquired"] != false ||
		e.jsonBody(employeeBlocked)["noun"] != "employee" {
		t.Fatalf("employee staff saw a separate lock: %d %s", employeeBlocked.status, employeeBlocked.body)
	}

	vendorLease := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", vendorTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, vendor.Id))
	if vendorLease.status != http.StatusOK || e.jsonBody(vendorLease)["noun"] != "vendor" || e.jsonBody(vendorLease)["acquired"] != true {
		t.Fatalf("vendor lease = %d %s", vendorLease.status, vendorLease.body)
	}
	customerVendorLease := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customerVendor.Id))
	if customerVendorLease.status != http.StatusOK || e.jsonBody(customerVendorLease)["noun"] != "customer" {
		t.Fatalf("customer+vendor noun = %d %s", customerVendorLease.status, customerVendorLease.body)
	}
}

func TestContactLockHidesWrongRoleAndForeignIDs(t *testing.T) {
	e := newEnv(t)
	customer := e.createContact(e.company.Id, 91011, "Buyer", true, false, false)
	vendor := e.createContact(e.company.Id, 91012, "Supplier", false, true, false)
	employee := e.createContact(e.company.Id, 91013, "Payroll", false, false, true)
	foreign := e.createContact(e.other.Id, 91014, "Foreign Buyer", true, false, false)
	deleted := e.createContact(e.company.Id, 91015, "Gone", true, false, false)
	deleted.Set("deleted_at", e.now)
	if err := e.app.Save(deleted); err != nil {
		t.Fatal(err)
	}
	otherName := e.createContact(e.company.Id, 91016, "Other Name", false, false, false)

	_, salesTok, _ := e.customMember("Casey Customer", "casey-hide@example.com", []auth.Section{auth.SectionCustomers})
	_, accountingTok, _ := e.customMember("Ned Numbers", "ned-hide@example.com", []auth.Section{auth.SectionAccounting})

	missing := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":"missing-contact"}`, editlock.ResourceContacts))
	for _, id := range []string{vendor.Id, employee.Id, foreign.Id, deleted.Id, otherName.Id} {
		got := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
			fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, id))
		if got.status != http.StatusNotFound || !bytes.Equal(bytes.TrimSpace(got.body), bytes.TrimSpace(missing.body)) {
			t.Fatalf("contact %s status=%d body=%s, missing=%d %s", id, got.status, got.body, missing.status, missing.body)
		}
	}
	allowed := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	if allowed.status != http.StatusOK || e.jsonBody(allowed)["acquired"] != true || e.jsonBody(allowed)["noun"] != "customer" {
		t.Fatalf("customer lease = %d %s", allowed.status, allowed.body)
	}

	existingDenied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", accountingTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	missingDenied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", accountingTok,
		fmt.Sprintf(`{"resource":%q,"record_id":"missing-contact"}`, editlock.ResourceContacts))
	if existingDenied.status != http.StatusForbidden || missingDenied.status != http.StatusForbidden ||
		!bytes.Equal(bytes.TrimSpace(existingDenied.body), bytes.TrimSpace(missingDenied.body)) {
		t.Fatalf("accounting bodies differ existing=%d %s missing=%d %s",
			existingDenied.status, existingDenied.body, missingDenied.status, missingDenied.body)
	}
}

func TestContactLockRevocationAndRelease(t *testing.T) {
	e := newEnv(t)
	customer := e.createContact(e.company.Id, 91021, "Buyer", true, true, false)
	sales, salesTok, salesMember := e.customMember("Casey Customer", "casey-revoke@example.com", []auth.Section{auth.SectionCustomers})
	vendorUser, vendorTok, _ := e.customMember("Vera Vendor", "vera-revoke@example.com", []auth.Section{auth.SectionVendors})

	lease := e.acquire(sales, editlock.ResourceContacts, customer.Id, false)
	if lease.Noun != "customer" {
		t.Fatalf("noun before role change = %q", lease.Noun)
	}
	customer.Set("is_customer", false)
	if err := e.app.Save(customer); err != nil {
		t.Fatal(err)
	}
	lostRole := e.do(http.MethodPost, editlock.HeartbeatPath, salesTok, `{"token":"`+lease.Token+`","active":true}`)
	if lostRole.status != http.StatusOK || e.jsonBody(lostRole)["status"] != editlock.StatusLost {
		t.Fatalf("role revocation heartbeat = %d %s", lostRole.status, lostRole.body)
	}
	if e.lockRow(customer.Id).GetFloat("expires_at_ms") == 0 {
		t.Fatal("role revocation released the lease")
	}
	refused := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	vendorHeld := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", vendorTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	if refused.status != http.StatusNotFound || vendorHeld.status != http.StatusOK || e.jsonBody(vendorHeld)["acquired"] != false {
		t.Fatalf("after role loss sales=%d %s vendor=%d %s", refused.status, refused.body, vendorHeld.status, vendorHeld.body)
	}

	customer.Set("is_customer", true)
	if err := e.app.Save(customer); err != nil {
		t.Fatal(err)
	}
	heldAgain := e.do(http.MethodPost, editlock.HeartbeatPath, salesTok, `{"token":"`+lease.Token+`","active":true}`)
	if heldAgain.status != http.StatusOK || e.jsonBody(heldAgain)["status"] != editlock.StatusHeld {
		t.Fatalf("restored role heartbeat = %d %s", heldAgain.status, heldAgain.body)
	}

	salesMember.Set("sections", []string{string(auth.SectionAccounting)})
	if err := e.app.Save(salesMember); err != nil {
		t.Fatal(err)
	}
	beforeSection := e.lockRow(customer.Id).GetFloat("expires_at_ms")
	lostSection := e.do(http.MethodPost, editlock.HeartbeatPath, salesTok, `{"token":"`+lease.Token+`","active":true}`)
	if lostSection.status != http.StatusOK || e.jsonBody(lostSection)["status"] != editlock.StatusLost {
		t.Fatalf("section revocation heartbeat = %d %s", lostSection.status, lostSection.body)
	}
	if e.lockRow(customer.Id).GetFloat("expires_at_ms") != beforeSection {
		t.Fatal("section revocation changed the contact lease")
	}
	again := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	if again.status != http.StatusForbidden {
		t.Fatalf("revoked section acquire = %d %s", again.status, again.body)
	}
	released := e.do(http.MethodPost, editlock.ReleasePath, salesTok, `{"token":"`+lease.Token+`"}`)
	if released.status != http.StatusNoContent || e.lockRow(customer.Id).GetFloat("expires_at_ms") != 0 {
		t.Fatalf("release after revocation = %d %s", released.status, released.body)
	}
	taken, err := e.mgr.Acquire(e.app, vendorUser.Id, e.company.Id, editlock.ResourceContacts, customer.Id, false)
	if err != nil || !taken.Acquired || taken.Noun != "customer" {
		t.Fatalf("vendor staff after release = %+v err=%v", taken, err)
	}

	e.saveDisabledSections([]auth.Section{auth.SectionVendors})
	lostVendor := e.do(http.MethodPost, editlock.HeartbeatPath, vendorTok, `{"token":"`+taken.Token+`","active":true}`)
	if lostVendor.status != http.StatusOK || e.jsonBody(lostVendor)["status"] != editlock.StatusLost {
		t.Fatalf("disabled vendor section heartbeat = %d %s", lostVendor.status, lostVendor.body)
	}
	if _, err := e.mgr.Acquire(e.app, vendorUser.Id, e.company.Id, editlock.ResourceContacts, customer.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("disabled vendor acquire = %v, want section forbidden", err)
	}
	vendorRelease := e.do(http.MethodPost, editlock.ReleasePath, vendorTok, `{"token":"`+taken.Token+`"}`)
	if vendorRelease.status != http.StatusNoContent {
		t.Fatalf("vendor release = %d %s", vendorRelease.status, vendorRelease.body)
	}
	salesMember.Set("sections", []string{string(auth.SectionCustomers)})
	if err := e.app.Save(salesMember); err != nil {
		t.Fatal(err)
	}
	restored, err := e.mgr.Acquire(e.app, sales.Id, e.company.Id, editlock.ResourceContacts, customer.Id, false)
	if err != nil || !restored.Acquired || restored.Noun != "customer" {
		t.Fatalf("customer staff while vendors are disabled = %+v err=%v", restored, err)
	}
}

func (e *env) saveDisabledSections(sections []auth.Section) {
	e.t.Helper()
	values := make([]string, len(sections))
	for i, section := range sections {
		values[i] = string(section)
	}
	col, err := e.app.FindCollectionByNameOrId("site_settings")
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("key", access.SiteSettingDisabledSections)
	rec.Set("enabled", true)
	rec.Set("value", values)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatal(err)
	}
}

func TestContactLockMembershipRevocationReleases(t *testing.T) {
	e := newEnv(t)
	customer := e.createContact(e.company.Id, 91031, "Buyer", true, false, false)
	sales, salesTok, salesMember := e.customMember("Casey Customer", "casey-member@example.com", []auth.Section{auth.SectionCustomers})
	lease := e.acquire(sales, editlock.ResourceContacts, customer.Id, false)
	before := e.lockRow(customer.Id).GetFloat("expires_at_ms")

	salesMember.Set("active", false)
	salesMember.Set("revoked_at", time.Now().UTC())
	if err := e.app.Save(salesMember); err != nil {
		t.Fatal(err)
	}
	revoked := e.do(http.MethodPost, editlock.HeartbeatPath, salesTok, `{"token":"`+lease.Token+`","active":true}`)
	if revoked.status != http.StatusOK || e.jsonBody(revoked)["status"] != editlock.StatusLost {
		t.Fatalf("revoked heartbeat = %d %s", revoked.status, revoked.body)
	}
	if e.lockRow(customer.Id).GetFloat("expires_at_ms") != before {
		t.Fatal("revoked heartbeat changed the contact lease")
	}
	refused := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", salesTok,
		fmt.Sprintf(`{"resource":%q,"record_id":%q}`, editlock.ResourceContacts, customer.Id))
	if refused.status != http.StatusNotFound {
		t.Fatalf("revoked acquire = %d %s", refused.status, refused.body)
	}
	released := e.do(http.MethodPost, editlock.ReleasePath, salesTok, `{"token":"`+lease.Token+`"}`)
	if released.status != http.StatusNoContent || e.lockRow(customer.Id).GetFloat("expires_at_ms") != 0 {
		t.Fatalf("revoked release = %d %s expires=%v", released.status, released.body, e.lockRow(customer.Id).GetFloat("expires_at_ms"))
	}
}
