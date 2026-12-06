package reporting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

type StatementSection struct {
	Name     string  `json:"name"`
	Anchor   string  `json:"group_key"`
	Accounts []int64 `json:"accounts"`
}

func lookupStatementSections(app core.App, company, statement string) (*core.Record, error) {
	record, err := app.FindFirstRecordByFilter("report_sections", "company = {:company} && statement = {:statement}",
		dbx.Params{"company": company, "statement": statement})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return record, err
}

func StatementSections(app core.App, company, statement string) ([]StatementSection, error) {
	record, err := lookupStatementSections(app, company, statement)
	if err != nil {
		return nil, err
	}
	sections := []StatementSection{}
	if record != nil {
		err = json.Unmarshal([]byte(record.GetString("settings")), &sections)
	}
	return sections, err
}

func SaveStatementSections(ctx context.Context, app core.App, company, statement string, sections []StatementSection) error {
	if len(sections) > 100 {
		return ledger.ErrInvalidDocument
	}
	chart, err := accountActivity(ctx, app, company, Parameters{}, false)
	if err != nil {
		return err
	}
	anchors := make(map[int64]string, len(chart))
	for _, account := range chart {
		anchors[account.ID] = sectionAnchor(statement, account)
	}
	for i, section := range sections {
		name := strings.TrimSpace(section.Name)
		if name == "" || len([]rune(name)) > 255 || section.Anchor == "" || len(section.Anchor) > 64 {
			return ledger.ErrInvalidDocument
		}
		sections[i].Name = name
		for _, id := range section.Accounts {
			if anchors[id] != section.Anchor {
				return ledger.ErrInvalidDocument
			}
			delete(anchors, id)
		}
	}
	record, err := lookupStatementSections(app, company, statement)
	if err != nil {
		return err
	}
	if record == nil {
		col, err := app.FindCachedCollectionByNameOrId("report_sections")
		if err != nil {
			return err
		}
		record = core.NewRecord(col)
		record.Set("company", company)
		record.Set("statement", statement)
	}
	record.Set("settings", sections)
	return app.Save(record)
}

// DefaultCashFlowActivity is Laravel's CashFlowBucket::forValues. It returns
// "" for cash and profit-and-loss accounts, which are not their own activity
// line and may not be reclassified.
func DefaultCashFlowActivity(accountType, subtype string) string {
	return ledger.DefaultAccountCashFlowActivity(accountType, subtype)
}

// NormalizedCashFlowActivity validates a per-account override. It returns ""
// for accounts that are not their own activity line and for unknown values.
func NormalizedCashFlowActivity(accountType, subtype, activity string) string {
	if DefaultCashFlowActivity(accountType, subtype) == "" {
		return ""
	}
	switch activity {
	case "", "operating", "investing", "financing":
		return activity
	default:
		return ""
	}
}

func sectionAnchor(statement string, account statementAccount) string {
	if statement == "balance-sheet" {
		switch account.Type {
		case "asset", "liability", "equity":
			return account.Subtype
		default:
			return ""
		}
	}
	return combinedBucket(statement, CombinedLine{Type: account.Type, Subtype: account.Subtype, Activity: account.Activity})
}

func applyStatementSections(ctx context.Context, app core.App, company, statement string, tables []Table) ([]Table, error) {
	sections, err := StatementSections(app, company, statement)
	if err != nil || len(sections) == 0 {
		return tables, err
	}
	chart, err := accountActivity(ctx, app, company, Parameters{}, false)
	if err != nil {
		return nil, err
	}
	accounts := make(map[string]statementAccount, len(chart))
	for _, account := range chart {
		accounts[account.Code] = account
	}
	assigned := make(map[int64]int)
	for i, section := range sections {
		for _, id := range section.Accounts {
			assigned[id] = i + 1
		}
	}
	result := make([]Table, 0, len(tables)+len(sections))
	for _, table := range tables {
		if strings.HasSuffix(table.Key, "summary") {
			result = append(result, table)
			continue
		}
		groups := make([][]Row, len(sections)+1)
		for _, row := range table.Rows {
			code, _ := row.Values["code"].(string)
			account := accounts[code]
			group := assigned[account.ID]
			if group > 0 && sectionAnchor(statement, account) != sections[group-1].Anchor {
				group = 0
			}
			groups[group] = append(groups[group], row)
		}
		for i, rows := range groups[1:] {
			if len(rows) == 0 {
				continue
			}
			section := Table{Key: fmt.Sprintf("%s_section_%d", table.Key, i+1), Label: sections[i].Name, Columns: table.Columns, Rows: rows}
			section.Totals, err = statementSectionTotals(table, rows)
			if err != nil {
				return nil, err
			}
			result = append(result, section)
		}
		if len(groups[0]) != len(table.Rows) {
			table.Rows = groups[0]
			if table.Rows == nil {
				table.Rows = []Row{}
			}
			table.Totals, err = statementSectionTotals(table, table.Rows)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, table)
	}
	return result, nil
}

func statementSectionTotals(table Table, rows []Row) (map[string]any, error) {
	totals := map[string]any{}
	for _, col := range table.Columns {
		if col.Type != Cents {
			continue
		}
		var amount ledger.Cents
		for _, row := range rows {
			value, _ := row.Values[col.Key].(ledger.Cents)
			var err error
			amount, err = amount.Add(value)
			if err != nil {
				return nil, err
			}
		}
		totals[col.Key] = amount
	}
	return totals, nil
}
