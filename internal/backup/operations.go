package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
)

const (
	Collection  = "ll_backup_operations"
	ExportKind  = "tenant.backup.export"
	RestoreKind = "tenant.backup.restore"
	PruneKind   = "backups:prune-expired"
	retention   = 7 * 24 * time.Hour
)

var (
	ErrConflict = errors.New("backup operation is not in the expected state")
	ErrExpired  = errors.New("backup is expired or missing")
)

var OwnerOptions = access.CompanyAuthOptions{
	MinRole: auth.RoleOwner, AllSections: []auth.Section{auth.SectionSettings},
	AllowIncompleteSetup: true,
}

type Operations struct {
	app     core.App
	policy  *access.Access
	trusted string
}

type Status struct {
	ID          string   `json:"id"`
	State       string   `json:"state"`
	Created     string   `json:"created"`
	Expires     string   `json:"expires_at,omitempty"`
	Failure     string   `json:"error,omitempty"`
	Capability  string   `json:"capability,omitempty"`
	LinkExpires int64    `json:"link_expires,omitempty"`
	Preview     *Preview `json:"preview,omitempty"`
	Company     *Company `json:"company,omitempty"`
}

func NewOperations(app core.App, policy *access.Access, trustedKeys string) *Operations {
	return &Operations{app, policy, trustedKeys}
}

func token() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Operations) dir() string { return bundleDir(s.app) }

func (s *Operations) temp() (*os.File, error) {
	if err := os.MkdirAll(s.dir(), 0700); err != nil {
		return nil, err
	}
	return os.CreateTemp(s.dir(), "bundle-")
}

func (s *Operations) status(app core.App, rec *core.Record) Status {
	now := time.Now()
	state := rec.GetString("state")
	expiry := rec.GetDateTime("expires_at").Time()
	if state == "ready" && !expiry.After(now) {
		state = "expired"
	}
	failure := rec.GetString("failure")
	if state == "running" || state == "pending" {
		if work, err := app.FindRecordById(string(jobs.Job), rec.GetString("work_id")); err == nil && work.GetString("status") == "failed" {
			state, failure = "failed", "The worker could not complete this operation."
		}
	}
	status := Status{ID: rec.Id, State: state, Created: rec.GetString("created"),
		Expires: rec.GetString("expires_at"), Failure: failure}
	if state == "ready" {
		status.LinkExpires = min(expiry.Unix(), now.Add(time.Hour).Unix())
		status.Capability = downloadCapability(rec, status.LinkExpires)
	}
	if rec.GetString("kind") == "restore" {
		var preview Preview
		if rec.UnmarshalJSONField("preview", &preview) == nil {
			status.Preview = &preview
		}
		if state == "completed" {
			if rec, err := app.FindRecordById("companies", rec.GetString("company")); err == nil {
				status.Company = &Company{ID: rec.Id, Slug: rec.GetString("slug"), Name: rec.GetString("name")}
			}
		}
	}
	return status
}

func (s *Operations) Exports(app core.App, company string) ([]Status, error) {
	recs, err := app.FindRecordsByFilter(Collection, "kind = 'export' && company = {:company}", "-created", 10, 0, dbx.Params{"company": company})
	if err != nil {
		return nil, err
	}
	status := make([]Status, 0, len(recs))
	for _, rec := range recs {
		if rec.GetString("state") != "cancelled" {
			status = append(status, s.status(app, rec))
		}
	}
	return status, nil
}

func (s *Operations) StartExport(app core.App, company, user string) (Status, error) {
	var status Status
	err := app.RunInTransaction(func(tx core.App) error {
		// One export at a time. A second request returns the one in progress.
		current, err := tx.FindFirstRecordByFilter(Collection,
			"company = {:company} && kind = 'export' && (state = 'pending' || state = 'running')", dbx.Params{"company": company})
		if err == nil {
			if status = s.status(tx, current); status.State != "failed" {
				return nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rec, err := newOperation(tx, "export", user)
		if err != nil {
			return err
		}
		rec.Set("company", company)
		rec.Set("capability", token())
		if err := queue(tx, rec, ExportKind); err != nil {
			return err
		}
		status = s.status(tx, rec)
		return nil
	})
	return status, err
}

func newOperation(app core.App, kind, user string) (*core.Record, error) {
	collection, err := app.FindCollectionByNameOrId(Collection)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(collection)
	rec.Set("kind", kind)
	rec.Set("requester", user)
	return rec, nil
}

func queue(tx core.App, rec *core.Record, kind string) error {
	rec.Set("state", "pending")
	if err := tx.Save(rec); err != nil {
		return err
	}
	r, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
		CompanyID: rec.GetString("company"), Kind: kind,
		DedupeKey: kind + ":" + rec.Id, Payload: rec.Id,
	})
	if err != nil {
		return err
	}
	rec.Set("work_id", r.ID)
	return tx.Save(rec)
}

func (s *Operations) Stage(ctx context.Context, app core.App, input io.Reader, user string) (Status, error) {
	if err := s.stagedRoom(app, user); err != nil {
		return Status{}, err
	}
	trusted, err := TrustedKeys(app.DataDir(), s.trusted)
	if err != nil {
		return Status{}, err
	}
	f, err := s.temp()
	if err != nil {
		return Status{}, err
	}
	persisted := false
	defer func() {
		_ = f.Close()
		if !persisted {
			_ = os.Remove(f.Name())
		}
	}()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, digest), io.LimitReader(contextReader{ctx, input}, MaxUploadBytes+1))
	if err != nil {
		return Status{}, err
	}
	if n > MaxUploadBytes {
		return Status{}, errors.New("bundle exceeds the upload size limit")
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return Status{}, err
	}
	preview, err := PreviewBundle(ctx, app, f.Name(), trusted)
	if err != nil {
		return Status{}, err
	}
	rec, err := newOperation(app, "restore", user)
	if err != nil {
		return Status{}, err
	}
	rec.Set("state", "preview")
	rec.Set("archive", filepath.Base(f.Name()))
	rec.Set("archive_sha256", hex.EncodeToString(digest.Sum(nil)))
	rec.Set("preview", preview)
	rec.Set("expires_at", time.Now().Add(retention))
	if err := app.Save(rec); err != nil {
		return Status{}, err
	}
	persisted = true
	return s.status(app, rec), nil
}

// An upload is kept for a week, so one user cannot fill the disk with them.
const maxStaged = 3

func (s *Operations) stagedRoom(app core.App, user string) error {
	var staged int
	if err := app.DB().Select("count(*)").From(Collection).
		Where(dbx.NewExp("kind = 'restore' AND requester = {:user} AND archive != ''", dbx.Params{"user": user})).Row(&staged); err != nil {
		return err
	}
	if staged >= maxStaged {
		return errors.New("cancel an earlier uploaded backup before uploading another")
	}
	return nil
}

func (s *Operations) Restores(app core.App, user string) ([]Status, error) {
	recs, err := app.FindRecordsByFilter(Collection, "kind = 'restore' && requester = {:user} && state != 'cancelled' && state != 'expired'", "-created", 10, 0, dbx.Params{"user": user})
	if err != nil {
		return nil, err
	}
	result := make([]Status, 0, len(recs))
	for _, rec := range recs {
		result = append(result, s.status(app, rec))
	}
	return result, nil
}

func (s *Operations) RestoreStatus(app core.App, id, user string) (Status, error) {
	rec, err := findOperation(app, id, "restore", "requester", user)
	if err != nil {
		return Status{}, err
	}
	return s.status(app, rec), nil
}

func (s *Operations) Confirm(app core.App, id, user string) (Status, error) {
	var status Status
	err := app.RunInTransaction(func(tx core.App) error {
		rec, err := findOperation(tx, id, "restore", "requester", user)
		if err != nil {
			return err
		}
		switch rec.GetString("state") {
		case "preview":
			if !rec.GetDateTime("expires_at").Time().After(time.Now()) {
				return ErrExpired
			}
			if err := queue(tx, rec, RestoreKind); err != nil {
				return err
			}
		case "pending", "running", "completed":
		default:
			return ErrConflict
		}
		status = s.status(tx, rec)
		return nil
	})
	return status, err
}

func findOperation(app core.App, id, kind, scope, owner string) (*core.Record, error) {
	return app.FindFirstRecordByFilter(Collection, "id = {:id} && kind = {:kind} && "+scope+" = {:owner}",
		dbx.Params{"id": id, "kind": kind, "owner": owner})
}

func (s *Operations) CancelExport(app core.App, id, company string) error {
	return s.cancel(app, id, "export", "company", company)
}

func (s *Operations) CancelRestore(app core.App, id, user string) error {
	return s.cancel(app, id, "restore", "requester", user)
}

func (s *Operations) cancel(app core.App, id, kind, scope, owner string) error {
	var name string
	err := app.RunInTransaction(func(tx core.App) error {
		rec, err := findOperation(tx, id, kind, scope, owner)
		if err != nil {
			return err
		}
		if rec.GetString("state") == "completed" {
			return ErrConflict
		}
		name = rec.GetString("archive")
		rec.Set("archive", "")
		rec.Set("archive_sha256", "")
		rec.Set("state", "cancelled")
		return tx.Save(rec)
	})
	if err != nil {
		return err
	}
	return s.removeArchive(name)
}

func (s *Operations) path(name string) string {
	if !safeSegment(name) || !strings.HasPrefix(name, "bundle-") {
		return ""
	}
	return filepath.Join(s.dir(), name)
}

// ArchivePath is where an operation's bundle is stored.
func ArchivePath(app core.App, operation *core.Record) string {
	return (&Operations{app: app}).path(operation.GetString("archive"))
}

// RemoveArchive deletes an operation's stored bundle by name in this installation.
func RemoveArchive(app core.App, name string) error {
	return (&Operations{app: app}).removeArchive(name)
}

func (s *Operations) removeArchive(name string) error {
	if path := s.path(name); path != "" {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Operations) Download(app core.App, id, company, capability string, expires int64) (*os.File, string, error) {
	rec, err := findOperation(app, id, "export", "company", company)
	if err != nil {
		return nil, "", err
	}
	now := time.Now()
	if expires <= now.Unix() || subtle.ConstantTimeCompare([]byte(capability), []byte(downloadCapability(rec, expires))) != 1 {
		return nil, "", sql.ErrNoRows
	}
	if !rec.GetDateTime("expires_at").Time().After(now) || rec.GetString("state") == "expired" {
		return nil, "", ErrExpired
	}
	if rec.GetString("state") != "ready" {
		return nil, "", ErrConflict
	}
	f, err := os.Open(s.path(rec.GetString("archive")))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", ErrExpired
	}
	return f, rec.GetString("archive_sha256"), err
}

func (s *Operations) Handlers() []jobs.Handler {
	return []jobs.Handler{
		{Queue: jobs.Job, Kind: ExportKind, Serial: true, Run: s.exportJob},
		{Queue: jobs.Job, Kind: RestoreKind, Run: s.restoreJob},
		{Queue: jobs.Job, Kind: PruneKind, Serial: true, Run: s.pruneJob},
	}
}

func activeOperation(tx core.App, id, work string) (*core.Record, error) {
	rec, err := tx.FindRecordById(Collection, id)
	if err != nil {
		return nil, err
	}
	state := rec.GetString("state")
	if rec.GetString("work_id") != work || state != "pending" && state != "running" {
		return nil, ErrConflict
	}
	return rec, nil
}

func (s *Operations) claim(lease *jobs.Lease) (*core.Record, error) {
	work := lease.Work()
	var id string
	if err := json.Unmarshal(work.Payload, &id); err != nil {
		return nil, err
	}
	var rec *core.Record
	err := lease.Transaction(func(tx core.App) error {
		var err error
		rec, err = activeOperation(tx, id, work.ID)
		if err != nil {
			return err
		}
		rec.Set("state", "running")
		return tx.Save(rec)
	})
	return rec, err
}

func (s *Operations) permit(app core.App, rec *core.Record) error {
	user, err := app.FindRecordById(auth.CollectionUsers, rec.GetString("requester"))
	if err != nil {
		return err
	}
	actor, err := s.policy.ResolvePrincipal(app, user)
	if err != nil {
		return err
	}
	if rec.GetString("kind") == "restore" {
		_, err = s.policy.AuthorizeStaffOnboarding(app, actor)
	} else {
		var tenant *access.AuthorizedTenant
		tenant, err = s.policy.AuthorizeCompanyByID(app, actor, rec.GetString("company"), OwnerOptions)
		if err == nil && (tenant.Membership == nil || tenant.Membership.GetString("role") != string(auth.RoleOwner)) {
			err = access.ErrAccessDenied
		}
	}
	return err
}

func (s *Operations) fail(ctx context.Context, lease *jobs.Lease, rec *core.Record, msg string, cause error) error {
	if errors.Is(cause, ErrConflict) {
		return nil
	}
	if ctx.Err() != nil || errors.Is(cause, jobs.ErrLeaseLost) {
		return cause
	}
	s.app.Logger().Warn("tenant backup operation failed", "operation", rec.Id, "error", cause)
	err := lease.Transaction(func(tx core.App) error {
		current, err := activeOperation(tx, rec.Id, lease.Work().ID)
		if err != nil {
			return err
		}
		current.Set("state", "failed")
		current.Set("failure", msg)
		return tx.Save(current)
	})
	if err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	return jobs.ErrPermanent
}

func (s *Operations) exportJob(parent context.Context, lease *jobs.Lease) error {
	rec, err := s.claim(lease)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	if err := s.permit(s.app, rec); err != nil {
		return s.fail(parent, lease, rec, "The requester no longer has permission to export this company.", err)
	}
	f, err := s.temp()
	if err != nil {
		return err
	}
	published := false
	defer func() {
		_ = f.Close()
		if !published {
			_ = os.Remove(f.Name())
		}
	}()
	if err := Export(ctx, s.app, rec.GetString("company"), f); err != nil {
		return s.fail(parent, lease, rec, "Could not export the company. Check bundle size, source files and the server log.", err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	digest, err := archiveHash(ctx, f.Name())
	if err != nil {
		return err
	}
	err = lease.Transaction(func(tx core.App) error {
		current, err := activeOperation(tx, rec.Id, lease.Work().ID)
		if err != nil {
			return err
		}
		if err := s.permit(tx, current); err != nil {
			return err
		}
		current.Set("state", "ready")
		current.Set("archive", filepath.Base(f.Name()))
		current.Set("archive_sha256", digest)
		current.Set("expires_at", time.Now().Add(retention))
		return tx.Save(current)
	})
	if err != nil {
		return s.fail(parent, lease, rec, "Could not make the backup available.", err)
	}
	published = true
	return nil
}

func (s *Operations) restoreJob(parent context.Context, lease *jobs.Lease) error {
	rec, err := s.claim(lease)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	trusted, err := TrustedKeys(s.app.DataDir(), s.trusted)
	if err != nil {
		return err
	}
	name := rec.GetString("archive")
	digest, err := archiveHash(ctx, s.path(name))
	if err != nil || digest != rec.GetString("archive_sha256") {
		return s.fail(parent, lease, rec, "The uploaded backup changed after inspection or could not be read.", errors.Join(errors.New("restore upload checksum verification failed"), err))
	}
	fenced := func(fn func(core.App) error) error {
		return lease.Transaction(func(tx core.App) error {
			current, err := activeOperation(tx, rec.Id, lease.Work().ID)
			if err != nil {
				return err
			}
			if err := s.permit(tx, current); err != nil {
				return err
			}
			return fn(tx)
		})
	}
	_, err = restore(ctx, s.app, fenced, s.path(name), trusted, rec.GetString("requester"), restoreOptions{
		commit: func(tx core.App, result Company) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			rec.Set("state", "completed")
			rec.Set("company", result.ID)
			rec.Set("archive", "")
			rec.Set("archive_sha256", "")
			return tx.Save(rec)
		},
	})
	if err != nil {
		return s.fail(parent, lease, rec, "Restore failed. No company was created. Check the server log for details.", err)
	}
	if err := s.removeArchive(name); err != nil {
		s.app.Logger().Warn("remove restored upload", "operation", rec.Id, "error", err)
	}
	return nil
}

func (s *Operations) pruneJob(_ context.Context, lease *jobs.Lease) error {
	return s.prune(lease.Transaction, time.Now())
}

func (s *Operations) Prune(now time.Time) error {
	return s.prune(s.app.RunInTransaction, now)
}

func (s *Operations) prune(transact transaction, now time.Time) error {
	for {
		var names []string
		err := transact(func(tx core.App) error {
			recs, err := tx.FindRecordsByFilter(Collection,
				"expires_at != '' && expires_at <= {:now} && (state = 'ready' || state = 'preview' || state = 'failed')",
				"expires_at", 100, 0, dbx.Params{"now": now.UTC().Format(types.DefaultDateLayout)})
			if err != nil {
				return err
			}
			for _, rec := range recs {
				names = append(names, rec.GetString("archive"))
				rec.Set("state", "expired")
				rec.Set("archive", "")
				rec.Set("archive_sha256", "")
				if err := tx.Save(rec); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := s.removeArchive(name); err != nil {
				return fmt.Errorf("prune backup: %w", err)
			}
		}
		if len(names) == 0 {
			return reapInterrupted(s.app, now)
		}
	}
}

func archiveHash(ctx context.Context, filename string) (string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(contextReader{ctx, f}, maxArchiveBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxArchiveBytes {
		return "", errors.New("archive exceeds the backup size limit")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
