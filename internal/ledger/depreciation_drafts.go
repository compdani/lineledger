package ledger

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const depreciationEntries = "asset_depreciation_entries"

type depreciationItem struct {
	assetID string
	amount  int64
	expense LineInput
	accum   LineInput
}

// GenerateDepreciationDrafts makes one balanced journal draft per uncovered
// ended month. Bind the service to the worker's transaction app so its
// journal writes and per-asset coverage records share the lease fence.
func (s *Service) GenerateDepreciationDrafts(ctx context.Context, actor *access.Principal, companyID string, at time.Time) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		zone := tenant.Company.GetString("timezone")
		loc := time.UTC
		if zone != "" {
			loc, err = time.LoadLocation(zone)
			if err != nil {
				return fmt.Errorf("invalid company timezone: %w", err)
			}
		}
		today := at.In(loc).Format(time.DateOnly)
		assets, err := tx.FindRecordsByFilter(CollectionAssets,
			"company = {:company} && is_active = true && auto_depreciate = true && deleted_at = '' && in_service_date != '' && useful_life_months > 0",
			"+public_id", 0, 0, dbx.Params{"company": companyID})
		if err != nil {
			return err
		}
		covered, err := depreciationCoverage(tx, companyID)
		if err != nil {
			return err
		}
		due := map[string][]depreciationItem{}
		for _, asset := range assets {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := planDepreciation(tx, tenant.Company, asset, today, covered, due); err != nil {
				return err
			}
		}
		if len(due) == 0 {
			return nil
		}
		col, err := tx.FindCollectionByNameOrId(depreciationEntries)
		if err != nil {
			return err
		}
		for _, period := range slices.Sorted(maps.Keys(due)) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.saveDepreciationDraft(tx, tenant, col, period, due[period]); err != nil {
				return err
			}
		}
		return nil
	})
}

func depreciationCoverage(tx core.App, companyID string) (map[string]bool, error) {
	var keys []string
	err := tx.DB().NewQuery(`
		SELECT 'asset_dep:' || asset || ':' || substr(period, 1, 7) FROM asset_depreciation_entries WHERE company = {:company}
		UNION ALL
		SELECT source_external_id FROM journal_entries
			WHERE company = {:company} AND substr(source_external_id, 1, 10) = 'asset_dep:'
	`).Bind(dbx.Params{"company": companyID}).Column(&keys)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(keys))
	for _, key := range keys {
		out[key] = true
	}
	return out, nil
}

func planDepreciation(tx core.App, company, asset *core.Record, today string, covered map[string]bool, due map[string][]depreciationItem) error {
	net := int64(asset.GetFloat("cost_cents")) - int64(asset.GetFloat("salvage_value_cents"))
	expenseID := asset.GetString("depreciation_expense_account")
	accumID := asset.GetString("accum_depreciation_account")
	if net <= 0 || expenseID == "" || accumID == "" {
		return nil
	}
	inService, err := time.Parse(time.DateOnly, asset.GetString("in_service_date"))
	if err != nil {
		return err
	}
	expense, err := tx.FindRecordById(CollectionAccounts, expenseID)
	if err != nil {
		return err
	}
	accum, err := tx.FindRecordById(CollectionAccounts, accumID)
	if err != nil {
		return err
	}
	first := time.Date(inService.Year(), inService.Month(), 1, 0, 0, 0, 0, time.UTC)
	disposed := asset.GetString("disposed_at")
	life := int64(asset.GetInt("useful_life_months"))
	base := net / life
	lock := company.GetString("lock_date")
	memo := asset.GetString("asset_no") + " — " + asset.GetString("name")
	uncovered := 0
	for month := int64(0); month < life; month++ {
		start := first.AddDate(0, int(month), 0)
		period := start.Format(time.DateOnly)
		end := start.AddDate(0, 1, -1).Format(time.DateOnly)
		if end >= today || (disposed != "" && period[:7] >= disposed[:7]) {
			break
		}
		if end <= lock || covered["asset_dep:"+asset.Id+":"+period[:7]] {
			continue
		}
		amount := base
		if month == life-1 {
			amount = net - base*(life-1)
		}
		if amount == 0 {
			continue
		}
		if uncovered == 60 {
			break
		}
		uncovered++
		due[period] = append(due[period], depreciationItem{asset.Id, amount,
			LineInput{AccountID: int64(expense.GetFloat("public_id")), DebitCents: Cents(amount), Memo: memo},
			LineInput{AccountID: int64(accum.GetFloat("public_id")), CreditCents: Cents(amount), Memo: memo}})
	}
	return nil
}

func (s *Service) saveDepreciationDraft(tx core.App, tenant *access.AuthorizedTenant, col *core.Collection, period string, items []depreciationItem) error {
	start, err := time.Parse(time.DateOnly, period)
	if err != nil {
		return err
	}
	lines := make([]LineInput, 0, 2*len(items))
	for _, item := range items {
		lines = append(lines, item.expense, item.accum)
	}
	draft, err := s.handleCreateDraft(tx, tenant, Command{
		Action: ActionCreateDraft, Date: start.AddDate(0, 1, -1).Format(time.DateOnly),
		Memo: "Monthly depreciation — " + start.Format("January 2006"), Lines: lines,
	}, time.Now().UTC())
	if err != nil {
		return err
	}
	entry, err := findCompanyRecordByPublicID(tx, CollectionJournalEntries, tenant.Company.Id, draft.EntryID)
	if err != nil {
		return err
	}
	for _, item := range items {
		rec := core.NewRecord(col)
		rec.Set("company", tenant.Company.Id)
		rec.Set("asset", item.assetID)
		rec.Set("journal_entry", entry.Id)
		rec.Set("period", period)
		rec.Set("amount_cents", item.amount)
		if err := tx.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func generatedDepreciationEntry(tx core.App, companyID string, assetID, period string) (*core.Record, error) {
	return tx.FindFirstRecordByFilter(depreciationEntries,
		"company = {:company} && asset = {:asset} && period = {:period}",
		dbx.Params{"company": companyID, "asset": assetID, "period": strings.TrimSpace(period) + "-01"})
}
