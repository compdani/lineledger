package admin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/spf13/cobra"
)

// StorageCheck is one operator-visible storage assertion.
type StorageCheck struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	Status string `json:"status"` // pass, warning or failure
}

// StorageReport is the measured state of the storage configuration.
type StorageReport struct {
	Checks   []StorageCheck `json:"checks"`
	Failures int            `json:"failures"`
	Warnings int            `json:"warnings"`
}

// RunStorageCheck proves where uploads live with a write/read/delete round trip
// and verifies that stored attachment and logo references resolve. For S3 it
// also checks that each probe object refuses an anonymous HTTP request.
func RunStorageCheck(app core.App, probes bool) (StorageReport, error) {
	report := StorageReport{Checks: []StorageCheck{}}
	add := func(name, detail, status string) {
		report.Checks = append(report.Checks, StorageCheck{Name: name, Detail: detail, Status: status})
		switch status {
		case "failure":
			report.Failures++
		case "warning":
			report.Warnings++
		}
	}

	if app == nil {
		return report, errors.New("storage check requires an app")
	}
	dataDir := app.DataDir()
	mode := "local filesystem"
	if app.Settings().S3.Enabled {
		mode = "s3 bucket " + app.Settings().S3.Bucket
	}
	add("uploads", mode, "pass")

	if probes {
		path := filepath.Join(dataDir, ".lineledger-storage-check-"+randomToken(8))
		payload := []byte("lineledger storage check " + randomToken(8))
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			add("data directory", "write failed: "+err.Error(), "failure")
		} else {
			read, err := os.ReadFile(path)
			if err != nil || string(read) != string(payload) {
				add("data directory", "read back different bytes", "failure")
			} else {
				add("data directory", "write + read + delete", "pass")
			}
			if err := os.Remove(path); err != nil {
				add("data directory", "probe file could not be removed: "+err.Error(), "failure")
			}
		}

		for _, probe := range []struct {
			name string
			open func() (*filesystem.System, error)
			s3   core.S3Config
		}{
			{"file storage", app.NewFilesystem, app.Settings().S3},
			{"backups", app.NewBackupsFilesystem, app.Settings().Backups.S3},
		} {
			if err := probeStorage(probe.open, probe.s3, payload); err != nil {
				add(probe.name, err.Error(), "failure")
			} else {
				detail := "write + read + delete"
				if probe.s3.Enabled {
					detail += "; anonymous reads refused"
				}
				add(probe.name, detail, "pass")
			}
		}
	}

	fsys, err := app.NewFilesystem()
	if err != nil {
		add("stored files", "cannot be opened: "+err.Error(), "failure")
		return report, nil
	}
	defer fsys.Close()

	missing := 0
	totalFiles := 0
	checkRecords := func(collection string, filter string) {
		col, err := app.FindCollectionByNameOrId(collection)
		if err != nil {
			add(collection, "cannot be opened: "+err.Error(), "failure")
			return
		}
		records, err := app.FindRecordsByFilter(col.Name, filter, "", 0, 0)
		if err != nil {
			add(collection, "cannot be read: "+err.Error(), "failure")
			return
		}
		for _, rec := range records {
			for _, field := range rec.Collection().Fields {
				if _, ok := field.(*core.FileField); !ok {
					continue
				}
				for _, path := range recordFileField(rec, field.GetName()) {
					totalFiles++
					if ok, err := fsys.Exists(path); err != nil || !ok {
						missing++
					}
				}
			}
		}
	}
	checkRecords("attachments", "id != ''")
	checkRecords("companies", "id != ''")
	bundles, err := app.FindRecordsByFilter(backup.Collection, "archive != ''", "", 0, 0)
	if err != nil {
		add("tenant bundles", "cannot be read: "+err.Error(), "failure")
	} else {
		for _, bundle := range bundles {
			totalFiles++
			info, err := os.Stat(backup.ArchivePath(app, bundle))
			if err != nil || !info.Mode().IsRegular() {
				missing++
			}
		}
	}
	if missing > 0 {
		add("stored files", fmt.Sprintf("%d of %d file reference(s) do not resolve", missing, totalFiles), "failure")
	} else {
		add("stored files", fmt.Sprintf("all %d file reference(s) resolve", totalFiles), "pass")
	}
	return report, nil
}

func probeStorage(open func() (*filesystem.System, error), s3 core.S3Config, payload []byte) (err error) {
	fsys, err := open()
	if err != nil {
		return fmt.Errorf("cannot be constructed: %w", err)
	}
	defer func() { err = errors.Join(err, fsys.Close()) }()
	key := ".lineledger-storage-check/" + randomToken(8) + ".txt"
	if err := fsys.Upload(payload, key); err != nil {
		return fmt.Errorf("write failed: %w", err)
	}
	defer func() {
		if removeErr := fsys.Delete(key); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("probe object could not be deleted: %w", removeErr))
			return
		}
		if exists, existsErr := fsys.Exists(key); existsErr != nil || exists {
			err = errors.Join(err, errors.New("could not confirm removal of the probe object"), existsErr)
		}
	}()
	reader, err := fsys.GetReader(key)
	if err != nil {
		return fmt.Errorf("open written probe: %w", err)
	}
	read, err := io.ReadAll(io.LimitReader(reader, int64(len(payload)+1)))
	if err := errors.Join(err, reader.Close()); err != nil {
		return fmt.Errorf("read probe: %w", err)
	}
	if !bytes.Equal(read, payload) {
		return errors.New("read back different bytes")
	}
	if s3.Enabled {
		return probeAnonymousStorageRead(s3, key)
	}
	return nil
}

func probeAnonymousStorageRead(config core.S3Config, key string) error {
	endpoint := config.Endpoint
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	target, err := url.Parse(endpoint)
	if err != nil || target.Host == "" || target.User != nil ||
		(target.Scheme != "http" && target.Scheme != "https") {
		return errors.New("invalid S3 endpoint for the anonymous exposure probe")
	}
	target.RawQuery = ""
	target.Fragment = ""
	if config.ForcePathStyle {
		target = target.JoinPath(config.Bucket, key)
	} else {
		target.Host = config.Bucket + "." + target.Host
		target = target.JoinPath(key)
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Get(target.String())
	if err != nil {
		return fmt.Errorf("anonymous exposure probe failed: %w", err)
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return fmt.Errorf("storage probe object is publicly readable (HTTP %d)", response.StatusCode)
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden ||
		response.StatusCode == http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("could not determine anonymous storage access (HTTP %d)", response.StatusCode)
	}
}

func newStorageCheckCommand(app *pocketbase.PocketBase) *cobra.Command {
	var skipProbes bool
	command := &cobra.Command{
		Use:   "storage:check",
		Short: "Verify the attachment and backup storage configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := RunStorageCheck(app, !skipProbes)
			if err != nil {
				return err
			}
			for _, check := range report.Checks {
				status := strings.ToUpper(check.Status)
				fmt.Fprintf(cmd.OutOrStdout(), "%-8s %-18s %s\n", status, check.Name, check.Detail)
			}
			if report.Failures > 0 {
				return fmt.Errorf("storage check found %d problem(s)", report.Failures)
			}
			if report.Warnings > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Storage is usable, with %d warning(s).\n", report.Warnings)
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "Storage configuration checks out.")
			}
			return nil
		},
	}
	command.Flags().BoolVar(&skipProbes, "skip-probes", false, "only report configuration; skip the round-trip probes")
	app.RootCmd.AddCommand(command)
	return command
}
