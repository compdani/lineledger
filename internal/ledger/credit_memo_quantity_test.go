package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestCreditMemoNegativeQuantitiesAndNonPositiveTotal(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	ar := env.insertAccount(t, env.company, 9801100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	tax := env.insertAccount(t, env.company, 9802200, "2200", "GST Payable", "liability", "tax_payable", "credit", true)
	premium := env.insertAccount(t, env.company, 9804000, "4000", "Premium", "income", "income", "credit", false)
	standard := env.insertAccount(t, env.company, 9804100, "4100", "Standard", "income", "income", "credit", false)
	fee := env.insertAccount(t, env.company, 9804900, "4900", "Card fees", "income", "income", "credit", false)
	_ = tax

	cust, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Acme", IsCustomer: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}

	// A zero quantity is allowed on a staff line when the memo still credits the customer.
	draft, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoDate: "2026-05-20",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Description: "Placeholder", Quantity: "0", UnitPriceCents: 10000},
			{AccountID: accountPublicID(premium), Description: "Keep", Quantity: "1", UnitPriceCents: 5000},
		},
	})
	if err != nil || draft.TotalCents != 5000 || draft.Lines[0].Quantity != "0.0000" || draft.Lines[1].LineSubtotalCents != 5000 {
		t.Fatalf("staff zero quantity = %+v, err=%v", draft, err)
	}

	before := creditMemoCount(t, env)
	for _, input := range []ledger.CreditMemoInput{
		{ContactID: cust.ID, CreditMemoDate: "2026-05-20", Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Quantity: "1", UnitPriceCents: 10000},
			{AccountID: accountPublicID(premium), Quantity: "-1.5", UnitPriceCents: 10000},
		}},
		{ContactID: cust.ID, CreditMemoDate: "2026-05-20", Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Quantity: "2", UnitPriceCents: 1000},
			{AccountID: accountPublicID(premium), Quantity: "-2", UnitPriceCents: 1000},
		}},
		{ContactID: cust.ID, CreditMemoDate: "2026-05-20", Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Quantity: "-1", UnitPriceCents: 1000},
		}},
		// Subtotal is 5.00, but the tax on the negative line pulls the total below zero.
		{ContactID: cust.ID, CreditMemoDate: "2026-05-20", Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Quantity: "1", UnitPriceCents: 10000},
			{AccountID: accountPublicID(standard), Quantity: "-1", UnitPriceCents: 9500, LineTaxCents: -1140},
		}},
	} {
		if _, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, input); !errors.Is(err, ledger.ErrCreditMemoTotal) {
			t.Fatalf("save %+v err = %v, want ErrCreditMemoTotal", input.Lines, err)
		}
	}
	if creditMemoCount(t, env) != before {
		t.Fatalf("rejected credit memos were saved: %d -> %d", before, creditMemoCount(t, env))
	}
	if _, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoDate: "2026-05-20",
		Lines: []ledger.DocumentLineInput{{AccountID: accountPublicID(premium), Quantity: "-1000001", UnitPriceCents: 1}},
	}); err == nil || errors.Is(err, ledger.ErrCreditMemoTotal) {
		t.Fatalf("quantity below -1000000 err = %v", err)
	}

	saved, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoDate: "2026-05-20",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Description: "Premium service", Quantity: "1", UnitPriceCents: 99500},
			{AccountID: accountPublicID(standard), Description: "Standard service", Quantity: "-1", UnitPriceCents: 19500},
			{AccountID: accountPublicID(tax), Description: "GST", Quantity: "1", UnitPriceCents: 4000},
			{AccountID: accountPublicID(fee), Description: "Card processing fee", Quantity: "1", UnitPriceCents: 2016},
		},
	})
	if err != nil || saved.TotalCents != 86016 || saved.SubtotalCents != 86016 {
		t.Fatalf("save negative quantity = %+v, err=%v", saved, err)
	}
	var standardLine ledger.DocumentLineResult
	for _, line := range saved.Lines {
		if line.Description == "Standard service" {
			standardLine = line
		}
	}
	if standardLine.Quantity != "-1.0000" || standardLine.LineSubtotalCents != -19500 {
		t.Fatalf("standard line = %+v", standardLine)
	}

	posted, err := svc.PostCreditMemo(ctx, env.actor, env.company.Id, saved.ID)
	if err != nil || posted.Status != "posted" {
		t.Fatalf("post = %+v, err=%v", posted, err)
	}
	entry := journalByPublicID(t, env, posted.JournalEntryID)
	lines := journalLines(t, env, entry.Id)
	assertJournalLeg(t, lines, premium.Id, 99500, 0)
	assertJournalLeg(t, lines, standard.Id, 0, 19500)
	assertJournalLeg(t, lines, tax.Id, 4000, 0)
	assertJournalLeg(t, lines, fee.Id, 2016, 0)
	assertJournalLeg(t, lines, ar.Id, 0, 86016)
	if debit, credit := journalTotals(lines); debit != credit {
		t.Fatalf("unbalanced credit memo journal %d/%d", debit, credit)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(standard)).GetInt("balance_cents"); got != 19500 {
		t.Fatalf("standard service balance = %d, want 19500", got)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(ar)).GetInt("balance_cents"); got != -86016 {
		t.Fatalf("AR balance = %d, want -86016", got)
	}

	if _, err := svc.VoidCreditMemo(ctx, env.actor, env.company.Id, saved.ID); err != nil {
		t.Fatal(err)
	}
	voided := journalByPublicID(t, env, posted.JournalEntryID)
	reversalID := voided.GetString("reversed_by_entry")
	if reversalID == "" {
		t.Fatal("void did not link a reversing entry")
	}
	reversed := journalLines(t, env, reversalID)
	assertJournalLeg(t, reversed, standard.Id, 19500, 0)
	if debit, credit := journalTotals(reversed); debit != credit {
		t.Fatalf("unbalanced reversal %d/%d", debit, credit)
	}
	for _, id := range []int64{accountPublicID(premium), accountPublicID(standard), accountPublicID(tax), accountPublicID(fee), accountPublicID(ar)} {
		if got := env.accountByPublicID(t, env.company.Id, id).GetInt("balance_cents"); got != 0 {
			t.Fatalf("account %d balance = %d after void, want 0", id, got)
		}
	}

	// Tax on a negative-quantity line credits tax payable.
	taxed, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoNo: "CM-TAX", CreditMemoDate: "2026-05-21",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(premium), Quantity: "1", UnitPriceCents: 10000},
			{AccountID: accountPublicID(standard), Quantity: "-1", UnitPriceCents: 4000, LineTaxCents: -200},
		},
	})
	if err != nil || taxed.TotalCents != 5800 || taxed.TaxCents != -200 {
		t.Fatalf("taxed memo = %+v, err=%v", taxed, err)
	}
	taxed, err = svc.PostCreditMemo(ctx, env.actor, env.company.Id, taxed.ID)
	if err != nil {
		t.Fatal(err)
	}
	taxLines := journalLines(t, env, journalByPublicID(t, env, taxed.JournalEntryID).Id)
	assertJournalLeg(t, taxLines, tax.Id, 0, 200)
	assertJournalLeg(t, taxLines, standard.Id, 0, 4000)
	assertJournalLeg(t, taxLines, ar.Id, 0, 5800)
	if debit, credit := journalTotals(taxLines); debit != credit {
		t.Fatalf("unbalanced taxed memo %d/%d", debit, credit)
	}
}

func accountPublicID(rec *core.Record) int64 {
	return int64(rec.GetInt("public_id"))
}

func creditMemoCount(t *testing.T, env *accountEnv) int {
	t.Helper()
	recs, err := env.app.FindRecordsByFilter(ledger.CollectionCreditMemos, "company = {:company}", "", 0, 0, dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

func journalByPublicID(t *testing.T, env *accountEnv, publicID int64) *core.Record {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": env.company.Id, "id": publicID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func journalLines(t *testing.T, env *accountEnv, entryID string) []*core.Record {
	t.Helper()
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "line_order", 0, 0, dbx.Params{"entry": entryID})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func assertJournalLeg(t *testing.T, lines []*core.Record, accountID string, debit, credit int64) {
	t.Helper()
	for _, line := range lines {
		if line.GetString("account") != accountID {
			continue
		}
		if line.GetInt("debit_cents") != int(debit) || line.GetInt("credit_cents") != int(credit) {
			t.Fatalf("account %s leg debit=%d credit=%d, want %d/%d", accountID, line.GetInt("debit_cents"), line.GetInt("credit_cents"), debit, credit)
		}
		return
	}
	t.Fatalf("no journal line for account %s", accountID)
}

func journalTotals(lines []*core.Record) (debit, credit int64) {
	for _, line := range lines {
		debit += int64(line.GetInt("debit_cents"))
		credit += int64(line.GetInt("credit_cents"))
	}
	return debit, credit
}
