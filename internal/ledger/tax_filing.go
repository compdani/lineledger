package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

type FilingAdjustment struct {
	ID          int64  `json:"id,omitempty"`
	Kind        string `json:"kind"`
	AccountID   int64  `json:"account_id"`
	AmountCents Cents  `json:"amount_cents"`
	Memo        string `json:"memo"`
}

type FilingInput struct {
	TaxAgencyID     int64               `json:"tax_agency_id"`
	TaxReturnNo     string              `json:"tax_return_no"`
	PeriodStart     string              `json:"period_start"`
	PeriodEnd       string              `json:"period_end"`
	FilingReference string              `json:"filing_reference"`
	Notes           string              `json:"notes"`
	Excluded        *[]int64            `json:"excluded_journal_line_ids"`
	Adjustments     *[]FilingAdjustment `json:"adjustments"`
}

type FilingLine struct {
	ID          int64  `json:"id" db:"journal_line_id"`
	Bucket      string `json:"bucket" db:"-"`
	AmountCents Cents  `json:"amount_cents" db:"-"`
	EntryNo     string `json:"entry_no" db:"entry_no"`
	EntryDate   string `json:"entry_date" db:"entry_date"`
	EntryID     int64  `json:"journal_entry_id" db:"entry_id"`
	LineID      int64  `json:"journal_line_id" db:"-"`
	SourceType  string `json:"source_type" db:"source_kind"`
	SourceID    *int64 `json:"source_id" db:"source_id"`
	DocLabel    string `json:"doc_label" db:"-"`
	IsReversal  bool   `json:"is_reversal" db:"is_reversal"`
	// Excluded marks an on-return line the filer unchecked. Excluded lines are
	// listed with the draft (so they can be restored) but do not affect totals.
	Excluded bool `json:"excluded,omitempty" db:"-"`
}

type TaxFiling struct {
	ID int64 `json:"id"`
	// RecordID is the edit-lease handle. Only the staff pages fill it.
	RecordID        string              `json:"record_id,omitempty"`
	TaxReturnNo     string              `json:"tax_return_no"`
	TaxAgencyID     int64               `json:"tax_agency_id"`
	PeriodStart     string              `json:"period_start"`
	PeriodEnd       string              `json:"period_end"`
	Status          string              `json:"status"`
	Collected       Cents               `json:"collected_cents"`
	Paid            Cents               `json:"paid_cents"`
	Other           Cents               `json:"other_adjustments_cents"`
	Net             Cents               `json:"net_cents"`
	JournalEntryID  *int64              `json:"adjustment_journal_entry_id"`
	Reconciliation  map[string]Cents    `json:"reconciliation"`
	FilingReference *string             `json:"filing_reference"`
	Notes           *string             `json:"notes"`
	FiledAt         *string             `json:"filed_at"`
	VoidedAt        *string             `json:"voided_at"`
	VoidReason      *string             `json:"void_reason"`
	Lines           *[]FilingLine       `json:"lines,omitempty"`
	LedgerOnlyLines []FilingLine        `json:"ledger_only_lines,omitempty"`
	Adjustments     *[]FilingAdjustment `json:"adjustments,omitempty"`
}

type TaxFilingDifference struct{ Difference Cents }

func (e *TaxFilingDifference) Error() string {
	return fmt.Sprintf("The return differs from the tax payable account by %s.", formatCentsDecimal(int64(e.Difference)))
}

var taxFilingAuth = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff, access.ActorAPIKey},
	AllSections:      []auth.Section{auth.SectionReports},
	RequiredScopes:   []string{"tax-returns:write"},
}

func (s *Service) SaveTaxFiling(ctx context.Context, actor *access.Principal, company string, id int64, input FilingInput) (TaxFiling, error) {
	return s.mutateTaxFiling(ctx, actor, company, id, "save", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) error {
		start, end, err := parseTaxPeriod(input.PeriodStart, input.PeriodEnd)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(input.Notes) > 2000 || utf8.RuneCountInString(input.FilingReference) > 120 {
			return fmt.Errorf("%w: tax return notes or filing reference is too long", ErrInvalidDocument)
		}
		agency, _, err := filingAgency(tx, company, input.TaxAgencyID)
		if err != nil {
			return err
		}
		if record.IsNew() {
			number := strings.TrimSpace(input.TaxReturnNo)
			if utf8.RuneCountInString(number) > maxEntryNoRunes {
				return fmt.Errorf("%w: tax return number is too long", ErrInvalidDocument)
			}
			if number == "" {
				n, err := NextSequence(tx, "company:"+company+":tax_return_no")
				if err != nil {
					return err
				}
				number = fmt.Sprintf("TR-%06d", n)
			}
			record.Set("tax_return_no", number)
		}
		record.Set("tax_agency", agency.Id)
		record.Set("period_start", string(start))
		record.Set("period_end", string(end))
		record.Set("filing_reference", strings.TrimSpace(input.FilingReference))
		record.Set("notes", strings.TrimSpace(input.Notes))
		if input.Adjustments != nil {
			for i, item := range *input.Adjustments {
				item.ID = int64(i + 1)
				(*input.Adjustments)[i] = item
			}
			record.Set("return_adjustments", *input.Adjustments)
		}
		if input.Excluded != nil {
			record.Set("excluded_journal_lines", *input.Excluded)
		}
		if _, _, err = calculateFiling(ctx, tx, tenant, record, nil); err != nil {
			return err
		}
		// Only keep exclusions that name a line currently on the return, so a
		// changed period or agency never leaves orphaned IDs behind.
		if input.Excluded != nil {
			var snapshot []FilingLine
			if err := readFilingJSON(record, "return_line_snapshot", &snapshot); err != nil {
				return err
			}
			visible := make(map[int64]bool, len(snapshot))
			for _, line := range snapshot {
				visible[line.ID] = true
			}
			kept := make([]int64, 0, len(*input.Excluded))
			seen := map[int64]bool{}
			for _, id := range *input.Excluded {
				if visible[id] && !seen[id] {
					seen[id] = true
					kept = append(kept, id)
				}
			}
			snapshot = nil
			record.Set("excluded_journal_lines", kept)
			// Recalculate so the stored totals agree with the cleaned list.
			if _, _, err = calculateFiling(ctx, tx, tenant, record, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// PreviewTaxFiling calculates the live figures for unsaved form input without
// writing anything, mirroring Laravel TaxReturnCalculator::calculate. The
// returned return carries the same line snapshot, adjustments, buckets and
// reconciliation the filed return will store.
func (s *Service) PreviewTaxFiling(ctx context.Context, actor *access.Principal, company string, input FilingInput) (TaxFiling, error) {
	var out TaxFiling
	if s == nil || s.app == nil || s.authorizer == nil {
		return out, access.ErrInvalidActor
	}
	err := s.app.RunInTransaction(func(tx core.App) error {
		opts := taxFilingAuth
		if actor != nil && actor.Kind == access.ActorAPIKey {
			opts.AllSections = nil
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, company, opts)
		if err != nil {
			return err
		}
		start, end, err := parseTaxPeriod(input.PeriodStart, input.PeriodEnd)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(input.Notes) > 2000 || utf8.RuneCountInString(input.FilingReference) > 120 {
			return fmt.Errorf("%w: tax return notes or filing reference is too long", ErrInvalidDocument)
		}
		agency, _, err := filingAgency(tx, company, input.TaxAgencyID)
		if err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(CollectionTaxReturns)
		if err != nil {
			return err
		}
		record := core.NewRecord(col)
		record.Set("company", company)
		record.Set("status", taxReturnPrepared)
		record.Set("tax_agency", agency.Id)
		record.Set("period_start", string(start))
		record.Set("period_end", string(end))
		record.Set("filing_reference", strings.TrimSpace(input.FilingReference))
		record.Set("notes", strings.TrimSpace(input.Notes))
		if input.Adjustments != nil {
			record.Set("return_adjustments", *input.Adjustments)
		}
		if input.Excluded != nil {
			record.Set("excluded_journal_lines", *input.Excluded)
		}
		var ledgerOnly []FilingLine
		reconciliation, _, err := calculateFiling(ctx, tx, tenant, record, &ledgerOnly)
		if err != nil {
			return err
		}
		out, err = ReadTaxFiling(tx, record, true)
		if err != nil {
			return err
		}
		lines := []FilingLine{}
		if err := readFilingJSON(record, "return_line_snapshot", &lines); err != nil {
			return err
		}
		adjustments := []FilingAdjustment{}
		if err := readFilingJSON(record, "return_adjustments", &adjustments); err != nil {
			return err
		}
		out.Lines, out.Adjustments, out.Reconciliation = &lines, &adjustments, reconciliation
		out.LedgerOnlyLines = ledgerOnly
		out.Status = "draft"
		return nil
	})
	return out, err
}

func (s *Service) PostTaxFiling(ctx context.Context, actor *access.Principal, company string, id int64, accepted *Cents) (TaxFiling, error) {
	return s.mutateTaxFiling(ctx, actor, company, id, "file", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) error {
		date := DateOnly(record.GetString("period_end"))
		if err := enforceCompanyLockDate(tenant.Company, date); err != nil {
			return err
		}
		overlap, err := filedReturnOverlaps(tx, company, record.GetString("tax_agency"), record.GetString("period_start"), string(date), record.Id)
		if err != nil {
			return err
		}
		if overlap {
			return ErrTaxPeriodFiled
		}
		reconciliation, lines, err := calculateFiling(ctx, tx, tenant, record, nil)
		if err != nil {
			return err
		}
		if difference := reconciliation["difference_cents"]; difference != 0 && (accepted == nil || *accepted != difference) {
			return &TaxFilingDifference{Difference: difference}
		}
		now := time.Now().UTC()
		if len(lines) > 0 {
			entry, _, _, _, err := postSubledgerJournalWithSourceInTx(tx, tenant, date,
				"Tax return "+record.GetString("tax_return_no")+" adjustments", taxSourceKind, record.Id, id, true, lines, now)
			if err != nil {
				return err
			}
			record.Set("journal_entry", entry.Id)
		}
		reconciliation["accepted_difference_cents"] = reconciliation["difference_cents"]
		record.Set("return_reconciliation", reconciliation)
		record.Set("status", taxReturnFiled)
		record.Set("filed_at", now)
		if staff := staffUserID(tenant.Principal); staff != "" {
			record.Set("filed_by_user", staff)
		}
		return nil
	})
}

func (s *Service) CancelTaxFiling(ctx context.Context, actor *access.Principal, company string, id int64, reason string) (TaxFiling, error) {
	return s.mutateTaxFiling(ctx, actor, company, id, "void", func(tx core.App, tenant *access.AuthorizedTenant, record *core.Record) error {
		now := time.Now().UTC()
		if journal := record.GetString("journal_entry"); journal != "" {
			if err := enforceCompanyLockDate(tenant.Company, DateOnly(record.GetString("period_end"))); err != nil {
				return err
			}
			if _, err := voidSubledgerJournalInTx(tx, tenant, journal, "Void tax return "+record.GetString("tax_return_no"), now); err != nil {
				return err
			}
		}
		if utf8.RuneCountInString(reason) > 2000 {
			return fmt.Errorf("%w: void reason is too long", ErrInvalidDocument)
		}
		record.Set("void_reason", strings.TrimSpace(reason))
		record.Set("voided_at", now)
		record.Set("status", taxReturnVoided)
		return nil
	})
}

func (s *Service) DeleteTaxFiling(ctx context.Context, actor *access.Principal, company string, id int64) error {
	_, err := s.mutateTaxFiling(ctx, actor, company, id, "delete", func(tx core.App, _ *access.AuthorizedTenant, record *core.Record) error {
		return tx.Delete(record)
	})
	return err
}

func (s *Service) mutateTaxFiling(ctx context.Context, actor *access.Principal, company string, id int64, action string, mutate func(core.App, *access.AuthorizedTenant, *core.Record) error) (TaxFiling, error) {
	var result TaxFiling
	err := s.runTaxTx(ctx, "tax return "+action, func(tx core.App) error {
		opts := taxFilingAuth
		if actor != nil && actor.Kind == access.ActorAPIKey {
			opts.AllSections = nil
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, company, opts)
		if err != nil {
			return err
		}
		var record *core.Record
		if id == 0 && action == "save" {
			col, err := tx.FindCollectionByNameOrId(CollectionTaxReturns)
			if err != nil {
				return err
			}
			number, err := NextSequence(tx, taxReturnSeqScope)
			if err != nil {
				return err
			}
			record = core.NewRecord(col)
			record.Set("public_id", number)
			record.Set("company", company)
			record.Set("status", taxReturnPrepared)
		} else {
			record, err = findCompanyRecordByPublicID(tx, CollectionTaxReturns, company, id)
			if err != nil || isRecordSoftDeleted(record) {
				if err != nil {
					return err
				}
				return ErrDocumentNotFound
			}
		}
		expected := taxReturnPrepared
		if action == "void" {
			expected = taxReturnFiled
		}
		if record.GetString("status") != expected {
			return fmt.Errorf("%w: the tax return cannot be changed in its current status", ErrDocumentConflict)
		}
		before, created := record.Fresh(), record.IsNew()
		if err := mutate(tx, tenant, record); err != nil {
			return err
		}
		if action != "delete" {
			if err := tx.Save(record); err != nil {
				if isUniqueConstraintError(err) {
					return fmt.Errorf("%w: tax return number already exists", ErrInvalidDocument)
				}
				return err
			}
			result, err = ReadTaxFiling(tx, record, true)
			if err != nil {
				return err
			}
		}
		switch action {
		case "save":
			return writeObservedSave(tx, tenant, record, before, "tax_return", created)
		case "delete":
			return WriteObservedDeletion(tx, tenant, before, "tax_return")
		}
		payload := map[string]any{"tax_return_no": record.GetString("tax_return_no"), "status": record.GetString("status"), "net_cents": record.GetInt64("net_tax_cents")}
		if action == "filed" {
			payload["journal_entry_id"] = result.JournalEntryID
		}
		return writeDocumentAuditRow(tx, tenant, time.Now().UTC(), "tax_return."+action, auditResourceTaxReturn, record.Id, payload)
	})
	return result, err
}

func ReadTaxFiling(tx core.App, record *core.Record, detail bool) (TaxFiling, error) {
	id := record.GetInt64("public_id")
	status := record.GetString("status")
	switch status {
	case taxReturnPrepared:
		status = "draft"
	case taxReturnVoided:
		status = "void"
	}
	number := record.GetString("tax_return_no")
	if number == "" {
		number = fmt.Sprintf("TR-%06d", id)
	}
	out := TaxFiling{
		ID: id, TaxReturnNo: number, TaxAgencyID: lookupRecordPublicID(tx, CollectionTaxAgencies, record.GetString("tax_agency")),
		PeriodStart: record.GetString("period_start"), PeriodEnd: record.GetString("period_end"), Status: status,
		Collected: Cents(record.GetInt64("sales_tax_cents")), Paid: Cents(record.GetInt64("input_tax_cents")), Other: Cents(record.GetInt64("adjustments_cents")), Net: Cents(record.GetInt64("net_tax_cents")),
		FilingReference: filingNullable(record.GetString("filing_reference")), Notes: filingNullable(record.GetString("notes")),
		VoidReason: filingNullable(record.GetString("void_reason")),
	}
	for key, dest := range map[string]**string{"filed_at": &out.FiledAt, "voided_at": &out.VoidedAt} {
		if stamp := record.GetDateTime(key); !stamp.IsZero() {
			value := stamp.Time().UTC().Format(time.RFC3339)
			*dest = &value
		}
	}
	if journal := lookupRecordPublicID(tx, CollectionJournalEntries, record.GetString("journal_entry")); journal > 0 {
		out.JournalEntryID = &journal
	}
	if err := readFilingJSON(record, "return_reconciliation", &out.Reconciliation); err != nil {
		return out, err
	}
	if detail {
		lines, adjustments := []FilingLine{}, []FilingAdjustment{}
		if status != "draft" {
			if err := readFilingJSON(record, "return_line_snapshot", &lines); err != nil {
				return out, err
			}
			// A filed snapshot is exactly the included lines. The draft form's
			// preview keeps excluded rows flagged so they can be restored.
			included := lines[:0]
			for _, line := range lines {
				if !line.Excluded {
					included = append(included, line)
				}
			}
			lines = included
		}
		if err := readFilingJSON(record, "return_adjustments", &adjustments); err != nil {
			return out, err
		}
		out.Lines, out.Adjustments = &lines, &adjustments
	}
	return out, nil
}

func filingNullable(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func readFilingJSON(record *core.Record, field string, output any) error {
	value := record.GetString(field)
	if value == "" || value == "null" {
		return nil
	}
	return json.Unmarshal([]byte(value), output)
}

func filingAgency(tx core.App, company string, id int64) (*core.Record, *core.Record, error) {
	agency, err := findCompanyRecordByPublicID(tx, CollectionTaxAgencies, company, id)
	if err != nil || isRecordSoftDeleted(agency) {
		return nil, nil, fmt.Errorf("%w: tax agency was not found", ErrInvalidDocument)
	}
	payable, err := tx.FindRecordById(CollectionAccounts, agency.GetString("liability_account"))
	if err != nil || payable.GetString("company") != company || accountDeleted(payable) || !payable.GetBool("is_active") {
		return nil, nil, fmt.Errorf("%w: tax agency needs an active payable account", ErrInvalidDocument)
	}
	return agency, payable, nil
}

func calculateFiling(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, record *core.Record, ledgerOnly *[]FilingLine) (map[string]Cents, []subledgerJournalLine, error) {
	agencyID := record.GetString("tax_agency")
	agency, payable, err := filingAgency(tx, tenant.Company.Id, lookupRecordPublicID(tx, CollectionTaxAgencies, agencyID))
	if err != nil {
		return nil, nil, err
	}
	rows, err := filingLedgerRows(ctx, tx, tenant.Company.Id, agency.Id, payable.Id, record.GetString("period_end"))
	if err != nil {
		return nil, nil, err
	}
	var excluded []int64
	var adjustments []FilingAdjustment
	if err := readFilingJSON(record, "excluded_journal_lines", &excluded); err != nil {
		return nil, nil, err
	}
	if err := readFilingJSON(record, "return_adjustments", &adjustments); err != nil {
		return nil, nil, err
	}
	excludedIDs := make(map[int64]bool, len(excluded))
	for _, id := range excluded {
		excludedIDs[id] = true
	}
	recon := map[string]Cents{}
	for _, key := range []string{"opening_cents", "opening_entries_cents", "payments_cents", "collected_cents", "itc_cents",
		"excluded_cents", "prior_adjustments_cents", "unclassified_cents", "closing_cents", "to_post_cents"} {
		recon[key] = 0
	}
	add := func(key string, amount Cents) error {
		sum, err := recon[key].Add(amount)
		recon[key] = sum
		return err
	}
	snapshot := make([]FilingLine, 0)
	for _, row := range rows {
		effect := row.Credit - row.Debit
		if err := add("closing_cents", effect); err != nil {
			return nil, nil, err
		}
		if row.EntryDate < record.GetString("period_start") {
			if err := add("opening_cents", effect); err != nil {
				return nil, nil, err
			}
			continue
		}
		bucket, key, value := row.classify(effect)
		if (bucket == "collected" || bucket == "paid") && excludedIDs[row.ID] {
			if err := add("excluded_cents", effect); err != nil {
				return nil, nil, err
			}
			// Keep the excluded line in the snapshot, flagged, so an edited
			// draft lists every line in the period (Laravel TaxReturnFigures
			// returnLines includes excluded rows and the form unchecks them).
			line := row.FilingLine
			line.Bucket, line.AmountCents, line.DocLabel = bucket, value, line.EntryNo
			line.LineID = line.ID
			line.Excluded = true
			snapshot = append(snapshot, line)
			continue
		}
		if err := add(key, effect); err != nil {
			return nil, nil, err
		}
		if bucket == "collected" || bucket == "paid" {
			line := row.FilingLine
			line.Bucket, line.AmountCents, line.DocLabel = bucket, value, line.EntryNo
			line.LineID = line.ID
			snapshot = append(snapshot, line)
		} else if ledgerOnly != nil && bucket != "" {
			// Laravel's ledgerOnlyLines holds only the classified payment,
			// adjustment and opening buckets; a line the classifier cannot
			// place (both a debit and a credit) is dropped from its list.
			line := row.FilingLine
			line.LineID, line.Bucket, line.AmountCents = line.ID, bucket, effect
			line.DocLabel = strings.ReplaceAll(line.SourceType, "_", " ")
			*ledgerOnly = append(*ledgerOnly, line)
		}
	}
	collected, paid, other := recon["collected_cents"], -recon["itc_cents"], Cents(0)
	var postings []subledgerJournalLine
	for _, adjustment := range adjustments {
		amount := adjustment.AmountCents
		if amount == 0 || (amount > Cents(MaxSafeCents) || amount < -Cents(MaxSafeCents)) || utf8.RuneCountInString(adjustment.Memo) > 255 {
			return nil, nil, fmt.Errorf("%w: enter a valid nonzero tax adjustment", ErrInvalidDocument)
		}
		account, err := findCompanyAccount(tx, tenant.Company.Id, adjustment.AccountID)
		if err != nil || account == nil || accountDeleted(account) || !account.GetBool("is_active") ||
			!isCompanyHomeCurrency(tenant.Company, account.GetString("currency_code")) {
			return nil, nil, fmt.Errorf("%w: the adjustment account is unavailable", ErrInvalidDocument)
		}
		switch account.GetString("subtype") {
		case "accounts_receivable", "accounts_payable":
			return nil, nil, fmt.Errorf("%w: an adjustment cannot use an AR/AP control account", ErrInvalidDocument)
		}
		effect := amount
		switch adjustment.Kind {
		case "collected":
			collected, err = collected.Add(amount)
		case "paid":
			paid, err = paid.Add(amount)
			effect = -amount
		case "other":
			other, err = other.Add(amount)
		default:
			return nil, nil, fmt.Errorf("%w: invalid adjustment kind", ErrInvalidDocument)
		}
		if err != nil {
			return nil, nil, err
		}
		if account.Id == payable.Id {
			continue
		}
		if err := add("to_post_cents", effect); err != nil {
			return nil, nil, err
		}
		memo := strings.TrimSpace(adjustment.Memo)
		if memo == "" {
			memo = "Tax return " + adjustment.Kind + " adjustment"
		}
		cents := absInt64(int64(effect))
		debit, credit := account, payable
		if effect < 0 {
			debit, credit = credit, debit
		}
		postings = append(postings, subledgerJournalLine{account: debit, debit: cents, memo: memo},
			subledgerJournalLine{account: credit, credit: cents, memo: memo, taxAgency: agency.Id})
		if debit.Id == payable.Id {
			postings[len(postings)-2].taxAgency, postings[len(postings)-1].taxAgency = agency.Id, ""
		}
	}
	net, err := collected.Sub(paid)
	if err != nil {
		return nil, nil, err
	}
	net, err = net.Add(other)
	if err != nil {
		return nil, nil, err
	}
	projected, err := recon["closing_cents"].Add(recon["to_post_cents"])
	if err != nil {
		return nil, nil, err
	}
	difference, err := projected.Sub(net)
	if err != nil {
		return nil, nil, err
	}
	recon["projected_cents"], recon["difference_cents"] = projected, difference
	recon["return_collected_cents"], recon["return_itc_cents"], recon["return_other_cents"], recon["return_net_cents"] = collected, -paid, other, net
	record.Set("sales_tax_cents", int64(collected))
	record.Set("input_tax_cents", int64(paid))
	record.Set("adjustments_cents", int64(other))
	record.Set("net_tax_cents", int64(net))
	record.Set("return_line_snapshot", snapshot)
	return recon, postings, nil
}

type filingLedgerRow struct {
	FilingLine
	Debit      Cents `db:"debit_cents"`
	Credit     Cents `db:"credit_cents"`
	Remittance bool  `db:"remittance"`
}

func (r filingLedgerRow) classify(effect Cents) (bucket, reconciliation string, value Cents) {
	switch {
	case r.SourceType == "tax_return_payment" || r.Remittance:
		return "payment", "payments_cents", -effect
	case r.SourceType == taxSourceKind:
		return "adjustment", "prior_adjustments_cents", effect
	case r.SourceType == "opening_balance":
		return "opening", "opening_entries_cents", effect
	}
	switch r.SourceType {
	case "invoice", "sales_receipt", "credit_memo":
		return "collected", "collected_cents", effect
	case "bill", "cheque", "expense", "vendor_credit":
		return "paid", "itc_cents", -effect
	}
	if r.Credit > 0 && r.Debit == 0 {
		return "collected", "collected_cents", effect
	}
	if r.Debit > 0 && r.Credit == 0 {
		return "paid", "itc_cents", -effect
	}
	return "", "unclassified_cents", 0
}

func filingLedgerRows(ctx context.Context, tx core.App, company, agency, account, end string) ([]filingLedgerRow, error) {
	var rows []filingLedgerRow
	err := tx.DB().NewQuery(`
		SELECT l.public_id AS journal_line_id, e.public_id AS entry_id, e.entry_no, e.entry_date,
		       COALESCE(origin.source_kind,e.source_kind) AS source_kind,
		       CASE WHEN COALESCE(origin.has_source_public_id,e.has_source_public_id) = 1
		            THEN COALESCE(origin.source_public_id,e.source_public_id) END AS source_id,
		       l.debit_cents, l.credit_cents, origin.id IS NOT NULL AS is_reversal,
		       (COALESCE(origin.source_kind,e.source_kind) IN ('','cheque','deposit','expense','qbd_import')
		        AND EXISTS (SELECT 1 FROM journal_lines o JOIN accounts a ON a.id = o.account AND a.company = o.company
		                    WHERE o.journal_entry = COALESCE(origin.id,e.id) AND o.account != {:account}
		                      AND a.subtype IN ('bank','credit_card','undeposited_funds'))
		        AND NOT EXISTS (SELECT 1 FROM journal_lines o JOIN accounts a ON a.id = o.account AND a.company = o.company
		                        WHERE o.journal_entry = COALESCE(origin.id,e.id) AND o.account != {:account}
		                          AND a.subtype NOT IN ('bank','credit_card','undeposited_funds','tax_payable'))) AS remittance
		FROM journal_lines l JOIN journal_entries e ON e.id = l.journal_entry AND e.company = l.company
		LEFT JOIN journal_entries origin ON origin.id = e.reverses_entry AND origin.company = e.company
		WHERE l.company = {:company} AND l.account = {:account} AND l.is_posted = 1 AND e.is_posted = 1
		  AND (l.tax_agency = '' OR l.tax_agency = {:agency}) AND e.entry_date <= {:end}
		ORDER BY e.entry_date, l.public_id
	`).WithContext(ctx).Bind(dbx.Params{"company": company, "agency": agency, "account": account, "end": end}).All(&rows)
	return rows, err
}
