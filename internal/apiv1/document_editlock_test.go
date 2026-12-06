package apiv1

import (
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestDepositMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	writer := a.issue(a.path, a.token, `["deposits:write"]`)
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["deposits:write"]`)
	a.bankRecAccount(a.company.Id, 201, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 204, "4000", "Sales", "income", "income", "credit", "")

	draftBody := `{"post":false,"bank_account_id":201,"deposit_date":"2026-05-21","memo":"Hold","lines":[{"account_id":204,"description":"Owner","amount_cents":9900}]}`
	created := readData[depositResource](t, a.request(http.MethodPost, depositsURL, writer.Plaintext, "", draftBody, http.StatusCreated))
	row := bankingRecord(t, a, ledger.CollectionDeposits, created.ID)
	path := depositsURL + "/" + itoa(created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceDeposits, row.Id, "deposit")
	version := leaseVersion(t, a, row.Id)
	const message = "This deposit is being edited by someone else in LineLedger. Try again shortly."
	renamed := `{"bank_account_id":201,"deposit_date":"2026-05-21","memo":"Changed","lines":[{"account_id":204,"amount_cents":8800}]}`

	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodPost, path+"/post", writer.Plaintext, "", message, token)
	a.request(http.MethodPost, path+"/post", foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"deposit_date":"nope"}`, message, token)
	if got := leaseVersion(t, a, row.Id); got != version {
		t.Fatalf("refused deposit write moved version %q -> %q", version, got)
	}
	current := readData[depositResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK))
	if current.Memo == nil || *current.Memo != "Hold" || current.Status != "draft" || current.AmountCents != 9900 {
		t.Fatalf("refused deposit changed: %+v", current)
	}

	beforeMissing := editLockCount(t, a)
	a.request(http.MethodPatch, depositsURL+"/999999", writer.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodPost, depositsURL+"/999999/post", writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, depositsURL+"/not-a-number", writer.Plaintext, "", "", http.StatusNotFound)
	if editLockCount(t, a) != beforeMissing {
		t.Fatal("missing deposit lookup created or removed a lease")
	}

	extra := readData[depositResource](t, a.request(http.MethodPost, depositsURL, writer.Plaintext, "", draftBody, http.StatusCreated))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the deposit lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, token), 204)
	released := leaseVersion(t, a, row.Id)
	a.request(http.MethodPatch, path, writer.Plaintext, "", `{"deposit_date":"nope"}`, http.StatusUnprocessableEntity)
	if got := leaseVersion(t, a, row.Id); got != released {
		t.Fatalf("rolled-back deposit validation moved version %q -> %q", released, got)
	}
	updated := readData[depositResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, http.StatusOK))
	if updated.Memo == nil || *updated.Memo != "Changed" || updated.AmountCents != 8800 {
		t.Fatalf("deposit update after release = %+v", updated)
	}
	if got := leaseVersion(t, a, row.Id); got == released {
		t.Fatal("successful deposit update left the conflict version unchanged")
	}
	posted := readData[depositResource](t, a.request(http.MethodPost, path+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" {
		t.Fatalf("deposit post after release = %+v", posted)
	}
}

func TestChequeMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	writer := a.issue(a.path, a.token, `["cheques:write"]`)
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["cheques:write"]`)
	a.bankRecAccount(a.company.Id, 201, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 401, "company": a.company.Id, "display_name": "Utility",
		"is_vendor": true, "is_active": true,
	})

	draftBody := `{"post":false,"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-05-20","payee_name":"Utility","lines":[{"account_id":210,"description":"Utilities","amount_cents":7500}]}`
	created := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, writer.Plaintext, "", draftBody, http.StatusCreated))
	row := bankingRecord(t, a, ledger.CollectionCheques, created.ID)
	path := chequesURL + "/" + itoa(created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceCheques, row.Id, "cheque")
	version := leaseVersion(t, a, row.Id)
	const message = "This cheque is being edited by someone else in LineLedger. Try again shortly."
	renamed := `{"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-05-20","payee_name":"Changed","lines":[{"account_id":210,"amount_cents":6400}]}`

	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodPost, path+"/post", writer.Plaintext, "", message, token)
	a.request(http.MethodPost, path+"/post", foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"cheque_date":"nope"}`, message, token)
	if got := leaseVersion(t, a, row.Id); got != version {
		t.Fatalf("refused cheque write moved version %q -> %q", version, got)
	}
	current := readData[chequeResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK))
	if current.PayeeName != "Utility" || current.Status != "draft" || current.AmountCents != 7500 {
		t.Fatalf("refused cheque changed: %+v", current)
	}

	beforeMissing := editLockCount(t, a)
	a.request(http.MethodPatch, chequesURL+"/999999", writer.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodPost, chequesURL+"/999999/post", writer.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, chequesURL+"/not-a-number", writer.Plaintext, "", "", http.StatusNotFound)
	if editLockCount(t, a) != beforeMissing {
		t.Fatal("missing cheque lookup created or removed a lease")
	}

	extra := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, writer.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"1002","cheque_date":"2026-05-20","payee_name":"Other","lines":[{"account_id":210,"amount_cents":100}]}`,
		http.StatusCreated))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the cheque lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, token), 204)
	released := leaseVersion(t, a, row.Id)
	a.request(http.MethodPatch, path, writer.Plaintext, "", `{"cheque_date":"nope"}`, http.StatusUnprocessableEntity)
	if got := leaseVersion(t, a, row.Id); got != released {
		t.Fatalf("rolled-back cheque validation moved version %q -> %q", released, got)
	}
	updated := readData[chequeResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, http.StatusOK))
	if updated.PayeeName != "Changed" || updated.AmountCents != 6400 {
		t.Fatalf("cheque update after release = %+v", updated)
	}
	posted := readData[chequeResource](t, a.request(http.MethodPost, path+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" {
		t.Fatalf("cheque post after release = %+v", posted)
	}
}

func TestItemMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	writer := a.issue(a.path, a.token, `["items:write"]`)
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["items:write"]`)
	income := f.income.GetInt64("public_id")

	created := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Consulting", "income_account_id": income,
	}), http.StatusCreated))
	row := bankingRecord(t, a, ledger.CollectionItems, created.ID)
	path := fmt.Sprintf("%s/%d", itemsURL, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceItems, row.Id, "item")
	version := leaseVersion(t, a, row.Id)
	const message = "This item is being edited by someone else in LineLedger. Try again shortly."
	renamed := encodeItemBody(t, map[string]any{"name": "Advisory", "income_account_id": income})

	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK)
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		assertMachineLocked(t, a, method, path, writer.Plaintext, renamed, message, token)
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	assertMachineLocked(t, a, http.MethodDelete, path, writer.Plaintext, "", message, token)
	a.request(http.MethodDelete, path, foreign.Plaintext, "", "", http.StatusNotFound)
	assertMachineLocked(t, a, http.MethodPatch, path, writer.Plaintext, `{"name":""}`, message, token)
	if got := leaseVersion(t, a, row.Id); got != version {
		t.Fatalf("refused item write moved version %q -> %q", version, got)
	}
	current := readData[itemResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusOK))
	if current.Name != "Consulting" {
		t.Fatalf("refused item changed: %+v", current)
	}

	beforeMissing := editLockCount(t, a)
	a.request(http.MethodPatch, itemsURL+"/999999", writer.Plaintext, "", renamed, http.StatusNotFound)
	a.request(http.MethodDelete, itemsURL+"/not-a-number", writer.Plaintext, "", "", http.StatusNotFound)
	if editLockCount(t, a) != beforeMissing {
		t.Fatal("missing item lookup created or removed a lease")
	}

	extra := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "New Item", "income_account_id": income,
	}), http.StatusCreated))
	if extra.ID == created.ID {
		t.Fatal("create was guarded by the item lease")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", fmt.Sprintf(`{"token":%q}`, token), 204)
	released := leaseVersion(t, a, row.Id)
	a.request(http.MethodPatch, path, writer.Plaintext, "", `{"name":""}`, http.StatusUnprocessableEntity)
	if got := leaseVersion(t, a, row.Id); got != released {
		t.Fatalf("rolled-back item validation moved version %q -> %q", released, got)
	}
	updated := readData[itemResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, http.StatusOK))
	if updated.Name != "Advisory" {
		t.Fatalf("item update after release = %+v", updated)
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", http.StatusNotFound)
}

func bankingRecord(t *testing.T, a *apiTest, collection string, publicID int64) *core.Record {
	t.Helper()
	row, err := a.app.FindFirstRecordByFilter(collection, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func leaseVersion(t *testing.T, a *apiTest, recordID string) string {
	t.Helper()
	row, err := a.app.FindFirstRecordByFilter("edit_locks", "record_id = {:id}", dbx.Params{"id": recordID})
	if err != nil {
		t.Fatal(err)
	}
	return row.GetString("version")
}

func editLockCount(t *testing.T, a *apiTest) int {
	t.Helper()
	var count int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM edit_locks").Row(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func equalStringList(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
