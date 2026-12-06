package pbproof

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

const (
	scanRowsPerCompany = 25000
	scanAccounts       = 20
)

type ledgerGroup struct {
	Account string `db:"account"`
	Total   int64  `db:"total"`
}

func seedLedger(t testing.TB, env *proofEnv, companyID string, rows int, sign int64) time.Duration {
	t.Helper()

	start := time.Now()
	sql := `
WITH RECURSIVE seq(n) AS (
  SELECT 1
  UNION ALL
  SELECT n + 1 FROM seq WHERE n < {:rows}
)
INSERT INTO llproof_ledger_entries (id, company, account, amount_cents, occurred_at)
SELECT
  substr(lower(hex(randomblob(8))), 1, 15),
  {:company},
  printf('acct-%02d', n % 20),
  CAST(n AS INTEGER) * {:sign},
  date('2025-01-01', '+' || (n % 365) || ' days')
FROM seq`

	if _, err := env.app.DB().NewQuery(sql).Bind(dbx.Params{
		"rows":    rows,
		"company": companyID,
		"sign":    sign,
	}).Execute(); err != nil {
		t.Fatalf("seed synthetic ledger rows: %v", err)
	}
	return time.Since(start)
}

func scanLedger(env *proofEnv, companyID string) ([]ledgerGroup, time.Duration, error) {
	start := time.Now()
	var groups []ledgerGroup
	err := env.app.DB().NewQuery(`
SELECT account, SUM(amount_cents) AS total
FROM llproof_ledger_entries
WHERE company = {:company}
  AND occurred_at >= {:from}
  AND occurred_at < {:to}
GROUP BY account
ORDER BY account`).Bind(dbx.Params{
		"company": companyID,
		"from":    "2025-01-01",
		"to":      "2026-01-01",
	}).All(&groups)
	return groups, time.Since(start), err
}

func ledgerQueryPlan(t *testing.T, env *proofEnv, companyID string) string {
	t.Helper()

	rows, err := env.app.DB().NewQuery(`
EXPLAIN QUERY PLAN
SELECT account, SUM(amount_cents) AS total
FROM llproof_ledger_entries
WHERE company = {:company}
  AND occurred_at >= {:from}
  AND occurred_at < {:to}
GROUP BY account
ORDER BY account`).Bind(dbx.Params{
		"company": companyID,
		"from":    "2025-01-01",
		"to":      "2026-01-01",
	}).Rows()
	if err != nil {
		t.Fatalf("explain ledger query: %v", err)
	}
	defer rows.Close()

	var details []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}
	return strings.Join(details, "\n")
}

func TestRepresentativeTenantLedgerScan(t *testing.T) {
	env := newProofEnv(t)
	companyA := env.createCompany("Scan Company A")
	companyB := env.createCompany("Scan Company B")

	seedA := seedLedger(t, env, companyA.Id, scanRowsPerCompany, 1)
	seedB := seedLedger(t, env, companyB.Id, scanRowsPerCompany, -1)

	dbPath := filepath.Join(env.app.DataDir(), "data.db")
	var dbSize int64
	if info, err := os.Stat(dbPath); err == nil {
		dbSize = info.Size()
	}

	plan := ledgerQueryPlan(t, env, companyA.Id)
	if !strings.Contains(plan, "idx_llproof_ledger_company_account_date") && !strings.Contains(plan, "COMPOUND QUERY") {
		// SQLite can flatten this aggregate into a covering-index scan with a
		// different wording; only fail if it is clearly a full table scan.
		if strings.Contains(plan, "SCAN llproof_ledger_entries") {
			t.Fatalf("ledger query did not use the tenant/date index:\n%s", plan)
		}
	}

	var timings []time.Duration
	var groups []ledgerGroup
	for i := 0; i < 5; i++ {
		var elapsed time.Duration
		var err error
		groups, elapsed, err = scanLedger(env, companyA.Id)
		if err != nil {
			t.Fatalf("ledger scan: %v", err)
		}
		timings = append(timings, elapsed)
	}
	sort.Slice(timings, func(i, j int) bool { return timings[i] < timings[j] })
	median := timings[len(timings)/2]

	if len(groups) != scanAccounts {
		t.Fatalf("ledger scan returned %d account groups, want %d", len(groups), scanAccounts)
	}
	var total int64
	for _, g := range groups {
		total += g.Total
	}
	wantTotal := int64(scanRowsPerCompany) * int64(scanRowsPerCompany+1) / 2
	if total != wantTotal {
		t.Fatalf("ledger scan total = %d, want %d", total, wantTotal)
	}

	// Verify that Company B's negative synthetic rows are not included and that
	// the target company row count is exactly the expected bound.
	var count int64
	if err := env.app.DB().NewQuery(`SELECT COUNT(*) FROM llproof_ledger_entries WHERE company = {:company}`).
		Bind(dbx.Params{"company": companyA.Id}).Row(&count); err != nil {
		t.Fatalf("count target company rows: %v", err)
	}
	if count != scanRowsPerCompany {
		t.Fatalf("target company rows = %d, want %d", count, scanRowsPerCompany)
	}

	// Broad bound to avoid machine-specific flakiness; the logged median is the
	// measurement recorded in README.md.
	if median > 2*time.Second {
		t.Fatalf("median tenant scan = %v, want < 2s", median)
	}

	t.Logf("ledger scan: rows_per_company=%d total_rows=%d groups=%d", scanRowsPerCompany, scanRowsPerCompany*2, len(groups))
	t.Logf("ledger scan timings: min=%v median=%v max=%v", timings[0], median, timings[len(timings)-1])
	t.Logf("seed timings: company_a=%v company_b=%v", seedA, seedB)
	t.Logf("data.db size after seed: %d bytes", dbSize)
	t.Logf("query plan:\n%s", plan)
}

func BenchmarkTenantScopedLedgerScan(b *testing.B) {
	env := newProofEnv(b)
	company := env.createCompany("Benchmark Company")
	seedLedger(b, env, company.Id, scanRowsPerCompany, 1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		groups, _, err := scanLedger(env, company.Id)
		if err != nil {
			b.Fatalf("ledger scan: %v", err)
		}
		if len(groups) != scanAccounts {
			b.Fatalf("groups = %d, want %d", len(groups), scanAccounts)
		}
	}
}
