package admin

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/spf13/cobra"
)

// ProvisionInput is the operator-supplied first site admin.
type ProvisionInput struct {
	Name     string
	Email    string
	Password string
}

// ProvisionFirstSiteAdmin creates (or promotes) exactly one site admin and
// refuses when any site admin already exists. This is the console-only
// bootstrap: the public registration API always pins site_admin=false, so a
// fresh deployment cannot be claimed by whoever registers first.
func ProvisionFirstSiteAdmin(app core.App, in ProvisionInput) (*core.Record, error) {
	name := strings.TrimSpace(in.Name)
	email := auth.NormalizeEmail(in.Email)
	if name == "" || len([]rune(name)) > 255 || hasControl(name) {
		return nil, fmt.Errorf("admin: a valid name is required")
	}
	if parsed, err := mail.ParseAddress(email); err != nil || !strings.EqualFold(parsed.Address, email) {
		return nil, fmt.Errorf("admin: a valid email is required")
	}
	if err := auth.ValidateNewStaffPassword(context.Background(), in.Password); err != nil {
		return nil, fmt.Errorf("admin: %w", err)
	}
	var admin *core.Record
	err := app.RunInTransaction(func(tx core.App) error {
		var existing int
		if err := tx.DB().NewQuery(`SELECT COUNT(*) FROM users WHERE site_admin = 1`).Row(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return errors.New("admin: a site admin already exists; grant further admins from the site admin console")
		}
		user, err := tx.FindFirstRecordByFilter(auth.CollectionUsers, "email = {:email}", map[string]any{"email": email})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if user == nil {
			col, err := tx.FindCollectionByNameOrId(auth.CollectionUsers)
			if err != nil {
				return err
			}
			user = core.NewRecord(col)
			user.SetEmail(email)
		} else if err := revokeUserCredentials(tx, user.Id, time.Now()); err != nil {
			// Someone may have registered this address before the operator did.
			// Nothing they set up survives: password, sessions, keys and grants.
			return err
		}
		user.Set("name", name)
		user.SetPassword(in.Password)
		user.RefreshTokenKey()
		user.Set("active", true)
		user.Set("verified", true)
		user.Set("site_admin", true)
		user.Set("disabled_at", "")
		user.Set("disabled_by", "")
		user.Set("disabled_reason", "")
		if err := tx.Save(user); err != nil {
			return err
		}
		if err := tx.DeleteAllMFAsByRecord(user); err != nil {
			return err
		}
		if err := tx.DeleteAllOTPsByRecord(user); err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(auth.CollectionSecurityEvents)
		if err != nil {
			return err
		}
		event := core.NewRecord(col)
		event.Set("recorded_at", time.Now().UTC())
		event.Set("event", "site_admin_provisioned")
		event.Set("actor_collection", auth.CollectionUsers)
		event.Set("actor_id", user.Id)
		event.Set("user", user.Id)
		event.Set("attempted_email", user.Email())
		event.Set("metadata", map[string]any{"source": "console"})
		if err := tx.Save(event); err != nil {
			return err
		}
		admin = user
		return nil
	})
	if err != nil {
		return nil, err
	}
	return admin, nil
}

func newProvisionCommand(app *pocketbase.PocketBase) *cobra.Command {
	var name, email string
	command := &cobra.Command{
		Use:   "admin:provision",
		Short: "Create the first site admin (console only; refuses when one exists)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Not a flag: arguments are visible to other users of the machine.
			password := os.Getenv("LINELEDGER_ADMIN_PASSWORD")
			if password == "" {
				line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				if err != nil && line == "" {
					return errors.New("admin: pass the password on standard input or in LINELEDGER_ADMIN_PASSWORD")
				}
				password = strings.TrimRight(line, "\r\n")
			}
			admin, err := ProvisionFirstSiteAdmin(app, ProvisionInput{Name: name, Email: email, Password: password})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Site admin ready: %s\n", admin.Email())
			return nil
		},
	}
	command.Flags().StringVar(&name, "name", "", "display name for the first site admin")
	command.Flags().StringVar(&email, "email", "", "email address for the first site admin")
	app.RootCmd.AddCommand(command)
	return command
}

// RegisterCLI adds the console-only provisioning command. Everything else the
// admin console does stays behind the authenticated HTTP routes.
func RegisterCLI(app *pocketbase.PocketBase) {
	newProvisionCommand(app)
	newStorageCheckCommand(app)
}

func randomToken(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
