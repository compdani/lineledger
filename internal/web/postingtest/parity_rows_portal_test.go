package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
)

func TestParityRowsPortal(t *testing.T) {
	e := newParityEnv(t)
	portalBase := "/api/lineledger/portal/customer/parity-co"
	customerToken := enrollPortalToken(t, e.app, auth.AudienceCustomer, e.company.Id, "6001", "acme@example.test", "Acme Customer", e.owner.Id)

	invoiceOne := e.createInvoice(t, "PORTAL-1", "2026-01-10", 4000, 10000, 0)
	invoiceTwo := e.createInvoice(t, "PORTAL-2", "2026-02-10", 4000, 5000, 0)
	for _, id := range []int64{invoiceOne.ID, invoiceTwo.ID} {
		e.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", e.base("parity-co"), id), "", e.ownerTok, http.StatusOK)
	}

	t.Run("web.portal.login", func(t *testing.T) {
		e.t = t
		// A customer portal token reaches only the portal audience and company.
		e.do(http.MethodGet, portalBase+"/invoices", "", "", http.StatusUnauthorized)
		e.do(http.MethodGet, portalBase+"/invoices", "", e.ownerTok, http.StatusForbidden)
		e.do(http.MethodGet, "/api/lineledger/portal/customer/other-parity/invoices", "", customerToken, http.StatusNotFound)
		var list struct {
			Items []struct {
				InvoiceNo    string `json:"invoice_no"`
				BalanceCents int64  `json:"balance_cents"`
			} `json:"items"`
			TotalDueCents int64 `json:"total_due_cents"`
		}
		e.json(http.MethodGet, portalBase+"/invoices", "", customerToken, http.StatusOK, &list)
		if len(list.Items) != 2 || list.TotalDueCents != 15000 {
			t.Fatalf("portal invoices = %+v", list)
		}
	})

	t.Run("web.portal.logout", func(t *testing.T) {
		e.t = t
		// Sign-out is browser-local: the SPA discards the audience token and
		// remembered company. There is no server session route to destroy.
		e.do(http.MethodPost, portalBase+"/logout", "", customerToken, http.StatusNotFound)
		e.do(http.MethodGet, portalBase+"/invoices", "", customerToken, http.StatusOK)
	})

	t.Run("web.portal.statement", func(t *testing.T) {
		e.t = t
		var statement struct {
			Start             string `json:"start"`
			End               string `json:"end"`
			OpeningCents      int64  `json:"opening_cents"`
			PeriodDebitCents  int64  `json:"period_debit_cents"`
			PeriodCreditCents int64  `json:"period_credit_cents"`
			ClosingCents      int64  `json:"closing_cents"`
			Lines             []struct {
				Type        string `json:"type"`
				DocNo       string `json:"doc_no"`
				DebitCents  int64  `json:"debit_cents"`
				CreditCents int64  `json:"credit_cents"`
			} `json:"lines"`
		}
		e.json(http.MethodGet, portalBase+"/statement?start=2026-01-01&end=2026-12-31", "", customerToken, http.StatusOK, &statement)
		if statement.Start != "2026-01-01" || statement.End != "2026-12-31" {
			t.Fatalf("statement range = %+v", statement)
		}
		if statement.OpeningCents != 0 || statement.PeriodDebitCents != 15000 || statement.ClosingCents != 15000 {
			t.Fatalf("statement totals = %+v", statement)
		}
		if len(statement.Lines) != 2 || statement.Lines[0].DebitCents != 10000 || statement.Lines[1].DebitCents != 5000 {
			t.Fatalf("statement lines = %+v", statement.Lines)
		}
		// The default range starts on 1 January of the company year.
		e.json(http.MethodGet, portalBase+"/statement", "", customerToken, http.StatusOK, &statement)
		if statement.Start != "2026-01-01" {
			t.Fatalf("default statement start = %q", statement.Start)
		}
		e.do(http.MethodGet, portalBase+"/statement?start=2026-12-31&end=2026-01-01", "", customerToken, http.StatusBadRequest)
		e.do(http.MethodGet, portalBase+"/statement", "", e.ownerTok, http.StatusForbidden)
		e.do(http.MethodGet, "/api/lineledger/portal/customer/other-parity/statement", "", customerToken, http.StatusNotFound)
	})
}
