package web

import (
	"io"
	"mime"
	"net/http"
	"os"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/reporting"
)

func sendReportExport(e *core.RequestEvent, format, name string, reports ...reporting.Result) error {
	var mimeType string
	var write func(io.Writer, []reporting.Result) error
	switch format {
	case "csv":
		mimeType, write = "text/csv; charset=UTF-8", reporting.ExportCSV
	case "xlsx":
		mimeType, write = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", reporting.ExportXLSX
	default:
		return e.BadRequestError("Choose csv or xlsx.", nil)
	}
	file, err := os.CreateTemp("", "lineledger-report-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := write(file, reports); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + "." + format}))
	return e.Stream(http.StatusOK, mimeType, file)
}
