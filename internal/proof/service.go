package proof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/spf13/cobra"
)

var errRollback = errors.New("proof scenario complete; roll back the fixture")

// Generate builds, validates and publishes one proof scenario. The database
// fixture is always rolled back; only the manifest and ZIP survive.
func Generate(ctx context.Context, app core.App, key string, perYear int, now time.Time) (Manifest, error) {
	if app == nil {
		return Manifest{}, errors.New("proof: requires a PocketBase app")
	}
	if !validTests[key] {
		return Manifest{}, fmt.Errorf("Unknown test '%s'. Use test-1, test-2, or test-3.", key)
	}
	policy := access.New()
	var manifest Manifest
	err := app.RunInTransaction(func(tx core.App) error {
		value, err := build(ctx, tx, policy, key, perYear, now)
		if err != nil {
			return err
		}
		validated, err := validate(ctx, tx, policy, value)
		if err != nil {
			return err
		}
		manifest, err = PublishArtifacts(ctx, tx, policy, value, validated, now)
		if err != nil {
			return err
		}
		return errRollback
	})
	if errors.Is(err, errRollback) {
		return manifest, nil
	}
	if err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// RegisterCLI adds `proof-generate [test] [--per-year=500]`.
func RegisterCLI(app *pocketbase.PocketBase) {
	if app == nil || app.RootCmd == nil {
		return
	}
	var perYear int
	command := &cobra.Command{
		Use:          "proof:generate [test]",
		Aliases:      []string{"proof-generate"},
		Short:        "Generate verification artifacts (reports + source data) for the public proof page",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			keys := []string{TestOne, TestTwo, TestThree}
			if len(args) == 1 {
				keys = []string{strings.TrimSpace(args[0])}
			}
			allPassed := true
			for _, key := range keys {
				if !validTests[key] {
					return fmt.Errorf("Unknown test '%s'. Use test-1, test-2, or test-3.", key)
				}
				fmt.Fprintf(command.OutOrStdout(), "Generating %s…\n", key)
				manifest, err := Generate(command.Context(), app, key, perYear, time.Now())
				if err != nil {
					allPassed = false
					fmt.Fprintf(command.ErrOrStderr(), "  %s failed: %v\n", key, err)
					continue
				}
				if manifest.Passed {
					fmt.Fprintf(command.OutOrStdout(), "  PASSED — %s\n", manifest.Title)
				} else {
					fmt.Fprintf(command.OutOrStdout(), "  FAILED — %s\n", manifest.Title)
					allPassed = false
				}
				for _, point := range manifest.Checkpoints {
					for _, item := range point.Checks {
						mark := "✗"
						if item.Passed {
							mark = "✓"
						}
						fmt.Fprintf(command.OutOrStdout(), "    %s %s: %s (%s)\n", mark, point.Label, item.Name, item.Detail)
					}
				}
				fmt.Fprintf(command.OutOrStdout(), "    %s\n", manifest.Audit.Detail)
			}
			fmt.Fprintf(command.OutOrStdout(), "\nArtifacts written to %s\n", ArtifactDirectory(app))
			if !allPassed {
				return errors.New("one or more proof tests failed")
			}
			return nil
		},
	}
	command.Flags().IntVar(&perYear, "per-year", defaultPerYear, "Transactions per fiscal year for Test 1")
	app.RootCmd.AddCommand(command)
}

// RegisterRoutes mounts the public verification JSON and download a bundle.
// The page itself is the public Vue route /verification. Neither endpoint
// requires authentication; the ZIP contains only the disposable proof company.
func RegisterRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	_ = policy
	r.GET("/api/lineledger/verification", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		manifests, err := publishedManifests(e.App)
		if err != nil {
			return e.InternalServerError("Couldn't load verification artifacts.", err)
		}
		return e.JSON(http.StatusOK, map[string]any{"manifests": manifests})
	})
	r.GET("/verification/download/{test}", func(e *core.RequestEvent) error {
		key := e.Request.PathValue("test")
		if !validTests[key] {
			return e.NotFoundError("", nil)
		}
		path := ZipPath(e.App, key)
		file, err := os.Open(path)
		if err != nil {
			return e.NotFoundError("", nil)
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.IsDir() {
			return e.NotFoundError("", nil)
		}
		e.Response.Header().Set("Content-Type", "application/zip")
		e.Response.Header().Set("Content-Disposition", `attachment; filename="lineledger-proof-`+key+`.zip"`)
		e.Response.Header().Set("X-Content-Type-Options", "nosniff")
		e.Response.Header().Set("Cache-Control", "no-store")
		http.ServeContent(e.Response, e.Request, info.Name(), info.ModTime(), file)
		return nil
	})
}

func publishedManifests(app core.App) ([]Manifest, error) {
	directory := ArtifactDirectory(app)
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return []Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	manifests := make([]Manifest, 0, len(names))
	for _, name := range names {
		file, err := os.Open(filepath.Join(directory, name))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, 4<<20))
		_ = file.Close()
		if err != nil {
			continue
		}
		var manifest Manifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			continue
		}
		manifests = append(manifests, manifest)
	}
	return manifests, nil
}
