package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

// In the opening balances mode the Open invoices and Open bills steps can
// create the backup's open items directly: each open document becomes an
// opening-balance invoice or bill and each unapplied credit an opening-balance
// credit memo or vendor credit, all against Opening Balance Equity. In the full
// history mode the General ledger import already brings these in.
const (
	QuickBooksBackupOpenReceivables = "receivables"
	QuickBooksBackupOpenPayables    = "payables"

	backupOpenItemsPreviewCommand = "quickbooks.backup_open_items_preview"
	backupOpenItemsCommitCommand  = "quickbooks.backup_open_items_commit"

	// maxQuickBooksBackupOpenItemsShown bounds the rows a plan returns. The
	// totals and counts still cover every item.
	maxQuickBooksBackupOpenItemsShown = 2000

	QuickBooksBackupOpenReady      = "ready"
	QuickBooksBackupOpenImported   = "imported"
	QuickBooksBackupOpenUnresolved = "unresolved"

	QuickBooksBackupOpenNameNotRestored = "name_not_restored"
	QuickBooksBackupOpenWrongRole       = "wrong_role"
	QuickBooksBackupOpenNumberInUse     = "number_in_use"
	// QuickBooksBackupOpenBalanceForward marks the single item that carries
	// a name's balance when its open documents do not add up to it.
	QuickBooksBackupOpenBalanceForward = "balance_forward"
)

type QuickBooksBackupOpenItemsRequest struct {
	Fence       int    `json:"fencing_token"`
	SourceHash  string `json:"source_sha256"`
	Approval    string `json:"approval,omitempty"`
	Destination string `json:"destination,omitempty"`
}

// QuickBooksBackupOpenItem is one open document or unapplied credit.
type QuickBooksBackupOpenItem struct {
	Kind        string `json:"kind"` // invoice, credit_memo, bill or vendor_credit
	Name        string `json:"name"`
	Number      string `json:"number"`
	Reference   string `json:"reference,omitempty"`
	Date        string `json:"date"`
	DueDate     string `json:"due_date,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	// BalanceForward is set on the item that carries a name's whole balance.
	BalanceForward bool `json:"balance_forward,omitempty"`

	contactID string
	groupID   uint32
	rawDate   string
	stem      string
}

type QuickBooksBackupOpenItemsTotals struct {
	Documents     int   `json:"documents"`
	DocumentCents int64 `json:"document_cents"`
	Credits       int   `json:"credits"`
	CreditCents   int64 `json:"credit_cents"`
}

type QuickBooksBackupOpenItemsPlan struct {
	Side             string                          `json:"side"`
	Destination      string                          `json:"destination"`
	Approval         string                          `json:"approval,omitempty"`
	ConversionDate   string                          `json:"conversion_date"`
	UseOriginalDates bool                            `json:"use_original_dates"`
	Ready            QuickBooksBackupOpenItemsTotals `json:"ready"`
	Imported         int                             `json:"imported"`
	Unresolved       int                             `json:"unresolved"`
	// ControlCents is the backup's balance of the side's control accounts and
	// ItemsCents what the listed items add up to (credits negative).
	// UnassignedCents was posted to the control accounts without a name.
	ControlCents    int64                      `json:"control_cents"`
	ItemsCents      int64                      `json:"items_cents"`
	UnassignedCents int64                      `json:"unassigned_cents"`
	BalanceForward  int                        `json:"balance_forward"`
	Items           []QuickBooksBackupOpenItem `json:"items"`
	ItemsTotal      int                        `json:"items_total"`
	Errors          []quickbooks.Diagnostic    `json:"errors"`
	Created         int                        `json:"created"`
}

type backupOpenKinds struct {
	document, credit openingDocumentKind
	customer         bool
}

func backupOpenSideKinds(side string) (backupOpenKinds, bool) {
	switch side {
	case QuickBooksBackupOpenReceivables:
		return backupOpenKinds{openingInvoice, openingMemo, true}, true
	case QuickBooksBackupOpenPayables:
		return backupOpenKinds{openingBill, openingCredit, false}, true
	}
	return backupOpenKinds{}, false
}

var errQuickBooksBackupOpenItemsUnavailable = fmt.Errorf("%w: the backup's open items are not staged; upload the backup again", ErrInvalidCommand)

// RestoreQuickBooksBackupOpenItems previews or commits one side of the
// backup's open items. A commit must present the approval of an unchanged
// preview; repeating a finished commit returns its result.
func (s *Service) RestoreQuickBooksBackupOpenItems(ctx context.Context, actor *access.Principal, companyID, runID, jobID, side string,
	req QuickBooksBackupOpenItemsRequest, commit bool) (QuickBooksBackupOpenItemsPlan, error) {
	kinds, ok := backupOpenSideKinds(side)
	if !ok {
		return QuickBooksBackupOpenItemsPlan{}, fmt.Errorf("%w: unknown open item side", ErrInvalidCommand)
	}
	var job *core.Record
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		var err error
		job, _, err = backupOpenItemsJob(tx, run, jobID, req)
		return err
	})
	if err != nil {
		return QuickBooksBackupOpenItemsPlan{}, err
	}
	history, err := loadQuickBooksBackupHistory(ctx, s.app, job)
	if err != nil {
		return QuickBooksBackupOpenItemsPlan{}, err
	}
	if history.Open == nil {
		return QuickBooksBackupOpenItemsPlan{}, errQuickBooksBackupOpenItemsUnavailable
	}
	source := history.Open.Receivables
	if !kinds.customer {
		source = history.Open.Payables
	}

	var out QuickBooksBackupOpenItemsPlan
	err = s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, stage, err := backupOpenItemsJob(tx, run, jobID, req)
		if err != nil {
			return err
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
		if err != nil {
			return err
		}
		plan := QuickBooksBackupOpenItemsPlan{
			Side: side, Destination: tenant.Company.GetString("name"), Errors: []quickbooks.Diagnostic{},
			ConversionDate: strings.TrimSpace(run.GetString("conversion_date")),
		}
		if kinds.customer {
			plan.UseOriginalDates = run.GetBool("open_invoices_use_original_date")
		} else {
			plan.UseOriginalDates = run.GetBool("open_bills_use_original_date")
		}
		conversion, err := parseConversionDate(plan.ConversionDate)
		if err != nil {
			return err
		}
		actorID := tenant.Principal.ActorID
		binding, err := quickBooksBackupDigest(struct {
			Company, Destination, Run, Job, Hash, Decoder, Actor, Side, Conversion string
			Fence, Attempt                                                         int
			Original                                                               bool
		}{companyID, plan.Destination, runID, job.Id, stage.SourceSHA256, stage.Decoder, actorID, side, plan.ConversionDate,
			req.Fence, job.GetInt("attempts"), plan.UseOriginalDates})
		if err != nil {
			return err
		}
		if commit {
			if len(req.Approval) != 64 || req.Destination != plan.Destination {
				return fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
			}
			raw, found, err := lookupQuickBooksCommandResult(tx, companyID, actorID, backupOpenItemsCommitCommand, req.Approval, binding)
			if err != nil {
				return err
			}
			if found {
				return json.Unmarshal(raw, &out)
			}
			if _, found, err = lookupQuickBooksCommandResult(tx, companyID, actorID, backupOpenItemsPreviewCommand, req.Approval, binding); err != nil {
				return err
			} else if !found {
				return fmt.Errorf("%w: preview the open items again", ErrJournalConflict)
			}
		}

		items, err := planBackupOpenItems(ctx, tx, companyID, stage.SourceSHA256, kinds, source, conversion, plan.UseOriginalDates)
		if err != nil {
			return err
		}
		for _, item := range items {
			switch item.Status {
			case QuickBooksBackupOpenReady:
				if item.Kind == kinds.document.kind {
					plan.Ready.Documents++
					plan.Ready.DocumentCents += item.AmountCents
				} else {
					plan.Ready.Credits++
					plan.Ready.CreditCents += item.AmountCents
				}
			case QuickBooksBackupOpenImported:
				plan.Imported++
			default:
				plan.Unresolved++
			}
		}
		plan.ControlCents, plan.UnassignedCents = source.Control, source.Unassigned
		for _, item := range items {
			if item.Kind == kinds.document.kind {
				plan.ItemsCents += item.AmountCents
			} else {
				plan.ItemsCents -= item.AmountCents
			}
			if item.BalanceForward {
				plan.BalanceForward++
			}
		}
		plan.ItemsTotal = len(items)
		plan.Items = items[:min(len(items), maxQuickBooksBackupOpenItemsShown)]

		// The document importers check every ready row without writing.
		if err := s.applyBackupOpenItems(ctx, tx, actor, tenant, kinds, items, conversion, plan.UseOriginalDates, false, &plan); err != nil {
			return err
		}
		token, err := quickBooksBackupDigest(struct {
			Binding string
			Items   []backupOpenItemFingerprint
		}{binding, fingerprintBackupOpenItems(items)})
		if err != nil {
			return err
		}
		approvable := len(plan.Errors) == 0 && plan.Ready.Documents+plan.Ready.Credits > 0
		if !commit {
			if !approvable {
				out = plan
				return nil
			}
			plan.Approval = token
			out = plan
			if _, found, err := lookupQuickBooksCommandResult(tx, companyID, actorID, backupOpenItemsPreviewCommand, token, binding); err != nil || found {
				return err
			}
			return saveQuickBooksCommandResult(tx, companyID, actorID, backupOpenItemsPreviewCommand, token, binding, json.RawMessage(`{}`))
		}
		if token != req.Approval || !approvable {
			return fmt.Errorf("%w: the backup or the company changed; preview the open items again", ErrJournalConflict)
		}
		if err := s.applyBackupOpenItems(ctx, tx, actor, tenant, kinds, items, conversion, plan.UseOriginalDates, true, &plan); err != nil {
			return err
		}
		if len(plan.Errors) != 0 {
			return fmt.Errorf("%w: the open items could not be imported; preview them again", ErrJournalConflict)
		}
		step := "open_bills"
		if kinds.customer {
			step = "open_invoices"
		}
		markQuickBooksStepDone(run, step, map[string]any{"source": "qbb", "file_sha256": stage.SourceSHA256, "created": plan.Created})
		if err := tx.Save(run); err != nil {
			return err
		}
		out = plan
		raw, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		return saveQuickBooksCommandResult(tx, companyID, actorID, backupOpenItemsCommitCommand, token, binding, raw)
	})
	if err != nil {
		return QuickBooksBackupOpenItemsPlan{}, err
	}
	return out, nil
}

func backupOpenItemsJob(tx core.App, run *core.Record, jobID string, req QuickBooksBackupOpenItemsRequest) (*core.Record, quickBooksBackupStage, error) {
	job, stage, err := findQuickBooksBackupHistoryJob(tx, run, jobID)
	if err != nil {
		return nil, stage, err
	}
	if req.SourceHash != stage.SourceSHA256 || req.Fence != run.GetInt("fencing_token") {
		return nil, stage, ErrJobFenced
	}
	if QuickBooksMigrationMode(run.GetString("mode")) != QuickBooksModeOpeningBalance {
		return nil, stage, fmt.Errorf("%w: in the full history mode the General ledger import brings in open invoices and bills", ErrInvalidCommand)
	}
	return job, stage, nil
}

// planBackupOpenItems resolves each open item to its restored name and a
// document number, and marks items an earlier import already created.
func planBackupOpenItems(ctx context.Context, tx core.App, companyID, sourceHash string, kinds backupOpenKinds,
	source quickBooksBackupOpenSide, conversion DateOnly, useOriginal bool) ([]QuickBooksBackupOpenItem, error) {
	contacts, err := mapQuickBooksBackupContacts(ctx, tx, companyID, sourceHash)
	if err != nil {
		return nil, err
	}
	roles := make(map[string]bool)
	hasRole := func(recordID string) (bool, error) {
		if ok, seen := roles[recordID]; seen {
			return ok, nil
		}
		contact, err := findContactByRecordID(tx, companyID, recordID, kinds.customer)
		roles[recordID] = contact != nil
		return contact != nil, err
	}
	used := map[string]map[string]bool{kinds.document.kind: {}, kinds.credit.kind: {}}
	items := make([]QuickBooksBackupOpenItem, 0, len(source.Documents)+len(source.Unapplied))
	resolve := func(item QuickBooksBackupOpenItem, party uint16, kind openingDocumentKind, prefix string) (QuickBooksBackupOpenItem, error) {
		contact, linked := contacts[uint32(party)]
		switch {
		case !linked:
			item.Status, item.Reason = QuickBooksBackupOpenUnresolved, QuickBooksBackupOpenNameNotRestored
		default:
			item.contactID = contact.recordID
			if contact.name != "" {
				item.Name = contact.name
			}
			ok, err := hasRole(contact.recordID)
			if err != nil {
				return item, err
			}
			if !ok {
				item.Status, item.Reason = QuickBooksBackupOpenUnresolved, QuickBooksBackupOpenWrongRole
			}
		}
		if item.Status != QuickBooksBackupOpenReady {
			return item, nil
		}
		number, imported, err := backupOpenItemNumber(tx, companyID, kind, item, prefix, used[kind.kind])
		if err != nil {
			return item, err
		}
		switch {
		case number == "":
			item.Status, item.Reason = QuickBooksBackupOpenUnresolved, QuickBooksBackupOpenNumberInUse
		case imported:
			item.Number, item.Status = number, QuickBooksBackupOpenImported
		default:
			item.Number = number
		}
		if number != "" {
			used[kind.kind][number] = true
		}
		return item, nil
	}

	// A name whose open documents add up to its balance keeps them. Any
	// other name gets one balance-forward item, so the control accounts end
	// up at the backup's balance.
	control := make(map[uint16]int64, len(source.Parties))
	names := make(map[uint16]string, len(source.Parties))
	for _, party := range source.Parties {
		control[party.Party], names[party.Party] = party.Cents, party.Name
	}
	modeled := make(map[uint16]int64)
	for _, rows := range [][]backup.MAUIOpenRow{source.Documents, source.Unapplied} {
		for _, row := range rows {
			modeled[row.PartyID] += row.BalanceCents
		}
	}
	tied := func(party uint16) bool { return modeled[party] == control[party] }

	add := func(rows []backup.MAUIOpenRow, kind openingDocumentKind, prefix string) error {
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !tied(row.PartyID) {
				continue
			}
			amount := row.BalanceCents
			if amount < 0 {
				amount = -amount
			}
			item := QuickBooksBackupOpenItem{
				Kind: kind.kind, Name: row.PartyName, Reference: strings.TrimSpace(row.Reference),
				AmountCents: amount, Status: QuickBooksBackupOpenReady, groupID: row.GroupID, rawDate: row.Date,
			}
			date, err := resolveOriginalDate(useOriginal, row.Date, conversion)
			if err != nil {
				date = conversion
			}
			item.Date = string(date)
			if kind == kinds.document {
				item.DueDate = row.DueDate
			}
			if item, err = resolve(item, row.PartyID, kind, prefix); err != nil {
				return err
			}
			items = append(items, item)
		}
		return nil
	}
	if err := add(source.Documents, kinds.document, "QB-"); err != nil {
		return nil, err
	}
	if err := add(source.Unapplied, kinds.credit, "QBC-"); err != nil {
		return nil, err
	}
	parties := make([]uint16, 0, len(control)+len(modeled))
	for party := range control {
		parties = append(parties, party)
	}
	for party := range modeled {
		if _, ok := control[party]; !ok {
			parties = append(parties, party)
		}
	}
	slices.Sort(parties)
	for _, party := range parties {
		balance := control[party]
		if tied(party) || balance == 0 {
			continue
		}
		kind, amount := kinds.document, balance
		if balance < 0 {
			kind, amount = kinds.credit, -balance
		}
		item := QuickBooksBackupOpenItem{
			Kind: kind.kind, Name: names[party], AmountCents: amount, Date: string(conversion), rawDate: string(conversion),
			Status: QuickBooksBackupOpenReady, BalanceForward: true, stem: "QB-BAL-" + strconv.FormatUint(uint64(party), 10),
		}
		var err error
		if item, err = resolve(item, party, kind, ""); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// backupOpenItemNumber picks the item's document number: the QuickBooks
// reference, then the reference with the backup's group ID, then a number from
// the group ID alone. A number held by the same opening-balance document for
// the same name and amount means an earlier import created it.
func backupOpenItemNumber(tx core.App, companyID string, kind openingDocumentKind, item QuickBooksBackupOpenItem,
	prefix string, used map[string]bool) (string, bool, error) {
	group := strconv.FormatUint(uint64(item.groupID), 10)
	reference := item.Reference
	for utf8.RuneCountInString(reference) > 100 {
		_, size := utf8.DecodeLastRuneInString(reference)
		reference = reference[:len(reference)-size]
	}
	var candidates []string
	switch {
	case item.stem != "":
		candidates = []string{item.stem, item.stem + "-2", item.stem + "-3"}
	case reference != "":
		candidates = append(candidates, reference, reference+"-"+group, prefix+group)
	default:
		candidates = append(candidates, prefix+group)
	}
	field := kind.numberField()
	for _, number := range candidates {
		if used[number] {
			continue
		}
		existing, err := tx.FindFirstRecordByFilter(kind.collection, "company = {:company} && "+field+" = {:number}",
			dbx.Params{"company": companyID, "number": number})
		if errors.Is(err, sql.ErrNoRows) {
			return number, false, nil
		}
		if err != nil {
			return "", false, err
		}
		if existing.GetBool("is_opening_balance") && existing.GetString("deleted_at") == "" &&
			existing.GetString("status") != kind.voidStatus && existing.GetString("contact") == item.contactID &&
			existing.GetInt64("total_cents") == item.AmountCents {
			return number, true, nil
		}
	}
	return "", false, nil
}

// applyBackupOpenItems checks (commit false) or creates every ready item.
// Documents go through the same importer as the Open invoices and Open bills
// files; credits are posted as opening-balance credits.
func (s *Service) applyBackupOpenItems(ctx context.Context, tx core.App, actor *access.Principal, tenant *access.AuthorizedTenant,
	kinds backupOpenKinds, items []QuickBooksBackupOpenItem, conversion DateOnly, useOriginal, commit bool, plan *QuickBooksBackupOpenItemsPlan) error {
	var documents, credits []QuickBooksBackupOpenItem
	for _, item := range items {
		if item.Status != QuickBooksBackupOpenReady {
			continue
		}
		if item.Kind == kinds.document.kind {
			documents = append(documents, item)
		} else {
			credits = append(credits, item)
		}
	}
	plan.Errors = plan.Errors[:0]
	describe := func(diagnostics []quickbooks.Diagnostic, rows []QuickBooksBackupOpenItem) {
		for _, diag := range diagnostics {
			message := diag.Message
			if i := diag.Row - 1; i >= 0 && i < len(rows) {
				message = rows[i].Name + " " + rows[i].Number + ": " + message
			}
			plan.Errors = append(plan.Errors, quickbooks.Diagnostic{Message: message})
		}
	}
	if len(documents) > 0 {
		if kinds.customer {
			file := quickbooks.OpenInvoicesFile{Rows: make([]quickbooks.OpenInvoiceRow, len(documents))}
			for i, item := range documents {
				file.Rows[i] = quickbooks.OpenInvoiceRow{
					Row: i + 1, CustomerDisplayName: item.Name, InvoiceNo: item.Number, InvoiceDate: item.rawDate, DueDate: item.DueDate,
					BalanceRemainingCents: item.AmountCents, HasBalance: true, Memo: backupOpenItemMemo(item), ContactRecordID: item.contactID,
				}
			}
			res, err := s.quickBooksOpenInvoicesInTx(ctx, tx, actor, tenant.Company.Id, conversion, useOriginal, file, commit)
			if err != nil {
				return err
			}
			describe(res.Errors, documents)
			plan.Created += res.Summary.Created
		} else {
			file := quickbooks.OpenBillsFile{Rows: make([]quickbooks.OpenBillRow, len(documents))}
			for i, item := range documents {
				file.Rows[i] = quickbooks.OpenBillRow{
					Row: i + 1, VendorDisplayName: item.Name, BillNo: item.Number, VendorReference: item.Reference, BillDate: item.rawDate,
					DueDate: item.DueDate, BalanceRemainingCents: item.AmountCents, HasBalance: true, Memo: backupOpenItemMemo(item),
					ContactRecordID: item.contactID,
				}
			}
			res, err := s.quickBooksOpenBillsInTx(ctx, tx, actor, tenant.Company.Id, conversion, useOriginal, file, commit)
			if err != nil {
				return err
			}
			describe(res.Errors, documents)
			plan.Created += res.Summary.Created
		}
	}
	for _, item := range credits {
		contact, err := findContactByRecordID(tx, tenant.Company.Id, item.contactID, kinds.customer)
		if err != nil {
			return err
		}
		if contact == nil {
			plan.Errors = append(plan.Errors, quickbooks.Diagnostic{Message: item.Name + " " + item.Number + ": the name is no longer available."})
			continue
		}
		if err := guardQuickBooksOpeningContact(tx, tenant.Company.Id, contact, kinds.customer); err != nil {
			if errors.Is(err, ErrDocumentConflict) {
				plan.Errors = append(plan.Errors, quickbooks.Diagnostic{Message: item.Name + " " + item.Number + ": " + err.Error()})
				continue
			}
			return err
		}
		if !commit {
			if err := enforceCompanyLockDate(tenant.Company, DateOnly(item.Date)); err != nil {
				plan.Errors = append(plan.Errors, quickbooks.Diagnostic{Message: item.Name + " " + item.Number + ": " + err.Error()})
			}
			continue
		}
		if _, err := postOpeningContactDocument(ctx, tx, tenant, kinds.credit, contact, DateOnly(item.Date), item.AmountCents, item.Number,
			backupOpenItemMemo(item), "Opening balance — QuickBooks credit "+item.Number); err != nil {
			return err
		}
		plan.Created++
	}
	return nil
}

func backupOpenItemMemo(item QuickBooksBackupOpenItem) string {
	memo := "Opening balance from QuickBooks"
	if item.BalanceForward {
		return memo + " (balance forward)"
	}
	if item.Reference != "" {
		memo += " (" + item.Reference + ")"
	}
	return memo
}

// backupOpenItemFingerprint is what an approval covers for each item.
type backupOpenItemFingerprint struct {
	Kind, Number, Contact, Date, Due, Status, Reason string
	Group                                            uint32
	Cents                                            int64
	BalanceForward                                   bool
}

func fingerprintBackupOpenItems(items []QuickBooksBackupOpenItem) []backupOpenItemFingerprint {
	out := make([]backupOpenItemFingerprint, len(items))
	for i, item := range items {
		out[i] = backupOpenItemFingerprint{item.Kind, item.Number, item.contactID, item.Date, item.DueDate, item.Status, item.Reason, item.groupID, item.AmountCents, item.BalanceForward}
	}
	return out
}
