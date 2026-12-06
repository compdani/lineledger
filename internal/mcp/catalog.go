package mcp

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

type resource struct {
	Name        string `json:"name"`
	URI         string `json:"uri"`
	Title       string `json:"title"`
	Description string `json:"description"`
	MIMEType    string `json:"mimeType"`
	source      tool
}

func businessResources(tools []tool) []resource {
	specs := []struct{ name, uri, title, tool string }{
		{"company-profile", "lineledger://company/profile", "Company profile", "company-profile"},
		{"chart-of-accounts", "lineledger://accounts/chart", "Chart of accounts", "chart-of-accounts"},
		{"tax-codes", "lineledger://tax/codes", "Tax codes & agencies", "tax-codes"},
		{"items", "lineledger://items/catalog", "Items / products catalog", "items-catalog"},
		{"contacts", "lineledger://contacts/directory", "Contacts directory", "contacts-directory"},
		{"payment-methods", "lineledger://lists/payment-methods", "Payment methods", "payment-methods"},
	}
	out := make([]resource, 0, len(specs))
	for _, spec := range specs {
		for _, source := range tools {
			if source.Name == spec.tool+"-tool" {
				out = append(out, resource{
					Name: spec.name + "-resource", URI: spec.uri, Title: spec.title,
					Description: source.Description, MIMEType: "text/plain", source: source,
				})
				break
			}
		}
	}
	return out
}

type prompt struct {
	Name        string           `json:"name"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Arguments   []promptArgument `json:"arguments"`
	sections    []auth.Section
	render      func(*core.Record, string) string
}

type promptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	fallback    string
	maxLength   int
}

func businessPrompts() []prompt {
	return []prompt{
		{
			Name: "month-end-close-review-prompt", Title: "Month-end close review",
			Description: "Review profit and loss, the balance sheet and outstanding balances for a period.",
			Arguments:   []promptArgument{{Name: "period", Description: "Reporting window. Defaults to last_month.", fallback: "last_month", maxLength: 30}},
			render: func(c *core.Record, period string) string {
				return fmt.Sprintf(`You are reviewing the books for %s for the period %q as part of a month-end close. Use this server's read-only tools.

1. Call profit-and-loss-tool with period=%q and summarize income, expenses and net profit or loss.
2. Call balance-sheet-tool as of the period end and confirm Assets = Liabilities + Equity.
3. Call accounts-receivable-tool and accounts-payable-tool and note total outstanding and anything past due.

Give a concise close summary with the net result, unusual swings or balances, stale AR/AP, and what a bookkeeper should investigate before locking the period. Figures are in the company's home currency.`,
					c.GetString("name"), period, period)
			},
		},
		{
			Name: "ar-collections-prompt", Title: "AR collections — who owes me",
			Description: "Build a prioritized collections worklist with suggested follow-up.",
			Arguments:   []promptArgument{{Name: "period", Description: "Receivables activity window. Defaults to ytd.", fallback: "ytd", maxLength: 30}},
			render: func(c *core.Record, period string) string {
				return fmt.Sprintf(`Help collect outstanding receivables for %s using this server's read-only tools.

1. Call accounts-receivable-tool to get outstanding customer balances.
2. For the largest balances, call find-contact-tool to review recent activity for %q and list-invoices-tool to verify invoice records.
3. Prioritize overdue customers by age and then amount where due dates and unpaid amounts are available. Ask the user for payment terms or missing invoice details needed to verify aging.

Give a ranked worklist with customer, overdue amount, oldest overdue item, a polite follow-up draft per customer, and a total for the verified overdue receivables. Figures are in the company's home currency.`,
					c.GetString("name"), period)
			},
		},
		{
			Name: "sales-tax-filing-prep-prompt", Title: "Sales tax filing prep",
			Description: "Review collected, paid and net sales tax by agency and prepare a remittance checklist.",
			Arguments:   []promptArgument{{Name: "period", Description: "Filing period. Defaults to this_quarter.", fallback: "this_quarter", maxLength: 30}},
			render: func(c *core.Record, period string) string {
				return fmt.Sprintf(`Prepare the sales tax filing for %s for the period %q using this server's read-only tools and resources.

1. Call sales-tax-tool with period=%q to get tax collected, paid and net owed per agency.
2. Read the tax-codes resource (lineledger://tax/codes) for rates, codes and registration numbers.

Summarize net owed or refundable per agency, the total, the rates and codes behind the figures, and the registration numbers needed for remittance. Verify the figures against each agency's filing portal before filing.`,
					c.GetString("name"), period, period)
			},
		},
		{
			Name: "year-end-tax-prep-checklist-prompt", Title: "Year-end tax-prep checklist",
			Description: "Prepare US year-end books and review reporting that supports the company's filing obligations.",
			Arguments:   []promptArgument{{Name: "fiscal_year", Description: "Fiscal year label. Defaults to the most recent completed fiscal year.", maxLength: 9}},
			sections:    []auth.Section{auth.SectionReports},
			render:      yearEndPrompt,
		},
	}
}

func yearEndPrompt(c *core.Record, year string) string {
	fiscalYear := "the most recently completed fiscal year"
	if year != "" {
		fiscalYear = "fiscal year " + year
	}
	return fmt.Sprintf(`Prepare a US year-end tax checklist for %s covering %s.

1. Read the company-profile resource (lineledger://company/profile) to identify the entity type and exact fiscal-year dates. Confirm the federal and state filing obligations with the user or their accountant.
2. Confirm the fiscal year is complete and the books are ready to lock. Reconcile all bank and credit-card accounts through the fiscal year end.
3. Call trial-balance-tool as of the fiscal year end and confirm total debits equal total credits.
4. Call balance-sheet-tool and profit-and-loss-tool to review the year's financial statements. Review form1099-tool for vendor payments for the applicable calendar year and sales-tax-tool for outstanding sales tax liabilities.

Give a checklist with each item marked done or needs attention, and list anything to resolve before an accountant reviews the returns.`,
		c.GetString("name"), fiscalYear)
}

func (s server) readResource(e *core.RequestEvent, tenant *access.AuthorizedTenant, raw json.RawMessage) (any, *rpcError) {
	var input struct {
		URI string `json:"uri"`
	}
	if json.Unmarshal(raw, &input) != nil || input.URI == "" {
		return nil, &rpcError{-32602, "Invalid parameters"}
	}
	for _, spec := range s.resources {
		if spec.URI != input.URI {
			continue
		}
		if !s.allowed(e.App, tenant, spec.source.abilities, spec.source.sections) {
			return nil, &rpcError{-32000, "This credential does not have permission to read this resource."}
		}
		out, err := spec.source.run(e.Request.Context(), e.App, tenant, nil)
		if err != nil {
			return nil, &rpcError{-32603, "The resource could not be read."}
		}
		return map[string]any{"contents": []map[string]string{{"uri": spec.URI, "mimeType": spec.MIMEType, "text": out}}}, nil
	}
	return nil, &rpcError{-32002, "Resource not found"}
}

func (s server) getPrompt(e *core.RequestEvent, tenant *access.AuthorizedTenant, raw json.RawMessage) (any, *rpcError) {
	var input struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if json.Unmarshal(raw, &input) != nil || input.Name == "" {
		return nil, &rpcError{-32602, "Invalid parameters"}
	}
	for _, spec := range s.prompts {
		if spec.Name != input.Name {
			continue
		}
		if !s.allowed(e.App, tenant, nil, spec.sections) {
			return nil, &rpcError{-32000, "This credential does not have permission to read this prompt."}
		}
		arg := spec.Arguments[0]
		value := display(input.Arguments[arg.Name], arg.fallback)
		if utf8.RuneCountInString(value) > arg.maxLength {
			return nil, &rpcError{-32602, "Invalid prompt argument"}
		}
		return map[string]any{
			"description": spec.Description,
			"messages": []map[string]any{{
				"role": "user", "content": textContent{Type: "text", Text: spec.render(tenant.Company, value)},
			}},
		}, nil
	}
	return nil, &rpcError{-32602, "Unknown prompt"}
}
