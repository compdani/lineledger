package postingtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// TestEmployeeReimbursementRoutesLifecycleAndSection checks the
// reimbursements.* staff API against Laravel's Employees-section gate: list,
// options, detail, create, edit/repost, pay, void, delete draft and print are
// all refused to a Vendors-only member and accepted for an Employees member.
func TestEmployeeReimbursementRoutesLifecycleAndSection(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 981001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 981002, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	reimbursementsPayable := env.insertAccount(env.company, 981003, "2300", "Employee Reimbursements Payable", "liability", "current_liability", "credit", "")
	reimbursementsPayable.Set("is_system", true)
	if err := env.app.Save(reimbursementsPayable); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 981004, "6000", "Travel", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 981005, "4000", "Sales", "income", "income", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 981010, "company": env.company.Id, "display_name": "Dana Employee",
		"is_employee": true, "is_active": true, "deleted_at": "",
	})
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 981011, "company": env.company.Id, "display_name": "Vera Vendor",
		"is_vendor": true, "is_active": true, "deleted_at": "",
	})
	env.saveRecord("tax_codes", map[string]any{
		"public_id": 981020, "company": env.company.Id, "code": "STX", "name": "Sales Tax",
		"rate": "0.0500", "applies_to": "both", "is_active": true,
	})
	env.saveRecord("payment_methods", map[string]any{
		"public_id": 981030, "company": env.company.Id, "name": "Cheque", "is_active": true,
	})

	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(r, env.policy, env.service)
	web.RegisterReimbursementRoutes(r, env.policy, env.service)
	env.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	employeesUser, employeesTok := env.createStaffMember(env.company, "Erin Employee", "erin@example.test", auth.RoleCustom, []string{string(auth.SectionEmployees)})
	vendorsUser, vendorsTok := env.createStaffMember(env.company, "Victor Vendor", "victor@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})

	vendorActor, err := env.policy.ResolvePrincipal(env.app, vendorsUser)
	if err != nil {
		t.Fatal(err)
	}

	const base = web.APIPrefix + "/companies/juniper-co/reimbursements"
	owner := env.ownerTok

	doLease := func(method, path, body, token string, lease editlock.Result, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if lease.Token != "" {
			req.Header.Set("X-Edit-Lock-Token", lease.Token)
			req.Header.Set("X-Edit-Lock-Version", lease.Version)
		}
		rec := httptest.NewRecorder()
		env.mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec
	}
	acquire := func(userID string, billID int64) editlock.Result {
		t.Helper()
		record, err := env.app.FindFirstRecordByFilter(ledger.CollectionBills,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": billID})
		if err != nil {
			t.Fatal(err)
		}
		result, err := editlock.New(nil, nil).Acquire(env.app, userID, env.company.Id, editlock.ResourceBills, record.Id, false)
		if err != nil || !result.Acquired {
			t.Fatalf("acquire lease = %+v, err=%v", result, err)
		}
		return result
	}
	release := func(userID string, lease editlock.Result) {
		t.Helper()
		if err := editlock.New(nil, nil).Release(env.app, userID, lease.Token); err != nil {
			t.Fatal(err)
		}
	}
	withLease := func(method, path, body, token, userID string, billID int64, want int) *httptest.ResponseRecorder {
		t.Helper()
		lease := acquire(userID, billID)
		defer release(userID, lease)
		return doLease(method, path, body, token, lease, want)
	}

	// Options are Employees-only and prefill the REIM number and employee list.
	options := env.doJSON(http.MethodGet, base+"/options", "", employeesTok, http.StatusOK)
	if !strings.Contains(options.Body.String(), `"REIM-000001"`) ||
		!strings.Contains(options.Body.String(), `"Dana Employee"`) ||
		!strings.Contains(options.Body.String(), `"Travel"`) ||
		!strings.Contains(options.Body.String(), `"can_pay":false`) {
		t.Fatalf("unexpected options: %s", options.Body)
	}
	ownerOptions := env.doJSON(http.MethodGet, base+"/options", "", owner, http.StatusOK)
	if !strings.Contains(ownerOptions.Body.String(), `"can_pay":true`) {
		t.Fatalf("owner options should allow payment: %s", ownerOptions.Body)
	}
	env.doJSON(http.MethodGet, base+"/options", "", vendorsTok, http.StatusForbidden)

	// List and detail: the vendor member never sees the Employees section.
	env.doJSON(http.MethodGet, base, "", vendorsTok, http.StatusForbidden)
	env.doJSON(http.MethodGet, base, "", employeesTok, http.StatusOK)

	body := `{"contact_id":981010,"bill_type":"employee_reimbursement","bill_no":"REIM-T1","bill_date":"2026-07-01","due_date":"2026-07-31","memo":"Travel","lines":[{"account_id":981004,"description":"Mileage","quantity":"1","unit_price_cents":10000}]}`
	env.doJSON(http.MethodPost, base, body, vendorsTok, http.StatusForbidden)
	created := env.doJSON(http.MethodPost, base, body, employeesTok, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(created.Body.Bytes(), &bill); err != nil {
		t.Fatal(err)
	}
	if bill.BillType != "employee_reimbursement" || bill.BillNo != "REIM-T1" || bill.TotalCents != 10000 {
		t.Fatalf("unexpected reimbursement: %s", created.Body)
	}
	detailPath := base + "/" + strconv.FormatInt(bill.ID, 10)
	env.doJSON(http.MethodGet, detailPath, "", vendorsTok, http.StatusForbidden)
	detail := env.doJSON(http.MethodGet, detailPath, "", employeesTok, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"contact_name":"Dana Employee"`) ||
		!strings.Contains(detail.Body.String(), `"balance_cents":10000`) {
		t.Fatalf("unexpected detail: %s", detail.Body)
	}
	env.doJSON(http.MethodGet, detailPath+"/print", "", employeesTok, http.StatusOK)
	env.doJSON(http.MethodGet, detailPath+"/print", "", vendorsTok, http.StatusForbidden)

	// The ordinary bill routes reach the same collection: Vendors alone must not
	// list, open, create, edit, post or void a reimbursement through them.
	const company = web.APIPrefix + "/companies/juniper-co"
	billPath := company + "/bills/" + strconv.FormatInt(bill.ID, 10)
	if leaked := env.doJSON(http.MethodGet, company+"/bills", "", vendorsTok, http.StatusOK); strings.Contains(leaked.Body.String(), "REIM-T1") ||
		strings.Contains(leaked.Body.String(), "Dana Employee") {
		t.Fatalf("vendor bill list exposes a reimbursement: %s", leaked.Body)
	}
	env.doJSON(http.MethodGet, billPath, "", vendorsTok, http.StatusNotFound)
	env.doJSON(http.MethodPost, company+"/bills", strings.Replace(body, "REIM-T1", "REIM-X", 1), vendorsTok, http.StatusForbidden)
	env.doJSON(http.MethodPut, billPath, body, vendorsTok, http.StatusForbidden)
	// Claiming it is a vendor bill must not get around the stored type.
	env.doJSON(http.MethodPut, billPath, strings.Replace(strings.Replace(body, `"bill_type":"employee_reimbursement"`, `"bill_type":"vendor"`, 1), "981010", "981011", 1), vendorsTok, http.StatusNotFound)
	env.doJSON(http.MethodPost, billPath+"/actions/post", "", vendorsTok, http.StatusNotFound)
	if err := env.service.DeleteDraftBill(context.Background(), vendorActor, env.company.Id, bill.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("vendor delete of a reimbursement draft: %v", err)
	}

	// Posting is lease-guarded.
	withLease(http.MethodPost, detailPath+"/actions/post", "", owner, env.owner.Id, bill.ID, http.StatusOK)
	posted := env.doJSON(http.MethodGet, detailPath, "", employeesTok, http.StatusOK)
	var postedDetail ledger.BillResult
	if err := json.Unmarshal(posted.Body.Bytes(), &postedDetail); err != nil {
		t.Fatal(err)
	}
	if postedDetail.Status != "posted" || postedDetail.JournalEntryID == 0 {
		t.Fatalf("reimbursement did not post: %s", posted.Body)
	}
	originalJournal := postedDetail.JournalEntryID

	// Editing a posted reimbursement reposts the same journal entry.
	editBody := `{"contact_id":981010,"bill_type":"employee_reimbursement","bill_no":"REIM-T1","bill_date":"2026-07-01","due_date":"2026-07-31","memo":"Travel updated","lines":[{"account_id":981004,"description":"Mileage and parking","quantity":"1","unit_price_cents":12500}]}`
	withLease(http.MethodPut, detailPath, editBody, employeesTok, employeesUser.Id, bill.ID, http.StatusOK)
	afterEdit := env.doJSON(http.MethodGet, detailPath, "", employeesTok, http.StatusOK)
	if err := json.Unmarshal(afterEdit.Body.Bytes(), &postedDetail); err != nil {
		t.Fatal(err)
	}
	if postedDetail.TotalCents != 12500 || postedDetail.Status != "posted" ||
		postedDetail.JournalEntryID != originalJournal {
		t.Fatalf("repost changed identity or status: %s", afterEdit.Body)
	}

	// While another staff member holds the lease, a staff edit and post are 423.
	held := acquire(env.owner.Id, bill.ID)
	doLease(http.MethodPut, detailPath, editBody, employeesTok, editlock.Result{}, http.StatusLocked)
	doLease(http.MethodPost, detailPath+"/actions/post", "", employeesTok, editlock.Result{}, http.StatusLocked)
	release(env.owner.Id, held)

	// Pay 4,000 of 12,500: partial, then the rest: paid. Laravel keeps every
	// bill-payments page under Vendors, so a member who can enter a reimbursement
	// cannot pay it from this screen without Vendors as well.
	payBody := `{"payment_date":"2026-07-05","paid_from_account_id":981001,"amount_cents":4000,"payment_method_id":981030,"reference":"CHEQUE-1"}`
	env.doJSON(http.MethodPost, detailPath+"/payments", payBody, vendorsTok, http.StatusForbidden)
	withLease(http.MethodPost, detailPath+"/payments", payBody, employeesTok, employeesUser.Id, bill.ID, http.StatusForbidden)
	paid := withLease(http.MethodPost, detailPath+"/payments", payBody, owner, env.owner.Id, bill.ID, http.StatusOK)
	var payment ledger.BillPaymentResult
	if err := json.Unmarshal(paid.Body.Bytes(), &payment); err != nil {
		t.Fatal(err)
	}
	if payment.AmountCents != 4000 || payment.PaymentType != "employee_reimbursement" || payment.PaymentMethodID != 981030 {
		t.Fatalf("unexpected payment: %s", paid.Body)
	}
	partial := env.doJSON(http.MethodGet, detailPath, "", employeesTok, http.StatusOK)
	if err := json.Unmarshal(partial.Body.Bytes(), &postedDetail); err != nil {
		t.Fatal(err)
	}
	if postedDetail.Status != "partial" || postedDetail.AmountPaidCents != 4000 {
		t.Fatalf("expected partial reimbursement: %s", partial.Body)
	}
	withLease(http.MethodPost, detailPath+"/payments", `{"payment_date":"2026-07-06","paid_from_account_id":981001,"amount_cents":8500}`, owner, env.owner.Id, bill.ID, http.StatusOK)
	paidUp := env.doJSON(http.MethodGet, detailPath, "", employeesTok, http.StatusOK)
	if err := json.Unmarshal(paidUp.Body.Bytes(), &postedDetail); err != nil {
		t.Fatal(err)
	}
	if postedDetail.Status != "paid" || postedDetail.AmountPaidCents != 12500 {
		t.Fatalf("expected paid reimbursement: %s", paidUp.Body)
	}

	// The payment's own page is under Vendors, like every bill payment.
	paymentPath := web.APIPrefix + "/companies/juniper-co/bill-payments/" + strconv.FormatInt(payment.ID, 10) + "/print"
	env.doJSON(http.MethodGet, paymentPath, "", vendorsTok, http.StatusOK)
	env.doJSON(http.MethodGet, paymentPath, "", employeesTok, http.StatusForbidden)

	// Filtering and searching the list.
	list := env.doJSON(http.MethodGet, base+"?status=paid&q=Dana", "", employeesTok, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"REIM-T1"`) {
		t.Fatalf("filtered list omitted the reimbursement: %s", list.Body)
	}
	empty := env.doJSON(http.MethodGet, base+"?status=draft", "", employeesTok, http.StatusOK)
	if strings.Contains(empty.Body.String(), `"REIM-T1"`) {
		t.Fatalf("draft filter returned a paid reimbursement: %s", empty.Body)
	}

	// A vendor bill cannot be reached through the reimbursement editor even by
	// an owner with every section.
	vendorBill := env.doJSON(http.MethodPost, web.APIPrefix+"/companies/juniper-co/bills",
		`{"contact_id":981011,"bill_no":"BILL-VENDOR-1","bill_date":"2026-07-01","due_date":"2026-07-31","lines":[{"account_id":981004,"description":"Supplies","quantity":"1","unit_price_cents":2000}]}`,
		owner, http.StatusCreated)
	var vendorBillResult ledger.BillResult
	if err := json.Unmarshal(vendorBill.Body.Bytes(), &vendorBillResult); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPut, base+"/"+strconv.FormatInt(vendorBillResult.ID, 10),
		`{"contact_id":981010,"bill_no":"REIM-HIJACK","bill_date":"2026-07-01","due_date":"2026-07-31","lines":[{"account_id":981004,"description":"Mileage","quantity":"1","unit_price_cents":1000}]}`,
		owner, http.StatusNotFound)

	// A second draft exercises delete; a third posted one exercises void.
	draft := env.doJSON(http.MethodPost, base,
		`{"contact_id":981010,"bill_type":"employee_reimbursement","bill_no":"REIM-DEL","bill_date":"2026-07-10","due_date":"2026-07-20","lines":[{"account_id":981004,"description":"Parking","quantity":"1","unit_price_cents":2500}]}`,
		employeesTok, http.StatusCreated)
	var draftBill ledger.BillResult
	if err := json.Unmarshal(draft.Body.Bytes(), &draftBill); err != nil {
		t.Fatal(err)
	}
	draftPath := base + "/" + strconv.FormatInt(draftBill.ID, 10)
	if draftBill.ID == 0 {
		t.Fatalf("draft id is zero: %s", draft.Body)
	}
	env.doJSON(http.MethodGet, draftPath, "", employeesTok, http.StatusOK)
	env.doJSON(http.MethodDelete, draftPath, "", vendorsTok, http.StatusForbidden)
	withLease(http.MethodDelete, draftPath, "", employeesTok, employeesUser.Id, draftBill.ID, http.StatusNoContent)
	env.doJSON(http.MethodGet, draftPath, "", employeesTok, http.StatusNotFound)

	voided := env.doJSON(http.MethodPost, base,
		`{"contact_id":981010,"bill_type":"employee_reimbursement","bill_no":"REIM-VOID","bill_date":"2026-07-11","due_date":"2026-07-21","lines":[{"account_id":981004,"description":"Supplies","quantity":"1","unit_price_cents":3000}]}`,
		employeesTok, http.StatusCreated)
	var voidBill ledger.BillResult
	if err := json.Unmarshal(voided.Body.Bytes(), &voidBill); err != nil {
		t.Fatal(err)
	}
	voidPath := base + "/" + strconv.FormatInt(voidBill.ID, 10)
	withLease(http.MethodPost, voidPath+"/actions/post", "", employeesTok, employeesUser.Id, voidBill.ID, http.StatusOK)
	withLease(http.MethodPost, voidPath+"/actions/void", "", employeesTok, employeesUser.Id, voidBill.ID, http.StatusOK)
	voidDetail := env.doJSON(http.MethodGet, voidPath, "", employeesTok, http.StatusOK)
	if !strings.Contains(voidDetail.Body.String(), `"status":"voided"`) {
		t.Fatalf("reimbursement did not void: %s", voidDetail.Body)
	}

	// The reimbursement never appears on the vendor bill print path.
	env.doJSON(http.MethodGet, web.APIPrefix+"/companies/juniper-co/bills/"+strconv.FormatInt(bill.ID, 10)+"/print", "", owner, http.StatusNotFound)

	integrity, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit = %+v, err=%v", auditReport, err)
	}
}
