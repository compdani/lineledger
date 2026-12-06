package companies

import (
	"encoding/json"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// SalesDocumentSettings returns which fields sales documents show, for the
// forms that use them. The rest of the invoice settings stay under Settings.
func SalesDocumentSettings(app core.App, company *core.Record) (map[string]any, error) {
	view, err := invoiceSettingsView(app, company)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	var all map[string]any
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	out := map[string]any{"statement_columns": view.StatementColumns}
	for key, value := range all {
		if _, ok := value.(bool); ok && strings.HasPrefix(key, "show_") {
			out[key] = value
		}
	}
	return out, nil
}
