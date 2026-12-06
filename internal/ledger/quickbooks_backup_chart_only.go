package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// Starter account outcomes when the backup's chart replaces the starting chart.
const (
	// QuickBooksStarterAdopted: a built-in account takes the backup
	// account's number and name, so the backup account is not created twice.
	QuickBooksStarterAdopted = "adopted"
	// QuickBooksStarterRemoved: an unused starting account is deleted.
	QuickBooksStarterRemoved = "removed"
	// QuickBooksStarterKept: the account stays (Reason says why).
	QuickBooksStarterKept = "kept"

	quickBooksStarterRequired = "required"
	quickBooksStarterInUse    = "in_use"

	auditActionAccountDeleted = "account.deleted"
)

// QuickBooksChartStarterRow reports what happened to one account that was in
// the company before the backup's chart was restored.
type QuickBooksChartStarterRow struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	BackupID uint32 `json:"backup_id,omitempty"`
	NewCode  string `json:"new_code,omitempty"`
	NewName  string `json:"new_name,omitempty"`
}

// starterNameMatches are the backup names a built-in account may adopt when the
// backup does not use the same name.
var starterNameMatches = map[string][]string{
	"tax_payable":         {"sales tax payable"},
	"inventory":           {"inventory asset", "inventory"},
	"cost_of_goods_sold":  {"cost of goods sold"},
	"retained_earnings":   {"retained earnings"},
	"undeposited_funds":   {"undeposited funds"},
	"accounts_receivable": {"accounts receivable"},
	"accounts_payable":    {"accounts payable"},
}

// Subtypes whose only backup account of that kind is adopted even when the
// names differ: a company has one receivable, payable and undeposited account.
var starterUniqueSubtypes = map[string]bool{
	"accounts_receivable": true,
	"accounts_payable":    true,
	"undeposited_funds":   true,
}

type starterAccount struct {
	chartAccountSnapshot
	IsSystem bool `db:"is_system"`
}

type starterAdoption struct {
	account starterAccount
	row     int // index into chart.Rows
	code    string
}

// planBackupChartOnly decides, for the "use only the backup's accounts"
// option, which starting accounts adopt a backup account, which are deleted
// and which stay. It rewrites chart rows and the account snapshot in memory
// so the restore below sees the result. With commit it also applies it.
func planBackupChartOnly(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	accounts []chartAccountSnapshot,
	chart *quickbooks.Chart,
	restore *quickBooksBackupChartOptions,
	commit bool,
	nowUTC time.Time,
) ([]chartAccountSnapshot, []QuickBooksChartStarterRow, error) {
	companyID := tenant.Company.Id
	var flagged []starterAccount
	// Legacy setup seeds have an attributes-only creation audit. Recognize the
	// two non-system import defaults by their original and current chart values.
	query := txApp.DB().NewQuery(`SELECT a.id, a.public_id, a.parent, a.code, a.name, a.type, a.subtype, a.deleted_at, a.is_system
		FROM accounts AS a
		WHERE a.company = {:company} AND a.deleted_at = ''
		  AND EXISTS (
		    SELECT 1 FROM ll_audit_rows AS ar
		    WHERE ar.company = a.company AND ar.resource_type = 'account' AND ar.resource_id = a.id
		      AND ar.action = 'account.created' AND (
		        json_extract(ar.payload, '$.chart_seed') = 1 OR
		        (json_type(ar.payload, '$.chart_seed') IS NULL AND json_type(ar.payload, '$.account') IS NULL AND json_type(ar.payload, '$.quickbooks_backup') IS NULL
		         AND (a.is_system = 1 OR
		              (a.code = '1000' AND a.name = 'Checking' AND a.subtype = 'bank') OR
		              (a.code = '3000' AND a.name = 'Opening Balance Equity' AND a.subtype = 'equity'))
		         AND json_extract(ar.payload, '$.attributes.code') = a.code
		         AND json_extract(ar.payload, '$.attributes.name') = a.name
		         AND json_extract(ar.payload, '$.attributes.subtype') = a.subtype)
		      )
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM ll_audit_rows AS ar
		    WHERE ar.company = a.company AND ar.resource_type = 'account' AND ar.resource_id = a.id
		      AND ar.action = 'account.created' AND json_extract(ar.payload, '$.quickbooks_backup.id') > 0
		  )
		ORDER BY a.public_id ASC, a.id ASC`).Bind(dbx.Params{"company": companyID}).WithContext(ctx)
	if err := query.All(&flagged); err != nil {
		return nil, nil, fmt.Errorf("load starting accounts: %w", err)
	}

	// Backup rows already restored, or already matching an account exactly,
	// are not offered to a starting account.
	claimed := make(map[int]bool)
	exact := make(map[string]bool)
	for i, row := range chart.Rows {
		if !restore.selected[row.Row] || restore.applied[row.Row] != "" {
			claimed[i] = true
			continue
		}
		for _, acc := range accounts {
			if acc.DeletedAt == "" && acc.ParentID == "" && strings.TrimSpace(row.ParentLabel) == "" && row.Code != "" &&
				acc.Code == row.Code && strings.EqualFold(acc.Name, row.Name) && acc.Type == string(row.Subtype.AccountType()) {
				claimed[i] = true
				exact[acc.RecordID] = true
			}
		}
	}

	var (
		adoptions []starterAdoption
		report    []QuickBooksChartStarterRow
		removed   = map[string]bool{}
	)
	for _, acc := range flagged {
		if exact[acc.RecordID] {
			continue
		}
		if row := starterCandidate(acc, chart, claimed); row >= 0 {
			claimed[row] = true
			adoptions = append(adoptions, starterAdoption{account: acc, row: row})
			continue
		}
		reason := ""
		switch {
		case acc.IsSystem:
			reason = quickBooksStarterRequired
		case strings.EqualFold(acc.Name, openingBalanceEquityName) && restore.keepOpeningEquity:
			reason = quickBooksStarterRequired
		default:
			inUse, err := starterAccountInUse(txApp, companyID, acc)
			if err != nil {
				return nil, nil, err
			}
			if inUse {
				reason = quickBooksStarterInUse
			}
		}
		if reason != "" {
			report = append(report, QuickBooksChartStarterRow{Code: acc.Code, Name: acc.Name, Action: QuickBooksStarterKept, Reason: reason})
			continue
		}
		removed[acc.RecordID] = true
		report = append(report, QuickBooksChartStarterRow{Code: acc.Code, Name: acc.Name, Action: QuickBooksStarterRemoved})
	}

	// A kept account moves off a number the backup uses, so the backup
	// account keeps its own number.
	backupCodes := make(map[string]bool, len(chart.Rows))
	for _, row := range chart.Rows {
		if code := strings.ToLower(strings.TrimSpace(row.Code)); code != "" && restore.selected[row.Row] && restore.applied[row.Row] == "" {
			backupCodes[code] = true
		}
	}
	allCodes := make(map[string]bool, len(accounts)+len(backupCodes))
	for _, acc := range accounts {
		allCodes[strings.ToLower(acc.Code)] = true
	}
	for code := range backupCodes {
		allCodes[code] = true
	}
	var moves []starterAdoption
	for i := range report {
		if report[i].Action != QuickBooksStarterKept || !backupCodes[strings.ToLower(report[i].Code)] {
			continue
		}
		for _, acc := range flagged {
			if acc.Code != report[i].Code {
				continue
			}
			code := freeStarterCode(acc.Code, allCodes)
			allCodes[strings.ToLower(code)] = true
			report[i].NewCode = code
			moves = append(moves, starterAdoption{account: acc, row: -1, code: code})
		}
	}

	// Codes still held after the removals, by accounts that stay as they are.
	held := make(map[string]bool, len(accounts))
	adopting := make(map[string]bool, len(adoptions))
	for _, adoption := range adoptions {
		adopting[adoption.account.RecordID] = true
	}
	movedTo := make(map[string]string, len(moves))
	for _, move := range moves {
		movedTo[move.account.RecordID] = move.code
	}
	for _, acc := range accounts {
		switch {
		case removed[acc.RecordID] || adopting[acc.RecordID]:
		case movedTo[acc.RecordID] != "":
			held[strings.ToLower(movedTo[acc.RecordID])] = true
		default:
			held[strings.ToLower(acc.Code)] = true
		}
	}
	for i := range adoptions {
		row := chart.Rows[adoptions[i].row]
		code := strings.TrimSpace(row.Code)
		if code == "" {
			code = unusedQuickBooksCode(row.Name, held)
		} else if held[strings.ToLower(code)] {
			code = unusedQuickBooksCode(code, held)
		}
		held[strings.ToLower(code)] = true
		adoptions[i].code = code
		acc := adoptions[i].account
		report = append(report, QuickBooksChartStarterRow{Code: acc.Code, Name: acc.Name, Action: QuickBooksStarterAdopted,
			BackupID: restore.sourceAccounts[row.Row].ID, NewCode: code, NewName: row.Name})
	}

	if commit {
		if err := applyBackupChartOnly(txApp, tenant, flagged, removed, append(moves, adoptions...), chart, nowUTC); err != nil {
			return nil, nil, err
		}
	}

	// The restore below sees adopted accounts under the backup's number,
	// name and type, so it reuses them instead of creating a second account.
	byRecord := make(map[string]starterAdoption, len(adoptions))
	for _, adoption := range adoptions {
		byRecord[adoption.account.RecordID] = adoption
		row := &chart.Rows[adoption.row]
		row.Code = adoption.code
		row.Subtype = quickbooks.Subtype(adoption.account.Subtype)
		row.Type = row.Subtype.AccountType()
	}
	out := make([]chartAccountSnapshot, 0, len(accounts))
	for _, acc := range accounts {
		if removed[acc.RecordID] {
			continue
		}
		if adoption, ok := byRecord[acc.RecordID]; ok {
			acc.Code = adoption.code
			acc.Name = chart.Rows[adoption.row].Name
		} else if code := movedTo[acc.RecordID]; code != "" {
			acc.Code = code
		}
		out = append(out, acc)
	}
	return out, report, nil
}

// starterCandidate returns the index of the top-level backup row a starting
// account takes over, or -1. A same-named row of the same type wins; a built-in
// receivable, payable or undeposited account also takes the backup's only
// account of that kind.
func starterCandidate(acc starterAccount, chart *quickbooks.Chart, claimed map[int]bool) int {
	openingEquity := strings.EqualFold(acc.Name, openingBalanceEquityName)
	if acc.ParentID != "" || (!acc.IsSystem && !openingEquity) {
		return -1
	}
	names := append([]string{strings.ToLower(strings.TrimSpace(acc.Name))}, starterNameMatches[acc.Subtype]...)
	if openingEquity {
		// QuickBooks names it "Opening Bal Equity".
		names = append(names, strings.ToLower(openingBalEquityName))
	}
	open := func(i int) bool {
		row := chart.Rows[i]
		return !claimed[i] && strings.TrimSpace(row.ParentLabel) == "" && string(row.Subtype.AccountType()) == acc.Type
	}
	for _, name := range names {
		for i, row := range chart.Rows {
			if open(i) && strings.EqualFold(strings.TrimSpace(row.Name), name) {
				return i
			}
		}
	}
	if !starterUniqueSubtypes[acc.Subtype] {
		return -1
	}
	found := -1
	for i, row := range chart.Rows {
		if open(i) && string(row.Subtype) == acc.Subtype {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	return found
}

// starterAccountInUse reports whether anything points at the account: a
// journal line or any record field that references accounts.
func starterAccountInUse(txApp core.App, companyID string, acc starterAccount) (bool, error) {
	recordID := acc.RecordID
	posted, err := accountHasLedgerReference(txApp, companyID, recordID)
	if err != nil || posted {
		return posted, err
	}
	collection, err := txApp.FindCollectionByNameOrId(CollectionAccounts)
	if err != nil {
		return false, err
	}
	refs, err := txApp.FindCollectionReferences(collection)
	if err != nil {
		return false, err
	}
	for col, fields := range refs {
		if col.IsView() {
			continue
		}
		for _, field := range fields {
			relation, ok := field.(*core.RelationField)
			if !ok {
				continue
			}
			filter := relation.Name + " = {:record}"
			if relation.IsMultiple() {
				filter = relation.Name + " ?= {:record}"
			}
			_, err := txApp.FindFirstRecordByFilter(col.Name, filter, dbx.Params{"record": recordID})
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
		}
	}
	// Match exact JSON values under known account reference keys. Array
	// members include report account lists and combined report company/account pairs.
	for _, ref := range accountJSONReferencesForDeletion() {
		filter := "r.company = {:company}"
		switch ref.table {
		case "companies":
			filter = "r.id = {:company}"
		case "report_groups":
			filter = "EXISTS (SELECT 1 FROM json_each(r.companies) WHERE value = {:company})"
		}
		params := dbx.Params{"company": companyID, "public": strconv.FormatInt(acc.PublicID, 10), "record": recordID}
		var conditions []string
		for i, key := range ref.keys {
			param := fmt.Sprintf("key%d", i)
			params[param] = key
			conditions = append(conditions, "j.key = {:"+param+"}", "j.path LIKE ('%.' || {:"+param+"})")
		}
		if ref.table == "report_groups" {
			conditions = append(conditions, "(j.key = 'account' AND j.path LIKE '%.accounts[%]')")
		}
		var found int
		err := txApp.DB().NewQuery("SELECT 1 FROM " + ref.table + " r, json_tree(r." + ref.column + ") j WHERE " + filter +
			" AND CAST(j.atom AS TEXT) IN ({:public}, {:record}) AND (" + strings.Join(conditions, " OR ") + ") LIMIT 1").
			Bind(params).Row(&found)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("check account references in %s.%s: %w", ref.table, ref.column, err)
		}
	}
	return false, nil
}

func applyBackupChartOnly(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	flagged []starterAccount,
	removed map[string]bool,
	adoptions []starterAdoption,
	chart *quickbooks.Chart,
	nowUTC time.Time,
) error {
	for _, acc := range flagged {
		if !removed[acc.RecordID] {
			continue
		}
		rec, err := txApp.FindRecordById(CollectionAccounts, acc.RecordID)
		if err != nil {
			return err
		}
		before := snapshotAccount(txApp, rec)
		if err := txApp.Delete(rec); err != nil {
			return fmt.Errorf("remove starting account %s: %w", acc.Code, err)
		}
		if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountDeleted, acc.RecordID, map[string]any{
			"before": before, "reason": "quickbooks_backup_chart_only",
		}); err != nil {
			return err
		}
	}
	// Move adopted accounts to placeholder codes first, so two of them can
	// trade numbers (the starting 1200 may become 1499 while 1100 becomes 1200).
	records := make([]*core.Record, len(adoptions))
	for i, adoption := range adoptions {
		rec, err := txApp.FindRecordById(CollectionAccounts, adoption.account.RecordID)
		if err != nil {
			return err
		}
		records[i] = rec
		rec.Set("code", "~"+rec.Id)
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("renumber starting account %s: %w", adoption.account.Code, err)
		}
	}
	for i, adoption := range adoptions {
		rec := records[i]
		original := rec.Original()
		before := snapshotAccount(txApp, rec)
		before["code"] = adoption.account.Code
		rec.Set("code", adoption.code)
		if adoption.row >= 0 {
			rec.Set("name", chart.Rows[adoption.row].Name)
		}
		advanceAccountUpdated(rec)
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("rename starting account %s: %w", adoption.account.Code, err)
		}
		if err := writeAccountAuditRow(txApp, tenant, nowUTC, auditActionAccountUpdated, rec.Id, map[string]any{
			"before":  before,
			"after":   snapshotAccount(txApp, rec),
			"changes": AuditModelChanges(AuditModelAttributes(original), AuditModelAttributes(rec)),
			"reason":  "quickbooks_backup_chart_only",
		}); err != nil {
			return err
		}
	}
	return nil
}

// freeStarterCode picks the next unused number after code (2300 becomes 2301),
// or a name-style suffix when code is not a number.
func freeStarterCode(code string, taken map[string]bool) string {
	if n, err := strconv.Atoi(code); err == nil && n >= 0 {
		for next := n + 1; next < n+1000; next++ {
			candidate := strconv.Itoa(next)
			if !taken[strings.ToLower(candidate)] {
				return candidate
			}
		}
	}
	return unusedQuickBooksCode(code, taken)
}
