package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const CollectionFormStyles = "form_styles"

// formStyleAccentPattern is Laravel's form rule: a six-digit hex colour.
var formStyleAccentPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

var formStyleAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionLists},
}

// FormStyleInput creates (ID==0) or updates a named invoice form style.
// Omitted optional fields leave an existing style unchanged on update; a new
// style receives Laravel's defaults (classic, logo shown, active).
type FormStyleInput struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	Layout        string  `json:"layout,omitempty"`
	ShowLogo      *bool   `json:"show_logo,omitempty"`
	AccentColor   *string `json:"accent_color,omitempty"`
	FooterMessage *string `json:"footer_message,omitempty"`
	IsDefault     *bool   `json:"is_default,omitempty"`
	IsActive      *bool   `json:"is_active,omitempty"`
}

// FormStyleResult is the projection of one form style.
type FormStyleResult struct {
	ID            int64  `json:"id"`
	RecordID      string `json:"record_id,omitempty"`
	Name          string `json:"name"`
	Layout        string `json:"layout"`
	ShowLogo      bool   `json:"show_logo"`
	AccentColor   string `json:"accent_color,omitempty"`
	FooterMessage string `json:"footer_message,omitempty"`
	IsDefault     bool   `json:"is_default"`
	IsActive      bool   `json:"is_active"`
	Updated       string `json:"updated"`
}

// SaveFormStyle creates or updates a form style and keeps Laravel's
// single-default invariant. The first active style becomes the default, and a
// style made default clears every sibling default.
func (s *Service) SaveFormStyle(ctx context.Context, actor *access.Principal, companyID string, input FormStyleInput) (FormStyleResult, error) {
	var result FormStyleResult
	err := s.runTaxTx(ctx, "form style save", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, formStyleAuthOptions)
		if err != nil {
			return err
		}
		result, err = saveFormStyleInTx(txApp, tenant, input)
		return err
	})
	return result, err
}

func saveFormStyleInTx(txApp core.App, tenant *access.AuthorizedTenant, input FormStyleInput) (FormStyleResult, error) {
	fields := map[string][]string{}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		fields["name"] = []string{"The name field is required."}
	} else if utf8.RuneCountInString(name) > 255 {
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}
	layout := strings.TrimSpace(input.Layout)
	if layout != "" && layout != "classic" && layout != "airy" {
		fields["layout"] = []string{"The selected layout is invalid."}
	}
	accent := ""
	if input.AccentColor != nil {
		accent = strings.TrimSpace(*input.AccentColor)
		if accent != "" && !formStyleAccentPattern.MatchString(accent) {
			fields["accent_color"] = []string{"Enter a 6-digit hex colour like #2563eb."}
		}
	}
	if len(fields) > 0 {
		return FormStyleResult{}, &V1FieldErrors{Fields: fields}
	}

	var rec *core.Record
	if input.ID != 0 {
		existing, err := findCompanyRecordByPublicID(txApp, CollectionFormStyles, tenant.Company.Id, input.ID)
		if err != nil {
			return FormStyleResult{}, err
		}
		rec = existing
	} else {
		col, err := txApp.FindCollectionByNameOrId(CollectionFormStyles)
		if err != nil {
			return FormStyleResult{}, err
		}
		publicID, err := NextSequence(txApp, CollectionFormStyles+".public_id")
		if err != nil {
			return FormStyleResult{}, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("layout", "classic")
		rec.Set("show_logo", true)
		rec.Set("is_default", false)
		rec.Set("is_active", true)
	}

	rec.Set("name", name)
	if layout != "" {
		rec.Set("layout", layout)
	}
	if input.ShowLogo != nil {
		rec.Set("show_logo", *input.ShowLogo)
	}
	if input.AccentColor != nil {
		rec.Set("accent_color", accent)
	}
	if input.FooterMessage != nil {
		rec.Set("footer_message", strings.TrimSpace(*input.FooterMessage))
	}
	if input.IsDefault != nil {
		rec.Set("is_default", *input.IsDefault)
	}
	if input.IsActive != nil {
		rec.Set("is_active", *input.IsActive)
	}
	if err := txApp.Save(rec); err != nil {
		return FormStyleResult{}, fmt.Errorf("save form style: %w", err)
	}

	// Laravel's SaveFormStyle invariant: any company with an active style has
	// exactly one default.
	hasOtherDefault, err := txApp.FindFirstRecordByFilter(CollectionFormStyles,
		"company = {:company} && id != {:id} && is_default = true && is_active = true",
		dbx.Params{"company": tenant.Company.Id, "id": rec.Id})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return FormStyleResult{}, err
		}
		hasOtherDefault = nil
	}
	if !rec.GetBool("is_default") && hasOtherDefault == nil && rec.GetBool("is_active") {
		rec.Set("is_default", true)
		if err := txApp.Save(rec); err != nil {
			return FormStyleResult{}, fmt.Errorf("make form style default: %w", err)
		}
	}
	if rec.GetBool("is_default") {
		siblings, err := txApp.FindRecordsByFilter(CollectionFormStyles,
			"company = {:company} && id != {:id} && is_default = true", "", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "id": rec.Id})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return FormStyleResult{}, err
		}
		for _, sibling := range siblings {
			sibling.Set("is_default", false)
			if err := txApp.Save(sibling); err != nil {
				return FormStyleResult{}, fmt.Errorf("clear sibling form style default: %w", err)
			}
		}
	}
	rec, err = txApp.FindRecordById(CollectionFormStyles, rec.Id)
	if err != nil {
		return FormStyleResult{}, err
	}
	return formStyleResult(rec), nil
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

func formStyleResult(rec *core.Record) FormStyleResult {
	layout := rec.GetString("layout")
	if layout == "" {
		layout = "classic"
	}
	return FormStyleResult{
		ID:            rec.GetInt64("public_id"),
		RecordID:      rec.Id,
		Name:          rec.GetString("name"),
		Layout:        layout,
		ShowLogo:      rec.GetBool("show_logo"),
		AccentColor:   rec.GetString("accent_color"),
		FooterMessage: rec.GetString("footer_message"),
		IsDefault:     rec.GetBool("is_default"),
		IsActive:      rec.GetBool("is_active"),
		Updated:       rec.GetDateTime("updated").String(),
	}
}

// ListFormStyles returns the company's styles ordered by name, like Laravel's
// settings list.
func (s *Service) ListFormStyles(ctx context.Context, actor *access.Principal, companyID string) ([]FormStyleResult, error) {
	var result []FormStyleResult
	err := s.runTaxTx(ctx, "form styles list", func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, formStyleAuthOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(CollectionFormStyles,
			"company = {:company}", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil && !isNoRows(err) {
			return err
		}
		result = make([]FormStyleResult, 0, len(records))
		for _, rec := range records {
			result = append(result, formStyleResult(rec))
		}
		return nil
	})
	return result, err
}
