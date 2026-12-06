package companies

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// Branding logo kinds. "logo" is the workspace mark; "document_logo" is the
// mark printed on invoices and statements.
const (
	BrandingLogo          = "logo"
	BrandingDocumentLogo  = "document_logo"
	MaxBrandingLogoBytes  = 2 * 1024 * 1024
	DefaultDocumentHeight = 64
)

var brandColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// BrandingFields is the Laravel company branding block returned by the settings
// and branding screens.
type BrandingFields struct {
	BrandName             string `json:"brand_name"`
	BrandInitials         string `json:"brand_initials"`
	BrandTextColor        string `json:"brand_text_color"`
	BrandBackgroundColor  string `json:"brand_background_color"`
	DocumentLogoMaxHeight int    `json:"document_logo_max_height"`
	LogoURL               string `json:"logo_url,omitempty"`
	DocumentLogoURL       string `json:"document_logo_url,omitempty"`
}

// UpdateBrandingInput is the branding tab save body.
type UpdateBrandingInput struct {
	BrandName             *string `json:"brand_name"`
	BrandInitials         *string `json:"brand_initials"`
	BrandTextColor        *string `json:"brand_text_color"`
	BrandBackgroundColor  *string `json:"brand_background_color"`
	DocumentLogoMaxHeight *int    `json:"document_logo_max_height"`
	ExpectedUpdated       string  `json:"expected_updated"`
}

// UpdateBranding saves the company branding fields and mirrors them into the
// settings JSON document so PDF and statement code that reads company settings
// sees the same values.
func (s *Service) UpdateBranding(ctx context.Context, actor *access.Principal, slug string, input UpdateBrandingInput, lease LeaseHook) (Settings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Settings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Settings{}, err
		}
	}
	var settings Settings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, companySettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		var finish func(core.App) error
		if lease != nil {
			finish, err = lease(txApp, tenant, company)
			if err != nil {
				return err
			}
		}
		if err := applyBranding(company, input); err != nil {
			return err
		}
		if err := txApp.Save(company); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(txApp); err != nil {
				return err
			}
		}
		settings = companySettingsView(txApp, company)
		settings.CanWrite = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		return nil
	})
	return settings, err
}

// UploadBrandingLogo stores one protected logo upload. Document PDFs read the
// file at render time (reporting.DocumentPDF.LoadLogo), like Laravel's
// Company::documentLogoDataUri, so nothing is copied into settings.
func (s *Service) UploadBrandingLogo(ctx context.Context, actor *access.Principal, slug, kind, filename, mimeType string, data []byte, lease LeaseHook) (Settings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Settings{}, access.ErrInvalidActor
	}
	if kind != BrandingLogo && kind != BrandingDocumentLogo {
		return Settings{}, &ValidationError{Fields: map[string][]string{"logo": {"Select a logo or document logo upload."}}}
	}
	if len(data) == 0 || len(data) > MaxBrandingLogoBytes {
		return Settings{}, &ValidationError{Fields: map[string][]string{"logo": {"Upload an image of up to 2 MB."}}}
	}
	mimeType = strings.TrimSpace(strings.ToLower(mimeType))
	if !supportedLogoMime(mimeType) {
		return Settings{}, &ValidationError{Fields: map[string][]string{"logo": {"Upload a PNG, JPEG or WebP image."}}}
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Settings{}, err
		}
	}

	var settings Settings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, companySettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		var finish func(core.App) error
		if lease != nil {
			finish, err = lease(txApp, tenant, company)
			if err != nil {
				return err
			}
		}
		stored, err := filesystem.NewFileFromBytes(data, filename)
		if err != nil {
			return &ValidationError{Fields: map[string][]string{"logo": {"Upload a PNG, JPEG or WebP image."}}}
		}
		company.Set(kind, stored)
		if err := txApp.Save(company); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(txApp); err != nil {
				return err
			}
		}
		settings = companySettingsView(txApp, company)
		settings.CanWrite = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		return nil
	})
	return settings, err
}

// DeleteBrandingLogo clears one protected logo field.
func (s *Service) DeleteBrandingLogo(ctx context.Context, actor *access.Principal, slug, kind string, lease LeaseHook) (Settings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Settings{}, access.ErrInvalidActor
	}
	if kind != BrandingLogo && kind != BrandingDocumentLogo {
		return Settings{}, &ValidationError{Fields: map[string][]string{"logo": {"Select a logo or document logo upload."}}}
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Settings{}, err
		}
	}
	var settings Settings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, companySettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		var finish func(core.App) error
		if lease != nil {
			finish, err = lease(txApp, tenant, company)
			if err != nil {
				return err
			}
		}
		company.Set(kind, nil)
		if err := txApp.Save(company); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(txApp); err != nil {
				return err
			}
		}
		settings = companySettingsView(txApp, company)
		settings.CanWrite = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		return nil
	})
	return settings, err
}

// BrandingLogoBytes reads one protected logo upload for the authenticated
// download route.
func BrandingLogoBytes(app core.App, company *core.Record, kind string) ([]byte, string, error) {
	if app == nil || company == nil {
		return nil, "", errors.New("invalid logo lookup")
	}
	if kind != BrandingLogo && kind != BrandingDocumentLogo {
		return nil, "", errors.New("invalid logo kind")
	}
	stored := strings.TrimSpace(company.GetString(kind))
	if stored == "" || strings.Contains(stored, "/") || strings.Contains(stored, "\\") {
		return nil, "", errors.New("logo not found")
	}
	fsys, err := app.NewFilesystem()
	if err != nil {
		return nil, "", err
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(company.BaseFilesPath() + "/" + stored)
	if err != nil {
		return nil, "", err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, MaxBrandingLogoBytes))
	if err != nil {
		return nil, "", err
	}
	mimeType := http.DetectContentType(data)
	if !supportedLogoMime(mimeType) {
		mimeType = "application/octet-stream"
	}
	return data, mimeType, nil
}

func applyBranding(company *core.Record, input UpdateBrandingInput) error {
	validation := &ValidationError{}
	expected := strings.TrimSpace(input.ExpectedUpdated)
	if expected == "" {
		validation.add("expected_updated", "The expected updated field is required.")
	} else if expected != company.GetString("updated") {
		return ErrCompanyChanged
	}

	brandName := strings.TrimSpace(company.GetString("brand_name"))
	if input.BrandName != nil {
		brandName = strings.TrimSpace(*input.BrandName)
		if utf8.RuneCountInString(brandName) > 255 {
			validation.add("brand_name", "The brand name field must not be greater than 255 characters.")
		}
	}
	initials := strings.TrimSpace(company.GetString("brand_initials"))
	if input.BrandInitials != nil {
		initials = strings.ToUpper(strings.TrimSpace(*input.BrandInitials))
		if utf8.RuneCountInString(initials) > 4 {
			validation.add("brand_initials", "The brand initials field must not be greater than 4 characters.")
		}
	}
	textColor := strings.TrimSpace(company.GetString("brand_text_color"))
	if input.BrandTextColor != nil {
		textColor = strings.TrimSpace(*input.BrandTextColor)
		if textColor != "" && !brandColorPattern.MatchString(textColor) {
			validation.add("brand_text_color", "Enter a six-digit hex color such as #ffffff.")
		}
	}
	background := strings.TrimSpace(company.GetString("brand_background_color"))
	if input.BrandBackgroundColor != nil {
		background = strings.TrimSpace(*input.BrandBackgroundColor)
		if background != "" && !brandColorPattern.MatchString(background) {
			validation.add("brand_background_color", "Enter a six-digit hex color such as #18181b.")
		}
	}
	maxHeight := company.GetInt("document_logo_max_height")
	if maxHeight == 0 {
		maxHeight = DefaultDocumentHeight
	}
	if input.DocumentLogoMaxHeight != nil {
		maxHeight = *input.DocumentLogoMaxHeight
	}
	if maxHeight < 24 || maxHeight > 160 {
		validation.add("document_logo_max_height", "The document logo height must be between 24 and 160 pixels.")
	}

	if len(validation.Fields) > 0 {
		return validation
	}

	company.Set("brand_name", brandName)
	company.Set("brand_initials", initials)
	company.Set("brand_text_color", textColor)
	company.Set("brand_background_color", background)
	company.Set("document_logo_max_height", maxHeight)

	settings := companySettings(company)
	settings["brand_name"] = brandName
	settings["brand_initials"] = initials
	settings["brand_text_color"] = textColor
	settings["brand_background_color"] = background
	settings["document_logo_max_height"] = maxHeight
	company.Set("settings", settings)
	return nil
}

func brandingFields(company *core.Record) BrandingFields {
	if company == nil {
		return BrandingFields{DocumentLogoMaxHeight: DefaultDocumentHeight}
	}
	maxHeight := company.GetInt("document_logo_max_height")
	if maxHeight == 0 {
		maxHeight = DefaultDocumentHeight
	}
	slug := company.GetString("slug")
	fields := BrandingFields{
		BrandName:             strings.TrimSpace(company.GetString("brand_name")),
		BrandInitials:         strings.TrimSpace(company.GetString("brand_initials")),
		BrandTextColor:        strings.TrimSpace(company.GetString("brand_text_color")),
		BrandBackgroundColor:  strings.TrimSpace(company.GetString("brand_background_color")),
		DocumentLogoMaxHeight: maxHeight,
	}
	if strings.TrimSpace(company.GetString(BrandingLogo)) != "" {
		fields.LogoURL = "/api/lineledger/companies/" + slug + "/branding/logo/" + BrandingLogo
	}
	if strings.TrimSpace(company.GetString(BrandingDocumentLogo)) != "" {
		fields.DocumentLogoURL = "/api/lineledger/companies/" + slug + "/branding/logo/" + BrandingDocumentLogo
	}
	return fields
}

func supportedLogoMime(mimeType string) bool {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png", "image/jpeg", "image/webp":
		return true
	default:
		return false
	}
}
