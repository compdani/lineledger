package backup

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
)

type Company struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type Preview struct {
	Name          string `json:"name"`
	Referenced    int    `json:"referenced_users"`
	Matched       int    `json:"matched_users"`
	SchemaVersion int    `json:"schema_version"`
}

func PreviewBundle(ctx context.Context, app core.App, filename string, trusted []ed25519.PublicKey) (Preview, error) {
	tables, err := registry(app)
	if err != nil {
		return Preview{}, err
	}
	a, err := readArchive(ctx, filename, trusted, tables)
	if err != nil {
		return Preview{}, err
	}
	defer a.Close()
	matches, matched, err := matchUsers(ctx, app, a, "")
	return Preview{a.manifest.Name, len(matches), matched, a.manifest.Version}, err
}

type transaction func(func(core.App) error) error
type restoredFile struct {
	key   string
	entry string
}

type restoreOptions struct {
	// Commit runs after all data and files have been verified, in the same
	// transaction as the restored company. The worker records its result here.
	commit func(core.App, Company) error
	// Checkpoint is used to exercise rollback of work at several stages.
	checkpoint func(string) error
}

func Restore(ctx context.Context, app core.App, filename string, trusted []ed25519.PublicKey, importer string) (Company, error) {
	return restore(ctx, app, app.RunInTransaction, filename, trusted, importer, restoreOptions{})
}

func restore(ctx context.Context, app core.App, transact transaction, filename string, trusted []ed25519.PublicKey, importer string, options restoreOptions) (_ Company, resultErr error) {
	tables, err := registry(app)
	if err != nil {
		return Company{}, err
	}
	a, err := readArchive(ctx, filename, trusted, tables)
	if err != nil {
		return Company{}, err
	}
	defer a.Close()
	sealed, err := newSealedFields(app)
	if err != nil {
		return Company{}, err
	}
	storage, err := app.NewFilesystem()
	if err != nil {
		return Company{}, err
	}
	defer storage.Close()
	storage.SetContext(ctx)
	var journal fileJournal
	defer func() {
		if err := journal.finish(app); err != nil {
			if resultErr != nil {
				resultErr = errors.Join(resultErr, err)
			} else {
				app.Logger().Warn("finish restore file journal", "error", err)
			}
		}
	}()
	var result Company
	err = transact(func(tx core.App) error {
		user, err := tx.FindRecordById(auth.CollectionUsers, importer)
		if err != nil || !auth.IsStaffEligible(user) {
			return errors.New("restoring requires an active staff user with a verified email")
		}
		m, err := prepareRemap(ctx, tx, tables, a, importer)
		if err != nil {
			return err
		}
		var files []restoredFile
		for _, name := range slices.Sorted(maps.Keys(tables)) {
			t := tables[name]
			err := a.rows(ctx, t, func(r row) error {
				previousID := asString(r["id"])
				if err := m.changeRow(t, r); err != nil {
					return err
				}
				if err := sealed.unseal(t.name, m.oldCompany, previousID, m.newCompany, r); err != nil {
					return err
				}
				switch t.name {
				case "companies":
					result, err = prepareCompany(tx, r)
					if err != nil {
						return err
					}
				case "company_members":
					if r["user"] == importer || r["user"] == "" {
						return nil
					}
					if err := validateMembership(r); err != nil {
						return err
					}
				case "ll_audit_rows":
					return appendAudit(tx, r)
				}
				for _, f := range t.columns {
					if f.kind != "file" || r[f.name] == "" {
						continue
					}
					filename := asString(r[f.name])
					entry := blobPath(t.name, previousID, f.name, filename)
					if !safeSegment(filename) || a.files[entry] == nil {
						return fmt.Errorf("bundle is missing a referenced %s file", t.name)
					}
					files = append(files, restoredFile{fileKey(t, asString(r["id"]), filename), entry})
				}
				return insertRow(ctx, tx, t, r)
			})
			if err != nil {
				return fmt.Errorf("restore %s: %w", name, err)
			}
		}
		if err := reach(options, "rows"); err != nil {
			return err
		}
		integrity, err := ledger.CheckIntegrity(ctx, tx, result.ID)
		if err != nil {
			return err
		}
		if !integrity.OK {
			// A paid-cache drift is also visible to the control/settlement
			// checks; prefer their specific, actionable refusal. Any other
			// kernel defect keeps the kernel message.
			switch integrity.Issues[0].Code {
			case ledger.IssuePaymentCacheMismatch, ledger.IssuePaymentOverApplied:
				if err := checkDocumentControls(ctx, tx, result.ID); err != nil {
					return err
				}
			}
			return fmt.Errorf("backup failed the ledger integrity check (%s)", integrity.Issues[0].Code)
		}
		if err := checkControls(ctx, tx, result.ID); err != nil {
			return err
		}
		if err := reach(options, "integrity"); err != nil {
			return err
		}
		if err := copyFiles(ctx, app, storage, a, result.ID, files, &journal); err != nil {
			return err
		}
		if err := reach(options, "files"); err != nil {
			return err
		}
		if err := addOwner(tx, result.ID, importer); err != nil {
			return err
		}
		if err := reach(options, "membership"); err != nil {
			return err
		}
		if options.commit != nil {
			return options.commit(tx, result)
		}
		return ctx.Err()
	})
	if err != nil {
		return Company{}, err
	}
	return result, nil
}

func reach(options restoreOptions, point string) error {
	if options.checkpoint != nil {
		return options.checkpoint(point)
	}
	return nil
}

func prepareCompany(tx core.App, r row) (Company, error) {
	name := strings.TrimSpace(asString(r["name"]))
	if companies.IsReservedCompanyName(name) || r["address_country"] != "US" || r["active"] != true || r["deleted_at"] != "" {
		return Company{}, errors.New("backup requires an active US company with a valid name")
	}
	slug, err := companies.UniqueSlug(tx, name, "")
	if err != nil {
		return Company{}, err
	}
	r["slug"] = slug
	return Company{ID: asString(r["id"]), Slug: slug, Name: name}, nil
}

func matchUsers(ctx context.Context, app core.App, a *archive, fallback string) (map[string]string, int, error) {
	matches := map[string]string{}
	matched := 0
	err := a.lines(ctx, "users.jsonl", func(raw []byte) error {
		var u bundleUser
		if err := decodeJSON(raw, &u); err != nil {
			return err
		}
		matches[u.ID] = fallback
		if u.Email == "" {
			return nil
		}
		var found string
		err := app.DB().NewQuery("SELECT id FROM users WHERE lower(email) = lower({:email})").
			Bind(dbx.Params{"email": u.Email}).WithContext(ctx).Row(&found)
		if err == nil {
			matches[u.ID] = found
			matched++
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	return matches, matched, err
}

func prepareRemap(ctx context.Context, tx core.App, tables map[string]table, a *archive, importer string) (*remapper, error) {
	users, _, err := matchUsers(ctx, tx, a, importer)
	if err != nil {
		return nil, err
	}
	m := &remapper{oldCompany: a.manifest.Company, importer: importer, users: users,
		ids: map[string]map[string]string{}, public: map[string]map[string]int64{}, recordPublic: map[string]int64{}, skippedMembers: map[string]bool{}}
	for _, name := range slices.Sorted(maps.Keys(tables)) {
		t := tables[name]
		ids, public := map[string]string{}, map[string]int64{}
		m.ids[t.name], m.public[t.name] = ids, public
		var oldPublic []int64
		recordsWithPublic := map[string]string{}
		err := a.rows(ctx, t, func(r row) error {
			old := asString(r["id"])
			if ids[old] != "" {
				return errors.New("duplicate record identifier in backup")
			}
			id := security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
			ids[old] = id
			if name == "company_members" {
				// An unmatched user falls back to the importer, who gets one owner
				// membership of their own.
				if user := users[asString(r["user"])]; user == "" || user == importer {
					m.skippedMembers[id] = true
				}
			}
			if n, exists := r["public_id"]; exists {
				raw := numberString(n)
				num, err := numberInt(n)
				if err != nil || raw == "" || public[raw] != 0 {
					return errors.New("invalid or duplicate public identifier in backup")
				}
				public[raw] = -1
				recordsWithPublic[old] = raw
				oldPublic = append(oldPublic, num)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(oldPublic) > 0 {
			slices.Sort(oldPublic)
			if err := assignPublicIDs(ctx, tx, t.name, oldPublic, public); err != nil {
				return nil, err
			}
			for recordID, publicID := range recordsWithPublic {
				m.recordPublic[recordID] = public[publicID]
			}
		}
	}
	if len(m.ids["companies"]) != 1 || m.ids["companies"][m.oldCompany] == "" {
		return nil, errors.New("bundle must contain exactly the manifest company")
	}
	m.newCompany = m.ids["companies"][m.oldCompany]
	return m, nil
}

func numberInt(value any) (int64, error) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, errors.New("expected an integer")
	}
	return number.Int64()
}

func assignPublicIDs(ctx context.Context, tx core.App, table string, ids []int64, mapped map[string]int64) error {
	scope := table + ".public_id"
	switch table {
	case "accounts", "journal_entries", "journal_lines":
		scope = "public:" + table
	}
	var high int64
	if err := tx.DB().NewQuery("SELECT COALESCE(MAX(public_id),0) FROM " + quote(table)).WithContext(ctx).Row(&high); err != nil {
		return err
	}
	var counter int64
	err := tx.DB().NewQuery("SELECT value FROM ll_sequences WHERE scope = {:scope}").
		Bind(dbx.Params{"scope": scope}).WithContext(ctx).Row(&counter)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	high = max(high, counter)
	// All source IDs must change, even when the destination is empty.
	high = max(high, ids[len(ids)-1])
	if high < 0 || high > audit.MaxSafeInt-int64(len(ids)) {
		return errors.New("public identifiers exceed the safe integer range")
	}
	for i, id := range ids {
		mapped[fmt.Sprint(id)] = high + int64(i) + 1
	}
	collection, err := tx.FindCollectionByNameOrId("ll_sequences")
	if err != nil {
		return err
	}
	rec, err := tx.FindFirstRecordByFilter(collection.Name, "scope = {:scope}", dbx.Params{"scope": scope})
	if errors.Is(err, sql.ErrNoRows) {
		rec = core.NewRecord(collection)
		rec.Set("scope", scope)
	} else if err != nil {
		return err
	}
	rec.Set("value", high+int64(len(ids)))
	return tx.Save(rec)
}

// remapRestoredValue translates enum values that Laravel-era or older Go
// backups can still carry into the current collection vocabulary.
func remapRestoredValue(table, field string, value any) any {
	if table == "stock_adjustments" && field == "reason" && asString(value) == "count_correction" {
		return "recount"
	}
	// Companies are stored with a costing method now. An archive without one
	// comes from when that meant FIFO.
	if table == "companies" && field == "inventory_costing_method" && asString(value) == "" {
		return "fifo"
	}
	return value
}

func insertRow(ctx context.Context, tx core.App, t table, r row) error {
	values := dbx.Params{}
	for _, f := range t.columns {
		value := remapRestoredValue(t.name, f.name, r[f.name])
		switch f.kind {
		case "json":
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			value = string(raw)
		case "number":
			if n, ok := value.(json.Number); ok {
				if integer, err := n.Int64(); err == nil {
					value = integer
				} else {
					v, err := n.Float64()
					if err != nil {
						return err
					}
					value = v
				}
			}
		}
		values[f.name] = value
	}
	if predicate := privateReportKey(t.name); predicate != "" {
		var duplicate int
		if err := tx.DB().NewQuery("SELECT EXISTS(SELECT 1 FROM " + quote(t.name) + " WHERE company={:company} AND user={:user} AND " + predicate + ")").
			Bind(values).WithContext(ctx).Row(&duplicate); err != nil {
			return err
		}
		if duplicate != 0 {
			// Users missing from the destination share the importer's identity.
			// Preserve the first copy of a per-user favorite or paused schedule.
			return nil
		}
	}
	_, err := tx.DB().Insert(t.name, values).WithContext(ctx).Execute()
	return err
}

func appendAudit(tx core.App, r row) error {
	occurred, err := types.ParseDateTime(asString(r["occurred_at"]))
	if err != nil || occurred.IsZero() {
		return errors.New("invalid audit event time")
	}
	return audit.Append(tx, audit.Event{
		RequestDetails: audit.RequestDetails{ActorIP: asString(r["actor_ip"]), ActorUserAgent: asString(r["actor_user_agent"]), APIKeyID: asString(r["api_key_id"])},
		CompanyID:      asString(r["company"]), ActorCollection: asString(r["actor_collection"]),
		ActorID: asString(r["actor_id"]), Action: asString(r["action"]), ResourceType: asString(r["resource_type"]),
		ResourceID: asString(r["resource_id"]), OccurredAt: occurred.Time(), Payload: r["payload"],
	})
}

func copyFiles(ctx context.Context, app core.App, storage *filesystem.System, a *archive, company string, files []restoredFile, journal *fileJournal) error {
	for _, f := range files {
		blob := a.files[f.entry]
		if blob == nil || blob.UncompressedSize64 > 10<<20 {
			return errors.New("restored file exceeds the attachment size limit")
		}
		content, err := a.smallFile(f.entry, 10<<20)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := journal.add(app, company, f.key); err != nil {
			return err
		}
		if err := storage.Upload(content, f.key); err != nil {
			return err
		}
	}
	return nil
}

func addOwner(tx core.App, company, importer string) error {
	c, err := tx.FindCollectionByNameOrId(auth.CollectionCompanyMembers)
	if err != nil {
		return err
	}
	rec := core.NewRecord(c)
	rec.Set("company", company)
	rec.Set("user", importer)
	rec.Set("role", string(auth.RoleOwner))
	rec.Set("active", true)
	return tx.Save(rec)
}

func validateMembership(r row) error {
	if !auth.CompanyRole(asString(r["role"])).IsValid() {
		return errors.New("backup contains an invalid company role")
	}
	rawSections := asString(r["sections"])
	if rawSections == "" {
		return nil
	}
	var sections []string
	if err := decodeJSON([]byte(rawSections), &sections); err != nil {
		return errors.New("backup contains an invalid membership section list")
	}
	for _, section := range sections {
		if !auth.Section(section).IsValid() {
			return errors.New("backup contains an invalid membership section")
		}
	}
	return nil
}

func privateReportKey(table string) string {
	switch table {
	case "report_favorites":
		return "report_key={:report_key}"
	case "report_email_schedules":
		return `report={:report} AND "group"={:group}`
	default:
		return ""
	}
}
