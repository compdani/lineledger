package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/spf13/cobra"
)

func registerBackupCLI(app *pocketbase.PocketBase, operations *backup.Operations, extraKeys string) {
	var company, output string
	var exportSync bool
	export := &cobra.Command{
		Use: "backup:export", Short: "Export a signed company backup", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if company == "" {
				return errors.New("--company is required")
			}
			c, err := app.FindFirstRecordByFilter("companies", "(id = {:company} || slug = {:company}) && active = true && deleted_at = ''", dbx.Params{"company": company})
			if err != nil {
				return err
			}
			if !exportSync {
				owner, err := app.FindFirstRecordByFilter("company_members", "company = {:company} && active = true && role = 'owner'", dbx.Params{"company": c.Id})
				if err != nil {
					return err
				}
				status, err := operations.StartExport(app, c.Id, owner.GetString("user"))
				if err != nil {
					return err
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(status)
			}
			if output == "" {
				return errors.New("--sync requires --output")
			}
			f, err := os.CreateTemp(filepath.Dir(output), ".lineledger-backup-")
			if err != nil {
				return err
			}
			defer os.Remove(f.Name())
			err = backup.Export(cmd.Context(), app, c.Id, f)
			if err := errors.Join(err, f.Close()); err != nil {
				return err
			}
			if err := os.Link(f.Name(), output); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), output)
			return err
		},
	}
	export.Flags().StringVar(&company, "company", "", "company ID or slug")
	export.Flags().StringVar(&output, "output", "", "destination ZIP for a synchronous export")
	export.Flags().BoolVar(&exportSync, "sync", false, "export in this process")

	var user string
	var dryRun, importSync bool
	restore := &cobra.Command{
		Use: "backup:import bundle.zip", Short: "Restore a signed bundle into a new company", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			keys, err := backup.TrustedKeys(app.DataDir(), extraKeys)
			if err != nil {
				return err
			}
			out := json.NewEncoder(cmd.OutOrStdout())
			if dryRun {
				preview, err := backup.PreviewBundle(cmd.Context(), app, args[0], keys)
				if err != nil {
					return err
				}
				return out.Encode(preview)
			}
			if user == "" {
				return errors.New("--user is required")
			}
			u, err := app.FindRecordById("users", user)
			if err != nil || !auth.IsStaffEligible(u) {
				return errors.New("--user must identify an active staff user with verified email")
			}
			if importSync {
				result, err := backup.Restore(cmd.Context(), app, args[0], keys, user)
				if err != nil {
					return err
				}
				return out.Encode(result)
			}
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			stage, err := operations.Stage(cmd.Context(), app, f, user)
			if err != nil {
				return err
			}
			status, err := operations.Confirm(app, stage.ID, user)
			if err != nil {
				return err
			}
			return out.Encode(status)
		},
	}
	restore.Flags().StringVar(&user, "user", "", "staff user ID who will own the restored company")
	restore.Flags().BoolVar(&dryRun, "dry-run", false, "inspect the bundle without restoring it")
	restore.Flags().BoolVar(&importSync, "sync", false, "restore in this process")
	prune := &cobra.Command{
		Use: "backups:prune-expired", Short: "Remove expired tenant backup archives", Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error { return operations.Prune(time.Now()) },
	}
	publicKey := &cobra.Command{
		Use: "backup:public-key", Short: "Print this installation's tenant backup verification key", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			keys, err := backup.TrustedKeys(app.DataDir(), "")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), hex.EncodeToString(keys[0]))
			return err
		},
	}
	app.RootCmd.AddCommand(export, restore, prune, publicKey)
}
