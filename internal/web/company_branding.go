package web

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
)

const (
	companyBrandingPath     = APIPrefix + "/companies/{slug}/branding"
	companyBrandingLogoPath = companyBrandingPath + "/logo/{kind}"
)

func registerCompanyBrandingRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *companies.Service) {
	r.GET(companyBrandingPath, func(e *core.RequestEvent) error {
		return getCompanyBranding(e, policy, service)
	})
	r.PUT(companyBrandingPath, func(e *core.RequestEvent) error {
		return updateCompanyBranding(e, policy, service)
	})
	r.POST(companyBrandingLogoPath, func(e *core.RequestEvent) error {
		return uploadCompanyBrandingLogo(e, policy, service)
	})
	r.DELETE(companyBrandingLogoPath, func(e *core.RequestEvent) error {
		return deleteCompanyBrandingLogo(e, policy, service)
	})
	r.GET(companyBrandingLogoPath, func(e *core.RequestEvent) error {
		return downloadCompanyBrandingLogo(e, policy)
	})
}

func getCompanyBranding(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeCompany(e, policy, companySettingsReadAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	settings, err := service.GetSettings(e.Request.Context(), tenant.Principal, e.Request.PathValue("slug"))
	if err != nil {
		return companyError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"branding": settings.BrandingFields,
		"updated":  settings.Updated,
	})
}

func updateCompanyBranding(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeCompany(e, policy, companySettingsWriteAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	var input companies.UpdateBrandingInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	lease := func(tx core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error) {
		return beginStaffActionLease(e, tx, tenant, editlock.ResourceCompanies, company.Id)
	}
	settings, err := service.UpdateBranding(e.Request.Context(), tenant.Principal, e.Request.PathValue("slug"), input, lease)
	if err != nil {
		return brandingError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"branding": settings.BrandingFields, "updated": settings.Updated})
}

func uploadCompanyBrandingLogo(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	kind := strings.TrimSpace(e.Request.PathValue("kind"))
	if kind != companies.BrandingLogo && kind != companies.BrandingDocumentLogo {
		return e.NotFoundError("The requested logo wasn't found.", nil)
	}
	tenant, err := authorizeCompany(e, policy, companySettingsWriteAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, companies.MaxBrandingLogoBytes+(1<<20))
	if err := e.Request.ParseMultipartForm(companies.MaxBrandingLogoBytes + (1 << 20)); err != nil {
		return validationError(e, "logo", "Upload a PNG, JPEG or WebP image of up to 2 MB.")
	}
	file, header, err := e.Request.FormFile("file")
	if err != nil {
		return validationError(e, "logo", "Upload a PNG, JPEG or WebP image of up to 2 MB.")
	}
	defer file.Close()
	if header.Size > companies.MaxBrandingLogoBytes {
		return validationError(e, "logo", "Upload a PNG, JPEG or WebP image of up to 2 MB.")
	}
	data, err := io.ReadAll(io.LimitReader(file, companies.MaxBrandingLogoBytes+1))
	if err != nil || len(data) == 0 || len(data) > companies.MaxBrandingLogoBytes {
		return validationError(e, "logo", "Upload a PNG, JPEG or WebP image of up to 2 MB.")
	}
	mimeType := http.DetectContentType(data)
	lease := func(tx core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error) {
		return beginStaffActionLease(e, tx, tenant, editlock.ResourceCompanies, company.Id)
	}
	settings, err := service.UploadBrandingLogo(e.Request.Context(), tenant.Principal, e.Request.PathValue("slug"), kind,
		header.Filename, mimeType, data, lease)
	if err != nil {
		return brandingError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"branding": settings.BrandingFields, "updated": settings.Updated})
}

func deleteCompanyBrandingLogo(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	kind := strings.TrimSpace(e.Request.PathValue("kind"))
	if kind != companies.BrandingLogo && kind != companies.BrandingDocumentLogo {
		return e.NotFoundError("The requested logo wasn't found.", nil)
	}
	tenant, err := authorizeCompany(e, policy, companySettingsWriteAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	lease := func(tx core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error) {
		return beginStaffActionLease(e, tx, tenant, editlock.ResourceCompanies, company.Id)
	}
	settings, err := service.DeleteBrandingLogo(e.Request.Context(), tenant.Principal, e.Request.PathValue("slug"), kind, lease)
	if err != nil {
		return brandingError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"branding": settings.BrandingFields, "updated": settings.Updated})
}

func downloadCompanyBrandingLogo(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "private, no-store")
	e.Response.Header().Set("X-Content-Type-Options", "nosniff")
	kind := strings.TrimSpace(e.Request.PathValue("kind"))
	if kind != companies.BrandingLogo && kind != companies.BrandingDocumentLogo {
		return e.NotFoundError("The requested logo wasn't found.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences:     []access.ActorKind{access.ActorStaff},
		AllowIncompleteSetup: true,
	})
	if err != nil {
		return access.ToAPIError(e, err)
	}
	data, mimeType, err := companies.BrandingLogoBytes(e.App, tenant.Company, kind)
	if err != nil {
		return e.NotFoundError("The requested logo wasn't found.", nil)
	}
	e.Response.Header().Set("Content-Type", mimeType)
	e.Response.WriteHeader(http.StatusOK)
	_, err = e.Response.Write(data)
	return err
}

func brandingError(e *core.RequestEvent, err error) error {
	var validation *companies.ValidationError
	if errors.As(err, &validation) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	}
	if errors.Is(err, companies.ErrCompanyChanged) {
		return e.Error(http.StatusConflict, "The company changed since you opened it. Reload before saving.", nil)
	}
	return memberAdminError(e, err)
}
