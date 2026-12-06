package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestManualJournalContactValidationDraftDeletionAndReversalNumber(t *testing.T) {
	f := newBillFXTestFixture(t, false)
	ctx := context.Background()
	actor, company, svc := f.env.actor, f.company.Id, f.svc
	customer := f.createContact("Customer", false, false, "")
	customer.Set("is_customer", true)
	f.env.save(customer, "customer")
	command := ledger.Command{
		Action: ledger.ActionCreateDraft, EntryNo: strings.Repeat("ä", 40), Date: "2026-05-12",
		Lines: []ledger.LineInput{{AccountID: 7109, DebitCents: 100}, {AccountID: 7106, CreditCents: 100}},
	}
	if _, err := svc.Execute(ctx, actor, company, command); !errors.Is(err, ledger.ErrInvalidCommand) {
		t.Fatalf("no customer: %v", err)
	}
	command.Lines[0].ContactID = f.vendorCAD.GetInt64("public_id")
	if _, err := svc.Execute(ctx, actor, company, command); !errors.Is(err, ledger.ErrInvalidCommand) {
		t.Fatalf("vendor on AR line: %v", err)
	}
	command.Lines[0].ContactID = customer.GetInt64("public_id")
	draft, err := svc.Execute(ctx, actor, company, command)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftJournal(ctx, actor, company, draft.EntryID, draft.Revision+1); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("deletion with stale revision: %v", err)
	}
	if err := svc.DeleteDraftJournal(ctx, actor, company, draft.EntryID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	draft, err = svc.Execute(ctx, actor, company, command)
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.Execute(ctx, actor, company, ledger.Command{Action: ledger.ActionPost, EntryID: draft.EntryID, Revision: draft.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftJournal(ctx, actor, company, posted.EntryID, posted.Revision); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("delete posted entry: %v", err)
	}
	voided, err := svc.Execute(ctx, actor, company, ledger.Command{Action: ledger.ActionVoid, EntryID: posted.EntryID, Revision: posted.Revision, Date: "2026-05-13"})
	if err != nil {
		t.Fatal(err)
	}
	reversal, err := f.env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": voided.ReversalID})
	if err != nil {
		t.Fatal(err)
	}
	number := reversal.GetString("entry_no")
	if !strings.HasPrefix(number, "REV-ää") || utf8.RuneCountInString(number) != 40 {
		t.Fatalf("reversal number = %q", number)
	}
	line, err := f.env.app.FindFirstRecordByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry} && contact = {:contact}",
		dbx.Params{"entry": reversal.Id, "contact": customer.Id})
	if err != nil || line.GetInt64("credit_cents") != 100 {
		t.Fatalf("reversal contact line = %v, err=%v", line, err)
	}
	f.assertIntegrityAndAudit()
}
