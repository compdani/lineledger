// Package setup adds the "Juniper Tally" page to the PocketBase dashboard. A
// superuser sets the site URL, mail and SMTP, the superuser boundary, the
// staff sign-in options, and creates the first site admin there, without the
// command line. Environment variables still win over the page.
package setup

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ops"
)

// APIPath is the superuser-only setup API.
const APIPath = "/api/lineledger/setup"

const maxBody = 64 << 10

//go:embed adminui
var adminUI embed.FS

// Register adds the dashboard page and its API. lookupEnv decides which
// settings the environment controls; nil uses os.LookupEnv.
func Register(app core.App, lookupEnv func(string) (string, bool)) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	s := &service{lookup: lookupEnv}
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		assets, err := fs.Sub(adminUI, "adminui")
		if err != nil {
			return err
		}
		e.UIExtensions = append(e.UIExtensions, core.UIExtension{Name: "juniper", FS: assets})

		group := e.Router.Group(APIPath)
		group.Bind(apis.RequireSuperuserAuth())
		group.GET("", s.get)
		group.PUT("", s.saveSettings)
		group.PUT("/sign-in", s.saveSignIn)
		group.POST("/site-admin", s.createSiteAdmin)
		return e.Next()
	})
}

type service struct {
	lookup func(string) (string, bool)
}

type smtpView struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	HasPassword bool   `json:"hasPassword"`
	AuthMethod  string `json:"authMethod"`
	TLS         bool   `json:"tls"`
	LocalName   string `json:"localName"`
}

type settingsView struct {
	PublicURL         string   `json:"publicUrl"`
	AppName           string   `json:"appName"`
	SenderName        string   `json:"senderName"`
	SenderAddress     string   `json:"senderAddress"`
	SMTP              smtpView `json:"smtp"`
	SuperuserIPs      []string `json:"superuserIps"`
	SuperuserMFA      string   `json:"superuserMfa"`
	RequestLogMaxDays int      `json:"requestLogMaxDays"`
	TrustForwardedFor bool     `json:"trustForwardedFor"`
}

type signInView struct {
	Passkeys      bool   `json:"passkeys"`
	OAuth2Server  bool   `json:"oauth2Server"`
	OAuth2Clients int    `json:"oauth2Clients"`
	Issuer        string `json:"issuer"`
}

type state struct {
	Environment string            `json:"environment"`
	Settings    settingsView      `json:"settings"`
	Locked      map[string]string `json:"locked"`
	SiteAdmin   struct {
		Exists bool `json:"exists"`
	} `json:"siteAdmin"`
	SignIn signInView `json:"signIn"`
	Report string     `json:"report,omitempty"`
}

func (s *service) current(app core.App) (state, error) {
	var out state
	base, err := ops.ConfigFromSettings(app)
	if err != nil {
		return out, err
	}
	cfg, locked, err := ops.OverlayEnv(base, s.lookup)
	if err != nil {
		// A bad variable must not hide the page that explains it.
		cfg, locked = base, map[string]string{}
	}
	settings := app.Settings()
	out.Environment = string(cfg.Environment)
	out.Locked = locked
	out.Settings = settingsView{
		PublicURL:     settings.Meta.AppURL,
		AppName:       settings.Meta.AppName,
		SenderName:    settings.Meta.SenderName,
		SenderAddress: settings.Meta.SenderAddress,
		SMTP: smtpView{
			Enabled:     settings.SMTP.Enabled,
			Host:        settings.SMTP.Host,
			Port:        settings.SMTP.Port,
			Username:    settings.SMTP.Username,
			HasPassword: settings.SMTP.Password != "",
			AuthMethod:  base.SMTP.AuthMethod,
			TLS:         settings.SMTP.TLS,
			LocalName:   settings.SMTP.LocalName,
		},
		SuperuserIPs:      base.Superuser.IPs,
		SuperuserMFA:      string(base.Superuser.MFA),
		RequestLogMaxDays: settings.Logs.MaxDays,
		TrustForwardedFor: base.TrustForwardedFor,
	}
	var admins int
	if err := app.DB().NewQuery(`SELECT COUNT(*) FROM users WHERE site_admin = 1`).Row(&admins); err != nil {
		return out, err
	}
	out.SiteAdmin.Exists = admins > 0
	users, err := app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		return out, err
	}
	out.SignIn = signInView{
		Passkeys:      users.Passkey.Enabled,
		OAuth2Server:  users.OAuth2Server.Enabled,
		OAuth2Clients: len(users.OAuth2Server.Clients),
		Issuer:        strings.TrimRight(settings.Meta.AppURL, "/") + "/api/collections/" + users.Name + "/oauth2-server",
	}
	if users.OAuth2Server.IssuerURL != "" {
		out.SignIn.Issuer = users.OAuth2Server.IssuerURL
	}
	return out, nil
}

func (s *service) get(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	out, err := s.current(e.App)
	if err != nil {
		return e.InternalServerError("Couldn't load the setup.", err)
	}
	return e.JSON(http.StatusOK, out)
}

func decode(e *core.RequestEvent, into any) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, maxBody)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return e.BadRequestError("The request body is not valid.", err)
	}
	return nil
}

func (s *service) saveSettings(e *core.RequestEvent) error {
	var body settingsView
	if err := decode(e, &body); err != nil {
		return err
	}
	base, err := ops.ConfigFromSettings(e.App)
	if err != nil {
		return e.InternalServerError("Couldn't load the saved settings.", err)
	}
	base.PublicURL = body.PublicURL
	base.AppName = body.AppName
	base.SenderName = body.SenderName
	base.SenderAddress = body.SenderAddress
	base.SMTP.Enabled = body.SMTP.Enabled
	base.SMTP.Host = body.SMTP.Host
	base.SMTP.Port = body.SMTP.Port
	base.SMTP.Username = body.SMTP.Username
	if body.SMTP.Password != "" {
		base.SMTP.Password = ops.NewSecret(body.SMTP.Password)
	}
	if strings.TrimSpace(body.SMTP.Username) == "" {
		// No username means no relay login, so no stored password either.
		base.SMTP.Password = ops.NewSecret("")
	}
	base.SMTP.AuthMethod = body.SMTP.AuthMethod
	base.SMTP.TLS = body.SMTP.TLS
	base.SMTP.LocalName = body.SMTP.LocalName
	base.Superuser.IPs = body.SuperuserIPs
	if base.Superuser.IPs == nil {
		base.Superuser.IPs = []string{}
	}
	base.Superuser.MFA = ops.SuperuserMFAPolicy(body.SuperuserMFA)
	base.Logs.MaxDays = body.RequestLogMaxDays
	base.TrustForwardedFor = body.TrustForwardedFor

	cfg, _, err := ops.OverlayEnv(base, s.lookup)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	if allowed, err := ops.SuperuserIPAllowed(cfg.Superuser.IPs, e.RealIP()); err != nil {
		return e.BadRequestError(err.Error(), nil)
	} else if !allowed {
		return e.BadRequestError("The superuser IP allowlist must include the address you are using now ("+e.RealIP()+"), or you would be locked out of the dashboard.", nil)
	}
	report, err := ops.Apply(e.App, cfg)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	out, err := s.current(e.App)
	if err != nil {
		return e.InternalServerError("Couldn't load the setup.", err)
	}
	out.Report = report.String()
	return e.JSON(http.StatusOK, out)
}

func (s *service) saveSignIn(e *core.RequestEvent) error {
	var body struct {
		Passkeys     bool `json:"passkeys"`
		OAuth2Server bool `json:"oauth2Server"`
	}
	if err := decode(e, &body); err != nil {
		return err
	}
	users, err := e.App.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		return e.InternalServerError("Couldn't load the staff collection.", err)
	}
	if body.OAuth2Server && len(users.OAuth2Server.Clients) == 0 && !users.OAuth2Server.Registration.Enabled {
		return e.BadRequestError("Register at least one app under Collections → users → Options → OAuth2 server before turning the server on.", nil)
	}
	users.Passkey.Enabled = body.Passkeys
	if body.OAuth2Server && !users.OAuth2Server.Enabled {
		// Off by default: self-registration would let any app ask staff for a
		// full session token, and root discovery belongs to the MCP server.
		users.OAuth2Server.Registration.Enabled = false
		users.OAuth2Server.RootDiscovery = false
		users.OAuth2Server.Popup.Enabled = false
	}
	users.OAuth2Server.Enabled = body.OAuth2Server
	if err := e.App.Save(users); err != nil {
		return e.BadRequestError("The sign-in options are not valid.", err)
	}
	out, err := s.current(e.App)
	if err != nil {
		return e.InternalServerError("Couldn't load the setup.", err)
	}
	return e.JSON(http.StatusOK, out)
}

func (s *service) createSiteAdmin(e *core.RequestEvent) error {
	var body struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(e, &body); err != nil {
		return err
	}
	user, err := admin.ProvisionFirstSiteAdmin(e.App, admin.ProvisionInput{Name: body.Name, Email: body.Email, Password: body.Password})
	if err != nil {
		// ProvisionFirstSiteAdmin explains what to fix in its own words.
		return e.BadRequestError(strings.TrimPrefix(err.Error(), "admin: "), nil)
	}
	return e.JSON(http.StatusCreated, map[string]any{"id": user.Id, "email": user.Email()})
}
