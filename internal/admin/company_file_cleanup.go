package admin

import (
	"errors"
	"fmt"
	"os"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/backup"
)

func queueCompanyFileCleanup(tx core.App, companyID string, files, archives []string) error {
	queue := func(storage string, paths []string) error {
		for _, path := range paths {
			if _, err := tx.DB().NewQuery(`INSERT OR IGNORE INTO ll_company_file_cleanup (company, storage, path)
				VALUES ({:company}, {:storage}, {:path})`).
				Bind(dbx.Params{"company": companyID, "storage": storage, "path": path}).Execute(); err != nil {
				return err
			}
		}
		return nil
	}
	if err := queue("files", files); err != nil {
		return err
	}
	return queue("archives", archives)
}

// RegisterCompanyFileCleanup retries files left behind after a wipe or purge,
// including work interrupted between database commit and storage deletion.
func (s *Service) RegisterCompanyFileCleanup() error {
	cleanup := func() { s.finishCompanyFileCleanup("") }
	if err := s.app.Cron().Add("ll_company_file_cleanup", "*/10 * * * *", cleanup); err != nil {
		return err
	}
	cleanup()
	return nil
}

func (s *Service) finishCompanyFileCleanup(companyID string) bool {
	if err := drainCompanyFileCleanup(s.app, companyID); err != nil {
		s.app.Logger().Error("company file cleanup pending", "company", companyID, "error", err)
		return false
	}
	return true
}

func drainCompanyFileCleanup(app core.App, companyID string) error {
	var rows []struct {
		Company string `db:"company"`
		Storage string `db:"storage"`
		Path    string `db:"path"`
	}
	if err := app.DB().NewQuery(`SELECT company, storage, path FROM ll_company_file_cleanup
		WHERE {:company} = '' OR company = {:company}`).Bind(dbx.Params{"company": companyID}).All(&rows); err != nil {
		return err
	}
	var fsys *filesystem.System
	var storageErr error
	var failures []error
	for _, row := range rows {
		var err error
		switch row.Storage {
		case "archives":
			err = backup.RemoveArchive(app, row.Path)
		case "files":
			if fsys == nil && storageErr == nil {
				fsys, storageErr = app.NewFilesystem()
				if fsys != nil {
					defer fsys.Close()
				}
			}
			if storageErr != nil {
				continue
			}
			err = fsys.Delete(row.Path)
		default:
			failures = append(failures, fmt.Errorf("unknown file storage %q", row.Storage))
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, filesystem.ErrNotFound) {
			failures = append(failures, fmt.Errorf("delete %s %q: %w", row.Storage, row.Path, err))
			continue
		}
		if _, err := app.DB().Delete("ll_company_file_cleanup", dbx.HashExp{
			"company": row.Company, "storage": row.Storage, "path": row.Path,
		}).Execute(); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(append(failures, storageErr)...)
}
