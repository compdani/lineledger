package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

const searchPath = APIPrefix + "/companies/{slug}/search"

const searchLimitPerGroup = 5

// RegisterGlobalSearchRoute mounts the section-aware tenant search used by the
// workspace shell. The searcher sees only groups whose destination screen they
// can open, and every query is scoped to the route company with soft-deleted
// rows excluded.
func RegisterGlobalSearchRoute(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(searchPath, func(e *core.RequestEvent) error {
		return serveGlobalSearch(e, policy)
	})
}

type globalSearchResult struct {
	Type          string `json:"type"`
	Label         string `json:"label"`
	Secondary     string `json:"secondary,omitempty"`
	Meta          string `json:"meta,omitempty"`
	AmountCents   *int64 `json:"amount_cents,omitempty"`
	AmountDisplay string `json:"amount_display,omitempty"`
	Path          string `json:"path"`
}

type globalSearchGroup struct {
	Key     string               `json:"key"`
	Label   string               `json:"label"`
	Results []globalSearchResult `json:"results"`
}

type globalSearchResponse struct {
	Query  string              `json:"query"`
	Groups []globalSearchGroup `json:"groups"`
}

func serveGlobalSearch(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	workspace, err := newWorkspaceAccess(e, policy)
	if err != nil {
		return err
	}
	term := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	response := globalSearchResponse{Query: term, Groups: []globalSearchGroup{}}
	if utf8RuneCount(term) < 2 {
		return e.JSON(http.StatusOK, response)
	}
	pattern := "%" + escapeSearchLike(term) + "%"
	slug := workspace.tenant.Company.GetString("slug")
	company := workspace.tenant.Company.Id

	if workspace.can(auth.SectionCustomers) {
		if results := searchInvoices(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "invoices", Label: "Invoices", Results: results})
		}
		if results := searchCreditMemos(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "credit_memos", Label: "Credit Memos", Results: results})
		}
	}
	if workspace.canAny(auth.SectionVendors, auth.SectionEmployees) {
		if results := searchBills(e.Request.Context(), e.App, workspace, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "bills", Label: "Bills", Results: results})
		}
		if workspace.can(auth.SectionVendors) {
			if results := searchBillPayments(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
				response.Groups = append(response.Groups, globalSearchGroup{Key: "bill_payments", Label: "Bill Payments", Results: results})
			}
		}
	}
	if workspace.can(auth.SectionCustomers) {
		if results := searchReceipts(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "receipts", Label: "Receipts", Results: results})
		}
	}
	if workspace.can(auth.SectionBanking) {
		if results := searchCheques(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "cheques", Label: "Checks", Results: results})
		}
		if results := searchDeposits(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "deposits", Label: "Deposits", Results: results})
		}
	}
	if workspace.can(auth.SectionAccounting) {
		if results := searchJournalEntries(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "journal_entries", Label: "Journal Entries", Results: results})
		}
	}
	if workspace.canAny(auth.SectionCustomers, auth.SectionVendors, auth.SectionEmployees, auth.SectionLists) {
		if results := searchContacts(e.Request.Context(), e.App, workspace, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "contacts", Label: "Contacts", Results: results})
		}
	}
	if workspace.canAny(auth.SectionAccounting, auth.SectionReports) {
		if results := searchAccounts(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "accounts", Label: "Accounts", Results: results})
		}
	}
	if workspace.can(auth.SectionLists) {
		if results := searchItems(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "items", Label: "Items", Results: results})
		}
	}
	if workspace.can(auth.SectionReports) {
		if results := searchTaxReturns(e.Request.Context(), e.App, company, slug, pattern); len(results) > 0 {
			response.Groups = append(response.Groups, globalSearchGroup{Key: "tax_returns", Label: "Tax Returns", Results: results})
		}
	}
	for _, group := range response.Groups {
		for i := range group.Results {
			result := &group.Results[i]
			if result.AmountCents != nil {
				result.AmountDisplay = reporting.DocumentMoney(*result.AmountCents)
			}
		}
	}
	return e.JSON(http.StatusOK, response)
}

func escapeSearchLike(term string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(term)
}

type searchDocRow struct {
	ID      int64  `db:"id"`
	No      string `db:"no"`
	Name    string `db:"name"`
	Status  string `db:"status"`
	Cents   int64  `db:"cents"`
	Contact string `db:"contact"`
	DocType string `db:"doc_type"`
}

func searchInvoices(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	return searchDocumentRows(ctx, app, company, slug, pattern,
		`invoices`, `invoice_no`, `invoice_date`, `total_cents`, "invoice", "/sales/invoices", `''`,
		`d.invoice_no LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\' OR c.display_name LIKE {:q} ESCAPE '\'`,
		``)
}

func searchCreditMemos(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	return searchDocumentRows(ctx, app, company, slug, pattern,
		`credit_memos`, `credit_memo_no`, `credit_memo_date`, `total_cents`, "credit_memo", "/sales/credit-memos", `''`,
		`d.credit_memo_no LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\' OR c.display_name LIKE {:q} ESCAPE '\'`,
		``)
}

func searchReceipts(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	return searchDocumentRows(ctx, app, company, slug, pattern,
		`customer_receipts`, `receipt_no`, `receipt_date`, `amount_cents`, "receipt", "/receipts", `''`,
		`d.receipt_no LIKE {:q} ESCAPE '\' OR d.reference LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\' OR c.display_name LIKE {:q} ESCAPE '\'`,
		``)
}

func searchBillPayments(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	return searchDocumentRows(ctx, app, company, slug, pattern,
		`bill_payments`, `payment_no`, `payment_date`, `amount_cents`, "bill_payment", "/purchases/bills", `''`,
		`d.payment_no LIKE {:q} ESCAPE '\' OR d.reference LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\' OR c.display_name LIKE {:q} ESCAPE '\'`,
		``)
}

func searchBills(ctx context.Context, app core.App, workspace *workspaceAccess, company, slug, pattern string) []globalSearchResult {
	types := []string{}
	if workspace.can(auth.SectionVendors) {
		types = append(types, `'vendor'`)
	}
	if workspace.can(auth.SectionEmployees) {
		types = append(types, `'employee_reimbursement'`)
	}
	if len(types) == 0 {
		return nil
	}
	return searchDocumentRows(ctx, app, company, slug, pattern,
		`bills`, `bill_no`, `bill_date`, `total_cents`, "bill", "/purchases/bills", `d.bill_type`,
		`d.bill_no LIKE {:q} ESCAPE '\' OR d.vendor_reference LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\' OR c.display_name LIKE {:q} ESCAPE '\'`,
		` AND d.bill_type IN (`+strings.Join(types, ",")+`)`)
}

func searchCheques(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	var rows []searchDocRow
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT d.public_id AS id, d.cheque_no AS no, COALESCE(NULLIF(d.payee_name, ''), '') AS name,
			d.status, CAST(d.amount_cents AS INTEGER) AS cents
		FROM cheques d
		WHERE d.company = {:company} AND d.deleted_at = ''
		  AND (d.cheque_no LIKE {:q} ESCAPE '\' OR d.payee_name LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\')
		ORDER BY d.cheque_date DESC, d.public_id DESC LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.Cents
		results = append(results, globalSearchResult{Type: "cheque", Label: row.No, Secondary: row.Name,
			Meta: searchStatusLabel(row.Status), AmountCents: &amount, Path: "/" + slug + "/cheques/" + strconv.FormatInt(row.ID, 10)})
	}
	return results
}

func searchDeposits(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	var rows []searchDocRow
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT d.public_id AS id, d.deposit_no AS no, COALESCE(d.memo, '') AS name,
			d.status, CAST(d.amount_cents AS INTEGER) AS cents
		FROM deposits d
		WHERE d.company = {:company} AND d.deleted_at = ''
		  AND (d.deposit_no LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\')
		ORDER BY d.deposit_date DESC, d.public_id DESC LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.Cents
		results = append(results, globalSearchResult{Type: "deposit", Label: row.No, Secondary: row.Name,
			Meta: searchStatusLabel(row.Status), AmountCents: &amount, Path: "/" + slug + "/deposits/" + strconv.FormatInt(row.ID, 10)})
	}
	return results
}

func searchJournalEntries(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	var rows []searchDocRow
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT d.public_id AS id, d.entry_no AS no, COALESCE(d.memo, '') AS name,
			CASE WHEN d.is_posted = 1 THEN 'posted' ELSE 'draft' END AS status, 0 AS cents
		FROM journal_entries d
		WHERE d.company = {:company} AND d.deleted_at = ''
		  AND (d.entry_no LIKE {:q} ESCAPE '\' OR d.memo LIKE {:q} ESCAPE '\')
		ORDER BY d.entry_date DESC, d.public_id DESC LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, globalSearchResult{Type: "journal_entry", Label: row.No, Secondary: row.Name,
			Meta: searchStatusLabel(row.Status), Path: "/" + slug + "/accounting/journal-entries/" + strconv.FormatInt(row.ID, 10)})
	}
	return results
}

func searchDocumentRows(ctx context.Context, app core.App, company, slug, pattern string,
	table, numberColumn, dateColumn, amountColumn, kind, path, docTypeColumn, match, extra string) []globalSearchResult {
	var rows []searchDocRow
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT d.public_id AS id, d.%[1]s AS no, COALESCE(c.display_name, '') AS contact,
			d.status, CAST(d.%[2]s AS INTEGER) AS cents, %[8]s AS doc_type
		FROM %[3]s d LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
		WHERE d.company = {:company} AND d.deleted_at = '' AND (%[4]s)%[5]s
		ORDER BY d.%[6]s DESC, d.public_id DESC LIMIT %[7]d`,
		numberColumn, amountColumn, table, match, extra, dateColumn, searchLimitPerGroup, docTypeColumn)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.Cents
		target := "/" + slug + path
		switch {
		case kind == "bill" && row.DocType == "employee_reimbursement":
			target = "/" + slug + "/reimbursements/" + strconv.FormatInt(row.ID, 10)
		case kind == "bill_payment":
			// Bill payments are shown on their bill's detail;
			// the generic list keeps them reachable.
		default:
			target += "/" + strconv.FormatInt(row.ID, 10)
		}
		results = append(results, globalSearchResult{Type: kind, Label: row.No, Secondary: row.Contact,
			Meta: searchStatusLabel(row.Status), AmountCents: &amount, Path: target})
	}
	return results
}

func searchContacts(ctx context.Context, app core.App, workspace *workspaceAccess, company, slug, pattern string) []globalSearchResult {
	roles := []string{}
	if workspace.can(auth.SectionCustomers) {
		roles = append(roles, "is_customer = 1")
	}
	if workspace.can(auth.SectionVendors) {
		roles = append(roles, "is_vendor = 1")
	}
	if workspace.can(auth.SectionEmployees) {
		roles = append(roles, "is_employee = 1")
	}
	if workspace.can(auth.SectionLists) {
		roles = append(roles, "is_other_name = 1")
	}
	if len(roles) == 0 {
		return nil
	}
	type row struct {
		ID          int64  `db:"id"`
		Name        string `db:"display_name"`
		Company     string `db:"company_name"`
		Email       string `db:"email"`
		IsCustomer  bool   `db:"is_customer"`
		IsVendor    bool   `db:"is_vendor"`
		IsEmployee  bool   `db:"is_employee"`
		IsOtherName bool   `db:"is_other_name"`
	}
	var rows []row
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT public_id AS id, display_name, COALESCE(company_name, '') AS company_name, COALESCE(email, '') AS email,
			is_customer, is_vendor, is_employee, is_other_name
		FROM contacts
		WHERE company = {:company} AND deleted_at = '' AND (%s)
		  AND (display_name LIKE {:q} ESCAPE '\' OR company_name LIKE {:q} ESCAPE '\'
		       OR email LIKE {:q} ESCAPE '\' OR phone LIKE {:q} ESCAPE '\')
		ORDER BY display_name, public_id LIMIT %d`, strings.Join(roles, " OR "), searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		secondary := row.Company
		if secondary == "" {
			secondary = row.Email
		}
		meta := contactRoleLabel(row.IsCustomer, row.IsVendor, row.IsEmployee, row.IsOtherName)
		id := strconv.FormatInt(row.ID, 10)
		path := "/" + slug + "/contacts/" + id
		if row.IsOtherName && !row.IsCustomer && !row.IsVendor && !row.IsEmployee {
			path = "/" + slug + "/settings/lists/other-names"
			if workspace.can(auth.SectionReports) {
				path = "/" + slug + "/reports/transactions?contact=" + id + "&range=all&start=1970-01-01"
			}
		}
		results = append(results, globalSearchResult{Type: "contact", Label: row.Name, Secondary: secondary,
			Meta: meta, Path: path})
	}
	return results
}

func contactRoleLabel(customer, vendor, employee, otherName bool) string {
	switch {
	case customer && vendor:
		return "Customer & vendor"
	case customer:
		return "Customer"
	case vendor:
		return "Vendor"
	case employee:
		return "Employee"
	case otherName:
		return "Other name"
	default:
		return "Contact"
	}
}

func searchAccounts(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	type row struct {
		ID      int64  `db:"id"`
		Code    string `db:"code"`
		Name    string `db:"name"`
		Type    string `db:"type"`
		Balance int64  `db:"balance_cents"`
	}
	var rows []row
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT public_id AS id, code, name, type, CAST(balance_cents AS INTEGER) AS balance_cents
		FROM accounts
		WHERE company = {:company} AND deleted_at = ''
		  AND (code LIKE {:q} ESCAPE '\' OR name LIKE {:q} ESCAPE '\')
		ORDER BY code, public_id LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.Balance
		results = append(results, globalSearchResult{Type: "account", Label: row.Code + " — " + row.Name,
			Secondary: row.Type, AmountCents: &amount, Path: "/" + slug + "/accounting/accounts"})
	}
	return results
}

func searchItems(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	type row struct {
		ID    int64  `db:"id"`
		Name  string `db:"name"`
		SKU   string `db:"sku"`
		Price int64  `db:"default_price_cents"`
	}
	var rows []row
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT public_id AS id, name, COALESCE(sku, '') AS sku, CAST(default_price_cents AS INTEGER) AS default_price_cents
		FROM items
		WHERE company = {:company} AND deleted_at = ''
		  AND (name LIKE {:q} ESCAPE '\' OR sku LIKE {:q} ESCAPE '\')
		ORDER BY name, public_id LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.Price
		results = append(results, globalSearchResult{Type: "item", Label: row.Name, Secondary: row.SKU,
			AmountCents: &amount, Path: "/" + slug + "/settings/lists?tab=items"})
	}
	return results
}

func searchTaxReturns(ctx context.Context, app core.App, company, slug, pattern string) []globalSearchResult {
	type row struct {
		ID       int64  `db:"id"`
		Period   string `db:"period_end"`
		Status   string `db:"status"`
		Agency   string `db:"agency"`
		NetCents int64  `db:"net_tax_cents"`
	}
	var rows []row
	_ = app.DB().NewQuery(fmt.Sprintf(`
		SELECT d.public_id AS id, d.period_end, d.status, COALESCE(a.name, '') AS agency,
			CAST(d.net_tax_cents AS INTEGER) AS net_tax_cents
		FROM tax_returns d LEFT JOIN tax_agencies a ON a.id = d.tax_agency AND a.company = d.company
		WHERE d.company = {:company} AND d.deleted_at = ''
		  AND (d.period_end LIKE {:q} ESCAPE '\' OR a.name LIKE {:q} ESCAPE '\')
		ORDER BY d.period_end DESC, d.public_id DESC LIMIT %d`, searchLimitPerGroup)).
		Bind(dbx.Params{"company": company, "q": pattern}).WithContext(ctx).All(&rows)
	results := make([]globalSearchResult, 0, len(rows))
	for _, row := range rows {
		amount := row.NetCents
		results = append(results, globalSearchResult{Type: "tax_return", Label: row.Period,
			Secondary: row.Agency, Meta: searchStatusLabel(row.Status), AmountCents: &amount, Path: "/" + slug + "/tax"})
	}
	return results
}

func searchStatusLabel(status string) string {
	switch status {
	case "":
		return ""
	case "void", "voided":
		return "Void"
	}
	return strings.ToUpper(status[:1]) + strings.ReplaceAll(status[1:], "_", " ")
}
