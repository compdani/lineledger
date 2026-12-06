package web

import (
	"io"
	"net/http"
	"strings"
	"unicode"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const protectedFilesPath = APIPrefix + "/companies/{slug}/protected-files/{collection}/{id}"

// protectedFileCollections are files PocketBase must not serve from /api/files.
// Downloads go through this route after a live company authorization check.
var protectedFileCollections = map[string]struct {
	field    string
	sections []auth.Section
}{
	ledger.CollectionQuickBooksUploads: {field: "file", sections: ledger.QuickBooksImportSections},
}

// RegisterProtectedFileRoutes streams tenant-scoped protected files. Native
// /api/files URLs for these collections stay blocked by the access manifest.
func RegisterProtectedFileRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(protectedFilesPath, func(e *core.RequestEvent) error {
		return downloadProtectedFile(e, policy)
	})
}

func downloadProtectedFile(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("X-Content-Type-Options", "nosniff")

	spec, ok := protectedFileCollections[e.Request.PathValue("collection")]
	if !ok {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences:     []access.ActorKind{access.ActorStaff},
		AllSections:          spec.sections,
		AllowIncompleteSetup: true,
	})
	if err != nil {
		return access.ToAPIError(e, err)
	}

	id := strings.TrimSpace(e.Request.PathValue("id"))
	rec, err := e.App.FindFirstRecordByFilter(
		e.Request.PathValue("collection"),
		"id = {:id} && company = {:company}",
		dbx.Params{"id": id, "company": tenant.Company.Id},
	)
	if err != nil || rec == nil || rec.GetString("step") == ledger.QuickBooksBackupStep {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}
	stored := strings.TrimSpace(rec.GetString(spec.field))
	if stored == "" || strings.Contains(stored, "/") || strings.Contains(stored, "\\") {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}

	fsys, err := e.App.NewFilesystem()
	if err != nil {
		return e.InternalServerError("Couldn't open file storage.", err)
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(rec.BaseFilesPath() + "/" + stored)
	if err != nil {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}
	defer reader.Close()

	name := attachmentFilename(rec.GetString("filename"))
	e.Response.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	e.Response.Header().Set("Content-Type", "application/octet-stream")
	e.Response.WriteHeader(http.StatusOK)
	_, err = io.Copy(e.Response, reader)
	return err
}

func attachmentFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '"' || r == '\\' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" {
		return "download"
	}
	return name
}
