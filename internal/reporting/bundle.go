package reporting

import (
	"archive/zip"
	"fmt"
	"io"
	"strings"

	"github.com/compdani/lineledger/internal/companies"
)

// BundleReport is one memorized report inside a ZIP bundle.
type BundleReport struct {
	Name   string
	Result Result
}

// FileName is the report's Laravel-style export filename without extension,
// e.g. income-statement-2025-01-01-2025-12-31.
func FileName(key string, result Result) string {
	prefix := ""
	if strings.HasPrefix(key, "report-groups.") {
		prefix, key = "combined-", strings.TrimPrefix(key, "report-groups.")
	}
	name := strings.TrimPrefix(key, "reports.")
	if result.Parameters.AsOf != "" {
		name += "-" + result.Parameters.AsOf
	} else if result.Parameters.Start != "" {
		name += "-" + result.Parameters.Start + "-" + result.Parameters.End
	}
	return prefix + name
}

// PrintBundleZIP writes a memorized report group as a ZIP of PDFs, mirroring
// Laravel's ReportBundleBuilder. Duplicate filenames are disambiguated with the
// memorized report's name and then a numeric suffix.
func PrintBundleZIP(out io.Writer, company string, reports []BundleReport) error {
	if len(reports) == 0 {
		return fmt.Errorf("no renderable reports")
	}
	archive := zip.NewWriter(out)
	files := make(map[string]bool, len(reports))
	for _, report := range reports {
		filename := uniqueBundleName(files, FileName(report.Result.Key, report.Result)+".pdf", report.Name)
		entry, err := archive.Create(filename)
		if err != nil {
			return err
		}
		if err := PrintPDF(entry, company, report.Result); err != nil {
			return err
		}
	}
	return archive.Close()
}

func uniqueBundleName(files map[string]bool, filename, reportName string) string {
	if !files[filename] {
		files[filename] = true
		return filename
	}
	slug := companies.Slugify(reportName)
	candidate := filename
	if slug != "" {
		candidate = slug + "-" + filename
	}
	if !files[candidate] {
		files[candidate] = true
		return candidate
	}
	base, extension := candidate, ""
	if dot := strings.LastIndex(candidate, "."); dot >= 0 {
		base, extension = candidate[:dot], candidate[dot:]
	}
	for i := 2; ; i++ {
		next := fmt.Sprintf("%s-%d%s", base, i, extension)
		if !files[next] {
			files[next] = true
			return next
		}
	}
}
