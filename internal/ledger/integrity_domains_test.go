package ledger_test

import (
	"context"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func execDomainSQL(t *testing.T, env *journalEnv, query string, params dbx.Params) {
	t.Helper()
	if _, err := env.app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		t.Fatalf("exec: %v", err)
	}
}

func TestIntegrityFindsControlAccountTaxAndOverRefundedReceipts(t *testing.T) {
	env := newJournalEnv(t)
	company := env.company.Id
	const receivable = "artax00000000001"
	execDomainSQL(t, env, `INSERT INTO accounts (id, public_id, company, code, name, type, subtype, normal_balance,
		is_active, balance_cents, created, updated)
		VALUES ({:id}, 40, {:company}, '1100', 'Accounts Receivable', 'asset', 'accounts_receivable', 'debit', 1, 0,
		       '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"id": receivable, "company": company})

	// A live cheque carrying tax on an AR control line is reported; a void cheque and a
	// tax line on an ordinary expense account are not.
	execDomainSQL(t, env, `INSERT INTO cheques (id, public_id, company, bank_account, cheque_no, cheque_date,
		amount_cents, status, journal_entry, deleted_at, created, updated)
		VALUES ('chtax0000000001', 41, {:company}, '', 'CHQ-TAX', '2026-01-01', 5000, 'posted', 'je-tax', '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})
	execDomainSQL(t, env, `INSERT INTO cheque_lines (id, public_id, company, cheque, account, amount_cents, tax_cents,
		secondary_tax_cents, line_order, created, updated)
		VALUES ('chlinetax0000001', 42, {:company}, 'chtax0000000001', {:ar}, 5000, 250, 0, 0, '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company, "ar": receivable})
	execDomainSQL(t, env, `INSERT INTO cheques (id, public_id, company, bank_account, cheque_no, cheque_date,
		amount_cents, status, journal_entry, deleted_at, created, updated)
		VALUES ('chvoid000000001', 43, {:company}, '', 'CHQ-VOID', '2026-01-01', 5000, 'voided', '', '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})
	execDomainSQL(t, env, `INSERT INTO cheque_lines (id, public_id, company, cheque, account, amount_cents, tax_cents,
		secondary_tax_cents, line_order, created, updated)
		VALUES ('chlinevoid000001', 44, {:company}, 'chvoid000000001', {:ar}, 5000, 250, 0, 0, '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company, "ar": receivable})

	// applied 8,000 + refunded 3,000 > the receipt's 10,000 amount.
	execDomainSQL(t, env, `INSERT INTO customer_receipts (id, public_id, company, contact, receipt_no, receipt_date,
		deposit_to_account, amount_cents, status, deleted_at, created, updated)
		VALUES ('recbase000000001', 51, {:company}, '', 'REC-OVER', '2026-01-05', '', 10000, 'posted', '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z'),
		       ('recrefund0000001', 52, {:company}, '', 'REF-OVER', '2026-01-06', '', -3000, 'posted', '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})
	execDomainSQL(t, env, `UPDATE customer_receipts SET refunded_receipt = 'recbase000000001' WHERE id = 'recrefund0000001'`, dbx.Params{})
	execDomainSQL(t, env, `INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
		VALUES ('appover000000001', 53, {:company}, 'recbase000000001', '', 8000, '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})

	report, err := ledger.CheckIntegrity(context.Background(), env.app, company)
	if err != nil {
		t.Fatal(err)
	}
	got := map[ledger.IssueCode]int{}
	for _, issue := range report.Issues {
		got[issue.Code]++
	}
	if got[ledger.IssueControlAccountTax] != 1 {
		t.Fatalf("control-account tax findings = %d, want only the live cheque; issues=%+v",
			got[ledger.IssueControlAccountTax], report.Issues)
	}
	if got[ledger.IssueReceiptOverRefunded] != 1 {
		t.Fatalf("over-refunded receipt findings = %d, want 1; issues=%+v", got[ledger.IssueReceiptOverRefunded], report.Issues)
	}
}

func TestIntegrityFindsPaymentCacheDrift(t *testing.T) {
	env := newJournalEnv(t)
	company := env.company.Id
	execDomainSQL(t, env, `INSERT INTO invoices (id, public_id, company, contact, invoice_no, invoice_date, due_date, status,
		subtotal_cents, tax_cents, total_cents, amount_paid_cents, reconciled_cents, deleted_at, created, updated)
		VALUES ('invdrift0000001', 1, {:company}, '', 'INV-DRIFT', '2026-01-01', '2026-02-01', 'partial', 10000, 0, 10000, 9000, 0, '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})
	execDomainSQL(t, env, `INSERT INTO customer_receipts (id, public_id, company, contact, receipt_no, receipt_date, deposit_to_account,
		amount_cents, status, deleted_at, created, updated)
		VALUES ('recdrift0000001', 2, {:company}, '', 'REC-DRIFT', '2026-01-10', '', 10000, 'posted', '', '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})
	execDomainSQL(t, env, `INSERT INTO receipt_applications (id, public_id, company, customer_receipt, invoice, amount_cents, created, updated)
		VALUES ('appdrift0000001', 3, {:company}, 'recdrift0000001', 'invdrift0000001', 10000, '2026-01-01 00:00:00.000Z', '2026-01-01 00:00:00.000Z')`,
		dbx.Params{"company": company})

	report, err := ledger.CheckIntegrity(context.Background(), env.app, company)
	if err != nil {
		t.Fatal(err)
	}
	want := map[ledger.IssueCode]bool{
		ledger.IssuePaymentCacheMismatch: false,
	}
	for _, issue := range report.Issues {
		if _, ok := want[issue.Code]; ok {
			want[issue.Code] = true
			if strings.Contains(issue.Message, "invoice") && issue.ExpectedCents != nil && *issue.ExpectedCents != 10_000 {
				t.Fatalf("invoice expected = %d, want 10000", *issue.ExpectedCents)
			}
		}
	}
	for code, found := range want {
		if !found {
			t.Fatalf("missing %s; issues = %+v", code, report.Issues)
		}
	}
}
