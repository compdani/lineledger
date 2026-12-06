package quickbooks

import (
	"embed"
	"regexp"
)

// These bytes come from Laravel's MigrationTemplateController and CsvExporter.
// Keep the header order, example rows, and CSV quoting the same.
//
//go:embed templates/*.csv
var templateFiles embed.FS

var templateStepPattern = regexp.MustCompile(`^[a-z_]+$`)

// DownloadTemplate returns the original filename and CSV for a wizard step.
func DownloadTemplate(step string) (filename string, content []byte, ok bool) {
	if !templateStepPattern.MatchString(step) {
		return "", nil, false
	}
	filename = "qb-import-" + step + "-template.csv"
	content, err := templateFiles.ReadFile("templates/" + filename)
	if err != nil {
		return "", nil, false
	}
	return filename, content, true
}
