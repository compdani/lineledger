package admin

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/reporting"
)

const companiesPerPage = 25

type adminCompany struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Owner       string `json:"owner"`
	OwnerEmail  string `json:"owner_email"`
	Members     int    `json:"members"`
	Created     string `json:"created"`
	DeletedAt   string `json:"deleted_at,omitempty"`
	Country     string `json:"address_country,omitempty"`
	PayrollFrom string `json:"payroll_admin_enabled_at,omitempty"`
	PayrollBy   string `json:"payroll_admin_enabled_by,omitempty"`
}

type adminCompanyList struct {
	Companies []adminCompany `json:"companies"`
	Total     int            `json:"total"`
	Page      int            `json:"page"`
	PerPage   int            `json:"per_page"`
}

func (s *Service) companyRow(company *core.Record) adminCompany {
	out := adminCompany{
		ID:          company.Id,
		Name:        company.GetString("name"),
		Slug:        company.GetString("slug"),
		Created:     dateText(company.GetDateTime("created")),
		DeletedAt:   dateText(company.GetDateTime("deleted_at")),
		Country:     company.GetString("address_country"),
		PayrollFrom: dateText(company.GetDateTime("payroll_admin_enabled_at")),
		PayrollBy:   company.GetString("payroll_admin_enabled_by"),
	}
	var owner struct {
		Name  string `db:"name"`
		Email string `db:"email"`
	}
	err := s.app.DB().NewQuery(`
		SELECT u.name AS name, u.email AS email
		FROM company_members m
		INNER JOIN users u ON u.id = m.user
		WHERE m.company = {:company} AND m.role = 'owner' AND m.active = 1 AND m.revoked_at = ''
		ORDER BY m.created
		LIMIT 1
	`).Bind(dbx.Params{"company": company.Id}).One(&owner)
	if err == nil {
		out.Owner, out.OwnerEmail = owner.Name, owner.Email
	}
	_ = s.app.DB().NewQuery(`
		SELECT COUNT(*) FROM company_members
		WHERE company = {:company} AND active = 1 AND revoked_at = ''
	`).Bind(dbx.Params{"company": company.Id}).Row(&out.Members)
	return out
}

func (s *Service) handleListCompanies(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	q := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	status := strings.TrimSpace(e.Request.URL.Query().Get("status"))
	page, _ := strconv.Atoi(e.Request.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	filter := "id != ''"
	params := dbx.Params{}
	switch status {
	case "active":
		filter += " && deleted_at = ''"
	case "deleted":
		filter += " && deleted_at != ''"
	}
	if q != "" {
		filter += " && (name ~ {:q} || slug ~ {:q} || legal_name ~ {:q})"
		params["q"] = q
	}
	records, err := s.app.FindRecordsByFilter(auth.CollectionCompanies, filter, "name", 0, 0, params)
	if err != nil {
		return e.InternalServerError("Couldn't load companies.", err)
	}
	start := min((page-1)*companiesPerPage, len(records))
	end := min(start+companiesPerPage, len(records))
	out := adminCompanyList{Companies: make([]adminCompany, 0, end-start), Total: len(records), Page: page, PerPage: companiesPerPage}
	for _, company := range records[start:end] {
		out.Companies = append(out.Companies, s.companyRow(company))
	}
	return e.JSON(http.StatusOK, out)
}

func (s *Service) targetCompany(id string) (*core.Record, error) {
	return s.app.FindRecordById(auth.CollectionCompanies, strings.TrimSpace(id))
}

func (s *Service) handleShowCompany(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"company":       s.companyRow(company),
		"purge_confirm": fmt.Sprintf("Type %q to confirm", company.GetString("name")),
	})
}

func (s *Service) handleDeleteCompany(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	if !company.GetDateTime("deleted_at").IsZero() {
		return e.JSON(http.StatusOK, s.companyRow(company))
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionCompanies, company.Id)
		if err != nil {
			return err
		}
		live.Set("deleted_at", s.opts.Now().UTC())
		if err := tx.Save(live); err != nil {
			return err
		}
		// Laravel moves every pointer off the deleted company (to each user's
		// personal company; the port has none, so the pointer is cleared).
		if _, err := tx.DB().NewQuery(`UPDATE users SET current_company = '' WHERE current_company = {:company}`).
			Bind(dbx.Params{"company": live.Id}).Execute(); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "company_deleted", live.Id, "", call.user.Email(), map[string]any{
			"company_id": live.Id,
			"slug":       live.GetString("slug"),
			"name":       live.GetString("name"),
			"actor":      call.user.Email(),
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't delete the company.", err)
	}
	updated, _ := s.targetCompany(company.Id)
	return e.JSON(http.StatusOK, s.companyRow(updated))
}

func (s *Service) handleRestoreCompany(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	if company.GetDateTime("deleted_at").IsZero() {
		return e.JSON(http.StatusOK, s.companyRow(company))
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionCompanies, company.Id)
		if err != nil {
			return err
		}
		live.Set("deleted_at", "")
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "company_restored", live.Id, "", call.user.Email(), map[string]any{
			"company_id": live.Id,
			"slug":       live.GetString("slug"),
			"name":       live.GetString("name"),
			"actor":      call.user.Email(),
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't restore the company.", err)
	}
	updated, _ := s.targetCompany(company.Id)
	return e.JSON(http.StatusOK, s.companyRow(updated))
}

func (s *Service) handlePayrollOverride(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if e.Request.ContentLength != 0 {
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
	}
	enable := company.GetDateTime("payroll_admin_enabled_at").IsZero()
	if body.Enabled != nil {
		enable = *body.Enabled
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionCompanies, company.Id)
		if err != nil {
			return err
		}
		if enable {
			live.Set("payroll_admin_enabled_at", s.opts.Now().UTC())
			live.Set("payroll_admin_enabled_by", call.user.Email())
		} else {
			live.Set("payroll_admin_enabled_at", "")
			live.Set("payroll_admin_enabled_by", "")
		}
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "payroll_override_changed", live.Id, "", call.user.Email(), map[string]any{
			"actor":   call.user.Email(),
			"enabled": enable,
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't change the payroll override.", err)
	}
	updated, _ := s.targetCompany(company.Id)
	return e.JSON(http.StatusOK, s.companyRow(updated))
}

func (s *Service) handlePurgeCompany(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	if company.GetDateTime("deleted_at").IsZero() {
		return e.ForbiddenError("Delete the company before purging it.", nil)
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Name) == "" {
		return validationError(e, map[string][]string{"name": {"The name field is required."}})
	}
	if body.Name != company.GetString("name") {
		return validationError(e, map[string][]string{"name": {"The company name does not match."}})
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionCompanies, company.Id)
		if err != nil {
			return err
		}
		if live.GetDateTime("deleted_at").IsZero() {
			return errors.New("the company was restored before it was purged")
		}
		collected, bundles, err := purgeCompanyRows(tx, live)
		if err != nil {
			return err
		}
		if err := queueCompanyFileCleanup(tx, live.Id, collected, bundles); err != nil {
			return err
		}
		// The purge and its record commit together.
		return s.recordAdminEventOn(tx, e, "company_purged", "", "", call.user.Email(), map[string]any{
			"company_id": company.Id,
			"slug":       company.GetString("slug"),
			"name":       company.GetString("name"),
			"actor":      call.user.Email(),
		})
	})
	if err != nil {
		s.app.Logger().Error("company purge failed", "company", company.Id, "error", err)
		return e.InternalServerError("Couldn't purge the company.", err)
	}
	pending := !s.finishCompanyFileCleanup(company.Id)
	return e.JSON(http.StatusOK, map[string]any{"purged": true, "file_cleanup_pending": pending})
}

// companyWipePhrase is typed on the last confirmation screen.
const companyWipePhrase = "WIPE"

// wipeKeeps are the collections a wipe leaves: who can reach the company, its
// API keys and preferences, its backups, and platform records.
var wipeKeeps = map[string]bool{
	auth.CollectionCompanies: true,
	"company_members":        true,
	"company_invitations":    true,
	"company_api_keys":       true,
	"user_preferences":       true,
	"support_tickets":        true,
	"security_events":        true,
	"company_restores":       true,
	backup.Collection:        true,
}

// handleWipeCompany erases a live company's books so a QuickBooks backup can
// be restored into it from the start: every transaction, document, account,
// contact, item, import run and the audit chain. The company, its members,
// settings and backups stay, and it gets the starting accounts of a company
// set up to import. Site admins only, with the name and a phrase typed.
func (s *Service) handleWipeCompany(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	company, err := s.targetCompany(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested company wasn't found.", nil)
	}
	if !company.GetDateTime("deleted_at").IsZero() {
		return e.ForbiddenError("Restore the company before wiping its data.", nil)
	}
	var body struct {
		Name    string `json:"name"`
		Confirm string `json:"confirm"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	fields := map[string][]string{}
	if body.Name != company.GetString("name") {
		fields["name"] = []string{"The company name does not match."}
	}
	if body.Confirm != companyWipePhrase {
		fields["confirm"] = []string{fmt.Sprintf("Type %s to confirm.", companyWipePhrase)}
	}
	if len(fields) > 0 {
		return validationError(e, fields)
	}
	var rows int
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(auth.CollectionCompanies, company.Id)
		if err != nil {
			return err
		}
		if !live.GetDateTime("deleted_at").IsZero() {
			return errors.New("the company was deleted before it was wiped")
		}
		files, wiped, err := wipeCompanyRows(tx, live)
		if err != nil {
			return err
		}
		rows = wiped
		if err := queueCompanyFileCleanup(tx, live.Id, files, nil); err != nil {
			return err
		}
		if err := companies.ReseedForImport(tx, live, call.principal); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "company_wiped", live.Id, "", call.user.Email(), map[string]any{
			"company_id": live.Id,
			"slug":       live.GetString("slug"),
			"name":       live.GetString("name"),
			"rows":       rows,
			"actor":      call.user.Email(),
		})
	})
	if err != nil {
		s.app.Logger().Error("company wipe failed", "company", company.Id, "error", err)
		return e.InternalServerError("Couldn't wipe the company's data.", err)
	}
	pending := !s.finishCompanyFileCleanup(company.Id)
	updated, _ := s.targetCompany(company.Id)
	return e.JSON(http.StatusOK, map[string]any{
		"wiped": true, "rows": rows, "company": s.companyRow(updated), "file_cleanup_pending": pending,
	})
}

// wipeCompanyRows deletes the company's books (see handleWipeCompany) and
// clears the company's own pointers to them. The caller reseeds.
func wipeCompanyRows(tx core.App, company *core.Record) (files []string, rows int, err error) {
	files, rows, err = deleteCompanyData(tx, company, wipeKeeps)
	if err != nil {
		return nil, 0, err
	}
	for _, field := range company.Collection().Fields {
		relation, ok := field.(*core.RelationField)
		if !ok {
			continue
		}
		target, err := tx.FindCollectionByNameOrId(relation.CollectionId)
		if err != nil {
			return nil, 0, err
		}
		if target.IsBase() && !wipeKeeps[target.Name] {
			company.Set(relation.Name, "")
		}
	}
	// A lock from an earlier import would block the next one.
	company.Set("lock_date", "")
	if err := tx.Save(company); err != nil {
		return nil, 0, err
	}
	if err := clearWipedReportAccounts(tx, company.Id); err != nil {
		return nil, 0, err
	}
	if err := purgeAuditChain(tx, company.Id); err != nil {
		return nil, 0, err
	}
	if _, err := tx.DB().NewQuery("DELETE FROM ll_sequences WHERE scope = 'journal:' || {:id} OR scope = 'stock_adjustments.no:' || {:id} OR substr(scope, 1, length('company:' || {:id} || ':')) = 'company:' || {:id} || ':'").
		Bind(dbx.Params{"id": company.Id}).Execute(); err != nil {
		return nil, 0, err
	}
	return files, rows, nil
}

// Combined reports can contain accounts from several companies in one line.
func clearWipedReportAccounts(tx core.App, companyID string) error {
	ids, err := filterIDs(tx, "report_groups", "EXISTS (SELECT 1 FROM json_each(companies) WHERE value = {:company})", dbx.Params{"company": companyID})
	if err != nil || len(ids) == 0 {
		return err
	}
	groups, err := tx.FindRecordsByIds("report_groups", ids)
	if err != nil {
		return err
	}
	for _, group := range groups {
		var settings reporting.CombinedSettings
		if err := group.UnmarshalJSONField("settings", &settings); err != nil {
			return err
		}
		changed := false
		for i := range settings.Lines {
			line := &settings.Lines[i]
			before := len(line.Accounts)
			line.Accounts = slices.DeleteFunc(line.Accounts, func(account reporting.CombinedAccount) bool {
				return account.Company == companyID
			})
			changed = changed || len(line.Accounts) != before
		}
		if changed {
			group.Set("settings", settings)
			if err := tx.Save(group); err != nil {
				return err
			}
		}
	}
	return nil
}

// purgeCompanyRows removes a soft-deleted company and every tenant-owned row,
// its audit chain included, as Laravel's PurgeCompany does. Chains are kept per
// company, so no other chain changes. Platform records that merely reference a
// company (support tickets, security events, restore history) survive with the
// company pointer cleared, matching Laravel's preserved tables.
func purgeCompanyRows(tx core.App, company *core.Record) (files, archivePaths []string, err error) {
	preserved := map[string]bool{
		"support_tickets":  true,
		"security_events":  true,
		"company_restores": true,
	}
	bundles, err := tx.FindRecordsByFilter(backup.Collection, "company = {:company} && archive != ''", "", 0, 0, dbx.Params{"company": company.Id})
	if err != nil {
		return nil, nil, err
	}
	var archives []string
	for _, bundle := range bundles {
		archives = append(archives, bundle.GetString("archive"))
	}
	for _, name := range []string{"logo", "document_logo"} {
		files = append(files, recordFileField(company, name)...)
	}
	removed, _, err := deleteCompanyData(tx, company, preserved)
	if err != nil {
		return nil, nil, err
	}
	files = append(files, removed...)
	// Platform rows that survive keep their history with a null company.
	for _, name := range []string{"support_tickets", "security_events", "company_restores"} {
		if _, err := tx.FindCollectionByNameOrId(name); err != nil {
			continue
		}
		if _, err := tx.DB().NewQuery("UPDATE " + name + " SET company = '' WHERE company = {:company}").
			Bind(dbx.Params{"company": company.Id}).Execute(); err != nil {
			return nil, nil, err
		}
	}
	if _, err := tx.DB().NewQuery(`UPDATE users SET current_company = '' WHERE current_company = {:company}`).
		Bind(dbx.Params{"company": company.Id}).Execute(); err != nil {
		return nil, nil, err
	}
	if err := purgeAuditChain(tx, company.Id); err != nil {
		return nil, nil, err
	}
	if _, err := tx.DB().NewQuery("DELETE FROM ll_sequences WHERE scope = 'journal:' || {:id} OR scope = 'stock_adjustments.no:' || {:id} OR substr(scope, 1, length('company:' || {:id} || ':')) = 'company:' || {:id} || ':'").
		Bind(dbx.Params{"id": company.Id}).Execute(); err != nil {
		return nil, nil, err
	}
	if _, err := tx.DB().NewQuery("DELETE FROM companies WHERE id = {:id}").
		Bind(dbx.Params{"id": company.Id}).Execute(); err != nil {
		return nil, nil, err
	}
	return files, archives, nil
}

// deleteCompanyData deletes every row the company owns, with the rows that
// point at them, except in the keep collections, the companies row and the
// audit chain. It returns the stored files of the deleted rows.
func deleteCompanyData(tx core.App, company *core.Record, keep map[string]bool) (files []string, rows int, err error) {
	collections, err := tx.FindAllCollections(core.CollectionTypeBase)
	if err != nil {
		return nil, 0, err
	}
	deleted := map[string]map[string]bool{}
	var deleteTree func(col *core.Collection, ids []string) error
	deleteTree = func(col *core.Collection, ids []string) error {
		if len(ids) == 0 {
			return nil
		}
		if deleted[col.Name] == nil {
			deleted[col.Name] = map[string]bool{}
		}
		fresh := make([]string, 0, len(ids))
		seen := map[string]bool{}
		for _, id := range ids {
			if id != "" && !deleted[col.Name][id] && !seen[id] {
				seen[id] = true
				fresh = append(fresh, id)
			}
		}
		if len(fresh) == 0 {
			return nil
		}
		// Mark them before following references: rows can point at each
		// other in a loop (the company's default accounts point at accounts
		// that point back at the company), and the walk must not go round it.
		for _, id := range fresh {
			deleted[col.Name][id] = true
		}
		for _, child := range collections {
			// The companies row and the audit chain are removed separately.
			if child.Id == col.Id || keep[child.Name] || child.Name == auth.CollectionCompanies || child.Name == "ll_audit_rows" {
				continue
			}
			for _, field := range child.Fields {
				rel, ok := field.(*core.RelationField)
				if !ok || rel.CollectionId != col.Id || rel.MaxSelect != 1 {
					continue
				}
				childIDs, err := relationIDs(tx, child.Name, rel.Name, fresh)
				if err != nil {
					return err
				}
				if err := deleteTree(child, childIDs); err != nil {
					return err
				}
			}
		}
		for _, field := range col.Fields {
			if field.Type() != core.FieldTypeFile {
				continue
			}
			records, err := tx.FindRecordsByIds(col.Id, fresh)
			if err != nil {
				return err
			}
			for _, record := range records {
				files = append(files, recordFileField(record, field.GetName())...)
			}
		}
		rows += len(fresh)
		return deleteIDs(tx, col, fresh)
	}

	for _, col := range collections {
		if col.Name == auth.CollectionCompanies || col.Name == "ll_audit_rows" || keep[col.Name] {
			continue
		}
		if col.Fields.GetByName("company") == nil {
			continue
		}
		ids, err := filterIDs(tx, col.Name, "company = {:company}", dbx.Params{"company": company.Id})
		if err != nil {
			return nil, 0, err
		}
		if err := deleteTree(col, ids); err != nil {
			return nil, 0, err
		}
	}
	return files, rows, nil
}

// purgeAuditChain lifts the append-only guard for one delete. SQLite changes the
// schema inside the transaction, so a failure anywhere restores the guard, and
// no other connection ever sees the table without it.
func purgeAuditChain(tx core.App, companyID string) error {
	var triggers []struct {
		Name string `db:"name"`
		SQL  string `db:"sql"`
	}
	if err := tx.DB().NewQuery("SELECT name, sql FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'll_audit_rows' AND upper(sql) LIKE '%BEFORE DELETE%'").All(&triggers); err != nil {
		return err
	}
	if len(triggers) == 0 {
		return errors.New("the audit chain has no delete guard")
	}
	for _, trigger := range triggers {
		if _, err := tx.DB().NewQuery(fmt.Sprintf("DROP TRIGGER %q", trigger.Name)).Execute(); err != nil {
			return err
		}
	}
	if _, err := tx.DB().NewQuery("DELETE FROM ll_audit_rows WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Execute(); err != nil {
		return err
	}
	for _, trigger := range triggers {
		if _, err := tx.DB().NewQuery(trigger.SQL).Execute(); err != nil {
			return err
		}
	}
	return nil
}

func filterIDs(tx core.App, collection, where string, params dbx.Params) ([]string, error) {
	var rows []struct {
		ID string `db:"id"`
	}
	if err := tx.DB().NewQuery("SELECT id FROM " + collection + " WHERE " + where).Bind(params).All(&rows); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out, nil
}

func relationIDs(tx core.App, collection, field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []string
	for start := 0; start < len(ids); start += 400 {
		end := min(start+400, len(ids))
		list := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			list = append(list, id)
		}
		var rows []struct {
			ID string `db:"id"`
		}
		if err := tx.DB().Select("id").From(collection).Where(dbx.In(field, list...)).All(&rows); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		for _, row := range rows {
			out = append(out, row.ID)
		}
	}
	return out, nil
}

func deleteIDs(tx core.App, col *core.Collection, ids []string) error {
	for start := 0; start < len(ids); start += 400 {
		end := min(start+400, len(ids))
		list := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			list = append(list, id)
		}
		if _, err := tx.DB().Delete(col.Name, dbx.In("id", list...)).Execute(); err != nil {
			return err
		}
	}
	return nil
}

func recordFileField(rec *core.Record, name string) []string {
	names := rec.GetStringSlice(name)
	out := make([]string, 0, len(names))
	for _, file := range names {
		if strings.TrimSpace(file) != "" {
			out = append(out, rec.BaseFilesPath()+"/"+file)
		}
	}
	return out
}
