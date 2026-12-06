package migrations

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	m "ganigeorgiev.com/pocketbase/pocketbase/migrations"
)

func init() {
	m.Register(func(app core.App) error {
		_, err := app.DB().NewQuery(`CREATE TABLE ll_company_file_cleanup (
			company TEXT NOT NULL,
			storage TEXT NOT NULL,
			path TEXT NOT NULL,
			PRIMARY KEY (company, storage, path)
		)`).Execute()
		return err
	}, func(app core.App) error {
		_, err := app.DB().NewQuery("DROP TABLE ll_company_file_cleanup").Execute()
		return err
	})
}
