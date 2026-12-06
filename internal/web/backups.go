package web

import (
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
)

func RegisterBackupRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, ops *backup.Operations) func(*core.RequestEvent) error {
	exports := companyCollectionPath + "/{slug}/backups"
	owner := func(run func(*core.RequestEvent, *access.AuthorizedTenant) error) func(*core.RequestEvent) error {
		return func(e *core.RequestEvent) error {
			e.Response.Header().Set("Cache-Control", "private, no-store")
			actor, err := policy.AuthenticateRequest(e.App, e)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), backup.OwnerOptions)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			if tenant.Membership == nil || tenant.Membership.GetString("role") != string(auth.RoleOwner) {
				return access.ToAPIError(e, access.ErrAccessDenied)
			}
			if err := requireCompanyTwoFactor(e); err != nil {
				return companyStepUpError(e, err)
			}
			return run(e, tenant)
		}
	}
	r.GET(exports, owner(func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		rows, err := ops.Exports(e.App, tenant.Company.Id)
		return backupResult(e, http.StatusOK, rows, err)
	}))
	r.POST(exports, owner(func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		status, err := ops.StartExport(e.App, tenant.Company.Id, tenant.Principal.ActorID)
		return backupResult(e, http.StatusAccepted, status, err)
	}))
	r.DELETE(exports+"/{id}", owner(func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		return backupResult(e, http.StatusNoContent, nil, ops.CancelExport(e.App, e.Request.PathValue("id"), tenant.Company.Id))
	}))
	download := owner(func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		q := e.Request.URL.Query()
		expires, err := strconv.ParseInt(q.Get("expires"), 10, 64)
		if err != nil {
			return e.NotFoundError("Backup not found.", nil)
		}
		f, digest, err := ops.Download(e.App, e.Request.PathValue("id"), tenant.Company.Id, q.Get("signature"), expires)
		if err != nil {
			return backupResult(e, http.StatusOK, nil, err)
		}
		defer f.Close()
		name := "lineledger-backup-" + tenant.Company.GetString("slug") + "-" + e.Request.PathValue("id") + ".zip"
		e.Response.Header().Set("Content-Type", "application/zip")
		e.Response.Header().Set("X-Content-SHA256", digest)
		e.Response.Header().Set("X-Content-Type-Options", "nosniff")
		e.Response.Header().Set("Referrer-Policy", "no-referrer")
		e.Response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		http.ServeContent(e.Response, e.Request, name, time.Time{}, f)
		return nil
	})
	r.GET(exports+"/{id}/download", download).Bind(apis.SkipSuccessActivityLog())

	restores := APIPrefix + "/company-restores"
	staff := func(run func(*core.RequestEvent, *access.Principal) error) func(*core.RequestEvent) error {
		return func(e *core.RequestEvent) error {
			e.Response.Header().Set("Cache-Control", "private, no-store")
			actor, err := policy.AuthenticateRequest(e.App, e)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			actor, err = policy.AuthorizeStaffOnboarding(e.App, actor)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			return run(e, actor)
		}
	}
	r.GET(restores, staff(func(e *core.RequestEvent, actor *access.Principal) error {
		rows, err := ops.Restores(e.App, actor.ActorID)
		return backupResult(e, http.StatusOK, rows, err)
	}))
	uploadLimiter := newMinuteLimiter(60)
	r.POST(restores, staff(func(e *core.RequestEvent, actor *access.Principal) error {
		if !uploadLimiter.allow(actor.ActorID, time.Now()) {
			e.Response.Header().Set("Retry-After", "60")
			return e.TooManyRequestsError("Too many backup uploads. Try again in a minute.", nil)
		}
		contentType, _, err := mime.ParseMediaType(e.Request.Header.Get("Content-Type"))
		if err != nil || contentType != "application/zip" && contentType != "application/octet-stream" {
			return e.BadRequestError("Upload a ZIP backup.", nil)
		}
		ctx, cancel := context.WithTimeout(e.Request.Context(), 5*time.Minute)
		defer cancel()
		status, err := ops.Stage(ctx, e.App, e.Request.Body, actor.ActorID)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		return e.JSON(http.StatusCreated, status)
	})).Bind(apis.BodyLimit(backup.MaxUploadBytes))
	r.GET(restores+"/{id}", staff(func(e *core.RequestEvent, actor *access.Principal) error {
		status, err := ops.RestoreStatus(e.App, e.Request.PathValue("id"), actor.ActorID)
		return backupResult(e, http.StatusOK, status, err)
	}))
	r.POST(restores+"/{id}/confirm", staff(func(e *core.RequestEvent, actor *access.Principal) error {
		status, err := ops.Confirm(e.App, e.Request.PathValue("id"), actor.ActorID)
		return backupResult(e, http.StatusAccepted, status, err)
	}))
	r.DELETE(restores+"/{id}", staff(func(e *core.RequestEvent, actor *access.Principal) error {
		return backupResult(e, http.StatusNoContent, nil, ops.CancelRestore(e.App, e.Request.PathValue("id"), actor.ActorID))
	}))
	return download
}

func backupResult(e *core.RequestEvent, status int, body any, err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("Backup operation not found.", nil)
	case errors.Is(err, backup.ErrExpired):
		return e.JSON(http.StatusGone, map[string]string{"message": err.Error()})
	case errors.Is(err, backup.ErrConflict):
		return e.JSON(http.StatusConflict, map[string]string{"message": err.Error()})
	case err != nil:
		return e.InternalServerError("Could not complete the backup operation.", err)
	case status == http.StatusNoContent:
		return e.NoContent(status)
	default:
		return e.JSON(status, body)
	}
}
