package apiv1

import (
	"database/sql"
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// checkDeleteReferences permits PocketBase to clear optional single references
// within the record's company. Other references block the delete.
func checkDeleteReferences(app core.App, record *core.Record, conflictMessage string) error {
	refs, err := app.FindCollectionReferences(record.Collection())
	if err != nil {
		return err
	}
	for col, fields := range refs {
		if col.IsView() {
			continue
		}
		for _, field := range fields {
			relation := field.(*core.RelationField)
			params := dbx.Params{"record": record.Id}
			filter := relation.Name + " = {:record}"
			switch {
			case relation.IsMultiple():
				filter = relation.Name + " ?= {:record}"
			case !relation.Required && !relation.CascadeDelete && col.Fields.GetByName("company") != nil:
				filter += " && company != {:company}"
				params["company"] = record.GetString("company")
			}
			_, err := app.FindFirstRecordByFilter(col.Name, filter, params)
			if err == nil {
				return &clientError{http.StatusConflict, conflictMessage}
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	return nil
}
