package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// AssetCategoryInput creates a fixed asset category.
type AssetCategoryInput struct {
	Name                       string `json:"name"`
	AssetAccountID             int64  `json:"asset_account_id,omitempty"`
	AccumDepreciationAccountID int64  `json:"accum_depreciation_account_id,omitempty"`
	DepreciationExpenseAcctID  int64  `json:"depreciation_expense_account_id,omitempty"`
	DefaultUsefulLifeMonths    int    `json:"default_useful_life_months"`
}

// AssetCategoryResult is one fixed asset category projection.
type AssetCategoryResult struct {
	ID                         int64  `json:"id"`
	Name                       string `json:"name"`
	AssetAccountID             int64  `json:"asset_account_id,omitempty"`
	AccumDepreciationAccountID int64  `json:"accum_depreciation_account_id,omitempty"`
	DepreciationExpenseAcctID  int64  `json:"depreciation_expense_account_id,omitempty"`
	DefaultUsefulLifeMonths    int    `json:"default_useful_life_months"`
}

// AssetInput creates a fixed asset record.
type AssetInput struct {
	ID                         int64  `json:"id,omitempty"`
	AssetCategoryID            int64  `json:"asset_category_id,omitempty"`
	AssetNo                    string `json:"asset_no"`
	Name                       string `json:"name"`
	Description                string `json:"description"`
	SerialNumber               string `json:"serial_number"`
	Location                   string `json:"location"`
	AssetAccountID             int64  `json:"asset_account_id"`
	AccumDepreciationAccountID int64  `json:"accum_depreciation_account_id"`
	DepreciationExpenseAcctID  int64  `json:"depreciation_expense_account_id"`
	AcquiredDate               string `json:"acquired_date"`
	InServiceDate              string `json:"in_service_date"`
	CostCents                  Cents  `json:"cost_cents"`
	SalvageValueCents          Cents  `json:"salvage_value_cents"`
	UsefulLifeMonths           int    `json:"useful_life_months"`
	AutoDepreciate             bool   `json:"auto_depreciate"`
	Status                     string `json:"status,omitempty"`
	DisposedAt                 string `json:"disposed_at,omitempty"`
	DisposalNotes              string `json:"disposal_notes,omitempty"`
	Notes                      string `json:"notes,omitempty"`
	IsActive                   *bool  `json:"is_active,omitempty"`
	SourceLineType             string `json:"source_line_type,omitempty"`
	SourceLineID               int64  `json:"source_line_id,omitempty"`
}

// AssetResult is one fixed asset projection.
type AssetResult struct {
	SourceType                   string `json:"source_type,omitempty"`
	SourceID                     int64  `json:"source_id,omitempty"`
	ID                           int64  `json:"id"`
	RecordID                     string `json:"record_id,omitempty"`
	AssetCategoryID              int64  `json:"asset_category_id,omitempty"`
	AssetNo                      string `json:"asset_no"`
	Name                         string `json:"name"`
	Description                  string `json:"description"`
	SerialNumber                 string `json:"serial_number"`
	Location                     string `json:"location"`
	AssetAccountID               int64  `json:"asset_account_id"`
	AccumDepreciationAccountID   int64  `json:"accum_depreciation_account_id"`
	DepreciationExpenseAccountID int64  `json:"depreciation_expense_account_id"`
	AcquiredDate                 string `json:"acquired_date"`
	InServiceDate                string `json:"in_service_date"`
	CostCents                    Cents  `json:"cost_cents"`
	SalvageValueCents            Cents  `json:"salvage_value_cents"`
	UsefulLifeMonths             int    `json:"useful_life_months"`
	AutoDepreciate               bool   `json:"auto_depreciate"`
	AccumulatedDepreciationCents Cents  `json:"accumulated_depreciation_cents"`
	NetBookValueCents            Cents  `json:"net_book_value_cents"`
	Status                       string `json:"status"`
	DisposedAt                   string `json:"disposed_at"`
	DisposalNotes                string `json:"disposal_notes"`
	Notes                        string `json:"notes"`
	IsActive                     bool   `json:"is_active"`
	Updated                      string `json:"updated"`
}

// AssetDepreciationResult reports the result of monthly straight-line depreciation.
type AssetDepreciationResult struct {
	Asset          AssetResult `json:"asset"`
	Period         string      `json:"period"`
	AmountCents    Cents       `json:"amount_cents"`
	JournalEntryID int64       `json:"journal_entry_id,omitempty"`
	AlreadyPosted  bool        `json:"already_posted"`
}

// AssetDisposalInput disposes an active or fully depreciated fixed asset.
type AssetDisposalInput struct {
	DisposalDate      string `json:"disposal_date"`
	ProceedsCents     Cents  `json:"proceeds_cents"`
	ProceedsAccountID int64  `json:"proceeds_account_id,omitempty"`
	GainLossAccountID int64  `json:"gain_loss_account_id"`
	Memo              string `json:"memo"`
}

// AssetDisposalResult reports the disposal journal and realized gain/loss.
type AssetDisposalResult struct {
	Asset          AssetResult `json:"asset"`
	GainLossCents  Cents       `json:"gain_loss_cents"`
	JournalEntryID int64       `json:"journal_entry_id"`
}

// SaveAssetCategory creates a fixed asset category.
func (s *Service) SaveAssetCategory(ctx context.Context, actor *access.Principal, companyID string, input AssetCategoryInput) (AssetCategoryResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AssetCategoryResult{}, access.ErrInvalidActor
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 255 || input.DefaultUsefulLifeMonths < 0 || input.DefaultUsefulLifeMonths > 1200 {
		return AssetCategoryResult{}, fmt.Errorf("%w: invalid asset category fields", ErrInvalidDocument)
	}
	var out AssetCategoryResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, catalogWriteAuthOptions(actor, postingAuthOptions))
		if err != nil {
			return err
		}
		existing, err := findAssetCategory(txApp, tenant.Company.Id, name)
		if err != nil {
			return err
		}
		if existing != nil {
			return fmt.Errorf("%w: asset category name is already in use", ErrInvalidDocument)
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionAssetCategories)
		if err != nil {
			return err
		}
		pubID, err := NextSequence(txApp, quickBooksAssetCategorySeqScope)
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("name", name)
		rec.Set("is_active", true)
		rec.Set("default_useful_life_months", input.DefaultUsefulLifeMonths)
		for field, accPub := range map[string]int64{
			"asset_account":                input.AssetAccountID,
			"accum_depreciation_account":   input.AccumDepreciationAccountID,
			"depreciation_expense_account": input.DepreciationExpenseAcctID,
		} {
			if accPub > 0 {
				acc, err := findCompanyAccount(txApp, tenant.Company.Id, accPub)
				if err != nil || acc == nil {
					return fmt.Errorf("%w: account %d not found", ErrInvalidDocument, accPub)
				}
				rec.Set(field, acc.Id)
			}
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		out = AssetCategoryResult{
			ID:                         pubID,
			Name:                       name,
			AssetAccountID:             input.AssetAccountID,
			AccumDepreciationAccountID: input.AccumDepreciationAccountID,
			DepreciationExpenseAcctID:  input.DepreciationExpenseAcctID,
			DefaultUsefulLifeMonths:    input.DefaultUsefulLifeMonths,
		}
		return nil
	})
	if txErr != nil {
		return AssetCategoryResult{}, txErr
	}
	return out, nil
}

// SaveAsset creates a fixed asset (ID==0) or updates one (ID>0) in the
// company register. Laravel's asset form edits the register record directly;
// accumulated depreciation is never rewritten here.
func (s *Service) SaveAsset(ctx context.Context, actor *access.Principal, companyID string, input AssetInput) (AssetResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AssetResult{}, access.ErrInvalidActor
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || input.CostCents <= 0 || input.SalvageValueCents < 0 || input.SalvageValueCents > input.CostCents {
		return AssetResult{}, fmt.Errorf("%w: invalid fixed asset name, cost, or salvage value", ErrInvalidDocument)
	}
	status := strings.TrimSpace(input.Status)
	if status == "" || status == "active" || status == "fully_depreciated" {
		status = "in-service"
	}
	switch status {
	case "in-service", "disposed", "sold", "lost":
	default:
		return AssetResult{}, fmt.Errorf("%w: invalid asset status", ErrInvalidDocument)
	}
	disposedAt := strings.TrimSpace(input.DisposedAt)
	if (status == "disposed" || status == "sold" || status == "lost") && disposedAt == "" {
		return AssetResult{}, fmt.Errorf("%w: a disposed asset needs a disposal date", ErrInvalidDocument)
	}
	if disposedAt != "" {
		if _, err := ParseDateOnly(disposedAt); err != nil {
			return AssetResult{}, fmt.Errorf("%w: invalid disposed_at", ErrInvalidDocument)
		}
	}
	if input.AutoDepreciate {
		if input.UsefulLifeMonths < 1 || input.UsefulLifeMonths > 1200 {
			return AssetResult{}, fmt.Errorf("%w: automatic depreciation needs a useful life between 1 and 1200 months", ErrInvalidDocument)
		}
		if strings.TrimSpace(input.InServiceDate) == "" {
			return AssetResult{}, fmt.Errorf("%w: automatic depreciation needs an in-service date", ErrInvalidDocument)
		}
	} else if input.UsefulLifeMonths < 0 || input.UsefulLifeMonths > 1200 {
		return AssetResult{}, fmt.Errorf("%w: useful_life_months must be between 0 and 1200", ErrInvalidDocument)
	}
	acqDate, err := ParseDateOnly(strings.TrimSpace(input.AcquiredDate))
	if err != nil {
		return AssetResult{}, fmt.Errorf("%w: invalid acquired_date", ErrInvalidDocument)
	}
	inSvcStr := strings.TrimSpace(input.InServiceDate)
	if inSvcStr != "" {
		if _, err := ParseDateOnly(inSvcStr); err != nil {
			return AssetResult{}, fmt.Errorf("%w: invalid in_service_date", ErrInvalidDocument)
		}
	}

	var out AssetResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		var rec *core.Record
		if input.ID > 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionAssets, tenant.Company.Id, input.ID)
			if err != nil || isRecordSoftDeleted(rec) {
				return ErrDocumentNotFound
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionAssets)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, quickBooksAssetSeqScope)
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("accumulated_depreciation_cents", 0)
		}
		if input.SourceLineType != "" || input.SourceLineID != 0 {
			if input.ID != 0 || input.SourceLineID <= 0 {
				return ErrInvalidDocument
			}
			source, err := ResolveAssetSource(ctx, txApp, tenant.Company.Id, input.SourceLineType, input.SourceLineID)
			if err != nil {
				return err
			}
			rec.Set("source_type", source.SourceType)
			rec.Set("source_id", source.SourceID)
		}
		assetAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.AssetAccountID)
		if err != nil || assetAcc == nil {
			return fmt.Errorf("%w: asset_account %d not found", ErrInvalidDocument, input.AssetAccountID)
		}
		if assetAcc.GetString("subtype") != "fixed_asset" {
			return fmt.Errorf("%w: asset_account must be a fixed-asset account", ErrInvalidDocument)
		}
		accumRecordID := rec.GetString("accum_depreciation_account")
		expenseRecordID := rec.GetString("depreciation_expense_account")
		if input.AccumDepreciationAccountID > 0 {
			accumAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.AccumDepreciationAccountID)
			if err != nil || accumAcc == nil {
				return fmt.Errorf("%w: accum_depreciation_account %d not found", ErrInvalidDocument, input.AccumDepreciationAccountID)
			}
			accumRecordID = accumAcc.Id
		}
		if input.DepreciationExpenseAcctID > 0 {
			expAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.DepreciationExpenseAcctID)
			if err != nil || expAcc == nil {
				return fmt.Errorf("%w: depreciation_expense_account %d not found", ErrInvalidDocument, input.DepreciationExpenseAcctID)
			}
			expenseRecordID = expAcc.Id
		}
		if input.AutoDepreciate && (accumRecordID == "" || expenseRecordID == "") {
			return fmt.Errorf("%w: automatic depreciation needs accumulated depreciation and expense accounts", ErrInvalidDocument)
		}

		assetNo := strings.TrimSpace(input.AssetNo)
		if assetNo == "" {
			if input.ID > 0 {
				assetNo = rec.GetString("asset_no")
			} else {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":asset_no")
				if err != nil {
					return err
				}
				assetNo = fmt.Sprintf("FA-%06d", seq)
			}
		}
		if input.AssetCategoryID > 0 {
			cat, err := findCompanyRecordByPublicID(txApp, CollectionAssetCategories, tenant.Company.Id, input.AssetCategoryID)
			if err != nil {
				return fmt.Errorf("%w: asset category %d not found", ErrInvalidDocument, input.AssetCategoryID)
			}
			rec.Set("asset_category", cat.Id)
		}
		rec.Set("asset_no", assetNo)
		rec.Set("name", name)
		rec.Set("description", strings.TrimSpace(input.Description))
		rec.Set("serial_number", strings.TrimSpace(input.SerialNumber))
		rec.Set("location", strings.TrimSpace(input.Location))
		rec.Set("asset_account", assetAcc.Id)
		rec.Set("accum_depreciation_account", accumRecordID)
		rec.Set("depreciation_expense_account", expenseRecordID)
		rec.Set("acquired_date", string(acqDate))
		rec.Set("in_service_date", inSvcStr)
		rec.Set("cost_cents", int64(input.CostCents))
		rec.Set("salvage_value_cents", int64(input.SalvageValueCents))
		rec.Set("useful_life_months", input.UsefulLifeMonths)
		rec.Set("auto_depreciate", input.AutoDepreciate)
		rec.Set("status", status)
		rec.Set("disposed_at", disposedAt)
		rec.Set("disposal_notes", strings.TrimSpace(input.DisposalNotes))
		rec.Set("notes", strings.TrimSpace(input.Notes))
		if input.IsActive != nil {
			rec.Set("is_active", *input.IsActive)
		} else if input.ID == 0 {
			rec.Set("is_active", true)
		}
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: asset_no %q already exists", ErrDocumentConflict, assetNo)
			}
			return err
		}
		out = projectAssetRecord(txApp, rec)
		return nil
	})
	if txErr != nil {
		return AssetResult{}, txErr
	}
	return out, nil
}

// GetAsset returns one company asset projection for the staff detail/edit
// screen.
func (s *Service) GetAsset(ctx context.Context, actor *access.Principal, companyID string, assetPublicID int64) (AssetResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AssetResult{}, access.ErrInvalidActor
	}
	var out AssetResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		record, err := findCompanyRecordByPublicID(txApp, CollectionAssets, tenant.Company.Id, assetPublicID)
		if err != nil || isRecordSoftDeleted(record) {
			return ErrDocumentNotFound
		}
		out = projectAssetRecord(txApp, record)
		return nil
	})
	if err != nil {
		return AssetResult{}, err
	}
	return out, nil
}

// PostAssetDepreciation posts idempotent straight-line monthly book
// depreciation for one asset in period YYYY-MM (posted on the last calendar day
// of that month). Re-running for the same asset-month returns AlreadyPosted=true
// with zero duplicate postings.
func (s *Service) PostAssetDepreciation(ctx context.Context, actor *access.Principal, companyID string, assetPublicID int64, periodYYYYMM string) (AssetDepreciationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AssetDepreciationResult{}, access.ErrInvalidActor
	}
	period := strings.TrimSpace(periodYYYYMM)
	monthStart, err := time.Parse("2006-01", period)
	if err != nil {
		return AssetDepreciationResult{}, fmt.Errorf("%w: period must be YYYY-MM", ErrInvalidDocument)
	}
	monthEnd := monthStart.AddDate(0, 1, -1)
	entryDate, err := ParseDateOnly(monthEnd.Format("2006-01-02"))
	if err != nil {
		return AssetDepreciationResult{}, err
	}

	var out AssetDepreciationResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		if err := enforceCompanyLockDate(tenant.Company, entryDate); err != nil {
			return err
		}
		asset, err := findCompanyRecordByPublicID(txApp, CollectionAssets, tenant.Company.Id, assetPublicID)
		if err != nil {
			return err
		}
		if asset.GetString("deleted_at") != "" {
			return ErrDocumentNotFound
		}
		switch asset.GetString("status") {
		case "disposed", "sold", "lost":
			return fmt.Errorf("%w: retired asset cannot be depreciated", ErrDocumentConflict)
		}

		if _, err := generatedDepreciationEntry(txApp, tenant.Company.Id, asset.Id, period); err == nil {
			return fmt.Errorf("%w: review the generated depreciation journal for this asset and month", ErrDocumentConflict)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Asset-month idempotency via source_external_id = "asset_dep:<assetRecID>:<YYYY-MM>".
		depKey := "asset_dep:" + asset.Id + ":" + period
		existingJE, _ := txApp.FindFirstRecordByFilter(
			CollectionJournalEntries,
			"company = {:company} && source_external_id = {:key}",
			dbx.Params{"company": tenant.Company.Id, "key": depKey},
		)
		if existingJE != nil {
			out = AssetDepreciationResult{
				Asset:          projectAssetRecord(txApp, asset),
				Period:         period,
				JournalEntryID: int64(existingJE.GetFloat("public_id")),
				AlreadyPosted:  true,
			}
			return nil
		}

		cost := int64(asset.GetFloat("cost_cents"))
		salvage := int64(asset.GetFloat("salvage_value_cents"))
		accum := int64(asset.GetFloat("accumulated_depreciation_cents"))
		life := int64(asset.GetInt("useful_life_months"))
		remaining := (cost - salvage) - accum
		if remaining <= 0 || life <= 0 {
			return fmt.Errorf("%w: asset %s is already fully depreciated", ErrDocumentConflict, asset.GetString("asset_no"))
		}

		// Exact half-up monthly straight-line depreciation capped at remaining depreciable base.
		depreciable := cost - salvage
		monthly := (depreciable + life/2) / life
		if monthly > remaining {
			monthly = remaining
		}
		if monthly <= 0 {
			monthly = remaining
		}

		expAcc, err := txApp.FindRecordById(CollectionAccounts, asset.GetString("depreciation_expense_account"))
		if err != nil {
			return fmt.Errorf("%w: depreciation_expense_account missing", ErrInvalidDocument)
		}
		accumAcc, err := txApp.FindRecordById(CollectionAccounts, asset.GetString("accum_depreciation_account"))
		if err != nil {
			return fmt.Errorf("%w: accum_depreciation_account missing", ErrInvalidDocument)
		}

		nowUTC := time.Now().UTC()
		jLines := []subledgerJournalLine{
			{account: expAcc, debit: monthly, memo: fmt.Sprintf("Depreciation %s (%s)", asset.GetString("asset_no"), period)},
			{account: accumAcc, credit: monthly, memo: fmt.Sprintf("Accumulated depreciation %s (%s)", asset.GetString("asset_no"), period)},
		}
		jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, entryDate, fmt.Sprintf("Depreciation %s — %s", asset.GetString("asset_no"), period), "", "", jLines, nowUTC)
		if err != nil {
			return err
		}
		jeRec.Set("source_external_id", depKey)
		if err := txApp.Save(jeRec); err != nil {
			return err
		}

		newAccum := accum + monthly
		asset.Set("accumulated_depreciation_cents", newAccum)
		if err := txApp.Save(asset); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "asset.depreciated", "asset", asset.Id, map[string]any{
			"asset_no":     asset.GetString("asset_no"),
			"period":       period,
			"amount_cents": monthly,
			"journal_id":   jePubID,
		}); err != nil {
			return err
		}
		out = AssetDepreciationResult{
			Asset:          projectAssetRecord(txApp, asset),
			Period:         period,
			AmountCents:    Cents(monthly),
			JournalEntryID: jePubID,
		}
		return nil
	})
	if txErr != nil {
		return AssetDepreciationResult{}, txErr
	}
	return out, nil
}

// DisposeAsset disposes a fixed asset, removing its cost & accumulated
// depreciation, recording optional proceeds, and recognizing realized gain/loss.
func (s *Service) DisposeAsset(ctx context.Context, actor *access.Principal, companyID string, assetPublicID int64, input AssetDisposalInput) (AssetDisposalResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AssetDisposalResult{}, access.ErrInvalidActor
	}
	dispDate, err := ParseDateOnly(strings.TrimSpace(input.DisposalDate))
	if err != nil {
		return AssetDisposalResult{}, fmt.Errorf("%w: invalid disposal_date", ErrInvalidDocument)
	}
	if input.ProceedsCents < 0 {
		return AssetDisposalResult{}, fmt.Errorf("%w: proceeds_cents cannot be negative", ErrInvalidDocument)
	}

	var out AssetDisposalResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
		if err != nil {
			return err
		}
		if err := enforceCompanyLockDate(tenant.Company, dispDate); err != nil {
			return err
		}
		asset, err := findCompanyRecordByPublicID(txApp, CollectionAssets, tenant.Company.Id, assetPublicID)
		if err != nil {
			return err
		}
		if asset.GetString("deleted_at") != "" {
			return ErrDocumentNotFound
		}
		switch asset.GetString("status") {
		case "disposed", "sold", "lost":
			return fmt.Errorf("%w: retired asset cannot be disposed", ErrDocumentConflict)
		}

		cost := int64(asset.GetFloat("cost_cents"))
		accum := int64(asset.GetFloat("accumulated_depreciation_cents"))
		nbv := cost - accum
		proceeds := int64(input.ProceedsCents)
		gainLoss := proceeds - nbv // >0 gain (credit), <0 loss (debit)

		assetAcc, err := txApp.FindRecordById(CollectionAccounts, asset.GetString("asset_account"))
		if err != nil {
			return fmt.Errorf("%w: asset_account missing", ErrInvalidDocument)
		}
		jLines := make([]subledgerJournalLine, 0, 4)
		if proceeds > 0 {
			procAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.ProceedsAccountID)
			if err != nil || procAcc == nil {
				return fmt.Errorf("%w: proceeds_account_id required when proceeds > 0", ErrInvalidDocument)
			}
			jLines = append(jLines, subledgerJournalLine{account: procAcc, debit: proceeds, memo: "Asset disposal proceeds"})
		}
		if accum > 0 {
			accumAcc, err := txApp.FindRecordById(CollectionAccounts, asset.GetString("accum_depreciation_account"))
			if err != nil {
				return fmt.Errorf("%w: accum_depreciation_account missing", ErrInvalidDocument)
			}
			jLines = append(jLines, subledgerJournalLine{account: accumAcc, debit: accum, memo: "Remove accumulated depreciation"})
		}
		jLines = append(jLines, subledgerJournalLine{account: assetAcc, credit: cost, memo: "Remove asset cost " + asset.GetString("asset_no")})
		if gainLoss != 0 {
			glAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.GainLossAccountID)
			if err != nil || glAcc == nil {
				return fmt.Errorf("%w: gain_loss_account_id required when disposal realizes gain or loss", ErrInvalidDocument)
			}
			if gainLoss > 0 {
				jLines = append(jLines, subledgerJournalLine{account: glAcc, credit: gainLoss, memo: "Gain on disposal"})
			} else {
				jLines = append(jLines, subledgerJournalLine{account: glAcc, debit: -gainLoss, memo: "Loss on disposal"})
			}
		}

		memo := strings.TrimSpace(input.Memo)
		if memo == "" {
			memo = "Dispose asset " + asset.GetString("asset_no")
		}
		nowUTC := time.Now().UTC()
		_, jePubID, err := postSubledgerJournalInTx(txApp, tenant, dispDate, memo, "", "", jLines, nowUTC)
		if err != nil {
			return err
		}
		asset.Set("status", "disposed")
		asset.Set("disposed_at", string(dispDate))
		if err := txApp.Save(asset); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "asset.disposed", "asset", asset.Id, map[string]any{
			"asset_no":        asset.GetString("asset_no"),
			"proceeds_cents":  proceeds,
			"gain_loss_cents": gainLoss,
			"journal_id":      jePubID,
		}); err != nil {
			return err
		}
		out = AssetDisposalResult{
			Asset:          projectAssetRecord(txApp, asset),
			GainLossCents:  Cents(gainLoss),
			JournalEntryID: jePubID,
		}
		return nil
	})
	if txErr != nil {
		return AssetDisposalResult{}, txErr
	}
	return out, nil
}

func projectAssetRecord(txApp core.App, rec *core.Record) AssetResult {
	cost := int64(rec.GetFloat("cost_cents"))
	accum := int64(rec.GetFloat("accumulated_depreciation_cents"))
	return AssetResult{
		SourceType:                   rec.GetString("source_type"),
		SourceID:                     rec.GetInt64("source_id"),
		ID:                           int64(rec.GetFloat("public_id")),
		RecordID:                     rec.Id,
		AssetCategoryID:              lookupRecordPublicID(txApp, CollectionAssetCategories, rec.GetString("asset_category")),
		AssetNo:                      rec.GetString("asset_no"),
		Name:                         rec.GetString("name"),
		Description:                  rec.GetString("description"),
		SerialNumber:                 rec.GetString("serial_number"),
		Location:                     rec.GetString("location"),
		AssetAccountID:               lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("asset_account")),
		AccumDepreciationAccountID:   lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("accum_depreciation_account")),
		DepreciationExpenseAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("depreciation_expense_account")),
		AcquiredDate:                 rec.GetString("acquired_date"),
		InServiceDate:                rec.GetString("in_service_date"),
		CostCents:                    Cents(cost),
		SalvageValueCents:            Cents(int64(rec.GetFloat("salvage_value_cents"))),
		UsefulLifeMonths:             rec.GetInt("useful_life_months"),
		AutoDepreciate:               rec.GetBool("auto_depreciate"),
		AccumulatedDepreciationCents: Cents(accum),
		NetBookValueCents:            Cents(cost - accum),
		Status:                       rec.GetString("status"),
		DisposedAt:                   rec.GetString("disposed_at"),
		DisposalNotes:                rec.GetString("disposal_notes"),
		Notes:                        rec.GetString("notes"),
		IsActive:                     rec.GetBool("is_active"),
		Updated:                      rec.GetString("updated"),
	}
}
