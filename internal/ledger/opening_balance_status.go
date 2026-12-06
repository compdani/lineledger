package ledger

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

func buildOpeningBalanceView(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record) (OpeningBalanceView, error) {
	company := tenant.Company.Id
	view := OpeningBalanceView{
		HomeCurrency: normalizedCompanyHomeCurrency(tenant.Company),
		AsOf:         state.GetString("as_of_date"),
		Finalized:    state.GetString("status") == "finalized",
		ApplyError:   state.GetString("apply_error"),
		Accounts:     []OpeningBalanceAccount{},
		Contacts:     []OpeningBalanceContact{},
		Items:        []OpeningBalanceItem{},
	}
	plan, err := planOpeningJournal(ctx, tx, tenant.Company, state)
	if errors.Is(err, ErrInvalidDocument) || errors.Is(err, ErrDocumentConflict) {
		// A missing equity account or a later import stops the next apply, not
		// the page it is fixed on.
		view.ApplyError, plan = err.Error(), openingJournalPlan{dirty: true}
	} else if err != nil {
		return view, err
	}
	view.Dirty = plan.dirty
	if plan.entry != nil {
		view.JournalID = plan.entry.GetInt64("public_id")
	}
	posted, err := openingPostedByAccount(tx, company, view.AsOf, "")
	if err != nil {
		return view, err
	}
	targets, err := openingBalanceTargets(tx, state)
	if err != nil {
		return view, err
	}
	byAccount := make(map[string]*core.Record, len(targets))
	for _, target := range targets {
		byAccount[target.GetString("account")] = target
	}
	accounts, err := tx.FindRecordsByFilter(CollectionAccounts, "company = {:company} && deleted_at = ''", "code,public_id", 0, 0, dbx.Params{"company": company})
	if err != nil {
		return view, err
	}
	accountIndices := make(map[string]int, len(accounts))
	for _, acc := range accounts {
		accountIndices[acc.Id] = len(view.Accounts)
		row := OpeningBalanceAccount{
			ID: acc.GetInt64("public_id"), Code: acc.GetString("code"), Name: acc.GetString("name"),
			Subtype: acc.GetString("subtype"), Currency: effectiveAccountCurrency(tenant.Company, acc), Actual: posted[acc.Id],
		}
		if target := byAccount[acc.Id]; target != nil {
			row.Target, row.Debit, row.Credit = true, target.GetInt64("debit_cents"), target.GetInt64("credit_cents")
		}
		view.Accounts = append(view.Accounts, row)
	}
	for _, kind := range []openingDocumentKind{openingCheque, openingDeposit} {
		docs, err := openingDocuments(tx, company, kind, "")
		if err != nil {
			return view, err
		}
		for _, doc := range docs {
			index, ok := accountIndices[doc.GetString("bank_account")]
			if !ok {
				continue
			}
			acc := &view.Accounts[index]
			item := OpeningBalanceItem{
				ID: doc.GetInt64("public_id"), RecordID: doc.Id, BankID: acc.ID,
				Kind: kind.kind, Date: doc.GetString(kind.dateField()), Number: doc.GetString(kind.numberField()),
				Amount: doc.GetInt64("amount_cents"), Memo: doc.GetString("memo"),
			}
			if kind == openingCheque {
				item.Name = doc.GetString("payee_name")
				acc.Cheques += item.Amount
			} else {
				lines, err := loadDocLineRecords(tx, company, kind.lines, kind.kind, doc.Id)
				if err != nil {
					return view, err
				}
				if len(lines) > 0 {
					item.Name = lines[0].GetString("description")
				}
				acc.Deposits += item.Amount
			}
			view.Items = append(view.Items, item)
		}
	}
	if err := openingContactStatus(tx, tenant.Company, &view); err != nil {
		return view, err
	}
	enabled, err := access.SectionEnabled(tx, tenant.Company, auth.SectionPayroll)
	if err != nil || !enabled {
		return view, err
	}
	var counts struct {
		Total       int `db:"total"`
		WithOpening int `db:"with_opening"`
	}
	err = tx.DB().NewQuery(`
		SELECT COUNT(*) total, COUNT(NULLIF(opening_balances_as_of, '')) with_opening
		FROM employee_payroll_profiles WHERE company = {:company}
	`).Bind(dbx.Params{"company": company}).One(&counts)
	if err != nil {
		return view, err
	}
	view.Payroll = &OpeningPayrollStatus{Total: counts.Total, WithOpening: counts.WithOpening}
	return view, nil
}

type openingContactAggregate struct {
	count  int
	net    int64
	number string
}

func openingContactStatus(tx core.App, company *core.Record, view *OpeningBalanceView) error {
	contacts, err := tx.FindRecordsByFilter(CollectionContacts, "company = {:company} && deleted_at = '' && (is_customer = true || is_vendor = true)",
		"display_name,public_id", 0, 0, dbx.Params{"company": company.Id})
	if err != nil {
		return err
	}
	detail := make([]map[string]openingContactAggregate, 2)
	for i, customer := range []bool{true, false} {
		balances := make(map[string]openingContactAggregate)
		detail[i] = balances
		positive, negative := openingContactKinds(customer)
		for _, kind := range []openingDocumentKind{positive, negative} {
			docs, err := openingDocuments(tx, company.Id, kind, "")
			if err != nil {
				return err
			}
			sign := int64(1)
			if kind == negative {
				sign = -1
			}
			for _, doc := range docs {
				contact := doc.GetString("contact")
				row := balances[contact]
				row.count++
				row.net += sign * doc.GetInt64("total_cents")
				if row.count == 1 {
					row.number = doc.GetString(kind.numberField())
				} else {
					row.number = ""
				}
				balances[contact] = row
				home := doc.GetInt64("home_total_cents")
				if home == 0 {
					home = doc.GetInt64("total_cents")
				}
				if customer {
					view.ReceivablesDetail += sign * home
				} else {
					view.PayablesDetail += sign * home
				}
			}
		}
	}
	for _, contact := range contacts {
		ar, ap := detail[0][contact.Id], detail[1][contact.Id]
		view.Contacts = append(view.Contacts, OpeningBalanceContact{
			ID: contact.GetInt64("public_id"), Name: contact.GetString("display_name"), Currency: effectiveBillCurrency(company, contact),
			Customer: contact.GetBool("is_customer"), Vendor: contact.GetBool("is_vendor"),
			Receivable: ar.net, ReceivableNumber: ar.number, Payable: ap.net, PayableNumber: ap.number,
		})
	}
	return nil
}
