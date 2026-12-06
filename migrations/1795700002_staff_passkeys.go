package migrations

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	m "ganigeorgiev.com/pocketbase/pocketbase/migrations"
)

// staffMFARule matches auth.StaffMFARule: every staff sign-in but a passkey
// still asks for the emailed code.
const staffMFARule = `@request.context != "passkey"`

func init() {
	m.Register(func(app core.App) error {
		users, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			return err
		}
		users.Passkey.Enabled = true
		users.MFA.Rule = staffMFARule
		return app.Save(users)
	}, func(app core.App) error {
		users, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			return err
		}
		users.Passkey.Enabled = false
		users.MFA.Rule = ""
		return app.Save(users)
	})
}
