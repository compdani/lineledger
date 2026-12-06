package web

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/compdani/lineledger/internal/reporting"
)

const indexFile = "index.html"

// immutableAssetPrefixes are build output directories whose contents are
// content-hashed by Vite or another bundler. A missing file below one of these
// prefixes is a 404, never an SPA fallback.
var immutableAssetPrefixes = []string{"assets"}

// staticAssetPrefixes are reserved static locations that must not be shadowed
// by the SPA fallback.
var staticAssetPrefixes = []string{"assets", "static", "fonts"}

type spaHandler struct {
	fsys fs.FS
	csp  string
}

// NewSPAHandler builds a strict single-page-application handler from an
// arbitrary fs.FS. The filesystem must contain a root index.html. Unknown
// extensionless GET/HEAD paths receive index.html; API, operator, and static
// asset paths never do.
func NewSPAHandler(fsys fs.FS) (http.Handler, error) {
	return NewSPAHandlerWithCSP(fsys, "")
}

// NewSPAHandlerWithCSP is NewSPAHandler plus a Content-Security-Policy header
// on the application shell. The CSP is supplied by the server so optional
// integrations such as Turnstile can appear in it only when configured.
func NewSPAHandlerWithCSP(fsys fs.FS, csp string) (http.Handler, error) {
	if fsys == nil {
		return nil, errors.New("web: nil SPA filesystem")
	}

	info, err := fs.Stat(fsys, indexFile)
	if err != nil {
		return nil, fmt.Errorf("web: stat SPA index: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("web: SPA index is not a regular file")
	}

	return &spaHandler{fsys: fsys, csp: strings.TrimSpace(csp)}, nil
}

func (h *spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !requireGetOrHead(w, r) {
		return
	}

	name, ok := cleanRequestPath(r.URL.Path)
	if !ok {
		writePlainNotFound(w)
		return
	}

	// PocketBase reserves /api/* for native APIs and /_/* for the operator
	// dashboard. Never serve the SPA for either namespace, even if a matching
	// file exists in the build output.
	if isAPIPath(name) {
		writeAPIJSONNotFound(w, r)
		return
	}
	if isOperatorPath(name) {
		writePlainNotFound(w)
		return
	}

	if name == "" {
		h.serveIndex(w, r)
		return
	}

	// Canonicalise the shell URL. Query strings are preserved.
	if name == indexFile {
		target := "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}

	if h.serveFile(w, r, name) {
		return
	}

	// A missing static asset must be a hard 404 so a bad JS/CSS URL cannot
	// silently receive HTML.
	if isStaticAssetPath(name) {
		writePlainNotFound(w)
		return
	}

	h.serveIndex(w, r)
}

// serveFile serves name when it is a regular file. It returns false when the
// path is absent or is not a regular file. Hard filesystem errors are written and
// return true.
func (h *spaHandler) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	info, err := fs.Stat(h.fsys, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}

		writePlainServerError(w)
		return true
	}

	if !info.Mode().IsRegular() {
		return false
	}

	h.writeFile(w, r, name, info)
	return true
}

func (h *spaHandler) serveIndex(w http.ResponseWriter, r *http.Request) {
	info, err := fs.Stat(h.fsys, indexFile)
	if err != nil || !info.Mode().IsRegular() {
		writePlainServerError(w)
		return
	}

	h.writeFile(w, r, indexFile, info)
}

func (h *spaHandler) writeFile(w http.ResponseWriter, r *http.Request, name string, info fs.FileInfo) {
	f, err := h.fsys.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writePlainNotFound(w)
			return
		}

		writePlainServerError(w)
		return
	}
	defer f.Close()

	w.Header().Set("Cache-Control", cacheControl(name))
	if h.csp != "" && (name == indexFile || strings.HasSuffix(strings.ToLower(name), ".html")) {
		w.Header().Set("Content-Security-Policy", h.csp)
	}

	if seeker, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, info.ModTime(), seeker)
		return
	}

	// General fs.FS implementations are not required to be seekable. Buffer
	// the file so ranges and HEAD still behave like a normal static handler.
	data, err := io.ReadAll(f)
	if err != nil {
		writePlainServerError(w)
		return
	}

	http.ServeContent(w, r, name, info.ModTime(), bytes.NewReader(data))
}

func cacheControl(name string) string {
	if name == indexFile {
		return "no-cache"
	}
	for _, prefix := range immutableAssetPrefixes {
		if name == prefix || strings.HasPrefix(name, prefix+"/") {
			return "public, max-age=31536000, immutable"
		}
	}

	return "public, max-age=3600"
}

// cleanRequestPath turns a URL path into a clean fs.FS path. The returned
// empty string means the root. Invalid paths return ok=false.
func cleanRequestPath(raw string) (name string, ok bool) {
	if raw == "" {
		return "", true
	}
	if !strings.HasPrefix(raw, "/") {
		return "", false
	}

	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return "", false
		}
	}

	cleaned := path.Clean(raw)
	if cleaned == "/" || cleaned == "." {
		return "", true
	}

	name = strings.TrimPrefix(cleaned, "/")
	if name == "" || name == "." ||
		strings.ContainsRune(name, 0) ||
		strings.ContainsRune(name, '\\') ||
		!fs.ValidPath(name) {
		return "", false
	}

	return name, true
}

func isAPIPath(name string) bool {
	return name == "api" || strings.HasPrefix(name, "api/")
}

func isOperatorPath(name string) bool {
	return name == "_" || strings.HasPrefix(name, "_/")
}

func isStaticAssetPath(name string) bool {
	for _, prefix := range staticAssetPrefixes {
		if name == prefix || strings.HasPrefix(name, prefix+"/") {
			return true
		}
	}

	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, ".") {
			// Dotfiles and well-known namespaces are static/operator concerns,
			// not client-side routes.
			return true
		}
	}

	return path.Ext(path.Base(name)) != "" && !isDottedReportRoute(name)
}

var spaCompanySlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// The builder registry is the source of truth for report keys. The SPA shell
// carries no report data, and the report handlers still authorize every request.
var spaReports = reporting.StaffBuilders(nil)

func isDottedReportRoute(name string) bool {
	company, route, ok := strings.Cut(name, "/")
	if !ok || !spaCompanySlug.MatchString(company) {
		return false
	}
	key, ok := strings.CutPrefix(route, "reports/")
	if !ok {
		return false
	}
	if key, print := strings.CutPrefix(key, "print/"); print {
		return spaReports[key] != nil && reporting.PagePrintable(key)
	}
	return spaReports[key] != nil
}

// writeAPIJSONNotFound uses the same envelope shape as PocketBase API errors so
// that an unknown /api path is not mistaken for the SPA.
func writeAPIJSONNotFound(w http.ResponseWriter, r *http.Request) {
	const body = `{"status":404,"message":"The requested resource wasn't found.","data":{}}`

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)

	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}

func writePlainNotFound(w http.ResponseWriter) {
	http.Error(w, "Not found.", http.StatusNotFound)
}

func writePlainServerError(w http.ResponseWriter) {
	http.Error(w, "Internal server error.", http.StatusInternalServerError)
}
