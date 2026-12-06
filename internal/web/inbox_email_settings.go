package web

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/documents"
)

const inboxEmailSettingsPath = APIPrefix + "/settings/inbox-email"

// RegisterInboxEmailSettingsRoutes mounts the per-company inbound address and
// receipt-scanning settings. The company is the user's remembered company, as in
// Laravel's settings/inbox-email page, and every read and mutation requires
// CompanyPermission::UpdateCompany (owner/admin).
//
//	GET  /api/lineledger/settings/inbox-email
//	PUT  /api/lineledger/settings/inbox-email/inbound
//	POST /api/lineledger/settings/inbox-email/rotate
//	PUT  /api/lineledger/settings/inbox-email/ocr
func RegisterInboxEmailSettingsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *documents.Service) {
	r.GET(inboxEmailSettingsPath, func(e *core.RequestEvent) error {
		return getInboxEmailSettings(e, policy, service)
	})
	r.PUT(inboxEmailSettingsPath+"/inbound", func(e *core.RequestEvent) error {
		return saveInboundEmailSettings(e, policy, service)
	})
	r.POST(inboxEmailSettingsPath+"/rotate", func(e *core.RequestEvent) error {
		return rotateInboundEmailToken(e, policy, service)
	})
	r.PUT(inboxEmailSettingsPath+"/ocr", func(e *core.RequestEvent) error {
		return saveInboxOcrSettings(e, policy, service)
	})
}

type inboxEmailCompany struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type inboxEmailSettings struct {
	Company                 *inboxEmailCompany `json:"company"`
	InboundEnabled          bool               `json:"inbound_enabled"`
	ForwardingAddress       string             `json:"forwarding_address"`
	InboundDomainConfigured bool               `json:"inbound_domain_configured"`
	OcrEnabled              bool               `json:"ocr_enabled"`
	OperatorOcrAvailable    bool               `json:"operator_ocr_available"`
}

func getInboxEmailSettings(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := currentInboxEmailWorkspace(e, policy)
	if err != nil {
		return err
	}
	if tenant == nil {
		return e.JSON(http.StatusOK, inboxEmailSettings{Company: nil})
	}
	return e.JSON(http.StatusOK, inboxEmailView(tenant, service))
}

func saveInboundEmailSettings(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := currentInboxEmailWorkspace(e, policy)
	if err != nil {
		return err
	}
	if tenant == nil {
		return e.BadRequestError("Select an organization first.", nil)
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	company := tenant.Company
	if body.Enabled && company.GetString("inbound_email_token") == "" {
		token, err := freshInboundToken(e.App)
		if err != nil {
			return e.InternalServerError("Couldn't generate a forwarding address.", err)
		}
		company.Set("inbound_email_token", token)
	}
	company.Set("inbound_email_enabled", body.Enabled)
	if err := saveInboxCompany(e.App, tenant, func(row *core.Record) {
		for _, field := range []string{"inbound_email_token", "inbound_email_enabled"} {
			if company.Get(field) != company.Original().Get(field) {
				row.Set(field, company.Get(field))
			}
		}
	}); err != nil {
		return e.InternalServerError("Couldn't save inbound email settings.", err)
	}
	actor, _ := e.App.FindRecordById(auth.CollectionUsers, tenant.Principal.ActorID)
	if actor != nil {
		if err := auth.RecordInboundEmailSettingChanged(e.App, actor, company.Id, body.Enabled); err != nil {
			e.App.Logger().Error("record inbound email setting security event", "error", err)
		}
	}
	return e.JSON(http.StatusOK, inboxEmailView(tenant, service))
}

func rotateInboundEmailToken(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := currentInboxEmailWorkspace(e, policy)
	if err != nil {
		return err
	}
	if tenant == nil {
		return e.BadRequestError("Select an organization first.", nil)
	}
	token, err := freshInboundToken(e.App)
	if err != nil {
		return e.InternalServerError("Couldn't generate a forwarding address.", err)
	}
	company := tenant.Company
	company.Set("inbound_email_token", token)
	if err := saveInboxCompany(e.App, tenant, func(row *core.Record) {
		for _, field := range []string{"inbound_email_token", "inbound_email_enabled"} {
			if company.Get(field) != company.Original().Get(field) {
				row.Set(field, company.Get(field))
			}
		}
	}); err != nil {
		return e.InternalServerError("Couldn't save inbound email settings.", err)
	}
	actor, _ := e.App.FindRecordById(auth.CollectionUsers, tenant.Principal.ActorID)
	if actor != nil {
		if err := auth.RecordInboundEmailTokenRotated(e.App, actor, company.Id); err != nil {
			e.App.Logger().Error("record inbound email rotation security event", "error", err)
		}
	}
	return e.JSON(http.StatusOK, inboxEmailView(tenant, service))
}

func saveInboxOcrSettings(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := currentInboxEmailWorkspace(e, policy)
	if err != nil {
		return err
	}
	if tenant == nil {
		return e.BadRequestError("Select an organization first.", nil)
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	if err := saveInboxCompany(e.App, tenant, func(row *core.Record) {
		settings := map[string]any{}
		_ = row.UnmarshalJSONField("settings", &settings)
		if settings == nil {
			settings = map[string]any{}
		}
		inbox, _ := settings["inbox"].(map[string]any)
		if inbox == nil {
			inbox = map[string]any{}
		}
		inbox["ocr_enabled"] = body.Enabled
		settings["inbox"] = inbox
		row.Set("settings", settings)
	}); err != nil {
		return e.InternalServerError("Couldn't save the receipt reading preference.", err)
	}
	return e.JSON(http.StatusOK, inboxEmailView(tenant, service))
}

// saveInboxCompany changes only what change sets, on the row as it is now, so a
// company setting saved meanwhile elsewhere is kept.
func saveInboxCompany(app core.App, tenant *access.AuthorizedTenant, change func(*core.Record)) error {
	return app.RunInTransaction(func(tx core.App) error {
		row, err := tx.FindRecordById(auth.CollectionCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		change(row)
		if err := tx.Save(row); err != nil {
			return err
		}
		tenant.Company = row
		return nil
	})
}

func currentInboxEmailWorkspace(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	company, err := companies.CurrentCompany(e.App, actor.ActorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, e.InternalServerError("Couldn't load the current company.", err)
	}
	tenant, err := policy.AuthorizeCompanyByID(e.App, actor, company.Id, access.CompanyAuthOptions{
		AllowedAudiences:     []access.ActorKind{access.ActorStaff},
		RequiredPermission:   auth.PermUpdateCompany,
		AllowIncompleteSetup: true,
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func inboxEmailView(tenant *access.AuthorizedTenant, service *documents.Service) inboxEmailSettings {
	company := tenant.Company
	view := inboxEmailSettings{
		Company:        &inboxEmailCompany{ID: company.Id, Slug: company.GetString("slug"), Name: company.GetString("name")},
		InboundEnabled: company.GetBool("inbound_email_enabled"),
		OcrEnabled:     documents.CompanyOcrEnabled(company),
	}
	if service != nil {
		view.InboundDomainConfigured = strings.TrimSpace(service.InboundDomain()) != ""
		view.OperatorOcrAvailable = service.OperatorOCRAvailable()
		if token := company.GetString("inbound_email_token"); token != "" && view.InboundDomainConfigured {
			view.ForwardingAddress = "inbox+" + token + "@" + service.InboundDomain()
		}
	}
	return view
}

func freshInboundToken(app core.App) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	for attempt := 0; attempt < 20; attempt++ {
		raw := make([]byte, 40)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		token := make([]byte, len(raw))
		for index, value := range raw {
			token[index] = alphabet[int(value)%len(alphabet)]
		}
		candidate := string(token)
		existing, err := app.FindFirstRecordByFilter("companies",
			"inbound_email_token = {:token}", dbx.Params{"token": candidate})
		if errors.Is(err, sql.ErrNoRows) || existing == nil {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("could not allocate a unique inbound email token")
}
